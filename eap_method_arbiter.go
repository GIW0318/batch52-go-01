package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

var (
	ErrInvalidPort       = errors.New("invalid port configuration")
	ErrInvalidPolicy     = errors.New("invalid method policy")
	ErrPolicyMissing     = errors.New("tenant method policy missing")
	ErrUnknownSession    = errors.New("unknown session")
	ErrSessionClosed     = errors.New("session already closed")
	ErrMethodRejected    = errors.New("method not allowed for this session")
	ErrUpgradeRejected   = errors.New("method strength must not increase")
	ErrDuplicateMethod   = errors.New("method already selected on this session")
	ErrIdentityUnbound   = errors.New("inner identity not paired with registered outer identity")
	ErrFragmentEmpty     = errors.New("empty fragment payload")
	ErrFragmentBudget    = errors.New("fragment budget exceeded")
	ErrMethodNotSelected = errors.New("no method selected")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// EAP method names understood by the arbiter, ordered from strongest to weakest
// inside every MethodPolicy.
const (
	MethodPEAP = "peap"
	MethodTTLS = "ttls"
	MethodMD5  = "md5"
)

// Session stages reported by Session and Step.
const (
	StageNegotiate = "negotiate"
	StageFragment  = "fragment"
	StageSettled   = "settled"
	StageAborted   = "aborted"
)

// Verdict reasons.
const (
	ReasonAuthenticated = "authenticated"
	ReasonAuthFailed    = "authentication_failed"
)

// PortConfig describes the switch port where one 802.1X session is started.
type PortConfig struct {
	Port             string
	Tenant           string
	Allowed          []string
	AnonymousID      string
	MaxFragmentBytes int
	MaxFragments     int
}

// MethodPolicy lists the methods a tenant accepts, strongest first, plus the
// subset that is treated as a tunnelled method carrying an inner identity.
type MethodPolicy struct {
	Tenant  string
	Methods []string
	Tunnel  []string
}

// Session is the immutable view of one arbitration session.
type Session struct {
	ID          string
	Port        string
	Peer        string
	Tenant      string
	AnonymousID string
	Stage       string
	Method      string
	Bound       bool
	Bytes       int
	Parts       int
}

// Step reports the outcome of Select and Fragment.
type Step struct {
	SessionID string
	Stage     string
	Method    string
	Bytes     int
	Parts     int
	Remaining int
}

// Result is the peer-supplied authentication outcome handed to Finish.
type Result struct {
	Method  string
	Success bool
	Inner   string
}

// Verdict is the port decision produced by Finish.
type Verdict struct {
	Allowed bool
	Method  string
	Reason  string
}

type sessionState struct {
	ID          string   `json:"id"`
	Port        string   `json:"port"`
	Peer        string   `json:"peer"`
	Tenant      string   `json:"tenant"`
	AnonymousID string   `json:"anonymous_id"`
	Stage       string   `json:"stage"`
	Method      string   `json:"method"`
	MethodIdx   int      `json:"method_idx"`
	Offered     []string `json:"offered"`
	Selected    []string `json:"selected"`
	Bound       bool     `json:"bound"`
	Inner       string   `json:"inner"`
	ChainBytes  int      `json:"chain_bytes"`
	ChainParts  int      `json:"chain_parts"`
	SpentBytes  int      `json:"spent_bytes"`
	SpentParts  int      `json:"spent_parts"`
	MaxBytes    int      `json:"max_bytes"`
	MaxParts    int      `json:"max_parts"`
	Allowed     []string `json:"allowed"`
	Closed      bool     `json:"closed"`
	Reason      string   `json:"reason"`
}

func (s *sessionState) view() Session {
	return Session{
		ID:          s.ID,
		Port:        s.Port,
		Peer:        s.Peer,
		Tenant:      s.Tenant,
		AnonymousID: s.AnonymousID,
		Stage:       s.Stage,
		Method:      s.Method,
		Bound:       s.Bound,
		Bytes:       s.ChainBytes,
		Parts:       s.ChainParts,
	}
}

func (s *sessionState) step() Step {
	return Step{
		SessionID: s.ID,
		Stage:     s.Stage,
		Method:    s.Method,
		Bytes:     s.ChainBytes,
		Parts:     s.ChainParts,
		Remaining: s.MaxBytes - s.SpentBytes,
	}
}

func (s *sessionState) selectedSet() map[string]bool {
	set := make(map[string]bool, len(s.Selected))
	for _, m := range s.Selected {
		set[m] = true
	}
	return set
}

// dropChain discards the in-flight fragment chain and sends the session back
// to method negotiation. Charged budget is never refunded.
func (s *sessionState) dropChain() {
	s.Stage = StageNegotiate
	s.Method = ""
	s.MethodIdx = -1
	s.Offered = nil
	s.ChainBytes = 0
	s.ChainParts = 0
}

type snapshotData struct {
	NextID   int                      `json:"next_id"`
	Policies map[string]MethodPolicy  `json:"policies"`
	Sessions map[string]*sessionState `json:"sessions"`
}

// EapMethodArbiter arbitrates EAP method sequences for 802.1X sessions.
type EapMethodArbiter struct {
	mu       sync.Mutex
	nextID   int
	policies map[string]MethodPolicy
	sessions map[string]*sessionState
}

// NewEapMethodArbiter returns an arbiter with no tenant policy loaded.
func NewEapMethodArbiter() *EapMethodArbiter {
	return &EapMethodArbiter{
		nextID:   1,
		policies: make(map[string]MethodPolicy),
		sessions: make(map[string]*sessionState),
	}
}

func validatePolicy(p MethodPolicy) error {
	if len(p.Methods) == 0 {
		return ErrInvalidPolicy
	}
	seen := make(map[string]bool, len(p.Methods))
	for _, m := range p.Methods {
		if seen[m] {
			return ErrInvalidPolicy
		}
		seen[m] = true
	}
	for _, t := range p.Tunnel {
		if !seen[t] {
			return ErrInvalidPolicy
		}
	}
	return nil
}

func copyPolicy(p MethodPolicy) MethodPolicy {
	out := MethodPolicy{Tenant: p.Tenant}
	out.Methods = append([]string(nil), p.Methods...)
	out.Tunnel = append([]string(nil), p.Tunnel...)
	return out
}

// SetPolicy installs or replaces the method policy of one tenant.
func (a *EapMethodArbiter) SetPolicy(tenant string, p MethodPolicy) error {
	if err := validatePolicy(p); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	stored := copyPolicy(p)
	stored.Tenant = tenant
	a.policies[tenant] = stored
	return nil
}

// Policy returns a copy of the method policy installed for tenant.
func (a *EapMethodArbiter) Policy(tenant string) (MethodPolicy, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.policies[tenant]
	if !ok {
		return MethodPolicy{}, ErrPolicyMissing
	}
	return copyPolicy(p), nil
}

// Begin opens a session for peer on the port described by cfg.
func (a *EapMethodArbiter) Begin(peer string, cfg PortConfig) (Session, error) {
	if strings.TrimSpace(peer) == "" || strings.TrimSpace(cfg.Port) == "" ||
		strings.TrimSpace(cfg.Tenant) == "" || strings.TrimSpace(cfg.AnonymousID) == "" ||
		len(cfg.Allowed) == 0 || cfg.MaxFragmentBytes <= 0 || cfg.MaxFragments <= 0 {
		return Session{}, ErrInvalidPort
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if _, ok := a.policies[cfg.Tenant]; !ok {
		return Session{}, ErrPolicyMissing
	}

	// A new session on a port voids the previous session's unfinished chain;
	// the budget it already consumed stays charged.
	for _, s := range a.sessions {
		if s.Port == cfg.Port && !s.Closed && s.Stage == StageFragment {
			s.dropChain()
		}
	}

	s := &sessionState{
		ID:          fmt.Sprintf("eap-session-%d", a.nextID),
		Port:        cfg.Port,
		Peer:        peer,
		Tenant:      cfg.Tenant,
		AnonymousID: cfg.AnonymousID,
		Stage:       StageNegotiate,
		MethodIdx:   -1,
		MaxBytes:    cfg.MaxFragmentBytes,
		MaxParts:    cfg.MaxFragments,
		Allowed:     append([]string(nil), cfg.Allowed...),
	}
	a.nextID++
	a.sessions[s.ID] = s
	return s.view(), nil
}

func (a *EapMethodArbiter) session(id string) (*sessionState, error) {
	s, ok := a.sessions[id]
	if !ok {
		return nil, ErrUnknownSession
	}
	if s.Closed {
		return s, ErrSessionClosed
	}
	return s, nil
}

// Offer narrows the peer proposal to the port and policy allowed methods and
// returns them in policy order.
func (a *EapMethodArbiter) Offer(sessionID string, methods []string) ([]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	s, err := a.session(sessionID)
	if err != nil {
		return nil, err
	}
	policy := a.policies[s.Tenant]

	peerWant := make(map[string]bool, len(methods))
	for _, m := range methods {
		peerWant[m] = true
	}
	var candidates []string
	for _, m := range policy.Methods {
		if peerWant[m] && containsString(s.Allowed, m) {
			candidates = append(candidates, m)
		}
	}
	if len(candidates) == 0 {
		return nil, ErrMethodRejected
	}
	s.Offered = candidates
	return append([]string(nil), candidates...), nil
}

func containsString(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}

// Select fixes the method of the session, refusing any strength increase.
func (a *EapMethodArbiter) Select(sessionID string, method string) (Step, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	s, err := a.session(sessionID)
	if err != nil {
		return Step{}, err
	}
	if !containsString(s.Offered, method) {
		return Step{}, ErrMethodRejected
	}
	policy := a.policies[s.Tenant]
	idx := indexOf(policy.Methods, method)
	if s.MethodIdx >= 0 && idx < s.MethodIdx {
		return Step{}, ErrUpgradeRejected
	}
	if containsString(s.Selected, method) {
		return Step{}, ErrDuplicateMethod
	}

	s.Method = method
	s.MethodIdx = idx
	s.Selected = append(s.Selected, method)
	s.Stage = StageFragment
	s.ChainBytes = 0
	s.ChainParts = 0
	return s.step(), nil
}

func indexOf(list []string, v string) int {
	for i, item := range list {
		if item == v {
			return i
		}
	}
	return -1
}

// Fragment appends one fragment to the session chain and charges the budget.
func (a *EapMethodArbiter) Fragment(sessionID string, part []byte) (Step, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	s, err := a.session(sessionID)
	if err != nil {
		return Step{}, err
	}
	if s.Method == "" {
		return Step{}, ErrMethodNotSelected
	}
	if len(part) == 0 {
		return Step{}, ErrFragmentEmpty
	}
	if s.SpentBytes+len(part) > s.MaxBytes || s.SpentParts+1 > s.MaxParts {
		// Hard limit: the whole chain is discarded, never truncated.
		s.dropChain()
		return Step{}, ErrFragmentBudget
	}
	s.ChainBytes += len(part)
	s.ChainParts++
	s.SpentBytes += len(part)
	s.SpentParts++
	return s.step(), nil
}

// BindIdentity pairs the outer anonymous identity with the inner identity.
func (a *EapMethodArbiter) BindIdentity(sessionID string, outer string, inner string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	s, err := a.session(sessionID)
	if err != nil {
		return err
	}
	if outer != s.AnonymousID || strings.TrimSpace(inner) == "" || inner == outer {
		return ErrIdentityUnbound
	}
	s.Bound = true
	s.Inner = inner
	return nil
}

// Finish closes the session and turns the peer result into a port verdict.
func (a *EapMethodArbiter) Finish(sessionID string, result Result) (Verdict, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	s, err := a.session(sessionID)
	if err != nil {
		return Verdict{}, err
	}
	if s.Method == "" {
		return Verdict{}, ErrMethodNotSelected
	}
	if result.Method != s.Method {
		return Verdict{}, ErrMethodRejected
	}
	policy := a.policies[s.Tenant]
	if containsString(policy.Tunnel, s.Method) && !s.Bound {
		return Verdict{}, ErrIdentityUnbound
	}

	s.Closed = true
	s.Stage = StageSettled
	s.Reason = "finished"
	verdict := Verdict{Method: s.Method}
	if result.Success {
		verdict.Allowed = true
		verdict.Reason = ReasonAuthenticated
	} else {
		verdict.Reason = ReasonAuthFailed
	}
	return verdict, nil
}

// Abort closes the session with an operator supplied reason.
func (a *EapMethodArbiter) Abort(sessionID string, reason string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	s, err := a.session(sessionID)
	if err != nil {
		return err
	}
	s.Closed = true
	s.Stage = StageAborted
	s.Reason = reason
	return nil
}

// Active returns the current view of a session that is still open.
func (a *EapMethodArbiter) Active(sessionID string) (Session, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[sessionID]
	if !ok || s.Closed {
		return Session{}, false
	}
	return s.view(), true
}

// Snapshot serialises policies and open sessions.
func (a *EapMethodArbiter) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	data := snapshotData{
		NextID:   a.nextID,
		Policies: make(map[string]MethodPolicy, len(a.policies)),
		Sessions: make(map[string]*sessionState, len(a.sessions)),
	}
	for tenant, p := range a.policies {
		data.Policies[tenant] = copyPolicy(p)
	}
	for id, s := range a.sessions {
		copied := *s
		copied.Offered = append([]string(nil), s.Offered...)
		copied.Selected = append([]string(nil), s.Selected...)
		copied.Allowed = append([]string(nil), s.Allowed...)
		data.Sessions[id] = &copied
	}
	return json.Marshal(data)
}

// Restore reloads policies and sessions from a snapshot payload.
func (a *EapMethodArbiter) Restore(data []byte) error {
	var decoded snapshotData
	if err := json.Unmarshal(data, &decoded); err != nil {
		return ErrBadSnapshot
	}
	if decoded.NextID <= 0 || decoded.Policies == nil || decoded.Sessions == nil {
		return ErrBadSnapshot
	}
	for _, p := range decoded.Policies {
		if err := validatePolicy(p); err != nil {
			return ErrBadSnapshot
		}
	}
	for id, s := range decoded.Sessions {
		if s == nil || s.ID != id || s.Port == "" || s.Tenant == "" {
			return ErrBadSnapshot
		}
		if _, ok := decoded.Policies[s.Tenant]; !ok {
			return ErrBadSnapshot
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.nextID = decoded.NextID
	a.policies = make(map[string]MethodPolicy, len(decoded.Policies))
	for tenant, p := range decoded.Policies {
		a.policies[tenant] = copyPolicy(p)
	}
	a.sessions = make(map[string]*sessionState, len(decoded.Sessions))
	for id, s := range decoded.Sessions {
		copied := *s
		copied.Offered = append([]string(nil), s.Offered...)
		copied.Selected = append([]string(nil), s.Selected...)
		copied.Allowed = append([]string(nil), s.Allowed...)
		a.sessions[id] = &copied
	}
	return nil
}
