package task

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidRequest   = errors.New("invalid request fields")
	ErrInvalidKeyID     = errors.New("invalid key id")
	ErrInvalidSecret    = errors.New("invalid key secret")
	ErrInvalidKeyWindow = errors.New("invalid key validity window")
	ErrKeyExists        = errors.New("key id already registered")
	ErrUnknownKey       = errors.New("unknown key id")
	ErrKeyRetired       = errors.New("key is retired")
	ErrAlreadyRetired   = errors.New("key already retired")
	ErrKeyNotYetValid   = errors.New("key not yet valid")
	ErrKeyExpired       = errors.New("key expired")
	ErrClockSkew        = errors.New("timestamp outside allowed skew")
	ErrInvalidNonce     = errors.New("invalid nonce")
	ErrNonceReused      = errors.New("nonce already consumed")
	ErrNonceCacheFull   = errors.New("nonce cache is full")
	ErrBadSignature     = errors.New("request signature mismatch")
	ErrBodyTooLarge     = errors.New("request body exceeds digest limit")
	ErrInvalidConfig    = errors.New("invalid verifier configuration")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

const (
	defaultSkew          = 5 * time.Minute
	defaultNonceWindow   = 10 * time.Minute
	defaultMaxBody       = 1 << 20
	defaultNonceCapacity = 4096
	minSecretLength      = 16
	snapshotVersion      = 1
)

// Request is one signed call.
type Request struct {
	Method    string
	Path      string
	Query     map[string][]string
	Headers   map[string]string
	Body      []byte
	KeyID     string
	Nonce     string
	Timestamp time.Time
	Signature string
}

// Verdict describes a verified request.
type Verdict struct {
	KeyID      string
	Canonical  string
	BodyDigest string
}

// Stats reports verifier counters.
type Stats struct {
	Keys         int
	Retired      int
	Signs        int64
	Verifies     int64
	Rejected     int64
	NonceReplays int64
}

type keyEntry struct {
	secret    []byte
	notBefore time.Time
	notAfter  time.Time
	retired   bool
}

// RequestSignatureVerifier canonicalises, signs and verifies requests.
type RequestSignatureVerifier struct {
	mu            sync.Mutex
	keys          map[string]*keyEntry
	nonces        map[string]time.Time
	now           time.Time
	nowSet        bool
	skew          time.Duration
	nonceWindow   time.Duration
	maxBody       int
	nonceCapacity int
	signedHeaders []string
	signs         int64
	verifies      int64
	rejected      int64
	nonceReplays  int64
}

func NewRequestSignatureVerifier() *RequestSignatureVerifier {
	return &RequestSignatureVerifier{
		keys:          make(map[string]*keyEntry),
		nonces:        make(map[string]time.Time),
		skew:          defaultSkew,
		nonceWindow:   defaultNonceWindow,
		maxBody:       defaultMaxBody,
		nonceCapacity: defaultNonceCapacity,
	}
}

func (v *RequestSignatureVerifier) SetNow(now time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.now = now
	v.nowSet = true
}

func (v *RequestSignatureVerifier) clockNow() time.Time {
	if v.nowSet {
		return v.now
	}
	return time.Now()
}

func (v *RequestSignatureVerifier) AddKey(kid string, secret []byte, notBefore, notAfter time.Time) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if strings.TrimSpace(kid) == "" {
		return ErrInvalidKeyID
	}
	if len(secret) < minSecretLength {
		return ErrInvalidSecret
	}
	if !notBefore.Before(notAfter) {
		return ErrInvalidKeyWindow
	}
	if _, ok := v.keys[kid]; ok {
		return ErrKeyExists
	}
	secretCopy := make([]byte, len(secret))
	copy(secretCopy, secret)
	v.keys[kid] = &keyEntry{secret: secretCopy, notBefore: notBefore, notAfter: notAfter}
	return nil
}

func (v *RequestSignatureVerifier) RetireKey(kid string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	entry, ok := v.keys[kid]
	if !ok {
		return ErrUnknownKey
	}
	if entry.retired {
		return ErrAlreadyRetired
	}
	entry.retired = true
	return nil
}

func (v *RequestSignatureVerifier) Sign(req Request) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	entry, ok := v.keys[req.KeyID]
	if !ok {
		return "", ErrUnknownKey
	}
	if entry.retired {
		return "", ErrKeyRetired
	}
	if strings.TrimSpace(req.Nonce) == "" {
		return "", ErrInvalidNonce
	}
	canonical, _, err := v.canonicalizeLocked(req)
	if err != nil {
		return "", err
	}
	v.signs++
	return computeMAC(entry.secret, canonical), nil
}

func (v *RequestSignatureVerifier) Verify(req Request) (Verdict, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.verifies++
	verdict, err := v.verifyLocked(req)
	if err != nil {
		v.rejected++
		return Verdict{}, err
	}
	return verdict, nil
}

func (v *RequestSignatureVerifier) verifyLocked(req Request) (Verdict, error) {
	if strings.TrimSpace(req.Method) == "" || req.Path == "" || strings.TrimSpace(req.KeyID) == "" ||
		strings.TrimSpace(req.Nonce) == "" || req.Timestamp.IsZero() {
		return Verdict{}, ErrInvalidRequest
	}
	entry, ok := v.keys[req.KeyID]
	if !ok {
		return Verdict{}, ErrUnknownKey
	}
	if req.Timestamp.Before(entry.notBefore) {
		return Verdict{}, ErrKeyNotYetValid
	}
	if req.Timestamp.After(entry.notAfter) {
		return Verdict{}, ErrKeyExpired
	}
	now := v.clockNow()
	diff := now.Sub(req.Timestamp)
	if diff < 0 {
		diff = -diff
	}
	if diff > v.skew {
		return Verdict{}, ErrClockSkew
	}
	canonical, digest, err := v.canonicalizeLocked(req)
	if err != nil {
		return Verdict{}, err
	}
	want := computeMAC(entry.secret, canonical)
	got, err := hex.DecodeString(req.Signature)
	if err != nil {
		return Verdict{}, ErrBadSignature
	}
	wantBytes, err := hex.DecodeString(want)
	if err != nil {
		return Verdict{}, ErrBadSignature
	}
	if !hmac.Equal(got, wantBytes) {
		return Verdict{}, ErrBadSignature
	}
	if err := v.consumeNonceLocked(req.KeyID, req.Nonce, req.Timestamp); err != nil {
		return Verdict{}, err
	}
	return Verdict{KeyID: req.KeyID, Canonical: canonical, BodyDigest: digest}, nil
}

func (v *RequestSignatureVerifier) Canonicalize(req Request) (string, string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.canonicalizeLocked(req)
}

func (v *RequestSignatureVerifier) canonicalizeLocked(req Request) (string, string, error) {
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		return "", "", ErrInvalidRequest
	}
	if !strings.HasPrefix(req.Path, "/") {
		return "", "", ErrInvalidRequest
	}
	if len(req.Body) > v.maxBody {
		return "", "", ErrBodyTooLarge
	}

	type pair struct {
		key   string
		value string
	}
	pairs := make([]pair, 0, len(req.Query))
	for key, values := range req.Query {
		encodedKey := url.QueryEscape(key)
		for _, value := range values {
			pairs = append(pairs, pair{key: encodedKey, value: url.QueryEscape(value)})
		}
	}
	sort.SliceStable(pairs, func(i, j int) bool { return pairs[i].key < pairs[j].key })
	queryParts := make([]string, 0, len(pairs))
	for _, p := range pairs {
		queryParts = append(queryParts, p.key+"="+p.value)
	}
	query := strings.Join(queryParts, "&")

	headerSection := ""
	if len(v.signedHeaders) > 0 && len(req.Headers) > 0 {
		lowered := make(map[string]string, len(req.Headers))
		for name, value := range req.Headers {
			lowered[strings.ToLower(name)] = value
		}
		names := make([]string, 0, len(v.signedHeaders))
		for _, name := range v.signedHeaders {
			if _, ok := lowered[name]; ok {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		lines := make([]string, 0, len(names))
		for _, name := range names {
			lines = append(lines, name+":"+lowered[name])
		}
		headerSection = strings.Join(lines, "\n")
	}

	digest := fmt.Sprintf("%x", sha256.Sum256(req.Body))
	canonical := strings.Join([]string{method, req.Path, query, headerSection, digest}, "\n")
	return canonical, digest, nil
}

func computeMAC(secret []byte, canonical string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

func (v *RequestSignatureVerifier) SetSkew(d time.Duration) error {
	if d <= 0 {
		return ErrInvalidConfig
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.skew = d
	return nil
}

func (v *RequestSignatureVerifier) SetNonceWindow(d time.Duration) error {
	if d <= 0 {
		return ErrInvalidConfig
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.nonceWindow = d
	return nil
}

func (v *RequestSignatureVerifier) SetMaxBody(n int) error {
	if n <= 0 {
		return ErrInvalidConfig
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.maxBody = n
	return nil
}

func (v *RequestSignatureVerifier) SetNonceCapacity(n int) error {
	if n <= 0 {
		return ErrInvalidConfig
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.nonceCapacity = n
	return nil
}

func (v *RequestSignatureVerifier) SetSignedHeaders(names []string) error {
	if len(names) == 0 {
		return ErrInvalidConfig
	}
	normalized := make([]string, 0, len(names))
	for _, name := range names {
		lower := strings.ToLower(strings.TrimSpace(name))
		if lower == "" {
			return ErrInvalidConfig
		}
		normalized = append(normalized, lower)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.signedHeaders = normalized
	return nil
}

func (v *RequestSignatureVerifier) ConsumeNonce(kid, nonce string, at time.Time) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if strings.TrimSpace(kid) == "" {
		return ErrInvalidKeyID
	}
	return v.consumeNonceLocked(kid, nonce, at)
}

func (v *RequestSignatureVerifier) consumeNonceLocked(kid, nonce string, at time.Time) error {
	if strings.TrimSpace(nonce) == "" {
		return ErrInvalidNonce
	}
	v.pruneNoncesLocked(at)
	id := nonceID(kid, nonce)
	if _, ok := v.nonces[id]; ok {
		v.nonceReplays++
		return ErrNonceReused
	}
	if len(v.nonces) >= v.nonceCapacity {
		return ErrNonceCacheFull
	}
	v.nonces[id] = at.Add(v.nonceWindow)
	return nil
}

func (v *RequestSignatureVerifier) pruneNoncesLocked(at time.Time) {
	for id, expiresAt := range v.nonces {
		if !expiresAt.After(at) {
			delete(v.nonces, id)
		}
	}
}

func nonceID(kid, nonce string) string {
	return kid + "\x00" + nonce
}

func (v *RequestSignatureVerifier) Stats() Stats {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.statsLocked()
}

func (v *RequestSignatureVerifier) statsLocked() Stats {
	stats := Stats{
		Keys:         len(v.keys),
		Signs:        v.signs,
		Verifies:     v.verifies,
		Rejected:     v.rejected,
		NonceReplays: v.nonceReplays,
	}
	for _, entry := range v.keys {
		if entry.retired {
			stats.Retired++
		}
	}
	return stats
}

type snapshotKey struct {
	ID        string    `json:"id"`
	Secret    []byte    `json:"secret"`
	NotBefore time.Time `json:"not_before"`
	NotAfter  time.Time `json:"not_after"`
	Retired   bool      `json:"retired"`
}

type snapshotNonce struct {
	KeyID     string    `json:"kid"`
	Nonce     string    `json:"nonce"`
	ExpiresAt time.Time `json:"expires_at"`
}

type snapshotPayload struct {
	Version       int             `json:"version"`
	Now           time.Time       `json:"now"`
	NowSet        bool            `json:"now_set"`
	Skew          int64           `json:"skew"`
	NonceWindow   int64           `json:"nonce_window"`
	MaxBody       int             `json:"max_body"`
	NonceCapacity int             `json:"nonce_capacity"`
	SignedHeaders []string        `json:"signed_headers"`
	Keys          []snapshotKey   `json:"keys"`
	Nonces        []snapshotNonce `json:"nonces"`
	Stats         Stats           `json:"stats"`
}

func (v *RequestSignatureVerifier) Snapshot() ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	payload := snapshotPayload{
		Version:       snapshotVersion,
		Now:           v.now,
		NowSet:        v.nowSet,
		Skew:          int64(v.skew),
		NonceWindow:   int64(v.nonceWindow),
		MaxBody:       v.maxBody,
		NonceCapacity: v.nonceCapacity,
		SignedHeaders: append([]string(nil), v.signedHeaders...),
		Stats:         v.statsLocked(),
	}
	kids := make([]string, 0, len(v.keys))
	for kid := range v.keys {
		kids = append(kids, kid)
	}
	sort.Strings(kids)
	for _, kid := range kids {
		entry := v.keys[kid]
		payload.Keys = append(payload.Keys, snapshotKey{
			ID:        kid,
			Secret:    append([]byte(nil), entry.secret...),
			NotBefore: entry.notBefore,
			NotAfter:  entry.notAfter,
			Retired:   entry.retired,
		})
	}
	nonceIDs := make([]string, 0, len(v.nonces))
	for id := range v.nonces {
		nonceIDs = append(nonceIDs, id)
	}
	sort.Strings(nonceIDs)
	for _, id := range nonceIDs {
		parts := strings.SplitN(id, "\x00", 2)
		payload.Nonces = append(payload.Nonces, snapshotNonce{
			KeyID:     parts[0],
			Nonce:     parts[1],
			ExpiresAt: v.nonces[id],
		})
	}
	return json.Marshal(payload)
}

func (v *RequestSignatureVerifier) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	keys := make(map[string]*keyEntry, len(payload.Keys))
	for _, k := range payload.Keys {
		if strings.TrimSpace(k.ID) == "" || len(k.Secret) < minSecretLength || !k.NotBefore.Before(k.NotAfter) {
			return ErrBadSnapshot
		}
		if _, ok := keys[k.ID]; ok {
			return ErrBadSnapshot
		}
		keys[k.ID] = &keyEntry{
			secret:    append([]byte(nil), k.Secret...),
			notBefore: k.NotBefore,
			notAfter:  k.NotAfter,
			retired:   k.Retired,
		}
	}
	nonces := make(map[string]time.Time, len(payload.Nonces))
	for _, n := range payload.Nonces {
		if strings.TrimSpace(n.KeyID) == "" || strings.TrimSpace(n.Nonce) == "" {
			return ErrBadSnapshot
		}
		id := nonceID(n.KeyID, n.Nonce)
		if _, ok := nonces[id]; ok {
			return ErrBadSnapshot
		}
		nonces[id] = n.ExpiresAt
	}
	if payload.Skew <= 0 || payload.NonceWindow <= 0 || payload.MaxBody <= 0 || payload.NonceCapacity <= 0 {
		return ErrBadSnapshot
	}
	signedHeaders := append([]string(nil), payload.SignedHeaders...)

	v.mu.Lock()
	defer v.mu.Unlock()
	v.keys = keys
	v.nonces = nonces
	v.now = payload.Now
	v.nowSet = payload.NowSet
	v.skew = time.Duration(payload.Skew)
	v.nonceWindow = time.Duration(payload.NonceWindow)
	v.maxBody = payload.MaxBody
	v.nonceCapacity = payload.NonceCapacity
	v.signedHeaders = signedHeaders
	v.signs = payload.Stats.Signs
	v.verifies = payload.Stats.Verifies
	v.rejected = payload.Stats.Rejected
	v.nonceReplays = payload.Stats.NonceReplays
	return nil
}
