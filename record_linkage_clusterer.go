package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
)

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

	snapshotMagic   = "record-linkage-clusterer"
	snapshotVersion = 1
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

type confirmedLink struct {
	A   ID
	B   ID
	Seq int
}

type pendingReview struct {
	A ID
	B ID
}

// RecordLinkageClusterer owns records, confirmed links and the review queue.
type RecordLinkageClusterer struct {
	mu           sync.Mutex
	blockingKeys []string
	records      map[ID]Record
	order        []ID
	buckets      map[string][]ID
	seq          int
	linkSeq      int
	links        []confirmedLink
	pending      []pendingReview
}

// NewRecordLinkageClusterer creates an empty clusterer.
func NewRecordLinkageClusterer() *RecordLinkageClusterer {
	return &RecordLinkageClusterer{
		records: make(map[ID]Record),
		buckets: make(map[string][]ID),
	}
}

// DefineBlocking declares the fields that form the blocking key.
func (c *RecordLinkageClusterer) DefineBlocking(keys []string) error {
	normalized := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" {
			return ErrNoBlockingKeys
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		normalized = append(normalized, key)
	}
	if len(normalized) == 0 {
		return ErrNoBlockingKeys
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureLocked()
	c.blockingKeys = normalized
	c.rebuildBucketsLocked()
	return nil
}

// AddRecord registers one record and links it to auto-matching candidates.
func (c *RecordLinkageClusterer) AddRecord(r Record) (ID, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureLocked()

	if len(c.blockingKeys) == 0 {
		return "", ErrNoBlockingKeys
	}
	if len(c.records) >= MaxRecords {
		return "", ErrRecordLimit
	}

	blockKey := c.blockingKeyFor(r)
	candidates := c.buckets[blockKey]
	if len(candidates) >= MaxCandidates {
		return "", ErrClusterSize
	}

	reviews := 0
	for _, candidate := range candidates {
		if scoreRecordPair(r, c.records[candidate]).Decision == DecisionReview {
			reviews++
		}
	}
	if len(c.pending)+reviews > MaxPendingReview {
		return "", ErrPendingLimit
	}

	backup := c.cloneLocked()
	id := recordIDFor(c.seq + 1)
	c.records[id] = cloneRecord(r)
	c.order = append(c.order, id)
	c.seq++
	c.buckets[blockKey] = append(c.buckets[blockKey], id)

	if err := c.autoLinkRecordLocked(id, candidates); err != nil {
		c.adoptLocked(backup)
		return "", err
	}
	return id, nil
}

// Candidates returns record ids sharing the blocking bucket with the probe.
func (c *RecordLinkageClusterer) Candidates(r Record) ([]ID, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureLocked()

	if len(c.blockingKeys) == 0 {
		return nil, ErrNoBlockingKeys
	}
	ids := c.buckets[c.blockingKeyFor(r)]
	if len(ids) > MaxCandidates {
		return nil, ErrClusterSize
	}
	out := append([]ID(nil), ids...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

// Score compares two records and returns the match decision.
func (c *RecordLinkageClusterer) Score(a, b ID) (Match, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureLocked()

	left, ok := c.records[a]
	if !ok {
		return Match{}, ErrUnknownRecord
	}
	right, ok := c.records[b]
	if !ok {
		return Match{}, ErrUnknownRecord
	}
	return scoreRecordPair(left, right), nil
}

// Link confirms one link between two records.
func (c *RecordLinkageClusterer) Link(a, b ID) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureLocked()

	if _, ok := c.records[a]; !ok {
		return ErrUnknownRecord
	}
	if _, ok := c.records[b]; !ok {
		return ErrUnknownRecord
	}
	if a == b || c.connectedLocked(a, b) {
		return ErrAlreadyLinked
	}
	if c.componentSizeLocked(a)+c.componentSizeLocked(b) > MaxClusterMembers {
		return ErrClusterSize
	}
	c.addLinkLocked(a, b)
	c.removePendingPairLocked(a, b)
	return nil
}

// Unlink removes one confirmed link between two records.
func (c *RecordLinkageClusterer) Unlink(a, b ID) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureLocked()

	if _, ok := c.records[a]; !ok {
		return ErrUnknownRecord
	}
	if _, ok := c.records[b]; !ok {
		return ErrUnknownRecord
	}
	for i, link := range c.links {
		if samePair(link.A, link.B, a, b) {
			c.links = append(c.links[:i], c.links[i+1:]...)
			return nil
		}
	}
	return ErrLinkNotFound
}

// Resolve returns the cluster of one record.
func (c *RecordLinkageClusterer) Resolve(id ID) (Cluster, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureLocked()

	if _, ok := c.records[id]; !ok {
		return Cluster{}, ErrUnknownRecord
	}
	members := c.componentLocked(id)
	return Cluster{
		ID:             members[0],
		Members:        members,
		Representative: c.representativeLocked(members),
	}, nil
}

// MergeClusters joins two confirmed clusters.
func (c *RecordLinkageClusterer) MergeClusters(a, b string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureLocked()

	left := ID(a)
	right := ID(b)
	leftMembers, ok := c.clusterMembersForMergeLocked(left)
	if !ok {
		return ErrUnknownCluster
	}
	rightMembers, ok := c.clusterMembersForMergeLocked(right)
	if !ok {
		return ErrUnknownCluster
	}
	if left == right {
		return ErrSameCluster
	}
	if c.connectedLocked(left, right) {
		return ErrSameCluster
	}
	if len(leftMembers)+len(rightMembers) > MaxClusterMembers {
		return ErrClusterSize
	}
	c.addLinkLocked(leftMembers[0], rightMembers[0])
	c.removePendingPairLocked(leftMembers[0], rightMembers[0])
	return nil
}

// Split revokes the most recent link inside one cluster.
func (c *RecordLinkageClusterer) Split(cluster string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureLocked()

	clusterID := ID(cluster)
	members, ok := c.clusterMembersLocked(clusterID)
	if !ok {
		return ErrUnknownCluster
	}

	memberSet := make(map[ID]struct{}, len(members))
	for _, member := range members {
		memberSet[member] = struct{}{}
	}

	lastIndex := -1
	lastSeq := 0
	for i, link := range c.links {
		if _, ok := memberSet[link.A]; !ok {
			continue
		}
		if _, ok := memberSet[link.B]; !ok {
			continue
		}
		if lastIndex < 0 || link.Seq > lastSeq {
			lastIndex = i
			lastSeq = link.Seq
		}
	}
	if lastIndex < 0 {
		return ErrNothingToSplit
	}
	c.links = append(c.links[:lastIndex], c.links[lastIndex+1:]...)
	return nil
}

// Explain returns the pairwise trace of two records.
func (c *RecordLinkageClusterer) Explain(a, b ID) (Trace, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureLocked()

	left, ok := c.records[a]
	if !ok {
		return Trace{}, ErrUnknownRecord
	}
	right, ok := c.records[b]
	if !ok {
		return Trace{}, ErrUnknownRecord
	}
	match := scoreRecordPair(left, right)
	trace := Trace{
		A:        a,
		B:        b,
		Score:    match.Score,
		Decision: match.Decision,
		Linked:   c.connectedLocked(a, b),
		Reasons:  append([]string(nil), match.Reasons...),
	}
	if len(c.blockingKeys) > 0 {
		trace.BlockA = c.displayBlockingKeyFor(left)
		trace.BlockB = c.displayBlockingKeyFor(right)
	}
	return trace, nil
}

type snapshotRecord struct {
	ID       ID                `json:"id"`
	Source   string            `json:"source"`
	Priority int               `json:"priority"`
	Fields   map[string]string `json:"fields"`
}

type snapshotLink struct {
	A   ID  `json:"a"`
	B   ID  `json:"b"`
	Seq int `json:"seq"`
}

type snapshotPending struct {
	A ID `json:"a"`
	B ID `json:"b"`
}

type snapshotPayload struct {
	Magic           string            `json:"magic"`
	Version         int               `json:"version"`
	BlockingKeys    []string          `json:"blocking_keys"`
	Records         []snapshotRecord  `json:"records"`
	NextRecord      int               `json:"next_record"`
	Links           []snapshotLink    `json:"links"`
	NextLink        int               `json:"next_link"`
	Pending         []snapshotPending `json:"pending"`
	Representatives map[string]ID     `json:"representatives"`
	Checksum        string            `json:"checksum"`
}

// Snapshot serialises records, links, the review queue and blocking keys.
func (c *RecordLinkageClusterer) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureLocked()

	payload := snapshotPayload{
		Magic:           snapshotMagic,
		Version:         snapshotVersion,
		BlockingKeys:    append([]string(nil), c.blockingKeys...),
		NextRecord:      c.seq,
		NextLink:        c.linkSeq,
		Representatives: make(map[string]ID),
	}
	for _, id := range c.order {
		record := c.records[id]
		payload.Records = append(payload.Records, snapshotRecord{
			ID:       id,
			Source:   record.Source,
			Priority: record.Priority,
			Fields:   cloneFields(record.Fields),
		})
	}
	for _, link := range c.links {
		payload.Links = append(payload.Links, snapshotLink{A: link.A, B: link.B, Seq: link.Seq})
	}
	for _, pending := range c.pending {
		payload.Pending = append(payload.Pending, snapshotPending{A: pending.A, B: pending.B})
	}

	dsu := c.unionFindLocked()
	seen := make(map[ID]struct{}, len(c.order))
	for _, id := range c.order {
		root := dsu.find(id)
		if _, ok := seen[root]; ok {
			continue
		}
		seen[root] = struct{}{}
		members := c.componentLocked(id)
		payload.Representatives[string(members[0])] = c.representativeLocked(members)
	}

	checksum, err := snapshotChecksum(payload)
	if err != nil {
		return nil, err
	}
	payload.Checksum = checksum
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces records, links and the review queue from a snapshot.
func (c *RecordLinkageClusterer) Restore(data []byte) error {
	payload, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	restored, err := clustererFromSnapshot(payload)
	if err != nil {
		return ErrBadSnapshot
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.adoptLocked(restored)
	return nil
}

func decodeSnapshot(data []byte) (snapshotPayload, error) {
	var payload snapshotPayload
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return snapshotPayload{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return snapshotPayload{}, ErrBadSnapshot
	}
	if payload.Magic != snapshotMagic || payload.Version != snapshotVersion {
		return snapshotPayload{}, ErrBadSnapshot
	}
	checksum, err := snapshotChecksum(payload)
	if err != nil || payload.Checksum == "" || payload.Checksum != checksum {
		return snapshotPayload{}, ErrBadSnapshot
	}
	return payload, nil
}

func snapshotChecksum(payload snapshotPayload) (string, error) {
	payload.Checksum = ""
	data, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func clustererFromSnapshot(payload snapshotPayload) (*RecordLinkageClusterer, error) {
	if payload.NextRecord < 0 || payload.NextRecord > MaxRecords || payload.NextLink < 0 {
		return nil, ErrBadSnapshot
	}
	if payload.NextRecord != len(payload.Records) {
		return nil, ErrBadSnapshot
	}
	if len(payload.Pending) > MaxPendingReview {
		return nil, ErrBadSnapshot
	}

	if err := validateSnapshotBlocking(payload.BlockingKeys); err != nil {
		return nil, err
	}
	if len(payload.BlockingKeys) == 0 && len(payload.Records) > 0 {
		return nil, ErrBadSnapshot
	}

	restored := NewRecordLinkageClusterer()
	restored.blockingKeys = append([]string(nil), payload.BlockingKeys...)
	for i, item := range payload.Records {
		wantID := recordIDFor(i + 1)
		if item.ID != wantID {
			return nil, ErrBadSnapshot
		}
		if _, ok := restored.records[item.ID]; ok {
			return nil, ErrBadSnapshot
		}
		restored.records[item.ID] = Record{
			Source:   item.Source,
			Priority: item.Priority,
			Fields:   cloneFields(item.Fields),
		}
		restored.order = append(restored.order, item.ID)
	}
	restored.seq = payload.NextRecord
	restored.rebuildBucketsLocked()
	for _, ids := range restored.buckets {
		if len(ids) > MaxCandidates {
			return nil, ErrBadSnapshot
		}
	}

	linkSeen := make(map[string]struct{}, len(payload.Links))
	lastLinkSeq := 0
	for _, item := range payload.Links {
		if item.Seq <= lastLinkSeq || item.Seq > payload.NextLink {
			return nil, ErrBadSnapshot
		}
		if item.A == item.B {
			return nil, ErrBadSnapshot
		}
		if _, ok := restored.records[item.A]; !ok {
			return nil, ErrBadSnapshot
		}
		if _, ok := restored.records[item.B]; !ok {
			return nil, ErrBadSnapshot
		}
		key := pairKey(item.A, item.B)
		if _, ok := linkSeen[key]; ok {
			return nil, ErrBadSnapshot
		}
		linkSeen[key] = struct{}{}
		lastLinkSeq = item.Seq
		restored.links = append(restored.links, confirmedLink{A: item.A, B: item.B, Seq: item.Seq})
	}
	if payload.NextLink < lastLinkSeq {
		return nil, ErrBadSnapshot
	}
	restored.linkSeq = payload.NextLink

	dsu := newRecordDSU(restored.order)
	for _, item := range payload.Links {
		if dsu.find(item.A) == dsu.find(item.B) {
			return nil, ErrBadSnapshot
		}
		dsu.union(item.A, item.B)
	}
	for _, id := range restored.order {
		if dsu.sizeRoot(dsu.find(id)) > MaxClusterMembers {
			return nil, ErrBadSnapshot
		}
	}

	pendingSeen := make(map[string]struct{}, len(payload.Pending))
	for _, item := range payload.Pending {
		if item.A == item.B {
			return nil, ErrBadSnapshot
		}
		if _, ok := restored.records[item.A]; !ok {
			return nil, ErrBadSnapshot
		}
		if _, ok := restored.records[item.B]; !ok {
			return nil, ErrBadSnapshot
		}
		key := pairKey(item.A, item.B)
		if _, ok := pendingSeen[key]; ok {
			return nil, ErrBadSnapshot
		}
		pendingSeen[key] = struct{}{}
		restored.pending = append(restored.pending, pendingReview{A: item.A, B: item.B})
	}

	expectedRepresentatives := make(map[string]ID)
	seenRoots := make(map[ID]struct{})
	for _, id := range restored.order {
		root := dsu.find(id)
		if _, ok := seenRoots[root]; ok {
			continue
		}
		seenRoots[root] = struct{}{}
		members := restored.componentLocked(id)
		expectedRepresentatives[string(members[0])] = restored.representativeLocked(members)
	}
	if len(payload.Representatives) != len(expectedRepresentatives) {
		return nil, ErrBadSnapshot
	}
	for cluster, representative := range expectedRepresentatives {
		if payload.Representatives[cluster] != representative {
			return nil, ErrBadSnapshot
		}
	}
	return restored, nil
}

func validateSnapshotBlocking(keys []string) error {
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" {
			return ErrBadSnapshot
		}
		if _, ok := seen[key]; ok {
			return ErrBadSnapshot
		}
		seen[key] = struct{}{}
	}
	return nil
}

func scoreRecordPair(a, b Record) Match {
	fieldSet := make(map[string]struct{})
	for _, fields := range []map[string]string{a.Fields, b.Fields} {
		for field, value := range fields {
			if normalizeFieldValue(value) != "" {
				fieldSet[field] = struct{}{}
			}
		}
	}

	fields := make([]string, 0, len(fieldSet))
	for field := range fieldSet {
		fields = append(fields, field)
	}
	sort.Strings(fields)

	points := 0.0
	reasons := make([]string, 0, len(fields))
	for _, field := range fields {
		left, leftOK := normalizedField(a.Fields, field)
		right, rightOK := normalizedField(b.Fields, field)
		switch {
		case !leftOK || !rightOK:
			points -= MissingPenalty
			reasons = append(reasons, field+":missing")
		case left == right:
			points++
			reasons = append(reasons, field+":match")
		default:
			reasons = append(reasons, field+":mismatch")
		}
	}

	score := 0.0
	if len(fields) > 0 {
		score = points / float64(len(fields))
	}
	if score < 0 {
		score = 0
	}
	if score > 1 {
		score = 1
	}

	decision := DecisionReject
	if score >= AutoMergeThreshold {
		decision = DecisionAuto
	} else if score >= ReviewThreshold {
		decision = DecisionReview
	}
	return Match{Score: score, Decision: decision, Reasons: reasons}
}

func normalizedField(fields map[string]string, name string) (string, bool) {
	value, ok := fields[name]
	if !ok {
		return "", false
	}
	value = normalizeFieldValue(value)
	if value == "" {
		return "", false
	}
	return value, true
}

func normalizeFieldValue(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func (c *RecordLinkageClusterer) blockingKeyFor(record Record) string {
	parts := make([]string, len(c.blockingKeys))
	for i, key := range c.blockingKeys {
		value, ok := normalizedField(record.Fields, key)
		if !ok {
			parts[i] = nullBlockToken
			continue
		}
		parts[i] = "v" + strconv.Itoa(len(value)) + ":" + value
	}
	return strings.Join(parts, "\x1f")
}

func (c *RecordLinkageClusterer) displayBlockingKeyFor(record Record) string {
	parts := make([]string, len(c.blockingKeys))
	for i, key := range c.blockingKeys {
		value, ok := normalizedField(record.Fields, key)
		if !ok {
			parts[i] = nullBlockToken
			continue
		}
		parts[i] = value
	}
	return strings.Join(parts, "|")
}

func (c *RecordLinkageClusterer) autoLinkRecordLocked(id ID, candidates []ID) error {
	for _, candidate := range candidates {
		match := scoreRecordPair(c.records[id], c.records[candidate])
		switch match.Decision {
		case DecisionAuto:
			if c.connectedLocked(id, candidate) {
				continue
			}
			if c.componentSizeLocked(id)+c.componentSizeLocked(candidate) > MaxClusterMembers {
				return ErrClusterSize
			}
			c.addLinkLocked(id, candidate)
		case DecisionReview:
			c.pending = append(c.pending, pendingReview{A: id, B: candidate})
		}
	}
	return nil
}

func (c *RecordLinkageClusterer) addLinkLocked(a, b ID) {
	c.linkSeq++
	c.links = append(c.links, confirmedLink{A: a, B: b, Seq: c.linkSeq})
}

func (c *RecordLinkageClusterer) removePendingPairLocked(a, b ID) {
	for i, pending := range c.pending {
		if samePair(pending.A, pending.B, a, b) {
			c.pending = append(c.pending[:i], c.pending[i+1:]...)
			return
		}
	}
}

func (c *RecordLinkageClusterer) connectedLocked(a, b ID) bool {
	dsu := c.unionFindLocked()
	return dsu.find(a) == dsu.find(b)
}

func (c *RecordLinkageClusterer) componentSizeLocked(id ID) int {
	dsu := c.unionFindLocked()
	return dsu.sizeRoot(dsu.find(id))
}

func (c *RecordLinkageClusterer) componentLocked(id ID) []ID {
	dsu := c.unionFindLocked()
	root := dsu.find(id)
	members := make([]ID, 0)
	for _, candidate := range c.order {
		if dsu.find(candidate) == root {
			members = append(members, candidate)
		}
	}
	sort.Slice(members, func(i, j int) bool { return members[i] < members[j] })
	return members
}

func (c *RecordLinkageClusterer) clusterMembersLocked(cluster ID) ([]ID, bool) {
	if _, ok := c.records[cluster]; !ok {
		return nil, false
	}
	members := c.componentLocked(cluster)
	if len(members) == 0 || members[0] != cluster {
		return nil, false
	}
	return members, true
}

func (c *RecordLinkageClusterer) clusterMembersForMergeLocked(id ID) ([]ID, bool) {
	if _, ok := c.records[id]; !ok {
		return nil, false
	}
	return c.componentLocked(id), true
}

func (c *RecordLinkageClusterer) representativeLocked(members []ID) ID {
	best := members[0]
	for _, candidate := range members[1:] {
		if betterRepresentative(c.records[candidate], candidate, c.records[best], best) {
			best = candidate
		}
	}
	return best
}

func betterRepresentative(a Record, aID ID, b Record, bID ID) bool {
	if a.Priority != b.Priority {
		return a.Priority > b.Priority
	}
	aComplete := fieldCompleteness(a)
	bComplete := fieldCompleteness(b)
	if aComplete != bComplete {
		return aComplete > bComplete
	}
	return aID < bID
}

func fieldCompleteness(record Record) int {
	complete := 0
	for _, value := range record.Fields {
		if normalizeFieldValue(value) != "" {
			complete++
		}
	}
	return complete
}

func (c *RecordLinkageClusterer) rebuildBucketsLocked() {
	c.buckets = make(map[string][]ID)
	if len(c.blockingKeys) == 0 {
		return
	}
	for _, id := range c.order {
		key := c.blockingKeyFor(c.records[id])
		c.buckets[key] = append(c.buckets[key], id)
	}
}

func (c *RecordLinkageClusterer) ensureLocked() {
	if c.records == nil {
		c.records = make(map[ID]Record)
	}
	if c.buckets == nil {
		c.buckets = make(map[string][]ID)
		c.rebuildBucketsLocked()
	}
}

func (c *RecordLinkageClusterer) cloneLocked() *RecordLinkageClusterer {
	clone := &RecordLinkageClusterer{
		blockingKeys: append([]string(nil), c.blockingKeys...),
		records:      make(map[ID]Record, len(c.records)),
		order:        append([]ID(nil), c.order...),
		buckets:      make(map[string][]ID, len(c.buckets)),
		seq:          c.seq,
		linkSeq:      c.linkSeq,
		links:        append([]confirmedLink(nil), c.links...),
		pending:      append([]pendingReview(nil), c.pending...),
	}
	for id, record := range c.records {
		clone.records[id] = cloneRecord(record)
	}
	for key, ids := range c.buckets {
		clone.buckets[key] = append([]ID(nil), ids...)
	}
	return clone
}

func (c *RecordLinkageClusterer) adoptLocked(other *RecordLinkageClusterer) {
	c.blockingKeys = append([]string(nil), other.blockingKeys...)
	c.records = other.records
	c.order = other.order
	c.buckets = other.buckets
	c.seq = other.seq
	c.linkSeq = other.linkSeq
	c.links = other.links
	c.pending = other.pending
}

func cloneRecord(record Record) Record {
	record.Fields = cloneFields(record.Fields)
	return record
}

func cloneFields(fields map[string]string) map[string]string {
	if fields == nil {
		return nil
	}
	clone := make(map[string]string, len(fields))
	for key, value := range fields {
		clone[key] = value
	}
	return clone
}

func recordIDFor(sequence int) ID {
	return ID(fmt.Sprintf("r%03d", sequence))
}

func samePair(a, b, x, y ID) bool {
	return (a == x && b == y) || (a == y && b == x)
}

func pairKey(a, b ID) string {
	if a > b {
		a, b = b, a
	}
	return string(a) + "\x00" + string(b)
}

type recordDSU struct {
	parent map[ID]ID
	size   map[ID]int
}

func (c *RecordLinkageClusterer) unionFindLocked() *recordDSU {
	dsu := newRecordDSU(c.order)
	for _, link := range c.links {
		dsu.union(link.A, link.B)
	}
	return dsu
}

func newRecordDSU(ids []ID) *recordDSU {
	dsu := &recordDSU{
		parent: make(map[ID]ID, len(ids)),
		size:   make(map[ID]int, len(ids)),
	}
	for _, id := range ids {
		dsu.parent[id] = id
		dsu.size[id] = 1
	}
	return dsu
}

func (d *recordDSU) find(id ID) ID {
	root, ok := d.parent[id]
	if !ok {
		return id
	}
	for root != d.parent[root] {
		root = d.parent[root]
	}
	for id != root {
		next := d.parent[id]
		d.parent[id] = root
		id = next
	}
	return root
}

func (d *recordDSU) union(a, b ID) bool {
	rootA := d.find(a)
	rootB := d.find(b)
	if rootA == rootB {
		return false
	}
	if d.size[rootA] < d.size[rootB] {
		rootA, rootB = rootB, rootA
	}
	d.parent[rootB] = rootA
	d.size[rootA] += d.size[rootB]
	return true
}

func (d *recordDSU) sizeRoot(root ID) int {
	return d.size[root]
}
