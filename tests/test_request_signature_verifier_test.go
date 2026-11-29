package task

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	impl "gsb/batch52-go-app-server-04"
)

var sigNow = time.Date(2026, 11, 26, 8, 0, 0, 0, time.UTC)

var sigSecret = []byte("0123456789abcdef0123456789abcdef")

func newSigVerifier(t *testing.T) *impl.RequestSignatureVerifier {
	t.Helper()
	v := impl.NewRequestSignatureVerifier()
	v.SetNow(sigNow)
	if err := v.SetSignedHeaders([]string{"content-type"}); err != nil {
		t.Fatalf("SetSignedHeaders failed: %v", err)
	}
	if err := v.AddKey("kid-1", sigSecret, sigNow.Add(-time.Hour), sigNow.Add(time.Hour)); err != nil {
		t.Fatalf("AddKey(kid-1) failed: %v", err)
	}
	return v
}

func sigBaseRequest() impl.Request {
	return impl.Request{
		Method:    "POST",
		Path:      "/v1/orders",
		Query:     map[string][]string{"a": {"1"}},
		Headers:   map[string]string{"content-type": "application/json"},
		Body:      []byte("hello"),
		KeyID:     "kid-1",
		Nonce:     "n-1",
		Timestamp: sigNow,
	}
}

func signRequest(t *testing.T, v *impl.RequestSignatureVerifier, req impl.Request) impl.Request {
	t.Helper()
	sig, err := v.Sign(req)
	if err != nil {
		t.Fatalf("Sign failed: %v", err)
	}
	req.Signature = sig
	return req
}

func TestAddKeyValidatesInputs(t *testing.T) {
	v := impl.NewRequestSignatureVerifier()
	v.SetNow(sigNow)

	if err := v.AddKey("   ", sigSecret, sigNow, sigNow.Add(time.Hour)); !errors.Is(err, impl.ErrInvalidKeyID) {
		t.Fatalf("blank key id error = %v, want ErrInvalidKeyID", err)
	}
	if err := v.AddKey("kid-1", []byte("short"), sigNow, sigNow.Add(time.Hour)); !errors.Is(err, impl.ErrInvalidSecret) {
		t.Fatalf("short secret error = %v, want ErrInvalidSecret", err)
	}
	if err := v.AddKey("kid-1", sigSecret, sigNow, sigNow); !errors.Is(err, impl.ErrInvalidKeyWindow) {
		t.Fatalf("empty window error = %v, want ErrInvalidKeyWindow", err)
	}
	if err := v.AddKey("kid-1", sigSecret, sigNow, sigNow.Add(-time.Minute)); !errors.Is(err, impl.ErrInvalidKeyWindow) {
		t.Fatalf("inverted window error = %v, want ErrInvalidKeyWindow", err)
	}
	if err := v.AddKey("kid-1", sigSecret, sigNow.Add(-time.Hour), sigNow.Add(time.Hour)); err != nil {
		t.Fatalf("AddKey valid failed: %v", err)
	}
}

func TestAddKeyRejectsDuplicate(t *testing.T) {
	v := newSigVerifier(t)

	if err := v.AddKey("kid-1", sigSecret, sigNow.Add(-time.Hour), sigNow.Add(time.Hour)); !errors.Is(err, impl.ErrKeyExists) {
		t.Fatalf("duplicate key error = %v, want ErrKeyExists", err)
	}
}

func TestSignRequiresKnownKey(t *testing.T) {
	v := newSigVerifier(t)
	req := sigBaseRequest()
	req.KeyID = "kid-missing"

	if _, err := v.Sign(req); !errors.Is(err, impl.ErrUnknownKey) {
		t.Fatalf("Sign unknown key error = %v, want ErrUnknownKey", err)
	}
	if _, err := v.Verify(req); !errors.Is(err, impl.ErrUnknownKey) {
		t.Fatalf("Verify unknown key error = %v, want ErrUnknownKey", err)
	}
}

func TestSignAndVerifyRoundTrip(t *testing.T) {
	v := newSigVerifier(t)
	signed := signRequest(t, v, sigBaseRequest())

	verdict, err := v.Verify(signed)
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if verdict.KeyID != "kid-1" || verdict.Canonical == "" {
		t.Fatalf("verdict = %+v, want key kid-1 with canonical text", verdict)
	}
	wantDigest := fmt.Sprintf("%x", sha256.Sum256([]byte("hello")))
	if verdict.BodyDigest != wantDigest {
		t.Fatalf("body digest = %s, want %s", verdict.BodyDigest, wantDigest)
	}
}

func TestVerifyRejectsTamperedBody(t *testing.T) {
	v := newSigVerifier(t)
	signed := signRequest(t, v, sigBaseRequest())
	signed.Body = []byte("hellp")

	if _, err := v.Verify(signed); !errors.Is(err, impl.ErrBadSignature) {
		t.Fatalf("tampered body error = %v, want ErrBadSignature", err)
	}
}

func TestVerifyRejectsUnknownKey(t *testing.T) {
	v := newSigVerifier(t)
	req := sigBaseRequest()
	req.KeyID = "kid-other"

	if _, err := v.Verify(req); !errors.Is(err, impl.ErrUnknownKey) {
		t.Fatalf("Verify unknown key error = %v, want ErrUnknownKey", err)
	}
}

func TestVerifyRejectsTimestampOutsideSkew(t *testing.T) {
	v := newSigVerifier(t)
	signed := signRequest(t, v, sigBaseRequest())
	signed.Timestamp = sigNow.Add(-10 * time.Minute)

	if _, err := v.Verify(signed); !errors.Is(err, impl.ErrClockSkew) {
		t.Fatalf("skewed timestamp error = %v, want ErrClockSkew", err)
	}
}

func TestVerifyRejectsTimestampOutsideKeyWindow(t *testing.T) {
	v := newSigVerifier(t)
	if err := v.AddKey("kid-early", sigSecret, sigNow.Add(time.Hour), sigNow.Add(2*time.Hour)); err != nil {
		t.Fatalf("AddKey(kid-early) failed: %v", err)
	}
	if err := v.AddKey("kid-late", sigSecret, sigNow.Add(-2*time.Hour), sigNow.Add(-time.Minute)); err != nil {
		t.Fatalf("AddKey(kid-late) failed: %v", err)
	}

	early := sigBaseRequest()
	early.KeyID = "kid-early"
	early = signRequest(t, v, early)
	if _, err := v.Verify(early); !errors.Is(err, impl.ErrKeyNotYetValid) {
		t.Fatalf("not-yet-valid key error = %v, want ErrKeyNotYetValid", err)
	}

	late := sigBaseRequest()
	late.KeyID = "kid-late"
	late.Timestamp = sigNow.Add(-30 * time.Second)
	late = signRequest(t, v, late)
	if _, err := v.Verify(late); !errors.Is(err, impl.ErrKeyExpired) {
		t.Fatalf("expired key error = %v, want ErrKeyExpired", err)
	}
}

func TestVerifyRejectsNonceReuse(t *testing.T) {
	v := newSigVerifier(t)
	signed := signRequest(t, v, sigBaseRequest())

	if _, err := v.Verify(signed); err != nil {
		t.Fatalf("first Verify failed: %v", err)
	}
	if _, err := v.Verify(signed); !errors.Is(err, impl.ErrNonceReused) {
		t.Fatalf("replayed nonce error = %v, want ErrNonceReused", err)
	}
	if err := v.ConsumeNonce("kid-1", "n-1", sigNow); !errors.Is(err, impl.ErrNonceReused) {
		t.Fatalf("direct ConsumeNonce replay error = %v, want ErrNonceReused", err)
	}
}

func TestVerifyRejectsMissingFields(t *testing.T) {
	v := newSigVerifier(t)
	signed := signRequest(t, v, sigBaseRequest())

	noPath := signed
	noPath.Path = ""
	if _, err := v.Verify(noPath); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("missing path error = %v, want ErrInvalidRequest", err)
	}
	noKey := signed
	noKey.KeyID = ""
	if _, err := v.Verify(noKey); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("missing key error = %v, want ErrInvalidRequest", err)
	}
	noNonce := signed
	noNonce.Nonce = ""
	if _, err := v.Verify(noNonce); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("missing nonce error = %v, want ErrInvalidRequest", err)
	}
	noTime := signed
	noTime.Timestamp = time.Time{}
	if _, err := v.Verify(noTime); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("missing timestamp error = %v, want ErrInvalidRequest", err)
	}
}

func TestCanonicalizeBuildsStableString(t *testing.T) {
	v := newSigVerifier(t)
	req := impl.Request{
		Method:  "post",
		Path:    "/v1/orders",
		Query:   map[string][]string{"a": {"1"}},
		Headers: map[string]string{"content-type": "application/json"},
		Body:    []byte("hi"),
	}

	canonical, digest, err := v.Canonicalize(req)
	if err != nil {
		t.Fatalf("Canonicalize failed: %v", err)
	}
	wantDigest := fmt.Sprintf("%x", sha256.Sum256([]byte("hi")))
	if digest != wantDigest {
		t.Fatalf("digest = %s, want %s", digest, wantDigest)
	}
	want := "POST\n/v1/orders\na=1\ncontent-type:application/json\n" + wantDigest
	if canonical != want {
		t.Fatalf("canonical = %q, want %q", canonical, want)
	}
}

func TestCanonicalizeRejectsOversizeBody(t *testing.T) {
	v := newSigVerifier(t)
	if err := v.SetMaxBody(4); err != nil {
		t.Fatalf("SetMaxBody failed: %v", err)
	}
	req := sigBaseRequest()
	req.Body = []byte("12345")

	if _, _, err := v.Canonicalize(req); !errors.Is(err, impl.ErrBodyTooLarge) {
		t.Fatalf("oversize body error = %v, want ErrBodyTooLarge", err)
	}
}

func TestConfigSettersRejectNonPositive(t *testing.T) {
	v := newSigVerifier(t)

	if err := v.SetSkew(0); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero skew error = %v, want ErrInvalidConfig", err)
	}
	if err := v.SetNonceWindow(0); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero nonce window error = %v, want ErrInvalidConfig", err)
	}
	if err := v.SetMaxBody(0); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero max body error = %v, want ErrInvalidConfig", err)
	}
	if err := v.SetNonceCapacity(0); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero nonce capacity error = %v, want ErrInvalidConfig", err)
	}
	if err := v.SetSignedHeaders(nil); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("empty signed headers error = %v, want ErrInvalidConfig", err)
	}
}

func TestStatsCountsSignsVerifiesRejections(t *testing.T) {
	v := newSigVerifier(t)
	signed := signRequest(t, v, sigBaseRequest())
	if _, err := v.Verify(signed); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	tampered := signed
	tampered.Body = []byte("tampered")
	tampered.Nonce = "n-2"
	if _, err := v.Verify(tampered); !errors.Is(err, impl.ErrBadSignature) {
		t.Fatalf("tampered Verify error = %v, want ErrBadSignature", err)
	}

	stats := v.Stats()
	if stats.Signs != 1 || stats.Verifies != 2 || stats.Rejected != 1 || stats.Keys != 1 {
		t.Fatalf("stats = %+v, want signs=1 verifies=2 rejected=1 keys=1", stats)
	}
}

func TestSnapshotRestorePreservesKeysAndNonceWindow(t *testing.T) {
	v := newSigVerifier(t)
	signed := signRequest(t, v, sigBaseRequest())
	if _, err := v.Verify(signed); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	data, err := v.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewRequestSignatureVerifier()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if _, err := restored.Verify(signed); !errors.Is(err, impl.ErrNonceReused) {
		t.Fatalf("restored nonce replay error = %v, want ErrNonceReused", err)
	}
	next := sigBaseRequest()
	next.Nonce = "n-2"
	next = signRequest(t, restored, next)
	if _, err := restored.Verify(next); err != nil {
		t.Fatalf("Verify after Restore failed: %v", err)
	}
}
