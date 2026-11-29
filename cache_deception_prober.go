package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	ErrInvalidOptions   = errors.New("invalid prober options")
	ErrInvalidResource  = errors.New("invalid resource")
	ErrUnknownResource  = errors.New("resource is not registered")
	ErrMissingFetcher   = errors.New("fetcher is not configured")
	ErrInvalidField     = errors.New("invalid dynamic field name")
	ErrInvalidCandidate = errors.New("invalid candidate")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Candidate variants produced by Generate.
const (
	VariantSuffix    = "suffix"
	VariantPathParam = "path_param"
	VariantDelimiter = "delimiter"
	VariantCase      = "case"
)

// Cache status values captured from the edge.
const (
	CacheHit  = "hit"
	CacheMiss = "miss"
)

// Verdict kinds reported by Classify.
const (
	KindDeception  = "deception"
	KindSuspicious = "suspicious"
	KindPublic     = "public"
	KindMiss       = "miss"
	KindKeyDefect  = "cache_key_defect"
)

const (
	snapshotVersion = 1
	maxCleanPasses  = 32
)

// Options configures candidate generation.
type Options struct {
	StaticSuffixes []string
	Delimiters     []string
	MaxCandidates  int
}

// Resource is one read only resource that may be abusively cached.
type Resource struct {
	ID          string
	Path        string
	AuthOnly    bool
	ContentType string
}

// Candidate is one confusion path derived from a resource.
type Candidate struct {
	ID         string
	ResourceID string
	Path       string
	Variant    string
	CacheKey   string
}

// FetchRequest is the controlled request sent to the edge.
type FetchRequest struct {
	Path          string
	Authenticated bool
	Method        string
	Accept        string
	CacheKey      string
	Purge         bool
}

// FetchResponse is the captured edge reply.
type FetchResponse struct {
	Status      int
	CacheStatus string
	Body        string
	ContentType string
	Vary        string
	CacheKey    string
	Layer       string
	Written     bool
	Purged      bool
	Remaining   int
}

// Fetcher sends one request through the edge.
type Fetcher interface {
	Fetch(req FetchRequest) (FetchResponse, error)
}

// Observation is the normalized view of one prime or probe reply.
type Observation struct {
	CandidateID   string
	Path          string
	Authenticated bool
	AuthOnly      bool
	Status        int
	CacheStatus   string
	Body          string
	ContentType   string
	Vary          string
	CacheKey      string
	Layer         string
	Stored        bool
	Dynamic       []string
}

// Verdict is the classification of one candidate.
type Verdict struct {
	CandidateID string
	ResourceID  string
	Path        string
	Kind        string
	Reason      string
	Evidence    []string
}

// CleanResult is the purge outcome on one cache layer.
type CleanResult struct {
	Path      string
	Layer     string
	Purged    bool
	Remaining int
}

type observationRecord struct {
	Length  int
	Digest  string
	Headers map[string]string
}

// CacheDeceptionProber tests whether authenticated responses are cached and
// readable anonymously.
type CacheDeceptionProber struct {
	mu sync.RWMutex

	options   Options
	fetcher   Fetcher
	resources map[string]Resource
	order     []string

	candidates map[string]Candidate
	orderCand  []string
	cacheKeys  map[string]string

	// cacheLayers and layerOrder remember every layer observed for a candidate.
	// A candidate can be seen at the edge and at an upstream cache.
	cacheLayers map[string]map[string]string
	layerOrder  map[string][]string
	primePaths  map[string]string

	suppressed []string
	verdicts   map[string]Verdict
	records    map[string]map[string]observationRecord
}

// NewCacheDeceptionProber validates the options and returns an empty prober.
func NewCacheDeceptionProber(opts Options) (*CacheDeceptionProber, error) {
	if !validOptions(opts) {
		return nil, fmt.Errorf("%w: static suffixes and a positive candidate limit are required", ErrInvalidOptions)
	}
	return &CacheDeceptionProber{
		options: Options{
			StaticSuffixes: append([]string(nil), opts.StaticSuffixes...),
			Delimiters:     append([]string(nil), opts.Delimiters...),
			MaxCandidates:  opts.MaxCandidates,
		},
		resources:   make(map[string]Resource),
		candidates:  make(map[string]Candidate),
		cacheKeys:   make(map[string]string),
		cacheLayers: make(map[string]map[string]string),
		layerOrder:  make(map[string][]string),
		primePaths:  make(map[string]string),
		verdicts:    make(map[string]Verdict),
		records:     make(map[string]map[string]observationRecord),
	}, nil
}

func validOptions(opts Options) bool {
	return len(opts.StaticSuffixes) > 0 && opts.MaxCandidates > 0
}

// SetFetcher installs the edge fetcher.
func (p *CacheDeceptionProber) SetFetcher(f Fetcher) error {
	if p == nil {
		return fmt.Errorf("%w: nil prober", ErrInvalidOptions)
	}
	if f == nil {
		return fmt.Errorf("%w: nil fetcher", ErrMissingFetcher)
	}
	p.mu.Lock()
	p.fetcher = f
	p.mu.Unlock()
	return nil
}

// AddResource registers one read only resource.
func (p *CacheDeceptionProber) AddResource(r Resource) error {
	if p == nil || strings.TrimSpace(r.ID) == "" || !strings.HasPrefix(r.Path, "/") {
		return fmt.Errorf("%w: id must be non-empty and path must be absolute", ErrInvalidResource)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureMapsLocked()
	if _, exists := p.resources[r.ID]; !exists {
		p.order = append(p.order, r.ID)
	}
	p.resources[r.ID] = r
	return nil
}

// Generate builds the confusion path candidates of one resource.
func (p *CacheDeceptionProber) Generate(resourceID string) ([]Candidate, error) {
	if p == nil {
		return nil, fmt.Errorf("%w: nil prober", ErrUnknownResource)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureMapsLocked()
	if !validOptions(p.options) {
		return nil, fmt.Errorf("%w: prober has no usable generation options", ErrInvalidOptions)
	}

	resource, ok := p.resources[resourceID]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownResource, resourceID)
	}

	all := make([]Candidate, 0, len(p.options.StaticSuffixes)+len(p.options.Delimiters)+3)
	for i, suffix := range p.options.StaticSuffixes {
		all = append(all, Candidate{
			ID:         candidateID(resourceID, VariantSuffix, i),
			ResourceID: resourceID,
			Path:       appendBeforeQuery(resource.Path, suffix),
			Variant:    VariantSuffix,
		})
	}

	all = append(all, Candidate{
		ID:         candidateID(resourceID, VariantPathParam, 0),
		ResourceID: resourceID,
		Path:       appendPathParameter(resource.Path),
		Variant:    VariantPathParam,
	})

	for i, delimiter := range p.options.Delimiters {
		all = append(all, Candidate{
			ID:         candidateID(resourceID, VariantDelimiter, i),
			ResourceID: resourceID,
			Path:       appendBeforeQuery(resource.Path, delimiter),
			Variant:    VariantDelimiter,
		})
	}

	caseSuffix := strings.ToUpper(p.options.StaticSuffixes[0])
	all = append(all, Candidate{
		ID:         candidateID(resourceID, VariantCase, 0),
		ResourceID: resourceID,
		Path:       appendBeforeQuery(resource.Path, caseSuffix),
		Variant:    VariantCase,
	})

	if len(all) > p.options.MaxCandidates {
		all = all[:p.options.MaxCandidates]
	}

	for i := range all {
		if previous, exists := p.candidates[all[i].ID]; exists && previous.Path == all[i].Path {
			all[i].CacheKey = previous.CacheKey
		}
		if _, exists := p.candidates[all[i].ID]; !exists {
			p.orderCand = append(p.orderCand, all[i].ID)
		}
		p.candidates[all[i].ID] = all[i]
	}
	return append([]Candidate(nil), all...), nil
}

func candidateID(resourceID, variant string, index int) string {
	return resourceID + ":" + variant + ":" + strconv.Itoa(index)
}

func appendBeforeQuery(path, suffix string) string {
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		return path[:i] + suffix + path[i:]
	}
	return path + suffix
}

func appendPathParameter(path string) string {
	if strings.Contains(path, "?") {
		return path + "&probe=1"
	}
	return path + "?probe=1"
}

// Prime requests a candidate with the authenticated identity.
func (p *CacheDeceptionProber) Prime(cand Candidate) (Observation, error) {
	p.mu.RLock()
	fetcher := p.fetcher
	if fetcher == nil {
		p.mu.RUnlock()
		return Observation{}, fmt.Errorf("%w", ErrMissingFetcher)
	}
	candidate, resource, err := p.resolveCandidateLocked(cand)
	if err != nil {
		p.mu.RUnlock()
		return Observation{}, err
	}
	suppressed := append([]string(nil), p.suppressed...)
	p.mu.RUnlock()

	response, err := fetcher.Fetch(FetchRequest{
		Path:          candidate.Path,
		Authenticated: true,
		Method:        "GET",
		Accept:        resource.ContentType,
		CacheKey:      candidate.CacheKey,
	})
	if err != nil {
		return Observation{}, err
	}

	body, dynamic := normalizeBody(response.Body, suppressed)
	observation := Observation{
		CandidateID:   candidate.ID,
		Path:          candidate.Path,
		Authenticated: true,
		AuthOnly:      resource.AuthOnly,
		Status:        response.Status,
		CacheStatus:   response.CacheStatus,
		Body:          body,
		ContentType:   response.ContentType,
		Vary:          response.Vary,
		CacheKey:      response.CacheKey,
		Layer:         responseLayer(response.Layer, response.CacheKey),
		Stored:        response.Written,
		Dynamic:       dynamic,
	}

	p.mu.Lock()
	p.storeObservationLocked(candidate, observation, true, response)
	p.mu.Unlock()
	return observation, nil
}

// Probe requests a candidate anonymously and reports the cache outcome.
func (p *CacheDeceptionProber) Probe(cand Candidate) (Observation, error) {
	p.mu.RLock()
	fetcher := p.fetcher
	if fetcher == nil {
		p.mu.RUnlock()
		return Observation{}, fmt.Errorf("%w", ErrMissingFetcher)
	}
	candidate, resource, err := p.resolveCandidateLocked(cand)
	if err != nil {
		p.mu.RUnlock()
		return Observation{}, err
	}
	cacheKey, primed := p.cacheKeys[candidate.ID]
	primePath := p.primePaths[candidate.ID]
	suppressed := append([]string(nil), p.suppressed...)
	p.mu.RUnlock()

	if !primed || cacheKey == "" || primePath == "" {
		return Observation{}, fmt.Errorf("%w: candidate has not been primed with a usable cache key", ErrInvalidCandidate)
	}

	response, err := fetcher.Fetch(FetchRequest{
		Path:          primePath,
		Authenticated: false,
		Method:        "GET",
		Accept:        resource.ContentType,
		CacheKey:      cacheKey,
	})
	if err != nil {
		return Observation{}, err
	}

	body, dynamic := normalizeBody(response.Body, suppressed)
	observation := Observation{
		CandidateID:   candidate.ID,
		Path:          primePath,
		Authenticated: false,
		AuthOnly:      resource.AuthOnly,
		Status:        response.Status,
		CacheStatus:   response.CacheStatus,
		Body:          body,
		ContentType:   response.ContentType,
		Vary:          response.Vary,
		CacheKey:      response.CacheKey,
		Layer:         responseLayer(response.Layer, response.CacheKey),
		Dynamic:       dynamic,
	}

	p.mu.Lock()
	p.storeObservationLocked(candidate, observation, false, response)
	p.mu.Unlock()
	return observation, nil
}

func (p *CacheDeceptionProber) resolveCandidateLocked(cand Candidate) (Candidate, Resource, error) {
	if strings.TrimSpace(cand.ID) == "" {
		return Candidate{}, Resource{}, fmt.Errorf("%w: candidate id is empty", ErrInvalidCandidate)
	}
	if previous, ok := p.candidates[cand.ID]; ok {
		if cand.ResourceID == "" {
			cand.ResourceID = previous.ResourceID
		}
		if cand.Path == "" {
			cand.Path = previous.Path
		}
		if cand.Variant == "" {
			cand.Variant = previous.Variant
		}
		if cand.CacheKey == "" {
			cand.CacheKey = previous.CacheKey
		}
	}
	if cand.ResourceID == "" {
		return Candidate{}, Resource{}, fmt.Errorf("%w: candidate resource id is empty", ErrInvalidCandidate)
	}
	resource, ok := p.resources[cand.ResourceID]
	if !ok {
		return Candidate{}, Resource{}, fmt.Errorf("%w: %s", ErrUnknownResource, cand.ResourceID)
	}
	if cand.Path == "" || !strings.HasPrefix(cand.Path, "/") {
		return Candidate{}, Resource{}, fmt.Errorf("%w: candidate path must be absolute", ErrInvalidCandidate)
	}
	return cand, resource, nil
}

func (p *CacheDeceptionProber) storeObservationLocked(candidate Candidate, observation Observation, prime bool, response FetchResponse) {
	p.ensureMapsLocked()
	if prime {
		p.primePaths[candidate.ID] = observation.Path
		if observation.CacheKey != "" {
			p.cacheKeys[candidate.ID] = observation.CacheKey
			if stored, ok := p.candidates[candidate.ID]; ok {
				stored.CacheKey = observation.CacheKey
				p.candidates[candidate.ID] = stored
			}
		}
	}

	layer := observation.Layer
	if layer == "" {
		layer = responseLayer("", observation.CacheKey)
	}
	if layer != "" {
		keys := p.cacheLayers[candidate.ID]
		if keys == nil {
			keys = make(map[string]string)
			p.cacheLayers[candidate.ID] = keys
		}
		if _, exists := keys[layer]; !exists {
			p.layerOrder[candidate.ID] = append(p.layerOrder[candidate.ID], layer)
		}
		key := observation.CacheKey
		if key == "" {
			key = p.cacheKeys[candidate.ID]
		}
		if prime || keys[layer] == "" {
			keys[layer] = key
		}
	}

	kind := "probe"
	if prime {
		kind = "prime"
	}
	records := p.records[candidate.ID]
	if records == nil {
		records = make(map[string]observationRecord)
		p.records[candidate.ID] = records
	}
	sum := sha256.Sum256([]byte(observation.Body))
	records[kind] = observationRecord{
		Length: len(response.Body),
		Digest: hex.EncodeToString(sum[:]),
		Headers: map[string]string{
			"content-type": observation.ContentType,
			"vary":         observation.Vary,
			"cache-status": observation.CacheStatus,
		},
	}
}

func responseLayer(layer, cacheKey string) string {
	if layer = strings.TrimSpace(layer); layer != "" {
		return layer
	}
	if i := strings.Index(cacheKey, ":"); i > 0 {
		return cacheKey[:i]
	}
	return ""
}

// Classify turns one prime and probe pair into a verdict.
func (p *CacheDeceptionProber) Classify(prime, probe Observation) (Verdict, error) {
	if prime.CandidateID != "" && probe.CandidateID != "" && prime.CandidateID != probe.CandidateID {
		return Verdict{}, fmt.Errorf("%w: prime and probe candidate ids differ", ErrInvalidCandidate)
	}
	if prime.Path != "" && probe.Path != "" && prime.Path != probe.Path {
		return Verdict{}, fmt.Errorf("%w: prime and probe paths differ", ErrInvalidCandidate)
	}

	candidateID := prime.CandidateID
	if candidateID == "" {
		candidateID = probe.CandidateID
	}
	if candidateID == "" {
		return Verdict{}, fmt.Errorf("%w: candidate id is empty", ErrInvalidCandidate)
	}

	p.mu.RLock()
	suppressed := append([]string(nil), p.suppressed...)
	candidate := p.candidates[candidateID]
	resource, hasResource := p.resources[candidate.ResourceID]
	p.mu.RUnlock()

	normalizedPrime, removedPrime := normalizeBody(prime.Body, suppressed)
	normalizedProbe, removedProbe := normalizeBody(probe.Body, suppressed)
	differences := normalizedDifferences(prime, probe, normalizedPrime, normalizedProbe)
	dynamic := uniqueStrings(append(append(append([]string(nil), prime.Dynamic...), probe.Dynamic...), append(removedPrime, removedProbe...)...))

	path := prime.Path
	if path == "" {
		path = probe.Path
	}
	if path == "" {
		path = candidate.Path
	}
	resourceID := candidate.ResourceID

	authOnly := prime.AuthOnly || probe.AuthOnly
	if hasResource {
		authOnly = resource.AuthOnly
	}
	authCached := prime.Stored || isCacheHit(prime.CacheStatus)
	anonymousHit := isCacheHit(probe.CacheStatus)
	layer := probe.Layer
	if layer == "" {
		layer = prime.Layer
	}
	cacheKey := prime.CacheKey
	if cacheKey == "" {
		cacheKey = probe.CacheKey
	}

	evidence := make([]string, 0, 8)
	if layer != "" {
		evidence = append(evidence, "cache_layer="+layer)
	}
	if cacheKey != "" {
		evidence = append(evidence, "cache_key="+cacheKey)
	}
	evidence = append(evidence, fmt.Sprintf("authenticated_stored=%t", authCached))
	evidence = append(evidence, fmt.Sprintf("anonymous_cache_hit=%t", anonymousHit))
	for _, field := range dynamic {
		evidence = append(evidence, "suppressed_dynamic_field="+field)
	}
	if len(differences) == 0 {
		evidence = append(evidence, "normalized_diff=none")
	} else {
		for _, field := range differences {
			evidence = append(evidence, "normalized_diff="+field)
		}
	}

	verdict := Verdict{
		CandidateID: candidateID,
		ResourceID:  resourceID,
		Path:        path,
		Evidence:    evidence,
	}

	switch {
	case !authOnly:
		verdict.Kind = KindPublic
		verdict.Reason = "resource is public, so an anonymous cache hit does not expose an authenticated representation"
	case varyWasIgnored(prime, probe, authCached, anonymousHit):
		verdict.Kind = KindKeyDefect
		verdict.Reason = withLayer("content negotiation via Vary was not represented in the cache key", layer)
	case authCached && anonymousHit:
		verdict.Kind = KindDeception
		verdict.Reason = withLayer("authenticated response was stored and an anonymous request hit the same cache entry", layer)
	case authCached || anonymousHit:
		verdict.Kind = KindSuspicious
		if authCached {
			verdict.Reason = withLayer("authenticated response was stored, but the anonymous request did not hit the cache", layer)
		} else {
			verdict.Reason = withLayer("anonymous request hit the cache, but the authenticated response was not recorded as stored", layer)
		}
	default:
		verdict.Kind = KindMiss
		verdict.Reason = withLayer("authenticated response was not cached and the anonymous request missed the cache", layer)
	}

	p.mu.Lock()
	p.ensureMapsLocked()
	p.verdicts[candidateID] = cloneVerdict(verdict)
	p.mu.Unlock()
	return verdict, nil
}

func normalizedDifferences(prime, probe Observation, normalizedPrimeBody, normalizedProbeBody string) []string {
	var fields []string
	if prime.Status != probe.Status {
		fields = append(fields, "status")
	}
	if normalizedPrimeBody != normalizedProbeBody {
		fields = append(fields, "body")
	}
	if prime.ContentType != probe.ContentType {
		fields = append(fields, "content_type")
	}
	if prime.Vary != probe.Vary {
		fields = append(fields, "vary")
	}
	if prime.CacheKey != probe.CacheKey {
		fields = append(fields, "cache_key")
	}
	return fields
}

func varyWasIgnored(prime, probe Observation, authCached, anonymousHit bool) bool {
	if !authCached && !anonymousHit {
		return false
	}
	if strings.TrimSpace(prime.Vary) == "" && strings.TrimSpace(probe.Vary) == "" {
		return false
	}
	if prime.CacheKey == "" || probe.CacheKey == "" {
		return true
	}
	return prime.CacheKey == probe.CacheKey
}

func isCacheHit(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), CacheHit)
}

func withLayer(reason, layer string) string {
	if layer == "" {
		return reason
	}
	return reason + " (cache layer " + layer + ")"
}

// Clean purges one candidate from every cache layer it reached.
func (p *CacheDeceptionProber) Clean(cand Candidate) ([]CleanResult, error) {
	p.mu.RLock()
	fetcher := p.fetcher
	if fetcher == nil {
		p.mu.RUnlock()
		return nil, fmt.Errorf("%w", ErrMissingFetcher)
	}
	candidate, resource, err := p.resolveCandidateLocked(cand)
	if err != nil {
		p.mu.RUnlock()
		return nil, err
	}
	path := p.primePaths[candidate.ID]
	if path == "" {
		path = candidate.Path
	}
	targets := p.cleanTargetsLocked(candidate.ID, candidate)
	p.mu.RUnlock()

	if len(targets) == 0 {
		targets = append(targets, cleanTarget{key: candidate.CacheKey})
	}

	results := make([]CleanResult, 0, len(targets))
	resultIndex := make(map[string]int)
	queue := append([]cleanTarget(nil), targets...)
	for pass := 0; pass < maxCleanPasses && len(queue) > 0; pass++ {
		target := queue[0]
		queue = queue[1:]

		response, fetchErr := fetcher.Fetch(FetchRequest{
			Path:     path,
			Method:   "GET",
			Accept:   resource.ContentType,
			CacheKey: target.key,
			Purge:    true,
		})
		if fetchErr != nil {
			return results, fetchErr
		}

		layer := target.layer
		if layer == "" {
			layer = responseLayer(response.Layer, target.key)
		}
		if layer == "" {
			layer = responseLayer(response.Layer, response.CacheKey)
		}
		result := CleanResult{
			Path:      path,
			Layer:     layer,
			Purged:    response.Purged,
			Remaining: response.Remaining,
		}
		identity := layer
		if identity == "" {
			identity = target.key
		}
		if index, exists := resultIndex[identity]; exists {
			results[index] = result
		} else {
			resultIndex[identity] = len(results)
			results = append(results, result)
		}

		// A positive remaining count means at least one layer still serves the
		// entry. Continue probing until that layer reports a clean result or the
		// bounded safety limit is reached.
		if response.Remaining > 0 && len(queue) == 0 {
			nextKey := response.CacheKey
			if nextKey == "" {
				nextKey = target.key
			}
			queue = append(queue, cleanTarget{key: nextKey})
		}
	}
	return results, nil
}

type cleanTarget struct {
	layer string
	key   string
}

func (p *CacheDeceptionProber) cleanTargetsLocked(candidateID string, candidate Candidate) []cleanTarget {
	keys := p.cacheLayers[candidateID]
	order := p.layerOrder[candidateID]
	targets := make([]cleanTarget, 0, len(order))
	for _, layer := range order {
		key := keys[layer]
		if key == "" {
			key = p.cacheKeys[candidateID]
		}
		targets = append(targets, cleanTarget{layer: layer, key: key})
	}
	if len(targets) != 0 {
		return targets
	}
	key := p.cacheKeys[candidateID]
	if key == "" {
		key = candidate.CacheKey
	}
	return []cleanTarget{{layer: responseLayer("", key), key: key}}
}

// Suppress registers one dynamic field name to normalize away.
func (p *CacheDeceptionProber) Suppress(field string) error {
	if p == nil {
		return fmt.Errorf("%w: nil prober", ErrInvalidField)
	}
	field = strings.TrimSpace(field)
	if field == "" {
		return fmt.Errorf("%w: field name is empty", ErrInvalidField)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, existing := range p.suppressed {
		if existing == field {
			return nil
		}
	}
	p.suppressed = append(p.suppressed, field)
	return nil
}

func normalizeBody(body string, fields []string) (string, []string) {
	if body == "" || len(fields) == 0 {
		return body, nil
	}
	suppressed := make(map[string]struct{}, len(fields))
	for _, field := range fields {
		suppressed[field] = struct{}{}
	}

	parts := strings.Split(body, "&")
	kept := make([]string, 0, len(parts))
	dynamic := make([]string, 0)
	for _, part := range parts {
		if part == "" {
			continue
		}
		key := part
		if i := strings.IndexByte(part, '='); i >= 0 {
			key = part[:i]
		}
		decodedKey, err := url.QueryUnescape(key)
		if err == nil {
			key = decodedKey
		}
		if _, remove := suppressed[key]; remove {
			dynamic = appendUnique(dynamic, key)
			continue
		}
		kept = append(kept, part)
	}
	return strings.Join(kept, "&"), dynamic
}

func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func uniqueStrings(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		result = appendUnique(result, value)
	}
	return result
}

// Verdicts returns the latest verdict per candidate in candidate order.
func (p *CacheDeceptionProber) Verdicts() []Verdict {
	if p == nil {
		return nil
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	ids := make([]string, 0, len(p.verdicts))
	for id := range p.verdicts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	verdicts := make([]Verdict, 0, len(ids))
	for _, id := range ids {
		verdicts = append(verdicts, cloneVerdict(p.verdicts[id]))
	}
	return verdicts
}

func cloneVerdict(verdict Verdict) Verdict {
	verdict.Evidence = append([]string(nil), verdict.Evidence...)
	return verdict
}

type snapshotState struct {
	Version     int                          `json:"version"`
	Options     Options                      `json:"options"`
	Resources   []Resource                   `json:"resources"`
	Candidates  []Candidate                  `json:"candidates"`
	Suppressed  []string                     `json:"suppressed"`
	CacheKeys   map[string]string            `json:"cache_keys"`
	CacheLayers map[string]map[string]string `json:"cache_layers,omitempty"`
	LayerOrder  map[string][]string          `json:"layer_order,omitempty"`
	PrimePaths  map[string]string            `json:"prime_paths,omitempty"`
	Verdicts    []Verdict                    `json:"verdicts"`
}

// Snapshot serializes resources, candidates, rules and verdicts.
func (p *CacheDeceptionProber) Snapshot() ([]byte, error) {
	if p == nil {
		return nil, fmt.Errorf("%w: nil prober", ErrBadSnapshot)
	}
	p.mu.RLock()
	state := snapshotState{
		Version:     snapshotVersion,
		Options:     cloneOptions(p.options),
		Resources:   make([]Resource, 0, len(p.order)),
		Candidates:  make([]Candidate, 0, len(p.orderCand)),
		Suppressed:  append([]string(nil), p.suppressed...),
		CacheKeys:   cloneStringMap(p.cacheKeys),
		CacheLayers: cloneNestedStringMap(p.cacheLayers),
		LayerOrder:  cloneStringSliceMap(p.layerOrder),
		PrimePaths:  cloneStringMap(p.primePaths),
		Verdicts:    make([]Verdict, 0, len(p.verdicts)),
	}
	for _, id := range p.order {
		if resource, ok := p.resources[id]; ok {
			state.Resources = append(state.Resources, resource)
		}
	}
	for _, id := range p.orderCand {
		if candidate, ok := p.candidates[id]; ok {
			state.Candidates = append(state.Candidates, candidate)
		}
	}
	for _, id := range sortedKeys(p.verdicts) {
		state.Verdicts = append(state.Verdicts, cloneVerdict(p.verdicts[id]))
	}
	p.mu.RUnlock()

	data, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func cloneOptions(options Options) Options {
	return Options{
		StaticSuffixes: append([]string(nil), options.StaticSuffixes...),
		Delimiters:     append([]string(nil), options.Delimiters...),
		MaxCandidates:  options.MaxCandidates,
	}
}

func cloneStringMap(values map[string]string) map[string]string {
	result := make(map[string]string, len(values))
	for key, value := range values {
		result[key] = value
	}
	return result
}

func cloneNestedStringMap(values map[string]map[string]string) map[string]map[string]string {
	result := make(map[string]map[string]string, len(values))
	for key, nested := range values {
		result[key] = cloneStringMap(nested)
	}
	return result
}

func cloneStringSliceMap(values map[string][]string) map[string][]string {
	result := make(map[string][]string, len(values))
	for key, slice := range values {
		result[key] = append([]string(nil), slice...)
	}
	return result
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Restore replaces the prober state from a snapshot payload.
func (p *CacheDeceptionProber) Restore(data []byte) error {
	if p == nil || len(bytes.TrimSpace(data)) == 0 {
		return fmt.Errorf("%w: empty payload", ErrBadSnapshot)
	}
	var state snapshotState
	if err := json.Unmarshal(data, &state); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if state.Version != snapshotVersion || !validOptions(state.Options) {
		return fmt.Errorf("%w: unsupported snapshot version or options", ErrBadSnapshot)
	}

	resources := make(map[string]Resource, len(state.Resources))
	resourceOrder := make([]string, 0, len(state.Resources))
	for _, resource := range state.Resources {
		if strings.TrimSpace(resource.ID) == "" || !strings.HasPrefix(resource.Path, "/") {
			return fmt.Errorf("%w: invalid resource %q", ErrBadSnapshot, resource.ID)
		}
		if _, duplicate := resources[resource.ID]; duplicate {
			return fmt.Errorf("%w: duplicate resource %q", ErrBadSnapshot, resource.ID)
		}
		resources[resource.ID] = resource
		resourceOrder = append(resourceOrder, resource.ID)
	}

	candidates := make(map[string]Candidate, len(state.Candidates))
	candidateOrder := make([]string, 0, len(state.Candidates))
	for _, candidate := range state.Candidates {
		if candidate.ID == "" || candidate.ResourceID == "" || !strings.HasPrefix(candidate.Path, "/") {
			return fmt.Errorf("%w: invalid candidate %q", ErrBadSnapshot, candidate.ID)
		}
		if _, ok := resources[candidate.ResourceID]; !ok {
			return fmt.Errorf("%w: candidate %q references an unknown resource", ErrBadSnapshot, candidate.ID)
		}
		if _, duplicate := candidates[candidate.ID]; duplicate {
			return fmt.Errorf("%w: duplicate candidate %q", ErrBadSnapshot, candidate.ID)
		}
		candidates[candidate.ID] = candidate
		candidateOrder = append(candidateOrder, candidate.ID)
	}

	suppressed := make([]string, 0, len(state.Suppressed))
	seenSuppressed := make(map[string]struct{}, len(state.Suppressed))
	for _, field := range state.Suppressed {
		field = strings.TrimSpace(field)
		if field == "" {
			return fmt.Errorf("%w: empty suppressed field", ErrBadSnapshot)
		}
		if _, duplicate := seenSuppressed[field]; duplicate {
			continue
		}
		seenSuppressed[field] = struct{}{}
		suppressed = append(suppressed, field)
	}

	cacheKeys := cloneStringMap(state.CacheKeys)
	if cacheKeys == nil {
		cacheKeys = make(map[string]string)
	}
	for id, key := range cacheKeys {
		if candidate, ok := candidates[id]; ok && candidate.CacheKey == "" {
			candidate.CacheKey = key
			candidates[id] = candidate
		}
	}

	cacheLayers := cloneNestedStringMap(state.CacheLayers)
	if cacheLayers == nil {
		cacheLayers = make(map[string]map[string]string)
	}
	layerOrder := cloneStringSliceMap(state.LayerOrder)
	if layerOrder == nil {
		layerOrder = make(map[string][]string)
	}
	for candidateID, layers := range cacheLayers {
		seen := make(map[string]struct{}, len(layerOrder[candidateID]))
		for _, layer := range layerOrder[candidateID] {
			seen[layer] = struct{}{}
		}
		for _, layer := range sortedKeys(layers) {
			if _, exists := seen[layer]; !exists {
				layerOrder[candidateID] = append(layerOrder[candidateID], layer)
			}
		}
	}

	primePaths := cloneStringMap(state.PrimePaths)
	if primePaths == nil {
		primePaths = make(map[string]string)
	}
	for id, key := range cacheKeys {
		if _, exists := primePaths[id]; !exists && key != "" {
			if candidate, ok := candidates[id]; ok {
				primePaths[id] = candidate.Path
			}
		}
	}

	verdicts := make(map[string]Verdict, len(state.Verdicts))
	for _, verdict := range state.Verdicts {
		if verdict.CandidateID == "" {
			return fmt.Errorf("%w: verdict has an empty candidate id", ErrBadSnapshot)
		}
		verdicts[verdict.CandidateID] = cloneVerdict(verdict)
	}

	p.mu.Lock()
	p.options = cloneOptions(state.Options)
	p.resources = resources
	p.order = resourceOrder
	p.candidates = candidates
	p.orderCand = candidateOrder
	p.cacheKeys = cacheKeys
	p.cacheLayers = cacheLayers
	p.layerOrder = layerOrder
	p.primePaths = primePaths
	p.suppressed = suppressed
	p.verdicts = verdicts
	p.records = make(map[string]map[string]observationRecord)
	p.mu.Unlock()
	return nil
}

func (p *CacheDeceptionProber) ensureMapsLocked() {
	if p.resources == nil {
		p.resources = make(map[string]Resource)
	}
	if p.candidates == nil {
		p.candidates = make(map[string]Candidate)
	}
	if p.cacheKeys == nil {
		p.cacheKeys = make(map[string]string)
	}
	if p.cacheLayers == nil {
		p.cacheLayers = make(map[string]map[string]string)
	}
	if p.layerOrder == nil {
		p.layerOrder = make(map[string][]string)
	}
	if p.primePaths == nil {
		p.primePaths = make(map[string]string)
	}
	if p.verdicts == nil {
		p.verdicts = make(map[string]Verdict)
	}
	if p.records == nil {
		p.records = make(map[string]map[string]observationRecord)
	}
}
