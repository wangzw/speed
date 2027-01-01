package manager

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"golang.org/x/crypto/ssh"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/credential"
)

const (
	// signingAuditDataMarker and signingAuditSignatureMarker stand for the data
	// to sign and for the signature, so a case can tell that either leaked.
	signingAuditDataMarker      = "SIGNING-DATA-TO-SIGN-MARKER-71be40"
	signingAuditSignatureMarker = "SIGNING-SIGNATURE-MARKER-c29d03"
)

// signingAuditFixture is a signingFixture whose manager records its audit rows
// in sink and its signature counts in reader.
type signingAuditFixture struct {
	*signingFixture
	sink   *auditSink
	reader *sdkmetric.ManualReader
}

func newSigningAuditFixture(t *testing.T, e engine) *signingAuditFixture {
	t.Helper()
	f := &signingAuditFixture{signingFixture: newSigningFixture(t, e), sink: &auditSink{}}
	reader, meter := readerFor(t)
	inst, err := newInstruments(meter)
	if err != nil {
		t.Fatalf("building the instruments: %v", err)
	}
	f.tm.m.inst = inst
	f.tm.m.audit = f.sink
	f.reader = reader
	f.seedSigning(t, "git", "c1")
	return f
}

// signingAuditPublicKey generates a key and returns its public half in the SSH
// wire format with the fingerprint ssh.FingerprintSHA256 gives it.
func signingAuditPublicKey(t *testing.T) ([]byte, string) {
	t.Helper()
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generating a key: %v", err)
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatalf("converting the key: %v", err)
	}
	return key.Marshal(), ssh.FingerprintSHA256(key)
}

// signingCounted returns the values of the credential.signatures counter by
// "kind/outcome". A counter nothing has been added to has no entries.
func signingCounted(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("collecting metrics: %v", err)
	}
	counts := map[string]int64{}
	for _, scope := range collected.ScopeMetrics {
		for _, got := range scope.Metrics {
			if got.Name != signaturesInstrument {
				continue
			}
			sum, ok := got.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s is %T, want an int64 sum", signaturesInstrument, got.Data)
			}
			for _, p := range sum.DataPoints {
				if p.Attributes.Len() != 2 {
					t.Errorf("attributes = %v, want kind and outcome only", p.Attributes.ToSlice())
				}
				kind, _ := p.Attributes.Value(kindAttribute)
				outcome, _ := p.Attributes.Value(outcomeAttribute)
				counts[kind.AsString()+"/"+outcome.AsString()] = p.Value
			}
		}
	}
	return counts
}

// signingAuditDetail is the detail of the audit row of a signature on
// credential c1 by signingTestHolder, written out key by key.
func signingAuditDetail(keyFingerprint, result string) map[string]string {
	return map[string]string{
		"holder_kind":     "sandbox",
		"holder_id":       "sbx-1",
		"credential_id":   "c1",
		"key_fingerprint": keyFingerprint,
		"result":          result,
	}
}

// TestSignAuditsEachCall checks that every Sign on a signing credential writes
// one audit row and counts one signature, with the outcome the error gives,
// for a success and for each kind of failure.
func TestSignAuditsEachCall(t *testing.T) {
	if got := signingOutcome(fmt.Errorf("wrapped: %w", credential.ErrInvalidSpec)); got != signingOutcomeFailed {
		t.Errorf("signingOutcome(ErrInvalidSpec) = %q, want %q", got, signingOutcomeFailed)
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningAuditFixture(t, e)
		blob, fingerprint := signingAuditPublicKey(t)
		req := credential.SignRequest{Key: blob, Data: []byte("data")}
		var answer error
		f.signer.signFn = func(context.Context, credential.Support, map[string][]byte, credential.SignRequest) ([]byte, error) {
			if answer != nil {
				return nil, answer
			}
			return []byte("signature"), nil
		}
		steps := []struct {
			name    string
			prepare func()
			result  string
			audited string
			counted string
		}{
			{"ok", func() {}, signingOutcomeOK, audit.OutcomeSuccess, "signing-test/ok"},
			{
				"unknown key", func() { answer = fmt.Errorf("signer: %w", credential.ErrUnknownKey) },
				signingOutcomeUnknownKey, audit.OutcomeFailed, "signing-test/unknown-key",
			},
			{
				"upstream", func() { answer = fmt.Errorf("signer: %w", credential.ErrUpstream) },
				signingOutcomeUpstream, audit.OutcomeFailed, "signing-test/upstream",
			},
			{
				"failed", func() { answer = errors.New("the signer broke") },
				signingOutcomeFailed, audit.OutcomeFailed, "signing-test/failed",
			},
			{
				"unavailable", func() { f.setFlag(t, "c1", "disabled", true) },
				signingOutcomeUnavailable, audit.OutcomeFailed, "signing-test/unavailable",
			},
		}
		for i, step := range steps {
			step.prepare()
			_, _ = f.tm.m.Sign(f.ctx, signingTestHolder, "git", req)

			rows := f.sink.taken()
			if len(rows) != i+1 {
				t.Fatalf("%s: %d audit rows after %d calls, want one per call", step.name, len(rows), i+1)
			}
			row := rows[i]
			if row.Action != "credential.manager.signature.made" {
				t.Errorf("%s: Action = %q, want credential.manager.signature.made", step.name, row.Action)
			}
			if row.Outcome != step.audited {
				t.Errorf("%s: Outcome = %q, want %q", step.name, row.Outcome, step.audited)
			}
			if row.Purpose != "" {
				t.Errorf("%s: Purpose = %q, want none", step.name, row.Purpose)
			}
			if row.Object != "sandbox:sbx-1" {
				t.Errorf("%s: Object = %q, want the holder as kind:id, sandbox:sbx-1", step.name, row.Object)
			}
			if want := signingAuditDetail(fingerprint, step.result); !maps.Equal(row.Detail, want) {
				t.Errorf("%s: Detail = %v, want %v", step.name, row.Detail, want)
			}
		}
		want := map[string]int64{}
		for _, step := range steps {
			want[step.counted] = 1
		}
		if got := signingCounted(t, f.reader); !maps.Equal(got, want) {
			t.Errorf("credential.signatures = %v, want %v", got, want)
		}
	})
}

// TestSignAuditHostKeyFingerprint checks that the detail carries the
// fingerprint of the host key when the request has one, taken over the bytes
// as given, and no such key when it has none.
func TestSignAuditHostKeyFingerprint(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningAuditFixture(t, e)
		blob, keyFingerprint := signingAuditPublicKey(t)
		hostBlob, hostFingerprint := signingAuditPublicKey(t)
		f.signer.signFn = func(context.Context, credential.Support, map[string][]byte, credential.SignRequest) ([]byte, error) {
			return []byte("signature"), nil
		}

		requests := []credential.SignRequest{
			{Key: blob, Data: []byte("d"), HostKey: hostBlob},
			{Key: blob, Data: []byte("d")},
			{Key: blob, Data: []byte("d"), HostKey: []byte{}},
			{Key: blob, Data: []byte("d"), HostKey: []byte("not a key")},
		}
		for i, req := range requests {
			if _, err := f.tm.m.Sign(f.ctx, signingTestHolder, "git", req); err != nil {
				t.Fatalf("Sign %d: %v", i, err)
			}
		}
		rows := f.sink.taken()
		if len(rows) != len(requests) {
			t.Fatalf("%d audit rows, want %d", len(rows), len(requests))
		}
		for i, row := range rows {
			if got := row.Detail["key_fingerprint"]; got != keyFingerprint {
				t.Errorf("row %d: key_fingerprint = %q, want %q", i, got, keyFingerprint)
			}
		}
		if got := rows[0].Detail["host_key_fingerprint"]; got != hostFingerprint {
			t.Errorf("host_key_fingerprint = %q, want %q", got, hostFingerprint)
		}
		for _, i := range []int{1, 2} {
			if _, ok := rows[i].Detail["host_key_fingerprint"]; ok {
				t.Errorf("row %d: Detail = %v, want no host_key_fingerprint", i, rows[i].Detail)
			}
		}
		if got, want := rows[3].Detail["host_key_fingerprint"], signingFingerprint([]byte("not a key")); got != want {
			t.Errorf("host_key_fingerprint of bytes that are no key = %q, want %q", got, want)
		}
	})
}

// TestSignAuditFailureDoesNotBlock checks that a signature is made, counted
// and returned when its audit row cannot be written, and that the failure is
// logged once without the detail; and that a manager without an audit signs and
// counts too.
func TestSignAuditFailureDoesNotBlock(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		blob, fingerprint := signingAuditPublicKey(t)
		req := credential.SignRequest{Key: blob, Data: []byte("data")}
		sign := func(context.Context, credential.Support, map[string][]byte, credential.SignRequest) ([]byte, error) {
			return []byte("signature"), nil
		}

		t.Run("record fails", func(t *testing.T) {
			f := newSigningAuditFixture(t, e)
			f.signer.signFn = sign
			f.sink.err = errors.New("the audit store is down")
			signature, err := f.tm.m.Sign(f.ctx, signingTestHolder, "git", req)
			if err != nil || string(signature) != "signature" {
				t.Fatalf("Sign = %q, %v; want the signature and no error", signature, err)
			}
			if rows := f.sink.taken(); len(rows) != 1 {
				t.Errorf("%d audit rows attempted, want 1", len(rows))
			}
			logs := f.logs.String()
			if n := strings.Count(logs, "level=ERROR"); n != 1 {
				t.Errorf("%d Error lines logged, want 1:\n%s", n, logs)
			}
			if !strings.Contains(logs, "action=credential.manager.signature.made") {
				t.Errorf("the log does not name the action credential.manager.signature.made:\n%s", logs)
			}
			for _, leaked := range []string{fingerprint, "sbx-1", "sandbox", signingTestSecret} {
				if strings.Contains(logs, leaked) {
					t.Errorf("the log carries %q, want no detail:\n%s", leaked, logs)
				}
			}
			if got, want := signingCounted(t, f.reader), map[string]int64{"signing-test/ok": 1}; !maps.Equal(got, want) {
				t.Errorf("credential.signatures = %v, want %v", got, want)
			}
		})

		t.Run("no audit", func(t *testing.T) {
			f := newSigningAuditFixture(t, e)
			f.signer.signFn = sign
			f.tm.m.audit = nil
			signature, err := f.tm.m.Sign(f.ctx, signingTestHolder, "git", req)
			if err != nil || string(signature) != "signature" {
				t.Fatalf("Sign = %q, %v; want the signature and no error", signature, err)
			}
			if rows := f.sink.taken(); len(rows) != 0 {
				t.Errorf("%d audit rows, want none", len(rows))
			}
			if got, want := signingCounted(t, f.reader), map[string]int64{"signing-test/ok": 1}; !maps.Equal(got, want) {
				t.Errorf("credential.signatures = %v, want %v", got, want)
			}
			if strings.Contains(f.logs.String(), "level=ERROR") {
				t.Errorf("an Error line was logged:\n%s", f.logs.String())
			}
		})
	})
}

// TestSignAuditSkippedBeforeCredentialResolved checks that a Sign that fails
// before it has found a signing credential writes no audit row and counts
// nothing.
func TestSignAuditSkippedBeforeCredentialResolved(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningAuditFixture(t, e)
		f.seedCredential(t, signingTestTenant, "v1", "signing-value", credential.FormValue, nil)
		f.seedUse(t, signingTestTenant, "token", "v1", nil)
		f.seedCredential(t, signingTestTenant, "d1", "signing-dir", credential.FormDirectory, nil)
		f.seedUse(t, signingTestTenant, "home", "d1", nil)
		f.seedCredential(t, signingTestTenant, "marked", signingTestKind, credential.FormSigning, nil)
		f.seedUse(t, signingTestTenant, "marked", "marked", func(u *useRow) { u.CredentialDeleted = true })
		f.seedUse(t, signingTestTenant, "dangling", "no-such-credential", nil)

		cases := []struct {
			name  string
			ctx   context.Context
			alias string
			want  error
		}{
			{"no tenant", t.Context(), "git", credential.ErrNotFound},
			{"alias not registered", f.ctx, "nope", credential.ErrNotFound},
			{"value alias", f.ctx, "token", credential.ErrInvalidUse},
			{"directory alias", f.ctx, "home", credential.ErrInvalidUse},
			{"use marked deleted", f.ctx, "marked", credential.ErrUnavailable},
			{"credential row gone", f.ctx, "dangling", credential.ErrUnavailable},
		}
		for _, c := range cases {
			_, err := f.tm.m.Sign(c.ctx, signingTestHolder, c.alias, credential.SignRequest{Key: []byte("k"), Data: []byte("d")})
			if !errors.Is(err, c.want) {
				t.Errorf("%s: Sign = %v, want %v", c.name, err, c.want)
			}
		}
		if rows := f.sink.taken(); len(rows) != 0 {
			t.Errorf("%d audit rows, want none: %+v", len(rows), rows)
		}
		if got := signingCounted(t, f.reader); len(got) != 0 {
			t.Errorf("credential.signatures = %v, want nothing counted", got)
		}
	})
}

// TestSignAuditNeverCarriesData checks that neither the data to sign, the
// signature nor the private field of the credential reaches an audit row or
// the log, on a success and on a failure.
func TestSignAuditNeverCarriesData(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningAuditFixture(t, e)
		blob, _ := signingAuditPublicKey(t)
		var answer error
		f.signer.signFn = func(context.Context, credential.Support, map[string][]byte, credential.SignRequest) ([]byte, error) {
			if answer != nil {
				return nil, answer
			}
			return []byte(signingAuditSignatureMarker), nil
		}
		req := credential.SignRequest{Key: blob, Data: []byte(signingAuditDataMarker), HostKey: []byte("host")}
		if _, err := f.tm.m.Sign(f.ctx, signingTestHolder, "git", req); err != nil {
			t.Fatalf("Sign: %v", err)
		}
		answer = errors.New("the signer broke")
		if _, err := f.tm.m.Sign(f.ctx, signingTestHolder, "git", req); err == nil {
			t.Fatal("Sign succeeded, want the signer's failure")
		}

		rows := f.sink.taken()
		if len(rows) != 2 {
			t.Fatalf("%d audit rows, want 2", len(rows))
		}
		for i, row := range rows {
			text := fmt.Sprintf("%+v", row)
			for _, marker := range []string{signingAuditDataMarker, signingAuditSignatureMarker, signingTestSecret} {
				if strings.Contains(text, marker) {
					t.Errorf("row %d carries %q: %s", i, marker, text)
				}
			}
			want := []string{
				"credential_id", "holder_id", "holder_kind", "host_key_fingerprint", "key_fingerprint", "result",
			}
			if got := slices.Sorted(maps.Keys(row.Detail)); !slices.Equal(got, want) {
				t.Errorf("row %d: detail keys = %v, want %v", i, got, want)
			}
		}
		f.checkNoSecret(t, nil)
		for _, marker := range []string{signingAuditDataMarker, signingAuditSignatureMarker} {
			if strings.Contains(f.logs.String(), marker) {
				t.Errorf("the log carries %q:\n%s", marker, f.logs.String())
			}
		}
	})
}

// TestSignCountsOutcomes checks that the credential.signatures counter takes
// the kind of the credential and the outcome of each call as its labels, and
// adds one per call.
func TestSignCountsOutcomes(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningAuditFixture(t, e)
		var answer error
		f.signer.signFn = func(context.Context, credential.Support, map[string][]byte, credential.SignRequest) ([]byte, error) {
			return []byte("signature"), answer
		}
		req := credential.SignRequest{Key: []byte("pub-c1"), Data: []byte("d")}
		sequence := []error{
			nil, nil, nil,
			fmt.Errorf("signer: %w", credential.ErrUnknownKey),
			fmt.Errorf("signer: %w", credential.ErrUpstream),
			fmt.Errorf("signer: %w", credential.ErrUpstream),
			fmt.Errorf("signer: %w", credential.ErrInvalidSpec),
			errors.New("the signer broke"),
		}
		for _, err := range sequence {
			answer = err
			_, _ = f.tm.m.Sign(f.ctx, signingTestHolder, "git", req)
		}
		want := map[string]int64{
			"signing-test/ok":          3,
			"signing-test/unknown-key": 1,
			"signing-test/upstream":    2,
			"signing-test/failed":      2,
		}
		if got := signingCounted(t, f.reader); !maps.Equal(got, want) {
			t.Errorf("credential.signatures = %v, want %v", got, want)
		}
		if rows := f.sink.taken(); len(rows) != len(sequence) {
			t.Errorf("%d audit rows, want one per call (%d)", len(rows), len(sequence))
		}
	})
}

// TestSignAuditKeyNames checks that no detail key of a signature's audit row is
// one the audit module masks or reserves.
func TestSignAuditKeyNames(t *testing.T) {
	masked := []string{"password", "secret", "token", "credential", "authorization"}
	reserved := []string{"session", "impersonation_scope"}
	keys := []string{
		signingDetailHolderKind, signingDetailHolderID, auditCredentialIDKey, signingDetailKeyFingerprint,
		signingDetailHostKeyFingerprint, signingDetailResult,
	}
	for _, key := range keys {
		if slices.Contains(masked, key) {
			t.Errorf("detail key %q is masked by the audit module", key)
		}
		if slices.Contains(reserved, key) {
			t.Errorf("detail key %q is reserved by the audit module", key)
		}
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningAuditFixture(t, e)
		f.signer.signFn = func(context.Context, credential.Support, map[string][]byte, credential.SignRequest) ([]byte, error) {
			return []byte("signature"), nil
		}
		req := credential.SignRequest{Key: []byte("pub-c1"), Data: []byte("d"), HostKey: []byte("host")}
		if _, err := f.tm.m.Sign(f.ctx, signingTestHolder, "git", req); err != nil {
			t.Fatalf("Sign: %v", err)
		}
		rows := f.sink.taken()
		if len(rows) != 1 {
			t.Fatalf("%d audit rows, want 1", len(rows))
		}
		for key := range rows[0].Detail {
			if !slices.Contains(keys, key) {
				t.Errorf("the row carries the detail key %q, which is not one of the declared ones", key)
			}
		}
	})
}
