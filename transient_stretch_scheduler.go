package task

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"math"
	"sync"
)

var (
	ErrInvalidSampleRate  = errors.New("invalid sample rate")
	ErrRateOutOfRange     = errors.New("playback rate out of range")
	ErrInvalidWindow      = errors.New("analysis window out of range")
	ErrInvalidSensitivity = errors.New("transient sensitivity out of range")
	ErrEmptyInput         = errors.New("empty input block")
	ErrInputOverflow      = errors.New("input buffer overflow")
	ErrInvalidOutput      = errors.New("empty output buffer")
	ErrUnderrun           = errors.New("not enough input samples")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
	ErrOutputOverflow     = errors.New("output queue overflow")

	errInsufficientInput = errors.New("insufficient input for a full window")
)

const (
	MinRate            = 0.5
	MaxRate            = 2.0
	MinWindowMs        = 5
	MaxWindowMs        = 100
	DefaultWindowMs    = 20
	MaxBufferedSamples = 1 << 20
	MaxQueuedSamples   = MaxBufferedSamples

	defaultSensitivity = 0.5
	snapshotVersion    = uint32(1)
	phaseEpsilon       = 1e-9
)

var snapshotMagic = [4]byte{'T', 'S', 'S', '1'}

// Stats is the externally visible scheduler state.
type Stats struct {
	Rate       float64
	Window     int
	Buffered   int
	Produced   int64
	Consumed   int64
	Underruns  int
	Transients int
	Flushed    int
}

// TransientStretchScheduler schedules transient protected time stretching.
type TransientStretchScheduler struct {
	mu sync.Mutex

	sampleRate  int
	rate        float64 // requested/rate reported to the caller
	currentRate float64 // effective rate, advanced along the ramp
	rampLeft    int
	rampStep    float64
	phaseFrac   float64

	windowMs    int
	windowLen   int
	sensitivity float64

	input   []float32
	readPos int
	queue   []float32
	overlap []float32

	produced   int64
	consumed   int64
	underruns  int
	transients int
	flushed    int

	prevEnergy float64
	hotWindows int
	shortHold  int
	shortMode  bool
}

func NewTransientStretchScheduler(sampleRate int) *TransientStretchScheduler {
	if sampleRate <= 0 {
		sampleRate = 48000
	}
	return &TransientStretchScheduler{
		sampleRate:  sampleRate,
		rate:        1.0,
		currentRate: 1.0,
		windowMs:    DefaultWindowMs,
		windowLen:   windowSamples(sampleRate, DefaultWindowMs),
		sensitivity: defaultSensitivity,
	}
}

func windowSamples(sampleRate, ms int) int {
	if sampleRate <= 0 || ms <= 0 {
		return 1
	}
	n := sampleRate * ms / 1000
	if n < 1 {
		n = 1
	}
	return n
}

func validRate(rate float64) bool {
	return !math.IsNaN(rate) && !math.IsInf(rate, 0) && rate >= MinRate && rate <= MaxRate
}

func validSensitivity(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 1
}

func (s *TransientStretchScheduler) SetRate(rate float64) error {
	if !validRate(rate) {
		return ErrRateOutOfRange
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if rate == s.rate {
		return nil
	}
	s.rate = rate
	if s.currentRate == rate {
		s.rampLeft = 0
		s.rampStep = 0
		return nil
	}

	ramp := s.windowLen
	if ramp < 1 {
		ramp = 1
	}
	s.rampLeft = ramp
	s.rampStep = (rate - s.currentRate) / float64(ramp)
	return nil
}

func (s *TransientStretchScheduler) Push(in []float32) error {
	if len(in) == 0 {
		return ErrEmptyInput
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	buffered := s.bufferedLocked()
	if len(in) > MaxBufferedSamples || buffered > MaxBufferedSamples-len(in) {
		return ErrInputOverflow
	}
	s.compactInputLocked()
	s.input = append(s.input, in...)
	return nil
}

func (s *TransientStretchScheduler) Pull(out []float32) (int, error) {
	if len(out) == 0 {
		return 0, ErrInvalidOutput
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.isDirectLocked() {
		s.overlap = nil
		s.phaseFrac = 0
		s.hotWindows = 0
		s.shortHold = 0
		s.shortMode = false
	} else {
		return s.pullStretchedLocked(out)
	}

	n := copy(out, s.queue)
	s.queue = s.queue[n:]
	if n < len(out) {
		available := s.bufferedLocked()
		m := len(out) - n
		if m > available {
			m = available
		}
		if m > 0 {
			copy(out[n:], s.input[s.readPos:s.readPos+m])
			s.readPos += m
			s.consumed += int64(m)
			n += m
		}
	}

	s.produced += int64(n)
	if n < len(out) {
		s.underruns++
		return n, ErrUnderrun
	}
	return n, nil
}

func (s *TransientStretchScheduler) pullStretchedLocked(out []float32) (int, error) {
	n := 0
	for n < len(out) {
		if len(s.queue) > 0 {
			k := copy(out[n:], s.queue)
			n += k
			s.queue = s.queue[k:]
			continue
		}

		segment, err := s.generateSegmentLocked()
		if errors.Is(err, errInsufficientInput) {
			break
		}
		if err != nil {
			return n, err
		}

		k := copy(out[n:], segment)
		n += k
		if k < len(segment) {
			if err := s.appendQueueLocked(segment[k:]); err != nil {
				return n, err
			}
		}
	}

	s.produced += int64(n)
	if n < len(out) {
		s.underruns++
		return n, ErrUnderrun
	}
	return n, nil
}

func (s *TransientStretchScheduler) SetWindow(ms int) error {
	if ms < MinWindowMs || ms > MaxWindowMs {
		return ErrInvalidWindow
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.windowMs = ms
	s.windowLen = windowSamples(s.sampleRate, ms)
	if len(s.overlap) > s.windowLen {
		s.overlap = append([]float32(nil), s.overlap[len(s.overlap)-s.windowLen:]...)
	}
	return nil
}

func (s *TransientStretchScheduler) SetTransientSensitivity(v float64) error {
	if !validSensitivity(v) {
		return ErrInvalidSensitivity
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.sensitivity = v
	return nil
}

// Flush moves only buffered tail data to the output queue. It never pads a
// partial window with silence and does not count a flush as an underrun.
func (s *TransientStretchScheduler) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.isDirectLocked() {
		remaining := s.bufferedLocked()
		if remaining == 0 {
			return nil
		}
		if len(s.queue) > MaxQueuedSamples-remaining {
			return ErrOutputOverflow
		}
		start := s.readPos
		s.queue = append(s.queue, s.input[start:start+remaining]...)
		s.readPos += remaining
		s.consumed += int64(remaining)
		s.flushed += remaining
		return nil
	}

	for {
		segment, err := s.generateSegmentLocked()
		if errors.Is(err, errInsufficientInput) {
			break
		}
		if err != nil {
			return err
		}
		if err := s.appendQueueLocked(segment); err != nil {
			return err
		}
		s.flushed += len(segment)
	}

	remaining := s.bufferedLocked()
	if remaining == 0 {
		return nil
	}
	if len(s.queue) > MaxQueuedSamples-remaining {
		return ErrOutputOverflow
	}

	tail := append([]float32(nil), s.input[s.readPos:s.readPos+remaining]...)
	blendLen := s.overlapLengthLocked()
	if blendLen > len(s.overlap) {
		blendLen = len(s.overlap)
	}
	if blendLen > len(tail) {
		blendLen = len(tail)
	}
	for i := 0; i < blendLen; i++ {
		w := float64(i+1) / float64(blendLen+1)
		tail[i] = float32(float64(s.overlap[i])*(1-w) + float64(tail[i])*w)
	}

	s.queue = append(s.queue, tail...)
	s.readPos += remaining
	s.consumed += int64(remaining)
	s.flushed += len(tail)
	s.overlap = nil
	s.phaseFrac = 0
	return nil
}

func (s *TransientStretchScheduler) Latency() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rate == 1.0 {
		return 0
	}
	return s.windowLen
}

func (s *TransientStretchScheduler) Reset() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.input = nil
	s.readPos = 0
	s.queue = nil
	s.overlap = nil
	s.produced = 0
	s.consumed = 0
	s.underruns = 0
	s.transients = 0
	s.flushed = 0
	s.currentRate = s.rate
	s.rampLeft = 0
	s.rampStep = 0
	s.phaseFrac = 0
	s.prevEnergy = 0
	s.hotWindows = 0
	s.shortHold = 0
	s.shortMode = false
	return nil
}

func (s *TransientStretchScheduler) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Stats{
		Rate:       s.rate,
		Window:     s.windowLen,
		Buffered:   s.bufferedLocked(),
		Produced:   s.produced,
		Consumed:   s.consumed,
		Underruns:  s.underruns,
		Transients: s.transients,
		Flushed:    s.flushed,
	}
}

func (s *TransientStretchScheduler) bufferedLocked() int {
	if s.readPos < 0 {
		return 0
	}
	if s.readPos >= len(s.input) {
		return 0
	}
	return len(s.input) - s.readPos
}

func (s *TransientStretchScheduler) compactInputLocked() {
	if s.readPos == 0 {
		return
	}
	remaining := s.bufferedLocked()
	if remaining == 0 {
		s.input = nil
		s.readPos = 0
		return
	}
	copy(s.input, s.input[s.readPos:])
	s.input = s.input[:remaining]
	s.readPos = 0
}

func (s *TransientStretchScheduler) isDirectLocked() bool {
	return s.rate == 1.0 && s.currentRate == 1.0 && s.rampLeft == 0
}

func (s *TransientStretchScheduler) appendQueueLocked(samples []float32) error {
	if len(samples) == 0 {
		return nil
	}
	if len(samples) > MaxQueuedSamples || len(s.queue) > MaxQueuedSamples-len(samples) {
		return ErrOutputOverflow
	}
	s.queue = append(s.queue, samples...)
	return nil
}

// generateSegmentLocked produces exactly one output window. The analysis
// position advances by the rate integral, while the fractional remainder is
// carried forward so long runs cannot accumulate more than one sample of drift.
func (s *TransientStretchScheduler) generateSegmentLocked() ([]float32, error) {
	n := s.windowLen
	if n < 1 {
		n = 1
	}

	needed, endRate, endRamp, endStep := s.rateIntegralLocked(n)
	advanceFloat := needed + s.phaseFrac
	advance := int(math.Floor(advanceFloat + phaseEpsilon))
	if advance < 0 {
		advance = 0
	}
	newFrac := advanceFloat - float64(advance)
	if newFrac < 0 {
		newFrac = 0
	}
	if newFrac >= 1 {
		newFrac -= 1
		advance++
	}

	required := n
	if advance > required {
		required = advance
	}
	if s.bufferedLocked() < required {
		return nil, errInsufficientInput
	}

	start := s.readPos
	frame := s.input[start : start+n]
	boundary := s.updateTransientLocked(frame)

	overlapLen := s.overlapLengthLocked()
	if overlapLen > n {
		overlapLen = n
	}
	blendLen := overlapLen
	if boundary {
		blendLen = 0
	}
	if blendLen > len(s.overlap) {
		blendLen = len(s.overlap)
	}

	out := make([]float32, n)
	copy(out, frame)
	if blendLen > 0 {
		prev := s.overlap[len(s.overlap)-blendLen:]
		for i := 0; i < blendLen; i++ {
			w := float64(i+1) / float64(blendLen+1)
			out[i] = float32(float64(prev[i])*(1-w) + float64(frame[i])*w)
		}
	}

	if overlapLen > 0 {
		s.overlap = append(s.overlap[:0], frame[n-overlapLen:]...)
	} else {
		s.overlap = nil
	}
	s.currentRate = endRate
	s.rampLeft = endRamp
	s.rampStep = endStep
	s.phaseFrac = newFrac
	s.readPos += advance
	s.consumed += int64(advance)
	return out, nil
}

func (s *TransientStretchScheduler) rateIntegralLocked(n int) (sum, endRate float64, endRamp int, endStep float64) {
	cur := s.currentRate
	left := s.rampLeft
	step := s.rampStep
	target := s.rate

	for i := 0; i < n; i++ {
		sum += cur
		if left <= 0 {
			cur = target
			continue
		}
		left--
		if left == 0 {
			cur = target
			continue
		}
		cur += step
		if (step > 0 && cur >= target) || (step < 0 && cur <= target) {
			cur = target
			left = 0
		}
	}

	if left == 0 {
		return sum, target, 0, 0
	}
	return sum, cur, left, step
}

func (s *TransientStretchScheduler) overlapLengthLocked() int {
	n := s.windowLen / 4
	if s.shortMode {
		n = s.windowLen / 16
	}
	if n < 1 {
		n = 1
	}
	if n > s.windowLen {
		n = s.windowLen
	}
	return n
}

// updateTransientLocked implements a two-window attack with hysteresis: a
// short window is entered after two consecutive frames above the high
// threshold and is left only after the score falls to the low threshold.
func (s *TransientStretchScheduler) updateTransientLocked(frame []float32) bool {
	score, energy := transientScore(frame)
	high := 0.80 - 0.70*s.sensitivity
	low := high * 0.55
	activated := false

	if score >= high {
		s.hotWindows++
		if s.shortMode {
			s.shortHold = 3
		} else if s.hotWindows >= 2 {
			s.shortMode = true
			s.shortHold = 3
			s.transients++
			activated = true
		}
	} else if score <= low {
		s.hotWindows = 0
		if s.shortMode {
			s.shortHold--
			if s.shortHold <= 0 {
				s.shortMode = false
			}
		}
	} else {
		if s.shortMode {
			s.shortHold--
			if s.shortHold <= 0 {
				s.shortMode = false
			}
		} else {
			s.hotWindows = 0
		}
	}

	s.prevEnergy = energy
	return activated
}

func transientScore(frame []float32) (float64, float64) {
	if len(frame) == 0 {
		return 0, 0
	}

	var peak, delta, sumSq float64
	prev := float64(frame[0])
	for _, v := range frame {
		f := float64(v)
		af := math.Abs(f)
		if af > peak {
			peak = af
		}
		d := math.Abs(f - prev)
		if d > delta {
			delta = d
		}
		sumSq += f * f
		prev = f
	}
	energy := sumSq / float64(len(frame))
	score := math.Max(delta, peak*0.8)
	if energy > 1 {
		score = math.Max(score, 1)
	}
	if score > 1 {
		score = 1
	}
	return score, energy
}

type snapshotState struct {
	sampleRate  int
	windowMs    int
	windowLen   int
	sensitivity float64
	rate        float64
	currentRate float64
	rampLeft    int
	rampStep    float64
	phaseFrac   float64
	produced    int64
	consumed    int64
	underruns   int64
	transients  int64
	flushed     int64
	prevEnergy  float64
	hotWindows  int
	shortHold   int
	shortMode   bool
	input       []float32
	queue       []float32
	overlap     []float32
}

func (s *TransientStretchScheduler) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	input := append([]float32(nil), s.input[s.readPos:]...)
	payload := make([]byte, 0, 128+4*(len(input)+len(s.queue)+len(s.overlap)))
	payload = appendI64(payload, int64(s.sampleRate))
	payload = appendI64(payload, int64(s.windowMs))
	payload = appendI64(payload, int64(s.windowLen))
	payload = appendF64(payload, s.sensitivity)
	payload = appendF64(payload, s.rate)
	payload = appendF64(payload, s.currentRate)
	payload = appendI64(payload, int64(s.rampLeft))
	payload = appendF64(payload, s.rampStep)
	payload = appendF64(payload, s.phaseFrac)
	payload = appendI64(payload, s.produced)
	payload = appendI64(payload, s.consumed)
	payload = appendI64(payload, int64(s.underruns))
	payload = appendI64(payload, int64(s.transients))
	payload = appendI64(payload, int64(s.flushed))
	payload = appendF64(payload, s.prevEnergy)
	payload = appendI64(payload, int64(s.hotWindows))
	payload = appendI64(payload, int64(s.shortHold))
	if s.shortMode {
		payload = append(payload, 1)
	} else {
		payload = append(payload, 0)
	}
	payload = appendFloat32s(payload, input)
	payload = appendFloat32s(payload, s.queue)
	payload = appendFloat32s(payload, s.overlap)

	out := make([]byte, 16+len(payload)+4)
	copy(out[:4], snapshotMagic[:])
	binary.LittleEndian.PutUint32(out[4:8], snapshotVersion)
	binary.LittleEndian.PutUint64(out[8:16], uint64(len(payload)))
	copy(out[16:], payload)
	binary.LittleEndian.PutUint32(out[len(out)-4:], crc32.ChecksumIEEE(payload))
	return out, nil
}

func (s *TransientStretchScheduler) Restore(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	state, err := s.decodeSnapshotLocked(data)
	if err != nil {
		return ErrBadSnapshot
	}

	s.windowMs = state.windowMs
	s.windowLen = state.windowLen
	s.sensitivity = state.sensitivity
	s.rate = state.rate
	s.currentRate = state.currentRate
	s.rampLeft = state.rampLeft
	s.rampStep = state.rampStep
	s.phaseFrac = state.phaseFrac
	s.produced = state.produced
	s.consumed = state.consumed
	s.underruns = int(state.underruns)
	s.transients = int(state.transients)
	s.flushed = int(state.flushed)
	s.prevEnergy = state.prevEnergy
	s.hotWindows = state.hotWindows
	s.shortHold = state.shortHold
	s.shortMode = state.shortMode
	s.input = append([]float32(nil), state.input...)
	s.readPos = 0
	s.queue = append([]float32(nil), state.queue...)
	s.overlap = append([]float32(nil), state.overlap...)
	return nil
}

func (s *TransientStretchScheduler) decodeSnapshotLocked(data []byte) (snapshotState, error) {
	var state snapshotState
	if len(data) < 20 || string(data[:4]) != string(snapshotMagic[:]) {
		return state, ErrBadSnapshot
	}
	if binary.LittleEndian.Uint32(data[4:8]) != snapshotVersion {
		return state, ErrBadSnapshot
	}
	payloadLen := binary.LittleEndian.Uint64(data[8:16])
	if payloadLen > uint64(len(data)-20) || len(data) != 16+int(payloadLen)+4 {
		return state, ErrBadSnapshot
	}
	payload := data[16 : 16+int(payloadLen)]
	if crc32.ChecksumIEEE(payload) != binary.LittleEndian.Uint32(data[len(data)-4:]) {
		return state, ErrBadSnapshot
	}

	r := snapReader{data: payload}
	var ok bool
	if state.sampleRate, ok = r.count(); !ok {
		return state, ErrBadSnapshot
	}
	if state.windowMs, ok = r.count(); !ok {
		return state, ErrBadSnapshot
	}
	if state.windowLen, ok = r.count(); !ok {
		return state, ErrBadSnapshot
	}
	if state.sensitivity, ok = r.f64(); !ok {
		return state, ErrBadSnapshot
	}
	if state.rate, ok = r.f64(); !ok {
		return state, ErrBadSnapshot
	}
	if state.currentRate, ok = r.f64(); !ok {
		return state, ErrBadSnapshot
	}
	if state.rampLeft, ok = r.count(); !ok {
		return state, ErrBadSnapshot
	}
	if state.rampStep, ok = r.f64(); !ok {
		return state, ErrBadSnapshot
	}
	if state.phaseFrac, ok = r.f64(); !ok {
		return state, ErrBadSnapshot
	}
	if state.produced, ok = r.i64(); !ok {
		return state, ErrBadSnapshot
	}
	if state.consumed, ok = r.i64(); !ok {
		return state, ErrBadSnapshot
	}
	if state.underruns, ok = r.i64(); !ok {
		return state, ErrBadSnapshot
	}
	if state.transients, ok = r.i64(); !ok {
		return state, ErrBadSnapshot
	}
	if state.flushed, ok = r.i64(); !ok {
		return state, ErrBadSnapshot
	}
	if state.prevEnergy, ok = r.f64(); !ok {
		return state, ErrBadSnapshot
	}
	if state.hotWindows, ok = r.count(); !ok {
		return state, ErrBadSnapshot
	}
	if state.shortHold, ok = r.count(); !ok {
		return state, ErrBadSnapshot
	}
	shortMode, ok := r.u8()
	if !ok || (shortMode != 0 && shortMode != 1) {
		return state, ErrBadSnapshot
	}
	state.shortMode = shortMode == 1
	if state.input, ok = r.float32s(MaxBufferedSamples); !ok {
		return state, ErrBadSnapshot
	}
	if state.queue, ok = r.float32s(MaxQueuedSamples); !ok {
		return state, ErrBadSnapshot
	}
	if state.overlap, ok = r.float32s(MaxBufferedSamples); !ok {
		return state, ErrBadSnapshot
	}
	if r.off != len(r.data) {
		return state, ErrBadSnapshot
	}

	if state.sampleRate != s.sampleRate || state.windowMs < MinWindowMs || state.windowMs > MaxWindowMs {
		return state, ErrBadSnapshot
	}
	if state.windowLen != windowSamples(state.sampleRate, state.windowMs) {
		return state, ErrBadSnapshot
	}
	if !validRate(state.rate) || !validRate(state.currentRate) || !validSensitivity(state.sensitivity) {
		return state, ErrBadSnapshot
	}
	if state.rampLeft < 0 || state.rampLeft > MaxBufferedSamples || math.IsNaN(state.rampStep) || math.IsInf(state.rampStep, 0) {
		return state, ErrBadSnapshot
	}
	if math.IsNaN(state.phaseFrac) || math.IsInf(state.phaseFrac, 0) || state.phaseFrac < 0 || state.phaseFrac >= 1 {
		return state, ErrBadSnapshot
	}
	if state.produced < 0 || state.consumed < 0 || state.underruns < 0 || state.transients < 0 || state.flushed < 0 {
		return state, ErrBadSnapshot
	}
	if state.prevEnergy < 0 || math.IsNaN(state.prevEnergy) || math.IsInf(state.prevEnergy, 0) {
		return state, ErrBadSnapshot
	}
	if state.hotWindows < 0 || state.shortHold < 0 {
		return state, ErrBadSnapshot
	}
	return state, nil
}

func appendI64(dst []byte, v int64) []byte {
	return appendU64(dst, uint64(v))
}

func appendU64(dst []byte, v uint64) []byte {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	return append(dst, b[:]...)
}

func appendF64(dst []byte, v float64) []byte {
	return appendU64(dst, math.Float64bits(v))
}

func appendFloat32s(dst []byte, values []float32) []byte {
	dst = appendU64(dst, uint64(len(values)))
	for _, v := range values {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], math.Float32bits(v))
		dst = append(dst, b[:]...)
	}
	return dst
}

type snapReader struct {
	data []byte
	off  int
}

func (r *snapReader) u8() (byte, bool) {
	if r.off+1 > len(r.data) {
		return 0, false
	}
	v := r.data[r.off]
	r.off++
	return v, true
}

func (r *snapReader) u64() (uint64, bool) {
	if r.off+8 > len(r.data) {
		return 0, false
	}
	v := binary.LittleEndian.Uint64(r.data[r.off : r.off+8])
	r.off += 8
	return v, true
}

func (r *snapReader) i64() (int64, bool) {
	v, ok := r.u64()
	if !ok {
		return 0, false
	}
	return int64(v), true
}

func (r *snapReader) count() (int, bool) {
	v, ok := r.i64()
	if !ok || v < 0 || int64(int(v)) != v {
		return 0, false
	}
	return int(v), true
}

func (r *snapReader) f64() (float64, bool) {
	n, ok := r.u64()
	if !ok {
		return 0, false
	}
	return math.Float64frombits(n), true
}

func (r *snapReader) float32s(limit int) ([]float32, bool) {
	n, ok := r.count()
	if !ok || n < 0 || n > limit || n > (len(r.data)-r.off)/4 {
		return nil, false
	}
	out := make([]float32, n)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(r.data[r.off : r.off+4]))
		r.off += 4
	}
	return out, true
}
