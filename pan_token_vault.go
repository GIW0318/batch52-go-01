package task

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

const snapshotVersion = 1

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

type tokenRecord struct {
	tenant string
	pan    string
	value  string
	bin    string
	last4  string
	epoch  int
	meta   Meta
}

type subjectGrant struct {
	subject   string
	purposes  map[string]time.Time
	grantedAt time.Time
	revoked   bool
}

type tenantState struct {
	epoch       int
	order       []*tokenRecord
	tokensByPAN map[string]*tokenRecord
	tokenIndex  map[string]*tokenRecord
	grants      map[string]*subjectGrant
	events      []Event
}

type PanTokenVault struct {
	mu      sync.Mutex
	cfg     VaultConfig
	now     time.Time
	secret  []byte
	tenants map[string]*tenantState
}

func NewPanTokenVault(cfg VaultConfig) *PanTokenVault {
	if cfg.BinDigits <= 0 {
		cfg.BinDigits = 6
	}
	return &PanTokenVault{
		cfg:     cfg,
		now:     time.Now().UTC(),
		secret:  newVaultSecret(),
		tenants: make(map[string]*tenantState),
	}
}

func (v *PanTokenVault) SetNow(now time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.now = now
}

func (v *PanTokenVault) Tokenize(tenant string, pan string, meta Meta) (Token, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if strings.TrimSpace(tenant) == "" {
		return Token{}, ErrInvalidTenant
	}
	if !validPAN(pan) {
		v.deniedLocked(tenant, "", "", "")
		return Token{}, ErrInvalidPAN
	}
	if strings.TrimSpace(meta.Holder) == "" {
		v.deniedLocked(tenant, "", "", "")
		return Token{}, ErrInvalidMeta
	}
	if v.cfg.BinDigits > len(pan)-4 {
		v.deniedLocked(tenant, "", "", "")
		return Token{}, ErrInvalidPAN
	}

	st := v.ensureTenantLocked(tenant)
	if existing := st.tokensByPAN[pan]; existing != nil {
		v.appendEventLocked(tenant, st, EventTokenize, existing.value, "", "")
		return existing.token(), nil
	}
	if len(st.tokensByPAN) >= v.cfg.MaxTokensPerTenant {
		v.deniedLocked(tenant, "", "", "")
		return Token{}, ErrTokenQuota
	}

	createdAt := meta.CreatedAt
	if createdAt.IsZero() {
		createdAt = v.now
	}
	rec := &tokenRecord{
		tenant: tenant,
		pan:    pan,
		value:  v.tokenValueLocked(tenant, pan),
		bin:    pan[:v.cfg.BinDigits],
		last4:  pan[len(pan)-4:],
		epoch:  st.epoch,
		meta: Meta{
			Holder:    meta.Holder,
			Labels:    cloneLabels(meta.Labels),
			CreatedAt: createdAt,
		},
	}
	st.order = append(st.order, rec)
	st.tokensByPAN[pan] = rec
	st.tokenIndex[rec.value] = rec
	v.appendEventLocked(tenant, st, EventTokenize, rec.value, "", "")
	return rec.token(), nil
}

func (v *PanTokenVault) Detokenize(tenant, token, purpose string) (Pan, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if strings.TrimSpace(tenant) == "" {
		return Pan{}, ErrInvalidTenant
	}
	if strings.TrimSpace(purpose) == "" {
		v.deniedLocked(tenant, token, "", "")
		return Pan{}, ErrInvalidPurpose
	}
	if _, err := v.parseToken(token); err != nil {
		v.deniedLocked(tenant, token, "", purpose)
		return Pan{}, err
	}

	st := v.tenants[tenant]
	if st == nil {
		v.deniedLocked(tenant, token, "", purpose)
		return Pan{}, ErrUnknownToken
	}
	rec := st.tokenIndex[token]
	if rec == nil {
		v.deniedLocked(tenant, token, "", purpose)
		return Pan{}, ErrUnknownToken
	}

	if err := v.authorizeLocked(st, purpose); err != nil {
		v.deniedLocked(tenant, token, "", purpose)
		return Pan{}, err
	}

	v.appendEventLocked(tenant, st, EventDetokenize, token, "", purpose)
	return Pan{
		Value:  rec.pan,
		Tenant: rec.tenant,
		Bin:    rec.bin,
		Last4:  rec.last4,
		Masked: maskPAN(rec.pan, rec.bin, rec.last4),
	}, nil
}

func (v *PanTokenVault) Lookup(tenant, token string) (Meta, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if strings.TrimSpace(tenant) == "" {
		return Meta{}, ErrInvalidTenant
	}
	if _, err := v.parseToken(token); err != nil {
		v.deniedLocked(tenant, token, "", "")
		return Meta{}, err
	}
	st := v.tenants[tenant]
	if st == nil {
		v.deniedLocked(tenant, token, "", "")
		return Meta{}, ErrUnknownToken
	}
	rec := st.tokenIndex[token]
	if rec == nil {
		v.deniedLocked(tenant, token, "", "")
		return Meta{}, ErrUnknownToken
	}
	return cloneMeta(rec.meta), nil
}

func (v *PanTokenVault) Grant(tenant, subject string, purposes []string, ttl time.Duration) (Grant, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if strings.TrimSpace(tenant) == "" {
		return Grant{}, ErrInvalidTenant
	}

	subject = strings.TrimSpace(subject)
	if subject == "" || len(purposes) == 0 || ttl <= 0 {
		v.deniedLocked(tenant, "", subject, "")
		return Grant{}, ErrInvalidGrant
	}

	seen := make(map[string]struct{}, len(purposes))
	normalized := make([]string, 0, len(purposes))
	for _, purpose := range purposes {
		purpose = strings.TrimSpace(purpose)
		if purpose == "" {
			v.deniedLocked(tenant, "", subject, "")
			return Grant{}, ErrInvalidGrant
		}
		if _, ok := seen[purpose]; ok {
			continue
		}
		seen[purpose] = struct{}{}
		normalized = append(normalized, purpose)
	}
	if len(normalized) == 0 {
		v.deniedLocked(tenant, "", subject, "")
		return Grant{}, ErrInvalidGrant
	}
	sort.Strings(normalized)

	st := v.ensureTenantLocked(tenant)
	existing := st.grants[subject]
	if existing == nil || existing.revoked {
		existing = &subjectGrant{
			subject:  subject,
			purposes: make(map[string]time.Time),
		}
		st.grants[subject] = existing
	}
	now := v.now
	expiresAt := now.Add(ttl)
	existing.grantedAt = now
	existing.revoked = false
	for _, purpose := range normalized {
		existing.purposes[purpose] = expiresAt
	}
	v.appendEventLocked(tenant, st, EventGrant, "", subject, strings.Join(normalized, ","))

	return Grant{
		Tenant:    tenant,
		Subject:   subject,
		Purposes:  append([]string(nil), normalized...),
		GrantedAt: now,
		ExpiresAt: expiresAt,
		Revoked:   false,
	}, nil
}

func (v *PanTokenVault) Revoke(tenant, subject string) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if strings.TrimSpace(tenant) == "" {
		return ErrInvalidTenant
	}

	subject = strings.TrimSpace(subject)
	st := v.tenants[tenant]
	if st == nil {
		v.deniedLocked(tenant, "", subject, "")
		return ErrGrantNotFound
	}
	grant := st.grants[subject]
	if grant == nil {
		v.deniedLocked(tenant, "", subject, "")
		return ErrGrantNotFound
	}
	grant.revoked = true
	v.appendEventLocked(tenant, st, EventRevoke, "", subject, "")
	return nil
}

func (v *PanTokenVault) Rotate(tenant string) (Epoch, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if strings.TrimSpace(tenant) == "" {
		return Epoch{}, ErrInvalidTenant
	}
	st := v.tenants[tenant]
	if st == nil || len(st.tokensByPAN) == 0 {
		return Epoch{}, ErrUnknownTenant
	}

	from := st.epoch
	to := from + 1
	rewritten := 0
	for _, rec := range st.order {
		if rec.epoch >= to {
			continue
		}
		if rewritten >= v.cfg.RewriteBatch {
			continue
		}
		rec.epoch = to
		rewritten++
	}

	pending := 0
	for _, rec := range st.order {
		if rec.epoch < to {
			pending++
		}
	}
	st.epoch = to
	v.appendEventLocked(tenant, st, EventRotate, "", "", "")

	return Epoch{
		Tenant:    tenant,
		From:      from,
		To:        to,
		Rewritten: rewritten,
		Pending:   pending,
	}, nil
}

func (v *PanTokenVault) Reformat(token string, keep string) (Token, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	switch keep {
	case KeepBin, KeepLast4, KeepBoth, KeepNone:
	default:
		return Token{}, ErrInvalidKeep
	}

	parsed, err := v.parseToken(token)
	if err != nil {
		return Token{}, err
	}

	bin := parsed.bin
	last4 := parsed.last4
	switch keep {
	case KeepBin:
		last4 = ""
	case KeepLast4:
		bin = ""
	case KeepNone:
		bin = ""
		last4 = ""
	}

	out := Token{
		Value:  fmt.Sprintf("%s:%s:%s:%s", TokenPrefix, bin, parsed.cipher, last4),
		Bin:    bin,
		Last4:  last4,
		Epoch:  parsed.epoch,
		Tenant: parsed.tenant,
	}
	if parsed.record != nil {
		out.Epoch = parsed.record.epoch
		out.CreatedAt = parsed.record.meta.CreatedAt
	}
	return out, nil
}

func (v *PanTokenVault) Audit(tenant string) ([]Event, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if strings.TrimSpace(tenant) == "" {
		return nil, ErrInvalidTenant
	}
	st := v.tenants[tenant]
	if st == nil {
		return []Event{}, nil
	}
	return append([]Event{}, st.events...), nil
}

func (v *PanTokenVault) TokenCount(tenant string) int {
	v.mu.Lock()
	defer v.mu.Unlock()

	st := v.tenants[tenant]
	if st == nil {
		return 0
	}
	return len(st.tokensByPAN)
}

func (v *PanTokenVault) Sweep(now time.Time) int {
	v.mu.Lock()
	defer v.mu.Unlock()

	removed := 0
	for _, st := range v.tenants {
		for subject, grant := range st.grants {
			if grant == nil {
				delete(st.grants, subject)
				removed++
				continue
			}
			allExpired := true
			for _, expiresAt := range grant.purposes {
				if expiresAt.After(now) {
					allExpired = false
					break
				}
			}
			if allExpired {
				delete(st.grants, subject)
				removed++
			}
		}
	}
	return removed
}

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Body     json.RawMessage `json:"body"`
}

type snapshotBody struct {
	Secret  string                    `json:"secret"`
	Tenants map[string]snapshotTenant `json:"tenants"`
}

type snapshotTenant struct {
	Epoch  int             `json:"epoch"`
	Tokens []snapshotToken `json:"tokens"`
	Grants []snapshotGrant `json:"grants"`
	Events []Event         `json:"events"`
}

type snapshotToken struct {
	PAN       string            `json:"pan"`
	Token     string            `json:"token"`
	Bin       string            `json:"bin"`
	Last4     string            `json:"last4"`
	Epoch     int               `json:"epoch"`
	Holder    string            `json:"holder"`
	Labels    map[string]string `json:"labels,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
}

type snapshotGrant struct {
	Subject   string               `json:"subject"`
	Purposes  map[string]time.Time `json:"purposes"`
	GrantedAt time.Time            `json:"granted_at"`
	Revoked   bool                 `json:"revoked"`
}

func (v *PanTokenVault) Snapshot() ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	body := snapshotBody{
		Secret:  base64.StdEncoding.EncodeToString(v.secret),
		Tenants: make(map[string]snapshotTenant, len(v.tenants)),
	}
	for tenant, st := range v.tenants {
		snap := snapshotTenant{
			Epoch:  st.epoch,
			Tokens: make([]snapshotToken, 0, len(st.order)),
			Events: append([]Event(nil), st.events...),
		}
		for _, rec := range st.order {
			snap.Tokens = append(snap.Tokens, snapshotToken{
				PAN:       rec.pan,
				Token:     rec.value,
				Bin:       rec.bin,
				Last4:     rec.last4,
				Epoch:     rec.epoch,
				Holder:    rec.meta.Holder,
				Labels:    cloneLabels(rec.meta.Labels),
				CreatedAt: rec.meta.CreatedAt,
			})
		}

		subjects := make([]string, 0, len(st.grants))
		for subject := range st.grants {
			subjects = append(subjects, subject)
		}
		sort.Strings(subjects)
		for _, subject := range subjects {
			grant := st.grants[subject]
			purposes := make(map[string]time.Time, len(grant.purposes))
			for purpose, expiresAt := range grant.purposes {
				purposes[purpose] = expiresAt
			}
			snap.Grants = append(snap.Grants, snapshotGrant{
				Subject:   grant.subject,
				Purposes:  purposes,
				GrantedAt: grant.grantedAt,
				Revoked:   grant.revoked,
			})
		}
		body.Tenants[tenant] = snap
	}

	rawBody, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(rawBody)
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Body:     rawBody,
	}
	return json.Marshal(envelope)
}

func (v *PanTokenVault) Restore(data []byte) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion || len(envelope.Body) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Body)
	if !hmac.Equal([]byte(envelope.Checksum), []byte(hex.EncodeToString(sum[:]))) {
		return ErrBadSnapshot
	}

	var body snapshotBody
	if err := json.Unmarshal(envelope.Body, &body); err != nil {
		return ErrBadSnapshot
	}
	secret, err := base64.StdEncoding.DecodeString(body.Secret)
	if err != nil || len(secret) != sha256.Size {
		return ErrBadSnapshot
	}

	restored := make(map[string]*tenantState, len(body.Tenants))
	for tenant, snap := range body.Tenants {
		if strings.TrimSpace(tenant) == "" || snap.Epoch < 1 {
			return ErrBadSnapshot
		}
		if len(snap.Tokens) > v.cfg.MaxTokensPerTenant {
			return ErrBadSnapshot
		}
		st := newTenantState(snap.Epoch)
		for _, tok := range snap.Tokens {
			if !validPAN(tok.PAN) || strings.TrimSpace(tok.Holder) == "" {
				return ErrBadSnapshot
			}
			if v.cfg.BinDigits <= 0 || v.cfg.BinDigits > len(tok.PAN)-4 {
				return ErrBadSnapshot
			}
			if tok.Bin != tok.PAN[:v.cfg.BinDigits] || tok.Last4 != tok.PAN[len(tok.PAN)-4:] {
				return ErrBadSnapshot
			}
			parsed, err := v.parseToken(tok.Token)
			if err != nil || parsed.bin != tok.Bin || parsed.last4 != tok.Last4 {
				return ErrBadSnapshot
			}
			if tok.Epoch < 1 || tok.Epoch > snap.Epoch {
				return ErrBadSnapshot
			}
			if st.tokensByPAN[tok.PAN] != nil || st.tokenIndex[tok.Token] != nil {
				return ErrBadSnapshot
			}
			rec := &tokenRecord{
				tenant: tenant,
				pan:    tok.PAN,
				value:  tok.Token,
				bin:    tok.Bin,
				last4:  tok.Last4,
				epoch:  tok.Epoch,
				meta: Meta{
					Holder:    tok.Holder,
					Labels:    cloneLabels(tok.Labels),
					CreatedAt: tok.CreatedAt,
				},
			}
			st.order = append(st.order, rec)
			st.tokensByPAN[rec.pan] = rec
			st.tokenIndex[rec.value] = rec
		}

		for _, grant := range snap.Grants {
			subject := strings.TrimSpace(grant.Subject)
			if subject == "" || len(grant.Purposes) == 0 {
				return ErrBadSnapshot
			}
			purposes := make(map[string]time.Time, len(grant.Purposes))
			for purpose, expiresAt := range grant.Purposes {
				purpose = strings.TrimSpace(purpose)
				if purpose == "" || expiresAt.IsZero() {
					return ErrBadSnapshot
				}
				purposes[purpose] = expiresAt
			}
			if st.grants[subject] != nil {
				return ErrBadSnapshot
			}
			st.grants[subject] = &subjectGrant{
				subject:   subject,
				purposes:  purposes,
				grantedAt: grant.GrantedAt,
				revoked:   grant.Revoked,
			}
		}

		for i, event := range snap.Events {
			if event.Seq != i+1 || event.Tenant != tenant || event.Kind == "" {
				return ErrBadSnapshot
			}
		}
		st.events = append([]Event(nil), snap.Events...)
		restored[tenant] = st
	}

	v.secret = append([]byte(nil), secret...)
	v.tenants = restored
	return nil
}

type parsedToken struct {
	bin    string
	cipher string
	last4  string
	epoch  int
	tenant string
	record *tokenRecord
}

func (v *PanTokenVault) parseToken(value string) (parsedToken, error) {
	parts := strings.Split(value, ":")
	if len(parts) != 4 || parts[0] != TokenPrefix {
		return parsedToken{}, ErrInvalidToken
	}
	bin, cipher, last4 := parts[1], parts[2], parts[3]
	if bin != "" {
		if !onlyDigits(bin) || len(bin) != v.cfg.BinDigits {
			return parsedToken{}, ErrInvalidToken
		}
	}
	if last4 != "" && (len(last4) != 4 || !onlyDigits(last4)) {
		return parsedToken{}, ErrInvalidToken
	}
	if len(cipher) < 16 || !validCipher(cipher) {
		return parsedToken{}, ErrInvalidToken
	}

	parsed := parsedToken{bin: bin, cipher: cipher, last4: last4}
	for tenant, st := range v.tenants {
		if rec := st.tokenIndex[value]; rec != nil {
			parsed.epoch = rec.epoch
			parsed.tenant = tenant
			parsed.record = rec
			break
		}
	}
	return parsed, nil
}

func (v *PanTokenVault) ensureTenantLocked(tenant string) *tenantState {
	st := v.tenants[tenant]
	if st == nil {
		st = newTenantState(1)
		v.tenants[tenant] = st
	}
	return st
}

func newTenantState(epoch int) *tenantState {
	if epoch < 1 {
		epoch = 1
	}
	return &tenantState{
		epoch:       epoch,
		tokensByPAN: make(map[string]*tokenRecord),
		tokenIndex:  make(map[string]*tokenRecord),
		grants:      make(map[string]*subjectGrant),
	}
}

func (v *PanTokenVault) appendEventLocked(tenant string, st *tenantState, kind, token, subject, purpose string) {
	st.events = append(st.events, Event{
		Seq:     len(st.events) + 1,
		Tenant:  tenant,
		Kind:    kind,
		Token:   token,
		Subject: subject,
		Purpose: purpose,
		At:      v.now,
	})
}

func (v *PanTokenVault) deniedLocked(tenant, token, subject, purpose string) {
	st := v.ensureTenantLocked(tenant)
	st.events = append(st.events, Event{
		Seq:     len(st.events) + 1,
		Tenant:  tenant,
		Kind:    EventDenied,
		Token:   token,
		Subject: subject,
		Purpose: purpose,
		At:      v.now,
	})
}

func (v *PanTokenVault) authorizeLocked(st *tenantState, purpose string) error {
	matched := false
	revoked := false
	for _, grant := range st.grants {
		expiresAt, ok := grant.purposes[purpose]
		if !ok {
			continue
		}
		matched = true
		if grant.revoked {
			revoked = true
			continue
		}
		if v.now.Before(expiresAt) {
			return nil
		}
	}
	if revoked {
		return ErrGrantRevoked
	}
	if matched {
		return ErrPurposeExpired
	}
	return ErrPurposeDenied
}

func (v *PanTokenVault) tokenValueLocked(tenant, pan string) string {
	return fmt.Sprintf("%s:%s:%s:%s", TokenPrefix, pan[:v.cfg.BinDigits], v.cipherFor(tenant, pan), pan[len(pan)-4:])
}

func (v *PanTokenVault) cipherFor(tenant, pan string) string {
	mac := hmac.New(sha256.New, v.secret)
	mac.Write([]byte("pan-token-v1"))
	mac.Write([]byte{0})
	mac.Write([]byte(tenant))
	mac.Write([]byte{0})
	mac.Write([]byte(pan))
	raw := hex.EncodeToString(mac.Sum(nil))
	var out strings.Builder
	out.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c >= '0' && c <= '9' {
			c = byte('g' + c - '0')
		}
		out.WriteByte(c)
	}
	return out.String()
}

func (r *tokenRecord) token() Token {
	return Token{
		Value:     r.value,
		Tenant:    r.tenant,
		Bin:       r.bin,
		Last4:     r.last4,
		Epoch:     r.epoch,
		CreatedAt: r.meta.CreatedAt,
	}
}

func newVaultSecret() []byte {
	secret := make([]byte, sha256.Size)
	if _, err := rand.Read(secret); err == nil {
		return secret
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("pan-token-vault-fallback:%d", time.Now().UnixNano())))
	return sum[:]
}

func cloneMeta(meta Meta) Meta {
	return Meta{
		Holder:    meta.Holder,
		Labels:    cloneLabels(meta.Labels),
		CreatedAt: meta.CreatedAt,
	}
}

func cloneLabels(labels map[string]string) map[string]string {
	if labels == nil {
		return nil
	}
	out := make(map[string]string, len(labels))
	for key, value := range labels {
		out[key] = value
	}
	return out
}

func validPAN(pan string) bool {
	if len(pan) < 12 || len(pan) > 19 || !onlyDigits(pan) {
		return false
	}
	sum := 0
	double := false
	for i := len(pan) - 1; i >= 0; i-- {
		digit := int(pan[i] - '0')
		if double {
			digit *= 2
			if digit > 9 {
				digit -= 9
			}
		}
		sum += digit
		double = !double
	}
	return sum%10 == 0
}

func onlyDigits(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

func validCipher(cipher string) bool {
	for i := 0; i < len(cipher); i++ {
		c := cipher[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

func maskPAN(pan, bin, last4 string) string {
	stars := len(pan) - len(bin) - len(last4)
	if stars < 0 {
		stars = 0
	}
	return bin + strings.Repeat("*", stars) + last4
}
