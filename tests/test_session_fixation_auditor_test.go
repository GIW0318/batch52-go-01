package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch52-go-safety-vuln-03"
)

func flowFixture(t *testing.T, a *impl.SessionFixationAuditor) impl.Run {
	t.Helper()
	run, err := a.Begin(impl.FlowSpec{
		FlowID:  "login-flow",
		Channel: impl.ChannelDefault,
		Tenant:  "t1",
		Steps:   []string{"visit", "login", "home"},
	})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	return run
}

func hasFinding(findings []impl.Finding, code string) bool {
	for _, f := range findings {
		if f.Code == code {
			return true
		}
	}
	return false
}

func observeVisit(t *testing.T, a *impl.SessionFixationAuditor, runID string, setCookie string) {
	t.Helper()
	if _, err := a.Observe(runID, "visit", impl.Request{URL: "/visit"}, impl.Response{Status: 200, SetCookies: []string{setCookie}}); err != nil {
		t.Fatalf("Observe visit failed: %v", err)
	}
}

func TestBeginRejectsInvalidFlow(t *testing.T) {
	a := impl.NewSessionFixationAuditor()

	if _, err := a.Begin(impl.FlowSpec{Steps: []string{"visit"}}); !errors.Is(err, impl.ErrInvalidFlow) {
		t.Fatalf("blank flow id error = %v, want ErrInvalidFlow", err)
	}
	if _, err := a.Begin(impl.FlowSpec{FlowID: "f1"}); !errors.Is(err, impl.ErrInvalidFlow) {
		t.Fatalf("empty step list error = %v, want ErrInvalidFlow", err)
	}
	if _, err := a.Begin(impl.FlowSpec{FlowID: "f1", Steps: []string{"visit", "visit"}}); !errors.Is(err, impl.ErrInvalidFlow) {
		t.Fatalf("duplicate steps error = %v, want ErrInvalidFlow", err)
	}
}

func TestBeginAssignsRunIDAndDefaultsChannel(t *testing.T) {
	a := impl.NewSessionFixationAuditor()

	run, err := a.Begin(impl.FlowSpec{FlowID: "login-flow", Steps: []string{"visit", "login"}})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	if run.ID == "" {
		t.Fatal("Begin returned an empty run id")
	}
	if run.Channel != impl.ChannelDefault {
		t.Fatalf("channel = %q, want %q", run.Channel, impl.ChannelDefault)
	}
	if run.State != impl.StateOpen || run.FlowID != "login-flow" {
		t.Fatalf("run = %+v, want open run of login-flow", run)
	}

	other, err := a.Begin(impl.FlowSpec{FlowID: "login-flow", Steps: []string{"visit", "login"}})
	if err != nil {
		t.Fatalf("second Begin failed: %v", err)
	}
	if other.ID == run.ID {
		t.Fatalf("two runs share the id %q", run.ID)
	}
}

func TestObserveRejectsUnknownRun(t *testing.T) {
	a := impl.NewSessionFixationAuditor()

	_, err := a.Observe("run-missing", "visit", impl.Request{URL: "/visit"}, impl.Response{Status: 200})
	if !errors.Is(err, impl.ErrRunNotFound) {
		t.Fatalf("unknown run error = %v, want ErrRunNotFound", err)
	}
}

func TestObserveAcceptsRegularStep(t *testing.T) {
	a := impl.NewSessionFixationAuditor()
	run := flowFixture(t, a)

	note, err := a.Observe(run.ID, "login", impl.Request{URL: "/login", Cookies: []string{"sid=abc"}}, impl.Response{Status: 200, SetCookies: []string{"sid=abc; Path=/"}})
	if err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	if !note.Accepted {
		t.Fatalf("note = %+v, want accepted", note)
	}
	if note.RunID != run.ID || note.Step != "login" {
		t.Fatalf("note identity = %+v, want run %s step login", note, run.ID)
	}
}

func TestObserveRejectsStepOutsideFlow(t *testing.T) {
	a := impl.NewSessionFixationAuditor()
	run := flowFixture(t, a)

	_, err := a.Observe(run.ID, "admin", impl.Request{URL: "/admin"}, impl.Response{Status: 200})
	if !errors.Is(err, impl.ErrUnknownStep) {
		t.Fatalf("undeclared step error = %v, want ErrUnknownStep", err)
	}
	if _, err := a.Observe(run.ID, "visit", impl.Request{URL: "/visit"}, impl.Response{Status: 200}); err != nil {
		t.Fatalf("Observe after a rejected step failed: %v", err)
	}
}

func TestMarkRejectsUnknownLabel(t *testing.T) {
	a := impl.NewSessionFixationAuditor()
	run := flowFixture(t, a)

	if err := a.Mark(run.ID, "approved"); !errors.Is(err, impl.ErrUnknownLabel) {
		t.Fatalf("unknown label error = %v, want ErrUnknownLabel", err)
	}
	if err := a.Mark("run-missing", impl.LabelLoginOK); !errors.Is(err, impl.ErrRunNotFound) {
		t.Fatalf("mark on missing run error = %v, want ErrRunNotFound", err)
	}
	if err := a.Mark(run.ID, impl.LabelLoginOK); err != nil {
		t.Fatalf("Mark(login_ok) failed: %v", err)
	}
}

func TestVerdictFlagsUnchangedSessionOnLogin(t *testing.T) {
	a := impl.NewSessionFixationAuditor()
	run := flowFixture(t, a)

	observeVisit(t, a, run.ID, "sid=aaa; Path=/")
	if err := a.Mark(run.ID, impl.LabelLoginOK); err != nil {
		t.Fatalf("Mark(login_ok) failed: %v", err)
	}
	if _, err := a.Observe(run.ID, "login", impl.Request{URL: "/login", Cookies: []string{"sid=aaa"}}, impl.Response{Status: 200, SetCookies: []string{"sid=aaa; Path=/"}}); err != nil {
		t.Fatalf("Observe login failed: %v", err)
	}

	findings, err := a.Verdict(run.ID)
	if err != nil {
		t.Fatalf("Verdict failed: %v", err)
	}
	if !hasFinding(findings, impl.FindingNoRotation) {
		t.Fatalf("findings = %+v, want %s", findings, impl.FindingNoRotation)
	}
	for _, f := range findings {
		if f.Code == impl.FindingNoRotation && f.Severity != impl.SeverityHigh {
			t.Fatalf("no_rotation severity = %q, want high", f.Severity)
		}
	}
}

func TestVerdictAcceptsRotatedSessionOnLogin(t *testing.T) {
	a := impl.NewSessionFixationAuditor()
	run := flowFixture(t, a)

	observeVisit(t, a, run.ID, "sid=aaa; Path=/")
	if err := a.Mark(run.ID, impl.LabelLoginOK); err != nil {
		t.Fatalf("Mark(login_ok) failed: %v", err)
	}
	if _, err := a.Observe(run.ID, "login", impl.Request{URL: "/login", Cookies: []string{"sid=aaa"}}, impl.Response{Status: 200, SetCookies: []string{"sid=bbb; Path=/"}}); err != nil {
		t.Fatalf("Observe login failed: %v", err)
	}

	findings, err := a.Verdict(run.ID)
	if err != nil {
		t.Fatalf("Verdict failed: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("findings = %+v, want none after a rotated login", findings)
	}
}

func TestVerdictFlagsLogoutStillAccepted(t *testing.T) {
	a := impl.NewSessionFixationAuditor()
	run := flowFixture(t, a)

	observeVisit(t, a, run.ID, "sid=aaa; Path=/")
	if err := a.Mark(run.ID, impl.LabelLoginOK); err != nil {
		t.Fatalf("Mark(login_ok) failed: %v", err)
	}
	if _, err := a.Observe(run.ID, "login", impl.Request{URL: "/login", Cookies: []string{"sid=aaa"}}, impl.Response{Status: 200, SetCookies: []string{"sid=bbb; Path=/"}}); err != nil {
		t.Fatalf("Observe login failed: %v", err)
	}
	if err := a.Mark(run.ID, impl.LabelLogout); err != nil {
		t.Fatalf("Mark(logout) failed: %v", err)
	}
	if _, err := a.Observe(run.ID, "home", impl.Request{URL: "/home", Cookies: []string{"sid=bbb"}}, impl.Response{Status: 200}); err != nil {
		t.Fatalf("Observe home failed: %v", err)
	}

	findings, err := a.Verdict(run.ID)
	if err != nil {
		t.Fatalf("Verdict failed: %v", err)
	}
	if !hasFinding(findings, impl.FindingLogoutStillValid) {
		t.Fatalf("findings = %+v, want %s", findings, impl.FindingLogoutStillValid)
	}
}

func TestCookiesTracksLatestValue(t *testing.T) {
	a := impl.NewSessionFixationAuditor()
	run := flowFixture(t, a)

	if _, err := a.Observe(run.ID, "visit", impl.Request{URL: "/visit"}, impl.Response{Status: 200, SetCookies: []string{"sid=a; Path=/"}}); err != nil {
		t.Fatalf("first Observe failed: %v", err)
	}
	if _, err := a.Observe(run.ID, "login", impl.Request{URL: "/login"}, impl.Response{Status: 200, SetCookies: []string{"sid=b; Path=/"}}); err != nil {
		t.Fatalf("second Observe failed: %v", err)
	}

	states, err := a.Cookies(run.ID)
	if err != nil {
		t.Fatalf("Cookies failed: %v", err)
	}
	if len(states) != 1 {
		t.Fatalf("cookie records = %d, want 1", len(states))
	}
	st := states[0]
	if st.Name != "sid" || st.Last != "b" || st.Seen != 2 {
		t.Fatalf("cookie state = %+v, want sid with last b seen twice", st)
	}
	if len(st.Values) != 2 || st.Values[0] != "a" || st.Values[1] != "b" {
		t.Fatalf("values = %v, want [a b]", st.Values)
	}
}

func TestSetPolicyRejectsInvalidPolicy(t *testing.T) {
	a := impl.NewSessionFixationAuditor()

	if err := a.SetPolicy(impl.Policy{MaxChannels: 1}); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("blank tenant policy error = %v, want ErrInvalidPolicy", err)
	}
	if err := a.SetPolicy(impl.Policy{Tenant: "t1", MaxChannels: -1}); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("negative channel cap error = %v, want ErrInvalidPolicy", err)
	}
	if err := a.SetPolicy(impl.Policy{Tenant: "t1", RotateOnLogin: true, RevokeOnLogout: true, MaxChannels: 1}); err != nil {
		t.Fatalf("SetPolicy valid failed: %v", err)
	}
}

func TestCloseFreezesRun(t *testing.T) {
	a := impl.NewSessionFixationAuditor()
	run := flowFixture(t, a)
	observeVisit(t, a, run.ID, "sid=aaa; Path=/")
	if _, err := a.Observe(run.ID, "login", impl.Request{URL: "/login"}, impl.Response{Status: 200}); err != nil {
		t.Fatalf("Observe login failed: %v", err)
	}

	report, err := a.Close(run.ID)
	if err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if !report.Closed || report.RunID != run.ID || report.Notes != 2 {
		t.Fatalf("report = %+v, want closed run with 2 notes", report)
	}
	if _, err := a.Observe(run.ID, "home", impl.Request{URL: "/home"}, impl.Response{Status: 200}); !errors.Is(err, impl.ErrRunClosed) {
		t.Fatalf("Observe after Close error = %v, want ErrRunClosed", err)
	}
}

func TestCompareRotationBetweenRuns(t *testing.T) {
	a := impl.NewSessionFixationAuditor()

	build := func(loginValue string) impl.Run {
		run := flowFixture(t, a)
		observeVisit(t, a, run.ID, "sid=aaa; Path=/")
		if err := a.Mark(run.ID, impl.LabelLoginOK); err != nil {
			t.Fatalf("Mark(login_ok) failed: %v", err)
		}
		if _, err := a.Observe(run.ID, "login", impl.Request{URL: "/login"}, impl.Response{Status: 200, SetCookies: []string{"sid=" + loginValue + "; Path=/"}}); err != nil {
			t.Fatalf("Observe login failed: %v", err)
		}
		return run
	}

	runA := build("aaa")
	runB := build("ccc")

	d, err := a.Compare(runA.ID, runB.ID)
	if err != nil {
		t.Fatalf("Compare failed: %v", err)
	}
	if !d.SameChannel {
		t.Fatalf("SameChannel = false, want true for two default channel runs")
	}
	if d.RotatedA || !d.RotatedB {
		t.Fatalf("rotation flags = %+v, want A not rotated and B rotated", d)
	}
}

func TestSnapshotRestoreKeepsRuns(t *testing.T) {
	a := impl.NewSessionFixationAuditor()
	run := flowFixture(t, a)
	observeVisit(t, a, run.ID, "sid=aaa; Path=/")
	if _, err := a.Observe(run.ID, "login", impl.Request{URL: "/login"}, impl.Response{Status: 200, SetCookies: []string{"sid=bbb; Path=/"}}); err != nil {
		t.Fatalf("Observe login failed: %v", err)
	}
	findingsBefore, err := a.Verdict(run.ID)
	if err != nil {
		t.Fatalf("Verdict failed: %v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	b := impl.NewSessionFixationAuditor()
	if err := b.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	states, err := b.Cookies(run.ID)
	if err != nil {
		t.Fatalf("Cookies after Restore failed: %v", err)
	}
	if len(states) != 1 || states[0].Last != "bbb" {
		t.Fatalf("restored cookies = %+v, want sid with last bbb", states)
	}
	findingsAfter, err := b.Verdict(run.ID)
	if err != nil {
		t.Fatalf("Verdict after Restore failed: %v", err)
	}
	if len(findingsAfter) != len(findingsBefore) {
		t.Fatalf("restored findings = %d, want %d", len(findingsAfter), len(findingsBefore))
	}
	if err := b.Restore([]byte("nope")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed snapshot error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentObserveKeepsSingleCookieRecord(t *testing.T) {
	a := impl.NewSessionFixationAuditor()
	run := flowFixture(t, a)

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			note, err := a.Observe(run.ID, "visit", impl.Request{URL: "/visit"}, impl.Response{Status: 200, SetCookies: []string{"sid=ccc; Path=/"}})
			if err != nil {
				errs <- err
				return
			}
			if !note.Accepted {
				errs <- errors.New("observation was not accepted")
			}
		}()
	}
	wg.Wait()
	close(errs)
	if n := len(errs); n != 0 {
		t.Fatalf("concurrent Observe returned %d problems", n)
	}

	states, err := a.Cookies(run.ID)
	if err != nil {
		t.Fatalf("Cookies failed: %v", err)
	}
	if len(states) != 1 {
		t.Fatalf("cookie records = %d, want 1", len(states))
	}
	if states[0].Last != "ccc" || states[0].Seen != 8 {
		t.Fatalf("cookie state = %+v, want last ccc seen 8 times", states[0])
	}
}
