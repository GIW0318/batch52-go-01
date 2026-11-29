package task

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidPackage = errors.New("invalid document package")
	ErrPartLimit      = errors.New("part limit exceeded")
	ErrTotalBudget    = errors.New("package size budget exceeded")
	ErrPartNotFound   = errors.New("part not found")
	ErrStreamBudget   = errors.New("stream decompression budget exceeded")
	ErrUnknownBundle  = errors.New("unknown bundle")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// Grades reported by Grade from highest to lowest.
const (
	LevelNone   Level = "none"
	LevelLow    Level = "low"
	LevelMedium Level = "medium"
	LevelHigh   Level = "high"
)

// Signal codes produced by Scan.
const (
	SignalMacroPresent = "macro_present"
	SignalAutoExec     = "auto_exec"
	SignalShellCall    = "shell_call"
	SignalRemoteFetch  = "remote_fetch"
	SignalExternalRef  = "external_ref"
	SignalUnparsable   = "unparsable_stream"
)

// Edge kinds produced by Relations.
const (
	EdgeInternal = "internal"
	EdgeExternal = "external"
)

// Stream encodings supported by Decompress.
const (
	EncodingDeflate = "deflate"
	EncodingStored  = "stored"
)

// Limits bounds the work spent on one document. A zero value means that the
// corresponding budget is not limited.
type Limits struct {
	MaxParts       int
	MaxPartBytes   int64
	MaxTotalBytes  int64
	MaxStreamBytes int64
	MaxDocBytes    int64
}

// Part is one member of the document package.
type Part struct {
	Name string
	Size int64
	Kind string
}

// Bundle is the handle returned by Open for one analyzed document.
type Bundle struct {
	ID string
}

// Edge is one relationship of a part.
type Edge struct {
	From       string
	To         string
	Kind       string
	External   bool
	TargetMode string
}

// Stream is one extracted macro stream.
type Stream struct {
	Name     string
	Part     string
	Size     int64
	Encoding string
	Raw      []byte
}

// Entry is one auto execution entry point of a macro module.
type Entry struct {
	Name   string
	Module string
	Event  string
}

// Signal is one finding of the static scan.
type Signal struct {
	Code     string
	Severity Level
	Part     string
}

// Level is the overall risk level of a document.
type Level string

// Trace is the step by step justification of one signal.
type Trace struct {
	Code  string
	Steps []string
}

type OfficeMacroAnalyzer struct {
	mu      sync.RWMutex
	bundles map[string]*bundleState
}

type bundleState struct {
	id       string
	limits   Limits
	parts    []Part
	partData map[string][]byte
	edges    []Edge
	signals  []Signal
	scanned  bool
}

type relationshipDocument struct {
	Relationships []relationship `xml:"Relationship"`
}

type relationship struct {
	Type       string `xml:"Type,attr"`
	Target     string `xml:"Target,attr"`
	TargetMode string `xml:"TargetMode,attr"`
}

func NewOfficeMacroAnalyzer() *OfficeMacroAnalyzer {
	return &OfficeMacroAnalyzer{bundles: make(map[string]*bundleState)}
}

func (a *OfficeMacroAnalyzer) Open(doc []byte, limits Limits) (Bundle, error) {
	state, err := parsePackage(doc, limits)
	if err != nil {
		return Bundle{}, err
	}
	state.id = documentID(doc, limits)

	a.mu.Lock()
	if a.bundles == nil {
		a.bundles = make(map[string]*bundleState)
	}
	a.bundles[state.id] = state
	a.mu.Unlock()

	return Bundle{ID: state.id}, nil
}

func (a *OfficeMacroAnalyzer) Parts(bundle Bundle) ([]Part, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	state, ok := a.bundles[bundle.ID]
	if !ok || bundle.ID == "" {
		return nil, ErrUnknownBundle
	}
	parts := make([]Part, len(state.parts))
	copy(parts, state.parts)
	return parts, nil
}

func (a *OfficeMacroAnalyzer) Relations(bundle Bundle) ([]Edge, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	state, ok := a.bundles[bundle.ID]
	if !ok || bundle.ID == "" {
		return nil, ErrUnknownBundle
	}
	edges := make([]Edge, len(state.edges))
	copy(edges, state.edges)
	return edges, nil
}

func (a *OfficeMacroAnalyzer) Extract(bundle Bundle, name string) (Stream, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	state, ok := a.bundles[bundle.ID]
	if !ok || bundle.ID == "" {
		return Stream{}, ErrUnknownBundle
	}
	data, ok := state.partData[name]
	if !ok {
		return Stream{}, ErrPartNotFound
	}

	encoding := EncodingStored
	if isMacroPart(name) {
		encoding = EncodingDeflate
	}
	raw := append([]byte(nil), data...)
	return Stream{
		Name:     name,
		Part:     name,
		Size:     int64(len(raw)),
		Encoding: encoding,
		Raw:      raw,
	}, nil
}

func (a *OfficeMacroAnalyzer) Decompress(stream Stream) ([]byte, error) {
	switch {
	case strings.EqualFold(stream.Encoding, EncodingDeflate):
		return inflate(stream.Raw, 0)
	case strings.EqualFold(stream.Encoding, EncodingStored):
		return append([]byte(nil), stream.Raw...), nil
	default:
		return nil, fmt.Errorf("unsupported stream encoding %q", stream.Encoding)
	}
}

func (a *OfficeMacroAnalyzer) EntryPoints(module []byte) ([]Entry, error) {
	module = bytes.TrimPrefix(module, []byte{0xEF, 0xBB, 0xBF})
	moduleName := moduleNameOf(module)
	if !isDocumentModule(moduleName) {
		return []Entry{}, nil
	}

	entries := make([]Entry, 0)
	seen := make(map[string]bool)
	for _, match := range procedurePattern.FindAllSubmatch(module, -1) {
		name := string(match[1])
		event, ok := documentOpenEvent(name)
		if !ok {
			continue
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		entries = append(entries, Entry{Name: name, Module: moduleName, Event: event})
	}
	return entries, nil
}

func (a *OfficeMacroAnalyzer) Scan(bundle Bundle) ([]Signal, error) {
	if bundle.ID == "" {
		return nil, ErrUnknownBundle
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	state, ok := a.bundles[bundle.ID]
	if !ok {
		return nil, ErrUnknownBundle
	}
	if !state.scanned {
		state.signals = scanBundle(state)
		state.scanned = true
	}
	return cloneSignals(state.signals), nil
}

func (a *OfficeMacroAnalyzer) Grade(signals []Signal) (Level, error) {
	highest := LevelNone
	for _, signal := range signals {
		level := signal.Severity
		if level == "" {
			level = severityForCode(signal.Code)
		}
		switch level {
		case LevelNone:
			continue
		case LevelLow, LevelMedium, LevelHigh:
		default:
			return LevelNone, fmt.Errorf("unknown signal severity %q", level)
		}
		if severityRank(level) > severityRank(highest) {
			highest = level
		}
	}
	return highest, nil
}

func (a *OfficeMacroAnalyzer) Explain(signal string) (Trace, error) {
	code := strings.TrimSpace(signal)
	rule, ok := signalRules[code]
	if !ok {
		return Trace{}, fmt.Errorf("unknown signal %q", signal)
	}

	a.mu.Lock()
	for _, state := range a.bundles {
		if !state.scanned {
			state.signals = scanBundle(state)
			state.scanned = true
		}
	}
	partSet := make(map[string]bool)
	for _, state := range a.bundles {
		for _, finding := range state.signals {
			if finding.Code == code && finding.Part != "" {
				partSet[finding.Part] = true
			}
		}
	}
	a.mu.Unlock()

	steps := []string{"Rule " + code + ": " + rule}
	if len(partSet) == 0 {
		steps = append(steps, "No currently opened document reports this signal.")
	} else {
		parts := make([]string, 0, len(partSet))
		for part := range partSet {
			parts = append(parts, part)
		}
		sort.Strings(parts)
		steps = append(steps, "Matched part(s): "+strings.Join(parts, ", "))
	}
	steps = append(steps, "The document grade is the maximum severity among all distinct findings.")
	return Trace{Code: code, Steps: steps}, nil
}

func (a *OfficeMacroAnalyzer) Snapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	payload := snapshotPayload{Bundles: make([]snapshotBundle, 0, len(a.bundles))}
	ids := make([]string, 0, len(a.bundles))
	for id := range a.bundles {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		state := a.bundles[id]
		parts := make([]snapshotPart, 0, len(state.parts))
		for _, part := range state.parts {
			data := state.partData[part.Name]
			parts = append(parts, snapshotPart{Name: part.Name, Data: append([]byte(nil), data...)})
		}
		payload.Bundles = append(payload.Bundles, snapshotBundle{
			ID:      state.id,
			Limits:  state.limits,
			Parts:   parts,
			Signals: cloneSignals(state.signals),
			Scanned: state.scanned,
		})
	}

	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(rawPayload)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Payload:  rawPayload,
		Checksum: hex.EncodeToString(sum[:]),
	}
	return json.Marshal(envelope)
}

func (a *OfficeMacroAnalyzer) Restore(data []byte) error {
	decoded, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	a.mu.Lock()
	a.bundles = decoded
	a.mu.Unlock()
	return nil
}

const (
	snapshotMagic   = "gsb-office-macro-analyzer-snapshot"
	snapshotVersion = 1
)

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

type snapshotPayload struct {
	Bundles []snapshotBundle `json:"bundles"`
}

type snapshotBundle struct {
	ID      string         `json:"id"`
	Limits  Limits         `json:"limits"`
	Parts   []snapshotPart `json:"parts"`
	Signals []Signal       `json:"signals"`
	Scanned bool           `json:"scanned"`
}

type snapshotPart struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

func decodeSnapshot(data []byte) (map[string]*bundleState, error) {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return nil, ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if !strings.EqualFold(envelope.Checksum, hex.EncodeToString(sum[:])) {
		return nil, ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
		return nil, ErrBadSnapshot
	}

	states := make(map[string]*bundleState, len(payload.Bundles))
	for _, saved := range payload.Bundles {
		if saved.ID == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := states[saved.ID]; exists {
			return nil, ErrBadSnapshot
		}

		state := &bundleState{
			id:       saved.ID,
			limits:   saved.Limits,
			partData: make(map[string][]byte, len(saved.Parts)),
			signals:  cloneSignals(saved.Signals),
			scanned:  saved.Scanned,
		}
		for _, savedPart := range saved.Parts {
			if savedPart.Name == "" || strings.HasSuffix(savedPart.Name, "/") {
				return nil, ErrBadSnapshot
			}
			if _, exists := state.partData[savedPart.Name]; exists {
				return nil, ErrBadSnapshot
			}
			content := append([]byte(nil), savedPart.Data...)
			state.partData[savedPart.Name] = content
			state.parts = append(state.parts, Part{
				Name: savedPart.Name,
				Size: int64(len(content)),
				Kind: partKind(savedPart.Name),
			})
		}
		sort.Slice(state.parts, func(i, j int) bool { return state.parts[i].Name < state.parts[j].Name })
		if _, ok := state.partData["[Content_Types].xml"]; !ok {
			return nil, ErrBadSnapshot
		}
		if _, ok := state.partData["_rels/.rels"]; !ok {
			return nil, ErrBadSnapshot
		}
		edges, err := parseRelations(state.partData)
		if err != nil {
			return nil, ErrBadSnapshot
		}
		state.edges = edges
		if state.scanned {
			state.signals = normalizeSignals(state.signals)
		}
		states[saved.ID] = state
	}
	return states, nil
}

func parsePackage(doc []byte, limits Limits) (*bundleState, error) {
	reader, err := zip.NewReader(bytes.NewReader(doc), int64(len(doc)))
	if err != nil {
		return nil, ErrInvalidPackage
	}

	files := make([]*zip.File, 0, len(reader.File))
	seen := make(map[string]bool, len(reader.File))
	for _, file := range reader.File {
		if strings.HasSuffix(file.Name, "/") {
			continue
		}
		if file.Name == "" || seen[file.Name] {
			return nil, ErrInvalidPackage
		}
		seen[file.Name] = true
		files = append(files, file)
	}
	if limits.MaxParts > 0 && len(files) > limits.MaxParts {
		return nil, ErrPartLimit
	}
	if !seen["[Content_Types].xml"] || !seen["_rels/.rels"] {
		return nil, ErrInvalidPackage
	}

	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	state := &bundleState{
		limits:   limits,
		partData: make(map[string][]byte, len(files)),
	}
	var total int64
	for _, file := range files {
		if limits.MaxPartBytes > 0 && file.UncompressedSize64 > uint64(limits.MaxPartBytes) {
			return nil, ErrPartLimit
		}
		if limits.MaxTotalBytes > 0 && file.UncompressedSize64 > uint64(limits.MaxTotalBytes) {
			return nil, ErrTotalBudget
		}

		rc, err := file.Open()
		if err != nil {
			return nil, ErrInvalidPackage
		}
		content, readErr := readAllLimited(rc, limits.MaxPartBytes)
		closeErr := rc.Close()
		if errors.Is(readErr, ErrPartLimit) {
			return nil, ErrPartLimit
		}
		if readErr != nil || closeErr != nil {
			return nil, ErrInvalidPackage
		}
		if limits.MaxPartBytes > 0 && int64(len(content)) > limits.MaxPartBytes {
			return nil, ErrPartLimit
		}
		if limits.MaxTotalBytes > 0 {
			if total > limits.MaxTotalBytes || int64(len(content)) > limits.MaxTotalBytes-total {
				return nil, ErrTotalBudget
			}
		}
		total += int64(len(content))
		state.partData[file.Name] = content
		state.parts = append(state.parts, Part{
			Name: file.Name,
			Size: int64(len(content)),
			Kind: partKind(file.Name),
		})
	}

	edges, err := parseRelations(state.partData)
	if err != nil {
		return nil, ErrInvalidPackage
	}
	state.edges = edges
	return state, nil
}

func readAllLimited(reader io.Reader, max int64) ([]byte, error) {
	if max <= 0 || max == math.MaxInt64 {
		return io.ReadAll(reader)
	}
	content, err := io.ReadAll(io.LimitReader(reader, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(content)) > max {
		return nil, ErrPartLimit
	}
	return content, nil
}

func parseRelations(parts map[string][]byte) ([]Edge, error) {
	names := make([]string, 0, len(parts))
	for name := range parts {
		if _, ok := relationshipSource(name); ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	edges := make([]Edge, 0)
	for _, name := range names {
		source, _ := relationshipSource(name)
		content := bytes.TrimPrefix(parts[name], []byte{0xEF, 0xBB, 0xBF})
		var rels relationshipDocument
		if err := xml.Unmarshal(content, &rels); err != nil {
			return nil, ErrInvalidPackage
		}
		for _, rel := range rels.Relationships {
			external := isExternalTarget(rel.TargetMode, rel.Target)
			target := rel.Target
			if !external {
				target = resolveInternalTarget(source, target)
			}
			edges = append(edges, Edge{
				From:       source,
				To:         target,
				Kind:       relationshipKind(rel.Type),
				External:   external,
				TargetMode: rel.TargetMode,
			})
		}
	}
	sort.Slice(edges, func(i, j int) bool {
		left, right := edges[i], edges[j]
		if left.From != right.From {
			return left.From < right.From
		}
		if left.To != right.To {
			return left.To < right.To
		}
		if left.Kind != right.Kind {
			return left.Kind < right.Kind
		}
		if left.TargetMode != right.TargetMode {
			return left.TargetMode < right.TargetMode
		}
		return !left.External && right.External
	})
	return edges, nil
}

func relationshipSource(name string) (string, bool) {
	slash := strings.LastIndex(name, "/")
	dir, base := "", name
	if slash >= 0 {
		dir, base = name[:slash], name[slash+1:]
	}
	if path.Base(dir) != "_rels" || !strings.HasSuffix(base, ".rels") {
		return "", false
	}
	stem := strings.TrimSuffix(base, ".rels")
	if stem == "" {
		return "", true
	}
	parent := path.Dir(dir)
	if parent == "." {
		return path.Clean(stem), true
	}
	return path.Clean(parent + "/" + stem), true
}

func isExternalTarget(mode, target string) bool {
	if strings.EqualFold(strings.TrimSpace(mode), "External") {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(target))
	for _, prefix := range []string{"http://", "https://", "ftp://", "ftps://", "file://", "mailto:", "//", `\\`} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	if len(target) >= 3 && ((target[0] >= 'A' && target[0] <= 'Z') || (target[0] >= 'a' && target[0] <= 'z')) && target[1] == ':' && (target[2] == '\\' || target[2] == '/') {
		return true
	}
	return false
}

func resolveInternalTarget(source, target string) string {
	if target == "" {
		return ""
	}
	value := strings.ReplaceAll(target, "\\", "/")
	suffix := ""
	if index := strings.IndexAny(value, "?#"); index >= 0 {
		suffix = value[index:]
		value = value[:index]
	}
	if strings.HasPrefix(value, "/") {
		value = strings.TrimLeft(value, "/")
	} else {
		dir := "."
		if source != "" {
			dir = path.Dir(source)
		}
		value = path.Join(dir, value)
	}
	value = path.Clean(value)
	if value == "." {
		value = ""
	}
	return value + suffix
}

func relationshipKind(relationshipType string) string {
	value := strings.TrimRight(strings.TrimSpace(relationshipType), "/")
	if index := strings.IndexAny(value, "?#"); index >= 0 {
		value = value[:index]
	}
	if index := strings.LastIndex(value, "/"); index >= 0 {
		value = value[index+1:]
	}
	if index := strings.LastIndex(value, ":"); index >= 0 {
		value = value[index+1:]
	}
	return value
}

func partKind(name string) string {
	lower := strings.ToLower(name)
	if lower == "[content_types].xml" {
		return "content_types"
	}
	if strings.HasSuffix(lower, ".rels") {
		return "relationships"
	}
	if isMacroPart(name) {
		return "macro"
	}
	extension := strings.TrimPrefix(path.Ext(lower), ".")
	if extension != "" {
		return extension
	}
	return "unknown"
}

func isMacroPart(name string) bool {
	base := path.Base(strings.ReplaceAll(name, "\\", "/"))
	return strings.EqualFold(base, "vbaProject.bin")
}

func inflate(payload []byte, max int64) ([]byte, error) {
	content, _, err := inflateWithUsage(payload, max)
	return content, err
}

func inflateWithUsage(payload []byte, max int64) ([]byte, int64, error) {
	reader := flate.NewReader(bytes.NewReader(payload))
	defer reader.Close()

	if max <= 0 || max == math.MaxInt64 {
		content, err := io.ReadAll(reader)
		return content, int64(len(content)), err
	}
	content, err := io.ReadAll(io.LimitReader(reader, max+1))
	if err != nil {
		return nil, int64(len(content)), err
	}
	if int64(len(content)) > max {
		return nil, int64(len(content)), ErrStreamBudget
	}
	return content, int64(len(content)), nil
}

var (
	moduleNamePattern = regexp.MustCompile(`(?im)^\s*Attribute\s+VB_Name\s*=\s*"([^"]+)"`)
	procedurePattern  = regexp.MustCompile(`(?im)^\s*(?:(?:Public|Private|Friend|Static)\s+)*(?:Sub|Function)\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	shellPattern      = regexp.MustCompile(`(?i)\bShell\s*(?:\(|")`)
	remotePatterns    = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bURLDownloadTo(?:File|CacheFile)[AW]?\b`),
		regexp.MustCompile(`(?i)\b(?:MSXML2\.)?(?:Server)?XMLHTTP(?:\d+)?(?:\.\d+)?\b`),
		regexp.MustCompile(`(?i)\bWinHttp(?:\.WinHttpRequest)?(?:\d+)?(?:\.\d+)?\b`),
		regexp.MustCompile(`(?i)\bWinHttpRequest(?:\d+)?(?:\.\d+)?\b`),
		regexp.MustCompile(`(?i)\b(?:InternetOpenUrl|InternetReadFile)[AW]?\b`),
		regexp.MustCompile(`(?i)\b(?:DownloadFile|DownloadString|DownloadData)\s*\(`),
		regexp.MustCompile(`(?i)\b(?:Invoke-WebRequest|Invoke-RestMethod|Start-BitsTransfer)\b`),
	}
)

func moduleNameOf(module []byte) string {
	if match := moduleNamePattern.FindSubmatch(module); len(match) > 1 {
		return strings.TrimSpace(string(match[1]))
	}
	return ""
}

func isDocumentModule(module string) bool {
	lower := strings.ToLower(strings.TrimSpace(module))
	switch lower {
	case "thisdocument", "thisworkbook", "thispresentation", "document", "workbook", "presentation":
		return true
	}
	if strings.HasPrefix(lower, "thisdocument") || strings.HasPrefix(lower, "thisworkbook") || strings.HasPrefix(lower, "thispresentation") {
		return true
	}
	for _, prefix := range []string{"sheet", "worksheet", "chart", "slide"} {
		if strings.HasPrefix(lower, prefix) && len(lower) > len(prefix) {
			return onlyDigits(lower[len(prefix):])
		}
	}
	return false
}

func onlyDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func documentOpenEvent(procedure string) (string, bool) {
	switch strings.ToLower(procedure) {
	case "autoopen", "auto_open", "autoexec", "auto_exec",
		"document_open", "documentopen", "workbook_open", "workbookopen",
		"presentation_open", "presentationopen":
		return "document_open", true
	default:
		return "", false
	}
}

func scanBundle(state *bundleState) []Signal {
	signals := make([]Signal, 0)
	seen := make(map[string]bool)
	add := func(code string, severity Level, part string) {
		key := code + "\x00" + part
		if seen[key] {
			return
		}
		seen[key] = true
		signals = append(signals, Signal{Code: code, Severity: severity, Part: part})
	}

	for _, edge := range state.edges {
		if edge.External {
			part := edge.From
			if part == "" {
				part = "_rels/.rels"
			}
			add(SignalExternalRef, LevelLow, part)
		}
	}

	var documentBytesRead int64
	for _, part := range state.parts {
		if !isMacroPart(part.Name) {
			continue
		}
		add(SignalMacroPresent, LevelMedium, part.Name)

		raw := state.partData[part.Name]
		limit, docLimited := streamLimit(state.limits, documentBytesRead)
		if docLimited && limit <= 0 {
			add(SignalUnparsable, LevelMedium, part.Name)
			continue
		}
		source, used, err := inflateWithUsage(raw, limit)
		if err != nil {
			add(SignalUnparsable, LevelMedium, part.Name)
			if state.limits.MaxDocBytes > 0 {
				documentBytesRead += used
				if documentBytesRead > state.limits.MaxDocBytes {
					documentBytesRead = state.limits.MaxDocBytes
				}
			}
			continue
		}
		documentBytesRead += used

		entries, _ := NewOfficeMacroAnalyzer().EntryPoints(source)
		if len(entries) > 0 {
			add(SignalAutoExec, LevelHigh, part.Name)
		}
		if shellPattern.Match(source) {
			add(SignalShellCall, LevelHigh, part.Name)
		}
		for _, pattern := range remotePatterns {
			if pattern.Match(source) {
				add(SignalRemoteFetch, LevelHigh, part.Name)
				break
			}
		}
	}
	return normalizeSignals(signals)
}

func streamLimit(limits Limits, used int64) (int64, bool) {
	limit := limits.MaxStreamBytes
	if limit < 0 {
		limit = 0
	}
	if limits.MaxDocBytes > 0 {
		remaining := limits.MaxDocBytes - used
		if remaining < 0 {
			remaining = 0
		}
		if remaining == 0 {
			return 0, true
		}
		if limit == 0 || remaining <= limit {
			return remaining, true
		}
	}
	return limit, false
}

func normalizeSignals(signals []Signal) []Signal {
	result := cloneSignals(signals)
	sort.Slice(result, func(i, j int) bool {
		if result[i].Part != result[j].Part {
			return result[i].Part < result[j].Part
		}
		if result[i].Code != result[j].Code {
			return result[i].Code < result[j].Code
		}
		return severityRank(result[i].Severity) > severityRank(result[j].Severity)
	})
	return result
}

func cloneSignals(signals []Signal) []Signal {
	if signals == nil {
		return nil
	}
	result := make([]Signal, len(signals))
	copy(result, signals)
	return result
}

func severityRank(level Level) int {
	switch level {
	case LevelHigh:
		return 3
	case LevelMedium:
		return 2
	case LevelLow:
		return 1
	default:
		return 0
	}
}

func severityForCode(code string) Level {
	switch code {
	case SignalAutoExec, SignalShellCall, SignalRemoteFetch:
		return LevelHigh
	case SignalMacroPresent, SignalUnparsable:
		return LevelMedium
	case SignalExternalRef:
		return LevelLow
	default:
		return LevelNone
	}
}

var signalRules = map[string]string{
	SignalMacroPresent: "the package contains a VBA macro stream (vbaProject.bin).",
	SignalAutoExec:     "a procedure in a document module is bound to a document-open event (AutoOpen, Auto_Open, Workbook_Open, or Document_Open).",
	SignalShellCall:    "the decompressed VBA source invokes the Shell function.",
	SignalRemoteFetch:  "the decompressed VBA source invokes a remote download API such as URLDownloadToFile, XMLHTTP, or WinHttp.",
	SignalExternalRef:  "a relationship targets an external resource; the reference is recorded but does not stop analysis of the remaining parts.",
	SignalUnparsable:   "a macro stream could not be decompressed safely or exceeded the per-stream/document decompression budget.",
}

func documentID(doc []byte, limits Limits) string {
	hash := sha256.New()
	_, _ = hash.Write(doc)
	_, _ = fmt.Fprintf(hash, "\x00%d\x00%d\x00%d\x00%d\x00%d",
		limits.MaxParts,
		limits.MaxPartBytes,
		limits.MaxTotalBytes,
		limits.MaxStreamBytes,
		limits.MaxDocBytes,
	)
	return hex.EncodeToString(hash.Sum(nil))
}
