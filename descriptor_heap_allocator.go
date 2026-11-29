package task

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"sort"
	"sync"
)

var (
	ErrInvalidConfig     = errors.New("invalid heap configuration")
	ErrTableTooLarge     = errors.New("descriptor table size is out of range")
	ErrOutOfSlots        = errors.New("descriptor heap has no free slot")
	ErrNoContiguousPages = errors.New("no contiguous page run for the table")
	ErrUnknownHandle     = errors.New("descriptor handle was never issued")
	ErrStaleHandle       = errors.New("descriptor handle generation is stale")
	ErrFrameRegression   = errors.New("frame number went backwards")
	ErrMigrationFailed   = errors.New("descriptor migration could not complete")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// DescriptorType is the resource kind a heap slot describes.
type DescriptorType int

const (
	DescriptorTexture DescriptorType = iota
	DescriptorBuffer
	DescriptorSampler
)

func (d DescriptorType) String() string {
	switch d {
	case DescriptorTexture:
		return "texture"
	case DescriptorBuffer:
		return "buffer"
	case DescriptorSampler:
		return "sampler"
	default:
		return "unknown"
	}
}

// Handle is the external, generation-checked reference to one heap slot.
type Handle struct {
	ID  uint32
	Gen uint32
}

// TableHandle is the external reference to one contiguous descriptor table.
type TableHandle struct {
	ID    uint32
	Gen   uint32
	Count int
}

// Descriptor is the resolved placement of a live handle.
type Descriptor struct {
	ID   uint32
	Page int
	Slot int
	Kind DescriptorType
	Gen  uint32
}

// HeapStats reports heap occupancy and housekeeping counters.
type HeapStats struct {
	Frame        uint64
	Pages        int
	SlotsPerPage int
	TotalSlots   int
	UsedSlots    int
	FreeSlots    int
	LiveTables   int
	PendingFrees int
	Migrations   int
}

type slotOwner uint8

const (
	slotOwnerNone slotOwner = iota
	slotOwnerHandle
	slotOwnerTable
)

type slotState struct {
	occupied     bool
	pending      bool
	pendingFrame uint64
	kind         DescriptorType
	gen          uint32
	owner        slotOwner
	handleID     uint32
	tableID      uint32
}

type tableState struct {
	id           uint32
	gen          uint32
	count        int
	start        int
	kind         DescriptorType
	pending      bool
	pendingFrame uint64
}

type pendingFree struct {
	slot  int
	frame uint64
}

// DescriptorHeapAllocator hands out generation-checked descriptors from a
// paged heap and reclaims them two frames behind the release.
type DescriptorHeapAllocator struct {
	mu sync.Mutex

	pageCount    int
	slotsPerPage int
	totalSlots   int

	slots         []slotState
	handles       map[uint32]int
	freeHandleIDs []uint32
	nextHandleID  uint32

	tables      map[uint32]*tableState
	nextTableID uint32

	pending []pendingFree
	frame   uint64
	nextGen uint32

	migrations int
}

// NewDescriptorHeapAllocator builds a heap of pageCount pages with a fixed
// number of slots per page.
func NewDescriptorHeapAllocator(pageCount, slotsPerPage int) (*DescriptorHeapAllocator, error) {
	if pageCount <= 0 || slotsPerPage <= 0 {
		return nil, ErrInvalidConfig
	}

	maxInt := int(^uint(0) >> 1)
	if pageCount > maxInt/slotsPerPage {
		return nil, ErrInvalidConfig
	}
	totalSlots := pageCount * slotsPerPage
	if uint64(totalSlots) > uint64(^uint32(0)) {
		return nil, ErrInvalidConfig
	}

	return &DescriptorHeapAllocator{
		pageCount:    pageCount,
		slotsPerPage: slotsPerPage,
		totalSlots:   totalSlots,
		slots:        make([]slotState, totalSlots),
		handles:      make(map[uint32]int),
		nextHandleID: 1,
		tables:       make(map[uint32]*tableState),
		nextTableID:  1,
		nextGen:      1,
	}, nil
}

// Alloc reserves one slot and returns its generation-checked handle.
func (h *DescriptorHeapAllocator) Alloc(kind DescriptorType) (Handle, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	slot := -1
	for i := range h.slots {
		if !h.slots[i].occupied {
			slot = i
			break
		}
	}
	if slot < 0 {
		return Handle{}, ErrOutOfSlots
	}

	gen, err := h.nextGenerationLocked()
	if err != nil {
		return Handle{}, err
	}
	id, err := h.acquireHandleIDLocked()
	if err != nil {
		return Handle{}, err
	}

	h.slots[slot] = slotState{
		occupied: true,
		kind:     kind,
		gen:      gen,
		owner:    slotOwnerHandle,
		handleID: id,
	}
	h.handles[id] = slot
	return Handle{ID: id, Gen: gen}, nil
}

// Free retires one handle at the current frame.
func (h *DescriptorHeapAllocator) Free(handle Handle) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	slot, err := h.handleSlotLocked(handle)
	if err != nil {
		return err
	}
	s := &h.slots[slot]
	if s.pending {
		return nil
	}
	s.pending = true
	s.pendingFrame = h.frame
	h.pending = append(h.pending, pendingFree{slot: slot, frame: h.frame})
	return nil
}

// Resolve maps a live handle back to its current page and slot.
func (h *DescriptorHeapAllocator) Resolve(handle Handle) (Descriptor, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	slot, err := h.handleSlotLocked(handle)
	if err != nil {
		return Descriptor{}, err
	}
	s := &h.slots[slot]
	if s.pending || !s.occupied || s.owner != slotOwnerHandle {
		return Descriptor{}, ErrStaleHandle
	}
	return Descriptor{
		ID:   s.handleID,
		Page: slot / h.slotsPerPage,
		Slot: slot % h.slotsPerPage,
		Kind: s.kind,
		Gen:  s.gen,
	}, nil
}

// AllocTable reserves one contiguous descriptor table.
func (h *DescriptorHeapAllocator) AllocTable(kind DescriptorType, count int) (TableHandle, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if count < 1 || count > h.totalSlots {
		return TableHandle{}, ErrTableTooLarge
	}
	start, ok := h.findTableRunLocked(count)
	if !ok {
		return TableHandle{}, ErrNoContiguousPages
	}

	gen, err := h.nextGenerationLocked()
	if err != nil {
		return TableHandle{}, err
	}
	id, err := h.acquireTableIDLocked()
	if err != nil {
		return TableHandle{}, err
	}

	table := &tableState{
		id:    id,
		gen:   gen,
		count: count,
		start: start,
		kind:  kind,
	}
	h.tables[id] = table
	for i := start; i < start+count; i++ {
		h.slots[i] = slotState{
			occupied: true,
			kind:     kind,
			gen:      gen,
			owner:    slotOwnerTable,
			tableID:  id,
		}
	}
	return TableHandle{ID: id, Gen: gen, Count: count}, nil
}

// FreeTable retires one descriptor table at the current frame.
func (h *DescriptorHeapAllocator) FreeTable(table TableHandle) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	if table.ID == 0 {
		return ErrUnknownHandle
	}
	rec, ok := h.tables[table.ID]
	if !ok {
		if table.ID < h.nextTableID {
			return ErrStaleHandle
		}
		return ErrUnknownHandle
	}
	if rec.gen != table.Gen || rec.count != table.Count {
		return ErrStaleHandle
	}
	if rec.pending {
		return nil
	}

	rec.pending = true
	rec.pendingFrame = h.frame
	for i := rec.start; i < rec.start+rec.count; i++ {
		s := &h.slots[i]
		if s.pending {
			continue
		}
		s.pending = true
		s.pendingFrame = h.frame
		h.pending = append(h.pending, pendingFree{slot: i, frame: h.frame})
	}
	return nil
}

// BeginFrame advances the frame counter and reclaims expired intervals.
func (h *DescriptorHeapAllocator) BeginFrame(frame uint64) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	if frame < h.frame {
		return ErrFrameRegression
	}
	h.frame = frame

	kept := h.pending[:0]
	for _, p := range h.pending {
		if h.frame < p.frame || h.frame-p.frame < 2 {
			kept = append(kept, p)
			continue
		}
		s := &h.slots[p.slot]
		if !s.pending || s.pendingFrame != p.frame {
			continue
		}
		if s.owner == slotOwnerHandle {
			if slot, ok := h.handles[s.handleID]; ok && slot == p.slot {
				delete(h.handles, s.handleID)
			}
			h.freeHandleIDs = insertHandleID(h.freeHandleIDs, s.handleID)
		}
		*s = slotState{}
	}
	h.pending = kept

	for id, rec := range h.tables {
		if !rec.pending {
			continue
		}
		if h.frame >= rec.pendingFrame && h.frame-rec.pendingFrame >= 2 {
			delete(h.tables, id)
		}
	}
	return nil
}

// Migrate compacts live descriptors into lower slots without changing handles.
func (h *DescriptorHeapAllocator) Migrate() (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	units, ok := h.collectMigrationUnitsLocked()
	if !ok {
		return 0, ErrMigrationFailed
	}
	sort.Slice(units, func(i, j int) bool {
		return units[i].oldStart < units[j].oldStart
	})

	cursor := 0
	for i := range units {
		target, ok := h.findMigrationTargetLocked(units[i].count, cursor)
		if !ok {
			return 0, ErrMigrationFailed
		}
		units[i].target = target
		cursor = target + units[i].count
	}

	newSlots := make([]slotState, len(h.slots))
	copy(newSlots, h.slots)
	for _, unit := range units {
		for i := 0; i < unit.count; i++ {
			newSlots[unit.oldStart+i] = slotState{}
		}
	}

	moved := 0
	for _, unit := range units {
		for i, meta := range unit.metas {
			target := unit.target + i
			if unit.oldStart+i != target {
				moved++
			}
			newSlots[target] = meta
		}
		if unit.tableID != 0 {
			h.tables[unit.tableID].start = unit.target
		} else {
			h.handles[unit.handleID] = unit.target
		}
	}
	h.slots = newSlots
	h.migrations++
	return moved, nil
}

// Stats returns heap occupancy and housekeeping counters.
func (h *DescriptorHeapAllocator) Stats() HeapStats {
	h.mu.Lock()
	defer h.mu.Unlock()

	used := 0
	for i := range h.slots {
		if h.slots[i].occupied {
			used++
		}
	}
	return HeapStats{
		Frame:        h.frame,
		Pages:        h.pageCount,
		SlotsPerPage: h.slotsPerPage,
		TotalSlots:   h.totalSlots,
		UsedSlots:    used,
		FreeSlots:    h.totalSlots - used,
		LiveTables:   len(h.tables),
		PendingFrees: len(h.pending),
		Migrations:   h.migrations,
	}
}

const (
	snapshotMagic   = "DHEAPSNP"
	snapshotVersion = uint32(1)
	snapshotHeader  = 24
)

type snapshotSlot struct {
	Occupied     bool   `json:"occupied"`
	Pending      bool   `json:"pending"`
	PendingFrame uint64 `json:"pending_frame"`
	Kind         int    `json:"kind"`
	Gen          uint32 `json:"gen"`
	Owner        uint8  `json:"owner"`
	HandleID     uint32 `json:"handle_id"`
	TableID      uint32 `json:"table_id"`
}

type snapshotHandle struct {
	ID   uint32 `json:"id"`
	Slot int    `json:"slot"`
	Gen  uint32 `json:"gen"`
	Kind int    `json:"kind"`
}

type snapshotTable struct {
	ID           uint32 `json:"id"`
	Gen          uint32 `json:"gen"`
	Count        int    `json:"count"`
	Start        int    `json:"start"`
	Kind         int    `json:"kind"`
	Pending      bool   `json:"pending"`
	PendingFrame uint64 `json:"pending_frame"`
}

type snapshotPending struct {
	Slot  int    `json:"slot"`
	Frame uint64 `json:"frame"`
}

type snapshotPayload struct {
	PageCount      int               `json:"page_count"`
	SlotsPerPage   int               `json:"slots_per_page"`
	Frame          uint64            `json:"frame"`
	NextGeneration uint32            `json:"next_generation"`
	NextHandleID   uint32            `json:"next_handle_id"`
	NextTableID    uint32            `json:"next_table_id"`
	Migrations     int               `json:"migrations"`
	PageBitmaps    [][]uint64        `json:"page_bitmaps"`
	Slots          []snapshotSlot    `json:"slots"`
	Handles        []snapshotHandle  `json:"handles"`
	Tables         []snapshotTable   `json:"tables"`
	Pending        []snapshotPending `json:"pending"`
}

// Snapshot serialises slots, handle entries, generations and pending frees.
func (h *DescriptorHeapAllocator) Snapshot() ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	payload := snapshotPayload{
		PageCount:      h.pageCount,
		SlotsPerPage:   h.slotsPerPage,
		Frame:          h.frame,
		NextGeneration: h.nextGen,
		NextHandleID:   h.nextHandleID,
		NextTableID:    h.nextTableID,
		Migrations:     h.migrations,
		PageBitmaps:    h.pageBitmapsLocked(),
		Slots:          make([]snapshotSlot, len(h.slots)),
		Handles:        make([]snapshotHandle, 0, len(h.handles)),
		Tables:         make([]snapshotTable, 0, len(h.tables)),
		Pending:        make([]snapshotPending, len(h.pending)),
	}
	for i, s := range h.slots {
		payload.Slots[i] = snapshotSlot{
			Occupied:     s.occupied,
			Pending:      s.pending,
			PendingFrame: s.pendingFrame,
			Kind:         int(s.kind),
			Gen:          s.gen,
			Owner:        uint8(s.owner),
			HandleID:     s.handleID,
			TableID:      s.tableID,
		}
	}
	for id, slot := range h.handles {
		s := h.slots[slot]
		payload.Handles = append(payload.Handles, snapshotHandle{
			ID:   id,
			Slot: slot,
			Gen:  s.gen,
			Kind: int(s.kind),
		})
	}
	sort.Slice(payload.Handles, func(i, j int) bool {
		return payload.Handles[i].ID < payload.Handles[j].ID
	})
	for _, rec := range h.tables {
		payload.Tables = append(payload.Tables, snapshotTable{
			ID:           rec.id,
			Gen:          rec.gen,
			Count:        rec.count,
			Start:        rec.start,
			Kind:         int(rec.kind),
			Pending:      rec.pending,
			PendingFrame: rec.pendingFrame,
		})
	}
	sort.Slice(payload.Tables, func(i, j int) bool {
		return payload.Tables[i].ID < payload.Tables[j].ID
	})
	for i, p := range h.pending {
		payload.Pending[i] = snapshotPending{Slot: p.slot, Frame: p.frame}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	out := make([]byte, snapshotHeader+len(body))
	copy(out[:8], snapshotMagic)
	binary.LittleEndian.PutUint32(out[8:12], snapshotVersion)
	binary.LittleEndian.PutUint64(out[12:20], uint64(len(body)))
	binary.LittleEndian.PutUint32(out[20:24], crc32.ChecksumIEEE(body))
	copy(out[snapshotHeader:], body)
	return out, nil
}

// Restore replaces the heap state from a snapshot payload.
func (h *DescriptorHeapAllocator) Restore(data []byte) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	payload, err := decodeSnapshot(data)
	if err != nil {
		return err
	}
	state, err := h.buildSnapshotStateLocked(payload)
	if err != nil {
		return err
	}

	// Keep locally issued generation and ID counters ahead of the restored
	// snapshot. This prevents handles issued after the snapshot was taken from
	// being revived by a later allocation in this allocator.
	if h.nextGen > state.nextGen {
		state.nextGen = h.nextGen
	}
	if h.nextHandleID > state.nextHandleID {
		state.nextHandleID = h.nextHandleID
	}
	if h.nextTableID > state.nextTableID {
		state.nextTableID = h.nextTableID
	}
	if state.nextGen == 0 || state.nextGen <= state.maxGen {
		return ErrBadSnapshot
	}

	state.freeHandleIDs = freeHandleIDsBelow(state.nextHandleID, state.handles)
	h.slots = state.slots
	h.handles = state.handles
	h.freeHandleIDs = state.freeHandleIDs
	h.nextHandleID = state.nextHandleID
	h.tables = state.tables
	h.nextTableID = state.nextTableID
	h.pending = state.pending
	h.frame = state.frame
	h.nextGen = state.nextGen
	h.migrations = state.migrations
	return nil
}

func (h *DescriptorHeapAllocator) nextGenerationLocked() (uint32, error) {
	if h.nextGen == 0 {
		return 0, ErrOutOfSlots
	}
	gen := h.nextGen
	if gen == ^uint32(0) {
		h.nextGen = 0
	} else {
		h.nextGen++
	}
	return gen, nil
}

func (h *DescriptorHeapAllocator) acquireHandleIDLocked() (uint32, error) {
	if len(h.freeHandleIDs) != 0 {
		id := h.freeHandleIDs[0]
		h.freeHandleIDs = h.freeHandleIDs[1:]
		return id, nil
	}
	if h.nextHandleID == 0 {
		return 0, ErrOutOfSlots
	}
	id := h.nextHandleID
	if id == ^uint32(0) {
		h.nextHandleID = 0
	} else {
		h.nextHandleID++
	}
	return id, nil
}

func (h *DescriptorHeapAllocator) acquireTableIDLocked() (uint32, error) {
	if h.nextTableID == 0 {
		return 0, ErrOutOfSlots
	}
	id := h.nextTableID
	if id == ^uint32(0) {
		h.nextTableID = 0
	} else {
		h.nextTableID++
	}
	return id, nil
}

func (h *DescriptorHeapAllocator) handleSlotLocked(handle Handle) (int, error) {
	if handle.ID == 0 {
		return 0, ErrUnknownHandle
	}
	slot, ok := h.handles[handle.ID]
	if !ok {
		if h.nextHandleID != 0 && handle.ID < h.nextHandleID {
			return 0, ErrStaleHandle
		}
		return 0, ErrUnknownHandle
	}
	if slot < 0 || slot >= len(h.slots) {
		return 0, ErrUnknownHandle
	}
	s := &h.slots[slot]
	if s.gen != handle.Gen || !s.occupied || s.owner != slotOwnerHandle {
		return 0, ErrStaleHandle
	}
	return slot, nil
}

func (h *DescriptorHeapAllocator) findTableRunLocked(count int) (int, bool) {
	if count < h.slotsPerPage {
		for start := 0; start+count <= h.totalSlots; start++ {
			pageStart := start / h.slotsPerPage * h.slotsPerPage
			if start+count > pageStart+h.slotsPerPage {
				continue
			}
			if h.slotRangeFreeLocked(start, count) {
				return start, true
			}
		}
		return 0, false
	}
	if count%h.slotsPerPage != 0 {
		return 0, false
	}
	pages := count / h.slotsPerPage
	for page := 0; page+pages <= h.pageCount; page++ {
		start := page * h.slotsPerPage
		if h.slotRangeFreeLocked(start, count) {
			return start, true
		}
	}
	return 0, false
}

func (h *DescriptorHeapAllocator) slotRangeFreeLocked(start, count int) bool {
	if start < 0 || count < 0 || start+count > len(h.slots) {
		return false
	}
	for i := start; i < start+count; i++ {
		if h.slots[i].occupied {
			return false
		}
	}
	return true
}

func insertHandleID(ids []uint32, id uint32) []uint32 {
	if id == 0 {
		return ids
	}
	i := sort.Search(len(ids), func(i int) bool { return ids[i] >= id })
	if i < len(ids) && ids[i] == id {
		return ids
	}
	ids = append(ids, 0)
	copy(ids[i+1:], ids[i:])
	ids[i] = id
	return ids
}

type migrationUnit struct {
	tableID  uint32
	handleID uint32
	oldStart int
	target   int
	count    int
	metas    []slotState
}

func (h *DescriptorHeapAllocator) collectMigrationUnitsLocked() ([]migrationUnit, bool) {
	units := make([]migrationUnit, 0)
	claimed := make([]bool, len(h.slots))

	for _, rec := range h.tables {
		if rec.pending {
			continue
		}
		if rec.start < 0 || rec.count < 1 || rec.start+rec.count > len(h.slots) {
			return nil, false
		}
		unit := migrationUnit{
			tableID:  rec.id,
			oldStart: rec.start,
			count:    rec.count,
			metas:    make([]slotState, rec.count),
		}
		for i := 0; i < rec.count; i++ {
			idx := rec.start + i
			s := h.slots[idx]
			if claimed[idx] || !s.occupied || s.pending || s.owner != slotOwnerTable || s.tableID != rec.id || s.gen != rec.gen {
				return nil, false
			}
			claimed[idx] = true
			unit.metas[i] = s
		}
		units = append(units, unit)
	}

	for i, s := range h.slots {
		if !s.occupied || s.pending {
			continue
		}
		if s.owner == slotOwnerTable {
			if !claimed[i] {
				return nil, false
			}
			continue
		}
		if s.owner != slotOwnerHandle || s.handleID == 0 || claimed[i] {
			return nil, false
		}
		if h.handles[s.handleID] != i {
			return nil, false
		}
		claimed[i] = true
		units = append(units, migrationUnit{
			handleID: s.handleID,
			oldStart: i,
			count:    1,
			metas:    []slotState{s},
		})
	}
	return units, true
}

func (h *DescriptorHeapAllocator) findMigrationTargetLocked(count, minimum int) (int, bool) {
	if count < 1 || minimum < 0 || minimum+count > h.totalSlots {
		return 0, false
	}
	if count < h.slotsPerPage {
		pageStart := minimum / h.slotsPerPage * h.slotsPerPage
		if minimum+count > pageStart+h.slotsPerPage {
			return 0, false
		}
	} else if count%h.slotsPerPage != 0 || minimum%h.slotsPerPage != 0 {
		return 0, false
	}
	if h.migrationRangeAvailableLocked(minimum, count) {
		return minimum, true
	}
	return 0, false
}

func (h *DescriptorHeapAllocator) migrationRangeAvailableLocked(start, count int) bool {
	if start < 0 || count < 1 || start+count > len(h.slots) {
		return false
	}
	for i := start; i < start+count; i++ {
		if h.slots[i].pending {
			return false
		}
	}
	return true
}

func (h *DescriptorHeapAllocator) pageBitmapsLocked() [][]uint64 {
	words := (h.slotsPerPage + 63) / 64
	bitmaps := make([][]uint64, h.pageCount)
	for page := 0; page < h.pageCount; page++ {
		bitmap := make([]uint64, words)
		for slot := 0; slot < h.slotsPerPage; slot++ {
			if h.slots[page*h.slotsPerPage+slot].occupied {
				bitmap[slot/64] |= uint64(1) << uint(slot%64)
			}
		}
		bitmaps[page] = bitmap
	}
	return bitmaps
}

func decodeSnapshot(data []byte) (*snapshotPayload, error) {
	if len(data) < snapshotHeader || string(data[:8]) != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	if binary.LittleEndian.Uint32(data[8:12]) != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	length := binary.LittleEndian.Uint64(data[12:20])
	if length != uint64(len(data)-snapshotHeader) {
		return nil, ErrBadSnapshot
	}
	body := data[snapshotHeader:]
	if binary.LittleEndian.Uint32(data[20:24]) != crc32.ChecksumIEEE(body) {
		return nil, ErrBadSnapshot
	}

	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var payload snapshotPayload
	if err := dec.Decode(&payload); err != nil {
		return nil, ErrBadSnapshot
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, ErrBadSnapshot
	}
	return &payload, nil
}

type restoredState struct {
	slots         []slotState
	handles       map[uint32]int
	freeHandleIDs []uint32
	nextHandleID  uint32
	tables        map[uint32]*tableState
	nextTableID   uint32
	pending       []pendingFree
	frame         uint64
	nextGen       uint32
	maxGen        uint32
	migrations    int
}

func (h *DescriptorHeapAllocator) buildSnapshotStateLocked(p *snapshotPayload) (*restoredState, error) {
	if p == nil || p.PageCount != h.pageCount || p.SlotsPerPage != h.slotsPerPage {
		return nil, ErrBadSnapshot
	}
	if p.Migrations < 0 || len(p.Slots) != h.totalSlots || len(p.PageBitmaps) != h.pageCount {
		return nil, ErrBadSnapshot
	}

	state := &restoredState{
		slots:        make([]slotState, h.totalSlots),
		handles:      make(map[uint32]int),
		tables:       make(map[uint32]*tableState),
		frame:        p.Frame,
		nextGen:      p.NextGeneration,
		nextHandleID: p.NextHandleID,
		nextTableID:  p.NextTableID,
		migrations:   p.Migrations,
	}
	pendingSlots := make([]bool, h.totalSlots)
	pendingCount := 0
	var maxHandleID uint32

	for i, ss := range p.Slots {
		if ss.Owner > uint8(slotOwnerTable) {
			return nil, ErrBadSnapshot
		}
		s := slotState{
			occupied:     ss.Occupied,
			pending:      ss.Pending,
			pendingFrame: ss.PendingFrame,
			kind:         DescriptorType(ss.Kind),
			gen:          ss.Gen,
			owner:        slotOwner(ss.Owner),
			handleID:     ss.HandleID,
			tableID:      ss.TableID,
		}
		if !s.occupied {
			if s.pending || s.pendingFrame != 0 || s.gen != 0 || s.owner != slotOwnerNone || s.handleID != 0 || s.tableID != 0 {
				return nil, ErrBadSnapshot
			}
			continue
		}
		if s.gen == 0 {
			return nil, ErrBadSnapshot
		}
		switch s.owner {
		case slotOwnerHandle:
			if s.handleID == 0 || s.tableID != 0 {
				return nil, ErrBadSnapshot
			}
			if s.handleID > maxHandleID {
				maxHandleID = s.handleID
			}
		case slotOwnerTable:
			if s.handleID != 0 || s.tableID == 0 {
				return nil, ErrBadSnapshot
			}
		default:
			return nil, ErrBadSnapshot
		}
		if s.pending {
			if s.pendingFrame > p.Frame {
				return nil, ErrBadSnapshot
			}
			pendingSlots[i] = true
			pendingCount++
		} else if s.pendingFrame != 0 {
			return nil, ErrBadSnapshot
		}
		if s.gen > state.maxGen {
			state.maxGen = s.gen
		}
		state.slots[i] = s
	}

	if err := validatePageBitmaps(p.PageBitmaps, state.slots, h.pageCount, h.slotsPerPage); err != nil {
		return nil, err
	}

	for _, sh := range p.Handles {
		if sh.ID == 0 || sh.Slot < 0 || sh.Slot >= h.totalSlots {
			return nil, ErrBadSnapshot
		}
		if _, exists := state.handles[sh.ID]; exists {
			return nil, ErrBadSnapshot
		}
		s := state.slots[sh.Slot]
		if !s.occupied || s.owner != slotOwnerHandle || s.handleID != sh.ID || s.gen != sh.Gen || int(s.kind) != sh.Kind {
			return nil, ErrBadSnapshot
		}
		state.handles[sh.ID] = sh.Slot
	}
	for i, s := range state.slots {
		if s.occupied && s.owner == slotOwnerHandle {
			if slot, ok := state.handles[s.handleID]; !ok || slot != i {
				return nil, ErrBadSnapshot
			}
		}
	}
	if state.nextHandleID == 0 || state.nextHandleID <= maxHandleID || uint64(state.nextHandleID) > uint64(h.totalSlots)+1 {
		return nil, ErrBadSnapshot
	}

	var maxTableID uint32
	tableSlots := make([]bool, h.totalSlots)
	for _, st := range p.Tables {
		if st.ID == 0 || st.Gen == 0 || st.PendingFrame > p.Frame || !validTablePlacement(st.Start, st.Count, h.slotsPerPage, h.totalSlots) {
			return nil, ErrBadSnapshot
		}
		if _, exists := state.tables[st.ID]; exists {
			return nil, ErrBadSnapshot
		}
		rec := &tableState{
			id:           st.ID,
			gen:          st.Gen,
			count:        st.Count,
			start:        st.Start,
			kind:         DescriptorType(st.Kind),
			pending:      st.Pending,
			pendingFrame: st.PendingFrame,
		}
		state.tables[rec.id] = rec
		if rec.id > maxTableID {
			maxTableID = rec.id
		}
		if rec.gen > state.maxGen {
			state.maxGen = rec.gen
		}
		for i := 0; i < rec.count; i++ {
			idx := rec.start + i
			s := state.slots[idx]
			if tableSlots[idx] || !s.occupied || s.owner != slotOwnerTable || s.tableID != rec.id || s.gen != rec.gen || s.kind != rec.kind || s.pending != rec.pending {
				return nil, ErrBadSnapshot
			}
			if s.pending && s.pendingFrame != rec.pendingFrame {
				return nil, ErrBadSnapshot
			}
			tableSlots[idx] = true
		}
	}
	for i, s := range state.slots {
		if s.occupied && s.owner == slotOwnerTable && !tableSlots[i] {
			return nil, ErrBadSnapshot
		}
	}
	if state.nextTableID == 0 || state.nextTableID <= maxTableID {
		return nil, ErrBadSnapshot
	}

	if len(p.Pending) != pendingCount {
		return nil, ErrBadSnapshot
	}
	seenPending := make([]bool, h.totalSlots)
	state.pending = make([]pendingFree, 0, len(p.Pending))
	for _, sp := range p.Pending {
		if sp.Slot < 0 || sp.Slot >= h.totalSlots || seenPending[sp.Slot] || !pendingSlots[sp.Slot] || sp.Frame != state.slots[sp.Slot].pendingFrame {
			return nil, ErrBadSnapshot
		}
		seenPending[sp.Slot] = true
		state.pending = append(state.pending, pendingFree{slot: sp.Slot, frame: sp.Frame})
	}
	for i, pending := range pendingSlots {
		if pending && !seenPending[i] {
			return nil, ErrBadSnapshot
		}
	}

	if state.nextGen == 0 || state.nextGen <= state.maxGen {
		return nil, ErrBadSnapshot
	}
	return state, nil
}

func validTablePlacement(start, count, slotsPerPage, totalSlots int) bool {
	if start < 0 || count < 1 || count > totalSlots || start+count > totalSlots {
		return false
	}
	if count < slotsPerPage {
		pageStart := start / slotsPerPage * slotsPerPage
		return start+count <= pageStart+slotsPerPage
	}
	return count%slotsPerPage == 0 && start%slotsPerPage == 0
}

func validatePageBitmaps(bitmaps [][]uint64, slots []slotState, pages, slotsPerPage int) error {
	words := (slotsPerPage + 63) / 64
	for page := 0; page < pages; page++ {
		if len(bitmaps[page]) != words {
			return ErrBadSnapshot
		}
		for slot := 0; slot < slotsPerPage; slot++ {
			s := slots[page*slotsPerPage+slot]
			set := bitmaps[page][slot/64]&(uint64(1)<<uint(slot%64)) != 0
			if set != s.occupied {
				return ErrBadSnapshot
			}
		}
		if rem := slotsPerPage % 64; rem != 0 {
			if bitmaps[page][words-1]>>uint(rem) != 0 {
				return ErrBadSnapshot
			}
		}
	}
	return nil
}

func freeHandleIDsBelow(next uint32, handles map[uint32]int) []uint32 {
	if next <= 1 {
		return nil
	}
	free := make([]uint32, 0)
	for id := uint32(1); id < next; id++ {
		if _, used := handles[id]; !used {
			free = append(free, id)
		}
	}
	return free
}
