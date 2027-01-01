package manager

import (
	"errors"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/sandbox"
)

func declarationTestConfig(t *testing.T, allowRoot bool, images ...string) config {
	t.Helper()
	policy, err := sandbox.ParseImagePolicy(images)
	if err != nil {
		t.Fatalf("ParseImagePolicy(%q) failed: %v", images, err)
	}
	return config{Images: policy, AllowRoot: allowRoot}
}

func declarationTestBase() sandbox.Declaration {
	return sandbox.Declaration{Image: "alpine:3.20", User: sandbox.User{UID: 1000, GID: 1000}}
}

// TestCreateDeclarationRules checks the rules a Create declaration is held
// to: what is accepted, how it is completed, which declarations are rejected
// with which error, and that the caller's slices are left unmodified.
func TestCreateDeclarationRules(t *testing.T) {
	t.Run("accepts", testCreateDeclarationAccepts)
	t.Run("completes", testCreateDeclarationCompletes)
	t.Run("rejects", testCreateDeclarationRejects)
	t.Run("keeps the caller's slices", testCreateDeclarationKeepsCallerSlices)
}

func testCreateDeclarationAccepts(t *testing.T) {
	cfg := declarationTestConfig(t, false, "*")
	caps := sandbox.Capabilities{Isolation: true, Preparation: true}
	cases := []struct {
		name   string
		mutate func(d *sandbox.Declaration)
	}{
		{"minimal", func(*sandbox.Declaration) {}},
		{"preparation with a read-only mount inside a read-write one", withPreparation(sandbox.Preparation{
			Passwd: &sandbox.PasswdEntry{Name: "_agent-1", Home: "/", Shell: "/bin/sh"},
			Links:  []sandbox.Link{{Name: "git", Target: "/opt/tools/bin/git"}, {Name: "tools", Target: "/opt/tools"}},
		}, sandbox.Mount{Source: "b", Target: "/opt"})},
		{"mounts beside the paths the preparation writes", withPreparation(sandbox.Preparation{
			Passwd: &sandbox.PasswdEntry{Name: "agent", Home: sandbox.ScratchDir, Shell: "/bin/sh"},
			Links:  []sandbox.Link{{Name: "lib", Target: "/usr/local/lib/x"}},
		}, sandbox.Mount{Source: "b", Target: "/etc/ssl"}, sandbox.Mount{Source: "c", Target: "/usr/local/lib", ReadOnly: true})},
		{"nested mount targets", func(d *sandbox.Declaration) {
			d.Mounts = []sandbox.Mount{{Source: "a", Target: "/srv"}, {Source: "b", Target: "/srv/data"}}
		}},
		{"reserved-looking sibling", func(d *sandbox.Declaration) {
			d.Mounts = []sandbox.Mount{{Source: "a", Target: "/.speed-sandboxes"}}
		}},
		{"scratch dir prefix sibling", func(d *sandbox.Declaration) {
			d.Mounts = []sandbox.Mount{{Source: "a", Target: "/.speed-scratch-2"}, {Source: "b", Target: "/.speed-scratch.d"}}
		}},
		{"calls", func(d *sandbox.Declaration) { d.Calls = true }},
		{"sub path with inner dot dot", func(d *sandbox.Declaration) {
			d.Mounts = []sandbox.Mount{{Source: "a", SubPath: "x/../y", Target: "/srv"}}
		}},
		{"sub path single file", func(d *sandbox.Declaration) {
			d.Mounts = []sandbox.Mount{{Source: "a", SubPath: "dir/file.txt", Target: "/srv/file.txt"}}
		}},
		{"both protocols on one port", func(d *sandbox.Declaration) {
			d.Ports = []sandbox.Port{{Port: 53, Protocol: sandbox.TCP}, {Port: 53, Protocol: sandbox.UDP}}
		}},
		{"zero limits", func(d *sandbox.Declaration) { d.Limits = sandbox.Limits{} }},
		{"isolated with isolation", func(d *sandbox.Declaration) { d.Isolated = true }},
		{"labels and env", func(d *sandbox.Declaration) {
			d.Labels = map[string]string{"k": ""}
			d.Env = map[string]string{"E": ""}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := declarationTestBase()
			tc.mutate(&d)
			if _, err := completeDeclaration(d, cfg, caps); err != nil {
				t.Fatalf("completeDeclaration failed: %v", err)
			}
		})
	}
	t.Run("root with allow-root", func(t *testing.T) {
		d := declarationTestBase()
		d.User = sandbox.User{}
		if _, err := completeDeclaration(d, declarationTestConfig(t, true, "*"), caps); err != nil {
			t.Fatalf("completeDeclaration failed: %v", err)
		}
	})
}

func testCreateDeclarationCompletes(t *testing.T) {
	d := declarationTestBase()
	d.Mounts = []sandbox.Mount{{Source: "a", SubPath: "x/./y", Target: "/srv//x/"}}
	d.Ports = []sandbox.Port{{Port: 80}, {Port: 81, Protocol: sandbox.UDP}}
	got, err := completeDeclaration(d, declarationTestConfig(t, false, "*"), sandbox.Capabilities{})
	if err != nil {
		t.Fatalf("completeDeclaration failed: %v", err)
	}
	if got.Image != "docker.io/library/alpine:3.20" {
		t.Fatalf("Image = %q, want the completed form", got.Image)
	}
	wantPorts := []sandbox.Port{{Port: 80, Protocol: sandbox.TCP}, {Port: 81, Protocol: sandbox.UDP}}
	if len(got.Ports) != 2 || got.Ports[0] != wantPorts[0] || got.Ports[1] != wantPorts[1] {
		t.Fatalf("Ports = %+v, want %+v", got.Ports, wantPorts)
	}
	if got.Mounts[0] != d.Mounts[0] {
		t.Fatalf("Mounts[0] = %+v, want it as declared %+v", got.Mounts[0], d.Mounts[0])
	}
}

func testCreateDeclarationKeepsCallerSlices(t *testing.T) {
	d := declarationTestBase()
	d.Ports = []sandbox.Port{{Port: 80}}
	if _, err := completeDeclaration(d, declarationTestConfig(t, false, "*"), sandbox.Capabilities{}); err != nil {
		t.Fatalf("completeDeclaration failed: %v", err)
	}
	if d.Ports[0].Protocol != "" || d.Image != "alpine:3.20" {
		t.Fatalf("the caller's declaration was modified: %+v", d)
	}
}

func testCreateDeclarationRejects(t *testing.T) {
	invalid, notAllowed, mountNotAllowed := sandbox.ErrInvalidRequest, sandbox.ErrImageNotAllowed, sandbox.ErrMountNotAllowed
	allow, prep := declarationTestConfig(t, false, "*"), sandbox.Capabilities{Preparation: true}
	entry := sandbox.PasswdEntry{Name: "agent", Home: "/", Shell: "/bin/sh"}
	passwd := func(edit func(e *sandbox.PasswdEntry)) func(d *sandbox.Declaration) {
		e := entry
		edit(&e)
		return withPreparation(sandbox.Preparation{Passwd: &e})
	}
	links := func(mounts []sandbox.Mount, l ...sandbox.Link) func(d *sandbox.Declaration) {
		return withPreparation(sandbox.Preparation{Links: l}, mounts...)
	}
	cases := []struct {
		name   string
		cfg    config
		caps   sandbox.Capabilities
		mutate func(d *sandbox.Declaration)
		want   error
	}{
		{"empty image", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, func(d *sandbox.Declaration) { d.Image = "" }, invalid},
		{"malformed image", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, func(d *sandbox.Declaration) { d.Image = "Bad Image" }, invalid},
		{"image not on the list", declarationTestConfig(t, false, "ghcr.io/acme/*"), sandbox.Capabilities{}, func(*sandbox.Declaration) {}, notAllowed},
		{"uid zero", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, func(d *sandbox.Declaration) { d.User.UID = 0 }, invalid},
		{"gid zero", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, func(d *sandbox.Declaration) { d.User.GID = 0 }, invalid},
		{"relative target", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, mountWith(sandbox.Mount{Source: "a", Target: "srv"}), invalid},
		{"empty target", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, mountWith(sandbox.Mount{Source: "a"}), invalid},
		{"root target", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, mountWith(sandbox.Mount{Source: "a", Target: "/"}), invalid},
		{"root target spelled out", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, mountWith(sandbox.Mount{Source: "a", Target: "/srv/.."}), invalid},
		{"record dir", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, mountWith(sandbox.Mount{Source: "a", Target: "/.speed-sandbox-record"}), invalid},
		{"inside record dir", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, mountWith(sandbox.Mount{Source: "a", Target: "/.speed-sandbox-record/x"}), invalid},
		{"supervisor dir", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, mountWith(sandbox.Mount{Source: "a", Target: "/.speed-sandbox"}), invalid},
		{"inside supervisor dir", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, mountWith(sandbox.Mount{Source: "a", Target: "/.speed-sandbox/x"}), invalid},
		{"scratch dir", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, mountWith(sandbox.Mount{Source: "a", Target: "/.speed-scratch"}), invalid},
		{"scratch dir with trailing slash", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, mountWith(sandbox.Mount{Source: "a", Target: "/.speed-scratch/"}), invalid},
		{"inside scratch dir", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, mountWith(sandbox.Mount{Source: "a", Target: "/.speed-scratch/x"}), invalid},
		{"scratch dir through dot dot", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, mountWith(sandbox.Mount{Source: "a", Target: "/a/../.speed-scratch/x"}), invalid},
		{"reserved dir through dot dot", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, mountWith(sandbox.Mount{Source: "a", Target: "/srv/../.speed-sandbox/x"}), invalid},
		{"duplicate target", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, mountWith(
			sandbox.Mount{Source: "a", Target: "/srv/x"}, sandbox.Mount{Source: "b", Target: "/srv/x"}), invalid},
		{"duplicate target spelled differently", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, mountWith(
			sandbox.Mount{Source: "a", Target: "/srv/x"}, sandbox.Mount{Source: "b", Target: "/srv//x/"}), invalid},
		{"absolute sub path", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, mountWith(sandbox.Mount{Source: "a", SubPath: "/etc", Target: "/srv"}), invalid},
		{"sub path leaves the source", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, mountWith(sandbox.Mount{Source: "a", SubPath: "../x", Target: "/srv"}), mountNotAllowed},
		{"sub path leaves after descending", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, mountWith(sandbox.Mount{Source: "a", SubPath: "x/../../y", Target: "/srv"}), mountNotAllowed},
		{"port zero", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, portsWith(sandbox.Port{}), invalid},
		{"unknown protocol", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, portsWith(sandbox.Port{Port: 80, Protocol: "sctp"}), invalid},
		{"duplicate port", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, portsWith(
			sandbox.Port{Port: 80, Protocol: sandbox.TCP}, sandbox.Port{Port: 80, Protocol: sandbox.TCP}), invalid},
		{"empty protocol duplicates tcp", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, portsWith(
			sandbox.Port{Port: 80}, sandbox.Port{Port: 80, Protocol: sandbox.TCP}), invalid},
		{"tcp duplicates empty protocol", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, portsWith(
			sandbox.Port{Port: 80, Protocol: sandbox.TCP}, sandbox.Port{Port: 80}), invalid},
		{"negative cpu", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, func(d *sandbox.Declaration) { d.Limits.CPUMillis = -1 }, invalid},
		{"negative memory", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, func(d *sandbox.Declaration) { d.Limits.MemoryBytes = -1 }, invalid},
		{"negative pids", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, func(d *sandbox.Declaration) { d.Limits.PIDs = -1 }, invalid},
		{"negative disk", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, func(d *sandbox.Declaration) { d.Limits.DiskBytes = -1 }, invalid},
		{"isolated without isolation", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, func(d *sandbox.Declaration) { d.Isolated = true }, invalid},
		{"empty label key", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, func(d *sandbox.Declaration) { d.Labels = map[string]string{"": "v"} }, invalid},
		{"empty env key", declarationTestConfig(t, false, "*"), sandbox.Capabilities{}, func(d *sandbox.Declaration) { d.Env = map[string]string{"": "v"} }, invalid},
		{"preparation not honoured", allow, sandbox.Capabilities{}, withPreparation(sandbox.Preparation{Passwd: &entry}), invalid},
		{"passwd name with upper case", allow, prep, passwd(func(e *sandbox.PasswdEntry) { e.Name = "Agent" }), invalid},
		{"passwd name of 33 bytes", allow, prep, passwd(func(e *sandbox.PasswdEntry) { e.Name = strings.Repeat("a", 33) }), invalid},
		{"passwd name with a colon", allow, prep, passwd(func(e *sandbox.PasswdEntry) { e.Name = "a:b" }), invalid},
		{"passwd home relative", allow, prep, passwd(func(e *sandbox.PasswdEntry) { e.Home = "home" }), invalid},
		{"passwd home not clean", allow, prep, passwd(func(e *sandbox.PasswdEntry) { e.Home = "/home//a" }), invalid},
		{"passwd shell with a colon", allow, prep, passwd(func(e *sandbox.PasswdEntry) { e.Shell = "/bin/sh:x" }), invalid},
		{"passwd shell with a newline", allow, prep, passwd(func(e *sandbox.PasswdEntry) { e.Shell = "/bin/sh\nroot" }), invalid},
		{"link name empty", allow, prep, links(nil, sandbox.Link{Target: "/opt/tools/x"}), invalid},
		{"link name dot dot", allow, prep, links(nil, sandbox.Link{Name: "..", Target: "/opt/tools/x"}), invalid},
		{"link name with a slash", allow, prep, links(nil, sandbox.Link{Name: "a/b", Target: "/opt/tools/x"}), invalid},
		{"link name of 256 bytes", allow, prep, links(nil, sandbox.Link{Name: strings.Repeat("a", 256), Target: "/opt/tools/x"}), invalid},
		{"link name twice", allow, prep, links(nil, sandbox.Link{Name: "a", Target: "/opt/tools/x"}, sandbox.Link{Name: "a", Target: "/opt/tools/y"}), invalid},
		{"link target relative", allow, prep, links(nil, sandbox.Link{Name: "a", Target: "opt/tools/x"}), invalid},
		{"link target not clean", allow, prep, links(nil, sandbox.Link{Name: "a", Target: "/opt/tools//x"}), invalid},
		{"link target outside every mount", allow, prep, links(nil, sandbox.Link{Name: "a", Target: "/srv/x"}), invalid},
		{"link target in a read-write mount", allow, prep, links([]sandbox.Mount{{Source: "b", Target: "/srv"}}, sandbox.Link{Name: "a", Target: "/srv/x"}), invalid},
		{"link target in a read-write mount inside a read-only one", allow, prep, links([]sandbox.Mount{{Source: "b", Target: "/opt/tools/cache"}}, sandbox.Link{Name: "a", Target: "/opt/tools/cache/x"}), invalid},
		{"mount at /etc with passwd", allow, prep, withPreparation(sandbox.Preparation{Passwd: &entry}, sandbox.Mount{Source: "b", Target: "/etc"}), invalid},
		{"mount at /etc/passwd with passwd", allow, prep, withPreparation(sandbox.Preparation{Passwd: &entry}, sandbox.Mount{Source: "b", Target: "/etc/passwd"}), invalid},
		{"mount at /usr/local with links", allow, prep, links([]sandbox.Mount{{Source: "b", Target: "/usr/local"}}, sandbox.Link{Name: "a", Target: "/opt/tools/x"}), invalid},
		{"mount inside the link directory", allow, prep, links([]sandbox.Mount{{Source: "b", Target: "/usr/local/bin/tool"}}, sandbox.Link{Name: "a", Target: "/opt/tools/x"}), invalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := declarationTestBase()
			tc.mutate(&d)
			_, err := completeDeclaration(d, tc.cfg, tc.caps)
			if !errors.Is(err, tc.want) {
				t.Fatalf("completeDeclaration error = %v, want it to wrap %v", err, tc.want)
			}
			for _, other := range []error{invalid, notAllowed, mountNotAllowed} {
				if !errors.Is(tc.want, other) && errors.Is(err, other) {
					t.Fatalf("completeDeclaration error %v also wraps %v", err, other)
				}
			}
		})
	}
	t.Run("a sub path leaving the source carries the mount", func(t *testing.T) {
		d := declarationTestBase()
		leaving := sandbox.Mount{Source: "b", SubPath: "x/../../y", Target: "/srv/b"}
		d.Mounts = []sandbox.Mount{{Source: "a", SubPath: "x", Target: "/srv/a"}, leaving}
		_, err := completeDeclaration(d, declarationTestConfig(t, false, "*"), sandbox.Capabilities{})
		refused, ok := errors.AsType[*sandbox.MountNotAllowedError](err)
		if !ok || (sandbox.Mount{Source: refused.Source, SubPath: refused.SubPath, Target: refused.Target}) != leaving {
			t.Fatalf("completeDeclaration error = %v, want a *MountNotAllowedError carrying %+v", err, leaving)
		}
		if want := `sandbox: mount not allowed: mounts[1] sub path "x/../../y" leaves the source`; err.Error() != want {
			t.Errorf("the text is %q, want %q", err.Error(), want)
		}
	})
	t.Run("env values stay out of the error", func(t *testing.T) {
		d := declarationTestBase()
		d.Env = map[string]string{"": "hunter2-secret"}
		_, err := completeDeclaration(d, declarationTestConfig(t, false, "*"), sandbox.Capabilities{})
		if err == nil || strings.Contains(err.Error(), "hunter2-secret") {
			t.Fatalf("error = %v, want one without the environment value", err)
		}
	})
}

func mountWith(mounts ...sandbox.Mount) func(d *sandbox.Declaration) {
	return func(d *sandbox.Declaration) { d.Mounts = mounts }
}

func portsWith(ports ...sandbox.Port) func(d *sandbox.Declaration) {
	return func(d *sandbox.Declaration) { d.Ports = ports }
}

// withPreparation sets the preparation items and the mounts, led by a
// read-only mount at /opt/tools for link targets to point into.
func withPreparation(p sandbox.Preparation, mounts ...sandbox.Mount) func(d *sandbox.Declaration) {
	return func(d *sandbox.Declaration) {
		d.Mounts = append([]sandbox.Mount{{Source: "tools", Target: "/opt/tools", ReadOnly: true}}, mounts...)
		d.Preparation = p
	}
}

// TestCreateSameKeyComparison checks that a repeated Create declaration
// differs from the stored one in everything except the environment and the
// idempotency key, and that equivalent spellings compare equal.
func TestCreateSameKeyComparison(t *testing.T) {
	cfg := declarationTestConfig(t, false, "*")
	base := func() sandbox.Declaration {
		d := declarationTestBase()
		d.Mounts = []sandbox.Mount{{Source: "a", SubPath: "x", Target: "/srv", ReadOnly: true}, {Source: "b", Target: "/data"}}
		d.Ports = []sandbox.Port{{Port: 80}, {Port: 53, Protocol: sandbox.UDP}}
		d.Limits = sandbox.Limits{CPUMillis: 500, MemoryBytes: 1 << 20}
		d.Isolated = true
		d.Labels = map[string]string{"a": "1", "b": "2"}
		d.Env = map[string]string{"E": "1"}
		return d
	}
	complete := func(t *testing.T, d sandbox.Declaration) sandbox.Declaration {
		t.Helper()
		out, err := completeDeclaration(d, cfg, sandbox.Capabilities{Isolation: true, Preparation: true})
		if err != nil {
			t.Fatalf("completeDeclaration failed: %v", err)
		}
		return out
	}
	// The stored row holds the effective limits, which differ from the declared
	// ones, to show that the comparison reads declared_limits.
	store := func(t *testing.T, d sandbox.Declaration) (sandboxRow, []labelRow) {
		t.Helper()
		effective := sandbox.Limits{CPUMillis: 2000, MemoryBytes: 1 << 30, PIDs: 100}
		row, err := newSandboxRow("t1", "s1", d, effective, 1)
		if err != nil {
			t.Fatalf("newSandboxRow failed: %v", err)
		}
		return row, newLabelRows("t1", "s1", d.Labels)
	}
	stored := complete(t, base())
	row, labels := store(t, stored)

	same := func(t *testing.T, d sandbox.Declaration) bool {
		t.Helper()
		got, err := sameStoredDeclaration(row, labels, complete(t, d))
		if err != nil {
			t.Fatalf("sameStoredDeclaration failed: %v", err)
		}
		return got
	}

	if !same(t, base()) {
		t.Fatal("the declaration that was stored is not the same as itself")
	}
	t.Run("only env differs", func(t *testing.T) {
		d := base()
		d.Env = map[string]string{"OTHER": "2"}
		if !same(t, d) {
			t.Fatal("a different Env made the declarations differ")
		}
		d.Env = nil
		if !same(t, d) {
			t.Fatal("no Env made the declarations differ")
		}
	})
	t.Run("preparation takes part", func(t *testing.T) {
		d := base()
		d.Preparation.Links = []sandbox.Link{}
		if !same(t, d) {
			t.Fatal("an empty list of links differs from none")
		}
		d.Preparation.Passwd = &sandbox.PasswdEntry{Name: "agent", Home: "/", Shell: "/bin/sh"}
		if same(t, d) {
			t.Fatal("a passwd entry the stored declaration lacks compared equal")
		}
	})
	t.Run("idempotency key does not take part", func(t *testing.T) {
		d := base()
		d.IdempotencyKey = "k"
		if !same(t, d) {
			t.Fatal("the idempotency key made the declarations differ")
		}
	})
	t.Run("image spelled differently but completed the same", func(t *testing.T) {
		d := base()
		d.Image = "docker.io/library/alpine:3.20"
		if !same(t, d) {
			t.Fatal("two spellings of one image differ")
		}
	})
	t.Run("empty protocol is tcp", func(t *testing.T) {
		d := base()
		d.Ports[0].Protocol = sandbox.TCP
		if !same(t, d) {
			t.Fatal("an empty protocol and tcp differ")
		}
	})

	differs := []struct {
		name   string
		mutate func(d *sandbox.Declaration)
	}{
		{"image", func(d *sandbox.Declaration) { d.Image = "alpine:3.21" }},
		{"uid", func(d *sandbox.Declaration) { d.User.UID = 1001 }},
		{"gid", func(d *sandbox.Declaration) { d.User.GID = 1001 }},
		{"mount source", func(d *sandbox.Declaration) { d.Mounts[0].Source = "z" }},
		{"mount sub path", func(d *sandbox.Declaration) { d.Mounts[0].SubPath = "y" }},
		{"mount target", func(d *sandbox.Declaration) { d.Mounts[0].Target = "/srv2" }},
		{"mount target spelling", func(d *sandbox.Declaration) { d.Mounts[0].Target = "/srv/" }},
		{"mount read only", func(d *sandbox.Declaration) { d.Mounts[0].ReadOnly = false }},
		{"mount order", func(d *sandbox.Declaration) { d.Mounts[0], d.Mounts[1] = d.Mounts[1], d.Mounts[0] }},
		{"mount dropped", func(d *sandbox.Declaration) { d.Mounts = d.Mounts[:1] }},
		{"mount added", func(d *sandbox.Declaration) { d.Mounts = append(d.Mounts, sandbox.Mount{Source: "c", Target: "/c"}) }},
		{"port number", func(d *sandbox.Declaration) { d.Ports[0].Port = 81 }},
		{"port protocol", func(d *sandbox.Declaration) { d.Ports[0].Protocol = sandbox.UDP }},
		{"port order", func(d *sandbox.Declaration) { d.Ports[0], d.Ports[1] = d.Ports[1], d.Ports[0] }},
		{"port dropped", func(d *sandbox.Declaration) { d.Ports = nil }},
		{"cpu", func(d *sandbox.Declaration) { d.Limits.CPUMillis = 501 }},
		{"memory", func(d *sandbox.Declaration) { d.Limits.MemoryBytes = 1 }},
		{"pids", func(d *sandbox.Declaration) { d.Limits.PIDs = 1 }},
		{"disk", func(d *sandbox.Declaration) { d.Limits.DiskBytes = 1 }},
		{"limits left to the defaults", func(d *sandbox.Declaration) { d.Limits = sandbox.Limits{} }},
		{"isolated", func(d *sandbox.Declaration) { d.Isolated = false }},
		{"calls", func(d *sandbox.Declaration) { d.Calls = true }},
		{"label value", func(d *sandbox.Declaration) { d.Labels["a"] = "9" }},
		{"label key", func(d *sandbox.Declaration) { d.Labels["c"] = "1" }},
		{"label dropped", func(d *sandbox.Declaration) { delete(d.Labels, "b") }},
		{"labels removed", func(d *sandbox.Declaration) { d.Labels = nil }},
	}
	for _, tc := range differs {
		t.Run("differs in "+tc.name, func(t *testing.T) {
			d := base()
			tc.mutate(&d)
			if same(t, d) {
				t.Fatalf("a different %s was judged the same", tc.name)
			}
		})
	}

	t.Run("a stored calls declaration is compared both ways", func(t *testing.T) {
		withCalls := base()
		withCalls.Calls = true
		callsRow, callsLabels := store(t, complete(t, withCalls))
		for _, tc := range []struct {
			name  string
			calls bool
			want  bool
		}{{"calls kept", true, true}, {"calls dropped", false, false}} {
			d := base()
			d.Calls = tc.calls
			got, err := sameStoredDeclaration(callsRow, callsLabels, complete(t, d))
			if err != nil || got != tc.want {
				t.Fatalf("%s: sameStoredDeclaration = %v, %v, want %v", tc.name, got, err, tc.want)
			}
		}
	})
	t.Run("nil and empty collections are the same", func(t *testing.T) {
		bare := complete(t, declarationTestBase())
		bareRow, bareLabels := store(t, bare)
		for _, d := range []sandbox.Declaration{
			declarationTestBase(),
			func() sandbox.Declaration {
				d := declarationTestBase()
				d.Labels, d.Env, d.Mounts, d.Ports = map[string]string{}, map[string]string{}, []sandbox.Mount{}, []sandbox.Port{}
				return d
			}(),
		} {
			got, err := sameStoredDeclaration(bareRow, bareLabels, complete(t, d))
			if err != nil || !got {
				t.Fatalf("sameStoredDeclaration = %v, %v, want true", got, err)
			}
		}
	})
	t.Run("a column that does not decode is an internal error", func(t *testing.T) {
		broken := row
		broken.DeclaredLimits = "not json"
		_, err := sameStoredDeclaration(broken, labels, stored)
		if err == nil || errors.Is(err, sandbox.ErrInvalidRequest) {
			t.Fatalf("error = %v, want an internal error wrapping no sentinel", err)
		}
	})
}

// TestResumeRevalidationRules checks that resuming revalidates the stored
// declaration against the image allow list, the root-user setting and the
// backend's isolation and preparation support, failing with the matching error.
func TestResumeRevalidationRules(t *testing.T) {
	row := func(t *testing.T, image string, user sandbox.User, isolated bool) sandboxRow {
		t.Helper()
		d := sandbox.Declaration{Image: image, User: user, Isolated: isolated}
		r, err := newSandboxRow("t1", "s1", d, sandbox.Limits{}, 1)
		if err != nil {
			t.Fatalf("newSandboxRow failed: %v", err)
		}
		return r
	}
	const stored = "docker.io/library/alpine:3.20"
	nonRoot := sandbox.User{UID: 1000, GID: 1000}
	withIsolation := sandbox.Capabilities{Isolation: true}

	t.Run("passes when all three hold", func(t *testing.T) {
		cfg := declarationTestConfig(t, false, stored)
		if err := revalidateStoredDeclaration(row(t, stored, nonRoot, true), cfg, withIsolation); err != nil {
			t.Fatalf("revalidateStoredDeclaration failed: %v", err)
		}
	})
	t.Run("passes for root when allow-root holds", func(t *testing.T) {
		cfg := declarationTestConfig(t, true, stored)
		if err := revalidateStoredDeclaration(row(t, stored, sandbox.User{}, false), cfg, sandbox.Capabilities{}); err != nil {
			t.Fatalf("revalidateStoredDeclaration failed: %v", err)
		}
	})
	t.Run("passes without isolation when none was declared", func(t *testing.T) {
		cfg := declarationTestConfig(t, false, stored)
		if err := revalidateStoredDeclaration(row(t, stored, nonRoot, false), cfg, sandbox.Capabilities{}); err != nil {
			t.Fatalf("revalidateStoredDeclaration failed: %v", err)
		}
	})
	t.Run("image no longer allowed", func(t *testing.T) {
		cfg := declarationTestConfig(t, false, "ghcr.io/acme/*")
		err := revalidateStoredDeclaration(row(t, stored, nonRoot, false), cfg, withIsolation)
		if !errors.Is(err, sandbox.ErrImageNotAllowed) {
			t.Fatalf("error = %v, want it to wrap ErrImageNotAllowed", err)
		}
	})
	for _, user := range []sandbox.User{{UID: 0, GID: 1000}, {UID: 1000, GID: 0}} {
		t.Run("root no longer allowed", func(t *testing.T) {
			cfg := declarationTestConfig(t, false, stored)
			err := revalidateStoredDeclaration(row(t, stored, user, false), cfg, withIsolation)
			if !errors.Is(err, sandbox.ErrInvalidRequest) {
				t.Fatalf("error = %v, want it to wrap ErrInvalidRequest", err)
			}
		})
	}
	t.Run("isolation no longer provided", func(t *testing.T) {
		cfg := declarationTestConfig(t, false, stored)
		err := revalidateStoredDeclaration(row(t, stored, nonRoot, true), cfg, sandbox.Capabilities{})
		if !errors.Is(err, sandbox.ErrInvalidRequest) {
			t.Fatalf("error = %v, want it to wrap ErrInvalidRequest", err)
		}
	})
	t.Run("preparation no longer honoured", func(t *testing.T) {
		d := sandbox.Declaration{Image: stored, User: nonRoot, Preparation: sandbox.Preparation{
			Passwd: &sandbox.PasswdEntry{Name: "agent", Home: "/", Shell: "/bin/sh"},
		}}
		r, err := newSandboxRow("t1", "s1", d, sandbox.Limits{}, 1)
		if err != nil {
			t.Fatalf("newSandboxRow failed: %v", err)
		}
		cfg := declarationTestConfig(t, false, stored)
		if err = revalidateStoredDeclaration(r, cfg, sandbox.Capabilities{Preparation: true}); err != nil {
			t.Fatalf("revalidateStoredDeclaration failed while preparation is honoured: %v", err)
		}
		if err = revalidateStoredDeclaration(r, cfg, sandbox.Capabilities{}); !errors.Is(err, sandbox.ErrInvalidRequest) {
			t.Fatalf("error = %v, want it to wrap ErrInvalidRequest", err)
		}
	})
}
