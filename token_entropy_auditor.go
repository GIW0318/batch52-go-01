package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrEmptyToken       = errors.New("empty token sample")
	ErrInvalidFamily    = errors.New("invalid token family")
	ErrMalformedToken   = errors.New("malformed token")
	ErrInvalidThreshold = errors.New("invalid grade threshold")
	ErrFamilyMismatch   = errors.New("token families do not match")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Segment kinds reported by Segment and Detect.
const (
	KindPrefix    = "prefix"
	KindNumeric   = "numeric"
	KindRandom    = "random"
	KindFixed     = "fixed"
	KindCounter   = "counter"
	KindTimestamp = "timestamp"
)

// Evidence marks whether a token family holds enough samples to be graded.
const (
	EvidenceSufficient   = "sufficient"
	EvidenceInsufficient = "insufficient"
)

// Grade ranks the predictability of a token family.
type Grade int

const (
	GradeInsufficient Grade = iota
	GradeStrong
	GradeWeak
	GradeCritical
)

const (
	defaultMinSamples          = 4
	defaultMaxSamplesPerFamily = 4096
	weakThresholdBits          = 16.0
	criticalThresholdBits      = 28.0
	criticalEntropyBits        = 12.0
	snapshotMagic              = "token-entropy-auditor"
	snapshotVersion            = 1
)

// Sample is one opaque token observation.
type Sample struct {
	Family string
	Token  string
	Scope  string
	At     int64
}

// Part is one slice of a token produced by the segmenter.
type Part struct {
	Kind   string
	Text   string
	Start  int
	Length int
}

// Structure is the predictability structure detected for one sample.
type Structure struct {
	Family        string
	Prefix        string
	Parts         []Part
	Random        string
	Samples       int
	CounterHits   int
	TimestampHits int
	EntropyBits   float64
	Evidence      string
	Grade         Grade
}

// Delta compares the structures of two samples from the same family.
type Delta struct {
	Family       string
	SharedPrefix bool
	CounterStep  int
	LengthDelta  int
}

// FamilySummary is one row of the audit report.
type FamilySummary struct {
	Family  string
	Grade   Grade
	Samples int
}

// Summary is the whole report grouped by token family.
type Summary struct {
	Families []FamilySummary
	Total    int
}

// Trace is the step by step justification of one structure.
type Trace struct {
	Code  string
	Steps []string
}

// Config carries the evidence floor, the per family sample cap and the bar.
type Config struct {
	MinSamples          int
	MaxSamplesPerFamily int
	Threshold           Grade
}

type storedSample struct {
	Family string `json:"family"`
	Token  string `json:"token"`
	Scope  string `json:"scope"`
	At     int64  `json:"at"`
	Seq    uint64 `json:"seq"`
}

type snapshotDocument struct {
	Samples   []storedSample `json:"samples"`
	Threshold Grade          `json:"threshold"`
	Scopes    map[string]int `json:"scopes"`
	NextSeq   uint64         `json:"next_seq"`
}

type snapshotEnvelope struct {
	Magic   string          `json:"magic"`
	Version int             `json:"version"`
	Digest  string          `json:"digest"`
	Data    json.RawMessage `json:"data"`
}

type TokenEntropyAuditor struct {
	mu sync.RWMutex

	minSamples          int
	maxSamplesPerFamily int
	threshold           Grade

	families    map[string][]storedSample
	scopeCounts map[string]int
	nextSeq     uint64
}

func NewTokenEntropyAuditor(cfg Config) *TokenEntropyAuditor {
	if cfg.MinSamples <= 0 {
		cfg.MinSamples = defaultMinSamples
	}
	if cfg.MaxSamplesPerFamily <= 0 {
		cfg.MaxSamplesPerFamily = defaultMaxSamplesPerFamily
	}
	if cfg.Threshold != GradeWeak && cfg.Threshold != GradeCritical {
		cfg.Threshold = GradeWeak
	}

	return &TokenEntropyAuditor{
		minSamples:          cfg.MinSamples,
		maxSamplesPerFamily: cfg.MaxSamplesPerFamily,
		threshold:           cfg.Threshold,
		families:            make(map[string][]storedSample),
		scopeCounts:         make(map[string]int),
		nextSeq:             1,
	}
}

func (a *TokenEntropyAuditor) Feed(sample Sample) error {
	if _, err := a.Segment(sample); err != nil {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	record := storedSample{
		Family: sample.Family,
		Token:  sample.Token,
		Scope:  sample.Scope,
		At:     sample.At,
		Seq:    a.nextSeq,
	}
	a.nextSeq++

	a.scopeCounts[sample.Scope]++
	family := append(a.families[sample.Family], record)
	if len(family) > a.maxSamplesPerFamily {
		oldest := oldestSampleIndex(family)
		removed := family[oldest]
		family = append(family[:oldest], family[oldest+1:]...)
		a.removeScopeSample(removed.Scope)
	}
	a.families[sample.Family] = family
	if len(family) == 0 {
		delete(a.families, sample.Family)
	}
	return nil
}

func (a *TokenEntropyAuditor) Segment(sample Sample) ([]Part, error) {
	if err := validateSample(sample); err != nil {
		return nil, err
	}
	return splitToken(sample.Token)
}

func (a *TokenEntropyAuditor) Detect(sample Sample) (Structure, error) {
	parts, err := a.Segment(sample)
	if err != nil {
		return Structure{}, err
	}

	a.mu.RLock()
	family := append([]storedSample(nil), a.families[sample.Family]...)
	minSamples := a.minSamples
	threshold := a.threshold
	a.mu.RUnlock()

	return detectStructure(sample, parts, family, minSamples, threshold), nil
}

func (a *TokenEntropyAuditor) Score(structure Structure) (Grade, error) {
	a.mu.RLock()
	minSamples := a.minSamples
	threshold := a.threshold
	a.mu.RUnlock()

	bits := structureEntropy(structure)
	return gradeFor(bits, structure.Samples, structure.Evidence, minSamples, threshold), nil
}

func (a *TokenEntropyAuditor) Explain(structure Structure) (Trace, error) {
	a.mu.RLock()
	minSamples := a.minSamples
	threshold := a.threshold
	a.mu.RUnlock()

	bits := structureEntropy(structure)
	grade := gradeFor(bits, structure.Samples, structure.Evidence, minSamples, threshold)
	code := gradeName(grade)
	evidence := EvidenceSufficient
	if structure.Evidence == EvidenceInsufficient || structure.Samples < minSamples {
		evidence = EvidenceInsufficient
		code = EvidenceInsufficient
	}

	distinct := distinctByteCount(structure.Random)
	steps := []string{
		fmt.Sprintf("family=%s prefix=%s samples=%d minimum_samples=%d evidence=%s", structure.Family, structure.Prefix, structure.Samples, minSamples, evidence),
		fmt.Sprintf("random_bytes=%d distinct_symbols=%d entropy_lower_bound=%.4f", len(structure.Random), distinct, bits),
		fmt.Sprintf("counter_hits=%d timestamp_hits=%d threshold_bits=%.0f", structure.CounterHits, structure.TimestampHits, thresholdBits(threshold)),
		fmt.Sprintf("grade=%s", gradeName(grade)),
	}
	return Trace{Code: code, Steps: steps}, nil
}

func (a *TokenEntropyAuditor) Compare(left, right Sample) (Delta, error) {
	if err := validateSample(left); err != nil {
		return Delta{}, err
	}
	if err := validateSample(right); err != nil {
		return Delta{}, err
	}
	if left.Family != right.Family {
		return Delta{}, ErrFamilyMismatch
	}

	leftParts, err := splitToken(left.Token)
	if err != nil {
		return Delta{}, err
	}
	rightParts, err := splitToken(right.Token)
	if err != nil {
		return Delta{}, err
	}

	delta := Delta{
		Family:      left.Family,
		LengthDelta: len(right.Token) - len(left.Token),
	}
	delta.SharedPrefix = leftParts[0].Text == rightParts[0].Text

	limit := len(leftParts)
	if len(rightParts) < limit {
		limit = len(rightParts)
	}
	for i := 0; i < limit; i++ {
		if leftParts[i].Kind != KindNumeric || rightParts[i].Kind != KindNumeric {
			continue
		}
		leftValue, leftOK := parseSignedNumber(leftParts[i].Text)
		rightValue, rightOK := parseSignedNumber(rightParts[i].Text)
		if !leftOK || !rightOK {
			continue
		}
		delta.CounterStep = int(rightValue - leftValue)
		break
	}

	return delta, nil
}

func (a *TokenEntropyAuditor) SetThreshold(grade Grade) error {
	if grade != GradeWeak && grade != GradeCritical {
		return ErrInvalidThreshold
	}

	a.mu.Lock()
	a.threshold = grade
	a.mu.Unlock()
	return nil
}

func (a *TokenEntropyAuditor) Report() (Summary, error) {
	a.mu.RLock()
	minSamples := a.minSamples
	threshold := a.threshold
	families := make(map[string][]storedSample, len(a.families))
	for family, samples := range a.families {
		families[family] = append([]storedSample(nil), samples...)
	}
	a.mu.RUnlock()

	names := make([]string, 0, len(families))
	for family := range families {
		names = append(names, family)
	}
	sort.Strings(names)

	summary := Summary{Families: make([]FamilySummary, 0, len(names))}
	for _, family := range names {
		samples := families[family]
		summary.Total += len(samples)
		grade := GradeInsufficient
		if len(samples) >= minSamples {
			lowestBits := math.Inf(1)
			for _, sample := range samples {
				parts, err := splitToken(sample.Token)
				if err != nil {
					continue
				}
				random := randomText(parts)
				bits := entropyLowerBound(random)
				if bits < lowestBits {
					lowestBits = bits
				}
			}
			if math.IsInf(lowestBits, 1) {
				lowestBits = 0
			}
			grade = gradeForBits(lowestBits, threshold)
		}
		summary.Families = append(summary.Families, FamilySummary{
			Family:  family,
			Grade:   grade,
			Samples: len(samples),
		})
	}
	return summary, nil
}

func (a *TokenEntropyAuditor) Reset(scope string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	for family, samples := range a.families {
		kept := samples[:0]
		for _, sample := range samples {
			if sample.Scope != scope {
				kept = append(kept, sample)
			}
		}
		if len(kept) == 0 {
			delete(a.families, family)
			continue
		}
		a.families[family] = kept
	}
	delete(a.scopeCounts, scope)
	return nil
}

func (a *TokenEntropyAuditor) Snapshot() ([]byte, error) {
	a.mu.RLock()
	document := snapshotDocument{
		Threshold: a.threshold,
		Scopes:    make(map[string]int, len(a.scopeCounts)),
		NextSeq:   a.nextSeq,
	}
	for scope, count := range a.scopeCounts {
		document.Scopes[scope] = count
	}
	for _, samples := range a.families {
		document.Samples = append(document.Samples, samples...)
	}
	a.mu.RUnlock()

	sort.Slice(document.Samples, func(i, j int) bool {
		return document.Samples[i].Seq < document.Samples[j].Seq
	})

	payload, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Magic:   snapshotMagic,
		Version: snapshotVersion,
		Digest:  hex.EncodeToString(digest[:]),
		Data:    json.RawMessage(payload),
	}
	return json.Marshal(envelope)
}

func (a *TokenEntropyAuditor) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.Data) == 0 {
		return ErrBadSnapshot
	}
	digest := sha256.Sum256(envelope.Data)
	if envelope.Digest != hex.EncodeToString(digest[:]) {
		return ErrBadSnapshot
	}

	var document snapshotDocument
	if err := json.Unmarshal(envelope.Data, &document); err != nil {
		return ErrBadSnapshot
	}
	if document.Threshold != GradeWeak && document.Threshold != GradeCritical {
		return ErrBadSnapshot
	}

	families := make(map[string][]storedSample)
	scopeCounts := make(map[string]int)
	seenSeq := make(map[uint64]struct{}, len(document.Samples))
	var maxSeq uint64
	for _, sample := range document.Samples {
		if sample.Seq == 0 {
			return ErrBadSnapshot
		}
		if _, exists := seenSeq[sample.Seq]; exists {
			return ErrBadSnapshot
		}
		seenSeq[sample.Seq] = struct{}{}
		if sample.Seq > maxSeq {
			maxSeq = sample.Seq
		}
		if err := validateSample(Sample{Family: sample.Family, Token: sample.Token}); err != nil {
			return ErrBadSnapshot
		}
		if _, err := splitToken(sample.Token); err != nil {
			return ErrBadSnapshot
		}
		families[sample.Family] = append(families[sample.Family], sample)
		scopeCounts[sample.Scope]++
	}
	if document.NextSeq <= maxSeq {
		return ErrBadSnapshot
	}
	if !sameCounts(document.Scopes, scopeCounts) {
		return ErrBadSnapshot
	}

	a.mu.Lock()
	a.families = families
	a.scopeCounts = scopeCounts
	a.threshold = document.Threshold
	a.nextSeq = document.NextSeq
	a.mu.Unlock()
	return nil
}

func validateSample(sample Sample) error {
	if strings.TrimSpace(sample.Token) == "" {
		return ErrEmptyToken
	}
	if strings.TrimSpace(sample.Family) == "" {
		return ErrInvalidFamily
	}
	return nil
}

func splitToken(token string) ([]Part, error) {
	segments := strings.Split(token, "_")
	if len(segments) < 2 {
		return nil, ErrMalformedToken
	}

	parts := make([]Part, 0, len(segments))
	offset := 0
	for i, segment := range segments {
		if segment == "" {
			return nil, ErrMalformedToken
		}
		kind := KindRandom
		switch {
		case i == 0:
			kind = KindPrefix
		case isDecimal(segment):
			kind = KindNumeric
		}
		parts = append(parts, Part{
			Kind:   kind,
			Text:   segment,
			Start:  offset,
			Length: len(segment),
		})
		offset += len(segment)
		if i < len(segments)-1 {
			offset++
		}
	}
	return parts, nil
}

func isDecimal(text string) bool {
	if text == "" {
		return false
	}
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			return false
		}
	}
	return true
}

func oldestSampleIndex(samples []storedSample) int {
	oldest := 0
	for i := 1; i < len(samples); i++ {
		if samples[i].At < samples[oldest].At ||
			(samples[i].At == samples[oldest].At && samples[i].Seq < samples[oldest].Seq) {
			oldest = i
		}
	}
	return oldest
}

func (a *TokenEntropyAuditor) removeScopeSample(scope string) {
	count := a.scopeCounts[scope]
	if count <= 1 {
		delete(a.scopeCounts, scope)
		return
	}
	a.scopeCounts[scope] = count - 1
}

func detectStructure(sample Sample, initial []Part, family []storedSample, minSamples int, threshold Grade) Structure {
	parts := append([]Part(nil), initial...)
	prefix := parts[0].Text

	cohortTokens := []string{sample.Token}
	for _, stored := range family {
		storedParts, err := splitToken(stored.Token)
		if err != nil || storedParts[0].Text != prefix {
			continue
		}
		cohortTokens = append(cohortTokens, stored.Token)
	}

	counterHits := 0
	timestampHits := 0
	for i := range parts {
		if parts[i].Kind != KindNumeric {
			continue
		}

		observations := make([]numericObservation, 0, len(cohortTokens))
		for _, token := range cohortTokens {
			tokenParts, err := splitToken(token)
			if err != nil || i >= len(tokenParts) || tokenParts[i].Kind != KindNumeric {
				continue
			}
			value, ok := parseUnsignedNumber(tokenParts[i].Text)
			if !ok {
				continue
			}
			observations = append(observations, numericObservation{
				value:     value,
				timestamp: isSecondTimestamp(tokenParts[i].Text),
			})
		}
		observations = uniqueObservations(observations)

		currentTimestamp := isSecondTimestamp(parts[i].Text)
		if matchesCounter(observations) {
			parts[i].Kind = KindCounter
			counterHits++
			continue
		}
		if currentTimestamp {
			parts[i].Kind = KindTimestamp
			timestampHits++
		}
	}

	random := randomText(parts)
	bits := entropyLowerBound(random)
	evidence := EvidenceInsufficient
	grade := GradeInsufficient
	if len(family) >= minSamples {
		evidence = EvidenceSufficient
		grade = gradeForBits(bits, threshold)
	}

	return Structure{
		Family:        sample.Family,
		Prefix:        prefix,
		Parts:         parts,
		Random:        random,
		Samples:       len(family),
		CounterHits:   counterHits,
		TimestampHits: timestampHits,
		EntropyBits:   bits,
		Evidence:      evidence,
		Grade:         grade,
	}
}

type numericObservation struct {
	value     uint64
	timestamp bool
}

func uniqueObservations(observations []numericObservation) []numericObservation {
	if len(observations) < 2 {
		return observations
	}
	sort.Slice(observations, func(i, j int) bool {
		return observations[i].value < observations[j].value
	})

	unique := observations[:1]
	for _, observation := range observations[1:] {
		if observation.value != unique[len(unique)-1].value {
			unique = append(unique, observation)
		}
	}
	return unique
}

func matchesCounter(observations []numericObservation) bool {
	if len(observations) < 2 {
		return false
	}
	step := observations[1].value - observations[0].value
	if step == 0 {
		return false
	}
	allTimestamps := true
	for i, observation := range observations {
		allTimestamps = allTimestamps && observation.timestamp
		if i > 1 && observation.value-observations[i-1].value != step {
			return false
		}
	}
	if allTimestamps && step != 1 {
		return false
	}
	return true
}

func randomText(parts []Part) string {
	var builder strings.Builder
	for _, part := range parts {
		if part.Kind == KindRandom {
			builder.WriteString(part.Text)
		}
	}
	return builder.String()
}

func entropyLowerBound(random string) float64 {
	distinct := distinctByteCount(random)
	if distinct <= 1 || len(random) == 0 {
		return 0
	}
	return float64(len(random)) * math.Log2(float64(distinct))
}

func distinctByteCount(text string) int {
	if text == "" {
		return 0
	}
	seen := [256]bool{}
	count := 0
	for i := 0; i < len(text); i++ {
		if !seen[text[i]] {
			seen[text[i]] = true
			count++
		}
	}
	return count
}

func structureEntropy(structure Structure) float64 {
	if structure.EntropyBits != 0 || structure.Random == "" {
		return structure.EntropyBits
	}
	return entropyLowerBound(structure.Random)
}

func gradeFor(bits float64, samples int, evidence string, minSamples int, threshold Grade) Grade {
	if evidence == EvidenceInsufficient || samples < minSamples {
		return GradeInsufficient
	}
	return gradeForBits(bits, threshold)
}

func gradeForBits(bits float64, threshold Grade) Grade {
	if bits < criticalEntropyBits {
		return GradeCritical
	}
	if bits < thresholdBits(threshold) {
		return GradeWeak
	}
	return GradeStrong
}

func thresholdBits(threshold Grade) float64 {
	if threshold == GradeCritical {
		return criticalThresholdBits
	}
	return weakThresholdBits
}

func gradeName(grade Grade) string {
	switch grade {
	case GradeStrong:
		return "strong"
	case GradeWeak:
		return "weak"
	case GradeCritical:
		return "critical"
	default:
		return EvidenceInsufficient
	}
}

func isSecondTimestamp(text string) bool {
	if len(text) < 9 || len(text) > 10 {
		return false
	}
	value, ok := parseUnsignedNumber(text)
	return ok && value >= 100_000_000 && value <= 9_999_999_999
}

func parseUnsignedNumber(text string) (uint64, bool) {
	value, err := strconv.ParseUint(text, 10, 64)
	return value, err == nil
}

func parseSignedNumber(text string) (int64, bool) {
	value, err := strconv.ParseInt(text, 10, 64)
	return value, err == nil
}

func sameCounts(left, right map[string]int) bool {
	if len(left) != len(right) {
		return false
	}
	for scope, count := range left {
		if right[scope] != count {
			return false
		}
	}
	return true
}
