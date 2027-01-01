package docker

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/sandbox"
)

// prestartPut is one archive the backend put into the fake container: where, and what.
type prestartPut struct {
	Dest    string
	Entries []prestartPutEntry
}

type prestartPutEntry struct {
	Name     string
	Mode     int64
	UID, GID int
	Dir      bool
	Body     string
	Link     string
}

// prestartWorld is a fake container's file system as far as the pre-start code looks at it: the
// archive the daemon answers for each path, and every archive put into it.
type prestartWorld struct {
	t       *testing.T
	d       *fakeDaemon
	rt      *dockerRuntime
	files   map[string][]tarEntry
	mu      sync.Mutex
	puts    []prestartPut
	getList []string
}

var prestartIdentity = sandbox.User{UID: 1000, GID: 1001}

const prestartContainer = "speed-prod-" + testSandbox

var prestartProgram = []byte("the supervisor program of the test")

func prestartDigest(program []byte) string {
	sum := sha256.Sum256(program)
	return hex.EncodeToString(sum[:])
}

// newPrestartWorld builds a container whose root is a directory owned by root with mode 0755 and
// whose record directory is a directory; nothing else exists.
func newPrestartWorld(t *testing.T) *prestartWorld {
	t.Helper()
	w := &prestartWorld{t: t, d: newFakeDaemon(), files: map[string][]tarEntry{}}
	logger, _ := newLogCapture()
	w.rt = newDockerRuntime(w.d, "prod", logger)
	w.files["/"] = []tarEntry{{Name: "/", Dir: true, Mode: 0o755}}
	w.files[sandbox.RecordDir] = []tarEntry{{Name: ".speed-sandbox-record/", Dir: true, Mode: 0o755}}
	w.d.on("CopyFromContainer", func(c fakeCall) (any, error) {
		path := c.Args[1].(client.CopyFromContainerOptions).SourcePath
		w.lock()
		w.getList = append(w.getList, path)
		entries, ok := w.files[path]
		w.unlock()
		if !ok {
			return nil, fmt.Errorf("no such path: %w", errdefs.ErrNotFound)
		}
		return archiveAnswer(t, container.PathStat{}, entries...), nil
	})
	w.d.on("CopyToContainer", func(c fakeCall) (any, error) {
		opts := c.Args[1].(client.CopyToContainerOptions)
		put := prestartPut{Dest: opts.DestinationPath}
		reader := tar.NewReader(opts.Content)
		for {
			h, err := reader.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Errorf("the archive put is not a tar stream: %v", err)
				break
			}
			body, _ := io.ReadAll(reader)
			put.Entries = append(put.Entries, prestartPutEntry{
				Name: h.Name, Mode: h.Mode, UID: h.Uid, GID: h.Gid, Dir: h.Typeflag == tar.TypeDir, Body: string(body),
				Link: h.Linkname,
			})
		}
		w.lock()
		w.puts = append(w.puts, put)
		w.unlock()
		return nil, nil
	})
	return w
}

func (w *prestartWorld) lock()   { w.mu.Lock() }
func (w *prestartWorld) unlock() { w.mu.Unlock() }

func (w *prestartWorld) instance() sandbox.Instance {
	return sandbox.Instance{
		SandboxID:  testSandbox,
		User:       prestartIdentity,
		Generation: 7,
		Supervisor: map[string][]byte{"amd64": prestartProgram, "arm64": []byte("another program")},
	}
}

func (w *prestartWorld) prepare(inst sandbox.Instance) error {
	return w.rt.prepareContainerForStart(w.t.Context(), prestartContainer, inst, "amd64", nil)
}

func (w *prestartWorld) putCount() int {
	w.lock()
	defer w.unlock()
	return len(w.puts)
}

// supervisorDirWith sets up sandbox.SupervisorDir as a directory with the given entries below it,
// names relative to it.
func (w *prestartWorld) supervisorDirWith(dir tarEntry, below ...tarEntry) {
	dir.Name, dir.Dir = ".speed-sandbox/", true
	entries := []tarEntry{dir}
	for _, e := range below {
		e.Name = ".speed-sandbox/" + e.Name
		entries = append(entries, e)
	}
	w.files[sandbox.SupervisorDir] = entries
}

// TestPreStartRefusesARootTheIdentityCanWrite checks that a container whose root directory the run
// identity can write, as owner, by group or through others, is refused with ErrImageUnusable before
// anything is put into it.
func TestPreStartRefusesARootTheIdentityCanWrite(t *testing.T) {
	cases := map[string]tarEntry{
		"the owner":       {UID: 1000, GID: 0, Mode: 0o755},
		"the group":       {UID: 0, GID: 1001, Mode: 0o775},
		"everyone":        {UID: 0, GID: 0, Mode: 0o757},
		"the owner alone": {UID: 1000, GID: 0, Mode: 0o555},
	}
	for name, root := range cases {
		t.Run(name, func(t *testing.T) {
			w := newPrestartWorld(t)
			root.Name, root.Dir = "/", true
			w.files["/"] = []tarEntry{root}
			err := w.prepare(w.instance())
			if !errors.Is(err, sandbox.ErrImageUnusable) {
				t.Fatalf("a root %s can write was accepted: %v", name, err)
			}
			if n := w.putCount(); n != 0 {
				t.Errorf("%d archives were put into an unusable container", n)
			}
		})
	}

	t.Run("a group that cannot write is fine", func(t *testing.T) {
		w := newPrestartWorld(t)
		w.files["/"] = []tarEntry{{Name: "/", Dir: true, UID: 0, GID: 1001, Mode: 0o755}}
		if err := w.prepare(w.instance()); err != nil {
			t.Fatal(err)
		}
	})
}

// TestPreStartSkipsTheRootCheckForUIDZero checks that the writability checks of the root and the
// supervisor directories do not apply when the run identity is uid 0.
func TestPreStartSkipsTheRootCheckForUIDZero(t *testing.T) {
	w := newPrestartWorld(t)
	w.files["/"] = []tarEntry{{Name: "/", Dir: true, UID: 0, GID: 0, Mode: 0o777}}
	inst := w.instance()
	inst.User = sandbox.User{UID: 0, GID: 0}
	if err := w.prepare(inst); err != nil {
		t.Fatalf("a world-writable root with a uid 0 identity: %v", err)
	}

	w = newPrestartWorld(t)
	w.supervisorDirWith(tarEntry{Mode: 0o755}, tarEntry{Name: prestartDigest(prestartProgram), Dir: true, Mode: 0o755})
	if err := w.prepare(inst); err != nil {
		t.Fatalf("root-owned supervisor directories with a uid 0 identity: %v", err)
	}
}

// TestPreStartChecksSupervisorDirAndDigestDirs checks that a supervisor or digest directory that is
// is not owned by root or can be written by the run identity is refused with ErrImageUnusable
// before anything is put in, while regular files and deeper entries are ignored.
func TestPreStartChecksSupervisorDirAndDigestDirs(t *testing.T) {
	digest := prestartDigest(prestartProgram)
	good := tarEntry{Mode: 0o755}
	refused := map[string]func(w *prestartWorld){
		"the directory belongs to the identity": func(w *prestartWorld) {
			w.supervisorDirWith(tarEntry{UID: 1000, Mode: 0o755})
		},
		"the directory belongs to another user": func(w *prestartWorld) {
			w.supervisorDirWith(tarEntry{UID: 5, Mode: 0o755})
		},
		"the group of the identity can write the directory": func(w *prestartWorld) {
			w.supervisorDirWith(tarEntry{GID: 1001, Mode: 0o775})
		},
		"everyone can write the directory": func(w *prestartWorld) {
			w.supervisorDirWith(tarEntry{Mode: 0o777})
		},
		"the directory is a regular file": func(w *prestartWorld) {
			w.files[sandbox.SupervisorDir] = []tarEntry{{Name: ".speed-sandbox", Mode: 0o755, Body: "x"}}
		},
		"the directory is a symbolic link": func(w *prestartWorld) {
			w.files[sandbox.SupervisorDir] = []tarEntry{{Name: ".speed-sandbox", Mode: 0o777, Linkname: "/tmp"}}
		},
		"a digest directory belongs to the identity": func(w *prestartWorld) {
			w.supervisorDirWith(good, tarEntry{Name: "aaaa/", Dir: true, UID: 1000, Mode: 0o755})
		},
		"a digest directory belongs to another user": func(w *prestartWorld) {
			w.supervisorDirWith(good, tarEntry{Name: "aaaa/", Dir: true, UID: 5, Mode: 0o755})
		},
		"a digest directory is writable by its group": func(w *prestartWorld) {
			w.supervisorDirWith(good, tarEntry{Name: "aaaa/", Dir: true, GID: 1001, Mode: 0o770})
		},
		"a digest directory is writable by everyone": func(w *prestartWorld) {
			w.supervisorDirWith(good, tarEntry{Name: "aaaa/", Dir: true, Mode: 0o757})
		},
		"the digest directory of the wanted program is writable": func(w *prestartWorld) {
			w.supervisorDirWith(good, tarEntry{Name: digest + "/", Dir: true, Mode: 0o777})
		},
	}
	for name, arrange := range refused {
		t.Run(name, func(t *testing.T) {
			w := newPrestartWorld(t)
			arrange(w)
			err := w.prepare(w.instance())
			if !errors.Is(err, sandbox.ErrImageUnusable) {
				t.Fatalf("got %v, want ErrImageUnusable", err)
			}
			if n := w.putCount(); n != 0 {
				t.Errorf("%d archives were put before the inspection refused", n)
			}
		})
	}

	t.Run("regular files and deeper entries are not digest directories", func(t *testing.T) {
		w := newPrestartWorld(t)
		w.supervisorDirWith(good,
			tarEntry{Name: "generation", Mode: 0o666, UID: 1000, Body: "3"},
			tarEntry{Name: "mount-targets", Mode: 0o666, UID: 1000, Body: "{}"},
			tarEntry{Name: "bbbb/", Dir: true, Mode: 0o755},
			tarEntry{Name: "bbbb/deeper/", Dir: true, UID: 1000, Mode: 0o777},
			tarEntry{Name: "bbbb/supervisor", Mode: 0o555},
		)
		if err := w.prepare(w.instance()); err != nil {
			t.Fatal(err)
		}
	})
}

// TestPreStartRefusesASupervisorDirEntryThatIsNotAFileOrDirectory checks that an entry directly
// below sandbox.SupervisorDir that is a symbolic link or of another type is refused before
// anything is put in.
func TestPreStartRefusesASupervisorDirEntryThatIsNotAFileOrDirectory(t *testing.T) {
	digest := prestartDigest(prestartProgram)
	good := tarEntry{Mode: 0o755}
	refused := map[string]func(w *prestartWorld){
		"the digest directory of the wanted program is a symbolic link": func(w *prestartWorld) {
			link := tarEntry{Name: digest, Mode: 0o777, Linkname: "/tmp/evil"}
			w.supervisorDirWith(good, link)
			w.files[sandbox.SupervisorDir+"/"+digest] = []tarEntry{link}
		},
		"another entry is a symbolic link": func(w *prestartWorld) {
			w.supervisorDirWith(good, tarEntry{Name: "aaaa", Mode: 0o777, Linkname: "/tmp/evil"})
		},
		"an entry is a named pipe": func(w *prestartWorld) {
			w.supervisorDirWith(good, tarEntry{Name: "aaaa", Mode: 0o644, Type: tar.TypeFifo})
		},
		"an entry is a hard link": func(w *prestartWorld) {
			w.supervisorDirWith(good, tarEntry{Name: "aaaa", Mode: 0o644, Linkname: ".speed-sandbox/generation", Type: tar.TypeLink})
		},
	}
	for name, arrange := range refused {
		t.Run(name, func(t *testing.T) {
			w := newPrestartWorld(t)
			arrange(w)
			err := w.prepare(w.instance())
			if !errors.Is(err, sandbox.ErrImageUnusable) {
				t.Fatalf("got %v, want ErrImageUnusable", err)
			}
			if n := w.putCount(); n != 0 {
				t.Errorf("%d archives were put", n)
			}
		})
	}
}

// TestAnExistingSupervisorCopyTheIdentityCanWriteIsRefused checks that a copy owned by root with
// the right content is refused when the run identity can write it, and accepted for uid 0.
func TestAnExistingSupervisorCopyTheIdentityCanWriteIsRefused(t *testing.T) {
	digest := prestartDigest(prestartProgram)
	arrange := func(w *prestartWorld, copyOf tarEntry) {
		copyOf.Name, copyOf.Body = "supervisor", string(prestartProgram)
		w.supervisorDirWith(tarEntry{Mode: 0o755}, tarEntry{Name: digest + "/", Dir: true, Mode: 0o755})
		w.files[sandbox.SupervisorPath(digest)] = []tarEntry{copyOf}
	}
	for name, copyOf := range map[string]tarEntry{
		"everyone can write it":             {Mode: 0o666},
		"the identity's group can write it": {GID: 1001, Mode: 0o575},
	} {
		t.Run(name, func(t *testing.T) {
			w := newPrestartWorld(t)
			arrange(w, copyOf)
			if err := w.prepare(w.instance()); !errors.Is(err, sandbox.ErrImageUnusable) {
				t.Fatalf("before a start: got %v, want ErrImageUnusable", err)
			}
			if err := w.rt.placeSupervisorIntoRunningContainer(t.Context(), prestartContainer, w.instance(), "amd64"); !errors.Is(err, sandbox.ErrImageUnusable) {
				t.Fatalf("a running container: got %v, want ErrImageUnusable", err)
			}
			if n := w.putCount(); n != 0 {
				t.Errorf("%d archives were put", n)
			}
		})
	}

	t.Run("another group that can write it is fine", func(t *testing.T) {
		w := newPrestartWorld(t)
		arrange(w, tarEntry{GID: 5, Mode: 0o575})
		if err := w.prepare(w.instance()); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("a uid 0 identity accepts a copy root owns", func(t *testing.T) {
		w := newPrestartWorld(t)
		arrange(w, tarEntry{Mode: 0o755})
		inst := w.instance()
		inst.User = sandbox.User{UID: 0, GID: 0}
		if err := w.prepare(inst); err != nil {
			t.Fatal(err)
		}
	})
}

// TestPreStartCreatesAMissingSupervisorDir checks that a missing supervisor directory is created
// together with the digest directory and the supervisor program in the first archive put.
func TestPreStartCreatesAMissingSupervisorDir(t *testing.T) {
	w := newPrestartWorld(t)
	if err := w.prepare(w.instance()); err != nil {
		t.Fatal(err)
	}
	digest := prestartDigest(prestartProgram)
	want := prestartPut{Dest: "/", Entries: []prestartPutEntry{
		{Name: ".speed-sandbox/", Dir: true, Mode: 0o755},
		{Name: ".speed-sandbox/" + digest + "/", Dir: true, Mode: 0o755},
		{Name: ".speed-sandbox/" + digest + "/supervisor", Mode: 0o555, Body: string(prestartProgram)},
	}}
	if len(w.puts) == 0 || !equalPut(w.puts[0], want) {
		t.Errorf("the first archive put is %+v, want %+v", w.puts, want)
	}
}

func equalPut(a, b prestartPut) bool {
	return a.Dest == b.Dest && slices.Equal(a.Entries, b.Entries)
}

// TestPreStartRefusesASymlinkedRecordDir checks that a record directory that is a symbolic link is
// refused with ErrImageUnusable before anything is put into the container.
func TestPreStartRefusesASymlinkedRecordDir(t *testing.T) {
	w := newPrestartWorld(t)
	w.files[sandbox.RecordDir] = []tarEntry{{Name: ".speed-sandbox-record", Mode: 0o777, Linkname: "/etc"}}
	err := w.prepare(w.instance())
	if !errors.Is(err, sandbox.ErrImageUnusable) {
		t.Fatalf("got %v, want ErrImageUnusable", err)
	}
	if n := w.putCount(); n != 0 {
		t.Errorf("%d archives were put", n)
	}
}

// TestSupervisorPlacementLeavesExistingCopies checks that placing the supervisor puts only what is
// missing, so an identical existing copy is left alone and a missing digest directory or file is
// added below the existing directory.
func TestSupervisorPlacementLeavesExistingCopies(t *testing.T) {
	digest := prestartDigest(prestartProgram)
	existingCopy := tarEntry{Name: digest + "/supervisor", Mode: 0o555, Body: string(prestartProgram)}

	t.Run("an identical copy is not put again", func(t *testing.T) {
		w := newPrestartWorld(t)
		w.supervisorDirWith(tarEntry{Mode: 0o755}, tarEntry{Name: digest + "/", Dir: true, Mode: 0o755}, existingCopy,
			tarEntry{Name: "other/", Dir: true, Mode: 0o755})
		w.files[sandbox.SupervisorPath(digest)] = []tarEntry{{Name: "supervisor", Mode: 0o555, Body: string(prestartProgram)}}
		w.files[sandbox.CallPath] = []tarEntry{{Name: "call", Mode: 0o755, Body: string(prestartProgram)}}
		if err := w.prepare(w.instance()); err != nil {
			t.Fatal(err)
		}
		for _, p := range w.puts {
			for _, e := range p.Entries {
				if e.Name != "generation" && e.Name != ".speed-scratch/" && e.Name != ".speed-sandbox-record/" {
					t.Errorf("an archive put %+v touched what exists", p)
				}
			}
		}
		if len(w.puts) != 3 {
			t.Errorf("%d archives were put, want the generation, the scratch directory and the record volume only", len(w.puts))
		}
	})

	t.Run("a missing digest directory is put below the existing supervisor directory", func(t *testing.T) {
		w := newPrestartWorld(t)
		w.supervisorDirWith(tarEntry{Mode: 0o755}, tarEntry{Name: "other/", Dir: true, Mode: 0o755})
		if err := w.prepare(w.instance()); err != nil {
			t.Fatal(err)
		}
		want := prestartPut{Dest: sandbox.SupervisorDir, Entries: []prestartPutEntry{
			{Name: digest + "/", Dir: true, Mode: 0o755},
			{Name: digest + "/supervisor", Mode: 0o555, Body: string(prestartProgram)},
		}}
		if !equalPut(w.puts[0], want) {
			t.Errorf("the first archive put is %+v, want %+v", w.puts[0], want)
		}
	})

	t.Run("a missing file is put into the existing digest directory", func(t *testing.T) {
		w := newPrestartWorld(t)
		w.supervisorDirWith(tarEntry{Mode: 0o755}, tarEntry{Name: digest + "/", Dir: true, Mode: 0o755})
		w.files[sandbox.SupervisorDir+"/"+digest] = []tarEntry{{Name: digest + "/", Dir: true, Mode: 0o755}}
		if err := w.prepare(w.instance()); err != nil {
			t.Fatal(err)
		}
		want := prestartPut{Dest: sandbox.SupervisorDir + "/" + digest, Entries: []prestartPutEntry{
			{Name: "supervisor", Mode: 0o555, Body: string(prestartProgram)},
		}}
		if !equalPut(w.puts[0], want) {
			t.Errorf("the first archive put is %+v, want %+v", w.puts[0], want)
		}
	})
}

// TestAMismatchedSupervisorCopyIsImageUnusable checks that an existing supervisor copy with other
// content, another length or owner, or that is a symbolic link is refused with ErrImageUnusable
// instead of being replaced.
func TestAMismatchedSupervisorCopyIsImageUnusable(t *testing.T) {
	digest := prestartDigest(prestartProgram)
	cases := map[string]tarEntry{
		"other content":   {Name: "supervisor", Mode: 0o555, Body: "not the program"},
		"a longer file":   {Name: "supervisor", Mode: 0o555, Body: string(prestartProgram) + "x"},
		"another owner":   {Name: "supervisor", Mode: 0o555, UID: 1000, Body: string(prestartProgram)},
		"a symbolic link": {Name: "supervisor", Mode: 0o777, Linkname: "/bin/sh"},
	}
	for name, existing := range cases {
		t.Run(name, func(t *testing.T) {
			w := newPrestartWorld(t)
			w.supervisorDirWith(tarEntry{Mode: 0o755}, tarEntry{Name: digest + "/", Dir: true, Mode: 0o755})
			w.files[sandbox.SupervisorPath(digest)] = []tarEntry{existing}
			err := w.prepare(w.instance())
			if !errors.Is(err, sandbox.ErrImageUnusable) {
				t.Fatalf("got %v, want ErrImageUnusable", err)
			}
			if n := w.putCount(); n != 0 {
				t.Errorf("%d archives were put", n)
			}
		})
	}
}

// TestNoSupervisorForTheArchitecture checks that an instance with no supervisor program for the
// image's architecture, or an empty one, is ErrSupervisorUnavailable both before a start and for a
// running container.
func TestNoSupervisorForTheArchitecture(t *testing.T) {
	for name, supervisor := range map[string]map[string][]byte{
		"none at all":          nil,
		"another architecture": {"arm64": []byte("x")},
		"an empty program":     {"amd64": {}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newPrestartWorld(t)
			inst := w.instance()
			inst.Supervisor = supervisor
			if err := w.prepare(inst); !errors.Is(err, sandbox.ErrSupervisorUnavailable) {
				t.Fatalf("got %v, want ErrSupervisorUnavailable", err)
			}
			if err := w.rt.placeSupervisorIntoRunningContainer(t.Context(), prestartContainer, inst, "amd64"); !errors.Is(err, sandbox.ErrSupervisorUnavailable) {
				t.Fatalf("a running container: got %v, want ErrSupervisorUnavailable", err)
			}
			if n := w.putCount(); n != 0 {
				t.Errorf("%d archives were put", n)
			}
		})
	}
}

// TestGenerationIsWrittenBeforeEachStart checks that every start writes the instance's generation
// after the supervisor is placed and the container inspected, and that a running container gets
// neither a generation nor an inspection.
func TestGenerationIsWrittenBeforeEachStart(t *testing.T) {
	w := newPrestartWorld(t)
	for _, generation := range []int64{7, 12, 0} {
		inst := w.instance()
		inst.Generation = generation
		before := w.putCount()
		if err := w.prepare(inst); err != nil {
			t.Fatal(err)
		}
		var found *prestartPut
		for i := before; i < w.putCount(); i++ {
			if w.puts[i].Dest == sandbox.SupervisorDir && w.puts[i].Entries[0].Name == "generation" {
				found = &w.puts[i]
			}
		}
		if found == nil || len(found.Entries) != 1 {
			t.Fatalf("generation %d: the archives put are %+v", generation, w.puts[before:])
		}
		got := found.Entries[0]
		want := prestartPutEntry{Name: "generation", Mode: 0o444, Body: strconv.FormatInt(generation, 10)}
		if got != want {
			t.Errorf("generation %d: the entry is %+v, want %+v", generation, got, want)
		}
	}

	t.Run("not before the supervisor is placed and the container is inspected", func(t *testing.T) {
		w := newPrestartWorld(t)
		if err := w.prepare(w.instance()); err != nil {
			t.Fatal(err)
		}
		names := make([]string, len(w.puts))
		for i, p := range w.puts {
			names[i] = p.Dest + " " + p.Entries[0].Name
		}
		want := []string{"/ .speed-sandbox/", sandbox.SupervisorDir + " call", sandbox.SupervisorDir + " generation", "/ .speed-scratch/", "/ .speed-sandbox-record/"}
		if !slices.Equal(names, want) {
			t.Errorf("the archives were put to %v, want the supervisor, the call program, the generation, the scratch directory and the record volume in that order", names)
		}
	})

	t.Run("a running container gets no generation and no inspection", func(t *testing.T) {
		w := newPrestartWorld(t)
		w.files["/"] = []tarEntry{{Name: "/", Dir: true, UID: 1000, Mode: 0o777}}
		if err := w.rt.placeSupervisorIntoRunningContainer(t.Context(), prestartContainer, w.instance(), "amd64"); err != nil {
			t.Fatal(err)
		}
		for _, p := range w.puts {
			for _, e := range p.Entries {
				if e.Name == "generation" || e.Name == ".speed-sandbox-record/" {
					t.Errorf("a running container was given %+v", p)
				}
			}
		}
		if len(w.puts) != 2 {
			t.Errorf("%d archives were put, want the supervisor and the call program only", len(w.puts))
		}
		if slices.Contains(w.getList, "/") || slices.Contains(w.getList, sandbox.RecordDir) {
			t.Errorf("a running container was inspected: %v", w.getList)
		}
	})
}

// TestRecordVolumeRootGoesToTheIdentity checks that the root of the record volume is handed to the
// run identity as the last archive put before a start.
func TestRecordVolumeRootGoesToTheIdentity(t *testing.T) {
	w := newPrestartWorld(t)
	if err := w.prepare(w.instance()); err != nil {
		t.Fatal(err)
	}
	last := w.puts[len(w.puts)-1]
	want := prestartPut{Dest: "/", Entries: []prestartPutEntry{{Name: ".speed-sandbox-record/", Dir: true, Mode: 0o755, UID: 1000, GID: 1001}}}
	if !equalPut(last, want) {
		t.Errorf("the last archive put is %+v, want %+v", last, want)
	}
}

// scratchPuts are the archives put to the root directory that carry the scratch directory.
func (w *prestartWorld) scratchPuts() []prestartPut {
	w.lock()
	defer w.unlock()
	var out []prestartPut
	for _, p := range w.puts {
		for _, e := range p.Entries {
			if e.Name == ".speed-scratch/" {
				out = append(out, p)
			}
		}
	}
	return out
}

// TestPreStartPutsTheScratchDirForTheIdentity checks that every start puts the scratch directory as
// a directory entry of the root directory owned by the run identity with mode 0700, for a uid 0
// identity as well.
func TestPreStartPutsTheScratchDirForTheIdentity(t *testing.T) {
	for name, identity := range map[string]sandbox.User{
		"an ordinary identity": prestartIdentity,
		"a uid 0 identity":     {UID: 0, GID: 0},
	} {
		t.Run(name, func(t *testing.T) {
			w := newPrestartWorld(t)
			inst := w.instance()
			inst.User = identity
			if err := w.prepare(inst); err != nil {
				t.Fatal(err)
			}
			want := prestartPut{Dest: "/", Entries: []prestartPutEntry{
				{Name: ".speed-scratch/", Dir: true, Mode: 0o700, UID: int(identity.UID), GID: int(identity.GID)},
			}}
			if got := w.scratchPuts(); len(got) != 1 || !equalPut(got[0], want) {
				t.Errorf("the archives put for the scratch directory are %+v, want one %+v", got, want)
			}
		})
	}
}

// TestPreStartRepairsAnExistingScratchDir checks that a scratch directory that exists with another
// owner and mode is met by the same put as one that is missing, so the daemon sets its owner and
// mode again.
func TestPreStartRepairsAnExistingScratchDir(t *testing.T) {
	for name, existing := range map[string]tarEntry{
		"another owner":   {Name: ".speed-scratch/", Dir: true, UID: 0, GID: 0, Mode: 0o700},
		"another mode":    {Name: ".speed-scratch/", Dir: true, UID: 1000, GID: 1001, Mode: 0o777},
		"both":            {Name: ".speed-scratch/", Dir: true, UID: 5, GID: 6, Mode: 0o755},
		"the right state": {Name: ".speed-scratch/", Dir: true, UID: 1000, GID: 1001, Mode: 0o700},
	} {
		t.Run(name, func(t *testing.T) {
			w := newPrestartWorld(t)
			w.files[sandbox.ScratchDir] = []tarEntry{existing}
			if err := w.prepare(w.instance()); err != nil {
				t.Fatal(err)
			}
			want := prestartPut{Dest: "/", Entries: []prestartPutEntry{
				{Name: ".speed-scratch/", Dir: true, Mode: 0o700, UID: 1000, GID: 1001},
			}}
			if got := w.scratchPuts(); len(got) != 1 || !equalPut(got[0], want) {
				t.Errorf("the archives put for the scratch directory are %+v, want one %+v", got, want)
			}
		})
	}
}

// TestPreStartRefusesAScratchDirOfAnotherType checks that a scratch directory path that holds a
// regular file, a symbolic link or another type is refused with ErrImageUnusable naming it, before
// anything is put into the container.
func TestPreStartRefusesAScratchDirOfAnotherType(t *testing.T) {
	for name, existing := range map[string]tarEntry{
		"a regular file":  {Name: ".speed-scratch", Mode: 0o644, Body: "x"},
		"a symbolic link": {Name: ".speed-scratch", Mode: 0o777, Linkname: "/etc"},
		"a named pipe":    {Name: ".speed-scratch", Mode: 0o644, Type: tar.TypeFifo},
		"a symbolic link to a directory of the identity": {Name: ".speed-scratch", Mode: 0o777, UID: 1000, Linkname: "/work"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newPrestartWorld(t)
			w.files[sandbox.ScratchDir] = []tarEntry{existing}
			err := w.prepare(w.instance())
			if !errors.Is(err, sandbox.ErrImageUnusable) {
				t.Fatalf("got %v, want ErrImageUnusable", err)
			}
			if !strings.Contains(err.Error(), sandbox.ScratchDir) {
				t.Errorf("the error %q does not name %s", err, sandbox.ScratchDir)
			}
			if n := w.putCount(); n != 0 {
				t.Errorf("%d archives were put before the refusal", n)
			}
		})
	}
}

// TestScratchDirNotPutIntoARunningContainer checks that a container that runs is neither inspected
// for the scratch directory nor given one.
func TestScratchDirNotPutIntoARunningContainer(t *testing.T) {
	w := newPrestartWorld(t)
	w.files[sandbox.ScratchDir] = []tarEntry{{Name: ".speed-scratch", Mode: 0o644}}
	if err := w.rt.placeSupervisorIntoRunningContainer(t.Context(), prestartContainer, w.instance(), "amd64"); err != nil {
		t.Fatal(err)
	}
	if got := w.scratchPuts(); len(got) != 0 {
		t.Errorf("a running container was given the scratch directory: %+v", got)
	}
	if slices.Contains(w.getList, sandbox.ScratchDir) {
		t.Errorf("a running container was inspected for the scratch directory: %v", w.getList)
	}
}

// prestartPasswd ends without a newline and holds a line whose third field is not a number.
const prestartPasswd = "root:x:0:0:root:/root:/bin/sh\n+agent::::::\nnobody:x:65534:65534::/:/sbin/nologin"

// prestartPasswdLine is the entry preparedInstance adds for prestartIdentity.
const prestartPasswdLine = "agent:x:1000:1001::/.speed-scratch:/bin/sh\n"

func (w *prestartWorld) preparedInstance() sandbox.Instance {
	inst := w.instance()
	inst.Preparation = sandbox.Preparation{
		Passwd: &sandbox.PasswdEntry{Name: "agent", Home: sandbox.ScratchDir, Shell: "/bin/sh"},
		Links:  []sandbox.Link{{Name: "git", Target: "/opt/tools/bin/git"}},
	}
	return inst
}

// dirs sets up each path as a directory owned by root with mode 0755.
func (w *prestartWorld) dirs(paths ...string) {
	for _, p := range paths {
		w.files[p] = []tarEntry{{Name: p[strings.LastIndex(p, "/")+1:] + "/", Dir: true, Mode: 0o755}}
	}
}

// preparationPuts prepares inst and returns the archives put after those a start without
// preparation items puts into the same container.
func (w *prestartWorld) preparationPuts(inst sandbox.Instance) []prestartPut {
	w.t.Helper()
	base := newPrestartWorld(w.t)
	if err := base.prepare(base.instance()); err != nil {
		w.t.Fatal(err)
	}
	if err := w.prepare(inst); err != nil {
		w.t.Fatalf("preparing the container: %v", err)
	}
	w.lock()
	defer w.unlock()
	return w.puts[base.putCount():]
}

// TestPreparationIsWrittenAfterTheOtherPuts checks that the passwd entry is appended to a copy of
// /etc/passwd that keeps its owner, group and mode, that a missing /etc and the missing levels of
// LinkDir are made as root, and that both are put after everything else.
func TestPreparationIsWrittenAfterTheOtherPuts(t *testing.T) {
	links := func(dest string, levels ...string) prestartPut {
		put := prestartPut{Dest: dest}
		for _, l := range levels {
			put.Entries = append(put.Entries, prestartPutEntry{Name: l + "/", Mode: 0o755, Dir: true})
		}
		put.Entries = append(put.Entries, prestartPutEntry{Name: strings.TrimPrefix(levels[len(levels)-1]+"/git", "/"), Mode: 0o777, Link: "/opt/tools/bin/git"})
		return put
	}
	t.Run("into an existing passwd", func(t *testing.T) {
		w := newPrestartWorld(t)
		w.dirs("/etc", "/usr")
		w.files["/etc/passwd"] = []tarEntry{{Name: "passwd", GID: 42, Mode: 0o640, Body: prestartPasswd}}
		want := []prestartPut{
			{Dest: "/etc", Entries: []prestartPutEntry{{Name: "passwd", Mode: 0o640, GID: 42, Body: prestartPasswd + "\n" + prestartPasswdLine}}},
			links("/usr", "local", "local/bin"),
		}
		if got := w.preparationPuts(w.preparedInstance()); !slices.EqualFunc(got, want, equalPut) {
			t.Errorf("the preparation put %+v, want %+v", got, want)
		}
	})
	t.Run("into a container without /etc or /usr", func(t *testing.T) {
		w := newPrestartWorld(t)
		want := []prestartPut{
			{Dest: "/", Entries: []prestartPutEntry{{Name: "etc/", Mode: 0o755, Dir: true}, {Name: "etc/passwd", Mode: 0o644, Body: prestartPasswdLine}}},
			links("/", "usr", "usr/local", "usr/local/bin"),
		}
		if got := w.preparationPuts(w.preparedInstance()); !slices.EqualFunc(got, want, equalPut) {
			t.Errorf("the preparation put %+v, want %+v", got, want)
		}
	})
}

// TestPreparationLeavesWhatIsAlreadyThere checks that an entry for the run identity's uid, whatever
// its name, and a link already pointing at the declared target are left as they are.
func TestPreparationLeavesWhatIsAlreadyThere(t *testing.T) {
	w := newPrestartWorld(t)
	w.dirs("/etc", "/usr", "/usr/local", sandbox.LinkDir)
	w.files["/etc/passwd"] = []tarEntry{{Name: "passwd", Mode: 0o644, Body: "other:x:1000:7::/:/bin/sh\nagent:x:12:12::/:/bin/sh\n"}}
	w.files[sandbox.LinkDir+"/git"] = []tarEntry{{Name: "git", Mode: 0o777, Linkname: "/opt/tools/bin/git"}}
	if got := w.preparationPuts(w.preparedInstance()); len(got) != 0 {
		t.Errorf("the preparation put %+v into a container that holds it already", got)
	}
}

// TestPreparationConflictsAreImageUnusable checks that what the preparation cannot write over, or
// an /etc/passwd over 1 MiB, fails with ErrImageUnusable naming it before anything is put.
func TestPreparationConflictsAreImageUnusable(t *testing.T) {
	link := sandbox.LinkDir + "/git"
	cases := map[string]struct {
		setup func(w *prestartWorld)
		names string
	}{
		"a regular file at the link path": {func(w *prestartWorld) { w.files[link] = []tarEntry{{Name: "git", Mode: 0o755, Body: "x"}} }, link},
		"a link to another target":        {func(w *prestartWorld) { w.files[link] = []tarEntry{{Name: "git", Linkname: "/elsewhere"}} }, link},
		"a directory at the link path":    {func(w *prestartWorld) { w.dirs(link) }, link},
		"a passwd name of another uid": {func(w *prestartWorld) {
			w.files["/etc/passwd"] = []tarEntry{{Name: "passwd", Mode: 0o644, Body: "agent:x:77:77::/:/bin/sh\n"}}
		}, `"agent"`},
		"a passwd that is a link":   {func(w *prestartWorld) { w.files["/etc/passwd"] = []tarEntry{{Name: "passwd", Linkname: "/tmp/p"}} }, "/etc/passwd"},
		"an /etc that is a link":    {func(w *prestartWorld) { w.files["/etc"] = []tarEntry{{Name: "etc", Linkname: "/tmp"}} }, "/etc"},
		"a /usr/local that is file": {func(w *prestartWorld) { w.files["/usr/local"] = []tarEntry{{Name: "local", Mode: 0o644}} }, "/usr/local"},
		"a passwd over 1 MiB": {func(w *prestartWorld) {
			w.files["/etc/passwd"] = []tarEntry{{Name: "passwd", Mode: 0o644, Body: strings.Repeat("x", 1<<20+1)}}
		}, "/etc/passwd"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			w := newPrestartWorld(t)
			w.dirs("/etc", "/usr", "/usr/local", sandbox.LinkDir)
			w.files["/etc/passwd"] = []tarEntry{{Name: "passwd", Mode: 0o644, Body: prestartPasswd}}
			tc.setup(w)
			err := w.prepare(w.preparedInstance())
			if !errors.Is(err, sandbox.ErrImageUnusable) || !strings.Contains(err.Error(), tc.names) {
				t.Fatalf("preparing gave %v, want ErrImageUnusable naming %s", err, tc.names)
			}
			if n := w.putCount(); n != 0 {
				t.Errorf("%d archives were put before the refusal", n)
			}
		})
	}
}

// TestPreparationParentsStayWithRoot checks that the new parents of mount targets that lie above a
// path the preparation writes are not handed to the run identity, and that a target resolving to
// such a path is refused.
func TestPreparationParentsStayWithRoot(t *testing.T) {
	add := container.ChangeAdd
	f := newFakeDaemon()
	mountFS{}.dir("/usr", "/usr/local", "/usr/local/lib", "/usr/local/lib/x", "/etc", "/etc/ssl", "/etc/ssl/certs").install(f)
	f.on("ContainerDiff", func(fakeCall) (any, error) {
		return client.ContainerDiffResult{Changes: []container.FilesystemChange{
			{Kind: add, Path: "/usr"},
			{Kind: add, Path: "/usr/local"},
			{Kind: add, Path: "/usr/local/lib"},
			{Kind: add, Path: "/etc"},
			{Kind: add, Path: "/etc/ssl"},
		}}, nil
	})
	inst := mountInstance("/usr/local/lib/x", "/etc/ssl/certs")
	inst.Preparation = (&prestartWorld{}).preparedInstance().Preparation
	if err := mountTestRuntime(f).prepareMountTargets(t.Context(), inst); err != nil {
		t.Fatal(err)
	}
	_, headers, _ := readPut(t, f.received("CopyToContainer")[0])
	var names []string
	for _, h := range headers {
		names = append(names, h.Name)
	}
	if want := []string{"etc/ssl/", "usr/local/lib/"}; !slices.Equal(names, want) {
		t.Errorf("the parents handed to the run identity are %v, want %v", names, want)
	}

	links := sandbox.Preparation{Links: []sandbox.Link{{Name: "git", Target: "/work/git"}}}
	passwd := sandbox.Preparation{Passwd: &sandbox.PasswdEntry{Name: "agent", Home: "/", Shell: "/bin/sh"}}
	for name, tc := range map[string]struct {
		fs          mountFS
		target      string
		preparation sandbox.Preparation
		written     string
	}{
		"a target resolving into the link directory": {
			mountFS{}.dir("/usr", "/usr/local", sandbox.LinkDir, sandbox.LinkDir+"/tool").link("/opt", "/usr/local"), "/opt/bin/tool", links, sandbox.LinkDir,
		},
		"a target resolving to /usr/local": {mountFS{}.dir("/usr", "/usr/local").link("/opt", "/usr"), "/opt/local", links, sandbox.LinkDir},
		"a target resolving to /etc":       {mountFS{}.dir("/etc").link("/cfg", "/etc"), "/cfg", passwd, "/etc/passwd"},
		"a target at the link directory":   {mountFS{}.dir("/usr", "/usr/local", sandbox.LinkDir), sandbox.LinkDir, links, sandbox.LinkDir},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeDaemon()
			tc.fs.install(f)
			inst := mountInstance(tc.target)
			inst.Preparation = tc.preparation
			err := mountTestRuntime(f).prepareMountTargets(t.Context(), inst)
			if !errors.Is(err, sandbox.ErrMountNotAllowed) || !strings.Contains(err.Error(), tc.written) {
				t.Errorf("the target %s gave %v, want ErrMountNotAllowed naming %s", tc.target, err, tc.written)
			}
		})
	}
}

// TestPasswdCommentsTakeNoPart checks that a line starting with "#" neither counts as an entry for
// the uid nor holds the name, as glibc reads /etc/passwd.
func TestPasswdCommentsTakeNoPart(t *testing.T) {
	passwd := "#old:x:1000:1000::/:/bin/sh\n#agent:x:5:5::/:/bin/sh\n"
	got, err := passwdWithEntry([]byte(passwd), "agent", 1000, prestartPasswdLine)
	if err != nil || string(got) != passwd+prestartPasswdLine {
		t.Errorf("passwdWithEntry = %q, %v; want the entry appended after the comments", got, err)
	}
}

// TestPreparationRefusesMalformedItems checks that the backend itself refuses a link name that is
// not one path segment and a passwd field holding a colon or a newline, with ErrInvalidRequest and
// before it puts anything, into a container where LinkDir is missing altogether.
func TestPreparationRefusesMalformedItems(t *testing.T) {
	for name, edit := range map[string]func(p *sandbox.Preparation){
		"a link name that is dot dot":  func(p *sandbox.Preparation) { p.Links[0].Name = ".." },
		"a link name with a slash":     func(p *sandbox.Preparation) { p.Links[0].Name = "../../etc/cron.d/x" },
		"a link name that is a dot":    func(p *sandbox.Preparation) { p.Links[0].Name = "." },
		"an empty link name":           func(p *sandbox.Preparation) { p.Links[0].Name = "" },
		"a passwd name with a colon":   func(p *sandbox.Preparation) { p.Passwd.Name = "a:b" },
		"a passwd home with a newline": func(p *sandbox.Preparation) { p.Passwd.Home = "/h\nroot:x:0:0::/:/bin/sh" },
		"a passwd shell with a colon":  func(p *sandbox.Preparation) { p.Passwd.Shell = "/bin/sh:x" },
	} {
		t.Run(name, func(t *testing.T) {
			w := newPrestartWorld(t)
			inst := w.preparedInstance()
			edit(&inst.Preparation)
			if err := w.prepare(inst); !errors.Is(err, sandbox.ErrInvalidRequest) {
				t.Fatalf("preparing gave %v, want ErrInvalidRequest", err)
			}
			if n := w.putCount(); n != 0 {
				t.Errorf("%d archives were put before the refusal", n)
			}
		})
	}
}
