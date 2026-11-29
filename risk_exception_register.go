package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidRisk         = errors.New("risk exception: risk id is required")
	ErrInvalidScope        = errors.New("risk exception: asset or tag scope is required")
	ErrMissingCompensation = errors.New("risk exception: at least one compensating measure is required")
	ErrInvalidExpiry       = errors.New("risk exception: expiry must be after the request time")
	ErrInvalidApprover     = errors.New("risk exception: approver is required")
	ErrDuplicateApprover   = errors.New("risk exception: approver has already signed")
	ErrExceptionNotFound   = errors.New("risk exception: record not found")
	ErrAlreadyApproved     = errors.New("risk exception: record is already approved")
	ErrRenewalLimit        = errors.New("risk exception: renewal limit reached")
	ErrRenewalAfterExpiry  = errors.New("risk exception: renewal must be requested before expiry")
	ErrRenewalNotExtending = errors.New("risk exception: renewal must move expiry forward")
	ErrAlreadyRevoked      = errors.New("risk exception: record is already revoked")
	ErrBadSnapshot         = errors.New("risk exception: malformed snapshot payload")
)

const (
	ExceptionPendingApproval = "pending_approval"
	ExceptionPendingSecond   = "pending_second_approval"
	ExceptionApproved        = "approved"
	ExceptionPendingReview   = "pending_review"
	ExceptionExpired         = "expired"
	ExceptionRevoked         = "revoked"
)

// RegisterConfig carries the renewal ceiling and the alert-only grace window.
type RegisterConfig struct {
	MaxRenewals int
	GracePeriod time.Duration
}

// ExceptionRequest is one team asking to accept a known risk for a scope.
type ExceptionRequest struct {
	RiskIDs      []string
	Assets       []string
	Tags         []string
	Compensating []string
	Owner        string
	RequestedAt  time.Time
	ExpiresAt    time.Time
}

// Exception is the live record plus the approval and renewal bookkeeping.
type Exception struct {
	ID            string
	RiskIDs       []string
	Assets        []string
	Tags          []string
	Compensating  []string
	Owner         string
	State         string
	Generation    int
	Renewals      int
	Approvals     []string
	RequestedAt   time.Time
	ApprovedAt    time.Time
	EffectiveFrom time.Time
	ExpiresAt     time.Time
	RevokedAt     time.Time
	RevokeReason  string
	MergedFrom    []string
}

// ExceptionRevision is one entry of the retained renewal chain.
type ExceptionRevision struct {
	Generation int
	ExpiresAt  time.Time
	Approvals  []string
	At         time.Time
	Reason     string
}

type RiskExceptionRegister struct {
	cfg RegisterConfig
	now time.Time
}

func NewRiskExceptionRegister(cfg RegisterConfig) *RiskExceptionRegister {
	return &RiskExceptionRegister{cfg: cfg}
}

func (r *RiskExceptionRegister) SetNow(now time.Time) {
}

func (r *RiskExceptionRegister) Submit(req ExceptionRequest) (Exception, error) {
	return Exception{}, errNotImplemented
}

func (r *RiskExceptionRegister) Approve(id, approver string, at time.Time) (Exception, error) {
	return Exception{}, errNotImplemented
}

func (r *RiskExceptionRegister) Match(assetID, riskID string) (Exception, bool) {
	return Exception{}, false
}

func (r *RiskExceptionRegister) Renew(id, approver string, at, newExpiry time.Time) (Exception, error) {
	return Exception{}, errNotImplemented
}

func (r *RiskExceptionRegister) Revoke(id, actor, reason string, at time.Time) error {
	return errNotImplemented
}

func (r *RiskExceptionRegister) ExpireAt(now time.Time) int {
	return 0
}

func (r *RiskExceptionRegister) Get(id string) (Exception, bool) {
	return Exception{}, false
}

func (r *RiskExceptionRegister) History(id string) []ExceptionRevision {
	return nil
}

func (r *RiskExceptionRegister) SetAssetTags(assetID string, tags []string) error {
	return errNotImplemented
}

func (r *RiskExceptionRegister) RevokeCompensating(id, measure string, at time.Time) error {
	return errNotImplemented
}

func (r *RiskExceptionRegister) PendingReview() []Exception {
	return nil
}

func (r *RiskExceptionRegister) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (r *RiskExceptionRegister) Restore(data []byte) error {
	return errNotImplemented
}
