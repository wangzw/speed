package delivery

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"maps"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
)

// agentEnv is the environment the ssh-agent cases answer for.
var agentEnv = credential.Holder{Kind: fakeCarrierKind, ID: "env-agent"}

const agentPath = "/usr/local/bin/speed-agent"

// agentTarget returns an ssh-agent helper item with routes.
func agentTarget(routes ...Route) HelperTarget {
	return HelperTarget{Path: agentPath, Protocol: protocolSSHAgent, Socket: "/run/speed/agent.sock", Routes: routes}
}

// agentRoute returns a route of host whose key slot is ${alias.key}.
func agentRoute(host, alias string) Route {
	return Route{Host: host, Slots: map[string]string{"key": "${" + alias + ".key}"}}
}

// agentRig is a delivery that keeps the real ssh-agent answerer, with a
// context inside a tenant and the reader of its meter.
type agentRig struct {
	td     *testDeliveries
	ctx    context.Context
	reader *sdkmetric.ManualReader
}

// agentNewRig builds an agentRig on the SQLite engine; opts change what the
// delivery is built with.
func agentNewRig(t *testing.T, opts ...testOption) agentRig {
	t.Helper()
	i := slices.IndexFunc(engines, func(e engine) bool { return e.name == "sqlite" })
	if i < 0 {
		t.Fatal("the engine list has no sqlite entry")
	}
	reader, meter := readerFor(t)
	td := newTestDeliveries(t, engines[i], append([]testOption{withRealConstructors("newAgentAnswerer"), withMeter(meter)}, opts...)...)
	return agentRig{td: td, ctx: td.enter(t, "tenant-agent"), reader: reader}
}

// ask answers msg for helper and fails the case unless the reply is a
// non-empty agent message with exit code zero and no error.
func (r agentRig) ask(t *testing.T, helper HelperTarget, withdrawn bool, msg, hostKey []byte) []byte {
	t.Helper()
	reply, err := r.td.d.agent.answerAgent(r.ctx, agentEnv, helper, withdrawn,
		HelperRequest{Path: helper.Path, Stdin: msg, HostKey: hostKey})
	if err != nil || reply.ExitCode != 0 || len(reply.Stdout) == 0 {
		t.Fatalf("answerAgent = exit %d, %d bytes, %v; want a reply with exit 0 and no error", reply.ExitCode, len(reply.Stdout), err)
	}
	return reply.Stdout
}

// expectNoAudit fails the case if any audit row was written.
func (r agentRig) expectNoAudit(t *testing.T) {
	t.Helper()
	if entries := r.td.audit.taken(); len(entries) != 0 {
		t.Errorf("%d audit rows were written, want none", len(entries))
	}
}

// expectAudit fails the case unless exactly one answer row was written for
// agentEnv with outcome and, when they are not empty, those aliases and that
// reason.
func (r agentRig) expectAudit(t *testing.T, outcome, aliases, reason string) {
	t.Helper()
	entries := r.td.audit.taken()
	if len(entries) != 1 {
		t.Fatalf("%d audit rows were written, want one", len(entries))
	}
	want := map[string]string{auditPathKey: agentPath, auditProtocolKey: protocolSSHAgent}
	if aliases != "" {
		want[auditAliasesKey] = aliases
	}
	if reason != "" {
		want[auditReasonKey] = reason
	}
	e := entries[0]
	if e.Action != auditHelperAnswered || e.Object != agentEnv.Kind+":"+agentEnv.ID || e.Outcome != outcome ||
		!maps.Equal(e.Detail, want) {
		t.Errorf("audit row = %s %s %s %v, want %s %s:%s %s %v",
			e.Action, e.Object, e.Outcome, e.Detail, auditHelperAnswered, agentEnv.Kind, agentEnv.ID, outcome, want)
	}
}

// agentKey is a test key: its signer and its public key as Keys answers it.
type agentKey struct {
	signer ssh.Signer
	pub    credential.PublicKey
}

// agentNewKey wraps priv, a private key of crypto/ed25519 or crypto/rsa.
func agentNewKey(t *testing.T, priv any, comment string) agentKey {
	t.Helper()
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("building a signer: %v", err)
	}
	return agentKey{signer: signer, pub: credential.PublicKey{Blob: signer.PublicKey().Marshal(), Comment: comment}}
}

// agentEd25519 returns an ed25519 key derived from seed.
func agentEd25519(t *testing.T, seed byte, comment string) agentKey {
	t.Helper()
	return agentNewKey(t, ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize)), comment)
}

// agentSign signs data with signer the way an agent does for flags, and
// returns the signature in its wire encoding.
func agentSign(signer ssh.Signer, data []byte, flags uint32) ([]byte, error) {
	algorithm := ""
	switch {
	case flags&uint32(agent.SignatureFlagRsaSha512) != 0:
		algorithm = ssh.KeyAlgoRSASHA512
	case flags&uint32(agent.SignatureFlagRsaSha256) != 0:
		algorithm = ssh.KeyAlgoRSASHA256
	}
	var sig *ssh.Signature
	var err error
	if as, ok := signer.(ssh.AlgorithmSigner); ok && algorithm != "" {
		sig, err = as.SignWithAlgorithm(rand.Reader, data, algorithm)
	} else {
		sig, err = signer.Sign(rand.Reader, data)
	}
	if err != nil {
		return nil, err
	}
	return ssh.Marshal(sig), nil
}

var agentListMsg = []byte{helperwire.AgentRequestIdentities}

func agentSignMsg(key, data []byte, flags uint32) []byte {
	return ssh.Marshal(struct {
		Key   []byte `sshtype:"13"`
		Data  []byte
		Flags uint32
	}{key, data, flags})
}

func agentSessionBindMsg(hostKey []byte) []byte {
	return ssh.Marshal(struct {
		Name       string `sshtype:"27"`
		HostKey    []byte
		SessionID  []byte
		Signature  []byte
		Forwarding bool
	}{"session-bind@openssh.com", hostKey, []byte("session-id"), []byte("session-signature"), false})
}

func agentExtensionMsg(name string, contents []byte) []byte {
	return ssh.Marshal(struct {
		Name     string `sshtype:"27"`
		Contents []byte `ssh:"rest"`
	}{name, contents})
}

func agentLockMsg(kind byte, passphrase string) []byte {
	return append([]byte{kind}, ssh.Marshal(struct{ P []byte }{[]byte(passphrase)})...)
}

func agentAddMsg(t *testing.T, kind byte) []byte {
	t.Helper()
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x7e}, ed25519.SeedSize))
	body := ssh.Marshal(struct {
		Type    string
		Pub     []byte
		Priv    []byte
		Comment string
	}{ssh.KeyAlgoED25519, priv.Public().(ed25519.PublicKey), priv, "added"})
	if kind == 25 {
		body = append(body, 1, 0, 0, 0, 60) // a lifetime constraint of 60 seconds
	}
	return append([]byte{kind}, body...)
}

// TestAnswerAgentListMergesKeys checks that listing merges the keys of every
// route's alias, each key once with its first comment, asks each alias once
// whatever the route's host, takes no alias from a key slot that is not a lone
// ${alias.key}, answers zero keys when there are none and writes no audit row.
func TestAnswerAgentListMergesKeys(t *testing.T) {
	k1, k2, k3, kf := agentEd25519(t, 1, "a1"), agentEd25519(t, 2, "a2"), agentEd25519(t, 3, "b3"), agentEd25519(t, 4, "f4")
	k2b := k2.pub
	k2b.Comment = "b2"

	r := agentNewRig(t)
	r.td.uses.setAlias("tenant-agent", agentEnv, "a", fakeAlias{Keys: []credential.PublicKey{k1.pub, k2.pub}})
	r.td.uses.setAlias("tenant-agent", agentEnv, "b", fakeAlias{Keys: []credential.PublicKey{k2b, k3.pub}})
	r.td.uses.setAlias("tenant-agent", agentEnv, "f", fakeAlias{Keys: []credential.PublicKey{kf.pub}})
	helper := agentTarget(
		agentRoute("github.com", "a"),
		agentRoute("", "b"),
		agentRoute("gitlab.com", "a"),
		Route{Slots: map[string]string{"key": "x${c.key}"}},
		Route{Slots: map[string]string{"key": "${d.value}"}},
		Route{Slots: map[string]string{"key": "${e.key"}},
		Route{Slots: map[string]string{"key": "${base64(${f.key})}"}},
		Route{Slots: map[string]string{}},
	)

	got := r.ask(t, helper, false, agentListMsg, nil)
	want := helperwire.IdentitiesAnswer([]helperwire.AgentIdentity{
		{Blob: k1.pub.Blob, Comment: "a1"}, {Blob: k2.pub.Blob, Comment: "a2"}, {Blob: k3.pub.Blob, Comment: "b3"},
	})
	if !bytes.Equal(got, want) {
		t.Errorf("the listing is %d bytes, want the three distinct keys in %d bytes", len(got), len(want))
	}
	if bytes.Contains(got, kf.pub.Blob) {
		t.Errorf("the listing holds the key of f, whose key slot is not a lone ${f.key}")
	}
	if calls := r.td.uses.keysCalls.all(); !slices.Equal(calls, []fakeAliasCall{
		{Holder: agentEnv, Alias: "a"}, {Holder: agentEnv, Alias: "b"},
	}) {
		t.Errorf("Keys calls = %+v, want a then b once each", calls)
	}
	r.expectNoAudit(t)

	empty := agentNewRig(t)
	empty.td.uses.setAlias("tenant-agent", agentEnv, "a", fakeAlias{})
	if got := empty.ask(t, agentTarget(agentRoute("", "a")), false, agentListMsg, nil); !bytes.Equal(got, helperwire.IdentitiesAnswer(nil)) {
		t.Errorf("the listing without keys = %x, want zero keys", got)
	}
	if got := empty.ask(t, agentTarget(), false, agentListMsg, nil); !bytes.Equal(got, helperwire.IdentitiesAnswer(nil)) {
		t.Errorf("the listing without routes = %x, want zero keys", got)
	}
	empty.expectNoAudit(t)
}

// TestAnswerAgentListSkipsFailingAlias checks that an alias whose Keys fails
// is left out of the listing and the others are still listed.
func TestAnswerAgentListSkipsFailingAlias(t *testing.T) {
	k := agentEd25519(t, 3, "b")
	r := agentNewRig(t)
	r.td.uses.setAlias("tenant-agent", agentEnv, "a", fakeAlias{KeysErr: fmt.Errorf("disabled: %w", credential.ErrUnavailable)})
	r.td.uses.setAlias("tenant-agent", agentEnv, "b", fakeAlias{Keys: []credential.PublicKey{k.pub}})
	helper := agentTarget(agentRoute("", "a"), agentRoute("", "b"), agentRoute("", "missing"))
	r.td.expectLogs(t, agentFailedLog("missing", "list", "error", "the holder has no alias missing, so its Keys answers ErrNotFound"))

	got := r.ask(t, helper, false, agentListMsg, nil)
	if want := helperwire.IdentitiesAnswer([]helperwire.AgentIdentity{{Blob: k.pub.Blob, Comment: "b"}}); !bytes.Equal(got, want) {
		t.Errorf("the listing is %d bytes, want only the key of b in %d bytes", len(got), len(want))
	}
	if n := r.td.uses.keysCalls.count(); n != 3 {
		t.Errorf("Keys was called %d times, want once per alias", n)
	}
	r.expectNoAudit(t)
}

// TestAnswerAgentSignFirstHolder checks that a signing request goes to the
// first alias in route order that holds the key, and that no later alias is
// asked.
func TestAnswerAgentSignFirstHolder(t *testing.T) {
	k1, k2 := agentEd25519(t, 1, "a"), agentEd25519(t, 2, "b")
	r := agentNewRig(t)
	r.td.uses.setAlias("tenant-agent", agentEnv, "a", fakeAlias{Keys: []credential.PublicKey{k1.pub}, Signature: []byte("sig-a")})
	r.td.uses.setAlias("tenant-agent", agentEnv, "b", fakeAlias{Keys: []credential.PublicKey{k2.pub}, Signature: []byte("sig-b")})
	r.td.uses.setAlias("tenant-agent", agentEnv, "c", fakeAlias{Keys: []credential.PublicKey{k2.pub}, Signature: []byte("sig-c")})
	helper := agentTarget(agentRoute("", "a"), agentRoute("", "b"), agentRoute("", "c"))

	got := r.ask(t, helper, false, agentSignMsg(k2.pub.Blob, []byte("data"), 0), nil)
	if !bytes.Equal(got, helperwire.SignResponse([]byte("sig-b"))) {
		t.Errorf("the reply is not the signature of b (%d bytes)", len(got))
	}
	if calls := r.td.uses.keysCalls.all(); !slices.Equal(calls, []fakeAliasCall{
		{Holder: agentEnv, Alias: "a"}, {Holder: agentEnv, Alias: "b"},
	}) {
		t.Errorf("Keys calls = %+v, want a then b and not c", calls)
	}
	signs := r.td.uses.signCalls.all()
	if len(signs) != 1 || signs[0].Alias != "b" || signs[0].Holder != agentEnv {
		t.Errorf("Sign was called %d times, want once for b", len(signs))
	}
	r.expectNoAudit(t)
}

// TestAnswerAgentSignPassesRequest checks that the key, data, flags and host
// key of a signing request reach Sign unchanged, and that a signature is
// answered without an audit row.
func TestAnswerAgentSignPassesRequest(t *testing.T) {
	k := agentEd25519(t, 1, "a")
	hostKey := agentEd25519(t, 9, "host").pub.Blob
	for _, tc := range []struct {
		name    string
		flags   uint32
		hostKey []byte
	}{
		{"no flags", 0, hostKey},
		{"rsa-sha2-256", uint32(agent.SignatureFlagRsaSha256), hostKey},
		{"rsa-sha2-512", uint32(agent.SignatureFlagRsaSha512), hostKey},
		{"no host key", 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := agentNewRig(t)
			r.td.uses.setAlias("tenant-agent", agentEnv, "a", fakeAlias{Keys: []credential.PublicKey{k.pub}, Signature: []byte("sig")})
			data := []byte("data to sign")
			got := r.ask(t, agentTarget(agentRoute("", "a")), false, agentSignMsg(k.pub.Blob, data, tc.flags), tc.hostKey)
			if !bytes.Equal(got, helperwire.SignResponse([]byte("sig"))) {
				t.Errorf("the reply is not the signature (%d bytes)", len(got))
			}
			signs := r.td.uses.signCalls.all()
			if len(signs) != 1 {
				t.Fatalf("Sign was called %d times, want once", len(signs))
			}
			req := signs[0].Request
			if !bytes.Equal(req.Key, k.pub.Blob) || !bytes.Equal(req.Data, data) || req.Flags != tc.flags ||
				!bytes.Equal(req.HostKey, tc.hostKey) || (tc.hostKey == nil) != (req.HostKey == nil) {
				t.Errorf("Sign got key %d bytes, data %d bytes, flags %d, host key %d bytes (nil %v); want %d, %d, %d, %d (nil %v)",
					len(req.Key), len(req.Data), req.Flags, len(req.HostKey), req.HostKey == nil,
					len(k.pub.Blob), len(data), tc.flags, len(tc.hostKey), tc.hostKey == nil)
			}
			r.expectNoAudit(t)
		})
	}
}

// TestAnswerAgentSignCoreErrorFails checks that a Sign error is answered with
// the agent's failure and no audit row.
func TestAnswerAgentSignCoreErrorFails(t *testing.T) {
	k := agentEd25519(t, 1, "a")
	for _, tc := range []struct {
		cause  error
		warned bool
	}{
		{credential.ErrUnavailable, false},
		{credential.ErrUnknownKey, true},
	} {
		t.Run(tc.cause.Error(), func(t *testing.T) {
			r := agentNewRig(t)
			r.td.uses.setAlias("tenant-agent", agentEnv, "a", fakeAlias{Keys: []credential.PublicKey{k.pub}, SignErr: fmt.Errorf("signing: %w", tc.cause)})
			if tc.warned {
				r.td.expectLogs(t, agentFailedLog("a", "sign", "error", "Sign answers an error that is neither unavailable nor upstream"))
			}
			got := r.ask(t, agentTarget(agentRoute("", "a")), false, agentSignMsg(k.pub.Blob, []byte("data"), 0), nil)
			if !bytes.Equal(got, helperwire.Failure()) {
				t.Errorf("the reply is %x, want the agent's failure", got)
			}
			if n := r.td.uses.signCalls.count(); n != 1 {
				t.Errorf("Sign was called %d times, want once", n)
			}
			r.expectNoAudit(t)
		})
	}
}

// TestAnswerAgentSignNoHolderAudited checks that a signing request no alias
// holds the key of fails and is audited as no credential without aliases.
func TestAnswerAgentSignNoHolderAudited(t *testing.T) {
	k1, k2, other := agentEd25519(t, 1, "a"), agentEd25519(t, 2, "b"), agentEd25519(t, 3, "x")
	r := agentNewRig(t)
	r.td.uses.setAlias("tenant-agent", agentEnv, "a", fakeAlias{Keys: []credential.PublicKey{k1.pub}, Signature: []byte("sig")})
	r.td.uses.setAlias("tenant-agent", agentEnv, "b", fakeAlias{Keys: []credential.PublicKey{k2.pub}, Signature: []byte("sig")})

	got := r.ask(t, agentTarget(agentRoute("", "a"), agentRoute("", "b")), false, agentSignMsg(other.pub.Blob, []byte("data"), 0), nil)
	if !bytes.Equal(got, helperwire.Failure()) {
		t.Errorf("the reply is %x, want the agent's failure", got)
	}
	if n := r.td.uses.signCalls.count(); n != 0 {
		t.Errorf("Sign was called %d times, want never", n)
	}
	r.expectAudit(t, auditNoCredential, "", "")
}

// TestAnswerAgentSignKeysErrorAudited checks that a signing request no alias
// holds the key of, where some alias's Keys failed, is audited as unavailable
// with the failing aliases, and that a failing alias does not stop a later
// holder from signing.
func TestAnswerAgentSignKeysErrorAudited(t *testing.T) {
	k, other := agentEd25519(t, 1, "b"), agentEd25519(t, 2, "x")
	failing := fakeAlias{KeysErr: fmt.Errorf("disabled: %w", credential.ErrUnavailable)}
	helper := agentTarget(agentRoute("", "c"), agentRoute("", "b"), agentRoute("", "a"))

	r := agentNewRig(t)
	r.td.uses.setAlias("tenant-agent", agentEnv, "a", failing)
	r.td.uses.setAlias("tenant-agent", agentEnv, "b", fakeAlias{Keys: []credential.PublicKey{k.pub}, Signature: []byte("sig")})
	r.td.uses.setAlias("tenant-agent", agentEnv, "c", failing)
	if got := r.ask(t, helper, false, agentSignMsg(other.pub.Blob, []byte("data"), 0), nil); !bytes.Equal(got, helperwire.Failure()) {
		t.Errorf("the reply is %x, want the agent's failure", got)
	}
	r.expectAudit(t, audit.OutcomeFailed, "a,c", "unavailable")

	held := agentNewRig(t)
	held.td.uses.setAlias("tenant-agent", agentEnv, "a", failing)
	held.td.uses.setAlias("tenant-agent", agentEnv, "b", fakeAlias{Keys: []credential.PublicKey{k.pub}, Signature: []byte("sig")})
	held.td.uses.setAlias("tenant-agent", agentEnv, "c", failing)
	if got := held.ask(t, helper, false, agentSignMsg(k.pub.Blob, []byte("data"), 0), nil); !bytes.Equal(got, helperwire.SignResponse([]byte("sig"))) {
		t.Errorf("the reply is %d bytes, want the signature of b", len(got))
	}
	held.expectNoAudit(t)
}

// TestAnswerAgentSessionBindSuccess checks that session-bind@openssh.com is
// answered with success without asking Uses.
func TestAnswerAgentSessionBindSuccess(t *testing.T) {
	r := agentNewRig(t)
	r.td.uses.setAlias("tenant-agent", agentEnv, "a", fakeAlias{})
	hostKey := agentEd25519(t, 9, "host").pub.Blob
	got := r.ask(t, agentTarget(agentRoute("", "a")), false, agentSessionBindMsg(hostKey), nil)
	if !bytes.Equal(got, helperwire.Success()) {
		t.Errorf("the reply is %x, want the agent's success", got)
	}
	if n := r.td.uses.keysCalls.count() + r.td.uses.signCalls.count(); n != 0 {
		t.Errorf("Uses was called %d times, want never", n)
	}
	r.expectNoAudit(t)
}

// TestAnswerAgentOtherRequestsFail checks that every request other than
// listing, signing and session-bind is answered with the agent's failure,
// without asking Uses or writing an audit row.
func TestAnswerAgentOtherRequestsFail(t *testing.T) {
	k := agentEd25519(t, 1, "a")
	signMsg := agentSignMsg(k.pub.Blob, []byte("data"), 0)
	for _, tc := range []struct {
		name string
		msg  []byte
	}{
		{"add", agentAddMsg(t, 17)},
		{"remove", append([]byte{18}, ssh.Marshal(struct{ K []byte }{k.pub.Blob})...)},
		{"remove all", []byte{19}},
		{"lock", agentLockMsg(22, "pass")},
		{"unlock", agentLockMsg(23, "pass")},
		{"constrained add", agentAddMsg(t, 25)},
		{"protocol 1 identities", []byte{1}},
		{"protocol 1 remove all", []byte{9}},
		{"other extension", agentExtensionMsg("query", nil)},
		{"truncated session-bind", agentSessionBindMsg(k.pub.Blob)[:20]},
		{"empty", nil},
		{"truncated sign request", signMsg[:len(signMsg)-2]},
		{"list with extra bytes", []byte{helperwire.AgentRequestIdentities, 0}},
		{"over the limit", append(bytes.Clone(signMsg), make([]byte, helperwire.MaxAgentMessage)...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := agentNewRig(t)
			r.td.uses.setAlias("tenant-agent", agentEnv, "a", fakeAlias{Keys: []credential.PublicKey{k.pub}, Signature: []byte("sig")})
			if got := r.ask(t, agentTarget(agentRoute("", "a")), false, tc.msg, nil); !bytes.Equal(got, helperwire.Failure()) {
				t.Errorf("the reply is %x, want the agent's failure", got)
			}
			if n := r.td.uses.keysCalls.count() + r.td.uses.signCalls.count(); n != 0 {
				t.Errorf("Uses was called %d times, want never", n)
			}
			r.expectNoAudit(t)
		})
	}
}

// TestAnswerAgentWithdrawnFails checks that a withdrawn environment fails
// listing, signing and session-bind without asking Uses, and audits the
// signing request as no credential.
func TestAnswerAgentWithdrawnFails(t *testing.T) {
	k := agentEd25519(t, 1, "a")
	r := agentNewRig(t)
	r.td.uses.setAlias("tenant-agent", agentEnv, "a", fakeAlias{Keys: []credential.PublicKey{k.pub}, Signature: []byte("sig")})
	helper := agentTarget(agentRoute("", "a"))

	for name, msg := range map[string][]byte{
		"list":         agentListMsg,
		"sign":         agentSignMsg(k.pub.Blob, []byte("data"), 0),
		"session-bind": agentSessionBindMsg(agentEd25519(t, 9, "host").pub.Blob),
	} {
		if got := r.ask(t, helper, true, msg, nil); !bytes.Equal(got, helperwire.Failure()) {
			t.Errorf("%s: the reply is %x, want the agent's failure", name, got)
		}
	}
	if n := r.td.uses.keysCalls.count() + r.td.uses.signCalls.count(); n != 0 {
		t.Errorf("Uses was called %d times, want never", n)
	}
	r.expectAudit(t, auditNoCredential, "", "")
}

// TestAnswerAgentAuditCarriesNoData checks that the audit rows of signing
// requests carry neither the data, a signature nor a public key, and no host.
func TestAnswerAgentAuditCarriesNoData(t *testing.T) {
	k, other := agentEd25519(t, 1, "a"), agentEd25519(t, 2, "x")
	hostKey := agentEd25519(t, 9, "host").pub.Blob
	data := []byte("agent-audit-marker-data")
	signature := []byte("agent-audit-marker-signature")

	r := agentNewRig(t)
	r.td.uses.setAlias("tenant-agent", agentEnv, "a", fakeAlias{Keys: []credential.PublicKey{k.pub}, Signature: signature})
	r.td.uses.setAlias("tenant-agent", agentEnv, "b", fakeAlias{KeysErr: credential.ErrUnavailable})
	r.ask(t, agentTarget(agentRoute("", "a")), false, agentSignMsg(other.pub.Blob, data, 0), hostKey)
	r.ask(t, agentTarget(agentRoute("", "b")), false, agentSignMsg(other.pub.Blob, data, 0), hostKey)
	r.ask(t, agentTarget(agentRoute("", "a")), true, agentSignMsg(k.pub.Blob, data, 0), hostKey)

	entries := r.td.audit.taken()
	if len(entries) != 3 {
		t.Fatalf("%d audit rows were written, want three", len(entries))
	}
	var forbidden []string
	for _, b := range [][]byte{data, signature, k.pub.Blob, other.pub.Blob, hostKey} {
		forbidden = append(forbidden, string(b), hex.EncodeToString(b), base64.StdEncoding.EncodeToString(b),
			base64.RawStdEncoding.EncodeToString(b))
	}
	for i, e := range entries {
		if _, ok := e.Detail[auditHostKey]; ok {
			t.Errorf("row %d carries a host", i)
		}
		for key := range e.Detail {
			if key != auditPathKey && key != auditProtocolKey && key != auditAliasesKey && key != auditReasonKey {
				t.Errorf("row %d carries the detail key %q", i, key)
			}
		}
		text := fmt.Sprintf("%+v", e)
		for j, f := range forbidden {
			if strings.Contains(text, f) {
				t.Errorf("row %d carries forbidden content number %d", i, j)
			}
		}
	}
}

// agentKeyring is an agent.NewKeyring that answers session-bind with success
// and refuses to add, remove, lock or unlock, the way answerAgent does.
type agentKeyring struct{ agent.ExtendedAgent }

var errAgentKeyringRefused = errors.New("the comparison keyring refuses this request")

func (agentKeyring) Extension(name string, _ []byte) ([]byte, error) {
	if name == "session-bind@openssh.com" {
		return nil, nil
	}
	return nil, agent.ErrExtensionUnsupported
}

func (agentKeyring) Add(agent.AddedKey) error   { return errAgentKeyringRefused }
func (agentKeyring) Remove(ssh.PublicKey) error { return errAgentKeyringRefused }
func (agentKeyring) RemoveAll() error           { return errAgentKeyringRefused }
func (agentKeyring) Lock([]byte) error          { return errAgentKeyringRefused }
func (agentKeyring) Unlock([]byte) error        { return errAgentKeyringRefused }

// agentTestLog writes what the standard logger receives into the test log.
type agentTestLog struct{ t *testing.T }

func (w agentTestLog) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

// agentServeKeyring serves keyring over a pipe and returns a function that sends
// one message and returns the reply.
func agentServeKeyring(t *testing.T, keyring agent.Agent) func(msg []byte) []byte {
	t.Helper()
	flags, out := log.Flags(), log.Writer()
	log.SetFlags(0)
	log.SetOutput(agentTestLog{t: t})
	t.Cleanup(func() {
		log.SetOutput(out)
		log.SetFlags(flags)
	})

	client, server := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- agent.ServeAgent(keyring, server) }()
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Errorf("closing the keyring pipe: %v", err)
		}
		select {
		case <-done:
		case <-time.After(coretest.Scale(10 * time.Second)):
			t.Error("the keyring did not stop after its pipe closed")
		}
	})
	return func(msg []byte) []byte {
		t.Helper()
		if err := client.SetDeadline(time.Now().Add(coretest.Scale(10 * time.Second))); err != nil {
			t.Fatalf("setting the keyring pipe deadline: %v", err)
		}
		if err := helperwire.WriteAgentMessage(client, msg); err != nil {
			t.Fatalf("writing to the keyring: %v", err)
		}
		reply, err := helperwire.ReadAgentMessage(client, helperwire.MaxAgentMessage)
		if err != nil {
			t.Fatalf("reading from the keyring: %v", err)
		}
		return reply
	}
}

// TestAnswerAgentMatchesKeyring checks that answerAgent, signing through Uses,
// answers the same bytes as an x/crypto keyring holding the same keys for
// listing, ed25519 and RSA signing, session-bind, adding and locking.
func TestAnswerAgentMatchesKeyring(t *testing.T) {
	edPriv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x42}, ed25519.SeedSize))
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generating an RSA key: %v", err)
	}
	ed, rs := agentNewKey(t, edPriv, "ed"), agentNewKey(t, rsaPriv, "rsa")

	ring := agent.NewKeyring()
	for _, added := range []agent.AddedKey{{PrivateKey: edPriv, Comment: "ed"}, {PrivateKey: rsaPriv, Comment: "rsa"}} {
		if err := ring.Add(added); err != nil {
			t.Fatalf("adding a key to the keyring: %v", err)
		}
	}
	extended, ok := ring.(agent.ExtendedAgent)
	if !ok {
		t.Fatalf("the keyring %T is not an agent.ExtendedAgent", ring)
	}
	keyring := agentServeKeyring(t, agentKeyring{extended})

	r := agentNewRig(t)
	byAlias := map[string]agentKey{"ed": ed, "rsa": rs}
	r.td.uses.keysFn = func(_ context.Context, _ credential.Holder, alias string) ([]credential.PublicKey, error) {
		return []credential.PublicKey{byAlias[alias].pub}, nil
	}
	r.td.uses.signFn = func(_ context.Context, _ credential.Holder, alias string, req credential.SignRequest) ([]byte, error) {
		return agentSign(byAlias[alias].signer, req.Data, req.Flags)
	}
	helper := agentTarget(agentRoute("", "ed"), agentRoute("", "rsa"))
	data := []byte("session data to sign")

	for _, tc := range []struct {
		name  string
		msg   []byte
		reply byte
	}{
		{"list", agentListMsg, helperwire.AgentIdentitiesAnswer},
		{"ed25519 sign", agentSignMsg(ed.pub.Blob, data, 0), helperwire.AgentSignResponse},
		{"rsa-sha2-256 sign", agentSignMsg(rs.pub.Blob, data, uint32(agent.SignatureFlagRsaSha256)), helperwire.AgentSignResponse},
		{"rsa-sha2-512 sign", agentSignMsg(rs.pub.Blob, data, uint32(agent.SignatureFlagRsaSha512)), helperwire.AgentSignResponse},
		{"session-bind", agentSessionBindMsg(ed.pub.Blob), helperwire.AgentSuccess},
		{"add", agentAddMsg(t, 17), helperwire.AgentFailure},
		{"lock", agentLockMsg(22, "pass"), helperwire.AgentFailure},
	} {
		ours := r.ask(t, helper, false, tc.msg, nil)
		theirs := keyring(tc.msg)
		if ours[0] != tc.reply {
			t.Errorf("%s: answerAgent replied with type %d, want %d", tc.name, ours[0], tc.reply)
		}
		if !bytes.Equal(ours, theirs) {
			t.Errorf("%s: answerAgent replied %d bytes of type %d, the keyring %d bytes of type %d; the bytes differ",
				tc.name, len(ours), ours[0], len(theirs), theirs[0])
		}
	}
}

// TestAnswerAgentRecordsHelperRequests checks that every branch counts one
// ssh-agent request under credential.helper.requests with its outcome.
func TestAnswerAgentRecordsHelperRequests(t *testing.T) {
	k, other := agentEd25519(t, 1, "a"), agentEd25519(t, 2, "x")
	unavailable := fakeAlias{KeysErr: credential.ErrUnavailable}
	holding := fakeAlias{Keys: []credential.PublicKey{k.pub}, Signature: []byte("sig")}
	refusing := fakeAlias{Keys: holding.Keys, SignErr: credential.ErrUnavailable}
	for _, tc := range []struct {
		name      string
		aliases   map[string]fakeAlias
		withdrawn bool
		msg       []byte
		outcome   string
	}{
		{"list with keys", map[string]fakeAlias{"a": holding}, false, agentListMsg, "success"},
		{"list without keys", map[string]fakeAlias{"a": {}}, false, agentListMsg, "no-credential"},
		{"list with a failing alias", map[string]fakeAlias{"a": unavailable}, false, agentListMsg, "failed"},
		{"sign", map[string]fakeAlias{"a": holding}, false, agentSignMsg(k.pub.Blob, []byte("d"), 0), "success"},
		{"sign without holder", map[string]fakeAlias{"a": holding}, false, agentSignMsg(other.pub.Blob, []byte("d"), 0), "no-credential"},
		{"sign with a core error", map[string]fakeAlias{"a": refusing}, false, agentSignMsg(k.pub.Blob, []byte("d"), 0), "failed"},
		{"sign with a failing alias", map[string]fakeAlias{"a": unavailable}, false, agentSignMsg(k.pub.Blob, []byte("d"), 0), "failed"},
		{"malformed sign", map[string]fakeAlias{"a": holding}, false, []byte{helperwire.AgentSignRequest}, "failed"},
		{"session-bind", map[string]fakeAlias{"a": holding}, false, agentSessionBindMsg(other.pub.Blob), "success"},
		{"other request", map[string]fakeAlias{"a": holding}, false, agentLockMsg(22, "pass"), "failed"},
		{"withdrawn", map[string]fakeAlias{"a": holding}, true, agentListMsg, "no-credential"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := agentNewRig(t)
			for alias, a := range tc.aliases {
				r.td.uses.setAlias("tenant-agent", agentEnv, alias, a)
			}
			r.ask(t, agentTarget(agentRoute("", "a")), tc.withdrawn, tc.msg, nil)
			points := sumPoints(t, collected(t, r.reader, helperRequestsInstrument))
			if len(points) != 1 {
				t.Fatalf("%d data points were counted, want one", len(points))
			}
			labels := labelsOf(points[0].Attributes)
			if points[0].Value != 1 || len(labels) != 2 || labels[protocolAttribute] != protocolSSHAgent || labels[outcomeAttribute] != tc.outcome {
				t.Errorf("counted %d under %v, want 1 under protocol %s and outcome %s",
					points[0].Value, labels, protocolSSHAgent, tc.outcome)
			}
		})
	}
}

// agentSocketPath stands for the host's agent socket in the errors the failure
// cases script; no log record or audit row may carry it.
const agentSocketPath = "/run/agent.sock"

// msgAgentRequestFailed is the message of the record a failed Keys or Sign call
// is logged with.
const msgAgentRequestFailed = "credential.delivery: an ssh-agent request could not be served"

// agentCause returns an error that names agentSocketPath and wraps sentinel,
// or wraps nothing when sentinel is nil.
func agentCause(sentinel error) error {
	if sentinel == nil {
		return fmt.Errorf("ssh-agent: dial unix %s: connect: connection refused", agentSocketPath)
	}
	return fmt.Errorf("%w: ssh-agent: dial unix %s: connect: connection refused", sentinel, agentSocketPath)
}

// agentFailedLog expects the warning that op of alias failed in agentEnv for
// reason.
func agentFailedLog(alias, op, reason, why string) logExpect {
	return logExpect{msg: msgAgentRequestFailed, why: why, fields: map[string]string{
		"kind": agentEnv.Kind, "environment_id": agentEnv.ID, "alias": alias, "op": op, "reason": reason,
	}}
}

// agentLoggedRig builds an agentRig whose delivery writes every record, as
// JSON lines, to the returned log rather than to the checked capture.
func agentLoggedRig(t *testing.T) (agentRig, *leaseLog) {
	t.Helper()
	logged := &leaseLog{}
	r := agentNewRig(t, withLogger(slog.New(slog.NewJSONHandler(logged, &slog.HandlerOptions{Level: slog.LevelDebug}))))
	return r, logged
}

// agentFailureRecords returns the records of logged that carry
// msgAgentRequestFailed, in order.
func agentFailureRecords(t *testing.T, logged *leaseLog) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range logged.lines() {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("the log line %q is not JSON: %v", line, err)
		}
		if record[slog.MessageKey] == msgAgentRequestFailed {
			records = append(records, record)
		}
	}
	return records
}

// agentFailure is what one record of a failed call says besides agentEnv.
type agentFailure struct{ level, alias, op, reason string }

// expectFailures fails the case unless logged holds exactly the failure
// records want, in order, each carrying agentEnv and no other field, and
// nothing in logged names agentSocketPath.
func expectFailures(t *testing.T, logged *leaseLog, want ...agentFailure) {
	t.Helper()
	records := agentFailureRecords(t, logged)
	if len(records) != len(want) {
		t.Fatalf("%d failure records were logged, want %d: %v", len(records), len(want), records)
	}
	for i, w := range want {
		got := maps.Clone(records[i])
		delete(got, slog.TimeKey)
		expected := map[string]any{
			slog.LevelKey: w.level, slog.MessageKey: msgAgentRequestFailed, "kind": agentEnv.Kind,
			"environment_id": agentEnv.ID, "alias": w.alias, "op": w.op, "reason": w.reason,
		}
		if !maps.Equal(got, expected) {
			t.Errorf("failure record %d = %v, want %v", i, got, expected)
		}
	}
	for _, line := range logged.lines() {
		if strings.Contains(line, agentSocketPath) {
			t.Errorf("a log record names the socket path of the error: %s", line)
		}
	}
}

// TestSignKeysFailureAuditCarriesReason checks that the audit row of a signing
// request no alias could answer gives the reasons the failing aliases' Keys
// failed for, each once and sorted, beside the aliases.
func TestSignKeysFailureAuditCarriesReason(t *testing.T) {
	other := agentEd25519(t, 2, "x")
	for _, tc := range []struct {
		name    string
		causes  map[string]error
		aliases string
		reason  string
	}{
		{"disabled", map[string]error{"a": agentCause(credential.ErrUnavailable)}, "a", "unavailable"},
		{"unreachable", map[string]error{"a": agentCause(credential.ErrUpstream)}, "a", "upstream"},
		{"other", map[string]error{"a": agentCause(nil)}, "a", "error"},
		{"several", map[string]error{
			"a": agentCause(credential.ErrUpstream), "b": agentCause(credential.ErrUnavailable), "c": agentCause(credential.ErrUpstream),
		}, "a,b,c", "unavailable,upstream"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := agentLoggedRig(t)
			helper := agentTarget()
			for _, alias := range slices.Sorted(maps.Keys(tc.causes)) {
				r.td.uses.setAlias("tenant-agent", agentEnv, alias, fakeAlias{KeysErr: tc.causes[alias]})
				helper.Routes = append(helper.Routes, agentRoute("", alias))
			}
			if got := r.ask(t, helper, false, agentSignMsg(other.pub.Blob, []byte("data"), 0), nil); !bytes.Equal(got, helperwire.Failure()) {
				t.Errorf("the reply is %x, want the agent's failure", got)
			}
			r.expectAudit(t, audit.OutcomeFailed, tc.aliases, tc.reason)
		})
	}
}

// TestSignNoHolderAuditHasNoReason checks that the audit row of a signing
// request whose key no alias holds, every Keys having answered, carries no
// reason.
func TestSignNoHolderAuditHasNoReason(t *testing.T) {
	k, other := agentEd25519(t, 1, "a"), agentEd25519(t, 2, "x")
	r, logged := agentLoggedRig(t)
	r.td.uses.setAlias("tenant-agent", agentEnv, "a", fakeAlias{Keys: []credential.PublicKey{k.pub}})
	r.td.uses.setAlias("tenant-agent", agentEnv, "b", fakeAlias{})
	r.ask(t, agentTarget(agentRoute("", "a"), agentRoute("", "b")), false, agentSignMsg(other.pub.Blob, []byte("data"), 0), nil)
	r.expectAudit(t, auditNoCredential, "", "")
	expectFailures(t, logged)
}

// TestListKeysFailureIsLoggedByReason checks that listing logs each alias
// whose Keys failed with its reason, a disabled credential at Info and any
// other failure at Warn, without the error's text.
func TestListKeysFailureIsLoggedByReason(t *testing.T) {
	k := agentEd25519(t, 3, "c")
	r, logged := agentLoggedRig(t)
	r.td.uses.setAlias("tenant-agent", agentEnv, "a", fakeAlias{KeysErr: agentCause(credential.ErrUnavailable)})
	r.td.uses.setAlias("tenant-agent", agentEnv, "b", fakeAlias{KeysErr: agentCause(credential.ErrUpstream)})
	r.td.uses.setAlias("tenant-agent", agentEnv, "c", fakeAlias{Keys: []credential.PublicKey{k.pub}})
	r.td.uses.setAlias("tenant-agent", agentEnv, "d", fakeAlias{KeysErr: agentCause(nil)})
	r.ask(t, agentTarget(agentRoute("", "a"), agentRoute("", "b"), agentRoute("", "c"), agentRoute("", "d")), false, agentListMsg, nil)
	expectFailures(t, logged,
		agentFailure{"INFO", "a", "list", "unavailable"},
		agentFailure{"WARN", "b", "list", "upstream"},
		agentFailure{"WARN", "d", "list", "error"})
	r.expectNoAudit(t)
}

// TestSignFailureIsLogged checks that a failed Sign is logged with its alias
// and reason and leaves the audit row to the core.
func TestSignFailureIsLogged(t *testing.T) {
	k := agentEd25519(t, 1, "a")
	r, logged := agentLoggedRig(t)
	r.td.uses.setAlias("tenant-agent", agentEnv, "a", fakeAlias{Keys: []credential.PublicKey{k.pub}, SignErr: agentCause(credential.ErrUpstream)})
	if got := r.ask(t, agentTarget(agentRoute("", "a")), false, agentSignMsg(k.pub.Blob, []byte("data"), 0), nil); !bytes.Equal(got, helperwire.Failure()) {
		t.Errorf("the reply is %x, want the agent's failure", got)
	}
	expectFailures(t, logged, agentFailure{"WARN", "a", "sign", "upstream"})
	r.expectNoAudit(t)
}

// TestFailureLogIsBoundedPerReason checks that the same failure of the same
// alias and operation is logged once an hour, and again at once when its
// reason changes or after the operation succeeded, each alias on its own.
func TestFailureLogIsBoundedPerReason(t *testing.T) {
	k := agentEd25519(t, 1, "k")
	r, logged := agentLoggedRig(t)
	causes := map[string]error{}
	r.td.uses.keysFn = func(_ context.Context, _ credential.Holder, alias string) ([]credential.PublicKey, error) {
		if err := causes[alias]; err != nil {
			return nil, err
		}
		return []credential.PublicKey{k.pub}, nil
	}
	list := func(alias string, times int) {
		t.Helper()
		for range times {
			r.ask(t, agentTarget(agentRoute("", alias)), false, agentListMsg, nil)
		}
	}
	unavailable, upstream := agentCause(credential.ErrUnavailable), agentCause(credential.ErrUpstream)

	causes["a"] = unavailable
	list("a", 50)
	causes["a"] = upstream
	list("a", 50)
	causes["a"] = nil
	list("a", 1)
	causes["a"] = upstream
	list("a", 50)
	r.td.manual.Advance(time.Hour - time.Minute)
	list("a", 1)
	r.td.manual.Advance(time.Minute)
	list("a", 50)
	causes["b"] = upstream
	list("b", 50)

	expectFailures(t, logged,
		agentFailure{"INFO", "a", "list", "unavailable"},
		agentFailure{"WARN", "a", "list", "upstream"},
		agentFailure{"WARN", "a", "list", "upstream"},
		agentFailure{"WARN", "a", "list", "upstream"},
		agentFailure{"WARN", "b", "list", "upstream"})
}

// TestCanceledRequestLogsNothing checks that a failure under a context that
// has ended is not logged, and that the audit row of such a signing request
// gives canceled as its reason.
func TestCanceledRequestLogsNothing(t *testing.T) {
	other := agentEd25519(t, 2, "x")
	r, logged := agentLoggedRig(t)
	r.td.uses.keysFn = func(ctx context.Context, _ credential.Holder, _ string) ([]credential.PublicKey, error) {
		return nil, fmt.Errorf("%w: ssh-agent: could not list the keys: %w", credential.ErrUpstream, ctx.Err())
	}
	ctx, cancel := context.WithCancel(r.ctx)
	cancel()
	r.ctx = ctx
	helper := agentTarget(agentRoute("", "a"))
	r.ask(t, helper, false, agentListMsg, nil)
	r.ask(t, helper, false, agentSignMsg(other.pub.Blob, []byte("data"), 0), nil)
	if lines := logged.lines(); len(lines) != 0 {
		t.Errorf("%d records were logged for requests whose context had ended, want none: %v", len(lines), lines)
	}
	r.expectAudit(t, audit.OutcomeFailed, "a", "canceled")
}
