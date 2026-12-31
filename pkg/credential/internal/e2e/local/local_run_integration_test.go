//go:build integration

package local

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	credlocal "github.com/vislake/speed/pkg/credential/local"
)

const (
	localRunEnvironment = "local-run"
	localRunHelperPath  = "/opt/speed/bin/git-credential-speed"
	localRunGitConfig   = "/home/app/.gitconfig"
	localRunTokenPath   = "/home/app/.config/tool/token"
	localRunCodeAlias   = "code"
	localRunToolAlias   = "tool"
	localRunToolToken   = "local-run-tool-token-field"
	// localRunShellSpecial are the bytes git's shell would interpret in the credential.helper
	// path, which is the root followed by localRunHelperPath.
	localRunShellSpecial = " \t\n'\"\\$`;&|<>()*?[]#~!{}"
)

// TestLocalRunClone checks that git run on the host with a local environment's root as its home
// clones a private repository on the credential delivered through the helper program, gets a
// renewed token in a later process, finds the delivered file as declared, and that closing the
// environment removes what was delivered and releases its uses while nothing outside the root
// changes.
func TestLocalRunClone(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, journeyTenantID)
		if strings.ContainsAny(bed.Root, localRunShellSpecial) {
			t.Fatalf("the root %q holds a character git's shell would interpret in credential.helper; point TMPDIR at a plain directory", bed.Root)
		}

		owner := credential.Owner{User: journeyUserA}
		code := reg.Authorize(t, ctx, journeyGrant{Owner: owner, Name: "local-run-code", Account: "alice"})
		tool, err := reg.Credentials.Create(journeyBound(t, ctx), credential.Spec{
			Name: "local-run-tool", Kind: "static", CreatedBy: journeyUserA, Owner: owner,
			Fields: map[string][]byte{"token": []byte(localRunToolToken)},
		})
		if err != nil {
			t.Fatalf("creating the static credential: %v", err)
		}

		before := journeySnapshot(t, bed.Host, "root")
		configDir := filepath.Join(bed.Root, "home", "app", ".config")
		if _, statErr := os.Lstat(configDir); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("%s exists before the plan is applied (stat error: %v)", configDir, statErr)
		}
		socketsBefore := localRunSockets(t, bed.SocketDir)

		env := delivery.Environment{Kind: credlocal.Kind, ID: localRunEnvironment}
		if err = reg.Locals.Open(journeyBound(t, ctx), localRunEnvironment, credlocal.LocalSpec{Root: bed.Root}); err != nil {
			t.Fatalf("opening the local environment: %v", err)
		}
		hostPort := strings.TrimPrefix(bed.Hosting.URL, "http://")
		plan := delivery.Plan{
			OnBehalfOf: journeyUserA,
			Use: map[string]credential.Use{
				localRunCodeAlias: {Credential: code.ID},
				localRunToolAlias: {Credential: tool.ID},
			},
			Items: []delivery.Item{
				{Helper: &delivery.HelperTarget{
					Path:     localRunHelperPath,
					Protocol: "git-credential",
					Routes: []delivery.Route{{Host: hostPort, Slots: map[string]string{
						"username": "x-access-token",
						"password": "${" + localRunCodeAlias + ".access_token}",
					}}},
				}},
				{
					File:  &delivery.FileTarget{Path: localRunGitConfig},
					Value: "[credential]\n\thelper = ${root}" + localRunHelperPath + "\n",
				},
				{
					File:  &delivery.FileTarget{Path: localRunTokenPath, Mode: 0o600},
					Value: "${" + localRunToolAlias + ".token}",
				},
			},
		}
		if err = reg.Deliveries.Apply(journeyBound(t, ctx), env, plan); err != nil {
			t.Fatalf("applying the plan: %v", err)
		}
		sockets := localRunNewSockets(localRunSockets(t, bed.SocketDir), socketsBefore)
		if len(sockets) != 1 || !strings.HasSuffix(sockets[0], ".sock") {
			t.Errorf("opening the environment added the socket-dir entries %q, want one helper socket", sockets)
		}

		repo := bed.Hosting.InitRepo(t, "private")
		work := filepath.Join(bed.GitHome(), "src", "private")
		bed.Git(t, bed.GitHome(), "clone", "--quiet", repo, work)
		if _, statErr := os.Stat(filepath.Join(work, "README")); statErr != nil {
			t.Errorf("the clone lacks the repository's README: %v", statErr)
		}
		cloned := bed.HostingPasswords()
		first := localRunDistinct(cloned)
		if len(first) != 1 || !bed.Provider.TokenValid(first[0]) {
			t.Fatalf("the clone showed the hosting service %d distinct passwords, want one the provider holds valid", len(first))
		}

		localRunCheckDelivered(t, bed, first[0])
		localRunCheckStatus(t, ctx, reg, env, map[string]string{localRunCodeAlias: code.ID, localRunToolAlias: tool.ID})
		localRunCheckHolders(t, ctx, reg, env, true, code.ID, tool.ID)

		bed.Clock.Advance(2 * time.Hour)
		bed.Git(t, work, "fetch", "--quiet", "origin")
		later := localRunDistinct(bed.HostingPasswords()[len(cloned):])
		if len(later) != 1 || later[0] == first[0] || !bed.Provider.TokenValid(later[0]) {
			t.Errorf("the fetch two hours later showed %d distinct passwords (same as the clone's: %v); "+
				"want one, different from the clone's and held valid by the provider",
				len(later), slices.Contains(later, first[0]))
		}

		if err = reg.Locals.Close(journeyBound(t, ctx), localRunEnvironment); err != nil {
			t.Fatalf("closing the local environment: %v", err)
		}
		for _, p := range localRunDeclared() {
			path := filepath.Join(bed.Root, filepath.FromSlash(p))
			if _, statErr := os.Lstat(path); !errors.Is(statErr, fs.ErrNotExist) {
				t.Errorf("%s is still under the root after Close (stat error: %v)", p, statErr)
			}
		}
		if left := localRunSockets(t, bed.SocketDir); len(sockets) > 0 && slices.Contains(left, sockets[0]) {
			t.Errorf("the helper socket %s is still in socket-dir after Close", sockets[0])
		}
		localRunCheckHolders(t, ctx, reg, env, false, code.ID, tool.ID)
		if err = reg.Locals.Close(journeyBound(t, ctx), localRunEnvironment); err != nil {
			t.Errorf("closing the local environment again answered %v, want nil", err)
		}

		if diff := journeyTreeDiff(before, journeySnapshot(t, bed.Host, "root")); len(diff) != 0 {
			t.Errorf("the host outside the root changed: %q", diff)
		}
	})
}

// localRunDeclared returns the environment paths the plan of TestLocalRunClone writes: the helper
// program, its conf file and the two files.
func localRunDeclared() []string {
	return []string{localRunHelperPath, localRunHelperPath + ".conf", localRunGitConfig, localRunTokenPath}
}

// localRunCheckDelivered checks what the plan put under the root: every declared path is there,
// the token file holds the static field with mode 0600 and the process's uid as owner, and no
// file under the root holds accessToken.
func localRunCheckDelivered(t *testing.T, bed *journeyBed, accessToken string) {
	t.Helper()
	for _, p := range localRunDeclared() {
		if _, err := os.Lstat(filepath.Join(bed.Root, filepath.FromSlash(p))); err != nil {
			t.Errorf("%s is not under the root after Apply: %v", p, err)
		}
	}
	token := filepath.Join(bed.Root, filepath.FromSlash(localRunTokenPath))
	content, err := os.ReadFile(token)
	if err != nil {
		t.Fatalf("reading the token file: %v", err)
	}
	if !bytes.Equal(content, []byte(localRunToolToken)) {
		t.Errorf("the token file holds %d bytes that are not the static credential's token field", len(content))
	}
	info, err := os.Lstat(token)
	if err != nil {
		t.Fatalf("reading the token file's information: %v", err)
	}
	if info.Mode() != 0o600 {
		t.Errorf("the token file has mode %s, want %s", info.Mode(), fs.FileMode(0o600))
	}
	if uid := journeyOwner(t, token); int64(uid) != int64(os.Getuid()) {
		t.Errorf("the token file belongs to uid %d, want the process's %d", uid, os.Getuid())
	}
	if holding := localRunFilesHolding(t, bed.Root, accessToken); len(holding) != 0 {
		t.Errorf("files under the root hold the access token: %q", holding)
	}
}

// localRunCheckStatus checks that Status reports every item of env's plan delivered, each with the
// current version of the credentials its templates reference; credentials maps each alias to its
// credential.
func localRunCheckStatus(t *testing.T, ctx context.Context, reg *journeyRegistry, env delivery.Environment, credentials map[string]string) {
	t.Helper()
	versions := map[string]int64{}
	for alias, id := range credentials {
		cred, err := reg.Credentials.Get(journeyBound(t, ctx), id)
		if err != nil {
			t.Fatalf("reading the credential of %s: %v", alias, err)
		}
		versions[alias] = cred.Version
	}
	want := map[string]map[string]int64{
		localRunHelperPath: {localRunCodeAlias: versions[localRunCodeAlias]},
		localRunGitConfig:  {},
		localRunTokenPath:  {localRunToolAlias: versions[localRunToolAlias]},
	}
	st, err := reg.Deliveries.Status(journeyBound(t, ctx), env)
	if err != nil {
		t.Fatalf("reading the status of the plan: %v", err)
	}
	if len(st.Items) != len(want) {
		t.Fatalf("Status reports %d items, want %d", len(st.Items), len(want))
	}
	for _, item := range st.Items {
		path := localRunItemPath(item.Item)
		wantVersions, known := want[path]
		switch {
		case !known:
			t.Errorf("Status reports an item at %q, which the plan does not declare", path)
		case !item.Delivered:
			t.Errorf("Status reports the item at %s not delivered, reason %q", path, item.Reason)
		case !maps.Equal(item.Versions, wantVersions):
			t.Errorf("Status reports the item at %s derived from versions %v, want %v", path, item.Versions, wantVersions)
		}
	}
}

// localRunItemPath returns the environment path of a file or helper item.
func localRunItemPath(it delivery.Item) string {
	switch {
	case it.File != nil:
		return it.File.Path
	case it.Helper != nil:
		return it.Helper.Path
	}
	return ""
}

// localRunCheckHolders checks that the holders of each credential in ids include env when want is
// true and leave it out when want is false.
func localRunCheckHolders(t *testing.T, ctx context.Context, reg *journeyRegistry, env delivery.Environment, want bool, ids ...string) {
	t.Helper()
	for _, id := range ids {
		holders, err := reg.Credentials.Holders(journeyBound(t, ctx), id)
		if err != nil {
			t.Fatalf("reading the holders of %s: %v", id, err)
		}
		if got := slices.Contains(holders, env); got != want {
			t.Errorf("the holders of %s include %s:%s: %v, want %v (holders %v)", id, env.Kind, env.ID, got, want, holders)
		}
	}
}

// localRunSockets returns the names of the entries in the socket directory dir.
func localRunSockets(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("listing the socket directory: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// localRunNewSockets returns the names in after that are not in before.
func localRunNewSockets(after, before []string) []string {
	return slices.DeleteFunc(slices.Clone(after), func(name string) bool { return slices.Contains(before, name) })
}

// localRunDistinct returns the distinct values of passwords, in the order they first appear.
func localRunDistinct(passwords []string) []string {
	var distinct []string
	for _, p := range passwords {
		if !slices.Contains(distinct, p) {
			distinct = append(distinct, p)
		}
	}
	return distinct
}

// localRunFilesHolding returns the slash-separated paths, relative to root, of the regular files
// below root whose content contains secret, not following symbolic links.
func localRunFilesHolding(t *testing.T, root, secret string) []string {
	t.Helper()
	var holding []string
	fsys := os.DirFS(root)
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || !d.Type().IsRegular() {
			return walkErr
		}
		content, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		if bytes.Contains(content, []byte(secret)) {
			holding = append(holding, name)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}
	return holding
}
