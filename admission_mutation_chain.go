package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// AdmissionMutationChain runs mutators in a declared order.
type AdmissionMutationChain struct {
	cfg Config
}

func NewAdmissionMutationChain(cfg Config) *AdmissionMutationChain {
	return &AdmissionMutationChain{cfg: cfg}
}

func (c *AdmissionMutationChain) AddMutator(m Mutator) error {
	return errNotImplemented
}

func (c *AdmissionMutationChain) Order(names []string) error {
	return errNotImplemented
}

func (c *AdmissionMutationChain) Admit(obj Object, op Op) (Result, error) {
	return Result{}, errNotImplemented
}

func (c *AdmissionMutationChain) DryRun(obj Object, op Op) (Result, error) {
	return Result{}, errNotImplemented
}

func (c *AdmissionMutationChain) Reinvoke(result Result) (Result, error) {
	return Result{}, errNotImplemented
}

func (c *AdmissionMutationChain) Explain(obj Object) ([]Step, error) {
	return nil, errNotImplemented
}

func (c *AdmissionMutationChain) SetDefaultNamespace(ns string) error {
	return errNotImplemented
}

func (c *AdmissionMutationChain) SetFailurePolicy(p Policy) error {
	return errNotImplemented
}

func (c *AdmissionMutationChain) Stats() Stats {
	return Stats{}
}

func (c *AdmissionMutationChain) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (c *AdmissionMutationChain) Restore(data []byte) error {
	return errNotImplemented
}
