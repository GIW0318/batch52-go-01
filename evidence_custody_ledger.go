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
	"time"
)

var (
	ErrInvalidSource     = errors.New("custody: source is required")
	ErrInvalidCollector  = errors.New("custody: collector is required")
	ErrEmptyEvidence     = errors.New("custody: evidence content is required")
	ErrInvalidLocation   = errors.New("custody: storage location is required")
	ErrInvalidSealDigest = errors.New("custody: seal digest is required")
	ErrEvidenceNotFound  = errors.New("custody: evidence not found")
	ErrInvalidState      = errors.New("custody: operation not allowed in current state")
	ErrNotHolder         = errors.New("custody: caller is not the current holder")
	ErrInvalidRecipient  = errors.New("custody: transfer recipient is required")
	ErrTransferPending   = errors.New("custody: a transfer is already pending")
	ErrTransferNotFound  = errors.New("custody: transfer not found")
	ErrEvidenceUnusable  = errors.New("custody: evidence is not usable")
	ErrLoanTooLong       = errors.New("custody: loan exceeds the configured maximum")
	ErrRetentionNotMet   = errors.New("custody: retention period has not elapsed")
	ErrEvidenceDestroyed = errors.New("custody: evidence is destroyed")
	ErrBadSnapshot       = errors.New("custody: malformed snapshot payload")
)

const (
	EvidenceAcquired  = "acquired"
	EvidenceSealed    = "sealed"
	EvidenceOnLoan    = "on_loan"
	EvidenceFrozen    = "frozen"
	EvidenceSuspect   = "suspect"
	EvidenceDestroyed = "destroyed"

	TransferPending   = "pending"
	TransferConfirmed = "confirmed"
	TransferRejected  = "rejected"
)

const (
	eventAcquired          = "acquired"
	eventSealed            = "sealed"
	eventTransferRequested = "transfer_requested"
	eventTransferConfirmed = "transfer_confirmed"
	eventTransferRejected  = "transfer_rejected"
	eventLoaned            = "loaned"
	eventReturned          = "returned"
	eventOverdue           = "overdue"
	eventDestroyed         = "destroyed"
	eventChainBroken       = "chain_broken"
)

const snapshotVersion = 1

const defaultPendingTransferLimit = 64

var custodyIDSequence atomic.Uint64

// CustodyConfig bounds retention, loan length and concurrent loans.
type CustodyConfig struct {
	Retention    time.Duration
	MaxLoan      time.Duration
	MaxOpenLoans int
}

// FileEntry is the digest of one logical file inside an evidence bundle.
type FileEntry struct {
	Name   string
	Digest string
	Size   int64
}

// Acquisition describes how evidence entered custody.
type Acquisition struct {
	Source     string
	Collector  string
	AcquiredAt time.Time
	Content    []byte
	Files      []FileEntry
	Container  string
}

// Evidence is one exhibit and its current custody state.
type Evidence struct {
	ID             string
	Source         string
	Collector      string
	AcquiredAt     time.Time
	ContentDigest  string
	SealDigest     string
	Location       string
	State          string
	Holder         string
	ChainBroken    bool
	Usable         bool
	RetentionUntil time.Time
	Files          []FileEntry
	ManifestDigest string
	DestroyedAt    time.Time
}

// CustodyEvent is one append-only entry of the custody chain.
type CustodyEvent struct {
	Kind   string
	Actor  string
	At     time.Time
	Detail string
	Digest string
}

// Transfer is one two-party handover awaiting the receiver confirmation.
type Transfer struct {
	ID           string
	EvidenceID   string
	From         string
	To           string
	RequestedAt  time.Time
	ConfirmedAt  time.Time
	State        string
	RejectReason string
}

// Loan records a temporary release of evidence.
type Loan struct {
	EvidenceID string
	Holder     string
	Purpose    string
	ReleasedAt time.Time
	DueAt      time.Time
	ReturnedAt time.Time
	Overdue    bool
}

// VerifyResult reports the digest comparison and the first differing offset.
type VerifyResult struct {
	Match      bool
	Expected   string
	Actual     string
	FirstDiff  int
	Incomplete bool
}

// Destruction is the certificate kept after an exhibit is destroyed.
type Destruction struct {
	EvidenceID  string
	Actor       string
	At          time.Time
	Digest      string
	Certificate string
}

type evidenceRecord struct {
	Evidence Evidence
	Content  []byte
}

// EvidenceCustodyLedger stores evidence state, transfers and loans under a
// single lock so every state transition is linearizable.
type EvidenceCustodyLedger struct {
	mu          sync.RWMutex
	cfg         CustodyConfig
	evidence    map[string]*evidenceRecord
	chains      map[string][]CustodyEvent
	transfers   map[string]*Transfer
	loans       map[string]*Loan
	destruction map[string]Destruction
}

func NewEvidenceCustodyLedger(cfg CustodyConfig) *EvidenceCustodyLedger {
	return &EvidenceCustodyLedger{
		cfg:         cfg,
		evidence:    make(map[string]*evidenceRecord),
		chains:      make(map[string][]CustodyEvent),
		transfers:   make(map[string]*Transfer),
		loans:       make(map[string]*Loan),
		destruction: make(map[string]Destruction),
	}
}

func (l *EvidenceCustodyLedger) Acquire(req Acquisition) (Evidence, error) {
	source := strings.TrimSpace(req.Source)
	collector := strings.TrimSpace(req.Collector)
	if source == "" {
		return Evidence{}, ErrInvalidSource
	}
	if collector == "" {
		return Evidence{}, ErrInvalidCollector
	}
	if len(req.Content) == 0 {
		return Evidence{}, ErrEmptyEvidence
	}
	if req.AcquiredAt.IsZero() {
		return Evidence{}, ErrInvalidState
	}

	content := append([]byte(nil), req.Content...)
	files := append([]FileEntry(nil), req.Files...)
	digest := sha256Hex(content)

	l.mu.Lock()
	defer l.mu.Unlock()
	ev := Evidence{
		ID:             newCustodyID("EV"),
		Source:         source,
		Collector:      collector,
		AcquiredAt:     req.AcquiredAt,
		ContentDigest:  digest,
		State:          EvidenceAcquired,
		Holder:         collector,
		Usable:         true,
		RetentionUntil: req.AcquiredAt.Add(l.cfg.Retention),
		Files:          append([]FileEntry(nil), files...),
		ManifestDigest: manifestDigest(files),
	}
	l.evidence[ev.ID] = &evidenceRecord{Evidence: ev, Content: content}
	l.appendEventLocked(ev.ID, eventAcquired, collector, req.AcquiredAt, "source="+source, digest)
	return cloneEvidence(ev), nil
}

func (l *EvidenceCustodyLedger) Seal(evidenceID, sealDigest, location string, at time.Time) (Evidence, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	rec, err := l.evidenceLocked(evidenceID)
	if err != nil {
		return Evidence{}, err
	}
	if rec.Evidence.State != EvidenceAcquired {
		return Evidence{}, ErrInvalidState
	}
	sealDigest = strings.TrimSpace(sealDigest)
	location = strings.TrimSpace(location)
	if sealDigest == "" {
		return Evidence{}, ErrInvalidSealDigest
	}
	if location == "" {
		return Evidence{}, ErrInvalidLocation
	}

	rec.Evidence.SealDigest = sealDigest
	rec.Evidence.Location = location
	rec.Evidence.State = EvidenceSealed
	l.appendEventLocked(evidenceID, eventSealed, rec.Evidence.Holder, at, "location="+location, sealDigest)
	return cloneEvidence(rec.Evidence), nil
}

func (l *EvidenceCustodyLedger) Transfer(evidenceID, from, to string, at time.Time) (Transfer, error) {
	from = strings.TrimSpace(from)
	to = strings.TrimSpace(to)

	l.mu.Lock()
	defer l.mu.Unlock()

	rec, err := l.evidenceLocked(evidenceID)
	if err != nil {
		return Transfer{}, err
	}
	if from != rec.Evidence.Holder {
		return Transfer{}, ErrNotHolder
	}
	if l.hasPendingTransferLocked(evidenceID) {
		return Transfer{}, ErrTransferPending
	}
	if to == "" || to == from {
		return Transfer{}, ErrInvalidRecipient
	}
	if l.pendingTransferCountLocked() >= l.pendingTransferLimitLocked() {
		return Transfer{}, ErrTransferPending
	}

	transfer := &Transfer{
		ID:          newCustodyID("TR"),
		EvidenceID:  evidenceID,
		From:        from,
		To:          to,
		RequestedAt: at,
		State:       TransferPending,
	}
	l.transfers[transfer.ID] = transfer
	l.appendEventLocked(evidenceID, eventTransferRequested, from, at, "to="+to, contentDigest(rec.Evidence))
	return *transfer, nil
}

func (l *EvidenceCustodyLedger) ConfirmTransfer(transferID, holder string, at time.Time) (Transfer, error) {
	holder = strings.TrimSpace(holder)

	l.mu.Lock()
	defer l.mu.Unlock()

	transfer, ok := l.transfers[transferID]
	if !ok {
		return Transfer{}, ErrTransferNotFound
	}
	rec, err := l.evidenceLocked(transfer.EvidenceID)
	if err != nil {
		return Transfer{}, err
	}
	if transfer.State != TransferPending {
		return Transfer{}, ErrInvalidState
	}
	if holder != transfer.To {
		return Transfer{}, ErrNotHolder
	}
	if rec.Evidence.Holder != transfer.From {
		return Transfer{}, ErrInvalidState
	}
	if _, onLoan := l.loans[transfer.EvidenceID]; onLoan || rec.Evidence.State == EvidenceOnLoan {
		return Transfer{}, ErrInvalidState
	}

	transfer.State = TransferConfirmed
	transfer.ConfirmedAt = at
	rec.Evidence.Holder = transfer.To
	l.appendEventLocked(transfer.EvidenceID, eventTransferConfirmed, transfer.To, at, "from="+transfer.From, contentDigest(rec.Evidence))
	delete(l.transfers, transferID)
	return *transfer, nil
}

func (l *EvidenceCustodyLedger) RejectTransfer(transferID, holder, reason string, at time.Time) error {
	holder = strings.TrimSpace(holder)

	l.mu.Lock()
	defer l.mu.Unlock()

	transfer, ok := l.transfers[transferID]
	if !ok {
		return ErrTransferNotFound
	}
	rec, err := l.evidenceLocked(transfer.EvidenceID)
	if err != nil {
		return err
	}
	if transfer.State != TransferPending {
		return ErrInvalidState
	}
	if holder != transfer.To {
		return ErrNotHolder
	}

	transfer.State = TransferRejected
	transfer.RejectReason = reason
	l.appendEventLocked(transfer.EvidenceID, eventTransferRejected, holder, at, "reason="+reason, contentDigest(rec.Evidence))
	delete(l.transfers, transferID)
	return nil
}

func (l *EvidenceCustodyLedger) Verify(evidenceID string, content []byte) (VerifyResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	rec, err := l.evidenceLocked(evidenceID)
	if err != nil {
		return VerifyResult{}, err
	}

	actual := sha256Hex(content)
	result := VerifyResult{
		Expected: rec.Evidence.ContentDigest,
		Actual:   actual,
		Match:    actual == rec.Evidence.ContentDigest,
	}
	if !result.Match {
		result.FirstDiff = firstDifference(rec.Content, content)
	}

	filesOK, incomplete, fileFirstDiff := verifyFiles(rec.Evidence.Files, content)
	if incomplete {
		result.Incomplete = true
		result.Match = false
		if fileFirstDiff >= 0 && (result.FirstDiff == 0 || fileFirstDiff < result.FirstDiff) {
			result.FirstDiff = fileFirstDiff
		}
	} else if !filesOK {
		result.Match = false
		if result.FirstDiff == 0 && fileFirstDiff > 0 {
			result.FirstDiff = fileFirstDiff
		}
	}

	if !result.Match {
		rec.Evidence.Usable = false
		if !result.Incomplete {
			rec.Evidence.State = EvidenceSuspect
		}
		return result, nil
	}

	if rec.Evidence.State != EvidenceFrozen &&
		rec.Evidence.State != EvidenceSuspect &&
		rec.Evidence.State != EvidenceDestroyed {
		rec.Evidence.Usable = !rec.Evidence.ChainBroken
	}
	return result, nil
}

func (l *EvidenceCustodyLedger) Release(evidenceID, holder, purpose string, at, dueAt time.Time) (Loan, error) {
	holder = strings.TrimSpace(holder)
	purpose = strings.TrimSpace(purpose)

	l.mu.Lock()
	defer l.mu.Unlock()

	rec, err := l.evidenceLocked(evidenceID)
	if err != nil {
		return Loan{}, err
	}
	if holder != rec.Evidence.Holder {
		return Loan{}, ErrNotHolder
	}
	if rec.Evidence.State != EvidenceSealed {
		if rec.Evidence.State == EvidenceFrozen || rec.Evidence.State == EvidenceSuspect || rec.Evidence.ChainBroken {
			return Loan{}, ErrEvidenceUnusable
		}
		return Loan{}, ErrInvalidState
	}
	if !rec.Evidence.Usable || rec.Evidence.ChainBroken {
		return Loan{}, ErrEvidenceUnusable
	}
	if !dueAt.After(at) || (l.cfg.MaxLoan > 0 && dueAt.Sub(at) > l.cfg.MaxLoan) {
		return Loan{}, ErrLoanTooLong
	}
	if l.cfg.MaxOpenLoans > 0 && len(l.loans) >= l.cfg.MaxOpenLoans {
		return Loan{}, ErrInvalidState
	}

	loan := &Loan{
		EvidenceID: evidenceID,
		Holder:     holder,
		Purpose:    purpose,
		ReleasedAt: at,
		DueAt:      dueAt,
	}
	l.loans[evidenceID] = loan
	rec.Evidence.State = EvidenceOnLoan
	l.appendEventLocked(evidenceID, eventLoaned, holder, at, "purpose="+purpose, contentDigest(rec.Evidence))
	return *loan, nil
}

func (l *EvidenceCustodyLedger) Return(evidenceID, holder string, at time.Time) (Evidence, error) {
	holder = strings.TrimSpace(holder)

	l.mu.Lock()
	defer l.mu.Unlock()

	rec, err := l.evidenceLocked(evidenceID)
	if err != nil {
		return Evidence{}, err
	}
	loan, ok := l.loans[evidenceID]
	if !ok {
		return Evidence{}, ErrInvalidState
	}
	if holder != rec.Evidence.Holder || holder != loan.Holder {
		return Evidence{}, ErrNotHolder
	}
	if at.Before(loan.ReleasedAt) {
		return Evidence{}, ErrInvalidState
	}

	wasFrozen := rec.Evidence.State == EvidenceFrozen
	wasSuspect := rec.Evidence.State == EvidenceSuspect
	late := at.After(loan.DueAt)
	loan.ReturnedAt = at
	if late {
		loan.Overdue = true
	}
	delete(l.loans, evidenceID)

	switch {
	case wasFrozen:
		rec.Evidence.State = EvidenceFrozen
		rec.Evidence.Usable = false
	case wasSuspect:
		rec.Evidence.State = EvidenceSuspect
		rec.Evidence.Usable = false
	case late:
		rec.Evidence.State = EvidenceFrozen
		rec.Evidence.Usable = false
	default:
		rec.Evidence.State = EvidenceSealed
		rec.Evidence.Usable = rec.Evidence.Usable && !rec.Evidence.ChainBroken
	}
	l.appendEventLocked(evidenceID, eventReturned, holder, at, "returned", contentDigest(rec.Evidence))
	return cloneEvidence(rec.Evidence), nil
}

func (l *EvidenceCustodyLedger) Overdue(now time.Time) []Evidence {
	l.mu.Lock()
	defer l.mu.Unlock()

	type overdueItem struct {
		id   string
		loan *Loan
	}
	items := make([]overdueItem, 0)
	for id, loan := range l.loans {
		if loan.ReturnedAt.IsZero() && now.After(loan.DueAt) {
			items = append(items, overdueItem{id: id, loan: loan})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].loan.DueAt.Equal(items[j].loan.DueAt) {
			return items[i].id < items[j].id
		}
		return items[i].loan.DueAt.Before(items[j].loan.DueAt)
	})

	out := make([]Evidence, 0, len(items))
	for _, item := range items {
		rec, ok := l.evidence[item.id]
		if !ok || rec.Evidence.State == EvidenceDestroyed {
			continue
		}
		firstFreeze := !item.loan.Overdue
		item.loan.Overdue = true
		rec.Evidence.State = EvidenceFrozen
		rec.Evidence.Usable = false
		if firstFreeze {
			l.appendEventLocked(item.id, eventOverdue, "system", now, "loan overdue", contentDigest(rec.Evidence))
		}
		out = append(out, cloneEvidence(rec.Evidence))
	}
	return out
}

func (l *EvidenceCustodyLedger) Destroy(evidenceID, actor string, at time.Time) (Destruction, error) {
	actor = strings.TrimSpace(actor)

	l.mu.Lock()
	defer l.mu.Unlock()

	rec, err := l.evidenceLocked(evidenceID)
	if err != nil {
		return Destruction{}, err
	}
	if at.Before(rec.Evidence.RetentionUntil) {
		return Destruction{}, ErrRetentionNotMet
	}
	if _, onLoan := l.loans[evidenceID]; onLoan || rec.Evidence.State == EvidenceOnLoan {
		return Destruction{}, ErrInvalidState
	}
	digest := contentDigest(rec.Evidence)
	destruction := Destruction{
		EvidenceID:  evidenceID,
		Actor:       actor,
		At:          at,
		Digest:      digest,
		Certificate: fmt.Sprintf("destroyed:%s:%s:%s:%s", evidenceID, actor, digest, at.UTC().Format(time.RFC3339Nano)),
	}
	l.destruction[evidenceID] = destruction
	rec.Evidence.State = EvidenceDestroyed
	rec.Evidence.DestroyedAt = at
	rec.Evidence.Usable = false

	for id, transfer := range l.transfers {
		if transfer.EvidenceID != evidenceID {
			continue
		}
		transfer.State = TransferRejected
		transfer.RejectReason = "evidence destroyed"
		// Keep the resolved record so a late Confirm/Reject can still resolve the
		// evidence id and report that the evidence has been destroyed.
		l.transfers[id] = transfer
	}
	l.appendEventLocked(evidenceID, eventDestroyed, actor, at, "certificate issued", digest)
	return destruction, nil
}

func (l *EvidenceCustodyLedger) Get(evidenceID string) (Evidence, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	rec, ok := l.evidence[evidenceID]
	if !ok {
		return Evidence{}, false
	}
	return cloneEvidence(rec.Evidence), true
}

func (l *EvidenceCustodyLedger) Chain(evidenceID string) []CustodyEvent {
	l.mu.RLock()
	defer l.mu.RUnlock()

	chain := l.chains[evidenceID]
	return append([]CustodyEvent(nil), chain...)
}

func (l *EvidenceCustodyLedger) PendingTransfers() []Transfer {
	l.mu.RLock()
	defer l.mu.RUnlock()

	out := make([]Transfer, 0, len(l.transfers))
	for _, transfer := range l.transfers {
		if transfer.State == TransferPending {
			out = append(out, *transfer)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RequestedAt.Equal(out[j].RequestedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].RequestedAt.Before(out[j].RequestedAt)
	})
	return out
}

func (l *EvidenceCustodyLedger) ReportUnregisteredTransfer(evidenceID, note string, at time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	rec, err := l.evidenceLocked(evidenceID)
	if err != nil {
		return err
	}
	rec.Evidence.ChainBroken = true
	rec.Evidence.Usable = false
	l.appendEventLocked(evidenceID, eventChainBroken, "audit", at, note, contentDigest(rec.Evidence))
	return nil
}

type evidenceSnapshot struct {
	Evidence Evidence `json:"evidence"`
	Content  []byte   `json:"content"`
}

type ledgerSnapshot struct {
	Config      CustodyConfig               `json:"config"`
	Evidence    map[string]evidenceSnapshot `json:"evidence"`
	Chains      map[string][]CustodyEvent   `json:"chains"`
	Transfers   map[string]Transfer         `json:"transfers"`
	Loans       map[string]Loan             `json:"loans"`
	Destruction map[string]Destruction      `json:"destruction"`
}

type snapshotEnvelope struct {
	Version  int    `json:"version"`
	Checksum string `json:"checksum"`
	Payload  []byte `json:"payload"`
}

func (l *EvidenceCustodyLedger) Snapshot() ([]byte, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	state := ledgerSnapshot{
		Config:      l.cfg,
		Evidence:    make(map[string]evidenceSnapshot, len(l.evidence)),
		Chains:      make(map[string][]CustodyEvent, len(l.chains)),
		Transfers:   make(map[string]Transfer, len(l.transfers)),
		Loans:       make(map[string]Loan, len(l.loans)),
		Destruction: make(map[string]Destruction, len(l.destruction)),
	}
	for id, rec := range l.evidence {
		state.Evidence[id] = evidenceSnapshot{
			Evidence: cloneEvidence(rec.Evidence),
			Content:  append([]byte(nil), rec.Content...),
		}
	}
	for id, chain := range l.chains {
		state.Chains[id] = append([]CustodyEvent(nil), chain...)
	}
	for id, transfer := range l.transfers {
		state.Transfers[id] = *transfer
	}
	for id, loan := range l.loans {
		state.Loans[id] = *loan
	}
	for id, destruction := range l.destruction {
		state.Destruction[id] = destruction
	}

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Payload:  payload,
	}
	return json.Marshal(envelope)
}

func (l *EvidenceCustodyLedger) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if !strings.EqualFold(envelope.Checksum, hex.EncodeToString(sum[:])) {
		return ErrBadSnapshot
	}

	var state ledgerSnapshot
	if err := json.Unmarshal(envelope.Payload, &state); err != nil {
		return ErrBadSnapshot
	}

	evidence, chains, transfers, loans, destruction, err := validateSnapshot(state)
	if err != nil {
		return ErrBadSnapshot
	}

	l.mu.Lock()
	l.cfg = state.Config
	l.evidence = evidence
	l.chains = chains
	l.transfers = transfers
	l.loans = loans
	l.destruction = destruction
	l.mu.Unlock()
	return nil
}

func validateSnapshot(state ledgerSnapshot) (map[string]*evidenceRecord, map[string][]CustodyEvent, map[string]*Transfer, map[string]*Loan, map[string]Destruction, error) {
	if state.Config.Retention < 0 || state.Config.MaxLoan < 0 || state.Config.MaxOpenLoans < 0 {
		return nil, nil, nil, nil, nil, ErrBadSnapshot
	}
	if state.Evidence == nil {
		state.Evidence = make(map[string]evidenceSnapshot)
	}
	if state.Chains == nil {
		state.Chains = make(map[string][]CustodyEvent)
	}
	if state.Transfers == nil {
		state.Transfers = make(map[string]Transfer)
	}
	if state.Loans == nil {
		state.Loans = make(map[string]Loan)
	}
	if state.Destruction == nil {
		state.Destruction = make(map[string]Destruction)
	}

	evidence := make(map[string]*evidenceRecord, len(state.Evidence))
	for id, snapshot := range state.Evidence {
		ev := snapshot.Evidence
		if id == "" || ev.ID != id || ev.Holder == "" || !validEvidenceState(ev.State) {
			return nil, nil, nil, nil, nil, ErrBadSnapshot
		}
		if len(snapshot.Content) == 0 || sha256Hex(snapshot.Content) != ev.ContentDigest {
			return nil, nil, nil, nil, nil, ErrBadSnapshot
		}
		if manifestDigest(ev.Files) != ev.ManifestDigest {
			return nil, nil, nil, nil, nil, ErrBadSnapshot
		}
		evidence[id] = &evidenceRecord{
			Evidence: cloneEvidence(ev),
			Content:  append([]byte(nil), snapshot.Content...),
		}
	}

	chains := make(map[string][]CustodyEvent, len(state.Chains))
	for id, chain := range state.Chains {
		if _, ok := evidence[id]; !ok {
			return nil, nil, nil, nil, nil, ErrBadSnapshot
		}
		copied := append([]CustodyEvent(nil), chain...)
		for i := 1; i < len(copied); i++ {
			if copied[i].At.Before(copied[i-1].At) {
				return nil, nil, nil, nil, nil, ErrBadSnapshot
			}
		}
		chains[id] = copied
	}
	for id := range evidence {
		chain, ok := chains[id]
		if !ok || len(chain) == 0 {
			return nil, nil, nil, nil, nil, ErrBadSnapshot
		}
	}

	transfers := make(map[string]*Transfer, len(state.Transfers))
	pendingByEvidence := make(map[string]int)
	pendingTotal := 0
	pendingLimit := state.Config.MaxOpenLoans
	if pendingLimit <= 0 {
		pendingLimit = defaultPendingTransferLimit
	}
	for id, transfer := range state.Transfers {
		if id == "" || transfer.ID != id {
			return nil, nil, nil, nil, nil, ErrBadSnapshot
		}
		rec, ok := evidence[transfer.EvidenceID]
		if !ok {
			return nil, nil, nil, nil, nil, ErrBadSnapshot
		}
		if transfer.From == "" || transfer.To == "" || transfer.From == transfer.To || rec.Evidence.Holder != transfer.From {
			return nil, nil, nil, nil, nil, ErrBadSnapshot
		}
		switch transfer.State {
		case TransferPending:
			if rec.Evidence.State == EvidenceDestroyed {
				return nil, nil, nil, nil, nil, ErrBadSnapshot
			}
			pendingByEvidence[transfer.EvidenceID]++
			if pendingByEvidence[transfer.EvidenceID] > 1 {
				return nil, nil, nil, nil, nil, ErrBadSnapshot
			}
			pendingTotal++
			if pendingTotal > pendingLimit {
				return nil, nil, nil, nil, nil, ErrBadSnapshot
			}
		case TransferRejected:
			if rec.Evidence.State != EvidenceDestroyed {
				return nil, nil, nil, nil, nil, ErrBadSnapshot
			}
		default:
			return nil, nil, nil, nil, nil, ErrBadSnapshot
		}
		copied := transfer
		transfers[id] = &copied
	}

	loans := make(map[string]*Loan, len(state.Loans))
	if state.Config.MaxOpenLoans > 0 && len(state.Loans) > state.Config.MaxOpenLoans {
		return nil, nil, nil, nil, nil, ErrBadSnapshot
	}
	for id, loan := range state.Loans {
		rec, ok := evidence[id]
		if !ok || rec.Evidence.State == EvidenceDestroyed {
			return nil, nil, nil, nil, nil, ErrBadSnapshot
		}
		if loan.EvidenceID != id || loan.Holder == "" || loan.Holder != rec.Evidence.Holder || !loan.ReturnedAt.IsZero() {
			return nil, nil, nil, nil, nil, ErrBadSnapshot
		}
		if rec.Evidence.State != EvidenceOnLoan && rec.Evidence.State != EvidenceFrozen && rec.Evidence.State != EvidenceSuspect {
			return nil, nil, nil, nil, nil, ErrBadSnapshot
		}
		copied := loan
		loans[id] = &copied
	}

	destruction := make(map[string]Destruction, len(state.Destruction))
	for id, cert := range state.Destruction {
		rec, ok := evidence[id]
		if !ok || rec.Evidence.State != EvidenceDestroyed || cert.EvidenceID != id || cert.Certificate == "" {
			return nil, nil, nil, nil, nil, ErrBadSnapshot
		}
		destruction[id] = cert
	}
	for id, rec := range evidence {
		if rec.Evidence.State == EvidenceDestroyed {
			if _, ok := destruction[id]; !ok {
				return nil, nil, nil, nil, nil, ErrBadSnapshot
			}
		}
	}
	return evidence, chains, transfers, loans, destruction, nil
}

func (l *EvidenceCustodyLedger) evidenceLocked(evidenceID string) (*evidenceRecord, error) {
	rec, ok := l.evidence[evidenceID]
	if !ok {
		return nil, ErrEvidenceNotFound
	}
	if rec.Evidence.State == EvidenceDestroyed {
		return nil, ErrEvidenceDestroyed
	}
	return rec, nil
}

func (l *EvidenceCustodyLedger) hasPendingTransferLocked(evidenceID string) bool {
	for _, transfer := range l.transfers {
		if transfer.EvidenceID == evidenceID && transfer.State == TransferPending {
			return true
		}
	}
	return false
}

func (l *EvidenceCustodyLedger) pendingTransferCountLocked() int {
	count := 0
	for _, transfer := range l.transfers {
		if transfer.State == TransferPending {
			count++
		}
	}
	return count
}

func (l *EvidenceCustodyLedger) pendingTransferLimitLocked() int {
	if l.cfg.MaxOpenLoans > 0 {
		return l.cfg.MaxOpenLoans
	}
	return defaultPendingTransferLimit
}

func (l *EvidenceCustodyLedger) appendEventLocked(evidenceID, kind, actor string, at time.Time, detail, digest string) {
	chain := l.chains[evidenceID]
	if len(chain) > 0 && at.Before(chain[len(chain)-1].At) {
		at = chain[len(chain)-1].At
	}
	if at.IsZero() {
		if len(chain) > 0 {
			at = chain[len(chain)-1].At
		} else {
			at = time.Now().UTC()
		}
	}
	l.chains[evidenceID] = append(chain, CustodyEvent{
		Kind:   kind,
		Actor:  actor,
		At:     at,
		Detail: detail,
		Digest: digest,
	})
}

func contentDigest(ev Evidence) string {
	if ev.ContentDigest != "" {
		return ev.ContentDigest
	}
	return ev.SealDigest
}

func cloneEvidence(ev Evidence) Evidence {
	ev.Files = append([]FileEntry(nil), ev.Files...)
	return ev
}

func sha256Hex(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func manifestDigest(files []FileEntry) string {
	if len(files) == 0 {
		return ""
	}
	h := sha256.New()
	for _, file := range files {
		fmt.Fprintf(h, "%d:%s:%d:%s:%d\n", len(file.Name), file.Name, len(file.Digest), file.Digest, file.Size)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func verifyFiles(files []FileEntry, content []byte) (ok bool, incomplete bool, firstDiff int) {
	if len(files) == 0 {
		return true, false, -1
	}
	var total int64
	for _, file := range files {
		if file.Size < 0 {
			return false, true, -1
		}
		total += file.Size
	}
	if total == 0 {
		return true, false, -1
	}
	if int64(len(content)) < total {
		return false, true, len(content)
	}

	ok = true
	firstDiff = -1
	offset := 0
	for _, file := range files {
		end := offset + int(file.Size)
		if end > len(content) {
			return false, true, len(content)
		}
		if !strings.EqualFold(sha256Hex(content[offset:end]), strings.TrimSpace(file.Digest)) {
			ok = false
			if firstDiff == -1 {
				firstDiff = offset
			}
		}
		offset = end
	}
	return ok, false, firstDiff
}

func firstDifference(expected, actual []byte) int {
	limit := len(expected)
	if len(actual) < limit {
		limit = len(actual)
	}
	for i := 0; i < limit; i++ {
		if expected[i] != actual[i] {
			return i
		}
	}
	if len(expected) != len(actual) {
		return limit
	}
	return 0
}

func validEvidenceState(state string) bool {
	switch state {
	case EvidenceAcquired, EvidenceSealed, EvidenceOnLoan, EvidenceFrozen, EvidenceSuspect, EvidenceDestroyed:
		return true
	default:
		return false
	}
}

func newCustodyID(prefix string) string {
	return fmt.Sprintf("%s-%x-%x", prefix, time.Now().UTC().UnixNano(), custodyIDSequence.Add(1))
}
