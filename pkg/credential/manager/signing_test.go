package manager

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	signingTestTenant = "signing-acme"
	signingTestKind   = "signing-test"
	// signingTestSecret marks the private field of every seeded signing
	// credential, so a case can tell that it leaked.
	signingTestSecret = "SIGNING-PRIVATE-KEY-MARKER-5d1c9e"
)

var signingTestHolder = credential.Holder{Kind: "sandbox", ID: "sbx-1"}

// signingLogBuffer is a buffer the manager's logger may write to from several
// goroutines.
type signingLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *signingLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *signingLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// signingFixture is a test manager with a scripted signing kind, a value kind
// and a directory kind declared, entered into signingTestTenant.
type signingFixture struct {
	tm     *testManager
	signer *testSigner
	ctx    context.Context
	logs   *signingLogBuffer
}

func newSigningFixture(t *testing.T, e engine, extra ...core.Resource[credential.Kind]) *signingFixture {
	t.Helper()
	signer := newTestSigner()
	tm := newTestManager(t, e, withKinds(
		signerResource(signingTestKind, signer),
		renewerResource("signing-value", newSharedRenewer()),
		dirResource("signing-dir", newTestDirKind()),
	), withKinds(extra...))
	logs := &signingLogBuffer{}
	tm.m.logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return &signingFixture{tm: tm, signer: signer, ctx: tm.enter(t, signingTestTenant), logs: logs}
}

// signingFields is the fields of a seeded signing credential: a private part
// carrying signingTestSecret and a public part the test signer hands back.
func signingFields(public string) map[string][]byte {
	return map[string][]byte{"private_key": []byte(signingTestSecret), "public": []byte(public)}
}

// seedCredential writes a valid credential of kind and form in tenantID, with
// the fields signingFields gives, then applies edit.
func (f *signingFixture) seedCredential(t *testing.T, tenantID, id, kind string, form credential.Form, edit func(*credentialRow)) {
	t.Helper()
	fields, err := encodeObject("fields", signingFields("pub-"+id))
	if err != nil {
		t.Fatalf("encoding fields: %v", err)
	}
	row := credentialRow{
		TenantID: tenant.ID(tenantID), ID: id, Name: id, Kind: kind, Form: string(form),
		Version: 1, State: string(credential.StateValid), CreatedAt: tablesNow, UpdatedAt: tablesNow,
		Fields: fields,
	}
	if edit != nil {
		edit(&row)
	}
	if err := f.tm.database.session(t).Create(&row).Error; err != nil {
		t.Fatalf("seeding credential %s: %v", id, err)
	}
}

// seedUse writes the use of alias by signingTestHolder in tenantID, naming the
// credential id, then applies edit.
func (f *signingFixture) seedUse(t *testing.T, tenantID, alias, id string, edit func(*useRow)) {
	t.Helper()
	use := useRow{
		TenantID: tenant.ID(tenantID), HolderKind: signingTestHolder.Kind, HolderID: signingTestHolder.ID,
		Alias: alias, CredentialID: id, Version: 1,
	}
	if edit != nil {
		edit(&use)
	}
	if err := f.tm.database.session(t).Create(&use).Error; err != nil {
		t.Fatalf("seeding the use of alias %s: %v", alias, err)
	}
}

// seedSigning writes a signing credential of the test kind and a use of it
// under alias, both in signingTestTenant.
func (f *signingFixture) seedSigning(t *testing.T, alias, id string) {
	t.Helper()
	f.seedCredential(t, signingTestTenant, id, signingTestKind, credential.FormSigning, nil)
	f.seedUse(t, signingTestTenant, alias, id, nil)
}

// setFlag writes a boolean column of the credential id.
func (f *signingFixture) setFlag(t *testing.T, id, column string, value bool) {
	t.Helper()
	if err := f.tm.database.session(t).Model(&credentialRow{}).Where("id = ?", id).Update(column, value).Error; err != nil {
		t.Fatalf("setting %s of credential %s: %v", column, id, err)
	}
}

// checkNoSecret fails the case when err or the manager's log carries
// signingTestSecret.
func (f *signingFixture) checkNoSecret(t *testing.T, err error) {
	t.Helper()
	if err != nil && strings.Contains(err.Error(), signingTestSecret) {
		t.Errorf("the error %q carries the private field", err)
	}
	if strings.Contains(f.logs.String(), signingTestSecret) {
		t.Errorf("the manager's log carries the private field:\n%s", f.logs.String())
	}
}

// signingKeysFromState is a test signer's Keys that hands back the public
// field of the state as the one key.
func signingKeysFromState(_ context.Context, _ credential.Support, state map[string][]byte) ([]credential.PublicKey, error) {
	return []credential.PublicKey{{Blob: state["public"], Comment: "from-state"}}, nil
}

// signingWrapsSentinel reports whether err wraps a sentinel of package
// credential.
func signingWrapsSentinel(err error) bool {
	return slices.ContainsFunc(signingSentinels, func(s error) bool { return errors.Is(err, s) })
}

// TestKeysListsSignerKeys checks that Keys hands back what the kind's Signer
// lists for the decoded fields of the credential.
func TestKeysListsSignerKeys(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningFixture(t, e)
		f.seedSigning(t, "git", "c1")
		f.signer.keysFn = signingKeysFromState

		keys, err := f.tm.m.Keys(f.ctx, signingTestHolder, "git")
		if err != nil {
			t.Fatalf("Keys: %v", err)
		}
		want := []credential.PublicKey{{Blob: []byte("pub-c1"), Comment: "from-state"}}
		if len(keys) != 1 || !bytes.Equal(keys[0].Blob, want[0].Blob) || keys[0].Comment != want[0].Comment {
			t.Errorf("Keys = %+v, want %+v", keys, want)
		}
		calls := f.signer.keysCalls.all()
		if len(calls) != 1 {
			t.Fatalf("Signer.Keys was called %d times, want once", len(calls))
		}
		if got := string(calls[0].State["private_key"]); got != signingTestSecret {
			t.Errorf("Signer.Keys got private_key %q, want the decoded field", got)
		}
		if calls[0].Support.Tenant != signingTestTenant {
			t.Errorf("Signer.Keys got Support.Tenant %q, want %q", calls[0].Support.Tenant, signingTestTenant)
		}
		f.checkNoSecret(t, nil)
	})
}

// TestKeysReadsCurrentFields checks that every Keys call reads the row again,
// so new fields yield the new key on the next call.
func TestKeysReadsCurrentFields(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningFixture(t, e)
		f.seedSigning(t, "git", "c1")
		f.signer.keysFn = signingKeysFromState

		first, err := f.tm.m.Keys(f.ctx, signingTestHolder, "git")
		if err != nil || len(first) != 1 || string(first[0].Blob) != "pub-c1" {
			t.Fatalf("first Keys = %+v, %v; want the key pub-c1", first, err)
		}
		fields, err := encodeObject("fields", signingFields("pub-replaced"))
		if err != nil {
			t.Fatalf("encoding fields: %v", err)
		}
		if err = f.tm.database.session(t).Model(&credentialRow{}).Where("id = ?", "c1").
			Select("fields").Updates(&credentialRow{Fields: fields}).Error; err != nil {
			t.Fatalf("replacing the fields: %v", err)
		}
		second, err := f.tm.m.Keys(f.ctx, signingTestHolder, "git")
		if err != nil || len(second) != 1 || string(second[0].Blob) != "pub-replaced" {
			t.Errorf("Keys after the fields changed = %+v, %v; want the key pub-replaced", second, err)
		}
	})
}

// TestSignChecksEveryTime checks that Sign judges availability on every call:
// a credential disabled, or a Signer that stops being available, between two
// calls fails the second one.
func TestSignChecksEveryTime(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("disabled between calls", func(t *testing.T) {
			f := newSigningFixture(t, e)
			f.seedSigning(t, "git", "c1")
			f.signer.signFn = func(context.Context, credential.Support, map[string][]byte, credential.SignRequest) ([]byte, error) {
				return []byte("signature"), nil
			}
			req := credential.SignRequest{Key: []byte("pub-c1"), Data: []byte("data")}
			if _, err := f.tm.m.Sign(f.ctx, signingTestHolder, "git", req); err != nil {
				t.Fatalf("first Sign: %v", err)
			}
			f.setFlag(t, "c1", "disabled", true)
			_, err := f.tm.m.Sign(f.ctx, signingTestHolder, "git", req)
			if !errors.Is(err, credential.ErrUnavailable) || !strings.HasSuffix(err.Error(), ": "+string(credential.ReasonDisabled)) {
				t.Errorf("Sign after Disable = %v, want ErrUnavailable with the reason disabled", err)
			}
			if n := f.signer.signCalls.count(); n != 1 {
				t.Errorf("Signer.Sign was called %d times, want once", n)
			}
			f.checkNoSecret(t, err)
		})
		t.Run("signer unavailable between calls", func(t *testing.T) {
			f := newSigningFixture(t, e)
			f.seedSigning(t, "git", "c1")
			var mu sync.Mutex
			usable := true
			f.signer.availableFn = func(context.Context, credential.Support, map[string][]byte) (credential.Reason, bool) {
				mu.Lock()
				defer mu.Unlock()
				return "", usable
			}
			req := credential.SignRequest{Key: []byte("pub-c1"), Data: []byte("data")}
			if _, err := f.tm.m.Sign(f.ctx, signingTestHolder, "git", req); err != nil {
				t.Fatalf("first Sign: %v", err)
			}
			mu.Lock()
			usable = false
			mu.Unlock()
			_, err := f.tm.m.Sign(f.ctx, signingTestHolder, "git", req)
			if !errors.Is(err, credential.ErrUnavailable) || !strings.HasSuffix(err.Error(), ": "+string(credential.ReasonProviderMissing)) {
				t.Errorf("Sign once the signer is unavailable = %v, want ErrUnavailable with the reason provider-missing", err)
			}
			if n := f.signer.signCalls.count(); n != 1 {
				t.Errorf("Signer.Sign was called %d times, want once", n)
			}
			if n := f.signer.availableCalls.count(); n != 2 {
				t.Errorf("Signer.Available was called %d times, want once per Sign", n)
			}
		})
	})
}

// TestSignUnavailableReasons checks every reason a signing credential cannot
// sign: Keys and Sign answer ErrUnavailable naming it and never reach the
// Signer.
func TestSignUnavailableReasons(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		unusable := newTestSigner()
		unusable.availableFn = func(context.Context, credential.Support, map[string][]byte) (credential.Reason, bool) {
			return credential.ReasonProviderMissing, false
		}
		f := newSigningFixture(t, e, signerResource("signing-unusable", unusable))

		disabledTenant := "signing-paused"
		disabledCtx := f.tm.enter(t, disabledTenant)
		deletedTenant := "signing-gone"
		deletedCtx := f.tm.enter(t, deletedTenant)

		type reasonCase struct {
			name   string
			ctx    context.Context
			alias  string
			reason credential.Reason
		}
		var cases []reasonCase
		flagged := func(name, alias string, reason credential.Reason, edit func(*credentialRow)) {
			f.seedCredential(t, signingTestTenant, alias, signingTestKind, credential.FormSigning, edit)
			f.seedUse(t, signingTestTenant, alias, alias, nil)
			cases = append(cases, reasonCase{name, f.ctx, alias, reason})
		}
		flagged("disabled", "disabled", credential.ReasonDisabled, func(r *credentialRow) { r.Disabled = true })
		flagged("being deleted", "deleting", credential.ReasonDeleted, func(r *credentialRow) { r.Deleting = true })
		flagged("account disabled", "account", credential.ReasonAccountDisabled, func(r *credentialRow) { r.AccountDisabled = true })
		flagged("membership suspended", "suspended", credential.ReasonMembershipSuspended,
			func(r *credentialRow) { r.MembershipSuspended = true })
		flagged("kind missing", "kindless", credential.ReasonKindMissing, func(r *credentialRow) { r.Kind = "signing-gone-kind" })
		flagged("signer unavailable", "unusable", credential.ReasonProviderMissing, func(r *credentialRow) { r.Kind = "signing-unusable" })

		f.seedCredential(t, signingTestTenant, "marked", signingTestKind, credential.FormSigning, nil)
		f.seedUse(t, signingTestTenant, "marked", "marked", func(u *useRow) { u.CredentialDeleted = true })
		cases = append(cases, reasonCase{"use marked deleted", f.ctx, "marked", credential.ReasonDeleted})
		f.seedUse(t, signingTestTenant, "dangling", "no-such-credential", nil)
		cases = append(cases, reasonCase{"credential row gone", f.ctx, "dangling", credential.ReasonDeleted})

		f.seedCredential(t, disabledTenant, "paused", signingTestKind, credential.FormSigning, nil)
		f.seedUse(t, disabledTenant, "paused", "paused", nil)
		if err := f.tm.database.roster.SetStatus(t.Context(), tenant.ID(disabledTenant), tenant.StatusDisabled); err != nil {
			t.Fatalf("disabling tenant %s: %v", disabledTenant, err)
		}
		cases = append(cases, reasonCase{"tenant disabled", disabledCtx, "paused", credential.ReasonTenantDisabled})

		f.seedCredential(t, deletedTenant, "gone", signingTestKind, credential.FormSigning, nil)
		f.seedUse(t, deletedTenant, "gone", "gone", nil)
		if err := f.tm.database.roster.Delete(t.Context(), tenant.ID(deletedTenant)); err != nil {
			t.Fatalf("deleting tenant %s: %v", deletedTenant, err)
		}
		cases = append(cases, reasonCase{"tenant deleted", deletedCtx, "gone", credential.ReasonDeleted})

		for _, c := range cases {
			req := credential.SignRequest{Key: []byte("pub-" + c.alias), Data: []byte("data")}
			_, signErr := f.tm.m.Sign(c.ctx, signingTestHolder, c.alias, req)
			_, keysErr := f.tm.m.Keys(c.ctx, signingTestHolder, c.alias)
			for method, err := range map[string]error{"Sign": signErr, "Keys": keysErr} {
				if !errors.Is(err, credential.ErrUnavailable) || !strings.HasSuffix(err.Error(), ": "+string(c.reason)) {
					t.Errorf("%s: %s = %v, want ErrUnavailable with the reason %s", c.name, method, err, c.reason)
				}
				f.checkNoSecret(t, err)
			}
		}
		for name, s := range map[string]*testSigner{"test": f.signer, "unusable": unusable} {
			if n := s.signCalls.count() + s.keysCalls.count(); n != 0 {
				t.Errorf("the %s signer's Sign or Keys was called %d times, want never", name, n)
			}
		}
	})
}

// TestSignUnknownKey checks that the ErrUnknownKey a Signer answers for a key
// it does not hold reaches the caller.
func TestSignUnknownKey(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningFixture(t, e)
		f.seedSigning(t, "git", "c1")
		f.signer.signFn = func(context.Context, credential.Support, map[string][]byte, credential.SignRequest) ([]byte, error) {
			return nil, fmt.Errorf("test signer: %w", credential.ErrUnknownKey)
		}
		_, err := f.tm.m.Sign(f.ctx, signingTestHolder, "git", credential.SignRequest{Key: []byte("other"), Data: []byte("d")})
		if !errors.Is(err, credential.ErrUnknownKey) {
			t.Errorf("Sign with a key the credential lacks = %v, want ErrUnknownKey", err)
		}
	})
}

// TestKeysSignUnregisteredAlias checks that Keys and Sign answer ErrNotFound
// for an alias the holder did not register, for an alias of another tenant and
// without a tenant.
func TestKeysSignUnregisteredAlias(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningFixture(t, e)
		f.seedSigning(t, "git", "c1")
		otherCtx := f.tm.enter(t, "signing-other")
		cases := []struct {
			name   string
			ctx    context.Context
			holder credential.Holder
			alias  string
		}{
			{"unregistered alias", f.ctx, signingTestHolder, "nope"},
			{"another holder", f.ctx, credential.Holder{Kind: "sandbox", ID: "sbx-2"}, "git"},
			{"another tenant", otherCtx, signingTestHolder, "git"},
			{"no tenant", t.Context(), signingTestHolder, "git"},
		}
		for _, c := range cases {
			if _, err := f.tm.m.Keys(c.ctx, c.holder, c.alias); !errors.Is(err, credential.ErrNotFound) {
				t.Errorf("%s: Keys = %v, want ErrNotFound", c.name, err)
			}
			_, err := f.tm.m.Sign(c.ctx, c.holder, c.alias, credential.SignRequest{Key: []byte("pub-c1")})
			if !errors.Is(err, credential.ErrNotFound) {
				t.Errorf("%s: Sign = %v, want ErrNotFound", c.name, err)
			}
		}
		if n := f.signer.availableCalls.count() + f.signer.keysCalls.count() + f.signer.signCalls.count(); n != 0 {
			t.Errorf("the signer was called %d times, want never", n)
		}
	})
}

// TestSignOnValueAliasRefused checks that Keys and Sign answer ErrInvalidUse
// for an alias of a value or directory credential and never reach a Signer.
func TestSignOnValueAliasRefused(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningFixture(t, e)
		f.seedCredential(t, signingTestTenant, "v1", "signing-value", credential.FormValue, nil)
		f.seedUse(t, signingTestTenant, "token", "v1", nil)
		f.seedCredential(t, signingTestTenant, "d1", "signing-dir", credential.FormDirectory, nil)
		f.seedUse(t, signingTestTenant, "home", "d1", nil)
		for _, alias := range []string{"token", "home"} {
			if _, err := f.tm.m.Keys(f.ctx, signingTestHolder, alias); !errors.Is(err, credential.ErrInvalidUse) {
				t.Errorf("Keys(%s) = %v, want ErrInvalidUse", alias, err)
			}
			_, err := f.tm.m.Sign(f.ctx, signingTestHolder, alias, credential.SignRequest{Data: []byte("d")})
			if !errors.Is(err, credential.ErrInvalidUse) {
				t.Errorf("Sign(%s) = %v, want ErrInvalidUse", alias, err)
			}
			f.checkNoSecret(t, err)
		}
		if n := f.signer.availableCalls.count() + f.signer.keysCalls.count() + f.signer.signCalls.count(); n != 0 {
			t.Errorf("the signer was called %d times, want never", n)
		}
	})
}

// TestSignPassesRequestThrough checks that Sign hands the request to the
// Signer as given and its signature back as given, passes a sentinel through
// and turns any other failure into an error that wraps no sentinel.
func TestSignPassesRequestThrough(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningFixture(t, e)
		f.seedSigning(t, "git", "c1")
		var mu sync.Mutex
		var answer error
		f.signer.signFn = func(context.Context, credential.Support, map[string][]byte, credential.SignRequest) ([]byte, error) {
			mu.Lock()
			defer mu.Unlock()
			if answer != nil {
				return nil, answer
			}
			return []byte("\x00signature-bytes\xff"), nil
		}
		req := credential.SignRequest{
			Key: []byte("pub-c1"), Data: []byte("payload"), Flags: 4, HostKey: []byte("host-key"),
		}
		signature, err := f.tm.m.Sign(f.ctx, signingTestHolder, "git", req)
		if err != nil {
			t.Fatalf("Sign: %v", err)
		}
		if !bytes.Equal(signature, []byte("\x00signature-bytes\xff")) {
			t.Errorf("Sign = %q, want the signer's bytes", signature)
		}
		calls := f.signer.signCalls.all()
		if len(calls) != 1 {
			t.Fatalf("Signer.Sign was called %d times, want once", len(calls))
		}
		got := calls[0].Request
		if !bytes.Equal(got.Key, req.Key) || !bytes.Equal(got.Data, req.Data) || got.Flags != req.Flags ||
			!bytes.Equal(got.HostKey, req.HostKey) {
			t.Errorf("Signer.Sign got %+v, want %+v", got, req)
		}
		if string(calls[0].State["public"]) != "pub-c1" || calls[0].Support.Tenant != signingTestTenant {
			t.Errorf("Signer.Sign got state %v and tenant %q, want the decoded fields in %s",
				calls[0].State, calls[0].Support.Tenant, signingTestTenant)
		}

		mu.Lock()
		answer = fmt.Errorf("agent: %w", credential.ErrUpstream)
		mu.Unlock()
		if _, err = f.tm.m.Sign(f.ctx, signingTestHolder, "git", req); !errors.Is(err, credential.ErrUpstream) {
			t.Errorf("Sign when the signer answers ErrUpstream = %v, want ErrUpstream", err)
		}

		mu.Lock()
		answer = errors.New("the signer broke")
		mu.Unlock()
		_, err = f.tm.m.Sign(f.ctx, signingTestHolder, "git", req)
		if err == nil || signingWrapsSentinel(err) {
			t.Errorf("Sign when the signer fails = %v, want an error that wraps no sentinel", err)
		}
		f.checkNoSecret(t, err)
	})
}

// TestSignAfterDisableUnavailable checks that once a credential is disabled
// neither Keys nor Sign reaches the Signer, and that both work again once it is
// enabled.
func TestSignAfterDisableUnavailable(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningFixture(t, e)
		f.seedSigning(t, "git", "c1")
		req := credential.SignRequest{Key: []byte("pub-c1"), Data: []byte("data")}

		f.setFlag(t, "c1", "disabled", true)
		if _, err := f.tm.m.Keys(f.ctx, signingTestHolder, "git"); !errors.Is(err, credential.ErrUnavailable) {
			t.Errorf("Keys of a disabled credential = %v, want ErrUnavailable", err)
		}
		if _, err := f.tm.m.Sign(f.ctx, signingTestHolder, "git", req); !errors.Is(err, credential.ErrUnavailable) {
			t.Errorf("Sign of a disabled credential = %v, want ErrUnavailable", err)
		}
		if n := f.signer.keysCalls.count() + f.signer.signCalls.count(); n != 0 {
			t.Errorf("the signer was called %d times while disabled, want never", n)
		}

		f.setFlag(t, "c1", "disabled", false)
		if _, err := f.tm.m.Keys(f.ctx, signingTestHolder, "git"); err != nil {
			t.Errorf("Keys once enabled: %v", err)
		}
		if _, err := f.tm.m.Sign(f.ctx, signingTestHolder, "git", req); err != nil {
			t.Errorf("Sign once enabled: %v", err)
		}
	})
}

// TestSigningFlagCheck checks that only no flags, SSH_AGENT_RSA_SHA2_256 and
// SSH_AGENT_RSA_SHA2_512 pass, and that the refusal wraps no sentinel.
func TestSigningFlagCheck(t *testing.T) {
	for _, flags := range []uint32{0, 2, 4} {
		if err := signingCheckFlags(flags); err != nil {
			t.Errorf("signingCheckFlags(%d) = %v, want nil", flags, err)
		}
	}
	for _, flags := range []uint32{1, 3, 5, 6, 8, 16, 1 << 31, ^uint32(0)} {
		err := signingCheckFlags(flags)
		if err == nil {
			t.Errorf("signingCheckFlags(%d) = nil, want an error", flags)
			continue
		}
		if signingWrapsSentinel(err) {
			t.Errorf("signingCheckFlags(%d) = %v, which wraps a sentinel", flags, err)
		}
	}
}

// TestKeyFingerprint checks that the fingerprint equals ssh.FingerprintSHA256
// for keys and that any bytes have one.
func TestKeyFingerprint(t *testing.T) {
	edPublic, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generating an ed25519 key: %v", err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generating an RSA key: %v", err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generating an ECDSA key: %v", err)
	}
	for name, raw := range map[string]any{"ed25519": edPublic, "rsa": &rsaKey.PublicKey, "ecdsa": &ecKey.PublicKey} {
		pub, err := ssh.NewPublicKey(raw)
		if err != nil {
			t.Fatalf("converting the %s key: %v", name, err)
		}
		if got, want := signingFingerprint(pub.Marshal()), ssh.FingerprintSHA256(pub); got != want {
			t.Errorf("%s: signingFingerprint = %q, want %q", name, got, want)
		}
	}
	for _, blob := range [][]byte{nil, {}, []byte("not a key"), bytes.Repeat([]byte{0xff}, 4096)} {
		got := signingFingerprint(blob)
		if !strings.HasPrefix(got, "SHA256:") || len(got) != len("SHA256:")+43 {
			t.Errorf("signingFingerprint(%d bytes) = %q, want SHA256: and 43 base64 characters", len(blob), got)
		}
	}
}
