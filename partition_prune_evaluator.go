package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"sync"
	"time"
)

const (
	// DefaultMaxPartitions is the default partition catalog size.
	DefaultMaxPartitions = 64

	// ActionScan, ActionPrune and ActionUncertain label one decision.
	ActionScan      = "scan"
	ActionPrune     = "prune"
	ActionUncertain = "uncertain"
)

var (
	ErrInvalidPartition   = errors.New("invalid partition declaration")
	ErrInvalidRange       = errors.New("range partition lower bound exceeds upper bound")
	ErrInvalidList        = errors.New("list partition needs at least one value")
	ErrDuplicatePartition = errors.New("duplicate partition id")
	ErrPartitionLimit     = errors.New("partition catalog is full")
	ErrPartitionNotFound  = errors.New("partition not found")
	ErrInvalidStats       = errors.New("invalid partition statistics")
	ErrEmptyPredicate     = errors.New("predicate is empty")
	ErrUnknownOp          = errors.New("unknown predicate operator")
	ErrBadPredicate       = errors.New("malformed predicate")
	ErrInvalidPlan        = errors.New("plan was not produced by this evaluator")
	ErrInvalidCapacity    = errors.New("partition limit must be positive")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// PartitionKind selects how a partition domain is described.
type PartitionKind int

const (
	// KindRange is a closed integer interval.
	KindRange PartitionKind = iota + 1
	// KindList is an explicit value set.
	KindList
	// KindNull holds only null keys.
	KindNull
)

// Partition is one declared slice of the table.
type Partition struct {
	ID        string
	Kind      PartitionKind
	Min       int64
	Max       int64
	Values    []int64
	Nullable  bool
	CreatedAt time.Time
	Version   int64
}

// PartitionStats carries the collected column statistics of one partition.
type PartitionStats struct {
	Version   int64
	RowCount  int64
	Min       int64
	Max       int64
	NullCount int64
}

// PredicateOp enumerates the supported predicate operators.
type PredicateOp int

const (
	OpAnd PredicateOp = iota + 1
	OpOr
	OpNot
	OpEq
	OpLt
	OpLe
	OpGt
	OpGe
	OpIsNull
	OpIsNotNull
)

// Predicate is one node of a filter expression tree.
type Predicate struct {
	Op       PredicateOp
	Children []Predicate
	Value    int64
}

// Plan is an immutable evaluated predicate tree.
type Plan struct {
	root  *predicateNode
	valid bool
	owner *PartitionPruneEvaluator
}

type predicateNode struct {
	op       PredicateOp
	children []*predicateNode
	value    int64
}

// Result lists the partition decisions of one prune run.
type Result struct {
	Scan      []string
	Prune     []string
	Uncertain []string
	Total     int
}

// Decision explains one partition outcome.
type Decision struct {
	PartitionID string
	Action      string
	Reason      string
}

// Stats is a read only view of the evaluator.
type Stats struct {
	Partitions    int
	MaxPartitions int
	PlansBuilt    uint64
	Scanned       uint64
	Pruned        uint64
	Uncertain     uint64
	Expired       uint64
}

type pruneCounters struct {
	PlansBuilt uint64
	Scanned    uint64
	Pruned     uint64
	Uncertain  uint64
	Expired    uint64
}

type pruneSnapshot struct {
	Version       int
	MaxPartitions int
	Partitions    []Partition
	Stats         map[string]PartitionStats
	Counters      pruneCounters
}

const snapshotVersion = 1

// PartitionPruneEvaluator prunes declared partitions with a filter predicate.
type PartitionPruneEvaluator struct {
	mu sync.RWMutex

	maxPartitions int
	partitions    map[string]Partition
	stats         map[string]PartitionStats
	counters      pruneCounters
}

// NewPartitionPruneEvaluator returns an evaluator with the default catalog size.
func NewPartitionPruneEvaluator() *PartitionPruneEvaluator {
	return &PartitionPruneEvaluator{
		maxPartitions: DefaultMaxPartitions,
		partitions:    make(map[string]Partition),
		stats:         make(map[string]PartitionStats),
	}
}

// Register adds one partition declaration.
func (e *PartitionPruneEvaluator) Register(p Partition) error {
	if err := validatePartition(p); err != nil {
		return err
	}

	p.Values = append([]int64(nil), p.Values...)

	e.mu.Lock()
	defer e.mu.Unlock()

	if _, exists := e.partitions[p.ID]; exists {
		return ErrDuplicatePartition
	}
	if len(e.partitions) >= e.maxPartitions {
		return ErrPartitionLimit
	}

	e.partitions[p.ID] = p
	return nil
}

// Build compiles a predicate into a reusable plan.
func (e *PartitionPruneEvaluator) Build(pred Predicate) (Plan, error) {
	root, err := compilePredicate(pred)
	if err != nil {
		return Plan{}, err
	}

	e.mu.Lock()
	e.counters.PlansBuilt++
	e.mu.Unlock()

	return Plan{root: root, valid: true, owner: e}, nil
}

// Prune evaluates a plan against a stable partition view.
func (e *PartitionPruneEvaluator) Prune(plan Plan) (Result, error) {
	decisions, err := e.decisions(plan)
	if err != nil {
		return Result{}, err
	}

	result := Result{
		Scan:      make([]string, 0),
		Prune:     make([]string, 0),
		Uncertain: make([]string, 0),
		Total:     len(decisions),
	}
	for _, d := range decisions {
		switch d.Action {
		case ActionScan:
			result.Scan = append(result.Scan, d.PartitionID)
		case ActionPrune:
			result.Prune = append(result.Prune, d.PartitionID)
		case ActionUncertain:
			result.Uncertain = append(result.Uncertain, d.PartitionID)
		}
	}

	e.mu.Lock()
	e.counters.Scanned += uint64(len(result.Scan))
	e.counters.Pruned += uint64(len(result.Prune))
	e.counters.Uncertain += uint64(len(result.Uncertain))
	e.mu.Unlock()

	return result, nil
}

// Explain returns the per partition reasoning of a prune run.
func (e *PartitionPruneEvaluator) Explain(plan Plan) ([]Decision, error) {
	return e.decisions(plan)
}

// UpdateStats installs the collected statistics of one partition.
func (e *PartitionPruneEvaluator) UpdateStats(partID string, s PartitionStats) error {
	if s.Version <= 0 || s.RowCount < 0 || s.NullCount < 0 {
		return ErrInvalidStats
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if _, exists := e.partitions[partID]; !exists {
		return ErrPartitionNotFound
	}
	e.stats[partID] = s
	return nil
}

// Expire drops partitions created strictly before the cutoff.
func (e *PartitionPruneEvaluator) Expire(before time.Time) int {
	e.mu.Lock()
	defer e.mu.Unlock()

	expired := 0
	for id, p := range e.partitions {
		if p.CreatedAt.Before(before) {
			delete(e.partitions, id)
			delete(e.stats, id)
			expired++
		}
	}
	e.counters.Expired += uint64(expired)
	return expired
}

// SetMaxPartitions changes the catalog size limit.
func (e *PartitionPruneEvaluator) SetMaxPartitions(n int) error {
	if n <= 0 {
		return ErrInvalidCapacity
	}

	e.mu.Lock()
	e.maxPartitions = n
	e.mu.Unlock()
	return nil
}

// Stats returns a snapshot of the evaluator counters.
func (e *PartitionPruneEvaluator) Stats() Stats {
	e.mu.RLock()
	defer e.mu.RUnlock()

	return Stats{
		Partitions:    len(e.partitions),
		MaxPartitions: e.maxPartitions,
		PlansBuilt:    e.counters.PlansBuilt,
		Scanned:       e.counters.Scanned,
		Pruned:        e.counters.Pruned,
		Uncertain:     e.counters.Uncertain,
		Expired:       e.counters.Expired,
	}
}

// Snapshot serialises the catalog, statistics and counters.
func (e *PartitionPruneEvaluator) Snapshot() ([]byte, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	partitions := make([]Partition, 0, len(e.partitions))
	for _, p := range e.partitions {
		p.Values = append([]int64(nil), p.Values...)
		partitions = append(partitions, p)
	}
	sort.Slice(partitions, func(i, j int) bool {
		return partitions[i].ID < partitions[j].ID
	})

	statistics := make(map[string]PartitionStats, len(e.stats))
	for id, s := range e.stats {
		statistics[id] = s
	}

	payload, err := json.Marshal(pruneSnapshot{
		Version:       snapshotVersion,
		MaxPartitions: e.maxPartitions,
		Partitions:    partitions,
		Stats:         statistics,
		Counters:      e.counters,
	})
	if err != nil {
		return nil, err
	}
	return payload, nil
}

// Restore replaces the whole evaluator from a snapshot payload.
func (e *PartitionPruneEvaluator) Restore(payload []byte) error {
	if len(payload) == 0 {
		return ErrBadSnapshot
	}

	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()

	var snapshot pruneSnapshot
	if err := decoder.Decode(&snapshot); err != nil {
		return ErrBadSnapshot
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return ErrBadSnapshot
	}
	if snapshot.Version != snapshotVersion || snapshot.MaxPartitions <= 0 {
		return ErrBadSnapshot
	}

	partitions := make(map[string]Partition, len(snapshot.Partitions))
	for _, p := range snapshot.Partitions {
		if err := validatePartition(p); err != nil {
			return ErrBadSnapshot
		}
		if _, exists := partitions[p.ID]; exists {
			return ErrBadSnapshot
		}
		p.Values = append([]int64(nil), p.Values...)
		partitions[p.ID] = p
	}

	statistics := make(map[string]PartitionStats, len(snapshot.Stats))
	for id, s := range snapshot.Stats {
		if _, exists := partitions[id]; !exists {
			return ErrBadSnapshot
		}
		if s.Version <= 0 || s.RowCount < 0 || s.NullCount < 0 {
			return ErrBadSnapshot
		}
		statistics[id] = s
	}

	e.mu.Lock()
	e.maxPartitions = snapshot.MaxPartitions
	e.partitions = partitions
	e.stats = statistics
	e.counters = snapshot.Counters
	e.mu.Unlock()
	return nil
}

func validatePartition(p Partition) error {
	if p.ID == "" {
		return ErrInvalidPartition
	}

	switch p.Kind {
	case KindRange:
		if p.Min > p.Max {
			return ErrInvalidRange
		}
	case KindList:
		if len(p.Values) == 0 {
			return ErrInvalidList
		}
	case KindNull:
	default:
		return ErrInvalidPartition
	}
	return nil
}

func compilePredicate(p Predicate) (*predicateNode, error) {
	if p.Op == 0 {
		return nil, ErrEmptyPredicate
	}

	node := &predicateNode{op: p.Op, value: p.Value}
	switch p.Op {
	case OpAnd, OpOr:
		if len(p.Children) == 0 {
			return nil, ErrBadPredicate
		}
		node.children = make([]*predicateNode, 0, len(p.Children))
		for _, child := range p.Children {
			compiled, err := compilePredicate(child)
			if err != nil {
				return nil, err
			}
			node.children = append(node.children, compiled)
		}
	case OpNot:
		if len(p.Children) != 1 {
			return nil, ErrBadPredicate
		}
		child, err := compilePredicate(p.Children[0])
		if err != nil {
			return nil, err
		}
		node.children = []*predicateNode{child}
	case OpEq, OpLt, OpLe, OpGt, OpGe, OpIsNull, OpIsNotNull:
		if len(p.Children) != 0 {
			return nil, ErrBadPredicate
		}
	default:
		return nil, ErrUnknownOp
	}
	return node, nil
}

func (e *PartitionPruneEvaluator) decisions(plan Plan) ([]Decision, error) {
	if !plan.valid || plan.root == nil || plan.owner != e {
		return nil, ErrInvalidPlan
	}

	e.mu.RLock()
	partitions := make([]Partition, 0, len(e.partitions))
	for _, p := range e.partitions {
		partitions = append(partitions, p)
	}
	statistics := make(map[string]PartitionStats, len(e.stats))
	for id, s := range e.stats {
		statistics[id] = s
	}
	e.mu.RUnlock()

	sort.Slice(partitions, func(i, j int) bool {
		return partitions[i].ID < partitions[j].ID
	})

	decisions := make([]Decision, 0, len(partitions))
	for _, p := range partitions {
		s, exists := statistics[p.ID]
		if !exists {
			decisions = append(decisions, Decision{
				PartitionID: p.ID,
				Action:      ActionUncertain,
				Reason:      "partition statistics are missing",
			})
			continue
		}
		if s.Version < p.Version {
			decisions = append(decisions, Decision{
				PartitionID: p.ID,
				Action:      ActionUncertain,
				Reason:      "partition statistics are stale",
			})
			continue
		}
		if s.RowCount == 0 {
			decisions = append(decisions, Decision{
				PartitionID: p.ID,
				Action:      ActionPrune,
				Reason:      "partition is empty",
			})
			continue
		}

		if predicateMatches(p, plan.root) {
			decisions = append(decisions, Decision{
				PartitionID: p.ID,
				Action:      ActionScan,
				Reason:      "predicate may match partition",
			})
		} else {
			decisions = append(decisions, Decision{
				PartitionID: p.ID,
				Action:      ActionPrune,
				Reason:      "predicate cannot match partition",
			})
		}
	}
	return decisions, nil
}

func predicateMatches(p Partition, node *predicateNode) bool {
	switch node.op {
	case OpAnd:
		for _, child := range node.children {
			if !predicateMatches(p, child) {
				return false
			}
		}
		return true
	case OpOr:
		for _, child := range node.children {
			if predicateMatches(p, child) {
				return true
			}
		}
		return false
	case OpNot:
		return !predicateMatches(p, node.children[0])
	case OpIsNull:
		return p.Kind == KindNull || p.Nullable
	case OpIsNotNull:
		return p.Kind != KindNull
	}

	if p.Kind == KindNull {
		return false
	}

	switch p.Kind {
	case KindRange:
		return rangeMatches(p, node)
	case KindList:
		for _, value := range p.Values {
			if valueMatches(value, node) {
				return true
			}
		}
	}
	return false
}

func rangeMatches(p Partition, node *predicateNode) bool {
	switch node.op {
	case OpEq:
		return p.Min <= node.value && node.value <= p.Max
	case OpLt:
		return p.Min < node.value
	case OpLe:
		return p.Min <= node.value
	case OpGt:
		return p.Max > node.value
	case OpGe:
		return p.Max >= node.value
	default:
		return false
	}
}

func valueMatches(value int64, node *predicateNode) bool {
	switch node.op {
	case OpEq:
		return value == node.value
	case OpLt:
		return value < node.value
	case OpLe:
		return value <= node.value
	case OpGt:
		return value > node.value
	case OpGe:
		return value >= node.value
	default:
		return false
	}
}
