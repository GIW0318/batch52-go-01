package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

const (
	DecisionAuto   = "auto"
	DecisionReview = "review"
	DecisionReject = "reject"

	AutoMergeThreshold = 0.75
	ReviewThreshold    = 0.5
	MissingPenalty     = 0.25

	MaxRecords        = 512
	MaxClusterMembers = 64
	MaxCandidates     = 64
	MaxPendingReview  = 64

	nullBlockToken = "\x00"
)

var (
	ErrNoBlockingKeys = errors.New("no blocking keys defined")
	ErrRecordLimit    = errors.New("record limit exceeded")
	ErrUnknownRecord  = errors.New("unknown record")
	ErrUnknownCluster = errors.New("unknown cluster")
	ErrSameCluster    = errors.New("records already in the same cluster")
	ErrAlreadyLinked  = errors.New("records already linked")
	ErrLinkNotFound   = errors.New("link not found")
	ErrClusterSize    = errors.New("cluster member limit exceeded")
	ErrPendingLimit   = errors.New("review queue limit exceeded")
	ErrNothingToSplit = errors.New("cluster has no link to split")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// ID identifies one record or one cluster.
type ID string

// Record is one source record to be linked.
type Record struct {
	Source   string
	Priority int
	Fields   map[string]string
}

// Match is the pairwise scoring outcome.
type Match struct {
	Score    float64
	Decision string
	Reasons  []string
}

// Cluster is one resolved entity cluster.
type Cluster struct {
	ID             ID
	Members        []ID
	Representative ID
}

// Trace explains one pairwise comparison.
type Trace struct {
	A        ID
	B        ID
	Score    float64
	Decision string
	BlockA   string
	BlockB   string
	Linked   bool
	Reasons  []string
}

// RecordLinkageClusterer owns records, confirmed links and the review queue.
type RecordLinkageClusterer struct {
	mu           sync.Mutex
	blockingKeys []string
	records      map[ID]Record
	order        []ID
	seq          int
	linkSeq      int
	links        []ID
	pending      []ID
}

// NewRecordLinkageClusterer creates an empty clusterer.
func NewRecordLinkageClusterer() *RecordLinkageClusterer {
	return &RecordLinkageClusterer{records: make(map[ID]Record)}
}

// DefineBlocking declares the fields that form the blocking key.
func (c *RecordLinkageClusterer) DefineBlocking(keys []string) error {
	return errNotImplemented
}

// AddRecord registers one record and links it to auto-matching candidates.
func (c *RecordLinkageClusterer) AddRecord(r Record) (ID, error) {
	return "", errNotImplemented
}

// Candidates returns record ids sharing the blocking bucket with the probe.
func (c *RecordLinkageClusterer) Candidates(r Record) ([]ID, error) {
	return nil, errNotImplemented
}

// Score compares two records and returns the match decision.
func (c *RecordLinkageClusterer) Score(a, b ID) (Match, error) {
	return Match{}, errNotImplemented
}

// Link confirms one link between two records.
func (c *RecordLinkageClusterer) Link(a, b ID) error {
	return errNotImplemented
}

// Unlink removes one confirmed link between two records.
func (c *RecordLinkageClusterer) Unlink(a, b ID) error {
	return errNotImplemented
}

// Resolve returns the cluster of one record.
func (c *RecordLinkageClusterer) Resolve(id ID) (Cluster, error) {
	return Cluster{}, errNotImplemented
}

// MergeClusters joins two confirmed clusters.
func (c *RecordLinkageClusterer) MergeClusters(a, b string) error {
	return errNotImplemented
}

// Split revokes the most recent link inside one cluster.
func (c *RecordLinkageClusterer) Split(cluster string) error {
	return errNotImplemented
}

// Explain returns the pairwise trace of two records.
func (c *RecordLinkageClusterer) Explain(a, b ID) (Trace, error) {
	return Trace{}, errNotImplemented
}

// Snapshot serialises records, links, the review queue and blocking keys.
func (c *RecordLinkageClusterer) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces records, links and the review queue from a snapshot.
func (c *RecordLinkageClusterer) Restore(data []byte) error {
	return errNotImplemented
}
