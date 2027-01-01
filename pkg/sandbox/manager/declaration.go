package manager

import (
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/vislake/speed/pkg/sandbox"
)

// completeDeclaration validates d against the configuration and the backend's
// capabilities and returns it in the form that is stored and compared: the
// image completed by sandbox.NormalizeImage and an empty port protocol written
// as tcp.
// Mounts, Target and SubPath included, are kept as declared. Mounts and a
// non-empty Ports are copies; an empty Ports is returned as given. The error
// wraps sandbox.ErrInvalidRequest, sandbox.ErrImageNotAllowed or
// sandbox.ErrMountNotAllowed and never carries an environment value. Whether a
// mount source is declared, or a path exists, is for the backend to decide.
func completeDeclaration(d sandbox.Declaration, cfg config, caps sandbox.Capabilities) (sandbox.Declaration, error) {
	image, err := sandbox.NormalizeImage(d.Image)
	if err != nil {
		return sandbox.Declaration{}, err
	}
	allowed, err := cfg.Images.Allows(image)
	if err != nil {
		return sandbox.Declaration{}, err
	}
	if !allowed {
		return sandbox.Declaration{}, fmt.Errorf("%w: image %q", sandbox.ErrImageNotAllowed, image)
	}
	d.Image = image

	if !cfg.AllowRoot && (d.User.UID == 0 || d.User.GID == 0) {
		return sandbox.Declaration{}, fmt.Errorf("%w: user %d:%d runs as root and allow-root is off",
			sandbox.ErrInvalidRequest, d.User.UID, d.User.GID)
	}
	if err = checkDeclaredMounts(d.Mounts); err != nil {
		return sandbox.Declaration{}, err
	}
	if d.Ports, err = completeDeclaredPorts(d.Ports); err != nil {
		return sandbox.Declaration{}, err
	}
	if err = checkDeclaredLimits(d.Limits); err != nil {
		return sandbox.Declaration{}, err
	}
	if d.Isolated && !caps.Isolation {
		return sandbox.Declaration{}, fmt.Errorf("%w: the backend does not provide isolation", sandbox.ErrInvalidRequest)
	}
	if err = checkDeclaredPreparation(d, caps); err != nil {
		return sandbox.Declaration{}, err
	}
	for key := range d.Labels {
		if key == "" {
			return sandbox.Declaration{}, fmt.Errorf("%w: a label has an empty key", sandbox.ErrInvalidRequest)
		}
	}
	for key := range d.Env {
		if key == "" {
			return sandbox.Declaration{}, fmt.Errorf("%w: an environment variable has an empty name", sandbox.ErrInvalidRequest)
		}
	}
	d.Mounts = slices.Clone(d.Mounts)
	return d, nil
}

// checkDeclaredMounts judges targets by their path.Clean form: they must be
// absolute, distinct, not the root, and not equal to, inside or above the
// reserved directories. A target may lie inside another mount.
func checkDeclaredMounts(mounts []sandbox.Mount) error {
	seen := make(map[string]struct{}, len(mounts))
	for i, m := range mounts {
		if !path.IsAbs(m.Target) {
			return fmt.Errorf("%w: mounts[%d] target %q is not an absolute path", sandbox.ErrInvalidRequest, i, m.Target)
		}
		target := path.Clean(m.Target)
		if target == "/" {
			return fmt.Errorf("%w: mounts[%d] target is the root directory", sandbox.ErrInvalidRequest, i)
		}
		for _, reserved := range []string{sandbox.RecordDir, sandbox.SupervisorDir, sandbox.ScratchDir} {
			if pathWithin(target, reserved) || pathWithin(reserved, target) {
				return fmt.Errorf("%w: mounts[%d] target %q overlaps %s", sandbox.ErrInvalidRequest, i, m.Target, reserved)
			}
		}
		if _, dup := seen[target]; dup {
			return fmt.Errorf("%w: mounts[%d] target %q is declared twice", sandbox.ErrInvalidRequest, i, m.Target)
		}
		seen[target] = struct{}{}
		if err := checkDeclaredSubPath(i, m); err != nil {
			return err
		}
	}
	return nil
}

// pathWithin reports whether the clean absolute path p is dir or lies inside it.
func pathWithin(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+"/")
}

// checkDeclaredSubPath rejects an absolute sub path and one whose ".." leaves
// the source's root, the latter carrying the mount; a ".." that stays inside
// the root is fine.
func checkDeclaredSubPath(index int, m sandbox.Mount) error {
	sub := m.SubPath
	if path.IsAbs(sub) {
		return fmt.Errorf("%w: mounts[%d] sub path %q is absolute", sandbox.ErrInvalidRequest, index, sub)
	}
	depth := 0
	for part := range strings.SplitSeq(sub, "/") {
		switch part {
		case "", ".":
		case "..":
			depth--
			if depth < 0 {
				return &sandbox.MountNotAllowedError{
					Source: m.Source, SubPath: sub, Target: m.Target,
					Err: fmt.Errorf("%w: mounts[%d] sub path %q leaves the source", sandbox.ErrMountNotAllowed, index, sub),
				}
			}
		default:
			depth++
		}
	}
	return nil
}

// passwdPath is the file a Passwd preparation item writes.
const passwdPath = "/etc/passwd"

var passwdName = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

func declaresPreparation(p sandbox.Preparation) bool {
	return p.Passwd != nil || len(p.Links) > 0
}

// checkDeclaredPreparation judges the preparation items by their form alone,
// against mounts that checkDeclaredMounts has already accepted.
func checkDeclaredPreparation(d sandbox.Declaration, caps sandbox.Capabilities) error {
	p := d.Preparation
	if !declaresPreparation(p) {
		return nil
	}
	if !caps.Preparation {
		return fmt.Errorf("%w: the backend does not write preparation items", sandbox.ErrInvalidRequest)
	}
	var written []string
	if e := p.Passwd; e != nil {
		if !passwdName.MatchString(e.Name) {
			return fmt.Errorf("%w: preparation passwd name %q is not a portable user name", sandbox.ErrInvalidRequest, e.Name)
		}
		for _, f := range [...]struct{ name, value string }{{"home", e.Home}, {"shell", e.Shell}} {
			if !cleanAbsolute(f.value) || strings.ContainsFunc(f.value, func(r rune) bool { return r == ':' || unicode.IsControl(r) }) {
				return fmt.Errorf("%w: preparation passwd %s %q is not a clean absolute path free of colons and control characters",
					sandbox.ErrInvalidRequest, f.name, f.value)
			}
		}
		written = append(written, passwdPath)
	}
	names := make(map[string]struct{}, len(p.Links))
	for i, l := range p.Links {
		if l.Name == "" || l.Name == "." || l.Name == ".." || len(l.Name) > 255 ||
			strings.ContainsFunc(l.Name, func(r rune) bool { return r == '/' || unicode.IsControl(r) }) {
			return fmt.Errorf("%w: preparation links[%d] name %q is not one path segment", sandbox.ErrInvalidRequest, i, l.Name)
		}
		if _, dup := names[l.Name]; dup {
			return fmt.Errorf("%w: preparation links[%d] name %q is declared twice", sandbox.ErrInvalidRequest, i, l.Name)
		}
		names[l.Name] = struct{}{}
		if !cleanAbsolute(l.Target) {
			return fmt.Errorf("%w: preparation links[%d] target %q is not a clean absolute path", sandbox.ErrInvalidRequest, i, l.Target)
		}
		if m, ok := innermostMount(d.Mounts, l.Target); !ok || !m.ReadOnly {
			return fmt.Errorf("%w: preparation links[%d] target %q is not in a read-only mount", sandbox.ErrInvalidRequest, i, l.Target)
		}
	}
	if len(p.Links) > 0 {
		written = append(written, sandbox.LinkDir)
	}
	for i, m := range d.Mounts {
		target := path.Clean(m.Target)
		for _, w := range written {
			if pathWithin(target, w) || pathWithin(w, target) {
				return fmt.Errorf("%w: mounts[%d] target %q overlaps %s, which the preparation writes",
					sandbox.ErrInvalidRequest, i, m.Target, w)
			}
		}
	}
	return nil
}

func cleanAbsolute(p string) bool {
	return path.IsAbs(p) && path.Clean(p) == p
}

// innermostMount returns the mount with the longest target that the clean
// absolute path p lies in.
func innermostMount(mounts []sandbox.Mount, p string) (sandbox.Mount, bool) {
	var best sandbox.Mount
	bestLen := -1
	for _, m := range mounts {
		if target := path.Clean(m.Target); pathWithin(p, target) && len(target) > bestLen {
			best, bestLen = m, len(target)
		}
	}
	return best, bestLen >= 0
}

func samePreparation(a, b sandbox.Preparation) bool {
	if (a.Passwd == nil) != (b.Passwd == nil) || (a.Passwd != nil && *a.Passwd != *b.Passwd) {
		return false
	}
	return slices.Equal(a.Links, b.Links)
}

// completeDeclaredPorts checks the ports and returns a copy whose empty
// protocols are tcp.
func completeDeclaredPorts(ports []sandbox.Port) ([]sandbox.Port, error) {
	if len(ports) == 0 {
		return ports, nil
	}
	out := make([]sandbox.Port, len(ports))
	seen := make(map[sandbox.Port]struct{}, len(ports))
	for i, p := range ports {
		if p.Port == 0 {
			return nil, fmt.Errorf("%w: ports[%d] has port 0", sandbox.ErrInvalidRequest, i)
		}
		switch p.Protocol {
		case "":
			p.Protocol = sandbox.TCP
		case sandbox.TCP, sandbox.UDP:
		default:
			return nil, fmt.Errorf("%w: ports[%d] protocol %q is not tcp or udp", sandbox.ErrInvalidRequest, i, p.Protocol)
		}
		if _, dup := seen[p]; dup {
			return nil, fmt.Errorf("%w: ports[%d] %d/%s is declared twice", sandbox.ErrInvalidRequest, i, p.Port, p.Protocol)
		}
		seen[p] = struct{}{}
		out[i] = p
	}
	return out, nil
}

func checkDeclaredLimits(l sandbox.Limits) error {
	for name, v := range map[string]int64{
		"cpu": l.CPUMillis, "memory": l.MemoryBytes, "pids": l.PIDs, "disk": l.DiskBytes,
	} {
		if v < 0 {
			return fmt.Errorf("%w: the %s limit is negative", sandbox.ErrInvalidRequest, name)
		}
	}
	return nil
}

// sameStoredDeclaration reports whether the stored row and its label rows
// hold the declaration d, which completeDeclaration has already completed.
// Env is not compared, and limits are compared as declared. A stored column
// that does not decode is an internal error.
func sameStoredDeclaration(row sandboxRow, labels []labelRow, d sandbox.Declaration) (bool, error) {
	stored, err := row.decodeDeclaration()
	if err != nil {
		return false, err
	}
	declaredLimits, err := decodeColumnValue[sandbox.Limits](row.ID, "declared_limits", row.DeclaredLimits)
	if err != nil {
		return false, err
	}
	storedLabels := make(map[string]string, len(labels))
	for _, l := range labels {
		storedLabels[l.Key] = l.Value
	}
	return row.Image == d.Image &&
		stored.user == d.User &&
		slices.Equal(stored.mounts, d.Mounts) &&
		slices.EqualFunc(stored.ports, d.Ports, samePortOnWire) &&
		declaredLimits == d.Limits &&
		row.Isolated == d.Isolated &&
		row.Calls == d.Calls &&
		samePreparation(stored.preparation, d.Preparation) &&
		maps.Equal(storedLabels, d.Labels), nil
}

func samePortOnWire(a, b sandbox.Port) bool {
	return a.Port == b.Port && portProtocol(a) == portProtocol(b)
}

func portProtocol(p sandbox.Port) sandbox.Protocol {
	if p.Protocol == "" {
		return sandbox.TCP
	}
	return p.Protocol
}

// revalidateStoredDeclaration checks a suspended row against the current
// configuration and capabilities before it runs again: the image must still
// be allowed, allow-root must still admit its user, and an isolated sandbox or
// one with preparation items needs a backend that still provides them. The
// error wraps the sentinel Create answers for the same fault; a preparation
// column that does not decode is an internal error.
func revalidateStoredDeclaration(row sandboxRow, cfg config, caps sandbox.Capabilities) error {
	allowed, err := cfg.Images.Allows(row.Image)
	if err != nil {
		return err
	}
	if !allowed {
		return fmt.Errorf("%w: image %q", sandbox.ErrImageNotAllowed, row.Image)
	}
	if !cfg.AllowRoot && (row.UID == 0 || row.GID == 0) {
		return fmt.Errorf("%w: user %d:%d runs as root and allow-root is off",
			sandbox.ErrInvalidRequest, row.UID, row.GID)
	}
	if row.Isolated && !caps.Isolation {
		return fmt.Errorf("%w: the backend does not provide isolation", sandbox.ErrInvalidRequest)
	}
	preparation, err := decodePreparation(row.ID, row.Preparation)
	if err != nil {
		return err
	}
	if declaresPreparation(preparation) && !caps.Preparation {
		return fmt.Errorf("%w: the backend does not write preparation items", sandbox.ErrInvalidRequest)
	}
	return nil
}
