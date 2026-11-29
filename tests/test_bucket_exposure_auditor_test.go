package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-safety-vuln2-01"
)

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func TestLoadBucketRejectsEmptyName(t *testing.T) {
	a := impl.NewBucketExposureAuditor()

	if err := a.LoadBucket(impl.BucketConfig{}); !errors.Is(err, impl.ErrInvalidBucket) {
		t.Fatalf("empty bucket name error = %v, want ErrInvalidBucket", err)
	}
	if err := a.LoadBucket(impl.BucketConfig{Name: "logs"}); err != nil {
		t.Fatalf("LoadBucket(logs) failed: %v", err)
	}
	names := a.Buckets()
	if len(names) != 1 || names[0] != "logs" {
		t.Fatalf("Buckets() = %v, want one entry [logs]", names)
	}
}

func TestLoadBucketRejectsUnknownEffect(t *testing.T) {
	a := impl.NewBucketExposureAuditor()
	cfg := impl.BucketConfig{
		Name: "logs",
		Policy: impl.PolicyDocument{Statements: []impl.Statement{{
			SID:       "half-open",
			Effect:    "Maybe",
			Principal: "*",
			Actions:   []string{impl.ActionGetObject},
		}}},
	}
	if err := a.LoadBucket(cfg); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("unknown effect error = %v, want ErrInvalidPolicy", err)
	}
	if names := a.Buckets(); len(names) != 0 {
		t.Fatalf("Buckets() = %v, want no bucket after rejected load", names)
	}
}

func TestEvaluateUnknownBucketFails(t *testing.T) {
	a := impl.NewBucketExposureAuditor()
	if _, err := a.Evaluate("missing", impl.Principal{Kind: impl.PrincipalAnonymous}, 1000); !errors.Is(err, impl.ErrUnknownBucket) {
		t.Fatalf("Evaluate(missing) error = %v, want ErrUnknownBucket", err)
	}
}

func TestAnonymousACLReadIsPublic(t *testing.T) {
	a := impl.NewBucketExposureAuditor()
	cfg := impl.BucketConfig{Name: "cdn", ACL: impl.ACL{Public: impl.Grant{Read: true}}}
	if err := a.LoadBucket(cfg); err != nil {
		t.Fatalf("LoadBucket(cdn) failed: %v", err)
	}
	acc, err := a.Evaluate("cdn", impl.Principal{Kind: impl.PrincipalAnonymous}, 1000)
	if err != nil {
		t.Fatalf("Evaluate anonymous failed: %v", err)
	}
	if !acc.Read || acc.Write {
		t.Fatalf("anonymous access read=%v write=%v, want read only", acc.Read, acc.Write)
	}
	if !acc.Public {
		t.Fatal("anonymous ACL read must be reported as public")
	}
}

func TestAuthenticatedAccountIsNotPublic(t *testing.T) {
	a := impl.NewBucketExposureAuditor()
	cfg := impl.BucketConfig{Name: "shared", ACL: impl.ACL{AnyAuthenticated: impl.Grant{Read: true, Write: true}}}
	if err := a.LoadBucket(cfg); err != nil {
		t.Fatalf("LoadBucket(shared) failed: %v", err)
	}
	acc, err := a.Evaluate("shared", impl.Principal{Kind: impl.PrincipalAccount, AccountID: "111122223333"}, 1000)
	if err != nil {
		t.Fatalf("Evaluate account failed: %v", err)
	}
	if !acc.Read || !acc.Write {
		t.Fatalf("account access read=%v write=%v, want both", acc.Read, acc.Write)
	}
	if acc.Public {
		t.Fatal("authenticated account access must not be reported as public")
	}
}

func TestPublicAccessBlockSuppressesACL(t *testing.T) {
	a := impl.NewBucketExposureAuditor()
	cfg := impl.BucketConfig{
		Name:  "cdn",
		ACL:   impl.ACL{Public: impl.Grant{Read: true}},
		Block: impl.PublicAccessBlock{BlockPublicACLs: true},
	}
	if err := a.LoadBucket(cfg); err != nil {
		t.Fatalf("LoadBucket(cdn) failed: %v", err)
	}
	acc, err := a.Evaluate("cdn", impl.Principal{Kind: impl.PrincipalAnonymous}, 1000)
	if err != nil {
		t.Fatalf("Evaluate anonymous failed: %v", err)
	}
	if acc.Read || acc.Public {
		t.Fatalf("blocked ACL still grants read=%v public=%v", acc.Read, acc.Public)
	}
	if !containsString(acc.Suppressed, impl.OriginACL) {
		t.Fatalf("Suppressed = %v, want it to name the acl origin", acc.Suppressed)
	}
}

func TestPolicyWildcardPrincipalGrantsRead(t *testing.T) {
	a := impl.NewBucketExposureAuditor()
	cfg := impl.BucketConfig{
		Name: "assets",
		Policy: impl.PolicyDocument{Statements: []impl.Statement{{
			SID:       "internet-read",
			Effect:    "Allow",
			Principal: "*",
			Actions:   []string{impl.ActionGetObject},
		}}},
	}
	if err := a.LoadBucket(cfg); err != nil {
		t.Fatalf("LoadBucket(assets) failed: %v", err)
	}
	acc, err := a.Evaluate("assets", impl.Principal{Kind: impl.PrincipalAnonymous}, 1000)
	if err != nil {
		t.Fatalf("Evaluate anonymous failed: %v", err)
	}
	if !acc.Read || !acc.Public {
		t.Fatalf("wildcard policy read=%v public=%v, want both true", acc.Read, acc.Public)
	}
	if !containsString(acc.Matched, "internet-read") {
		t.Fatalf("Matched = %v, want internet-read", acc.Matched)
	}
}

func TestPolicySourceIPConditionMismatchDenies(t *testing.T) {
	a := impl.NewBucketExposureAuditor()
	cfg := impl.BucketConfig{
		Name: "assets",
		Policy: impl.PolicyDocument{Statements: []impl.Statement{{
			SID:       "office-only",
			Effect:    "Allow",
			Principal: "*",
			Actions:   []string{impl.ActionGetObject},
			Conditions: []impl.Condition{{
				Key:    "aws:SourceIp",
				Values: []string{"203.0.113.0/24"},
			}},
		}}},
	}
	if err := a.LoadBucket(cfg); err != nil {
		t.Fatalf("LoadBucket(assets) failed: %v", err)
	}
	acc, err := a.Evaluate("assets", impl.Principal{Kind: impl.PrincipalAnonymous, SourceIP: "198.51.100.7"}, 1000)
	if err != nil {
		t.Fatalf("Evaluate anonymous failed: %v", err)
	}
	if acc.Read || acc.Public {
		t.Fatalf("outside the source range read=%v public=%v, want both false", acc.Read, acc.Public)
	}
}

func TestPolicySecureTransportConditionRequiresTLS(t *testing.T) {
	a := impl.NewBucketExposureAuditor()
	cfg := impl.BucketConfig{
		Name: "assets",
		Policy: impl.PolicyDocument{Statements: []impl.Statement{{
			SID:       "tls-only",
			Effect:    "Allow",
			Principal: "*",
			Actions:   []string{impl.ActionGetObject},
			Conditions: []impl.Condition{{
				Key:    "aws:SecureTransport",
				Values: []string{"true"},
			}},
		}}},
	}
	if err := a.LoadBucket(cfg); err != nil {
		t.Fatalf("LoadBucket(assets) failed: %v", err)
	}
	plain, err := a.Evaluate("assets", impl.Principal{Kind: impl.PrincipalAnonymous}, 1000)
	if err != nil {
		t.Fatalf("Evaluate plain request failed: %v", err)
	}
	if plain.Read || plain.Public {
		t.Fatalf("plain request read=%v public=%v, want both false", plain.Read, plain.Public)
	}
	secure, err := a.Evaluate("assets", impl.Principal{Kind: impl.PrincipalAnonymous, SecureTransport: true}, 1000)
	if err != nil {
		t.Fatalf("Evaluate secure request failed: %v", err)
	}
	if !secure.Read || !secure.Public {
		t.Fatalf("secure request read=%v public=%v, want both true", secure.Read, secure.Public)
	}
}

func TestDenyStatementOverridesAllow(t *testing.T) {
	a := impl.NewBucketExposureAuditor()
	cfg := impl.BucketConfig{
		Name: "assets",
		Policy: impl.PolicyDocument{Statements: []impl.Statement{
			{
				SID:       "allow-all",
				Effect:    "Allow",
				Principal: "*",
				Actions:   []string{impl.ActionGetObject},
			},
			{
				SID:       "deny-office",
				Effect:    "Deny",
				Principal: "*",
				Actions:   []string{impl.ActionGetObject},
				Conditions: []impl.Condition{{
					Key:    "aws:SourceIp",
					Values: []string{"203.0.113.0/24"},
				}},
			},
		}},
	}
	if err := a.LoadBucket(cfg); err != nil {
		t.Fatalf("LoadBucket(assets) failed: %v", err)
	}
	acc, err := a.Evaluate("assets", impl.Principal{Kind: impl.PrincipalAnonymous, SourceIP: "203.0.113.9"}, 1000)
	if err != nil {
		t.Fatalf("Evaluate anonymous failed: %v", err)
	}
	if acc.Read || acc.Public {
		t.Fatalf("denied request read=%v public=%v, want both false", acc.Read, acc.Public)
	}
}

func TestObjectACLScopedToPrefix(t *testing.T) {
	a := impl.NewBucketExposureAuditor()
	cfg := impl.BucketConfig{
		Name: "cdn",
		ObjectACL: map[string]impl.ACL{
			"public/": {Public: impl.Grant{Read: true}},
		},
	}
	if err := a.LoadBucket(cfg); err != nil {
		t.Fatalf("LoadBucket(cdn) failed: %v", err)
	}
	inside, err := a.Evaluate("cdn", impl.Principal{Kind: impl.PrincipalAnonymous, Prefix: "public/hero.png"}, 1000)
	if err != nil {
		t.Fatalf("Evaluate inside prefix failed: %v", err)
	}
	if !inside.Read || !inside.Public {
		t.Fatalf("inside prefix read=%v public=%v, want both true", inside.Read, inside.Public)
	}
	outside, err := a.Evaluate("cdn", impl.Principal{Kind: impl.PrincipalAnonymous, Prefix: "private/hero.png"}, 1000)
	if err != nil {
		t.Fatalf("Evaluate outside prefix failed: %v", err)
	}
	if outside.Read || outside.Public {
		t.Fatalf("outside prefix read=%v public=%v, want both false", outside.Read, outside.Public)
	}
}

func TestWaiverExpires(t *testing.T) {
	a := impl.NewBucketExposureAuditor()
	cfg := impl.BucketConfig{Name: "cdn", ACL: impl.ACL{Public: impl.Grant{Read: true}}}
	if err := a.LoadBucket(cfg); err != nil {
		t.Fatalf("LoadBucket(cdn) failed: %v", err)
	}
	w := impl.Waiver{
		Bucket:    "cdn",
		Principal: "*",
		Actions:   []string{impl.ActionGetObject},
		ExpiresAt: 2000,
		Reason:    "launch week",
	}
	if err := a.Waive(w); err != nil {
		t.Fatalf("Waive failed: %v", err)
	}
	during, err := a.Evaluate("cdn", impl.Principal{Kind: impl.PrincipalAnonymous}, 1500)
	if err != nil {
		t.Fatalf("Evaluate during waiver failed: %v", err)
	}
	if !containsString(during.Waived, impl.ActionGetObject) {
		t.Fatalf("Waived = %v, want %s during the waiver window", during.Waived, impl.ActionGetObject)
	}
	after, err := a.Evaluate("cdn", impl.Principal{Kind: impl.PrincipalAnonymous}, 2500)
	if err != nil {
		t.Fatalf("Evaluate after waiver failed: %v", err)
	}
	if len(after.Waived) != 0 {
		t.Fatalf("Waived = %v, want none after expiry", after.Waived)
	}
}

func TestDiffReportsClosedSurface(t *testing.T) {
	open := impl.NewBucketExposureAuditor()
	if err := open.LoadBucket(impl.BucketConfig{Name: "cdn", ACL: impl.ACL{Public: impl.Grant{Read: true}}}); err != nil {
		t.Fatalf("LoadBucket(open) failed: %v", err)
	}
	before, err := open.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot(open) failed: %v", err)
	}
	closed := impl.NewBucketExposureAuditor()
	if err := closed.LoadBucket(impl.BucketConfig{Name: "cdn"}); err != nil {
		t.Fatalf("LoadBucket(closed) failed: %v", err)
	}
	after, err := closed.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot(closed) failed: %v", err)
	}
	changes, err := impl.NewBucketExposureAuditor().Diff(before, after)
	if err != nil {
		t.Fatalf("Diff failed: %v", err)
	}
	if len(changes) != 1 {
		t.Fatalf("Diff returned %d changes, want 1", len(changes))
	}
	if changes[0].Bucket != "cdn" || !changes[0].Closed || changes[0].Opened {
		t.Fatalf("change = %+v, want closed acl surface on cdn", changes[0])
	}
}

func TestSnapshotRestorePreservesEvaluation(t *testing.T) {
	a := impl.NewBucketExposureAuditor()
	cfg := impl.BucketConfig{
		Name: "cdn",
		ACL:  impl.ACL{Public: impl.Grant{Read: true}},
		Policy: impl.PolicyDocument{Statements: []impl.Statement{{
			SID:       "pub-write",
			Effect:    "Allow",
			Principal: "*",
			Actions:   []string{impl.ActionPutObject},
		}}},
	}
	if err := a.LoadBucket(cfg); err != nil {
		t.Fatalf("LoadBucket(cdn) failed: %v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewBucketExposureAuditor()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	acc, err := restored.Evaluate("cdn", impl.Principal{Kind: impl.PrincipalAnonymous}, 1000)
	if err != nil {
		t.Fatalf("Evaluate after restore failed: %v", err)
	}
	if !acc.Read || !acc.Write || !acc.Public {
		t.Fatalf("restored access read=%v write=%v public=%v, want all true", acc.Read, acc.Write, acc.Public)
	}
}

func TestEncryptionGapsListed(t *testing.T) {
	a := impl.NewBucketExposureAuditor()
	for _, cfg := range []impl.BucketConfig{
		{Name: "logs", Encryption: impl.Encryption{Required: true}},
		{Name: "cdn", Encryption: impl.Encryption{Required: true, Algorithm: "AES256"}},
		{Name: "tmp"},
	} {
		if err := a.LoadBucket(cfg); err != nil {
			t.Fatalf("LoadBucket(%s) failed: %v", cfg.Name, err)
		}
	}
	gaps, err := a.EncryptionGaps()
	if err != nil {
		t.Fatalf("EncryptionGaps failed: %v", err)
	}
	if len(gaps) != 1 || gaps[0] != "logs" {
		t.Fatalf("EncryptionGaps() = %v, want [logs]", gaps)
	}
}
