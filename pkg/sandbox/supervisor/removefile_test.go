//go:build linux

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// removeFileTestFrames encodes a remove-file request: the header and the end frame.
func removeFileTestFrames(t *testing.T, path string) []byte {
	t.Helper()
	payload, err := wire.EncodeMessage(wire.RemoveFileRequest{Path: path})
	if err != nil {
		t.Fatalf("encode the request: %v", err)
	}
	return removeFileTestFramesOf(t,
		wire.Frame{Kind: wire.KindHeader, Payload: payload},
		wire.Frame{Kind: wire.KindEnd},
	)
}

func removeFileTestFramesOf(t *testing.T, frames ...wire.Frame) []byte {
	t.Helper()
	var in bytes.Buffer
	for _, f := range frames {
		if err := wire.WriteFrame(&in, f); err != nil {
			t.Fatalf("write a frame: %v", err)
		}
	}
	return in.Bytes()
}

// removeFileTestCall runs the handler on stdin and returns the exit code, the raw answer and
// standard error.
func removeFileTestCall(stdin []byte) (exit int, answer []byte, stderr string) {
	var out, errOut bytes.Buffer
	exit = removeFileHandler(context.Background(), invocation{Stdin: bytes.NewReader(stdin), Stdout: &out, Stderr: &errOut})
	return exit, out.Bytes(), errOut.String()
}

// removeFileTestRemove removes path and returns the code the handler answered, requiring an exit
// code of 0, an answer that is exactly a response header and an end frame, and a standard error
// that is empty.
func removeFileTestRemove(t *testing.T, path string) wire.Code {
	t.Helper()
	exit, answer, stderr := removeFileTestCall(removeFileTestFrames(t, path))
	if exit != 0 || stderr != "" {
		t.Fatalf("exit code = %d, standard error = %q, want 0 and nothing", exit, stderr)
	}
	r := bytes.NewReader(answer)
	head, err := wire.ReadFrame(r, wire.MaxHeaderPayload)
	if err != nil || head.Kind != wire.KindHeader {
		t.Fatalf("first frame = %v, %v, want a header", head.Kind, err)
	}
	var resp wire.RemoveFileResponse
	if derr := wire.DecodeMessage(head.Payload, &resp); derr != nil {
		t.Fatalf("decode the response: %v", derr)
	}
	end, err := wire.ReadFrame(r, 0)
	if err != nil || end.Kind != wire.KindEnd || r.Len() != 0 {
		t.Fatalf("the answer does not end with an end frame: %v, %v, %d bytes left", end.Kind, err, r.Len())
	}
	return resp.Code
}

func removeFileTestEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func removeFileTestSeed(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("seed %s: %v", path, err)
	}
}

func removeFileTestExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// TestRemoveFileRemovesFile checks that a regular file is removed with an ok answer made of the
// response header and the end frame, and that nothing else in its directory changes.
func TestRemoveFileRemovesFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	removeFileTestSeed(t, target, "gone")
	removeFileTestSeed(t, filepath.Join(dir, "other"), "kept")

	exit, answer, stderr := removeFileTestCall(removeFileTestFrames(t, target))
	if exit != 0 {
		t.Errorf("exit code = %d, want 0", exit)
	}
	if strings.Contains(stderr, dir) {
		t.Errorf("standard error names the path: %q", stderr)
	}
	payload, err := wire.EncodeMessage(wire.RemoveFileResponse{Code: wire.CodeOK})
	if err != nil {
		t.Fatalf("encode the response: %v", err)
	}
	want := removeFileTestFramesOf(t, wire.Frame{Kind: wire.KindHeader, Payload: payload}, wire.Frame{Kind: wire.KindEnd})
	if !bytes.Equal(answer, want) {
		t.Errorf("answer = %q, want a header carrying ok and an end frame", answer)
	}
	if removeFileTestExists(target) {
		t.Errorf("the file is still there")
	}
	if names := removeFileTestEntries(t, dir); !slices.Equal(names, []string{"other"}) {
		t.Errorf("directory holds %v, want only other", names)
	}
}

// TestRemoveFileMissingSucceeds checks that a path that does not exist, whose directory does not
// exist, or whose directory is a regular file answers ok and changes nothing.
func TestRemoveFileMissingSucceeds(t *testing.T) {
	dir := t.TempDir()
	removeFileTestSeed(t, filepath.Join(dir, "plain"), "kept")
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatalf("seed: %v", err)
	}
	before := removeFileTestEntries(t, dir)

	for name, path := range map[string]string{
		"missing file":     filepath.Join(dir, "sub", "nothing"),
		"missing parent":   filepath.Join(dir, "none", "deeper", "file"),
		"parent is a file": filepath.Join(dir, "plain", "file"),
	} {
		if code := removeFileTestRemove(t, path); code != wire.CodeOK {
			t.Errorf("%s: code = %q, want ok", name, code)
		}
	}
	if got := removeFileTestEntries(t, dir); !slices.Equal(got, before) {
		t.Errorf("directory holds %v, want %v", got, before)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "plain")); string(got) != "kept" {
		t.Errorf("plain = %q, want kept", got)
	}
}

// TestRemoveFileRemovesLinkItself checks that a symbolic link to a file, to a directory or to
// nothing is removed itself while what it points at stays with its content.
func TestRemoveFileRemovesLinkItself(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	removeFileTestSeed(t, file, "file content")
	subdir := filepath.Join(dir, "subdir")
	if err := os.Mkdir(subdir, 0o755); err != nil {
		t.Fatalf("seed: %v", err)
	}
	removeFileTestSeed(t, filepath.Join(subdir, "inner"), "inner content")

	for name, target := range map[string]string{
		"to-file":  file,
		"to-dir":   subdir,
		"dangling": filepath.Join(dir, "nowhere"),
	} {
		link := filepath.Join(dir, name)
		if err := os.Symlink(target, link); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		if code := removeFileTestRemove(t, link); code != wire.CodeOK {
			t.Errorf("%s: code = %q, want ok", name, code)
		}
		if removeFileTestExists(link) {
			t.Errorf("%s: the link is still there", name)
		}
	}
	if got, _ := os.ReadFile(file); string(got) != "file content" {
		t.Errorf("file = %q, want it unchanged", got)
	}
	if got, _ := os.ReadFile(filepath.Join(subdir, "inner")); string(got) != "inner content" {
		t.Errorf("inner = %q, want it unchanged", got)
	}
	if names := removeFileTestEntries(t, dir); !slices.Equal(names, []string{"file", "subdir"}) {
		t.Errorf("directory holds %v, want file and subdir", names)
	}
}

// TestRemoveFileRefusesDirectory checks that a directory, empty or not, is answered as
// is-directory and stays as it was.
func TestRemoveFileRefusesDirectory(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty")
	full := filepath.Join(dir, "full")
	for _, d := range []string{empty, full} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	removeFileTestSeed(t, filepath.Join(full, "inner"), "kept")

	for name, path := range map[string]string{"empty": empty, "non-empty": full} {
		if code := removeFileTestRemove(t, path); code != wire.CodeIsDirectory {
			t.Errorf("%s: code = %q, want is-directory", name, code)
		}
	}
	if names := removeFileTestEntries(t, dir); !slices.Equal(names, []string{"empty", "full"}) {
		t.Errorf("directory holds %v, want empty and full", names)
	}
	if got, _ := os.ReadFile(filepath.Join(full, "inner")); string(got) != "kept" {
		t.Errorf("inner = %q, want kept", got)
	}
}

// TestRemoveFileCodes checks that a relative path is invalid, that a file in a directory the run
// identity cannot write to answers permission and stays, and how the errors of looking up and
// unlinking, a name that is too long among them, map to codes.
func TestRemoveFileCodes(t *testing.T) {
	if code := removeFileTestRemove(t, "relative/path"); code != wire.CodeInvalid {
		t.Errorf("relative path: code = %q, want invalid", code)
	}

	if os.Geteuid() != 0 {
		dir := t.TempDir()
		locked := filepath.Join(dir, "locked")
		if err := os.Mkdir(locked, 0o700); err != nil {
			t.Fatalf("seed: %v", err)
		}
		target := filepath.Join(locked, "target")
		removeFileTestSeed(t, target, "kept")
		if err := os.Chmod(locked, 0o500); err != nil {
			t.Fatalf("seed mode: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
		if code := removeFileTestRemove(t, target); code != wire.CodePermission {
			t.Errorf("file in a read-only directory: code = %q, want permission", code)
		}
		if !removeFileTestExists(target) {
			t.Errorf("the file was removed from a read-only directory")
		}
	} else {
		t.Log("running as root: the case of a file in a read-only directory did not run, since root may remove it")
	}

	for _, tc := range []struct {
		err  error
		want wire.Code
		ok   bool
	}{
		{syscall.EBUSY, wire.CodeMountTarget, true},
		{&os.PathError{Op: "unlink", Path: "/x", Err: syscall.EBUSY}, wire.CodeMountTarget, true},
		{syscall.EISDIR, wire.CodeIsDirectory, true},
		{syscall.ENAMETOOLONG, wire.CodeInvalid, true},
		{syscall.EACCES, wire.CodePermission, true},
		{syscall.EPERM, wire.CodePermission, true},
		{syscall.EROFS, wire.CodePermission, true},
		{syscall.ENOENT, wire.CodeOK, true},
		{syscall.ENOTDIR, wire.CodeOK, true},
		{syscall.EIO, "", false},
		{syscall.EXDEV, "", false},
		{syscall.ENOSPC, "", false},
	} {
		if got, ok := removeFileCode(tc.err); got != tc.want || ok != tc.ok {
			t.Errorf("removeFileCode(%v) = %q, %v, want %q, %v", tc.err, got, ok, tc.want, tc.ok)
		}
	}
}

// TestRemoveFileNameTooLong checks that a path with an element over NAME_MAX, or one over
// PATH_MAX in total, is answered as invalid, with nothing else in the directory touched.
func TestRemoveFileNameTooLong(t *testing.T) {
	dir := t.TempDir()
	removeFileTestSeed(t, filepath.Join(dir, "other"), "kept")
	for name, path := range map[string]string{
		"element over NAME_MAX": filepath.Join(dir, fileTestOverlongName),
		"total over PATH_MAX":   fileTestPathOfLength(dir, 5000),
	} {
		t.Run(name, func(t *testing.T) {
			if code := removeFileTestRemove(t, path); code != wire.CodeInvalid {
				t.Errorf("code = %q, want invalid", code)
			}
		})
	}
	if names := removeFileTestEntries(t, dir); !slices.Equal(names, []string{"other"}) {
		t.Errorf("directory holds %v, want only other", names)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "other")); string(got) != "kept" {
		t.Errorf("other = %q, want kept", got)
	}
}

// TestRemoveFileIncompleteRequest checks that a request that is cut off after the header, has a
// corrupt or misplaced header, or lacks the end frame fails the call with exit code 1, removes
// nothing and keeps the path out of standard error.
func TestRemoveFileIncompleteRequest(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	removeFileTestSeed(t, target, "kept")
	header, err := wire.EncodeMessage(wire.RemoveFileRequest{Path: target})
	if err != nil {
		t.Fatalf("encode the request: %v", err)
	}
	headerFrame := wire.Frame{Kind: wire.KindHeader, Payload: header}

	for name, stdin := range map[string][]byte{
		"nothing at all":             nil,
		"header and no end frame":    removeFileTestFramesOf(t, headerFrame),
		"data where the end belongs": removeFileTestFramesOf(t, headerFrame, wire.Frame{Kind: wire.KindData, Payload: []byte("x")}),
		"corrupt header":             removeFileTestFramesOf(t, wire.Frame{Kind: wire.KindHeader, Payload: []byte(`{"path":`)}, wire.Frame{Kind: wire.KindEnd}),
		"empty path":                 removeFileTestFramesOf(t, wire.Frame{Kind: wire.KindHeader, Payload: []byte(`{"path":""}`)}, wire.Frame{Kind: wire.KindEnd}),
		"data frame first":           removeFileTestFramesOf(t, wire.Frame{Kind: wire.KindData, Payload: header}, wire.Frame{Kind: wire.KindEnd}),
		"end frame first":            removeFileTestFramesOf(t, wire.Frame{Kind: wire.KindEnd}),
	} {
		exit, answer, stderr := removeFileTestCall(stdin)
		if exit != 1 {
			t.Errorf("%s: exit code = %d, want 1", name, exit)
		}
		if len(answer) != 0 {
			t.Errorf("%s: the handler answered %d bytes", name, len(answer))
		}
		if strings.Contains(stderr, dir) || stderr == "" {
			t.Errorf("%s: standard error = %q, want a line that does not name the path", name, stderr)
		}
		if got, _ := os.ReadFile(target); string(got) != "kept" {
			t.Errorf("%s: the file is gone or changed: %q", name, got)
		}
	}
}

// TestRemoveFileRefusesUncleanPath checks that a path that is not in its cleaned form, with a
// trailing slash or a ".." element behind a symbolic link, is invalid before the file system is
// looked at, and that nothing is removed, here or where the link points.
func TestRemoveFileRefusesUncleanPath(t *testing.T) {
	root := t.TempDir()
	elsewhere := t.TempDir()
	removeFileTestSeed(t, filepath.Join(root, "plain"), "kept")
	for _, dir := range []string{filepath.Join(root, "x"), filepath.Join(elsewhere, "y", "z"), filepath.Join(elsewhere, "y", "b")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	victim := filepath.Join(elsewhere, "y", "b", "file")
	removeFileTestSeed(t, victim, "kept")
	if err := os.Symlink(filepath.Join(elsewhere, "y", "z"), filepath.Join(root, "x", "link")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	for _, tc := range []struct{ name, path string }{
		{"trailing slash", root + "/plain/"},
		{"dot-dot behind a link", root + "/x/link/../b/file"},
	} {
		if code := removeFileTestRemove(t, tc.path); code != wire.CodeInvalid {
			t.Errorf("%s: code = %q, want invalid", tc.name, code)
		}
	}
	if !removeFileTestExists(filepath.Join(root, "plain")) {
		t.Errorf("the file named with a trailing slash was removed")
	}
	if !removeFileTestExists(victim) {
		t.Errorf("the file reached through the link was removed")
	}
	if names := removeFileTestEntries(t, root); !slices.Equal(names, []string{"plain", "x"}) {
		t.Errorf("root holds %v, want plain and x", names)
	}
}
