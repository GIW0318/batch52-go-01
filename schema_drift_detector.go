package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	ErrSourceRequired    = errors.New("data source is required")
	ErrSourceNotDeclared = errors.New("data source has no declaration")
	ErrInvalidField      = errors.New("invalid field declaration")
	ErrEmptyRecord       = errors.New("record has no fields")
	ErrInvalidTolerance  = errors.New("missing tolerance out of range")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

const (
	eventNewField      = "new_field"
	eventTypeWidened   = "type_widened"
	eventTypeConflict  = "type_conflict"
	eventMissingField  = "missing_field"
	eventQuotaExceeded = "quota_exceeded"

	snapshotVersion = 1
)

// FieldType is the value kind tracked for one dotted field path.
type FieldType int

const (
	TypeUnknown FieldType = iota
	TypeInt
	TypeFloat
	TypeString
	TypeBool
	TypeArray
)

// FieldDecl is one declared field of a data source.
type FieldDecl struct {
	Path string
	Type FieldType
}

// DriftEvent is one reported schema drift inside a closed window.
type DriftEvent struct {
	Path     string
	Kind     string
	Severity int
	Window   int
	Count    int
}

// FieldStat is the accumulated observation state of one field path.
type FieldStat struct {
	Path    string
	Seen    int
	Missing int
	Type    FieldType
	Kinds   map[string]int
}

// SourceReport summarises one data source.
type SourceReport struct {
	Source       string
	Observations int
	Window       int
	Fields       int
	Overflow     int
	Alerts       int
	MissingRate  map[string]float64
}

// DetectorConfig bounds the drift detector.
type DetectorConfig struct {
	WindowSize       int
	MaxFields        int
	AlertQuota       int
	MissingTolerance float64
}

type fieldState struct {
	Type    FieldType
	Seen    int
	Missing int
	Kinds   map[string]int
}

type sourceState struct {
	decl         map[string]FieldType
	fields       map[string]*fieldState
	overflow     map[string]int
	observations int
	window       int
	windowObs    int
	decisionObs  int
	tolerance    float64
	windowKinds  map[string]map[string]bool
	windowMiss   map[string]int
	pending      []DriftEvent
	seenAlerts   map[string]bool
	alerts       int
}

// SchemaDriftDetector compares collected records with declared field tables.
type SchemaDriftDetector struct {
	mu      sync.Mutex
	cfg     DetectorConfig
	sources map[string]*sourceState
}

func NewSchemaDriftDetector(cfg DetectorConfig) *SchemaDriftDetector {
	return &SchemaDriftDetector{
		cfg:     normalizeConfig(cfg),
		sources: make(map[string]*sourceState),
	}
}

func normalizeConfig(cfg DetectorConfig) DetectorConfig {
	if cfg.WindowSize <= 0 {
		cfg.WindowSize = 1
	}
	if cfg.MaxFields < 0 {
		cfg.MaxFields = 0
	}
	if cfg.AlertQuota < 0 {
		cfg.AlertQuota = 0
	}
	if math.IsNaN(cfg.MissingTolerance) || math.IsInf(cfg.MissingTolerance, 0) ||
		cfg.MissingTolerance < 0 || cfg.MissingTolerance > 1 {
		cfg.MissingTolerance = 0.9
	}
	return cfg
}

func validSource(source string) bool {
	return strings.TrimSpace(source) != ""
}

func validFieldType(t FieldType) bool {
	return t >= TypeInt && t <= TypeArray
}

func newSourceState(tolerance float64) *sourceState {
	return &sourceState{
		decl:        make(map[string]FieldType),
		fields:      make(map[string]*fieldState),
		overflow:    make(map[string]int),
		tolerance:   tolerance,
		windowKinds: make(map[string]map[string]bool),
		windowMiss:  make(map[string]int),
		seenAlerts:  make(map[string]bool),
	}
}

func newFieldState(t FieldType) *fieldState {
	return &fieldState{Type: t, Kinds: make(map[string]int)}
}

func (d *SchemaDriftDetector) Declare(source string, fields []FieldDecl) error {
	if !validSource(source) {
		return ErrSourceRequired
	}

	decl := make(map[string]FieldType, len(fields))
	for _, field := range fields {
		if strings.TrimSpace(field.Path) == "" || !validFieldType(field.Type) {
			return ErrInvalidField
		}
		if _, exists := decl[field.Path]; exists {
			return ErrInvalidField
		}
		decl[field.Path] = field.Type
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if d.sources == nil {
		d.sources = make(map[string]*sourceState)
	}
	ss, exists := d.sources[source]
	if !exists {
		ss = newSourceState(d.cfg.MissingTolerance)
		d.sources[source] = ss
	} else {
		ss.decisionObs = 0
		ss.windowKinds = make(map[string]map[string]bool)
		ss.windowMiss = make(map[string]int)
	}

	ss.decl = decl
	for _, fs := range ss.fields {
		fs.Type = TypeUnknown
	}
	for _, field := range fields {
		if fs, ok := ss.fields[field.Path]; ok {
			fs.Type = field.Type
			continue
		}
		if len(ss.fields) >= d.cfg.MaxFields {
			ss.overflow[field.Path]++
			continue
		}
		ss.fields[field.Path] = newFieldState(field.Type)
	}
	return nil
}

func (d *SchemaDriftDetector) Observe(source string, record map[string]any) error {
	if !validSource(source) {
		return ErrSourceRequired
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	ss, ok := d.sources[source]
	if !ok {
		return ErrSourceNotDeclared
	}
	if len(record) == 0 {
		return ErrEmptyRecord
	}

	observed := flattenRecord(record)

	ss.observations++
	ss.windowObs++
	ss.decisionObs++
	for _, path := range sortedObservedPaths(observed) {
		value := observed[path]
		declaredType, declared := ss.decl[path]
		fs, tracked := ss.fields[path]
		if !tracked {
			if len(ss.fields) >= d.cfg.MaxFields {
				ss.overflow[path]++
				continue
			}
			fs = newFieldState(declaredType)
			ss.fields[path] = fs
		}

		fs.Seen++
		if !declared {
			if recordWindowKind(ss, path, eventNewField) {
				fs.Kinds[eventNewField]++
			}
		}
		applyObservedType(ss, path, fs, value)
	}

	for path := range ss.decl {
		fs, tracked := ss.fields[path]
		if !tracked {
			continue
		}
		if _, present := observed[path]; present {
			continue
		}
		fs.Missing++
		ss.windowMiss[path]++
	}

	if ss.windowObs >= d.cfg.WindowSize {
		d.closeWindow(ss)
	}
	return nil
}

func recordWindowKind(ss *sourceState, path, kind string) bool {
	kinds := ss.windowKinds[path]
	if kinds == nil {
		kinds = make(map[string]bool)
		ss.windowKinds[path] = kinds
	}
	if kinds[kind] {
		return false
	}
	kinds[kind] = true
	return true
}

func applyObservedType(ss *sourceState, path string, fs *fieldState, observed observedValue) {
	conflicted := observed.conflict
	if observed.typ != TypeUnknown {
		switch {
		case fs.Type == TypeUnknown:
			fs.Type = observed.typ
		case observed.typ == fs.Type:
		case isWidening(fs.Type, observed.typ):
			if recordWindowKind(ss, path, eventTypeWidened) {
				fs.Kinds[eventTypeWidened]++
			}
			fs.Type = observed.typ
		default:
			conflicted = true
		}
	}
	if conflicted {
		if recordWindowKind(ss, path, eventTypeConflict) {
			fs.Kinds[eventTypeConflict]++
		}
	}
}

func isWidening(from, to FieldType) bool {
	if to == TypeArray && from != TypeArray && from != TypeUnknown {
		return true
	}
	return from == TypeInt && to == TypeFloat
}

func (d *SchemaDriftDetector) closeWindow(ss *sourceState) {
	window := ss.window
	events := make([]DriftEvent, 0, len(ss.windowKinds)+len(ss.windowMiss))

	paths := make([]string, 0, len(ss.windowKinds))
	for path := range ss.windowKinds {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		kinds := ss.windowKinds[path]
		hasTypeDrift := kinds[eventTypeWidened] || kinds[eventTypeConflict]
		if kinds[eventNewField] && !hasTypeDrift {
			events = append(events, DriftEvent{
				Path: path, Kind: eventNewField, Severity: 1, Window: window, Count: 1,
			})
		}
		if kinds[eventTypeWidened] {
			events = append(events, DriftEvent{
				Path: path, Kind: eventTypeWidened, Severity: 2, Window: window, Count: 1,
			})
		}
		if kinds[eventTypeConflict] {
			events = append(events, DriftEvent{
				Path: path, Kind: eventTypeConflict, Severity: 3, Window: window, Count: 1,
			})
		}
	}

	if ss.decisionObs > 0 {
		missingPaths := make([]string, 0, len(ss.windowMiss))
		for path := range ss.windowMiss {
			missingPaths = append(missingPaths, path)
		}
		sort.Strings(missingPaths)
		for _, path := range missingPaths {
			fs, tracked := ss.fields[path]
			if !tracked {
				continue
			}
			rate := float64(ss.windowMiss[path]) / float64(ss.decisionObs)
			if rate <= ss.tolerance {
				continue
			}
			fs.Kinds[eventMissingField]++
			events = append(events, DriftEvent{
				Path: path, Kind: eventMissingField, Severity: 2, Window: window, Count: 1,
			})
		}
	}

	sort.SliceStable(events, func(i, j int) bool {
		if events[i].Path != events[j].Path {
			return events[i].Path < events[j].Path
		}
		if events[i].Severity != events[j].Severity {
			return events[i].Severity < events[j].Severity
		}
		return events[i].Kind < events[j].Kind
	})

	if len(events) > d.cfg.AlertQuota {
		count := len(events)
		severity := 1
		for _, event := range events {
			if event.Severity > severity {
				severity = event.Severity
			}
		}
		events = []DriftEvent{{
			Kind: eventQuotaExceeded, Severity: severity, Window: window, Count: count,
		}}
	}

	for _, event := range events {
		key := alertKey(event.Window, event.Path, event.Kind)
		if ss.seenAlerts[key] {
			continue
		}
		ss.seenAlerts[key] = true
		ss.pending = append(ss.pending, event)
		ss.alerts++
	}

	ss.window++
	ss.windowObs = 0
	ss.decisionObs = 0
	ss.windowKinds = make(map[string]map[string]bool)
	ss.windowMiss = make(map[string]int)
}

func alertKey(window int, path, kind string) string {
	return strconv.Itoa(window) + "\x00" + path + "\x00" + kind
}

func (d *SchemaDriftDetector) Flush(source string) []DriftEvent {
	if !validSource(source) {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	ss, ok := d.sources[source]
	if !ok || len(ss.pending) == 0 {
		return nil
	}
	events := append([]DriftEvent(nil), ss.pending...)
	ss.pending = nil
	return events
}

func (d *SchemaDriftDetector) Drift(source string) []DriftEvent {
	if !validSource(source) {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	ss, ok := d.sources[source]
	if !ok || len(ss.pending) == 0 {
		return nil
	}
	return append([]DriftEvent(nil), ss.pending...)
}

func (d *SchemaDriftDetector) Report(source string) (SourceReport, error) {
	if !validSource(source) {
		return SourceReport{}, ErrSourceRequired
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	ss, ok := d.sources[source]
	if !ok {
		return SourceReport{}, ErrSourceNotDeclared
	}

	report := SourceReport{
		Source:       source,
		Observations: ss.observations,
		Window:       ss.window,
		Fields:       len(ss.fields),
		Overflow:     len(ss.overflow),
		Alerts:       ss.alerts,
		MissingRate:  make(map[string]float64, len(ss.fields)),
	}
	for path, fs := range ss.fields {
		fieldObservations := fs.Seen + fs.Missing
		if fieldObservations == 0 {
			report.MissingRate[path] = 0
			continue
		}
		report.MissingRate[path] = float64(fs.Missing) / float64(fieldObservations)
	}
	return report, nil
}

func (d *SchemaDriftDetector) Reset(source string) int {
	if !validSource(source) {
		return 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	ss, ok := d.sources[source]
	if !ok {
		return 0
	}
	removed := len(ss.fields)
	delete(d.sources, source)
	return removed
}

func (d *SchemaDriftDetector) SetTolerance(source string, rate float64) error {
	if !validSource(source) {
		return ErrSourceRequired
	}
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 || rate > 1 {
		return ErrInvalidTolerance
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	ss, ok := d.sources[source]
	if !ok {
		return ErrSourceNotDeclared
	}
	ss.tolerance = rate
	return nil
}

func (d *SchemaDriftDetector) FieldStat(source, path string) (FieldStat, bool) {
	if !validSource(source) || path == "" {
		return FieldStat{}, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	ss, ok := d.sources[source]
	if !ok {
		return FieldStat{}, false
	}
	fs, ok := ss.fields[path]
	if !ok {
		return FieldStat{}, false
	}
	kinds := make(map[string]int, len(fs.Kinds))
	for kind, count := range fs.Kinds {
		kinds[kind] = count
	}
	return FieldStat{
		Path: path, Seen: fs.Seen, Missing: fs.Missing, Type: fs.Type, Kinds: kinds,
	}, true
}

func (d *SchemaDriftDetector) Sources() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	sources := make([]string, 0, len(d.sources))
	for source := range d.sources {
		sources = append(sources, source)
	}
	sort.Strings(sources)
	return sources
}

type observedValue struct {
	typ      FieldType
	conflict bool
}

func flattenRecord(record map[string]any) map[string]observedValue {
	out := make(map[string]observedValue)
	keys := make([]string, 0, len(record))
	for key := range record {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if key == "" {
			continue
		}
		flattenValue(key, record[key], out)
	}
	return out
}

func flattenValue(path string, value any, out map[string]observedValue) {
	rv := reflect.ValueOf(value)
	for rv.IsValid() && (rv.Kind() == reflect.Interface || rv.Kind() == reflect.Pointer) {
		if rv.IsNil() {
			mergeObservedType(out, path, TypeUnknown, false)
			return
		}
		rv = rv.Elem()
	}
	if !rv.IsValid() {
		mergeObservedType(out, path, TypeUnknown, false)
		return
	}

	switch rv.Kind() {
	case reflect.Map:
		if rv.Type().Key().Kind() != reflect.String {
			mergeObservedType(out, path, TypeUnknown, false)
			return
		}
		if rv.Len() == 0 {
			return
		}
		iter := rv.MapRange()
		for iter.Next() {
			childPath := iter.Key().String()
			if path != "" {
				childPath = path + "." + childPath
			}
			flattenValue(childPath, iter.Value().Interface(), out)
		}
	case reflect.Slice, reflect.Array:
		flattenArray(path, rv, out)
	default:
		mergeObservedType(out, path, fieldTypeOfValue(value), false)
	}
}

func flattenArray(path string, rv reflect.Value, out map[string]observedValue) {
	hasObject := false
	hasScalar := false
	length := rv.Len()
	for i := 0; i < length; i++ {
		element := rv.Index(i)
		for element.IsValid() && (element.Kind() == reflect.Interface || element.Kind() == reflect.Pointer) {
			if element.IsNil() {
				hasScalar = true
				break
			}
			element = element.Elem()
		}
		if !element.IsValid() {
			continue
		}
		switch element.Kind() {
		case reflect.Map:
			hasObject = true
			flattenValue(path, element.Interface(), out)
		case reflect.Slice, reflect.Array:
			hasObject = true
			flattenArray(path, element, out)
		default:
			hasScalar = true
		}
	}
	if hasObject {
		if hasScalar {
			mergeObservedType(out, path, TypeArray, false)
		}
		return
	}
	mergeObservedType(out, path, TypeArray, false)
}

func fieldTypeOfValue(value any) FieldType {
	if value == nil {
		return TypeUnknown
	}
	if number, ok := value.(json.Number); ok {
		if strings.ContainsAny(string(number), ".eE") {
			return TypeFloat
		}
		return TypeInt
	}
	rv := reflect.ValueOf(value)
	for rv.IsValid() && (rv.Kind() == reflect.Interface || rv.Kind() == reflect.Pointer) {
		if rv.IsNil() {
			return TypeUnknown
		}
		rv = rv.Elem()
	}
	if !rv.IsValid() {
		return TypeUnknown
	}
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return TypeInt
	case reflect.Float32, reflect.Float64:
		return TypeFloat
	case reflect.String:
		return TypeString
	case reflect.Bool:
		return TypeBool
	case reflect.Slice, reflect.Array:
		return TypeArray
	default:
		return TypeUnknown
	}
}

func mergeObservedType(out map[string]observedValue, path string, typ FieldType, conflict bool) {
	current, ok := out[path]
	if !ok {
		out[path] = observedValue{typ: typ, conflict: conflict}
		return
	}
	current.conflict = current.conflict || conflict
	if typ == TypeUnknown || current.typ == typ {
		out[path] = current
		return
	}
	if current.typ == TypeUnknown {
		current.typ = typ
		out[path] = current
		return
	}
	if widened, ok := widerType(current.typ, typ); ok {
		current.typ = widened
		out[path] = current
		return
	}
	current.conflict = true
	out[path] = current
}

func widerType(a, b FieldType) (FieldType, bool) {
	if a == b {
		return a, true
	}
	if a == TypeArray || b == TypeArray {
		return TypeArray, true
	}
	if (a == TypeInt && b == TypeFloat) || (a == TypeFloat && b == TypeInt) {
		return TypeFloat, true
	}
	return TypeUnknown, false
}

func sortedObservedPaths(observed map[string]observedValue) []string {
	paths := make([]string, 0, len(observed))
	for path := range observed {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

type snapshotPayload struct {
	Version int                       `json:"version"`
	Sources map[string]snapshotSource `json:"sources"`
}

type snapshotSource struct {
	Decl         map[string]FieldType       `json:"decl"`
	Fields       map[string]snapshotField   `json:"fields"`
	Overflow     map[string]int             `json:"overflow"`
	Observations int                        `json:"observations"`
	Window       int                        `json:"window"`
	WindowObs    int                        `json:"window_obs"`
	DecisionObs  int                        `json:"decision_obs"`
	Tolerance    float64                    `json:"tolerance"`
	WindowKinds  map[string]map[string]bool `json:"window_kinds"`
	WindowMiss   map[string]int             `json:"window_miss"`
	Pending      []DriftEvent               `json:"pending"`
	SeenAlerts   map[string]bool            `json:"seen_alerts"`
	Alerts       int                        `json:"alerts"`
}

type snapshotField struct {
	Type    FieldType      `json:"type"`
	Seen    int            `json:"seen"`
	Missing int            `json:"missing"`
	Kinds   map[string]int `json:"kinds"`
}

func (d *SchemaDriftDetector) Snapshot() ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	payload := snapshotPayload{
		Version: snapshotVersion,
		Sources: make(map[string]snapshotSource, len(d.sources)),
	}
	for source, ss := range d.sources {
		snap := snapshotSource{
			Decl:         make(map[string]FieldType, len(ss.decl)),
			Fields:       make(map[string]snapshotField, len(ss.fields)),
			Overflow:     make(map[string]int, len(ss.overflow)),
			Observations: ss.observations,
			Window:       ss.window,
			WindowObs:    ss.windowObs,
			DecisionObs:  ss.decisionObs,
			Tolerance:    ss.tolerance,
			WindowKinds:  make(map[string]map[string]bool, len(ss.windowKinds)),
			WindowMiss:   make(map[string]int, len(ss.windowMiss)),
			Pending:      append([]DriftEvent(nil), ss.pending...),
			SeenAlerts:   make(map[string]bool, len(ss.seenAlerts)),
			Alerts:       ss.alerts,
		}
		for path, fieldType := range ss.decl {
			snap.Decl[path] = fieldType
		}
		for path, fs := range ss.fields {
			kinds := make(map[string]int, len(fs.Kinds))
			for kind, count := range fs.Kinds {
				kinds[kind] = count
			}
			snap.Fields[path] = snapshotField{
				Type: fs.Type, Seen: fs.Seen, Missing: fs.Missing, Kinds: kinds,
			}
		}
		for path, count := range ss.overflow {
			snap.Overflow[path] = count
		}
		for path, kinds := range ss.windowKinds {
			copied := make(map[string]bool, len(kinds))
			for kind, present := range kinds {
				copied[kind] = present
			}
			snap.WindowKinds[path] = copied
		}
		for path, count := range ss.windowMiss {
			snap.WindowMiss[path] = count
		}
		for key, present := range ss.seenAlerts {
			snap.SeenAlerts[key] = present
		}
		payload.Sources[source] = snap
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

func (d *SchemaDriftDetector) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion || payload.Sources == nil {
		return ErrBadSnapshot
	}

	restored := make(map[string]*sourceState, len(payload.Sources))
	for source, snap := range payload.Sources {
		ss, err := restoreSource(source, snap)
		if err != nil {
			return ErrBadSnapshot
		}
		restored[source] = ss
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	d.sources = restored
	return nil
}

func restoreSource(source string, snap snapshotSource) (*sourceState, error) {
	if !validSource(source) || snap.Observations < 0 || snap.Window < 0 ||
		snap.WindowObs < 0 || snap.DecisionObs < 0 || snap.DecisionObs > snap.WindowObs ||
		snap.Alerts < 0 || math.IsNaN(snap.Tolerance) || math.IsInf(snap.Tolerance, 0) ||
		snap.Tolerance < 0 || snap.Tolerance > 1 {
		return nil, ErrBadSnapshot
	}
	ss := newSourceState(snap.Tolerance)
	for path, fieldType := range snap.Decl {
		if strings.TrimSpace(path) == "" || !validFieldType(fieldType) {
			return nil, ErrBadSnapshot
		}
		ss.decl[path] = fieldType
	}
	for path, field := range snap.Fields {
		if path == "" || field.Type < TypeUnknown || field.Type > TypeArray ||
			field.Seen < 0 || field.Missing < 0 {
			return nil, ErrBadSnapshot
		}
		kinds := make(map[string]int, len(field.Kinds))
		for kind, count := range field.Kinds {
			if kind == "" || count < 0 {
				return nil, ErrBadSnapshot
			}
			kinds[kind] = count
		}
		ss.fields[path] = &fieldState{
			Type: field.Type, Seen: field.Seen, Missing: field.Missing, Kinds: kinds,
		}
	}
	for path, count := range snap.Overflow {
		if path == "" || count < 0 {
			return nil, ErrBadSnapshot
		}
		ss.overflow[path] = count
	}
	for path, kinds := range snap.WindowKinds {
		if path == "" {
			return nil, ErrBadSnapshot
		}
		copied := make(map[string]bool, len(kinds))
		for kind, present := range kinds {
			if kind == "" {
				return nil, ErrBadSnapshot
			}
			copied[kind] = present
		}
		ss.windowKinds[path] = copied
	}
	for path, count := range snap.WindowMiss {
		if path == "" || count < 0 || count > snap.DecisionObs {
			return nil, ErrBadSnapshot
		}
		ss.windowMiss[path] = count
	}
	for _, event := range snap.Pending {
		if event.Window < 0 || event.Count < 0 || event.Severity < 0 ||
			(event.Path == "" && event.Kind != eventQuotaExceeded) {
			return nil, ErrBadSnapshot
		}
		ss.pending = append(ss.pending, event)
	}
	for key, present := range snap.SeenAlerts {
		if key == "" || !present {
			return nil, ErrBadSnapshot
		}
		ss.seenAlerts[key] = true
	}
	ss.observations = snap.Observations
	ss.window = snap.Window
	ss.windowObs = snap.WindowObs
	ss.decisionObs = snap.DecisionObs
	ss.alerts = snap.Alerts
	return ss, nil
}
