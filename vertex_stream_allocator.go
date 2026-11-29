package task

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"sort"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig   = errors.New("invalid allocator configuration")
	ErrReserveTooLarge = errors.New("reservation exceeds one quarter of a block")
	ErrOutOfCapacity   = errors.New("no block can satisfy the reservation")
	ErrFrameBudget     = errors.New("per-frame reservation budget exceeded")
	ErrUnknownHandle   = errors.New("allocation handle was never issued")
	ErrStaleHandle     = errors.New("allocation handle is no longer live")
	ErrBlockMismatch   = errors.New("allocation handle names another block")
	ErrFrameRegression = errors.New("frame number went backwards")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// Allocation is one sub-allocated interval inside a stream block.
type Allocation struct {
	Block  int
	Offset int64
	Size   int64
	Frame  uint64
	Gen    uint64
}

// Binding is the resolved placement handed to the vertex fetch stage.
type Binding struct {
	Block  int
	Offset int64
	Size   int64
}

// CapacityInfo reports the static and current byte budgets.
type CapacityInfo struct {
	Blocks     int
	BlockSize  int64
	TotalBytes int64
	UsedBytes  int64
	FreeBytes  int64
}

// AllocatorStats summarises allocation and reclamation counters.
type AllocatorStats struct {
	Frame              uint64
	Allocations        int
	Retired            int
	Reclaimed          int
	FragmentationBytes int64
}

type allocationState uint8

const (
	allocationLive allocationState = iota
	allocationRetired
	allocationStale
)

type allocationRecord struct {
	handle       Allocation
	state        allocationState
	retiredFrame uint64
}

type streamBlock struct {
	intervals []*allocationRecord
}

// VertexStreamAllocator sub-allocates per-frame vertex and index streams from
// a fixed set of equally sized blocks and reclaims them behind frame fences.
type VertexStreamAllocator struct {
	mu sync.Mutex

	blockSize   int64
	blockCount  int
	alignment   int64
	maxReserve  int64
	frameBudget int64
	totalBytes  int64

	frame        uint64
	frameUsed    int64
	cursorBlock  int
	cursorOffset int64

	nextGen     uint64
	allocations int
	retired     int
	reclaimed   int
	usedBytes   int64

	blocks  []streamBlock
	handles map[Allocation]*allocationRecord
}

// NewVertexStreamAllocator builds an allocator over blockCount fixed blocks.
func NewVertexStreamAllocator(blockSize int64, blockCount int, alignment int64) (*VertexStreamAllocator, error) {
	totalBytes, err := checkedConfig(blockSize, blockCount, alignment)
	if err != nil {
		return nil, err
	}

	return &VertexStreamAllocator{
		blockSize:   blockSize,
		blockCount:  blockCount,
		alignment:   alignment,
		maxReserve:  blockSize / 4,
		frameBudget: blockSize / 2,
		totalBytes:  totalBytes,
		nextGen:     1,
		blocks:      make([]streamBlock, blockCount),
		handles:     make(map[Allocation]*allocationRecord),
	}, nil
}

// Reserve carves an aligned interval out of the stream blocks.
func (a *VertexStreamAllocator) Reserve(size int64) (Allocation, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if size <= 0 || size > a.maxReserve {
		return Allocation{}, false, ErrReserveTooLarge
	}
	if a.frameUsed > a.frameBudget-size {
		return Allocation{}, false, ErrFrameBudget
	}

	block, offset, ok := a.findHoleLocked(size)
	if !ok {
		return Allocation{}, false, ErrOutOfCapacity
	}
	if a.crossesRetiredLocked(block, offset) {
		return Allocation{}, false, ErrOutOfCapacity
	}

	handle := Allocation{
		Block:  block,
		Offset: offset,
		Size:   size,
		Frame:  a.frame,
		Gen:    a.nextGen,
	}
	a.nextGen++

	record := &allocationRecord{handle: handle, state: allocationLive}
	a.insertIntervalLocked(block, record)
	a.handles[handle] = record
	a.allocations++
	a.usedBytes += size
	a.frameUsed += size
	a.advanceCursorLocked(block, offset+size)

	return handle, a.fragmentationLocked() > 0, nil
}

// Bind resolves a live allocation to its block and byte offset.
func (a *VertexStreamAllocator) Bind(handle Allocation) (Binding, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if handle.Block < 0 || handle.Block >= a.blockCount {
		return Binding{}, ErrBlockMismatch
	}
	record, ok := a.handles[handle]
	if !ok {
		return Binding{}, ErrUnknownHandle
	}
	if record.state == allocationStale {
		return Binding{}, ErrStaleHandle
	}

	return Binding{
		Block:  record.handle.Block,
		Offset: record.handle.Offset,
		Size:   record.handle.Size,
	}, nil
}

// CommitFrame closes the current frame and returns the new frame number.
func (a *VertexStreamAllocator) CommitFrame() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.frame++
	a.frameUsed = 0
	return a.frame
}

// BeginFrame jumps to an explicit frame number.
func (a *VertexStreamAllocator) BeginFrame(frame uint64) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if frame < a.frame {
		return ErrFrameRegression
	}
	if frame > a.frame {
		a.frame = frame
		a.frameUsed = 0
	}
	return nil
}

// Release retires an allocation at the current frame.
func (a *VertexStreamAllocator) Release(handle Allocation) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if handle.Block < 0 || handle.Block >= a.blockCount {
		return ErrBlockMismatch
	}
	record, ok := a.handles[handle]
	if !ok {
		return ErrUnknownHandle
	}
	if record.state != allocationLive {
		return ErrStaleHandle
	}

	record.state = allocationRetired
	record.retiredFrame = a.frame
	a.retired++
	return nil
}

// FenceRetired reclaims every interval retired strictly before frame.
func (a *VertexStreamAllocator) FenceRetired(frame uint64) int {
	a.mu.Lock()
	defer a.mu.Unlock()

	reclaimed := 0
	for blockIndex := range a.blocks {
		intervals := a.blocks[blockIndex].intervals
		kept := intervals[:0]
		for _, record := range intervals {
			if record.state == allocationRetired && record.retiredFrame < frame {
				record.state = allocationStale
				a.retired--
				a.reclaimed++
				a.usedBytes -= record.handle.Size
				reclaimed++
				continue
			}
			kept = append(kept, record)
		}
		for i := len(kept); i < len(intervals); i++ {
			intervals[i] = nil
		}
		a.blocks[blockIndex].intervals = kept
	}
	return reclaimed
}

// Capacity returns the current byte budget.
func (a *VertexStreamAllocator) Capacity() CapacityInfo {
	a.mu.Lock()
	defer a.mu.Unlock()

	return CapacityInfo{
		Blocks:     a.blockCount,
		BlockSize:  a.blockSize,
		TotalBytes: a.totalBytes,
		UsedBytes:  a.usedBytes,
		FreeBytes:  a.totalBytes - a.usedBytes,
	}
}

// Stats returns the allocator counters.
func (a *VertexStreamAllocator) Stats() AllocatorStats {
	a.mu.Lock()
	defer a.mu.Unlock()

	return AllocatorStats{
		Frame:              a.frame,
		Allocations:        a.allocations,
		Retired:            a.retired,
		Reclaimed:          a.reclaimed,
		FragmentationBytes: a.fragmentationLocked(),
	}
}

func (a *VertexStreamAllocator) findHoleLocked(size int64) (int, int64, bool) {
	for blockIndex := 0; blockIndex < a.blockCount; blockIndex++ {
		intervals := a.blocks[blockIndex].intervals
		var cursor int64
		for _, record := range intervals {
			if record.handle.Offset > cursor {
				if offset, ok := fitInGap(cursor, record.handle.Offset, size, a.alignment); ok {
					return blockIndex, offset, true
				}
			}
			end := record.handle.Offset + record.handle.Size
			if end > cursor {
				cursor = end
			}
		}
		if offset, ok := fitInGap(cursor, a.blockSize, size, a.alignment); ok {
			return blockIndex, offset, true
		}
	}
	return 0, 0, false
}

func (a *VertexStreamAllocator) advanceCursorLocked(block int, end int64) {
	if end >= a.blockSize {
		a.cursorBlock = (block + 1) % a.blockCount
		a.cursorOffset = 0
		return
	}
	a.cursorBlock = block
	a.cursorOffset = end
}

func (a *VertexStreamAllocator) crossesRetiredLocked(targetBlock int, targetOffset int64) bool {
	cursorPosition := int64(a.cursorBlock)*a.blockSize + a.cursorOffset
	targetPosition := int64(targetBlock)*a.blockSize + targetOffset
	if cursorPosition == targetPosition {
		return false
	}
	for blockIndex := range a.blocks {
		blockPosition := int64(blockIndex) * a.blockSize
		for _, record := range a.blocks[blockIndex].intervals {
			if record.state != allocationRetired {
				continue
			}
			position := blockPosition + record.handle.Offset
			if targetPosition > cursorPosition {
				if position >= cursorPosition && position < targetPosition {
					return true
				}
			} else if position >= cursorPosition || position < targetPosition {
				return true
			}
		}
	}
	return false
}

func fitInGap(start, end, size, alignment int64) (int64, bool) {
	if start < 0 || end < start || size <= 0 || alignment <= 0 {
		return 0, false
	}
	offset := alignUp(start, alignment)
	if offset > end || size > end-offset {
		return 0, false
	}
	return offset, true
}

func alignUp(value, alignment int64) int64 {
	remainder := value % alignment
	if remainder == 0 {
		return value
	}
	return value + alignment - remainder
}

func (a *VertexStreamAllocator) insertIntervalLocked(block int, record *allocationRecord) {
	intervals := a.blocks[block].intervals
	index := sort.Search(len(intervals), func(i int) bool {
		return intervals[i].handle.Offset >= record.handle.Offset
	})
	intervals = append(intervals, nil)
	copy(intervals[index+1:], intervals[index:])
	intervals[index] = record
	a.blocks[block].intervals = intervals
}

func (a *VertexStreamAllocator) fragmentationLocked() int64 {
	var fragmentation int64
	for _, block := range a.blocks {
		var cursor int64
		for _, record := range block.intervals {
			if record.handle.Offset > cursor {
				fragmentation += alignmentWaste(cursor, record.handle.Offset, a.alignment)
			}
			end := record.handle.Offset + record.handle.Size
			if end > cursor {
				cursor = end
			}
		}
		if cursor < a.blockSize {
			fragmentation += alignmentWaste(cursor, a.blockSize, a.alignment)
		}
	}
	return fragmentation
}

func alignmentWaste(start, end, alignment int64) int64 {
	if start >= end {
		return 0
	}
	offset := alignUp(start, alignment)
	if offset >= end {
		return end - start
	}
	return offset - start
}

func checkedConfig(blockSize int64, blockCount int, alignment int64) (int64, error) {
	if blockSize <= 0 || blockCount <= 0 || alignment <= 0 || blockSize%alignment != 0 {
		return 0, ErrInvalidConfig
	}
	const maxInt64 = int64(1<<63 - 1)
	if blockSize > maxInt64/int64(blockCount) {
		return 0, ErrInvalidConfig
	}
	return blockSize * int64(blockCount), nil
}

const (
	snapshotMagic      = "VSALLOC1"
	snapshotVersion    = uint32(1)
	snapshotHeaderSize = 24
	snapshotBodyHeader = 88
	snapshotRecordSize = 49
)

// Snapshot serialises blocks, live allocations, retired intervals and frame.
func (a *VertexStreamAllocator) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	records := make([]*allocationRecord, 0, len(a.handles))
	for _, record := range a.handles {
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].handle.Gen != records[j].handle.Gen {
			return records[i].handle.Gen < records[j].handle.Gen
		}
		return records[i].handle.Block < records[j].handle.Block
	})

	body := make([]byte, 0, snapshotBodyHeader+snapshotRecordSize*len(records))
	body = appendUint64(body, uint64(a.blockSize))
	body = appendUint64(body, uint64(a.blockCount))
	body = appendUint64(body, uint64(a.alignment))
	body = appendUint64(body, a.frame)
	body = appendUint64(body, uint64(a.frameUsed))
	body = appendUint64(body, a.nextGen)
	body = appendUint64(body, uint64(a.allocations))
	body = appendUint64(body, uint64(a.reclaimed))
	body = appendUint64(body, uint64(len(records)))
	body = appendUint64(body, uint64(a.cursorBlock))
	body = appendUint64(body, uint64(a.cursorOffset))
	for _, record := range records {
		body = appendUint64(body, uint64(record.handle.Block))
		body = appendUint64(body, uint64(record.handle.Offset))
		body = appendUint64(body, uint64(record.handle.Size))
		body = appendUint64(body, record.handle.Frame)
		body = appendUint64(body, record.handle.Gen)
		body = append(body, byte(record.state))
		body = appendUint64(body, record.retiredFrame)
	}

	payload := make([]byte, snapshotHeaderSize, snapshotHeaderSize+len(body))
	copy(payload[:len(snapshotMagic)], snapshotMagic)
	binary.LittleEndian.PutUint32(payload[8:12], snapshotVersion)
	binary.LittleEndian.PutUint64(payload[12:20], uint64(len(body)))
	binary.LittleEndian.PutUint32(payload[20:24], crc32.ChecksumIEEE(body))
	payload = append(payload, body...)
	return payload, nil
}

// Restore replaces the allocator state from a snapshot payload.
func (a *VertexStreamAllocator) Restore(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	state, err := a.decodeSnapshotLocked(data)
	if err != nil {
		return err
	}

	a.frame = state.frame
	a.frameUsed = state.frameUsed
	a.nextGen = state.nextGen
	a.allocations = state.allocations
	a.retired = state.retired
	a.reclaimed = state.reclaimed
	a.usedBytes = state.usedBytes
	a.cursorBlock = state.cursorBlock
	a.cursorOffset = state.cursorOffset
	a.blocks = state.blocks
	a.handles = state.handles
	return nil
}

type decodedSnapshot struct {
	frame        uint64
	frameUsed    int64
	nextGen      uint64
	allocations  int
	retired      int
	reclaimed    int
	usedBytes    int64
	cursorBlock  int
	cursorOffset int64
	blocks       []streamBlock
	handles      map[Allocation]*allocationRecord
}

func (a *VertexStreamAllocator) decodeSnapshotLocked(data []byte) (*decodedSnapshot, error) {
	if len(data) < snapshotHeaderSize {
		return nil, ErrBadSnapshot
	}
	if string(data[:len(snapshotMagic)]) != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	if binary.LittleEndian.Uint32(data[8:12]) != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	bodyLength := binary.LittleEndian.Uint64(data[12:20])
	if bodyLength != uint64(len(data)-snapshotHeaderSize) {
		return nil, ErrBadSnapshot
	}
	body := data[snapshotHeaderSize:]
	if binary.LittleEndian.Uint32(data[20:24]) != crc32.ChecksumIEEE(body) {
		return nil, ErrBadSnapshot
	}
	if len(body) < snapshotBodyHeader {
		return nil, ErrBadSnapshot
	}

	reader := snapshotReader{data: body}
	blockSize := reader.uint64()
	blockCountValue := reader.uint64()
	alignment := reader.uint64()
	frame := reader.uint64()
	frameUsedValue := reader.uint64()
	nextGen := reader.uint64()
	allocationsValue := reader.uint64()
	reclaimedValue := reader.uint64()
	recordCount := reader.uint64()
	cursorBlockValue := reader.uint64()
	cursorOffsetValue := reader.uint64()
	if reader.bad {
		return nil, ErrBadSnapshot
	}

	maxInt := uint64(^uint(0) >> 1)
	if blockCountValue == 0 || blockCountValue > maxInt {
		return nil, ErrBadSnapshot
	}
	blockCount := int(blockCountValue)
	if uint64(a.blockSize) != blockSize || a.blockCount != blockCount || uint64(a.alignment) != alignment {
		return nil, ErrBadSnapshot
	}
	if frameUsedValue > uint64(^uint64(0)>>1) || allocationsValue > maxInt || reclaimedValue > maxInt {
		return nil, ErrBadSnapshot
	}
	if cursorBlockValue >= blockCountValue || cursorOffsetValue >= uint64(a.blockSize) {
		return nil, ErrBadSnapshot
	}
	frameUsed := int64(frameUsedValue)
	allocations := int(allocationsValue)
	reclaimed := int(reclaimedValue)
	cursorBlock := int(cursorBlockValue)
	cursorOffset := int64(cursorOffsetValue)

	remaining := len(body) - reader.offset
	if recordCount > uint64(remaining/snapshotRecordSize) {
		return nil, ErrBadSnapshot
	}
	if recordCount != allocationsValue {
		return nil, ErrBadSnapshot
	}

	handles := make(map[Allocation]*allocationRecord, int(recordCount))
	blocks := make([]streamBlock, blockCount)
	seenGenerations := make(map[uint64]struct{}, int(recordCount))
	var retiredCount int
	var staleCount int
	var usedBytes int64
	var maxGeneration uint64
	var computedFrameUsed int64

	for i := uint64(0); i < recordCount; i++ {
		blockValue := reader.uint64()
		offsetValue := reader.uint64()
		sizeValue := reader.uint64()
		handleFrame := reader.uint64()
		generation := reader.uint64()
		stateValue := reader.byte()
		retiredFrame := reader.uint64()
		if reader.bad {
			return nil, ErrBadSnapshot
		}
		if blockValue >= blockCountValue || offsetValue >= uint64(a.blockSize) || sizeValue == 0 || sizeValue > uint64(a.maxReserve) || sizeValue > uint64(a.blockSize)-offsetValue {
			return nil, ErrBadSnapshot
		}
		if generation == 0 || handleFrame > frame {
			return nil, ErrBadSnapshot
		}
		if offsetValue%uint64(a.alignment) != 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := seenGenerations[generation]; exists {
			return nil, ErrBadSnapshot
		}
		seenGenerations[generation] = struct{}{}
		if generation > maxGeneration {
			maxGeneration = generation
		}
		if stateValue > byte(allocationStale) {
			return nil, ErrBadSnapshot
		}

		handle := Allocation{
			Block:  int(blockValue),
			Offset: int64(offsetValue),
			Size:   int64(sizeValue),
			Frame:  handleFrame,
			Gen:    generation,
		}
		record := &allocationRecord{handle: handle, state: allocationState(stateValue), retiredFrame: retiredFrame}
		if _, exists := handles[handle]; exists {
			return nil, ErrBadSnapshot
		}
		handles[handle] = record
		if handle.Frame == frame {
			computedFrameUsed += handle.Size
		}

		switch record.state {
		case allocationLive:
			if retiredFrame != 0 {
				return nil, ErrBadSnapshot
			}
			usedBytes += handle.Size
			blocks[handle.Block].intervals = append(blocks[handle.Block].intervals, record)
		case allocationRetired:
			if retiredFrame > frame || retiredFrame < handle.Frame {
				return nil, ErrBadSnapshot
			}
			retiredCount++
			usedBytes += handle.Size
			blocks[handle.Block].intervals = append(blocks[handle.Block].intervals, record)
		case allocationStale:
			staleCount++
		}
	}
	if reader.offset != len(body) {
		return nil, ErrBadSnapshot
	}
	if staleCount != reclaimed || frameUsed != computedFrameUsed || frameUsed < 0 || frameUsed > a.frameBudget {
		return nil, ErrBadSnapshot
	}
	if maxGeneration == ^uint64(0) || nextGen <= maxGeneration {
		return nil, ErrBadSnapshot
	}

	for blockIndex := range blocks {
		intervals := blocks[blockIndex].intervals
		sort.Slice(intervals, func(i, j int) bool {
			return intervals[i].handle.Offset < intervals[j].handle.Offset
		})
		var cursor int64
		for _, record := range intervals {
			if record.handle.Offset < cursor || record.handle.Offset+record.handle.Size > a.blockSize {
				return nil, ErrBadSnapshot
			}
			cursor = record.handle.Offset + record.handle.Size
		}
	}
	if usedBytes < 0 || usedBytes > a.totalBytes {
		return nil, ErrBadSnapshot
	}

	return &decodedSnapshot{
		frame:        frame,
		frameUsed:    frameUsed,
		nextGen:      nextGen,
		allocations:  allocations,
		retired:      retiredCount,
		reclaimed:    reclaimed,
		usedBytes:    usedBytes,
		cursorBlock:  cursorBlock,
		cursorOffset: cursorOffset,
		blocks:       blocks,
		handles:      handles,
	}, nil
}

type snapshotReader struct {
	data   []byte
	offset int
	bad    bool
}

func (r *snapshotReader) uint64() uint64 {
	if r.bad || len(r.data)-r.offset < 8 {
		r.bad = true
		return 0
	}
	value := binary.LittleEndian.Uint64(r.data[r.offset : r.offset+8])
	r.offset += 8
	return value
}

func (r *snapshotReader) byte() byte {
	if r.bad || len(r.data)-r.offset < 1 {
		r.bad = true
		return 0
	}
	value := r.data[r.offset]
	r.offset++
	return value
}

func appendUint64(dst []byte, value uint64) []byte {
	var encoded [8]byte
	binary.LittleEndian.PutUint64(encoded[:], value)
	return append(dst, encoded[:]...)
}
