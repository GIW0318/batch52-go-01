package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrStoreNotFound       = errors.New("variable store not found")
	ErrStoreExists         = errors.New("variable store already defined")
	ErrInvalidStoreID      = errors.New("invalid variable store id")
	ErrInvalidStoreSize    = errors.New("invalid variable store size")
	ErrStoreQuota          = errors.New("variable store quota exceeded")
	ErrVariableNotFound    = errors.New("variable not found")
	ErrInvalidVariable     = errors.New("invalid variable")
	ErrVariableTooLarge    = errors.New("variable data too large")
	ErrVariableQuota       = errors.New("variable count quota exceeded")
	ErrStoreFull           = errors.New("variable store is full")
	ErrAttributeConflict   = errors.New("variable attribute conflict")
	ErrSignatureInvalid    = errors.New("signature verification failed")
	ErrCounterNotMonotonic = errors.New("authentication counter not monotonic")
	ErrTimeNotMonotonic    = errors.New("authentication timestamp not monotonic")
	ErrInvalidTime         = errors.New("invalid timestamp")
	ErrBadState            = errors.New("malformed state payload")
)

// Attributes are the UEFI style flags attached to one firmware variable.
type Attributes struct {
	NonVolatile   bool
	BootService   bool
	RuntimeAccess bool
	Authenticated bool
	TimeBased     bool
}

// Variable is one firmware variable inside a store.
type Variable struct {
	GUID      string
	Name      string
	Data      []byte
	Attr      Attributes
	Counter   int64
	Timestamp int64
}

// Signature is the caller supplied authentication envelope.
type Signature struct {
	Valid bool
	KeyID string
}

// Filter narrows an enumeration of one store.
type Filter struct {
	GUID        string
	NamePrefix  string
	RuntimeOnly bool
}

// Config carries the hard caps enforced by the store.
type Config struct {
	MaxStores        int
	MaxVariables     int
	MaxVariableBytes int
}

// NvramVariableStore manages non volatile firmware variables for guests.
type NvramVariableStore struct {
	cfg Config
}

// NewNvramVariableStore builds a store manager with the given caps.
func NewNvramVariableStore(cfg Config) *NvramVariableStore {
	return &NvramVariableStore{cfg: cfg}
}

// DefineStore creates a variable store of the requested byte size.
func (s *NvramVariableStore) DefineStore(id string, size int) error {
	return errNotImplemented
}

// Get returns one variable addressed by vendor guid and name.
func (s *NvramVariableStore) Get(store, guid, name string) (Variable, error) {
	return Variable{}, errNotImplemented
}

// Set writes a plain variable, merging attributes with any existing entry.
func (s *NvramVariableStore) Set(store string, v Variable) error {
	return errNotImplemented
}

// Delete marks one variable for later space reclamation.
func (s *NvramVariableStore) Delete(store, guid, name string) error {
	return errNotImplemented
}

// Enumerate lists the variables of one store that match the filter.
func (s *NvramVariableStore) Enumerate(store string, filter Filter) ([]Variable, error) {
	return nil, errNotImplemented
}

// AuthUpdate applies an authenticated update guarded by a signature.
func (s *NvramVariableStore) AuthUpdate(store string, v Variable, sig Signature) error {
	return errNotImplemented
}

// Reclaim frees the slots of deleted or uncommitted variables.
func (s *NvramVariableStore) Reclaim(store string) (int, error) {
	return 0, errNotImplemented
}

// SetTime overrides the logical clock used by time based authentication.
func (s *NvramVariableStore) SetTime(t int64) error {
	return errNotImplemented
}

// Stores lists the defined store identifiers.
func (s *NvramVariableStore) Stores() []string {
	return nil
}

// ExportState serialises stores, variables, counters and deletion marks.
func (s *NvramVariableStore) ExportState() ([]byte, error) {
	return nil, errNotImplemented
}

// ImportState replaces the current state with a serialised snapshot.
func (s *NvramVariableStore) ImportState(data []byte) error {
	return errNotImplemented
}
