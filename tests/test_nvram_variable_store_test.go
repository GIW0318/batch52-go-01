package task

import (
	"errors"
	"reflect"
	"testing"

	impl "gsb/batch52-go-sys-virt2-03"
)

const (
	nvramGUID = "8be4df61-93ca-11d2-aa0d-00e098032b8c"
	nvramAlt  = "7c436110-ab2a-4bbb-a880-fe41995c9f82"
)

func newNvram() *impl.NvramVariableStore {
	return impl.NewNvramVariableStore(impl.Config{
		MaxStores:        2,
		MaxVariables:     4,
		MaxVariableBytes: 8,
	})
}

func mustDefineStore(t *testing.T, s *impl.NvramVariableStore, id string, size int) {
	t.Helper()
	if err := s.DefineStore(id, size); err != nil {
		t.Fatalf("DefineStore(%q, %d) failed: %v", id, size, err)
	}
}

func mustSet(t *testing.T, s *impl.NvramVariableStore, store string, v impl.Variable) {
	t.Helper()
	if err := s.Set(store, v); err != nil {
		t.Fatalf("Set(%q, %q) failed: %v", v.GUID, v.Name, err)
	}
}

func TestDefineStoreRejectsEmptyID(t *testing.T) {
	s := newNvram()

	if err := s.DefineStore("", 64); !errors.Is(err, impl.ErrInvalidStoreID) {
		t.Fatalf("DefineStore with empty id error = %v, want ErrInvalidStoreID", err)
	}
	if err := s.DefineStore("   ", 64); !errors.Is(err, impl.ErrInvalidStoreID) {
		t.Fatalf("DefineStore with blank id error = %v, want ErrInvalidStoreID", err)
	}
	if n := len(s.Stores()); n != 0 {
		t.Fatalf("store count after rejected definitions = %d, want 0", n)
	}
}

func TestDefineStoreRejectsDuplicate(t *testing.T) {
	s := newNvram()
	mustDefineStore(t, s, "s1", 64)

	if err := s.DefineStore("s1", 128); !errors.Is(err, impl.ErrStoreExists) {
		t.Fatalf("duplicate DefineStore error = %v, want ErrStoreExists", err)
	}
	if n := len(s.Stores()); n != 1 {
		t.Fatalf("store count after duplicate = %d, want 1", n)
	}
}

func TestDefineStoreRejectsBadSize(t *testing.T) {
	s := newNvram()

	if err := s.DefineStore("s1", 0); !errors.Is(err, impl.ErrInvalidStoreSize) {
		t.Fatalf("DefineStore with size 0 error = %v, want ErrInvalidStoreSize", err)
	}
	if err := s.DefineStore("s2", -16); !errors.Is(err, impl.ErrInvalidStoreSize) {
		t.Fatalf("DefineStore with negative size error = %v, want ErrInvalidStoreSize", err)
	}
}

func TestDefineStoreRejectsOverStoreQuota(t *testing.T) {
	s := newNvram()
	mustDefineStore(t, s, "s1", 64)
	mustDefineStore(t, s, "s2", 64)

	if err := s.DefineStore("s3", 64); !errors.Is(err, impl.ErrStoreQuota) {
		t.Fatalf("third DefineStore error = %v, want ErrStoreQuota", err)
	}
	if n := len(s.Stores()); n != 2 {
		t.Fatalf("store count after quota rejection = %d, want 2", n)
	}
}

func TestGetRejectsUnknownStore(t *testing.T) {
	s := newNvram()

	_, err := s.Get("missing", nvramGUID, "Boot0001")
	if !errors.Is(err, impl.ErrStoreNotFound) {
		t.Fatalf("Get on unknown store error = %v, want ErrStoreNotFound", err)
	}
}

func TestGetRejectsMissingVariable(t *testing.T) {
	s := newNvram()
	mustDefineStore(t, s, "s1", 64)

	_, err := s.Get("s1", nvramGUID, "Boot0001")
	if !errors.Is(err, impl.ErrVariableNotFound) {
		t.Fatalf("Get missing variable error = %v, want ErrVariableNotFound", err)
	}
}

func TestSetRejectsOversizedVariable(t *testing.T) {
	s := newNvram()
	mustDefineStore(t, s, "s1", 64)

	v := impl.Variable{GUID: nvramGUID, Name: "Logo", Data: []byte("123456789")}
	if err := s.Set("s1", v); !errors.Is(err, impl.ErrVariableTooLarge) {
		t.Fatalf("Set with 9 bytes error = %v, want ErrVariableTooLarge", err)
	}
	if _, err := s.Get("s1", nvramGUID, "Logo"); !errors.Is(err, impl.ErrVariableNotFound) {
		t.Fatalf("oversized variable was stored anyway, Get error = %v", err)
	}
}

func TestSetRejectsOverVariableQuota(t *testing.T) {
	s := newNvram()
	mustDefineStore(t, s, "s1", 64)
	for i := 0; i < 4; i++ {
		name := string(rune('A' + i))
		mustSet(t, s, "s1", impl.Variable{GUID: nvramGUID, Name: name, Data: []byte{byte(i)}})
	}

	err := s.Set("s1", impl.Variable{GUID: nvramGUID, Name: "E", Data: []byte{9}})
	if !errors.Is(err, impl.ErrVariableQuota) {
		t.Fatalf("fifth variable error = %v, want ErrVariableQuota", err)
	}
}

func TestSetRejectsWhenStoreFull(t *testing.T) {
	s := newNvram()
	mustDefineStore(t, s, "s1", 16)
	mustSet(t, s, "s1", impl.Variable{GUID: nvramGUID, Name: "A", Data: []byte("12345678")})
	mustSet(t, s, "s1", impl.Variable{GUID: nvramGUID, Name: "B", Data: []byte("abcdefgh")})

	err := s.Set("s1", impl.Variable{GUID: nvramGUID, Name: "C", Data: []byte("z")})
	if !errors.Is(err, impl.ErrStoreFull) {
		t.Fatalf("Set into full store error = %v, want ErrStoreFull", err)
	}
}

func TestSetRejectsAuthenticatedFlag(t *testing.T) {
	s := newNvram()
	mustDefineStore(t, s, "s1", 64)

	v := impl.Variable{
		GUID: nvramGUID,
		Name: "PK",
		Data: []byte("pk"),
		Attr: impl.Attributes{Authenticated: true, NonVolatile: true},
	}
	if err := s.Set("s1", v); !errors.Is(err, impl.ErrAttributeConflict) {
		t.Fatalf("Set with authenticated attribute error = %v, want ErrAttributeConflict", err)
	}
}

func TestGetReturnsStoredVariable(t *testing.T) {
	s := newNvram()
	mustDefineStore(t, s, "s1", 64)
	want := impl.Variable{
		GUID: nvramGUID,
		Name: "Boot0001",
		Data: []byte("boot"),
		Attr: impl.Attributes{NonVolatile: true, RuntimeAccess: true},
	}
	mustSet(t, s, "s1", want)

	got, err := s.Get("s1", nvramGUID, "Boot0001")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if got.GUID != want.GUID || got.Name != want.Name {
		t.Fatalf("got key %q/%q, want %q/%q", got.GUID, got.Name, want.GUID, want.Name)
	}
	if !reflect.DeepEqual(got.Data, want.Data) {
		t.Fatalf("got data %q, want %q", got.Data, want.Data)
	}
	if got.Attr != want.Attr {
		t.Fatalf("got attributes %+v, want %+v", got.Attr, want.Attr)
	}
}

func TestEnumerateFiltersAndSorts(t *testing.T) {
	s := newNvram()
	mustDefineStore(t, s, "s1", 64)
	mustSet(t, s, "s1", impl.Variable{
		GUID: nvramGUID,
		Name: "Boot0002",
		Data: []byte("b2"),
		Attr: impl.Attributes{NonVolatile: true},
	})
	mustSet(t, s, "s1", impl.Variable{
		GUID: nvramGUID,
		Name: "Boot0001",
		Data: []byte("b1"),
		Attr: impl.Attributes{NonVolatile: true, RuntimeAccess: true},
	})
	mustSet(t, s, "s1", impl.Variable{
		GUID: nvramAlt,
		Name: "Secure",
		Data: []byte("sc"),
		Attr: impl.Attributes{RuntimeAccess: true},
	})

	byGUID, err := s.Enumerate("s1", impl.Filter{GUID: nvramGUID})
	if err != nil {
		t.Fatalf("Enumerate by guid failed: %v", err)
	}
	if len(byGUID) != 2 {
		t.Fatalf("guid filter count = %d, want 2", len(byGUID))
	}
	if byGUID[0].Name != "Boot0001" || byGUID[1].Name != "Boot0002" {
		t.Fatalf("guid filter order = %q,%q, want Boot0001,Boot0002", byGUID[0].Name, byGUID[1].Name)
	}

	byPrefix, err := s.Enumerate("s1", impl.Filter{NamePrefix: "Boot"})
	if err != nil {
		t.Fatalf("Enumerate by prefix failed: %v", err)
	}
	if len(byPrefix) != 2 {
		t.Fatalf("prefix filter count = %d, want 2", len(byPrefix))
	}

	runtimeOnly, err := s.Enumerate("s1", impl.Filter{RuntimeOnly: true})
	if err != nil {
		t.Fatalf("Enumerate by runtime failed: %v", err)
	}
	if len(runtimeOnly) != 2 {
		t.Fatalf("runtime filter count = %d, want 2", len(runtimeOnly))
	}
}

func TestAuthUpdateRejectsInvalidSignature(t *testing.T) {
	s := newNvram()
	mustDefineStore(t, s, "s1", 64)
	v := impl.Variable{
		GUID:    nvramGUID,
		Name:    "PK",
		Data:    []byte("pk"),
		Attr:    impl.Attributes{Authenticated: true, NonVolatile: true},
		Counter: 1,
	}

	err := s.AuthUpdate("s1", v, impl.Signature{Valid: false, KeyID: "key-1"})
	if !errors.Is(err, impl.ErrSignatureInvalid) {
		t.Fatalf("AuthUpdate with invalid signature error = %v, want ErrSignatureInvalid", err)
	}
	if err := s.AuthUpdate("s1", v, impl.Signature{Valid: true, KeyID: "key-1"}); err != nil {
		t.Fatalf("AuthUpdate with valid signature failed: %v", err)
	}
	got, err := s.Get("s1", nvramGUID, "PK")
	if err != nil {
		t.Fatalf("Get after AuthUpdate failed: %v", err)
	}
	if got.Counter != 1 {
		t.Fatalf("stored counter = %d, want 1", got.Counter)
	}
}

func TestAuthUpdateRejectsNonMonotonicCounter(t *testing.T) {
	s := newNvram()
	mustDefineStore(t, s, "s1", 64)
	v := impl.Variable{
		GUID:    nvramGUID,
		Name:    "PK",
		Data:    []byte("pk"),
		Attr:    impl.Attributes{Authenticated: true, NonVolatile: true},
		Counter: 5,
	}
	if err := s.AuthUpdate("s1", v, impl.Signature{Valid: true, KeyID: "key-1"}); err != nil {
		t.Fatalf("first AuthUpdate failed: %v", err)
	}

	if err := s.AuthUpdate("s1", v, impl.Signature{Valid: true, KeyID: "key-1"}); !errors.Is(err, impl.ErrCounterNotMonotonic) {
		t.Fatalf("AuthUpdate with equal counter error = %v, want ErrCounterNotMonotonic", err)
	}
	v.Counter = 4
	if err := s.AuthUpdate("s1", v, impl.Signature{Valid: true, KeyID: "key-1"}); !errors.Is(err, impl.ErrCounterNotMonotonic) {
		t.Fatalf("AuthUpdate with lower counter error = %v, want ErrCounterNotMonotonic", err)
	}
}

func TestExportImportKeepsVariables(t *testing.T) {
	s := newNvram()
	mustDefineStore(t, s, "s1", 64)
	mustSet(t, s, "s1", impl.Variable{
		GUID: nvramGUID,
		Name: "Boot0001",
		Data: []byte("boot"),
		Attr: impl.Attributes{NonVolatile: true, BootService: true},
	})
	auth := impl.Variable{
		GUID:    nvramGUID,
		Name:    "PK",
		Data:    []byte("pk"),
		Attr:    impl.Attributes{Authenticated: true, NonVolatile: true},
		Counter: 7,
	}
	if err := s.AuthUpdate("s1", auth, impl.Signature{Valid: true, KeyID: "key-1"}); err != nil {
		t.Fatalf("AuthUpdate failed: %v", err)
	}

	data, err := s.ExportState()
	if err != nil {
		t.Fatalf("ExportState failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("ExportState returned an empty payload")
	}

	restored := newNvram()
	if err := restored.ImportState(data); err != nil {
		t.Fatalf("ImportState failed: %v", err)
	}
	got, err := restored.Get("s1", nvramGUID, "PK")
	if err != nil {
		t.Fatalf("Get after import failed: %v", err)
	}
	if got.Counter != 7 {
		t.Fatalf("imported counter = %d, want 7", got.Counter)
	}
	vars, err := restored.Enumerate("s1", impl.Filter{})
	if err != nil {
		t.Fatalf("Enumerate after import failed: %v", err)
	}
	if len(vars) != 2 {
		t.Fatalf("imported variable count = %d, want 2", len(vars))
	}
	if err := restored.ImportState([]byte("garbage payload")); !errors.Is(err, impl.ErrBadState) {
		t.Fatalf("ImportState with garbage error = %v, want ErrBadState", err)
	}
}
