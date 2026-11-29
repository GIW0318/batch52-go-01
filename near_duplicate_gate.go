package task

import (
	"errors"
	"time"
)

var errNotImplemented = errors.New("not implemented")

var (
	ErrInvalidPageID    = errors.New("page id is required")
	ErrPageExists       = errors.New("page already indexed")
	ErrEmptyText        = errors.New("text has no usable tokens")
	ErrInvalidThreshold = errors.New("hamming threshold must be between 0 and 64")
	ErrInvalidSource    = errors.New("source requires a name and non-negative weight")
	ErrSourceLimit      = errors.New("source registry capacity reached")
	ErrSigMismatch      = errors.New("signatures have incompatible widths")
	ErrUnknownCluster   = errors.New("cluster not found")
	ErrUnknownPage      = errors.New("page not found")
	ErrMergeSelf        = errors.New("cannot merge a cluster with itself")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Sig is one fixed-width near-duplicate signature.
type Sig struct {
	V     uint64
	Width int
}

// Verdict is the decision returned for one ingested page.
type Verdict struct {
	PageID    string
	ClusterID string
	Duplicate bool
	Distance  int
	Admitted  bool
}

// Stats summarises the gate.
type Stats struct {
	Pages      int
	Clusters   int
	Duplicates int
	Admitted   int
	Evicted    int
	Merged     int
}

// Config bounds the gate. Zero values fall back to defaults.
type Config struct {
	Capacity   int
	Bands      int
	MaxMembers int
	Threshold  int
	MaxSources int
}

// NearDuplicateGate indexes signatures and keeps one representative per cluster.
type NearDuplicateGate struct {
	cfg Config
}

func NewNearDuplicateGate(cfg Config) *NearDuplicateGate {
	return &NearDuplicateGate{cfg: cfg}
}

func (g *NearDuplicateGate) SetNow(now time.Time) {
}

func (g *NearDuplicateGate) SetThreshold(bits int) error {
	return errNotImplemented
}

func (g *NearDuplicateGate) SetSource(source string, weight int) error {
	return errNotImplemented
}

func (g *NearDuplicateGate) Fingerprint(text string) (Sig, error) {
	return Sig{}, errNotImplemented
}

func (g *NearDuplicateGate) Compare(a, b Sig) (int, error) {
	return 0, errNotImplemented
}

func (g *NearDuplicateGate) Ingest(id string, text string) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

func (g *NearDuplicateGate) Admit(id string, sig Sig) (bool, error) {
	return false, errNotImplemented
}

func (g *NearDuplicateGate) Representative(clusterID string) (string, error) {
	return "", errNotImplemented
}

func (g *NearDuplicateGate) Merge(clusterA, clusterB string) error {
	return errNotImplemented
}

func (g *NearDuplicateGate) Evict(n int) int {
	return 0
}

func (g *NearDuplicateGate) Stats() Stats {
	return Stats{}
}

func (g *NearDuplicateGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (g *NearDuplicateGate) Restore(data []byte) error {
	return errNotImplemented
}
