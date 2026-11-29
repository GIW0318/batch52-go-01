package task

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	ErrInvalidTask    = errors.New("task requires id and url with a path")
	ErrTaskExists     = errors.New("task already opened")
	ErrTaskNotFound   = errors.New("task not found")
	ErrPathBusy       = errors.New("output path is already owned by another task")
	ErrTaskLimit      = errors.New("task capacity reached")
	ErrInvalidSize    = errors.New("file size is outside the allowed range")
	ErrInvalidSum     = errors.New("checksum must be hex of a supported algorithm")
	ErrInvalidParts   = errors.New("part count is invalid")
	ErrBadRange       = errors.New("range is malformed or outside the file")
	ErrRangeOverlap   = errors.New("range overlaps a committed range")
	ErrBadDigest      = errors.New("range digest is malformed for the active algorithm")
	ErrDigestConflict = errors.New("range already committed with another digest")
	ErrRangeLimit     = errors.New("range ledger capacity reached")
	ErrTaskState      = errors.New("task is not in the required state")
	ErrBadAlgo        = errors.New("unsupported checksum algorithm")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

const (
	defaultMaxTasks  = 1024
	defaultMaxRanges = 4096
	defaultMaxSize   = int64(1 << 40)

	snapshotMagic   = "download-resume-ledger"
	snapshotVersion = 1
)

// Range is an inclusive byte interval [Start, End] of one file.
type Range struct {
	Start int64
	End   int64
}

// Mirror is one download source and the digest algorithm it advertises.
type Mirror struct {
	URL  string
	Algo string
}

// TaskState is the lifecycle state of one download task.
type TaskState int

const (
	StateActive TaskState = iota
	StatePaused
	StateComplete
)

// Task is the public view of one download ledger.
type Task struct {
	ID      string
	Path    string
	URL     string
	Size    int64
	Sum     string
	Algo    string
	State   TaskState
	Bytes   int64
	Ranges  int
	Mirrors []Mirror
}

// Result is the outcome of verifying a task.
type Result struct {
	Complete bool
	Bytes    int64
	Missing  []Range
	Ranges   int
}

// Stats summarises the whole ledger.
type Stats struct {
	Tasks      int
	Active     int
	Paused     int
	Complete   int
	Ranges     int
	Bytes      int64
	Commits    int
	Duplicates int
	Conflicts  int
	Mirrors    int
}

// Config bounds the ledger. Zero values fall back to defaults.
type Config struct {
	MaxTasks  int
	MaxRanges int
	MaxSize   int64
}

// DownloadResumeLedger records committed byte ranges of resumable downloads.
type DownloadResumeLedger struct {
	mu sync.Mutex

	cfg   Config
	tasks map[string]*ledgerTask
	paths map[string]string

	commits    int
	duplicates int
	conflicts  int
}

type ledgerTask struct {
	id      string
	path    string
	url     string
	size    int64
	sum     string
	algo    string
	state   TaskState
	bytes   int64
	ranges  []rangeRecord
	mirrors []Mirror
}

type rangeRecord struct {
	start  int64
	end    int64
	digest string
	algo   string
}

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

type snapshotData struct {
	Tasks      []snapshotTask    `json:"tasks"`
	Paths      map[string]string `json:"paths"`
	Commits    int               `json:"commits"`
	Duplicates int               `json:"duplicates"`
	Conflicts  int               `json:"conflicts"`
}

type snapshotTask struct {
	ID      string          `json:"id"`
	Path    string          `json:"path"`
	URL     string          `json:"url"`
	Size    int64           `json:"size"`
	Sum     string          `json:"sum"`
	Algo    string          `json:"algo"`
	State   TaskState       `json:"state"`
	Bytes   int64           `json:"bytes"`
	Ranges  []snapshotRange `json:"ranges"`
	Mirrors []Mirror        `json:"mirrors"`
}

type snapshotRange struct {
	Start  int64  `json:"start"`
	End    int64  `json:"end"`
	Digest string `json:"digest"`
	Algo   string `json:"algo"`
}

func NewDownloadResumeLedger(cfg Config) *DownloadResumeLedger {
	return &DownloadResumeLedger{
		cfg:   normalizeConfig(cfg),
		tasks: make(map[string]*ledgerTask),
		paths: make(map[string]string),
	}
}

func normalizeConfig(cfg Config) Config {
	if cfg.MaxTasks <= 0 {
		cfg.MaxTasks = defaultMaxTasks
	}
	if cfg.MaxRanges <= 0 {
		cfg.MaxRanges = defaultMaxRanges
	}
	if cfg.MaxSize <= 0 {
		cfg.MaxSize = defaultMaxSize
	}
	return cfg
}

func (l *DownloadResumeLedger) ensureLocked() {
	l.cfg = normalizeConfig(l.cfg)
	if l.tasks == nil {
		l.tasks = make(map[string]*ledgerTask)
	}
	if l.paths == nil {
		l.paths = make(map[string]string)
	}
}

func (l *DownloadResumeLedger) Open(taskID, rawURL string, size int64, sum string) (Task, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()

	if strings.TrimSpace(taskID) == "" || strings.TrimSpace(rawURL) == "" {
		return Task{}, ErrInvalidTask
	}
	path, err := usableURLPath(rawURL)
	if err != nil {
		return Task{}, ErrInvalidTask
	}
	if size <= 0 || size > l.cfg.MaxSize {
		return Task{}, ErrInvalidSize
	}
	algo, err := algoFromSum(sum)
	if err != nil {
		return Task{}, ErrInvalidSum
	}

	if _, ok := l.tasks[taskID]; ok {
		return Task{}, ErrTaskExists
	}
	if owner, ok := l.paths[path]; ok {
		if _, exists := l.tasks[owner]; exists {
			return Task{}, ErrPathBusy
		}
		delete(l.paths, path)
	}
	if len(l.tasks) >= l.cfg.MaxTasks {
		return Task{}, ErrTaskLimit
	}

	t := &ledgerTask{
		id:      taskID,
		path:    path,
		url:     rawURL,
		size:    size,
		sum:     sum,
		algo:    algo,
		state:   StateActive,
		mirrors: []Mirror{{URL: rawURL, Algo: algo}},
	}
	l.tasks[taskID] = t
	l.paths[path] = taskID
	return t.view(), nil
}

func (l *DownloadResumeLedger) Plan(taskID string, parts int) ([]Range, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()

	t, ok := l.tasks[taskID]
	if !ok {
		return nil, ErrTaskNotFound
	}
	if parts < 0 {
		return nil, ErrInvalidParts
	}
	if t.state == StateComplete {
		return nil, ErrTaskState
	}
	if parts == 0 {
		t.ranges = nil
		t.bytes = 0
		return []Range{{Start: 0, End: t.size - 1}}, nil
	}
	if parts > l.cfg.MaxRanges {
		return nil, ErrRangeLimit
	}
	if int64(parts) > t.size {
		return nil, ErrInvalidParts
	}

	plan := make([]Range, 0, parts)
	width := t.size / int64(parts)
	remainder := t.size % int64(parts)
	var start int64
	for i := 0; i < parts; i++ {
		length := width
		if int64(i) < remainder {
			length++
		}
		plan = append(plan, Range{Start: start, End: start + length - 1})
		start += length
	}
	return plan, nil
}

func (l *DownloadResumeLedger) Commit(taskID string, r Range, digest string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()

	t, ok := l.tasks[taskID]
	if !ok {
		return ErrTaskNotFound
	}
	if r.Start < 0 || r.Start > r.End || r.End >= t.size {
		return ErrBadRange
	}
	if !validDigest(t.algo, digest) {
		return ErrBadDigest
	}
	for _, committed := range t.ranges {
		if committed.start == r.Start && committed.end == r.End {
			if strings.EqualFold(committed.digest, digest) {
				l.duplicates++
				return nil
			}
			l.conflicts++
			return ErrDigestConflict
		}
		if r.Start <= committed.end && r.End >= committed.start {
			return ErrRangeOverlap
		}
	}
	if len(t.ranges) >= l.cfg.MaxRanges {
		return ErrRangeLimit
	}

	record := rangeRecord{start: r.Start, end: r.End, digest: digest, algo: t.algo}
	index := sort.Search(len(t.ranges), func(i int) bool {
		return t.ranges[i].start > record.start
	})
	t.ranges = append(t.ranges, rangeRecord{})
	copy(t.ranges[index+1:], t.ranges[index:])
	t.ranges[index] = record
	t.bytes += r.End - r.Start + 1
	l.commits++
	return nil
}

func (l *DownloadResumeLedger) Missing(taskID string) ([]Range, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()

	t, ok := l.tasks[taskID]
	if !ok {
		return nil, ErrTaskNotFound
	}
	return missingRanges(t.size, t.ranges), nil
}

func (l *DownloadResumeLedger) SwitchMirror(taskID, rawURL string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()

	t, ok := l.tasks[taskID]
	if !ok {
		return ErrTaskNotFound
	}
	if strings.TrimSpace(rawURL) == "" {
		return ErrInvalidTask
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ErrInvalidTask
	}
	if _, err := pathFromParsedURL(parsed); err != nil {
		return ErrInvalidTask
	}
	algo, err := algoFromMirrorURL(parsed)
	if err != nil {
		return ErrBadAlgo
	}
	if declared, present, err := sizeFromMirrorURL(parsed); err != nil {
		return ErrInvalidSize
	} else if present && (declared <= 0 || declared > l.cfg.MaxSize || declared != t.size) {
		return ErrInvalidSize
	}
	t.mirrors = append(t.mirrors, Mirror{URL: rawURL, Algo: algo})
	t.url = rawURL
	t.algo = algo
	return nil
}

func (l *DownloadResumeLedger) Verify(taskID string) (Result, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()

	t, ok := l.tasks[taskID]
	if !ok {
		return Result{}, ErrTaskNotFound
	}
	missing := missingRanges(t.size, t.ranges)
	complete := len(missing) == 0 && t.bytes == t.size
	if complete && t.state != StateComplete {
		t.state = StateComplete
		if l.paths[t.path] == t.id {
			delete(l.paths, t.path)
		}
	}
	return Result{
		Complete: complete,
		Bytes:    t.bytes,
		Missing:  missing,
		Ranges:   len(t.ranges),
	}, nil
}

func (l *DownloadResumeLedger) Pause(taskID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()

	t, ok := l.tasks[taskID]
	if !ok {
		return ErrTaskNotFound
	}
	if t.state == StateComplete {
		return ErrTaskState
	}
	if t.state == StateActive {
		t.state = StatePaused
	}
	return nil
}

func (l *DownloadResumeLedger) Resume(taskID string) ([]Range, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()

	t, ok := l.tasks[taskID]
	if !ok {
		return nil, ErrTaskNotFound
	}
	if t.state != StatePaused {
		return nil, ErrTaskState
	}
	t.state = StateActive
	return missingRanges(t.size, t.ranges), nil
}

func (l *DownloadResumeLedger) Stats() Stats {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()

	stats := Stats{
		Tasks:      len(l.tasks),
		Commits:    l.commits,
		Duplicates: l.duplicates,
		Conflicts:  l.conflicts,
	}
	for _, t := range l.tasks {
		switch t.state {
		case StateActive:
			stats.Active++
		case StatePaused:
			stats.Paused++
		case StateComplete:
			stats.Complete++
		}
		stats.Ranges += len(t.ranges)
		stats.Bytes += t.bytes
		stats.Mirrors += len(t.mirrors)
	}
	return stats
}

func (l *DownloadResumeLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()

	data := snapshotData{
		Paths:      make(map[string]string, len(l.paths)),
		Commits:    l.commits,
		Duplicates: l.duplicates,
		Conflicts:  l.conflicts,
	}
	for path, id := range l.paths {
		data.Paths[path] = id
	}
	ids := make([]string, 0, len(l.tasks))
	for id := range l.tasks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	data.Tasks = make([]snapshotTask, 0, len(ids))
	for _, id := range ids {
		t := l.tasks[id]
		st := snapshotTask{
			ID:      t.id,
			Path:    t.path,
			URL:     t.url,
			Size:    t.size,
			Sum:     t.sum,
			Algo:    t.algo,
			State:   t.state,
			Bytes:   t.bytes,
			Ranges:  make([]snapshotRange, 0, len(t.ranges)),
			Mirrors: append([]Mirror(nil), t.mirrors...),
		}
		for _, r := range t.ranges {
			st.Ranges = append(st.Ranges, snapshotRange{
				Start:  r.start,
				End:    r.end,
				Digest: r.digest,
				Algo:   r.algo,
			})
		}
		data.Tasks = append(data.Tasks, st)
	}

	payload, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	checksum := sha256.Sum256(payload)
	return json.Marshal(snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Payload:  json.RawMessage(payload),
		Checksum: hex.EncodeToString(checksum[:]),
	})
}

func (l *DownloadResumeLedger) Restore(data []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	checksum := sha256.Sum256(envelope.Payload)
	expected := hex.EncodeToString(checksum[:])
	if len(envelope.Checksum) != len(expected) ||
		subtle.ConstantTimeCompare([]byte(envelope.Checksum), []byte(expected)) != 1 {
		return ErrBadSnapshot
	}

	var snapshot snapshotData
	if err := json.Unmarshal(envelope.Payload, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	tasks, paths, err := l.validateSnapshot(snapshot)
	if err != nil {
		return ErrBadSnapshot
	}

	l.tasks = tasks
	l.paths = paths
	l.commits = snapshot.Commits
	l.duplicates = snapshot.Duplicates
	l.conflicts = snapshot.Conflicts
	return nil
}

func (l *DownloadResumeLedger) validateSnapshot(data snapshotData) (map[string]*ledgerTask, map[string]string, error) {
	if len(data.Tasks) > l.cfg.MaxTasks || data.Commits < 0 || data.Duplicates < 0 || data.Conflicts < 0 {
		return nil, nil, ErrBadSnapshot
	}

	tasks := make(map[string]*ledgerTask, len(data.Tasks))
	paths := make(map[string]string)
	totalRanges := 0
	for _, st := range data.Tasks {
		if strings.TrimSpace(st.ID) == "" || st.Path == "" || st.URL == "" {
			return nil, nil, ErrBadSnapshot
		}
		if _, exists := tasks[st.ID]; exists {
			return nil, nil, ErrBadSnapshot
		}
		if _, err := algoFromSum(st.Sum); err != nil || st.Size <= 0 || st.Size > l.cfg.MaxSize || st.Bytes < 0 {
			return nil, nil, ErrBadSnapshot
		}
		if !validAlgo(st.Algo) || st.State < StateActive || st.State > StateComplete || len(st.Mirrors) == 0 {
			return nil, nil, ErrBadSnapshot
		}
		if st.Mirrors[len(st.Mirrors)-1].Algo != st.Algo || st.Mirrors[len(st.Mirrors)-1].URL != st.URL {
			return nil, nil, ErrBadSnapshot
		}
		for _, mirror := range st.Mirrors {
			if strings.TrimSpace(mirror.URL) == "" || !validAlgo(mirror.Algo) {
				return nil, nil, ErrBadSnapshot
			}
		}
		if len(st.Ranges) > l.cfg.MaxRanges {
			return nil, nil, ErrBadSnapshot
		}

		t := &ledgerTask{
			id:      st.ID,
			path:    st.Path,
			url:     st.URL,
			size:    st.Size,
			sum:     st.Sum,
			algo:    st.Algo,
			state:   st.State,
			mirrors: append([]Mirror(nil), st.Mirrors...),
		}
		previousEnd := int64(-1)
		var bytes int64
		for _, sr := range st.Ranges {
			if sr.Start < 0 || sr.Start > sr.End || sr.End >= st.Size || sr.Start <= previousEnd {
				return nil, nil, ErrBadSnapshot
			}
			if !validDigest(sr.Algo, sr.Digest) {
				return nil, nil, ErrBadSnapshot
			}
			previousEnd = sr.End
			t.ranges = append(t.ranges, rangeRecord{
				start:  sr.Start,
				end:    sr.End,
				digest: sr.Digest,
				algo:   sr.Algo,
			})
			bytes += sr.End - sr.Start + 1
		}
		if bytes != st.Bytes {
			return nil, nil, ErrBadSnapshot
		}
		t.bytes = bytes
		totalRanges += len(t.ranges)
		if st.State == StateComplete {
			if len(missingRanges(t.size, t.ranges)) != 0 || t.bytes != t.size {
				return nil, nil, ErrBadSnapshot
			}
		} else {
			if _, exists := paths[t.path]; exists {
				return nil, nil, ErrBadSnapshot
			}
			paths[t.path] = t.id
		}
		tasks[t.id] = t
	}
	if data.Commits < totalRanges {
		return nil, nil, ErrBadSnapshot
	}

	if len(data.Paths) != len(paths) {
		return nil, nil, ErrBadSnapshot
	}
	for path, id := range data.Paths {
		t, ok := tasks[id]
		if !ok || paths[path] != id || t.path != path || t.state == StateComplete {
			return nil, nil, ErrBadSnapshot
		}
	}
	return tasks, paths, nil
}

func (t *ledgerTask) view() Task {
	return Task{
		ID:      t.id,
		Path:    t.path,
		URL:     t.url,
		Size:    t.size,
		Sum:     t.sum,
		Algo:    t.algo,
		State:   t.state,
		Bytes:   t.bytes,
		Ranges:  len(t.ranges),
		Mirrors: append([]Mirror(nil), t.mirrors...),
	}
}

func missingRanges(size int64, ranges []rangeRecord) []Range {
	missing := make([]Range, 0)
	next := int64(0)
	for _, r := range ranges {
		if r.start > next {
			missing = append(missing, Range{Start: next, End: r.start - 1})
		}
		if r.end >= next {
			next = r.end + 1
		}
		if next >= size {
			return missing
		}
	}
	if next < size {
		missing = append(missing, Range{Start: next, End: size - 1})
	}
	return missing
}

func usableURLPath(rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	return pathFromParsedURL(parsed)
}

func pathFromParsedURL(parsed *url.URL) (string, error) {
	path := parsed.Path
	if strings.TrimSpace(path) == "" || strings.Trim(path, "/") == "" {
		return "", ErrInvalidTask
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return path, nil
}

func algoFromSum(sum string) (string, error) {
	var algo string
	switch len(sum) {
	case 64:
		algo = "sha256"
	case 32:
		algo = "md5"
	case 8:
		algo = "crc32"
	default:
		return "", ErrInvalidSum
	}
	if !isHex(sum) {
		return "", ErrInvalidSum
	}
	return algo, nil
}

func algoFromMirrorURL(parsed *url.URL) (string, error) {
	query := parsed.Query()
	algo := strings.ToLower(strings.TrimSpace(query.Get("algo")))
	if algo == "" {
		algo = strings.ToLower(strings.TrimSpace(query.Get("algorithm")))
	}
	if !validAlgo(algo) {
		return "", ErrBadAlgo
	}
	return algo, nil
}

func sizeFromMirrorURL(parsed *url.URL) (int64, bool, error) {
	query := parsed.Query()
	for _, key := range []string{
		"size", "length", "total", "total_size", "content-length",
		"content_length", "filesize", "file_size",
	} {
		values, present := query[key]
		if !present {
			continue
		}
		if len(values) != 1 {
			return 0, true, ErrInvalidSize
		}
		size, err := strconv.ParseInt(values[0], 10, 64)
		if err != nil {
			return 0, true, err
		}
		return size, true, nil
	}
	return 0, false, nil
}

func validAlgo(algo string) bool {
	switch algo {
	case "sha256", "md5", "crc32":
		return true
	default:
		return false
	}
}

func validDigest(algo, digest string) bool {
	length := 0
	switch algo {
	case "sha256":
		length = 64
	case "md5":
		length = 32
	case "crc32":
		length = 8
	default:
		return false
	}
	return len(digest) == length && isHex(digest)
}

func isHex(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}
