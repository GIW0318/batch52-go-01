package task

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"math"
	"math/bits"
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

const (
	sketchMagic   uint32 = 0x484c4c31 // HLL1
	snapshotMagic uint32 = 0x484c4c32 // HLL2
	formatVersion byte   = 1

	payloadHeaderSize = 12
	payloadCRCSize    = 4
	snapshotCountSize = 24
)

type sketchView struct {
	precision uint8
	dense     bool
	registers []uint8
	sparse    map[uint32]uint8
}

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
	if precision < MinPrecision || precision > MaxPrecision {
		return nil, ErrInvalidPrecision
	}

	registers := registerCount(precision)
	return &HllRegisterUnion{
		precision: precision,
		registers: registers,
		sparseCap: sparseCapacity(registers),
		sparse:    make(map[uint32]uint8),
	}, nil
}

// Precision reports the current precision.
func (u *HllRegisterUnion) Precision() uint8 {
	if u == nil {
		return 0
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.precision
}

// Dense reports whether the sketch currently uses the dense register array.
func (u *HllRegisterUnion) Dense() bool {
	if u == nil {
		return false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.isDense
}

// Add folds one key into the sketch.
func (u *HllRegisterUnion) Add(key string) error {
	if u == nil {
		return ErrNilSketch
	}
	if len(key) > MaxKeyBytes {
		return ErrKeyTooLong
	}

	u.mu.Lock()
	defer u.mu.Unlock()
	index, rank := registerFor(key, u.precision)

	if u.isDense {
		if rank > u.dense[index] {
			u.dense[index] = rank
		}
	} else {
		if u.sparse == nil {
			u.sparse = make(map[uint32]uint8)
		}
		if rank > u.sparse[index] {
			u.sparse[index] = rank
		}
		if len(u.sparse) >= u.sparseCap {
			u.toDenseLocked()
		}
	}
	u.adds++
	return nil
}

// Merge folds another sketch of identical precision into this one.
func (u *HllRegisterUnion) Merge(other *HllRegisterUnion) error {
	if u == nil || other == nil {
		return ErrNilSketch
	}
	if u == other {
		return ErrSelfMerge
	}

	// Take one atomic view of the source before touching the destination. This
	// avoids cross-lock deadlocks while keeping the source immutable as far as
	// the merge is concerned.
	source := other.view()

	u.mu.Lock()
	defer u.mu.Unlock()
	if u.precision != source.precision {
		return ErrPrecisionMismatch
	}

	if u.isDense {
		if source.dense {
			for i, rank := range source.registers {
				if rank > u.dense[i] {
					u.dense[i] = rank
				}
			}
		} else {
			for index, rank := range source.sparse {
				if rank > u.dense[index] {
					u.dense[index] = rank
				}
			}
		}
	} else {
		if u.sparse == nil {
			u.sparse = make(map[uint32]uint8)
		}
		if source.dense {
			for index, rank := range source.registers {
				if rank == 0 {
					continue
				}
				if rank > u.sparse[uint32(index)] {
					u.sparse[uint32(index)] = rank
				}
			}
		} else {
			for index, rank := range source.sparse {
				if rank > u.sparse[index] {
					u.sparse[index] = rank
				}
			}
		}
		if len(u.sparse) >= u.sparseCap {
			u.toDenseLocked()
		}
	}

	u.merges++
	return nil
}

// Estimate returns the rounded cardinality and the relative standard error.
func (u *HllRegisterUnion) Estimate() (uint64, float64) {
	if u == nil {
		return 0, 0
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.estimateLocked()
}

// Encode serialises the sketch into a deterministic byte payload.
func (u *HllRegisterUnion) Encode() ([]byte, error) {
	if u == nil {
		return nil, ErrNilSketch
	}
	u.mu.Lock()
	defer u.mu.Unlock()

	total := payloadHeaderSize + u.registers + payloadCRCSize
	if total > MaxEncodedBytes {
		return nil, ErrEncodeTooLarge
	}

	payload := make([]byte, total)
	binary.BigEndian.PutUint32(payload[0:4], sketchMagic)
	payload[4] = formatVersion
	payload[5] = u.precision
	payload[6] = 0
	payload[7] = 0
	binary.BigEndian.PutUint32(payload[8:12], uint32(u.registers))
	u.writeRegistersLocked(payload[payloadHeaderSize : payloadHeaderSize+u.registers])
	binary.BigEndian.PutUint32(payload[total-payloadCRCSize:], crc32.ChecksumIEEE(payload[:total-payloadCRCSize]))
	return payload, nil
}

// Decode replaces the sketch state with a previously encoded payload.
func (u *HllRegisterUnion) Decode(payload []byte) error {
	if u == nil {
		return ErrNilSketch
	}
	u.mu.Lock()
	defer u.mu.Unlock()

	precision, registers, err := decodeSketchPayload(payload)
	if err != nil {
		return err
	}
	if precision != u.precision {
		return ErrPrecisionMismatch
	}

	// Counters are not part of the register-only encoded payload. Keep them so
	// Decode has the same observable accounting as the destination before it.
	u.installRegistersLocked(registers)
	return nil
}

// Downgrade folds the sketch to a coarser precision in place.
func (u *HllRegisterUnion) Downgrade(p uint8) error {
	if u == nil {
		return ErrNilSketch
	}
	if p < MinPrecision || p > MaxPrecision {
		return ErrInvalidPrecision
	}

	u.mu.Lock()
	defer u.mu.Unlock()
	if p >= u.precision {
		return ErrInvalidDowngrade
	}

	delta := int(u.precision - p)
	newCount := registerCount(p)
	newCap := sparseCapacity(newCount)

	if u.isDense {
		newDense := make([]uint8, newCount)
		for index, rank := range u.dense {
			if rank == 0 {
				continue
			}
			newIndex := index >> delta
			newRank := foldRank(rank, delta)
			if newRank > newDense[newIndex] {
				newDense[newIndex] = newRank
			}
		}
		u.precision = p
		u.registers = newCount
		u.sparseCap = newCap
		u.dense = newDense
		u.sparse = nil
		u.isDense = true
		return nil
	}

	newSparse := make(map[uint32]uint8)
	for index, rank := range u.sparse {
		newIndex := uint32(uint64(index) >> uint(delta))
		newRank := foldRank(rank, delta)
		if newRank > newSparse[newIndex] {
			newSparse[newIndex] = newRank
		}
	}

	u.precision = p
	u.registers = newCount
	u.sparseCap = newCap
	u.sparse = newSparse
	u.dense = nil
	u.isDense = false
	if len(u.sparse) >= u.sparseCap {
		u.toDenseLocked()
	}
	return nil
}

// Reset empties the registers without changing the representation mode.
func (u *HllRegisterUnion) Reset() error {
	if u == nil {
		return ErrNilSketch
	}
	u.mu.Lock()
	defer u.mu.Unlock()

	if u.isDense {
		for i := range u.dense {
			u.dense[i] = 0
		}
	} else {
		u.sparse = make(map[uint32]uint8)
	}
	u.resets++
	return nil
}

// Stats returns a snapshot of the sketch counters.
func (u *HllRegisterUnion) Stats() Stats {
	if u == nil {
		return Stats{}
	}
	u.mu.Lock()
	defer u.mu.Unlock()

	nonZero := 0
	entries := 0
	if u.isDense {
		entries = len(u.dense)
		for _, rank := range u.dense {
			if rank != 0 {
				nonZero++
			}
		}
	} else {
		entries = len(u.sparse)
		nonZero = len(u.sparse)
	}

	return Stats{
		Precision: u.precision,
		Registers: u.registers,
		NonZero:   nonZero,
		Sparse:    !u.isDense,
		Entries:   entries,
		Adds:      u.adds,
		Merges:    u.merges,
		Resets:    u.resets,
	}
}

// Snapshot serialises the whole sketch for restart recovery.
func (u *HllRegisterUnion) Snapshot() ([]byte, error) {
	if u == nil {
		return nil, ErrNilSketch
	}
	u.mu.Lock()
	defer u.mu.Unlock()

	total := payloadHeaderSize + snapshotCountSize + u.registers + payloadCRCSize
	if total > MaxEncodedBytes {
		return nil, ErrEncodeTooLarge
	}

	payload := make([]byte, total)
	binary.BigEndian.PutUint32(payload[0:4], snapshotMagic)
	payload[4] = formatVersion
	payload[5] = u.precision
	if u.isDense {
		payload[6] = 1
	}
	payload[7] = 0
	binary.BigEndian.PutUint32(payload[8:12], uint32(u.registers))

	offset := payloadHeaderSize
	binary.BigEndian.PutUint64(payload[offset:offset+8], u.adds)
	binary.BigEndian.PutUint64(payload[offset+8:offset+16], u.merges)
	binary.BigEndian.PutUint64(payload[offset+16:offset+24], u.resets)
	offset += snapshotCountSize
	u.writeRegistersLocked(payload[offset : offset+u.registers])
	binary.BigEndian.PutUint32(payload[total-payloadCRCSize:], crc32.ChecksumIEEE(payload[:total-payloadCRCSize]))
	return payload, nil
}

// Restore replaces the whole sketch from a snapshot payload.
func (u *HllRegisterUnion) Restore(payload []byte) error {
	if u == nil {
		return ErrNilSketch
	}
	u.mu.Lock()
	defer u.mu.Unlock()

	precision, dense, registers, adds, merges, resets, err := decodeSnapshotPayload(payload)
	if err != nil {
		return err
	}

	u.precision = precision
	u.registers = registerCount(precision)
	u.sparseCap = sparseCapacity(u.registers)
	u.adds = adds
	u.merges = merges
	u.resets = resets

	if dense {
		u.dense = registers
		u.sparse = nil
		u.isDense = true
	} else {
		u.dense = nil
		u.sparse = sparseFromDense(registers)
		u.isDense = false
	}
	return nil
}

func registerCount(precision uint8) int {
	return 1 << uint(precision)
}

func sparseCapacity(registers int) int {
	capacity := registers / 8
	if capacity < 8 {
		capacity = 8
	}
	if capacity > registers {
		capacity = registers
	}
	return capacity
}

func maxRegisterRank(precision uint8) uint8 {
	return uint8(64 - int(precision) + 1)
}

func registerFor(key string, precision uint8) (uint32, uint8) {
	hash := hashKey(key)
	index := hash >> (64 - uint(precision))
	remaining := hash << uint(precision)
	rank := uint8(bits.LeadingZeros64(remaining) + 1)
	if maxRank := maxRegisterRank(precision); rank > maxRank {
		rank = maxRank
	}
	return uint32(index), rank
}

func hashKey(key string) uint64 {
	const (
		offset64 = uint64(14695981039346656037)
		prime64  = uint64(1099511628211)
	)
	hash := offset64
	for i := 0; i < len(key); i++ {
		hash ^= uint64(key[i])
		hash *= prime64
	}

	// FNV leaves too much correlation in the high bits for short, similarly
	// shaped keys. Avalanche the final value so both the index and the rank
	// bits are uniformly distributed.
	hash ^= hash >> 33
	hash *= 0xff51afd7ed558ccd
	hash ^= hash >> 33
	hash *= 0xc4ceb9fe1a85ec53
	hash ^= hash >> 33
	return hash
}

func foldRank(rank uint8, delta int) uint8 {
	if int(rank) <= delta {
		return 1
	}
	return rank - uint8(delta)
}

func (u *HllRegisterUnion) toDenseLocked() {
	if u.isDense {
		return
	}
	dense := make([]uint8, u.registers)
	for index, rank := range u.sparse {
		if int(index) < len(dense) {
			dense[index] = rank
		}
	}
	u.dense = dense
	u.sparse = nil
	u.isDense = true
}

func (u *HllRegisterUnion) writeRegistersLocked(dst []byte) {
	if u.isDense {
		copy(dst, u.dense)
		return
	}
	for index, rank := range u.sparse {
		if int(index) < len(dst) {
			dst[index] = rank
		}
	}
}

func (u *HllRegisterUnion) view() sketchView {
	u.mu.Lock()
	defer u.mu.Unlock()

	view := sketchView{
		precision: u.precision,
		dense:     u.isDense,
	}
	if u.isDense {
		view.registers = append([]uint8(nil), u.dense...)
		return view
	}

	view.sparse = make(map[uint32]uint8, len(u.sparse))
	for index, rank := range u.sparse {
		view.sparse[index] = rank
	}
	return view
}

func (u *HllRegisterUnion) estimateLocked() (uint64, float64) {
	m := u.registers
	var counts [65]int
	nonZero := 0
	if u.isDense {
		for _, rank := range u.dense {
			if rank != 0 {
				counts[rank]++
				nonZero++
			}
		}
	} else {
		for _, rank := range u.sparse {
			if rank != 0 {
				counts[rank]++
				nonZero++
			}
		}
	}

	if nonZero == 0 {
		return 0, 0
	}

	// Every zero register contributes 2^-0 = 1 to the harmonic sum. Start
	// from that baseline, then add occupied registers in rank order. Using
	// counts makes the sum independent of map iteration order and of whether
	// the registers are stored sparsely or densely.
	zeros := m - nonZero
	sum := float64(zeros)
	for rank := 1; rank < len(counts); rank++ {
		if counts[rank] != 0 {
			sum += math.Ldexp(float64(counts[rank]), -rank)
		}
	}

	alpha := alphaFor(m)
	estimate := alpha * float64(m) * float64(m) / sum
	if estimate <= 2.5*float64(m) && zeros > 0 {
		linear := float64(m) * math.Log(float64(m)/float64(zeros))
		if linear < estimate {
			estimate = linear
		}
	}

	// HLL's large-range correction keeps the estimator useful when the hash
	// space begins to saturate. It is a no-op for ordinary cardinalities.
	two64 := math.Ldexp(1, 64)
	if estimate > two64/30 {
		if estimate >= two64 {
			estimate = float64(^uint64(0))
		} else {
			estimate = -two64 * math.Log(1-estimate/two64)
		}
	}

	if estimate < 0 {
		estimate = 0
	}
	if estimate > float64(^uint64(0)) {
		estimate = float64(^uint64(0))
	}
	return uint64(math.Round(estimate)), 1.04 / math.Sqrt(float64(m))
}

func alphaFor(m int) float64 {
	switch m {
	case 16:
		return 0.673
	case 32:
		return 0.697
	case 64:
		return 0.709
	default:
		return 0.7213 / (1 + 1.079/float64(m))
	}
}

func decodeSketchPayload(payload []byte) (uint8, []uint8, error) {
	if len(payload) > MaxEncodedBytes || len(payload) < payloadHeaderSize+payloadCRCSize {
		return 0, nil, ErrBadSketch
	}
	if binary.BigEndian.Uint32(payload[0:4]) != sketchMagic ||
		payload[4] != formatVersion ||
		payload[6] != 0 ||
		payload[7] != 0 {
		return 0, nil, ErrBadSketch
	}

	precision := payload[5]
	if precision < MinPrecision || precision > MaxPrecision {
		return 0, nil, ErrBadSketch
	}
	count := int(binary.BigEndian.Uint32(payload[8:12]))
	if count != registerCount(precision) || len(payload) != payloadHeaderSize+count+payloadCRCSize {
		return 0, nil, ErrBadSketch
	}
	if crc32.ChecksumIEEE(payload[:len(payload)-payloadCRCSize]) != binary.BigEndian.Uint32(payload[len(payload)-payloadCRCSize:]) {
		return 0, nil, ErrBadSketch
	}

	registers := append([]uint8(nil), payload[payloadHeaderSize:payloadHeaderSize+count]...)
	maxRank := maxRegisterRank(precision)
	for _, rank := range registers {
		if rank > maxRank {
			return 0, nil, ErrBadSketch
		}
	}
	return precision, registers, nil
}

func decodeSnapshotPayload(payload []byte) (uint8, bool, []uint8, uint64, uint64, uint64, error) {
	if len(payload) > MaxEncodedBytes || len(payload) < payloadHeaderSize+snapshotCountSize+payloadCRCSize {
		return 0, false, nil, 0, 0, 0, ErrBadSnapshot
	}
	if binary.BigEndian.Uint32(payload[0:4]) != snapshotMagic ||
		payload[4] != formatVersion ||
		payload[7] != 0 {
		return 0, false, nil, 0, 0, 0, ErrBadSnapshot
	}

	precision := payload[5]
	if precision < MinPrecision || precision > MaxPrecision {
		return 0, false, nil, 0, 0, 0, ErrBadSnapshot
	}
	flag := payload[6]
	if flag > 1 {
		return 0, false, nil, 0, 0, 0, ErrBadSnapshot
	}
	count := int(binary.BigEndian.Uint32(payload[8:12]))
	expected := payloadHeaderSize + snapshotCountSize + count + payloadCRCSize
	if count != registerCount(precision) || len(payload) != expected {
		return 0, false, nil, 0, 0, 0, ErrBadSnapshot
	}
	if crc32.ChecksumIEEE(payload[:len(payload)-payloadCRCSize]) != binary.BigEndian.Uint32(payload[len(payload)-payloadCRCSize:]) {
		return 0, false, nil, 0, 0, 0, ErrBadSnapshot
	}

	offset := payloadHeaderSize
	adds := binary.BigEndian.Uint64(payload[offset : offset+8])
	merges := binary.BigEndian.Uint64(payload[offset+8 : offset+16])
	resets := binary.BigEndian.Uint64(payload[offset+16 : offset+24])
	offset += snapshotCountSize
	registers := append([]uint8(nil), payload[offset:offset+count]...)

	maxRank := maxRegisterRank(precision)
	nonZero := 0
	for _, rank := range registers {
		if rank > maxRank {
			return 0, false, nil, 0, 0, 0, ErrBadSnapshot
		}
		if rank != 0 {
			nonZero++
		}
	}
	dense := flag == 1
	if !dense && nonZero >= sparseCapacity(count) {
		return 0, false, nil, 0, 0, 0, ErrBadSnapshot
	}
	return precision, dense, registers, adds, merges, resets, nil
}

func sparseFromDense(registers []uint8) map[uint32]uint8 {
	sparse := make(map[uint32]uint8)
	for index, rank := range registers {
		if rank != 0 {
			sparse[uint32(index)] = rank
		}
	}
	return sparse
}

func (u *HllRegisterUnion) installRegistersLocked(registers []uint8) {
	nonZero := 0
	for _, rank := range registers {
		if rank != 0 {
			nonZero++
		}
	}

	if nonZero >= u.sparseCap {
		u.dense = registers
		u.sparse = nil
		u.isDense = true
		return
	}
	u.dense = nil
	u.sparse = sparseFromDense(registers)
	u.isDense = false
}
