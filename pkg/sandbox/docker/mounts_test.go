package docker

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/sandbox"
)

// mountFS scripts the container filesystem that archive-stat looks at.
type mountFS map[string]container.PathStat

func (m mountFS) dir(paths ...string) mountFS {
	for _, p := range paths {
		m[p] = container.PathStat{Mode: fs.ModeDir | 0o755}
	}
	return m
}

func (m mountFS) file(p string) mountFS {
	m[p] = container.PathStat{Mode: 0o644}
	return m
}

func (m mountFS) link(p, to string) mountFS {
	m[p] = container.PathStat{Mode: fs.ModeSymlink | 0o777, LinkTarget: to}
	return m
}

// install answers the fake's archive-stat calls from the filesystem; a path that is not in it is
// not found.
func (m mountFS) install(f *fakeDaemon) {
	f.on("ContainerStatPath", func(c fakeCall) (any, error) {
		p := c.Args[1].(client.ContainerStatPathOptions).Path
		st, ok := m[p]
		if !ok {
			return nil, errdefs.ErrNotFound
		}
		return client.ContainerStatPathResult{Stat: st}, nil
	})
}

// answeredError is an answer of the daemon as the client returns it: the text alone, with the
// category inside.
type answeredError struct {
	text string
	kind error
}

func (e answeredError) Error() string { return e.text }
func (e answeredError) Unwrap() error { return e.kind }

func daemonAnswer(text string, kind error) error { return answeredError{text: text, kind: kind} }

// errStatWithoutText is a failed archive-stat: a HEAD request, whose answer has no body.
var errStatWithoutText = daemonAnswer("request returned 500 Internal Server Error for API route and version", errdefs.ErrInternal)

func statedPaths(f *fakeDaemon) []string {
	var out []string
	for _, c := range f.received("ContainerStatPath") {
		out = append(out, c.Args[1].(client.ContainerStatPathOptions).Path)
	}
	return out
}

func mountTestRuntime(f *fakeDaemon) *dockerRuntime {
	logger, _ := newLogCapture()
	return newDockerRuntime(f, "dep", logger)
}

func mountInstance(targets ...string) sandbox.Instance {
	inst := sandbox.Instance{SandboxID: "0198a1b2-0000-7000-8000-000000000001", User: sandbox.User{UID: 1000, GID: 1001}}
	for _, t := range targets {
		inst.Mounts = append(inst.Mounts, sandbox.Mount{Source: "src", Target: t})
	}
	return inst
}

// TestTargetsResolveLevelByLevelThroughSymlinks checks that a mount target is resolved one path
// level at a time through the image's symbolic links, including a link in the middle of the path,
// and that each level seen is recorded.
func TestTargetsResolveLevelByLevelThroughSymlinks(t *testing.T) {
	t.Parallel()
	fsys := mountFS{}.dir("/lib", "/lib/x", "/a", "/c", "/c/d").
		link("/lib64", "/lib").link("/a/b", "/c")
	f := newFakeDaemon()
	fsys.install(f)
	rt := mountTestRuntime(f)

	res, err := rt.walkMountTarget(t.Context(), "id", "name", "/lib64/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Resolved != "/lib/x" {
		t.Errorf("/lib64/x resolved to %q, want /lib/x", res.Resolved)
	}
	if got := statedPaths(f); !slices.Equal(got, []string{"/lib64", "/lib/x"}) {
		t.Errorf("the levels looked at are %v", got)
	}

	f2 := newFakeDaemon()
	fsys.install(f2)
	res, err = mountTestRuntime(f2).walkMountTarget(t.Context(), "id", "name", "/a/b/d", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Resolved != "/c/d" {
		t.Errorf("a link in the middle: /a/b/d resolved to %q, want /c/d", res.Resolved)
	}
	if got := statedPaths(f2); !slices.Equal(got, []string{"/a", "/a/b", "/c/d"}) {
		t.Errorf("the levels looked at are %v", got)
	}
	wantLevels := []mountTargetLevel{
		{Path: "/a", Kind: mountLevelDir},
		{Path: "/a/b", Kind: mountLevelLink, To: "/c"},
		{Path: "/c/d", Kind: mountLevelDir},
	}
	if !slices.Equal(res.Levels, wantLevels) {
		t.Errorf("the levels are %+v", res.Levels)
	}
}

// TestTargetResolutionRefusals checks that a target with a missing level, a file above its last
// level or a relative path, and a daemon refusal of the first archive-get, is ErrMountNotAllowed,
// the first three carrying the target alone, while any other failure is the runtime's.
func TestTargetResolutionRefusals(t *testing.T) {
	t.Parallel()
	fsys := mountFS{}.dir("/a").file("/a/f")
	for _, tc := range []struct {
		name, target, level string
	}{
		{"a level that does not exist when it is looked at", "/a/missing/deeper", "/a/missing"},
		{"a file above the last level", "/a/f/under", "/a/f"},
		{"a relative target", "a/b", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeDaemon()
			fsys.install(f)
			_, err := mountTestRuntime(f).walkMountTarget(t.Context(), "id", "name", tc.target, nil)
			if !errors.Is(err, sandbox.ErrMountNotAllowed) {
				t.Fatalf("the error is %v, want ErrMountNotAllowed", err)
			}
			if tc.level != "" && !strings.Contains(err.Error(), fmt.Sprintf("%q", tc.level)) {
				t.Errorf("the error %q does not name %s", err, tc.level)
			}
			if got, ok := refusedMount(err); !ok || got != (sandbox.Mount{Target: tc.target}) {
				t.Errorf("the refusal carries %+v (%v), want the target alone", got, ok)
			}
		})
	}

	t.Run("a sub-path refusal comes back from the first archive-get", func(t *testing.T) {
		t.Parallel()
		f := newFakeDaemon()
		f.fail("ContainerStatPath", errStatWithoutText)
		f.answerStatus("CopyFromContainer", 500)
		f.fail("CopyFromContainer", daemonAnswer("Error response from daemon: cannot access path /x/missing: lstat /x/missing: no such file or directory", errdefs.ErrInternal))
		err := mountTestRuntime(f).prepareMountTargets(t.Context(), mountInstance("/a"))
		if !errors.Is(err, sandbox.ErrMountNotAllowed) || errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("the error is %v, want ErrMountNotAllowed alone", err)
		}
		if !strings.Contains(err.Error(), "cannot access path") {
			t.Errorf("the daemon's refusal is not kept: %v", err)
		}
		if n := len(f.received("ContainerStatPath")); n != 0 {
			t.Errorf("%d levels were looked at after the refusal", n)
		}
	})
	t.Run("another failure of the call is the runtime's", func(t *testing.T) {
		t.Parallel()
		f := newFakeDaemon()
		f.fail("ContainerStatPath", errdefs.ErrUnavailable)
		_, err := mountTestRuntime(f).walkMountTarget(t.Context(), "id", "name", "/a", nil)
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || errors.Is(err, sandbox.ErrMountNotAllowed) {
			t.Errorf("the error is %v, want ErrRuntimeUnavailable", err)
		}
	})
}

// TestResolvedTargetsAvoidReservedPathsAndEachOther checks that resolved targets which are the
// root, inside the record or supervisor directory or the same path twice are refused with
// ErrMountNotAllowed before the daemon is asked for the difference.
func TestResolvedTargetsAvoidReservedPathsAndEachOther(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		resolved []string
		bad      bool
	}{
		{"ordinary targets", []string{"/work", "/work/sub", "/data"}, false},
		{"the root", []string{"/"}, true},
		{"the record directory", []string{sandbox.RecordDir}, true},
		{"inside the record directory", []string{sandbox.RecordDir + "/x"}, true},
		{"the supervisor directory", []string{sandbox.SupervisorDir}, true},
		{"inside the supervisor directory", []string{sandbox.SupervisorDir + "/abc/supervisor"}, true},
		{"the scratch directory", []string{sandbox.ScratchDir}, true},
		{"inside the scratch directory", []string{sandbox.ScratchDir + "/work"}, true},
		{"a name that only starts like a reserved one", []string{sandbox.SupervisorDir + "x", sandbox.ScratchDir + "-other"}, false},
		{"the same path twice", []string{"/work", "/data", "/work"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			targets := make([]string, len(tc.resolved))
			for i := range targets {
				targets[i] = fmt.Sprintf("/declared%d", i)
			}
			err := checkResolvedMountTargets(targets, tc.resolved)
			if tc.bad != (err != nil) {
				t.Fatalf("the check gave %v", err)
			}
			if err != nil && !errors.Is(err, sandbox.ErrMountNotAllowed) {
				t.Errorf("the error %v does not wrap ErrMountNotAllowed", err)
			}
		})
	}

	t.Run("a refusal is reached before the daemon is asked for the difference", func(t *testing.T) {
		t.Parallel()
		f := newFakeDaemon()
		mountFS{}.dir("/work").link("/alias", "/work").install(f)
		err := mountTestRuntime(f).prepareMountTargets(t.Context(), mountInstance("/work", "/alias"))
		if !errors.Is(err, sandbox.ErrMountNotAllowed) {
			t.Fatalf("two targets that resolve alike gave %v", err)
		}
		if n := len(f.received("ContainerDiff")) + len(f.received("CopyToContainer")); n != 0 {
			t.Errorf("%d calls followed the refusal", n)
		}
	})
}

// readPut reads the tar archive of one CopyToContainer call.
func readPut(t *testing.T, c fakeCall) (dest string, headers []*tar.Header, bodies map[string]string) {
	t.Helper()
	opts := c.Args[1].(client.CopyToContainerOptions)
	bodies = map[string]string{}
	tr := tar.NewReader(opts.Content)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		headers = append(headers, h)
		bodies[h.Name] = string(b)
	}
	return opts.DestinationPath, headers, bodies
}

// TestNewParentsFromTheDiffGoToTheIdentity checks that the parent directories the daemon would
// create for the targets, read from the container's filesystem difference, are put into the
// container owned by the run identity, and that without a new parent only the record is put.
func TestNewParentsFromTheDiffGoToTheIdentity(t *testing.T) {
	t.Parallel()
	add, mod := container.ChangeAdd, container.ChangeModify
	changes := []container.FilesystemChange{
		{Kind: add, Path: "/.speed-sandbox-record"},
		{Kind: add, Path: "/probe-a/x/sub-target"},
		{Kind: add, Path: "/probe-a"},
		{Kind: add, Path: "/probe-a/x"},
		{Kind: mod, Path: "/lib"},
		{Kind: add, Path: "/lib/probe-sym"},
		{Kind: add, Path: "/lib/probe-sym/via-symlink"},
		{Kind: add, Path: "/probe-a/x/sub-target/n"},
		{Kind: add, Path: "/unrelated"},
		{Kind: add, Path: "/.speed-sandbox/generation"},
	}
	resolved := []string{"/probe-a/x/sub-target", "/lib/probe-sym/via-symlink", "/probe-a/x/sub-target/n/m"}
	want := []string{"/lib/probe-sym", "/probe-a", "/probe-a/x"}
	if got := newMountParents(changes, resolved); !slices.Equal(got, want) {
		t.Fatalf("the new parents are %v, want %v", got, want)
	}

	f := newFakeDaemon()
	fsys := mountFS{}.dir("/probe-a", "/probe-a/x", "/probe-a/x/sub-target", "/lib", "/lib/probe-sym", "/lib/probe-sym/via-symlink",
		"/probe-a/x/sub-target/n", "/probe-a/x/sub-target/n/m").link("/lib64", "/lib")
	fsys.install(f)
	f.on("ContainerDiff", func(fakeCall) (any, error) { return client.ContainerDiffResult{Changes: changes}, nil })
	inst := mountInstance("/probe-a/x/sub-target", "/lib64/probe-sym/via-symlink", "/probe-a/x/sub-target/n/m")
	if err := mountTestRuntime(f).prepareMountTargets(t.Context(), inst); err != nil {
		t.Fatal(err)
	}
	puts := f.received("CopyToContainer")
	if len(puts) != 2 {
		t.Fatalf("%d archives were put, want the parents and the record", len(puts))
	}
	dest, headers, _ := readPut(t, puts[0])
	if dest != "/" {
		t.Errorf("the parents were put at %q", dest)
	}
	var names []string
	for _, h := range headers {
		names = append(names, h.Name)
		if h.Typeflag != tar.TypeDir || h.Uid != 1000 || h.Gid != 1001 || h.Mode != 0o755 {
			t.Errorf("entry %s is %c %d:%d %o, want a 1000:1001 0755 directory", h.Name, h.Typeflag, h.Uid, h.Gid, h.Mode)
		}
	}
	if !slices.Equal(names, []string{"lib/probe-sym/", "probe-a/", "probe-a/x/"}) {
		t.Errorf("the entries are %v", names)
	}
	if diffAt, statAt := f.received("ContainerDiff"), f.received("ContainerStatPath"); len(diffAt) != 1 || len(statAt) == 0 {
		t.Errorf("the difference was read %d times after %d stats", len(diffAt), len(statAt))
	}

	t.Run("a difference without a new parent puts only the record", func(t *testing.T) {
		t.Parallel()
		f := newFakeDaemon()
		mountFS{}.dir("/work").install(f)
		f.on("ContainerDiff", func(fakeCall) (any, error) {
			return client.ContainerDiffResult{Changes: []container.FilesystemChange{{Kind: add, Path: "/work"}}}, nil
		})
		if err := mountTestRuntime(f).prepareMountTargets(t.Context(), mountInstance("/work")); err != nil {
			t.Fatal(err)
		}
		if n := len(f.received("CopyToContainer")); n != 1 {
			t.Errorf("%d archives were put, want the record alone", n)
		}
	})
}

// recordBody picks the record's content out of the bodies of a put archive.
func recordBody(bodies map[string]string) string {
	for name, b := range bodies {
		if strings.HasSuffix(name, "mount-targets") {
			return b
		}
	}
	return ""
}

// putAnswer makes the fake answer an archive-get of the record with the content of an earlier put.
func putAnswer(t *testing.T, f *fakeDaemon, bodies map[string]string) {
	t.Helper()
	body := recordBody(bodies)
	f.on("CopyFromContainer", func(c fakeCall) (any, error) {
		if p := c.Args[1].(client.CopyFromContainerOptions).SourcePath; p != mountTargetRecordPath {
			return nil, errdefs.ErrNotFound
		}
		return archiveAnswer(t, container.PathStat{}, tarEntry{Name: "mount-targets", Mode: 0o444, Body: body}), nil
	})
}

// TestTheResolutionIsRecordedAndReadBack checks that the resolution is put into the container as a
// read-only record, with the supervisor directory made when absent, that it reads back unchanged
// and that an unchanged filesystem passes the comparison.
func TestTheResolutionIsRecordedAndReadBack(t *testing.T) {
	t.Parallel()
	fsys := mountFS{}.dir("/lib", "/lib/x", "/work").link("/lib64", "/lib")
	inst := mountInstance("/lib64/x", "/work")

	for _, tc := range []struct {
		name         string
		supervisor   bool
		wantDest     string
		wantEntryNam string
		wantEntries  int
	}{
		{"the supervisor directory exists", true, sandbox.SupervisorDir, "mount-targets", 1},
		{"the supervisor directory is made with it", false, "/", ".speed-sandbox/mount-targets", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeDaemon()
			fsys.install(f)
			if tc.supervisor {
				base := f.handlers["ContainerStatPath"]
				f.on("ContainerStatPath", func(c fakeCall) (any, error) {
					if c.Args[1].(client.ContainerStatPathOptions).Path == sandbox.SupervisorDir {
						return client.ContainerStatPathResult{Stat: container.PathStat{Mode: fs.ModeDir | 0o755}}, nil
					}
					return base(c)
				})
			}
			f.on("ContainerDiff", func(fakeCall) (any, error) { return client.ContainerDiffResult{}, nil })
			rt := mountTestRuntime(f)
			if err := rt.prepareMountTargets(t.Context(), inst); err != nil {
				t.Fatal(err)
			}
			puts := f.received("CopyToContainer")
			if len(puts) != 1 {
				t.Fatalf("%d archives were put, want 1", len(puts))
			}
			dest, headers, bodies := readPut(t, puts[0])
			if dest != tc.wantDest || len(headers) != tc.wantEntries {
				t.Fatalf("put at %q with %d entries, want %q with %d", dest, len(headers), tc.wantDest, tc.wantEntries)
			}
			last := headers[len(headers)-1]
			if last.Name != tc.wantEntryNam || last.Typeflag != tar.TypeReg || last.Mode != 0o444 || last.Uid != 0 || last.Gid != 0 {
				t.Errorf("the record entry is %s %c %o %d:%d", last.Name, last.Typeflag, last.Mode, last.Uid, last.Gid)
			}
			if len(headers) == 2 {
				if d := headers[0]; d.Name != ".speed-sandbox/" || d.Typeflag != tar.TypeDir || d.Uid != 0 || d.Mode != 0o755 {
					t.Errorf("the directory entry is %s %c %o %d", d.Name, d.Typeflag, d.Mode, d.Uid)
				}
			}

			putAnswer(t, f, bodies)
			record, err := rt.readMountTargetRecord(t.Context(), inst.SandboxID, "name")
			if err != nil {
				t.Fatal(err)
			}
			if got := record["/lib64/x"]; got.Resolved != "/lib/x" || len(got.Levels) != 2 || got.Levels[0].Kind != mountLevelLink {
				t.Errorf("the record of /lib64/x reads back as %+v", got)
			}
			if got := record["/work"]; got.Resolved != "/work" {
				t.Errorf("the record of /work reads back as %+v", got)
			}
			if err := rt.compareMountTargets(t.Context(), inst); err != nil {
				t.Errorf("the unchanged filesystem is refused: %v", err)
			}
		})
	}

	t.Run("the daemon's failures come back", func(t *testing.T) {
		t.Parallel()
		f := newFakeDaemon()
		fsys.install(f)
		f.on("ContainerDiff", func(fakeCall) (any, error) { return client.ContainerDiffResult{}, nil })
		f.fail("CopyToContainer", errdefs.ErrUnavailable)
		if err := mountTestRuntime(f).prepareMountTargets(t.Context(), inst); !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Errorf("a failed put gave %v", err)
		}
	})
}

// TestAStartedContainerComparesEveryLevel checks that a container started before is compared with
// its record level by level, refusing with ErrMountNotAllowed naming the level that changed kind,
// link target or directory status, and accepting a level the daemon made again.
func TestAStartedContainerComparesEveryLevel(t *testing.T) {
	t.Parallel()
	before := mountFS{}.dir("/lib", "/lib/x", "/a").link("/lib64", "/lib")
	before["/a/b"] = container.PathStat{Mode: fs.ModeDir | 0o700}
	inst := mountInstance("/lib64/x", "/a/b")

	// record the resolution on a container that has never been started
	setup := newFakeDaemon()
	before.install(setup)
	setup.on("ContainerDiff", func(fakeCall) (any, error) { return client.ContainerDiffResult{}, nil })
	if err := mountTestRuntime(setup).prepareMountTargets(t.Context(), inst); err != nil {
		t.Fatal(err)
	}
	put := setup.received("CopyToContainer")[0]
	_, _, bodies := readPut(t, put)

	for _, tc := range []struct {
		name   string
		change func(mountFS)
		level  string // "" means the comparison passes
	}{
		{"nothing changed", func(mountFS) {}, ""},
		{"a parent became a link", func(m mountFS) { m.link("/a", "/lib") }, "/a"},
		{"a level in the middle was replaced by a link", func(m mountFS) { m.link("/a/b", "/lib") }, "/a/b"},
		{"the link of the image points elsewhere", func(m mountFS) { m.dir("/other").link("/lib64", "/other") }, "/lib64"},
		{"a link became a directory", func(m mountFS) { m["/lib64"] = container.PathStat{Mode: fs.ModeDir | 0o755} }, "/lib64"},
		// the daemon makes a missing level again, as root 0755, when it lays the mounts
		{"a level that was gone is a directory again", func(m mountFS) { m["/a/b"] = container.PathStat{Mode: fs.ModeDir | 0o755} }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			now := mountFS{}
			maps.Copy(now, before)
			tc.change(now)
			f := newFakeDaemon()
			now.install(f)
			f.on("CopyFromContainer", func(fakeCall) (any, error) {
				return archiveAnswer(t, container.PathStat{}, tarEntry{Name: "mount-targets", Mode: 0o444, Body: recordBody(bodies)}), nil
			})
			err := mountTestRuntime(f).compareMountTargets(t.Context(), inst)
			if tc.level == "" {
				if err != nil {
					t.Fatalf("the comparison refused: %v", err)
				}
				if got := statedPaths(f); !slices.Equal(got, []string{"/lib64", "/lib/x", "/a", "/a/b"}) {
					t.Errorf("every level is looked at, got %v", got)
				}
				return
			}
			if !errors.Is(err, sandbox.ErrMountNotAllowed) {
				t.Fatalf("the error is %v, want ErrMountNotAllowed", err)
			}
			if !strings.Contains(err.Error(), fmt.Sprintf("level %q", tc.level)) {
				t.Errorf("the error %q does not name level %s", err, tc.level)
			}
		})
	}

	t.Run("a level that is no longer a directory", func(t *testing.T) {
		t.Parallel()
		// the daemon refuses every archive call while it lays the mount below the level
		f := newFakeDaemon()
		f.fail("ContainerStatPath", errStatWithoutText)
		f.answerStatus("CopyFromContainer", 500)
		f.fail("CopyFromContainer", daemonAnswer("Error response from daemon: lstat /var/lib/docker/rootfs/overlayfs/abc/a/b: not a directory", errdefs.ErrInternal))
		err := mountTestRuntime(f).compareMountTargets(t.Context(), inst)
		if !errors.Is(err, sandbox.ErrMountNotAllowed) || errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("the error is %v, want ErrMountNotAllowed alone", err)
		}
		if !strings.Contains(err.Error(), `mount target "/a/b"`) {
			t.Errorf("the error %q does not name the target /a/b", err)
		}
	})
	t.Run("a target the record does not hold", func(t *testing.T) {
		t.Parallel()
		f := newFakeDaemon()
		before.install(f)
		f.on("CopyFromContainer", func(fakeCall) (any, error) {
			return archiveAnswer(t, container.PathStat{}, tarEntry{Name: "mount-targets", Mode: 0o444, Body: "{}"}), nil
		})
		err := mountTestRuntime(f).compareMountTargets(t.Context(), mountInstance("/a"))
		if !errors.Is(err, sandbox.ErrMountNotAllowed) || !strings.Contains(err.Error(), `"/a"`) {
			t.Errorf("the error is %v", err)
		}
	})
}

// TestAMissingRecordIsMountNotAllowed checks that a record that is missing or cannot be decoded is
// ErrMountNotAllowed without looking at any level, while another failure to read it is the
// runtime's.
func TestAMissingRecordIsMountNotAllowed(t *testing.T) {
	t.Parallel()
	t.Run("the file does not exist", func(t *testing.T) {
		t.Parallel()
		f := newFakeDaemon()
		f.fail("CopyFromContainer", errdefs.ErrNotFound)
		err := mountTestRuntime(f).compareMountTargets(t.Context(), mountInstance("/work"))
		if !errors.Is(err, sandbox.ErrMountNotAllowed) || errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("the error is %v, want ErrMountNotAllowed alone", err)
		}
		if n := len(f.received("ContainerStatPath")); n != 0 {
			t.Errorf("%d levels were looked at without a record", n)
		}
	})
	t.Run("through Ensure the refusal carries no mount", func(t *testing.T) {
		t.Parallel()
		w := newEnsureWorld(t, nil)
		ensureStates[3].setup(w)
		delete(w.files, mountTargetRecordPath)
		mountFS{}.dir("/work").install(w.d)
		inst := w.instance()
		inst.Mounts = []sandbox.Mount{{Source: "src", SubPath: "x", Target: "/work"}}
		_, err := w.ensure(inst)
		if got, ok := refusedMount(err); !errors.Is(err, sandbox.ErrMountNotAllowed) || !ok || got != (sandbox.Mount{}) {
			t.Fatalf("Ensure = %v carrying %+v (%v), want ErrMountNotAllowed carrying no mount", err, got, ok)
		}
	})
	t.Run("the file cannot be decoded", func(t *testing.T) {
		t.Parallel()
		f := newFakeDaemon()
		f.on("CopyFromContainer", func(fakeCall) (any, error) {
			return archiveAnswer(t, container.PathStat{}, tarEntry{Name: "mount-targets", Mode: 0o444, Body: "not json"}), nil
		})
		err := mountTestRuntime(f).compareMountTargets(t.Context(), mountInstance("/work"))
		if !errors.Is(err, sandbox.ErrMountNotAllowed) {
			t.Fatalf("the error is %v", err)
		}
	})
	t.Run("another failure is the runtime's", func(t *testing.T) {
		t.Parallel()
		f := newFakeDaemon()
		f.fail("CopyFromContainer", errdefs.ErrUnavailable)
		err := mountTestRuntime(f).compareMountTargets(t.Context(), mountInstance("/work"))
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("the error is %v", err)
		}
	})
}

// TestALevelNoLongerADirectoryIsMountNotAllowed checks that the daemon's refusal to lay a mount
// whose location has a level that is no longer a directory names the mount's target.
func TestALevelNoLongerADirectoryIsMountNotAllowed(t *testing.T) {
	t.Parallel()
	const rootfs = "/var/lib/docker/rootfs/overlayfs/abc"
	inst := mountInstance("/work", "/mnt-swap/mid/data")
	for _, step := range []struct {
		name string
		run  func(*dockerRuntime, context.Context, sandbox.Instance) error
	}{
		{"the resolution", (*dockerRuntime).prepareMountTargets},
		{"the comparison", (*dockerRuntime).compareMountTargets},
	} {
		t.Run(step.name, func(t *testing.T) {
			t.Parallel()
			check := func(getErr error) error {
				f := newFakeDaemon()
				f.fail("ContainerStatPath", errStatWithoutText)
				f.answerStatus("CopyFromContainer", 500)
				f.fail("CopyFromContainer", getErr)
				err := step.run(mountTestRuntime(f), t.Context(), inst)
				if n := len(f.received("CopyToContainer")); n != 0 {
					t.Errorf("%d archives were put after the refusal", n)
				}
				return err
			}

			err := check(daemonAnswer("lstat "+rootfs+"/mnt-swap/mid/data: not a directory", errdefs.ErrInternal))
			if !errors.Is(err, sandbox.ErrMountNotAllowed) || errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Fatalf("the error is %v, want ErrMountNotAllowed alone", err)
			}
			if !strings.Contains(err.Error(), `mount target "/mnt-swap/mid/data"`) {
				t.Errorf("the error %q does not name the target", err)
			}

			for _, other := range []error{
				daemonAnswer("lstat "+rootfs+"/elsewhere/data: not a directory", errdefs.ErrInternal),
				daemonAnswer("lstat "+rootfs+"/mnt-swap/mid/data: input/output error", errdefs.ErrInternal),
				errors.New("lstat " + rootfs + "/mnt-swap/mid/data: not a directory"),
			} {
				err := check(other)
				if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || errors.Is(err, sandbox.ErrMountNotAllowed) {
					t.Errorf("%q gave %v, want ErrRuntimeUnavailable", other, err)
				}
			}
		})
	}
}
