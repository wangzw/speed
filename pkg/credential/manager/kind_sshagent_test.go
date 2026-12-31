package manager

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/internal/agenttest"
)

// sshAgentTestSocketLimit is the longest socket path a case builds, under the
// sun_path limit of every supported platform.
const sshAgentTestSocketLimit = 100

// sshAgentTestDir returns a new directory with a short name directly under
// TMPDIR, removed when the case ends, for the unix sockets of a case. It fails
// the case when a socket path in it would be too long.
func sshAgentTestDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ag")
	if err != nil {
		t.Fatalf("creating the socket directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if path := filepath.Join(dir, "agent.sock"); len(path) > sshAgentTestSocketLimit {
		t.Fatalf("the socket path %q is %d bytes, over %d (decision 25): TMPDIR is %d bytes; "+
			"point TMPDIR at a short directory such as .workflow/tmp/<short> under the project root",
			path, len(path), sshAgentTestSocketLimit, len(os.TempDir()))
	}
	return dir
}

// sshAgentTestDecl declares one agent in the ssh-agent configuration.
type sshAgentTestDecl struct {
	name    string
	socket  string
	tenants []string
}

// sshAgentTestTree builds the configuration subtree of the ssh-agent kind as
// decoding gives it: nested maps, and lists as []any.
func sshAgentTestTree(decls ...sshAgentTestDecl) map[string]any {
	agents := map[string]any{}
	for _, d := range decls {
		tenants := make([]any, 0, len(d.tenants))
		for _, tenantID := range d.tenants {
			tenants = append(tenants, tenantID)
		}
		agents[d.name] = map[string]any{"socket": d.socket, "tenants": tenants}
	}
	return map[string]any{"agents": agents}
}

// sshAgentTestSupport is the Support the registry builds for the ssh-agent
// kind in tenantID, reading tree.
func sshAgentTestSupport(tree map[string]any, tenantID string) credential.Support {
	return credential.Support{
		Tenant: tenantID,
		Config: func(key string) (string, bool) {
			s, ok := configValue(tree, key).(string)
			return s, ok
		},
		ConfigList: func(key string) ([]string, bool) { return stringList(configValue(tree, key)) },
	}
}

// sshAgentTestFields are the fields of an ssh-agent credential naming the
// agent name, restricted to fingerprints when any are given.
func sshAgentTestFields(name string, fingerprints ...string) map[string][]byte {
	fields := map[string][]byte{sshAgentFieldAgent: []byte(name)}
	if len(fingerprints) > 0 {
		fields[sshAgentFieldFingerprints] = []byte(strings.Join(fingerprints, ", "))
	}
	return fields
}

// sshAgentTestLoad loads the private key of the ssh-key test case name into a
// and returns the key's public half.
func sshAgentTestLoad(t *testing.T, a *agenttest.Agent, name string) ssh.PublicKey {
	t.Helper()
	set := sshKeyTestKeys(t)
	i := slices.IndexFunc(set.cases, func(c sshKeyTestCase) bool { return c.name == name })
	if i < 0 {
		t.Fatalf("there is no ssh-key test case %q", name)
	}
	key, err := ssh.ParseRawPrivateKey(set.cases[i].fields[sshKeyFieldPrivateKey])
	if err != nil {
		t.Fatalf("decoding the %s test key: %v", name, err)
	}
	if p, ok := key.(*ed25519.PrivateKey); ok {
		key = *p
	}
	if blob := a.Add(t, key); !bytes.Equal(blob, set.cases[i].public.Marshal()) {
		t.Fatalf("the agent holds a different public key for %s", name)
	}
	return set.cases[i].public
}

// sshAgentTestHost is an agent on a short socket path that the ssh-agent
// configuration declares as "host", open to signingTestTenant.
type sshAgentTestHost struct {
	agent   *agenttest.Agent
	tree    map[string]any
	support credential.Support
}

func newSSHAgentTestHost(t *testing.T) *sshAgentTestHost {
	t.Helper()
	a := agenttest.New(t, sshAgentTestDir(t))
	tree := sshAgentTestTree(sshAgentTestDecl{name: "host", socket: a.Socket, tenants: []string{signingTestTenant}})
	return &sshAgentTestHost{agent: a, tree: tree, support: sshAgentTestSupport(tree, signingTestTenant)}
}

// setTenants replaces the tenants list of the agent "host" in place.
func (h *sshAgentTestHost) setTenants(tenants ...any) {
	agents, _ := h.tree["agents"].(map[string]any)
	entry, _ := agents["host"].(map[string]any)
	entry["tenants"] = tenants
}

// sshAgentTestServer accepts connections on a unix socket and either closes
// each at once or holds it open without answering. It counts what it accepted.
type sshAgentTestServer struct {
	path     string
	listener net.Listener
	hold     bool

	mu       sync.Mutex
	accepted int
	held     []net.Conn
	done     sync.WaitGroup
}

func newSSHAgentTestServer(t *testing.T, hold bool) *sshAgentTestServer {
	t.Helper()
	path := filepath.Join(sshAgentTestDir(t), "server.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listening on %s: %v", path, err)
	}
	s := &sshAgentTestServer{path: path, listener: listener, hold: hold}
	s.done.Add(1)
	go s.serve()
	t.Cleanup(s.stop)
	return s
}

func (s *sshAgentTestServer) serve() {
	defer s.done.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.accepted++
		if s.hold {
			s.held = append(s.held, conn)
		} else {
			_ = conn.Close()
		}
		s.mu.Unlock()
	}
}

func (s *sshAgentTestServer) stop() {
	_ = s.listener.Close()
	s.done.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.held {
		_ = c.Close()
	}
}

func (s *sshAgentTestServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accepted
}

// sshAgentTestRefusing returns the path of a socket file nothing listens on,
// so a connection is refused.
func sshAgentTestRefusing(t *testing.T) string {
	t.Helper()
	path := filepath.Join(sshAgentTestDir(t), "refused.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listening on %s: %v", path, err)
	}
	unix, ok := listener.(*net.UnixListener)
	if !ok {
		t.Fatalf("the listener is %T, want *net.UnixListener", listener)
	}
	unix.SetUnlinkOnClose(false)
	if err := listener.Close(); err != nil {
		t.Fatalf("closing the listener: %v", err)
	}
	return path
}

// TestSSHAgentTenantOnly checks that Check refuses a credential owned by a
// user and accepts the same fields owned by the tenant.
func TestSSHAgentTenantOnly(t *testing.T) {
	h := newSSHAgentTestHost(t)
	fields := sshAgentTestFields("host")
	err := sshAgentSigner{}.Check(t.Context(), h.support, credential.Owner{User: "u1"}, fields)
	if !errors.Is(err, credential.ErrInvalidSpec) {
		t.Errorf("Check of a user's credential = %v, want ErrInvalidSpec", err)
	}
	if err := (sshAgentSigner{}).Check(t.Context(), h.support, credential.Owner{}, fields); err != nil {
		t.Errorf("Check of the tenant's credential = %v, want nil", err)
	}
}

// TestSSHAgentTenantNotAllowed checks that Check refuses an agent that is not
// declared, has an illegal name, or is not open to the tenant.
func TestSSHAgentTenantNotAllowed(t *testing.T) {
	declared := func(tenants ...string) map[string]any {
		return sshAgentTestTree(sshAgentTestDecl{name: "host", socket: "/nonexistent/agent.sock", tenants: tenants})
	}
	noTenantsKey := sshAgentTestTree()
	noTenantsKey["agents"] = map[string]any{"host": map[string]any{"socket": "/nonexistent/agent.sock"}}
	cases := []struct {
		name   string
		tree   map[string]any
		tenant string
		agent  string
	}{
		{"tenant not listed", declared("other"), signingTestTenant, "host"},
		{"tenants empty", declared(), signingTestTenant, "host"},
		{"tenants missing", noTenantsKey, signingTestTenant, "host"},
		{"no tenant", declared(""), "", "host"},
		{"name not declared", declared(signingTestTenant), signingTestTenant, "other"},
		{"name with a dot", declared(signingTestTenant), signingTestTenant, "host.socket"},
		{"agent missing", declared(signingTestTenant), signingTestTenant, ""},
	}
	for _, c := range cases {
		s := sshAgentTestSupport(c.tree, c.tenant)
		err := sshAgentSigner{}.Check(t.Context(), s, credential.Owner{}, sshAgentTestFields(c.agent))
		if !errors.Is(err, credential.ErrInvalidSpec) {
			t.Errorf("%s: Check = %v, want ErrInvalidSpec", c.name, err)
		}
		if reason, ok := (sshAgentSigner{}).Available(t.Context(), s, sshAgentTestFields(c.agent)); ok ||
			reason != credential.ReasonProviderMissing {
			t.Errorf("%s: Available = %q, %v; want provider-missing", c.name, reason, ok)
		}
	}
	s := sshAgentTestSupport(declared("other", signingTestTenant), signingTestTenant)
	if err := (sshAgentSigner{}).Check(t.Context(), s, credential.Owner{}, sshAgentTestFields("host")); err != nil {
		t.Errorf("Check with the tenant listed = %v, want nil", err)
	}
}

// TestSSHAgentNoAgentsDeclared checks that without any declared agent Check
// refuses every credential and Available reports provider-missing.
func TestSSHAgentNoAgentsDeclared(t *testing.T) {
	trees := map[string]map[string]any{
		"no subtree":   nil,
		"empty":        {},
		"empty agents": sshAgentTestTree(),
	}
	for name, tree := range trees {
		s := sshAgentTestSupport(tree, signingTestTenant)
		for _, agentName := range []string{"host", "default", ""} {
			err := sshAgentSigner{}.Check(t.Context(), s, credential.Owner{}, sshAgentTestFields(agentName))
			if !errors.Is(err, credential.ErrInvalidSpec) {
				t.Errorf("%s, agent %q: Check = %v, want ErrInvalidSpec", name, agentName, err)
			}
			reason, ok := sshAgentSigner{}.Available(t.Context(), s, sshAgentTestFields(agentName))
			if ok || reason != credential.ReasonProviderMissing {
				t.Errorf("%s, agent %q: Available = %q, %v; want provider-missing", name, agentName, reason, ok)
			}
		}
	}
}

// TestSSHAgentCheckMakesNoConnection checks that Check and Available give the
// same answers whether the declared socket is missing, a listener or a real
// agent, and never connect to it.
func TestSSHAgentCheckMakesNoConnection(t *testing.T) {
	server := newSSHAgentTestServer(t, false)
	host := newSSHAgentTestHost(t)
	_, fingerprint := signingAuditPublicKey(t)
	sockets := map[string]string{
		"missing socket": filepath.Join(sshAgentTestDir(t), "missing.sock"),
		"listener":       server.path,
		"agent":          host.agent.Socket,
	}
	for name, socket := range sockets {
		tree := sshAgentTestTree(sshAgentTestDecl{name: "host", socket: socket, tenants: []string{signingTestTenant}})
		s := sshAgentTestSupport(tree, signingTestTenant)
		checks := []struct {
			what   string
			owner  credential.Owner
			fields map[string][]byte
			ok     bool
		}{
			{"valid", credential.Owner{}, sshAgentTestFields("host", fingerprint), true},
			{"user's", credential.Owner{User: "u1"}, sshAgentTestFields("host"), false},
			{"undeclared", credential.Owner{}, sshAgentTestFields("other"), false},
			{"bad fingerprint", credential.Owner{}, sshAgentTestFields("host", "MD5:00"), false},
		}
		for _, c := range checks {
			err := sshAgentSigner{}.Check(t.Context(), s, c.owner, c.fields)
			if c.ok != (err == nil) || (err != nil && !errors.Is(err, credential.ErrInvalidSpec)) {
				t.Errorf("%s, %s: Check = %v, want ok %v", name, c.what, err, c.ok)
			}
		}
		if reason, ok := (sshAgentSigner{}).Available(t.Context(), s, sshAgentTestFields("host")); !ok {
			t.Errorf("%s: Available = %q, false; want usable", name, reason)
		}
	}
	if n := server.count(); n != 0 {
		t.Errorf("the listener accepted %d connections, want none", n)
	}
	if calls := host.agent.Requests(); len(calls) != 0 {
		t.Errorf("the agent received %d signing requests, want none", len(calls))
	}
}

// TestSSHAgentFingerprintFormat checks the format of the fingerprints field:
// SHA256: and 43 characters of unpadded standard base64 per entry, separated
// by white space or commas, empty entries ignored.
func TestSSHAgentFingerprintFormat(t *testing.T) {
	_, first := signingAuditPublicKey(t)
	_, second := signingAuditPublicKey(t)
	digest := strings.TrimPrefix(first, "SHA256:")
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	last := strings.IndexByte(alphabet, digest[42])
	trailingBits := "SHA256:" + digest[:42] + string(alphabet[last|1])

	accepted := []string{
		first,
		first + "," + second,
		first + " " + second,
		first + "\n\t" + second,
		" ," + first + ", ," + second + ",",
		"",
	}
	h := newSSHAgentTestHost(t)
	for _, text := range accepted {
		fields := sshAgentTestFields("host")
		fields[sshAgentFieldFingerprints] = []byte(text)
		if err := (sshAgentSigner{}).Check(t.Context(), h.support, credential.Owner{}, fields); err != nil {
			t.Errorf("Check of fingerprints %q = %v, want nil", text, err)
		}
	}
	refused := map[string]string{
		"md5":             "MD5:" + digest,
		"lower-case":      "sha256:" + digest,
		"no prefix":       digest,
		"short":           "SHA256:" + digest[:42],
		"long":            first + "A",
		"padded":          "SHA256:" + digest[:42] + "=",
		"url alphabet":    "SHA256:" + digest[:41] + "-_",
		"trailing bits":   trailingBits,
		"one bad entry":   first + "," + "SHA256:x",
		"separators only": " , ,\n",
	}
	for name, text := range refused {
		fields := sshAgentTestFields("host")
		fields[sshAgentFieldFingerprints] = []byte(text)
		if err := (sshAgentSigner{}).Check(t.Context(), h.support, credential.Owner{}, fields); !errors.Is(err, credential.ErrInvalidSpec) {
			t.Errorf("%s: Check of fingerprints %q = %v, want ErrInvalidSpec", name, text, err)
		}
	}
}

// TestSSHAgentRevokedPermission checks that Available reports provider-missing
// once the tenant leaves the agent's tenants or the agent is no longer
// declared, and that Keys and Sign then answer ErrUnavailable without asking
// the agent.
func TestSSHAgentRevokedPermission(t *testing.T) {
	h := newSSHAgentTestHost(t)
	public := sshAgentTestLoad(t, h.agent, "ed25519")
	fields := sshAgentTestFields("host")
	if reason, ok := (sshAgentSigner{}).Available(t.Context(), h.support, fields); !ok {
		t.Fatalf("Available before revocation = %q, false; want usable", reason)
	}

	h.setTenants("other")
	checkRevoked := func(what string) {
		t.Helper()
		if reason, ok := (sshAgentSigner{}).Available(t.Context(), h.support, fields); ok || reason != credential.ReasonProviderMissing {
			t.Errorf("%s: Available = %q, %v; want provider-missing", what, reason, ok)
		}
		if _, err := (sshAgentSigner{}).Keys(t.Context(), h.support, fields); !errors.Is(err, credential.ErrUnavailable) {
			t.Errorf("%s: Keys = %v, want ErrUnavailable", what, err)
		}
		req := credential.SignRequest{Key: public.Marshal(), Data: []byte("data")}
		if _, err := (sshAgentSigner{}).Sign(t.Context(), h.support, fields, req); !errors.Is(err, credential.ErrUnavailable) {
			t.Errorf("%s: Sign = %v, want ErrUnavailable", what, err)
		}
	}
	checkRevoked("tenant removed")

	h.setTenants(signingTestTenant)
	agents, _ := h.tree["agents"].(map[string]any)
	delete(agents, "host")
	checkRevoked("agent removed")

	if calls := h.agent.Requests(); len(calls) != 0 {
		t.Errorf("the agent received %d signing requests, want none", len(calls))
	}
}

// TestSSHAgentKeysForwarded checks that Keys returns every key the agent
// holds, with the blob and comment the agent gives.
func TestSSHAgentKeysForwarded(t *testing.T) {
	h := newSSHAgentTestHost(t)
	for _, name := range []string{"ed25519", "rsa", "ecdsa"} {
		sshAgentTestLoad(t, h.agent, name)
	}
	conn, err := net.Dial("unix", h.agent.Socket)
	if err != nil {
		t.Fatalf("connecting to the agent: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	listed, err := agent.NewClient(conn).List()
	if err != nil {
		t.Fatalf("listing the agent's keys: %v", err)
	}

	keys, err := sshAgentSigner{}.Keys(t.Context(), h.support, sshAgentTestFields("host"))
	if err != nil {
		t.Fatalf("Keys: %v", err)
	}
	if len(keys) != len(listed) || len(keys) != 3 {
		t.Fatalf("Keys returned %d keys, want the agent's %d", len(keys), len(listed))
	}
	for i, k := range keys {
		if !bytes.Equal(k.Blob, listed[i].Blob) || k.Comment != listed[i].Comment {
			t.Errorf("key %d = %x %q, want %x %q", i, k.Blob, k.Comment, listed[i].Blob, listed[i].Comment)
		}
	}
}

// TestSSHAgentForwardsSign checks that Sign has the agent sign with the
// requested key and flags, and that the signature verifies.
func TestSSHAgentForwardsSign(t *testing.T) {
	h := newSSHAgentTestHost(t)
	keys := map[string]ssh.PublicKey{}
	for _, name := range []string{"ed25519", "rsa", "ecdsa"} {
		keys[name] = sshAgentTestLoad(t, h.agent, name)
	}
	steps := []struct {
		key    string
		flags  uint32
		format string
	}{
		{"ed25519", 0, ssh.KeyAlgoED25519},
		{"rsa", 0, ssh.KeyAlgoRSA},
		{"rsa", uint32(agent.SignatureFlagRsaSha256), ssh.KeyAlgoRSASHA256},
		{"rsa", uint32(agent.SignatureFlagRsaSha512), ssh.KeyAlgoRSASHA512},
		{"ecdsa", 0, ssh.KeyAlgoECDSA256},
	}
	var want []agenttest.SignCall
	for _, step := range steps {
		data := []byte("data for " + step.key)
		req := credential.SignRequest{Key: keys[step.key].Marshal(), Data: data, Flags: step.flags}
		out, err := sshAgentSigner{}.Sign(t.Context(), h.support, sshAgentTestFields("host"), req)
		if err != nil {
			t.Fatalf("Sign with %s, flags %d: %v", step.key, step.flags, err)
		}
		if format := sshKeyTestVerify(t, keys[step.key], data, out); format != step.format {
			t.Errorf("Sign with %s, flags %d: format %q, want %q", step.key, step.flags, format, step.format)
		}
		want = append(want, agenttest.SignCall{Key: req.Key, Flags: step.flags})
	}
	got := h.agent.Requests()
	if !slices.EqualFunc(got, want, func(a, b agenttest.SignCall) bool {
		return bytes.Equal(a.Key, b.Key) && a.Flags == b.Flags
	}) {
		t.Errorf("the agent received %+v, want %+v", got, want)
	}
}

// TestSSHAgentFingerprintFilter checks that a fingerprints field limits Keys
// to the keys it lists, and that Sign answers ErrUnknownKey without a signing
// request for a key outside it or one the agent does not hold.
func TestSSHAgentFingerprintFilter(t *testing.T) {
	h := newSSHAgentTestHost(t)
	ed := sshAgentTestLoad(t, h.agent, "ed25519")
	rsaKey := sshAgentTestLoad(t, h.agent, "rsa")
	_, absent := signingAuditPublicKey(t)
	fields := sshAgentTestFields("host", ssh.FingerprintSHA256(ed), absent)

	keys, err := sshAgentSigner{}.Keys(t.Context(), h.support, fields)
	if err != nil {
		t.Fatalf("Keys: %v", err)
	}
	if len(keys) != 1 || !bytes.Equal(keys[0].Blob, ed.Marshal()) {
		t.Errorf("Keys = %d keys, want only the ed25519 key", len(keys))
	}

	unknown := map[string][]byte{
		"outside the fingerprints": rsaKey.Marshal(),
		"not in the agent":         sshKeyTestKeys(t).other.Marshal(),
	}
	for name, blob := range unknown {
		_, signErr := sshAgentSigner{}.Sign(t.Context(), h.support, fields, credential.SignRequest{Key: blob, Data: []byte("d")})
		if !errors.Is(signErr, credential.ErrUnknownKey) {
			t.Errorf("%s: Sign = %v, want ErrUnknownKey", name, signErr)
		}
	}
	if calls := h.agent.Requests(); len(calls) != 0 {
		t.Errorf("the agent received %d signing requests, want none", len(calls))
	}
	out, err := sshAgentSigner{}.Sign(t.Context(), h.support, fields, credential.SignRequest{Key: ed.Marshal(), Data: []byte("d")})
	if err != nil {
		t.Fatalf("Sign with the listed key: %v", err)
	}
	sshKeyTestVerify(t, ed, []byte("d"), out)
}

// TestSSHAgentUnreachable checks that a missing socket, a refused connection
// and a peer that closes at once answer ErrUpstream naming the agent and not
// the socket, and leave the state unchanged.
func TestSSHAgentUnreachable(t *testing.T) {
	sockets := map[string]string{
		"missing":        filepath.Join(sshAgentTestDir(t), "missing.sock"),
		"refused":        sshAgentTestRefusing(t),
		"closed at once": newSSHAgentTestServer(t, false).path,
	}
	for name, socket := range sockets {
		tree := sshAgentTestTree(sshAgentTestDecl{name: "host", socket: socket, tenants: []string{signingTestTenant}})
		s := sshAgentTestSupport(tree, signingTestTenant)
		state := sshAgentTestFields("host")
		before := cloneBytesMap(state)
		_, keysErr := sshAgentSigner{}.Keys(t.Context(), s, state)
		_, signErr := sshAgentSigner{}.Sign(t.Context(), s, state, credential.SignRequest{Key: []byte("k"), Data: []byte("d")})
		for what, err := range map[string]error{"Keys": keysErr, "Sign": signErr} {
			if !errors.Is(err, credential.ErrUpstream) {
				t.Errorf("%s: %s = %v, want ErrUpstream", name, what, err)
				continue
			}
			if text := err.Error(); strings.Contains(text, socket) || strings.Contains(text, filepath.Dir(socket)) ||
				!strings.Contains(text, `"host"`) {
				t.Errorf("%s: %s error %q names the socket or not the agent", name, what, text)
			}
		}
		if !maps.EqualFunc(state, before, bytes.Equal) {
			t.Errorf("%s: the state changed to %q", name, state)
		}
	}
}

// TestSSHAgentContextDeadline checks that an agent that accepts and never
// answers does not hold Keys or Sign past the context's deadline, and that a
// cancelled context ends the exchange too.
func TestSSHAgentContextDeadline(t *testing.T) {
	server := newSSHAgentTestServer(t, true)
	tree := sshAgentTestTree(sshAgentTestDecl{name: "host", socket: server.path, tenants: []string{signingTestTenant}})
	s := sshAgentTestSupport(tree, signingTestTenant)
	const deadline = 200 * time.Millisecond
	limit := coretest.DeclaredAgainst(t, deadline, 5*time.Second, sshAgentTimeout)

	calls := map[string]func(ctx context.Context) error{
		"Keys": func(ctx context.Context) error {
			_, err := sshAgentSigner{}.Keys(ctx, s, sshAgentTestFields("host"))
			return err
		},
		"Sign": func(ctx context.Context) error {
			_, err := sshAgentSigner{}.Sign(ctx, s, sshAgentTestFields("host"), credential.SignRequest{Key: []byte("k"), Data: []byte("d")})
			return err
		},
	}
	for name, call := range calls {
		for _, mode := range []struct {
			what  string
			start func() (context.Context, context.CancelFunc)
			cause error
		}{
			{"deadline", func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(t.Context(), deadline)
			}, context.DeadlineExceeded},
			{"cancel", func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(t.Context())
				time.AfterFunc(deadline, cancel)
				return ctx, cancel
			}, context.Canceled},
		} {
			ctx, cancel := mode.start()
			done := make(chan error, 1)
			go func() { done <- call(ctx) }()
			select {
			case err := <-done:
				if !errors.Is(err, credential.ErrUpstream) || !errors.Is(err, mode.cause) {
					t.Errorf("%s on %s: %v, want ErrUpstream wrapping %v", name, mode.what, err, mode.cause)
				}
			case <-time.After(limit):
				t.Errorf("%s on %s did not return within %v", name, mode.what, limit)
			}
			cancel()
		}
	}
	if n := server.count(); n == 0 {
		t.Error("the silent listener accepted nothing, so no exchange was held")
	}
}

// TestSSHAgentUnknownFlags checks that Sign refuses flags other than none,
// SHA-256 and SHA-512 before connecting.
func TestSSHAgentUnknownFlags(t *testing.T) {
	server := newSSHAgentTestServer(t, false)
	tree := sshAgentTestTree(sshAgentTestDecl{name: "host", socket: server.path, tenants: []string{signingTestTenant}})
	s := sshAgentTestSupport(tree, signingTestTenant)
	for _, flags := range []uint32{1, 3, 6, 8, 16, 1 << 31} {
		_, err := sshAgentSigner{}.Sign(t.Context(), s, sshAgentTestFields("host"), credential.SignRequest{Key: []byte("k"), Data: []byte("d"), Flags: flags})
		if err == nil || signingWrapsSentinel(err) {
			t.Errorf("Sign with flags %#x = %v, want an error that wraps no sentinel", flags, err)
		}
	}
	if n := server.count(); n != 0 {
		t.Errorf("the listener accepted %d connections, want none", n)
	}
}

// sshAgentManagerFixture is a test manager with the real ssh-agent signer, the
// ssh-agent kind declared, its configuration pointing at a test agent, an
// audit sink and a metric reader, and an ssh-agent credential c1 used by
// signingTestHolder under the alias "git".
type sshAgentManagerFixture struct {
	*signingFixture
	host   *sshAgentTestHost
	sink   *auditSink
	reader *sdkmetric.ManualReader
}

func newSSHAgentManagerFixture(t *testing.T, e engine) *sshAgentManagerFixture {
	t.Helper()
	host := newSSHAgentTestHost(t)
	sink := &auditSink{}
	tm := newTestManager(t, e,
		withConfig(config{kinds: map[string]kindConfig{kindSSHAgent: {tree: host.tree}}}),
		withRealConstructors("newSSHAgentSigner"),
		withKinds(core.Resource[credential.Kind]{
			Module: testKindsModule,
			Value:  credential.Kind{Name: kindSSHAgent, Form: credential.FormSigning, FreeForm: true},
		}),
		withAudit(sink),
	)
	logs := &signingLogBuffer{}
	tm.m.logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	reader, meter := readerFor(t)
	inst, err := newInstruments(meter)
	if err != nil {
		t.Fatalf("building the instruments: %v", err)
	}
	tm.m.inst = inst
	f := &sshAgentManagerFixture{
		signingFixture: &signingFixture{tm: tm, ctx: tm.enter(t, signingTestTenant), logs: logs},
		host:           host,
		sink:           sink,
		reader:         reader,
	}
	fields, err := encodeObject("fields", sshAgentTestFields("host"))
	if err != nil {
		t.Fatalf("encoding fields: %v", err)
	}
	f.seedCredential(t, signingTestTenant, "c1", kindSSHAgent, credential.FormSigning, func(row *credentialRow) {
		row.Fields = fields
	})
	f.seedUse(t, signingTestTenant, "git", "c1", nil)
	return f
}

// TestSSHAgentSignThroughManager checks a signature through the manager's
// Sign with the real ssh-agent signer: it is counted and audited once, and
// after the tenant leaves the agent's tenants the next Sign answers
// ErrUnavailable and the registry reports the credential provider-missing.
func TestSSHAgentSignThroughManager(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSSHAgentManagerFixture(t, e)
		public := sshAgentTestLoad(t, f.host.agent, "ed25519")
		req := credential.SignRequest{Key: public.Marshal(), Data: []byte("payload")}

		out, err := f.tm.m.Sign(f.ctx, signingTestHolder, "git", req)
		if err != nil {
			t.Fatalf("Sign: %v", err)
		}
		sshKeyTestVerify(t, public, req.Data, out)
		if got, want := signingCounted(t, f.reader), map[string]int64{"ssh-agent/ok": 1}; !maps.Equal(got, want) {
			t.Errorf("credential.signatures = %v, want %v", got, want)
		}
		rows := f.sink.forAction(auditSignatureMade)
		if len(rows) != 1 || rows[0].Outcome != audit.OutcomeSuccess ||
			!maps.Equal(rows[0].Detail, signingAuditDetail(ssh.FingerprintSHA256(public), signingOutcomeOK)) {
			t.Fatalf("audit rows = %+v, want one successful row for c1", rows)
		}

		f.host.setTenants("other")
		_, err = f.tm.m.Sign(f.ctx, signingTestHolder, "git", req)
		if !errors.Is(err, credential.ErrUnavailable) || !strings.Contains(err.Error(), string(credential.ReasonProviderMissing)) {
			t.Errorf("Sign after revocation = %v, want ErrUnavailable with provider-missing", err)
		}
		var row credentialRow
		if err := f.tm.database.session(t).Where("id = ?", "c1").Take(&row).Error; err != nil {
			t.Fatalf("reading c1: %v", err)
		}
		if got := f.tm.m.kinds.unavailable(f.ctx, row); got != credential.UnavailableProviderMissing {
			t.Errorf("unavailable after revocation = %q, want %q", got, credential.UnavailableProviderMissing)
		}
		if calls := f.host.agent.Requests(); len(calls) != 1 {
			t.Errorf("the agent received %d signing requests, want only the first", len(calls))
		}
		if got := f.sink.forAction(auditSignatureMade); len(got) != 2 || got[1].Detail["result"] != signingOutcomeUnavailable {
			t.Errorf("audit rows after revocation = %+v, want a second row with result unavailable", got)
		}
	})
}

// TestSSHAgentNeverLeaksKey checks that no part of the private keys the agent
// holds reaches an error, the manager's log, an audit row or a returned value,
// on success and on each kind of failure.
func TestSSHAgentNeverLeaksKey(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSSHAgentManagerFixture(t, e)
		set := sshKeyTestKeys(t)
		var publics []ssh.PublicKey
		for _, name := range []string{"ed25519", "rsa", "ecdsa"} {
			publics = append(publics, sshAgentTestLoad(t, f.host.agent, name))
		}
		var returned [][]byte
		var errs []error
		keys, err := f.tm.m.Keys(f.ctx, signingTestHolder, "git")
		errs = append(errs, err)
		for _, k := range keys {
			returned = append(returned, k.Blob, []byte(k.Comment))
		}
		for _, public := range publics {
			out, signErr := f.tm.m.Sign(f.ctx, signingTestHolder, "git", credential.SignRequest{Key: public.Marshal(), Data: []byte("d")})
			returned = append(returned, out)
			errs = append(errs, signErr)
		}
		_, err = f.tm.m.Sign(f.ctx, signingTestHolder, "git", credential.SignRequest{Key: set.other.Marshal(), Data: []byte("d")})
		errs = append(errs, err)
		_, err = f.tm.m.Sign(f.ctx, signingTestHolder, "git", credential.SignRequest{Key: publics[0].Marshal(), Flags: 8})
		errs = append(errs, err)
		agents, _ := f.host.tree["agents"].(map[string]any)
		entry, _ := agents["host"].(map[string]any)
		entry["socket"] = filepath.Join(sshAgentTestDir(t), "missing.sock")
		_, err = f.tm.m.Sign(f.ctx, signingTestHolder, "git", credential.SignRequest{Key: publics[0].Marshal(), Data: []byte("d")})
		errs = append(errs, err)

		failures := 0
		for _, err := range errs {
			if err != nil {
				failures++
				set.checkNoLeak(t, "the error", []byte(err.Error()))
			}
		}
		if failures != 3 {
			t.Errorf("%d calls failed, want the unknown key, the flags and the missing socket: %v", failures, errs)
		}
		for _, b := range returned {
			set.checkNoLeak(t, "a returned value", b)
		}
		set.checkNoLeak(t, "the manager's log", []byte(f.logs.String()))
		for _, row := range f.sink.taken() {
			set.checkNoLeak(t, "an audit row", fmt.Appendf(nil, "%+v", row))
		}
	})
}
