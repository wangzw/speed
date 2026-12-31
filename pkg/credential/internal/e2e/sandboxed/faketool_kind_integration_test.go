//go:build integration

package sandboxed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/internal/nofollow"
	"github.com/vislake/speed/pkg/internal/dockertest"
)

const (
	faketoolKindName = "faketool"
	faketoolPath     = "/usr/local/bin/faketool"
	// faketoolPackage is built for the daemon's architecture into the test image at faketoolPath.
	faketoolPackage   = "./testdata/faketool"
	faketoolLoginFile = "login.json"
	faketoolLockFile  = "login.lock"
	// faketoolRunTarget is where a refresh run mounts the credential directory.
	faketoolRunTarget  = "/faketool"
	faketoolLoginLimit = 64 << 10
)

// The fake tool's exit codes the cases tell apart.
const (
	faketoolExitLoggedOut = 3
	faketoolExitPastLogin = 4
	faketoolExitLockHeld  = 5
)

func init() {
	credImageTools[faketoolPath] = faketoolPackage
}

// faketoolLogin is the content of the fake tool's login file.
type faketoolLogin struct {
	Account      string     `json:"account"`
	AccessToken  string     `json:"access_token,omitempty"`
	ExpiresAt    time.Time  `json:"expires_at"`
	RefreshToken string     `json:"refresh_token,omitempty"`
	Deadline     *time.Time `json:"deadline,omitempty"`
	LoggedOut    bool       `json:"logged_out,omitempty"`
	Refreshes    int        `json:"refreshes"`
}

// newFaketoolKind returns the directory kind faketool. Its refresh runs the fake tool, which issues
// tokens living ttl, and its directories go idle after idle unless the configuration says otherwise.
func newFaketoolKind(ttl, idle time.Duration) credential.Kind {
	return credential.Kind{
		Name: faketoolKindName,
		Form: credential.FormDirectory,
		Dir:  faketoolDirKind{ttl: ttl, idle: idle},
	}
}

type faketoolDirKind struct {
	ttl, idle time.Duration
}

var _ credential.DirKind = faketoolDirKind{}

func (faketoolDirKind) Files() []string { return []string{faketoolLoginFile} }

// Inspect reads the login file as the fake tool does: a missing, unreadable-as-JSON or logged-out
// login is absent, one past its deadline is dead, and an expired token is stale.
func (faketoolDirKind) Inspect(dir credential.Dir) (credential.DirState, error) {
	data, err := dir.ReadFile(faketoolLoginFile, faketoolLoginLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return credential.DirState{Login: credential.LoginAbsent}, nil
	}
	if err != nil {
		return credential.DirState{}, err
	}
	var l faketoolLogin
	if json.Unmarshal(data, &l) != nil || l.LoggedOut || l.RefreshToken == "" {
		return credential.DirState{Login: credential.LoginAbsent}, nil
	}
	now := time.Now()
	st := credential.DirState{
		Login:    credential.LoginUsable,
		Stale:    !now.Before(l.ExpiresAt),
		Account:  l.Account,
		Deadline: l.Deadline,
	}
	if l.Deadline != nil && !now.Before(*l.Deadline) {
		st.Login, st.Stale = credential.LoginDead, false
	}
	return st, nil
}

func (faketoolDirKind) Lock(ctx context.Context, dir credential.Dir) (func(), error) {
	return dir.Flock(ctx, faketoolLockFile)
}

// Refresh runs faketool refresh through run on the directory. A login the tool finds logged out or
// past its deadline answers credential.ErrRejected.
func (k faketoolDirKind) Refresh(ctx context.Context, _ credential.Support, _ credential.Dir, run credential.Runner, spec credential.RunSpec) error {
	if run == nil {
		return fmt.Errorf("faketool: no runner: %w", credential.ErrUnsupported)
	}
	code, err := run.Run(ctx, credential.RunSpec{
		Image:   spec.Image,
		User:    spec.User,
		Dir:     spec.Dir,
		Target:  faketoolRunTarget,
		Argv:    []string{faketoolPath, "-config", faketoolRunTarget, "refresh"},
		Env:     map[string]string{"FAKETOOL_TOKEN_TTL": k.ttl.String()},
		Timeout: spec.Timeout,
	})
	switch {
	case err != nil:
		return err
	case code == faketoolExitLoggedOut || code == faketoolExitPastLogin:
		return fmt.Errorf("faketool refresh exited with %d: %w", code, credential.ErrRejected)
	case code != 0:
		return fmt.Errorf("faketool refresh exited with %d", code)
	}
	return nil
}

func (k faketoolDirKind) IdleAfter() time.Duration { return k.idle }

func (faketoolDirKind) NeedsRunner() bool { return true }

// faketoolHostDir is a credential.Dir on a host directory, as the manager hands a kind.
type faketoolHostDir struct {
	root *nofollow.Root
}

var _ credential.Dir = faketoolHostDir{}

// openFaketoolHostDir opens path as a credential.Dir that the test's end closes.
func openFaketoolHostDir(t *testing.T, path string) faketoolHostDir {
	t.Helper()
	root, err := nofollow.Open(path)
	if err != nil {
		t.Fatalf("opening the directory: %v", err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return faketoolHostDir{root: root}
}

// faketoolRelInfo names a file by its path relative to the directory.
type faketoolRelInfo struct {
	fs.FileInfo
	rel string
}

func (i faketoolRelInfo) Name() string { return i.rel }

func (d faketoolHostDir) List() ([]fs.FileInfo, error) {
	var out []fs.FileInfo
	_, err := d.root.Walk(func(rel string, info fs.FileInfo) error {
		out = append(out, faketoolRelInfo{FileInfo: info, rel: rel})
		return nil
	})
	return out, err
}

func (d faketoolHostDir) ReadFile(name string, limit int64) ([]byte, error) {
	return d.root.ReadFile(name, limit)
}

func (d faketoolHostDir) WriteFile(name string, mode fs.FileMode, data []byte) error {
	return d.root.WriteFile(name, mode, data)
}

func (d faketoolHostDir) Remove(name string) error { return d.root.Remove(name) }

func (d faketoolHostDir) Mkdir(name string) error { return d.root.Mkdir(name, 0o700) }

func (d faketoolHostDir) Rmdir(name string) error { return d.root.Rmdir(name) }

func (d faketoolHostDir) Touch(name string) error { return d.root.Touch(name) }

func (d faketoolHostDir) Flock(ctx context.Context, name string) (func(), error) {
	return d.root.Flock(ctx, name)
}

// writeFaketoolLogin writes l as the login file under dir.
func writeFaketoolLogin(t *testing.T, dir string, l faketoolLogin) {
	t.Helper()
	data, err := json.Marshal(l)
	if err != nil {
		t.Fatalf("encoding the login file: %v", err)
	}
	if err = os.WriteFile(filepath.Join(dir, faketoolLoginFile), data, 0o600); err != nil {
		t.Fatalf("writing the login file: %v", err)
	}
}

// TestFakeToolKindReadsLogin checks that the faketool kind reads the login state, staleness, account
// and deadline of several login files, and that its Lock excludes the fake tool's own lock.
func TestFakeToolKindReadsLogin(t *testing.T) {
	t.Parallel()
	kind := newFaketoolKind(time.Minute, time.Minute).Dir
	now := time.Now().UTC()
	ahead, behind := now.Add(time.Hour).Truncate(time.Second), now.Add(-time.Hour).Truncate(time.Second)
	const account = "reader@faketool.test"
	usable := func(expires time.Time, deadline *time.Time) []byte {
		data, err := json.Marshal(faketoolLogin{
			Account: account, AccessToken: "at-fixture", RefreshToken: "rt-fixture",
			ExpiresAt: expires, Deadline: deadline,
		})
		if err != nil {
			t.Fatalf("encoding a login file: %v", err)
		}
		return data
	}
	cases := []struct {
		name string
		// file nil writes no login file.
		file []byte
		want credential.DirState
	}{
		{name: "no login file", want: credential.DirState{Login: credential.LoginAbsent}},
		{name: "not JSON", file: []byte(`{"account":`), want: credential.DirState{Login: credential.LoginAbsent}},
		{name: "logged out", file: []byte(`{"logged_out":true}`), want: credential.DirState{Login: credential.LoginAbsent}},
		{
			name: "fresh token", file: usable(ahead, nil),
			want: credential.DirState{Login: credential.LoginUsable, Account: account},
		},
		{
			name: "expired token", file: usable(behind, nil),
			want: credential.DirState{Login: credential.LoginUsable, Stale: true, Account: account},
		},
		{
			name: "deadline ahead", file: usable(ahead, &ahead),
			want: credential.DirState{Login: credential.LoginUsable, Account: account, Deadline: &ahead},
		},
		{
			name: "deadline passed", file: usable(ahead, &behind),
			want: credential.DirState{Login: credential.LoginDead, Account: account, Deadline: &behind},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := t.TempDir()
			if c.file != nil {
				if err := os.WriteFile(filepath.Join(path, faketoolLoginFile), c.file, 0o600); err != nil {
					t.Fatalf("writing the login file: %v", err)
				}
			}
			got, err := kind.Inspect(openFaketoolHostDir(t, path))
			if err != nil {
				t.Fatalf("Inspect: %v", err)
			}
			sameDeadline := (got.Deadline == nil) == (c.want.Deadline == nil) &&
				(got.Deadline == nil || got.Deadline.Equal(*c.want.Deadline))
			if got.Login != c.want.Login || got.Stale != c.want.Stale || got.Account != c.want.Account || !sameDeadline {
				t.Errorf("Inspect = %+v (deadline %v), want %+v (deadline %v)", got, got.Deadline, c.want, c.want.Deadline)
			}
		})
	}

	t.Run("lock", func(t *testing.T) {
		tool := filepath.Join(t.TempDir(), "faketool")
		if err := os.WriteFile(tool, dockertest.BuildLinux(t, faketoolPackage, runtime.GOARCH), 0o700); err != nil {
			t.Fatalf("writing the fake tool: %v", err)
		}
		path := t.TempDir()
		writeFaketoolLogin(t, path, faketoolLogin{
			Account: account, AccessToken: "at-fixture", RefreshToken: "rt-fixture", ExpiresAt: ahead,
		})
		refresh := func() (int, string) {
			cmd := exec.CommandContext(t.Context(), tool, "-config", path, "refresh")
			cmd.Env = append(os.Environ(), "FAKETOOL_LOCK_WAIT=1s")
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if err != nil && !errors.As(err, &exit) {
				t.Fatalf("running the fake tool: %v", err)
			}
			return cmd.ProcessState.ExitCode(), string(out)
		}

		release, err := kind.Lock(t.Context(), openFaketoolHostDir(t, path))
		if err != nil {
			t.Fatalf("Lock: %v", err)
		}
		if code, out := refresh(); code != faketoolExitLockHeld {
			t.Errorf("faketool refresh under the kind's lock exited with %d, want %d; output: %q", code, faketoolExitLockHeld, out)
		}
		release()
		if code, out := refresh(); code != 0 {
			t.Fatalf("faketool refresh after the lock was released exited with %d, want 0; output: %q", code, out)
		}
		data, err := os.ReadFile(filepath.Join(path, faketoolLoginFile))
		if err != nil {
			t.Fatalf("reading the login file: %v", err)
		}
		var after faketoolLogin
		if err = json.Unmarshal(data, &after); err != nil || after.Refreshes != 1 {
			t.Errorf("the login file after one refresh records %d refreshes (decoding error %v), want 1", after.Refreshes, err)
		}
	})
}
