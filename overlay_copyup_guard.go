package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig   = errors.New("invalid guard config")
	ErrInvalidLayer    = errors.New("invalid layer")
	ErrTooManyLayers   = errors.New("too many layers")
	ErrPathTooLong     = errors.New("path too long")
	ErrPathNotFound    = errors.New("path not found")
	ErrInvalidOp       = errors.New("invalid operation")
	ErrWhiteoutBlocks  = errors.New("whiteout blocks access")
	ErrNotInUpper      = errors.New("path not present in upper layer")
	ErrNothingToHide   = errors.New("no lower entry to hide")
	ErrInvalidWhiteout = errors.New("invalid whiteout kind")
	ErrUpperFull       = errors.New("upper layer size limit exceeded")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

const (
	OpRead   Op = "read"
	OpWrite  Op = "write"
	OpCreate Op = "create"
	OpRemove Op = "remove"

	ViewMerged View = "merged"
	ViewUpper  View = "upper"

	WhiteoutChar  = "char"
	WhiteoutXattr = "xattr"
)

// GuardConfig carries the hard limits and the lower to upper owner mapping.
type GuardConfig struct {
	MaxLayers         int
	MaxPathLen        int
	UpperLimitBytes   int64
	MaxHardlinkCopies int
	OwnerMap          map[int]int
}

// Layer is one stacked filesystem layer. Index zero is the writable layer.
type Layer struct {
	ID       string
	Index    int
	Writable bool
}

// Entry is one file or directory stored in a layer.
type Entry struct {
	Path         string
	Mode         uint32
	UID          int
	GID          int
	Size         int64
	NLink        int
	Inode        uint64
	Capabilities []string
	Content      []byte
	IsDir        bool
}

// Op is a requested filesystem operation.
type Op string

// View selects which layer stack is inspected.
type View string

// CopyPlan describes what a write to path would need to copy up.
type CopyPlan struct {
	Path              string
	Op                Op
	Needed            bool
	Source            string
	Target            string
	StripSetID        bool
	StripCapabilities bool
	RewriteOwner      bool
	BreakHardlinks    bool
}

// Result is the outcome of one CopyUp call.
type Result struct {
	Path           string
	Copied         bool
	Source         string
	Target         string
	Bytes          int
	Stripped       []string
	NLink          int
	HardlinkCopies int
	UID            int
	GID            int
	Mode           uint32
}

// Report summarises the consistency of one path or of the whole upper layer.
type Report struct {
	Path       string
	Consistent bool
	Layers     int
	UpperBytes int64
	Issues     []string
}

// OverlayCopyUpGuard decides what a copy-up must carry and what it must drop.
type OverlayCopyUpGuard struct {
	cfg GuardConfig
}

func NewOverlayCopyUpGuard(cfg GuardConfig) *OverlayCopyUpGuard {
	return &OverlayCopyUpGuard{cfg: cfg}
}

func (g *OverlayCopyUpGuard) AddLayer(l Layer) error {
	return errNotImplemented
}

func (g *OverlayCopyUpGuard) AddEntry(layerID string, e Entry) error {
	return errNotImplemented
}

func (g *OverlayCopyUpGuard) DetachLayer(layerID string) error {
	return errNotImplemented
}

func (g *OverlayCopyUpGuard) Resolve(path string) (Layer, error) {
	return Layer{}, errNotImplemented
}

func (g *OverlayCopyUpGuard) Plan(path string, op Op) (CopyPlan, error) {
	return CopyPlan{}, errNotImplemented
}

func (g *OverlayCopyUpGuard) Allow(path string, op Op) error {
	return errNotImplemented
}

func (g *OverlayCopyUpGuard) CopyUp(path string) (Result, error) {
	return Result{}, errNotImplemented
}

func (g *OverlayCopyUpGuard) Whiteout(path string, kind string) error {
	return errNotImplemented
}

func (g *OverlayCopyUpGuard) Opaque(dir string) error {
	return errNotImplemented
}

func (g *OverlayCopyUpGuard) Visible(path string, view View) (bool, error) {
	return false, errNotImplemented
}

func (g *OverlayCopyUpGuard) EntryAt(path string, view View) (Entry, bool, error) {
	return Entry{}, false, errNotImplemented
}

func (g *OverlayCopyUpGuard) Verify(path string) (Report, error) {
	return Report{}, errNotImplemented
}

func (g *OverlayCopyUpGuard) Sweep() int {
	return 0
}

func (g *OverlayCopyUpGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (g *OverlayCopyUpGuard) Restore(data []byte) error {
	return errNotImplemented
}
