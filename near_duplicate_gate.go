package task

import (
	"encoding/json"
	"errors"
	"math/bits"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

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

type pageRecord struct {
	ID        string
	ClusterID string
	Sig       Sig
	Source    string
	CrawlTime time.Time
	Indexed   bool
}

type clusterRecord struct {
	ID         string
	Members    map[string]*pageRecord
	RepID      string
	LastAccess time.Time
}

type bandKey struct {
	band  int
	value uint64
}

type counters struct {
	Duplicates int
	Admitted   int
	Evicted    int
	Merged     int
}

// NearDuplicateGate indexes signatures and keeps one representative per cluster.
type NearDuplicateGate struct {
	mu sync.Mutex

	cfg         Config
	now         time.Time
	threshold   int
	sources     map[string]int
	clusters    map[string]*clusterRecord
	pages       map[string]*pageRecord
	bandIndex   map[bandKey]map[string]struct{}
	nextCluster uint64
	counts      counters
}

func NewNearDuplicateGate(cfg Config) *NearDuplicateGate {
	cfg = normalizeConfig(cfg)
	return &NearDuplicateGate{
		cfg:         cfg,
		now:         time.Now(),
		threshold:   cfg.Threshold,
		sources:     make(map[string]int),
		clusters:    make(map[string]*clusterRecord),
		pages:       make(map[string]*pageRecord),
		bandIndex:   make(map[bandKey]map[string]struct{}),
		nextCluster: 1,
	}
}

func normalizeConfig(cfg Config) Config {
	if cfg.Capacity <= 0 {
		cfg.Capacity = 1024
	}
	if cfg.Bands <= 0 {
		cfg.Bands = 4
	}
	if cfg.Bands > 64 {
		cfg.Bands = 64
	}
	if cfg.MaxMembers <= 0 {
		cfg.MaxMembers = 64
	}
	if cfg.Threshold == 0 {
		cfg.Threshold = 16
	} else if cfg.Threshold < 0 {
		cfg.Threshold = 16
	} else if cfg.Threshold > 64 {
		cfg.Threshold = 64
	}
	if cfg.MaxSources <= 0 {
		cfg.MaxSources = 32
	}
	return cfg
}

func (g *NearDuplicateGate) SetNow(now time.Time) {
	g.mu.Lock()
	g.now = now
	g.mu.Unlock()
}

func (g *NearDuplicateGate) SetThreshold(bits int) error {
	if bits < 0 || bits > 64 {
		return ErrInvalidThreshold
	}
	g.mu.Lock()
	g.threshold = bits
	g.cfg.Threshold = bits
	g.mu.Unlock()
	return nil
}

func (g *NearDuplicateGate) SetSource(source string, weight int) error {
	source = strings.TrimSpace(source)
	if source == "" || weight < 0 {
		return ErrInvalidSource
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.sources[source]; !ok && len(g.sources) >= g.cfg.MaxSources {
		return ErrSourceLimit
	}
	g.sources[source] = weight
	return nil
}

func (g *NearDuplicateGate) Fingerprint(text string) (Sig, error) {
	sentences := tokenizeSentences(text)
	total := 0
	for _, sentence := range sentences {
		total += len(sentence)
	}
	if total == 0 {
		return Sig{}, ErrEmptyText
	}

	var votes [64]int64
	addFeature := func(feature string, weight int64) {
		h := hashFeature(feature)
		for bit := 0; bit < 64; bit++ {
			if h&(uint64(1)<<uint(bit)) != 0 {
				votes[bit] += weight
			} else {
				votes[bit] -= weight
			}
		}
	}

	for _, sentence := range sentences {
		for i, token := range sentence {
			addFeature("u\x1f"+token, 1)
			if i+1 < len(sentence) {
				addFeature("b\x1f"+token+"\x1f"+sentence[i+1], 1)
			}
			if i+2 < len(sentence) {
				addFeature("t\x1f"+token+"\x1f"+sentence[i+1]+"\x1f"+sentence[i+2], 2)
			}
		}
	}

	var value uint64
	for bit, vote := range votes {
		if vote > 0 {
			value |= uint64(1) << uint(bit)
		}
	}
	return Sig{V: value, Width: 64}, nil
}

func tokenizeSentences(text string) [][]string {
	text = stripMarkup(text)
	var sentences [][]string
	var sentence []string
	var word []rune

	flushWord := func() {
		if len(word) == 0 {
			return
		}
		sentence = append(sentence, strings.ToLower(string(word)))
		word = word[:0]
	}
	flushSentence := func() {
		flushWord()
		if len(sentence) > 0 {
			sentences = append(sentences, sentence)
			sentence = nil
		}
	}

	for _, r := range text {
		switch {
		case isCJK(r):
			flushWord()
			sentence = append(sentence, string(r))
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			word = append(word, r)
		case unicode.IsMark(r):
			if len(word) > 0 {
				word = append(word, r)
			}
		case isSentenceEnd(r):
			flushSentence()
		default:
			flushWord()
		}
	}
	flushSentence()
	return sentences
}

func isSentenceEnd(r rune) bool {
	switch r {
	case '.', '!', '?', ';', '。', '！', '？', '；', '…':
		return true
	default:
		return false
	}
}

func isCJK(r rune) bool {
	return (r >= 0x3400 && r <= 0x4DBF) ||
		(r >= 0x4E00 && r <= 0x9FFF) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0x3040 && r <= 0x30FF) ||
		(r >= 0xAC00 && r <= 0xD7AF) ||
		(r >= 0x20000 && r <= 0x2FA1F)
}

func stripMarkup(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	lower := strings.ToLower(text)
	for i := 0; i < len(text); {
		if text[i] != '<' || !isMarkupStart(text, i) {
			if text[i] == '&' {
				if end := strings.IndexByte(text[i:], ';'); end >= 0 && end <= 12 {
					b.WriteByte(' ')
					i += end + 1
					continue
				}
			}
			b.WriteByte(text[i])
			i++
			continue
		}

		if strings.HasPrefix(text[i:], "<!--") {
			end := strings.Index(text[i+4:], "-->")
			if end < 0 {
				break
			}
			i += 4 + end + 3
			continue
		}

		end := strings.IndexByte(text[i:], '>')
		if end < 0 {
			break
		}
		tag := strings.TrimSpace(lower[i+1 : i+end])
		name := tag
		if cut := strings.IndexAny(name, " \t\r\n/"); cut >= 0 {
			name = name[:cut]
		}
		i += end + 1
		if name == "script" || name == "style" {
			closeTag := "</" + name
			if closeAt := strings.Index(lower[i:], closeTag); closeAt >= 0 {
				closeEnd := strings.IndexByte(lower[i+closeAt:], '>')
				if closeEnd < 0 {
					break
				}
				i += closeAt + closeEnd + 1
			} else {
				i = len(text)
			}
		}
	}
	return b.String()
}

func isMarkupStart(text string, at int) bool {
	if at+1 >= len(text) || text[at] != '<' {
		return false
	}
	next := text[at+1]
	return (next >= 'a' && next <= 'z') ||
		(next >= 'A' && next <= 'Z') ||
		next == '/' || next == '!' || next == '?'
}

func hashFeature(s string) uint64 {
	h := uint64(14695981039346656037)
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	h ^= h >> 33
	h *= 0xff51afd7ed558ccd
	h ^= h >> 33
	h *= 0xc4ceb9fe1a85ec53
	h ^= h >> 33
	return h
}

func (g *NearDuplicateGate) Compare(a, b Sig) (int, error) {
	if a.Width <= 0 || b.Width <= 0 || a.Width != b.Width {
		return 0, ErrSigMismatch
	}
	return bits.OnesCount64(a.V ^ b.V), nil
}

func (g *NearDuplicateGate) Ingest(id string, text string) (Verdict, error) {
	if strings.TrimSpace(id) == "" {
		return Verdict{}, ErrInvalidPageID
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if _, exists := g.pages[id]; exists {
		return Verdict{}, ErrPageExists
	}

	sig, err := g.Fingerprint(text)
	if errors.Is(err, ErrEmptyText) {
		return g.addSkippedLocked(id), nil
	}
	if err != nil {
		return Verdict{}, err
	}
	return g.admitLocked(id, sig), nil
}

func (g *NearDuplicateGate) Admit(id string, sig Sig) (bool, error) {
	if strings.TrimSpace(id) == "" {
		return false, ErrInvalidPageID
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if _, exists := g.pages[id]; exists {
		return false, ErrPageExists
	}
	if sig.Width != 64 {
		return false, ErrSigMismatch
	}
	verdict := g.admitLocked(id, sig)
	return verdict.Admitted, nil
}

func (g *NearDuplicateGate) admitLocked(id string, sig Sig) Verdict {
	source := sourceFromPageID(id)
	record := &pageRecord{
		ID:        id,
		Sig:       sig,
		Source:    source,
		CrawlTime: g.now,
		Indexed:   true,
	}

	if clusterID, distance, ok := g.findClusterLocked(sig); ok {
		cluster := g.clusters[clusterID]
		record.ClusterID = clusterID
		cluster.Members[id] = record
		cluster.LastAccess = g.now
		g.pages[id] = record
		g.addPageBands(record)
		g.counts.Duplicates++
		g.ensureRepresentativeLocked(cluster)
		return Verdict{
			PageID:    id,
			ClusterID: clusterID,
			Duplicate: true,
			Distance:  distance,
			Admitted:  false,
		}
	}

	g.ensureCapacityLocked()
	clusterID := g.newClusterID()
	record.ClusterID = clusterID
	cluster := &clusterRecord{
		ID:         clusterID,
		Members:    map[string]*pageRecord{id: record},
		RepID:      id,
		LastAccess: g.now,
	}
	g.clusters[clusterID] = cluster
	g.pages[id] = record
	g.addPageBands(record)
	g.counts.Admitted++
	return Verdict{
		PageID:    id,
		ClusterID: clusterID,
		Duplicate: false,
		Distance:  -1,
		Admitted:  true,
	}
}

func (g *NearDuplicateGate) addSkippedLocked(id string) Verdict {
	source := sourceFromPageID(id)
	g.pages[id] = &pageRecord{
		ID:        id,
		Source:    source,
		CrawlTime: g.now,
		Indexed:   false,
	}
	return Verdict{
		PageID:   id,
		Distance: -1,
		Admitted: true,
	}
}

func sourceFromPageID(id string) string {
	if colon := strings.IndexByte(id, ':'); colon >= 0 {
		return id[:colon]
	}
	return ""
}

func (g *NearDuplicateGate) findClusterLocked(sig Sig) (string, int, bool) {
	candidates := g.bandCandidatesLocked(sig)
	if cid, distance, ok := g.nearestLocked(sig, candidates); ok && distance <= g.threshold {
		return cid, distance, true
	}

	all := make([]string, 0, len(g.clusters))
	for cid := range g.clusters {
		all = append(all, cid)
	}
	if cid, distance, ok := g.nearestLocked(sig, all); ok && distance <= g.threshold {
		return cid, distance, true
	}
	return "", 0, false
}

func (g *NearDuplicateGate) bandCandidatesLocked(sig Sig) []string {
	seen := make(map[string]struct{})
	for band := 0; band < g.cfg.Bands; band++ {
		key := bandKey{band: band, value: bandPart(sig.V, band, g.cfg.Bands)}
		for clusterID := range g.bandIndex[key] {
			seen[clusterID] = struct{}{}
		}
	}
	result := make([]string, 0, len(seen))
	for clusterID := range seen {
		result = append(result, clusterID)
	}
	return result
}

func (g *NearDuplicateGate) nearestLocked(sig Sig, clusterIDs []string) (string, int, bool) {
	bestID := ""
	bestDistance := 65
	for _, clusterID := range clusterIDs {
		cluster := g.clusters[clusterID]
		if cluster == nil || len(cluster.Members) >= g.cfg.MaxMembers {
			continue
		}
		for _, member := range cluster.Members {
			if member.Sig.Width == 0 || member.Sig.Width != sig.Width {
				continue
			}
			distance := bits.OnesCount64(member.Sig.V ^ sig.V)
			if distance < bestDistance || (distance == bestDistance && (bestID == "" || clusterID < bestID)) {
				bestDistance = distance
				bestID = clusterID
			}
		}
	}
	if bestID == "" {
		return "", 0, false
	}
	return bestID, bestDistance, true
}

func bandPart(value uint64, band, bands int) uint64 {
	width := 64 / bands
	remainder := 64 % bands
	start := 0
	for i := 0; i < band; i++ {
		start += width
		if i < remainder {
			start++
		}
	}
	if band < remainder {
		width++
	}
	if width >= 64 {
		return value
	}
	return (value >> uint(start)) & ((uint64(1) << uint(width)) - 1)
}

func (g *NearDuplicateGate) addPageBands(page *pageRecord) {
	for band := 0; band < g.cfg.Bands; band++ {
		key := bandKey{band: band, value: bandPart(page.Sig.V, band, g.cfg.Bands)}
		set := g.bandIndex[key]
		if set == nil {
			set = make(map[string]struct{})
			g.bandIndex[key] = set
		}
		set[page.ClusterID] = struct{}{}
	}
}

func (g *NearDuplicateGate) rebuildBandsLocked() {
	g.bandIndex = make(map[bandKey]map[string]struct{})
	for _, cluster := range g.clusters {
		for _, page := range cluster.Members {
			g.addPageBands(page)
		}
	}
}

func (g *NearDuplicateGate) newClusterID() string {
	id := "cluster-" + uintToString(g.nextCluster)
	g.nextCluster++
	return id
}

func uintToString(value uint64) string {
	if value == 0 {
		return "0"
	}
	var buf [20]byte
	pos := len(buf)
	for value > 0 {
		pos--
		buf[pos] = byte('0' + value%10)
		value /= 10
	}
	return string(buf[pos:])
}

func (g *NearDuplicateGate) ensureCapacityLocked() {
	if len(g.clusters) < g.cfg.Capacity {
		return
	}
	g.evictClustersLocked(len(g.clusters) - g.cfg.Capacity + 1)
}

func (g *NearDuplicateGate) ensureRepresentativeLocked(cluster *clusterRecord) {
	if cluster.RepID != "" {
		if _, ok := cluster.Members[cluster.RepID]; ok {
			return
		}
	}
	cluster.RepID = g.chooseRepresentativeLocked(cluster)
}

func (g *NearDuplicateGate) chooseRepresentativeLocked(cluster *clusterRecord) string {
	bestID := ""
	var best *pageRecord
	for _, page := range cluster.Members {
		if best == nil || g.betterRepresentative(page, best) {
			best = page
			bestID = page.ID
		}
	}
	return bestID
}

func (g *NearDuplicateGate) betterRepresentative(candidate, current *pageRecord) bool {
	candidateWeight := g.sources[candidate.Source]
	currentWeight := g.sources[current.Source]
	if candidateWeight != currentWeight {
		return candidateWeight > currentWeight
	}
	if !candidate.CrawlTime.Equal(current.CrawlTime) {
		return candidate.CrawlTime.Before(current.CrawlTime)
	}
	return candidate.ID < current.ID
}

func (g *NearDuplicateGate) Representative(clusterID string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	cluster := g.clusters[clusterID]
	if cluster == nil {
		return "", ErrUnknownCluster
	}
	g.ensureRepresentativeLocked(cluster)
	return cluster.RepID, nil
}

func (g *NearDuplicateGate) Merge(clusterA, clusterB string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	a := g.clusters[clusterA]
	if a == nil {
		return ErrUnknownCluster
	}
	b := g.clusters[clusterB]
	if b == nil {
		return ErrUnknownCluster
	}
	if clusterA == clusterB {
		return ErrMergeSelf
	}

	for id, page := range b.Members {
		page.ClusterID = clusterA
		a.Members[id] = page
	}
	if b.LastAccess.After(a.LastAccess) {
		a.LastAccess = b.LastAccess
	}
	delete(g.clusters, clusterB)
	a.RepID = g.chooseRepresentativeLocked(a)
	g.counts.Merged++
	g.rebuildBandsLocked()
	return nil
}

func (g *NearDuplicateGate) Evict(n int) int {
	if n <= 0 {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.evictClustersLocked(n)
}

func (g *NearDuplicateGate) evictClustersLocked(n int) int {
	if n <= 0 || len(g.clusters) == 0 {
		return 0
	}
	if n > len(g.clusters) {
		n = len(g.clusters)
	}

	ids := make([]string, 0, len(g.clusters))
	for id := range g.clusters {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		left := g.clusters[ids[i]]
		right := g.clusters[ids[j]]
		if len(left.Members) != len(right.Members) {
			return len(left.Members) < len(right.Members)
		}
		if !left.LastAccess.Equal(right.LastAccess) {
			return left.LastAccess.Before(right.LastAccess)
		}
		return left.ID < right.ID
	})

	removedPages := 0
	for _, id := range ids[:n] {
		cluster := g.clusters[id]
		for pageID := range cluster.Members {
			delete(g.pages, pageID)
			removedPages++
		}
		delete(g.clusters, id)
	}
	g.counts.Evicted += n
	g.rebuildBandsLocked()
	return removedPages
}

func (g *NearDuplicateGate) Stats() Stats {
	g.mu.Lock()
	defer g.mu.Unlock()
	indexed := 0
	for _, page := range g.pages {
		if page.Indexed {
			indexed++
		}
	}
	return Stats{
		Pages:      indexed,
		Clusters:   len(g.clusters),
		Duplicates: g.counts.Duplicates,
		Admitted:   g.counts.Admitted,
		Evicted:    g.counts.Evicted,
		Merged:     g.counts.Merged,
	}
}

type snapshotPayload struct {
	Version       int               `json:"version"`
	Threshold     int               `json:"threshold"`
	Sources       map[string]int    `json:"sources"`
	NextClusterID uint64            `json:"next_cluster_id"`
	Clusters      []snapshotCluster `json:"clusters"`
	Skipped       []snapshotPage    `json:"skipped,omitempty"`
	Counters      snapshotCounters  `json:"counters"`
}

type snapshotCluster struct {
	ID         string         `json:"id"`
	RepID      string         `json:"rep_id"`
	LastAccess int64          `json:"last_access"`
	Members    []snapshotPage `json:"members"`
}

type snapshotPage struct {
	ID        string `json:"id"`
	SigV      uint64 `json:"sig_v,omitempty"`
	SigWidth  int    `json:"sig_width,omitempty"`
	Source    string `json:"source,omitempty"`
	CrawlTime int64  `json:"crawl_time"`
}

type snapshotCounters struct {
	Pages      int `json:"pages"`
	Clusters   int `json:"clusters"`
	Duplicates int `json:"duplicates"`
	Admitted   int `json:"admitted"`
	Evicted    int `json:"evicted"`
	Merged     int `json:"merged"`
}

func (g *NearDuplicateGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	payload := snapshotPayload{
		Version:       1,
		Threshold:     g.threshold,
		Sources:       make(map[string]int, len(g.sources)),
		NextClusterID: g.nextCluster,
		Clusters:      make([]snapshotCluster, 0, len(g.clusters)),
		Counters: snapshotCounters{
			Clusters:   len(g.clusters),
			Duplicates: g.counts.Duplicates,
			Admitted:   g.counts.Admitted,
			Evicted:    g.counts.Evicted,
			Merged:     g.counts.Merged,
		},
	}
	for source, weight := range g.sources {
		payload.Sources[source] = weight
	}

	clusterIDs := make([]string, 0, len(g.clusters))
	for id := range g.clusters {
		clusterIDs = append(clusterIDs, id)
	}
	sort.Strings(clusterIDs)
	for _, id := range clusterIDs {
		cluster := g.clusters[id]
		snapshot := snapshotCluster{
			ID:         cluster.ID,
			RepID:      cluster.RepID,
			LastAccess: cluster.LastAccess.UnixNano(),
			Members:    make([]snapshotPage, 0, len(cluster.Members)),
		}
		for _, page := range cluster.Members {
			snapshot.Members = append(snapshot.Members, pageSnapshot(page))
			payload.Counters.Pages++
		}
		sort.Slice(snapshot.Members, func(i, j int) bool {
			return snapshot.Members[i].ID < snapshot.Members[j].ID
		})
		payload.Clusters = append(payload.Clusters, snapshot)
	}

	for _, page := range g.pages {
		if !page.Indexed {
			payload.Skipped = append(payload.Skipped, pageSnapshot(page))
		}
	}
	sort.Slice(payload.Skipped, func(i, j int) bool {
		return payload.Skipped[i].ID < payload.Skipped[j].ID
	})

	return json.Marshal(payload)
}

func pageSnapshot(page *pageRecord) snapshotPage {
	return snapshotPage{
		ID:        page.ID,
		SigV:      page.Sig.V,
		SigWidth:  page.Sig.Width,
		Source:    page.Source,
		CrawlTime: page.CrawlTime.UnixNano(),
	}
}

func (g *NearDuplicateGate) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != 1 || payload.Threshold < 0 || payload.Threshold > 64 || payload.NextClusterID == 0 {
		return ErrBadSnapshot
	}
	if len(payload.Sources) > g.cfg.MaxSources {
		return ErrBadSnapshot
	}
	for source, weight := range payload.Sources {
		if strings.TrimSpace(source) == "" || weight < 0 {
			return ErrBadSnapshot
		}
	}
	if len(payload.Clusters) > g.cfg.Capacity {
		return ErrBadSnapshot
	}
	if payload.Counters.Pages < 0 || payload.Counters.Clusters < 0 || payload.Counters.Duplicates < 0 ||
		payload.Counters.Admitted < 0 || payload.Counters.Evicted < 0 || payload.Counters.Merged < 0 {
		return ErrBadSnapshot
	}

	sources := make(map[string]int, len(payload.Sources))
	for source, weight := range payload.Sources {
		sources[source] = weight
	}
	clusters := make(map[string]*clusterRecord, len(payload.Clusters))
	pages := make(map[string]*pageRecord)
	indexed := 0
	for _, snapshot := range payload.Clusters {
		if snapshot.ID == "" || snapshot.RepID == "" || len(snapshot.Members) == 0 {
			return ErrBadSnapshot
		}
		if _, exists := clusters[snapshot.ID]; exists {
			return ErrBadSnapshot
		}
		cluster := &clusterRecord{
			ID:         snapshot.ID,
			Members:    make(map[string]*pageRecord, len(snapshot.Members)),
			RepID:      snapshot.RepID,
			LastAccess: time.Unix(0, snapshot.LastAccess),
		}
		for _, snapshotPage := range snapshot.Members {
			if snapshotPage.ID == "" || snapshotPage.SigWidth != 64 {
				return ErrBadSnapshot
			}
			if _, exists := pages[snapshotPage.ID]; exists {
				return ErrBadSnapshot
			}
			page := restorePage(snapshotPage, snapshot.ID, true)
			cluster.Members[page.ID] = page
			pages[page.ID] = page
			indexed++
		}
		if _, ok := cluster.Members[cluster.RepID]; !ok {
			return ErrBadSnapshot
		}
		clusters[cluster.ID] = cluster
	}
	for _, snapshotPage := range payload.Skipped {
		if snapshotPage.ID == "" || snapshotPage.SigWidth != 0 {
			return ErrBadSnapshot
		}
		if _, exists := pages[snapshotPage.ID]; exists {
			return ErrBadSnapshot
		}
		pages[snapshotPage.ID] = restorePage(snapshotPage, "", false)
	}
	if indexed != payload.Counters.Pages || len(clusters) != payload.Counters.Clusters {
		return ErrBadSnapshot
	}
	if payload.Counters.Admitted < len(clusters) {
		return ErrBadSnapshot
	}
	for clusterID := range clusters {
		if !validNextClusterID(clusterID, payload.NextClusterID) {
			return ErrBadSnapshot
		}
	}

	restored := &NearDuplicateGate{
		cfg:         g.cfg,
		now:         g.now,
		threshold:   payload.Threshold,
		sources:     sources,
		clusters:    clusters,
		pages:       pages,
		bandIndex:   make(map[bandKey]map[string]struct{}),
		nextCluster: payload.NextClusterID,
		counts: counters{
			Duplicates: payload.Counters.Duplicates,
			Admitted:   payload.Counters.Admitted,
			Evicted:    payload.Counters.Evicted,
			Merged:     payload.Counters.Merged,
		},
	}
	restored.rebuildBandsLocked()

	g.mu.Lock()
	g.threshold = restored.threshold
	g.cfg.Threshold = restored.threshold
	g.sources = restored.sources
	g.clusters = restored.clusters
	g.pages = restored.pages
	g.bandIndex = restored.bandIndex
	g.nextCluster = restored.nextCluster
	g.counts = restored.counts
	g.mu.Unlock()
	return nil
}

func restorePage(snapshot snapshotPage, clusterID string, indexed bool) *pageRecord {
	return &pageRecord{
		ID:        snapshot.ID,
		ClusterID: clusterID,
		Sig:       Sig{V: snapshot.SigV, Width: snapshot.SigWidth},
		Source:    snapshot.Source,
		CrawlTime: time.Unix(0, snapshot.CrawlTime),
		Indexed:   indexed,
	}
}

func validNextClusterID(clusterID string, next uint64) bool {
	const prefix = "cluster-"
	if !strings.HasPrefix(clusterID, prefix) || len(clusterID) == len(prefix) {
		return true
	}
	var value uint64
	for _, r := range clusterID[len(prefix):] {
		if r < '0' || r > '9' {
			return true
		}
		value = value*10 + uint64(r-'0')
	}
	return next > value
}
