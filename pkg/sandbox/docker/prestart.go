package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/sandbox"
)

const (
	// prestartDirMode is the mode of the directories the backend puts into a container.
	prestartDirMode = 0o755
	// prestartSupervisorMode lets every identity read and execute a supervisor but not rewrite it.
	prestartSupervisorMode = 0o555
	// prestartCallMode lets every identity read and execute the call program; being owned by root it
	// can be rewritten by root alone.
	prestartCallMode = 0o755
	// prestartScratchMode keeps sandbox.ScratchDir to the run identity alone.
	prestartScratchMode = 0o700
	// prestartGenerationMode lets every identity read the generation file but not rewrite it.
	prestartGenerationMode = 0o444
	// prestartPasswdMode is the mode of an /etc/passwd the preparation makes.
	prestartPasswdMode = 0o644
	prestartLinkMode   = 0o777

	// preparationPasswdPath is the file a Passwd preparation item writes.
	preparationPasswdPath = "/etc/passwd"
	// preparationPasswdLimit bounds the /etc/passwd a preparation reads and rewrites.
	preparationPasswdLimit = 1 << 20
)

// prepareContainerForStart is what runs before every start of a container, a freshly created one and
// an existing stopped one alike. It inspects the container's file system and decides what the
// preparation items of inst need (inspectPreparation), then runs mounts, which is
// prepareMountTargets for a container that has never been started and compareMountTargets for
// one started before (nil for none), then puts into the container, in this order: the supervisor
// program for arch, the same program at sandbox.CallPath, inst.Generation at sandbox.GenerationPath,
// sandbox.ScratchDir, the ownership of the record volume's root and the preparation items.
// Inspection comes first so nothing, the mount target record included, is written into a container
// that turns out to be unusable.
//
// sandbox.ScratchDir is put as a directory owned by the run identity with mode 0700. One that
// exists keeps its content and has its owner and mode set again by the same put.
//
// The inspection's first call is the archive-get of "/", so it is the call that meets the
// daemon's refusal to lay the mounts, with the refusal's text; a failure of the inspection is
// answered as mountLocationRefusal describes.
//
// The inspection reads each entry's type, owner and permission bits from the first header of an
// archive call; the daemon's stat call gives no owner. It refuses with sandbox.ErrImageUnusable
// when the root directory can be written by the run identity (not checked for uid 0), when
// sandbox.SupervisorDir exists and is not a directory owned by root that the identity cannot
// write, when an entry directly below it is neither a regular file nor a directory that passes
// the same check, when sandbox.RecordDir is a symbolic link, or when sandbox.ScratchDir exists and
// is not a directory, a symbolic link being judged as the link. The supervisor directories belong
// to root, which a uid 0 identity is, so for it only their ownership is checked.
// sandbox.SupervisorDir is created by the placement when it is missing. Regular files directly
// below sandbox.SupervisorDir, the generation file and others, are not inspected; the placement
// of sandbox.CallPath looks at its own path.
//
// An instance without a supervisor for arch fails with sandbox.ErrSupervisorUnavailable. Every
// other failure of the daemon is returned as the calls wrapper made it.
func (r *dockerRuntime) prepareContainerForStart(ctx context.Context, container string, inst sandbox.Instance, arch string,
	mounts func(context.Context, sandbox.Instance) error,
) error {
	if err := r.inspectContainerBeforeStart(ctx, container, inst); err != nil {
		return mountLocationRefusal(inst.Mounts, err)
	}
	preparation, prepErr := r.inspectPreparation(ctx, container, inst)
	if prepErr != nil {
		return prepErr
	}
	if mounts != nil {
		if err := mounts(ctx, inst); err != nil {
			return err
		}
	}
	if err := r.placeSupervisorCopy(ctx, container, inst, arch); err != nil {
		return err
	}
	if err := r.placeCallCopy(ctx, container, inst, arch); err != nil {
		return err
	}
	generation, err := prestartArchive(prestartEntry{
		name: path.Base(sandbox.GenerationPath), mode: prestartGenerationMode,
		body: []byte(strconv.FormatInt(inst.Generation, 10)),
	})
	if err != nil {
		return err
	}
	if err := r.calls.ArchivePut(ctx, inst.SandboxID, container, client.CopyToContainerOptions{
		DestinationPath: sandbox.SupervisorDir, Content: generation,
	}); err != nil {
		return fmt.Errorf("writing the generation: %w", err)
	}
	if err := r.giveScratchDirToIdentity(ctx, container, inst); err != nil {
		return err
	}
	if err := r.giveRecordVolumeRootToIdentity(ctx, container, inst); err != nil {
		return err
	}
	return r.writePreparation(ctx, inst.SandboxID, container, preparation)
}

// preparationPut is one archive of preparation items and the directory it is put into.
type preparationPut struct {
	dest    string
	entries []prestartEntry
}

// preparationPaths are the paths the preparation items of p write.
func preparationPaths(p sandbox.Preparation) []string {
	var out []string
	if p.Passwd != nil {
		out = append(out, preparationPasswdPath)
	}
	if len(p.Links) > 0 {
		out = append(out, sandbox.LinkDir)
	}
	return out
}

// inspectPreparation decides what the preparation items of inst still need, reading the container
// and putting nothing into it. A link name that is not one path segment and a passwd field holding
// a colon or a newline answer sandbox.ErrInvalidRequest before the container is read. A level on
// the way that is not a directory, an /etc/passwd that is not a regular file or holds more than
// preparationPasswdLimit bytes, a passwd name another uid holds, and a link path that holds
// anything but a link to the declared target answer sandbox.ErrImageUnusable naming the path or
// the name.
func (r *dockerRuntime) inspectPreparation(ctx context.Context, container string, inst sandbox.Instance) ([]preparationPut, error) {
	if err := checkPreparationItems(inst.Preparation); err != nil {
		return nil, err
	}
	var puts []preparationPut
	if e := inst.Preparation.Passwd; e != nil {
		put, err := r.inspectPasswd(ctx, container, inst, *e)
		if err != nil {
			return nil, err
		}
		puts = append(puts, put)
	}
	if len(inst.Preparation.Links) > 0 {
		put, err := r.inspectLinks(ctx, container, inst)
		if err != nil {
			return nil, err
		}
		puts = append(puts, put)
	}
	return puts, nil
}

// checkPreparationItems refuses the items that would put a link outside sandbox.LinkDir or break a
// line of /etc/passwd, whatever the caller checked before.
func checkPreparationItems(p sandbox.Preparation) error {
	if e := p.Passwd; e != nil {
		for _, field := range []string{e.Name, e.Home, e.Shell} {
			if strings.ContainsAny(field, ":\n") {
				return fmt.Errorf("%w: the passwd field %q holds a colon or a newline", sandbox.ErrInvalidRequest, field)
			}
		}
	}
	for _, l := range p.Links {
		if l.Name == "" || l.Name == "." || l.Name == ".." || strings.Contains(l.Name, "/") {
			return fmt.Errorf("%w: the link name %q is not one path segment", sandbox.ErrInvalidRequest, l.Name)
		}
	}
	return nil
}

// inspectPasswd returns the archive that appends the entry e of inst.User to /etc/passwd, with no
// entries when the file holds one for the uid already. The copy keeps the owner, group and mode of
// the file; a missing file is made as root with mode 0644, in a missing /etc when need be.
func (r *dockerRuntime) inspectPasswd(ctx context.Context, container string, inst sandbox.Instance, e sandbox.PasswdEntry) (preparationPut, error) {
	id := inst.SandboxID
	put, missing, err := r.preparationLevels(ctx, id, container, path.Dir(preparationPasswdPath))
	if err != nil {
		return preparationPut{}, err
	}
	file := prestartEntry{name: preparationName(put.dest, preparationPasswdPath), mode: prestartPasswdMode}
	var current []byte
	if !missing {
		tooLarge := fmt.Errorf("%w: %s holds more than %d bytes", sandbox.ErrImageUnusable, preparationPasswdPath, preparationPasswdLimit)
		_, err = r.prestartWalk(ctx, id, container, preparationPasswdPath, func(h *tar.Header, body io.Reader) (bool, error) {
			if h.Typeflag != tar.TypeReg {
				return false, fmt.Errorf("%w: %s is not a regular file", sandbox.ErrImageUnusable, preparationPasswdPath)
			}
			if h.Size > preparationPasswdLimit {
				return false, tooLarge
			}
			read, readErr := io.ReadAll(io.LimitReader(body, preparationPasswdLimit+1))
			if readErr != nil {
				return false, fmt.Errorf("%w: reading %s: %w", sandbox.ErrRuntimeUnavailable, preparationPasswdPath, readErr)
			}
			if len(read) > preparationPasswdLimit {
				return false, tooLarge
			}
			current, file.mode, file.uid, file.gid = read, h.Mode, int64(h.Uid), int64(h.Gid)
			return false, nil
		})
		if err != nil {
			return preparationPut{}, err
		}
	}
	line := fmt.Sprintf("%s:x:%d:%d::%s:%s\n", e.Name, inst.User.UID, inst.User.GID, e.Home, e.Shell)
	if file.body, err = passwdWithEntry(current, e.Name, inst.User.UID, line); err != nil || file.body == nil {
		return preparationPut{}, err
	}
	put.entries = append(put.entries, file)
	return put, nil
}

// passwdWithEntry returns passwd with line appended, or nil when a line whose third field is a
// decimal number equal to uid exists; comment lines starting with "#" and lines with another third
// field take no part. A name another uid's line holds is sandbox.ErrImageUnusable.
func passwdWithEntry(passwd []byte, name string, uid uint32, line string) ([]byte, error) {
	taken := false
	for l := range strings.SplitSeq(string(passwd), "\n") {
		if strings.HasPrefix(l, "#") {
			continue
		}
		fields := strings.Split(l, ":")
		if len(fields) < 3 {
			continue
		}
		id, err := strconv.ParseUint(fields[2], 10, 32)
		if err != nil {
			continue
		}
		if uint32(id) == uid {
			return nil, nil
		}
		taken = taken || fields[0] == name
	}
	if taken {
		return nil, fmt.Errorf("%w: the name %q in %s belongs to another uid", sandbox.ErrImageUnusable, name, preparationPasswdPath)
	}
	out := bytes.Clone(passwd)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	return append(out, line...), nil
}

// inspectLinks returns the archive of the links under sandbox.LinkDir that are not there yet. A
// link that already points at its target is left alone.
func (r *dockerRuntime) inspectLinks(ctx context.Context, container string, inst sandbox.Instance) (preparationPut, error) {
	id := inst.SandboxID
	put, missing, err := r.preparationLevels(ctx, id, container, sandbox.LinkDir)
	if err != nil {
		return preparationPut{}, err
	}
	for _, l := range inst.Preparation.Links {
		where := sandbox.LinkDir + "/" + l.Name
		if !missing {
			h, found, err := r.prestartFirstHeader(ctx, id, container, where)
			if err != nil {
				return preparationPut{}, err
			}
			if found && h.Typeflag == tar.TypeSymlink && h.Linkname == l.Target {
				continue
			}
			if found {
				return preparationPut{}, fmt.Errorf("%w: %s holds something other than a link to %q", sandbox.ErrImageUnusable, where, l.Target)
			}
		}
		put.entries = append(put.entries, prestartEntry{name: preparationName(put.dest, where), link: l.Target, mode: prestartLinkMode})
	}
	return put, nil
}

// preparationLevels walks dir from the root. It returns an archive rooted at the deepest level that
// exists, holding root-owned entries for the levels below it that do not, and whether any was
// missing. A level that is not a directory, a link included, is sandbox.ErrImageUnusable. Only the
// missing levels are put, so the levels that exist keep their owner and mode.
func (r *dockerRuntime) preparationLevels(ctx context.Context, id, container, dir string) (preparationPut, bool, error) {
	put := preparationPut{dest: "/"}
	parts := strings.Split(strings.TrimPrefix(dir, "/"), "/")
	for i := range parts {
		level := "/" + path.Join(parts[:i+1]...)
		h, found, err := r.prestartFirstHeader(ctx, id, container, level)
		if err != nil {
			return preparationPut{}, false, err
		}
		if !found {
			for j := i; j < len(parts); j++ {
				put.entries = append(put.entries, prestartEntry{
					name: preparationName(put.dest, "/"+path.Join(parts[:j+1]...)), dir: true, mode: prestartDirMode,
				})
			}
			return put, true, nil
		}
		if h.Typeflag != tar.TypeDir {
			return preparationPut{}, false, fmt.Errorf("%w: %s is not a directory", sandbox.ErrImageUnusable, level)
		}
		put.dest = level
	}
	return put, false, nil
}

// preparationName is the name of p in an archive put at dest.
func preparationName(dest, p string) string {
	return strings.TrimPrefix(strings.TrimPrefix(p, dest), "/")
}

// writePreparation puts the archives inspectPreparation decided on, skipping the empty ones.
func (r *dockerRuntime) writePreparation(ctx context.Context, id, container string, puts []preparationPut) error {
	for _, p := range puts {
		if len(p.entries) == 0 {
			continue
		}
		content, err := prestartArchive(p.entries...)
		if err != nil {
			return err
		}
		if err := r.calls.ArchivePut(ctx, id, container, client.CopyToContainerOptions{DestinationPath: p.dest, Content: content}); err != nil {
			return fmt.Errorf("writing the preparation items: %w", err)
		}
	}
	return nil
}

// placeSupervisorIntoRunningContainer puts the supervisor for arch, and then the same program at
// sandbox.CallPath, into a container that is running, by the rules of prepareContainerForStart's
// placement. It inspects nothing and writes no generation: the container is not about to start.
func (r *dockerRuntime) placeSupervisorIntoRunningContainer(ctx context.Context, container string, inst sandbox.Instance, arch string) error {
	if err := r.placeSupervisorCopy(ctx, container, inst, arch); err != nil {
		return err
	}
	return r.placeCallCopy(ctx, container, inst, arch)
}

// inspectContainerBeforeStart is the inspection prepareContainerForStart describes.
func (r *dockerRuntime) inspectContainerBeforeStart(ctx context.Context, container string, inst sandbox.Instance) error {
	id := inst.SandboxID
	root, found, err := r.prestartFirstHeader(ctx, id, container, "/")
	if err != nil {
		return err
	}
	if found && inst.User.UID != 0 && prestartWritableBy(root, inst.User) {
		return fmt.Errorf("%w: the root directory of the container can be written by the run identity", sandbox.ErrImageUnusable)
	}
	if err = r.inspectSupervisorDirectories(ctx, container, inst); err != nil {
		return err
	}
	record, found, err := r.prestartFirstHeader(ctx, id, container, sandbox.RecordDir)
	if err != nil {
		return err
	}
	if found && record.Typeflag == tar.TypeSymlink {
		return fmt.Errorf("%w: %s is a symbolic link", sandbox.ErrImageUnusable, sandbox.RecordDir)
	}
	scratch, found, err := r.prestartFirstHeader(ctx, id, container, sandbox.ScratchDir)
	if err != nil {
		return err
	}
	if found && scratch.Typeflag != tar.TypeDir {
		return fmt.Errorf("%w: %s is not a directory", sandbox.ErrImageUnusable, sandbox.ScratchDir)
	}
	return nil
}

// inspectSupervisorDirectories checks sandbox.SupervisorDir and the entries directly below it in
// one archive call. A missing sandbox.SupervisorDir passes.
func (r *dockerRuntime) inspectSupervisorDirectories(ctx context.Context, container string, inst sandbox.Instance) error {
	var base string
	_, err := r.prestartWalk(ctx, inst.SandboxID, container, sandbox.SupervisorDir, func(h *tar.Header, _ io.Reader) (bool, error) {
		if base == "" {
			if h.Typeflag != tar.TypeDir {
				return false, fmt.Errorf("%w: %s is not a directory", sandbox.ErrImageUnusable, sandbox.SupervisorDir)
			}
			base = strings.TrimSuffix(h.Name, "/") + "/"
			return true, prestartCheckSupervisorDir(sandbox.SupervisorDir, h, inst.User)
		}
		rel, ok := strings.CutPrefix(h.Name, base)
		rel = strings.TrimSuffix(rel, "/")
		if !ok || rel == "" || strings.Contains(rel, "/") || h.Typeflag == tar.TypeReg {
			return true, nil
		}
		where := sandbox.SupervisorDir + "/" + rel
		if h.Typeflag != tar.TypeDir {
			return false, fmt.Errorf("%w: %s is neither a regular file nor a directory", sandbox.ErrImageUnusable, where)
		}
		return true, prestartCheckSupervisorDir(where, h, inst.User)
	})
	return err
}

func prestartCheckSupervisorDir(where string, h *tar.Header, identity sandbox.User) error {
	if h.Uid != 0 {
		return fmt.Errorf("%w: %s is not owned by root", sandbox.ErrImageUnusable, where)
	}
	if identity.UID != 0 && prestartWritableBy(h, identity) {
		return fmt.Errorf("%w: %s can be written by the run identity", sandbox.ErrImageUnusable, where)
	}
	return nil
}

// prestartWritableBy reports whether the identity can write the entry: it owns it, or its group
// owns it and the group can write, or everyone can write.
func prestartWritableBy(h *tar.Header, identity sandbox.User) bool {
	perm := h.FileInfo().Mode().Perm()
	switch {
	case int64(h.Uid) == int64(identity.UID):
		return true
	case int64(h.Gid) == int64(identity.GID) && perm&0o020 != 0:
		return true
	}
	return perm&0o002 != 0
}

// placeSupervisorCopy puts the supervisor for arch at its path. A copy already there must be owned
// by root, equal in content and, for an identity other than uid 0, not writable by the run
// identity, and is then left alone; a different one is sandbox.ErrImageUnusable.
// Only the directories that are missing are put, so the ownership and mode of the ones that exist
// stay as inspected.
func (r *dockerRuntime) placeSupervisorCopy(ctx context.Context, container string, inst sandbox.Instance, arch string) error {
	program, err := supervisorProgram(inst, arch)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(program)
	digest := hex.EncodeToString(sum[:])
	target := sandbox.SupervisorPath(digest)
	id := inst.SandboxID

	var present bool
	found, err := r.prestartWalk(ctx, id, container, target, func(h *tar.Header, body io.Reader) (bool, error) {
		present = true
		if h.Typeflag != tar.TypeReg || h.Uid != 0 {
			return false, fmt.Errorf("%w: %s is not a regular file owned by root", sandbox.ErrImageUnusable, target)
		}
		if inst.User.UID != 0 && prestartWritableBy(h, inst.User) {
			return false, fmt.Errorf("%w: %s can be written by the run identity", sandbox.ErrImageUnusable, target)
		}
		existing, readErr := io.ReadAll(io.LimitReader(body, int64(len(program))+1))
		if readErr != nil {
			return false, fmt.Errorf("%w: reading %s: %w", sandbox.ErrRuntimeUnavailable, target, readErr)
		}
		if !bytes.Equal(existing, program) {
			return false, fmt.Errorf("%w: %s holds other content than the supervisor program", sandbox.ErrImageUnusable, target)
		}
		return false, nil
	})
	if err != nil {
		return err
	}
	if found && present {
		return nil
	}

	digestDir := path.Dir(target)
	entries := []prestartEntry{{name: "supervisor", mode: prestartSupervisorMode, body: program}}
	dest := digestDir
	digestDirExists, err := r.prestartExists(ctx, id, container, digestDir)
	if err != nil {
		return err
	}
	if !digestDirExists {
		entries = prestartPrefixed(digest, entries)
		entries = append([]prestartEntry{{name: digest, dir: true, mode: prestartDirMode}}, entries...)
		dest = sandbox.SupervisorDir
		var supervisorDirExists bool
		supervisorDirExists, err = r.prestartExists(ctx, id, container, sandbox.SupervisorDir)
		if err != nil {
			return err
		}
		if !supervisorDirExists {
			base := path.Base(sandbox.SupervisorDir)
			entries = append([]prestartEntry{{name: base, dir: true, mode: prestartDirMode}}, prestartPrefixed(base, entries)...)
			dest = "/"
		}
	}
	content, err := prestartArchive(entries...)
	if err != nil {
		return err
	}
	if err := r.calls.ArchivePut(ctx, id, container, client.CopyToContainerOptions{DestinationPath: dest, Content: content}); err != nil {
		return fmt.Errorf("placing the supervisor program: %w", err)
	}
	return nil
}

// placeCallCopy puts the supervisor program for arch at sandbox.CallPath, in the directory
// placeSupervisorCopy has made sure exists. A copy already there is left alone when it is a regular
// file owned by root that others can read and execute, that the run identity cannot write (not
// checked for uid 0) and whose content equals the program. Any other regular file is replaced by
// the archive put, which deletes it and makes a new one, so the path is missing for a moment. What
// is not a regular file is sandbox.ErrImageUnusable and is neither followed nor replaced.
//
// The content is compared here because the daemon rewrites a file put over one of equal content.
func (r *dockerRuntime) placeCallCopy(ctx context.Context, container string, inst sandbox.Instance, arch string) error {
	program, err := supervisorProgram(inst, arch)
	if err != nil {
		return err
	}
	var current bool
	_, err = r.prestartWalk(ctx, inst.SandboxID, container, sandbox.CallPath, func(h *tar.Header, body io.Reader) (bool, error) {
		if h.Typeflag != tar.TypeReg {
			return false, fmt.Errorf("%w: %s is not a regular file", sandbox.ErrImageUnusable, sandbox.CallPath)
		}
		if h.Uid != 0 || h.FileInfo().Mode().Perm()&0o005 != 0o005 || (inst.User.UID != 0 && prestartWritableBy(h, inst.User)) {
			return false, nil
		}
		existing, readErr := io.ReadAll(io.LimitReader(body, int64(len(program))+1))
		if readErr != nil {
			return false, fmt.Errorf("%w: reading %s: %w", sandbox.ErrRuntimeUnavailable, sandbox.CallPath, readErr)
		}
		current = bytes.Equal(existing, program)
		return false, nil
	})
	if err != nil || current {
		return err
	}
	content, err := prestartArchive(prestartEntry{name: path.Base(sandbox.CallPath), mode: prestartCallMode, body: program})
	if err != nil {
		return err
	}
	if err := r.calls.ArchivePut(ctx, inst.SandboxID, container, client.CopyToContainerOptions{DestinationPath: sandbox.SupervisorDir, Content: content}); err != nil {
		return fmt.Errorf("placing the call program: %w", err)
	}
	return nil
}

// supervisorProgram is the instance's supervisor program for arch, or sandbox.ErrSupervisorUnavailable
// when it has none.
func supervisorProgram(inst sandbox.Instance, arch string) ([]byte, error) {
	program := inst.Supervisor[arch]
	if len(program) == 0 {
		return nil, fmt.Errorf("%w: the instance has no supervisor program for the architecture of the image", sandbox.ErrSupervisorUnavailable)
	}
	return program, nil
}

// prestartExists reports whether the path exists in the container.
func (r *dockerRuntime) prestartExists(ctx context.Context, id, container, where string) (bool, error) {
	_, found, err := r.prestartFirstHeader(ctx, id, container, where)
	return found, err
}

func prestartPrefixed(prefix string, entries []prestartEntry) []prestartEntry {
	out := make([]prestartEntry, len(entries))
	for i, e := range entries {
		e.name = path.Join(prefix, e.name)
		out[i] = e
	}
	return out
}

// giveScratchDirToIdentity puts a directory entry owned by the run identity, mode 0700, at
// sandbox.ScratchDir. Over a directory that exists the put changes its owner and mode and leaves
// its content as it is.
func (r *dockerRuntime) giveScratchDirToIdentity(ctx context.Context, container string, inst sandbox.Instance) error {
	content, err := prestartArchive(prestartEntry{
		name: path.Base(sandbox.ScratchDir), dir: true, mode: prestartScratchMode,
		uid: int64(inst.User.UID), gid: int64(inst.User.GID),
	})
	if err != nil {
		return err
	}
	if err := r.calls.ArchivePut(ctx, inst.SandboxID, container, client.CopyToContainerOptions{DestinationPath: "/", Content: content}); err != nil {
		return fmt.Errorf("making the scratch directory: %w", err)
	}
	return nil
}

// giveRecordVolumeRootToIdentity puts a directory entry owned by the run identity over the root of
// the record volume, which a new volume leaves owned by root.
func (r *dockerRuntime) giveRecordVolumeRootToIdentity(ctx context.Context, container string, inst sandbox.Instance) error {
	content, err := prestartArchive(prestartEntry{
		name: path.Base(sandbox.RecordDir), dir: true, mode: prestartDirMode,
		uid: int64(inst.User.UID), gid: int64(inst.User.GID),
	})
	if err != nil {
		return err
	}
	if err := r.calls.ArchivePut(ctx, inst.SandboxID, container, client.CopyToContainerOptions{DestinationPath: "/", Content: content}); err != nil {
		return fmt.Errorf("giving the record volume to the run identity: %w", err)
	}
	return nil
}

// prestartFirstHeader returns the first header of the archive of path, which describes the path
// itself, and reads no further.
func (r *dockerRuntime) prestartFirstHeader(ctx context.Context, id, container, where string) (*tar.Header, bool, error) {
	var first *tar.Header
	_, err := r.prestartWalk(ctx, id, container, where, func(h *tar.Header, _ io.Reader) (bool, error) {
		first = h
		return false, nil
	})
	return first, first != nil, err
}

// prestartWalk calls visit for each header of the archive of path until it answers false or fails.
// It reports false when the path does not exist, judged by the category of the daemon's error, or
// when the archive holds no entry. A stream that breaks is sandbox.ErrRuntimeUnavailable.
func (r *dockerRuntime) prestartWalk(ctx context.Context, id, container, where string, visit func(*tar.Header, io.Reader) (bool, error)) (bool, error) {
	res, err := r.calls.ArchiveGet(ctx, id, container, where)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	defer func() { _ = res.Content.Close() }()
	reader := tar.NewReader(res.Content)
	seen := false
	for {
		h, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return seen, nil
		}
		if err != nil {
			return seen, fmt.Errorf("%w: reading the archive of %s: %w", sandbox.ErrRuntimeUnavailable, where, err)
		}
		seen = true
		more, err := visit(h, reader)
		if err != nil {
			return seen, err
		}
		if !more {
			return seen, nil
		}
	}
}

// prestartEntry is one entry of an archive the backend puts into a container: a directory, a
// symbolic link to link when that is set, or a regular file. Owner and group default to root.
type prestartEntry struct {
	name     string
	dir      bool
	link     string
	mode     int64
	uid, gid int64
	body     []byte
}

func prestartArchive(entries ...prestartEntry) (io.Reader, error) {
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: e.mode, Uid: int(e.uid), Gid: int(e.gid), Typeflag: tar.TypeReg, Size: int64(len(e.body))}
		switch {
		case e.dir:
			h.Name, h.Typeflag, h.Size = e.name+"/", tar.TypeDir, 0
		case e.link != "":
			h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, e.link, 0
		}
		if err := w.WriteHeader(h); err != nil {
			return nil, fmt.Errorf("building an archive: %w", err)
		}
		if _, err := w.Write(e.body); err != nil {
			return nil, fmt.Errorf("building an archive: %w", err)
		}
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("building an archive: %w", err)
	}
	return &buf, nil
}
