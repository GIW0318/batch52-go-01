package task

import (
	"errors"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidSession        = errors.New("invalid session id")
	ErrNoFingerprint         = errors.New("offer carries no transport fingerprint")
	ErrInvalidMediaLine      = errors.New("duplicate or invalid media line")
	ErrCredentialReuse       = errors.New("connectivity credential already bound to another session")
	ErrStaleGeneration       = errors.New("generation is not newer than the frozen one")
	ErrAlreadyAnswered       = errors.New("generation already answered")
	ErrFingerprintNotInOffer = errors.New("answer fingerprint is not part of the offer")
	ErrFingerprintMismatch   = errors.New("fingerprint does not match the frozen set")
	ErrFingerprintExpanded   = errors.New("renegotiation may not add fingerprints")
	ErrUnknownSession        = errors.New("session is not known")
	ErrInvalidCandidate      = errors.New("invalid candidate")
	ErrCandidateDenied       = errors.New("candidate address is outside the allowed networks")
	ErrBadSnapshot           = errors.New("malformed snapshot payload")
)

// GuardConfig carries the candidate network policy and generation cap.
type GuardConfig struct {
	AllowedNetworks []string
	MaxGenerations  int
}

// Credential is one connectivity credential pair.
type Credential struct {
	Username string
	Password string
}

// MediaLine is one declared media section of a session description.
type MediaLine struct {
	Index       int
	Kind        string
	Direction   string
	Fingerprint string
}

// Offer is one proposed session description.
type Offer struct {
	SessionID    string
	Fingerprints []string
	Credentials  []Credential
	Media        []MediaLine
	Generation   int
}

// Answer is one accepted session description.
type Answer struct {
	SessionID    string
	Generation   int
	Fingerprints []string
	Credentials  []Credential
	Media        []MediaLine
}

// Candidate is one connectivity candidate offered by a peer.
type Candidate struct {
	SessionID  string
	Generation int
	MediaIndex int
	Address    string
	Port       int
	Protocol   string
	Source     string
}

// BindResult is the outcome of binding a handshake fingerprint.
type BindResult struct {
	SessionID  string
	Generation int
	Matched    bool
	Reason     string
}

// SessionView is the readable projection of one session.
type SessionView struct {
	SessionID    string
	Generation   int
	Fingerprints []string
	Answered     bool
	MediaCount   int
	Candidates   int
}

// WebrtcFingerprintGuard binds signalling fingerprints to the real handshake.
type WebrtcFingerprintGuard struct {
	cfg GuardConfig
	mu  sync.Mutex
}

// NewWebrtcFingerprintGuard builds a guard with the given candidate policy.
func NewWebrtcFingerprintGuard(cfg GuardConfig) *WebrtcFingerprintGuard {
	return &WebrtcFingerprintGuard{cfg: cfg}
}

// Offer registers the fingerprints, credentials and media of a proposal.
func (g *WebrtcFingerprintGuard) Offer(o Offer) error {
	return errNotImplemented
}

// Answer compares the answer against the offer and freezes the fingerprint set.
func (g *WebrtcFingerprintGuard) Answer(a Answer) (BindResult, error) {
	return BindResult{}, errNotImplemented
}

// Bind compares the handshake fingerprint against the frozen set.
func (g *WebrtcFingerprintGuard) Bind(sessionID string, generation int, fingerprint string) (BindResult, error) {
	return BindResult{}, errNotImplemented
}

// AddCandidate admits or rejects one connectivity candidate.
func (g *WebrtcFingerprintGuard) AddCandidate(c Candidate) error {
	return errNotImplemented
}

// Renegotiate applies a newer session description without widening the fingerprints.
func (g *WebrtcFingerprintGuard) Renegotiate(o Offer) error {
	return errNotImplemented
}

// RestartConnectivity replaces the credential of one session and keeps the binding.
func (g *WebrtcFingerprintGuard) RestartConnectivity(sessionID string, generation int, cred Credential) error {
	return errNotImplemented
}

// Session returns the readable projection of one session.
func (g *WebrtcFingerprintGuard) Session(sessionID string) (SessionView, error) {
	return SessionView{}, errNotImplemented
}

// Fingerprints returns the frozen fingerprint set of one generation.
func (g *WebrtcFingerprintGuard) Fingerprints(sessionID string, generation int) ([]string, error) {
	return nil, errNotImplemented
}

// CredentialUsed reports whether a credential pair is already bound.
func (g *WebrtcFingerprintGuard) CredentialUsed(username, password string) bool {
	return false
}

// Snapshot serialises the negotiations and fingerprint bindings.
func (g *WebrtcFingerprintGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the negotiations and fingerprint bindings.
func (g *WebrtcFingerprintGuard) Restore(data []byte) error {
	return errNotImplemented
}
