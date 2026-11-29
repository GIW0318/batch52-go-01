package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidPackage = errors.New("invalid document package")
	ErrPartLimit      = errors.New("part limit exceeded")
	ErrTotalBudget    = errors.New("package size budget exceeded")
	ErrPartNotFound   = errors.New("part not found")
	ErrStreamBudget   = errors.New("stream decompression budget exceeded")
	ErrUnknownBundle  = errors.New("unknown bundle")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// Grades reported by Grade from highest to lowest.
const (
	LevelNone   Level = "none"
	LevelLow    Level = "low"
	LevelMedium Level = "medium"
	LevelHigh   Level = "high"
)

// Signal codes produced by Scan.
const (
	SignalMacroPresent = "macro_present"
	SignalAutoExec     = "auto_exec"
	SignalShellCall    = "shell_call"
	SignalRemoteFetch  = "remote_fetch"
	SignalExternalRef  = "external_ref"
	SignalUnparsable   = "unparsable_stream"
)

// Edge kinds produced by Relations.
const (
	EdgeInternal = "internal"
	EdgeExternal = "external"
)

// Stream encodings supported by Decompress.
const (
	EncodingDeflate = "deflate"
	EncodingStored  = "stored"
)

// Limits bounds the work spent on one document.
type Limits struct {
	MaxParts       int
	MaxPartBytes   int64
	MaxTotalBytes  int64
	MaxStreamBytes int64
	MaxDocBytes    int64
}

// Part is one member of the document package.
type Part struct {
	Name string
	Size int64
	Kind string
}

// Bundle is the handle returned by Open for one analyzed document.
type Bundle struct {
	ID string
}

// Edge is one relationship of a part.
type Edge struct {
	From       string
	To         string
	Kind       string
	External   bool
	TargetMode string
}

// Stream is one extracted macro stream.
type Stream struct {
	Name     string
	Part     string
	Size     int64
	Encoding string
	Raw      []byte
}

// Entry is one auto execution entry point of a macro module.
type Entry struct {
	Name   string
	Module string
	Event  string
}

// Signal is one finding of the static scan.
type Signal struct {
	Code     string
	Severity Level
	Part     string
}

// Level is the overall risk level of a document.
type Level string

// Trace is the step by step justification of one signal.
type Trace struct {
	Code  string
	Steps []string
}

type OfficeMacroAnalyzer struct {
}

func NewOfficeMacroAnalyzer() *OfficeMacroAnalyzer {
	return &OfficeMacroAnalyzer{}
}

func (a *OfficeMacroAnalyzer) Open(doc []byte, limits Limits) (Bundle, error) {
	return Bundle{}, errNotImplemented
}

func (a *OfficeMacroAnalyzer) Parts(bundle Bundle) ([]Part, error) {
	return nil, errNotImplemented
}

func (a *OfficeMacroAnalyzer) Relations(bundle Bundle) ([]Edge, error) {
	return nil, errNotImplemented
}

func (a *OfficeMacroAnalyzer) Extract(bundle Bundle, name string) (Stream, error) {
	return Stream{}, errNotImplemented
}

func (a *OfficeMacroAnalyzer) Decompress(stream Stream) ([]byte, error) {
	return nil, errNotImplemented
}

func (a *OfficeMacroAnalyzer) EntryPoints(module []byte) ([]Entry, error) {
	return nil, errNotImplemented
}

func (a *OfficeMacroAnalyzer) Scan(bundle Bundle) ([]Signal, error) {
	return nil, errNotImplemented
}

func (a *OfficeMacroAnalyzer) Grade(signals []Signal) (Level, error) {
	return LevelNone, errNotImplemented
}

func (a *OfficeMacroAnalyzer) Explain(signal string) (Trace, error) {
	return Trace{}, errNotImplemented
}

func (a *OfficeMacroAnalyzer) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (a *OfficeMacroAnalyzer) Restore(data []byte) error {
	return errNotImplemented
}
