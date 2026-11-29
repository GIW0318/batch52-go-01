package task

import (
	"errors"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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

// RequestSignatureVerifier canonicalises, signs and verifies requests.
type RequestSignatureVerifier struct {
	mu sync.Mutex
}

func NewRequestSignatureVerifier() *RequestSignatureVerifier {
	return &RequestSignatureVerifier{}
}

func (v *RequestSignatureVerifier) SetNow(now time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
}

func (v *RequestSignatureVerifier) AddKey(kid string, secret []byte, notBefore, notAfter time.Time) error {
	return errNotImplemented
}

func (v *RequestSignatureVerifier) RetireKey(kid string) error {
	return errNotImplemented
}

func (v *RequestSignatureVerifier) Sign(req Request) (string, error) {
	return "", errNotImplemented
}

func (v *RequestSignatureVerifier) Verify(req Request) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

func (v *RequestSignatureVerifier) Canonicalize(req Request) (string, string, error) {
	return "", "", errNotImplemented
}

func (v *RequestSignatureVerifier) SetSkew(d time.Duration) error {
	return errNotImplemented
}

func (v *RequestSignatureVerifier) SetNonceWindow(d time.Duration) error {
	return errNotImplemented
}

func (v *RequestSignatureVerifier) SetMaxBody(n int) error {
	return errNotImplemented
}

func (v *RequestSignatureVerifier) SetNonceCapacity(n int) error {
	return errNotImplemented
}

func (v *RequestSignatureVerifier) SetSignedHeaders(names []string) error {
	return errNotImplemented
}

func (v *RequestSignatureVerifier) ConsumeNonce(kid, nonce string, at time.Time) error {
	return errNotImplemented
}

func (v *RequestSignatureVerifier) Stats() Stats {
	return Stats{}
}

func (v *RequestSignatureVerifier) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (v *RequestSignatureVerifier) Restore(data []byte) error {
	return errNotImplemented
}
