package task

import "errors"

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

// VertexStreamAllocator sub-allocates per-frame vertex and index streams from
// a fixed set of equally sized blocks and reclaims them behind frame fences.
type VertexStreamAllocator struct {
	blockSize  int64
	blockCount int
	alignment  int64
}

// NewVertexStreamAllocator builds an allocator over blockCount fixed blocks.
func NewVertexStreamAllocator(blockSize int64, blockCount int, alignment int64) (*VertexStreamAllocator, error) {
	return nil, errNotImplemented
}

// Reserve carves an aligned interval out of the stream blocks.
func (a *VertexStreamAllocator) Reserve(size int64) (Allocation, bool, error) {
	return Allocation{}, false, errNotImplemented
}

// Bind resolves a live allocation to its block and byte offset.
func (a *VertexStreamAllocator) Bind(handle Allocation) (Binding, error) {
	return Binding{}, errNotImplemented
}

// CommitFrame closes the current frame and returns the new frame number.
func (a *VertexStreamAllocator) CommitFrame() uint64 {
	return 0
}

// BeginFrame jumps to an explicit frame number.
func (a *VertexStreamAllocator) BeginFrame(frame uint64) error {
	return errNotImplemented
}

// Release retires an allocation at the current frame.
func (a *VertexStreamAllocator) Release(handle Allocation) error {
	return errNotImplemented
}

// FenceRetired reclaims every interval retired at or before frame.
func (a *VertexStreamAllocator) FenceRetired(frame uint64) int {
	return 0
}

// Capacity returns the current byte budget.
func (a *VertexStreamAllocator) Capacity() CapacityInfo {
	return CapacityInfo{}
}

// Stats returns the allocator counters.
func (a *VertexStreamAllocator) Stats() AllocatorStats {
	return AllocatorStats{}
}

// Snapshot serialises blocks, live allocations, retired intervals and frame.
func (a *VertexStreamAllocator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the allocator state from a snapshot payload.
func (a *VertexStreamAllocator) Restore(data []byte) error {
	return errNotImplemented
}
