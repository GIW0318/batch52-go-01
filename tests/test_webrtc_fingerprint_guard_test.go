package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-safety-net2-05"
)

const (
	fpA = "sha-256 11:22:33"
	fpB = "sha-256 44:55:66"
	fpC = "sha-256 77:88:99"
)

func newWebrtcGuard() *impl.WebrtcFingerprintGuard {
	return impl.NewWebrtcFingerprintGuard(impl.GuardConfig{
		AllowedNetworks: []string{"10.20.0.0/16", "192.0.2.0/24"},
		MaxGenerations:  8,
	})
}

func sampleOffer(sessionID string, generation int, fingerprints []string) impl.Offer {
	return impl.Offer{
		SessionID:    sessionID,
		Generation:   generation,
		Fingerprints: fingerprints,
		Credentials: []impl.Credential{{
			Username: "user-" + sessionID,
			Password: "pass-" + sessionID,
		}},
		Media: []impl.MediaLine{
			{Index: 0, Kind: "audio", Direction: "sendrecv"},
			{Index: 1, Kind: "video", Direction: "sendrecv"},
		},
	}
}

func mustOffer(t *testing.T, g *impl.WebrtcFingerprintGuard, o impl.Offer) {
	t.Helper()
	if err := g.Offer(o); err != nil {
		t.Fatalf("Offer(%s gen %d) failed: %v", o.SessionID, o.Generation, err)
	}
}

func answerFor(sessionID string, generation int, fingerprints []string) impl.Answer {
	return impl.Answer{SessionID: sessionID, Generation: generation, Fingerprints: fingerprints}
}

func mustAnswer(t *testing.T, g *impl.WebrtcFingerprintGuard, sessionID string, generation int, fingerprints []string) impl.BindResult {
	t.Helper()
	result, err := g.Answer(answerFor(sessionID, generation, fingerprints))
	if err != nil {
		t.Fatalf("Answer(%s gen %d) failed: %v", sessionID, generation, err)
	}
	return result
}

func TestOfferRejectsBlankSessionAndEmptyFingerprints(t *testing.T) {
	g := newWebrtcGuard()

	blank := sampleOffer("   ", 1, []string{fpA})
	if err := g.Offer(blank); !errors.Is(err, impl.ErrInvalidSession) {
		t.Fatalf("blank session error = %v, want ErrInvalidSession", err)
	}
	empty := sampleOffer("s1", 1, nil)
	if err := g.Offer(empty); !errors.Is(err, impl.ErrNoFingerprint) {
		t.Fatalf("empty fingerprint error = %v, want ErrNoFingerprint", err)
	}
}

func TestOfferRejectsDuplicateMediaIndex(t *testing.T) {
	g := newWebrtcGuard()

	offer := sampleOffer("s1", 1, []string{fpA})
	offer.Media = []impl.MediaLine{
		{Index: 0, Kind: "audio", Direction: "sendrecv"},
		{Index: 0, Kind: "video", Direction: "sendrecv"},
	}
	if err := g.Offer(offer); !errors.Is(err, impl.ErrInvalidMediaLine) {
		t.Fatalf("duplicate media index error = %v, want ErrInvalidMediaLine", err)
	}
}

func TestOfferRejectsCredentialReuseAcrossSessions(t *testing.T) {
	g := newWebrtcGuard()
	first := sampleOffer("s1", 1, []string{fpA})
	mustOffer(t, g, first)

	second := sampleOffer("s2", 1, []string{fpB})
	second.Credentials = first.Credentials
	if err := g.Offer(second); !errors.Is(err, impl.ErrCredentialReuse) {
		t.Fatalf("reused credential error = %v, want ErrCredentialReuse", err)
	}
	if !g.CredentialUsed(first.Credentials[0].Username, first.Credentials[0].Password) {
		t.Fatal("CredentialUsed did not report the credential bound to s1")
	}
}

func TestAnswerRejectsMismatchedGeneration(t *testing.T) {
	g := newWebrtcGuard()
	mustOffer(t, g, sampleOffer("s1", 1, []string{fpA}))

	if _, err := g.Answer(answerFor("s1", 2, []string{fpA})); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("numeric generation mismatch error = %v, want ErrStaleGeneration", err)
	}
}

func TestAnswerRejectsFingerprintOutsideOffer(t *testing.T) {
	g := newWebrtcGuard()
	mustOffer(t, g, sampleOffer("s1", 1, []string{fpA, fpB}))

	if _, err := g.Answer(answerFor("s1", 1, []string{fpA, fpC})); !errors.Is(err, impl.ErrFingerprintNotInOffer) {
		t.Fatalf("foreign fingerprint error = %v, want ErrFingerprintNotInOffer", err)
	}
	frozen, err := g.Fingerprints("s1", 1)
	if err != nil {
		t.Fatalf("Fingerprints failed: %v", err)
	}
	if len(frozen) != 2 {
		t.Fatalf("fingerprint set after rejected answer = %v, want the untouched offer set", frozen)
	}
}

func TestAnswerFreezesFingerprintSet(t *testing.T) {
	g := newWebrtcGuard()
	mustOffer(t, g, sampleOffer("s1", 1, []string{fpA, fpB}))

	result := mustAnswer(t, g, "s1", 1, []string{fpA})
	if !result.Matched || result.SessionID != "s1" || result.Generation != 1 {
		t.Fatalf("answer result = %+v, want matched s1 generation 1", result)
	}
	frozen, err := g.Fingerprints("s1", 1)
	if err != nil {
		t.Fatalf("Fingerprints failed: %v", err)
	}
	if len(frozen) != 1 || frozen[0] != fpA {
		t.Fatalf("frozen set = %v, want only %s", frozen, fpA)
	}
	view, err := g.Session("s1")
	if err != nil {
		t.Fatalf("Session failed: %v", err)
	}
	if !view.Answered || view.Generation != 1 {
		t.Fatalf("session view = %+v, want answered generation 1", view)
	}
}

func TestAnswerRejectsSecondAnswerForGeneration(t *testing.T) {
	g := newWebrtcGuard()
	mustOffer(t, g, sampleOffer("s1", 1, []string{fpA, fpB}))
	mustAnswer(t, g, "s1", 1, []string{fpA})

	if _, err := g.Answer(answerFor("s1", 1, []string{fpB})); !errors.Is(err, impl.ErrAlreadyAnswered) {
		t.Fatalf("second answer error = %v, want ErrAlreadyAnswered", err)
	}
}

func TestBindMatchesFrozenFingerprint(t *testing.T) {
	g := newWebrtcGuard()
	mustOffer(t, g, sampleOffer("s1", 1, []string{fpA, fpB}))
	mustAnswer(t, g, "s1", 1, []string{fpA})

	result, err := g.Bind("s1", 1, fpA)
	if err != nil {
		t.Fatalf("Bind failed: %v", err)
	}
	if !result.Matched || result.SessionID != "s1" || result.Generation != 1 {
		t.Fatalf("bind result = %+v, want a match for s1 generation 1", result)
	}
}

func TestBindRejectsUnfrozenFingerprint(t *testing.T) {
	g := newWebrtcGuard()
	mustOffer(t, g, sampleOffer("s1", 1, []string{fpA, fpB}))
	mustAnswer(t, g, "s1", 1, []string{fpA})

	result, err := g.Bind("s1", 1, fpB)
	if !errors.Is(err, impl.ErrFingerprintMismatch) {
		t.Fatalf("unfrozen fingerprint error = %v, want ErrFingerprintMismatch", err)
	}
	if result.Matched || result.Reason != "fingerprint-mismatch" {
		t.Fatalf("bind result = %+v, want an explicit mismatch", result)
	}
}

func TestBindRejectsUnknownSession(t *testing.T) {
	g := newWebrtcGuard()

	if _, err := g.Bind("session-missing", 1, fpA); !errors.Is(err, impl.ErrUnknownSession) {
		t.Fatalf("unknown session error = %v, want ErrUnknownSession", err)
	}
}

func TestAddCandidateRejectsLoopback(t *testing.T) {
	g := newWebrtcGuard()
	mustOffer(t, g, sampleOffer("s1", 1, []string{fpA}))
	mustAnswer(t, g, "s1", 1, []string{fpA})

	loopback := impl.Candidate{SessionID: "s1", Generation: 1, MediaIndex: 0, Address: "127.0.0.1", Port: 5000, Protocol: "udp", Source: "10.20.0.5"}
	if err := g.AddCandidate(loopback); !errors.Is(err, impl.ErrCandidateDenied) {
		t.Fatalf("loopback candidate error = %v, want ErrCandidateDenied", err)
	}
	linkLocal := loopback
	linkLocal.Address = "169.254.10.10"
	if err := g.AddCandidate(linkLocal); !errors.Is(err, impl.ErrCandidateDenied) {
		t.Fatalf("link local candidate error = %v, want ErrCandidateDenied", err)
	}
}

func TestAddCandidateRejectsNetworkOutsidePolicy(t *testing.T) {
	g := newWebrtcGuard()
	mustOffer(t, g, sampleOffer("s1", 1, []string{fpA}))
	mustAnswer(t, g, "s1", 1, []string{fpA})

	foreign := impl.Candidate{SessionID: "s1", Generation: 1, MediaIndex: 0, Address: "203.0.113.9", Port: 5000, Protocol: "udp", Source: "10.20.0.5"}
	if err := g.AddCandidate(foreign); !errors.Is(err, impl.ErrCandidateDenied) {
		t.Fatalf("foreign network candidate error = %v, want ErrCandidateDenied", err)
	}

	allowed := foreign
	allowed.Address = "10.20.1.5"
	if err := g.AddCandidate(allowed); err != nil {
		t.Fatalf("allowed candidate rejected: %v", err)
	}
	view, err := g.Session("s1")
	if err != nil {
		t.Fatalf("Session failed: %v", err)
	}
	if view.Candidates != 1 {
		t.Fatalf("candidate count = %d, want 1 accepted candidate", view.Candidates)
	}
}

func TestRenegotiateRejectsFingerprintExpansion(t *testing.T) {
	g := newWebrtcGuard()
	mustOffer(t, g, sampleOffer("s1", 1, []string{fpA, fpB}))
	mustAnswer(t, g, "s1", 1, []string{fpA, fpB})

	reneg := sampleOffer("s1", 2, []string{fpA, fpC})
	if err := g.Renegotiate(reneg); !errors.Is(err, impl.ErrFingerprintExpanded) {
		t.Fatalf("expanded fingerprint error = %v, want ErrFingerprintExpanded", err)
	}
	view, err := g.Session("s1")
	if err != nil {
		t.Fatalf("Session failed: %v", err)
	}
	if view.Generation != 1 {
		t.Fatalf("generation advanced to %d after a rejected renegotiation", view.Generation)
	}
}

func TestRenegotiateAcceptsSubsetAndKeepsMedia(t *testing.T) {
	g := newWebrtcGuard()
	mustOffer(t, g, sampleOffer("s1", 1, []string{fpA, fpB}))
	mustAnswer(t, g, "s1", 1, []string{fpA, fpB})

	reneg := impl.Offer{
		SessionID:    "s1",
		Generation:   2,
		Fingerprints: []string{fpA},
		Media: []impl.MediaLine{
			{Index: 0, Kind: "audio", Direction: "sendonly"},
		},
	}
	if err := g.Renegotiate(reneg); err != nil {
		t.Fatalf("Renegotiate failed: %v", err)
	}
	view, err := g.Session("s1")
	if err != nil {
		t.Fatalf("Session failed: %v", err)
	}
	if view.Generation != 2 || view.MediaCount != 1 {
		t.Fatalf("view = %+v, want generation 2 with a single media line", view)
	}
	frozen, err := g.Fingerprints("s1", 2)
	if err != nil {
		t.Fatalf("Fingerprints failed: %v", err)
	}
	if len(frozen) != 1 || frozen[0] != fpA {
		t.Fatalf("frozen set after renegotiation = %v, want only %s", frozen, fpA)
	}
}

func TestSnapshotRestorePreservesFingerprintBinding(t *testing.T) {
	g := newWebrtcGuard()
	mustOffer(t, g, sampleOffer("s1", 1, []string{fpA, fpB}))
	mustAnswer(t, g, "s1", 1, []string{fpA})

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newWebrtcGuard()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	result, err := restored.Bind("s1", 1, fpA)
	if err != nil {
		t.Fatalf("Bind after Restore failed: %v", err)
	}
	if !result.Matched {
		t.Fatalf("frozen fingerprint lost across Restore: %+v", result)
	}
	if _, err := restored.Bind("s1", 1, fpB); !errors.Is(err, impl.ErrFingerprintMismatch) {
		t.Fatalf("unfrozen fingerprint accepted after Restore: %v", err)
	}
}
