package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidOwnership    = errors.New("invalid ownership record")
	ErrInvalidName         = errors.New("invalid name")
	ErrInvalidTransaction  = errors.New("invalid transaction id")
	ErrUnsupportedProtocol = errors.New("unsupported link local protocol")
	ErrInvalidTrustLevel   = errors.New("invalid trust level")
	ErrUnknownName         = errors.New("name is outside the observation window")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

// TrustLevel is the credibility assigned to one resolver or host.
type TrustLevel string

const (
	TrustNone     TrustLevel = "none"
	TrustResolver TrustLevel = "resolver"
	TrustHost     TrustLevel = "host"
)

// Link local protocols understood by the guard.
const (
	ProtocolLLMNR = "llmnr"
	ProtocolNBTNS = "nbtns"
)

// GuardConfig carries the observation window and lease limits.
type GuardConfig struct {
	WindowCapacity int
	LeaseTTL       time.Duration
	TransitionTTL  time.Duration
}

// Ownership is one registered claim of a name on an address.
type Ownership struct {
	Name    string
	Address string
	Holder  string
	Subnet  string
	Expires time.Time
}

// Query is one observed pending name query.
type Query struct {
	TransactionID uint16
	Name          string
	SourceAddr    string
	SourceSubnet  string
	Protocol      string
	At            time.Time
}

// Answer is one observed name answer.
type Answer struct {
	TransactionID uint16
	Name          string
	Address       string
	SourceAddr    string
	SourceSubnet  string
	Protocol      string
	At            time.Time
}

// Verdict is the admission outcome for one observed answer.
type Verdict struct {
	Name       string
	Source     string
	Suspicious bool
	Reason     string
}

// NameReport aggregates the evidence collected for one name.
type NameReport struct {
	Name       string
	Suspicious int
	Legit      int
	Sources    []string
	Action     string
}

// LlmnrPoisonGuard decides whether a local name answer is credible.
type LlmnrPoisonGuard struct {
	cfg GuardConfig

	mu      sync.Mutex
	now     time.Time
	seq     uint64
	owners  map[string]*nameOwnership
	pending map[pendingKey]Query
	window  map[string]*windowRecord
	trusts  map[string]trustRecord
}

type ownershipEntry struct {
	Ownership
}

type nameOwnership struct {
	primary   string
	addresses map[string]*ownershipEntry
}

type pendingKey struct {
	name        string
	transaction uint16
	protocol    string
}

type windowRecord struct {
	suspicious int
	legit      int
	sources    map[string]struct{}
	lastSeq    uint64
}

type trustRecord struct {
	level   TrustLevel
	expires time.Time
}

const snapshotVersion = 1

type snapshotOwnership struct {
	Name    string    `json:"name"`
	Address string    `json:"address"`
	Holder  string    `json:"holder"`
	Subnet  string    `json:"subnet"`
	Expires time.Time `json:"expires"`
	Primary bool      `json:"primary"`
}

type snapshotWindow struct {
	Name       string   `json:"name"`
	Suspicious int      `json:"suspicious"`
	Legit      int      `json:"legit"`
	Sources    []string `json:"sources"`
	LastSeq    uint64   `json:"last_seq"`
}

type snapshotTrust struct {
	Host    string     `json:"host"`
	Level   TrustLevel `json:"level"`
	Expires time.Time  `json:"expires"`
}

type snapshotState struct {
	Version    int                 `json:"version"`
	Ownerships []snapshotOwnership `json:"ownerships"`
	Window     []snapshotWindow    `json:"window"`
	Pending    []Query             `json:"pending"`
	Trusts     []snapshotTrust     `json:"trusts"`
	Sequence   uint64              `json:"sequence"`
}

// NewLlmnrPoisonGuard builds a guard with the given window and lease limits.
func NewLlmnrPoisonGuard(cfg GuardConfig) *LlmnrPoisonGuard {
	if cfg.WindowCapacity < 0 {
		cfg.WindowCapacity = 0
	}
	return &LlmnrPoisonGuard{
		cfg:     cfg,
		now:     time.Now(),
		owners:  make(map[string]*nameOwnership),
		pending: make(map[pendingKey]Query),
		window:  make(map[string]*windowRecord),
		trusts:  make(map[string]trustRecord),
	}
}

// SetNow injects the clock used for ownership and trust expiry.
func (g *LlmnrPoisonGuard) SetNow(now time.Time) {
	g.mu.Lock()
	g.now = now
	g.mu.Unlock()
}

// Learn registers a legitimate name, address and holder triple.
func (g *LlmnrPoisonGuard) Learn(o Ownership) error {
	name := clean(o.Name)
	address := clean(o.Address)
	holder := clean(o.Holder)
	subnet := clean(o.Subnet)
	if name == "" || address == "" || holder == "" || subnet == "" {
		return ErrInvalidOwnership
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	now := g.now
	record := g.owners[name]
	if record == nil {
		record = &nameOwnership{addresses: make(map[string]*ownershipEntry)}
		g.owners[name] = record
	}

	if record.primary != "" && record.primary != address {
		if previous := record.addresses[record.primary]; previous != nil && previous.Expires.After(now) {
			previous.Expires = now.Add(g.cfg.TransitionTTL)
		}
	}

	entry := record.addresses[address]
	if entry == nil {
		entry = &ownershipEntry{}
		record.addresses[address] = entry
	}
	entry.Name = name
	entry.Address = address
	entry.Holder = holder
	entry.Subnet = subnet
	entry.Expires = now.Add(g.cfg.LeaseTTL)
	record.primary = address
	return nil
}

// Expire drops ownership records whose lease ended and returns how many went away.
func (g *LlmnrPoisonGuard) Expire(at time.Time) int {
	g.mu.Lock()
	defer g.mu.Unlock()

	removed := 0
	for name, record := range g.owners {
		for address, entry := range record.addresses {
			if !entry.Expires.After(at) {
				delete(record.addresses, address)
				removed++
			}
		}
		if len(record.addresses) == 0 {
			delete(g.owners, name)
			continue
		}
		if _, ok := record.addresses[record.primary]; !ok {
			record.primary = ""
			if selected := latestEntry(record.addresses); selected != "" {
				record.primary = selected
			}
		}
	}
	return removed
}

// ObserveQuery records a pending query so answers can be paired with it.
func (g *LlmnrPoisonGuard) ObserveQuery(q Query) error {
	q.Name = clean(q.Name)
	q.SourceAddr = clean(q.SourceAddr)
	q.SourceSubnet = clean(q.SourceSubnet)
	q.Protocol = normalizeProtocol(q.Protocol)

	if q.TransactionID == 0 {
		return ErrInvalidTransaction
	}
	if q.Name == "" {
		return ErrInvalidName
	}
	if !supportedProtocol(q.Protocol) {
		return ErrUnsupportedProtocol
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.pending[pendingKey{name: q.Name, transaction: q.TransactionID, protocol: q.Protocol}] = q
	g.touchWindowLocked(q.Name)
	return nil
}

// ObserveAnswer classifies one answer as credible or suspicious.
func (g *LlmnrPoisonGuard) ObserveAnswer(a Answer) (Verdict, error) {
	a.Name = clean(a.Name)
	a.Address = clean(a.Address)
	a.SourceAddr = clean(a.SourceAddr)
	a.SourceSubnet = clean(a.SourceSubnet)
	a.Protocol = normalizeProtocol(a.Protocol)

	if a.TransactionID == 0 {
		return Verdict{}, ErrInvalidTransaction
	}
	if a.Name == "" {
		return Verdict{}, ErrInvalidName
	}
	if !supportedProtocol(a.Protocol) {
		return Verdict{}, ErrUnsupportedProtocol
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	at := g.eventTimeLocked(a.At)
	verdict := Verdict{Name: a.Name, Source: a.SourceAddr}
	query, matched := g.pending[pendingKey{name: a.Name, transaction: a.TransactionID, protocol: a.Protocol}]
	switch {
	case !matched:
		verdict.Suspicious = true
		verdict.Reason = "unmatched-transaction"
	case a.SourceSubnet != query.SourceSubnet && !g.trustedResolverLocked(a.SourceAddr, at):
		verdict.Suspicious = true
		verdict.Reason = "subnet-mismatch"
	case !g.ownedAddressLocked(a.Name, a.Address, at):
		verdict.Suspicious = true
		verdict.Reason = "unowned-address"
	}

	g.touchWindowLocked(a.Name)
	record := g.window[a.Name]
	if record != nil {
		if verdict.Suspicious {
			record.suspicious++
		} else {
			record.legit++
		}
		if a.SourceAddr != "" {
			record.sources[a.SourceAddr] = struct{}{}
		}
	}
	return verdict, nil
}

// Trust assigns a credibility level with an expiry to one resolver or host.
func (g *LlmnrPoisonGuard) Trust(host string, level TrustLevel, ttl time.Duration) error {
	if !validTrustLevel(level) {
		return ErrInvalidTrustLevel
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.trusts[clean(host)] = trustRecord{level: level, expires: g.now.Add(ttl)}
	return nil
}

// Report summarises the evidence collected for one name.
func (g *LlmnrPoisonGuard) Report(name string) (NameReport, error) {
	name = clean(name)

	g.mu.Lock()
	defer g.mu.Unlock()

	record, ok := g.window[name]
	if !ok {
		return NameReport{}, ErrUnknownName
	}

	sources := make([]string, 0, len(record.sources))
	for source := range record.sources {
		sources = append(sources, source)
	}
	sort.Strings(sources)

	action := "allow"
	if record.suspicious > 0 {
		action = "block"
	}
	return NameReport{
		Name:       name,
		Suspicious: record.suspicious,
		Legit:      record.legit,
		Sources:    sources,
		Action:     action,
	}, nil
}

// Owner returns the primary ownership record of one name.
func (g *LlmnrPoisonGuard) Owner(name string) (Ownership, bool) {
	name = clean(name)

	g.mu.Lock()
	defer g.mu.Unlock()

	record := g.owners[name]
	if record == nil {
		return Ownership{}, false
	}
	if entry := record.addresses[record.primary]; entry != nil && entry.Expires.After(g.now) {
		return entry.Ownership, true
	}
	if address := latestLiveEntry(record.addresses, g.now); address != "" {
		return record.addresses[address].Ownership, true
	}
	return Ownership{}, false
}

// Addresses returns every live address registered for one name.
func (g *LlmnrPoisonGuard) Addresses(name string) []string {
	name = clean(name)

	g.mu.Lock()
	defer g.mu.Unlock()

	record := g.owners[name]
	if record == nil {
		return []string{}
	}
	addresses := make([]string, 0, len(record.addresses))
	for address, entry := range record.addresses {
		if entry.Expires.After(g.now) {
			addresses = append(addresses, address)
		}
	}
	sort.Strings(addresses)
	return addresses
}

// WindowSize returns how many names the observation window currently tracks.
func (g *LlmnrPoisonGuard) WindowSize() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.window)
}

// Snapshot serialises the ownership table and the observation window.
func (g *LlmnrPoisonGuard) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	state := snapshotState{Version: snapshotVersion, Sequence: g.seq}
	names := make([]string, 0, len(g.owners))
	for name := range g.owners {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		record := g.owners[name]
		addresses := make([]string, 0, len(record.addresses))
		for address := range record.addresses {
			addresses = append(addresses, address)
		}
		sort.Strings(addresses)
		for _, address := range addresses {
			entry := record.addresses[address]
			state.Ownerships = append(state.Ownerships, snapshotOwnership{
				Name:    entry.Name,
				Address: entry.Address,
				Holder:  entry.Holder,
				Subnet:  entry.Subnet,
				Expires: entry.Expires,
				Primary: address == record.primary,
			})
		}
	}

	windowNames := make([]string, 0, len(g.window))
	for name := range g.window {
		windowNames = append(windowNames, name)
	}
	sort.Strings(windowNames)
	for _, name := range windowNames {
		record := g.window[name]
		sources := make([]string, 0, len(record.sources))
		for source := range record.sources {
			sources = append(sources, source)
		}
		sort.Strings(sources)
		state.Window = append(state.Window, snapshotWindow{
			Name:       name,
			Suspicious: record.suspicious,
			Legit:      record.legit,
			Sources:    sources,
			LastSeq:    record.lastSeq,
		})
	}

	for _, query := range g.pending {
		state.Pending = append(state.Pending, query)
	}
	sort.Slice(state.Pending, func(i, j int) bool {
		left, right := state.Pending[i], state.Pending[j]
		if left.Name != right.Name {
			return left.Name < right.Name
		}
		if left.TransactionID != right.TransactionID {
			return left.TransactionID < right.TransactionID
		}
		return left.Protocol < right.Protocol
	})

	hosts := make([]string, 0, len(g.trusts))
	for host := range g.trusts {
		hosts = append(hosts, host)
	}
	sort.Strings(hosts)
	for _, host := range hosts {
		record := g.trusts[host]
		state.Trusts = append(state.Trusts, snapshotTrust{Host: host, Level: record.level, Expires: record.expires})
	}

	return json.Marshal(state)
}

// Restore replaces the ownership table and the observation window.
func (g *LlmnrPoisonGuard) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var state snapshotState
	if err := json.Unmarshal(data, &state); err != nil || state.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	owners := make(map[string]*nameOwnership)
	for _, stored := range state.Ownerships {
		name := clean(stored.Name)
		address := clean(stored.Address)
		holder := clean(stored.Holder)
		subnet := clean(stored.Subnet)
		if name == "" || address == "" || holder == "" || subnet == "" {
			return ErrBadSnapshot
		}
		record := owners[name]
		if record == nil {
			record = &nameOwnership{addresses: make(map[string]*ownershipEntry)}
			owners[name] = record
		}
		if _, exists := record.addresses[address]; exists {
			return ErrBadSnapshot
		}
		record.addresses[address] = &ownershipEntry{Ownership: Ownership{
			Name:    name,
			Address: address,
			Holder:  holder,
			Subnet:  subnet,
			Expires: stored.Expires,
		}}
		if stored.Primary {
			record.primary = address
		}
	}
	for _, record := range owners {
		if record.primary == "" || record.addresses[record.primary] == nil {
			record.primary = latestEntry(record.addresses)
		}
	}

	window := make(map[string]*windowRecord)
	var highestSeq uint64
	for _, stored := range state.Window {
		name := clean(stored.Name)
		if name == "" || stored.Suspicious < 0 || stored.Legit < 0 {
			return ErrBadSnapshot
		}
		if _, exists := window[name]; exists {
			return ErrBadSnapshot
		}
		record := &windowRecord{
			suspicious: stored.Suspicious,
			legit:      stored.Legit,
			sources:    make(map[string]struct{}),
			lastSeq:    stored.LastSeq,
		}
		for _, source := range stored.Sources {
			if source = clean(source); source != "" {
				record.sources[source] = struct{}{}
			}
		}
		window[name] = record
		if record.lastSeq > highestSeq {
			highestSeq = record.lastSeq
		}
	}

	pending := make(map[pendingKey]Query)
	for _, query := range state.Pending {
		query.Name = clean(query.Name)
		query.SourceAddr = clean(query.SourceAddr)
		query.SourceSubnet = clean(query.SourceSubnet)
		query.Protocol = normalizeProtocol(query.Protocol)
		if query.TransactionID == 0 || query.Name == "" || !supportedProtocol(query.Protocol) {
			return ErrBadSnapshot
		}
		key := pendingKey{name: query.Name, transaction: query.TransactionID, protocol: query.Protocol}
		if _, exists := pending[key]; exists {
			return ErrBadSnapshot
		}
		pending[key] = query
	}

	trusts := make(map[string]trustRecord)
	for _, stored := range state.Trusts {
		if !validTrustLevel(stored.Level) {
			return ErrBadSnapshot
		}
		host := clean(stored.Host)
		if _, exists := trusts[host]; exists {
			return ErrBadSnapshot
		}
		trusts[host] = trustRecord{level: stored.Level, expires: stored.Expires}
	}

	trimWindow(window, pending, g.cfg.WindowCapacity)
	if state.Sequence < highestSeq {
		state.Sequence = highestSeq
	}

	g.mu.Lock()
	g.owners = owners
	g.pending = pending
	g.window = window
	g.trusts = trusts
	g.seq = state.Sequence
	g.mu.Unlock()
	return nil
}

func clean(value string) string {
	return strings.TrimSpace(value)
}

func normalizeProtocol(protocol string) string {
	return strings.TrimSpace(protocol)
}

func supportedProtocol(protocol string) bool {
	return protocol == ProtocolLLMNR || protocol == ProtocolNBTNS
}

func validTrustLevel(level TrustLevel) bool {
	return level == TrustNone || level == TrustResolver || level == TrustHost
}

func latestEntry(entries map[string]*ownershipEntry) string {
	var selected string
	var expires time.Time
	for address, entry := range entries {
		if selected == "" || entry.Expires.After(expires) || (entry.Expires.Equal(expires) && address < selected) {
			selected = address
			expires = entry.Expires
		}
	}
	return selected
}

func latestLiveEntry(entries map[string]*ownershipEntry, now time.Time) string {
	var selected string
	var expires time.Time
	for address, entry := range entries {
		if !entry.Expires.After(now) {
			continue
		}
		if selected == "" || entry.Expires.After(expires) || (entry.Expires.Equal(expires) && address < selected) {
			selected = address
			expires = entry.Expires
		}
	}
	return selected
}

func (g *LlmnrPoisonGuard) eventTimeLocked(at time.Time) time.Time {
	if at.After(g.now) {
		return at
	}
	return g.now
}

func (g *LlmnrPoisonGuard) ownedAddressLocked(name, address string, at time.Time) bool {
	record := g.owners[name]
	if record == nil {
		return false
	}
	entry := record.addresses[address]
	return entry != nil && entry.Expires.After(at)
}

func (g *LlmnrPoisonGuard) trustedResolverLocked(host string, at time.Time) bool {
	record, ok := g.trusts[clean(host)]
	return ok && record.level == TrustResolver && record.expires.After(at)
}

func (g *LlmnrPoisonGuard) touchWindowLocked(name string) {
	g.seq++
	if g.cfg.WindowCapacity <= 0 {
		return
	}
	if record := g.window[name]; record != nil {
		record.lastSeq = g.seq
		return
	}
	for len(g.window) >= g.cfg.WindowCapacity {
		victim := oldestWindowName(g.window)
		if victim == "" {
			break
		}
		delete(g.window, victim)
		deletePendingForName(g.pending, victim)
	}
	g.window[name] = &windowRecord{sources: make(map[string]struct{}), lastSeq: g.seq}
}

func oldestWindowName(window map[string]*windowRecord) string {
	var selected string
	var sequence uint64
	for name, record := range window {
		if selected == "" || record.lastSeq < sequence || (record.lastSeq == sequence && name < selected) {
			selected = name
			sequence = record.lastSeq
		}
	}
	return selected
}

func deletePendingForName(pending map[pendingKey]Query, name string) {
	for key := range pending {
		if key.name == name {
			delete(pending, key)
		}
	}
}

func trimWindow(window map[string]*windowRecord, pending map[pendingKey]Query, capacity int) {
	if capacity < 0 {
		capacity = 0
	}
	for len(window) > capacity {
		victim := oldestWindowName(window)
		if victim == "" {
			return
		}
		delete(window, victim)
		deletePendingForName(pending, victim)
	}
}
