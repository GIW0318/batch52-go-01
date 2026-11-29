package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrBadWindowKind    = errors.New("invalid window kind")
	ErrBadWindow        = errors.New("invalid window geometry")
	ErrWindowExists     = errors.New("window already exists on bus")
	ErrWindowOverlap    = errors.New("window overlaps another window")
	ErrWindowLimit      = errors.New("window count limit exceeded")
	ErrNoWindow         = errors.New("bus has no usable window")
	ErrBadDevice        = errors.New("invalid device")
	ErrDeviceExists     = errors.New("device already known")
	ErrDeviceNotFound   = errors.New("device not found")
	ErrNoBars           = errors.New("device declares no bars")
	ErrBadBar           = errors.New("invalid bar")
	ErrTooManyBars      = errors.New("bar count limit exceeded")
	ErrDeviceBusy       = errors.New("device still has an allocation")
	ErrNotAllocated     = errors.New("device has no allocation")
	ErrAlreadyAllocated = errors.New("device already allocated")
	ErrNoSpace          = errors.New("no room for device bars")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

const (
	Window32     = "mem32"
	Window64     = "mem64"
	Window32Pref = "pref32"
	Window64Pref = "pref64"
)

// Config carries the hard limits of one allocator.
type Config struct {
	MaxWindows       int
	MaxBarsPerDevice int
	MaxAddress       uint64
}

// Window is one bus address window reserved for BAR allocations.
type Window struct {
	Kind  string
	Start uint64
	Size  uint64
}

// Bar is one base address register declared by a device.
type Bar struct {
	Index    int
	Size     uint64
	Width    int
	Prefetch bool
}

// Device is a hot-pluggable endpoint with one or more base address registers.
type Device struct {
	ID     string
	Bus    string
	Bridge string
	Fixed  bool
	Bars   []Bar
}

// BarPlacement is the address assigned to one bar.
type BarPlacement struct {
	Index   int
	Address uint64
	Size    uint64
	Kind    string
}

// Assignment is the complete bar placement of one device.
type Assignment struct {
	DeviceID string
	Bus      string
	Bars     []BarPlacement
}

// Stats is a snapshot of the allocator counters.
type Stats struct {
	Buses     int
	Windows   int
	Devices   int
	Allocated int
	Failed    int
}

type deviceRecord struct {
	def        Device
	assignment *Assignment
}

type interval struct {
	start uint64
	end   uint64
}

// PciBarAllocator assigns aligned bus addresses to device bars.
type PciBarAllocator struct {
	cfg Config

	mu      sync.Mutex
	windows map[string]map[string]Window
	devices map[string]*deviceRecord
	failed  int
}

func NewPciBarAllocator(cfg Config) *PciBarAllocator {
	return &PciBarAllocator{
		cfg:     cfg,
		windows: make(map[string]map[string]Window),
		devices: make(map[string]*deviceRecord),
	}
}

func (a *PciBarAllocator) AddDevice(dev Device) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	valid, err := a.validateDevice(dev)
	if err != nil {
		return err
	}
	if _, ok := a.devices[valid.ID]; ok {
		return ErrDeviceExists
	}
	a.devices[valid.ID] = &deviceRecord{def: valid}
	return nil
}

func (a *PciBarAllocator) RemoveDevice(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	rec, ok := a.devices[id]
	if !ok {
		return ErrDeviceNotFound
	}
	if rec.assignment != nil {
		return ErrDeviceBusy
	}
	delete(a.devices, id)
	return nil
}

func (a *PciBarAllocator) Attach(bus string, dev Device) (Assignment, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if bus == "" {
		return Assignment{}, ErrBadDevice
	}
	valid, err := a.validateDevice(dev)
	if err != nil {
		return Assignment{}, err
	}
	if _, ok := a.devices[valid.ID]; ok {
		return Assignment{}, ErrDeviceExists
	}

	// Attach's bus argument is authoritative: it names the bus on which the
	// endpoint is being plugged in.
	valid.Bus = bus
	rec := &deviceRecord{def: valid}
	assignment, err := a.allocateLocked(rec)
	if err != nil {
		a.failed++
		return Assignment{}, err
	}
	rec.assignment = &assignment
	a.devices[valid.ID] = rec
	return cloneAssignment(assignment), nil
}

func (a *PciBarAllocator) Detach(id string) (Assignment, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	rec, ok := a.devices[id]
	if !ok {
		return Assignment{}, ErrDeviceNotFound
	}
	if rec.assignment == nil {
		return Assignment{}, ErrNotAllocated
	}
	assignment := cloneAssignment(*rec.assignment)
	delete(a.devices, id)
	return assignment, nil
}

func (a *PciBarAllocator) Allocate(id string) (Assignment, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	rec, ok := a.devices[id]
	if !ok {
		return Assignment{}, ErrDeviceNotFound
	}
	if rec.assignment != nil {
		return Assignment{}, ErrAlreadyAllocated
	}
	assignment, err := a.allocateLocked(rec)
	if err != nil {
		a.failed++
		return Assignment{}, err
	}
	rec.assignment = &assignment
	return cloneAssignment(assignment), nil
}

func (a *PciBarAllocator) Release(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	rec, ok := a.devices[id]
	if !ok {
		return ErrDeviceNotFound
	}
	if rec.assignment == nil {
		return ErrNotAllocated
	}
	rec.assignment = nil
	return nil
}

func (a *PciBarAllocator) Windows(bus string) []Window {
	a.mu.Lock()
	defer a.mu.Unlock()

	byKind := a.windows[bus]
	if len(byKind) == 0 {
		return nil
	}
	windows := make([]Window, 0, len(byKind))
	for _, window := range byKind {
		windows = append(windows, window)
	}
	sort.Slice(windows, func(i, j int) bool {
		if windows[i].Start != windows[j].Start {
			return windows[i].Start < windows[j].Start
		}
		return windows[i].Kind < windows[j].Kind
	})
	return windows
}

func (a *PciBarAllocator) SetWindow(bus, kind string, start, size uint64) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !validWindowKind(kind) {
		return ErrBadWindowKind
	}
	if bus == "" || start%4096 != 0 || !isPowerOfTwo(size) || size < 4096 ||
		start > a.cfg.MaxAddress || size > a.cfg.MaxAddress-start {
		return ErrBadWindow
	}

	byKind := a.windows[bus]
	if _, ok := byKind[kind]; ok {
		return ErrWindowExists
	}
	for _, window := range byKind {
		if rangesOverlap(start, size, window.Start, window.Size) {
			return ErrWindowOverlap
		}
	}
	if a.windowCountLocked() >= a.cfg.MaxWindows {
		return ErrWindowLimit
	}
	if byKind == nil {
		byKind = make(map[string]Window)
		a.windows[bus] = byKind
	}
	byKind[kind] = Window{Kind: kind, Start: start, Size: size}
	return nil
}

func (a *PciBarAllocator) Rebalance(bus string) ([]Assignment, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if bus == "" || len(a.windows[bus]) == 0 {
		a.failed++
		return nil, ErrNoWindow
	}

	var records []*deviceRecord
	for _, rec := range a.devices {
		if rec.def.Bus == bus {
			records = append(records, rec)
		}
	}

	// Keep a private copy of every existing assignment so a failed rebuild can
	// put the bus back exactly as it was.
	original := make(map[string]Assignment)
	var movable []*deviceRecord
	for _, rec := range records {
		if rec.assignment == nil {
			continue
		}
		original[rec.def.ID] = cloneAssignment(*rec.assignment)
		if !rec.def.Fixed {
			movable = append(movable, rec)
		}
	}

	for _, rec := range movable {
		rec.assignment = nil
	}
	sort.Slice(movable, func(i, j int) bool {
		if movable[i].def.Bridge != movable[j].def.Bridge {
			return movable[i].def.Bridge < movable[j].def.Bridge
		}
		return movable[i].def.ID < movable[j].def.ID
	})

	for _, rec := range movable {
		assignment, err := a.allocateLocked(rec)
		if err != nil {
			for id, saved := range original {
				restored := cloneAssignment(saved)
				a.devices[id].assignment = &restored
			}
			a.failed++
			return nil, err
		}
		rec.assignment = &assignment
	}

	result := make([]Assignment, 0, len(records))
	for _, rec := range records {
		if rec.assignment != nil {
			result = append(result, cloneAssignment(*rec.assignment))
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].DeviceID < result[j].DeviceID })
	return result, nil
}

func (a *PciBarAllocator) Stats() Stats {
	a.mu.Lock()
	defer a.mu.Unlock()

	buses := make(map[string]struct{})
	windows := 0
	for bus, byKind := range a.windows {
		if len(byKind) != 0 {
			buses[bus] = struct{}{}
			windows += len(byKind)
		}
	}
	allocated := 0
	for _, rec := range a.devices {
		buses[rec.def.Bus] = struct{}{}
		if rec.assignment != nil {
			allocated++
		}
	}
	return Stats{
		Buses:     len(buses),
		Windows:   windows,
		Devices:   len(a.devices),
		Allocated: allocated,
		Failed:    a.failed,
	}
}

type snapshotWindow struct {
	Bus   string
	Kind  string
	Start uint64
	Size  uint64
}

type snapshotDevice struct {
	ID     string
	Bus    string
	Bridge string
	Fixed  bool
	Bars   []Bar
}

type snapshotPayload struct {
	Version     int              `json:"version"`
	Windows     []snapshotWindow `json:"windows"`
	Devices     []snapshotDevice `json:"devices"`
	Assignments []Assignment     `json:"assignments"`
	Failed      int              `json:"failed"`
}

const snapshotVersion = 1

func (a *PciBarAllocator) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	payload := snapshotPayload{Version: snapshotVersion, Failed: a.failed}
	for bus, byKind := range a.windows {
		for _, window := range byKind {
			payload.Windows = append(payload.Windows, snapshotWindow{
				Bus:   bus,
				Kind:  window.Kind,
				Start: window.Start,
				Size:  window.Size,
			})
		}
	}
	sort.Slice(payload.Windows, func(i, j int) bool {
		left, right := payload.Windows[i], payload.Windows[j]
		if left.Bus != right.Bus {
			return left.Bus < right.Bus
		}
		if left.Start != right.Start {
			return left.Start < right.Start
		}
		return left.Kind < right.Kind
	})

	ids := make([]string, 0, len(a.devices))
	for id := range a.devices {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		rec := a.devices[id]
		payload.Devices = append(payload.Devices, snapshotDevice{
			ID:     rec.def.ID,
			Bus:    rec.def.Bus,
			Bridge: rec.def.Bridge,
			Fixed:  rec.def.Fixed,
			Bars:   append([]Bar(nil), rec.def.Bars...),
		})
		if rec.assignment != nil {
			payload.Assignments = append(payload.Assignments, cloneAssignment(*rec.assignment))
		}
	}
	return json.Marshal(payload)
}

func (a *PciBarAllocator) Restore(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	var payload *snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil || payload == nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if payload.Failed < 0 {
		return ErrBadSnapshot
	}

	windows := make(map[string]map[string]Window)
	totalWindows := 0
	for _, saved := range payload.Windows {
		if saved.Bus == "" || !validWindowKind(saved.Kind) ||
			saved.Start%4096 != 0 || !isPowerOfTwo(saved.Size) || saved.Size < 4096 ||
			saved.Start > a.cfg.MaxAddress || saved.Size > a.cfg.MaxAddress-saved.Start {
			return ErrBadSnapshot
		}
		byKind := windows[saved.Bus]
		if byKind == nil {
			byKind = make(map[string]Window)
			windows[saved.Bus] = byKind
		}
		if _, ok := byKind[saved.Kind]; ok {
			return ErrBadSnapshot
		}
		for _, window := range byKind {
			if rangesOverlap(saved.Start, saved.Size, window.Start, window.Size) {
				return ErrBadSnapshot
			}
		}
		totalWindows++
		if totalWindows > a.cfg.MaxWindows {
			return ErrBadSnapshot
		}
		byKind[saved.Kind] = Window{Kind: saved.Kind, Start: saved.Start, Size: saved.Size}
	}

	devices := make(map[string]*deviceRecord)
	for _, saved := range payload.Devices {
		valid, err := a.validateDevice(Device{
			ID:     saved.ID,
			Bus:    saved.Bus,
			Bridge: saved.Bridge,
			Fixed:  saved.Fixed,
			Bars:   saved.Bars,
		})
		if err != nil {
			return ErrBadSnapshot
		}
		if _, ok := devices[valid.ID]; ok {
			return ErrBadSnapshot
		}
		devices[valid.ID] = &deviceRecord{def: valid}
	}

	occupied := make(map[string][]interval)
	for _, saved := range payload.Assignments {
		rec, ok := devices[saved.DeviceID]
		if !ok || rec.assignment != nil || saved.Bus != rec.def.Bus {
			return ErrBadSnapshot
		}
		if len(saved.Bars) != len(rec.def.Bars) {
			return ErrBadSnapshot
		}

		byIndex := make(map[int]Bar, len(rec.def.Bars))
		for _, bar := range rec.def.Bars {
			byIndex[bar.Index] = bar
		}
		seen := make(map[int]struct{}, len(saved.Bars))
		placements := make([]BarPlacement, 0, len(saved.Bars))
		for _, placement := range saved.Bars {
			bar, ok := byIndex[placement.Index]
			if !ok {
				return ErrBadSnapshot
			}
			if _, ok := seen[placement.Index]; ok {
				return ErrBadSnapshot
			}
			seen[placement.Index] = struct{}{}
			kind := barWindowKind(bar)
			window, ok := windows[rec.def.Bus][kind]
			if !ok || placement.Size != bar.Size || placement.Kind != kind {
				return ErrBadSnapshot
			}
			windowEnd := window.Start + window.Size
			if placement.Address < window.Start || placement.Address > windowEnd ||
				placement.Size > windowEnd-placement.Address ||
				placement.Address > a.cfg.MaxAddress ||
				placement.Size > a.cfg.MaxAddress-placement.Address {
				return ErrBadSnapshot
			}
			next := interval{start: placement.Address, end: placement.Address + placement.Size}
			for _, used := range occupied[rec.def.Bus] {
				if intervalsOverlap(next, used) {
					return ErrBadSnapshot
				}
			}
			occupied[rec.def.Bus] = append(occupied[rec.def.Bus], next)
			placements = append(placements, placement)
		}
		sort.Slice(placements, func(i, j int) bool { return placements[i].Index < placements[j].Index })
		assignment := Assignment{DeviceID: saved.DeviceID, Bus: saved.Bus, Bars: placements}
		rec.assignment = &assignment
	}

	a.windows = windows
	a.devices = devices
	a.failed = payload.Failed
	return nil
}

func (a *PciBarAllocator) validateDevice(dev Device) (Device, error) {
	if dev.ID == "" || dev.Bus == "" {
		return Device{}, ErrBadDevice
	}
	if len(dev.Bars) == 0 {
		return Device{}, ErrNoBars
	}
	if len(dev.Bars) > a.cfg.MaxBarsPerDevice {
		return Device{}, ErrTooManyBars
	}

	bars := append([]Bar(nil), dev.Bars...)
	indices := make(map[int]struct{}, len(bars))
	for _, bar := range bars {
		if bar.Index < 0 || !isPowerOfTwo(bar.Size) || (bar.Width != 32 && bar.Width != 64) {
			return Device{}, ErrBadBar
		}
		if bar.Width == 32 && bar.Size > 1<<32 {
			return Device{}, ErrBadBar
		}
		if _, ok := indices[bar.Index]; ok {
			return Device{}, ErrBadBar
		}
		indices[bar.Index] = struct{}{}
	}
	sort.Slice(bars, func(i, j int) bool { return bars[i].Index < bars[j].Index })
	dev.Bars = bars
	return dev, nil
}

func (a *PciBarAllocator) allocateLocked(rec *deviceRecord) (Assignment, error) {
	bus := rec.def.Bus
	byKind := a.windows[bus]
	if len(byKind) == 0 {
		return Assignment{}, ErrNoWindow
	}
	for _, bar := range rec.def.Bars {
		if _, ok := byKind[barWindowKind(bar)]; !ok {
			return Assignment{}, ErrNoWindow
		}
	}

	var occupied []interval
	for _, other := range a.devices {
		if other.def.Bus != bus || other.assignment == nil {
			continue
		}
		for _, placement := range other.assignment.Bars {
			occupied = append(occupied, interval{
				start: placement.Address,
				end:   placement.Address + placement.Size,
			})
		}
	}

	placements := make([]BarPlacement, 0, len(rec.def.Bars))
	cursors := make(map[string]uint64)
	for _, bar := range rec.def.Bars {
		kind := barWindowKind(bar)
		window := byKind[kind]
		start, ok := cursors[kind]
		if !ok {
			start = window.Start
		}
		address, ok := firstFit(window, start, bar.Size, occupied)
		if !ok {
			return Assignment{}, ErrNoSpace
		}
		placements = append(placements, BarPlacement{
			Index:   bar.Index,
			Address: address,
			Size:    bar.Size,
			Kind:    kind,
		})
		cursors[kind] = address + bar.Size
		occupied = append(occupied, interval{start: address, end: address + bar.Size})
	}
	return Assignment{DeviceID: rec.def.ID, Bus: bus, Bars: placements}, nil
}

func (a *PciBarAllocator) windowCountLocked() int {
	total := 0
	for _, byKind := range a.windows {
		total += len(byKind)
	}
	return total
}

func validWindowKind(kind string) bool {
	switch kind {
	case Window32, Window64, Window32Pref, Window64Pref:
		return true
	default:
		return false
	}
}

func barWindowKind(bar Bar) string {
	if bar.Width == 64 {
		if bar.Prefetch {
			return Window64Pref
		}
		return Window64
	}
	if bar.Prefetch {
		return Window32Pref
	}
	return Window32
}

func isPowerOfTwo(value uint64) bool {
	return value != 0 && value&(value-1) == 0
}

func rangesOverlap(leftStart, leftSize, rightStart, rightSize uint64) bool {
	return leftStart < rightStart+rightSize && rightStart < leftStart+leftSize
}

func intervalsOverlap(left, right interval) bool {
	return left.start < right.end && right.start < left.end
}

func firstFit(window Window, start, size uint64, occupied []interval) (uint64, bool) {
	windowEnd := window.Start + window.Size
	cursor := start
	if cursor < window.Start {
		cursor = window.Start
	}

	used := append([]interval(nil), occupied...)
	sort.Slice(used, func(i, j int) bool {
		if used[i].start != used[j].start {
			return used[i].start < used[j].start
		}
		return used[i].end < used[j].end
	})

	for _, block := range used {
		if block.end <= cursor {
			continue
		}
		if block.start >= windowEnd {
			break
		}
		if cursor < block.start && size <= block.start-cursor {
			return cursor, true
		}
		if block.end > cursor {
			cursor = alignUp(block.end, size)
		}
		if cursor > windowEnd || size > windowEnd-cursor {
			return 0, false
		}
	}
	if cursor <= windowEnd && size <= windowEnd-cursor {
		return cursor, true
	}
	return 0, false
}

func alignUp(value, alignment uint64) uint64 {
	if alignment <= 1 {
		return value
	}
	remainder := value % alignment
	if remainder == 0 {
		return value
	}
	increment := alignment - remainder
	if value > ^uint64(0)-increment {
		return ^uint64(0)
	}
	return value + increment
}

func cloneAssignment(assignment Assignment) Assignment {
	clone := assignment
	clone.Bars = append([]BarPlacement(nil), assignment.Bars...)
	return clone
}
