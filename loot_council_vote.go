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
	ErrNotLeader     = errors.New("caller is not the loot leader")
	ErrInvalidItem   = errors.New("invalid item id")
	ErrInvalidMember = errors.New("invalid member id")
	ErrInvalidAmount = errors.New("bid amount must be positive")
	ErrInvalidWeight = errors.New("attendance weight must not be negative")
	ErrUnknownMember = errors.New("member is not registered")
	ErrItemNotFound  = errors.New("item not found")
	ErrItemClosed    = errors.New("bidding already closed")
	ErrBidLimit      = errors.New("bid limit reached for item")
	ErrNoCandidates  = errors.New("no eligible candidates")
	ErrAwardExpired  = errors.New("pending award expired")
	ErrNotWinner     = errors.New("member is not the pending winner")
	ErrAlreadyActed  = errors.New("member already declined or forfeited")
	ErrBadSnapshot   = errors.New("malformed snapshot payload")
)

// CouncilConfig carries the leader, bid cap and award ttl.
type CouncilConfig struct {
	LeaderID       string
	MaxBidsPerItem int
	AwardTTL       time.Duration
}

// Bid is one submitted bid.
type Bid struct {
	ItemID      string
	MemberID    string
	Amount      int
	Reason      string
	SubmittedAt time.Time
	Late        bool
}

// BidView is one bid as it appears in the ranked history.
type BidView struct {
	Rank       int
	MemberID   string
	Amount     int
	Weight     int
	WeeklyWins int
	Reason     string
	Late       bool
}

// AwardState is the lifecycle state of a pending or decided award.
type AwardState string

const (
	AwardPending    AwardState = "pending"
	AwardAccepted   AwardState = "accepted"
	AwardForfeited  AwardState = "forfeited"
	AwardUnassigned AwardState = "unassigned"
)

// Award is one item decision.
type Award struct {
	ItemID   string
	MemberID string
	State    AwardState
	Deadline time.Time
	Rank     int
}

// ItemState is the public snapshot of one loot item.
type ItemState struct {
	ItemID   string
	Open     bool
	Closed   bool
	WinnerID string
	Pending  bool
}

type memberRecord struct {
	id     string
	seq    int
	weight int
	wins   int
}

type rankedCandidate struct {
	memberID string
	amount   int
	reason   string
	weight   int
	wins     int
	rank     int
}

type lootItem struct {
	id         string
	open       bool
	closed     bool
	openedAt   time.Time
	closedAt   time.Time
	bids       map[string]Bid
	lateBids   []Bid
	candidates []rankedCandidate
	excluded   map[string]bool
	pending    bool
	pool       bool
	assigned   bool
	award      Award
}

// LootCouncilVote runs the bid window and the deterministic total order.
type LootCouncilVote struct {
	mu      sync.RWMutex
	cfg     CouncilConfig
	members map[string]*memberRecord
	items   map[string]*lootItem
	nextSeq int
}

func NewLootCouncilVote(cfg CouncilConfig) *LootCouncilVote {
	return &LootCouncilVote{
		cfg:     cfg,
		members: make(map[string]*memberRecord),
		items:   make(map[string]*lootItem),
	}
}

func blank(value string) bool {
	return strings.TrimSpace(value) == ""
}

func (v *LootCouncilVote) initLocked() {
	if v.members == nil {
		v.members = make(map[string]*memberRecord)
	}
	if v.items == nil {
		v.items = make(map[string]*lootItem)
	}
}

func awardDeadline(at time.Time, ttl time.Duration) time.Time {
	if ttl < 0 {
		ttl = 0
	}
	return at.Add(ttl)
}

func itemState(item *lootItem) ItemState {
	return ItemState{
		ItemID:   item.id,
		Open:     item.open,
		Closed:   item.closed,
		WinnerID: item.award.MemberID,
		Pending:  item.pending,
	}
}

func (v *LootCouncilVote) OpenItem(itemID, leaderID string, at time.Time) (ItemState, error) {
	if leaderID != v.cfg.LeaderID {
		return ItemState{}, ErrNotLeader
	}
	if blank(itemID) {
		return ItemState{}, ErrInvalidItem
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	v.initLocked()

	if item, ok := v.items[itemID]; ok {
		return itemState(item), nil
	}

	item := &lootItem{
		id:       itemID,
		open:     true,
		openedAt: at,
		bids:     make(map[string]Bid),
		excluded: make(map[string]bool),
	}
	v.items[itemID] = item
	return itemState(item), nil
}

func (v *LootCouncilVote) Bid(itemID, memberID string, amount int, reason string, at time.Time) (Bid, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.initLocked()

	item, ok := v.items[itemID]
	if !ok {
		return Bid{}, ErrItemNotFound
	}
	if blank(memberID) {
		return Bid{}, ErrInvalidMember
	}
	if _, ok := v.members[memberID]; !ok {
		return Bid{}, ErrUnknownMember
	}
	if amount <= 0 {
		return Bid{}, ErrInvalidAmount
	}

	bid := Bid{
		ItemID:      itemID,
		MemberID:    memberID,
		Amount:      amount,
		Reason:      reason,
		SubmittedAt: at,
	}

	if item.closed {
		if !v.hasBidderLocked(item, memberID) && v.distinctBiddersLocked(item) >= v.cfg.MaxBidsPerItem {
			return Bid{}, ErrBidLimit
		}
		bid.Late = true
		item.lateBids = append(item.lateBids, bid)
		return bid, ErrItemClosed
	}

	if _, exists := item.bids[memberID]; !exists && len(item.bids) >= v.cfg.MaxBidsPerItem {
		return Bid{}, ErrBidLimit
	}
	item.bids[memberID] = bid
	return bid, nil
}

func (v *LootCouncilVote) hasBidderLocked(item *lootItem, memberID string) bool {
	if _, ok := item.bids[memberID]; ok {
		return true
	}
	for _, bid := range item.lateBids {
		if bid.MemberID == memberID {
			return true
		}
	}
	return false
}

func (v *LootCouncilVote) distinctBiddersLocked(item *lootItem) int {
	seen := make(map[string]struct{}, len(item.bids))
	for memberID := range item.bids {
		seen[memberID] = struct{}{}
	}
	for _, bid := range item.lateBids {
		seen[bid.MemberID] = struct{}{}
	}
	return len(seen)
}

func (v *LootCouncilVote) CloseItem(itemID string, at time.Time) (Award, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.initLocked()

	item, ok := v.items[itemID]
	if !ok {
		return Award{}, ErrItemNotFound
	}
	if item.closed {
		return item.award, nil
	}
	if len(item.bids) == 0 {
		return Award{}, ErrNoCandidates
	}

	candidates := make([]rankedCandidate, 0, len(item.bids))
	for _, bid := range item.bids {
		member := v.members[bid.MemberID]
		candidates = append(candidates, rankedCandidate{
			memberID: bid.MemberID,
			amount:   bid.Amount,
			reason:   bid.Reason,
			weight:   member.weight,
			wins:     member.wins,
		})
	}
	sort.Slice(candidates, func(i, j int) bool {
		return v.candidateLessLocked(candidates[i], candidates[j])
	})
	for i := range candidates {
		candidates[i].rank = i + 1
	}

	item.open = false
	item.closed = true
	item.closedAt = at
	item.candidates = candidates
	item.pending = true
	item.pool = false
	item.assigned = false
	item.award = Award{
		ItemID:   item.id,
		MemberID: candidates[0].memberID,
		State:    AwardPending,
		Deadline: awardDeadline(at, v.cfg.AwardTTL),
		Rank:     candidates[0].rank,
	}
	return item.award, nil
}

func (v *LootCouncilVote) candidateLessLocked(a, b rankedCandidate) bool {
	if a.weight != b.weight {
		return a.weight > b.weight
	}
	if a.wins != b.wins {
		return a.wins < b.wins
	}
	if a.amount != b.amount {
		return a.amount > b.amount
	}
	aseq := v.members[a.memberID].seq
	bseq := v.members[b.memberID].seq
	if aseq != bseq {
		return aseq < bseq
	}
	return a.memberID < b.memberID
}

func (v *LootCouncilVote) advanceLocked(item *lootItem, at time.Time) Award {
	for _, candidate := range item.candidates {
		if item.excluded[candidate.memberID] {
			continue
		}
		item.pending = true
		item.pool = false
		item.assigned = false
		item.award = Award{
			ItemID:   item.id,
			MemberID: candidate.memberID,
			State:    AwardPending,
			Deadline: awardDeadline(at, v.cfg.AwardTTL),
			Rank:     candidate.rank,
		}
		return item.award
	}

	item.pending = false
	item.pool = true
	item.assigned = false
	item.award = Award{
		ItemID: item.id,
		State:  AwardUnassigned,
	}
	return item.award
}

func (v *LootCouncilVote) Accept(itemID, memberID string, at time.Time) (Award, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.initLocked()

	item, ok := v.items[itemID]
	if !ok {
		return Award{}, ErrItemNotFound
	}
	if !item.pending || item.award.State != AwardPending || item.award.MemberID != memberID {
		return Award{}, ErrNotWinner
	}
	if !at.Before(item.award.Deadline) {
		return Award{}, ErrAwardExpired
	}

	member := v.members[memberID]
	member.wins++
	item.pending = false
	item.award.State = AwardAccepted
	return item.award, nil
}

func (v *LootCouncilVote) Decline(itemID, memberID string, at time.Time) (Award, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.initLocked()

	item, ok := v.items[itemID]
	if !ok {
		return Award{}, ErrItemNotFound
	}
	if item.excluded[memberID] {
		return Award{}, ErrAlreadyActed
	}
	if !item.pending || item.award.State != AwardPending || item.award.MemberID != memberID {
		return Award{}, ErrNotWinner
	}

	item.excluded[memberID] = true
	return v.advanceLocked(item, at), nil
}

func (v *LootCouncilVote) Forfeit(itemID, memberID string, at time.Time) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.initLocked()

	item, ok := v.items[itemID]
	if !ok {
		return ErrItemNotFound
	}
	if item.excluded[memberID] {
		return ErrAlreadyActed
	}

	if item.pending && item.award.State == AwardPending {
		if item.award.MemberID != memberID {
			return ErrNotWinner
		}
		item.excluded[memberID] = true
		v.advanceLocked(item, at)
		return nil
	}

	if item.award.State != AwardAccepted || item.assigned || item.award.MemberID != memberID {
		return ErrNotWinner
	}

	if member := v.members[memberID]; member != nil && member.wins > 0 {
		member.wins--
	}
	item.excluded[memberID] = true
	item.award.State = AwardForfeited
	v.advanceLocked(item, at)
	return nil
}

func (v *LootCouncilVote) Assign(itemID, leaderID, memberID string, at time.Time) (Award, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.initLocked()

	item, ok := v.items[itemID]
	if !ok {
		return Award{}, ErrItemNotFound
	}
	if leaderID != v.cfg.LeaderID {
		return Award{}, ErrNotLeader
	}
	if blank(memberID) {
		return Award{}, ErrInvalidMember
	}
	if !item.pool || item.pending || item.assigned || item.award.State != AwardUnassigned {
		return Award{}, ErrNotWinner
	}

	item.pending = false
	item.pool = false
	item.assigned = true
	item.award = Award{
		ItemID:   item.id,
		MemberID: memberID,
		State:    AwardAccepted,
	}
	return item.award, nil
}

func (v *LootCouncilVote) ExpirePending(at time.Time) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.initLocked()

	itemIDs := make([]string, 0, len(v.items))
	for itemID := range v.items {
		itemIDs = append(itemIDs, itemID)
	}
	sort.Strings(itemIDs)

	expired := 0
	for _, itemID := range itemIDs {
		item := v.items[itemID]
		if !item.pending || item.award.State != AwardPending || at.Before(item.award.Deadline) {
			continue
		}
		item.excluded[item.award.MemberID] = true
		v.advanceLocked(item, at)
		expired++
	}
	return expired
}

func (v *LootCouncilVote) History(itemID string) []BidView {
	v.mu.RLock()
	defer v.mu.RUnlock()

	item, ok := v.items[itemID]
	if !ok {
		return []BidView{}
	}
	if !item.closed {
		return v.openHistoryLocked(item)
	}

	views := make(map[string]BidView, len(item.candidates))
	for _, candidate := range item.candidates {
		views[candidate.memberID] = BidView{
			Rank:       candidate.rank,
			MemberID:   candidate.memberID,
			Amount:     candidate.amount,
			Weight:     candidate.weight,
			WeeklyWins: candidate.wins,
			Reason:     candidate.reason,
		}
	}
	for _, bid := range item.lateBids {
		view, exists := views[bid.MemberID]
		if !exists {
			member := v.members[bid.MemberID]
			view = BidView{MemberID: bid.MemberID}
			if member != nil {
				view.Weight = member.weight
				view.WeeklyWins = member.wins
			}
		}
		view.Amount = bid.Amount
		view.Reason = bid.Reason
		view.Late = true
		views[bid.MemberID] = view
	}

	history := make([]BidView, 0, len(views))
	for _, candidate := range item.candidates {
		if view, ok := views[candidate.memberID]; ok {
			history = append(history, view)
			delete(views, candidate.memberID)
		}
	}
	extraIDs := make([]string, 0, len(views))
	for memberID := range views {
		extraIDs = append(extraIDs, memberID)
	}
	sort.Slice(extraIDs, func(i, j int) bool {
		left := v.members[extraIDs[i]]
		right := v.members[extraIDs[j]]
		if left != nil && right != nil && left.seq != right.seq {
			return left.seq < right.seq
		}
		return extraIDs[i] < extraIDs[j]
	})
	for _, memberID := range extraIDs {
		history = append(history, views[memberID])
	}
	return history
}

func (v *LootCouncilVote) openHistoryLocked(item *lootItem) []BidView {
	type openBid struct {
		bid    Bid
		member *memberRecord
	}
	bids := make([]openBid, 0, len(item.bids))
	for _, bid := range item.bids {
		bids = append(bids, openBid{bid: bid, member: v.members[bid.MemberID]})
	}
	sort.Slice(bids, func(i, j int) bool {
		left, right := bids[i], bids[j]
		if left.member.weight != right.member.weight {
			return left.member.weight > right.member.weight
		}
		if left.member.wins != right.member.wins {
			return left.member.wins < right.member.wins
		}
		if left.bid.Amount != right.bid.Amount {
			return left.bid.Amount > right.bid.Amount
		}
		if left.member.seq != right.member.seq {
			return left.member.seq < right.member.seq
		}
		return left.bid.MemberID < right.bid.MemberID
	})

	history := make([]BidView, 0, len(bids))
	for i, entry := range bids {
		history = append(history, BidView{
			Rank:       i + 1,
			MemberID:   entry.bid.MemberID,
			Amount:     entry.bid.Amount,
			Weight:     entry.member.weight,
			WeeklyWins: entry.member.wins,
			Reason:     entry.bid.Reason,
		})
	}
	return history
}

func (v *LootCouncilVote) PendingAward(itemID string) (Award, bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()

	item, ok := v.items[itemID]
	if !ok || !item.pending || item.award.State != AwardPending {
		return Award{}, false
	}
	return item.award, true
}

func (v *LootCouncilVote) SetAttendance(memberID string, weight int) error {
	if blank(memberID) {
		return ErrInvalidMember
	}
	if weight < 0 {
		return ErrInvalidWeight
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	v.initLocked()

	if member, ok := v.members[memberID]; ok {
		member.weight = weight
		return nil
	}
	v.members[memberID] = &memberRecord{
		id:     memberID,
		seq:    v.nextSeq,
		weight: weight,
	}
	v.nextSeq++
	return nil
}

func (v *LootCouncilVote) WeeklyWins(memberID string) int {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if member, ok := v.members[memberID]; ok {
		return member.wins
	}
	return 0
}

const snapshotVersion = 1

type councilSnapshot struct {
	Version      int              `json:"version"`
	NextSequence int              `json:"next_sequence"`
	Members      []memberSnapshot `json:"members"`
	Items        []itemSnapshot   `json:"items"`
}

type memberSnapshot struct {
	MemberID   string `json:"member_id"`
	Sequence   int    `json:"sequence"`
	Weight     int    `json:"weight"`
	WeeklyWins int    `json:"weekly_wins"`
}

type candidateSnapshot struct {
	MemberID   string `json:"member_id"`
	Amount     int    `json:"amount"`
	Reason     string `json:"reason"`
	Weight     int    `json:"weight"`
	WeeklyWins int    `json:"weekly_wins"`
	Rank       int    `json:"rank"`
}

type itemSnapshot struct {
	ItemID     string              `json:"item_id"`
	Open       bool                `json:"open"`
	Closed     bool                `json:"closed"`
	OpenedAt   time.Time           `json:"opened_at"`
	ClosedAt   time.Time           `json:"closed_at"`
	Bids       []Bid               `json:"bids"`
	LateBids   []Bid               `json:"late_bids"`
	Candidates []candidateSnapshot `json:"candidates"`
	Excluded   []string            `json:"excluded"`
	Pending    bool                `json:"pending"`
	Pool       bool                `json:"pool"`
	Assigned   bool                `json:"assigned"`
	Award      Award               `json:"award"`
}

func (v *LootCouncilVote) Snapshot() ([]byte, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()

	members := make([]memberSnapshot, 0, len(v.members))
	for _, member := range v.members {
		members = append(members, memberSnapshot{
			MemberID:   member.id,
			Sequence:   member.seq,
			Weight:     member.weight,
			WeeklyWins: member.wins,
		})
	}
	sort.Slice(members, func(i, j int) bool {
		if members[i].Sequence != members[j].Sequence {
			return members[i].Sequence < members[j].Sequence
		}
		return members[i].MemberID < members[j].MemberID
	})

	itemIDs := make([]string, 0, len(v.items))
	for itemID := range v.items {
		itemIDs = append(itemIDs, itemID)
	}
	sort.Strings(itemIDs)
	items := make([]itemSnapshot, 0, len(itemIDs))
	for _, itemID := range itemIDs {
		item := v.items[itemID]
		bids := make([]Bid, 0, len(item.bids))
		for _, bid := range item.bids {
			bids = append(bids, bid)
		}
		sort.Slice(bids, func(i, j int) bool {
			left, right := v.members[bids[i].MemberID], v.members[bids[j].MemberID]
			if left != nil && right != nil && left.seq != right.seq {
				return left.seq < right.seq
			}
			return bids[i].MemberID < bids[j].MemberID
		})

		candidates := make([]candidateSnapshot, 0, len(item.candidates))
		for _, candidate := range item.candidates {
			candidates = append(candidates, candidateSnapshot{
				MemberID:   candidate.memberID,
				Amount:     candidate.amount,
				Reason:     candidate.reason,
				Weight:     candidate.weight,
				WeeklyWins: candidate.wins,
				Rank:       candidate.rank,
			})
		}
		sort.Slice(candidates, func(i, j int) bool {
			return candidates[i].Rank < candidates[j].Rank
		})

		excluded := make([]string, 0, len(item.excluded))
		for memberID, yes := range item.excluded {
			if yes {
				excluded = append(excluded, memberID)
			}
		}
		sort.Slice(excluded, func(i, j int) bool {
			left, right := v.members[excluded[i]], v.members[excluded[j]]
			if left != nil && right != nil && left.seq != right.seq {
				return left.seq < right.seq
			}
			return excluded[i] < excluded[j]
		})

		lateBids := append([]Bid(nil), item.lateBids...)
		items = append(items, itemSnapshot{
			ItemID:     item.id,
			Open:       item.open,
			Closed:     item.closed,
			OpenedAt:   item.openedAt,
			ClosedAt:   item.closedAt,
			Bids:       bids,
			LateBids:   lateBids,
			Candidates: candidates,
			Excluded:   excluded,
			Pending:    item.pending,
			Pool:       item.pool,
			Assigned:   item.assigned,
			Award:      item.award,
		})
	}

	return json.Marshal(councilSnapshot{
		Version:      snapshotVersion,
		NextSequence: v.nextSeq,
		Members:      members,
		Items:        items,
	})
}

func (v *LootCouncilVote) Restore(data []byte) error {
	var snapshot councilSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil || snapshot.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if snapshot.NextSequence < 0 {
		return ErrBadSnapshot
	}

	members := make(map[string]*memberRecord, len(snapshot.Members))
	sequences := make(map[int]struct{}, len(snapshot.Members))
	maxSequence := -1
	for _, saved := range snapshot.Members {
		if blank(saved.MemberID) || saved.Sequence < 0 || saved.Weight < 0 || saved.WeeklyWins < 0 {
			return ErrBadSnapshot
		}
		if _, exists := members[saved.MemberID]; exists {
			return ErrBadSnapshot
		}
		if _, exists := sequences[saved.Sequence]; exists {
			return ErrBadSnapshot
		}
		sequences[saved.Sequence] = struct{}{}
		if saved.Sequence > maxSequence {
			maxSequence = saved.Sequence
		}
		members[saved.MemberID] = &memberRecord{
			id:     saved.MemberID,
			seq:    saved.Sequence,
			weight: saved.Weight,
			wins:   saved.WeeklyWins,
		}
	}
	if snapshot.NextSequence <= maxSequence {
		return ErrBadSnapshot
	}

	items := make(map[string]*lootItem, len(snapshot.Items))
	for _, saved := range snapshot.Items {
		if blank(saved.ItemID) {
			return ErrBadSnapshot
		}
		if _, exists := items[saved.ItemID]; exists {
			return ErrBadSnapshot
		}
		if saved.Open == saved.Closed {
			return ErrBadSnapshot
		}
		if saved.Pending && saved.Pool {
			return ErrBadSnapshot
		}
		if saved.Assigned && (saved.Pending || saved.Pool) {
			return ErrBadSnapshot
		}

		item := &lootItem{
			id:       saved.ItemID,
			open:     saved.Open,
			closed:   saved.Closed,
			openedAt: saved.OpenedAt,
			closedAt: saved.ClosedAt,
			bids:     make(map[string]Bid, len(saved.Bids)),
			lateBids: append([]Bid(nil), saved.LateBids...),
			excluded: make(map[string]bool, len(saved.Excluded)),
			pending:  saved.Pending,
			pool:     saved.Pool,
			assigned: saved.Assigned,
			award:    saved.Award,
		}
		if item.award.ItemID != "" && item.award.ItemID != item.id {
			return ErrBadSnapshot
		}

		for _, bid := range saved.Bids {
			if blank(bid.MemberID) || bid.Amount <= 0 || bid.Late {
				return ErrBadSnapshot
			}
			if _, exists := members[bid.MemberID]; !exists {
				return ErrBadSnapshot
			}
			if _, exists := item.bids[bid.MemberID]; exists {
				return ErrBadSnapshot
			}
			if bid.ItemID != "" && bid.ItemID != item.id {
				return ErrBadSnapshot
			}
			bid.ItemID = item.id
			item.bids[bid.MemberID] = bid
		}
		for _, bid := range item.lateBids {
			if blank(bid.MemberID) || bid.Amount <= 0 || !bid.Late {
				return ErrBadSnapshot
			}
			if _, exists := members[bid.MemberID]; !exists {
				return ErrBadSnapshot
			}
			if bid.ItemID != "" && bid.ItemID != item.id {
				return ErrBadSnapshot
			}
		}

		seenRanks := make(map[int]struct{}, len(saved.Candidates))
		seenCandidates := make(map[string]struct{}, len(saved.Candidates))
		for _, savedCandidate := range saved.Candidates {
			if blank(savedCandidate.MemberID) || savedCandidate.Amount <= 0 || savedCandidate.Rank <= 0 || savedCandidate.Weight < 0 || savedCandidate.WeeklyWins < 0 {
				return ErrBadSnapshot
			}
			if _, exists := members[savedCandidate.MemberID]; !exists {
				return ErrBadSnapshot
			}
			if _, exists := seenRanks[savedCandidate.Rank]; exists {
				return ErrBadSnapshot
			}
			if _, exists := seenCandidates[savedCandidate.MemberID]; exists {
				return ErrBadSnapshot
			}
			seenRanks[savedCandidate.Rank] = struct{}{}
			seenCandidates[savedCandidate.MemberID] = struct{}{}
			item.candidates = append(item.candidates, rankedCandidate{
				memberID: savedCandidate.MemberID,
				amount:   savedCandidate.Amount,
				reason:   savedCandidate.Reason,
				weight:   savedCandidate.Weight,
				wins:     savedCandidate.WeeklyWins,
				rank:     savedCandidate.Rank,
			})
			if _, exists := item.bids[savedCandidate.MemberID]; !exists {
				item.bids[savedCandidate.MemberID] = Bid{
					ItemID:   item.id,
					MemberID: savedCandidate.MemberID,
					Amount:   savedCandidate.Amount,
					Reason:   savedCandidate.Reason,
				}
			}
		}
		sort.Slice(item.candidates, func(i, j int) bool {
			return item.candidates[i].rank < item.candidates[j].rank
		})

		for _, memberID := range saved.Excluded {
			if blank(memberID) {
				return ErrBadSnapshot
			}
			if _, exists := members[memberID]; !exists {
				return ErrBadSnapshot
			}
			item.excluded[memberID] = true
		}

		if saved.Closed && len(item.candidates) == 0 {
			return ErrBadSnapshot
		}
		if !saved.Closed {
			if saved.Pending || saved.Pool || saved.Assigned || item.award.State != "" {
				return ErrBadSnapshot
			}
		} else {
			switch item.award.State {
			case AwardPending:
				if !saved.Pending || blank(item.award.MemberID) || item.award.Rank <= 0 {
					return ErrBadSnapshot
				}
				found := false
				for _, candidate := range item.candidates {
					if candidate.memberID == item.award.MemberID && candidate.rank == item.award.Rank {
						found = true
						break
					}
				}
				if !found || item.excluded[item.award.MemberID] {
					return ErrBadSnapshot
				}
			case AwardAccepted:
				if saved.Pending || saved.Pool || blank(item.award.MemberID) {
					return ErrBadSnapshot
				}
			case AwardUnassigned:
				if !saved.Pool || saved.Pending {
					return ErrBadSnapshot
				}
			default:
				return ErrBadSnapshot
			}
		}
		items[item.id] = item
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	v.initLocked()
	v.members = members
	v.items = items
	v.nextSeq = snapshot.NextSequence
	return nil
}
