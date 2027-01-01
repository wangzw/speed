package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/sandbox"
)

// mountTargetRecordPath is the file under sandbox.SupervisorDir in which the backend records what
// the mount targets of a compute instance resolved to. The file belongs to root and is read-only.
//
// The path and the format below are persistent: a compute instance made by an earlier release is
// checked against the file it holds, so neither changes between versions. The content is one JSON
// object that maps each declared Mount.Target to a mountTargetResolution, written with
// encoding/json, so the keys are sorted. A decoder ignores fields it does not know.
const mountTargetRecordPath = sandbox.SupervisorDir + "/mount-targets"

// maxMountTargetRecordBytes bounds how much of the record a check reads.
const maxMountTargetRecordBytes = 1 << 20

// maxMountTargetLinkJumps bounds how many symbolic links the resolution of one target follows.
const maxMountTargetLinkJumps = 40

// The kinds of a level of a mount target, as recorded.
const (
	mountLevelDir  = "dir"
	mountLevelFile = "file"
	mountLevelLink = "link"
)

// mountTargetLevel is one level of a target as the resolution met it, from the root down: Path is
// the level's path below the resolved parent, Kind what it is, and To the absolute path the daemon
// resolved a link to, which the walk continues from. The JSON field names are persistent.
type mountTargetLevel struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	To   string `json:"to,omitempty"`
}

// mountTargetResolution is the result for one target: the path without symbolic links and the
// levels that led to it, one per component of the declared target. The JSON field names are
// persistent.
type mountTargetResolution struct {
	Resolved string             `json:"resolved"`
	Levels   []mountTargetLevel `json:"levels"`
}

// mountTargetRecord is the content of mountTargetRecordPath.
type mountTargetRecord map[string]mountTargetResolution

// prepareMountTargets is the preparation of a compute instance that has never been started. It
// resolves each target of inst.Mounts level by level, refuses what the targets must not resolve
// to, hands the directories the daemon made as new parents of a target to inst.User, and records
// the resolution under mountTargetRecordPath. The three steps can be repeated; a failure part way
// is repaired by running all of them again. Ensure runs it after inspectContainerBeforeStart and
// before anything is put into the container.
//
// Every archive call on a container that is not running makes the daemon lay the mounts first,
// and it refuses then a sub-path that leaves the source's root or does not exist. Only an answer
// with a body carries the text calls recognises; the archive-stat of the walk is a HEAD request,
// whose answer has none. The first call is therefore an archive-get of mountTargetRecordPath,
// whose refusal comes back wrapping sandbox.ErrMountNotAllowed; when there is none, its NotFound
// or the record left by an earlier attempt is put aside. A refusal to lay a mount below a level
// that is no longer a directory is answered as mountLocationRefusal describes.
func (r *dockerRuntime) prepareMountTargets(ctx context.Context, inst sandbox.Instance) error {
	name := containerName(r.deployment, inst.SandboxID)
	got, err := r.calls.ArchiveGet(ctx, inst.SandboxID, name, mountTargetRecordPath)
	switch {
	case err == nil:
		_ = got.Content.Close()
	case !errdefs.IsNotFound(err):
		return mountLocationRefusal(inst.Mounts, err)
	}
	targets := make([]string, len(inst.Mounts))
	resolutions := make([]mountTargetResolution, len(inst.Mounts))
	for i, m := range inst.Mounts {
		res, err := r.walkMountTarget(ctx, inst.SandboxID, name, m.Target, nil)
		if err != nil {
			return mountLocationRefusal(inst.Mounts, err)
		}
		targets[i], resolutions[i] = m.Target, res
	}
	resolved := make([]string, len(resolutions))
	for i, res := range resolutions {
		resolved[i] = res.Resolved
	}
	if err := checkResolvedMountTargets(targets, resolved); err != nil {
		return err
	}
	if err := refusePreparedMountTargets(targets, resolved, preparationPaths(inst.Preparation)); err != nil {
		return err
	}
	if err := r.handNewMountParentsToTheUser(ctx, inst, name, resolved); err != nil {
		return mountLocationRefusal(inst.Mounts, err)
	}
	record := make(mountTargetRecord, len(targets))
	for i, target := range targets {
		record[target] = resolutions[i]
	}
	return mountLocationRefusal(inst.Mounts, r.writeMountTargetRecord(ctx, inst.SandboxID, name, record))
}

// compareMountTargets is the check of a compute instance that has been started before. It reads
// the record and resolves each target of inst.Mounts again from the root, looking at every level.
// A level that differs from the record, a target the record does not hold, or a missing record
// answers an error wrapping sandbox.ErrMountNotAllowed that names the level or the target. A level
// that is no longer a directory makes the daemon refuse every archive call while it lays the
// mounts, which mountLocationRefusal answers naming the target. A level that no longer exists is
// made again by the daemon, as a directory owned by root with mode 0755, before the walk looks at
// it, so it passes as a directory.
func (r *dockerRuntime) compareMountTargets(ctx context.Context, inst sandbox.Instance) error {
	name := containerName(r.deployment, inst.SandboxID)
	record, err := r.readMountTargetRecord(ctx, inst.SandboxID, name)
	if err != nil {
		return mountLocationRefusal(inst.Mounts, err)
	}
	for _, m := range inst.Mounts {
		want, ok := record[m.Target]
		if !ok {
			return refuseMountTarget(m.Target, "", "the record of the resolution has no entry for it")
		}
		if _, err := r.walkMountTarget(ctx, inst.SandboxID, name, m.Target, &want); err != nil {
			return mountLocationRefusal(inst.Mounts, err)
		}
	}
	return nil
}

// notADirectoryText ends the daemon's answer to an archive call when it cannot lay a mount because
// a level of the mount's location is not a directory: "lstat <root file system><location>: not a
// directory".
const notADirectoryText = ": not a directory"

// mountLocationRefusal answers an archive call's failure that is that refusal with an error
// wrapping sandbox.ErrMountNotAllowed that names the mount and carries its target alone, as
// refuseMountTarget does. The daemon names only the location
// under the container's root file system, so the mount is the one whose Target ends that path,
// the longest when several do. Any other error is returned as it is.
func mountLocationRefusal(mounts []sandbox.Mount, err error) error {
	if err == nil || !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
		return err
	}
	if _, answered := causeOf(err); !answered {
		return err
	}
	where, ok := strings.CutSuffix(err.Error(), notADirectoryText)
	if !ok {
		return err
	}
	where = where[strings.LastIndexByte(where, ' ')+1:]
	named, longest := "", 0
	for _, m := range mounts {
		target := path.Clean(m.Target)
		if path.IsAbs(target) && target != "/" && strings.HasSuffix(where, target) && len(target) > longest {
			named, longest = m.Target, len(target)
		}
	}
	if longest == 0 {
		return err
	}
	return &sandbox.MountNotAllowedError{Target: named, Err: fmt.Errorf("%w: mount target %q: a level of its location is no longer a directory: %w",
		sandbox.ErrMountNotAllowed, named, withoutUnavailable(err))}
}

// refuseMountTarget is the error for a target the backend does not accept, carrying the target
// alone. level is the level the refusal is about, "" for the target as a whole.
func refuseMountTarget(target, level, why string) error {
	err := fmt.Errorf("%w: mount target %q: level %q %s", sandbox.ErrMountNotAllowed, target, level, why)
	if level == "" {
		err = fmt.Errorf("%w: mount target %q: %s", sandbox.ErrMountNotAllowed, target, why)
	}
	return &sandbox.MountNotAllowedError{Target: target, Err: err}
}

// walkMountTarget resolves target from the root, one level per archive-stat call. A stat of a
// path follows the symbolic links of every level above the last silently and reports a link at the
// last level with the absolute path it resolves to, so the walk stats each level of the path it
// has resolved so far and continues from where a link leads. With want set it compares each level
// to the recorded one as it goes and refuses at the first that differs. A failed stat carries no
// text of the daemon's, so the walk comes after an archive-get that would have met a refusal of
// the mounts.
func (r *dockerRuntime) walkMountTarget(ctx context.Context, sandboxID, name, target string, want *mountTargetResolution) (mountTargetResolution, error) {
	if !path.IsAbs(target) {
		return mountTargetResolution{}, refuseMountTarget(target, "", "it is not an absolute path")
	}
	rest := splitMountTarget(path.Clean(target))
	resolved := "/"
	var levels []mountTargetLevel
	jumps := 0
	for len(rest) > 0 {
		level := path.Join(resolved, rest[0])
		rest = rest[1:]
		stat, err := r.calls.ArchiveStat(ctx, sandboxID, name, level)
		switch {
		case err == nil:
		case errdefs.IsNotFound(err):
			return mountTargetResolution{}, refuseMountTarget(target, level, "does not exist")
		default:
			return mountTargetResolution{}, err
		}
		got := mountTargetLevel{Path: level}
		mode := stat.Stat.Mode
		switch {
		case mode&fs.ModeSymlink != 0:
			to := path.Clean(stat.Stat.LinkTarget)
			if !path.IsAbs(to) {
				return mountTargetResolution{}, refuseMountTarget(target, level, "is a symbolic link the daemon did not resolve")
			}
			if jumps++; jumps > maxMountTargetLinkJumps {
				return mountTargetResolution{}, refuseMountTarget(target, level, "is one of too many symbolic links")
			}
			got.Kind, got.To = mountLevelLink, to
			resolved = to
		case mode.IsDir():
			got.Kind = mountLevelDir
			resolved = level
		default:
			if len(rest) > 0 {
				return mountTargetResolution{}, refuseMountTarget(target, level, "is not a directory")
			}
			got.Kind = mountLevelFile
			resolved = level
		}
		if want != nil {
			if len(levels) >= len(want.Levels) || want.Levels[len(levels)] != got {
				return mountTargetResolution{}, refuseMountTarget(target, level, "differs from the recorded resolution: it is "+describeMountLevel(got))
			}
		}
		levels = append(levels, got)
	}
	if want != nil && len(levels) != len(want.Levels) {
		return mountTargetResolution{}, refuseMountTarget(target, "", "has a different number of levels than the recorded resolution")
	}
	return mountTargetResolution{Resolved: resolved, Levels: levels}, nil
}

func describeMountLevel(l mountTargetLevel) string {
	switch l.Kind {
	case mountLevelLink:
		return "now a symbolic link"
	case mountLevelFile:
		return "now not a directory"
	}
	return "now a directory"
}

// splitMountTarget returns the components of a clean absolute path; "/" has none.
func splitMountTarget(p string) []string {
	if p == "/" {
		return nil
	}
	return strings.Split(strings.TrimPrefix(p, "/"), "/")
}

// mountPathWithin reports whether p is dir or lies below it.
func mountPathWithin(p, dir string) bool {
	return dir == "/" || p == dir || strings.HasPrefix(p, dir+"/")
}

// checkResolvedMountTargets refuses a resolved path that is "/", that is sandbox.RecordDir,
// sandbox.SupervisorDir or sandbox.ScratchDir, lies inside any of them or is a parent of any of
// them, and two targets that resolve to the same path.
func checkResolvedMountTargets(targets, resolved []string) error {
	seen := make(map[string]string, len(resolved))
	for i, p := range resolved {
		if p == "/" {
			return refuseMountTarget(targets[i], "", "resolves to the root directory")
		}
		for _, reserved := range []string{sandbox.RecordDir, sandbox.SupervisorDir, sandbox.ScratchDir} {
			if mountPathWithin(p, reserved) || mountPathWithin(reserved, p) {
				return refuseMountTarget(targets[i], "", "resolves to a path that is, holds or lies inside "+reserved)
			}
		}
		if other, dup := seen[p]; dup {
			return refuseMountTarget(targets[i], "", fmt.Sprintf("resolves to the same path as target %q", other))
		}
		seen[p] = targets[i]
	}
	return nil
}

// refusePreparedMountTargets refuses a resolved path that is, holds or lies inside one of the paths
// the preparation items write.
func refusePreparedMountTargets(targets, resolved, prepared []string) error {
	for i, p := range resolved {
		for _, w := range prepared {
			if mountPathWithin(p, w) || mountPathWithin(w, p) {
				return refuseMountTarget(targets[i], "", "resolves to a path that is, holds or lies inside "+w+", which the preparation writes")
			}
		}
	}
	return nil
}

// newMountParents picks from a filesystem difference the directories that are new, are a parent of
// a resolved target and lie in no mount: those are the ones the daemon made as root to hold a
// mount location. A resolved target itself, a directory that is only modified (it came with the
// image) and anything inside another mount are not among them. The result is sorted, so a parent
// comes before its children.
func newMountParents(changes []container.FilesystemChange, resolved []string) []string {
	var parents []string
	for _, ch := range changes {
		if ch.Kind != container.ChangeAdd {
			continue
		}
		p := path.Clean(ch.Path)
		if p == "/" || slices.Contains(parents, p) {
			continue
		}
		isParent, inMount := false, false
		for _, t := range resolved {
			if mountPathWithin(p, t) {
				inMount = true
				break
			}
			if strings.HasPrefix(t, p+"/") {
				isParent = true
			}
		}
		if isParent && !inMount {
			parents = append(parents, p)
		}
	}
	slices.Sort(parents)
	return parents
}

// handNewMountParentsToTheUser reads the container's filesystem difference and puts a directory
// entry owned by inst.User over each new parent of a resolved target, except a parent of a path the
// preparation items write, which stays with root. Putting an entry over an existing directory
// changes its owner and nothing else, and nothing changes it back.
func (r *dockerRuntime) handNewMountParentsToTheUser(ctx context.Context, inst sandbox.Instance, name string, resolved []string) error {
	if len(resolved) == 0 {
		return nil
	}
	diff, err := r.calls.ContainerChanges(ctx, inst.SandboxID, name)
	if err != nil {
		return err
	}
	prepared := preparationPaths(inst.Preparation)
	parents := slices.DeleteFunc(newMountParents(diff.Changes, resolved), func(p string) bool {
		return slices.ContainsFunc(prepared, func(w string) bool { return strings.HasPrefix(w, p+"/") })
	})
	if len(parents) == 0 {
		return nil
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, p := range parents {
		hdr := &tar.Header{
			Typeflag: tar.TypeDir,
			Name:     strings.TrimPrefix(p, "/") + "/",
			Mode:     0o755,
			Uid:      int(inst.User.UID),
			Gid:      int(inst.User.GID),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return fmt.Errorf("building the archive of mount parents: %w", err)
		}
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("building the archive of mount parents: %w", err)
	}
	return r.calls.ArchivePut(ctx, inst.SandboxID, name, client.CopyToContainerOptions{DestinationPath: "/", Content: &buf})
}

// writeMountTargetRecord puts the record at mountTargetRecordPath as a root-owned file readable by
// all and writable by none. When sandbox.SupervisorDir does not exist yet it is made in the same
// archive as a root-owned directory.
func (r *dockerRuntime) writeMountTargetRecord(ctx context.Context, sandboxID, name string, record mountTargetRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encoding the mount target record: %w", err)
	}
	dest, prefix := sandbox.SupervisorDir, ""
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_, err = r.calls.ArchiveStat(ctx, sandboxID, name, sandbox.SupervisorDir)
	switch {
	case err == nil:
	case errdefs.IsNotFound(err):
		dest, prefix = "/", strings.TrimPrefix(sandbox.SupervisorDir, "/")+"/"
		if werr := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: prefix, Mode: 0o755}); werr != nil {
			return fmt.Errorf("building the archive of the mount target record: %w", werr)
		}
	default:
		return err
	}
	if err := tw.WriteHeader(&tar.Header{
		Typeflag: tar.TypeReg, Name: prefix + path.Base(mountTargetRecordPath), Mode: 0o444, Size: int64(len(data)),
	}); err != nil {
		return fmt.Errorf("building the archive of the mount target record: %w", err)
	}
	if _, err := tw.Write(data); err != nil {
		return fmt.Errorf("building the archive of the mount target record: %w", err)
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("building the archive of the mount target record: %w", err)
	}
	return r.calls.ArchivePut(ctx, sandboxID, name, client.CopyToContainerOptions{DestinationPath: dest, Content: &buf})
}

// readMountTargetRecord reads the record back. A record that does not exist or cannot be decoded
// answers an error wrapping sandbox.ErrMountNotAllowed.
func (r *dockerRuntime) readMountTargetRecord(ctx context.Context, sandboxID, name string) (mountTargetRecord, error) {
	got, err := r.calls.ArchiveGet(ctx, sandboxID, name, mountTargetRecordPath)
	switch {
	case err == nil:
	case errors.Is(err, sandbox.ErrMountNotAllowed):
		return nil, err
	case errdefs.IsNotFound(err):
		return nil, fmt.Errorf("%w: the record of the resolved mount targets is missing", sandbox.ErrMountNotAllowed)
	default:
		return nil, err
	}
	defer func() { _ = got.Content.Close() }()
	corrupt := func(why string) error {
		return fmt.Errorf("%w: the record of the resolved mount targets is unusable: %s", sandbox.ErrMountNotAllowed, why)
	}
	tr := tar.NewReader(got.Content)
	hdr, err := tr.Next()
	if err != nil {
		return nil, corrupt("it holds no file")
	}
	if hdr.Typeflag != tar.TypeReg {
		return nil, corrupt("it is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(tr, maxMountTargetRecordBytes+1))
	if err != nil {
		return nil, fmt.Errorf("reading the record of the resolved mount targets: %w", err)
	}
	if len(data) > maxMountTargetRecordBytes {
		return nil, corrupt("it is too large")
	}
	var record mountTargetRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, corrupt("it is not valid JSON")
	}
	return record, nil
}
