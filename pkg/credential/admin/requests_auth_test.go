package admin

import (
	"net/http"
	"testing"
)

// TestBeginRequestFormat checks that a begin body with an empty provider or flow, a flow other than code or device, no name for a new credential, a stray member or a malformed shape is the invalid 400 before any read, audit row or call to the authorizer, and that a re-authorization needs no name.
func TestBeginRequestFormat(t *testing.T) {
	cases := map[string]any{
		"a malformed body":           `{"provider":`,
		"a stray member":             map[string]any{"provider": "github", "flow": "code", "name": "n", "unattended": true},
		"scopes of the wrong shape":  `{"provider":"github","flow":"code","name":"n","scopes":"repo"}`,
		"no provider":                map[string]any{"flow": "code", "name": "n"},
		"a blank provider":           map[string]any{"provider": " ", "flow": "code", "name": "n"},
		"no flow":                    map[string]any{"provider": "github", "name": "n"},
		"a flow that is not offered": map[string]any{"provider": "github", "flow": "implicit", "name": "n"},
		"no name for a new one":      map[string]any{"provider": "github", "flow": "device"},
		"a blank name for a new one": map[string]any{"provider": "github", "flow": "device", "name": "  "},
	}
	for _, fx := range groupFixtures {
		for name, body := range cases {
			t.Run(fx.name+" "+name, func(t *testing.T) {
				r := newAuthRig(t)
				w := r.call(r.as(), http.MethodPost, authBase(fx), body)
				if w.Code != http.StatusBadRequest || problemType(t, w) != typePrefix+invalidCode {
					t.Fatalf("answered %d %s, want the invalid 400", w.Code, w.Body.String())
				}
				if rows := r.audit.entries(); len(rows) != 0 {
					t.Errorf("audit rows = %+v, want none", rows)
				}
				if ops, reads := r.auth.ops(), r.credentials.recorded(); len(ops) != 0 || len(reads) != 0 {
					t.Errorf("the authorizer saw %v and the credentials %+v, want neither", ops, reads)
				}
			})
		}
	}

	for name, body := range map[string]authBeginBody{
		"a new credential of the code flow":   {provider: "github", flow: "code", name: "n"},
		"a new credential of the device flow": {provider: "github", flow: "device", name: "n"},
		"a re-authorization without a name":   {provider: "github", flow: "code", credential: "c1"},
	} {
		if err := body.check(); err != nil {
			t.Errorf("%s was refused: %v", name, err)
		}
	}
}
