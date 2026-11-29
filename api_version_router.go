package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	ErrInvalidVersion     = errors.New("invalid version")
	ErrDuplicateVersion   = errors.New("duplicate version")
	ErrUnknownVersion     = errors.New("unknown version")
	ErrVersionConflict    = errors.New("conflicting version sources")
	ErrVersionSunset      = errors.New("version already sunset")
	ErrInvalidDeprecation = errors.New("invalid deprecation")
	ErrHintTooLong        = errors.New("deprecation hint too long")
	ErrRouteNotFound      = errors.New("route not found")
	ErrInvalidRequest     = errors.New("invalid request")
	ErrLimitExceeded      = errors.New("version limit exceeded")
	ErrInvalidLimits      = errors.New("invalid limits")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
	ErrNoDefault          = errors.New("no default version")
)

var defaultLimits = Limits{
	MaxVersions:          32,
	MaxRoutesPerVersion:  64,
	MaxDeprecationWindow: 86400,
	MaxHintLength:        128,
}

// Version is one registered API version together with its routes.
type Version struct {
	Major  int
	Minor  int
	Routes []string
}

// String renders the version as major.minor.
func (v Version) String() string {
	return versionText(v.Major, v.Minor)
}

// Request is one inbound call whose version has to be resolved.
type Request struct {
	Path   string
	Header string
	Query  string
	Accept string
	Route  string
}

// Handler is the resolved endpoint of one request.
type Handler struct {
	Version string
	Route   string
}

// Deprecation marks a version as deprecated with a client facing hint.
type Deprecation struct {
	Hint  string
	Since int64
}

// Trace explains how the version of one request was chosen.
type Trace struct {
	Version    string
	Source     string
	Deprecated bool
}

// Limits carries the hard caps of the router.
type Limits struct {
	MaxVersions          int
	MaxRoutesPerVersion  int
	MaxDeprecationWindow int64
	MaxHintLength        int
}

type versionEntry struct {
	version  Version
	routeSet map[string]struct{}
}

// ApiVersionRouter resolves versions, routes calls and tracks sunsets.
type ApiVersionRouter struct {
	mu sync.RWMutex

	now          int64
	limits       Limits
	versions     map[string]*versionEntry
	deprecations map[string]Deprecation
	sunsets      map[string]int64
	defaultVer   string
}

// NewApiVersionRouter returns an empty router.
func NewApiVersionRouter() *ApiVersionRouter {
	return &ApiVersionRouter{
		limits:       defaultLimits,
		versions:     make(map[string]*versionEntry),
		deprecations: make(map[string]Deprecation),
		sunsets:      make(map[string]int64),
	}
}

// SetNow fixes the logical clock used for sunset decisions.
func (r *ApiVersionRouter) SetNow(at int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = at
}

// Register adds one version and its routes.
func (r *ApiVersionRouter) Register(v Version) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if err := validateVersion(v); err != nil {
		return err
	}

	key := v.String()
	if _, exists := r.versions[key]; exists {
		return ErrDuplicateVersion
	}
	if len(r.versions) >= r.limits.MaxVersions {
		return ErrLimitExceeded
	}
	if len(v.Routes) > r.limits.MaxRoutesPerVersion {
		return ErrLimitExceeded
	}

	r.versions[key] = newVersionEntry(v)
	return nil
}

// Resolve picks the version of one request.
func (r *ApiVersionRouter) Resolve(req Request) (Version, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	v, _, err := r.resolveLocked(req)
	return v, err
}

// Route resolves the version and returns the handler of one route.
func (r *ApiVersionRouter) Route(req Request) (Handler, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	v, _, err := r.resolveLocked(req)
	if err != nil {
		return Handler{}, err
	}
	if r.versionHasRouteLocked(v, req.Route) {
		return Handler{Version: v.String(), Route: req.Route}, nil
	}

	fb, err := r.fallbackLocked(v)
	if err != nil {
		return Handler{}, err
	}
	if r.versionHasRouteLocked(fb, req.Route) {
		return Handler{Version: fb.String(), Route: req.Route}, nil
	}
	return Handler{}, ErrRouteNotFound
}

// Deprecate marks one version as deprecated.
func (r *ApiVersionRouter) Deprecate(v string, d Deprecation) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.versions[v]; !ok {
		return ErrUnknownVersion
	}
	if strings.TrimSpace(d.Hint) == "" {
		return ErrInvalidDeprecation
	}
	if len(d.Hint) > r.limits.MaxHintLength {
		return ErrHintTooLong
	}

	r.deprecations[v] = d
	return nil
}

// Sunset sets the moment after which one version stops serving.
func (r *ApiVersionRouter) Sunset(v string, at int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.versions[v]; !ok {
		return ErrUnknownVersion
	}
	if at < r.now {
		return ErrInvalidDeprecation
	}
	if at > r.now && at-r.now > r.limits.MaxDeprecationWindow {
		return ErrInvalidDeprecation
	}

	r.sunsets[v] = at
	return nil
}

// Supported returns all registered versions in ascending order.
func (r *ApiVersionRouter) Supported() []Version {
	r.mu.RLock()
	defer r.mu.RUnlock()

	keys := make([]string, 0, len(r.versions))
	for key := range r.versions {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		return compareVersionKeys(keys[i], keys[j]) < 0
	})

	out := make([]Version, 0, len(keys))
	for _, key := range keys {
		out = append(out, cloneVersion(r.versions[key].version))
	}
	return out
}

// Fallback returns the nearest usable minor version of the same major.
func (r *ApiVersionRouter) Fallback(from string) (string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	fromVersion, ok := r.versionFromTextLocked(from)
	if !ok {
		return "", ErrUnknownVersion
	}
	fb, err := r.fallbackLocked(fromVersion)
	if err != nil {
		return "", err
	}
	return fb.String(), nil
}

// Explain records how the version of one request was resolved.
func (r *ApiVersionRouter) Explain(req Request) (Trace, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	v, source, err := r.resolveLocked(req)
	if err != nil {
		return Trace{}, err
	}
	_, deprecated := r.deprecations[v.String()]
	return Trace{
		Version:    v.String(),
		Source:     source,
		Deprecated: deprecated,
	}, nil
}

// SetDefault sets the version used when a request carries no hint.
func (r *ApiVersionRouter) SetDefault(v string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.versions[v]; !ok {
		return ErrUnknownVersion
	}
	r.defaultVer = v
	return nil
}

// SetLimits replaces the router caps.
func (r *ApiVersionRouter) SetLimits(l Limits) error {
	if l.MaxVersions <= 0 || l.MaxRoutesPerVersion <= 0 ||
		l.MaxDeprecationWindow <= 0 || l.MaxHintLength <= 0 {
		return ErrInvalidLimits
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if len(r.versions) > l.MaxVersions {
		return ErrLimitExceeded
	}
	largestRouteTable := 0
	for _, entry := range r.versions {
		if len(entry.version.Routes) > largestRouteTable {
			largestRouteTable = len(entry.version.Routes)
		}
	}
	if largestRouteTable > l.MaxRoutesPerVersion {
		return ErrLimitExceeded
	}
	for _, d := range r.deprecations {
		if len(d.Hint) > l.MaxHintLength {
			return ErrLimitExceeded
		}
	}
	for _, at := range r.sunsets {
		if at > r.now && at-r.now > l.MaxDeprecationWindow {
			return ErrLimitExceeded
		}
	}

	r.limits = l
	return nil
}

type snapshotState struct {
	Schema       string                 `json:"schema"`
	Versions     []Version              `json:"versions"`
	Deprecations map[string]Deprecation `json:"deprecations"`
	Sunsets      map[string]int64       `json:"sunsets"`
	Default      string                 `json:"default"`
}

const snapshotSchema = "api-version-router-state/v1"

// ExportState serialises the version table, deprecations and default version.
func (r *ApiVersionRouter) ExportState() ([]byte, error) {
	r.mu.RLock()
	state := snapshotState{
		Schema:       snapshotSchema,
		Versions:     make([]Version, 0, len(r.versions)),
		Deprecations: make(map[string]Deprecation, len(r.deprecations)),
		Sunsets:      make(map[string]int64, len(r.sunsets)),
		Default:      r.defaultVer,
	}
	keys := make([]string, 0, len(r.versions))
	for key := range r.versions {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		return compareVersionKeys(keys[i], keys[j]) < 0
	})
	for _, key := range keys {
		state.Versions = append(state.Versions, cloneVersion(r.versions[key].version))
	}
	for key, d := range r.deprecations {
		state.Deprecations[key] = d
	}
	for key, at := range r.sunsets {
		state.Sunsets[key] = at
	}
	r.mu.RUnlock()

	data, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// ImportState replaces the version table, deprecations and default version.
func (r *ApiVersionRouter) ImportState(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var state snapshotState
	if err := json.Unmarshal(data, &state); err != nil {
		return ErrBadSnapshot
	}
	if state.Schema != snapshotSchema {
		return ErrBadSnapshot
	}

	versions := make(map[string]*versionEntry, len(state.Versions))
	for _, v := range state.Versions {
		if err := validateVersion(v); err != nil {
			return ErrBadSnapshot
		}
		key := v.String()
		if _, exists := versions[key]; exists {
			return ErrBadSnapshot
		}
		versions[key] = newVersionEntry(v)
	}

	for key, d := range state.Deprecations {
		if _, ok := versions[key]; !ok {
			return ErrBadSnapshot
		}
		if strings.TrimSpace(d.Hint) == "" {
			return ErrBadSnapshot
		}
	}
	for key := range state.Sunsets {
		if _, ok := versions[key]; !ok {
			return ErrBadSnapshot
		}
	}
	if state.Default != "" {
		if _, ok := versions[state.Default]; !ok {
			return ErrBadSnapshot
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if len(versions) > r.limits.MaxVersions {
		return ErrLimitExceeded
	}
	for _, entry := range versions {
		if len(entry.version.Routes) > r.limits.MaxRoutesPerVersion {
			return ErrLimitExceeded
		}
	}
	for _, d := range state.Deprecations {
		if len(d.Hint) > r.limits.MaxHintLength {
			return ErrLimitExceeded
		}
	}
	for _, at := range state.Sunsets {
		if at > r.now && at-r.now > r.limits.MaxDeprecationWindow {
			return ErrLimitExceeded
		}
	}

	deprecations := make(map[string]Deprecation, len(state.Deprecations))
	for key, d := range state.Deprecations {
		deprecations[key] = d
	}
	sunsets := make(map[string]int64, len(state.Sunsets))
	for key, at := range state.Sunsets {
		sunsets[key] = at
	}

	r.versions = versions
	r.deprecations = deprecations
	r.sunsets = sunsets
	r.defaultVer = state.Default
	return nil
}

func (r *ApiVersionRouter) resolveLocked(req Request) (Version, string, error) {
	type sourceVersion struct {
		source string
		major  int
		minor  int
	}

	sources := make([]sourceVersion, 0, 3)
	if major, minor, present, err := versionFromPath(req.Path); err != nil {
		return Version{}, "", err
	} else if present {
		sources = append(sources, sourceVersion{source: "path", major: major, minor: minor})
	}
	if major, minor, present, err := versionFromText(req.Header); err != nil {
		return Version{}, "", err
	} else if present {
		sources = append(sources, sourceVersion{source: "header", major: major, minor: minor})
	}
	if major, minor, present, err := versionFromText(req.Query); err != nil {
		return Version{}, "", err
	} else if present {
		sources = append(sources, sourceVersion{source: "query", major: major, minor: minor})
	}

	if len(sources) > 0 {
		for i := 1; i < len(sources); i++ {
			if sources[i].major != sources[0].major || sources[i].minor != sources[0].minor {
				return Version{}, "", ErrVersionConflict
			}
		}
		return r.serveVersionLocked(sources[0].major, sources[0].minor, sources[0].source)
	}

	major, minor, present, err := versionFromAccept(req.Accept)
	if err != nil {
		return Version{}, "", err
	}
	if present {
		return r.serveVersionLocked(major, minor, "accept")
	}

	if r.defaultVer == "" {
		return Version{}, "", ErrNoDefault
	}
	entry, ok := r.versions[r.defaultVer]
	if !ok {
		return Version{}, "", ErrNoDefault
	}
	return r.serveVersionLocked(entry.version.Major, entry.version.Minor, "default")
}

func (r *ApiVersionRouter) serveVersionLocked(major, minor int, source string) (Version, string, error) {
	key := versionText(major, minor)
	entry, ok := r.versions[key]
	if !ok {
		return Version{}, "", ErrUnknownVersion
	}
	if at, sunset := r.sunsets[key]; sunset && r.now >= at {
		return Version{}, "", ErrVersionSunset
	}
	return cloneVersion(entry.version), source, nil
}

func (r *ApiVersionRouter) fallbackLocked(from Version) (Version, error) {
	var best *versionEntry
	for _, entry := range r.versions {
		if entry.version.Major != from.Major || entry.version.Minor >= from.Minor {
			continue
		}
		if at, sunset := r.sunsets[entry.version.String()]; sunset && r.now >= at {
			continue
		}
		if best == nil || entry.version.Minor > best.version.Minor {
			best = entry
		}
	}
	if best == nil {
		return Version{}, ErrRouteNotFound
	}
	return cloneVersion(best.version), nil
}

func (r *ApiVersionRouter) versionHasRouteLocked(v Version, route string) bool {
	entry, ok := r.versions[v.String()]
	if !ok {
		return false
	}
	_, ok = entry.routeSet[route]
	return ok
}

func (r *ApiVersionRouter) versionFromTextLocked(text string) (Version, bool) {
	entry, ok := r.versions[text]
	if !ok {
		return Version{}, false
	}
	return cloneVersion(entry.version), true
}

func validateVersion(v Version) error {
	if v.Major < 1 || v.Minor < 0 || len(v.Routes) == 0 {
		return ErrInvalidVersion
	}
	seen := make(map[string]struct{}, len(v.Routes))
	for _, route := range v.Routes {
		if strings.TrimSpace(route) == "" {
			return ErrInvalidVersion
		}
		if _, exists := seen[route]; exists {
			return ErrInvalidVersion
		}
		seen[route] = struct{}{}
	}
	return nil
}

func newVersionEntry(v Version) *versionEntry {
	routes := cloneRoutes(v.Routes)
	routeSet := make(map[string]struct{}, len(routes))
	for _, route := range routes {
		routeSet[route] = struct{}{}
	}
	return &versionEntry{
		version: Version{
			Major:  v.Major,
			Minor:  v.Minor,
			Routes: routes,
		},
		routeSet: routeSet,
	}
}

func cloneVersion(v Version) Version {
	v.Routes = cloneRoutes(v.Routes)
	return v
}

func cloneRoutes(routes []string) []string {
	out := make([]string, len(routes))
	copy(out, routes)
	return out
}

func versionText(major, minor int) string {
	return strconv.Itoa(major) + "." + strconv.Itoa(minor)
}

func versionFromPath(path string) (int, int, bool, error) {
	if !strings.HasPrefix(path, "/v") {
		return 0, 0, false, nil
	}
	rest := path[2:]
	end := strings.IndexByte(rest, '/')
	if end < 0 {
		end = len(rest)
	}
	text := rest[:end]
	if text == "" || text[0] < '0' || text[0] > '9' {
		return 0, 0, false, nil
	}
	major, minor, ok := parseVersionText(text)
	if !ok {
		return 0, 0, false, ErrInvalidRequest
	}
	return major, minor, true, nil
}

func versionFromText(text string) (int, int, bool, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, 0, false, nil
	}
	major, minor, ok := parseVersionText(text)
	if !ok {
		return 0, 0, false, ErrInvalidRequest
	}
	return major, minor, true, nil
}

func parseVersionText(text string) (int, int, bool) {
	if text == "" {
		return 0, 0, false
	}
	parts := strings.Split(text, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return 0, 0, false
	}
	for _, part := range parts {
		for _, ch := range part {
			if ch < '0' || ch > '9' {
				return 0, 0, false
			}
		}
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, false
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, false
	}
	return major, minor, true
}

func versionFromAccept(accept string) (int, int, bool, error) {
	accept = strings.TrimSpace(accept)
	if accept == "" {
		return 0, 0, false, nil
	}

	var foundMajor, foundMinor int
	found := false
	for _, mediaRange := range strings.Split(accept, ",") {
		mediaType := strings.TrimSpace(strings.SplitN(mediaRange, ";", 2)[0])
		lower := strings.ToLower(mediaType)
		if !strings.HasPrefix(lower, "application/vnd.") ||
			!strings.HasSuffix(lower, "+json") {
			continue
		}
		body := mediaType[len("application/vnd.") : len(mediaType)-len("+json")]
		lowerBody := strings.ToLower(body)
		versionAt := strings.LastIndex(lowerBody, ".v")
		if versionAt <= 0 {
			continue
		}
		text := body[versionAt+2:]
		major, minor, ok := parseVersionText(text)
		if !ok {
			return 0, 0, false, ErrInvalidRequest
		}
		if found && (major != foundMajor || minor != foundMinor) {
			return 0, 0, false, ErrVersionConflict
		}
		foundMajor, foundMinor = major, minor
		found = true
	}
	return foundMajor, foundMinor, found, nil
}

func compareVersionKeys(a, b string) int {
	aMajor, aMinor, _ := parseVersionText(a)
	bMajor, bMinor, _ := parseVersionText(b)
	if aMajor != bMajor {
		if aMajor < bMajor {
			return -1
		}
		return 1
	}
	if aMinor < bMinor {
		return -1
	}
	if aMinor > bMinor {
		return 1
	}
	return 0
}
