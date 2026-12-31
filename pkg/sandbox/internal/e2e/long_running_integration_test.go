//go:build integration

package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
)

const (
	journeyLongTenant   = "acme"
	journeyLongKey      = "unit-42"
	journeyLongProject  = "p1"
	journeyLongTarget   = "/srv/work/p1"
	journeyLongSource   = "src/main.txt"
	journeyLongGate     = ".journey-go"
	journeyLongProgress = ".journey-progress"
	journeyLongManifest = "build-manifest.txt"
	journeyLongFinished = "build finished\n"
	// journeyLongLevelEnv steers the log level of every registry opened while it is set.
	journeyLongLevelEnv = journeyConfigPrefix + "_LOG__LEVEL"
	// journeyLongLostWithin bounds how long reconciliation takes to judge a stopped instance lost.
	journeyLongLostWithin = 30 * journeyReconcileInterval
	journeyLongFloodLine  = "0123456789abcde\n"
	journeyLongFloodBytes = 32 << 20
	journeyLongRecordCap  = 16 << 20
)

// journeyLongSecrets are the strings the long-running journey hands the sandbox and its commands,
// none of which may reach a log.
type journeyLongSecrets struct {
	Declared     string
	Changed      string
	Token        string
	ArgvMarker   string
	OutputMarker string
	factors      [2]int
}

func newJourneyLongSecrets() journeyLongSecrets {
	a, b := 100000+mrand.IntN(900000), 100000+mrand.IntN(900000)
	return journeyLongSecrets{
		Declared:   "declared-" + rand.Text(),
		Changed:    "changed-" + rand.Text(),
		Token:      "token-" + rand.Text(),
		ArgvMarker: "journey-argv-" + rand.Text(),
		// The script prints the product, so the marker never appears on its command line.
		OutputMarker: fmt.Sprintf("journey-output-%d", a*b),
		factors:      [2]int{a, b},
	}
}

func (s journeyLongSecrets) all() map[string]string {
	return map[string]string{
		"the declared environment value": s.Declared,
		"the changed environment value":  s.Changed,
		"the access token":               s.Token,
		"the command-line marker":        s.ArgvMarker,
		"the output marker":              s.OutputMarker,
	}
}

func journeyLongDigest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// journeyLongBuildSpec is the stand-in for the hours-long build: it prints the digests of the two
// environment values and the output marker, then a numbered progress line every second until the
// gate file appears in its working directory, then writes the manifest and exits 0.
func journeyLongBuildSpec(key string, s journeyLongSecrets) sandbox.CommandSpec {
	script := strings.Join([]string{
		": " + s.ArgvMarker,
		`printf %s "$JOURNEY_DECLARED" | sha256sum`,
		`printf %s "$JOURNEY_TOKEN" | sha256sum`,
		fmt.Sprintf(`echo "journey-output-$((%d*%d))"`, s.factors[0], s.factors[1]),
		"i=0",
		"while [ ! -e " + journeyLongGate + " ]; do",
		`  i=$((i+1)); echo "progress $i"; echo "$i" > ` + journeyLongProgress + "; sleep 1",
		"done",
		"sha256sum " + journeyLongSource + " > " + journeyLongManifest,
		"echo build finished",
	}, "\n")
	return sandbox.CommandSpec{
		IdempotencyKey: key,
		Argv:           []string{"sh", "-c", script},
		Dir:            journeyLongTarget,
		Env:            map[string]string{"JOURNEY_TOKEN": s.Token},
	}
}

// journeyLongBuildOutput is the whole stdout of the build spec when it printed progress lines up
// to n.
func journeyLongBuildOutput(s journeyLongSecrets, n int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  -\n%s  -\n%s\n", journeyLongDigest(s.Declared), journeyLongDigest(s.Token), s.OutputMarker)
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "progress %d\n", i)
	}
	b.WriteString(journeyLongFinished)
	return b.String()
}

// journeyLongLastProgress returns the highest number of a complete progress line in data.
func journeyLongLastProgress(data []byte) int {
	last := 0
	for line := range strings.Lines(string(data)) {
		rest, ok := strings.CutPrefix(line, "progress ")
		if !ok || !strings.HasSuffix(rest, "\n") {
			continue
		}
		if n, err := strconv.Atoi(strings.TrimSuffix(rest, "\n")); err == nil {
			last = max(last, n)
		}
	}
	return last
}

// journeyLongPrepareProject lays out p1 with one source file under the bed's mount source and
// returns the host directory of p1 and the manifest the build writes for it.
func journeyLongPrepareProject(t *testing.T, bed *journeyBed) (dir, manifest string) {
	t.Helper()
	dir = filepath.Join(bed.MountRoot, journeyLongProject)
	source := filepath.Join(dir, journeyLongSource)
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatalf("making the project directory: %v", err)
	}
	content := "package main // " + rand.Text() + "\n"
	if err := os.WriteFile(source, []byte(content), 0o644); err != nil {
		t.Fatalf("writing the project source: %v", err)
	}
	if os.Getuid() == 0 {
		for _, p := range []string{dir, filepath.Dir(source), source} {
			if err := os.Chown(p, int(bed.User.UID), int(bed.User.GID)); err != nil {
				t.Fatalf("handing %s to %d:%d: %v", p, bed.User.UID, bed.User.GID, err)
			}
		}
	}
	return dir, journeyLongDigest(content) + "  " + journeyLongSource + "\n"
}

// journeyLongDeclaration is the journey's declaration: p1 mounted read-write and the label job=42.
func journeyLongDeclaration(bed *journeyBed, key string) sandbox.Declaration {
	d := bed.declaration(key)
	d.Mounts = []sandbox.Mount{{Source: journeyMountSource, SubPath: journeyLongProject, Target: journeyLongTarget}}
	d.Labels = map[string]string{"job": "42"}
	return d
}

// journeyLongWithin returns ctx bounded by within, scaled by coretest.Scale.
func journeyLongWithin(t *testing.T, ctx context.Context, within time.Duration) context.Context {
	t.Helper()
	bounded, cancel := context.WithTimeout(ctx, coretest.Scale(within))
	t.Cleanup(cancel)
	return bounded
}

// journeyLongAwaitSandbox polls the sandbox until done reports true and returns it; it fails the
// test after within, scaled by coretest.Scale.
func journeyLongAwaitSandbox(t *testing.T, ctx context.Context, s sandbox.Sandboxes, id string, within time.Duration, done func(sandbox.Sandbox) bool) sandbox.Sandbox {
	t.Helper()
	bound := coretest.Scale(within)
	deadline := time.Now().Add(bound)
	for {
		sbx := journeyGet(t, ctx, s, id)
		if done(sbx) {
			return sbx
		}
		if time.Now().After(deadline) {
			t.Fatalf("the sandbox %s is still %s (reason %q) after %s", id, sbx.State, sbx.SuspendReason, bound)
		}
		time.Sleep(journeyPollInterval)
	}
}

// journeyLongHostCounter returns the number in the file at path, or 0 while the file is missing
// or half written.
func journeyLongHostCounter(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0
	}
	return n
}

// journeyLongAwaitHostCounter polls the file at path until its number exceeds past and returns
// it; it fails the test after within, scaled by coretest.Scale.
func journeyLongAwaitHostCounter(t *testing.T, path string, past int, within time.Duration) int {
	t.Helper()
	bound := coretest.Scale(within)
	deadline := time.Now().Add(bound)
	for {
		if n := journeyLongHostCounter(path); n > past {
			return n
		}
		if time.Now().After(deadline) {
			t.Fatalf("the counter in %s did not pass %d within %s", path, past, bound)
		}
		time.Sleep(journeyPollInterval)
	}
}

// journeyLongTouch creates an empty file on the host.
func journeyLongTouch(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatalf("creating %s: %v", path, err)
	}
}

// journeyLongFollower follows one command's stdout from an offset and keeps what it read.
type journeyLongFollower struct {
	r      sandbox.OutputReader
	cancel context.CancelFunc
	buf    []byte
	data   []byte
}

// journeyLongFollow opens the command's stdout at offset for following; reading fails the test
// once within, scaled by coretest.Scale, has passed.
func journeyLongFollow(t *testing.T, ctx context.Context, s sandbox.Sandboxes, commandID string, offset int64, within time.Duration) *journeyLongFollower {
	t.Helper()
	readCtx, cancel := context.WithTimeout(ctx, coretest.Scale(within))
	r, err := s.Output(readCtx, commandID, sandbox.OutputQuery{Stream: sandbox.Stdout, Offset: offset, Follow: true})
	if err != nil {
		cancel()
		t.Fatalf("opening the stdout of the command %s at %d: %v", commandID, offset, err)
	}
	f := &journeyLongFollower{r: r, cancel: cancel, buf: make([]byte, 64<<10)}
	t.Cleanup(f.Close)
	return f
}

// next reads once and returns the number of bytes read and whether the stream has ended.
func (f *journeyLongFollower) next(t *testing.T) (int, bool) {
	t.Helper()
	n, err := f.r.Read(f.buf)
	f.data = append(f.data, f.buf[:n]...)
	if errors.Is(err, io.EOF) {
		return n, true
	}
	if err != nil {
		t.Fatalf("reading the stdout after %d bytes: %v (last bytes %q)", len(f.data), err, journeyLongTail(f.data))
	}
	return n, false
}

// until reads until done reports true for the bytes read so far.
func (f *journeyLongFollower) until(t *testing.T, what string, done func([]byte) bool) {
	t.Helper()
	for !done(f.data) {
		if _, ended := f.next(t); ended && !done(f.data) {
			t.Fatalf("the stdout ended before %s (last bytes %q)", what, journeyLongTail(f.data))
		}
	}
}

// rest reads to the end of the stream and returns the stream offset there.
func (f *journeyLongFollower) rest(t *testing.T) int64 {
	t.Helper()
	for {
		if _, ended := f.next(t); ended {
			return f.r.Offset()
		}
	}
}

// Close closes the reader. It is safe to call more than once.
func (f *journeyLongFollower) Close() {
	_ = f.r.Close()
	f.cancel()
}

func journeyLongTail(data []byte) []byte {
	return data[max(0, len(data)-200):]
}

func journeyLongProgressLines(least int) func([]byte) bool {
	return func(data []byte) bool { return journeyLongLastProgress(data) >= least }
}

// TestJourneyLongRunningWork walks the main path of the long-running work journey, with the
// business process restarted while the build runs.
func TestJourneyLongRunningWork(t *testing.T) {
	// Not parallel: the log level is steered through the process environment.
	t.Setenv(journeyLongLevelEnv, "debug")
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		bed.Settings["tenant-max-sandboxes"] = int64(2)
		secrets := newJourneyLongSecrets()
		project, manifest := journeyLongPrepareProject(t, bed)

		reg1 := bed.open(t)
		ctx := journeyTenant(t, reg1, journeyLongTenant)

		d := journeyLongDeclaration(bed, journeyLongKey)
		d.Env = map[string]string{"JOURNEY_DECLARED": secrets.Declared}
		sbx := journeyCreate(t, ctx, reg1.Sandboxes, d)
		spec := journeyLongBuildSpec("build-1", secrets)
		build, err := reg1.Sandboxes.Run(journeyLongWithin(t, ctx, 2*time.Minute), sbx.ID, spec)
		if err != nil {
			t.Fatalf("running the build: %v", err)
		}
		if build.State != sandbox.CommandRunning {
			t.Fatalf("the build is %s after Run, want %s", build.State, sandbox.CommandRunning)
		}
		before := journeyLongFollow(t, ctx, reg1.Sandboxes, build.ID, 0, 2*time.Minute)
		before.until(t, "the third progress line", journeyLongProgressLines(3))
		recorded := int64(len(before.data))
		before.until(t, "the fifth progress line", journeyLongProgressLines(5))
		pre := bytes.Clone(before.data)
		before.Close()

		reg1.Close(t)
		counter := filepath.Join(project, journeyLongProgress)
		closedAt := journeyLongAwaitHostCounter(t, counter, 0, 30*time.Second)
		journeyLongAwaitHostCounter(t, counter, closedAt+1, 30*time.Second)
		reg2 := bed.open(t)
		ctx = journeyTenant(t, reg2, journeyLongTenant)

		again := journeyCreate(t, ctx, reg2.Sandboxes, d)
		if again.ID != sbx.ID {
			t.Errorf("creating %q again after the restart gave the sandbox %s, want %s", journeyLongKey, again.ID, sbx.ID)
		}
		changed := d
		changed.Env = map[string]string{"JOURNEY_DECLARED": secrets.Changed}
		if other := journeyCreate(t, ctx, reg2.Sandboxes, changed); other.ID != sbx.ID {
			t.Errorf("creating %q with another environment gave the sandbox %s, want %s", journeyLongKey, other.ID, sbx.ID)
		}

		listed, err := reg2.Sandboxes.List(journeyLongWithin(t, ctx, time.Minute), sandbox.ListQuery{Labels: map[string]string{"job": "42"}})
		if err != nil {
			t.Fatalf("listing by label: %v", err)
		}
		if len(listed) != 1 || listed[0].ID != sbx.ID {
			t.Errorf("listing job=42 gave %d sandboxes %v, want only %s", len(listed), listed, sbx.ID)
		}

		rerun, err := reg2.Sandboxes.Run(journeyLongWithin(t, ctx, 2*time.Minute), sbx.ID, spec)
		if err != nil {
			t.Fatalf("running the build again: %v", err)
		}
		if rerun.ID != build.ID {
			t.Errorf("running %q again gave the command %s, want %s", spec.IdempotencyKey, rerun.ID, build.ID)
		}
		if c := journeyCommand(t, ctx, reg2.Sandboxes, build.ID); c.State != sandbox.CommandRunning {
			t.Fatalf("the build is %s (reason %q) after the restart, want %s", c.State, c.Reason, sandbox.CommandRunning)
		}

		after := journeyLongFollow(t, ctx, reg2.Sandboxes, build.ID, recorded, 5*time.Minute)
		fresh := journeyLongAwaitHostCounter(t, counter, closedAt, 30*time.Second) + 1
		after.until(t, fmt.Sprintf("progress line %d", fresh), journeyLongProgressLines(fresh))
		journeyLongTouch(t, filepath.Join(project, journeyLongGate))
		end := after.rest(t)
		post := after.data
		start := end - int64(len(post))
		want := journeyLongBuildOutput(secrets, journeyLongLastProgress(post))
		unread := strings.Index(want, fmt.Sprintf("progress %d\n", closedAt+1))
		switch {
		case start < recorded:
			t.Errorf("reading from %d delivered bytes from %d on", recorded, start)
		case unread < 0 || start > int64(unread):
			t.Errorf("reading from %d delivered bytes from %d on, past progress line %d printed after the registry closed (offset %d)",
				recorded, start, closedAt+1, unread)
		case end != int64(len(want)):
			t.Errorf("the stdout ended at %d, want %d", end, len(want))
		case string(post) != want[start:]:
			t.Errorf("the stdout from %d is %q, want %q", start, post, want[start:])
		}
		if !strings.HasPrefix(want, string(pre)) {
			t.Errorf("the stdout read before the restart is %q, want a prefix of %q", pre, want)
		}

		if c := journeyWaitCommand(t, ctx, reg2.Sandboxes, build.ID, time.Minute); c.Reason != sandbox.ReasonExited || c.ExitCode != 0 {
			t.Errorf("the build finished with reason %q and exit code %d, want %q and 0", c.Reason, c.ExitCode, sandbox.ReasonExited)
		}

		manifestPath := journeyLongTarget + "/" + journeyLongManifest
		if got := journeyReadFile(t, ctx, reg2.Sandboxes, sbx.ID, manifestPath); got != manifest {
			t.Errorf("the manifest is %q, want %q", got, manifest)
		}

		if err = reg2.Sandboxes.Suspend(journeyLongWithin(t, ctx, 2*time.Minute), sbx.ID, sandbox.SuspendOptions{}); err != nil {
			t.Fatalf("suspending: %v", err)
		}
		if got := journeyGet(t, ctx, reg2.Sandboxes, sbx.ID); got.State != sandbox.StateSuspended || got.SuspendReason != sandbox.SuspendRequested {
			t.Errorf("the sandbox is %s (reason %q) after Suspend, want %s (%q)", got.State, got.SuspendReason, sandbox.StateSuspended, sandbox.SuspendRequested)
		}
		if _, err = reg2.Sandboxes.Run(journeyLongWithin(t, ctx, time.Minute), sbx.ID, sandbox.CommandSpec{Argv: []string{"true"}}); !errors.Is(err, sandbox.ErrStateConflict) {
			t.Errorf("Run in the suspended sandbox answered %v, want %v", err, sandbox.ErrStateConflict)
		}
		if _, err = reg2.Sandboxes.ReadFile(journeyLongWithin(t, ctx, time.Minute), sbx.ID, manifestPath); !errors.Is(err, sandbox.ErrStateConflict) {
			t.Errorf("ReadFile in the suspended sandbox answered %v, want %v", err, sandbox.ErrStateConflict)
		}
		if r, outErr := reg2.Sandboxes.Output(journeyLongWithin(t, ctx, time.Minute), build.ID, sandbox.OutputQuery{Stream: sandbox.Stdout}); !errors.Is(outErr, sandbox.ErrStateConflict) {
			if r != nil {
				_ = r.Close()
			}
			t.Errorf("Output in the suspended sandbox answered %v, want %v", outErr, sandbox.ErrStateConflict)
		}

		if err = reg2.Sandboxes.Resume(journeyLongWithin(t, ctx, 5*time.Minute), sbx.ID); err != nil {
			t.Fatalf("resuming: %v", err)
		}
		if got := journeyGet(t, ctx, reg2.Sandboxes, sbx.ID); got.State != sandbox.StateRunning {
			t.Errorf("the sandbox is %s after Resume, want %s", got.State, sandbox.StateRunning)
		}
		if got := journeyReadFile(t, ctx, reg2.Sandboxes, sbx.ID, manifestPath); got != manifest {
			t.Errorf("the manifest is %q after Resume, want %q", got, manifest)
		}

		report := journeyLongTarget + "/test-report.txt"
		tests, err := reg2.Sandboxes.Run(journeyLongWithin(t, ctx, 2*time.Minute), sbx.ID, sandbox.CommandSpec{
			IdempotencyKey: "test-1",
			Argv: []string{"sh", "-c", `printf %s "$JOURNEY_DECLARED" | sha256sum > ` + report +
				"; echo tests passed >> " + report + "; echo journey-tests-ran"},
			Dir:      journeyLongTarget,
			NoOutput: true,
		})
		if err != nil {
			t.Fatalf("running the tests: %v", err)
		}
		if out := journeyReadOutput(t, ctx, reg2.Sandboxes, tests.ID, sandbox.Stdout, 2*time.Minute); out != "" {
			t.Errorf("the tests declared no output but their stdout reads %q", out)
		}
		if c := journeyWaitCommand(t, ctx, reg2.Sandboxes, tests.ID, time.Minute); c.Reason != sandbox.ReasonExited || c.ExitCode != 0 {
			t.Errorf("the tests finished with reason %q and exit code %d, want %q and 0", c.Reason, c.ExitCode, sandbox.ReasonExited)
		}
		wantReport := journeyLongDigest(secrets.Declared) + "  -\ntests passed\n"
		if got := journeyReadFile(t, ctx, reg2.Sandboxes, sbx.ID, report); got != wantReport {
			t.Errorf("the test report is %q, want %q (the environment of the first Create)", got, wantReport)
		}

		if err = reg2.Sandboxes.Destroy(journeyLongWithin(t, ctx, 2*time.Minute), sbx.ID); err != nil {
			t.Fatalf("destroying: %v", err)
		}
		if _, err = reg2.Sandboxes.Get(journeyLongWithin(t, ctx, time.Minute), sbx.ID); !errors.Is(err, sandbox.ErrSandboxNotFound) {
			t.Errorf("Get after Destroy answered %v, want %v", err, sandbox.ErrSandboxNotFound)
		}
		for _, id := range []string{build.ID, tests.ID} {
			if _, err = reg2.Sandboxes.Command(journeyLongWithin(t, ctx, time.Minute), id); !errors.Is(err, sandbox.ErrCommandNotFound) {
				t.Errorf("Command(%s) after Destroy answered %v, want %v", id, err, sandbox.ErrCommandNotFound)
			}
		}
		if got, readErr := os.ReadFile(filepath.Join(project, journeyLongManifest)); readErr != nil || string(got) != manifest {
			t.Errorf("the manifest on the host after Destroy is %q (%v), want %q", got, readErr, manifest)
		}
		next := journeyCreate(t, ctx, reg2.Sandboxes, bed.declaration(journeyLongKey))
		if next.ID == sbx.ID {
			t.Errorf("creating %q after Destroy gave the destroyed sandbox %s again", journeyLongKey, sbx.ID)
		}
		if err = reg2.Sandboxes.Destroy(journeyLongWithin(t, ctx, 2*time.Minute), next.ID); err != nil {
			t.Fatalf("destroying the second sandbox: %v", err)
		}
		observed := journeyObserved(t, reg2.Runtime)
		for _, id := range []string{sbx.ID, next.ID} {
			if _, ok := observed[id]; ok {
				t.Errorf("the runtime still reports the destroyed sandbox %s", id)
			}
		}

		reg2.Close(t)
		journeyLongCheckLogs(t, bed, secrets)
	})
}

// journeyLongCheckLogs fails the test when a log file of the bed carries one of the secrets.
func journeyLongCheckLogs(t *testing.T, bed *journeyBed, secrets journeyLongSecrets) {
	t.Helper()
	files := bed.LogFiles()
	if len(files) != 2 {
		t.Fatalf("the bed opened %d registries, want 2", len(files))
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("reading the log %s: %v", file, err)
		}
		if !bytes.Contains(data, []byte(`"level":"DEBUG"`)) {
			t.Errorf("the log %s holds no debug record, so it was not written at the debug level", file)
		}
		for what, secret := range secrets.all() {
			if bytes.Contains(data, []byte(secret)) {
				t.Errorf("the log %s carries %s", file, what)
			}
		}
	}
}

// TestJourneyLongRunningWorkInstanceLost checks the journey's path where the compute instance
// disappears while the build runs: the sandbox is suspended as lost and the build reruns after
// Resume over the same project.
func TestJourneyLongRunningWorkInstanceLost(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		secrets := newJourneyLongSecrets()
		project, manifest := journeyLongPrepareProject(t, bed)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, journeyLongTenant)

		sbx := journeyCreate(t, ctx, reg.Sandboxes, journeyLongDeclaration(bed, journeyLongKey))
		build, err := reg.Sandboxes.Run(journeyLongWithin(t, ctx, 2*time.Minute), sbx.ID, journeyLongBuildSpec("build-1", secrets))
		if err != nil {
			t.Fatalf("running the build: %v", err)
		}
		// Reconciliation finds the released instance gone and judges the build lost, both a Warn in
		// the log table of docs/design/modules/design-sandbox.md.
		bed.ExpectedLogs = []journeyLogExpect{{
			Message: "sandbox.manager: a command was judged lost",
			Fields:  map[string]any{"sandbox_id": sbx.ID, "command_id": build.ID, "cause": "instance-lost"},
		}, {
			Message: "sandbox.manager: the compute instance is gone, the sandbox is now suspended",
			Fields:  map[string]any{"sandbox_id": sbx.ID, "tenant_id": journeyLongTenant},
		}, {
			// Before that judgment, a round refreshing the build against the instance lost outside the
			// system fails, a reconciliation action failure the same table logs at Warn; how often, if
			// at all, depends on timing, and the cause carries the backend's text.
			Message:  "sandbox.manager: a reconciliation action failed",
			Fields:   map[string]any{"sandbox_id": sbx.ID, "operation": "refresh-commands"},
			Optional: true,
		}, {
			// The backend records that same timing-dependent exec at Error by the level rule for its
			// outbound call records in docs/design/modules/design-sandbox.md: an exec is no probe and
			// its context was not canceled.
			Message:  "sandbox.docker: a daemon call failed",
			Fields:   map[string]any{"sandbox_id": sbx.ID, "operation": "exec"},
			Optional: true,
		}, {
			// The status call of that refresh can see its reply cut without an end frame while the row
			// is still running, a rejected supervisor reply the log table of
			// docs/design/modules/design-sandbox.md logs at Warn; it depends on the same timing as the
			// two entries above.
			Message:  "sandbox.manager: a supervisor reply was rejected",
			Fields:   map[string]any{"sandbox_id": sbx.ID, "subcommand": "status", "cause": "truncated"},
			Optional: true,
		}}
		counter := filepath.Join(project, journeyLongProgress)
		progressed := journeyLongAwaitHostCounter(t, counter, 0, 2*time.Minute)

		if err = reg.Runtime.Release(journeyLongWithin(t, ctx, 2*time.Minute), sbx.ID); err != nil {
			t.Fatalf("stopping the compute instance behind the manager's back: %v", err)
		}
		lost := journeyLongAwaitSandbox(t, ctx, reg.Sandboxes, sbx.ID, journeyLongLostWithin, func(s sandbox.Sandbox) bool {
			return s.State == sandbox.StateSuspended
		})
		if lost.SuspendReason != sandbox.SuspendInstanceLost {
			t.Errorf("the sandbox was suspended with reason %q, want %q", lost.SuspendReason, sandbox.SuspendInstanceLost)
		}
		if c := journeyCommand(t, ctx, reg.Sandboxes, build.ID); c.State != sandbox.CommandFinished || c.Reason != sandbox.ReasonLost {
			t.Errorf("the build is %s with reason %q, want %s with %q", c.State, c.Reason, sandbox.CommandFinished, sandbox.ReasonLost)
		}

		if err = reg.Sandboxes.Resume(journeyLongWithin(t, ctx, 5*time.Minute), sbx.ID); err != nil {
			t.Fatalf("resuming: %v", err)
		}
		if got := journeyGet(t, ctx, reg.Sandboxes, sbx.ID); got.State != sandbox.StateRunning {
			t.Errorf("the sandbox is %s after Resume, want %s", got.State, sandbox.StateRunning)
		}
		journeyLongTouch(t, filepath.Join(project, journeyLongGate))
		rebuild, err := reg.Sandboxes.Run(journeyLongWithin(t, ctx, 2*time.Minute), sbx.ID, journeyLongBuildSpec("build-2", secrets))
		if err != nil {
			t.Fatalf("running the build again: %v", err)
		}
		if out := journeyReadOutput(t, ctx, reg.Sandboxes, rebuild.ID, sandbox.Stdout, 2*time.Minute); !strings.HasSuffix(out, journeyLongFinished) {
			t.Errorf("the rebuild printed %q, want it to end with %q", out, journeyLongFinished)
		}
		if c := journeyWaitCommand(t, ctx, reg.Sandboxes, rebuild.ID, time.Minute); c.Reason != sandbox.ReasonExited || c.ExitCode != 0 {
			t.Errorf("the rebuild finished with reason %q and exit code %d, want %q and 0", c.Reason, c.ExitCode, sandbox.ReasonExited)
		}
		if got := journeyReadFile(t, ctx, reg.Sandboxes, sbx.ID, journeyLongTarget+"/"+journeyLongManifest); got != manifest {
			t.Errorf("the manifest is %q, want %q", got, manifest)
		}
		left := strings.TrimSpace(journeyReadFile(t, ctx, reg.Sandboxes, sbx.ID, journeyLongTarget+"/"+journeyLongProgress))
		if n, convErr := strconv.Atoi(left); convErr != nil || n < progressed {
			t.Errorf("the progress the lost build left in p1 reads %q, want at least %d", left, progressed)
		}
	})
}

// TestJourneyLongRunningWorkRefusals checks the journey's paths where output piles up unread past
// the record limit, Suspend meets a running command and Resume meets a full tenant quota.
func TestJourneyLongRunningWorkRefusals(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		bed.Settings["tenant-max-sandboxes"] = int64(2)
		bed.Settings["record-limit"] = int64(journeyLongRecordCap)
		project, _ := journeyLongPrepareProject(t, bed)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, journeyLongTenant)
		sbx := journeyCreate(t, ctx, reg.Sandboxes, journeyLongDeclaration(bed, journeyLongKey))

		flood, err := reg.Sandboxes.Run(journeyLongWithin(t, ctx, 2*time.Minute), sbx.ID, sandbox.CommandSpec{
			Argv: []string{"sh", "-c", "echo begin; while [ ! -e .journey-flood ]; do sleep 1; done; " +
				fmt.Sprintf("yes %s | head -c %d; echo end", strings.TrimSuffix(journeyLongFloodLine, "\n"), journeyLongFloodBytes)},
			Dir: journeyLongTarget,
		})
		if err != nil {
			t.Fatalf("running the flood: %v", err)
		}
		const first = "begin\n"
		head := journeyLongFollow(t, ctx, reg.Sandboxes, flood.ID, 0, 2*time.Minute)
		head.until(t, "the first line", func(data []byte) bool { return len(data) >= len(first) })
		if string(head.data) != first {
			t.Fatalf("the flood began with %q, want %q", head.data, first)
		}
		head.Close()
		journeyLongTouch(t, filepath.Join(project, ".journey-flood"))
		if c := journeyWaitCommand(t, ctx, reg.Sandboxes, flood.ID, 5*time.Minute); c.Reason != sandbox.ReasonExited || c.ExitCode != 0 {
			t.Errorf("the unread flood finished with reason %q and exit code %d, want %q and 0", c.Reason, c.ExitCode, sandbox.ReasonExited)
		}
		want := first + strings.Repeat(journeyLongFloodLine, journeyLongFloodBytes/len(journeyLongFloodLine)) + "end\n"
		tail := journeyLongFollow(t, ctx, reg.Sandboxes, flood.ID, int64(len(first)), 5*time.Minute)
		if n, ended := tail.next(t); ended || int64(len(first)+n) >= tail.r.Offset() {
			t.Errorf("after reading %d bytes from %d the reader is at %d, want a jump past the deleted output", n, len(first), tail.r.Offset())
		}
		end := tail.rest(t)
		start := end - int64(len(tail.data))
		switch {
		case end != int64(len(want)):
			t.Errorf("the flood's stdout ended at %d, want %d", end, len(want))
		case len(tail.data) > journeyLongRecordCap:
			t.Errorf("reading the backlog delivered %d bytes, more than the record limit %d", len(tail.data), journeyLongRecordCap)
		case start <= int64(len(first)) || !bytes.Equal(tail.data, []byte(want[start:])):
			t.Errorf("reading from %d delivered %d bytes from %d, want the end of the stream after a jump", len(first), len(tail.data), start)
		}
		tail.Close()

		sleeper, err := reg.Sandboxes.Run(journeyLongWithin(t, ctx, 2*time.Minute), sbx.ID, sandbox.CommandSpec{Argv: []string{"sleep", "600"}})
		if err != nil {
			t.Fatalf("running sleep: %v", err)
		}
		if err = reg.Sandboxes.Suspend(journeyLongWithin(t, ctx, 2*time.Minute), sbx.ID, sandbox.SuspendOptions{}); !errors.Is(err, sandbox.ErrCommandsRunning) {
			t.Fatalf("Suspend with a running command answered %v, want %v", err, sandbox.ErrCommandsRunning)
		}
		if c := journeyCommand(t, ctx, reg.Sandboxes, sleeper.ID); c.State != sandbox.CommandRunning {
			t.Errorf("the command is %s (reason %q) after the refused Suspend, want %s", c.State, c.Reason, sandbox.CommandRunning)
		}
		if err = reg.Sandboxes.Cancel(journeyLongWithin(t, ctx, time.Minute), sleeper.ID); err != nil {
			t.Fatalf("cancelling: %v", err)
		}
		if c := journeyWaitCommand(t, ctx, reg.Sandboxes, sleeper.ID, 2*time.Minute); c.Reason != sandbox.ReasonCancelled {
			t.Errorf("the cancelled command finished with reason %q, want %q", c.Reason, sandbox.ReasonCancelled)
		}
		if err = reg.Sandboxes.Suspend(journeyLongWithin(t, ctx, 2*time.Minute), sbx.ID, sandbox.SuspendOptions{}); err != nil {
			t.Fatalf("suspending once the command ended: %v", err)
		}
		if got := journeyGet(t, ctx, reg.Sandboxes, sbx.ID); got.State != sandbox.StateSuspended || got.SuspendReason != sandbox.SuspendRequested {
			t.Errorf("the sandbox is %s (reason %q), want %s (%q)", got.State, got.SuspendReason, sandbox.StateSuspended, sandbox.SuspendRequested)
		}

		other := journeyCreate(t, ctx, reg.Sandboxes, bed.declaration("unit-43"))
		third := journeyCreate(t, ctx, reg.Sandboxes, bed.declaration("unit-44"))
		if err = reg.Sandboxes.Resume(journeyLongWithin(t, ctx, 2*time.Minute), sbx.ID); !errors.Is(err, sandbox.ErrQuotaExceeded) {
			t.Fatalf("Resume at the tenant's limit answered %v, want %v", err, sandbox.ErrQuotaExceeded)
		}
		if got := journeyGet(t, ctx, reg.Sandboxes, sbx.ID); got.State != sandbox.StateSuspended {
			t.Errorf("the sandbox is %s after the refused Resume, want %s", got.State, sandbox.StateSuspended)
		}
		if err = reg.Sandboxes.Destroy(journeyLongWithin(t, ctx, 2*time.Minute), other.ID); err != nil {
			t.Fatalf("destroying %s: %v", other.ID, err)
		}
		if err = reg.Sandboxes.Resume(journeyLongWithin(t, ctx, 5*time.Minute), sbx.ID); err != nil {
			t.Fatalf("resuming once a slot is free: %v", err)
		}
		if got := journeyGet(t, ctx, reg.Sandboxes, sbx.ID); got.State != sandbox.StateRunning {
			t.Errorf("the sandbox is %s after Resume, want %s", got.State, sandbox.StateRunning)
		}

		for _, id := range []string{sbx.ID, third.ID} {
			if err = reg.Sandboxes.Destroy(journeyLongWithin(t, ctx, 2*time.Minute), id); err != nil {
				t.Errorf("destroying %s: %v", id, err)
			}
		}
		observed := journeyObserved(t, reg.Runtime)
		for _, id := range []string{sbx.ID, other.ID, third.ID} {
			if _, ok := observed[id]; ok {
				t.Errorf("the runtime still reports the destroyed sandbox %s", id)
			}
		}
	})
}
