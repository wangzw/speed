package delivery

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
)

// TestNeedsConverge checks each of the four conditions that call for a
// convergence, alone and through converge, and that none holds for a row that
// is current.
func TestNeedsConverge(t *testing.T) {
	now := testEpoch
	const digest = "cfg"
	current := func() planRow {
		return planRow{Converged: new(int64(4)), ConvergeAt: new(now.Add(time.Minute).UnixMilli()), ConfigDigest: digest}
	}
	cases := []struct {
		name string
		edit func(*planRow)
		want bool
	}{
		{"current", func(*planRow) {}, false},
		{"no expiry", func(r *planRow) { r.ConvergeAt = nil }, false},
		{"sequence differs", func(r *planRow) { r.Converged = new(int64(3)) }, true},
		{"converged empty", func(r *planRow) { r.Converged = nil }, true},
		{"expiry reached", func(r *planRow) { r.ConvergeAt = new(now.UnixMilli()) }, true},
		{"expiry passed", func(r *planRow) { r.ConvergeAt = new(now.Add(-time.Second).UnixMilli()) }, true},
		{"rewrite", func(r *planRow) { r.Rewrite = true }, true},
		{"config differs", func(r *planRow) { r.ConfigDigest = "other" }, true},
	}
	for _, tc := range cases {
		row := current()
		tc.edit(&row)
		if got := needsConvergence(row, 4, now, digest); got != tc.want {
			t.Errorf("%s: needsConvergence = %v, want %v", tc.name, got, tc.want)
		}
	}

	forEachEngine(t, func(t *testing.T, e engine) {
		through := []struct {
			name   string
			edit   func(*planRow)
			change func(f *convergeFixture)
		}{
			{"sequence differs", nil, func(f *convergeFixture) { f.td.uses.setSequence(5) }},
			{"converged empty", func(r *planRow) { r.Converged = nil }, nil},
			{"expiry passed on the clock", nil, func(f *convergeFixture) { f.td.manual.Advance(time.Minute) }},
			{"rewrite", func(r *planRow) { r.Rewrite = true }, nil},
			{"config differs", nil, func(f *convergeFixture) { f.td.tunables.HelperRetry = time.Hour }},
		}
		for _, tc := range through {
			t.Run(tc.name, func(t *testing.T) {
				f := newConvergeFixture(t, e)
				f.td.uses.setSequence(4)
				f.setValue("gh", map[string]string{"token": "t"}, 1, nil)
				digest, err := f.td.d.configDigest(f.ctx)
				if err != nil {
					t.Fatal(err)
				}
				f.seedPlan(t, filePlan("/f", "${gh.token}", 0), nil, func(r *planRow) {
					r.Converged, r.ConfigDigest = new(int64(4)), digest
					r.ConvergeAt = new(testEpoch.Add(time.Minute).UnixMilli())
					if tc.edit != nil {
						tc.edit(r)
					}
				})
				if tc.change == nil {
					if err := f.converge(false); err != nil {
						t.Fatalf("converge = %v", err)
					}
				} else {
					if err := f.converge(false); err != nil || f.td.leases.acquireCalls.count() != 0 {
						t.Fatalf("converge before the change = %v with %d acquires, want nil and none",
							err, f.td.leases.acquireCalls.count())
					}
					tc.change(f)
					if err := f.converge(false); err != nil {
						t.Fatalf("converge = %v", err)
					}
				}
				if n := f.td.leases.acquireCalls.count(); n != 1 {
					t.Errorf("the lease was taken %d times, want once", n)
				}
			})
		}
	})
}

// TestConfigDigest checks that the configuration digest changes with the
// kinds, the providers, any helper program's digest and helper-retry, and
// depends on no ordering.
func TestConfigDigest(t *testing.T) {
	type input struct {
		kinds     []string
		providers []string
		helpers   map[string]string
		retry     time.Duration
	}
	base := input{
		kinds:     []string{"github-token", "aws-keys"},
		providers: []string{"github", "google"},
		helpers:   map[string]string{"amd64": "aaa", "arm64": "bbb"},
		retry:     7 * time.Minute,
	}
	digestOf := func(t *testing.T, in input) string {
		t.Helper()
		kinds := make([]credential.KindInfo, 0, len(in.kinds))
		for _, k := range in.kinds {
			kinds = append(kinds, credential.KindInfo{Name: k})
		}
		d := &deliverer{
			creds: &fakeCredentials{kindsFn: func(context.Context) ([]credential.KindInfo, error) { return kinds, nil }},
			authorizer: &fakeAuthorizer{providersFn: func(context.Context) ([]string, error) {
				return in.providers, nil
			}},
			tunables: &fakeTunables{HelperRetry: in.retry},
			cfg:      config{helperDigests: in.helpers},
		}
		got, err := d.configDigest(t.Context())
		if err != nil {
			t.Fatalf("configDigest = %v", err)
		}
		return got
	}

	want := digestOf(t, base)
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(want) {
		t.Errorf("configDigest = %q, want a hexadecimal SHA-256", want)
	}
	if again := digestOf(t, base); again != want {
		t.Errorf("the same input gave %q then %q", want, again)
	}
	reordered := base
	reordered.kinds = []string{"aws-keys", "github-token"}
	reordered.providers = []string{"google", "github"}
	if got := digestOf(t, reordered); got != want {
		t.Errorf("reordering kinds and providers changed the digest to %q", got)
	}

	changes := map[string]func(in *input){
		"kinds":         func(in *input) { in.kinds = []string{"github-token"} },
		"providers":     func(in *input) { in.providers = []string{"github"} },
		"helper digest": func(in *input) { in.helpers = map[string]string{"amd64": "aaa", "arm64": "ccc"} },
		"helper arch":   func(in *input) { in.helpers = map[string]string{"amd64": "aaa"} },
		"helper-retry":  func(in *input) { in.retry = 0 },
		"kind moved into providers": func(in *input) {
			in.kinds, in.providers = []string{"aws-keys"}, []string{"github-token", "github", "google"}
		},
	}
	for name, change := range changes {
		in := base
		change(&in)
		if got := digestOf(t, in); got == want {
			t.Errorf("changing the %s left the digest unchanged", name)
		}
	}

	errKinds := errors.New("kinds unavailable")
	d := &deliverer{
		creds:      &fakeCredentials{kindsFn: func(context.Context) ([]credential.KindInfo, error) { return nil, errKinds }},
		authorizer: &fakeAuthorizer{},
		tunables:   newFakeTunables(),
	}
	if _, err := d.configDigest(t.Context()); !errors.Is(err, errKinds) {
		t.Errorf("configDigest with failing kinds = %v, want the kinds error", err)
	}
}
