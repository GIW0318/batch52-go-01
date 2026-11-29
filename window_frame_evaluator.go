package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/gob"
	"errors"
	"math"
	"sort"
	"sync"
)

const (
	FrameRows  = "ROWS"
	FrameRange = "RANGE"

	BoundUnboundedPreceding = "unbounded_preceding"
	BoundCurrentRow         = "current_row"
	BoundPreceding          = "preceding"
	BoundFollowing          = "following"
	BoundUnboundedFollowing = "unbounded_following"

	NullsFirst = "first"
	NullsLast  = "last"

	AggSum   = "sum"
	AggCount = "count"
	AggMin   = "min"
	AggMax   = "max"
	AggAvg   = "avg"

	MaxPartitions    = 16
	DefaultRetention = 4096
)

type RankMethod string

const (
	RankSkip  RankMethod = "skip"
	RankDense RankMethod = "dense"
)

var (
	ErrWindowExists         = errors.New("window already defined")
	ErrUnknownWindow        = errors.New("unknown window")
	ErrEmptyOrderBy         = errors.New("order by is empty")
	ErrInvalidFrameMode     = errors.New("invalid frame mode")
	ErrInvalidNullsPosition = errors.New("invalid nulls position")
	ErrInvalidBoundKind     = errors.New("invalid frame bound kind")
	ErrInvalidOffset        = errors.New("invalid frame offset")
	ErrInvalidAgg           = errors.New("invalid aggregate")
	ErrEmptyFeed            = errors.New("empty feed")
	ErrDuplicateRowID       = errors.New("duplicate row id")
	ErrUnknownPartition     = errors.New("unknown partition")
	ErrIndexOutOfRange      = errors.New("frame index out of range")
	ErrRetentionExceeded    = errors.New("partition retention exceeded")
	ErrPartitionLimit       = errors.New("partition limit exceeded")
	ErrInvalidRetention     = errors.New("invalid retention")
	ErrInvalidRankMethod    = errors.New("invalid rank method")
	ErrEmptyKey             = errors.New("empty peer key")
	ErrIncomparableKey      = errors.New("incomparable range key")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
)

// Row is one row of a partition.
type Row struct {
	ID    int
	Keys  map[string]float64
	Nulls map[string]bool
	Value float64
}

// FrameBound is one end of a window frame.
type FrameBound struct {
	Kind   string
	Offset float64
}

// FrameSpec describes how a frame is built.
type FrameSpec struct {
	Mode  string
	Start FrameBound
	End   FrameBound
}

// WindowSpec is one named window definition.
type WindowSpec struct {
	OrderBy       []string
	NullsPosition string
	Frame         FrameSpec
	Agg           string
}

// Value is the aggregate computed for one frame.
type Value struct {
	Sum   float64
	Count int
	Min   float64
	Max   float64
	Avg   float64
	Has   bool
}

// Frame is a resolved frame in sorted row positions.
type Frame struct {
	Start int
	End   int
	Empty bool
}

// Plan is the evaluated plan of one window on one partition.
type Plan struct {
	Window  string
	Mode    string
	OrderBy []string
	Rows    []int
	Start   FrameBound
	End     FrameBound
	Agg     string
}

type partitionState struct {
	mu    sync.RWMutex
	rows  []Row
	ids   map[int]struct{}
	cache map[string]*windowResult
}

type windowResult struct {
	order     []int
	frames    []Frame
	values    []Value
	running   []Value
	rankSkip  []int
	rankDense []int
}

// WindowFrameEvaluator owns window definitions and fed partitions.
type WindowFrameEvaluator struct {
	mu         sync.RWMutex
	windows    map[string]WindowSpec
	partitions map[string]*partitionState
	retention  int
}

// NewWindowFrameEvaluator creates an empty evaluator.
func NewWindowFrameEvaluator() *WindowFrameEvaluator {
	return &WindowFrameEvaluator{
		windows:    make(map[string]WindowSpec),
		partitions: make(map[string]*partitionState),
		retention:  DefaultRetention,
	}
}

// DefineWindow validates and registers one window definition.
func (w *WindowFrameEvaluator) DefineWindow(name string, spec WindowSpec) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if _, ok := w.windows[name]; ok {
		return ErrWindowExists
	}
	normalized, err := normalizeWindowSpec(spec)
	if err != nil {
		return err
	}
	if w.windows == nil {
		w.windows = make(map[string]WindowSpec)
	}
	w.windows[name] = normalized
	return nil
}

// Feed appends rows to a partition.
func (w *WindowFrameEvaluator) Feed(partition string, rows []Row) error {
	if len(rows) == 0 {
		return ErrEmptyFeed
	}

	copied := make([]Row, len(rows))
	ids := make(map[int]struct{}, len(rows))
	for i, row := range rows {
		if _, exists := ids[row.ID]; exists {
			return ErrDuplicateRowID
		}
		ids[row.ID] = struct{}{}
		copied[i] = cloneRow(row)
	}

	for {
		w.mu.RLock()
		part := w.partitions[partition]
		if part != nil {
			retention := w.retention
			if retention <= 0 {
				retention = DefaultRetention
			}
			part.mu.Lock()
			err := feedPartitionLocked(part, copied, retention)
			part.mu.Unlock()
			w.mu.RUnlock()
			return err
		}
		w.mu.RUnlock()

		// A new partition is published only after the whole batch has passed
		// validation, so readers can never observe a partially written batch.
		w.mu.Lock()
		if part = w.partitions[partition]; part != nil {
			w.mu.Unlock()
			continue
		}
		if len(w.partitions) >= MaxPartitions {
			w.mu.Unlock()
			return ErrPartitionLimit
		}
		retention := w.retention
		if retention <= 0 {
			retention = DefaultRetention
			w.retention = retention
		}
		if len(copied) > retention {
			w.mu.Unlock()
			return ErrRetentionExceeded
		}
		if w.partitions == nil {
			w.partitions = make(map[string]*partitionState)
		}
		w.partitions[partition] = &partitionState{
			rows:  copied,
			ids:   ids,
			cache: make(map[string]*windowResult),
		}
		w.mu.Unlock()
		return nil
	}
}

// Eval computes the frame aggregate for every row in sorted order.
func (w *WindowFrameEvaluator) Eval(partition, window string) ([]Value, error) {
	spec, part, err := w.lockWindowPartition(partition, window)
	if err != nil {
		return nil, err
	}
	defer w.unlockWindowPartition(part)

	result, err := ensureResultLocked(part, window, spec)
	if err != nil {
		return nil, err
	}
	return cloneValues(result.values), nil
}

// Running computes the cumulative aggregate up to each row in sorted order.
func (w *WindowFrameEvaluator) Running(partition, window string) ([]Value, error) {
	spec, part, err := w.lockWindowPartition(partition, window)
	if err != nil {
		return nil, err
	}
	defer w.unlockWindowPartition(part)

	result, err := ensureResultLocked(part, window, spec)
	if err != nil {
		return nil, err
	}
	return cloneValues(result.running), nil
}

// Rank assigns ranks to rows in sorted order.
func (w *WindowFrameEvaluator) Rank(partition, window string, method RankMethod) ([]int, error) {
	if method != RankSkip && method != RankDense {
		return nil, ErrInvalidRankMethod
	}

	spec, part, err := w.lockWindowPartition(partition, window)
	if err != nil {
		return nil, err
	}
	defer w.unlockWindowPartition(part)

	result, err := ensureResultLocked(part, window, spec)
	if err != nil {
		return nil, err
	}
	if method == RankDense {
		return cloneInts(result.rankDense), nil
	}
	return cloneInts(result.rankSkip), nil
}

// FrameBounds resolves the frame of one sorted row position.
func (w *WindowFrameEvaluator) FrameBounds(partition, window string, idx int) (Frame, error) {
	spec, part, err := w.lockWindowPartition(partition, window)
	if err != nil {
		return Frame{}, err
	}
	defer w.unlockWindowPartition(part)

	if idx < 0 || idx >= len(part.rows) {
		return Frame{}, ErrIndexOutOfRange
	}
	result, err := ensureResultLocked(part, window, spec)
	if err != nil {
		return Frame{}, err
	}
	return result.frames[idx], nil
}

// Peers groups sorted row positions that share the given keys.
func (w *WindowFrameEvaluator) Peers(partition string, key []string) ([][]int, error) {
	if len(key) == 0 {
		return nil, ErrEmptyKey
	}

	w.mu.RLock()
	part := w.partitions[partition]
	if part == nil {
		w.mu.RUnlock()
		return nil, ErrUnknownPartition
	}
	part.mu.RLock()
	defer part.mu.RUnlock()
	defer w.mu.RUnlock()

	groups := make([][]int, 0)
	for pos, row := range part.rows {
		groupIndex := -1
		for i := range groups {
			representative := part.rows[groups[i][0]]
			if sameKeys(row, representative, key) {
				groupIndex = i
				break
			}
		}
		if groupIndex < 0 {
			groups = append(groups, []int{pos})
		} else {
			groups[groupIndex] = append(groups[groupIndex], pos)
		}
	}
	return groups, nil
}

// SetRetention caps the number of rows one partition may hold.
func (w *WindowFrameEvaluator) SetRetention(n int) error {
	if n <= 0 {
		return ErrInvalidRetention
	}
	w.mu.Lock()
	w.retention = n
	w.mu.Unlock()
	return nil
}

// Explain reports the sorted plan of one window on one partition.
func (w *WindowFrameEvaluator) Explain(partition, window string) (Plan, error) {
	spec, part, err := w.lockWindowPartition(partition, window)
	if err != nil {
		return Plan{}, err
	}
	defer w.unlockWindowPartition(part)

	result, err := ensureResultLocked(part, window, spec)
	if err != nil {
		return Plan{}, err
	}
	rows := make([]int, len(result.order))
	for i, pos := range result.order {
		rows[i] = part.rows[pos].ID
	}
	return Plan{
		Window:  window,
		Mode:    spec.Frame.Mode,
		OrderBy: append([]string(nil), spec.OrderBy...),
		Rows:    rows,
		Start:   spec.Frame.Start,
		End:     spec.Frame.End,
		Agg:     spec.Agg,
	}, nil
}

func normalizeWindowSpec(spec WindowSpec) (WindowSpec, error) {
	if len(spec.OrderBy) == 0 {
		return WindowSpec{}, ErrEmptyOrderBy
	}

	switch spec.NullsPosition {
	case "":
		spec.NullsPosition = NullsFirst
	case NullsFirst, NullsLast:
	default:
		return WindowSpec{}, ErrInvalidNullsPosition
	}

	switch spec.Agg {
	case "":
		spec.Agg = AggSum
	case AggSum, AggCount, AggMin, AggMax, AggAvg:
	default:
		return WindowSpec{}, ErrInvalidAgg
	}

	frame := spec.Frame
	if frame.Mode == "" {
		if frame.Start.Kind == "" && frame.End.Kind == "" {
			frame.Start = FrameBound{Kind: BoundUnboundedPreceding}
			frame.End = FrameBound{Kind: BoundCurrentRow}
		}
		frame.Mode = FrameRange
	}
	switch frame.Mode {
	case FrameRows, FrameRange:
	default:
		return WindowSpec{}, ErrInvalidFrameMode
	}
	if err := validateFrameBound(frame.Start); err != nil {
		return WindowSpec{}, err
	}
	if err := validateFrameBound(frame.End); err != nil {
		return WindowSpec{}, err
	}

	spec.OrderBy = append([]string(nil), spec.OrderBy...)
	spec.Frame = frame
	return spec, nil
}

func validateFrameBound(bound FrameBound) error {
	switch bound.Kind {
	case BoundUnboundedPreceding, BoundCurrentRow, BoundPreceding, BoundFollowing, BoundUnboundedFollowing:
	default:
		return ErrInvalidBoundKind
	}
	if math.IsNaN(bound.Offset) || math.IsInf(bound.Offset, 0) || bound.Offset < 0 || math.Trunc(bound.Offset) != bound.Offset {
		return ErrInvalidOffset
	}
	return nil
}

func feedPartitionLocked(part *partitionState, rows []Row, retention int) error {
	if part.ids == nil {
		part.ids = make(map[int]struct{}, len(part.rows))
		for _, row := range part.rows {
			part.ids[row.ID] = struct{}{}
		}
	}
	for _, row := range rows {
		if _, exists := part.ids[row.ID]; exists {
			return ErrDuplicateRowID
		}
	}
	if len(part.rows) > retention || len(rows) > retention-len(part.rows) {
		return ErrRetentionExceeded
	}
	part.rows = append(part.rows, rows...)
	for _, row := range rows {
		part.ids[row.ID] = struct{}{}
	}
	part.cache = make(map[string]*windowResult)
	return nil
}

func (w *WindowFrameEvaluator) lockWindowPartition(partition, window string) (WindowSpec, *partitionState, error) {
	w.mu.RLock()
	spec, ok := w.windows[window]
	if !ok {
		w.mu.RUnlock()
		return WindowSpec{}, nil, ErrUnknownWindow
	}
	part, ok := w.partitions[partition]
	if !ok {
		w.mu.RUnlock()
		return WindowSpec{}, nil, ErrUnknownPartition
	}
	part.mu.Lock()
	return spec, part, nil
}

func (w *WindowFrameEvaluator) unlockWindowPartition(part *partitionState) {
	part.mu.Unlock()
	w.mu.RUnlock()
}

func ensureResultLocked(part *partitionState, window string, spec WindowSpec) (*windowResult, error) {
	if result := part.cache[window]; result != nil {
		return result, nil
	}
	if err := validateRangeOffsetRows(part.rows, spec); err != nil {
		return nil, err
	}

	order := buildOrder(part.rows, spec)
	n := len(order)
	result := &windowResult{
		order:     order,
		frames:    make([]Frame, n),
		values:    make([]Value, n),
		running:   make([]Value, n),
		rankSkip:  make([]int, n),
		rankDense: make([]int, n),
	}

	for i := 0; i < n; i++ {
		result.frames[i] = resolveFrame(part.rows, order, spec, i)
		result.values[i] = aggregateRange(part.rows, order, result.frames[i])
		result.running[i] = aggregateRange(part.rows, order, Frame{Start: 0, End: i})
	}
	fillRanks(part.rows, order, spec, result.rankSkip, result.rankDense)

	if part.cache == nil {
		part.cache = make(map[string]*windowResult)
	}
	part.cache[window] = result
	return result, nil
}

func buildOrder(rows []Row, spec WindowSpec) []int {
	order := make([]int, len(rows))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		return compareRows(rows[order[i]], rows[order[j]], spec) < 0
	})
	return order
}

func compareRows(a, b Row, spec WindowSpec) int {
	nullsFirst := spec.NullsPosition != NullsLast
	for _, key := range spec.OrderBy {
		av, aNull := keyValue(a, key)
		bv, bNull := keyValue(b, key)
		switch {
		case aNull && bNull:
			continue
		case aNull:
			if nullsFirst {
				return -1
			}
			return 1
		case bNull:
			if nullsFirst {
				return 1
			}
			return -1
		}

		aNaN := math.IsNaN(av)
		bNaN := math.IsNaN(bv)
		switch {
		case aNaN && bNaN:
			continue
		case aNaN:
			return 1
		case bNaN:
			return -1
		case av < bv:
			return -1
		case av > bv:
			return 1
		}
	}
	return 0
}

func keyValue(row Row, key string) (float64, bool) {
	if row.Nulls != nil && row.Nulls[key] {
		return 0, true
	}
	value, ok := row.Keys[key]
	if !ok {
		return 0, true
	}
	return value, false
}

func sameKeys(a, b Row, keys []string) bool {
	for _, key := range keys {
		av, aNull := keyValue(a, key)
		bv, bNull := keyValue(b, key)
		if aNull || bNull {
			if aNull != bNull {
				return false
			}
			continue
		}
		aNaN := math.IsNaN(av)
		bNaN := math.IsNaN(bv)
		if aNaN || bNaN {
			if !(aNaN && bNaN) {
				return false
			}
			continue
		}
		if av != bv {
			return false
		}
	}
	return true
}

func validateRangeOffsetRows(rows []Row, spec WindowSpec) error {
	if spec.Frame.Mode != FrameRange || !hasOffsetBound(spec.Frame.Start, spec.Frame.End) {
		return nil
	}
	if len(spec.OrderBy) != 1 {
		return ErrIncomparableKey
	}
	key := spec.OrderBy[0]
	for _, row := range rows {
		if row.Nulls != nil && row.Nulls[key] {
			return ErrIncomparableKey
		}
		value, ok := row.Keys[key]
		if !ok || math.IsNaN(value) {
			return ErrIncomparableKey
		}
	}
	return nil
}

func hasOffsetBound(bounds ...FrameBound) bool {
	for _, bound := range bounds {
		if bound.Kind == BoundPreceding || bound.Kind == BoundFollowing {
			return true
		}
	}
	return false
}

func resolveFrame(rows []Row, order []int, spec WindowSpec, idx int) Frame {
	if spec.Frame.Mode == FrameRows {
		n := len(order)
		rawStart := rowsBoundPosition(spec.Frame.Start, idx, n)
		rawEnd := rowsBoundPosition(spec.Frame.End, idx, n)
		start := rawStart
		if start < 0 {
			start = 0
		}
		if start > n {
			start = n
		}
		end := rawEnd
		if end < -1 {
			end = -1
		}
		if end > n-1 {
			end = n - 1
		}
		return Frame{Start: start, End: end, Empty: start > end}
	}
	return resolveRangeFrame(rows, order, spec, idx)
}

func rowsBoundPosition(bound FrameBound, idx, n int) int {
	switch bound.Kind {
	case BoundUnboundedPreceding:
		return 0
	case BoundUnboundedFollowing:
		return n - 1
	case BoundCurrentRow:
		return idx
	case BoundPreceding:
		if bound.Offset > float64(n) {
			return -n - 1
		}
		return idx - int(bound.Offset)
	case BoundFollowing:
		if bound.Offset > float64(n) {
			return 2*n + 1
		}
		return idx + int(bound.Offset)
	default:
		return idx
	}
}

func resolveRangeFrame(rows []Row, order []int, spec WindowSpec, idx int) Frame {
	start := rangeStartPosition(rows, order, spec, idx)
	end := rangeEndPosition(rows, order, spec, idx)
	return Frame{Start: start, End: end, Empty: start > end}
}

func rangeStartPosition(rows []Row, order []int, spec WindowSpec, idx int) int {
	n := len(order)
	bound := spec.Frame.Start
	switch bound.Kind {
	case BoundUnboundedPreceding:
		return 0
	case BoundUnboundedFollowing:
		return n - 1
	case BoundCurrentRow:
		return peerStart(rows, order, spec, idx)
	case BoundPreceding, BoundFollowing:
		return rangeOffsetStart(rows, order, spec, idx, bound.Kind, bound.Offset)
	default:
		return 0
	}
}

func rangeEndPosition(rows []Row, order []int, spec WindowSpec, idx int) int {
	n := len(order)
	bound := spec.Frame.End
	switch bound.Kind {
	case BoundUnboundedPreceding:
		return 0
	case BoundUnboundedFollowing:
		return n - 1
	case BoundCurrentRow:
		return peerEnd(rows, order, spec, idx)
	case BoundPreceding, BoundFollowing:
		return rangeOffsetEnd(rows, order, spec, idx, bound.Kind, bound.Offset)
	default:
		return n - 1
	}
}

func peerStart(rows []Row, order []int, spec WindowSpec, idx int) int {
	start := idx
	for start > 0 && sameKeys(rows[order[start-1]], rows[order[idx]], spec.OrderBy) {
		start--
	}
	return start
}

func peerEnd(rows []Row, order []int, spec WindowSpec, idx int) int {
	end := idx
	for end+1 < len(order) && sameKeys(rows[order[end+1]], rows[order[idx]], spec.OrderBy) {
		end++
	}
	return end
}

func rangeOffsetStart(rows []Row, order []int, spec WindowSpec, idx int, kind string, offset float64) int {
	key := spec.OrderBy[0]
	current := rows[order[idx]]
	currentValue, currentNull := keyValue(current, key)
	if currentNull {
		return peerStart(rows, order, spec, idx)
	}

	target := currentValue - offset
	if kind == BoundFollowing {
		target = currentValue + offset
	}
	for pos, rowIndex := range order {
		value, isNull := keyValue(rows[rowIndex], key)
		if isNull {
			continue
		}
		if value >= target {
			return pos
		}
	}
	if spec.NullsPosition == NullsLast {
		if pos := firstNullPosition(rows, order, key); pos >= 0 {
			return pos
		}
	}
	return len(order)
}

func rangeOffsetEnd(rows []Row, order []int, spec WindowSpec, idx int, kind string, offset float64) int {
	key := spec.OrderBy[0]
	current := rows[order[idx]]
	currentValue, currentNull := keyValue(current, key)
	if currentNull {
		return peerEnd(rows, order, spec, idx)
	}

	target := currentValue - offset
	if kind == BoundFollowing {
		target = currentValue + offset
	}
	end := -1
	for pos, rowIndex := range order {
		value, isNull := keyValue(rows[rowIndex], key)
		if isNull {
			continue
		}
		if value <= target {
			end = pos
		}
	}
	if end < 0 && spec.NullsPosition == NullsFirst {
		if pos := lastNullPosition(rows, order, key); pos >= 0 {
			return pos
		}
	}
	return end
}

func firstNullPosition(rows []Row, order []int, key string) int {
	for pos, rowIndex := range order {
		if _, isNull := keyValue(rows[rowIndex], key); isNull {
			return pos
		}
	}
	return -1
}

func lastNullPosition(rows []Row, order []int, key string) int {
	for pos := len(order) - 1; pos >= 0; pos-- {
		if _, isNull := keyValue(rows[order[pos]], key); isNull {
			return pos
		}
	}
	return -1
}

func aggregateRange(rows []Row, order []int, frame Frame) Value {
	if frame.Empty || frame.Start > frame.End || frame.Start < 0 || frame.End >= len(order) {
		return Value{}
	}
	var result Value
	for pos := frame.Start; pos <= frame.End; pos++ {
		value := rows[order[pos]].Value
		if result.Count == 0 {
			result.Min = value
			result.Max = value
		} else {
			if value < result.Min {
				result.Min = value
			}
			if value > result.Max {
				result.Max = value
			}
		}
		result.Sum += value
		result.Count++
	}
	if result.Count == 0 {
		return Value{}
	}
	result.Avg = result.Sum / float64(result.Count)
	result.Has = true
	return result
}

func fillRanks(rows []Row, order []int, spec WindowSpec, skipRanks, denseRanks []int) {
	if len(order) == 0 {
		return
	}
	groupStart := 0
	denseRank := 1
	for i := range order {
		if i > 0 && !sameKeys(rows[order[i]], rows[order[i-1]], spec.OrderBy) {
			groupStart = i
			denseRank++
		}
		skipRanks[i] = groupStart + 1
		denseRanks[i] = denseRank
	}
}

func cloneRow(row Row) Row {
	cloned := Row{ID: row.ID, Value: row.Value}
	if row.Keys != nil {
		cloned.Keys = make(map[string]float64, len(row.Keys))
		for key, value := range row.Keys {
			cloned.Keys[key] = value
		}
	}
	if row.Nulls != nil {
		cloned.Nulls = make(map[string]bool, len(row.Nulls))
		for key, value := range row.Nulls {
			cloned.Nulls[key] = value
		}
	}
	return cloned
}

func cloneRows(rows []Row) []Row {
	cloned := make([]Row, len(rows))
	for i, row := range rows {
		cloned[i] = cloneRow(row)
	}
	return cloned
}

func cloneValues(values []Value) []Value {
	cloned := make([]Value, len(values))
	copy(cloned, values)
	return cloned
}

func cloneInts(values []int) []int {
	cloned := make([]int, len(values))
	copy(cloned, values)
	return cloned
}

func cloneFrames(frames []Frame) []Frame {
	cloned := make([]Frame, len(frames))
	copy(cloned, frames)
	return cloned
}

const snapshotVersion = 1

var snapshotMagic = [4]byte{'G', 'S', 'B', 'W'}

type snapshotPayload struct {
	Version    int
	Windows    map[string]WindowSpec
	Retention  int
	Partitions []snapshotPartition
}

type snapshotPartition struct {
	Name    string
	Rows    []Row
	Results map[string]snapshotResult
}

type snapshotResult struct {
	Order     []int
	Frames    []Frame
	Values    []Value
	Running   []Value
	RankSkip  []int
	RankDense []int
}

// Snapshot serialises window definitions, sorted inputs and retention.
func (w *WindowFrameEvaluator) Snapshot() ([]byte, error) {
	w.mu.RLock()
	retention := w.retention
	if retention <= 0 {
		retention = DefaultRetention
	}
	payload := snapshotPayload{
		Version:   snapshotVersion,
		Windows:   make(map[string]WindowSpec, len(w.windows)),
		Retention: retention,
	}
	for name, spec := range w.windows {
		spec.OrderBy = append([]string(nil), spec.OrderBy...)
		payload.Windows[name] = spec
	}

	names := make([]string, 0, len(w.partitions))
	for name := range w.partitions {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]*partitionState, 0, len(names))
	for _, name := range names {
		part := w.partitions[name]
		part.mu.Lock()
		parts = append(parts, part)
	}
	for _, name := range names {
		part := w.partitions[name]
		entry := snapshotPartition{
			Name:    name,
			Rows:    cloneRows(part.rows),
			Results: make(map[string]snapshotResult, len(part.cache)),
		}
		for window, result := range part.cache {
			entry.Results[window] = snapshotResult{
				Order:     cloneInts(result.order),
				Frames:    cloneFrames(result.frames),
				Values:    cloneValues(result.values),
				Running:   cloneValues(result.running),
				RankSkip:  cloneInts(result.rankSkip),
				RankDense: cloneInts(result.rankDense),
			}
		}
		payload.Partitions = append(payload.Partitions, entry)
	}
	for i := len(parts) - 1; i >= 0; i-- {
		parts[i].mu.Unlock()
	}
	w.mu.RUnlock()

	var encoded bytes.Buffer
	if err := gob.NewEncoder(&encoded).Encode(payload); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(encoded.Bytes())
	data := make([]byte, 0, len(snapshotMagic)+len(sum)+encoded.Len())
	data = append(data, snapshotMagic[:]...)
	data = append(data, sum[:]...)
	data = append(data, encoded.Bytes()...)
	return data, nil
}

// Restore replaces window definitions and partitions from a snapshot.
func (w *WindowFrameEvaluator) Restore(data []byte) (err error) {
	defer func() {
		if recover() != nil {
			err = ErrBadSnapshot
		}
	}()

	headerSize := len(snapshotMagic) + sha256.Size
	if len(data) < headerSize || !bytes.Equal(data[:len(snapshotMagic)], snapshotMagic[:]) {
		return ErrBadSnapshot
	}
	wantSum := data[len(snapshotMagic):headerSize]
	gotSum := sha256.Sum256(data[headerSize:])
	if !bytes.Equal(wantSum, gotSum[:]) {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := gob.NewDecoder(bytes.NewReader(data[headerSize:])).Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion || payload.Retention <= 0 || len(payload.Partitions) > MaxPartitions {
		return ErrBadSnapshot
	}

	windows := make(map[string]WindowSpec, len(payload.Windows))
	for name, spec := range payload.Windows {
		normalized, normalizeErr := normalizeWindowSpec(spec)
		if normalizeErr != nil {
			return ErrBadSnapshot
		}
		windows[name] = normalized
	}

	partitions := make(map[string]*partitionState, len(payload.Partitions))
	for _, entry := range payload.Partitions {
		if _, exists := partitions[entry.Name]; exists || len(entry.Rows) == 0 {
			return ErrBadSnapshot
		}
		ids := make(map[int]struct{}, len(entry.Rows))
		for _, row := range entry.Rows {
			if _, exists := ids[row.ID]; exists {
				return ErrBadSnapshot
			}
			ids[row.ID] = struct{}{}
		}
		part := &partitionState{
			rows:  entry.Rows,
			ids:   ids,
			cache: make(map[string]*windowResult),
		}
		for window, result := range entry.Results {
			spec, exists := windows[window]
			if !exists {
				return ErrBadSnapshot
			}
			if !equalInts(result.Order, buildOrder(entry.Rows, spec)) {
				return ErrBadSnapshot
			}
			n := len(entry.Rows)
			if len(result.Frames) != n || len(result.Values) != n || len(result.Running) != n ||
				len(result.RankSkip) != n || len(result.RankDense) != n {
				return ErrBadSnapshot
			}
			part.cache[window] = &windowResult{
				order:     result.Order,
				frames:    result.Frames,
				values:    result.Values,
				running:   result.Running,
				rankSkip:  result.RankSkip,
				rankDense: result.RankDense,
			}
		}
		partitions[entry.Name] = part
	}

	w.mu.Lock()
	w.windows = windows
	w.partitions = partitions
	w.retention = payload.Retention
	w.mu.Unlock()
	return nil
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
