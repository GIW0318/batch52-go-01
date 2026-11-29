package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidRecord   = errors.New("invalid access record")
	ErrInvalidMethod   = errors.New("invalid http method")
	ErrInvalidPath     = errors.New("invalid path")
	ErrDuplicateSpec   = errors.New("duplicate endpoint spec")
	ErrUnknownEndpoint = errors.New("unknown endpoint")
	ErrInvalidReason   = errors.New("invalid retirement reason")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")

	ErrCapacityExceeded = errors.New("capacity exceeded")
	ErrEndpointCapacity = errors.New("endpoint capacity exceeded")
	ErrSpecCapacity     = errors.New("inventory capacity exceeded")

	ErrTooManyEndpoints = ErrEndpointCapacity
	ErrTooManySpecs     = ErrSpecCapacity
)

// Endpoint states reported by Classify.
const (
	StateShadow         State = "shadow"
	StateRegistered     State = "registered"
	StateDormant        State = "dormant"
	StateMethodMismatch State = "method_mismatch"
	StateRetired        State = "retired"
)

// State is the lifecycle classification of one endpoint.
type State string

// Delta kinds reported by Compare.
const (
	DeltaNew            = "new"
	DeltaUnregistered   = "unregistered"
	DeltaDormant        = "dormant"
	DeltaMethodMismatch = "method_mismatch"
)

// Placeholders used by path normalization.
const (
	PlaceholderID   = "{id}"
	PlaceholderUUID = "{uuid}"
	PlaceholderHex  = "{hex}"
)

// Record is one observed access log line.
type Record struct {
	Tenant string
	Method string
	Path   string
	Query  string
	Status int
	At     int64
}

// Template is the normalized form of one request path.
type Template struct {
	Text         string
	Segments     []string
	Placeholders int
}

// Endpoint is one method plus template identity. Endpoint is also used as the
// aggregate row returned by Cluster.
type Endpoint struct {
	Key      string
	Tenant   string
	Method   string
	Template string
	Hits     int
	FirstAt  int64
	LastAt   int64
}

// Spec is one entry of the registered API inventory.
type Spec struct {
	Tenant string
	Method string
	Path   string
}

// Delta is one difference between the observed endpoints and the inventory.
type Delta struct {
	Endpoint string
	Kind     string
	Method   string
	Detail   string
}

// Summary is the per tenant rollup.
type Summary struct {
	Tenant     string
	Endpoints  int
	Shadow     int
	Dormant    int
	MethodMiss int
}

// Config carries the observation window and the dormant window count.
//
// MaxEndpoints and MaxSpecs are optional. If they are omitted, conservative
// process-local defaults are used. EndpointLimit and SpecLimit are accepted as
// aliases for callers that prefer the shorter names.
type Config struct {
	WindowSeconds  int64
	DormantWindows int

	MaxEndpoints  int
	MaxSpecs      int
	MaxRecords    int
	EndpointLimit int
	SpecLimit     int
}

type endpointID struct {
	Tenant   string
	Method   string
	Template string
}

func (id endpointID) key() string {
	return id.Method + " " + id.Template
}

type specID endpointID

type retirement struct {
	Reason string
}

// ShadowApiDiscoverer is safe for concurrent ingestion, reads, snapshots and
// whole-state restores.
type ShadowApiDiscoverer struct {
	mu        sync.RWMutex
	cfg       Config
	records   []Record
	endpoints map[endpointID]Endpoint
	specs     map[specID]Spec
	retired   map[endpointID]retirement
}

const (
	defaultMaxEndpoints = 10000
	defaultMaxSpecs     = 10000
)

var (
	uuidSegment = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	hexSegment  = regexp.MustCompile(`^[0-9a-fA-F]{16,}$`)
)

var allowedMethods = map[string]struct{}{
	"GET":     {},
	"POST":    {},
	"PUT":     {},
	"PATCH":   {},
	"DELETE":  {},
	"HEAD":    {},
	"OPTIONS": {},
	"TRACE":   {},
	"CONNECT": {},
}

func NewShadowApiDiscoverer(cfg Config) *ShadowApiDiscoverer {
	return &ShadowApiDiscoverer{
		cfg:       cfg,
		endpoints: make(map[endpointID]Endpoint),
		specs:     make(map[specID]Spec),
		retired:   make(map[endpointID]retirement),
	}
}

func canonicalMethod(method string) (string, bool) {
	method = strings.TrimSpace(method)
	_, ok := allowedMethods[method]
	return method, ok
}

func normalizeTenant(tenant string) (string, bool) {
	tenant = strings.TrimSpace(tenant)
	return tenant, tenant != ""
}

// Normalize strips query/fragment suffixes and trailing slashes, then replaces
// path parameters by their stable template placeholders.
func (d *ShadowApiDiscoverer) Normalize(path string) (Template, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return Template{}, ErrInvalidPath
	}

	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	if path == "" || !strings.HasPrefix(path, "/") {
		return Template{}, ErrInvalidPath
	}

	path = strings.TrimRight(path, "/")
	if path == "" {
		path = "/"
	}
	if path == "/" {
		return Template{Text: "/", Segments: []string{}, Placeholders: 0}, nil
	}

	raw := strings.Split(strings.TrimPrefix(path, "/"), "/")
	segments := make([]string, 0, len(raw))
	placeholders := 0
	for _, segment := range raw {
		switch {
		case segment == PlaceholderID, segment == PlaceholderUUID, segment == PlaceholderHex:
			placeholders++
		case isVersionSegment(segment):
			// Version identifiers are meaningful route segments, not ids.
		case uuidSegment.MatchString(segment):
			segment = PlaceholderUUID
			placeholders++
		case isDigits(segment):
			segment = PlaceholderID
			placeholders++
		case isHexSegment(segment):
			segment = PlaceholderHex
			placeholders++
		}
		segments = append(segments, segment)
	}

	return Template{
		Text:         "/" + strings.Join(segments, "/"),
		Segments:     segments,
		Placeholders: placeholders,
	}, nil
}

func isVersionSegment(segment string) bool {
	return len(segment) >= 2 &&
		(segment[0] == 'v' || segment[0] == 'V') &&
		segment[1] >= '0' && segment[1] <= '9'
}

func isDigits(segment string) bool {
	if segment == "" {
		return false
	}
	for _, r := range segment {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isHexSegment(segment string) bool {
	return len(segment) >= 16 && hexSegment.MatchString(segment)
}

func (d *ShadowApiDiscoverer) Ingest(rec Record) error {
	tenant, ok := normalizeTenant(rec.Tenant)
	if !ok {
		return ErrInvalidRecord
	}
	if strings.TrimSpace(rec.Method) == "" || strings.TrimSpace(rec.Path) == "" {
		return ErrInvalidRecord
	}
	method, ok := canonicalMethod(rec.Method)
	if !ok {
		return ErrInvalidMethod
	}
	tmpl, err := d.Normalize(rec.Path)
	if err != nil {
		return err
	}

	rec.Tenant = tenant
	rec.Method = method
	rec.Path = strings.TrimSpace(rec.Path)
	id := endpointID{Tenant: tenant, Method: method, Template: tmpl.Text}

	d.mu.Lock()
	defer d.mu.Unlock()

	if limit := d.maxRecordsLocked(); limit > 0 && len(d.records) >= limit {
		return fmt.Errorf("%w: record limit reached", ErrCapacityExceeded)
	}

	ep, exists := d.endpoints[id]
	if !exists {
		if limit := d.maxEndpointsLocked(); limit > 0 && len(d.endpoints) >= limit {
			return fmt.Errorf("%w: %w", ErrCapacityExceeded, ErrEndpointCapacity)
		}
		ep = Endpoint{
			Key:      id.key(),
			Tenant:   tenant,
			Method:   method,
			Template: tmpl.Text,
			Hits:     1,
			FirstAt:  rec.At,
			LastAt:   rec.At,
		}
	} else {
		ep.Hits++
		if rec.At < ep.FirstAt {
			ep.FirstAt = rec.At
		}
		if rec.At > ep.LastAt {
			ep.LastAt = rec.At
		}
	}
	d.endpoints[id] = ep
	d.records = append(d.records, rec)
	return nil
}

// Cluster returns the aggregate of all observed endpoints for a normalized
// template. With a single endpoint it returns that exact endpoint row; with
// several methods/tenants it still sums all template hits.
func (d *ShadowApiDiscoverer) Cluster(tmpl Template) (Endpoint, error) {
	normalized, err := d.Normalize(tmpl.Text)
	if err != nil {
		return Endpoint{}, err
	}

	d.mu.RLock()
	defer d.mu.RUnlock()

	var found []Endpoint
	for _, ep := range d.endpoints {
		if ep.Template == normalized.Text {
			found = append(found, ep)
		}
	}
	if len(found) == 0 {
		return Endpoint{}, ErrUnknownEndpoint
	}
	if len(found) == 1 {
		return found[0], nil
	}

	sort.Slice(found, func(i, j int) bool {
		if found[i].Tenant != found[j].Tenant {
			return found[i].Tenant < found[j].Tenant
		}
		return found[i].Key < found[j].Key
	})
	agg := Endpoint{Template: normalized.Text, Hits: 0, FirstAt: found[0].FirstAt, LastAt: found[0].LastAt}
	sameTenant, sameMethod := true, true
	for i, ep := range found {
		agg.Hits += ep.Hits
		if ep.FirstAt < agg.FirstAt {
			agg.FirstAt = ep.FirstAt
		}
		if ep.LastAt > agg.LastAt {
			agg.LastAt = ep.LastAt
		}
		if i > 0 && ep.Tenant != found[0].Tenant {
			sameTenant = false
		}
		if i > 0 && ep.Method != found[0].Method {
			sameMethod = false
		}
	}
	if sameTenant {
		agg.Tenant = found[0].Tenant
	}
	if sameMethod {
		agg.Method = found[0].Method
	}
	if sameTenant && sameMethod {
		agg.Key = found[0].Key
	}
	return agg, nil
}

func normalizedSpec(spec Spec, normalize func(string) (Template, error)) (Spec, specID, error) {
	tenant, ok := normalizeTenant(spec.Tenant)
	if !ok || strings.TrimSpace(spec.Method) == "" {
		return Spec{}, specID{}, ErrInvalidRecord
	}
	if strings.TrimSpace(spec.Path) == "" {
		return Spec{}, specID{}, ErrInvalidPath
	}
	method, ok := canonicalMethod(spec.Method)
	if !ok {
		return Spec{}, specID{}, ErrInvalidMethod
	}
	tmpl, err := normalize(spec.Path)
	if err != nil {
		return Spec{}, specID{}, err
	}
	canonical := Spec{Tenant: tenant, Method: method, Path: tmpl.Text}
	id := specID{Tenant: tenant, Method: method, Template: tmpl.Text}
	return canonical, id, nil
}

func (d *ShadowApiDiscoverer) Register(specs []Spec) error {
	canonical := make([]Spec, 0, len(specs))
	ids := make([]specID, 0, len(specs))
	seen := make(map[specID]struct{}, len(specs))

	for _, spec := range specs {
		c, id, err := normalizedSpec(spec, d.Normalize)
		if err != nil {
			return err
		}
		if _, exists := seen[id]; exists {
			return ErrDuplicateSpec
		}
		seen[id] = struct{}{}
		canonical = append(canonical, c)
		ids = append(ids, id)
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	newCount := 0
	for _, id := range ids {
		if _, exists := d.specs[id]; exists {
			return ErrDuplicateSpec
		}
		newCount++
	}
	if limit := d.maxSpecsLocked(); limit > 0 && len(d.specs)+newCount > limit {
		return fmt.Errorf("%w: %w", ErrCapacityExceeded, ErrSpecCapacity)
	}
	for i, id := range ids {
		d.specs[id] = canonical[i]
	}
	return nil
}

func (d *ShadowApiDiscoverer) Compare(tenant string) ([]Delta, error) {
	tenant = strings.TrimSpace(tenant)

	d.mu.RLock()
	defer d.mu.RUnlock()

	latest := d.latestAtLocked(tenant)
	ids := d.unionIDsLocked(tenant)
	deltas := make([]Delta, 0)
	for _, id := range ids {
		if _, retired := d.retired[id]; retired {
			continue
		}
		state := d.classifyIDLocked(id, latest)
		switch state {
		case StateShadow:
			ep := d.endpoints[id]
			kind := DeltaUnregistered
			detail := "observed before the current window"
			if d.isNewLocked(ep, latest) {
				kind = DeltaNew
				detail = "first observed in the current window"
			}
			deltas = append(deltas, Delta{
				Endpoint: id.key(),
				Kind:     kind,
				Method:   id.Method,
				Detail:   detail,
			})
		case StateDormant:
			deltas = append(deltas, Delta{
				Endpoint: id.key(),
				Kind:     DeltaDormant,
				Method:   id.Method,
				Detail:   "no observed traffic in the dormant window",
			})
		case StateMethodMismatch:
			deltas = append(deltas, Delta{
				Endpoint: id.key(),
				Kind:     DeltaMethodMismatch,
				Method:   id.Method,
				Detail:   "registered methods: " + strings.Join(d.registeredMethodsLocked(id.Tenant, id.Template), ","),
			})
		}
	}
	sort.Slice(deltas, func(i, j int) bool {
		if deltas[i].Endpoint != deltas[j].Endpoint {
			return deltas[i].Endpoint < deltas[j].Endpoint
		}
		return deltas[i].Kind < deltas[j].Kind
	})
	return deltas, nil
}

func (d *ShadowApiDiscoverer) Classify(endpoint string) (State, error) {
	method, tmpl, err := d.parseEndpoint(endpoint)
	if err != nil {
		return "", err
	}

	d.mu.RLock()
	defer d.mu.RUnlock()

	ids := d.matchingIDsLocked(method, tmpl)
	if len(ids) == 0 {
		return "", ErrUnknownEndpoint
	}
	for _, id := range ids {
		state := d.classifyIDLocked(id, d.latestAtLocked(id.Tenant))
		if state != "" {
			return state, nil
		}
	}
	return "", ErrUnknownEndpoint
}

func (d *ShadowApiDiscoverer) Promote(endpoint string, spec Spec) error {
	method, tmpl, err := d.parseEndpoint(endpoint)
	if err != nil {
		return err
	}

	specMethod := strings.TrimSpace(spec.Method)
	if specMethod == "" {
		specMethod = method
	}
	specMethod, ok := canonicalMethod(specMethod)
	if !ok {
		return ErrInvalidMethod
	}

	specTmpl := tmpl
	if strings.TrimSpace(spec.Path) != "" {
		normalizedPath, err := d.Normalize(spec.Path)
		if err != nil {
			return err
		}
		specTmpl = normalizedPath.Text
	}
	if specMethod != method || specTmpl != tmpl {
		return fmt.Errorf("%w: promoted spec does not match endpoint", ErrUnknownEndpoint)
	}
	tenant, hasTenant := normalizeTenant(spec.Tenant)

	d.mu.Lock()
	defer d.mu.Unlock()

	candidates := d.matchingIDsLocked(method, tmpl)
	if len(candidates) == 0 {
		return ErrUnknownEndpoint
	}

	if !hasTenant {
		if len(candidates) != 1 {
			return fmt.Errorf("%w: tenant is required for an ambiguous endpoint", ErrUnknownEndpoint)
		}
		tenant = candidates[0].Tenant
	} else {
		found := false
		for _, candidate := range candidates {
			if candidate.Tenant == tenant {
				found = true
				break
			}
		}
		if !found {
			return ErrUnknownEndpoint
		}
	}

	id := specID{Tenant: tenant, Method: method, Template: tmpl}
	normalized := Spec{Tenant: tenant, Method: method, Path: tmpl}
	if _, exists := d.specs[id]; exists {
		if _, retired := d.retired[endpointID(id)]; !retired {
			return ErrDuplicateSpec
		}
		delete(d.retired, endpointID(id))
		return nil
	}
	if limit := d.maxSpecsLocked(); limit > 0 && len(d.specs) >= limit {
		return fmt.Errorf("%w: %w", ErrCapacityExceeded, ErrSpecCapacity)
	}
	d.specs[id] = normalized
	return nil
}

func (d *ShadowApiDiscoverer) Retire(endpoint string, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ErrInvalidReason
	}
	method, tmpl, err := d.parseEndpoint(endpoint)
	if err != nil {
		return err
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	ids := d.matchingIDsLocked(method, tmpl)
	if len(ids) == 0 {
		return ErrUnknownEndpoint
	}
	for _, id := range ids {
		d.retired[id] = retirement{Reason: reason}
	}
	return nil
}

func (d *ShadowApiDiscoverer) Report(tenant string) (Summary, error) {
	tenant = strings.TrimSpace(tenant)

	d.mu.RLock()
	defer d.mu.RUnlock()

	latest := d.latestAtLocked(tenant)
	ids := d.unionIDsLocked(tenant)
	summary := Summary{Tenant: tenant, Endpoints: len(ids)}
	for _, id := range ids {
		switch d.classifyIDLocked(id, latest) {
		case StateShadow:
			summary.Shadow++
		case StateDormant:
			summary.Dormant++
		case StateMethodMismatch:
			summary.MethodMiss++
		}
	}
	return summary, nil
}

func (d *ShadowApiDiscoverer) Snapshot() ([]byte, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	payload := diskSnapshot{
		Version:   1,
		Config:    d.cfg,
		Records:   append([]Record(nil), d.records...),
		Endpoints: make([]Endpoint, 0, len(d.endpoints)),
		Specs:     make([]Spec, 0, len(d.specs)),
		Retired:   make([]diskRetirement, 0, len(d.retired)),
	}
	for _, ep := range d.endpoints {
		payload.Endpoints = append(payload.Endpoints, ep)
	}
	for _, spec := range d.specs {
		payload.Specs = append(payload.Specs, spec)
	}
	for id, retired := range d.retired {
		payload.Retired = append(payload.Retired, diskRetirement{
			Tenant:   id.Tenant,
			Method:   id.Method,
			Template: id.Template,
			Reason:   retired.Reason,
		})
	}
	sort.Slice(payload.Endpoints, func(i, j int) bool {
		if payload.Endpoints[i].Tenant != payload.Endpoints[j].Tenant {
			return payload.Endpoints[i].Tenant < payload.Endpoints[j].Tenant
		}
		return payload.Endpoints[i].Key < payload.Endpoints[j].Key
	})
	sort.Slice(payload.Specs, func(i, j int) bool {
		if payload.Specs[i].Tenant != payload.Specs[j].Tenant {
			return payload.Specs[i].Tenant < payload.Specs[j].Tenant
		}
		if payload.Specs[i].Method != payload.Specs[j].Method {
			return payload.Specs[i].Method < payload.Specs[j].Method
		}
		return payload.Specs[i].Path < payload.Specs[j].Path
	})
	sort.Slice(payload.Retired, func(i, j int) bool {
		if payload.Retired[i].Tenant != payload.Retired[j].Tenant {
			return payload.Retired[i].Tenant < payload.Retired[j].Tenant
		}
		if payload.Retired[i].Method != payload.Retired[j].Method {
			return payload.Retired[i].Method < payload.Retired[j].Method
		}
		return payload.Retired[i].Template < payload.Retired[j].Template
	})

	return json.Marshal(payload)
}

func (d *ShadowApiDiscoverer) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var payload diskSnapshot
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if payload.Version != 1 {
		return fmt.Errorf("%w: unsupported snapshot version", ErrBadSnapshot)
	}
	if payload.Config.WindowSeconds < 0 || payload.Config.DormantWindows < 0 {
		return fmt.Errorf("%w: invalid config", ErrBadSnapshot)
	}
	if payload.Config.MaxEndpoints < 0 || payload.Config.MaxSpecs < 0 || payload.Config.MaxRecords < 0 ||
		payload.Config.EndpointLimit < 0 || payload.Config.SpecLimit < 0 {
		return fmt.Errorf("%w: invalid capacity config", ErrBadSnapshot)
	}

	records := make([]Record, 0, len(payload.Records))
	endpoints := make(map[endpointID]Endpoint, len(payload.Endpoints))
	specs := make(map[specID]Spec, len(payload.Specs))
	retired := make(map[endpointID]retirement, len(payload.Retired))

	for _, rec := range payload.Records {
		tenant, ok := normalizeTenant(rec.Tenant)
		if !ok || strings.TrimSpace(rec.Method) == "" || strings.TrimSpace(rec.Path) == "" {
			return fmt.Errorf("%w: invalid record", ErrBadSnapshot)
		}
		method, ok := canonicalMethod(rec.Method)
		if !ok {
			return fmt.Errorf("%w: invalid record method", ErrBadSnapshot)
		}
		if _, err := d.Normalize(rec.Path); err != nil {
			return fmt.Errorf("%w: invalid record path", ErrBadSnapshot)
		}
		rec.Tenant = tenant
		rec.Method = method
		rec.Path = strings.TrimSpace(rec.Path)
		records = append(records, rec)
	}

	for _, ep := range payload.Endpoints {
		tenant, ok := normalizeTenant(ep.Tenant)
		if !ok || ep.Hits < 1 || ep.FirstAt > ep.LastAt {
			return fmt.Errorf("%w: invalid endpoint", ErrBadSnapshot)
		}
		method, ok := canonicalMethod(ep.Method)
		if !ok {
			return fmt.Errorf("%w: invalid endpoint method", ErrBadSnapshot)
		}
		tmpl, err := d.Normalize(ep.Template)
		if err != nil || tmpl.Text != ep.Template || ep.Key != method+" "+tmpl.Text {
			return fmt.Errorf("%w: invalid endpoint template", ErrBadSnapshot)
		}
		id := endpointID{Tenant: tenant, Method: method, Template: tmpl.Text}
		if _, exists := endpoints[id]; exists {
			return fmt.Errorf("%w: duplicate endpoint", ErrBadSnapshot)
		}
		ep.Tenant, ep.Method, ep.Key = tenant, method, id.key()
		endpoints[id] = ep
	}

	for _, spec := range payload.Specs {
		normalized, id, err := normalizedSpec(spec, d.Normalize)
		if err != nil || normalized.Path != spec.Path || normalized.Tenant != spec.Tenant || normalized.Method != spec.Method {
			return fmt.Errorf("%w: invalid inventory spec", ErrBadSnapshot)
		}
		if _, exists := specs[id]; exists {
			return fmt.Errorf("%w: duplicate inventory spec", ErrBadSnapshot)
		}
		specs[id] = normalized
	}

	for _, item := range payload.Retired {
		tenant, ok := normalizeTenant(item.Tenant)
		method, validMethod := canonicalMethod(item.Method)
		tmpl, err := d.Normalize(item.Template)
		if !ok || !validMethod || err != nil || tmpl.Text != item.Template || strings.TrimSpace(item.Reason) == "" {
			return fmt.Errorf("%w: invalid retirement", ErrBadSnapshot)
		}
		id := endpointID{Tenant: tenant, Method: method, Template: tmpl.Text}
		if _, exists := endpoints[id]; !exists {
			if _, exists := specs[specID(id)]; !exists {
				return fmt.Errorf("%w: retirement refers to unknown endpoint", ErrBadSnapshot)
			}
		}
		if _, exists := retired[id]; exists {
			return fmt.Errorf("%w: duplicate retirement", ErrBadSnapshot)
		}
		retired[id] = retirement{Reason: strings.TrimSpace(item.Reason)}
	}

	// The endpoint rows are a materialized view of the access records. Reject a
	// snapshot whose two representations disagree instead of trusting corrupt
	// counters.
	recounted := make(map[endpointID]Endpoint)
	for _, rec := range records {
		tmpl, _ := d.Normalize(rec.Path)
		id := endpointID{Tenant: rec.Tenant, Method: rec.Method, Template: tmpl.Text}
		ep, exists := recounted[id]
		if !exists {
			ep = Endpoint{
				Key: id.key(), Tenant: id.Tenant, Method: id.Method,
				Template: id.Template, Hits: 1, FirstAt: rec.At, LastAt: rec.At,
			}
		} else {
			ep.Hits++
			if rec.At < ep.FirstAt {
				ep.FirstAt = rec.At
			}
			if rec.At > ep.LastAt {
				ep.LastAt = rec.At
			}
		}
		recounted[id] = ep
	}
	if len(recounted) != len(endpoints) {
		return fmt.Errorf("%w: endpoint count disagrees with records", ErrBadSnapshot)
	}
	for id, ep := range recounted {
		stored, ok := endpoints[id]
		if !ok || stored.Hits != ep.Hits || stored.FirstAt != ep.FirstAt || stored.LastAt != ep.LastAt {
			return fmt.Errorf("%w: endpoint summary disagrees with records", ErrBadSnapshot)
		}
	}

	cfg := payload.Config
	if limit := cfgEndpointLimit(cfg); limit > 0 && len(endpoints) > limit {
		return fmt.Errorf("%w: endpoint state exceeds configured limit", ErrBadSnapshot)
	}
	if limit := cfgSpecLimit(cfg); limit > 0 && len(specs) > limit {
		return fmt.Errorf("%w: inventory state exceeds configured limit", ErrBadSnapshot)
	}
	if limit := cfg.MaxRecords; limit > 0 && len(records) > limit {
		return fmt.Errorf("%w: record state exceeds configured limit", ErrBadSnapshot)
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	d.cfg = cfg
	d.records = records
	d.endpoints = endpoints
	d.specs = specs
	d.retired = retired
	return nil
}

func (d *ShadowApiDiscoverer) parseEndpoint(endpoint string) (string, string, error) {
	endpoint = strings.TrimSpace(endpoint)
	index := strings.IndexByte(endpoint, ' ')
	if index <= 0 || index == len(endpoint)-1 {
		return "", "", ErrUnknownEndpoint
	}
	method, ok := canonicalMethod(endpoint[:index])
	if !ok {
		return "", "", ErrInvalidMethod
	}
	tmpl, err := d.Normalize(strings.TrimSpace(endpoint[index+1:]))
	if err != nil {
		return "", "", err
	}
	return method, tmpl.Text, nil
}

func (d *ShadowApiDiscoverer) matchingIDsLocked(method, tmpl string) []endpointID {
	seen := make(map[endpointID]struct{})
	for id := range d.endpoints {
		if id.Method == method && id.Template == tmpl {
			seen[id] = struct{}{}
		}
	}
	for id := range d.specs {
		if id.Method == method && id.Template == tmpl {
			seen[endpointID(id)] = struct{}{}
		}
	}
	for id := range d.retired {
		if id.Method == method && id.Template == tmpl {
			seen[id] = struct{}{}
		}
	}
	ids := make([]endpointID, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if ids[i].Tenant != ids[j].Tenant {
			return ids[i].Tenant < ids[j].Tenant
		}
		return ids[i].key() < ids[j].key()
	})
	return ids
}

func (d *ShadowApiDiscoverer) unionIDsLocked(tenant string) []endpointID {
	seen := make(map[endpointID]struct{})
	for id := range d.endpoints {
		if id.Tenant == tenant {
			seen[id] = struct{}{}
		}
	}
	for id := range d.specs {
		if id.Tenant == tenant {
			seen[endpointID(id)] = struct{}{}
		}
	}
	for id := range d.retired {
		if id.Tenant == tenant {
			seen[id] = struct{}{}
		}
	}
	ids := make([]endpointID, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if ids[i].Method != ids[j].Method {
			return ids[i].Method < ids[j].Method
		}
		return ids[i].Template < ids[j].Template
	})
	return ids
}

func (d *ShadowApiDiscoverer) classifyIDLocked(id endpointID, latest int64) State {
	if _, retired := d.retired[id]; retired {
		return StateRetired
	}

	ep, observed := d.endpoints[id]
	if _, registered := d.specs[specID(id)]; registered {
		if !observed || !d.isActiveLocked(ep, latest) {
			return StateDormant
		}
		return StateRegistered
	}
	if observed {
		if len(d.registeredMethodsLocked(id.Tenant, id.Template)) > 0 {
			return StateMethodMismatch
		}
		return StateShadow
	}
	return ""
}

func (d *ShadowApiDiscoverer) registeredMethodsLocked(tenant, tmpl string) []string {
	methods := make([]string, 0)
	for id := range d.specs {
		if id.Tenant != tenant || id.Template != tmpl {
			continue
		}
		if _, retired := d.retired[endpointID(id)]; retired {
			continue
		}
		methods = append(methods, id.Method)
	}
	sort.Strings(methods)
	return methods
}

func (d *ShadowApiDiscoverer) latestAtLocked(tenant string) int64 {
	var latest int64
	have := false
	for id, ep := range d.endpoints {
		if id.Tenant != tenant {
			continue
		}
		if !have || ep.LastAt > latest {
			latest = ep.LastAt
			have = true
		}
	}
	return latest
}

func (d *ShadowApiDiscoverer) isActiveLocked(ep Endpoint, latest int64) bool {
	windows := d.cfg.DormantWindows
	if windows <= 0 {
		windows = 1
	}
	span := int64(windows) * d.cfg.WindowSeconds
	if span < 0 {
		span = 0
	}
	return ep.LastAt >= latest-span
}

func (d *ShadowApiDiscoverer) isNewLocked(ep Endpoint, latest int64) bool {
	window := d.cfg.WindowSeconds
	if window < 0 {
		window = 0
	}
	return ep.FirstAt >= latest-window
}

func (d *ShadowApiDiscoverer) maxEndpointsLocked() int {
	return cfgEndpointLimit(d.cfg)
}

func (d *ShadowApiDiscoverer) maxSpecsLocked() int {
	return cfgSpecLimit(d.cfg)
}

func (d *ShadowApiDiscoverer) maxRecordsLocked() int {
	if d.cfg.MaxRecords > 0 {
		return d.cfg.MaxRecords
	}
	return 0
}

func cfgEndpointLimit(cfg Config) int {
	if cfg.MaxEndpoints > 0 {
		return cfg.MaxEndpoints
	}
	if cfg.EndpointLimit > 0 {
		return cfg.EndpointLimit
	}
	return defaultMaxEndpoints
}

func cfgSpecLimit(cfg Config) int {
	if cfg.MaxSpecs > 0 {
		return cfg.MaxSpecs
	}
	if cfg.SpecLimit > 0 {
		return cfg.SpecLimit
	}
	return defaultMaxSpecs
}

type diskSnapshot struct {
	Version   int              `json:"version"`
	Config    Config           `json:"config"`
	Records   []Record         `json:"records"`
	Endpoints []Endpoint       `json:"endpoints"`
	Specs     []Spec           `json:"specs"`
	Retired   []diskRetirement `json:"retired,omitempty"`
}

type diskRetirement struct {
	Tenant   string `json:"tenant"`
	Method   string `json:"method"`
	Template string `json:"template"`
	Reason   string `json:"reason"`
}
