package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"sort"
	"strings"
	"sync"
)

var (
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
	ErrGenerationLimit       = errors.New("generation limit exceeded")
)

const defaultMaxGenerations = 16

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

// CandidateRejection records a denied candidate for later auditing.
type CandidateRejection struct {
	Candidate Candidate
	Reason    string
}

type credentialKey struct {
	username string
	password string
}

type generationState struct {
	number       int
	fingerprints []string
	frozen       []string
	answered     bool
	media        []MediaLine
	candidates   []Candidate
}

type sessionState struct {
	id          string
	history     []*generationState
	credentials []Credential
	rejections  []candidateRejection
	tombstones  map[int]map[string]struct{}
}

type candidateRejection struct {
	candidate Candidate
	reason    string
}

type snapshotEnvelope struct {
	Version  int    `json:"version"`
	Payload  []byte `json:"payload"`
	Checksum string `json:"checksum"`
}

type snapshotState struct {
	Sessions []snapshotSession `json:"sessions"`
}

type snapshotSession struct {
	SessionID   string               `json:"session_id"`
	Credentials []Credential         `json:"credentials,omitempty"`
	Generations []snapshotGeneration `json:"generations"`
	Rejections  []snapshotRejection  `json:"rejections,omitempty"`
	Tombstones  []snapshotTombstone  `json:"tombstones,omitempty"`
}

type snapshotGeneration struct {
	Generation   int         `json:"generation"`
	Fingerprints []string    `json:"fingerprints"`
	Frozen       []string    `json:"frozen,omitempty"`
	Answered     bool        `json:"answered"`
	Media        []MediaLine `json:"media,omitempty"`
	Candidates   []Candidate `json:"candidates,omitempty"`
}

type snapshotRejection struct {
	Candidate Candidate `json:"candidate"`
	Reason    string    `json:"reason"`
}

type snapshotTombstone struct {
	MediaIndex   int      `json:"media_index"`
	Fingerprints []string `json:"fingerprints"`
}

// WebrtcFingerprintGuard binds signalling fingerprints to the real handshake.
type WebrtcFingerprintGuard struct {
	cfg         GuardConfig
	mu          sync.Mutex
	sessions    map[string]*sessionState
	credentials map[credentialKey]string
	allowed     []netip.Prefix
}

// NewWebrtcFingerprintGuard builds a guard with the given candidate policy.
func NewWebrtcFingerprintGuard(cfg GuardConfig) *WebrtcFingerprintGuard {
	normalized := GuardConfig{
		AllowedNetworks: append([]string(nil), cfg.AllowedNetworks...),
		MaxGenerations:  cfg.MaxGenerations,
	}
	if normalized.MaxGenerations <= 0 {
		normalized.MaxGenerations = defaultMaxGenerations
	}

	g := &WebrtcFingerprintGuard{
		cfg:         normalized,
		sessions:    make(map[string]*sessionState),
		credentials: make(map[credentialKey]string),
	}
	for _, raw := range normalized.AllowedNetworks {
		if prefix, ok := parseNetwork(raw); ok {
			g.allowed = append(g.allowed, prefix)
		}
	}
	return g
}

// Offer registers the fingerprints, credentials and media of a proposal.
func (g *WebrtcFingerprintGuard) Offer(o Offer) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	sessionID := strings.TrimSpace(o.SessionID)
	if sessionID == "" {
		return ErrInvalidSession
	}
	fingerprints, err := normalizeFingerprints(o.Fingerprints)
	if err != nil {
		return err
	}
	media, err := normalizeMedia(o.Media, fingerprints)
	if err != nil {
		return err
	}
	credentials := normalizeCredentials(o.Credentials)

	session := g.sessions[sessionID]
	if session == nil {
		if err := g.checkCredentialsLocked(sessionID, credentials); err != nil {
			return err
		}
		generation := &generationState{
			number:       o.Generation,
			fingerprints: fingerprints,
			media:        media,
		}
		session = &sessionState{
			id:          sessionID,
			history:     []*generationState{generation},
			credentials: cloneCredentials(credentials),
			tombstones:  make(map[int]map[string]struct{}),
		}
		g.sessions[sessionID] = session
		g.commitCredentialsLocked(session, credentials)
		return nil
	}

	current := currentGeneration(session)
	if o.Generation < current.number {
		return ErrStaleGeneration
	}
	if o.Generation > current.number {
		return g.renegotiateLocked(session, o.Generation, fingerprints, media, credentials, len(credentials) > 0)
	}

	if err := g.checkCredentialsLocked(sessionID, credentials); err != nil {
		return err
	}
	if current.answered {
		if !isSubset(fingerprints, current.frozen) {
			return ErrFingerprintExpanded
		}
		if err := checkMediaTombstones(session, media); err != nil {
			return err
		}
		if len(credentials) > 0 {
			g.commitCredentialsLocked(session, credentials)
		}
		return nil
	}

	if err := checkMediaTombstones(session, media); err != nil {
		return err
	}
	candidates, removed := carryCandidates(current, media)
	current.fingerprints = fingerprints
	current.media = media
	current.candidates = candidates
	recordTombstones(session, removed)
	if len(credentials) > 0 {
		g.commitCredentialsLocked(session, credentials)
	}
	return nil
}

// Answer compares the answer against the offer and freezes the fingerprint set.
func (g *WebrtcFingerprintGuard) Answer(a Answer) (BindResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	sessionID := strings.TrimSpace(a.SessionID)
	result := BindResult{SessionID: sessionID, Generation: a.Generation}
	if sessionID == "" {
		return result, ErrInvalidSession
	}
	session := g.sessions[sessionID]
	if session == nil {
		return result, ErrUnknownSession
	}
	current := currentGeneration(session)
	if a.Generation != current.number {
		return result, ErrStaleGeneration
	}
	if current.answered {
		return result, ErrAlreadyAnswered
	}

	fingerprints, err := normalizeFingerprints(a.Fingerprints)
	if err != nil {
		return result, err
	}
	if !isSubset(fingerprints, current.fingerprints) {
		return result, ErrFingerprintNotInOffer
	}

	media := current.media
	if len(a.Media) > 0 {
		media, err = normalizeMedia(a.Media, fingerprints)
		if err != nil {
			return result, err
		}
		if err := checkMediaTombstones(session, media); err != nil {
			return result, err
		}
	}

	credentials := normalizeCredentials(a.Credentials)
	if err := g.checkCredentialsLocked(sessionID, credentials); err != nil {
		return result, err
	}

	if len(a.Media) > 0 {
		candidates, removed := carryCandidates(current, media)
		current.media = media
		current.candidates = candidates
		recordTombstones(session, removed)
	}
	if len(credentials) > 0 {
		g.commitCredentialsLocked(session, credentials)
	}
	current.frozen = fingerprints
	current.answered = true
	result.Matched = true
	return result, nil
}

// Bind compares the handshake fingerprint against the frozen set.
func (g *WebrtcFingerprintGuard) Bind(sessionID string, generation int, fingerprint string) (BindResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	sessionID = strings.TrimSpace(sessionID)
	result := BindResult{SessionID: sessionID, Generation: generation}
	if sessionID == "" {
		return result, ErrInvalidSession
	}
	session := g.sessions[sessionID]
	if session == nil {
		return result, ErrUnknownSession
	}
	current := currentGeneration(session)
	if generation != current.number {
		return result, ErrStaleGeneration
	}
	if !current.answered || !containsSorted(current.frozen, strings.TrimSpace(fingerprint)) {
		result.Reason = "fingerprint-mismatch"
		return result, ErrFingerprintMismatch
	}
	result.Matched = true
	return result, nil
}

// AddCandidate admits or rejects one connectivity candidate.
func (g *WebrtcFingerprintGuard) AddCandidate(c Candidate) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	sessionID := strings.TrimSpace(c.SessionID)
	c.SessionID = sessionID
	if sessionID == "" {
		return ErrInvalidSession
	}
	session := g.sessions[sessionID]
	if session == nil {
		return ErrUnknownSession
	}
	current := currentGeneration(session)
	if c.Generation != current.number {
		g.recordRejection(session, c, "stale-generation")
		return ErrStaleGeneration
	}
	if c.Port <= 0 || c.Port > 65535 {
		g.recordRejection(session, c, "invalid-port")
		return ErrInvalidCandidate
	}
	protocol := strings.ToLower(strings.TrimSpace(c.Protocol))
	if protocol != "udp" && protocol != "tcp" {
		g.recordRejection(session, c, "invalid-protocol")
		return ErrInvalidCandidate
	}
	if !hasMediaIndex(current.media, c.MediaIndex) {
		g.recordRejection(session, c, "unknown-media-line")
		return ErrInvalidCandidate
	}

	addr, reason, ok := g.validateCandidateAddress(c.Address)
	if !ok {
		g.recordRejection(session, c, reason)
		return ErrCandidateDenied
	}

	c.Address = addr.String()
	c.Protocol = protocol
	current.candidates = append(current.candidates, c)
	return nil
}

// Renegotiate applies a newer session description without widening the fingerprints.
func (g *WebrtcFingerprintGuard) Renegotiate(o Offer) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	sessionID := strings.TrimSpace(o.SessionID)
	if sessionID == "" {
		return ErrInvalidSession
	}
	fingerprints, err := normalizeFingerprints(o.Fingerprints)
	if err != nil {
		return err
	}
	media, err := normalizeMedia(o.Media, fingerprints)
	if err != nil {
		return err
	}
	credentials := normalizeCredentials(o.Credentials)
	session := g.sessions[sessionID]
	if session == nil {
		return ErrUnknownSession
	}
	return g.renegotiateLocked(session, o.Generation, fingerprints, media, credentials, len(credentials) > 0)
}

// RestartConnectivity replaces the credential of one session and keeps the binding.
func (g *WebrtcFingerprintGuard) RestartConnectivity(sessionID string, generation int, cred Credential) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return ErrInvalidSession
	}
	session := g.sessions[sessionID]
	if session == nil {
		return ErrUnknownSession
	}
	current := currentGeneration(session)
	if generation != current.number {
		return ErrStaleGeneration
	}
	credentials := normalizeCredentials([]Credential{cred})
	if err := g.checkCredentialsLocked(sessionID, credentials); err != nil {
		return err
	}
	g.commitCredentialsLocked(session, credentials)
	return nil
}

// Session returns the readable projection of one session.
func (g *WebrtcFingerprintGuard) Session(sessionID string) (SessionView, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return SessionView{}, ErrInvalidSession
	}
	session := g.sessions[sessionID]
	if session == nil {
		return SessionView{}, ErrUnknownSession
	}
	current := currentGeneration(session)
	fingerprints := current.fingerprints
	if current.answered {
		fingerprints = current.frozen
	}
	return SessionView{
		SessionID:    sessionID,
		Generation:   current.number,
		Fingerprints: cloneSorted(fingerprints),
		Answered:     current.answered,
		MediaCount:   len(current.media),
		Candidates:   len(current.candidates),
	}, nil
}

// Fingerprints returns the frozen fingerprint set of one generation.
func (g *WebrtcFingerprintGuard) Fingerprints(sessionID string, generation int) ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, ErrInvalidSession
	}
	session := g.sessions[sessionID]
	if session == nil {
		return nil, ErrUnknownSession
	}
	state := findGeneration(session, generation)
	if state == nil {
		return nil, ErrStaleGeneration
	}
	if state.answered {
		return cloneSorted(state.frozen), nil
	}
	return cloneSorted(state.fingerprints), nil
}

// CredentialUsed reports whether a credential pair is already bound.
func (g *WebrtcFingerprintGuard) CredentialUsed(username, password string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	key, ok := makeCredentialKey(Credential{Username: username, Password: password})
	if !ok {
		return false
	}
	_, used := g.credentials[key]
	return used
}

// CandidateRejections returns the denied candidates of one session.
func (g *WebrtcFingerprintGuard) CandidateRejections(sessionID string) ([]CandidateRejection, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, ErrInvalidSession
	}
	session := g.sessions[sessionID]
	if session == nil {
		return nil, ErrUnknownSession
	}
	rejections := make([]CandidateRejection, 0, len(session.rejections))
	for _, rejection := range session.rejections {
		rejections = append(rejections, CandidateRejection{
			Candidate: rejection.candidate,
			Reason:    rejection.reason,
		})
	}
	return rejections, nil
}

// Snapshot serialises the negotiations and fingerprint bindings.
func (g *WebrtcFingerprintGuard) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	state := snapshotState{}
	sessionIDs := make([]string, 0, len(g.sessions))
	for sessionID := range g.sessions {
		sessionIDs = append(sessionIDs, sessionID)
	}
	sort.Strings(sessionIDs)
	for _, sessionID := range sessionIDs {
		state.Sessions = append(state.Sessions, snapshotSessionFrom(g.sessions[sessionID]))
	}

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Version:  1,
		Payload:  payload,
		Checksum: hex.EncodeToString(sum[:]),
	}
	return json.Marshal(envelope)
}

// Restore replaces the negotiations and fingerprint bindings.
func (g *WebrtcFingerprintGuard) Restore(data []byte) error {
	state, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	sessions := make(map[string]*sessionState, len(state.Sessions))
	credentials := make(map[credentialKey]string)
	for _, saved := range state.Sessions {
		session, err := g.sessionFromSnapshot(saved, sessions, credentials)
		if err != nil {
			return ErrBadSnapshot
		}
		sessions[session.id] = session
	}
	g.sessions = sessions
	g.credentials = credentials
	return nil
}

func (g *WebrtcFingerprintGuard) renegotiateLocked(session *sessionState, generation int, fingerprints []string, media []MediaLine, credentials []Credential, updateCredentials bool) error {
	current := currentGeneration(session)
	if generation <= current.number {
		return ErrStaleGeneration
	}
	baseline := current.fingerprints
	if current.answered {
		baseline = current.frozen
	}
	if !isSubset(fingerprints, baseline) {
		return ErrFingerprintExpanded
	}
	if len(session.history) >= g.cfg.MaxGenerations {
		return ErrGenerationLimit
	}
	if err := checkMediaTombstones(session, media); err != nil {
		return err
	}
	if updateCredentials {
		if err := g.checkCredentialsLocked(session.id, credentials); err != nil {
			return err
		}
	}

	candidates, removed := carryCandidates(current, media)
	next := &generationState{
		number:       generation,
		fingerprints: fingerprints,
		media:        media,
		candidates:   candidates,
	}
	if updateCredentials {
		g.commitCredentialsLocked(session, credentials)
	}
	recordTombstones(session, removed)
	session.history = append(session.history, next)
	return nil
}

func (g *WebrtcFingerprintGuard) checkCredentialsLocked(sessionID string, credentials []Credential) error {
	for _, credential := range credentials {
		key, ok := makeCredentialKey(credential)
		if !ok {
			continue
		}
		if owner, used := g.credentials[key]; used && owner != sessionID {
			return ErrCredentialReuse
		}
	}
	return nil
}

func (g *WebrtcFingerprintGuard) commitCredentialsLocked(session *sessionState, credentials []Credential) {
	desired := make(map[credentialKey]struct{}, len(credentials))
	for _, credential := range credentials {
		if key, ok := makeCredentialKey(credential); ok {
			desired[key] = struct{}{}
		}
	}
	for _, credential := range session.credentials {
		key, ok := makeCredentialKey(credential)
		if !ok {
			continue
		}
		if _, keep := desired[key]; !keep && g.credentials[key] == session.id {
			delete(g.credentials, key)
		}
	}
	session.credentials = cloneCredentials(credentials)
	for key := range desired {
		g.credentials[key] = session.id
	}
}

func (g *WebrtcFingerprintGuard) validateCandidateAddress(raw string) (netip.Addr, string, bool) {
	address := strings.TrimSpace(raw)
	if strings.HasPrefix(address, "[") && strings.HasSuffix(address, "]") {
		address = strings.TrimSuffix(strings.TrimPrefix(address, "["), "]")
	}
	addr, err := netip.ParseAddr(address)
	if err != nil {
		return netip.Addr{}, "invalid-address", false
	}
	addr = addr.Unmap()
	switch {
	case addr.IsLoopback():
		return netip.Addr{}, "loopback", false
	case addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast():
		return netip.Addr{}, "link-local", false
	case addr.IsUnspecified():
		return netip.Addr{}, "unspecified", false
	case addr.IsMulticast():
		return netip.Addr{}, "multicast", false
	case addr.Is4() && addr == netip.MustParseAddr("255.255.255.255"):
		return netip.Addr{}, "broadcast", false
	}
	for _, prefix := range g.allowed {
		if prefix.Contains(addr) {
			return addr, "", true
		}
	}
	return netip.Addr{}, "outside-allowed-networks", false
}

func (g *WebrtcFingerprintGuard) recordRejection(session *sessionState, candidate Candidate, reason string) {
	session.rejections = append(session.rejections, candidateRejection{
		candidate: candidate,
		reason:    reason,
	})
}

func (g *WebrtcFingerprintGuard) sessionFromSnapshot(saved snapshotSession, sessions map[string]*sessionState, credentials map[credentialKey]string) (*sessionState, error) {
	sessionID := strings.TrimSpace(saved.SessionID)
	if sessionID == "" {
		return nil, ErrBadSnapshot
	}
	if _, exists := sessions[sessionID]; exists {
		return nil, ErrBadSnapshot
	}
	if len(saved.Generations) == 0 || len(saved.Generations) > g.cfg.MaxGenerations {
		return nil, ErrBadSnapshot
	}

	session := &sessionState{
		id:         sessionID,
		tombstones: make(map[int]map[string]struct{}),
	}
	previousGeneration := 0
	first := true
	for _, savedGeneration := range saved.Generations {
		if !first && savedGeneration.Generation <= previousGeneration {
			return nil, ErrBadSnapshot
		}
		first = false
		previousGeneration = savedGeneration.Generation

		fingerprints, err := normalizeFingerprints(savedGeneration.Fingerprints)
		if err != nil {
			return nil, ErrBadSnapshot
		}
		media, err := normalizeMedia(savedGeneration.Media, fingerprints)
		if err != nil {
			return nil, ErrBadSnapshot
		}
		generation := &generationState{
			number:       savedGeneration.Generation,
			fingerprints: fingerprints,
			answered:     savedGeneration.Answered,
			media:        media,
		}
		if savedGeneration.Answered {
			frozen, err := normalizeFingerprints(savedGeneration.Frozen)
			if err != nil || !isSubset(frozen, fingerprints) {
				return nil, ErrBadSnapshot
			}
			generation.frozen = frozen
		} else if len(savedGeneration.Frozen) != 0 {
			return nil, ErrBadSnapshot
		}
		session.history = append(session.history, generation)
	}

	for _, savedGeneration := range saved.Generations {
		generation := findGeneration(session, savedGeneration.Generation)
		if generation == nil {
			return nil, ErrBadSnapshot
		}
		for _, candidate := range savedGeneration.Candidates {
			candidate.SessionID = strings.TrimSpace(candidate.SessionID)
			if candidate.SessionID != "" && candidate.SessionID != sessionID {
				return nil, ErrBadSnapshot
			}
			candidate.SessionID = sessionID
			if err := g.validateRestoredCandidate(candidate, session); err != nil {
				return nil, ErrBadSnapshot
			}
			generation.candidates = append(generation.candidates, candidate)
		}
	}

	for _, savedRejection := range saved.Rejections {
		candidate := savedRejection.Candidate
		candidate.SessionID = strings.TrimSpace(candidate.SessionID)
		if candidate.SessionID != "" && candidate.SessionID != sessionID {
			return nil, ErrBadSnapshot
		}
		candidate.SessionID = sessionID
		session.rejections = append(session.rejections, candidateRejection{
			candidate: candidate,
			reason:    savedRejection.Reason,
		})
	}

	for _, savedTombstone := range saved.Tombstones {
		if savedTombstone.MediaIndex < 0 || len(savedTombstone.Fingerprints) == 0 {
			return nil, ErrBadSnapshot
		}
		for _, fingerprint := range savedTombstone.Fingerprints {
			fingerprint = strings.TrimSpace(fingerprint)
			if fingerprint == "" {
				return nil, ErrBadSnapshot
			}
			if session.tombstones[savedTombstone.MediaIndex] == nil {
				session.tombstones[savedTombstone.MediaIndex] = make(map[string]struct{})
			}
			session.tombstones[savedTombstone.MediaIndex][fingerprint] = struct{}{}
		}
	}

	session.credentials = normalizeCredentials(saved.Credentials)
	for _, credential := range session.credentials {
		key, ok := makeCredentialKey(credential)
		if !ok {
			continue
		}
		if _, exists := credentials[key]; exists {
			return nil, ErrBadSnapshot
		}
		credentials[key] = sessionID
	}
	return session, nil
}

func (g *WebrtcFingerprintGuard) validateRestoredCandidate(candidate Candidate, session *sessionState) error {
	if candidate.Port <= 0 || candidate.Port > 65535 {
		return ErrBadSnapshot
	}
	protocol := strings.ToLower(strings.TrimSpace(candidate.Protocol))
	if protocol != "udp" && protocol != "tcp" {
		return ErrBadSnapshot
	}
	generation := findGeneration(session, candidate.Generation)
	if generation == nil || !hasMediaIndex(generation.media, candidate.MediaIndex) {
		return ErrBadSnapshot
	}
	_, _, ok := g.validateCandidateAddress(candidate.Address)
	if !ok {
		return ErrBadSnapshot
	}
	return nil
}

func decodeSnapshot(data []byte) (snapshotState, error) {
	var envelope snapshotEnvelope
	if err := decodeJSON(data, &envelope); err != nil || envelope.Version != 1 {
		return snapshotState{}, ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return snapshotState{}, ErrBadSnapshot
	}
	var state snapshotState
	if err := decodeJSON(envelope.Payload, &state); err != nil {
		return snapshotState{}, ErrBadSnapshot
	}
	return state, nil
}

func decodeJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return ErrBadSnapshot
	}
	return nil
}

func snapshotSessionFrom(session *sessionState) snapshotSession {
	saved := snapshotSession{
		SessionID:   session.id,
		Credentials: cloneCredentials(session.credentials),
	}
	for _, generation := range session.history {
		saved.Generations = append(saved.Generations, snapshotGeneration{
			Generation:   generation.number,
			Fingerprints: cloneSorted(generation.fingerprints),
			Frozen:       cloneSorted(generation.frozen),
			Answered:     generation.answered,
			Media:        cloneMedia(generation.media),
			Candidates:   cloneCandidates(generation.candidates),
		})
	}
	for _, rejection := range session.rejections {
		saved.Rejections = append(saved.Rejections, snapshotRejection{
			Candidate: rejection.candidate,
			Reason:    rejection.reason,
		})
	}
	indices := make([]int, 0, len(session.tombstones))
	for index := range session.tombstones {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	for _, index := range indices {
		fingerprints := make([]string, 0, len(session.tombstones[index]))
		for fingerprint := range session.tombstones[index] {
			fingerprints = append(fingerprints, fingerprint)
		}
		sort.Strings(fingerprints)
		saved.Tombstones = append(saved.Tombstones, snapshotTombstone{
			MediaIndex:   index,
			Fingerprints: fingerprints,
		})
	}
	return saved
}

func parseNetwork(raw string) (netip.Prefix, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return netip.Prefix{}, false
	}
	if prefix, err := netip.ParsePrefix(raw); err == nil {
		return prefix.Masked(), true
	}
	if address, err := netip.ParseAddr(raw); err == nil {
		address = address.Unmap()
		return netip.PrefixFrom(address, address.BitLen()), true
	}
	return netip.Prefix{}, false
}

func normalizeFingerprints(input []string) ([]string, error) {
	if len(input) == 0 {
		return nil, ErrNoFingerprint
	}
	seen := make(map[string]struct{}, len(input))
	output := make([]string, 0, len(input))
	for _, fingerprint := range input {
		fingerprint = strings.TrimSpace(fingerprint)
		if fingerprint == "" {
			return nil, ErrNoFingerprint
		}
		if _, exists := seen[fingerprint]; exists {
			continue
		}
		seen[fingerprint] = struct{}{}
		output = append(output, fingerprint)
	}
	if len(output) == 0 {
		return nil, ErrNoFingerprint
	}
	sort.Strings(output)
	return output, nil
}

func normalizeMedia(input []MediaLine, fingerprints []string) ([]MediaLine, error) {
	seen := make(map[int]struct{}, len(input))
	output := make([]MediaLine, 0, len(input))
	for _, line := range input {
		if line.Index < 0 {
			return nil, ErrInvalidMediaLine
		}
		if _, exists := seen[line.Index]; exists {
			return nil, ErrInvalidMediaLine
		}
		kind := strings.ToLower(strings.TrimSpace(line.Kind))
		if kind != "audio" && kind != "video" {
			return nil, ErrInvalidMediaLine
		}
		fingerprint := strings.TrimSpace(line.Fingerprint)
		if fingerprint != "" && !containsSorted(fingerprints, fingerprint) {
			return nil, ErrInvalidMediaLine
		}
		seen[line.Index] = struct{}{}
		line.Kind = kind
		line.Direction = strings.TrimSpace(line.Direction)
		line.Fingerprint = fingerprint
		output = append(output, line)
	}
	sort.Slice(output, func(i, j int) bool {
		return output[i].Index < output[j].Index
	})
	return output, nil
}

func normalizeCredentials(input []Credential) []Credential {
	seen := make(map[credentialKey]struct{}, len(input))
	output := make([]Credential, 0, len(input))
	for _, credential := range input {
		key, ok := makeCredentialKey(credential)
		if !ok {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		output = append(output, credential)
	}
	return output
}

func makeCredentialKey(credential Credential) (credentialKey, bool) {
	if credential.Username == "" && credential.Password == "" {
		return credentialKey{}, false
	}
	return credentialKey{username: credential.Username, password: credential.Password}, true
}

func currentGeneration(session *sessionState) *generationState {
	return session.history[len(session.history)-1]
}

func findGeneration(session *sessionState, number int) *generationState {
	for _, generation := range session.history {
		if generation.number == number {
			return generation
		}
	}
	return nil
}

func hasMediaIndex(media []MediaLine, index int) bool {
	for _, line := range media {
		if line.Index == index {
			return true
		}
	}
	return false
}

func carryCandidates(current *generationState, media []MediaLine) ([]Candidate, []MediaLine) {
	candidates := make([]Candidate, 0, len(current.candidates))
	for _, candidate := range current.candidates {
		if hasMediaIndex(media, candidate.MediaIndex) {
			candidates = append(candidates, candidate)
		}
	}
	removed := make([]MediaLine, 0)
	for _, line := range current.media {
		if !hasMediaIndex(media, line.Index) {
			removed = append(removed, line)
		}
	}
	return candidates, removed
}

func recordTombstones(session *sessionState, removed []MediaLine) {
	for _, line := range removed {
		if line.Fingerprint == "" {
			continue
		}
		if session.tombstones[line.Index] == nil {
			session.tombstones[line.Index] = make(map[string]struct{})
		}
		session.tombstones[line.Index][line.Fingerprint] = struct{}{}
	}
}

func checkMediaTombstones(session *sessionState, media []MediaLine) error {
	for _, line := range media {
		if line.Fingerprint == "" {
			continue
		}
		if _, forbidden := session.tombstones[line.Index][line.Fingerprint]; forbidden {
			return ErrInvalidMediaLine
		}
	}
	return nil
}

func isSubset(input, set []string) bool {
	for _, value := range input {
		if !containsSorted(set, value) {
			return false
		}
	}
	return true
}

func containsSorted(values []string, target string) bool {
	index := sort.SearchStrings(values, target)
	return index < len(values) && values[index] == target
}

func cloneSorted(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	output := append([]string(nil), values...)
	sort.Strings(output)
	return output
}

func cloneCredentials(values []Credential) []Credential {
	if len(values) == 0 {
		return nil
	}
	return append([]Credential(nil), values...)
}

func cloneMedia(values []MediaLine) []MediaLine {
	if len(values) == 0 {
		return nil
	}
	return append([]MediaLine(nil), values...)
}

func cloneCandidates(values []Candidate) []Candidate {
	if len(values) == 0 {
		return nil
	}
	return append([]Candidate(nil), values...)
}
