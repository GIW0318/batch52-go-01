package task

import (
	"errors"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidOwnership    = errors.New("invalid ownership record")
	ErrInvalidName         = errors.New("invalid name")
	ErrInvalidTransaction  = errors.New("invalid transaction id")
	ErrUnsupportedProtocol = errors.New("unsupported link local protocol")
	ErrInvalidTrustLevel   = errors.New("invalid trust level")
	ErrUnknownName         = errors.New("name is outside the observation window")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

// TrustLevel is the credibility assigned to one resolver or host.
type TrustLevel string

const (
	TrustNone     TrustLevel = "none"
	TrustResolver TrustLevel = "resolver"
	TrustHost     TrustLevel = "host"
)

// Link local protocols understood by the guard.
const (
	ProtocolLLMNR = "llmnr"
	ProtocolNBTNS = "nbtns"
)

// GuardConfig carries the observation window and lease limits.
type GuardConfig struct {
	WindowCapacity int
	LeaseTTL       time.Duration
	TransitionTTL  time.Duration
}

// Ownership is one registered claim of a name on an address.
type Ownership struct {
	Name    string
	Address string
	Holder  string
	Subnet  string
	Expires time.Time
}

// Query is one observed pending name query.
type Query struct {
	TransactionID uint16
	Name          string
	SourceAddr    string
	SourceSubnet  string
	Protocol      string
	At            time.Time
}

// Answer is one observed name answer.
type Answer struct {
	TransactionID uint16
	Name          string
	Address       string
	SourceAddr    string
	SourceSubnet  string
	Protocol      string
	At            time.Time
}

// Verdict is the admission outcome for one observed answer.
type Verdict struct {
	Name       string
	Source     string
	Suspicious bool
	Reason     string
}

// NameReport aggregates the evidence collected for one name.
type NameReport struct {
	Name       string
	Suspicious int
	Legit      int
	Sources    []string
	Action     string
}

// LlmnrPoisonGuard decides whether a local name answer is credible.
type LlmnrPoisonGuard struct {
	cfg GuardConfig
	mu  sync.Mutex
}

// NewLlmnrPoisonGuard builds a guard with the given window and lease limits.
func NewLlmnrPoisonGuard(cfg GuardConfig) *LlmnrPoisonGuard {
	return &LlmnrPoisonGuard{cfg: cfg}
}

// SetNow injects the clock used for ownership and trust expiry.
func (g *LlmnrPoisonGuard) SetNow(now time.Time) {
}

// Learn registers a legitimate name, address and holder triple.
func (g *LlmnrPoisonGuard) Learn(o Ownership) error {
	return errNotImplemented
}

// Expire drops ownership records whose lease ended and returns how many went away.
func (g *LlmnrPoisonGuard) Expire(at time.Time) int {
	return 0
}

// ObserveQuery records a pending query so answers can be paired with it.
func (g *LlmnrPoisonGuard) ObserveQuery(q Query) error {
	return errNotImplemented
}

// ObserveAnswer classifies one answer as credible or suspicious.
func (g *LlmnrPoisonGuard) ObserveAnswer(a Answer) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

// Trust assigns a credibility level with an expiry to one resolver or host.
func (g *LlmnrPoisonGuard) Trust(host string, level TrustLevel, ttl time.Duration) error {
	return errNotImplemented
}

// Report summarises the evidence collected for one name.
func (g *LlmnrPoisonGuard) Report(name string) (NameReport, error) {
	return NameReport{}, errNotImplemented
}

// Owner returns the primary ownership record of one name.
func (g *LlmnrPoisonGuard) Owner(name string) (Ownership, bool) {
	return Ownership{}, false
}

// Addresses returns every live address registered for one name.
func (g *LlmnrPoisonGuard) Addresses(name string) []string {
	return nil
}

// WindowSize returns how many names the observation window currently tracks.
func (g *LlmnrPoisonGuard) WindowSize() int {
	return 0
}

// Snapshot serialises the ownership table and the observation window.
func (g *LlmnrPoisonGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the ownership table and the observation window.
func (g *LlmnrPoisonGuard) Restore(data []byte) error {
	return errNotImplemented
}
