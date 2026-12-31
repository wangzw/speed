package manager

import (
	"slices"
	"testing"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
)

// builtinKindsModule is the module the built-in kinds are declared under in
// these cases.
const builtinKindsModule = "credential.manager"

// builtinKindResources declares the built-in kinds as the module's descriptor
// would.
func builtinKindResources() []core.Resource[credential.Kind] {
	return declare(builtinKindsModule, builtinKinds()...)
}

func TestBuiltinKindsFields(t *testing.T) {
	tests := []struct {
		name string
		want credential.Kind
	}{
		{"static", credential.Kind{Name: "static", Form: credential.FormValue, FreeForm: true}},
		{"oauth", credential.Kind{
			Name: "oauth", Form: credential.FormValue, Auth: true,
			Outputs: []string{"access_token", "token_type"},
		}},
		{"directory", credential.Kind{Name: "directory", Form: credential.FormDirectory}},
		{"ssh-key", credential.Kind{
			Name: "ssh-key", Form: credential.FormSigning,
			Inputs: []string{"private_key"}, OptionalInputs: []string{"passphrase"},
		}},
		{"ssh-agent", credential.Kind{
			Name: "ssh-agent", Form: credential.FormSigning,
			Inputs: []string{"agent"}, OptionalInputs: []string{"fingerprints"},
		}},
	}
	got := builtinKinds()
	if len(got) != len(tests) {
		t.Fatalf("builtinKinds() has %d kinds, want %d", len(got), len(tests))
	}
	names := make(map[string]bool, len(got))
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k := got[i]
			if k.Name != tt.want.Name {
				t.Fatalf("Name = %q, want %q", k.Name, tt.want.Name)
			}
			if k.Form != tt.want.Form {
				t.Errorf("Form = %q, want %q", k.Form, tt.want.Form)
			}
			if k.Auth != tt.want.Auth {
				t.Errorf("Auth = %v, want %v", k.Auth, tt.want.Auth)
			}
			if k.FreeForm != tt.want.FreeForm {
				t.Errorf("FreeForm = %v, want %v", k.FreeForm, tt.want.FreeForm)
			}
			if !slices.Equal(k.Inputs, tt.want.Inputs) {
				t.Errorf("Inputs = %v, want %v", k.Inputs, tt.want.Inputs)
			}
			if !slices.Equal(k.OptionalInputs, tt.want.OptionalInputs) {
				t.Errorf("OptionalInputs = %v, want %v", k.OptionalInputs, tt.want.OptionalInputs)
			}
			if !slices.Equal(k.Outputs, tt.want.Outputs) {
				t.Errorf("Outputs = %v, want %v", k.Outputs, tt.want.Outputs)
			}
		})
		if names[tt.name] {
			t.Errorf("the name %q is declared twice", tt.name)
		}
		names[tt.name] = true
	}
}

func TestBuiltinKindsCarryNoImplementation(t *testing.T) {
	for _, k := range builtinKinds() {
		if k.Renewer != nil {
			t.Errorf("%s declares a Renewer", k.Name)
		}
		if k.Dir != nil {
			t.Errorf("%s declares a Dir", k.Name)
		}
		if k.Signer != nil {
			t.Errorf("%s declares a Signer", k.Name)
		}
	}
}

func TestBuiltinKindsBindAtLookup(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		declared := slices.Concat(
			builtinKindResources(),
			[]core.Resource[credential.Kind]{
				renewerResource("rk", newSharedRenewer()),
				dirResource("dk", newTestDirKind()),
				signerResource("sk", newTestSigner()),
			},
		)
		tm := newTestManager(t, e, withKinds(enabledKinds(declared, func(string) bool { return false })...))

		oauth, ok := tm.m.kinds.lookup("oauth")
		if !ok {
			t.Fatal("oauth is not in the registry")
		}
		if oauth.Renewer != credential.Renewer(tm.oauth) {
			t.Errorf("oauth.Renewer = %v, want the manager's oauth renewer", oauth.Renewer)
		}
		key, ok := tm.m.kinds.lookup("ssh-key")
		if !ok {
			t.Fatal("ssh-key is not in the registry")
		}
		if key.Signer != credential.Signer(tm.sshKey) {
			t.Errorf("ssh-key.Signer = %v, want the manager's ssh-key signer", key.Signer)
		}
		agent, ok := tm.m.kinds.lookup("ssh-agent")
		if !ok {
			t.Fatal("ssh-agent is not in the registry")
		}
		if agent.Signer != credential.Signer(tm.sshAgent) {
			t.Errorf("ssh-agent.Signer = %v, want the manager's ssh-agent signer", agent.Signer)
		}

		for _, name := range []string{"static", "directory"} {
			k, ok := tm.m.kinds.lookup(name)
			if !ok {
				t.Fatalf("%s is not in the registry", name)
			}
			if k.Renewer != nil || k.Dir != nil || k.Signer != nil {
				t.Errorf("%s gained an implementation: %+v", name, k)
			}
		}

		listed := make([]string, 0, 8)
		for _, k := range tm.m.kinds.list() {
			listed = append(listed, k.Name)
		}
		want := []string{"directory", "dk", "oauth", "rk", "sk", "ssh-agent", "ssh-key", "static"}
		if !slices.Equal(listed, want) {
			t.Errorf("list names = %v, want %v", listed, want)
		}
	})
}
