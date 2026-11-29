package task

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidZonePolicy  = errors.New("invalid zone policy")
	ErrTransferDenied     = errors.New("zone transfer denied")
	ErrKeyMismatch        = errors.New("transfer key does not match the zone policy")
	ErrIncrementalDenied  = errors.New("incremental transfer is not enabled for this zone")
	ErrTicketNotFound     = errors.New("transfer ticket not found")
	ErrTicketUsed         = errors.New("transfer ticket already consumed")
	ErrTicketQueued       = errors.New("transfer ticket is still queued behind an active transfer")
	ErrNonMonotonicSerial = errors.New("end serial precedes start serial")
	ErrRecordBudget       = errors.New("record budget exceeded")
	ErrByteBudget         = errors.New("byte budget exceeded")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

const (
	ticketTTL       = 5 * time.Minute
	snapshotVersion = 1
)

// GuardConfig carries the hard transfer budgets shared by every zone.
type GuardConfig struct {
	MaxRecordsPerTransfer int
	MaxBytesPerTransfer   int
	PerClientConcurrency  int
	HistoryLimit          int
}

// ZonePolicy is the admission policy of one zone.
type ZonePolicy struct {
	Zone               string
	AllowedPrefixes    []string
	KeyName            string
	IncrementalAllowed bool
	MaxRecords         int
}

// Ticket is the one shot authorisation handed to an allowed client.
type Ticket struct {
	ID          string
	Zone        string
	Client      string
	Incremental bool
	IssuedAt    time.Time
	ExpiresAt   time.Time
	Used        bool
	Queued      bool
}

// TransferState is the live counter bundle of one running transfer.
type TransferState struct {
	TicketID       string
	Zone           string
	Client         string
	Records        int
	Bytes          int
	Incremental    bool
	StartSerial    uint32
	Finished       bool
	Aborted        string
	KeyGenerations []uint32
}

// TransferResult is the closed record of one transfer.
type TransferResult struct {
	TicketID string
	Zone     string
	Client   string
	Records  int
	Bytes    int
	Outcome  string
	Reason   string
}

// DeltaCheck is the verdict of an incremental serial window.
type DeltaCheck struct {
	Monotonic bool
	Fallback  bool
	Reason    string
}

type zonePolicy struct {
	policy   ZonePolicy
	prefixes []netip.Prefix
}

type ticketRecord struct {
	ticket Ticket
	used   bool
}

type transfer struct {
	state  TransferState
	policy ZonePolicy
}

// ZoneTransferGuard authorises and meters zone transfers.
type ZoneTransferGuard struct {
	cfg GuardConfig
	mu  sync.Mutex

	now        time.Time
	policies   map[string]zonePolicy
	watermarks map[string]uint32
	tickets    map[string]*ticketRecord
	queues     map[string][]string
	transfers  map[string]*transfer
	histories  map[string][]TransferResult
	seq        uint64
}

// NewZoneTransferGuard builds a guard with the given hard budgets.
func NewZoneTransferGuard(cfg GuardConfig) *ZoneTransferGuard {
	return &ZoneTransferGuard{
		cfg:        cfg,
		policies:   make(map[string]zonePolicy),
		watermarks: make(map[string]uint32),
		tickets:    make(map[string]*ticketRecord),
		queues:     make(map[string][]string),
		transfers:  make(map[string]*transfer),
		histories:  make(map[string][]TransferResult),
	}
}

// SetNow injects the clock used for ticket expiry.
func (g *ZoneTransferGuard) SetNow(now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.now = now
}

// SetZonePolicy registers or replaces the policy of one zone.
func (g *ZoneTransferGuard) SetZonePolicy(p ZonePolicy) error {
	parsed, err := parseZonePolicy(p)
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.policies[p.Zone] = parsed
	return nil
}

func parseZonePolicy(p ZonePolicy) (zonePolicy, error) {
	if strings.TrimSpace(p.Zone) == "" {
		return zonePolicy{}, ErrInvalidZonePolicy
	}
	if len(p.AllowedPrefixes) == 0 {
		return zonePolicy{}, ErrInvalidZonePolicy
	}
	if p.MaxRecords <= 0 {
		return zonePolicy{}, ErrInvalidZonePolicy
	}
	prefixes := make([]netip.Prefix, 0, len(p.AllowedPrefixes))
	for _, raw := range p.AllowedPrefixes {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil {
			return zonePolicy{}, ErrInvalidZonePolicy
		}
		prefixes = append(prefixes, prefix)
	}
	cp := p
	cp.AllowedPrefixes = append([]string(nil), p.AllowedPrefixes...)
	return zonePolicy{policy: cp, prefixes: prefixes}, nil
}

// Authorize validates the client and key and issues a one shot ticket.
func (g *ZoneTransferGuard) Authorize(zone, client, keyName string, incremental bool, at time.Time) (Ticket, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.purgeExpiredLocked()

	pol, registered := g.policies[zone]
	allowed := false
	if addr, err := netip.ParseAddr(client); err == nil {
		for _, prefix := range pol.prefixes {
			if prefix.Contains(addr) {
				allowed = true
				break
			}
		}
	}
	if !registered || !allowed {
		return Ticket{}, ErrTransferDenied
	}
	if keyName != pol.policy.KeyName {
		return Ticket{}, ErrKeyMismatch
	}
	if incremental && !pol.policy.IncrementalAllowed {
		return Ticket{}, ErrIncrementalDenied
	}

	issuedAt := at
	if issuedAt.IsZero() {
		issuedAt = g.now
	}
	ticket := Ticket{
		ID:          g.nextTicketIDLocked(),
		Zone:        zone,
		Client:      client,
		Incremental: incremental,
		IssuedAt:    issuedAt,
		ExpiresAt:   issuedAt.Add(ticketTTL),
	}
	if len(g.queues[client]) >= g.concurrencyLimit() {
		ticket.Queued = true
	}
	g.tickets[ticket.ID] = &ticketRecord{ticket: ticket}
	g.queues[client] = append(g.queues[client], ticket.ID)
	return ticket, nil
}

// Begin opens the transfer stream behind one ticket.
func (g *ZoneTransferGuard) Begin(ticketID string, startSerial uint32) (TransferState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.purgeExpiredLocked()

	rec, ok := g.tickets[ticketID]
	if !ok {
		return TransferState{}, ErrTicketNotFound
	}
	if rec.used {
		return TransferState{}, ErrTicketUsed
	}
	position := indexOfString(g.queues[rec.ticket.Client], ticketID)
	if position < 0 {
		return TransferState{}, ErrTicketNotFound
	}
	if position >= g.concurrencyLimit() {
		return TransferState{}, ErrTicketQueued
	}

	rec.used = true
	rec.ticket.Used = true
	state := TransferState{
		TicketID:    ticketID,
		Zone:        rec.ticket.Zone,
		Client:      rec.ticket.Client,
		Incremental: rec.ticket.Incremental,
		StartSerial: startSerial,
	}
	g.transfers[ticketID] = &transfer{state: state, policy: g.policies[rec.ticket.Zone].policy}
	return state, nil
}

// Append adds records and bytes to a running transfer.
func (g *ZoneTransferGuard) Append(ticketID string, records, bytes int) (TransferState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	tr, ok := g.transfers[ticketID]
	if !ok {
		return TransferState{}, g.staleTicketErrorLocked(ticketID)
	}

	tr.state.Records += records
	tr.state.Bytes += bytes

	recordLimit := tr.policy.MaxRecords
	if g.cfg.MaxRecordsPerTransfer > 0 && (recordLimit <= 0 || g.cfg.MaxRecordsPerTransfer < recordLimit) {
		recordLimit = g.cfg.MaxRecordsPerTransfer
	}
	if recordLimit > 0 && tr.state.Records > recordLimit {
		tr.state.Aborted = "record-budget"
		tr.state.Finished = true
		state := tr.state
		g.finalizeLocked(ticketID, tr, "aborted", "record-budget", 0, false)
		return state, ErrRecordBudget
	}
	if g.cfg.MaxBytesPerTransfer > 0 && tr.state.Bytes > g.cfg.MaxBytesPerTransfer {
		tr.state.Aborted = "byte-budget"
		tr.state.Finished = true
		state := tr.state
		g.finalizeLocked(ticketID, tr, "aborted", "byte-budget", 0, false)
		return state, ErrByteBudget
	}
	return tr.state, nil
}

// Finish closes a transfer and advances the zone serial watermark.
func (g *ZoneTransferGuard) Finish(ticketID string, endSerial uint32) (TransferResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	tr, ok := g.transfers[ticketID]
	if !ok {
		return TransferResult{}, g.staleTicketErrorLocked(ticketID)
	}
	tr.state.Finished = true
	return g.finalizeLocked(ticketID, tr, "complete", "", endSerial, true), nil
}

// VerifyDelta checks the monotonicity of an incremental serial window.
func (g *ZoneTransferGuard) VerifyDelta(zone string, startSerial, endSerial uint32) (DeltaCheck, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if endSerial < startSerial {
		return DeltaCheck{Monotonic: false}, ErrNonMonotonicSerial
	}
	if startSerial > g.watermarks[zone] {
		return DeltaCheck{
			Monotonic: true,
			Fallback:  true,
			Reason:    "start serial is ahead of the zone watermark, falling back to a full transfer",
		}, nil
	}
	return DeltaCheck{Monotonic: true}, nil
}

// RotateKey records a key generation switch point inside a running transfer.
func (g *ZoneTransferGuard) RotateKey(ticketID string, generation uint32) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	tr, ok := g.transfers[ticketID]
	if !ok {
		return g.staleTicketErrorLocked(ticketID)
	}
	generations := tr.state.KeyGenerations
	if n := len(generations); n == 0 || generations[n-1] != generation {
		tr.state.KeyGenerations = append(generations, generation)
	}
	return nil
}

// History returns the most recent transfer results of one zone.
func (g *ZoneTransferGuard) History(zone string) []TransferResult {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]TransferResult(nil), g.histories[zone]...)
}

// ActiveStreams returns how many transfers are currently running.
func (g *ZoneTransferGuard) ActiveStreams() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.transfers)
}

type snapshotTicket struct {
	Ticket  Ticket         `json:"ticket"`
	Used    bool           `json:"used"`
	Running *TransferState `json:"running,omitempty"`
	Policy  *ZonePolicy    `json:"policy,omitempty"`
}

type snapshotPayload struct {
	Version    int                         `json:"version"`
	Policies   []ZonePolicy                `json:"policies"`
	Watermarks map[string]uint32           `json:"watermarks"`
	Tickets    []snapshotTicket            `json:"tickets"`
	Histories  map[string][]TransferResult `json:"histories,omitempty"`
}

// Snapshot serialises policies, serial watermarks and live tickets.
func (g *ZoneTransferGuard) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	payload := snapshotPayload{
		Version:    snapshotVersion,
		Watermarks: make(map[string]uint32, len(g.watermarks)),
		Histories:  make(map[string][]TransferResult, len(g.histories)),
	}
	for _, pol := range g.policies {
		payload.Policies = append(payload.Policies, pol.policy)
	}
	for zone, serial := range g.watermarks {
		payload.Watermarks[zone] = serial
	}
	for _, queue := range g.queues {
		for _, ticketID := range queue {
			rec, ok := g.tickets[ticketID]
			if !ok {
				continue
			}
			entry := snapshotTicket{Ticket: rec.ticket, Used: rec.used}
			if tr, running := g.transfers[ticketID]; running {
				state := tr.state
				entry.Running = &state
				policy := tr.policy
				entry.Policy = &policy
			}
			payload.Tickets = append(payload.Tickets, entry)
		}
	}
	for zone, history := range g.histories {
		payload.Histories[zone] = append([]TransferResult(nil), history...)
	}
	return json.Marshal(payload)
}

// Restore replaces policies, serial watermarks and live tickets.
func (g *ZoneTransferGuard) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	policies := make(map[string]zonePolicy, len(payload.Policies))
	for _, p := range payload.Policies {
		parsed, err := parseZonePolicy(p)
		if err != nil {
			return ErrBadSnapshot
		}
		policies[p.Zone] = parsed
	}
	watermarks := make(map[string]uint32, len(payload.Watermarks))
	for zone, serial := range payload.Watermarks {
		watermarks[zone] = serial
	}
	tickets := make(map[string]*ticketRecord, len(payload.Tickets))
	queues := make(map[string][]string)
	transfers := make(map[string]*transfer)
	for _, entry := range payload.Tickets {
		if entry.Ticket.ID == "" {
			return ErrBadSnapshot
		}
		if _, dup := tickets[entry.Ticket.ID]; dup {
			return ErrBadSnapshot
		}
		tickets[entry.Ticket.ID] = &ticketRecord{ticket: entry.Ticket, used: entry.Used}
		queues[entry.Ticket.Client] = append(queues[entry.Ticket.Client], entry.Ticket.ID)
		if entry.Running != nil {
			policy := ZonePolicy{}
			if entry.Policy != nil {
				policy = *entry.Policy
			}
			transfers[entry.Ticket.ID] = &transfer{state: *entry.Running, policy: policy}
		}
	}
	histories := make(map[string][]TransferResult, len(payload.Histories))
	for zone, history := range payload.Histories {
		histories[zone] = append([]TransferResult(nil), history...)
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.policies = policies
	g.watermarks = watermarks
	g.tickets = tickets
	g.queues = queues
	g.transfers = transfers
	g.histories = histories
	return nil
}

func (g *ZoneTransferGuard) finalizeLocked(ticketID string, tr *transfer, outcome, reason string, endSerial uint32, advanceWatermark bool) TransferResult {
	result := TransferResult{
		TicketID: ticketID,
		Zone:     tr.state.Zone,
		Client:   tr.state.Client,
		Records:  tr.state.Records,
		Bytes:    tr.state.Bytes,
		Outcome:  outcome,
		Reason:   reason,
	}
	if advanceWatermark && endSerial > g.watermarks[tr.state.Zone] {
		g.watermarks[tr.state.Zone] = endSerial
	}
	delete(g.transfers, ticketID)
	delete(g.tickets, ticketID)
	g.removeFromQueueLocked(tr.state.Client, ticketID)

	history := append([]TransferResult{result}, g.histories[tr.state.Zone]...)
	if g.cfg.HistoryLimit > 0 && len(history) > g.cfg.HistoryLimit {
		history = history[:g.cfg.HistoryLimit]
	}
	g.histories[tr.state.Zone] = history
	return result
}

func (g *ZoneTransferGuard) staleTicketErrorLocked(ticketID string) error {
	if rec, ok := g.tickets[ticketID]; ok && rec.used {
		return ErrTicketUsed
	}
	return ErrTicketNotFound
}

func (g *ZoneTransferGuard) purgeExpiredLocked() {
	if g.now.IsZero() {
		return
	}
	for id, rec := range g.tickets {
		if rec.used {
			continue
		}
		if g.now.After(rec.ticket.ExpiresAt) {
			delete(g.tickets, id)
			g.removeFromQueueLocked(rec.ticket.Client, id)
		}
	}
}

func (g *ZoneTransferGuard) removeFromQueueLocked(client, ticketID string) {
	queue := g.queues[client]
	for i, id := range queue {
		if id == ticketID {
			queue = append(queue[:i], queue[i+1:]...)
			break
		}
	}
	if len(queue) == 0 {
		delete(g.queues, client)
		return
	}
	g.queues[client] = queue
}

func (g *ZoneTransferGuard) concurrencyLimit() int {
	if g.cfg.PerClientConcurrency < 1 {
		return 1
	}
	return g.cfg.PerClientConcurrency
}

func (g *ZoneTransferGuard) nextTicketIDLocked() string {
	g.seq++
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("ticket-%d", g.seq)
	}
	return fmt.Sprintf("ticket-%d-%s", g.seq, hex.EncodeToString(buf[:]))
}

func indexOfString(list []string, target string) int {
	for i, item := range list {
		if item == target {
			return i
		}
	}
	return -1
}
