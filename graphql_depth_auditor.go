package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"
)

var (
	ErrInvalidQuery     = errors.New("invalid graphql query")
	ErrMissingVariable  = errors.New("missing variable value")
	ErrFragmentCycle    = errors.New("fragment cycle")
	ErrBudgetExceeded   = errors.New("depth or cost budget exceeded")
	ErrQueryTooLarge    = errors.New("query text exceeds limit")
	ErrTooManyFragments = errors.New("fragment count exceeds limit")
	ErrInvalidLimits    = errors.New("invalid limits")
	ErrInvalidFieldSpec = errors.New("invalid field spec")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Verdict reasons.
const (
	ReasonOK      = "ok"
	ReasonDepth   = "depth"
	ReasonCost    = "cost"
	ReasonFields  = "fields"
	ReasonAliases = "aliases"
)

// Finding kinds reported by Explain.
const (
	FindingField = "field"
)

const (
	maxCacheEntries = 256
	snapshotVersion = 1
	errKindBudget   = "budget"
)

// Limits is the static audit budget of one gateway.
type Limits struct {
	MaxDepth      int
	MaxCost       int
	MaxFields     int
	MaxAliases    int
	MaxFragments  int
	MaxQueryBytes int
}

// FieldSpec declares the weight and list behaviour of one selection path.
type FieldSpec struct {
	Path     string
	Weight   int
	List     bool
	PageSize int
}

// Cost is the accumulated complexity of one document.
type Cost struct {
	Total   int
	Path    string
	Fields  int
	Aliases int
}

// Verdict is the audit outcome of one query.
type Verdict struct {
	Allowed bool
	Depth   int
	Cost    int
	Path    string
	Reason  string
	Cached  bool
}

// Finding is one explainable contribution to the audit budget.
type Finding struct {
	Path   string
	Kind   string
	Weight int
	Detail string
}

// CacheStats reports the audit cache counters.
type CacheStats struct {
	Entries int
	Hits    int
	Misses  int
}

// Document is one parsed and validated query together with its variables.
type Document struct {
	query     string
	vars      map[string]any
	operation *operation
	fragments map[string]*fragmentDef
}

// GraphqlDepthAuditor enforces depth and complexity budgets on GraphQL text.
type GraphqlDepthAuditor struct {
	mu     sync.Mutex
	limits Limits
	fields map[string]FieldSpec
	cache  map[string]auditCacheEntry
	order  []string
	hits   int
	misses int
}

type auditCacheEntry struct {
	Verdict Verdict `json:"verdict"`
	ErrKind string  `json:"err_kind,omitempty"`
}

type snapshotPayload struct {
	Version int                        `json:"version"`
	Limits  Limits                     `json:"limits"`
	Fields  map[string]FieldSpec       `json:"fields"`
	Cache   map[string]auditCacheEntry `json:"cache"`
	Order   []string                   `json:"order"`
	Hits    int                        `json:"hits"`
	Misses  int                        `json:"misses"`
}

type selectionKind uint8

const (
	selectionField selectionKind = iota
	selectionInlineFragment
	selectionFragmentSpread
)

type selection struct {
	kind       selectionKind
	name       string
	alias      string
	args       map[string]any
	selections []selection
	typeCond   string
}

type variableDefinition struct {
	name         string
	typeName     string
	hasDefault   bool
	defaultValue any
}

type operation struct {
	kind       string
	name       string
	variables  []variableDefinition
	selections []selection
}

type fragmentDef struct {
	name       string
	typeCond   string
	selections []selection
}

type variableRef struct {
	name string
}

// NewGraphqlDepthAuditor validates the limits and returns an empty auditor.
func NewGraphqlDepthAuditor(limits Limits) (*GraphqlDepthAuditor, error) {
	if err := validateLimits(limits); err != nil {
		return nil, err
	}
	return &GraphqlDepthAuditor{
		limits: limits,
		fields: make(map[string]FieldSpec),
		cache:  make(map[string]auditCacheEntry),
	}, nil
}

// DefineField registers the weight and list behaviour of one selection path.
func (a *GraphqlDepthAuditor) DefineField(spec FieldSpec) error {
	spec, err := normalizeFieldSpec(spec)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.fields[spec.Path] = spec
	a.clearCacheLocked()
	return nil
}

// SetLimits replaces the audit budget.
func (a *GraphqlDepthAuditor) SetLimits(limits Limits) error {
	if err := validateLimits(limits); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.limits = limits
	a.clearCacheLocked()
	return nil
}

// Parse validates one query and resolves its variables.
func (a *GraphqlDepthAuditor) Parse(query string, vars map[string]any) (Document, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.parseLocked(query, vars)
}

// Depth returns the deepest selection nesting of one parsed document.
func (a *GraphqlDepthAuditor) Depth(doc Document) (int, error) {
	depth, _, err := measureDepth(doc)
	return depth, err
}

// Complexity accumulates the weighted cost of one parsed document.
func (a *GraphqlDepthAuditor) Complexity(doc Document, limits Limits) (Cost, error) {
	if err := validateLimits(limits); err != nil {
		return Cost{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	cost, _, err := complexityDocument(doc, a.fields, limits)
	return cost, err
}

// Audit parses, measures and caches the verdict of one query.
func (a *GraphqlDepthAuditor) Audit(query string, vars map[string]any) (Verdict, error) {
	key, err := cacheKey(query, vars)
	if err != nil {
		return Verdict{}, err
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if entry, ok := a.cache[key]; ok {
		a.hits++
		a.touchCacheLocked(key)
		verdict := entry.Verdict
		verdict.Cached = true
		return verdict, entry.err()
	}
	a.misses++

	doc, err := a.parseLocked(query, vars)
	if err != nil {
		return Verdict{}, err
	}
	depth, depthPath, err := measureDepth(doc)
	if err != nil {
		return Verdict{}, err
	}
	cost, violation, err := complexityDocument(doc, a.fields, a.limits)
	if err != nil && violation == "" {
		return Verdict{}, err
	}

	path := cost.Path
	if path == "" {
		path = depthPath
	}
	verdict := Verdict{
		Allowed: true,
		Depth:   depth,
		Cost:    cost.Total,
		Path:    path,
		Reason:  ReasonOK,
	}
	var auditErr error
	switch {
	case depth > a.limits.MaxDepth:
		verdict.Allowed = false
		verdict.Reason = ReasonDepth
		verdict.Path = depthPath
	case violation == ReasonFields:
		verdict.Allowed = false
		verdict.Reason = ReasonFields
	case violation == ReasonAliases:
		verdict.Allowed = false
		verdict.Reason = ReasonAliases
	case cost.Total > a.limits.MaxCost:
		verdict.Allowed = false
		verdict.Reason = ReasonCost
	}
	if !verdict.Allowed {
		auditErr = ErrBudgetExceeded
		entry := auditCacheEntry{Verdict: verdict, ErrKind: errKindBudget}
		a.putCacheLocked(key, entry)
		return verdict, auditErr
	}

	a.putCacheLocked(key, auditCacheEntry{Verdict: verdict})
	return verdict, nil
}

// Explain lists the weighted field contributions of one query.
func (a *GraphqlDepthAuditor) Explain(query string) ([]Finding, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	doc, err := a.parseLocked(query, nil)
	if err != nil {
		return nil, err
	}
	findings := make([]Finding, 0)
	stack := make(map[string]bool)
	if doc.operation != nil {
		if err := explainSelections(doc.operation.selections, nil, doc.fragments, a.fields, stack, &findings); err != nil {
			return nil, err
		}
	}
	return findings, nil
}

// Stats reports the audit cache counters.
func (a *GraphqlDepthAuditor) Stats() (CacheStats, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return CacheStats{Entries: len(a.cache), Hits: a.hits, Misses: a.misses}, nil
}

// Snapshot serializes the limits, field table and cache.
func (a *GraphqlDepthAuditor) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	order := a.normalizedOrderLocked()
	payload := snapshotPayload{
		Version: snapshotVersion,
		Limits:  a.limits,
		Fields:  a.fields,
		Cache:   a.cache,
		Order:   order,
		Hits:    a.hits,
		Misses:  a.misses,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

// Restore replaces the auditor state from a snapshot payload.
func (a *GraphqlDepthAuditor) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if payload.Version != snapshotVersion {
		return fmt.Errorf("%w: unsupported version %d", ErrBadSnapshot, payload.Version)
	}
	if err := validateLimits(payload.Limits); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if payload.Hits < 0 || payload.Misses < 0 {
		return fmt.Errorf("%w: negative cache counters", ErrBadSnapshot)
	}

	fields := make(map[string]FieldSpec, len(payload.Fields))
	for path, spec := range payload.Fields {
		normalized, err := normalizeFieldSpec(spec)
		if err != nil || normalized.Path != path {
			return fmt.Errorf("%w: invalid field specification for %q", ErrBadSnapshot, path)
		}
		fields[path] = normalized
	}

	cache := make(map[string]auditCacheEntry, len(payload.Cache))
	for key, entry := range payload.Cache {
		if key == "" || !validCacheEntry(entry) {
			return fmt.Errorf("%w: invalid cache entry", ErrBadSnapshot)
		}
		entry.Verdict.Cached = false
		cache[key] = entry
	}

	order := make([]string, 0, len(cache))
	seen := make(map[string]bool, len(cache))
	for _, key := range payload.Order {
		if _, ok := cache[key]; ok && !seen[key] {
			seen[key] = true
			order = append(order, key)
		}
	}
	missing := make([]string, 0)
	for key := range cache {
		if !seen[key] {
			missing = append(missing, key)
		}
	}
	sort.Strings(missing)
	order = append(order, missing...)
	if len(cache) > maxCacheEntries {
		drop := len(cache) - maxCacheEntries
		for _, key := range order[:drop] {
			delete(cache, key)
		}
		order = append([]string(nil), order[drop:]...)
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.limits = payload.Limits
	a.fields = fields
	a.cache = cache
	a.order = order
	a.hits = payload.Hits
	a.misses = payload.Misses
	return nil
}

// Reset drops the audit cache while keeping limits and field declarations.
func (a *GraphqlDepthAuditor) Reset() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cache = make(map[string]auditCacheEntry)
	a.order = nil
	a.hits = 0
	a.misses = 0
	return nil
}

func validateLimits(limits Limits) error {
	if limits.MaxDepth <= 0 ||
		limits.MaxCost <= 0 ||
		limits.MaxFields <= 0 ||
		limits.MaxAliases <= 0 ||
		limits.MaxFragments <= 0 ||
		limits.MaxQueryBytes <= 0 {
		return ErrInvalidLimits
	}
	return nil
}

func normalizeFieldSpec(spec FieldSpec) (FieldSpec, error) {
	spec.Path = strings.TrimSpace(spec.Path)
	if spec.Path == "" || spec.Weight <= 0 || (spec.List && spec.PageSize <= 0) {
		return FieldSpec{}, ErrInvalidFieldSpec
	}
	return spec, nil
}

func (a *GraphqlDepthAuditor) parseLocked(query string, vars map[string]any) (Document, error) {
	if len(query) > a.limits.MaxQueryBytes {
		return Document{}, ErrQueryTooLarge
	}
	return parseDocumentText(query, vars, a.limits.MaxFragments)
}

func (a *GraphqlDepthAuditor) clearCacheLocked() {
	a.cache = make(map[string]auditCacheEntry)
	a.order = nil
}

func (a *GraphqlDepthAuditor) touchCacheLocked(key string) {
	for i, existing := range a.order {
		if existing == key {
			copy(a.order[i:], a.order[i+1:])
			a.order = a.order[:len(a.order)-1]
			break
		}
	}
	a.order = append(a.order, key)
}

func (a *GraphqlDepthAuditor) putCacheLocked(key string, entry auditCacheEntry) {
	if _, exists := a.cache[key]; exists {
		a.cache[key] = entry
		a.touchCacheLocked(key)
		return
	}
	a.cache[key] = entry
	a.order = append(a.order, key)
	if len(a.cache) <= maxCacheEntries {
		return
	}
	oldest := a.order[0]
	a.order = a.order[1:]
	delete(a.cache, oldest)
}

func (a *GraphqlDepthAuditor) normalizedOrderLocked() []string {
	order := make([]string, 0, len(a.cache))
	seen := make(map[string]bool, len(a.cache))
	for _, key := range a.order {
		if _, ok := a.cache[key]; ok && !seen[key] {
			seen[key] = true
			order = append(order, key)
		}
	}
	missing := make([]string, 0)
	for key := range a.cache {
		if !seen[key] {
			missing = append(missing, key)
		}
	}
	sort.Strings(missing)
	return append(order, missing...)
}

func validCacheEntry(entry auditCacheEntry) bool {
	v := entry.Verdict
	if v.Depth < 0 || v.Cost < 0 {
		return false
	}
	switch entry.ErrKind {
	case "":
		return v.Allowed && v.Reason == ReasonOK
	case errKindBudget:
		if v.Allowed {
			return false
		}
		switch v.Reason {
		case ReasonDepth, ReasonCost, ReasonFields, ReasonAliases:
			return true
		default:
			return false
		}
	default:
		return false
	}
}

func (entry auditCacheEntry) err() error {
	if entry.ErrKind == errKindBudget {
		return ErrBudgetExceeded
	}
	return nil
}

func cacheKey(query string, vars map[string]any) (string, error) {
	var canonical []byte
	var err error
	if len(vars) == 0 {
		canonical = []byte("{}")
	} else {
		canonical, err = json.Marshal(vars)
		if err != nil {
			return "", fmt.Errorf("%w: invalid variable values", ErrInvalidQuery)
		}
	}
	h := sha256.New()
	_, _ = h.Write([]byte(query))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(canonical)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// GraphQL lexer.

type tokenKind uint8

const (
	tokenEOF tokenKind = iota
	tokenName
	tokenInt
	tokenFloat
	tokenString
	tokenPunct
	tokenSpread
)

type lexToken struct {
	kind  tokenKind
	text  string
	value any
}

func lexQuery(source string) ([]lexToken, error) {
	tokens := make([]lexToken, 0, len(source)/3)
	i := 0
	if strings.HasPrefix(source, "\ufeff") {
		i += len("\ufeff")
	}
	for {
		for i < len(source) {
			switch source[i] {
			case ' ', '\t', '\n', '\r', ',':
				i++
				continue
			case '#':
				for i < len(source) && source[i] != '\n' && source[i] != '\r' {
					i++
				}
				continue
			default:
				if strings.HasPrefix(source[i:], "\ufeff") {
					i += len("\ufeff")
					continue
				}
			}
			break
		}
		if i >= len(source) {
			tokens = append(tokens, lexToken{kind: tokenEOF})
			return tokens, nil
		}

		start := i
		c := source[i]
		switch {
		case c == '.' && i+2 < len(source) && source[i:i+3] == "...":
			i += 3
			tokens = append(tokens, lexToken{kind: tokenSpread, text: "..."})
		case isNameStart(c):
			i++
			for i < len(source) && isNameContinue(source[i]) {
				i++
			}
			text := source[start:i]
			tokens = append(tokens, lexToken{kind: tokenName, text: text, value: text})
		case c == '-' || isDigit(c):
			token, next, err := lexNumber(source, i)
			if err != nil {
				return nil, err
			}
			i = next
			tokens = append(tokens, token)
		case c == '"':
			if strings.HasPrefix(source[i:], `"""`) {
				value, next, err := lexBlockString(source, i)
				if err != nil {
					return nil, err
				}
				i = next
				tokens = append(tokens, lexToken{kind: tokenString, text: value, value: value})
			} else {
				value, next, err := lexQuotedString(source, i)
				if err != nil {
					return nil, err
				}
				i = next
				tokens = append(tokens, lexToken{kind: tokenString, text: value, value: value})
			}
		case strings.ContainsRune("!$&():=@[]{|}", rune(c)):
			i++
			tokens = append(tokens, lexToken{kind: tokenPunct, text: string(c)})
		default:
			return nil, ErrInvalidQuery
		}
	}
}

func lexNumber(source string, start int) (lexToken, int, error) {
	i := start
	if source[i] == '-' {
		i++
		if i >= len(source) || !isDigit(source[i]) {
			return lexToken{}, 0, ErrInvalidQuery
		}
	}
	if source[i] == '0' {
		i++
		if i < len(source) && isDigit(source[i]) {
			return lexToken{}, 0, ErrInvalidQuery
		}
	} else {
		for i < len(source) && isDigit(source[i]) {
			i++
		}
	}
	isFloat := false
	if i < len(source) && source[i] == '.' {
		isFloat = true
		i++
		if i >= len(source) || !isDigit(source[i]) {
			return lexToken{}, 0, ErrInvalidQuery
		}
		for i < len(source) && isDigit(source[i]) {
			i++
		}
	}
	if i < len(source) && (source[i] == 'e' || source[i] == 'E') {
		isFloat = true
		i++
		if i < len(source) && (source[i] == '+' || source[i] == '-') {
			i++
		}
		if i >= len(source) || !isDigit(source[i]) {
			return lexToken{}, 0, ErrInvalidQuery
		}
		for i < len(source) && isDigit(source[i]) {
			i++
		}
	}
	text := source[start:i]
	if isFloat {
		value, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return lexToken{}, 0, ErrInvalidQuery
		}
		return lexToken{kind: tokenFloat, text: text, value: value}, i, nil
	}
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return lexToken{}, 0, ErrInvalidQuery
	}
	return lexToken{kind: tokenInt, text: text, value: value}, i, nil
}

func lexQuotedString(source string, start int) (string, int, error) {
	var b strings.Builder
	for i := start + 1; i < len(source); {
		c := source[i]
		switch c {
		case '"':
			return b.String(), i + 1, nil
		case '\\':
			i++
			if i >= len(source) {
				return "", 0, ErrInvalidQuery
			}
			switch source[i] {
			case '"', '\\', '/':
				b.WriteByte(source[i])
				i++
			case 'b':
				b.WriteByte('\b')
				i++
			case 'f':
				b.WriteByte('\f')
				i++
			case 'n':
				b.WriteByte('\n')
				i++
			case 'r':
				b.WriteByte('\r')
				i++
			case 't':
				b.WriteByte('\t')
				i++
			case 'u':
				r, next, ok := decodeHexRune(source, i+1)
				if !ok {
					return "", 0, ErrInvalidQuery
				}
				i = next
				if utf16.IsSurrogate(r) {
					if r < 0xD800 || r > 0xDBFF || i+6 > len(source) || source[i] != '\\' || source[i+1] != 'u' {
						return "", 0, ErrInvalidQuery
					}
					low, afterLow, ok := decodeHexRune(source, i+2)
					if !ok || low < 0xDC00 || low > 0xDFFF {
						return "", 0, ErrInvalidQuery
					}
					r = utf16.DecodeRune(r, low)
					i = afterLow
				}
				b.WriteRune(r)
			default:
				return "", 0, ErrInvalidQuery
			}
		default:
			if c < 0x20 {
				return "", 0, ErrInvalidQuery
			}
			r, size := utf8.DecodeRuneInString(source[i:])
			if r == utf8.RuneError && size == 1 {
				return "", 0, ErrInvalidQuery
			}
			b.WriteRune(r)
			i += size
		}
	}
	return "", 0, ErrInvalidQuery
}

func decodeHexRune(source string, start int) (rune, int, bool) {
	if start+4 > len(source) {
		return 0, 0, false
	}
	value, err := strconv.ParseUint(source[start:start+4], 16, 16)
	if err != nil {
		return 0, 0, false
	}
	return rune(value), start + 4, true
}

func lexBlockString(source string, start int) (string, int, error) {
	var b strings.Builder
	for i := start + 3; i < len(source); {
		if strings.HasPrefix(source[i:], `"""`) {
			return b.String(), i + 3, nil
		}
		if source[i] == '\\' && strings.HasPrefix(source[i+1:], `"""`) {
			b.WriteString(`"""`)
			i += 4
			continue
		}
		if source[i] == '\r' {
			b.WriteByte('\n')
			i++
			if i < len(source) && source[i] == '\n' {
				i++
			}
			continue
		}
		r, size := utf8.DecodeRuneInString(source[i:])
		if r == utf8.RuneError && size == 1 {
			return "", 0, ErrInvalidQuery
		}
		if r < 0x20 && r != '\n' && r != '\t' && r != '\r' {
			return "", 0, ErrInvalidQuery
		}
		b.WriteRune(r)
		i += size
	}
	return "", 0, ErrInvalidQuery
}

func isNameStart(c byte) bool {
	return c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

func isNameContinue(c byte) bool {
	return isNameStart(c) || isDigit(c)
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

// GraphQL parser.

type gqlParser struct {
	tokens       []lexToken
	pos          int
	maxFragments int
	varRefs      []string
}

func parseDocumentText(query string, vars map[string]any, maxFragments int) (Document, error) {
	if strings.TrimSpace(query) == "" {
		return Document{}, ErrInvalidQuery
	}
	tokens, err := lexQuery(query)
	if err != nil {
		return Document{}, err
	}
	p := &gqlParser{tokens: tokens, maxFragments: maxFragments}
	operations := make([]*operation, 0, 1)
	fragments := make(map[string]*fragmentDef)

	for p.peek().kind != tokenEOF {
		tok := p.peek()
		if tok.kind == tokenPunct && tok.text == "{" {
			selections, err := p.parseSelectionSet()
			if err != nil {
				return Document{}, err
			}
			operations = append(operations, &operation{kind: "query", selections: selections})
			continue
		}
		if tok.kind != tokenName {
			return Document{}, ErrInvalidQuery
		}
		switch tok.text {
		case "query", "mutation", "subscription":
			op, err := p.parseOperation()
			if err != nil {
				return Document{}, err
			}
			operations = append(operations, op)
		case "fragment":
			fragment, err := p.parseFragment()
			if err != nil {
				return Document{}, err
			}
			if _, exists := fragments[fragment.name]; exists {
				return Document{}, ErrInvalidQuery
			}
			fragments[fragment.name] = fragment
			if len(fragments) > p.maxFragments {
				return Document{}, ErrTooManyFragments
			}
		default:
			return Document{}, ErrInvalidQuery
		}
	}
	if len(operations) != 1 {
		return Document{}, ErrInvalidQuery
	}
	op := operations[0]
	if err := validateFragments(op, fragments); err != nil {
		return Document{}, err
	}

	declared := make(map[string]bool, len(op.variables))
	for _, definition := range op.variables {
		declared[definition.name] = true
	}
	for _, name := range p.varRefs {
		if !declared[name] {
			return Document{}, ErrInvalidQuery
		}
	}
	resolved, err := resolveVariables(op.variables, vars)
	if err != nil {
		return Document{}, err
	}
	return Document{query: query, vars: resolved, operation: op, fragments: fragments}, nil
}

func (p *gqlParser) peek() lexToken {
	if p.pos >= len(p.tokens) {
		return lexToken{kind: tokenEOF}
	}
	return p.tokens[p.pos]
}

func (p *gqlParser) advance() lexToken {
	token := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return token
}

func (p *gqlParser) peekPunct(value string) bool {
	token := p.peek()
	return token.kind == tokenPunct && token.text == value
}

func (p *gqlParser) peekName(value string) bool {
	token := p.peek()
	return token.kind == tokenName && token.text == value
}

func (p *gqlParser) expectPunct(value string) error {
	if !p.peekPunct(value) {
		return ErrInvalidQuery
	}
	p.advance()
	return nil
}

func (p *gqlParser) expectName() (string, error) {
	token := p.peek()
	if token.kind != tokenName {
		return "", ErrInvalidQuery
	}
	p.advance()
	return token.text, nil
}

func (p *gqlParser) parseOperation() (*operation, error) {
	kind := p.advance().text
	op := &operation{kind: kind}
	if p.peek().kind == tokenName {
		op.name = p.advance().text
	}
	if p.peekPunct("(") {
		variables, err := p.parseVariableDefinitions()
		if err != nil {
			return nil, err
		}
		op.variables = variables
	}
	if err := p.parseDirectives(); err != nil {
		return nil, err
	}
	selections, err := p.parseSelectionSet()
	if err != nil {
		return nil, err
	}
	op.selections = selections
	return op, nil
}

func (p *gqlParser) parseFragment() (*fragmentDef, error) {
	p.advance()
	name, err := p.expectName()
	if err != nil {
		return nil, err
	}
	if !p.peekName("on") {
		return nil, ErrInvalidQuery
	}
	p.advance()
	typeCond, err := p.expectName()
	if err != nil {
		return nil, err
	}
	if err := p.parseDirectives(); err != nil {
		return nil, err
	}
	selections, err := p.parseSelectionSet()
	if err != nil {
		return nil, err
	}
	return &fragmentDef{name: name, typeCond: typeCond, selections: selections}, nil
}

func (p *gqlParser) parseVariableDefinitions() ([]variableDefinition, error) {
	if err := p.expectPunct("("); err != nil {
		return nil, err
	}
	if p.peekPunct(")") {
		return nil, ErrInvalidQuery
	}
	definitions := make([]variableDefinition, 0)
	seen := make(map[string]bool)
	for {
		if err := p.expectPunct("$"); err != nil {
			return nil, err
		}
		name, err := p.expectName()
		if err != nil || seen[name] {
			return nil, ErrInvalidQuery
		}
		seen[name] = true
		if err := p.expectPunct(":"); err != nil {
			return nil, err
		}
		typeName, err := p.parseTypeReference()
		if err != nil {
			return nil, err
		}
		definition := variableDefinition{name: name, typeName: typeName}
		if p.peekPunct("=") {
			p.advance()
			value, err := p.parseValue(true)
			if err != nil {
				return nil, err
			}
			definition.hasDefault = true
			definition.defaultValue = value
		}
		definitions = append(definitions, definition)
		if p.peekPunct(")") {
			p.advance()
			return definitions, nil
		}
	}
}

func (p *gqlParser) parseTypeReference() (string, error) {
	var b strings.Builder
	if p.peekPunct("[") {
		p.advance()
		inner, err := p.parseTypeReference()
		if err != nil {
			return "", err
		}
		if err := p.expectPunct("]"); err != nil {
			return "", err
		}
		b.WriteByte('[')
		b.WriteString(inner)
		b.WriteByte(']')
	} else {
		name, err := p.expectName()
		if err != nil {
			return "", err
		}
		b.WriteString(name)
	}
	if p.peekPunct("!") {
		p.advance()
		b.WriteByte('!')
	}
	return b.String(), nil
}

func (p *gqlParser) parseSelectionSet() ([]selection, error) {
	if err := p.expectPunct("{"); err != nil {
		return nil, err
	}
	if p.peekPunct("}") {
		return nil, ErrInvalidQuery
	}
	selections := make([]selection, 0)
	for {
		if p.peek().kind == tokenEOF {
			return nil, ErrInvalidQuery
		}
		if p.peekPunct("}") {
			p.advance()
			return selections, nil
		}
		sel, err := p.parseSelection()
		if err != nil {
			return nil, err
		}
		selections = append(selections, sel)
	}
}

func (p *gqlParser) parseSelection() (selection, error) {
	if p.peek().kind == tokenSpread {
		p.advance()
		if p.peekName("on") {
			p.advance()
			typeCond, err := p.expectName()
			if err != nil {
				return selection{}, err
			}
			if err := p.parseDirectives(); err != nil {
				return selection{}, err
			}
			selections, err := p.parseSelectionSet()
			if err != nil {
				return selection{}, err
			}
			return selection{kind: selectionInlineFragment, typeCond: typeCond, selections: selections}, nil
		}
		if p.peek().kind == tokenName {
			name := p.advance().text
			if err := p.parseDirectives(); err != nil {
				return selection{}, err
			}
			return selection{kind: selectionFragmentSpread, name: name}, nil
		}
		if p.peekPunct("@") || p.peekPunct("{") {
			if err := p.parseDirectives(); err != nil {
				return selection{}, err
			}
			selections, err := p.parseSelectionSet()
			if err != nil {
				return selection{}, err
			}
			return selection{kind: selectionInlineFragment, selections: selections}, nil
		}
		return selection{}, ErrInvalidQuery
	}

	first, err := p.expectName()
	if err != nil {
		return selection{}, err
	}
	sel := selection{kind: selectionField, name: first}
	if p.peekPunct(":") {
		p.advance()
		alias := first
		name, err := p.expectName()
		if err != nil {
			return selection{}, err
		}
		sel.alias = alias
		sel.name = name
	}
	if p.peekPunct("(") {
		args, err := p.parseArguments()
		if err != nil {
			return selection{}, err
		}
		sel.args = args
	}
	if err := p.parseDirectives(); err != nil {
		return selection{}, err
	}
	if p.peekPunct("{") {
		children, err := p.parseSelectionSet()
		if err != nil {
			return selection{}, err
		}
		sel.selections = children
	}
	return sel, nil
}

func (p *gqlParser) parseArguments() (map[string]any, error) {
	if err := p.expectPunct("("); err != nil {
		return nil, err
	}
	if p.peekPunct(")") {
		return nil, ErrInvalidQuery
	}
	args := make(map[string]any)
	for {
		name, err := p.expectName()
		if err != nil {
			return nil, err
		}
		if err := p.expectPunct(":"); err != nil {
			return nil, err
		}
		value, err := p.parseValue(false)
		if err != nil {
			return nil, err
		}
		args[name] = value
		if p.peekPunct(")") {
			p.advance()
			return args, nil
		}
	}
}

func (p *gqlParser) parseDirectives() error {
	for p.peekPunct("@") {
		p.advance()
		if _, err := p.expectName(); err != nil {
			return err
		}
		if p.peekPunct("(") {
			if _, err := p.parseArguments(); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *gqlParser) parseValue(constant bool) (any, error) {
	token := p.peek()
	switch token.kind {
	case tokenString, tokenInt, tokenFloat:
		p.advance()
		return token.value, nil
	case tokenName:
		p.advance()
		switch token.text {
		case "true":
			return true, nil
		case "false":
			return false, nil
		case "null":
			return nil, nil
		default:
			return token.text, nil
		}
	case tokenPunct:
		switch token.text {
		case "$":
			if constant {
				return nil, ErrInvalidQuery
			}
			p.advance()
			name, err := p.expectName()
			if err != nil {
				return nil, err
			}
			p.varRefs = append(p.varRefs, name)
			return variableRef{name: name}, nil
		case "[":
			p.advance()
			values := make([]any, 0)
			for {
				if p.peekPunct("]") {
					p.advance()
					return values, nil
				}
				if p.peek().kind == tokenEOF {
					return nil, ErrInvalidQuery
				}
				value, err := p.parseValue(constant)
				if err != nil {
					return nil, err
				}
				values = append(values, value)
			}
		case "{":
			p.advance()
			object := make(map[string]any)
			for {
				if p.peekPunct("}") {
					p.advance()
					return object, nil
				}
				if p.peek().kind == tokenEOF {
					return nil, ErrInvalidQuery
				}
				name, err := p.expectName()
				if err != nil {
					return nil, err
				}
				if err := p.expectPunct(":"); err != nil {
					return nil, err
				}
				value, err := p.parseValue(constant)
				if err != nil {
					return nil, err
				}
				object[name] = value
			}
		}
	}
	return nil, ErrInvalidQuery
}

func resolveVariables(definitions []variableDefinition, supplied map[string]any) (map[string]any, error) {
	resolved := make(map[string]any, len(supplied)+len(definitions))
	for name, value := range supplied {
		resolved[name] = cloneGraphQLValue(value)
	}
	for _, definition := range definitions {
		if _, exists := resolved[definition.name]; exists {
			continue
		}
		if definition.hasDefault {
			resolved[definition.name] = cloneGraphQLValue(definition.defaultValue)
			continue
		}
		return nil, ErrMissingVariable
	}
	return resolved, nil
}

func cloneGraphQLValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		clone := make(map[string]any, len(typed))
		for key, item := range typed {
			clone[key] = cloneGraphQLValue(item)
		}
		return clone
	case []any:
		clone := make([]any, len(typed))
		for i, item := range typed {
			clone[i] = cloneGraphQLValue(item)
		}
		return clone
	case []string:
		return append([]string(nil), typed...)
	case map[string]string:
		clone := make(map[string]string, len(typed))
		for key, item := range typed {
			clone[key] = item
		}
		return clone
	default:
		return value
	}
}

type fragmentValidator struct {
	fragments map[string]*fragmentDef
	visiting  map[string]bool
	done      map[string]bool
}

func validateFragments(op *operation, fragments map[string]*fragmentDef) error {
	validator := &fragmentValidator{
		fragments: fragments,
		visiting:  make(map[string]bool),
		done:      make(map[string]bool),
	}
	if err := validator.checkSelections(op.selections); err != nil {
		return err
	}
	for name := range fragments {
		if err := validator.checkFragment(name); err != nil {
			return err
		}
	}
	return nil
}

func (v *fragmentValidator) checkSelections(selections []selection) error {
	for _, sel := range selections {
		switch sel.kind {
		case selectionField:
			if err := v.checkSelections(sel.selections); err != nil {
				return err
			}
		case selectionInlineFragment:
			if err := v.checkSelections(sel.selections); err != nil {
				return err
			}
		case selectionFragmentSpread:
			if err := v.checkFragment(sel.name); err != nil {
				return err
			}
		}
	}
	return nil
}

func (v *fragmentValidator) checkFragment(name string) error {
	if v.visiting[name] {
		return ErrFragmentCycle
	}
	if v.done[name] {
		return nil
	}
	fragment, ok := v.fragments[name]
	if !ok {
		return ErrInvalidQuery
	}
	v.visiting[name] = true
	err := v.checkSelections(fragment.selections)
	delete(v.visiting, name)
	if err != nil {
		return err
	}
	v.done[name] = true
	return nil
}

// Depth measurement.

type relativeDepth struct {
	depth int
	path  []string
}

func measureDepth(doc Document) (int, string, error) {
	if doc.operation == nil || len(doc.operation.selections) == 0 {
		return 0, "", nil
	}
	memo := make(map[string]relativeDepth)
	stack := make(map[string]bool)
	measured, err := relativeSelectionDepth(doc.operation.selections, doc.fragments, memo, stack)
	if err != nil {
		return 0, "", err
	}
	return measured.depth, strings.Join(measured.path, "."), nil
}

func relativeSelectionDepth(selections []selection, fragments map[string]*fragmentDef, memo map[string]relativeDepth, stack map[string]bool) (relativeDepth, error) {
	best := relativeDepth{}
	for _, sel := range selections {
		var candidate relativeDepth
		var err error
		switch sel.kind {
		case selectionField:
			child, childErr := relativeSelectionDepth(sel.selections, fragments, memo, stack)
			if childErr != nil {
				return relativeDepth{}, childErr
			}
			path := make([]string, 1+len(child.path))
			path[0] = sel.name
			copy(path[1:], child.path)
			candidate = relativeDepth{depth: 1 + child.depth, path: path}
		case selectionInlineFragment:
			candidate, err = relativeSelectionDepth(sel.selections, fragments, memo, stack)
		case selectionFragmentSpread:
			candidate, err = relativeFragmentDepth(sel.name, fragments, memo, stack)
		}
		if err != nil {
			return relativeDepth{}, err
		}
		if candidate.depth > best.depth {
			best = candidate
		}
	}
	return best, nil
}

func relativeFragmentDepth(name string, fragments map[string]*fragmentDef, memo map[string]relativeDepth, stack map[string]bool) (relativeDepth, error) {
	if value, ok := memo[name]; ok {
		return value, nil
	}
	if stack[name] {
		return relativeDepth{}, ErrFragmentCycle
	}
	fragment, ok := fragments[name]
	if !ok {
		return relativeDepth{}, ErrInvalidQuery
	}
	stack[name] = true
	value, err := relativeSelectionDepth(fragment.selections, fragments, memo, stack)
	delete(stack, name)
	if err != nil {
		return relativeDepth{}, err
	}
	memo[name] = value
	return value, nil
}

// Complexity measurement.

type complexityWalker struct {
	fields     map[string]FieldSpec
	fragments  map[string]*fragmentDef
	limits     Limits
	cost       Cost
	bestDepth  int
	directMemo map[string]int64
	violation  string
}

func complexityDocument(doc Document, fields map[string]FieldSpec, limits Limits) (Cost, string, error) {
	if doc.operation == nil || len(doc.operation.selections) == 0 {
		return Cost{}, "", nil
	}
	walker := &complexityWalker{
		fields:     fields,
		fragments:  doc.fragments,
		limits:     limits,
		directMemo: make(map[string]int64),
	}
	stack := make(map[string]bool)
	err := walker.walk(doc.operation.selections, 1, nil, 1, stack)
	return walker.cost, walker.violation, err
}

func (w *complexityWalker) walk(selections []selection, depth int, prefix []string, multiplier int64, stack map[string]bool) error {
	for _, sel := range selections {
		switch sel.kind {
		case selectionField:
			pathNames := make([]string, len(prefix)+1)
			copy(pathNames, prefix)
			pathNames[len(prefix)] = sel.name
			fullPath := strings.Join(pathNames, ".")

			spec, declared := w.fields[fullPath]
			weight := int64(1)
			if declared {
				weight = int64(spec.Weight)
			}
			fieldMultiplier := multiplier
			if declared && spec.List {
				fieldMultiplier = saturatingMul(fieldMultiplier, int64(spec.PageSize))
			}

			directChildren := w.directCount(sel.selections, make(map[string]bool))
			base := saturatingAdd(1, directChildren)
			contribution := saturatingMul(saturatingMul(weight, base), fieldMultiplier)
			w.cost.Total = int(saturatingAdd(int64(w.cost.Total), contribution))
			w.cost.Fields++
			if sel.alias != "" {
				w.cost.Aliases++
			}
			if len(pathNames) > w.bestDepth {
				w.bestDepth = len(pathNames)
				w.cost.Path = fullPath
			}

			if w.cost.Fields > w.limits.MaxFields {
				w.violation = ReasonFields
				return ErrBudgetExceeded
			}
			if w.cost.Aliases > w.limits.MaxAliases {
				w.violation = ReasonAliases
				return ErrBudgetExceeded
			}
			if err := w.walk(sel.selections, depth+1, pathNames, fieldMultiplier, stack); err != nil {
				return err
			}
		case selectionInlineFragment:
			if err := w.walk(sel.selections, depth, prefix, multiplier, stack); err != nil {
				return err
			}
		case selectionFragmentSpread:
			if stack[sel.name] {
				return ErrFragmentCycle
			}
			fragment, ok := w.fragments[sel.name]
			if !ok {
				return ErrInvalidQuery
			}
			stack[sel.name] = true
			err := w.walk(fragment.selections, depth, prefix, multiplier, stack)
			delete(stack, sel.name)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *complexityWalker) directCount(selections []selection, stack map[string]bool) int64 {
	var total int64
	for _, sel := range selections {
		switch sel.kind {
		case selectionField:
			total = saturatingAdd(total, 1)
		case selectionInlineFragment:
			total = saturatingAdd(total, w.directCount(sel.selections, stack))
		case selectionFragmentSpread:
			if stack[sel.name] {
				continue
			}
			if cached, ok := w.directMemo[sel.name]; ok {
				total = saturatingAdd(total, cached)
				continue
			}
			fragment, ok := w.fragments[sel.name]
			if !ok {
				continue
			}
			stack[sel.name] = true
			count := w.directCount(fragment.selections, stack)
			delete(stack, sel.name)
			w.directMemo[sel.name] = count
			total = saturatingAdd(total, count)
		}
	}
	return total
}

func explainSelections(selections []selection, prefix []string, fragments map[string]*fragmentDef, fields map[string]FieldSpec, stack map[string]bool, findings *[]Finding) error {
	for _, sel := range selections {
		switch sel.kind {
		case selectionField:
			pathNames := make([]string, len(prefix)+1)
			copy(pathNames, prefix)
			pathNames[len(prefix)] = sel.name
			fullPath := strings.Join(pathNames, ".")

			spec, declared := fields[fullPath]
			weight := 1
			detail := ""
			if declared {
				weight = spec.Weight
				if spec.List {
					detail = fmt.Sprintf("list(page_size=%d)", spec.PageSize)
				}
			}
			if sel.alias != "" {
				if detail != "" {
					detail += " "
				}
				detail += "alias=" + sel.alias
			}
			*findings = append(*findings, Finding{Path: fullPath, Kind: FindingField, Weight: weight, Detail: detail})
			if err := explainSelections(sel.selections, pathNames, fragments, fields, stack, findings); err != nil {
				return err
			}
		case selectionInlineFragment:
			if err := explainSelections(sel.selections, prefix, fragments, fields, stack, findings); err != nil {
				return err
			}
		case selectionFragmentSpread:
			if stack[sel.name] {
				return ErrFragmentCycle
			}
			fragment, ok := fragments[sel.name]
			if !ok {
				return ErrInvalidQuery
			}
			stack[sel.name] = true
			err := explainSelections(fragment.selections, prefix, fragments, fields, stack, findings)
			delete(stack, sel.name)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

const maxInt64 = int64(^uint64(0) >> 1)

func saturatingAdd(a, b int64) int64 {
	if b > 0 && a > maxInt64-b {
		return maxInt64
	}
	return a + b
}

func saturatingMul(a, b int64) int64 {
	if a == 0 || b == 0 {
		return 0
	}
	if a > maxInt64/b {
		return maxInt64
	}
	return a * b
}
