package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch52-go-game-dev2-05"
)

var wardrobeNow = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func newWardrobe(maxAppearances, maxOutfits, maxSlots int) *impl.TransmogWardrobe {
	w := impl.NewTransmogWardrobe(impl.WardrobeConfig{
		MaxAppearances: maxAppearances,
		MaxOutfits:     maxOutfits,
		MaxSlots:       maxSlots,
		MaxImportBatch: 4,
	})
	w.SetNow(wardrobeNow)
	return w
}

func mustRegister(t *testing.T, w *impl.TransmogWardrobe, spec impl.AppearanceSpec) {
	t.Helper()
	if err := w.RegisterAppearance(spec); err != nil {
		t.Fatalf("RegisterAppearance(%s) failed: %v", spec.ID, err)
	}
}

func mustUnlock(t *testing.T, w *impl.TransmogWardrobe, accountID, appearanceID string) {
	t.Helper()
	if err := w.Unlock(accountID, appearanceID, "drop"); err != nil {
		t.Fatalf("Unlock(%s, %s) failed: %v", accountID, appearanceID, err)
	}
}

func mustChar(t *testing.T, w *impl.TransmogWardrobe, accountID, charID, class string, level int, weaponType string) {
	t.Helper()
	if err := w.BindChar(accountID, charID, class, level, weaponType); err != nil {
		t.Fatalf("BindChar(%s) failed: %v", charID, err)
	}
}

func TestUnlockRejectsInvalidSource(t *testing.T) {
	w := newWardrobe(4, 4, 4)
	mustRegister(t, w, impl.AppearanceSpec{ID: "hat-1", Slot: "head"})

	if err := w.Unlock("acc-1", "hat-1", "gm-grant"); !errors.Is(err, impl.ErrInvalidSource) {
		t.Fatalf("Unlock bad source error = %v, want ErrInvalidSource", err)
	}
	if err := w.Unlock("acc-1", "hat-missing", "drop"); !errors.Is(err, impl.ErrUnknownAppearance) {
		t.Fatalf("Unlock unknown appearance error = %v, want ErrUnknownAppearance", err)
	}
}

func TestUnlockEnforcesAppearanceLimit(t *testing.T) {
	w := newWardrobe(2, 4, 4)
	mustRegister(t, w, impl.AppearanceSpec{ID: "a-1", Slot: "head"})
	mustRegister(t, w, impl.AppearanceSpec{ID: "a-2", Slot: "chest"})
	mustRegister(t, w, impl.AppearanceSpec{ID: "a-3", Slot: "legs"})

	mustUnlock(t, w, "acc-1", "a-1")
	mustUnlock(t, w, "acc-1", "a-2")
	if err := w.Unlock("acc-1", "a-3", "shop"); !errors.Is(err, impl.ErrAppearanceLimit) {
		t.Fatalf("Unlock over limit error = %v, want ErrAppearanceLimit", err)
	}
	unlocked, err := w.Unlocked("acc-1")
	if err != nil {
		t.Fatalf("Unlocked failed: %v", err)
	}
	if len(unlocked) != 2 {
		t.Fatalf("unlocked count = %d, want 2", len(unlocked))
	}
}

func TestSaveOutfitRejectsDuplicateSlot(t *testing.T) {
	w := newWardrobe(4, 4, 4)
	mustRegister(t, w, impl.AppearanceSpec{ID: "hat-1", Slot: "head"})
	mustRegister(t, w, impl.AppearanceSpec{ID: "hat-2", Slot: "head"})
	mustUnlock(t, w, "acc-1", "hat-1")
	mustUnlock(t, w, "acc-1", "hat-2")

	_, err := w.SaveOutfit("acc-1", "bad", []impl.SlotChoice{
		{Slot: "head", AppearanceID: "hat-1"},
		{Slot: "head", AppearanceID: "hat-2"},
	})
	if !errors.Is(err, impl.ErrDuplicateSlot) {
		t.Fatalf("SaveOutfit duplicate slot error = %v, want ErrDuplicateSlot", err)
	}
}

func TestSaveOutfitRejectsNotUnlocked(t *testing.T) {
	w := newWardrobe(4, 4, 4)
	mustRegister(t, w, impl.AppearanceSpec{ID: "hat-1", Slot: "head"})

	_, err := w.SaveOutfit("acc-1", "plain", []impl.SlotChoice{{Slot: "head", AppearanceID: "hat-1"}})
	if !errors.Is(err, impl.ErrNotUnlocked) {
		t.Fatalf("SaveOutfit locked appearance error = %v, want ErrNotUnlocked", err)
	}
}

func TestSaveOutfitEnforcesOutfitLimit(t *testing.T) {
	w := newWardrobe(4, 2, 4)
	mustRegister(t, w, impl.AppearanceSpec{ID: "hat-1", Slot: "head"})
	mustUnlock(t, w, "acc-1", "hat-1")

	if _, err := w.SaveOutfit("acc-1", "one", []impl.SlotChoice{{Slot: "head", AppearanceID: "hat-1"}}); err != nil {
		t.Fatalf("first SaveOutfit failed: %v", err)
	}
	if _, err := w.SaveOutfit("acc-1", "two", []impl.SlotChoice{{Slot: "head", AppearanceID: "hat-1"}}); err != nil {
		t.Fatalf("second SaveOutfit failed: %v", err)
	}
	_, err := w.SaveOutfit("acc-1", "three", []impl.SlotChoice{{Slot: "head", AppearanceID: "hat-1"}})
	if !errors.Is(err, impl.ErrOutfitLimit) {
		t.Fatalf("third SaveOutfit error = %v, want ErrOutfitLimit", err)
	}
}

func TestApplyRejectsWrongClass(t *testing.T) {
	w := newWardrobe(4, 4, 4)
	mustRegister(t, w, impl.AppearanceSpec{ID: "mage-robe", Slot: "chest", Class: "mage"})
	mustUnlock(t, w, "acc-1", "mage-robe")
	mustChar(t, w, "acc-1", "char-1", "warrior", 80, "sword")
	outfit, err := w.SaveOutfit("acc-1", "caster", []impl.SlotChoice{{Slot: "chest", AppearanceID: "mage-robe"}})
	if err != nil {
		t.Fatalf("SaveOutfit failed: %v", err)
	}

	if _, err := w.Apply("char-1", outfit.ID); !errors.Is(err, impl.ErrInvalidOutfit) {
		t.Fatalf("Apply wrong class error = %v, want ErrInvalidOutfit", err)
	}
	if _, err := w.Current("char-1"); !errors.Is(err, impl.ErrNotApplied) {
		t.Fatalf("Current after rejected Apply error = %v, want ErrNotApplied", err)
	}
	issues, err := w.Validate("char-1", outfit)
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if len(issues) != 1 || issues[0].Code != impl.IssueClass || issues[0].Slot != "chest" {
		t.Fatalf("issues = %+v, want one class issue on chest", issues)
	}
}

func TestApplyRejectsLowLevel(t *testing.T) {
	w := newWardrobe(4, 4, 4)
	mustRegister(t, w, impl.AppearanceSpec{ID: "relic-helm", Slot: "head", MinLevel: 60})
	mustUnlock(t, w, "acc-1", "relic-helm")
	mustChar(t, w, "acc-1", "char-1", "warrior", 10, "sword")
	outfit, err := w.SaveOutfit("acc-1", "relic", []impl.SlotChoice{{Slot: "head", AppearanceID: "relic-helm"}})
	if err != nil {
		t.Fatalf("SaveOutfit failed: %v", err)
	}

	if _, err := w.Apply("char-1", outfit.ID); !errors.Is(err, impl.ErrInvalidOutfit) {
		t.Fatalf("Apply low level error = %v, want ErrInvalidOutfit", err)
	}
	issues, err := w.Validate("char-1", outfit)
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if len(issues) != 1 || issues[0].Code != impl.IssueLevel {
		t.Fatalf("issues = %+v, want one level issue", issues)
	}
}

func TestApplyRejectsWrongWeapon(t *testing.T) {
	w := newWardrobe(4, 4, 4)
	mustRegister(t, w, impl.AppearanceSpec{ID: "sword-1", Slot: "weapon", WeaponType: "sword"})
	mustUnlock(t, w, "acc-1", "sword-1")
	mustChar(t, w, "acc-1", "char-1", "warrior", 80, "staff")
	outfit, err := w.SaveOutfit("acc-1", "blade", []impl.SlotChoice{{Slot: "weapon", AppearanceID: "sword-1"}})
	if err != nil {
		t.Fatalf("SaveOutfit failed: %v", err)
	}

	if _, err := w.Apply("char-1", outfit.ID); !errors.Is(err, impl.ErrInvalidOutfit) {
		t.Fatalf("Apply wrong weapon error = %v, want ErrInvalidOutfit", err)
	}
	issues, err := w.Validate("char-1", outfit)
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if len(issues) != 1 || issues[0].Code != impl.IssueWeapon {
		t.Fatalf("issues = %+v, want one weapon issue", issues)
	}
}

func TestApplyRejectsWholeOutfitOnPartialIssue(t *testing.T) {
	w := newWardrobe(4, 4, 4)
	mustRegister(t, w, impl.AppearanceSpec{ID: "hat-1", Slot: "head"})
	mustRegister(t, w, impl.AppearanceSpec{ID: "mage-robe", Slot: "chest", Class: "mage"})
	mustUnlock(t, w, "acc-1", "hat-1")
	mustUnlock(t, w, "acc-1", "mage-robe")
	mustChar(t, w, "acc-1", "char-1", "warrior", 80, "sword")
	outfit, err := w.SaveOutfit("acc-1", "mixed", []impl.SlotChoice{
		{Slot: "head", AppearanceID: "hat-1"},
		{Slot: "chest", AppearanceID: "mage-robe"},
	})
	if err != nil {
		t.Fatalf("SaveOutfit failed: %v", err)
	}

	if _, err := w.Apply("char-1", outfit.ID); !errors.Is(err, impl.ErrInvalidOutfit) {
		t.Fatalf("Apply partial issue error = %v, want ErrInvalidOutfit", err)
	}
	if _, err := w.Current("char-1"); !errors.Is(err, impl.ErrNotApplied) {
		t.Fatalf("Current after atomic rejection error = %v, want ErrNotApplied", err)
	}
}

func TestApplyRecordsPreviousForRollback(t *testing.T) {
	w := newWardrobe(4, 4, 4)
	mustRegister(t, w, impl.AppearanceSpec{ID: "hat-1", Slot: "head"})
	mustRegister(t, w, impl.AppearanceSpec{ID: "robe-1", Slot: "chest"})
	mustUnlock(t, w, "acc-1", "hat-1")
	mustUnlock(t, w, "acc-1", "robe-1")
	mustChar(t, w, "acc-1", "char-1", "warrior", 80, "sword")
	first, err := w.SaveOutfit("acc-1", "hat only", []impl.SlotChoice{{Slot: "head", AppearanceID: "hat-1"}})
	if err != nil {
		t.Fatalf("SaveOutfit(first) failed: %v", err)
	}
	second, err := w.SaveOutfit("acc-1", "robe only", []impl.SlotChoice{{Slot: "chest", AppearanceID: "robe-1"}})
	if err != nil {
		t.Fatalf("SaveOutfit(second) failed: %v", err)
	}
	if _, err := w.Apply("char-1", first.ID); err != nil {
		t.Fatalf("Apply(first) failed: %v", err)
	}
	if _, err := w.Apply("char-1", second.ID); err != nil {
		t.Fatalf("Apply(second) failed: %v", err)
	}

	rolled, err := w.Rollback("char-1")
	if err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
	if rolled.OutfitID != first.ID || len(rolled.Slots) != 1 || rolled.Slots[0].AppearanceID != "hat-1" {
		t.Fatalf("rolled back applied = %+v, want first outfit's head slot", rolled)
	}
	current, err := w.Current("char-1")
	if err != nil {
		t.Fatalf("Current after Rollback failed: %v", err)
	}
	if current.OutfitID != first.ID {
		t.Fatalf("current outfit after Rollback = %s, want %s", current.OutfitID, first.ID)
	}
}

func TestClearRemovesApplied(t *testing.T) {
	w := newWardrobe(4, 4, 4)
	mustRegister(t, w, impl.AppearanceSpec{ID: "hat-1", Slot: "head"})
	mustUnlock(t, w, "acc-1", "hat-1")
	mustChar(t, w, "acc-1", "char-1", "warrior", 80, "sword")
	outfit, err := w.SaveOutfit("acc-1", "hat", []impl.SlotChoice{{Slot: "head", AppearanceID: "hat-1"}})
	if err != nil {
		t.Fatalf("SaveOutfit failed: %v", err)
	}
	if _, err := w.Apply("char-1", outfit.ID); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if err := w.Clear("char-1"); err != nil {
		t.Fatalf("Clear failed: %v", err)
	}
	if _, err := w.Current("char-1"); !errors.Is(err, impl.ErrNotApplied) {
		t.Fatalf("Current after Clear error = %v, want ErrNotApplied", err)
	}
	if err := w.Clear("char-1"); !errors.Is(err, impl.ErrNotApplied) {
		t.Fatalf("second Clear error = %v, want ErrNotApplied", err)
	}
}

func TestValidateReturnsSortedIssues(t *testing.T) {
	w := newWardrobe(4, 4, 4)
	mustRegister(t, w, impl.AppearanceSpec{ID: "legs-mage", Slot: "legs", Class: "mage"})
	mustRegister(t, w, impl.AppearanceSpec{ID: "head-relic", Slot: "head", MinLevel: 60})
	mustUnlock(t, w, "acc-1", "legs-mage")
	mustUnlock(t, w, "acc-1", "head-relic")
	mustChar(t, w, "acc-1", "char-1", "warrior", 10, "sword")

	issues, err := w.Validate("char-1", impl.Outfit{Slots: []impl.SlotChoice{
		{Slot: "legs", AppearanceID: "legs-mage"},
		{Slot: "head", AppearanceID: "head-relic"},
	}})
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if len(issues) != 2 {
		t.Fatalf("issue count = %d, want 2", len(issues))
	}
	if issues[0].Slot != "head" || issues[0].Code != impl.IssueLevel {
		t.Fatalf("first issue = %+v, want head/level_too_low", issues[0])
	}
	if issues[1].Slot != "legs" || issues[1].Code != impl.IssueClass {
		t.Fatalf("second issue = %+v, want legs/class_mismatch", issues[1])
	}
}

func TestApplyRejectsCrossAccountOutfit(t *testing.T) {
	w := newWardrobe(4, 4, 4)
	mustRegister(t, w, impl.AppearanceSpec{ID: "hat-1", Slot: "head"})
	mustUnlock(t, w, "acc-1", "hat-1")
	outfit, err := w.SaveOutfit("acc-1", "hat", []impl.SlotChoice{{Slot: "head", AppearanceID: "hat-1"}})
	if err != nil {
		t.Fatalf("SaveOutfit failed: %v", err)
	}
	mustChar(t, w, "acc-2", "char-2", "warrior", 80, "sword")

	if _, err := w.Apply("char-2", outfit.ID); !errors.Is(err, impl.ErrCrossAccount) {
		t.Fatalf("Apply cross-account error = %v, want ErrCrossAccount", err)
	}
}

func TestConcurrentApplyLeavesConsistentState(t *testing.T) {
	w := newWardrobe(4, 4, 4)
	mustRegister(t, w, impl.AppearanceSpec{ID: "hat-1", Slot: "head"})
	mustRegister(t, w, impl.AppearanceSpec{ID: "robe-1", Slot: "chest"})
	mustUnlock(t, w, "acc-1", "hat-1")
	mustUnlock(t, w, "acc-1", "robe-1")
	mustChar(t, w, "acc-1", "char-1", "warrior", 80, "sword")
	hat, err := w.SaveOutfit("acc-1", "hat", []impl.SlotChoice{{Slot: "head", AppearanceID: "hat-1"}})
	if err != nil {
		t.Fatalf("SaveOutfit(hat) failed: %v", err)
	}
	robe, err := w.SaveOutfit("acc-1", "robe", []impl.SlotChoice{{Slot: "chest", AppearanceID: "robe-1"}})
	if err != nil {
		t.Fatalf("SaveOutfit(robe) failed: %v", err)
	}

	const workers = 8
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		outfitID := hat.ID
		if i%2 == 1 {
			outfitID = robe.ID
		}
		wg.Add(1)
		go func(outfitID string) {
			defer wg.Done()
			if _, err := w.Apply("char-1", outfitID); err != nil {
				t.Errorf("concurrent Apply(%s) failed: %v", outfitID, err)
			}
		}(outfitID)
	}
	wg.Wait()

	current, err := w.Current("char-1")
	if err != nil {
		t.Fatalf("Current after concurrent applies failed: %v", err)
	}
	if current.AppliedAt.IsZero() {
		t.Fatal("concurrent Apply left a zero AppliedAt")
	}
	if current.OutfitID != hat.ID && current.OutfitID != robe.ID {
		t.Fatalf("current outfit = %s, want one of the two applied outfits", current.OutfitID)
	}
	if current.OutfitID == hat.ID {
		if len(current.Slots) != 1 || current.Slots[0].Slot != "head" || current.Slots[0].AppearanceID != "hat-1" {
			t.Fatalf("torn hat outfit state: %+v", current.Slots)
		}
	} else {
		if len(current.Slots) != 1 || current.Slots[0].Slot != "chest" || current.Slots[0].AppearanceID != "robe-1" {
			t.Fatalf("torn robe outfit state: %+v", current.Slots)
		}
	}
}

func TestSnapshotRestorePreservesWardrobe(t *testing.T) {
	w := newWardrobe(4, 4, 4)
	mustRegister(t, w, impl.AppearanceSpec{ID: "hat-1", Slot: "head"})
	mustRegister(t, w, impl.AppearanceSpec{ID: "robe-1", Slot: "chest"})
	mustUnlock(t, w, "acc-1", "hat-1")
	mustUnlock(t, w, "acc-1", "robe-1")
	mustChar(t, w, "acc-1", "char-1", "warrior", 80, "sword")
	outfit, err := w.SaveOutfit("acc-1", "hat", []impl.SlotChoice{{Slot: "head", AppearanceID: "hat-1"}})
	if err != nil {
		t.Fatalf("SaveOutfit failed: %v", err)
	}
	if _, err := w.Apply("char-1", outfit.ID); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}

	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newWardrobe(4, 4, 4)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	current, err := restored.Current("char-1")
	if err != nil {
		t.Fatalf("Current after Restore failed: %v", err)
	}
	if current.OutfitID != outfit.ID || len(current.Slots) != 1 || current.Slots[0].AppearanceID != "hat-1" {
		t.Fatalf("restored current = %+v, want the hat outfit", current)
	}
	unlocked, err := restored.Unlocked("acc-1")
	if err != nil {
		t.Fatalf("Unlocked after Restore failed: %v", err)
	}
	if len(unlocked) != 2 {
		t.Fatalf("restored unlock count = %d, want 2", len(unlocked))
	}
	next, err := restored.SaveOutfit("acc-1", "robe", []impl.SlotChoice{{Slot: "chest", AppearanceID: "robe-1"}})
	if err != nil {
		t.Fatalf("SaveOutfit after Restore failed: %v", err)
	}
	if _, err := restored.Apply("char-1", next.ID); err != nil {
		t.Fatalf("Apply after Restore failed: %v", err)
	}
}
