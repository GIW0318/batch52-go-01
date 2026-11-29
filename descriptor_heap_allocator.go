package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// DescriptorHeapAllocator hands out generation-checked descriptors from a
// paged heap and reclaims them two frames behind the release.
type DescriptorHeapAllocator struct {
	pageCount    int
	slotsPerPage int
}

// NewDescriptorHeapAllocator builds a heap of pageCount pages with a fixed
// number of slots per page.
func NewDescriptorHeapAllocator(pageCount, slotsPerPage int) (*DescriptorHeapAllocator, error) {
	return nil, errNotImplemented
}

// Alloc reserves one slot and returns its generation-checked handle.
func (h *DescriptorHeapAllocator) Alloc(kind DescriptorType) (Handle, error) {
	return Handle{}, errNotImplemented
}

// Free retires one handle at the current frame.
func (h *DescriptorHeapAllocator) Free(handle Handle) error {
	return errNotImplemented
}

// Resolve maps a live handle back to its current page and slot.
func (h *DescriptorHeapAllocator) Resolve(handle Handle) (Descriptor, error) {
	return Descriptor{}, errNotImplemented
}

// AllocTable reserves one contiguous descriptor table.
func (h *DescriptorHeapAllocator) AllocTable(kind DescriptorType, count int) (TableHandle, error) {
	return TableHandle{}, errNotImplemented
}

// FreeTable retires one descriptor table at the current frame.
func (h *DescriptorHeapAllocator) FreeTable(table TableHandle) error {
	return errNotImplemented
}

// BeginFrame advances the frame counter and reclaims expired intervals.
func (h *DescriptorHeapAllocator) BeginFrame(frame uint64) error {
	return errNotImplemented
}

// Migrate compacts live descriptors into lower slots without changing handles.
func (h *DescriptorHeapAllocator) Migrate() (int, error) {
	return 0, errNotImplemented
}

// Stats returns heap occupancy and housekeeping counters.
func (h *DescriptorHeapAllocator) Stats() HeapStats {
	return HeapStats{}
}

// Snapshot serialises slots, handle entries, generations and pending frees.
func (h *DescriptorHeapAllocator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the heap state from a snapshot payload.
func (h *DescriptorHeapAllocator) Restore(data []byte) error {
	return errNotImplemented
}
