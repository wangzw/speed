package delivery

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/vislake/speed/pkg/credential"
)

// maxSocketPath is the longest Socket a plan may give, in bytes.
const maxSocketPath = 100

// slotKey is the one slot of the ssh-agent convention.
const slotKey = "key"

// validatePlan checks the rules of p that need neither the environment nor
// the core: the item forms, the variable names, the paths, the calling
// conventions and their slots, the templates and the signing entries. aliases
// is what aliasInfo resolved for p.Use. A broken rule answers an error
// wrapping ErrInvalidPlan that names the item, path, alias or variable and
// never a value. The paths are checked against the directories apart, by
// validateDirOverlap.
func validatePlan(p Plan, aliases map[string]aliasCredential) error {
	c := planCheck{p: p, aliases: aliases, agents: map[string]bool{}}
	if err := c.shapes(); err != nil {
		return err
	}
	if err := c.paths(); err != nil {
		return err
	}
	for i, m := range p.Dirs {
		if _, ok := p.Use[m.Alias]; !ok {
			return invalidPlan("directory %d (alias %q): the alias is not in Use", i, m.Alias)
		}
	}
	return c.templates()
}

// validateDirOverlap checks dirs against p: every Target must be an absolute
// path, and no file, helper, helper configuration file or signing socket of p
// may lie at or inside one. A broken rule answers an error wrapping
// ErrInvalidPlan.
func validateDirOverlap(p Plan, dirs []DirMount) error {
	for i, m := range dirs {
		if !path.IsAbs(m.Target) {
			return invalidPlan("directory %d (alias %q): the target %q is not an absolute path", i, m.Alias, m.Target)
		}
	}
	for _, placed := range planPaths(p) {
		for i, m := range dirs {
			if pathWithin(placed.path, path.Clean(m.Target)) {
				return invalidPlan("%s at %q lies inside directory %d (alias %q) at %q",
					placed.what, placed.path, i, m.Alias, m.Target)
			}
		}
	}
	return nil
}

// planCheck carries one run of validatePlan. agents holds the cleaned Path of
// every ssh-agent helper item, which ${socket(…)} may name.
type planCheck struct {
	p       Plan
	aliases map[string]aliasCredential
	agents  map[string]bool
}

func invalidPlan(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidPlan, fmt.Sprintf(format, args...))
}

// itemLabel names item i of a plan in an error.
func itemLabel(i int, it Item) string {
	switch {
	case it.Env != "":
		return fmt.Sprintf("item %d (env %q)", i, it.Env)
	case it.File != nil:
		return fmt.Sprintf("item %d (file %q)", i, it.File.Path)
	case it.Helper != nil:
		return fmt.Sprintf("item %d (helper %q)", i, it.Helper.Path)
	}
	return fmt.Sprintf("item %d", i)
}

// shapes checks the form of every item, the variable names and the helper
// items' conventions, slots and sockets.
func (c *planCheck) shapes() error {
	names := map[string]int{}
	for i, it := range c.p.Items {
		f, ok := itemForm(it)
		if !ok {
			return invalidPlan("item %d: exactly one of Env, File and Helper must be set", i)
		}
		switch f {
		case formEnv:
			if strings.ContainsAny(it.Env, "=\x00") {
				return invalidPlan("%s: the variable name holds = or NUL", itemLabel(i, it))
			}
			if j, dup := names[it.Env]; dup {
				return invalidPlan("items %d and %d both declare the variable %q", j, i, it.Env)
			}
			names[it.Env] = i
		case formHelper:
			if err := c.helperShape(itemLabel(i, it), it.Helper); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *planCheck) helperShape(label string, h *HelperTarget) error {
	spec, ok := lookupProtocol(h.Protocol)
	if !ok {
		return invalidPlan("%s: unknown protocol %q", label, h.Protocol)
	}
	for r, route := range h.Routes {
		for _, slot := range slices.Sorted(maps.Keys(route.Slots)) {
			if !spec.hasSlot(slot) {
				return invalidPlan("%s: route %d: protocol %s has no slot %q", label, r, h.Protocol, slot)
			}
		}
	}
	if h.Protocol != protocolSSHAgent {
		if h.Socket != "" {
			return invalidPlan("%s: only an ssh-agent helper takes a Socket", label)
		}
		return nil
	}
	switch {
	case h.Socket == "":
		return invalidPlan("%s: an ssh-agent helper needs a Socket", label)
	case !path.IsAbs(h.Socket):
		return invalidPlan("%s: the Socket %q is not an absolute path", label, h.Socket)
	case len(h.Socket) > maxSocketPath:
		return invalidPlan("%s: the Socket is %d bytes long, more than %d", label, len(h.Socket), maxSocketPath)
	case len(h.Routes) == 0:
		return invalidPlan("%s: an ssh-agent helper needs a route", label)
	}
	for r, route := range h.Routes {
		if _, ok := route.Slots[slotKey]; !ok {
			return invalidPlan("%s: route %d has no %s slot", label, r, slotKey)
		}
	}
	c.agents[path.Clean(h.Path)] = true
	return nil
}

// paths checks that every file and helper path is absolute and that no two
// paths p places coincide once cleaned.
func (c *planCheck) paths() error {
	for i, it := range c.p.Items {
		switch {
		case it.File != nil && !path.IsAbs(it.File.Path):
			return invalidPlan("%s: the path is not absolute", itemLabel(i, it))
		case it.Helper != nil && !path.IsAbs(it.Helper.Path):
			return invalidPlan("%s: the path is not absolute", itemLabel(i, it))
		}
	}
	seen := map[string]string{}
	for _, placed := range planPaths(c.p) {
		if first, dup := seen[placed.path]; dup {
			return invalidPlan("%s and %s are both at %q", first, placed.what, placed.path)
		}
		seen[placed.path] = placed.what
	}
	return nil
}

// placedPath is a lexically cleaned path a plan places in the environment, with
// what places it.
type placedPath struct {
	path string
	what string
}

// planPaths lists every path p places apart from its directories: each file,
// each helper with its configuration file, and each signing socket.
func planPaths(p Plan) []placedPath {
	var out []placedPath
	for i, it := range p.Items {
		label := itemLabel(i, it)
		switch {
		case it.File != nil:
			out = append(out, placedPath{path: path.Clean(it.File.Path), what: label})
		case it.Helper != nil:
			hp := path.Clean(it.Helper.Path)
			out = append(out,
				placedPath{path: hp, what: label},
				placedPath{path: hp + ".conf", what: label + " configuration file"})
			if it.Helper.Socket != "" {
				out = append(out, placedPath{path: path.Clean(it.Helper.Socket), what: label + " socket"})
			}
		}
	}
	return out
}

// pathWithin reports whether the cleaned absolute path p is dir or lies inside
// it.
func pathWithin(p, dir string) bool {
	return p == dir || dir == "/" || strings.HasPrefix(p, dir+"/")
}

// templates parses the value of every environment variable and file item and
// every route slot, and checks what they reference.
func (c *planCheck) templates() error {
	for i, it := range c.p.Items {
		label := itemLabel(i, it)
		if it.Helper == nil {
			if err := c.template(label, it.Value); err != nil {
				return err
			}
			continue
		}
		for r, route := range it.Helper.Routes {
			for _, slot := range slices.Sorted(maps.Keys(route.Slots)) {
				where := fmt.Sprintf("%s route %d slot %q", label, r, slot)
				var err error
				if it.Helper.Protocol == protocolSSHAgent && slot == slotKey {
					err = c.keySlot(where, route.Slots[slot])
				} else {
					err = c.template(where, route.Slots[slot])
				}
				if err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// template checks a template other than an ssh-agent key slot.
func (c *planCheck) template(where, s string) error {
	t, err := parseTemplate(s)
	if err != nil {
		return fmt.Errorf("%s: %w", where, err)
	}
	for _, ref := range t.refs() {
		if err = c.fieldRef(where, ref); err != nil {
			return err
		}
	}
	for _, socket := range t.sockets() {
		if !c.agents[path.Clean(socket)] {
			return invalidPlan("%s: ${socket(%s)} names no ssh-agent helper item", where, socket)
		}
	}
	return nil
}

// fieldRef checks a field reference outside an ssh-agent key slot. An alias
// aliasInfo did not resolve is not checked further.
func (c *planCheck) fieldRef(where string, ref fieldRef) error {
	if _, ok := c.p.Use[ref.Alias]; !ok {
		return invalidPlan("%s: alias %q is not in Use", where, ref.Alias)
	}
	info, known := c.aliases[ref.Alias]
	if !known {
		return nil
	}
	switch info.form {
	case credential.FormDirectory:
		return invalidPlan("%s: alias %q names a directory credential, which has no fields", where, ref.Alias)
	case credential.FormSigning:
		return invalidPlan("%s: alias %q names a signing credential, which only an ssh-agent %s slot may reference",
			where, ref.Alias, slotKey)
	}
	if info.kind != nil && !info.kind.FreeForm && !slices.Contains(info.kind.Outputs, ref.Field) {
		return invalidPlan("%s: kind %q of alias %q declares no output field %q", where, info.kind.Name, ref.Alias, ref.Field)
	}
	return nil
}

// keySlot checks the key slot of an ssh-agent route: a single ${alias.key}
// whose alias names a signing credential.
func (c *planCheck) keySlot(where, s string) error {
	t, err := parseTemplate(s)
	if err != nil {
		return fmt.Errorf("%s: %w", where, err)
	}
	if len(t.parts) != 1 || t.parts[0].kind != partField || t.parts[0].ref.Field != slotKey {
		return invalidPlan("%s: the slot must be a single ${alias.%s}", where, slotKey)
	}
	alias := t.parts[0].ref.Alias
	if _, ok := c.p.Use[alias]; !ok {
		return invalidPlan("%s: alias %q is not in Use", where, alias)
	}
	if info, known := c.aliases[alias]; known && info.form != credential.FormSigning {
		return invalidPlan("%s: alias %q names a %s credential, not a signing one", where, alias, info.form)
	}
	return nil
}
