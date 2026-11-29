package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"html"
	"math/bits"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	ErrEmptyText        = errors.New("text is empty")
	ErrShortText        = errors.New("text is shorter than the minimum")
	ErrRecordNotFound   = errors.New("fingerprint record not found")
	ErrInvalidThreshold = errors.New("hamming threshold out of range")
	ErrInvalidBands     = errors.New("band count out of range")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// FingerprintBits is the width of one content fingerprint.
const FingerprintBits = 64

const (
	defaultBands       = 16
	defaultMaxRecords  = 1024
	rebuildBatchSize   = 64
	snapshotMagic      = "CFDEDUP1"
	snapshotVersion    = uint32(1)
	snapshotHeaderSize = len(snapshotMagic) + 4 + 8
	snapshotSumSize    = sha256.Size
)

var (
	scriptStyleBlockRE = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script\s*>|<style\b[^>]*>.*?</style\s*>`)
	selfClosingTagRE   = regexp.MustCompile(`(?is)<(?:script|style)\b[^>]*/\s*>`)
	unclosedBlockRE    = regexp.MustCompile(`(?is)<(?:script|style)\b[^>]*>.*$`)
	htmlCommentRE      = regexp.MustCompile(`(?s)<!--.*?-->`)
	markupRE           = regexp.MustCompile(`<[^>]*>`)
)

// DeduperConfig bounds the near duplicate index.
type DeduperConfig struct {
	Bands      int
	MaxRecords int
	Threshold  int
	MinLength  int
}

// Fingerprint is the banded hash stored for one record.
type Fingerprint struct {
	ID        string
	Bands     []uint64
	Length    int
	FirstSeen time.Time
	UpdatedAt time.Time
}

// QueryResult reports the near duplicate verdict for one text.
type QueryResult struct {
	Duplicate  bool
	MatchedID  string
	Distance   int
	Similarity float64
	Coverage   float64
	Reason     string
}

// DeduperStats summarises index activity.
type DeduperStats struct {
	Records  int
	Buckets  int
	Compared int64
	Hits     int64
	Evicted  int64
	Merged   int64
}

type contentKey [sha256.Size]byte

type storedRecord struct {
	Fingerprint
	hash    uint64
	content contentKey
}

// ContentFingerprintDeduper stores banded fingerprints and answers near duplicate queries.
type ContentFingerprintDeduper struct {
	mu sync.Mutex

	cfg   DeduperConfig
	now   time.Time
	order []string

	records  map[string]*storedRecord
	contents map[contentKey]string
	buckets  []map[uint64][]string

	compared int64
	hits     int64
	evicted  int64
	merged   int64

	rebuilding   bool
	rebuildQueue []string
	rebuildTotal int
	rebuildDone  int
}

func NewContentFingerprintDeduper(cfg DeduperConfig) *ContentFingerprintDeduper {
	cfg = normalizeConfig(cfg)
	d := &ContentFingerprintDeduper{
		cfg:      cfg,
		now:      time.Now(),
		records:  make(map[string]*storedRecord),
		contents: make(map[contentKey]string),
	}
	d.buckets = makeBuckets(cfg.Bands)
	return d
}

func normalizeConfig(cfg DeduperConfig) DeduperConfig {
	if !validBandCount(cfg.Bands) {
		cfg.Bands = defaultBands
	}
	if cfg.MaxRecords <= 0 {
		cfg.MaxRecords = defaultMaxRecords
	}
	if cfg.Threshold < 0 {
		cfg.Threshold = 0
	} else if cfg.Threshold > FingerprintBits {
		cfg.Threshold = FingerprintBits
	}
	if cfg.MinLength < 0 {
		cfg.MinLength = 0
	}
	return cfg
}

func validBandCount(bands int) bool {
	return bands > 0 && bands <= FingerprintBits && FingerprintBits%bands == 0
}

func makeBuckets(bands int) []map[uint64][]string {
	out := make([]map[uint64][]string, bands)
	for i := range out {
		out[i] = make(map[uint64][]string)
	}
	return out
}

func bandKeys(hash uint64, bands int) []uint64 {
	if bands == 1 {
		return []uint64{hash}
	}
	width := FingerprintBits / bands
	mask := (uint64(1) << uint(width)) - 1
	out := make([]uint64, bands)
	for i := 0; i < bands; i++ {
		out[i] = (hash >> uint(i*width)) & mask
	}
	return out
}

func (d *ContentFingerprintDeduper) SetNow(now time.Time) {
	d.mu.Lock()
	d.now = now
	d.mu.Unlock()
}

func tokenize(text string) []string {
	cleaned := scriptStyleBlockRE.ReplaceAllString(text, " ")
	cleaned = selfClosingTagRE.ReplaceAllString(cleaned, " ")
	cleaned = unclosedBlockRE.ReplaceAllString(cleaned, " ")
	cleaned = htmlCommentRE.ReplaceAllString(cleaned, " ")
	cleaned = markupRE.ReplaceAllString(cleaned, " ")
	cleaned = html.UnescapeString(cleaned)
	cleaned = strings.ToLower(cleaned)
	return strings.FieldsFunc(cleaned, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

func (d *ContentFingerprintDeduper) Tokens(text string) []string {
	return tokenize(text)
}

func simHash(tokens []string) uint64 {
	var counts [FingerprintBits]int
	for _, token := range tokens {
		h := hashToken(token)
		for bit := 0; bit < FingerprintBits; bit++ {
			if h&(uint64(1)<<uint(bit)) != 0 {
				counts[bit]++
			} else {
				counts[bit]--
			}
		}
	}

	var out uint64
	for bit, count := range counts {
		if count > 0 {
			out |= uint64(1) << uint(bit)
		}
	}
	return out
}

func hashToken(token string) uint64 {
	const (
		offset64 = uint64(14695981039346656037)
		prime64  = uint64(1099511628211)
	)
	h := offset64
	for i := 0; i < len(token); i++ {
		h ^= uint64(token[i])
		h *= prime64
	}
	return h
}

func tokenContentKey(tokens []string) contentKey {
	var canonical strings.Builder
	for i, token := range tokens {
		if i > 0 {
			canonical.WriteByte(0)
		}
		canonical.WriteString(token)
	}
	return sha256.Sum256([]byte(canonical.String()))
}

func cleanedLength(tokens []string) int {
	length := 0
	for i, token := range tokens {
		if i > 0 {
			length++
		}
		length += utf8.RuneCountInString(token)
	}
	return length
}

func (d *ContentFingerprintDeduper) analyzeLocked(text string) ([]string, uint64, error) {
	tokens := tokenize(text)
	if len(tokens) == 0 {
		return nil, 0, ErrEmptyText
	}
	if cleanedLength(tokens) < d.cfg.MinLength {
		return nil, 0, ErrShortText
	}
	return tokens, simHash(tokens), nil
}

func (d *ContentFingerprintDeduper) Fingerprint(text string) ([]uint64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	_, hash, err := d.analyzeLocked(text)
	if err != nil {
		return nil, err
	}
	return bandKeys(hash, d.cfg.Bands), nil
}

func (d *ContentFingerprintDeduper) Distance(a, b string) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	_, left, err := d.analyzeLocked(a)
	if err != nil {
		return 0, err
	}
	_, right, err := d.analyzeLocked(b)
	if err != nil {
		return 0, err
	}
	return bits.OnesCount64(left ^ right), nil
}

func (d *ContentFingerprintDeduper) Add(id, text string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.rebuilding {
		d.finishRebuildLocked()
	}

	tokens, hash, err := d.analyzeLocked(text)
	if err != nil {
		return err
	}
	content := tokenContentKey(tokens)
	length := utf8.RuneCountInString(text)

	if rec, ok := d.records[id]; ok {
		if rec.content == content {
			rec.UpdatedAt = d.now
			d.hits++
			return nil
		}
		if existingID, exists := d.contents[content]; exists && existingID != id {
			if existing, found := d.records[existingID]; found {
				existing.UpdatedAt = d.now
				d.hits++
				return nil
			}
			delete(d.contents, content)
		}
		d.removeContentMappingLocked(rec)
		rec.hash = hash
		rec.content = content
		rec.Length = length
		rec.UpdatedAt = d.now
		d.contents[content] = id
		d.rebuildBucketsLocked()
		return nil
	}

	if existingID, ok := d.contents[content]; ok {
		if rec, found := d.records[existingID]; found {
			rec.UpdatedAt = d.now
			d.hits++
			return nil
		}
		delete(d.contents, content)
	}

	for len(d.records) >= d.cfg.MaxRecords {
		d.evictOldestLocked()
	}

	rec := &storedRecord{
		Fingerprint: Fingerprint{
			ID:        id,
			Bands:     bandKeys(hash, d.cfg.Bands),
			Length:    length,
			FirstSeen: d.now,
			UpdatedAt: d.now,
		},
		hash:    hash,
		content: content,
	}
	d.records[id] = rec
	d.order = append(d.order, id)
	d.contents[content] = id
	d.indexRecordLocked(rec)
	return nil
}

func (d *ContentFingerprintDeduper) Query(text string) QueryResult {
	d.mu.Lock()
	defer d.mu.Unlock()

	result := QueryResult{Coverage: d.coverageLocked()}
	tokens, hash, err := d.analyzeLocked(text)
	if err != nil {
		switch {
		case errors.Is(err, ErrEmptyText):
			result.Reason = "empty_text"
		case errors.Is(err, ErrShortText):
			result.Reason = "short_text"
		default:
			result.Reason = err.Error()
		}
		return result
	}
	_ = tokens

	keys := bandKeys(hash, d.cfg.Bands)
	seen := make(map[string]struct{})
	bestDistance := -1
	bestID := ""
	bestOrder := 0
	foundMatch := false

	for band, key := range keys {
		for _, id := range d.buckets[band][key] {
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}

			rec, ok := d.records[id]
			if !ok {
				continue
			}
			d.compared++
			distance := bits.OnesCount64(hash ^ rec.hash)
			order := d.orderIndexLocked(id)
			if distance < bestDistance || bestDistance == -1 ||
				(distance == bestDistance && order < bestOrder) {
				bestDistance = distance
				bestID = id
				bestOrder = order
			}
			if distance <= d.cfg.Threshold {
				foundMatch = true
			}
		}
	}

	if bestDistance >= 0 {
		result.Distance = bestDistance
		result.Similarity = 1 - float64(bestDistance)/float64(FingerprintBits)
	}
	if foundMatch && bestDistance <= d.cfg.Threshold {
		result.Duplicate = true
		result.MatchedID = bestID
		d.hits++
	}
	return result
}

func (d *ContentFingerprintDeduper) Remove(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.rebuilding {
		d.finishRebuildLocked()
	}
	if !d.removeRecordLocked(id) {
		return ErrRecordNotFound
	}
	return nil
}

func (d *ContentFingerprintDeduper) Record(id string) (Fingerprint, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	rec, ok := d.records[id]
	if !ok {
		return Fingerprint{}, false
	}
	return Fingerprint{
		ID:        rec.ID,
		Bands:     bandKeys(rec.hash, d.cfg.Bands),
		Length:    rec.Length,
		FirstSeen: rec.FirstSeen,
		UpdatedAt: rec.UpdatedAt,
	}, true
}

func (d *ContentFingerprintDeduper) Stats() DeduperStats {
	d.mu.Lock()
	defer d.mu.Unlock()

	return DeduperStats{
		Records:  len(d.records),
		Buckets:  d.bucketCountLocked(),
		Compared: d.compared,
		Hits:     d.hits,
		Evicted:  d.evicted,
		Merged:   d.merged,
	}
}

func (d *ContentFingerprintDeduper) SetThreshold(threshold int) error {
	if threshold < 0 || threshold > FingerprintBits {
		return ErrInvalidThreshold
	}
	d.mu.Lock()
	d.cfg.Threshold = threshold
	d.mu.Unlock()
	return nil
}

func (d *ContentFingerprintDeduper) SetBands(bands int) error {
	if !validBandCount(bands) {
		return ErrInvalidBands
	}

	d.mu.Lock()
	if d.cfg.Bands == bands {
		d.mu.Unlock()
		return nil
	}
	d.cfg.Bands = bands
	d.startRebuildLocked()
	d.mu.Unlock()

	d.runRebuild()
	return nil
}

func (d *ContentFingerprintDeduper) Rebuild() int {
	d.mu.Lock()
	d.startRebuildLocked()
	d.mu.Unlock()
	return d.runRebuild()
}

func (d *ContentFingerprintDeduper) startRebuildLocked() {
	d.buckets = makeBuckets(d.cfg.Bands)
	d.rebuildQueue = append(d.rebuildQueue[:0], d.order...)
	d.rebuildTotal = len(d.rebuildQueue)
	d.rebuildDone = 0
	d.rebuilding = d.rebuildTotal > 0
}

func (d *ContentFingerprintDeduper) processRebuildBatchLocked(limit int) {
	if !d.rebuilding {
		return
	}
	for limit > 0 && len(d.rebuildQueue) > 0 {
		id := d.rebuildQueue[0]
		d.rebuildQueue = d.rebuildQueue[1:]
		if rec, ok := d.records[id]; ok {
			rec.Bands = bandKeys(rec.hash, d.cfg.Bands)
			d.indexRecordLocked(rec)
		}
		d.rebuildDone++
		limit--
	}
	if len(d.rebuildQueue) == 0 {
		d.rebuilding = false
		d.rebuildQueue = nil
	}
}

func (d *ContentFingerprintDeduper) finishRebuildLocked() {
	if !d.rebuilding {
		return
	}
	d.processRebuildBatchLocked(len(d.rebuildQueue))
}

func (d *ContentFingerprintDeduper) runRebuild() int {
	for {
		d.mu.Lock()
		if !d.rebuilding {
			done := d.rebuildDone
			d.mu.Unlock()
			return done
		}
		d.processRebuildBatchLocked(rebuildBatchSize)
		done := d.rebuildDone
		finished := !d.rebuilding
		d.mu.Unlock()
		if finished {
			return done
		}
		runtime.Gosched()
	}
}

func (d *ContentFingerprintDeduper) coverageLocked() float64 {
	if !d.rebuilding || d.rebuildTotal == 0 {
		return 1
	}
	return float64(d.rebuildDone) / float64(d.rebuildTotal)
}

func (d *ContentFingerprintDeduper) orderIndexLocked(id string) int {
	for i, current := range d.order {
		if current == id {
			return i
		}
	}
	return len(d.order)
}

func (d *ContentFingerprintDeduper) bucketCountLocked() int {
	count := 0
	for _, band := range d.buckets {
		count += len(band)
	}
	return count
}

func (d *ContentFingerprintDeduper) indexRecordLocked(rec *storedRecord) {
	for band, key := range rec.Bands {
		d.buckets[band][key] = append(d.buckets[band][key], rec.ID)
	}
}

func (d *ContentFingerprintDeduper) unindexRecordLocked(rec *storedRecord) {
	for band, key := range rec.Bands {
		ids := d.buckets[band][key]
		for i, id := range ids {
			if id != rec.ID {
				continue
			}
			ids = append(ids[:i], ids[i+1:]...)
			break
		}
		if len(ids) == 0 {
			delete(d.buckets[band], key)
		} else {
			d.buckets[band][key] = ids
		}
	}
}

func (d *ContentFingerprintDeduper) removeContentMappingLocked(rec *storedRecord) {
	if id, ok := d.contents[rec.content]; ok && id == rec.ID {
		delete(d.contents, rec.content)
	}
}

func (d *ContentFingerprintDeduper) evictOldestLocked() {
	if len(d.order) == 0 {
		return
	}
	id := d.order[0]
	d.order = d.order[1:]
	if !d.removeRecordLocked(id) {
		return
	}
	d.evicted++
}

func (d *ContentFingerprintDeduper) removeRecordLocked(id string) bool {
	rec, ok := d.records[id]
	if !ok {
		return false
	}
	d.unindexRecordLocked(rec)
	d.removeContentMappingLocked(rec)
	delete(d.records, id)
	for i, current := range d.order {
		if current == id {
			d.order = append(d.order[:i], d.order[i+1:]...)
			break
		}
	}
	return true
}

func (d *ContentFingerprintDeduper) rebuildBucketsLocked() {
	d.buckets = makeBuckets(d.cfg.Bands)
	for _, id := range d.order {
		rec, ok := d.records[id]
		if !ok {
			continue
		}
		rec.Bands = bandKeys(rec.hash, d.cfg.Bands)
		d.indexRecordLocked(rec)
	}
}

type snapshotRecord struct {
	id        string
	hash      uint64
	content   contentKey
	length    int
	firstSeen time.Time
	updatedAt time.Time
}

type snapshotState struct {
	cfg      DeduperConfig
	now      time.Time
	compared int64
	hits     int64
	evicted  int64
	merged   int64
	order    []string
	records  map[string]snapshotRecord
	buckets  []map[uint64][]string
}

func (d *ContentFingerprintDeduper) snapshotStateLocked() snapshotState {
	state := snapshotState{
		cfg:      d.cfg,
		now:      d.now,
		compared: d.compared,
		hits:     d.hits,
		evicted:  d.evicted,
		merged:   d.merged,
		order:    append([]string(nil), d.order...),
		records:  make(map[string]snapshotRecord, len(d.records)),
		buckets:  make([]map[uint64][]string, len(d.buckets)),
	}
	for id, rec := range d.records {
		state.records[id] = snapshotRecord{
			id:        id,
			hash:      rec.hash,
			content:   rec.content,
			length:    rec.Length,
			firstSeen: rec.FirstSeen,
			updatedAt: rec.UpdatedAt,
		}
	}
	for band, source := range d.buckets {
		destination := make(map[uint64][]string, len(source))
		for key, ids := range source {
			destination[key] = append([]string(nil), ids...)
		}
		state.buckets[band] = destination
	}
	return state
}

func (d *ContentFingerprintDeduper) Merge(data []byte) error {
	state, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if d.rebuilding {
		d.finishRebuildLocked()
	}

	for _, externalID := range state.order {
		external, ok := state.records[externalID]
		if !ok {
			continue
		}
		externalRec := &storedRecord{
			Fingerprint: Fingerprint{
				ID:        externalID,
				Length:    external.length,
				FirstSeen: external.firstSeen,
				UpdatedAt: external.updatedAt,
			},
			hash:    external.hash,
			content: external.content,
		}
		if d.mergeExternalLocked(externalRec) {
			d.merged++
		}
	}
	d.rebuildBucketsLocked()
	return nil
}

func (d *ContentFingerprintDeduper) mergeExternalLocked(external *storedRecord) bool {
	conflicts := make([]string, 0, 2)
	if _, ok := d.records[external.ID]; ok {
		conflicts = append(conflicts, external.ID)
	}
	if id, ok := d.contents[external.content]; ok && id != external.ID {
		conflicts = append(conflicts, id)
	}

	for _, id := range conflicts {
		rec := d.records[id]
		if rec == nil || !external.FirstSeen.Before(rec.FirstSeen) {
			return false
		}
	}

	insertAt := len(d.order)
	if len(conflicts) > 0 {
		insertAt = len(d.order)
		for _, id := range conflicts {
			if index := d.orderIndexLocked(id); index < insertAt {
				insertAt = index
			}
			d.removeRecordLocked(id)
		}
		if insertAt > len(d.order) {
			insertAt = len(d.order)
		}
	}

	external.Bands = bandKeys(external.hash, d.cfg.Bands)
	d.records[external.ID] = external
	d.contents[external.content] = external.ID
	d.order = append(d.order, "")
	copy(d.order[insertAt+1:], d.order[insertAt:])
	d.order[insertAt] = external.ID

	for len(d.records) > d.cfg.MaxRecords {
		d.evictOldestLocked()
	}
	return true
}

func (d *ContentFingerprintDeduper) Snapshot() ([]byte, error) {
	d.mu.Lock()
	if d.rebuilding {
		d.finishRebuildLocked()
	}
	state := d.snapshotStateLocked()
	d.mu.Unlock()

	payload, err := encodeSnapshotState(state)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, snapshotHeaderSize+len(payload)+snapshotSumSize)
	out = append(out, snapshotMagic...)
	var header [12]byte
	binary.BigEndian.PutUint32(header[:4], snapshotVersion)
	binary.BigEndian.PutUint64(header[4:], uint64(len(payload)))
	out = append(out, header[:]...)
	out = append(out, payload...)
	sum := sha256.Sum256(payload)
	out = append(out, sum[:]...)
	return out, nil
}

func (d *ContentFingerprintDeduper) Restore(data []byte) error {
	state, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	d.cfg = state.cfg
	d.now = state.now
	d.compared = state.compared
	d.hits = state.hits
	d.evicted = state.evicted
	d.merged = state.merged
	d.order = append([]string(nil), state.order...)
	d.records = make(map[string]*storedRecord, len(state.records))
	d.contents = make(map[contentKey]string, len(state.records))
	for id, snapshotRec := range state.records {
		rec := &storedRecord{
			Fingerprint: Fingerprint{
				ID:        id,
				Bands:     bandKeys(snapshotRec.hash, state.cfg.Bands),
				Length:    snapshotRec.length,
				FirstSeen: snapshotRec.firstSeen,
				UpdatedAt: snapshotRec.updatedAt,
			},
			hash:    snapshotRec.hash,
			content: snapshotRec.content,
		}
		d.records[id] = rec
		d.contents[rec.content] = id
	}
	d.buckets = state.buckets
	d.rebuilding = false
	d.rebuildQueue = nil
	d.rebuildTotal = 0
	d.rebuildDone = 0
	return nil
}

func encodeSnapshotState(state snapshotState) ([]byte, error) {
	var buffer bytes.Buffer
	writeUint32(&buffer, uint32(state.cfg.Bands))
	writeUint64(&buffer, uint64(state.cfg.MaxRecords))
	writeUint32(&buffer, uint32(state.cfg.Threshold))
	writeUint64(&buffer, uint64(state.cfg.MinLength))
	if err := writeTime(&buffer, state.now); err != nil {
		return nil, err
	}
	writeInt64(&buffer, state.compared)
	writeInt64(&buffer, state.hits)
	writeInt64(&buffer, state.evicted)
	writeInt64(&buffer, state.merged)

	writeUint32(&buffer, uint32(len(state.order)))
	for _, id := range state.order {
		if err := writeString(&buffer, id); err != nil {
			return nil, err
		}
	}

	writeUint32(&buffer, uint32(len(state.records)))
	for _, id := range state.order {
		rec, ok := state.records[id]
		if !ok {
			return nil, ErrBadSnapshot
		}
		if err := writeString(&buffer, id); err != nil {
			return nil, err
		}
		writeUint64(&buffer, rec.hash)
		buffer.Write(rec.content[:])
		writeUint64(&buffer, uint64(rec.length))
		if err := writeTime(&buffer, rec.firstSeen); err != nil {
			return nil, err
		}
		if err := writeTime(&buffer, rec.updatedAt); err != nil {
			return nil, err
		}
	}

	writeUint32(&buffer, uint32(len(state.buckets)))
	for _, band := range state.buckets {
		keys := make([]uint64, 0, len(band))
		for key := range band {
			keys = append(keys, key)
		}
		sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
		writeUint32(&buffer, uint32(len(keys)))
		for _, key := range keys {
			ids := band[key]
			writeUint64(&buffer, key)
			writeUint32(&buffer, uint32(len(ids)))
			for _, id := range ids {
				if err := writeString(&buffer, id); err != nil {
					return nil, err
				}
			}
		}
	}
	return buffer.Bytes(), nil
}

func decodeSnapshot(data []byte) (*snapshotState, error) {
	minimum := snapshotHeaderSize + snapshotSumSize
	if len(data) < minimum || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	header := data[len(snapshotMagic):snapshotHeaderSize]
	if binary.BigEndian.Uint32(header[:4]) != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	payloadLength := binary.BigEndian.Uint64(header[4:])
	if payloadLength != uint64(len(data)-minimum) {
		return nil, ErrBadSnapshot
	}
	payload := data[snapshotHeaderSize : len(data)-snapshotSumSize]
	expectedSum := data[len(data)-snapshotSumSize:]
	actualSum := sha256.Sum256(payload)
	if !bytes.Equal(expectedSum, actualSum[:]) {
		return nil, ErrBadSnapshot
	}

	decoder := snapshotDecoder{data: payload}
	bands := decoder.uint32()
	maxRecords := decoder.uint64()
	threshold := decoder.uint32()
	minLength := decoder.uint64()
	now := decoder.time()
	compared := decoder.int64()
	hits := decoder.int64()
	evicted := decoder.int64()
	merged := decoder.int64()
	if decoder.bad || bands > FingerprintBits || threshold > FingerprintBits || maxRecords == 0 ||
		maxRecords > uint64(maxIntValue()) || minLength > uint64(maxIntValue()) ||
		compared < 0 || hits < 0 || evicted < 0 || merged < 0 {
		return nil, ErrBadSnapshot
	}

	orderCount := decoder.uint32()
	if decoder.bad || uint64(orderCount) > uint64(len(payload)) {
		return nil, ErrBadSnapshot
	}
	order := make([]string, 0, orderCount)
	seenOrder := make(map[string]struct{}, orderCount)
	for i := uint32(0); i < orderCount; i++ {
		id := decoder.string()
		if decoder.bad {
			return nil, ErrBadSnapshot
		}
		if _, exists := seenOrder[id]; exists {
			return nil, ErrBadSnapshot
		}
		seenOrder[id] = struct{}{}
		order = append(order, id)
	}

	recordCount := decoder.uint32()
	if decoder.bad || uint64(recordCount) > uint64(len(payload)) || recordCount != orderCount {
		return nil, ErrBadSnapshot
	}
	records := make(map[string]snapshotRecord, recordCount)
	for i := uint32(0); i < recordCount; i++ {
		id := decoder.string()
		hash := decoder.uint64()
		content := decoder.contentKey()
		length := decoder.uint64()
		firstSeen := decoder.time()
		updatedAt := decoder.time()
		if decoder.bad || length > uint64(maxIntValue()) {
			return nil, ErrBadSnapshot
		}
		if _, exists := records[id]; exists {
			return nil, ErrBadSnapshot
		}
		records[id] = snapshotRecord{
			id:        id,
			hash:      hash,
			content:   content,
			length:    int(length),
			firstSeen: firstSeen,
			updatedAt: updatedAt,
		}
	}

	bucketBands := decoder.uint32()
	if decoder.bad || bucketBands > FingerprintBits {
		return nil, ErrBadSnapshot
	}
	buckets := make([]map[uint64][]string, bucketBands)
	for band := uint32(0); band < bucketBands; band++ {
		keyCount := decoder.uint32()
		if decoder.bad || uint64(keyCount) > uint64(len(payload)) {
			return nil, ErrBadSnapshot
		}
		buckets[band] = make(map[uint64][]string, keyCount)
		for i := uint32(0); i < keyCount; i++ {
			key := decoder.uint64()
			idCount := decoder.uint32()
			if decoder.bad || uint64(idCount) > uint64(len(payload)) {
				return nil, ErrBadSnapshot
			}
			ids := make([]string, 0, idCount)
			for j := uint32(0); j < idCount; j++ {
				id := decoder.string()
				if decoder.bad {
					return nil, ErrBadSnapshot
				}
				ids = append(ids, id)
			}
			buckets[band][key] = ids
		}
	}
	if decoder.bad || decoder.remaining() != 0 {
		return nil, ErrBadSnapshot
	}

	state := &snapshotState{
		cfg: DeduperConfig{
			Bands:      int(bands),
			MaxRecords: int(maxRecords),
			Threshold:  int(threshold),
			MinLength:  int(minLength),
		},
		now:      now,
		compared: compared,
		hits:     hits,
		evicted:  evicted,
		merged:   merged,
		order:    order,
		records:  records,
		buckets:  buckets,
	}
	if err := state.validate(); err != nil {
		return nil, ErrBadSnapshot
	}
	return state, nil
}

func (state *snapshotState) validate() error {
	if !validBandCount(state.cfg.Bands) || state.cfg.MaxRecords <= 0 ||
		state.cfg.Threshold < 0 || state.cfg.Threshold > FingerprintBits ||
		state.cfg.MinLength < 0 || len(state.order) != len(state.records) ||
		len(state.order) > state.cfg.MaxRecords || len(state.buckets) != state.cfg.Bands {
		return ErrBadSnapshot
	}

	expectedBuckets := makeBuckets(state.cfg.Bands)
	seenContent := make(map[contentKey]struct{}, len(state.records))
	for _, id := range state.order {
		rec, ok := state.records[id]
		if !ok {
			return ErrBadSnapshot
		}
		if _, exists := seenContent[rec.content]; exists {
			return ErrBadSnapshot
		}
		seenContent[rec.content] = struct{}{}
		for band, key := range bandKeys(rec.hash, state.cfg.Bands) {
			expectedBuckets[band][key] = append(expectedBuckets[band][key], id)
		}
	}

	for band := 0; band < state.cfg.Bands; band++ {
		if len(expectedBuckets[band]) != len(state.buckets[band]) {
			return ErrBadSnapshot
		}
		for key, expected := range expectedBuckets[band] {
			actual, ok := state.buckets[band][key]
			if !ok || len(actual) != len(expected) {
				return ErrBadSnapshot
			}
			for i := range expected {
				if actual[i] != expected[i] {
					return ErrBadSnapshot
				}
			}
		}
	}
	return nil
}

func maxIntValue() int {
	return int(^uint(0) >> 1)
}

func writeUint32(buffer *bytes.Buffer, value uint32) {
	var encoded [4]byte
	binary.BigEndian.PutUint32(encoded[:], value)
	buffer.Write(encoded[:])
}

func writeUint64(buffer *bytes.Buffer, value uint64) {
	var encoded [8]byte
	binary.BigEndian.PutUint64(encoded[:], value)
	buffer.Write(encoded[:])
}

func writeInt64(buffer *bytes.Buffer, value int64) {
	writeUint64(buffer, uint64(value))
}

func writeString(buffer *bytes.Buffer, value string) error {
	if uint64(len(value)) > uint64(^uint32(0)) {
		return ErrBadSnapshot
	}
	writeUint32(buffer, uint32(len(value)))
	buffer.WriteString(value)
	return nil
}

func writeTime(buffer *bytes.Buffer, value time.Time) error {
	encoded, err := value.MarshalBinary()
	if err != nil || uint64(len(encoded)) > uint64(^uint32(0)) {
		return ErrBadSnapshot
	}
	writeUint32(buffer, uint32(len(encoded)))
	buffer.Write(encoded)
	return nil
}

type snapshotDecoder struct {
	data []byte
	off  int
	bad  bool
}

func (decoder *snapshotDecoder) remaining() int {
	return len(decoder.data) - decoder.off
}

func (decoder *snapshotDecoder) take(length int) []byte {
	if decoder.bad || length < 0 || length > decoder.remaining() {
		decoder.bad = true
		return nil
	}
	value := decoder.data[decoder.off : decoder.off+length]
	decoder.off += length
	return value
}

func (decoder *snapshotDecoder) uint32() uint32 {
	value := decoder.take(4)
	if decoder.bad {
		return 0
	}
	return binary.BigEndian.Uint32(value)
}

func (decoder *snapshotDecoder) uint64() uint64 {
	value := decoder.take(8)
	if decoder.bad {
		return 0
	}
	return binary.BigEndian.Uint64(value)
}

func (decoder *snapshotDecoder) int64() int64 {
	return int64(decoder.uint64())
}

func (decoder *snapshotDecoder) string() string {
	length := decoder.uint32()
	if decoder.bad || uint64(length) > uint64(decoder.remaining()) {
		decoder.bad = true
		return ""
	}
	return string(decoder.take(int(length)))
}

func (decoder *snapshotDecoder) contentKey() contentKey {
	var out contentKey
	value := decoder.take(len(out))
	if !decoder.bad {
		copy(out[:], value)
	}
	return out
}

func (decoder *snapshotDecoder) time() time.Time {
	length := decoder.uint32()
	if decoder.bad || uint64(length) > uint64(decoder.remaining()) {
		decoder.bad = true
		return time.Time{}
	}
	encoded := decoder.take(int(length))
	var value time.Time
	if err := value.UnmarshalBinary(encoded); err != nil {
		decoder.bad = true
		return time.Time{}
	}
	return value
}
