package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

var (
	ErrInvalidQuestion    = errors.New("invalid question")
	ErrNoExchange         = errors.New("no exchange in progress")
	ErrQuestionMismatch   = errors.New("response question does not match the exchange")
	ErrOutOfBailiwick     = errors.New("record outside the trusted zone")
	ErrChainTooLong       = errors.New("cname chain limit exceeded")
	ErrTooManyRecords     = errors.New("record count limit exceeded")
	ErrInconsistentAnswer = errors.New("duplicate answer disagrees with the cached conclusion")
	ErrExchangeRejected   = errors.New("exchange already rejected")
	ErrInvalidLimits      = errors.New("invalid limits")
	ErrNotCommitted       = errors.New("no accepted records to commit")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// Response codes understood by the gate.
const (
	RcodeNoError  = "NOERROR"
	RcodeNXDomain = "NXDOMAIN"
)

// Decision reasons.
const (
	ReasonAccepted         = "accepted"
	ReasonDuplicate        = "duplicate_answer"
	ReasonNXDomain         = "nxdomain_cached"
	ReasonAuthorityDropped = "authority_out_of_bailiwick"
	ReasonReferral         = "referral_accepted"
)

const (
	defaultMaxCNAMEChain = 16
	defaultMaxRecords    = 64
	defaultMaxTTL        = 86400

	snapshotMagic   = "bailiwick-gate"
	snapshotVersion = 1
)

var exchangeSequence atomic.Uint64

// Question is the query the resolver is chasing.
type Question struct {
	Name  string
	QType string
}

// RR is one resource record of an upstream response.
type RR struct {
	Name string
	Type string
	TTL  int
	Data string
}

// Response is one upstream reply as received on the wire.
type Response struct {
	Question   Question
	Rcode      string
	Answer     []RR
	Authority  []RR
	Additional []RR
}

// Exchange is the resolver side state of one in-flight query.
type Exchange struct {
	ID    string
	Query Question
	Zone  string
	Depth int
}

// Decision reports what the gate did with one upstream response.
type Decision struct {
	Accepted bool
	Cached   bool
	Reason   string
	Records  []RR
	Dropped  int
}

// Limits caps the chain length, the record count and the record TTL.
type Limits struct {
	MaxCNAMEChain int
	MaxRecords    int
	MaxTTL        int
}

// Records is the set of accepted records of one exchange.
type Records struct {
	Answer     []RR
	Authority  []RR
	Additional []RR
}

// Trace explains the current exchange state.
type Trace struct {
	Steps    []string
	Zone     string
	Depth    int
	Reason   string
	Rejected bool
}

// Conclusion is the cached outcome of one question.
type Conclusion struct {
	Name    string
	QType   string
	Rcode   string
	Records []RR
}

type exchangeState struct {
	ID         string
	Query      Question
	Zone       string
	Depth      int
	Rcode      string
	Answer     []RR
	Authority  []RR
	Additional []RR
	Steps      []string
	Rejected   bool
	Reason     string
}

// BailiwickGate decides which upstream records may enter the cache.
type BailiwickGate struct {
	mu          sync.RWMutex
	limits      Limits
	conclusions map[string]Conclusion
	exchange    *exchangeState
}

// NewBailiwickGate returns a gate with default limits.
func NewBailiwickGate() *BailiwickGate {
	return &BailiwickGate{
		limits: Limits{
			MaxCNAMEChain: defaultMaxCNAMEChain,
			MaxRecords:    defaultMaxRecords,
			MaxTTL:        defaultMaxTTL,
		},
		conclusions: make(map[string]Conclusion),
	}
}

// Begin starts a new exchange for q and derives its trust zone.
func (g *BailiwickGate) Begin(q Question) (Exchange, error) {
	name := normalizeName(q.Name)
	qtype := normalizeQType(q.QType)
	labels := strings.Split(name, ".")
	if strings.TrimSpace(name) == "" || strings.TrimSpace(qtype) == "" || len(labels) < 3 {
		return Exchange{}, ErrInvalidQuestion
	}
	for _, label := range labels {
		if strings.TrimSpace(label) == "" {
			return Exchange{}, ErrInvalidQuestion
		}
	}

	zone := strings.Join(labels[len(labels)-2:], ".")
	ex := &exchangeState{
		ID:    fmt.Sprintf("exchange-%d", exchangeSequence.Add(1)),
		Query: Question{Name: name, QType: qtype},
		Zone:  zone,
		Rcode: RcodeNoError,
		Steps: []string{"begin " + name + " " + qtype},
	}

	g.mu.Lock()
	g.exchange = ex
	g.mu.Unlock()

	return Exchange{ID: ex.ID, Query: ex.Query, Zone: ex.Zone, Depth: ex.Depth}, nil
}

// Referral evaluates the authority and additional sections of a referral.
func (g *BailiwickGate) Referral(upstream string, msg Response) (Decision, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	ex, err := g.requireExchangeLocked()
	if err != nil {
		return Decision{}, err
	}
	if ex.Rejected {
		return Decision{}, ErrExchangeRejected
	}
	if err := validateResponseQuestion(ex, msg); err != nil {
		return Decision{}, err
	}
	if err := g.validateResponseLocked(msg); err != nil {
		return Decision{}, err
	}

	evaluation, err := g.evaluateLocked(ex, msg)
	if err != nil {
		return Decision{}, err
	}

	reason := ReasonReferral
	if len(evaluation.answer) == 0 && len(evaluation.authority) == 0 && len(evaluation.additional) == 0 {
		reason = ReasonAuthorityDropped
	}
	g.applyEvaluationLocked(ex, evaluation, reason, "referral "+upstream)

	return Decision{
		Accepted: len(evaluation.answer)+len(evaluation.authority)+len(evaluation.additional) > 0,
		Cached:   false,
		Reason:   reason,
		Records:  evaluation.allRecords(),
		Dropped:  evaluation.dropped,
	}, nil
}

// Answer evaluates the answer section of one upstream response.
func (g *BailiwickGate) Answer(msg Response) (Decision, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	ex, err := g.requireExchangeLocked()
	if err != nil {
		return Decision{}, err
	}
	if ex.Rejected {
		return Decision{}, ErrExchangeRejected
	}
	if err := validateResponseQuestion(ex, msg); err != nil {
		return Decision{}, err
	}
	if err := g.validateResponseLocked(msg); err != nil {
		return Decision{}, err
	}

	evaluation, err := g.evaluateLocked(ex, msg)
	if err != nil {
		return Decision{}, err
	}

	rcode := responseRcode(msg)
	if cached, ok := g.conclusions[cacheKey(ex.Query.Name, ex.Query.QType)]; ok {
		if !conclusionMatches(cached, rcode, evaluation.conclusionRecords()) {
			return Decision{}, ErrInconsistentAnswer
		}
		ex.Steps = append(ex.Steps, "answer duplicate "+ex.Query.Name+" "+ex.Query.QType)
		ex.Reason = ReasonDuplicate
		return Decision{
			Accepted: false,
			Cached:   true,
			Reason:   ReasonDuplicate,
			Records:  evaluation.allRecords(),
			Dropped:  evaluation.dropped,
		}, nil
	}

	reason := ReasonAccepted
	if rcode == RcodeNXDomain {
		reason = ReasonNXDomain
	}
	g.applyEvaluationLocked(ex, evaluation, reason, "answer "+ex.Query.Name+" "+ex.Query.QType)

	return Decision{
		Accepted: len(evaluation.answer)+len(evaluation.authority)+len(evaluation.additional) > 0,
		Cached:   false,
		Reason:   reason,
		Records:  evaluation.allRecords(),
		Dropped:  evaluation.dropped,
	}, nil
}

// Follow advances the exchange to a CNAME target after re-checking bailiwick.
func (g *BailiwickGate) Follow(target string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	ex, err := g.requireExchangeLocked()
	if err != nil {
		return err
	}
	if ex.Rejected {
		return ErrExchangeRejected
	}

	normalizedTarget := normalizeName(target)
	if !inBailiwick(normalizedTarget, ex.Zone) {
		// A chain is all-or-nothing. Drop every uncommitted hop once any
		// target leaves the trust zone.
		ex.Answer = nil
		ex.Authority = nil
		ex.Additional = nil
		ex.Depth = 0
		ex.Reason = ReasonAuthorityDropped
		ex.Steps = append(ex.Steps, "follow rejected out-of-bailiwick "+normalizedTarget)
		return ErrOutOfBailiwick
	}
	if ex.Depth >= g.limits.MaxCNAMEChain {
		ex.Steps = append(ex.Steps, "follow rejected chain-limit "+normalizedTarget)
		return ErrChainTooLong
	}

	ex.Depth++
	ex.Reason = ReasonAccepted
	ex.Steps = append(ex.Steps, "follow "+normalizedTarget)
	return nil
}

// Depth reports how many CNAME hops the current exchange has taken.
func (g *BailiwickGate) Depth() int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.exchange == nil {
		return 0
	}
	return g.exchange.Depth
}

// Reject marks the current exchange as untrusted.
func (g *BailiwickGate) Reject(reason string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	ex, err := g.requireExchangeLocked()
	if err != nil {
		return err
	}
	ex.Rejected = true
	ex.Reason = reason
	ex.Steps = append(ex.Steps, "reject "+reason)
	return nil
}

// Explain returns the current exchange trace.
func (g *BailiwickGate) Explain() (Trace, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	ex, err := g.requireExchangeLocked()
	if err != nil {
		return Trace{}, err
	}
	return Trace{
		Steps:    cloneStrings(ex.Steps),
		Zone:     ex.Zone,
		Depth:    ex.Depth,
		Reason:   ex.Reason,
		Rejected: ex.Rejected,
	}, nil
}

// Commit stores the accepted records as the conclusion of the exchange.
func (g *BailiwickGate) Commit() (Records, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	ex, err := g.requireExchangeLocked()
	if err != nil {
		return Records{}, err
	}
	if ex.Rejected {
		return Records{}, ErrExchangeRejected
	}
	if len(ex.Answer)+len(ex.Authority) == 0 {
		return Records{}, ErrNotCommitted
	}

	records := append(cloneRRs(ex.Answer), cloneRRs(ex.Authority)...)
	key := cacheKey(ex.Query.Name, ex.Query.QType)
	if cached, ok := g.conclusions[key]; ok && !conclusionMatches(cached, ex.Rcode, records) {
		return Records{}, ErrInconsistentAnswer
	}
	g.conclusions[key] = Conclusion{
		Name:    ex.Query.Name,
		QType:   ex.Query.QType,
		Rcode:   ex.Rcode,
		Records: cloneRRs(records),
	}
	ex.Steps = append(ex.Steps, "commit "+ex.Query.Name+" "+ex.Query.QType)
	ex.Reason = ReasonAccepted

	return Records{
		Answer:     cloneRRs(ex.Answer),
		Authority:  cloneRRs(ex.Authority),
		Additional: cloneRRs(ex.Additional),
	}, nil
}

// SetLimits replaces the chain, record and TTL limits.
func (g *BailiwickGate) SetLimits(l Limits) error {
	if l.MaxCNAMEChain <= 0 || l.MaxRecords <= 0 || l.MaxTTL <= 0 {
		return ErrInvalidLimits
	}
	g.mu.Lock()
	g.limits = l
	g.mu.Unlock()
	return nil
}

// Cached returns the stored conclusion of one question.
func (g *BailiwickGate) Cached(name string, qtype string) (Conclusion, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	c, ok := g.conclusions[cacheKey(normalizeName(name), normalizeQType(qtype))]
	if !ok {
		return Conclusion{}, false
	}
	c.Records = cloneRRs(c.Records)
	return c, true
}

// CachedCount reports how many conclusions are stored.
func (g *BailiwickGate) CachedCount() int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return len(g.conclusions)
}

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	State    json.RawMessage `json:"state"`
}

type snapshotState struct {
	Limits      Limits            `json:"limits"`
	Conclusions []Conclusion      `json:"conclusions"`
	Exchange    *snapshotExchange `json:"exchange,omitempty"`
}

type snapshotExchange struct {
	ID         string   `json:"id"`
	Query      Question `json:"query"`
	Zone       string   `json:"zone"`
	Depth      int      `json:"depth"`
	Rcode      string   `json:"rcode"`
	Answer     []RR     `json:"answer"`
	Authority  []RR     `json:"authority"`
	Additional []RR     `json:"additional"`
	Steps      []string `json:"steps"`
	Rejected   bool     `json:"rejected"`
	Reason     string   `json:"reason"`
}

// Snapshot serialises limits, conclusions and the current exchange.
func (g *BailiwickGate) Snapshot() ([]byte, error) {
	g.mu.RLock()
	state := snapshotState{
		Limits:   g.limits,
		Exchange: snapshotExchangeFromState(g.exchange),
	}
	keys := make([]string, 0, len(g.conclusions))
	for key := range g.conclusions {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		c := g.conclusions[key]
		c.Records = cloneRRs(c.Records)
		state.Conclusions = append(state.Conclusions, c)
	}
	g.mu.RUnlock()

	stateJSON, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(stateJSON)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		State:    stateJSON,
	}
	return json.Marshal(envelope)
}

// Restore reloads limits, conclusions and the current exchange.
func (g *BailiwickGate) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.State) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.State)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var state snapshotState
	if err := json.Unmarshal(envelope.State, &state); err != nil {
		return ErrBadSnapshot
	}
	if state.Limits.MaxCNAMEChain <= 0 || state.Limits.MaxRecords <= 0 || state.Limits.MaxTTL <= 0 {
		return ErrBadSnapshot
	}

	conclusions := make(map[string]Conclusion, len(state.Conclusions))
	for _, c := range state.Conclusions {
		name := normalizeName(c.Name)
		qtype := normalizeQType(c.QType)
		if name == "" || qtype == "" {
			return ErrBadSnapshot
		}
		c.Name = name
		c.QType = qtype
		c.Records = cloneRRs(c.Records)
		conclusions[cacheKey(name, qtype)] = c
	}

	exchange, err := snapshotExchangeToState(state.Exchange)
	if err != nil {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	g.limits = state.Limits
	g.conclusions = conclusions
	g.exchange = exchange
	g.mu.Unlock()
	return nil
}

type evaluation struct {
	answer     []RR
	authority  []RR
	additional []RR
	dropped    int
	rcode      string
}

func (e evaluation) allRecords() []RR {
	records := make([]RR, 0, len(e.answer)+len(e.authority)+len(e.additional))
	records = append(records, e.answer...)
	records = append(records, e.authority...)
	records = append(records, e.additional...)
	return cloneRRs(records)
}

func (e evaluation) conclusionRecords() []RR {
	records := make([]RR, 0, len(e.answer)+len(e.authority))
	records = append(records, e.answer...)
	records = append(records, e.authority...)
	return cloneRRs(records)
}

func (g *BailiwickGate) requireExchangeLocked() (*exchangeState, error) {
	if g.exchange == nil {
		return nil, ErrNoExchange
	}
	return g.exchange, nil
}

func (g *BailiwickGate) validateResponseLocked(msg Response) error {
	total := len(msg.Answer) + len(msg.Authority) + len(msg.Additional)
	if total > g.limits.MaxRecords {
		return ErrTooManyRecords
	}
	if hasConflictingRecords(msg) {
		return ErrInconsistentAnswer
	}
	return nil
}

func (g *BailiwickGate) evaluateLocked(ex *exchangeState, msg Response) (evaluation, error) {
	result := evaluation{rcode: responseRcode(msg)}

	for _, rr := range msg.Answer {
		if !inBailiwick(rr.Name, ex.Zone) {
			return evaluation{}, ErrOutOfBailiwick
		}
	}

	nxDomain := responseRcode(msg) == RcodeNXDomain
	for _, rr := range msg.Authority {
		if !inBailiwick(rr.Name, ex.Zone) {
			if nxDomain {
				return evaluation{}, ErrOutOfBailiwick
			}
			result.dropped++
			continue
		}
	}
	for _, rr := range msg.Additional {
		if !inBailiwick(rr.Name, ex.Zone) {
			result.dropped++
		}
	}

	result.answer = g.acceptRRs(msg.Answer)
	for _, rr := range msg.Authority {
		if inBailiwick(rr.Name, ex.Zone) {
			result.authority = append(result.authority, g.acceptRR(rr))
		}
	}
	for _, rr := range msg.Additional {
		if inBailiwick(rr.Name, ex.Zone) {
			result.additional = append(result.additional, g.acceptRR(rr))
		}
	}
	return result, nil
}

func (g *BailiwickGate) acceptRRs(records []RR) []RR {
	if len(records) == 0 {
		return nil
	}
	out := make([]RR, 0, len(records))
	for _, rr := range records {
		out = append(out, g.acceptRR(rr))
	}
	return out
}

func (g *BailiwickGate) acceptRR(rr RR) RR {
	if rr.TTL > g.limits.MaxTTL {
		rr.TTL = g.limits.MaxTTL
	}
	return rr
}

func (g *BailiwickGate) applyEvaluationLocked(ex *exchangeState, e evaluation, reason string, step string) {
	ex.Answer = append(ex.Answer, cloneRRs(e.answer)...)
	ex.Authority = append(ex.Authority, cloneRRs(e.authority)...)
	ex.Additional = append(ex.Additional, cloneRRs(e.additional)...)
	ex.Rcode = e.rcode
	ex.Reason = reason
	ex.Steps = append(ex.Steps, step)
}

func validateResponseQuestion(ex *exchangeState, msg Response) error {
	if normalizeName(msg.Question.Name) != ex.Query.Name || normalizeQType(msg.Question.QType) != ex.Query.QType {
		return ErrQuestionMismatch
	}
	return nil
}

func responseRcode(msg Response) string {
	rcode := strings.ToUpper(strings.TrimSpace(msg.Rcode))
	if rcode == "" {
		return RcodeNoError
	}
	return rcode
}

func normalizeName(name string) string {
	return strings.TrimSuffix(strings.ToLower(name), ".")
}

func normalizeQType(qtype string) string {
	return strings.ToUpper(qtype)
}

func inBailiwick(name string, zone string) bool {
	name = normalizeName(name)
	zone = normalizeName(zone)
	if name == "" || zone == "" {
		return false
	}
	if name == zone {
		return true
	}
	if !strings.HasSuffix(name, "."+zone) {
		return false
	}
	prefix := strings.TrimSuffix(name, "."+zone)
	if prefix == "" {
		return false
	}
	for _, label := range strings.Split(prefix, ".") {
		if label == "" {
			return false
		}
	}
	return true
}

func cacheKey(name string, qtype string) string {
	return normalizeName(name) + "\x00" + normalizeQType(qtype)
}

func hasConflictingRecords(msg Response) bool {
	seen := make(map[string]string)
	check := func(records []RR) bool {
		for _, rr := range records {
			if !isSingletonRecordType(rr.Type) {
				continue
			}
			key := recordIdentity(rr)
			value := comparableData(rr)
			if previous, ok := seen[key]; ok && previous != value {
				return true
			}
			seen[key] = value
		}
		return false
	}
	return check(msg.Answer) || check(msg.Authority) || check(msg.Additional)
}

func recordIdentity(rr RR) string {
	return normalizeName(rr.Name) + "\x00" + normalizeQType(rr.Type)
}

func isSingletonRecordType(rrType string) bool {
	switch normalizeQType(rrType) {
	case "CNAME", "DNAME", "SOA":
		return true
	default:
		return false
	}
}

func conclusionMatches(cached Conclusion, rcode string, records []RR) bool {
	if strings.ToUpper(cached.Rcode) != strings.ToUpper(rcode) {
		return false
	}
	if len(cached.Records) != len(records) {
		return false
	}
	want := make([]string, 0, len(cached.Records))
	for _, rr := range cached.Records {
		want = append(want, comparableRecord(rr))
	}
	got := make([]string, 0, len(records))
	for _, rr := range records {
		got = append(got, comparableRecord(rr))
	}
	sort.Strings(want)
	sort.Strings(got)
	for i := range want {
		if want[i] != got[i] {
			return false
		}
	}
	return true
}

func comparableRecord(rr RR) string {
	return normalizeName(rr.Name) + "\x00" + normalizeQType(rr.Type) + "\x00" + comparableData(rr)
}

func comparableData(rr RR) string {
	switch normalizeQType(rr.Type) {
	case "CNAME", "DNAME":
		return normalizeName(rr.Data)
	default:
		return rr.Data
	}
}

func cloneRRs(records []RR) []RR {
	if records == nil {
		return nil
	}
	out := make([]RR, len(records))
	copy(out, records)
	return out
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	out := make([]string, len(values))
	copy(out, values)
	return out
}

func snapshotExchangeFromState(ex *exchangeState) *snapshotExchange {
	if ex == nil {
		return nil
	}
	return &snapshotExchange{
		ID:         ex.ID,
		Query:      ex.Query,
		Zone:       ex.Zone,
		Depth:      ex.Depth,
		Rcode:      ex.Rcode,
		Answer:     cloneRRs(ex.Answer),
		Authority:  cloneRRs(ex.Authority),
		Additional: cloneRRs(ex.Additional),
		Steps:      cloneStrings(ex.Steps),
		Rejected:   ex.Rejected,
		Reason:     ex.Reason,
	}
}

func snapshotExchangeToState(snapshot *snapshotExchange) (*exchangeState, error) {
	if snapshot == nil {
		return nil, nil
	}
	if snapshot.ID == "" || normalizeName(snapshot.Query.Name) == "" || normalizeQType(snapshot.Query.QType) == "" || normalizeName(snapshot.Zone) == "" || snapshot.Depth < 0 {
		return nil, errors.New("invalid exchange snapshot")
	}
	return &exchangeState{
		ID:         snapshot.ID,
		Query:      Question{Name: normalizeName(snapshot.Query.Name), QType: normalizeQType(snapshot.Query.QType)},
		Zone:       normalizeName(snapshot.Zone),
		Depth:      snapshot.Depth,
		Rcode:      snapshot.Rcode,
		Answer:     cloneRRs(snapshot.Answer),
		Authority:  cloneRRs(snapshot.Authority),
		Additional: cloneRRs(snapshot.Additional),
		Steps:      cloneStrings(snapshot.Steps),
		Rejected:   snapshot.Rejected,
		Reason:     snapshot.Reason,
	}, nil
}
