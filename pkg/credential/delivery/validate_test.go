package delivery

import (
	"maps"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// planCase is one plan a validation case judges.
type planCase struct {
	name string
	plan Plan
}

// validateAll runs validatePlan with the aliases of the scripted credentials
// and validateDirOverlap with the plan's own directories.
func validateAll(p Plan) error {
	if err := validatePlan(p, planAliasCreds()); err != nil {
		return err
	}
	return validateDirOverlap(p, p.Dirs)
}

// wantRejected fails the case unless every plan is refused with
// ErrInvalidPlan and an error that carries no plan content.
func wantRejected(t *testing.T, cases []planCase) {
	t.Helper()
	for _, c := range cases {
		wantInvalidPlan(t, c.name, validateAll(c.plan))
	}
}

// wantAccepted fails the case unless every plan passes.
func wantAccepted(t *testing.T, cases []planCase) {
	t.Helper()
	for _, c := range cases {
		if err := validateAll(c.plan); err != nil {
			t.Errorf("%s: err = %v, want the plan accepted", c.name, err)
		}
	}
}

// TestValidateItemForms checks that an item must have exactly one target.
func TestValidateItemForms(t *testing.T) {
	base := validPlan()
	wantAccepted(t, []planCase{
		{"the valid plan", base},
		{"an environment variable", withItems(base, envItem("A", marked("${tok.token}")))},
		{"a file", withItems(base, fileItem("/f", marked("${tok.token}")))},
		{"a helper", withItems(base, routedHelper("/h", protocolPlain, map[string]string{"value": marked("${tok.token}")}))},
	})
	helper := &HelperTarget{Path: "/h", Protocol: protocolPlain}
	wantRejected(t, []planCase{
		{"no target", withItems(base, Item{Value: marked("x")})},
		{"two targets", withItems(base, Item{Env: "A", File: &FileTarget{Path: "/f"}, Value: marked("x")})},
		{"three targets", withItems(base, Item{Env: "A", File: &FileTarget{Path: "/f"}, Helper: helper, Value: marked("x")})},
	})
}

// TestValidateEnvNames checks the rules on environment variable names.
func TestValidateEnvNames(t *testing.T) {
	base := validPlan()
	wantAccepted(t, []planCase{
		{"two distinct names", withItems(base, envItem("A", marked("x")), envItem("A_B-1.c", marked("y")))},
	})
	wantRejected(t, []planCase{
		{"a repeated name", withItems(base, envItem("A", marked("x")), envItem("A", marked("y")))},
		{"an empty name", withItems(base, envItem("", marked("x")))},
		{"a name with =", withItems(base, envItem("A=B", marked("x")))},
		{"a name with NUL", withItems(base, envItem("A\x00B", marked("x")))},
	})
}

// TestValidatePathsNormalized checks that paths must be absolute and are
// compared once lexically cleaned.
func TestValidatePathsNormalized(t *testing.T) {
	base := validPlan()
	wantAccepted(t, []planCase{
		{"an unclean absolute path", withItems(base, fileItem("/a/../b", marked("x")))},
	})
	wantRejected(t, []planCase{
		{"a relative file path", withItems(base, fileItem("etc/tool", marked("x")))},
		{"a relative helper path", withItems(base, routedHelper("bin/h", protocolPlain, map[string]string{"value": marked("x")}))},
		{"/a/../b and /b", withItems(base, fileItem("/a/../b", marked("x")), fileItem("/b", marked("y")))},
		{"/a/./b/ and /a/b", withItems(base, fileItem("/a/./b/", marked("x")), fileItem("/a/b", marked("y")))},
	})
}

// TestValidatePathCollisions checks that no two files, helpers, helper
// configuration files and signing sockets may share a path.
func TestValidatePathCollisions(t *testing.T) {
	base := validPlan()
	plain := map[string]string{"value": marked("x")}
	wantRejected(t, []planCase{
		{"two files", withItems(base, fileItem("/f", marked("x")), fileItem("/f", marked("y")))},
		{"a file and a helper", withItems(base, fileItem("/h", marked("x")), routedHelper("/h", protocolPlain, plain))},
		{"two helpers", withItems(base, routedHelper("/h", protocolPlain, plain), routedHelper("/h", protocolPlain, plain))},
		{"a file at a helper's configuration file", withItems(base,
			routedHelper("/bin/h", protocolPlain, plain), fileItem("/bin/h.conf", marked("x")))},
		{"a helper at another's configuration file", withItems(base,
			routedHelper("/bin/h", protocolPlain, plain), routedHelper("/bin/h.conf", protocolPlain, plain))},
		{"a socket at its helper's path", withItems(base, agentHelper("/bin/agent", "/bin/agent", "${ssh.key}"))},
		{"a socket at a file", withItems(base, agentHelper("/bin/agent", "/run/s", "${ssh.key}"), fileItem("/run/./s", marked("x")))},
	})
}

// TestValidatePathInsideDir checks that every directory target must be
// absolute and that no placed path may lie at or inside a target.
func TestValidatePathInsideDir(t *testing.T) {
	base := validPlan()
	plain := map[string]string{"value": marked("x")}
	dirsAt := func(p Plan, targets ...string) Plan {
		p.Dirs = nil
		for _, target := range targets {
			p.Dirs = append(p.Dirs, DirMount{Alias: "dir", Target: target})
		}
		return p
	}
	wantAccepted(t, []planCase{
		{"a sibling with a common prefix", dirsAt(withItems(base, fileItem("/mnt/database", marked("x"))), "/mnt/data")},
		{"no directories", dirsAt(base)},
	})
	wantRejected(t, []planCase{
		{"a file inside", dirsAt(withItems(base, fileItem("/mnt/data/x", marked("x"))), "/mnt/data")},
		{"a file at the target", dirsAt(withItems(base, fileItem("/mnt/data", marked("x"))), "/mnt/data")},
		{"a file inside an unclean target", dirsAt(withItems(base, fileItem("/mnt/data/x", marked("x"))), "/mnt/./data/")},
		{"a helper inside", dirsAt(withItems(base, routedHelper("/mnt/data/h", protocolPlain, plain)), "/mnt/data")},
		{"a configuration file at the target", dirsAt(withItems(base, routedHelper("/mnt/h", protocolPlain, plain)), "/mnt/h.conf")},
		{"a socket inside", dirsAt(withItems(base, agentHelper("/bin/agent", "/mnt/data/agent.sock", "${ssh.key}")), "/mnt/data")},
		{"everything inside /", dirsAt(base, "/")},
		{"a relative target", dirsAt(base, "mnt/data")},
	})
}

// TestValidateHelperProtocolAndSlots checks the calling convention names, the
// slot names and which conventions take a Socket.
func TestValidateHelperProtocolAndSlots(t *testing.T) {
	base := validPlan()
	wantAccepted(t, []planCase{
		{protocolGit, withItems(base, routedHelper("/h", protocolGit, map[string]string{"username": marked("${tok.user}"), "password": marked("${tok.token}")}))},
		{protocolAWS, withItems(base, routedHelper("/h", protocolAWS, map[string]string{"AccessKeyId": marked("${free.id}"), "SecretAccessKey": marked("${free.secret}"), "SessionToken": marked("${free.session}")}))},
		{protocolDocker, withItems(base, routedHelper("/h", protocolDocker, map[string]string{"Username": marked("${tok.user}"), "Secret": marked("${tok.token}")}))},
		{protocolSSHAgent, withItems(base, agentHelper("/h", "/run/agent.sock", "${ssh.key}"))},
		{protocolPlain, withItems(base, routedHelper("/h", protocolPlain, map[string]string{"value": marked("${tok.token}")}))},
	})
	wantRejected(t, []planCase{
		{"an unknown protocol", withItems(base, routedHelper("/h", "netrc", map[string]string{"value": marked("${tok.token}")}))},
		{"a slot git-credential lacks", withItems(base, routedHelper("/h", protocolGit, map[string]string{"token": marked("${tok.token}")}))},
		{"a slot aws-credential-process lacks", withItems(base, routedHelper("/h", protocolAWS, map[string]string{"password": marked("${tok.token}")}))},
		{"a Socket on another protocol", withItems(base, Item{Helper: &HelperTarget{
			Path: "/h", Protocol: protocolPlain, Socket: "/run/agent.sock",
			Routes: []Route{{Slots: map[string]string{"value": marked("${tok.token}")}}},
		}})},
		{"an ssh-agent helper without a Socket", withItems(base, agentHelper("/h", "", "${ssh.key}"))},
	})
}

// TestValidateTemplateSyntax checks that a template with a syntax error is
// refused wherever it appears.
func TestValidateTemplateSyntax(t *testing.T) {
	base := validPlan()
	wantRejected(t, []planCase{
		{"an environment variable", withItems(base, envItem("A", marked("${tok.token")))},
		{"a file", withItems(base, fileItem("/f", marked("$x")))},
		{"a slot", withItems(base, routedHelper("/h", protocolPlain, map[string]string{"value": marked("${unknown(x)}")}))},
	})
}

// TestValidateTemplateAliases checks that every alias a template or a
// directory names must be in Use.
func TestValidateTemplateAliases(t *testing.T) {
	base := validPlan()
	foreign := base
	foreign.Dirs = []DirMount{{Alias: "elsewhere", Target: "/mnt/data"}}
	wantRejected(t, []planCase{
		{"an environment variable", withItems(base, envItem("A", marked("${nope.token}")))},
		{"inside an encoding", withItems(base, envItem("A", marked("${base64(${nope.token})}")))},
		{"a file", withItems(base, fileItem("/f", marked("${nope.token}")))},
		{"a slot", withItems(base, routedHelper("/h", protocolPlain, map[string]string{"value": marked("${nope.token}")}))},
		{"a key slot", withItems(base, agentHelper("/h", "/run/agent.sock", "${nope.key}"))},
		{"a directory", foreign},
	})
}

// formOnlyCase is the resolved aliases of planAliasCreds with the kind of one
// alias replaced, so that only the alias's form can refuse a field of it.
type formOnlyCase struct {
	name    string
	aliases map[string]aliasCredential
}

// formOnlyCases returns the aliases with the kind of alias unknown, and with
// it a free-form kind.
func formOnlyCases(alias string) []formOnlyCase {
	unknown := planAliasCreds()
	info := unknown[alias]
	info.kind = nil
	unknown[alias] = info
	free := planAliasCreds()
	info.kind = &credential.KindInfo{Name: "anything", Form: info.form, FreeForm: true}
	free[alias] = info
	return []formOnlyCase{{"of no known kind", unknown}, {"of a free-form kind", free}}
}

// wantRefusedByForm fails the case unless validatePlan refuses p with every
// formOnlyCases of alias, with an error that names the form.
func wantRefusedByForm(t *testing.T, p Plan, alias, form string) {
	t.Helper()
	for _, c := range formOnlyCases(alias) {
		err := validatePlan(p, c.aliases)
		what := "a " + form + " credential " + c.name
		wantInvalidPlan(t, what, err)
		if err != nil && !strings.Contains(err.Error(), form) {
			t.Errorf("%s: the error %q does not name the %s form", what, err, form)
		}
	}
}

// TestValidateTemplateDirectoryField checks that no template may reference a
// field of a directory credential, whatever its kind declares.
func TestValidateTemplateDirectoryField(t *testing.T) {
	base := validPlan()
	wantRejected(t, []planCase{
		{"an environment variable", withItems(base, envItem("A", marked("${dir.path}")))},
		{"a file", withItems(base, fileItem("/f", marked("${url(${dir.path})}")))},
		{"a slot", withItems(base, routedHelper("/h", protocolPlain, map[string]string{"value": marked("${dir.path}")}))},
	})
	wantRefusedByForm(t, withItems(base, envItem("A", marked("${dir.path}"))), "dir", "directory")
}

// TestValidateTemplateOutputFields checks that a field must be among the
// declared output fields of its kind, and that a free-form kind, a kind no
// enabled module declares and a credential that was not found are not
// checked.
func TestValidateTemplateOutputFields(t *testing.T) {
	base := validPlan()
	wantAccepted(t, []planCase{
		{"a declared field", withItems(base, envItem("A", marked("${tok.user}")))},
		{"a free-form kind", withItems(base, envItem("A", marked("${free.anything}")))},
		{"a kind no enabled module declares", withItems(base, envItem("A", marked("${orphan.anything}")))},
	})
	wantRejected(t, []planCase{
		{"an environment variable", withItems(base, envItem("A", marked("${tok.secret}")))},
		{"a file", withItems(base, fileItem("/f", marked("${json(${tok.secret})}")))},
		{"a slot", withItems(base, routedHelper("/h", protocolGit, map[string]string{"password": marked("${tok.secret}")}))},
	})

	unresolved := planAliasCreds()
	delete(unresolved, "tok")
	if err := validatePlan(withItems(base, envItem("A", marked("${tok.secret}"))), unresolved); err != nil {
		t.Errorf("a field of an alias whose credential was not found: err = %v, want the plan accepted", err)
	}
}

// TestValidateSigningFieldsOnlyInKeySlot checks that a signing credential may
// be referenced only from the key slot of an ssh-agent helper.
func TestValidateSigningFieldsOnlyInKeySlot(t *testing.T) {
	base := validPlan()
	wantAccepted(t, []planCase{{"the key slot", base}})
	wantRejected(t, []planCase{
		{"an environment variable", withItems(base, envItem("A", marked("${ssh.key}")))},
		{"a file", withItems(base, fileItem("/f", marked("${ssh.key}")))},
		{"a git-credential slot", withItems(base, routedHelper("/h", protocolGit, map[string]string{"password": marked("${ssh.key}")}))},
		{"a plain slot", withItems(base, routedHelper("/h", protocolPlain, map[string]string{"value": marked("${base64(${ssh.key})}")}))},
	})
	wantRefusedByForm(t, withItems(base, agentHelper(planAgentPath, planSocket, "${ssh.key}"), envItem("A", marked("${ssh.key}"))),
		"ssh", "signing")
}

// TestValidateSSHAgentHelper checks the rules of an ssh-agent helper: its key
// slots, its routes and its Socket.
func TestValidateSSHAgentHelper(t *testing.T) {
	base := validPlan()
	agent := func(socket, key string) Plan { return withItems(base, agentHelper(planAgentPath, socket, key)) }
	wantAccepted(t, []planCase{
		{"a Socket of 100 bytes", agent(socketOfLength(100), "${ssh.key}")},
		{"two routes", withItems(base, Item{Helper: &HelperTarget{
			Path: planAgentPath, Protocol: protocolSSHAgent, Socket: planSocket,
			Routes: []Route{{Slots: map[string]string{slotKey: "${ssh.key}"}}, {Host: "ignored", Slots: map[string]string{slotKey: "${ssh.key}"}}},
		}})},
	})
	var keySlots []planCase
	for _, key := range []string{
		"${ssh.key} ", marked("${ssh.key}"), "${ssh.key}${ssh.key}", "${base64(${ssh.key})}",
		"${ssh.private}", marked(""), "", "${root}", "${socket(" + planAgentPath + ")}",
	} {
		keySlots = append(keySlots, planCase{"the key slot " + key, agent(planSocket, key)})
	}
	wantRejected(t, keySlots)
	wantRejected(t, []planCase{
		{"a key slot naming a value credential", agent(planSocket, "${tok.key}")},
		{"a key slot naming a directory credential", agent(planSocket, "${dir.key}")},
		{"no route", withItems(base, Item{Helper: &HelperTarget{Path: planAgentPath, Protocol: protocolSSHAgent, Socket: planSocket}})},
		{"a route without a key slot", withItems(base, Item{Helper: &HelperTarget{
			Path: planAgentPath, Protocol: protocolSSHAgent, Socket: planSocket,
			Routes: []Route{{Slots: map[string]string{slotKey: "${ssh.key}"}}, {Slots: map[string]string{}}},
		}})},
		{"a relative Socket", agent("run/agent.sock", "${ssh.key}")},
		{"a Socket of 101 bytes", agent(socketOfLength(101), "${ssh.key}")},
		{"a Socket at another item's path", withItems(base, agentHelper(planAgentPath, "/f", "${ssh.key}"), fileItem("/f", marked("x")))},
		{"a Socket inside a directory", agent("/mnt/data/agent.sock", "${ssh.key}")},
	})

	unresolved := planAliasCreds()
	delete(unresolved, "ssh")
	if err := validatePlan(agent(planSocket, "${ssh.key}"), unresolved); err != nil {
		t.Errorf("a key slot naming an alias whose credential was not found: err = %v, want the plan accepted", err)
	}
}

// TestValidateSocketRefTarget checks that ${socket(…)} must name the path of
// an ssh-agent helper item of the plan, compared once cleaned.
func TestValidateSocketRefTarget(t *testing.T) {
	base := validPlan()
	agent := agentHelper(planAgentPath, planSocket, "${ssh.key}")
	git := routedHelper(planHelperPath, protocolGit, map[string]string{"password": marked("${tok.token}")})
	wantAccepted(t, []planCase{
		{"an unclean path", withItems(base, agent, envItem("SSH_AUTH_SOCK", marked("${socket(/usr/local/bin/../bin/./agent-helper)}")))},
		{"a file", withItems(base, agent, fileItem("/f", marked("IdentityAgent ${socket("+planAgentPath+")}")))},
	})
	wantRejected(t, []planCase{
		{"a helper of another protocol", withItems(base, agent, git, envItem("SSH_AUTH_SOCK", marked("${socket("+planHelperPath+")}")))},
		{"no item", withItems(base, agent, envItem("SSH_AUTH_SOCK", marked("${socket(/usr/local/bin/none)}")))},
		{"a file", withItems(base, agent, fileItem("/f", marked("${socket(/f)}")))},
	})
}

// TestValidateErrorsCarryNoValues checks that the error of a refused plan
// names the item and never carries Params or the literal text of a template,
// even when the broken part sits right after that text.
func TestValidateErrorsCarryNoValues(t *testing.T) {
	base := validPlan()
	withParams := func(p Plan) Plan {
		p.Use = maps.Clone(p.Use)
		for alias, use := range p.Use {
			use.Params = map[string]string{"marker": planParamsMarker, "other": marked("")}
			p.Use[alias] = use
		}
		return p
	}
	cases := []planCase{
		{"a syntax error after the text", withItems(base, envItem("A", marked("${")))},
		{"a lone $ after the text", withItems(base, fileItem("/f", marked("$")))},
		{"an undeclared field", withItems(base, envItem("A", marked("${tok.secret}")))},
		{"an alias outside Use", withItems(base, routedHelper("/h", protocolPlain, map[string]string{"value": marked("${nope.x}")}))},
		{"a signing field", withItems(base, envItem("A", marked("${ssh.key}")))},
		{"a key slot with text", withItems(base, agentHelper(planAgentPath, planSocket, marked("${ssh.key}")))},
		{"a socket reference", withItems(base, envItem("A", marked("${socket(/nowhere)}")))},
		{"a repeated name", withItems(base, envItem("A", marked("x")), envItem("A", marked("y")))},
	}
	for i := range cases {
		cases[i].plan = withParams(cases[i].plan)
	}
	wantRejected(t, cases)
}
