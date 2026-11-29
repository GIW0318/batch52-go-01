package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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
	buckets map[string]BucketConfig
	waivers []Waiver
	order   []string
}

// NewBucketExposureAuditor returns an empty auditor.
func NewBucketExposureAuditor() *BucketExposureAuditor {
	return &BucketExposureAuditor{
		buckets: make(map[string]BucketConfig),
	}
}

// LoadBucket registers or replaces one bucket configuration.
func (a *BucketExposureAuditor) LoadBucket(cfg BucketConfig) error {
	return errNotImplemented
}

// RemoveBucket drops one registered bucket.
func (a *BucketExposureAuditor) RemoveBucket(name string) error {
	return errNotImplemented
}

// Buckets returns the registered bucket names in ascending order.
func (a *BucketExposureAuditor) Buckets() []string {
	return nil
}

// Evaluate computes the access a principal really holds on one bucket.
func (a *BucketExposureAuditor) Evaluate(bucket string, p Principal, now int64) (Access, error) {
	return Access{}, errNotImplemented
}

// Explain lists the authorization origins behind one evaluation.
func (a *BucketExposureAuditor) Explain(bucket string, p Principal, now int64) ([]Source, error) {
	return nil, errNotImplemented
}

// Diff compares two exposure snapshots and reports opened and closed surface.
func (a *BucketExposureAuditor) Diff(before, after []byte) ([]Change, error) {
	return nil, errNotImplemented
}

// Waive records a time bound exception for one bucket and action set.
func (a *BucketExposureAuditor) Waive(w Waiver) error {
	return errNotImplemented
}

// Waivers returns the exceptions registered for one bucket.
func (a *BucketExposureAuditor) Waivers(bucket string) []Waiver {
	return nil
}

// EncryptionGaps lists buckets that require encryption but declare no algorithm.
func (a *BucketExposureAuditor) EncryptionGaps() ([]string, error) {
	return nil, errNotImplemented
}

// Snapshot serializes bucket configurations and exceptions.
func (a *BucketExposureAuditor) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the auditor state from a snapshot payload.
func (a *BucketExposureAuditor) Restore(data []byte) error {
	return errNotImplemented
}
