package task

import (
	"errors"
	"sync"
)

const (
	// MinPrecision and MaxPrecision bound the register count 2^precision.
	MinPrecision uint8 = 4
	MaxPrecision uint8 = 16

	// MaxKeyBytes caps a single added key.
	MaxKeyBytes = 1024

	// MaxEncodedBytes caps any encoded or snapshotted payload.
	MaxEncodedBytes = 1 << 17
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidPrecision  = errors.New("precision out of range")
	ErrKeyTooLong        = errors.New("key exceeds maximum length")
	ErrNilSketch         = errors.New("nil sketch")
	ErrSelfMerge         = errors.New("cannot merge a sketch into itself")
	ErrPrecisionMismatch = errors.New("sketch precision mismatch")
	ErrInvalidDowngrade  = errors.New("downgrade target must be lower than current precision")
	ErrBadSketch         = errors.New("malformed sketch payload")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
	ErrEncodeTooLarge    = errors.New("encoded sketch exceeds maximum size")
)

// Stats is a read only view of one sketch.
type Stats struct {
	Precision uint8
	Registers int
	NonZero   int
	Sparse    bool
	Entries   int
	Adds      uint64
	Merges    uint64
	Resets    uint64
}

// HllRegisterUnion is a mergeable cardinality sketch.
type HllRegisterUnion struct {
	mu sync.Mutex

	precision uint8
	registers int
	sparseCap int

	dense   []uint8
	sparse  map[uint32]uint8
	isDense bool

	adds   uint64
	merges uint64
	resets uint64
}

// New returns an empty sketch with 2^precision registers.
func New(precision uint8) (*HllRegisterUnion, error) {
	return nil, errNotImplemented
}

// Precision reports the current precision.
func (u *HllRegisterUnion) Precision() uint8 {
	return 0
}

// Dense reports whether the sketch currently uses the dense register array.
func (u *HllRegisterUnion) Dense() bool {
	return false
}

// Add folds one key into the sketch.
func (u *HllRegisterUnion) Add(key string) error {
	return errNotImplemented
}

// Merge folds another sketch of identical precision into this one.
func (u *HllRegisterUnion) Merge(other *HllRegisterUnion) error {
	return errNotImplemented
}

// Estimate returns the rounded cardinality and the relative standard error.
func (u *HllRegisterUnion) Estimate() (uint64, float64) {
	return 0, 0
}

// Encode serialises the sketch into a deterministic byte payload.
func (u *HllRegisterUnion) Encode() ([]byte, error) {
	return nil, errNotImplemented
}

// Decode replaces the sketch state with a previously encoded payload.
func (u *HllRegisterUnion) Decode(payload []byte) error {
	return errNotImplemented
}

// Downgrade folds the sketch to a coarser precision in place.
func (u *HllRegisterUnion) Downgrade(p uint8) error {
	return errNotImplemented
}

// Reset empties the registers without changing the representation mode.
func (u *HllRegisterUnion) Reset() error {
	return errNotImplemented
}

// Stats returns a snapshot of the sketch counters.
func (u *HllRegisterUnion) Stats() Stats {
	return Stats{}
}

// Snapshot serialises the whole sketch for restart recovery.
func (u *HllRegisterUnion) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole sketch from a snapshot payload.
func (u *HllRegisterUnion) Restore(payload []byte) error {
	return errNotImplemented
}
