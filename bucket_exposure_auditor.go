package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	ErrInvalidBucket    = errors.New("invalid bucket name")
	ErrUnknownBucket    = errors.New("bucket is not registered")
	ErrInvalidPolicy    = errors.New("invalid bucket policy")
	ErrInvalidPrincipal = errors.New("invalid principal")
	ErrInvalidWaiver    = errors.New("invalid waiver")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// PrincipalKind separates anonymous callers from authenticated cloud accounts.
type PrincipalKind int

const (
	// PrincipalAnonymous is an unauthenticated internet caller.
	PrincipalAnonymous PrincipalKind = iota
	// PrincipalAccount is an authenticated cloud account.
	PrincipalAccount
)

// Action names understood by ACLs and policy statements.
const (
	ActionGetObject = "s3:GetObject"
	ActionPutObject = "s3:PutObject"
	ActionAll       = "s3:*"
)

// Origin names reported by Explain and Diff.
const (
	OriginACL       = "acl"
	OriginPolicy    = "policy"
	OriginObjectACL = "object-acl"
)

// Grant is a read/write permission pair.
type Grant struct {
	Read  bool
	Write bool
}

// ACL is a bucket or object level access control entry.
type ACL struct {
	Public           Grant
	AnyAuthenticated Grant
}

// Condition restricts one statement to requests that match a key and one of its values.
type Condition struct {
	Key    string
	Values []string
}

// Statement is one statement of a bucket policy document.
type Statement struct {
	SID        string
	Effect     string
	Principal  string
	Actions    []string
	Prefix     string
	Conditions []Condition
}

// PolicyDocument is the ordered statement list of one bucket policy.
type PolicyDocument struct {
	Statements []Statement
}

// PublicAccessBlock is the bucket level public exposure configuration.
type PublicAccessBlock struct {
	BlockPublicACLs      bool
	BlockPublicPolicy    bool
	RestrictCrossAccount bool
}

// Encryption is the default encryption configuration of one bucket.
type Encryption struct {
	Algorithm string
	Required  bool
}

// BucketConfig is the registered state of one bucket.
type BucketConfig struct {
	Name       string
	ACL        ACL
	Policy     PolicyDocument
	Block      PublicAccessBlock
	Encryption Encryption
	ObjectACL  map[string]ACL
}

// Principal is the subject of one access evaluation.
type Principal struct {
	Kind            PrincipalKind
	AccountID       string
	SourceIP        string
	SecureTransport bool
	Boundary        string
	Prefix          string
	DelegatedBy     []string
}

// Access is the permission set evaluated for one principal.
type Access struct {
	Read       bool
	Write      bool
	Public     bool
	Matched    []string
	Suppressed []string
	Waived     []string
}

// Source is one authorization origin behind an access decision.
type Source struct {
	Origin     string
	Statement  string
	Detail     string
	Prefix     string
	Suppressed bool
}

// Change is one difference between two exposure snapshots.
type Change struct {
	Bucket    string
	Origin    string
	Statement string
	Detail    string
	Opened    bool
	Closed    bool
}

// Waiver is a time bound exception for one bucket, principal and action set.
type Waiver struct {
	Bucket    string
	Principal string
	Actions   []string
	ExpiresAt int64
	Reason    string
}

// BucketExposureAuditor evaluates the real public surface of registered buckets.
type BucketExposureAuditor struct {
	mu      sync.RWMutex
	buckets map[string]BucketConfig
	waivers []Waiver
}

// NewBucketExposureAuditor returns an empty auditor.
func NewBucketExposureAuditor() *BucketExposureAuditor {
	return &BucketExposureAuditor{buckets: make(map[string]BucketConfig)}
}

// LoadBucket registers or replaces one bucket configuration.
func (a *BucketExposureAuditor) LoadBucket(cfg BucketConfig) error {
	if strings.TrimSpace(cfg.Name) == "" {
		return ErrInvalidBucket
	}
	for _, st := range cfg.Policy.Statements {
		effect := strings.TrimSpace(st.Effect)
		if effect != "Allow" && effect != "Deny" {
			return ErrInvalidPolicy
		}
	}

	stored := cloneBucketConfig(cfg)
	a.mu.Lock()
	if a.buckets == nil {
		a.buckets = make(map[string]BucketConfig)
	}
	a.buckets[cfg.Name] = stored
	a.mu.Unlock()
	return nil
}

// RemoveBucket drops one registered bucket.
func (a *BucketExposureAuditor) RemoveBucket(name string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.buckets[name]; !ok {
		return ErrUnknownBucket
	}
	delete(a.buckets, name)
	kept := a.waivers[:0]
	for _, w := range a.waivers {
		if w.Bucket != name {
			kept = append(kept, w)
		}
	}
	a.waivers = kept
	return nil
}

// Buckets returns the registered bucket names in ascending order.
func (a *BucketExposureAuditor) Buckets() []string {
	a.mu.RLock()
	names := make([]string, 0, len(a.buckets))
	for name := range a.buckets {
		names = append(names, name)
	}
	a.mu.RUnlock()
	sort.Strings(names)
	return names
}

// Evaluate computes the access a principal really holds on one bucket.
func (a *BucketExposureAuditor) Evaluate(bucket string, p Principal, now int64) (Access, error) {
	access, _, err := a.evaluate(bucket, p, now)
	return access, err
}

// Explain lists the authorization origins behind one evaluation.
func (a *BucketExposureAuditor) Explain(bucket string, p Principal, now int64) ([]Source, error) {
	_, sources, err := a.evaluate(bucket, p, now)
	return sources, err
}

// Diff compares two exposure snapshots and reports opened and closed surface.
func (a *BucketExposureAuditor) Diff(before, after []byte) ([]Change, error) {
	beforeState, err := decodeSnapshot(before)
	if err != nil {
		return nil, err
	}
	afterState, err := decodeSnapshot(after)
	if err != nil {
		return nil, err
	}

	beforeItems := publicExposure(beforeState.buckets)
	afterItems := publicExposure(afterState.buckets)
	changes := make([]Change, 0)
	for _, item := range sortedExposure(afterItems) {
		if _, ok := beforeItems[item]; !ok {
			changes = append(changes, item.change(true, false))
		}
	}
	for _, item := range sortedExposure(beforeItems) {
		if _, ok := afterItems[item]; !ok {
			changes = append(changes, item.change(false, true))
		}
	}
	sort.Slice(changes, func(i, j int) bool {
		return changeLess(changes[i], changes[j])
	})
	return changes, nil
}

// Waive records a time bound exception for one bucket and action set.
func (a *BucketExposureAuditor) Waive(w Waiver) error {
	if strings.TrimSpace(w.Bucket) == "" || strings.TrimSpace(w.Principal) == "" || len(w.Actions) == 0 {
		return ErrInvalidWaiver
	}
	for _, action := range w.Actions {
		if !validAction(action) {
			return ErrInvalidWaiver
		}
	}

	stored := cloneWaiver(w)
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.buckets[w.Bucket]; !ok {
		return ErrUnknownBucket
	}
	a.waivers = append(a.waivers, stored)
	return nil
}

// Waivers returns the exceptions registered for one bucket.
func (a *BucketExposureAuditor) Waivers(bucket string) []Waiver {
	a.mu.RLock()
	out := make([]Waiver, 0)
	for _, w := range a.waivers {
		if w.Bucket == bucket {
			out = append(out, cloneWaiver(w))
		}
	}
	a.mu.RUnlock()
	return out
}

// EncryptionGaps lists buckets that require encryption but declare no algorithm.
func (a *BucketExposureAuditor) EncryptionGaps() ([]string, error) {
	a.mu.RLock()
	gaps := make([]string, 0)
	for name, cfg := range a.buckets {
		if cfg.Encryption.Required && strings.TrimSpace(cfg.Encryption.Algorithm) == "" {
			gaps = append(gaps, name)
		}
	}
	a.mu.RUnlock()
	sort.Strings(gaps)
	return gaps, nil
}

const snapshotVersion = 1

type auditorSnapshot struct {
	Version int            `json:"version"`
	Buckets []BucketConfig `json:"buckets"`
	Waivers []Waiver       `json:"waivers"`
}

type snapshotState struct {
	buckets map[string]BucketConfig
	waivers []Waiver
}

// Snapshot serializes bucket configurations and exceptions.
func (a *BucketExposureAuditor) Snapshot() ([]byte, error) {
	a.mu.RLock()
	state := auditorSnapshot{
		Version: snapshotVersion,
		Buckets: make([]BucketConfig, 0, len(a.buckets)),
		Waivers: make([]Waiver, 0, len(a.waivers)),
	}
	names := make([]string, 0, len(a.buckets))
	for name := range a.buckets {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		state.Buckets = append(state.Buckets, cloneBucketConfig(a.buckets[name]))
	}
	for _, w := range a.waivers {
		state.Waivers = append(state.Waivers, cloneWaiver(w))
	}
	a.mu.RUnlock()
	return json.Marshal(state)
}

// Restore replaces the auditor state from a snapshot payload.
func (a *BucketExposureAuditor) Restore(data []byte) error {
	state, err := decodeSnapshot(data)
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.buckets = state.buckets
	a.waivers = state.waivers
	a.mu.Unlock()
	return nil
}

func (a *BucketExposureAuditor) evaluate(bucket string, p Principal, now int64) (Access, []Source, error) {
	a.mu.RLock()
	cfg, ok := a.buckets[bucket]
	if !ok {
		a.mu.RUnlock()
		return emptyAccess(), []Source{}, ErrUnknownBucket
	}
	cfg = cloneBucketConfig(cfg)
	waivers := make([]Waiver, 0)
	for _, w := range a.waivers {
		if w.Bucket == bucket {
			waivers = append(waivers, cloneWaiver(w))
		}
	}
	a.mu.RUnlock()

	access, sources := evaluateConfig(cfg, p, now, waivers)
	return access, sources, nil
}

func evaluateConfig(cfg BucketConfig, p Principal, now int64, waivers []Waiver) (Access, []Source) {
	access := emptyAccess()
	aclSources := make([]Source, 0)
	policySources := make([]Source, 0)
	objectSources := make([]Source, 0)

	anonymous := p.Kind == PrincipalAnonymous
	finalAccount := finalAccountID(p)
	crossAccount := p.Kind == PrincipalAccount && len(p.DelegatedBy) > 0
	var allowRead, allowWrite, denyRead, denyWrite bool

	var bucketGrant Grant
	bucketStatement := ""
	switch p.Kind {
	case PrincipalAnonymous:
		bucketGrant = cfg.ACL.Public
		bucketStatement = "public"
	case PrincipalAccount:
		bucketGrant = cfg.ACL.AnyAuthenticated
		bucketStatement = "any-authenticated"
	}
	if bucketGrant.Read || bucketGrant.Write {
		blocked := anonymous && cfg.Block.BlockPublicACLs
		aclSources = append(aclSources, Source{
			Origin:     OriginACL,
			Statement:  bucketStatement,
			Detail:     grantDetail(bucketGrant),
			Suppressed: blocked,
		})
		if blocked {
			access.Suppressed = appendUnique(access.Suppressed, OriginACL)
		} else {
			allowRead = allowRead || bucketGrant.Read
			allowWrite = allowWrite || bucketGrant.Write
		}
	}

	for _, st := range cfg.Policy.Statements {
		if !statementPrincipalMatches(st.Principal, p, finalAccount) {
			continue
		}
		if !strings.HasPrefix(p.Prefix, st.Prefix) {
			continue
		}
		read, write := actionBits(st.Actions)
		if !read && !write {
			continue
		}
		conditionsOK, invalidCondition := conditionsMatch(st.Conditions, p)
		if invalidCondition != "" {
			policySources = append(policySources, Source{
				Origin:    OriginPolicy,
				Statement: st.SID,
				Detail:    invalidCondition,
				Prefix:    st.Prefix,
			})
			continue
		}
		if !conditionsOK {
			continue
		}

		if st.SID != "" {
			access.Matched = append(access.Matched, st.SID)
		}
		effect := strings.TrimSpace(st.Effect)
		suppressed := effect == "Allow" && ((cfg.Block.BlockPublicPolicy && wildcardPrincipal(st.Principal)) || (cfg.Block.RestrictCrossAccount && crossAccount))
		policySources = append(policySources, Source{
			Origin:     OriginPolicy,
			Statement:  st.SID,
			Detail:     effect + " " + actionDetail(read, write),
			Prefix:     st.Prefix,
			Suppressed: suppressed,
		})
		switch effect {
		case "Allow":
			if suppressed {
				access.Suppressed = appendUnique(access.Suppressed, OriginPolicy)
			} else {
				allowRead = allowRead || read
				allowWrite = allowWrite || write
			}
		case "Deny":
			denyRead = denyRead || read
			denyWrite = denyWrite || write
		}
	}

	objectPrefixes := make([]string, 0, len(cfg.ObjectACL))
	for prefix := range cfg.ObjectACL {
		objectPrefixes = append(objectPrefixes, prefix)
	}
	sort.Strings(objectPrefixes)
	for _, prefix := range objectPrefixes {
		if !strings.HasPrefix(p.Prefix, prefix) {
			continue
		}
		objectACL := cfg.ObjectACL[prefix]
		var grant Grant
		statement := ""
		switch p.Kind {
		case PrincipalAnonymous:
			grant = objectACL.Public
			statement = "public"
		case PrincipalAccount:
			grant = objectACL.AnyAuthenticated
			statement = "any-authenticated"
		}
		if !grant.Read && !grant.Write {
			continue
		}
		blocked := anonymous && cfg.Block.BlockPublicACLs
		objectSources = append(objectSources, Source{
			Origin:     OriginObjectACL,
			Statement:  statement,
			Detail:     grantDetail(grant),
			Prefix:     prefix,
			Suppressed: blocked,
		})
		if blocked {
			access.Suppressed = appendUnique(access.Suppressed, OriginObjectACL)
		} else {
			allowRead = allowRead || grant.Read
			allowWrite = allowWrite || grant.Write
		}
	}

	if denyRead {
		allowRead = false
	}
	if denyWrite {
		allowWrite = false
	}
	access.Read = allowRead
	access.Write = allowWrite
	access.Public = anonymous && (allowRead || allowWrite)

	for _, w := range waivers {
		if now >= w.ExpiresAt {
			continue
		}
		if !waiverPrincipalMatches(w.Principal, p, finalAccount) {
			continue
		}
		for _, action := range w.Actions {
			access.Waived = appendUnique(access.Waived, action)
		}
	}

	sources := make([]Source, 0, len(aclSources)+len(policySources)+len(objectSources))
	sources = append(sources, aclSources...)
	sources = append(sources, policySources...)
	sources = append(sources, objectSources...)
	return access, sources
}

func emptyAccess() Access {
	return Access{
		Matched:    make([]string, 0),
		Suppressed: make([]string, 0),
		Waived:     make([]string, 0),
	}
}

func finalAccountID(p Principal) string {
	for i := len(p.DelegatedBy) - 1; i >= 0; i-- {
		if account := strings.TrimSpace(p.DelegatedBy[i]); account != "" {
			return account
		}
	}
	return strings.TrimSpace(p.AccountID)
}

func statementPrincipalMatches(raw string, p Principal, finalAccount string) bool {
	for _, candidate := range strings.Split(strings.TrimSpace(raw), ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" {
			return true
		}
		if p.Kind != PrincipalAccount {
			continue
		}
		if candidate == finalAccount {
			return true
		}
		if finalAccount != "" && accountID(candidate) == finalAccount {
			return true
		}
	}
	return false
}

func accountID(principal string) string {
	principal = strings.TrimSpace(principal)
	if strings.HasPrefix(principal, "account:") {
		return strings.TrimSpace(strings.TrimPrefix(principal, "account:"))
	}
	if strings.HasPrefix(principal, "arn:") {
		parts := strings.Split(principal, ":")
		if len(parts) >= 6 {
			return strings.TrimSpace(parts[4])
		}
	}
	return ""
}

func wildcardPrincipal(principal string) bool {
	return strings.TrimSpace(principal) == "*"
}

func actionBits(actions []string) (bool, bool) {
	var read, write bool
	for _, action := range actions {
		switch strings.TrimSpace(action) {
		case ActionGetObject:
			read = true
		case ActionPutObject:
			write = true
		case ActionAll:
			read = true
			write = true
		}
	}
	return read, write
}

func validAction(action string) bool {
	switch strings.TrimSpace(action) {
	case ActionGetObject, ActionPutObject, ActionAll:
		return true
	default:
		return false
	}
}

func grantDetail(g Grant) string {
	return actionDetail(g.Read, g.Write)
}

func actionDetail(read, write bool) string {
	actions := make([]string, 0, 2)
	if read {
		actions = append(actions, ActionGetObject)
	}
	if write {
		actions = append(actions, ActionPutObject)
	}
	return strings.Join(actions, ",")
}

func conditionsMatch(conditions []Condition, p Principal) (bool, string) {
	matched := true
	for _, condition := range conditions {
		ok, invalid := matchCondition(condition, p)
		if invalid != "" {
			return false, invalid
		}
		if !ok {
			matched = false
		}
	}
	return matched, ""
}

func matchCondition(condition Condition, p Principal) (bool, string) {
	key := strings.TrimSpace(condition.Key)
	if len(condition.Values) == 0 {
		return false, "invalid condition " + key + ": no values"
	}
	for _, value := range condition.Values {
		if strings.Contains(value, "${") {
			return false, "undefined condition variable " + key
		}
	}

	switch key {
	case "aws:SourceIp":
		sourceIP := strings.TrimSpace(p.SourceIP)
		if sourceIP == "" {
			return false, "missing condition key " + key
		}
		ip := net.ParseIP(sourceIP)
		if ip == nil {
			return false, "missing condition key " + key
		}
		return sourceIPMatches(ip, condition.Values)
	case "aws:SecureTransport":
		for _, value := range condition.Values {
			want, err := strconv.ParseBool(strings.TrimSpace(value))
			if err != nil {
				return false, "invalid condition value for " + key
			}
			if want == p.SecureTransport {
				return true, ""
			}
		}
		return false, ""
	case "aws:SourceVpc":
		boundary := strings.TrimSpace(p.Boundary)
		if boundary == "" {
			return false, "missing condition key " + key
		}
		for _, value := range condition.Values {
			if strings.TrimSpace(value) == boundary {
				return true, ""
			}
		}
		return false, ""
	default:
		return false, "missing condition key " + key
	}
}

func sourceIPMatches(ip net.IP, values []string) (bool, string) {
	matched := false
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			return false, "invalid condition value for aws:SourceIp"
		}
		if strings.Contains(value, "/") {
			_, network, err := net.ParseCIDR(value)
			if err != nil {
				return false, "invalid condition value for aws:SourceIp"
			}
			if network.Contains(ip) {
				matched = true
			}
			continue
		}
		target := net.ParseIP(value)
		if target == nil {
			return false, "invalid condition value for aws:SourceIp"
		}
		if target.Equal(ip) {
			matched = true
		}
	}
	return matched, ""
}

func waiverPrincipalMatches(raw string, p Principal, finalAccount string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "*" {
		return true
	}
	switch p.Kind {
	case PrincipalAccount:
		return raw == finalAccount || (finalAccount != "" && accountID(raw) == finalAccount)
	case PrincipalAnonymous:
		switch strings.ToLower(raw) {
		case "anonymous", "public", "unauthenticated":
			return true
		}
	}
	return false
}

func appendUnique(items []string, value string) []string {
	for _, item := range items {
		if item == value {
			return items
		}
	}
	return append(items, value)
}

func cloneBucketConfig(cfg BucketConfig) BucketConfig {
	out := cfg
	out.Policy.Statements = make([]Statement, len(cfg.Policy.Statements))
	for i, st := range cfg.Policy.Statements {
		out.Policy.Statements[i] = st
		out.Policy.Statements[i].Actions = append([]string(nil), st.Actions...)
		out.Policy.Statements[i].Conditions = make([]Condition, len(st.Conditions))
		for j, condition := range st.Conditions {
			out.Policy.Statements[i].Conditions[j] = condition
			out.Policy.Statements[i].Conditions[j].Values = append([]string(nil), condition.Values...)
		}
	}
	if cfg.ObjectACL != nil {
		out.ObjectACL = make(map[string]ACL, len(cfg.ObjectACL))
		for prefix, acl := range cfg.ObjectACL {
			out.ObjectACL[prefix] = acl
		}
	} else {
		out.ObjectACL = nil
	}
	return out
}

func cloneWaiver(w Waiver) Waiver {
	out := w
	out.Actions = append([]string(nil), w.Actions...)
	return out
}

func decodeSnapshot(data []byte) (snapshotState, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return snapshotState{}, ErrBadSnapshot
	}
	var decoded auditorSnapshot
	if err := json.Unmarshal(data, &decoded); err != nil {
		return snapshotState{}, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if decoded.Version != snapshotVersion {
		return snapshotState{}, fmt.Errorf("%w: unsupported version %d", ErrBadSnapshot, decoded.Version)
	}

	buckets := make(map[string]BucketConfig, len(decoded.Buckets))
	for _, cfg := range decoded.Buckets {
		if strings.TrimSpace(cfg.Name) == "" {
			return snapshotState{}, fmt.Errorf("%w: empty bucket name", ErrBadSnapshot)
		}
		if _, exists := buckets[cfg.Name]; exists {
			return snapshotState{}, fmt.Errorf("%w: duplicate bucket %q", ErrBadSnapshot, cfg.Name)
		}
		for _, st := range cfg.Policy.Statements {
			effect := strings.TrimSpace(st.Effect)
			if effect != "Allow" && effect != "Deny" {
				return snapshotState{}, fmt.Errorf("%w: invalid effect in bucket %q", ErrBadSnapshot, cfg.Name)
			}
		}
		buckets[cfg.Name] = cloneBucketConfig(cfg)
	}

	waivers := make([]Waiver, 0, len(decoded.Waivers))
	for _, w := range decoded.Waivers {
		if strings.TrimSpace(w.Bucket) == "" || strings.TrimSpace(w.Principal) == "" || len(w.Actions) == 0 {
			return snapshotState{}, fmt.Errorf("%w: incomplete waiver", ErrBadSnapshot)
		}
		if _, ok := buckets[w.Bucket]; !ok {
			return snapshotState{}, fmt.Errorf("%w: waiver for unknown bucket %q", ErrBadSnapshot, w.Bucket)
		}
		for _, action := range w.Actions {
			if !validAction(action) {
				return snapshotState{}, fmt.Errorf("%w: invalid waiver action %q", ErrBadSnapshot, action)
			}
		}
		waivers = append(waivers, cloneWaiver(w))
	}
	return snapshotState{buckets: buckets, waivers: waivers}, nil
}

type exposureItem struct {
	bucket    string
	origin    string
	statement string
	detail    string
}

func publicExposure(buckets map[string]BucketConfig) map[exposureItem]struct{} {
	items := make(map[exposureItem]struct{})
	for bucket, cfg := range buckets {
		deniedRead, deniedWrite := publicDeniedActions(cfg)
		if !cfg.Block.BlockPublicACLs {
			addPublicGrant(items, bucket, OriginACL, "public", cfg.ACL.Public)
		}
		for prefix, acl := range cfg.ObjectACL {
			if !cfg.Block.BlockPublicACLs {
				addPublicGrant(items, bucket, OriginObjectACL, prefix, acl.Public)
			}
		}
		if !cfg.Block.BlockPublicPolicy {
			for _, st := range cfg.Policy.Statements {
				if strings.TrimSpace(st.Effect) != "Allow" || !wildcardPrincipal(st.Principal) {
					continue
				}
				if !conditionsStructurallyValid(st.Conditions) {
					continue
				}
				read, write := actionBits(st.Actions)
				addPublicActions(items, exposureItem{
					bucket:    bucket,
					origin:    OriginPolicy,
					statement: st.SID,
				}, read, write)
			}
		}
		if deniedRead {
			for item := range items {
				if item.bucket == bucket && item.detail == ActionGetObject {
					delete(items, item)
				}
			}
		}
		if deniedWrite {
			for item := range items {
				if item.bucket == bucket && item.detail == ActionPutObject {
					delete(items, item)
				}
			}
		}
	}
	return items
}

func publicDeniedActions(cfg BucketConfig) (bool, bool) {
	var read, write bool
	for _, st := range cfg.Policy.Statements {
		if strings.TrimSpace(st.Effect) != "Deny" || !wildcardPrincipal(st.Principal) || st.Prefix != "" || len(st.Conditions) != 0 {
			continue
		}
		statementRead, statementWrite := actionBits(st.Actions)
		read = read || statementRead
		write = write || statementWrite
	}
	return read, write
}

func addPublicGrant(items map[exposureItem]struct{}, bucket, origin, statement string, grant Grant) {
	addPublicActions(items, exposureItem{
		bucket:    bucket,
		origin:    origin,
		statement: statement,
	}, grant.Read, grant.Write)
}

func addPublicActions(items map[exposureItem]struct{}, base exposureItem, read, write bool) {
	if read {
		base.detail = ActionGetObject
		items[base] = struct{}{}
	}
	if write {
		base.detail = ActionPutObject
		items[base] = struct{}{}
	}
}

func conditionsStructurallyValid(conditions []Condition) bool {
	for _, condition := range conditions {
		if len(condition.Values) == 0 {
			return false
		}
		key := strings.TrimSpace(condition.Key)
		for _, value := range condition.Values {
			if strings.Contains(value, "${") {
				return false
			}
		}
		switch key {
		case "aws:SourceIp":
			for _, value := range condition.Values {
				value = strings.TrimSpace(value)
				if strings.Contains(value, "/") {
					if _, _, err := net.ParseCIDR(value); err != nil {
						return false
					}
				} else if net.ParseIP(value) == nil {
					return false
				}
			}
		case "aws:SecureTransport":
			for _, value := range condition.Values {
				if _, err := strconv.ParseBool(strings.TrimSpace(value)); err != nil {
					return false
				}
			}
		case "aws:SourceVpc":
			for _, value := range condition.Values {
				if strings.TrimSpace(value) == "" {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

func sortedExposure(items map[exposureItem]struct{}) []exposureItem {
	out := make([]exposureItem, 0, len(items))
	for item := range items {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		return exposureLess(out[i], out[j])
	})
	return out
}

func exposureLess(a, b exposureItem) bool {
	if a.bucket != b.bucket {
		return a.bucket < b.bucket
	}
	aRank, bRank := originRank(a.origin), originRank(b.origin)
	if aRank != bRank {
		return aRank < bRank
	}
	if a.statement != b.statement {
		return a.statement < b.statement
	}
	return a.detail < b.detail
}

func originRank(origin string) int {
	switch origin {
	case OriginACL:
		return 0
	case OriginPolicy:
		return 1
	case OriginObjectACL:
		return 2
	default:
		return 3
	}
}

func (item exposureItem) change(opened, closed bool) Change {
	return Change{
		Bucket:    item.bucket,
		Origin:    item.origin,
		Statement: item.statement,
		Detail:    item.detail,
		Opened:    opened,
		Closed:    closed,
	}
}

func changeLess(a, b Change) bool {
	if a.Bucket != b.Bucket {
		return a.Bucket < b.Bucket
	}
	aRank, bRank := originRank(a.Origin), originRank(b.Origin)
	if aRank != bRank {
		return aRank < bRank
	}
	if a.Statement != b.Statement {
		return a.Statement < b.Statement
	}
	return a.Detail < b.Detail
}
