package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// Version is one registered API version together with its routes.
type Version struct {
	Major  int
	Minor  int
	Routes []string
}

// String renders the version as major.minor.
func (v Version) String() string {
	return ""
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

// ApiVersionRouter resolves versions, routes calls and tracks sunsets.
type ApiVersionRouter struct {
}

// NewApiVersionRouter returns an empty router.
func NewApiVersionRouter() *ApiVersionRouter {
	return &ApiVersionRouter{}
}

// SetNow fixes the logical clock used for sunset decisions.
func (r *ApiVersionRouter) SetNow(at int64) {
}

// Register adds one version and its routes.
func (r *ApiVersionRouter) Register(v Version) error {
	return errNotImplemented
}

// Resolve picks the version of one request.
func (r *ApiVersionRouter) Resolve(req Request) (Version, error) {
	return Version{}, errNotImplemented
}

// Route resolves the version and returns the handler of one route.
func (r *ApiVersionRouter) Route(req Request) (Handler, error) {
	return Handler{}, errNotImplemented
}

// Deprecate marks one version as deprecated.
func (r *ApiVersionRouter) Deprecate(v string, d Deprecation) error {
	return errNotImplemented
}

// Sunset sets the moment after which one version stops serving.
func (r *ApiVersionRouter) Sunset(v string, at int64) error {
	return errNotImplemented
}

// Supported returns all registered versions in ascending order.
func (r *ApiVersionRouter) Supported() []Version {
	return nil
}

// Fallback returns the nearest usable minor version of the same major.
func (r *ApiVersionRouter) Fallback(from string) (string, error) {
	return "", errNotImplemented
}

// Explain records how the version of one request was resolved.
func (r *ApiVersionRouter) Explain(req Request) (Trace, error) {
	return Trace{}, errNotImplemented
}

// SetDefault sets the version used when a request carries no hint.
func (r *ApiVersionRouter) SetDefault(v string) error {
	return errNotImplemented
}

// SetLimits replaces the router caps.
func (r *ApiVersionRouter) SetLimits(l Limits) error {
	return errNotImplemented
}

// ExportState serialises the version table, deprecations and default version.
func (r *ApiVersionRouter) ExportState() ([]byte, error) {
	return nil, errNotImplemented
}

// ImportState replaces the version table, deprecations and default version.
func (r *ApiVersionRouter) ImportState(data []byte) error {
	return errNotImplemented
}
