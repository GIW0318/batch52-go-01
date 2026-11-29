package task

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	ErrInvalidClient = errors.New("invalid client id")
	ErrEmptyRegistry = errors.New("redirect registry is empty")
	ErrInvalidURI    = errors.New("invalid redirect uri")
	ErrWildcardURI   = errors.New("wildcard redirect uri is not allowed")
	ErrInvalidRule   = errors.New("invalid policy rule")
	ErrUnknownPolicy = errors.New("policy not found for tenant")
	ErrHopLimit      = errors.New("redirect chain exceeds hop limit")
	ErrChainBroken   = errors.New("redirect chain is not continuous")
	ErrBadSnapshot   = errors.New("malformed snapshot payload")
)

// Decision codes reported by Compare, Assess and Chain.
const (
	CodeExact           = "exact"
	CodeDefaultPort     = "default_port"
	CodeLoopbackPort    = "loopback_port"
	CodePathMismatch    = "path_mismatch"
	CodeQueryMismatch   = "query_mismatch"
	CodeHostMismatch    = "host_mismatch"
	CodePortMismatch    = "port_mismatch"
	CodeSchemeMismatch  = "scheme_mismatch"
	CodeUnregistered    = "unregistered"
	CodeRegistered      = "registered"
	CodeInsecureScheme  = "insecure_scheme"
	CodeUnknownLanding  = "unknown_landing"
	CodeSchemeDowngrade = "scheme_downgrade"
	CodeChainBroken     = "chain_broken"
	CodeChainOK         = "chain_ok"
	CodeHopLimit        = "hop_limit"
)

// Risk ranks a finding from low to high.
type Risk int

const (
	RiskLow Risk = iota
	RiskMedium
	RiskHigh
)

// URI is the normalized view of a registered or requested redirect address.
type URI struct {
	Scheme string
	Host   string
	Port   int
	Path   string
	Query  string
	Raw    string

	portExplicit bool
}

// Match is the outcome of comparing a registered address with a requested one.
type Match struct {
	Equal  bool
	Code   string
	Detail string
}

// Hop is one edge of a redirect chain; From is the address that emitted To.
type Hop struct {
	From string
	To   string
}

// Verdict is the outcome of evaluating a redirect chain.
type Verdict struct {
	Risk    Risk
	Code    string
	Landing string
	Hops    int
}

// Rule carries the per tenant assessment policy.
type Rule struct {
	Tenant        string
	AllowLoopback bool
	AllowHTTP     bool
	MaxChainHops  int
}

// Finding is one explainable admission conclusion for a client address.
type Finding struct {
	Client string
	URI    string
	Risk   Risk
	Code   string
	Detail string
}

// Trace is the step by step justification of one conclusion.
type Trace struct {
	Code  string
	Steps []string
}

type RedirectUriAuditor struct {
	mu       sync.RWMutex
	registry map[string][]URI
	policies map[string]Rule
}

type auditorSnapshot struct {
	Clients  map[string][]string `json:"clients"`
	Policies map[string]Rule     `json:"policies"`
}

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

const snapshotVersion = 1

func NewRedirectUriAuditor() *RedirectUriAuditor {
	return &RedirectUriAuditor{
		registry: make(map[string][]URI),
		policies: make(map[string]Rule),
	}
}

func (a *RedirectUriAuditor) Register(client string, uris []string) error {
	if strings.TrimSpace(client) == "" {
		return ErrInvalidClient
	}
	if len(uris) == 0 {
		return ErrEmptyRegistry
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if a.registry == nil {
		a.registry = make(map[string][]URI)
	}

	seen := make(map[string]struct{}, len(a.registry[client])+len(uris))
	next := append([]URI(nil), a.registry[client]...)
	for _, u := range next {
		seen[uriKey(u)] = struct{}{}
	}

	for _, raw := range uris {
		u, err := parseURI(raw)
		if err != nil {
			return err
		}
		key := uriKey(u)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		next = append(next, u)
	}

	a.registry[client] = next
	return nil
}

func (a *RedirectUriAuditor) Parse(raw string) (URI, error) {
	return parseURI(raw)
}

func (a *RedirectUriAuditor) Assess(client string, uri string) (Finding, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.assessLocked(client, uri)
}

func (a *RedirectUriAuditor) Compare(registered, requested string) (Match, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	left, err := parseURI(registered)
	if err != nil {
		return Match{}, err
	}
	right, err := parseURI(requested)
	if err != nil {
		return Match{}, err
	}
	return compareURIs(left, right), nil
}

func (a *RedirectUriAuditor) Chain(start string, hops []Hop) (Verdict, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	rule, ok := a.policies[""]
	if !ok {
		rule = Rule{Tenant: "", MaxChainHops: 8}
	}
	if len(hops) > rule.MaxChainHops {
		return Verdict{}, ErrHopLimit
	}

	current, err := parseURI(start)
	if err != nil {
		return Verdict{}, err
	}
	if len(hops) == 0 {
		return Verdict{
			Risk:    RiskLow,
			Code:    CodeChainOK,
			Landing: uriString(current),
			Hops:    0,
		}, nil
	}

	knownHosts := make(map[string]struct{})
	for _, registered := range a.registry {
		for _, u := range registered {
			knownHosts[u.Host] = struct{}{}
		}
	}

	unknownLanding := false
	landing := uriString(current)
	for i, hop := range hops {
		from, err := parseURI(hop.From)
		if err != nil {
			return Verdict{}, err
		}
		to, err := parseURI(hop.To)
		if err != nil {
			return Verdict{}, err
		}
		if !compareURIs(current, from).Equal {
			return Verdict{}, ErrChainBroken
		}
		if current.Scheme == "https" && to.Scheme == "http" {
			return Verdict{
				Risk:    RiskHigh,
				Code:    CodeSchemeDowngrade,
				Landing: uriString(to),
				Hops:    i + 1,
			}, nil
		}
		if _, ok := knownHosts[to.Host]; !ok {
			unknownLanding = true
		}
		landing = uriString(to)
		current = to
	}

	if unknownLanding {
		return Verdict{
			Risk:    RiskHigh,
			Code:    CodeUnknownLanding,
			Landing: landing,
			Hops:    len(hops),
		}, nil
	}
	return Verdict{
		Risk:    RiskLow,
		Code:    CodeChainOK,
		Landing: landing,
		Hops:    len(hops),
	}, nil
}

func (a *RedirectUriAuditor) Policy(tenant string) (Rule, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	rule, ok := a.policies[tenant]
	if !ok {
		return Rule{}, ErrUnknownPolicy
	}
	return rule, nil
}

func (a *RedirectUriAuditor) SetPolicy(tenant string, r Rule) error {
	if r.Tenant != tenant || r.MaxChainHops < 1 || r.MaxChainHops > 8 {
		return ErrInvalidRule
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.policies == nil {
		a.policies = make(map[string]Rule)
	}
	a.policies[tenant] = r
	return nil
}

func (a *RedirectUriAuditor) Report(client string) ([]Finding, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	if strings.TrimSpace(client) == "" {
		return nil, ErrInvalidClient
	}
	registered, ok := a.registry[client]
	if !ok {
		return nil, ErrInvalidClient
	}

	findings := make([]Finding, 0, len(registered))
	for _, u := range registered {
		risk := RiskLow
		code := CodeRegistered
		detail := "redirect uri is registered"
		if u.Scheme == "http" {
			risk = RiskMedium
			code = CodeInsecureScheme
			detail = "registered redirect uri uses http"
		}
		findings = append(findings, Finding{
			Client: client,
			URI:    uriString(u),
			Risk:   risk,
			Code:   code,
			Detail: detail,
		})
	}
	sort.SliceStable(findings, func(i, j int) bool {
		if findings[i].Risk != findings[j].Risk {
			return findings[i].Risk > findings[j].Risk
		}
		return findings[i].URI < findings[j].URI
	})
	return findings, nil
}

func (a *RedirectUriAuditor) Explain(client, uri string) (Trace, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	registered, ok := a.registry[client]
	if !ok || strings.TrimSpace(client) == "" {
		return Trace{}, ErrInvalidClient
	}
	requested, err := parseURI(uri)
	if err != nil {
		return Trace{}, err
	}

	ordered := append([]URI(nil), registered...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return uriString(ordered[i]) < uriString(ordered[j])
	})

	steps := []string{"normalized requested redirect uri as " + uriString(requested)}
	for _, candidate := range ordered {
		match := compareURIs(candidate, requested)
		step := "compare " + uriString(candidate) + ": " + match.Code
		if match.Detail != "" {
			step += " (" + match.Detail + ")"
		}
		steps = append(steps, step)
		if match.Equal {
			if requested.Scheme == "http" {
				steps = append(steps, "verdict: registered over http; medium risk")
				return Trace{Code: CodeInsecureScheme, Steps: steps}, nil
			}
			steps = append(steps, "verdict: registered; low risk")
			return Trace{Code: CodeRegistered, Steps: steps}, nil
		}
	}

	steps = append(steps, "verdict: no registered redirect uri matched; high risk")
	return Trace{Code: CodeUnregistered, Steps: steps}, nil
}

func (a *RedirectUriAuditor) Snapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	snapshot := auditorSnapshot{
		Clients:  make(map[string][]string, len(a.registry)),
		Policies: make(map[string]Rule, len(a.policies)),
	}

	clients := make([]string, 0, len(a.registry))
	for client := range a.registry {
		clients = append(clients, client)
	}
	sort.Strings(clients)
	for _, client := range clients {
		raws := make([]string, 0, len(a.registry[client]))
		for _, u := range a.registry[client] {
			raws = append(raws, u.Raw)
		}
		sort.Strings(raws)
		snapshot.Clients[client] = raws
	}
	for tenant, rule := range a.policies {
		snapshot.Policies[tenant] = rule
	}

	payload, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	checksum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Payload:  payload,
		Checksum: fmt.Sprintf("%x", checksum),
	}
	return json.Marshal(envelope)
}

func (a *RedirectUriAuditor) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	expected := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != fmt.Sprintf("%x", expected) {
		return ErrBadSnapshot
	}

	var snapshot auditorSnapshot
	if err := json.Unmarshal(envelope.Payload, &snapshot); err != nil {
		return ErrBadSnapshot
	}

	nextRegistry := make(map[string][]URI, len(snapshot.Clients))
	for client, raws := range snapshot.Clients {
		if strings.TrimSpace(client) == "" || len(raws) == 0 {
			return ErrBadSnapshot
		}
		seen := make(map[string]struct{}, len(raws))
		restored := make([]URI, 0, len(raws))
		for _, raw := range raws {
			u, err := parseURI(raw)
			if err != nil {
				return ErrBadSnapshot
			}
			key := uriKey(u)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			restored = append(restored, u)
		}
		nextRegistry[client] = restored
	}

	nextPolicies := make(map[string]Rule, len(snapshot.Policies))
	for tenant, rule := range snapshot.Policies {
		if rule.Tenant != tenant || rule.MaxChainHops < 1 || rule.MaxChainHops > 8 {
			return ErrBadSnapshot
		}
		nextPolicies[tenant] = rule
	}

	a.registry = nextRegistry
	a.policies = nextPolicies
	return nil
}

func (a *RedirectUriAuditor) assessLocked(client, raw string) (Finding, error) {
	if strings.TrimSpace(client) == "" {
		return Finding{}, ErrInvalidClient
	}
	registered, ok := a.registry[client]
	if !ok {
		return Finding{}, ErrInvalidClient
	}
	requested, err := parseURI(raw)
	if err != nil {
		return Finding{}, err
	}

	for _, candidate := range registered {
		match := compareURIs(candidate, requested)
		if !match.Equal {
			continue
		}
		risk := RiskLow
		code := CodeRegistered
		detail := "redirect uri matched by " + match.Code
		if requested.Scheme == "http" {
			risk = RiskMedium
			code = CodeInsecureScheme
			detail = "redirect uri matched by " + match.Code + " over http"
		}
		return Finding{
			Client: client,
			URI:    uriString(requested),
			Risk:   risk,
			Code:   code,
			Detail: detail,
		}, nil
	}

	return Finding{
		Client: client,
		URI:    uriString(requested),
		Risk:   RiskHigh,
		Code:   CodeUnregistered,
		Detail: "no registered redirect uri matched",
	}, nil
}

func parseURI(raw string) (URI, error) {
	if raw == "" {
		return URI{}, ErrInvalidURI
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return URI{}, ErrInvalidURI
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return URI{}, ErrInvalidURI
	}
	if parsed.Opaque != "" || parsed.Host == "" || parsed.User != nil {
		return URI{}, ErrInvalidURI
	}

	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return URI{}, ErrInvalidURI
	}
	if hasWildcard(host) || hasWildcard(parsed.Path) {
		return URI{}, ErrWildcardURI
	}

	defaultPort := defaultPortForScheme(scheme)
	port := defaultPort
	portExplicit := false
	if strings.HasSuffix(parsed.Host, ":") {
		return URI{}, ErrInvalidURI
	}
	if rawPort := parsed.Port(); rawPort != "" {
		for _, ch := range rawPort {
			if ch < '0' || ch > '9' {
				return URI{}, ErrInvalidURI
			}
		}
		port, err = strconv.Atoi(rawPort)
		if err != nil || port < 1 || port > 65535 {
			return URI{}, ErrInvalidURI
		}
		portExplicit = true
	} else if hasExplicitBadPort(parsed.Host) {
		return URI{}, ErrInvalidURI
	}

	return URI{
		Scheme:       scheme,
		Host:         host,
		Port:         port,
		Path:         parsed.Path,
		Query:        parsed.RawQuery,
		Raw:          raw,
		portExplicit: portExplicit,
	}, nil
}

func compareURIs(left, right URI) Match {
	if left.Scheme != right.Scheme {
		return Match{Equal: false, Code: CodeSchemeMismatch, Detail: "scheme differs"}
	}
	if left.Host != right.Host {
		return Match{Equal: false, Code: CodeHostMismatch, Detail: "host differs"}
	}
	if left.Port != right.Port {
		if isLoopbackHost(left.Host) {
			return finishMatch(left, right, CodeLoopbackPort, "loopback port differs")
		}
		return Match{Equal: false, Code: CodePortMismatch, Detail: "port differs"}
	}
	if !samePath(left.Path, right.Path) {
		return Match{Equal: false, Code: CodePathMismatch, Detail: "path segments differ"}
	}
	if left.Query != right.Query {
		return Match{Equal: false, Code: CodeQueryMismatch, Detail: "query differs"}
	}
	if left.portExplicit != right.portExplicit {
		return Match{Equal: true, Code: CodeDefaultPort, Detail: "default port notation differs"}
	}
	return Match{Equal: true, Code: CodeExact, Detail: "redirect uri matches exactly"}
}

func finishMatch(left, right URI, code, detail string) Match {
	if !samePath(left.Path, right.Path) {
		return Match{Equal: false, Code: CodePathMismatch, Detail: "path segments differ"}
	}
	if left.Query != right.Query {
		return Match{Equal: false, Code: CodeQueryMismatch, Detail: "query differs"}
	}
	return Match{Equal: true, Code: code, Detail: detail}
}

func samePath(left, right string) bool {
	leftSegments := pathSegments(left)
	rightSegments := pathSegments(right)
	if len(leftSegments) != len(rightSegments) {
		return false
	}
	for i := range leftSegments {
		if leftSegments[i] != rightSegments[i] {
			return false
		}
	}
	return true
}

func pathSegments(path string) []string {
	if path == "" {
		return nil
	}
	return strings.Split(path, "/")
}

func uriKey(u URI) string {
	return uriString(u)
}

func uriString(u URI) string {
	host := u.Host
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	if u.Port != defaultPortForScheme(u.Scheme) {
		host += ":" + strconv.Itoa(u.Port)
	}

	path := (&url.URL{Path: u.Path}).EscapedPath()
	result := u.Scheme + "://" + host + path
	if u.Query != "" {
		result += "?" + u.Query
	}
	return result
}

func defaultPortForScheme(scheme string) int {
	if scheme == "http" {
		return 80
	}
	return 443
}

func hasWildcard(value string) bool {
	return strings.ContainsAny(value, "*{}[]<>")
}

func hasExplicitBadPort(host string) bool {
	if strings.HasPrefix(host, "[") {
		end := strings.LastIndex(host, "]")
		return end >= 0 && end+1 < len(host) && host[end+1] == ':'
	}
	if strings.Count(host, ":") == 1 {
		_, port, err := net.SplitHostPort(host)
		return err == nil && port == ""
	}
	return false
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	withoutZone := host
	if i := strings.LastIndex(withoutZone, "%"); i >= 0 {
		withoutZone = withoutZone[:i]
	}
	ip := net.ParseIP(withoutZone)
	return ip != nil && ip.IsLoopback()
}
