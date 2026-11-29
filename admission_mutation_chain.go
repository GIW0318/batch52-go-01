package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"
	"sync"
)

var (
	ErrNilMutator        = errors.New("mutator is nil")
	ErrMutatorNameBlank  = errors.New("mutator name is blank")
	ErrMutatorExists     = errors.New("mutator already registered")
	ErrMutatorLimit      = errors.New("mutator limit reached")
	ErrObjectLimit       = errors.New("object limit reached")
	ErrUnknownMutator    = errors.New("mutator is not registered")
	ErrOrderMismatch     = errors.New("order must list every mutator exactly once")
	ErrInvalidObject     = errors.New("object kind or name is blank")
	ErrInvalidOp         = errors.New("unsupported admission operation")
	ErrInvalidNamespace  = errors.New("default namespace is blank")
	ErrUnknownPolicy     = errors.New("unknown failure policy")
	ErrMutatorFailed     = errors.New("mutator returned an error")
	ErrFieldConflict     = errors.New("mutators wrote conflicting values to one field")
	ErrPatchTooLarge     = errors.New("patch exceeds the field limit")
	ErrReinvokeExhausted = errors.New("reinvocation rounds exhausted")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Op is the admission operation kind.
type Op string

const (
	OpCreate Op = "CREATE"
	OpUpdate Op = "UPDATE"
)

// Policy selects how failures and field conflicts are handled.
type Policy string

const (
	PolicyStrict  Policy = "strict"
	PolicyLenient Policy = "lenient"
)

// Object is the request payload carried through the mutation chain.
type Object struct {
	APIVersion  string
	Kind        string
	Name        string
	Namespace   string
	Labels      map[string]string
	Annotations map[string]string
	Fields      map[string]string
}

// Patch is the change requested by one mutator.
type Patch struct {
	Fields      map[string]string
	Labels      map[string]string
	Annotations map[string]string
	Reinvoke    bool
}

// Mutator is one admission mutation step.
type Mutator interface {
	Name() string
	Mutate(obj Object) (Patch, error)
}

// Conflict records two mutators that wrote different values to one field.
type Conflict struct {
	Field  string
	First  string
	Second string
	Winner string
}

// Result is the outcome of one admission pass.
type Result struct {
	Object        Object
	Applied       []string
	Rejected      bool
	Reason        string
	Reinvocations int
	Pending       bool
	Conflicts     []Conflict
}

// Step is the explain output for one mutator.
type Step struct {
	Mutator string
	Fields  []string
	Applied bool
	Reason  string
}

// Stats accumulates admission audit counters.
type Stats struct {
	Admissions     int
	Rejections     int
	Reinvocations  int
	TrackedObjects int
}

// Config carries the hard caps of one chain.
type Config struct {
	MaxObjects        int
	MaxMutators       int
	MaxPatchFields    int
	MaxReinvokeRounds int
}

type objectKey struct {
	Kind      string
	Namespace string
	Name      string
}

type objectLock struct {
	mu sync.Mutex
}

type chainSnapshot struct {
	cfg       Config
	mutators  map[string]Mutator
	order     []string
	namespace string
	policy    Policy
}

// AdmissionMutationChain runs mutators in a declared order.
type AdmissionMutationChain struct {
	mu               sync.RWMutex
	cfg              Config
	mutators         map[string]Mutator
	registered       []string
	order            []string
	defaultNamespace string
	policy           Policy
	stats            Stats
	objectLocks      map[objectKey]*objectLock
}

func NewAdmissionMutationChain(cfg Config) *AdmissionMutationChain {
	return &AdmissionMutationChain{
		cfg:         cfg,
		mutators:    make(map[string]Mutator),
		policy:      PolicyStrict,
		objectLocks: make(map[objectKey]*objectLock),
	}
}

func (c *AdmissionMutationChain) AddMutator(m Mutator) error {
	if isNilMutator(m) {
		return ErrNilMutator
	}
	name := m.Name()
	if strings.TrimSpace(name) == "" {
		return ErrMutatorNameBlank
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, ok := c.mutators[name]; ok {
		return ErrMutatorExists
	}
	if len(c.mutators) >= c.cfg.MaxMutators {
		return ErrMutatorLimit
	}

	c.mutators[name] = m
	c.registered = append(c.registered, name)
	c.order = append(c.order, name)
	return nil
}

func (c *AdmissionMutationChain) Order(names []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	for _, name := range names {
		if _, ok := c.mutators[name]; !ok {
			return ErrUnknownMutator
		}
	}

	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		if _, ok := seen[name]; ok {
			return ErrOrderMismatch
		}
		seen[name] = struct{}{}
	}
	if len(names) != len(c.mutators) {
		return ErrOrderMismatch
	}

	next := append([]string(nil), names...)
	c.order = next
	return nil
}

func (c *AdmissionMutationChain) Admit(obj Object, op Op) (Result, error) {
	snap := c.snapshot()

	if !validObject(obj) {
		c.recordAdmission(Result{}, ErrInvalidObject)
		return Result{}, ErrInvalidObject
	}
	if op != OpCreate && op != OpUpdate {
		c.recordAdmission(Result{}, ErrInvalidOp)
		return Result{}, ErrInvalidOp
	}

	obj = injectNamespace(obj, snap.namespace)
	lock, err := c.acquireObjectLock(keyForObject(obj), true)
	if err != nil {
		c.recordAdmission(Result{}, err)
		return Result{}, err
	}

	result, _, passErr := executePass(snap, obj, 0, nil, true)
	lock.mu.Unlock()

	c.recordAdmission(result, passErr)
	return result, passErr
}

func (c *AdmissionMutationChain) DryRun(obj Object, op Op) (Result, error) {
	snap := c.snapshot()

	if !validObject(obj) {
		return Result{}, ErrInvalidObject
	}
	if op != OpCreate && op != OpUpdate {
		return Result{}, ErrInvalidOp
	}

	obj = injectNamespace(obj, snap.namespace)
	lock, _ := c.acquireObjectLock(keyForObject(obj), false)
	if lock != nil {
		defer lock.mu.Unlock()
	}

	result, _, err := executePass(snap, obj, 0, nil, true)
	return result, err
}

func (c *AdmissionMutationChain) Reinvoke(result Result) (Result, error) {
	if !result.Pending {
		return cloneResult(result), nil
	}

	snap := c.snapshot()
	if !validObject(result.Object) {
		c.recordRejection()
		rejected := cloneResult(result)
		rejected.Rejected = true
		rejected.Pending = false
		rejected.Reason = ErrInvalidObject.Error()
		return rejected, ErrInvalidObject
	}

	if result.Reinvocations >= snap.cfg.MaxReinvokeRounds {
		if snap.policy == PolicyStrict {
			c.recordRejection()
			rejected := cloneResult(result)
			rejected.Rejected = true
			rejected.Pending = false
			rejected.Reason = ErrReinvokeExhausted.Error()
			return rejected, ErrReinvokeExhausted
		}
		accepted := cloneResult(result)
		accepted.Pending = false
		return accepted, nil
	}

	obj := injectNamespace(result.Object, snap.namespace)
	lock, err := c.acquireObjectLock(keyForObject(obj), true)
	if err != nil {
		c.recordRejection()
		rejected := cloneResult(result)
		rejected.Rejected = true
		rejected.Pending = false
		rejected.Reason = err.Error()
		return rejected, err
	}

	next, _, passErr := executePass(snap, obj, result.Reinvocations+1, result.Conflicts, true)
	lock.mu.Unlock()

	c.mu.Lock()
	c.stats.Reinvocations++
	if passErr != nil || next.Rejected {
		c.stats.Rejections++
	}
	c.mu.Unlock()

	return next, passErr
}

func (c *AdmissionMutationChain) Explain(obj Object) ([]Step, error) {
	if !validObject(obj) {
		return nil, ErrInvalidObject
	}

	snap := c.snapshot()
	obj = injectNamespace(obj, snap.namespace)
	return explainPass(snap, obj)
}

func (c *AdmissionMutationChain) SetDefaultNamespace(ns string) error {
	if strings.TrimSpace(ns) == "" {
		return ErrInvalidNamespace
	}
	c.mu.Lock()
	c.defaultNamespace = ns
	c.mu.Unlock()
	return nil
}

func (c *AdmissionMutationChain) SetFailurePolicy(p Policy) error {
	if p != PolicyStrict && p != PolicyLenient {
		return ErrUnknownPolicy
	}
	c.mu.Lock()
	c.policy = p
	c.mu.Unlock()
	return nil
}

func (c *AdmissionMutationChain) Stats() Stats {
	c.mu.RLock()
	defer c.mu.RUnlock()
	stats := c.stats
	stats.TrackedObjects = len(c.objectLocks)
	return stats
}

const snapshotVersion = 1

type snapshotDocument struct {
	Version          int      `json:"version"`
	Mutators         []string `json:"mutators"`
	Order            []string `json:"order"`
	DefaultNamespace string   `json:"defaultNamespace"`
	Policy           Policy   `json:"policy"`
	Checksum         string   `json:"checksum"`
}

func (c *AdmissionMutationChain) Snapshot() ([]byte, error) {
	c.mu.RLock()
	doc := snapshotDocument{
		Version:          snapshotVersion,
		Mutators:         append([]string(nil), c.registered...),
		Order:            append([]string(nil), c.order...),
		DefaultNamespace: c.defaultNamespace,
		Policy:           c.policy,
	}
	c.mu.RUnlock()

	doc.Checksum = snapshotChecksum(doc)
	data, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (c *AdmissionMutationChain) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var doc snapshotDocument
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&doc); err != nil {
		return ErrBadSnapshot
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return ErrBadSnapshot
	}
	if doc.Version != snapshotVersion || doc.Checksum == "" || doc.Checksum != snapshotChecksum(doc) {
		return ErrBadSnapshot
	}
	if doc.Policy != PolicyStrict && doc.Policy != PolicyLenient {
		return ErrBadSnapshot
	}
	if doc.DefaultNamespace != "" && strings.TrimSpace(doc.DefaultNamespace) == "" {
		return ErrBadSnapshot
	}
	if !validNameList(doc.Mutators) || !orderMatchesNames(doc.Order, doc.Mutators) {
		return ErrBadSnapshot
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if !sameNames(doc.Mutators, c.registered) {
		return ErrBadSnapshot
	}
	nextOrder := append([]string(nil), doc.Order...)
	c.order = nextOrder
	c.defaultNamespace = doc.DefaultNamespace
	c.policy = doc.Policy
	return nil
}

type writerValue struct {
	name  string
	value string
}

type patchEntry struct {
	category string
	field    string
	value    string
}

func executePass(snap chainSnapshot, obj Object, rounds int, prior []Conflict, enforceReinvoke bool) (Result, []Step, error) {
	result := Result{
		Object:        cloneObject(obj),
		Reinvocations: rounds,
		Conflicts:     cloneConflicts(prior),
	}
	steps := make([]Step, 0, len(snap.order))
	writers := make(map[string]writerValue)
	seenFields := make(map[string]struct{})
	pendingRequest := false

	for _, name := range snap.order {
		mutator := snap.mutators[name]
		patch, err := mutator.Mutate(cloneObject(result.Object))
		step := Step{Mutator: name}

		if err != nil {
			if snap.policy == PolicyStrict {
				step.Reason = err.Error()
				steps = append(steps, step)
				result.Rejected = true
				result.Reason = fmt.Sprintf("mutator %s failed: %v", name, err)
				result.Pending = false
				return result, steps, ErrMutatorFailed
			}
			step.Reason = err.Error()
			steps = append(steps, step)
			continue
		}

		entries := entriesForPatch(patch)
		if err := checkPatchFieldLimit(entries, seenFields, snap.cfg.MaxPatchFields); err != nil {
			step.Reason = err.Error()
			steps = append(steps, step)
			result.Rejected = true
			result.Reason = err.Error()
			result.Pending = false
			return result, steps, err
		}

		var conflicts []Conflict
		for _, entry := range entries {
			key := writerKey(entry)
			if previous, ok := writers[key]; ok && previous.value != entry.value {
				conflicts = append(conflicts, Conflict{
					Field:  entry.field,
					First:  previous.name,
					Second: name,
					Winner: name,
				})
			}
		}

		if len(conflicts) > 0 {
			result.Conflicts = append(result.Conflicts, conflicts...)
			if snap.policy == PolicyStrict {
				step.Reason = ErrFieldConflict.Error()
				steps = append(steps, step)
				result.Rejected = true
				result.Reason = fmt.Sprintf("field conflict at %s between %s and %s", conflicts[0].Field, conflicts[0].First, conflicts[0].Second)
				result.Pending = false
				return result, steps, ErrFieldConflict
			}
		}

		for _, entry := range entries {
			seenFields[writerKey(entry)] = struct{}{}
			writers[writerKey(entry)] = writerValue{name: name, value: entry.value}
		}

		changed := applyEntries(&result.Object, entries)
		if len(changed) > 0 {
			result.Applied = append(result.Applied, name)
			step.Fields = changed
			step.Applied = true
		} else {
			step.Reason = "no changes"
		}
		if patch.Reinvoke {
			pendingRequest = true
		}
		steps = append(steps, step)
	}

	if !pendingRequest {
		result.Pending = false
		return result, steps, nil
	}

	if enforceReinvoke && rounds >= snap.cfg.MaxReinvokeRounds {
		if snap.policy == PolicyStrict {
			result.Rejected = true
			result.Pending = false
			result.Reason = ErrReinvokeExhausted.Error()
			return result, steps, ErrReinvokeExhausted
		}
		result.Pending = false
		return result, steps, nil
	}

	result.Pending = true
	return result, steps, nil
}

func explainPass(snap chainSnapshot, obj Object) ([]Step, error) {
	result := Result{Object: cloneObject(obj)}
	steps := make([]Step, 0, len(snap.order))
	writers := make(map[string]writerValue)
	seenFields := make(map[string]struct{})
	pendingRequest := false

	for i, name := range snap.order {
		mutator := snap.mutators[name]
		patch, err := mutator.Mutate(cloneObject(result.Object))
		step := Step{Mutator: name}

		if err != nil {
			step.Reason = err.Error()
			steps = append(steps, step)
			if snap.policy == PolicyStrict {
				steps = appendNotExecuted(steps, snap.order[i+1:])
				return steps, ErrMutatorFailed
			}
			continue
		}

		entries := entriesForPatch(patch)
		if err := checkPatchFieldLimit(entries, seenFields, snap.cfg.MaxPatchFields); err != nil {
			step.Reason = err.Error()
			steps = append(steps, step)
			steps = appendNotExecuted(steps, snap.order[i+1:])
			return steps, err
		}

		var conflicts []Conflict
		for _, entry := range entries {
			key := writerKey(entry)
			if previous, ok := writers[key]; ok && previous.value != entry.value {
				conflicts = append(conflicts, Conflict{
					Field:  entry.field,
					First:  previous.name,
					Second: name,
					Winner: name,
				})
			}
		}
		if len(conflicts) > 0 && snap.policy == PolicyStrict {
			step.Reason = ErrFieldConflict.Error()
			steps = append(steps, step)
			steps = appendNotExecuted(steps, snap.order[i+1:])
			return steps, ErrFieldConflict
		}

		for _, entry := range entries {
			seenFields[writerKey(entry)] = struct{}{}
			writers[writerKey(entry)] = writerValue{name: name, value: entry.value}
		}

		changed := applyEntries(&result.Object, entries)
		if len(changed) > 0 {
			step.Fields = changed
			step.Applied = true
		} else {
			step.Reason = "no changes"
		}
		if patch.Reinvoke {
			pendingRequest = true
		}
		steps = append(steps, step)
	}

	if pendingRequest && 0 >= snap.cfg.MaxReinvokeRounds && snap.policy == PolicyStrict {
		return steps, ErrReinvokeExhausted
	}
	return steps, nil
}

func (c *AdmissionMutationChain) snapshot() chainSnapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()
	mutators := make(map[string]Mutator, len(c.mutators))
	for name, mutator := range c.mutators {
		mutators[name] = mutator
	}
	return chainSnapshot{
		cfg:       c.cfg,
		mutators:  mutators,
		order:     append([]string(nil), c.order...),
		namespace: c.defaultNamespace,
		policy:    c.policy,
	}
}

func (c *AdmissionMutationChain) acquireObjectLock(key objectKey, reserve bool) (*objectLock, error) {
	c.mu.Lock()
	if lock, ok := c.objectLocks[key]; ok {
		c.mu.Unlock()
		lock.mu.Lock()
		return lock, nil
	}
	if reserve {
		if len(c.objectLocks) >= c.cfg.MaxObjects {
			c.mu.Unlock()
			return nil, ErrObjectLimit
		}
		lock := &objectLock{}
		c.objectLocks[key] = lock
		c.mu.Unlock()
		lock.mu.Lock()
		return lock, nil
	}
	c.mu.Unlock()
	return nil, nil
}

func (c *AdmissionMutationChain) recordAdmission(result Result, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil && !result.Rejected {
		c.stats.Admissions++
		return
	}
	c.stats.Rejections++
}

func (c *AdmissionMutationChain) recordRejection() {
	c.mu.Lock()
	c.stats.Rejections++
	c.mu.Unlock()
}

func validObject(obj Object) bool {
	return strings.TrimSpace(obj.Kind) != "" && strings.TrimSpace(obj.Name) != ""
}

func keyForObject(obj Object) objectKey {
	return objectKey{Kind: obj.Kind, Namespace: obj.Namespace, Name: obj.Name}
}

func injectNamespace(obj Object, namespace string) Object {
	if namespace != "" && strings.TrimSpace(obj.Namespace) == "" {
		obj.Namespace = namespace
	}
	return obj
}

func cloneObject(obj Object) Object {
	return Object{
		APIVersion:  obj.APIVersion,
		Kind:        obj.Kind,
		Name:        obj.Name,
		Namespace:   obj.Namespace,
		Labels:      cloneMap(obj.Labels),
		Annotations: cloneMap(obj.Annotations),
		Fields:      cloneMap(obj.Fields),
	}
}

func cloneMap(src map[string]string) map[string]string {
	if src == nil {
		return nil
	}
	dst := make(map[string]string, len(src))
	for key, value := range src {
		dst[key] = value
	}
	return dst
}

func cloneConflicts(src []Conflict) []Conflict {
	if src == nil {
		return nil
	}
	return append([]Conflict(nil), src...)
}

func cloneResult(src Result) Result {
	src.Object = cloneObject(src.Object)
	src.Applied = append([]string(nil), src.Applied...)
	src.Conflicts = cloneConflicts(src.Conflicts)
	return src
}

func isNilMutator(m Mutator) bool {
	if m == nil {
		return true
	}
	value := reflect.ValueOf(m)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

func entriesForPatch(patch Patch) []patchEntry {
	entries := make([]patchEntry, 0, len(patch.Fields)+len(patch.Labels)+len(patch.Annotations))
	entries = appendMapEntries(entries, "fields", patch.Fields)
	entries = appendMapEntries(entries, "labels", patch.Labels)
	entries = appendMapEntries(entries, "annotations", patch.Annotations)
	return entries
}

func appendMapEntries(entries []patchEntry, category string, values map[string]string) []patchEntry {
	if len(values) == 0 {
		return entries
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		entries = append(entries, patchEntry{category: category, field: key, value: values[key]})
	}
	return entries
}

func writerKey(entry patchEntry) string {
	return entry.category + "\x00" + entry.field
}

func checkPatchFieldLimit(entries []patchEntry, seen map[string]struct{}, max int) error {
	added := make(map[string]struct{})
	for _, entry := range entries {
		key := writerKey(entry)
		if _, ok := seen[key]; ok {
			continue
		}
		added[key] = struct{}{}
	}
	if len(seen)+len(added) > max {
		return ErrPatchTooLarge
	}
	return nil
}

func applyEntries(obj *Object, entries []patchEntry) []string {
	changed := make([]string, 0, len(entries))
	for _, entry := range entries {
		var target map[string]string
		switch entry.category {
		case "fields":
			if obj.Fields == nil {
				obj.Fields = make(map[string]string)
			}
			target = obj.Fields
		case "labels":
			if obj.Labels == nil {
				obj.Labels = make(map[string]string)
			}
			target = obj.Labels
		case "annotations":
			if obj.Annotations == nil {
				obj.Annotations = make(map[string]string)
			}
			target = obj.Annotations
		}
		current, exists := target[entry.field]
		if exists && current == entry.value {
			continue
		}
		target[entry.field] = entry.value
		changed = append(changed, entry.field)
	}
	sort.Strings(changed)
	return changed
}

func appendNotExecuted(steps []Step, names []string) []Step {
	for _, name := range names {
		steps = append(steps, Step{Mutator: name, Reason: "not executed"})
	}
	return steps
}

func snapshotChecksum(doc snapshotDocument) string {
	doc.Checksum = ""
	data, _ := json.Marshal(doc)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func validNameList(names []string) bool {
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			return false
		}
		if _, ok := seen[name]; ok {
			return false
		}
		seen[name] = struct{}{}
	}
	return true
}

func orderMatchesNames(order, names []string) bool {
	if len(order) != len(names) {
		return false
	}
	available := make(map[string]struct{}, len(names))
	for _, name := range names {
		available[name] = struct{}{}
	}
	seen := make(map[string]struct{}, len(order))
	for _, name := range order {
		if _, ok := available[name]; !ok {
			return false
		}
		if _, ok := seen[name]; ok {
			return false
		}
		seen[name] = struct{}{}
	}
	return true
}

func sameNames(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	leftSet := make(map[string]struct{}, len(left))
	for _, name := range left {
		leftSet[name] = struct{}{}
	}
	rightSet := make(map[string]struct{}, len(right))
	for _, name := range right {
		rightSet[name] = struct{}{}
	}
	if len(leftSet) != len(rightSet) {
		return false
	}
	for name := range leftSet {
		if _, ok := rightSet[name]; !ok {
			return false
		}
	}
	return true
}
