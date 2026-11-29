package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidTenant  = errors.New("tenant must not be blank")
	ErrInvalidPAN     = errors.New("card number is not a valid pan")
	ErrInvalidMeta    = errors.New("card holder must not be blank")
	ErrInvalidPurpose = errors.New("purpose must not be blank")
	ErrInvalidGrant   = errors.New("grant request is invalid")
	ErrInvalidKeep    = errors.New("keep selection is not supported")
	ErrInvalidToken   = errors.New("token payload is malformed")
	ErrUnknownToken   = errors.New("token is not known in this tenant")
	ErrUnknownTenant  = errors.New("tenant has no vault entries")
	ErrPurposeDenied  = errors.New("purpose is not granted")
	ErrPurposeExpired = errors.New("purpose grant has expired")
	ErrGrantRevoked   = errors.New("subject grant has been revoked")
	ErrGrantNotFound  = errors.New("subject has no grant")
	ErrTokenQuota     = errors.New("tenant token quota exceeded")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// Token string layout: TokenPrefix + ":" + bin + ":" + cipher + ":" + last4.
const TokenPrefix = "ptk"

const (
	KeepBin   = "bin"
	KeepLast4 = "last4"
	KeepBoth  = "bin,last4"
	KeepNone  = "none"
)

const (
	EventTokenize   = "tokenize"
	EventDetokenize = "detokenize"
	EventGrant      = "grant"
	EventRevoke     = "revoke"
	EventRotate     = "rotate"
	EventDenied     = "denied"
)

// VaultConfig fixes the BIN width, the per tenant token ceiling and the
// maximum number of tokens rewritten by a single rotation call.
type VaultConfig struct {
	BinDigits          int
	MaxTokensPerTenant int
	RewriteBatch       int
}

// Meta carries the non sensitive attributes stored next to a token.
type Meta struct {
	Holder    string
	Labels    map[string]string
	CreatedAt time.Time
}

// Token is the reversible handle handed to callers.
type Token struct {
	Value     string
	Tenant    string
	Bin       string
	Last4     string
	Epoch     int
	CreatedAt time.Time
}

// Pan is the released card number together with its display form.
type Pan struct {
	Value  string
	Tenant string
	Bin    string
	Last4  string
	Masked string
}

// Grant records the purposes a subject may use until ExpiresAt.
type Grant struct {
	Tenant    string
	Subject   string
	Purposes  []string
	GrantedAt time.Time
	ExpiresAt time.Time
	Revoked   bool
}

// Epoch describes the outcome of one rotation call.
type Epoch struct {
	Tenant    string
	From      int
	To        int
	Rewritten int
	Pending   int
}

// Event is one audit entry kept in arrival order.
type Event struct {
	Seq     int
	Tenant  string
	Kind    string
	Token   string
	Subject string
	Purpose string
	At      time.Time
}

type PanTokenVault struct {
	cfg VaultConfig
}

func NewPanTokenVault(cfg VaultConfig) *PanTokenVault {
	return &PanTokenVault{cfg: cfg}
}

func (v *PanTokenVault) SetNow(now time.Time) {
}

func (v *PanTokenVault) Tokenize(tenant string, pan string, meta Meta) (Token, error) {
	return Token{}, errNotImplemented
}

func (v *PanTokenVault) Detokenize(tenant, token, purpose string) (Pan, error) {
	return Pan{}, errNotImplemented
}

func (v *PanTokenVault) Lookup(tenant, token string) (Meta, error) {
	return Meta{}, errNotImplemented
}

func (v *PanTokenVault) Grant(tenant, subject string, purposes []string, ttl time.Duration) (Grant, error) {
	return Grant{}, errNotImplemented
}

func (v *PanTokenVault) Revoke(tenant, subject string) error {
	return errNotImplemented
}

func (v *PanTokenVault) Rotate(tenant string) (Epoch, error) {
	return Epoch{}, errNotImplemented
}

func (v *PanTokenVault) Reformat(token, keep string) (Token, error) {
	return Token{}, errNotImplemented
}

func (v *PanTokenVault) Audit(tenant string) ([]Event, error) {
	return nil, errNotImplemented
}

func (v *PanTokenVault) TokenCount(tenant string) int {
	return 0
}

func (v *PanTokenVault) Sweep(now time.Time) int {
	return 0
}

func (v *PanTokenVault) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (v *PanTokenVault) Restore(data []byte) error {
	return errNotImplemented
}
