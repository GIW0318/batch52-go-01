package task

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidAccount      = errors.New("invalid account id")
	ErrInvalidChar         = errors.New("invalid character id")
	ErrInvalidLevel        = errors.New("level must not be negative")
	ErrCharBound           = errors.New("character already belongs to another account")
	ErrInvalidAppearance   = errors.New("invalid appearance id")
	ErrDuplicateAppearance = errors.New("appearance already registered")
	ErrInvalidSource       = errors.New("invalid unlock source")
	ErrInvalidName         = errors.New("invalid outfit name")
	ErrInvalidSlot         = errors.New("invalid equipment slot")
	ErrDuplicateSlot       = errors.New("duplicate slot in outfit")
	ErrEmptyOutfit         = errors.New("outfit has no slots")
	ErrAppearanceLimit     = errors.New("appearance limit reached")
	ErrOutfitLimit         = errors.New("outfit limit reached")
	ErrSlotLimit           = errors.New("outfit slot limit reached")
	ErrNotUnlocked         = errors.New("appearance is not unlocked by the account")
	ErrUnknownAppearance   = errors.New("unknown appearance")
	ErrUnknownChar         = errors.New("unknown character")
	ErrUnknownOutfit       = errors.New("unknown outfit")
	ErrCrossAccount        = errors.New("outfit belongs to another account")
	ErrInvalidOutfit       = errors.New("outfit failed validation")
	ErrNotApplied          = errors.New("character has no applied outfit")
	ErrNoRollback          = errors.New("no previous outfit to roll back to")
	ErrImportLimit         = errors.New("legacy import batch exceeds the limit")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

// Issue codes returned by Validate.
const (
	IssueUnknownSlot       = "unknown_slot"
	IssueUnknownAppearance = "unknown_appearance"
	IssueNotUnlocked       = "not_unlocked"
	IssueClass             = "class_mismatch"
	IssueLevel             = "level_too_low"
	IssueWeapon            = "weapon_mismatch"
)

const snapshotVersion = 1

// AppearanceSpec registers the static rules of one appearance.
type AppearanceSpec struct {
	ID         string
	Slot       string
	Class      string
	MinLevel   int
	WeaponType string
	SetID      string
}

// Appearance is one unlocked wardrobe entry.
type Appearance struct {
	ID         string
	Source     string
	UnlockedAt time.Time
}

// SlotChoice binds one equipment slot to an appearance.
type SlotChoice struct {
	Slot         string
	AppearanceID string
}

// Outfit is a saved set of slot choices.
type Outfit struct {
	ID        string
	AccountID string
	Name      string
	Slots     []SlotChoice
	SavedAt   time.Time
}

// Applied is the outfit currently worn by a character.
type Applied struct {
	CharID           string
	AccountID        string
	OutfitID         string
	Slots            []SlotChoice
	Previous         []SlotChoice
	PreviousOutfitID string
	AppliedAt        time.Time
}

// Issue is one validation finding.
type Issue struct {
	Slot         string
	Code         string
	AppearanceID string
}

// LegacyRecord is one row of the old transmog export.
type LegacyRecord struct {
	AppearanceID string
	Source       string
	Slot         string
}

// CharProfile is the static data needed to validate a character.
type CharProfile struct {
	CharID     string
	AccountID  string
	Class      string
	Level      int
	WeaponType string
}

// WardrobeConfig bounds the wardrobe.
type WardrobeConfig struct {
	MaxAppearances int
	MaxOutfits     int
	MaxSlots       int
	MaxImportBatch int
}

type unlockAudit struct {
	Source string    `json:"source"`
	At     time.Time `json:"at"`
}

type accountState struct {
	unlocks   map[string]Appearance
	audit     map[string][]unlockAudit
	outfitIDs []string
}

// TransmogWardrobe owns account unlocks, saved outfits and character usage.
type TransmogWardrobe struct {
	mu sync.RWMutex

	cfg WardrobeConfig
	now time.Time

	appearances map[string]AppearanceSpec
	accounts    map[string]*accountState
	outfits     map[string]Outfit
	chars       map[string]CharProfile
	applied     map[string]Applied
	hidden      map[string]map[string]bool

	nextOutfitID int
}

func NewTransmogWardrobe(cfg WardrobeConfig) *TransmogWardrobe {
	cfg.MaxAppearances = nonNegative(cfg.MaxAppearances)
	cfg.MaxOutfits = nonNegative(cfg.MaxOutfits)
	cfg.MaxSlots = nonNegative(cfg.MaxSlots)
	cfg.MaxImportBatch = nonNegative(cfg.MaxImportBatch)

	return &TransmogWardrobe{
		cfg:          cfg,
		appearances:  make(map[string]AppearanceSpec),
		accounts:     make(map[string]*accountState),
		outfits:      make(map[string]Outfit),
		chars:        make(map[string]CharProfile),
		applied:      make(map[string]Applied),
		hidden:       make(map[string]map[string]bool),
		nextOutfitID: 1,
	}
}

func (w *TransmogWardrobe) SetNow(now time.Time) {
	w.mu.Lock()
	w.now = now
	w.mu.Unlock()
}

func (w *TransmogWardrobe) RegisterAppearance(spec AppearanceSpec) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if isEmptyID(spec.ID) {
		return ErrInvalidAppearance
	}
	if _, exists := w.appearances[spec.ID]; exists {
		return ErrDuplicateAppearance
	}
	if _, ok := canonicalSlot(spec.Slot); !ok {
		return ErrInvalidSlot
	}
	if spec.MinLevel < 0 {
		return ErrInvalidLevel
	}

	w.appearances[spec.ID] = spec
	return nil
}

func (w *TransmogWardrobe) BindChar(accountID, charID, class string, level int, weaponType string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if isEmptyID(accountID) {
		return ErrInvalidAccount
	}
	if isEmptyID(charID) {
		return ErrInvalidChar
	}
	if level < 0 {
		return ErrInvalidLevel
	}
	if existing, ok := w.chars[charID]; ok && existing.AccountID != accountID {
		return ErrCharBound
	}

	w.chars[charID] = CharProfile{
		CharID:     charID,
		AccountID:  accountID,
		Class:      class,
		Level:      level,
		WeaponType: weaponType,
	}
	return nil
}

func (w *TransmogWardrobe) Unlock(accountID, appearanceID, source string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.unlockLocked(accountID, appearanceID, source)
}

func (w *TransmogWardrobe) Unlocked(accountID string) ([]Appearance, error) {
	if isEmptyID(accountID) {
		return nil, ErrInvalidAccount
	}

	w.mu.RLock()
	defer w.mu.RUnlock()

	account := w.accounts[accountID]
	if account == nil {
		return []Appearance{}, nil
	}

	result := make([]Appearance, 0, len(account.unlocks))
	for _, appearance := range account.unlocks {
		result = append(result, appearance)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].UnlockedAt.Equal(result[j].UnlockedAt) {
			return result[i].ID < result[j].ID
		}
		return result[i].UnlockedAt.Before(result[j].UnlockedAt)
	})
	return result, nil
}

func (w *TransmogWardrobe) SaveOutfit(accountID, name string, slots []SlotChoice) (Outfit, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if isEmptyID(accountID) {
		return Outfit{}, ErrInvalidAccount
	}
	if strings.TrimSpace(name) == "" {
		return Outfit{}, ErrInvalidName
	}
	if len(slots) == 0 {
		return Outfit{}, ErrEmptyOutfit
	}
	if len(slots) > w.cfg.MaxSlots {
		return Outfit{}, ErrSlotLimit
	}

	seen := make(map[string]struct{}, len(slots))
	for _, choice := range slots {
		slot, ok := canonicalSlot(choice.Slot)
		if !ok {
			return Outfit{}, ErrInvalidSlot
		}
		if _, duplicate := seen[slot]; duplicate {
			return Outfit{}, ErrDuplicateSlot
		}
		seen[slot] = struct{}{}

		spec, exists := w.appearances[choice.AppearanceID]
		if !exists || !w.isUnlockedLocked(accountID, choice.AppearanceID) {
			return Outfit{}, ErrNotUnlocked
		}
		specSlot, _ := canonicalSlot(spec.Slot)
		if specSlot != slot {
			return Outfit{}, ErrInvalidSlot
		}
	}

	account := w.accountLocked(accountID)
	if len(account.outfitIDs) >= w.cfg.MaxOutfits {
		return Outfit{}, ErrOutfitLimit
	}

	outfit := Outfit{
		ID:        w.newOutfitIDLocked(),
		AccountID: accountID,
		Name:      name,
		Slots:     cloneSlots(slots),
		SavedAt:   w.nowLocked(),
	}
	w.outfits[outfit.ID] = outfit
	account.outfitIDs = append(account.outfitIDs, outfit.ID)
	return cloneOutfit(outfit), nil
}

func (w *TransmogWardrobe) Apply(charID, outfitID string) (Applied, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	profile, err := w.profileLocked(charID)
	if err != nil {
		return Applied{}, err
	}

	outfit, exists := w.outfits[outfitID]
	if !exists {
		return Applied{}, ErrUnknownOutfit
	}
	if outfit.AccountID != profile.AccountID {
		return Applied{}, ErrCrossAccount
	}
	if len(w.validateSlotsLocked(profile, outfit.Slots)) != 0 {
		return Applied{}, ErrInvalidOutfit
	}

	applied := Applied{
		CharID:    charID,
		AccountID: profile.AccountID,
		OutfitID:  outfit.ID,
		Slots:     w.effectiveSlotsLocked(profile, outfit),
		AppliedAt: w.nowLocked(),
	}
	if previous, ok := w.applied[charID]; ok {
		applied.Previous = cloneSlots(previous.Slots)
		applied.PreviousOutfitID = previous.OutfitID
	}

	w.applied[charID] = applied
	delete(w.hidden, charID)
	return cloneApplied(applied), nil
}

func (w *TransmogWardrobe) Clear(charID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if _, err := w.profileLocked(charID); err != nil {
		return err
	}
	if _, ok := w.applied[charID]; !ok {
		return ErrNotApplied
	}

	delete(w.applied, charID)
	delete(w.hidden, charID)
	return nil
}

func (w *TransmogWardrobe) HideSlot(charID, slot string, hidden bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if _, err := w.profileLocked(charID); err != nil {
		return err
	}
	canonical, ok := canonicalSlot(slot)
	if !ok {
		return ErrInvalidSlot
	}
	if _, ok := w.applied[charID]; !ok {
		return ErrNotApplied
	}

	if hidden {
		if w.hidden[charID] == nil {
			w.hidden[charID] = make(map[string]bool)
		}
		w.hidden[charID][canonical] = true
		return nil
	}

	if slots := w.hidden[charID]; slots != nil {
		delete(slots, canonical)
		if len(slots) == 0 {
			delete(w.hidden, charID)
		}
	}
	return nil
}

func (w *TransmogWardrobe) Validate(charID string, outfit Outfit) ([]Issue, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()

	profile, err := w.profileLocked(charID)
	if err != nil {
		return nil, err
	}
	return w.validateSlotsLocked(profile, outfit.Slots), nil
}

func (w *TransmogWardrobe) ImportLegacy(accountID string, records []LegacyRecord) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if isEmptyID(accountID) {
		return 0, ErrInvalidAccount
	}
	if len(records) > w.cfg.MaxImportBatch {
		return 0, ErrImportLimit
	}

	skipped := 0
	for _, record := range records {
		spec, exists := w.appearances[record.AppearanceID]
		if !exists || !validSource(record.Source) {
			skipped++
			continue
		}
		if record.Slot != "" {
			recordSlot, ok := canonicalSlot(record.Slot)
			specSlot, _ := canonicalSlot(spec.Slot)
			if !ok || recordSlot != specSlot {
				skipped++
				continue
			}
		}
		if err := w.unlockLocked(accountID, record.AppearanceID, record.Source); err != nil {
			return skipped, err
		}
	}
	return skipped, nil
}

func (w *TransmogWardrobe) Current(charID string) (Applied, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()

	if _, err := w.profileLocked(charID); err != nil {
		return Applied{}, err
	}
	applied, ok := w.applied[charID]
	if !ok {
		return Applied{}, ErrNotApplied
	}

	result := cloneApplied(applied)
	if hidden := w.hidden[charID]; len(hidden) != 0 {
		visible := make([]SlotChoice, 0, len(result.Slots))
		for _, choice := range result.Slots {
			slot, _ := canonicalSlot(choice.Slot)
			if hidden[slot] || hidden[choice.Slot] {
				continue
			}
			visible = append(visible, choice)
		}
		result.Slots = visible
	}
	return result, nil
}

func (w *TransmogWardrobe) Rollback(charID string) (Applied, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if _, err := w.profileLocked(charID); err != nil {
		return Applied{}, err
	}
	current, ok := w.applied[charID]
	if !ok {
		return Applied{}, ErrNotApplied
	}
	if current.PreviousOutfitID == "" && len(current.Previous) == 0 {
		return Applied{}, ErrNoRollback
	}

	restored := Applied{
		CharID:    charID,
		AccountID: current.AccountID,
		OutfitID:  current.PreviousOutfitID,
		Slots:     cloneSlots(current.Previous),
		AppliedAt: w.nowLocked(),
	}
	w.applied[charID] = restored
	delete(w.hidden, charID)
	return cloneApplied(restored), nil
}

type snapshotAccount struct {
	Unlocks   map[string]Appearance    `json:"unlocks"`
	Audit     map[string][]unlockAudit `json:"audit,omitempty"`
	OutfitIDs []string                 `json:"outfit_ids"`
}

type snapshotData struct {
	Appearances  map[string]AppearanceSpec  `json:"appearances"`
	Accounts     map[string]snapshotAccount `json:"accounts"`
	Outfits      map[string]Outfit          `json:"outfits"`
	Characters   map[string]CharProfile     `json:"characters"`
	Applied      map[string]Applied         `json:"applied"`
	Hidden       map[string]map[string]bool `json:"hidden"`
	NextOutfitID int                        `json:"next_outfit_id"`
}

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

func (w *TransmogWardrobe) Snapshot() ([]byte, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()

	data := snapshotData{
		Appearances:  w.appearances,
		Accounts:     make(map[string]snapshotAccount, len(w.accounts)),
		Outfits:      w.outfits,
		Characters:   w.chars,
		Applied:      w.applied,
		Hidden:       w.hidden,
		NextOutfitID: w.nextOutfitID,
	}
	for accountID, account := range w.accounts {
		data.Accounts[accountID] = snapshotAccount{
			Unlocks:   account.unlocks,
			Audit:     account.audit,
			OutfitIDs: account.outfitIDs,
		}
	}

	payload, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(digest[:]),
		Payload:  payload,
	}
	return json.Marshal(envelope)
}

func (w *TransmogWardrobe) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	digest := sha256.Sum256(envelope.Payload)
	expected := hex.EncodeToString(digest[:])
	if subtle.ConstantTimeCompare([]byte(envelope.Checksum), []byte(expected)) != 1 {
		return ErrBadSnapshot
	}

	var snapshot snapshotData
	if err := json.Unmarshal(envelope.Payload, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if !snapshotUsable(snapshot) {
		return ErrBadSnapshot
	}

	accounts, err := restoreAccounts(snapshot)
	if err != nil {
		return ErrBadSnapshot
	}
	hidden := restoreHidden(snapshot.Hidden)

	w.mu.Lock()
	defer w.mu.Unlock()
	w.appearances = snapshot.Appearances
	w.accounts = accounts
	w.outfits = snapshot.Outfits
	w.chars = snapshot.Characters
	w.applied = snapshot.Applied
	w.hidden = hidden
	w.nextOutfitID = snapshot.NextOutfitID
	return nil
}

func (w *TransmogWardrobe) unlockLocked(accountID, appearanceID, source string) error {
	if isEmptyID(accountID) {
		return ErrInvalidAccount
	}
	if !validSource(source) {
		return ErrInvalidSource
	}
	if _, exists := w.appearances[appearanceID]; !exists {
		return ErrUnknownAppearance
	}

	account := w.accountLocked(accountID)
	if _, exists := account.unlocks[appearanceID]; exists {
		account.audit[appearanceID] = append(account.audit[appearanceID], unlockAudit{
			Source: source,
			At:     w.nowLocked(),
		})
		return nil
	}
	if len(account.unlocks) >= w.cfg.MaxAppearances {
		return ErrAppearanceLimit
	}

	now := w.nowLocked()
	account.unlocks[appearanceID] = Appearance{
		ID:         appearanceID,
		Source:     source,
		UnlockedAt: now,
	}
	account.audit[appearanceID] = append(account.audit[appearanceID], unlockAudit{
		Source: source,
		At:     now,
	})
	return nil
}

func (w *TransmogWardrobe) validateSlotsLocked(profile CharProfile, slots []SlotChoice) []Issue {
	issues := make([]Issue, 0)
	for _, choice := range slots {
		if _, ok := canonicalSlot(choice.Slot); !ok {
			issues = append(issues, Issue{
				Slot:         choice.Slot,
				Code:         IssueUnknownSlot,
				AppearanceID: choice.AppearanceID,
			})
			continue
		}

		spec, exists := w.appearances[choice.AppearanceID]
		if !exists {
			issues = append(issues, Issue{
				Slot:         choice.Slot,
				Code:         IssueUnknownAppearance,
				AppearanceID: choice.AppearanceID,
			})
			continue
		}

		if !w.isUnlockedLocked(profile.AccountID, choice.AppearanceID) {
			issues = append(issues, Issue{
				Slot:         choice.Slot,
				Code:         IssueNotUnlocked,
				AppearanceID: choice.AppearanceID,
			})
		}
		if spec.Class != "" && spec.Class != profile.Class {
			issues = append(issues, Issue{
				Slot:         choice.Slot,
				Code:         IssueClass,
				AppearanceID: choice.AppearanceID,
			})
		}
		if profile.Level < spec.MinLevel {
			issues = append(issues, Issue{
				Slot:         choice.Slot,
				Code:         IssueLevel,
				AppearanceID: choice.AppearanceID,
			})
		}
		if spec.WeaponType != "" && spec.WeaponType != profile.WeaponType {
			issues = append(issues, Issue{
				Slot:         choice.Slot,
				Code:         IssueWeapon,
				AppearanceID: choice.AppearanceID,
			})
		}
	}
	sort.SliceStable(issues, func(i, j int) bool {
		return issues[i].Slot < issues[j].Slot
	})
	return issues
}

// A set is applied as a unit only when all of its chosen pieces belong to the
// same set. Partial sets and mixed sets remain ordinary per-slot choices. The
// saved outfit already describes the complete set, so no synthetic slots are
// introduced here.
func (w *TransmogWardrobe) effectiveSlotsLocked(profile CharProfile, outfit Outfit) []SlotChoice {
	_ = profile
	_ = outfit
	return cloneSlots(outfit.Slots)
}

func (w *TransmogWardrobe) profileLocked(charID string) (CharProfile, error) {
	if isEmptyID(charID) {
		return CharProfile{}, ErrInvalidChar
	}
	profile, ok := w.chars[charID]
	if !ok {
		return CharProfile{}, ErrUnknownChar
	}
	return profile, nil
}

func (w *TransmogWardrobe) accountLocked(accountID string) *accountState {
	account := w.accounts[accountID]
	if account == nil {
		account = &accountState{
			unlocks:   make(map[string]Appearance),
			audit:     make(map[string][]unlockAudit),
			outfitIDs: make([]string, 0),
		}
		w.accounts[accountID] = account
	}
	return account
}

func (w *TransmogWardrobe) isUnlockedLocked(accountID, appearanceID string) bool {
	account := w.accounts[accountID]
	if account == nil {
		return false
	}
	_, ok := account.unlocks[appearanceID]
	return ok
}

func (w *TransmogWardrobe) newOutfitIDLocked() string {
	for {
		id := fmt.Sprintf("outfit-%d", w.nextOutfitID)
		w.nextOutfitID++
		if _, exists := w.outfits[id]; !exists {
			return id
		}
	}
}

func (w *TransmogWardrobe) nowLocked() time.Time {
	if w.now.IsZero() {
		return time.Now()
	}
	return w.now
}

func cloneSlots(slots []SlotChoice) []SlotChoice {
	if slots == nil {
		return nil
	}
	cloned := make([]SlotChoice, len(slots))
	copy(cloned, slots)
	return cloned
}

func cloneOutfit(outfit Outfit) Outfit {
	outfit.Slots = cloneSlots(outfit.Slots)
	return outfit
}

func cloneApplied(applied Applied) Applied {
	applied.Slots = cloneSlots(applied.Slots)
	applied.Previous = cloneSlots(applied.Previous)
	return applied
}

func nonNegative(value int) int {
	if value < 0 {
		return 0
	}
	return value
}

func isEmptyID(value string) bool {
	return strings.TrimSpace(value) == ""
}

func validSource(source string) bool {
	switch source {
	case "achievement", "drop", "shop":
		return true
	default:
		return false
	}
}

func canonicalSlot(slot string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(slot)) {
	case "head":
		return "head", true
	case "shoulder", "shoulders":
		return "shoulder", true
	case "chest":
		return "chest", true
	case "hand", "hands", "glove", "gloves":
		return "hands", true
	case "leg", "legs":
		return "legs", true
	case "foot", "feet", "boot", "boots":
		return "feet", true
	case "weapon", "mainhand", "main_hand":
		return "weapon", true
	case "offhand", "off_hand":
		return "offhand", true
	default:
		return "", false
	}
}

func snapshotUsable(snapshot snapshotData) bool {
	if snapshot.Appearances == nil || snapshot.Accounts == nil || snapshot.Outfits == nil ||
		snapshot.Characters == nil || snapshot.Applied == nil || snapshot.Hidden == nil {
		return false
	}
	if snapshot.NextOutfitID <= 0 {
		return false
	}

	for id, spec := range snapshot.Appearances {
		if isEmptyID(id) || spec.ID != id || spec.MinLevel < 0 {
			return false
		}
		if _, ok := canonicalSlot(spec.Slot); !ok {
			return false
		}
	}

	listedOutfits := make(map[string]bool, len(snapshot.Outfits))
	for accountID, account := range snapshot.Accounts {
		if isEmptyID(accountID) || account.Unlocks == nil {
			return false
		}
		for appearanceID, appearance := range account.Unlocks {
			if isEmptyID(appearanceID) || appearance.ID != appearanceID || !validSource(appearance.Source) {
				return false
			}
		}
		for _, outfitID := range account.OutfitIDs {
			if listedOutfits[outfitID] {
				return false
			}
			outfit, exists := snapshot.Outfits[outfitID]
			if !exists || outfit.AccountID != accountID {
				return false
			}
			listedOutfits[outfitID] = true
		}
	}

	for outfitID, outfit := range snapshot.Outfits {
		if isEmptyID(outfitID) || outfit.ID != outfitID || isEmptyID(outfit.AccountID) ||
			strings.TrimSpace(outfit.Name) == "" || len(outfit.Slots) == 0 {
			return false
		}
		if _, exists := snapshot.Accounts[outfit.AccountID]; !exists {
			return false
		}
		if !listedOutfits[outfitID] || !validSnapshotSlots(snapshot, outfit.Slots) {
			return false
		}
	}

	for charID, profile := range snapshot.Characters {
		if isEmptyID(charID) || profile.CharID != charID || isEmptyID(profile.AccountID) || profile.Level < 0 {
			return false
		}
	}

	for charID, applied := range snapshot.Applied {
		if applied.CharID != charID || isEmptyID(applied.AccountID) || isEmptyID(applied.OutfitID) {
			return false
		}
		profile, exists := snapshot.Characters[charID]
		if !exists || profile.AccountID != applied.AccountID {
			return false
		}
		if !validSnapshotSlots(snapshot, applied.Slots) || !validSnapshotSlots(snapshot, applied.Previous) {
			return false
		}
		if applied.PreviousOutfitID != "" {
			previous, exists := snapshot.Outfits[applied.PreviousOutfitID]
			if !exists || previous.AccountID != applied.AccountID {
				return false
			}
		}
	}

	for charID, hiddenSlots := range snapshot.Hidden {
		if _, exists := snapshot.Applied[charID]; !exists {
			return false
		}
		for slot := range hiddenSlots {
			if _, ok := canonicalSlot(slot); !ok {
				return false
			}
		}
	}

	return true
}

func validSnapshotSlots(snapshot snapshotData, slots []SlotChoice) bool {
	for _, choice := range slots {
		if _, ok := canonicalSlot(choice.Slot); !ok {
			return false
		}
		if _, exists := snapshot.Appearances[choice.AppearanceID]; !exists {
			return false
		}
	}
	return true
}

func restoreAccounts(snapshot snapshotData) (map[string]*accountState, error) {
	accounts := make(map[string]*accountState, len(snapshot.Accounts))
	for accountID, saved := range snapshot.Accounts {
		account := &accountState{
			unlocks:   make(map[string]Appearance, len(saved.Unlocks)),
			audit:     make(map[string][]unlockAudit, len(saved.Audit)),
			outfitIDs: append([]string(nil), saved.OutfitIDs...),
		}
		for appearanceID, appearance := range saved.Unlocks {
			account.unlocks[appearanceID] = appearance
		}
		for appearanceID, audits := range saved.Audit {
			account.audit[appearanceID] = append([]unlockAudit(nil), audits...)
		}
		accounts[accountID] = account
	}

	return accounts, nil
}

func restoreHidden(saved map[string]map[string]bool) map[string]map[string]bool {
	hidden := make(map[string]map[string]bool, len(saved))
	for charID, savedSlots := range saved {
		slots := make(map[string]bool, len(savedSlots))
		for slot, value := range savedSlots {
			if !value {
				continue
			}
			canonical, _ := canonicalSlot(slot)
			slots[canonical] = true
		}
		if len(slots) != 0 {
			hidden[charID] = slots
		}
	}
	return hidden
}
