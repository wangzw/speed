package manager

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
)

// namedRenewer and namedSigner are told apart by identity.
type namedRenewer struct {
	credential.Renewer
	id string
}

type namedSigner struct {
	credential.Signer
	id string
}

// availSigner answers Available as scripted and records what it was given.
type availSigner struct {
	credential.Signer
	reason credential.Reason
	usable bool

	calls   int
	support credential.Support
	state   map[string][]byte
}

func (s *availSigner) Available(_ context.Context, sup credential.Support, state map[string][]byte) (credential.Reason, bool) {
	s.calls++
	s.support = sup
	s.state = state
	return s.reason, s.usable
}

func declare(module string, kinds ...credential.Kind) []core.Resource[credential.Kind] {
	out := make([]core.Resource[credential.Kind], 0, len(kinds))
	for _, k := range kinds {
		out = append(out, core.Resource[credential.Kind]{Module: module, Value: k})
	}
	return out
}

// kindsTestManager builds a manager over the declared kinds without a database.
func kindsTestManager(t *testing.T, d deps) *manager {
	t.Helper()
	d.Dialect = db.SQLite
	d.BlindIndex = testBlindIndex
	m, err := newManager(d)
	if err != nil {
		t.Fatalf("newManager: %v", err)
	}
	return m
}

func registryOf(t *testing.T, m *manager) *kindRegistry {
	t.Helper()
	reg, ok := m.kinds.(*kindRegistry)
	if !ok {
		t.Fatalf("the registry is a %T, want *kindRegistry", m.kinds)
	}
	return reg
}

func TestEnabledKinds(t *testing.T) {
	declared := slices.Concat(
		declare("alpha", credential.Kind{Name: "a1"}, credential.Kind{Name: "a2"}),
		declare("beta", credential.Kind{Name: "b1"}),
		declare("gamma", credential.Kind{Name: "g1"}),
	)
	got := enabledKinds(declared, func(module string) bool { return module == "beta" })
	var names []string
	for _, d := range got {
		names = append(names, d.Module+"/"+d.Value.Name)
	}
	if want := []string{"alpha/a1", "alpha/a2", "gamma/g1"}; !slices.Equal(names, want) {
		t.Errorf("enabledKinds kept %v, want %v", names, want)
	}
	if all := enabledKinds(declared, func(string) bool { return false }); len(all) != len(declared) {
		t.Errorf("with nothing disabled enabledKinds kept %d of %d", len(all), len(declared))
	}
	if none := enabledKinds(nil, func(string) bool { return true }); len(none) != 0 {
		t.Errorf("enabledKinds of nothing = %v", none)
	}
}

func TestKindRegistryList(t *testing.T) {
	m := kindsTestManager(t, deps{Kinds: slices.Concat(
		declare("beta", credential.Kind{Name: "zeta"}, credential.Kind{Name: "alpha"}),
		declare("gamma", credential.Kind{Name: "mid"}),
	)})
	var names []string
	for _, k := range m.kinds.list() {
		names = append(names, k.Name)
	}
	if want := []string{"alpha", "mid", "zeta"}; !slices.Equal(names, want) {
		t.Errorf("list = %v, want %v ordered by name", names, want)
	}
	if k, ok := m.kinds.lookup("mid"); !ok || k.Name != "mid" {
		t.Errorf("lookup(mid) = %+v, %v", k, ok)
	}
	if k, ok := m.kinds.lookup("nope"); ok {
		t.Errorf("lookup of an unknown name = %+v, true", k)
	}
	empty := kindsTestManager(t, deps{})
	if got := empty.kinds.list(); len(got) != 0 {
		t.Errorf("list of an empty registry = %v", got)
	}
}

func TestKindRegistryBindsBuiltinsAtCallTime(t *testing.T) {
	own := &namedRenewer{id: "own"}
	m := kindsTestManager(t, deps{Kinds: slices.Concat(
		declare("module-a", credential.Kind{Name: "oauth", Form: credential.FormValue}),
		declare("module-b", credential.Kind{Name: "ssh-key", Form: credential.FormSigning},
			credential.Kind{Name: "ssh-agent", Form: credential.FormSigning}),
		declare("module-c", credential.Kind{Name: "static", Renewer: own}),
	)})
	renewer := &namedRenewer{id: "oauth"}
	sshKey := &namedSigner{id: "ssh-key"}
	sshAgent := &namedSigner{id: "ssh-agent"}
	m.oauth, m.sshKey, m.sshAgent = renewer, sshKey, sshAgent

	oauth, _ := m.kinds.lookup("oauth")
	key, _ := m.kinds.lookup("ssh-key")
	agent, _ := m.kinds.lookup("ssh-agent")
	if oauth.Renewer != credential.Renewer(renewer) {
		t.Errorf("oauth.Renewer = %v, want the manager's oauth renewer", oauth.Renewer)
	}
	if key.Signer != credential.Signer(sshKey) {
		t.Errorf("ssh-key.Signer = %v, want the manager's ssh-key signer", key.Signer)
	}
	if agent.Signer != credential.Signer(sshAgent) {
		t.Errorf("ssh-agent.Signer = %v, want the manager's ssh-agent signer", agent.Signer)
	}
	if static, _ := m.kinds.lookup("static"); static.Renewer != credential.Renewer(own) {
		t.Errorf("a kind that is not built in lost its own renewer: %v", static.Renewer)
	}

	for _, k := range m.kinds.list() {
		switch k.Name {
		case "oauth":
			if k.Renewer != credential.Renewer(renewer) {
				t.Errorf("list: oauth.Renewer = %v", k.Renewer)
			}
		case "ssh-key":
			if k.Signer != credential.Signer(sshKey) {
				t.Errorf("list: ssh-key.Signer = %v", k.Signer)
			}
		case "ssh-agent":
			if k.Signer != credential.Signer(sshAgent) {
				t.Errorf("list: ssh-agent.Signer = %v", k.Signer)
			}
		}
	}

	// A swap after construction takes effect on the next call.
	later := &namedRenewer{id: "later"}
	m.oauth = later
	if again, _ := m.kinds.lookup("oauth"); again.Renewer != credential.Renewer(later) {
		t.Errorf("oauth.Renewer after a swap = %v, want the new one", again.Renewer)
	}

	// A built-in name that nobody declared is not made up.
	bare := kindsTestManager(t, deps{})
	if k, ok := bare.kinds.lookup("oauth"); ok {
		t.Errorf("lookup(oauth) with no declaration = %+v, true", k)
	}
}

func signingRow(t *testing.T, fields map[string][]byte) credentialRow {
	t.Helper()
	text, err := encodeObject("fields", fields)
	if err != nil {
		t.Fatalf("encoding fields: %v", err)
	}
	return credentialRow{TenantID: "acme", ID: "c1", Kind: "signer", Form: string(credential.FormSigning), Fields: text}
}

func TestUnavailable(t *testing.T) {
	signer := &availSigner{usable: true}
	m := kindsTestManager(t, deps{
		Kinds: slices.Concat(
			declare("mod", credential.Kind{Name: "value", Form: credential.FormValue}),
			declare("mod", credential.Kind{Name: "signer", Form: credential.FormSigning, Signer: signer}),
		),
		Config: config{providers: map[string]provider{"github": {name: "github"}}},
	})
	valueRow := func(edit func(*credentialRow)) credentialRow {
		r := credentialRow{TenantID: "acme", ID: "c1", Kind: "value", Form: string(credential.FormValue)}
		if edit != nil {
			edit(&r)
		}
		return r
	}
	cases := []struct {
		name string
		row  credentialRow
		want credential.Unavailable
	}{
		{"available", valueRow(nil), ""},
		{"disabled", valueRow(func(r *credentialRow) { r.Disabled = true }), credential.UnavailableDisabled},
		{"account disabled", valueRow(func(r *credentialRow) { r.AccountDisabled = true }), credential.UnavailableAccountDisabled},
		{"membership suspended", valueRow(func(r *credentialRow) { r.MembershipSuspended = true }), credential.UnavailableMembershipSuspended},
		{"kind missing", valueRow(func(r *credentialRow) { r.Kind = "gone" }), credential.UnavailableKindMissing},
		{"provider missing", valueRow(func(r *credentialRow) { r.Provider = "gitlab" }), credential.UnavailableProviderMissing},
		{"provider configured", valueRow(func(r *credentialRow) { r.Provider = "github" }), ""},
		{"disabled before account disabled", valueRow(func(r *credentialRow) {
			r.Disabled, r.AccountDisabled, r.MembershipSuspended = true, true, true
		}), credential.UnavailableDisabled},
		{"account disabled before suspended", valueRow(func(r *credentialRow) {
			r.AccountDisabled, r.MembershipSuspended, r.Kind = true, true, "gone"
		}), credential.UnavailableAccountDisabled},
		{"suspended before kind missing", valueRow(func(r *credentialRow) {
			r.MembershipSuspended, r.Kind = true, "gone"
		}), credential.UnavailableMembershipSuspended},
		{"kind missing before provider missing", valueRow(func(r *credentialRow) {
			r.Kind, r.Provider = "gone", "gitlab"
		}), credential.UnavailableKindMissing},
	}
	for _, c := range cases {
		if got := m.kinds.unavailable(context.Background(), c.row); got != c.want {
			t.Errorf("%s: unavailable = %q, want %q", c.name, got, c.want)
		}
	}

	t.Run("signing credential asks the signer", func(t *testing.T) {
		row := signingRow(t, map[string][]byte{"private-key": []byte("k")})
		row.Provider = "github"

		signer.usable, signer.calls = true, 0
		if got := m.kinds.unavailable(context.Background(), row); got != "" {
			t.Errorf("a signer that can sign: unavailable = %q, want none", got)
		}
		if signer.calls != 1 || string(signer.state["private-key"]) != "k" {
			t.Errorf("Available was called %d times with state %v, want once with the decoded fields", signer.calls, signer.state)
		}
		if signer.support.Tenant != "acme" {
			t.Errorf("Available got Support.Tenant %q, want acme", signer.support.Tenant)
		}

		signer.usable = false
		if got := m.kinds.unavailable(context.Background(), row); got != credential.UnavailableProviderMissing {
			t.Errorf("a signer that cannot sign: unavailable = %q, want provider-missing", got)
		}
	})

	t.Run("a disabled signing credential does not reach the signer", func(t *testing.T) {
		row := signingRow(t, nil)
		row.Disabled = true
		signer.calls = 0
		if got := m.kinds.unavailable(context.Background(), row); got != credential.UnavailableDisabled {
			t.Errorf("unavailable = %q, want disabled", got)
		}
		if signer.calls != 0 {
			t.Errorf("Available was called %d times for a disabled credential", signer.calls)
		}
	})

	t.Run("fields that do not decode", func(t *testing.T) {
		var logs bytes.Buffer
		broken := kindsTestManager(t, deps{
			Logger: slog.New(slog.NewTextHandler(&logs, nil)),
			Kinds:  declare("mod", credential.Kind{Name: "signer", Form: credential.FormSigning, Signer: signer}),
		})
		row := credentialRow{TenantID: "acme", ID: "c-broken", Kind: "signer", Fields: `{"private-key": "secret-not-base64"`}
		signer.calls = 0
		if got := broken.kinds.unavailable(context.Background(), row); got != credential.UnavailableProviderMissing {
			t.Errorf("unavailable = %q, want provider-missing", got)
		}
		line := logs.String()
		if !strings.Contains(line, "level=ERROR") || !strings.Contains(line, "credential_id=c-broken") {
			t.Errorf("the log %q has no Error line carrying credential_id", line)
		}
		if strings.Contains(line, "secret-not-base64") {
			t.Errorf("the log %q carries the stored text", line)
		}
		if signer.calls != 0 {
			t.Errorf("Available was called %d times for fields that do not decode", signer.calls)
		}
	})
}

func TestSupport(t *testing.T) {
	clk := clocktest.New(time.Unix(1_700_000_000, 0))
	tree := map[string]any{
		"image": "tool:1",
		"agents": map[string]any{
			"work": map[string]any{
				"socket":  "/run/work.sock",
				"tenants": []any{"acme", "globex"},
				"mixed":   []any{"acme", 7},
				"typed":   []string{"x", "y"},
				"limit":   5,
			},
		},
	}
	m := kindsTestManager(t, deps{
		Clock:  clk,
		Kinds:  declare("mod", credential.Kind{Name: "ssh-agent"}),
		Config: config{providers: map[string]provider{"github": {name: "github"}}, kinds: map[string]kindConfig{"ssh-agent": {tree: tree}}},
	})
	reg := registryOf(t, m)
	public := &http.Client{Timeout: time.Second}
	github := &http.Client{Timeout: 2 * time.Second}
	reg.public = public
	reg.providers = map[string]*http.Client{"github": github}

	s := m.kinds.support(context.Background(), "ssh-agent", "acme", "")
	if s.Tenant != "acme" {
		t.Errorf("Tenant = %q, want acme", s.Tenant)
	}
	if got, want := s.Now(), clk.Now(); !got.Equal(want) {
		t.Errorf("Now = %v, want the manager clock's %v", got, want)
	}
	clk.Advance(time.Minute)
	if got, want := s.Now(), clk.Now(); !got.Equal(want) {
		t.Errorf("Now after an advance = %v, want %v", got, want)
	}

	t.Run("client", func(t *testing.T) {
		if got := m.kinds.support(context.Background(), "ssh-agent", "acme", "").HTTP; got != public {
			t.Errorf("with no provider HTTP = %p, want the public-only client", got)
		}
		if got := m.kinds.support(context.Background(), "ssh-agent", "acme", "github").HTTP; got != github {
			t.Errorf("with a configured provider HTTP = %p, want the provider's client", got)
		}
		got := m.kinds.support(context.Background(), "ssh-agent", "acme", "gitlab").HTTP
		if got == nil || got == public || got == github {
			t.Fatalf("with an unconfigured provider HTTP = %p, want a client of its own", got)
		}
		if _, err := got.Get("http://127.0.0.1:1/"); err == nil || !strings.Contains(err.Error(), "not configured") {
			t.Errorf("a request through the unconfigured provider's client = %v, want a failure saying so", err)
		}
	})

	t.Run("Config", func(t *testing.T) {
		cases := []struct {
			key  string
			want string
			ok   bool
		}{
			{"image", "tool:1", true},
			{"agents.work.socket", "/run/work.sock", true},
			{"agents.work.limit", "", false},
			{"agents.work.tenants", "", false},
			{"agents.work", "", false},
			{"agents.work.socket.deeper", "", false},
			{"agents.other.socket", "", false},
			{"absent", "", false},
			{"", "", false},
		}
		for _, c := range cases {
			got, ok := s.Config(c.key)
			if got != c.want || ok != c.ok {
				t.Errorf("Config(%q) = %q, %v; want %q, %v", c.key, got, ok, c.want, c.ok)
			}
		}
	})

	t.Run("ConfigList", func(t *testing.T) {
		cases := []struct {
			name string
			key  string
			want []string
			ok   bool
		}{
			{"decoded list of strings", "agents.work.tenants", []string{"acme", "globex"}, true},
			{"typed list of strings", "agents.work.typed", []string{"x", "y"}, true},
			{"list with a non-string element", "agents.work.mixed", nil, false},
			{"a string is not a list", "agents.work.socket", nil, false},
			{"a number is not a list", "agents.work.limit", nil, false},
			{"a map is not a list", "agents.work", nil, false},
			{"absent", "agents.work.nothing", nil, false},
			{"empty key", "", nil, false},
		}
		for _, c := range cases {
			got, ok := s.ConfigList(c.key)
			if !slices.Equal(got, c.want) || ok != c.ok {
				t.Errorf("%s: ConfigList(%q) = %v, %v; want %v, %v", c.name, c.key, got, ok, c.want, c.ok)
			}
		}
	})

	t.Run("a kind without configuration", func(t *testing.T) {
		bare := m.kinds.support(context.Background(), "other", "acme", "")
		if v, ok := bare.Config("image"); ok {
			t.Errorf("Config on a kind without configuration = %q, true", v)
		}
		if v, ok := bare.ConfigList("tenants"); ok {
			t.Errorf("ConfigList on a kind without configuration = %v, true", v)
		}
	})

	t.Run("Log is the manager's kind logger", func(t *testing.T) {
		if m.kinds.support(context.Background(), "ssh-agent", "acme", "").Log != nil {
			t.Error("Log is set although the manager has no kind logger")
		}
		withLog := kindsTestManager(t, deps{Log: stubKindLog{}})
		if got := withLog.kinds.support(context.Background(), "x", "acme", "").Log; got != withLog.kindLog {
			t.Errorf("Log = %v, want the manager's kind logger", got)
		}
	})
}

func TestProviderClient(t *testing.T) {
	m := kindsTestManager(t, deps{
		Config: config{providers: map[string]provider{"github": {name: "github"}, "bare": {name: "bare"}}},
	})
	reg := registryOf(t, m)
	public := &http.Client{Timeout: time.Second}
	github := &http.Client{Timeout: 2 * time.Second}
	reg.public = public
	reg.providers = map[string]*http.Client{"github": github}

	if got := m.kinds.providerClient(""); got != public {
		t.Errorf("providerClient(\"\") = %p, want the public-only client", got)
	}
	if got := m.kinds.providerClient("github"); got != github {
		t.Errorf("providerClient(github) = %p, want the provider's client", got)
	}

	cases := []struct {
		name     string
		provider string
		message  string
	}{
		{"not in the configuration", "gitlab", "not configured"},
		{"configured but given no client", "bare", "no outbound client"},
	}
	for _, c := range cases {
		client := m.kinds.providerClient(c.provider)
		if client == nil {
			t.Fatalf("%s: providerClient returned nil", c.name)
		}
		resp, err := client.Get("http://127.0.0.1:1/")
		if err == nil {
			_ = resp.Body.Close()
			t.Fatalf("%s: a request through the client succeeded", c.name)
		}
		if !strings.Contains(err.Error(), c.message) {
			t.Errorf("%s: the request failed with %q, want it to say %q", c.name, err, c.message)
		}
	}

	if fresh := kindsTestManager(t, deps{}); fresh.kinds.providerClient("") == nil || fresh.kinds.providerClient("x") == nil {
		t.Error("providerClient returned nil on a freshly built registry")
	}
}
