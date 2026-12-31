package delivery

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// The credentials the plan cases point their aliases at, by ID. The token
// kind declares its output fields, the generic kind takes any field, the
// retired kind is declared by no enabled module, and the folder and ssh-key
// kinds are of the directory and signing forms.
const (
	planTokenID   = "cred-token"
	planFreeID    = "cred-free"
	planOrphanID  = "cred-orphan"
	planDirID     = "cred-dir"
	planSigningID = "cred-ssh"
)

// planKinds is what the scripted Credentials.Kinds declares.
func planKinds() []credential.KindInfo {
	return []credential.KindInfo{
		{Name: "token", Form: credential.FormValue, Inputs: []string{"token"}, Outputs: []string{"token", "user"}},
		{Name: "generic", Form: credential.FormValue, FreeForm: true},
		{Name: "folder", Form: credential.FormDirectory},
		{Name: "ssh-key", Form: credential.FormSigning, Inputs: []string{"private-key"}},
	}
}

// planCredentials lists the credentials above.
func planCredentials() []credential.Credential {
	return []credential.Credential{
		{ID: planTokenID, Name: "token", Kind: "token", Form: credential.FormValue, Version: 1, State: credential.StateValid},
		{ID: planFreeID, Name: "free", Kind: "generic", Form: credential.FormValue, Version: 1, State: credential.StateValid},
		{ID: planOrphanID, Name: "orphan", Kind: "retired", Form: credential.FormValue, Version: 1, State: credential.StateValid},
		{ID: planDirID, Name: "dir", Kind: "folder", Form: credential.FormDirectory, Version: 1, State: credential.StateEmpty},
		{ID: planSigningID, Name: "ssh", Kind: "ssh-key", Form: credential.FormSigning, Version: 1, State: credential.StateValid},
	}
}

// scriptPlanCredentials registers the credentials above on c and makes its
// Kinds declare planKinds.
func scriptPlanCredentials(c *fakeCredentials) {
	for _, cred := range planCredentials() {
		c.setCredential(cred)
	}
	c.kindsFn = func(ctx context.Context) ([]credential.KindInfo, error) {
		if _, err := fakeTenant(ctx); err != nil {
			return nil, err
		}
		return planKinds(), nil
	}
}

// Markers that stand for content no error may carry: planParamsMarker is a
// Params value of planUses, planTextMarker the literal text marked puts into
// a template.
const (
	planParamsMarker = "params-must-not-leak"
	planTextMarker   = "text-must-not-leak"
)

// marked returns template s preceded by planTextMarker as literal text.
func marked(s string) string { return planTextMarker + s }

// wantInvalidPlan fails the case unless err wraps ErrInvalidPlan and carries
// neither marker.
func wantInvalidPlan(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, ErrInvalidPlan) {
		t.Errorf("%s: err = %v, want ErrInvalidPlan", what, err)
		return
	}
	if text := err.Error(); strings.Contains(text, planParamsMarker) || strings.Contains(text, planTextMarker) {
		t.Errorf("%s: the error %q carries plan content", what, text)
	}
}

// planUses maps the aliases tok, free, orphan, dir and ssh to the credentials
// above; tok carries planParamsMarker in its Params.
func planUses() map[string]credential.Use {
	return map[string]credential.Use{
		"tok":    {Credential: planTokenID, Params: map[string]string{"audience": planParamsMarker}},
		"free":   {Credential: planFreeID},
		"orphan": {Credential: planOrphanID},
		"dir":    {Credential: planDirID},
		"ssh":    {Credential: planSigningID},
	}
}

// planAliasCreds is what aliasInfo resolves for planUses with the scripted
// credentials.
func planAliasCreds() map[string]aliasCredential {
	kinds := planKinds()
	byName := func(name string) *credential.KindInfo {
		for i := range kinds {
			if kinds[i].Name == name {
				return &kinds[i]
			}
		}
		return nil
	}
	return map[string]aliasCredential{
		"tok":    {form: credential.FormValue, kind: byName("token")},
		"free":   {form: credential.FormValue, kind: byName("generic")},
		"orphan": {form: credential.FormValue},
		"dir":    {form: credential.FormDirectory, kind: byName("folder")},
		"ssh":    {form: credential.FormSigning, kind: byName("ssh-key")},
	}
}

// Paths of the helper items of validPlan.
const (
	planHelperPath = "/usr/local/bin/git-helper"
	planAgentPath  = "/usr/local/bin/agent-helper"
	planSocket     = "/run/agent/agent.sock"
)

// validPlan returns a plan that passes every check: an environment variable
// for each of the value aliases and the signing socket, a file, a
// git-credential helper, an ssh-agent helper and the directory of alias dir.
// Each call returns a fresh plan.
func validPlan() Plan {
	return Plan{
		OnBehalfOf: "user-1",
		User:       &credential.User{UID: 1000, GID: 1000},
		Use:        planUses(),
		Items: []Item{
			{Env: "TOKEN", Value: marked("${tok.token}")},
			{Env: "FREE", Value: marked("${base64(${free.anything})}")},
			{Env: "ORPHAN", Value: marked("${orphan.whatever}")},
			{Env: "SSH_AUTH_SOCK", Value: "${socket(" + planAgentPath + ")}"},
			{File: &FileTarget{Path: "/home/user/.config/tool.json", Mode: 0o600}, Value: marked(`{"user":"${json(${tok.user})}","root":"${root}"}`)},
			{Helper: &HelperTarget{
				Path:     planHelperPath,
				Protocol: protocolGit,
				Routes: []Route{{Host: "github.com", Slots: map[string]string{
					"username": marked("${tok.user}"),
					"password": marked("${tok.token}"),
				}}},
			}},
			{Helper: &HelperTarget{
				Path:     planAgentPath,
				Protocol: protocolSSHAgent,
				Socket:   planSocket,
				Routes:   []Route{{Slots: map[string]string{slotKey: "${ssh.key}"}}},
			}},
		},
		Dirs: []DirMount{{Alias: "dir", Target: "/mnt/data"}},
	}
}

// envItem, fileItem, routedHelper and agentHelper build one item each; a
// helper built here has a single route without a host.
func envItem(name, value string) Item { return Item{Env: name, Value: value} }

func fileItem(p, value string) Item { return Item{File: &FileTarget{Path: p}, Value: value} }

func routedHelper(p, protocol string, slots map[string]string) Item {
	return Item{Helper: &HelperTarget{Path: p, Protocol: protocol, Routes: []Route{{Slots: slots}}}}
}

func agentHelper(p, socket, key string) Item {
	return Item{Helper: &HelperTarget{
		Path: p, Protocol: protocolSSHAgent, Socket: socket,
		Routes: []Route{{Slots: map[string]string{slotKey: key}}},
	}}
}

// withItems returns p with its items replaced by items; the other fields keep
// p's values, and Use is copied.
func withItems(p Plan, items ...Item) Plan {
	p.Use = maps.Clone(p.Use)
	p.Items = items
	return p
}

// socketOfLength returns an absolute socket path of exactly n bytes.
func socketOfLength(n int) string {
	const prefix = "/run/"
	return prefix + strings.Repeat("s", n-len(prefix))
}
