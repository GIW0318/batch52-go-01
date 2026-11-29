package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// CacheDeceptionProber tests whether authenticated responses are cached and
// readable anonymously.
type CacheDeceptionProber struct {
	options    Options
	fetcher    Fetcher
	resources  map[string]Resource
	order      []string
	candidates map[string]Candidate
	orderCand  []string
	cacheKeys  map[string]string
	suppressed []string
	verdicts   map[string]Verdict
}

// NewCacheDeceptionProber validates the options and returns an empty prober.
func NewCacheDeceptionProber(opts Options) (*CacheDeceptionProber, error) {
	return nil, errNotImplemented
}

// SetFetcher installs the edge fetcher.
func (p *CacheDeceptionProber) SetFetcher(f Fetcher) error {
	return errNotImplemented
}

// AddResource registers one read only resource.
func (p *CacheDeceptionProber) AddResource(r Resource) error {
	return errNotImplemented
}

// Generate builds the confusion path candidates of one resource.
func (p *CacheDeceptionProber) Generate(resourceID string) ([]Candidate, error) {
	return nil, errNotImplemented
}

// Prime requests a candidate with the authenticated identity.
func (p *CacheDeceptionProber) Prime(cand Candidate) (Observation, error) {
	return Observation{}, errNotImplemented
}

// Probe requests a candidate anonymously and reports the cache outcome.
func (p *CacheDeceptionProber) Probe(cand Candidate) (Observation, error) {
	return Observation{}, errNotImplemented
}

// Classify turns one prime and probe pair into a verdict.
func (p *CacheDeceptionProber) Classify(prime, probe Observation) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

// Clean purges one candidate from every cache layer it reached.
func (p *CacheDeceptionProber) Clean(cand Candidate) ([]CleanResult, error) {
	return nil, errNotImplemented
}

// Suppress registers one dynamic field name to normalize away.
func (p *CacheDeceptionProber) Suppress(field string) error {
	return errNotImplemented
}

// Verdicts returns the latest verdict per candidate in candidate order.
func (p *CacheDeceptionProber) Verdicts() []Verdict {
	return nil
}

// Snapshot serializes resources, candidates, rules and verdicts.
func (p *CacheDeceptionProber) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the prober state from a snapshot payload.
func (p *CacheDeceptionProber) Restore(data []byte) error {
	return errNotImplemented
}
