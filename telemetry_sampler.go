package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidCategory = errors.New("invalid event category")
	ErrInvalidRate     = errors.New("invalid sampling rate")
	ErrUnknownCategory = errors.New("unregistered event category")
	ErrSessionNotFound = errors.New("session not opened")
	ErrDeviceNotFound  = errors.New("device not opened")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// SamplerConfig bounds one sampler instance.
type SamplerConfig struct {
	MaxBufferPerSession int
	DedupWindow         time.Duration
	DeviceWindow        time.Duration
}

// Event is one telemetry event offered for a decision.
type Event struct {
	Key       string
	Category  string
	SessionID string
	DeviceID  string
	Critical  bool
	At        time.Time
}

// Decision is the outcome of one offer.
type Decision struct {
	Admitted     bool
	Deduped      bool
	QuotaBlocked bool
	OverQuota    bool
	Reason       string
}

// Stats aggregates sampler counters.
type Stats struct {
	Offered      int
	Admitted     int
	Deduped      int
	QuotaBlocked int
	Dropped      int
	OverQuota    int
}

// TelemetrySampler decides which events leave the client.
type TelemetrySampler struct {
	cfg SamplerConfig
}

func NewTelemetrySampler(cfg SamplerConfig) *TelemetrySampler {
	return &TelemetrySampler{cfg: cfg}
}

func (s *TelemetrySampler) Register(category string, rate float64) error {
	return errNotImplemented
}

func (s *TelemetrySampler) OpenSession(sessionID string, seed uint64, quota int) error {
	return errNotImplemented
}

func (s *TelemetrySampler) OpenDevice(deviceID string, quota int) error {
	return errNotImplemented
}

func (s *TelemetrySampler) Offer(ev Event) (Decision, error) {
	return Decision{}, errNotImplemented
}

func (s *TelemetrySampler) Decide(ev Event) (Decision, error) {
	return Decision{}, errNotImplemented
}

func (s *TelemetrySampler) Flush(sessionID string) []Event { return nil }

func (s *TelemetrySampler) Quota(sessionID string) int { return 0 }

func (s *TelemetrySampler) SessionReset(sessionID string) error { return errNotImplemented }

func (s *TelemetrySampler) Override(category string, rate float64) error {
	return errNotImplemented
}

func (s *TelemetrySampler) Stats() Stats { return Stats{} }

func (s *TelemetrySampler) Snapshot() ([]byte, error) { return nil, errNotImplemented }

func (s *TelemetrySampler) Restore(data []byte) error { return errNotImplemented }
