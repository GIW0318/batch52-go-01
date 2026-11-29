package task

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	impl "gsb/batch52-go-app-server-01"
)

var cursorNow = time.Date(2026, 11, 25, 9, 0, 0, 0, time.UTC)

func newCursorEncoder(t *testing.T) *impl.CursorPageEncoder {
	t.Helper()
	e := impl.NewCursorPageEncoder()
	e.SetNow(cursorNow)
	if err := e.SetSecret([]byte("0123456789abcdef")); err != nil {
		t.Fatalf("SetSecret failed: %v", err)
	}
	if err := e.SetTTL(10 * time.Minute); err != nil {
		t.Fatalf("SetTTL failed: %v", err)
	}
	return e
}

func addCursorItem(t *testing.T, e *impl.CursorPageEncoder, sortKey string) {
	t.Helper()
	it := impl.Item{
		Collection: "orders",
		Sort:       sortKey,
		ID:         "id-" + sortKey,
		Payload:    "payload-" + sortKey,
	}
	if err := e.Add(it); err != nil {
		t.Fatalf("Add(%s) failed: %v", sortKey, err)
	}
}

func TestEncodeRequiresConfiguredSecret(t *testing.T) {
	e := impl.NewCursorPageEncoder()
	e.SetNow(cursorNow)

	if err := e.SetSecret([]byte("short")); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("short secret error = %v, want ErrInvalidConfig", err)
	}
	_, err := e.Encode(impl.Key{Collection: "orders", Sort: "100", ID: "o-1"})
	if !errors.Is(err, impl.ErrNoSecret) {
		t.Fatalf("encode without secret error = %v, want ErrNoSecret", err)
	}
	if err := e.SetSecret([]byte("0123456789abcdef")); err != nil {
		t.Fatalf("SetSecret with valid length failed: %v", err)
	}
	if _, err := e.Encode(impl.Key{Collection: "orders", Sort: "100", ID: "o-1"}); err != nil {
		t.Fatalf("encode after SetSecret failed: %v", err)
	}
}

func TestEncodeRejectsBlankFields(t *testing.T) {
	e := newCursorEncoder(t)

	if _, err := e.Encode(impl.Key{Sort: "100", ID: "o-1"}); !errors.Is(err, impl.ErrInvalidKey) {
		t.Fatalf("blank collection error = %v, want ErrInvalidKey", err)
	}
	if _, err := e.Encode(impl.Key{Collection: "orders", ID: "o-1"}); !errors.Is(err, impl.ErrInvalidKey) {
		t.Fatalf("blank sort error = %v, want ErrInvalidKey", err)
	}
	if _, err := e.Encode(impl.Key{Collection: "orders", Sort: "100"}); !errors.Is(err, impl.ErrInvalidKey) {
		t.Fatalf("blank id error = %v, want ErrInvalidKey", err)
	}
}

func TestDecodeRoundTripsKeyBinding(t *testing.T) {
	e := newCursorEncoder(t)

	token, err := e.Encode(impl.Key{Collection: "orders", Sort: "2026-11-01", ID: "o-2"})
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	if token == "" {
		t.Fatal("Encode returned an empty cursor")
	}
	key, err := e.Decode(token)
	if err != nil {
		t.Fatalf("Decode failed: %v", err)
	}
	if key.Collection != "orders" || key.Sort != "2026-11-01" || key.ID != "o-2" || key.Desc {
		t.Fatalf("decoded key = %+v, want the encoded binding", key)
	}
	if !key.ExpiresAt.Equal(cursorNow.Add(10 * time.Minute)) {
		t.Fatalf("decoded expiry = %v, want %v", key.ExpiresAt, cursorNow.Add(10*time.Minute))
	}
}

func TestDecodeRejectsTamperedCursor(t *testing.T) {
	e := newCursorEncoder(t)

	token, err := e.Encode(impl.Key{Collection: "orders", Sort: "100", ID: "o-1"})
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	dot := strings.Index(token, ".")
	if dot < 0 || dot == len(token)-1 {
		t.Fatalf("cursor %q has no signature segment", token)
	}
	mac := []byte(token[dot+1:])
	if mac[0] == 'A' {
		mac[0] = 'B'
	} else {
		mac[0] = 'A'
	}
	tampered := token[:dot+1] + string(mac)

	if _, err := e.Decode(tampered); !errors.Is(err, impl.ErrBadSignature) {
		t.Fatalf("tampered cursor error = %v, want ErrBadSignature", err)
	}
}

func TestDecodeRejectsExpiredCursor(t *testing.T) {
	e := newCursorEncoder(t)

	token, err := e.Encode(impl.Key{Collection: "orders", Sort: "100", ID: "o-1"})
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	e.SetNow(cursorNow.Add(11 * time.Minute))
	if _, err := e.Decode(token); !errors.Is(err, impl.ErrCursorExpired) {
		t.Fatalf("expired cursor error = %v, want ErrCursorExpired", err)
	}
	explained, err := e.Explain(token)
	if err != nil {
		t.Fatalf("Explain on expired cursor failed: %v", err)
	}
	if explained.Sort != "100" || explained.ID != "o-1" {
		t.Fatalf("explained key = %+v, want the original binding", explained)
	}
}

func TestPageWalksAllPagesWithoutDuplicates(t *testing.T) {
	e := newCursorEncoder(t)
	for i := 1; i <= 5; i++ {
		addCursorItem(t, e, fmt.Sprintf("%02d", i))
	}

	seen := make([]string, 0, 5)
	first, err := e.Page(impl.PageRequest{Collection: "orders", Limit: 2})
	if err != nil {
		t.Fatalf("first page failed: %v", err)
	}
	if len(first.Items) != 2 || first.Items[0].Sort != "01" || first.Items[1].Sort != "02" {
		t.Fatalf("first page = %+v", first.Items)
	}
	if first.Next == "" {
		t.Fatal("first page returned no next cursor")
	}
	if first.Truncated {
		t.Fatal("first page unexpectedly marked truncated")
	}
	for _, it := range first.Items {
		seen = append(seen, it.ID)
	}

	second, err := e.Page(impl.PageRequest{Collection: "orders", Cursor: first.Next, Limit: 2})
	if err != nil {
		t.Fatalf("second page failed: %v", err)
	}
	if len(second.Items) != 2 || second.Items[0].Sort != "03" || second.Items[1].Sort != "04" {
		t.Fatalf("second page = %+v", second.Items)
	}
	for _, it := range second.Items {
		seen = append(seen, it.ID)
	}

	third, err := e.Page(impl.PageRequest{Collection: "orders", Cursor: second.Next, Limit: 2})
	if err != nil {
		t.Fatalf("third page failed: %v", err)
	}
	if len(third.Items) != 1 || third.Items[0].Sort != "05" {
		t.Fatalf("third page = %+v", third.Items)
	}
	if third.Next != "" {
		t.Fatalf("last page returned next cursor %q", third.Next)
	}
	seen = append(seen, third.Items[0].ID)

	unique := map[string]bool{}
	for _, id := range seen {
		if unique[id] {
			t.Fatalf("item %s appeared on more than one page", id)
		}
		unique[id] = true
	}
	if len(unique) != 5 {
		t.Fatalf("walked %d distinct items, want 5", len(unique))
	}
}

func TestPageDescendingOrder(t *testing.T) {
	e := newCursorEncoder(t)
	for i := 1; i <= 5; i++ {
		addCursorItem(t, e, fmt.Sprintf("%02d", i))
	}

	first, err := e.Page(impl.PageRequest{Collection: "orders", Limit: 2, Desc: true})
	if err != nil {
		t.Fatalf("descending first page failed: %v", err)
	}
	if len(first.Items) != 2 || first.Items[0].Sort != "05" || first.Items[1].Sort != "04" {
		t.Fatalf("descending first page = %+v", first.Items)
	}
	second, err := e.Page(impl.PageRequest{Collection: "orders", Cursor: first.Next, Limit: 2, Desc: true})
	if err != nil {
		t.Fatalf("descending second page failed: %v", err)
	}
	if len(second.Items) != 2 || second.Items[0].Sort != "03" || second.Items[1].Sort != "02" {
		t.Fatalf("descending second page = %+v", second.Items)
	}
	third, err := e.Page(impl.PageRequest{Collection: "orders", Cursor: second.Next, Limit: 2, Desc: true})
	if err != nil {
		t.Fatalf("descending third page failed: %v", err)
	}
	if len(third.Items) != 1 || third.Items[0].Sort != "01" || third.Next != "" {
		t.Fatalf("descending third page = %+v next=%q", third.Items, third.Next)
	}
}

func TestAfterReturnsItemsStrictlyAfterKey(t *testing.T) {
	e := newCursorEncoder(t)
	for i := 1; i <= 5; i++ {
		addCursorItem(t, e, fmt.Sprintf("%02d", i))
	}

	items, err := e.After("orders", impl.Key{Collection: "orders", Sort: "02", ID: "id-02"}, 10)
	if err != nil {
		t.Fatalf("After failed: %v", err)
	}
	if len(items) != 3 || items[0].Sort != "03" || items[1].Sort != "04" || items[2].Sort != "05" {
		t.Fatalf("After(02) = %+v", items)
	}
	tail, err := e.After("orders", impl.Key{Collection: "orders", Sort: "05", ID: "id-05"}, 10)
	if err != nil {
		t.Fatalf("After(last) failed: %v", err)
	}
	if len(tail) != 0 {
		t.Fatalf("After(last) returned %d items, want 0", len(tail))
	}
}

func TestPageRejectsInvalidLimit(t *testing.T) {
	e := newCursorEncoder(t)
	addCursorItem(t, e, "01")

	if _, err := e.Page(impl.PageRequest{Collection: "orders", Limit: 0}); !errors.Is(err, impl.ErrInvalidLimit) {
		t.Fatalf("zero limit error = %v, want ErrInvalidLimit", err)
	}
	if _, err := e.Page(impl.PageRequest{Collection: "orders", Limit: -2}); !errors.Is(err, impl.ErrInvalidLimit) {
		t.Fatalf("negative limit error = %v, want ErrInvalidLimit", err)
	}
	if _, err := e.After("orders", impl.Key{Collection: "orders", Sort: "01", ID: "id-01"}, 0); !errors.Is(err, impl.ErrInvalidLimit) {
		t.Fatalf("After zero limit error = %v, want ErrInvalidLimit", err)
	}
}

func TestAddRejectsDuplicateAndBlankItem(t *testing.T) {
	e := newCursorEncoder(t)

	if err := e.Add(impl.Item{Collection: "orders", ID: "id-01"}); !errors.Is(err, impl.ErrInvalidKey) {
		t.Fatalf("blank sort error = %v, want ErrInvalidKey", err)
	}
	addCursorItem(t, e, "01")
	dup := impl.Item{Collection: "orders", Sort: "01", ID: "id-01", Payload: "other"}
	if err := e.Add(dup); !errors.Is(err, impl.ErrDuplicateItem) {
		t.Fatalf("duplicate error = %v, want ErrDuplicateItem", err)
	}
	if got := e.Count("orders"); got != 1 {
		t.Fatalf("Count(orders) = %d, want 1", got)
	}
}

func TestInvalidateRevokesIssuedCursors(t *testing.T) {
	e := newCursorEncoder(t)
	addCursorItem(t, e, "01")
	addCursorItem(t, e, "02")

	token, err := e.Encode(impl.Key{Collection: "orders", Sort: "01", ID: "id-01"})
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	if revoked := e.Invalidate("orders"); revoked != 1 {
		t.Fatalf("Invalidate returned %d, want 1", revoked)
	}
	if _, err := e.Page(impl.PageRequest{Collection: "orders", Cursor: token, Limit: 1}); !errors.Is(err, impl.ErrCursorRevoked) {
		t.Fatalf("page with revoked cursor error = %v, want ErrCursorRevoked", err)
	}

	fresh, err := e.Encode(impl.Key{Collection: "orders", Sort: "01", ID: "id-01"})
	if err != nil {
		t.Fatalf("Encode after Invalidate failed: %v", err)
	}
	result, err := e.Page(impl.PageRequest{Collection: "orders", Cursor: fresh, Limit: 1})
	if err != nil {
		t.Fatalf("page with fresh cursor failed: %v", err)
	}
	if len(result.Items) != 1 || result.Items[0].Sort != "02" {
		t.Fatalf("fresh cursor page = %+v", result.Items)
	}
}

func TestStatsCountIssuedDecodedRejected(t *testing.T) {
	e := newCursorEncoder(t)
	addCursorItem(t, e, "01")

	token, err := e.Encode(impl.Key{Collection: "orders", Sort: "01", ID: "id-01"})
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	if _, err := e.Decode(token); err != nil {
		t.Fatalf("Decode failed: %v", err)
	}
	dot := strings.Index(token, ".")
	mac := []byte(token[dot+1:])
	if mac[0] == 'A' {
		mac[0] = 'B'
	} else {
		mac[0] = 'A'
	}
	if _, err := e.Decode(token[:dot+1] + string(mac)); !errors.Is(err, impl.ErrBadSignature) {
		t.Fatalf("tampered decode error = %v, want ErrBadSignature", err)
	}
	e.SetNow(cursorNow.Add(11 * time.Minute))
	if _, err := e.Decode(token); !errors.Is(err, impl.ErrCursorExpired) {
		t.Fatalf("expired decode error = %v, want ErrCursorExpired", err)
	}

	stats := e.Stats()
	if stats.Issued != 1 || stats.Decoded != 1 || stats.Rejected != 2 || stats.Expired != 1 {
		t.Fatalf("stats = %+v, want issued=1 decoded=1 rejected=2 expired=1", stats)
	}
}

func TestSnapshotRestorePreservesItemsAndCursors(t *testing.T) {
	e := newCursorEncoder(t)
	for i := 1; i <= 5; i++ {
		addCursorItem(t, e, fmt.Sprintf("%02d", i))
	}
	token, err := e.Encode(impl.Key{Collection: "orders", Sort: "02", ID: "id-02"})
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	data, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewCursorPageEncoder()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.Count("orders"); got != 5 {
		t.Fatalf("restored Count(orders) = %d, want 5", got)
	}
	result, err := restored.Page(impl.PageRequest{Collection: "orders", Cursor: token, Limit: 3})
	if err != nil {
		t.Fatalf("Page after Restore failed: %v", err)
	}
	if len(result.Items) != 3 || result.Items[0].Sort != "03" || result.Items[2].Sort != "05" {
		t.Fatalf("restored page = %+v", result.Items)
	}
}

func TestRestoreRejectsCorruptPayload(t *testing.T) {
	e := newCursorEncoder(t)
	addCursorItem(t, e, "01")
	addCursorItem(t, e, "02")

	if err := e.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore error = %v, want ErrBadSnapshot", err)
	}
	if got := e.Count("orders"); got != 2 {
		t.Fatalf("Count after failed Restore = %d, want 2", got)
	}
	if _, err := e.Encode(impl.Key{Collection: "orders", Sort: "01", ID: "id-01"}); err != nil {
		t.Fatalf("Encode after failed Restore failed: %v", err)
	}
}

func TestPageStartsFromBeginningWithoutCursor(t *testing.T) {
	e := newCursorEncoder(t)
	addCursorItem(t, e, "01")
	addCursorItem(t, e, "02")
	addCursorItem(t, e, "03")

	result, err := e.Page(impl.PageRequest{Collection: "orders", Limit: 10})
	if err != nil {
		t.Fatalf("Page failed: %v", err)
	}
	if len(result.Items) != 3 || result.Items[0].Sort != "01" || result.Items[2].Sort != "03" {
		t.Fatalf("first page = %+v", result.Items)
	}
	if result.Next != "" {
		t.Fatalf("complete page returned next cursor %q", result.Next)
	}
	if result.Truncated {
		t.Fatal("complete page marked truncated")
	}
}
