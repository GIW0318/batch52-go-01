package task

import (
	"errors"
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

// TransmogWardrobe owns account unlocks, saved outfits and character usage.
type TransmogWardrobe struct {
	cfg WardrobeConfig
}

func NewTransmogWardrobe(cfg WardrobeConfig) *TransmogWardrobe {
	return &TransmogWardrobe{cfg: cfg}
}

func (w *TransmogWardrobe) SetNow(now time.Time) {
}

func (w *TransmogWardrobe) RegisterAppearance(spec AppearanceSpec) error {
	return errNotImplemented
}

func (w *TransmogWardrobe) BindChar(accountID, charID, class string, level int, weaponType string) error {
	return errNotImplemented
}

func (w *TransmogWardrobe) Unlock(accountID, appearanceID, source string) error {
	return errNotImplemented
}

func (w *TransmogWardrobe) Unlocked(accountID string) ([]Appearance, error) {
	return nil, errNotImplemented
}

func (w *TransmogWardrobe) SaveOutfit(accountID, name string, slots []SlotChoice) (Outfit, error) {
	return Outfit{}, errNotImplemented
}

func (w *TransmogWardrobe) Apply(charID, outfitID string) (Applied, error) {
	return Applied{}, errNotImplemented
}

func (w *TransmogWardrobe) Clear(charID string) error {
	return errNotImplemented
}

func (w *TransmogWardrobe) HideSlot(charID, slot string, hidden bool) error {
	return errNotImplemented
}

func (w *TransmogWardrobe) Validate(charID string, outfit Outfit) ([]Issue, error) {
	return nil, errNotImplemented
}

func (w *TransmogWardrobe) ImportLegacy(accountID string, records []LegacyRecord) (int, error) {
	return 0, errNotImplemented
}

func (w *TransmogWardrobe) Current(charID string) (Applied, error) {
	return Applied{}, errNotImplemented
}

func (w *TransmogWardrobe) Rollback(charID string) (Applied, error) {
	return Applied{}, errNotImplemented
}

func (w *TransmogWardrobe) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (w *TransmogWardrobe) Restore(data []byte) error {
	return errNotImplemented
}
