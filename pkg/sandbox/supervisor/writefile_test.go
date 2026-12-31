//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// writeFileTestFrames encodes a write-file request: the header, the data in frames of at most
// chunk bytes, and an end frame when end is set.
func writeFileTestFrames(t *testing.T, req wire.WriteFileRequest, data []byte, chunk int, end bool) []byte {
	t.Helper()
	var in bytes.Buffer
	payload, err := wire.EncodeMessage(req)
	if err != nil {
		t.Fatalf("encode the request: %v", err)
	}
	frames := []wire.Frame{{Kind: wire.KindHeader, Payload: payload}}
	for len(data) > 0 {
		n := min(chunk, len(data))
		frames = append(frames, wire.Frame{Kind: wire.KindData, Payload: data[:n]})
		data = data[n:]
	}
	if end {
		frames = append(frames, wire.Frame{Kind: wire.KindEnd})
	}
	for _, f := range frames {
		if err := wire.WriteFrame(&in, f); err != nil {
			t.Fatalf("write a frame: %v", err)
		}
	}
	return in.Bytes()
}

// writeFileTestCall runs the handler on stdin and returns the exit code, the code it answered
// (empty when it wrote no answer) and standard error.
func writeFileTestCall(t *testing.T, stdin io.Reader) (exit int, code wire.Code, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	exit = writeFileHandler(context.Background(), invocation{Stdin: stdin, Stdout: &out, Stderr: &errOut})
	return exit, writeFileTestParse(t, out.Bytes()), errOut.String()
}

func writeFileTestParse(t *testing.T, out []byte) wire.Code {
	t.Helper()
	if len(out) == 0 {
		return ""
	}
	r := bytes.NewReader(out)
	head, err := wire.ReadFrame(r, wire.MaxHeaderPayload)
	if err != nil || head.Kind != wire.KindHeader {
		t.Fatalf("first frame = %v, %v, want a header", head.Kind, err)
	}
	var resp wire.WriteFileResponse
	if derr := wire.DecodeMessage(head.Payload, &resp); derr != nil {
		t.Fatalf("decode the response: %v", derr)
	}
	end, err := wire.ReadFrame(r, 0)
	if err != nil || end.Kind != wire.KindEnd || r.Len() != 0 {
		t.Fatalf("the answer does not end with an end frame: %v, %v", end.Kind, err)
	}
	return resp.Code
}

func writeFileTestEntries(t *testing.T, dir string) []string {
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

func writeFileTestUmask(t *testing.T, mask int) {
	t.Helper()
	old := syscall.Umask(mask)
	t.Cleanup(func() { syscall.Umask(old) })
}

func writeFileTestPut(t *testing.T, path string, data []byte) wire.Code {
	t.Helper()
	req := wire.WriteFileRequest{Path: path, Size: int64(len(data)), Limit: 1 << 30}
	exit, code, stderr := writeFileTestCall(t, bytes.NewReader(writeFileTestFrames(t, req, data, wire.MaxDataPayload, true)))
	if exit != 0 {
		t.Fatalf("exit code = %d (%q), want 0", exit, stderr)
	}
	return code
}

// TestWriteFileCreatesWithMode checks that writing a new file stores the bytes in full, including
// an empty file, with the mode 0666 reduced by the umask, and leaves no temporary file.
func TestWriteFileCreatesWithMode(t *testing.T) {
	data := make([]byte, 2*wire.MaxDataPayload+5)
	if _, err := rand.Read(data); err != nil {
		t.Fatalf("random bytes: %v", err)
	}
	for _, tc := range []struct {
		mask int
		want os.FileMode
	}{{0o022, 0o644}, {0o077, 0o600}} {
		writeFileTestUmask(t, tc.mask)
		dir := t.TempDir()
		path := filepath.Join(dir, "new")
		if code := writeFileTestPut(t, path, data); code != wire.CodeOK {
			t.Fatalf("umask %o: code = %q, want ok", tc.mask, code)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if info.Mode().Perm() != tc.want {
			t.Errorf("umask %o: mode = %o, want %o", tc.mask, info.Mode().Perm(), tc.want)
		}
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, data) {
			t.Errorf("umask %o: the bytes differ (%v)", tc.mask, err)
		}
		if names := writeFileTestEntries(t, dir); len(names) != 1 {
			t.Errorf("umask %o: directory holds %v, want only the target", tc.mask, names)
		}
	}
	path := filepath.Join(t.TempDir(), "empty")
	if code := writeFileTestPut(t, path, nil); code != wire.CodeOK {
		t.Fatalf("empty file: code = %q", code)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Errorf("empty file: %v, %v", info, err)
	}
}

// TestWriteFileReplacesFileAndSymlink checks that writing to an existing path replaces the file
// with a new one using the umask-derived mode, and replaces a symbolic link itself without writing
// to its target.
func TestWriteFileReplacesFileAndSymlink(t *testing.T) {
	writeFileTestUmask(t, 0o022)
	dir := t.TempDir()

	path := filepath.Join(dir, "existing")
	if err := os.WriteFile(path, []byte("old content"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if code := writeFileTestPut(t, path, []byte("new")); code != wire.CodeOK {
		t.Fatalf("overwrite: code = %q", code)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if os.SameFile(before, after) {
		t.Errorf("the existing file was rewritten in place, want a new file")
	}
	if after.Mode().Perm() != 0o644 {
		t.Errorf("mode = %o, want 0644 and not the old 0600", after.Mode().Perm())
	}
	if got, _ := os.ReadFile(path); string(got) != "new" {
		t.Errorf("content = %q, want new", got)
	}

	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("untouched"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if code := writeFileTestPut(t, link, []byte("via link")); code != wire.CodeOK {
		t.Fatalf("symlink: code = %q", code)
	}
	if info, err := os.Lstat(link); err != nil || !info.Mode().IsRegular() {
		t.Errorf("the link was not replaced by a regular file: %v, %v", info, err)
	}
	if got, _ := os.ReadFile(link); string(got) != "via link" {
		t.Errorf("link content = %q", got)
	}
	if got, _ := os.ReadFile(victim); string(got) != "untouched" {
		t.Errorf("the link's target was written: %q", got)
	}
	if names := writeFileTestEntries(t, dir); len(names) != 3 {
		t.Errorf("directory holds %v, want existing, victim, link", names)
	}
}

// TestWriteFileCodes checks that a write the request or the path rules out, a relative or directory
// path, a missing parent or a size above the limit, is refused with its own code and changes
// nothing, and how open errors map to codes.
func TestWriteFileCodes(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	for name, tc := range map[string]struct {
		req  wire.WriteFileRequest
		want wire.Code
	}{
		"relative path":  {wire.WriteFileRequest{Path: "target", Size: 1, Limit: 10}, wire.CodeInvalid},
		"directory":      {wire.WriteFileRequest{Path: dir, Size: 1, Limit: 10}, wire.CodeIsDirectory},
		"missing parent": {wire.WriteFileRequest{Path: filepath.Join(dir, "nodir", "f"), Size: 1, Limit: 10}, wire.CodeNotFound},
		"parent is file": {wire.WriteFileRequest{Path: filepath.Join(target, "f"), Size: 1, Limit: 10}, wire.CodeNotFound},
		"above limit":    {wire.WriteFileRequest{Path: target, Size: 11, Limit: 10}, wire.CodeTooLarge},
	} {
		exit, code, stderr := writeFileTestCall(t, bytes.NewReader(writeFileTestFrames(t, tc.req, nil, 1, false)))
		if exit != 0 || code != tc.want {
			t.Errorf("%s: exit %d, code %q, want 0 and %q", name, exit, code, tc.want)
		}
		if strings.Contains(stderr, dir) {
			t.Errorf("%s: standard error names the path: %q", name, stderr)
		}
	}
	if got, _ := os.ReadFile(target); string(got) != "keep" {
		t.Errorf("a refused write changed the target: %q", got)
	}
	if names := writeFileTestEntries(t, dir); len(names) != 1 {
		t.Errorf("directory holds %v, want only the target", names)
	}

	for _, tc := range []struct {
		err  error
		want wire.Code
		ok   bool
	}{
		{syscall.ENOENT, wire.CodeNotFound, true},
		{syscall.ENOTDIR, wire.CodeNotFound, true},
		{syscall.EACCES, wire.CodePermission, true},
		{syscall.EPERM, wire.CodePermission, true},
		{&os.PathError{Op: "open", Path: "/x", Err: syscall.EROFS}, wire.CodePermission, true},
		{syscall.ENAMETOOLONG, wire.CodeInvalid, true},
		{&os.PathError{Op: "lstat", Path: "/x", Err: syscall.ENAMETOOLONG}, wire.CodeInvalid, true},
		{syscall.EIO, "", false},
	} {
		if got, ok := writeFileCode(tc.err); got != tc.want || ok != tc.ok {
			t.Errorf("writeFileCode(%v) = %q, %v, want %q, %v", tc.err, got, ok, tc.want, tc.ok)
		}
	}
}

// TestWriteFileNameTooLong checks that a path the kernel refuses as too long is answered as
// invalid wherever that happens, with no target and no temporary file left. With Parents the
// levels above the offending element stay and nothing is created below it.
func TestWriteFileNameTooLong(t *testing.T) {
	put := func(t *testing.T, root, path string, parents bool) {
		t.Helper()
		data := []byte("data")
		req := wire.WriteFileRequest{Path: path, Size: int64(len(data)), Limit: 1 << 30, Parents: parents}
		exit, code, stderr := writeFileTestCall(t, bytes.NewReader(writeFileTestFrames(t, req, data, wire.MaxDataPayload, true)))
		if exit != 0 || code != wire.CodeInvalid {
			t.Errorf("exit %d (%q), code %q, want 0 and invalid", exit, stderr, code)
		}
		if strings.Contains(stderr, root) {
			t.Errorf("standard error names the path: %q", stderr)
		}
	}

	t.Run("without Parents", func(t *testing.T) {
		for name, rel := range map[string]func(root string) string{
			"last element over NAME_MAX": func(root string) string { return filepath.Join(root, fileTestOverlongName) },
			"total over PATH_MAX":        func(root string) string { return fileTestPathOfLength(root, 5000) },
		} {
			t.Run(name, func(t *testing.T) {
				root := t.TempDir()
				put(t, root, rel(root), false)
				if names := writeFileTestEntries(t, root); len(names) != 0 {
					t.Errorf("directory holds %v, want it empty", names)
				}
			})
		}
	})

	t.Run("Parents with an element over NAME_MAX in the middle", func(t *testing.T) {
		root := t.TempDir()
		put(t, root, filepath.Join(root, "a", fileTestOverlongName, "b", "file"), true)
		if names := writeFileTestEntries(t, root); !slices.Equal(names, []string{"a"}) {
			t.Fatalf("root holds %v, want only a", names)
		}
		if got := writeFileTestPerm(t, filepath.Join(root, "a")); got != 0o700 {
			t.Errorf("a: mode = %o, want 0700", got)
		}
		if names := writeFileTestEntries(t, filepath.Join(root, "a")); len(names) != 0 {
			t.Errorf("a holds %v, want it empty", names)
		}
	})

	t.Run("Parents with a temporary file name that overruns PATH_MAX", func(t *testing.T) {
		root := t.TempDir()
		dir := fileTestPathOfLength(root, 4070)
		put(t, root, dir+"/f", true)
		if names := writeFileTestEntries(t, dir); len(names) != 0 {
			t.Errorf("the directory holds %v, want it empty", names)
		}
	})
}

// TestWriteFileSizeMismatchKeepsTarget checks that a write that carries fewer or more bytes than
// the request declared is refused as invalid and leaves the existing target and directory
// unchanged.
func TestWriteFileSizeMismatchKeepsTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	for name, tc := range map[string]struct{ declared, sent int }{
		"fewer bytes": {10, 4},
		"more bytes":  {4, 10},
		"much more":   {4, 3 * wire.MaxDataPayload},
	} {
		req := wire.WriteFileRequest{Path: target, Size: int64(tc.declared), Limit: 1 << 30}
		stdin := writeFileTestFrames(t, req, bytes.Repeat([]byte("x"), tc.sent), 3, true)
		exit, code, stderr := writeFileTestCall(t, bytes.NewReader(stdin))
		if exit != 0 || code != wire.CodeInvalid {
			t.Errorf("%s: exit %d (%q), code %q, want 0 and invalid", name, exit, stderr, code)
		}
		if got, _ := os.ReadFile(target); string(got) != "keep" {
			t.Errorf("%s: the target changed: %q", name, got)
		}
		if names := writeFileTestEntries(t, dir); len(names) != 1 {
			t.Errorf("%s: directory holds %v, want only the target", name, names)
		}
	}
}

// TestWriteFileMissingEndFrameKeepsTarget checks that a write whose data is complete but whose end
// frame never arrives fails with no answer and leaves the target unchanged.
func TestWriteFileMissingEndFrameKeepsTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	req := wire.WriteFileRequest{Path: target, Size: 6, Limit: 100}
	stdin := writeFileTestFrames(t, req, []byte("sixsix"), 6, false)
	var out, errOut bytes.Buffer
	exit := writeFileHandler(context.Background(), invocation{Stdin: bytes.NewReader(stdin), Stdout: &out, Stderr: &errOut})
	if exit != 1 {
		t.Errorf("exit code = %d, want 1", exit)
	}
	if out.Len() != 0 {
		t.Errorf("the handler answered without an end frame: %d bytes", out.Len())
	}
	if strings.Contains(errOut.String(), dir) {
		t.Errorf("standard error names the path: %q", errOut.String())
	}
	if got, _ := os.ReadFile(target); string(got) != "keep" {
		t.Errorf("the target changed: %q", got)
	}
	if names := writeFileTestEntries(t, dir); len(names) != 1 {
		t.Errorf("directory holds %v, want only the target", names)
	}
}

// TestWriteFileMountTargetMapping checks that a rename that fails because the target is busy is
// reported as a mount target and other rename errors map to their own codes or to none.
func TestWriteFileMountTargetMapping(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want wire.Code
		ok   bool
	}{
		{&os.LinkError{Op: "rename", Old: "/a", New: "/b", Err: syscall.EBUSY}, wire.CodeMountTarget, true},
		{syscall.EBUSY, wire.CodeMountTarget, true},
		{syscall.EISDIR, wire.CodeIsDirectory, true},
		{syscall.EACCES, wire.CodePermission, true},
		{&os.LinkError{Op: "rename", Old: "/a", New: "/b", Err: syscall.ENAMETOOLONG}, wire.CodeInvalid, true},
		{syscall.EXDEV, "", false},
		{syscall.EIO, "", false},
	} {
		if got, ok := writeFileRenameCode(tc.err); got != tc.want || ok != tc.ok {
			t.Errorf("writeFileRenameCode(%v) = %q, %v, want %q, %v", tc.err, got, ok, tc.want, tc.ok)
		}
	}
	if code, ok := writeFileCode(syscall.EBUSY); ok {
		t.Errorf("writeFileCode(EBUSY) = %q, want no code outside the rename", code)
	}
}

// writeFileTestRun starts the handler on a pipe and returns its exit code, answer and a way to
// feed the pipe.
func writeFileTestRun(ctx context.Context, t *testing.T) (pw *io.PipeWriter, done <-chan int, out, errOut *bytes.Buffer) {
	t.Helper()
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	out, errOut = &bytes.Buffer{}, &bytes.Buffer{}
	ch := make(chan int, 1)
	go func() {
		ch <- writeFileHandler(ctx, invocation{Stdin: pr, Stdout: out, Stderr: errOut})
	}()
	return pw, ch, out, errOut
}

// TestWriteFileEarlyRejection checks that a request that can be refused from its header alone is
// answered at once, without waiting for data, and leaves nothing in the directory.
func TestWriteFileEarlyRejection(t *testing.T) {
	dir := t.TempDir()
	for name, req := range map[string]wire.WriteFileRequest{
		"relative path": {Path: "rel", Size: 5, Limit: 10},
		"above limit":   {Path: filepath.Join(dir, "f"), Size: 11, Limit: 10},
		"directory":     {Path: dir, Size: 5, Limit: 10},
		"no parent":     {Path: filepath.Join(dir, "no", "f"), Size: 5, Limit: 10},
	} {
		pw, done, out, _ := writeFileTestRun(context.Background(), t)
		header := writeFileTestFrames(t, req, nil, 1, false)
		go func() {
			// Only the header is sent; the pipe stays open and the data never comes.
			_, _ = pw.Write(header)
		}()
		select {
		case exit := <-done:
			if exit != 0 {
				t.Errorf("%s: exit code = %d, want 0", name, exit)
			}
			if code := writeFileTestParse(t, out.Bytes()); code == "" || code == wire.CodeOK {
				t.Errorf("%s: code = %q, want a refusal", name, code)
			}
		case <-time.After(coretest.Scale(10 * time.Second)):
			t.Fatalf("%s: the handler waits for data it does not need", name)
		}
	}
	if names := writeFileTestEntries(t, dir); len(names) != 0 {
		t.Errorf("directory holds %v, want it empty", names)
	}
}

// TestWriteFileCancelRemovesTemporaryFile checks that cancelling a write in progress stops the
// handler with a failure and removes the temporary file, so the target never appears.
func TestWriteFileCancelRemovesTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pw, done, _, _ := writeFileTestRun(ctx, t)
	req := wire.WriteFileRequest{Path: target, Size: 100, Limit: 1000}
	if _, err := pw.Write(writeFileTestFrames(t, req, []byte("partial"), 7, false)); err != nil {
		t.Fatalf("feed the handler: %v", err)
	}
	cancel()
	select {
	case exit := <-done:
		if exit != 1 {
			t.Errorf("exit code = %d, want 1", exit)
		}
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatalf("the handler did not stop when cancelled")
	}
	if names := writeFileTestEntries(t, dir); len(names) != 0 {
		t.Errorf("directory holds %v, want it empty", names)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the target exists after a cancelled write: %v", err)
	}
}

// TestWriteFileSignalAfterCreatingTemporaryFile checks that a SIGTERM arriving right after the
// temporary file was created still stops the write and removes the file.
func TestWriteFileSignalAfterCreatingTemporaryFile(t *testing.T) {
	arrived := make(chan os.Signal, 1)
	signal.Notify(arrived, syscall.SIGTERM)
	t.Cleanup(func() { signal.Stop(arrived) })
	writeFileTempCreated = func() {
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Errorf("signal the process: %v", err)
		}
		select {
		case <-arrived:
		case <-time.After(coretest.Scale(10 * time.Second)):
			t.Error("the signal did not arrive")
		}
	}
	t.Cleanup(func() { writeFileTempCreated = nil })

	dir := t.TempDir()
	pw, done, _, _ := writeFileTestRun(context.Background(), t)
	req := wire.WriteFileRequest{Path: filepath.Join(dir, "target"), Size: 100, Limit: 1000}
	if _, err := pw.Write(writeFileTestFrames(t, req, nil, 1, false)); err != nil {
		t.Fatalf("feed the handler: %v", err)
	}
	select {
	case exit := <-done:
		if exit != 1 {
			t.Errorf("exit code = %d, want 1", exit)
		}
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Error("the handler did not stop on a signal that arrived after the temporary file was created")
	}
	if names := writeFileTestEntries(t, dir); len(names) != 0 {
		t.Errorf("directory holds %v, want it empty", names)
	}
}

// writeFileTestPutWith writes data to path with the given mode and parents options and returns
// the code the handler answered.
func writeFileTestPutWith(t *testing.T, path string, data []byte, mode uint32, parents bool) wire.Code {
	t.Helper()
	req := wire.WriteFileRequest{Path: path, Size: int64(len(data)), Limit: 1 << 30, Mode: mode, Parents: parents}
	exit, code, stderr := writeFileTestCall(t, bytes.NewReader(writeFileTestFrames(t, req, data, wire.MaxDataPayload, true)))
	if exit != 0 {
		t.Fatalf("exit code = %d (%q), want 0", exit, stderr)
	}
	return code
}

// writeFileTestPerm returns the permission bits of path without following a symbolic link.
func writeFileTestPerm(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("lstat %s: %v", path, err)
	}
	return info.Mode().Perm()
}

// writeFileTestCheckOwner reports an error when path is not owned by the process's effective user
// and group.
func writeFileTestCheckOwner(t *testing.T, path string) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("lstat %s: %v", path, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("lstat %s: no owner information", path)
	}
	if int(st.Uid) != os.Geteuid() || int(st.Gid) != os.Getegid() {
		t.Errorf("%s is owned by %d:%d, want %d:%d", path, st.Uid, st.Gid, os.Geteuid(), os.Getegid())
	}
}

// TestWriteFileMode checks that a non-zero Mode gives the new file exactly those permission bits
// whatever the umask, for a new file, an existing file and a symbolic link, that a zero Mode keeps
// 0644 under the umask, and that the file belongs to the run identity.
func TestWriteFileMode(t *testing.T) {
	for _, mask := range []int{0o022, 0o077, 0} {
		for _, mode := range []uint32{0o600, 0o666, 0o777} {
			t.Run(fmt.Sprintf("umask %03o mode %03o", mask, mode), func(t *testing.T) {
				writeFileTestUmask(t, mask)
				dir := t.TempDir()

				fresh := filepath.Join(dir, "fresh")
				if code := writeFileTestPutWith(t, fresh, []byte("data"), mode, false); code != wire.CodeOK {
					t.Fatalf("new file: code = %q, want ok", code)
				}
				if got := writeFileTestPerm(t, fresh); got != os.FileMode(mode) {
					t.Errorf("new file: mode = %o, want %o", got, mode)
				}
				writeFileTestCheckOwner(t, fresh)

				existing := filepath.Join(dir, "existing")
				if err := os.WriteFile(existing, []byte("old"), 0o640); err != nil {
					t.Fatalf("seed: %v", err)
				}
				if err := os.Chmod(existing, 0o640); err != nil {
					t.Fatalf("seed mode: %v", err)
				}
				if code := writeFileTestPutWith(t, existing, []byte("new"), mode, false); code != wire.CodeOK {
					t.Fatalf("existing file: code = %q, want ok", code)
				}
				if got := writeFileTestPerm(t, existing); got != os.FileMode(mode) {
					t.Errorf("existing file: mode = %o, want %o and not the old 0640", got, mode)
				}

				victim := filepath.Join(dir, "victim")
				if err := os.WriteFile(victim, []byte("untouched"), 0o600); err != nil {
					t.Fatalf("seed: %v", err)
				}
				if err := os.Chmod(victim, 0o600); err != nil {
					t.Fatalf("seed mode: %v", err)
				}
				link := filepath.Join(dir, "link")
				if err := os.Symlink(victim, link); err != nil {
					t.Fatalf("symlink: %v", err)
				}
				if code := writeFileTestPutWith(t, link, []byte("via link"), mode, false); code != wire.CodeOK {
					t.Fatalf("symbolic link: code = %q, want ok", code)
				}
				info, err := os.Lstat(link)
				if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != os.FileMode(mode) {
					t.Errorf("symbolic link: lstat = %v, %v, want a regular file of mode %o", info, err, mode)
				}
				if got, _ := os.ReadFile(victim); string(got) != "untouched" || writeFileTestPerm(t, victim) != 0o600 {
					t.Errorf("the link's target changed: %q, %o", got, writeFileTestPerm(t, victim))
				}
			})
		}
	}

	for _, tc := range []struct {
		mask int
		want os.FileMode
	}{{0o022, 0o644}, {0o077, 0o600}, {0, 0o644}} {
		writeFileTestUmask(t, tc.mask)
		path := filepath.Join(t.TempDir(), "default")
		if code := writeFileTestPutWith(t, path, []byte("data"), 0, false); code != wire.CodeOK {
			t.Fatalf("umask %o, zero mode: code = %q, want ok", tc.mask, code)
		}
		if got := writeFileTestPerm(t, path); got != tc.want {
			t.Errorf("umask %o, zero mode: mode = %o, want %o", tc.mask, got, tc.want)
		}
		writeFileTestCheckOwner(t, path)
	}
}

// writeFileTestProbe reads r and calls probe once, when the first after bytes have been read and
// before any later byte is.
type writeFileTestProbe struct {
	r     *bytes.Reader
	after int64
	probe func()
	done  bool
}

func (p *writeFileTestProbe) Read(b []byte) (int, error) {
	consumed := p.r.Size() - int64(p.r.Len())
	if !p.done {
		if consumed >= p.after {
			p.done = true
			p.probe()
		} else if rest := p.after - consumed; int64(len(b)) > rest {
			b = b[:rest]
		}
	}
	return p.r.Read(b)
}

// TestWriteFileModeDuringData checks that with a non-zero Mode the temporary file already has
// exactly the Mode bits while the data frames are still arriving, a read-only Mode included, and
// that the file still receives all of its content.
func TestWriteFileModeDuringData(t *testing.T) {
	writeFileTestUmask(t, 0o022)
	for _, mode := range []uint32{0o600, 0o400, 0o777} {
		t.Run(fmt.Sprintf("mode %03o", mode), func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "file")
			data := []byte("abcdef")
			req := wire.WriteFileRequest{Path: path, Size: int64(len(data)), Limit: 1 << 20, Mode: mode}
			var temps []string
			var perm os.FileMode
			probe := &writeFileTestProbe{
				r:     bytes.NewReader(writeFileTestFrames(t, req, data, 2, true)),
				after: int64(len(writeFileTestFrames(t, req, data[:2], 2, false))),
				probe: func() {
					temps, _ = filepath.Glob(filepath.Join(dir, writeFileTempPrefix+"*"))
					if len(temps) == 1 {
						if info, err := os.Lstat(temps[0]); err == nil {
							perm = info.Mode().Perm()
						}
					}
				},
			}
			exit, code, stderr := writeFileTestCall(t, probe)
			if exit != 0 || code != wire.CodeOK {
				t.Fatalf("exit %d (%q), code %q, want 0 and ok", exit, stderr, code)
			}
			if !probe.done || len(temps) != 1 {
				t.Fatalf("during the data frames the directory held temporary files %v, want one", temps)
			}
			if perm != os.FileMode(mode) {
				t.Errorf("temporary file mode during the data frames = %o, want %o", perm, mode)
			}
			if got := writeFileTestPerm(t, path); got != os.FileMode(mode) {
				t.Errorf("file mode = %o, want %o", got, mode)
			}
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
				t.Errorf("file = %q, %v, want %q", got, err, data)
			}
		})
	}
}

// TestWriteFileParents checks that Parents creates every missing level of the path with mode 0700
// whatever the umask, owned by the run identity, leaves existing levels as they are, that without
// it a missing level is not-found and nothing is created, and that a header without the mode and
// parents keys behaves as before.
func TestWriteFileParents(t *testing.T) {
	for _, mask := range []int{0, 0o077} {
		t.Run(fmt.Sprintf("umask %03o", mask), func(t *testing.T) {
			writeFileTestUmask(t, mask)
			root := t.TempDir()
			path := filepath.Join(root, "a", "b", "c", "file")
			if code := writeFileTestPutWith(t, path, []byte("deep"), 0, true); code != wire.CodeOK {
				t.Fatalf("code = %q, want ok", code)
			}
			for _, level := range []string{"a", "a/b", "a/b/c"} {
				p := filepath.Join(root, level)
				if got := writeFileTestPerm(t, p); got != 0o700 {
					t.Errorf("%s: mode = %o, want 0700", level, got)
				}
				writeFileTestCheckOwner(t, p)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "deep" {
				t.Errorf("content = %q, %v, want deep", got, err)
			}
			if names := writeFileTestEntries(t, filepath.Dir(path)); len(names) != 1 {
				t.Errorf("directory holds %v, want only the target", names)
			}
		})
	}

	t.Run("existing levels stay", func(t *testing.T) {
		writeFileTestUmask(t, 0o022)
		root := t.TempDir()
		for _, seed := range []struct {
			dir  string
			mode os.FileMode
		}{{"x", 0o755}, {"x/y", 0o750}} {
			p := filepath.Join(root, seed.dir)
			if err := os.Mkdir(p, seed.mode); err != nil {
				t.Fatalf("seed: %v", err)
			}
			if err := os.Chmod(p, seed.mode); err != nil {
				t.Fatalf("seed mode: %v", err)
			}
		}
		path := filepath.Join(root, "x", "y", "z", "file")
		if code := writeFileTestPutWith(t, path, []byte("data"), 0, true); code != wire.CodeOK {
			t.Fatalf("code = %q, want ok", code)
		}
		for dir, want := range map[string]os.FileMode{"x": 0o755, "x/y": 0o750, "x/y/z": 0o700} {
			if got := writeFileTestPerm(t, filepath.Join(root, dir)); got != want {
				t.Errorf("%s: mode = %o, want %o", dir, got, want)
			}
		}
	})

	t.Run("without Parents a missing level is not-found", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "a", "b", "file")
		if code := writeFileTestPutWith(t, path, []byte("data"), 0, false); code != wire.CodeNotFound {
			t.Errorf("code = %q, want not-found", code)
		}
		if names := writeFileTestEntries(t, root); len(names) != 0 {
			t.Errorf("directory holds %v, want it empty", names)
		}
	})

	t.Run("Parents with every level present", func(t *testing.T) {
		writeFileTestUmask(t, 0o022)
		root := t.TempDir()
		path := filepath.Join(root, "file")
		if code := writeFileTestPutWith(t, path, []byte("data"), 0, true); code != wire.CodeOK {
			t.Fatalf("code = %q, want ok", code)
		}
		if got := writeFileTestPerm(t, path); got != 0o644 {
			t.Errorf("mode = %o, want 0644", got)
		}
		if names := writeFileTestEntries(t, root); len(names) != 1 {
			t.Errorf("directory holds %v, want only the target", names)
		}
	})

	t.Run("a header without the new keys", func(t *testing.T) {
		writeFileTestUmask(t, 0o022)
		root := t.TempDir()
		var in bytes.Buffer
		header := fmt.Sprintf(`{"path":%q,"size":3,"limit":10}`, filepath.Join(root, "file"))
		for _, f := range []wire.Frame{
			{Kind: wire.KindHeader, Payload: []byte(header)},
			{Kind: wire.KindData, Payload: []byte("abc")},
			{Kind: wire.KindEnd},
		} {
			if err := wire.WriteFrame(&in, f); err != nil {
				t.Fatalf("write a frame: %v", err)
			}
		}
		exit, code, stderr := writeFileTestCall(t, &in)
		if exit != 0 || code != wire.CodeOK {
			t.Fatalf("exit %d (%q), code %q, want 0 and ok", exit, stderr, code)
		}
		if got := writeFileTestPerm(t, filepath.Join(root, "file")); got != 0o644 {
			t.Errorf("mode = %o, want 0644", got)
		}
	})
}

// TestWriteFileParentsRefusesSymlinkLevel checks that a level of the path that is a symbolic link,
// dangling or pointing at a directory, or a regular file is refused as not-directory with nothing
// created below it, and that without Parents the same paths answer not-found.
func TestWriteFileParentsRefusesSymlinkLevel(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatalf("seed: %v", err)
	}
	for name, err := range map[string]error{
		"link":     os.Symlink(realDir, filepath.Join(root, "link")),
		"dangling": os.Symlink(filepath.Join(root, "nowhere"), filepath.Join(root, "dangling")),
		"plain":    os.WriteFile(filepath.Join(root, "plain"), []byte("x"), 0o600),
	} {
		if err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}
	before := writeFileTestEntries(t, root)

	for _, level := range []string{"link", "dangling", "plain"} {
		path := filepath.Join(root, level, "sub", "file")
		if code := writeFileTestPutWith(t, path, []byte("data"), 0, true); code != wire.CodeNotDirectory {
			t.Errorf("%s with Parents: code = %q, want not-directory", level, code)
		}
		if code := writeFileTestPutWith(t, path, []byte("data"), 0, false); code != wire.CodeNotFound {
			t.Errorf("%s without Parents: code = %q, want not-found", level, code)
		}
	}
	if code := writeFileTestPutWith(t, filepath.Join(root, "link", "file"), []byte("data"), 0, true); code != wire.CodeNotDirectory {
		t.Errorf("link as the last level: code = %q, want not-directory", code)
	}
	if got := writeFileTestEntries(t, root); !slices.Equal(got, before) {
		t.Errorf("directory holds %v, want %v", got, before)
	}
	if names := writeFileTestEntries(t, realDir); len(names) != 0 {
		t.Errorf("the link's target holds %v, want it empty", names)
	}
}

// TestWriteFileParentsKeepsCreatedLevels checks that the levels Parents created stay when the data
// that follows is the wrong length or lacks its end frame, while the temporary file and the target
// are gone.
func TestWriteFileParentsKeepsCreatedLevels(t *testing.T) {
	for name, tc := range map[string]struct {
		send     []byte
		end      bool
		wantExit int
		wantCode wire.Code
	}{
		"fewer bytes than announced": {[]byte("abc"), true, 0, wire.CodeInvalid},
		"more bytes than announced":  {[]byte("abcdefghijkl"), true, 0, wire.CodeInvalid},
		"no end frame":               {[]byte("abcdefghij"), false, 1, ""},
	} {
		root := t.TempDir()
		path := filepath.Join(root, "a", "b", "file")
		req := wire.WriteFileRequest{Path: path, Size: 10, Limit: 100, Parents: true}
		stdin := writeFileTestFrames(t, req, tc.send, wire.MaxDataPayload, tc.end)
		exit, code, stderr := writeFileTestCall(t, bytes.NewReader(stdin))
		if exit != tc.wantExit || code != tc.wantCode {
			t.Errorf("%s: exit %d (%q), code %q, want %d and %q", name, exit, stderr, code, tc.wantExit, tc.wantCode)
		}
		if strings.Contains(stderr, root) {
			t.Errorf("%s: standard error names the path: %q", name, stderr)
		}
		for _, level := range []string{"a", "a/b"} {
			if got := writeFileTestPerm(t, filepath.Join(root, level)); got != 0o700 {
				t.Errorf("%s: %s: mode = %o, want 0700", name, level, got)
			}
		}
		if names := writeFileTestEntries(t, filepath.Dir(path)); len(names) != 0 {
			t.Errorf("%s: the directory holds %v, want it empty", name, names)
		}
	}
}

// TestWriteFileParentsPermission checks that a level that cannot be created because its parent
// refuses the run identity is answered as permission with nothing created, and how the errors of
// looking up or creating a level map to a result.
func TestWriteFileParentsPermission(t *testing.T) {
	if os.Geteuid() != 0 {
		root := t.TempDir()
		locked := filepath.Join(root, "locked")
		if err := os.Mkdir(locked, 0o700); err != nil {
			t.Fatalf("seed: %v", err)
		}
		if err := os.Chmod(locked, 0o500); err != nil {
			t.Fatalf("seed mode: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
		for _, path := range []string{
			filepath.Join(locked, "a", "file"),
			filepath.Join(locked, "a", "b", "file"),
		} {
			if code := writeFileTestPutWith(t, path, []byte("data"), 0, true); code != wire.CodePermission {
				t.Errorf("%s: code = %q, want permission", strings.TrimPrefix(path, root), code)
			}
		}
		if names := writeFileTestEntries(t, locked); len(names) != 0 {
			t.Errorf("the locked directory holds %v, want it empty", names)
		}
	} else {
		t.Log("running as root: the case of a level under a read-only directory did not run, since root may create there")
	}

	for _, tc := range []struct {
		err     error
		code    wire.Code
		refused bool
		failed  bool
	}{
		{nil, "", false, false},
		{syscall.EACCES, wire.CodePermission, true, false},
		{syscall.EPERM, wire.CodePermission, true, false},
		{&os.PathError{Op: "mkdir", Path: "/x", Err: syscall.EROFS}, wire.CodePermission, true, false},
		{syscall.ENAMETOOLONG, wire.CodeInvalid, true, false},
		{syscall.ENOENT, "", false, true},
		{syscall.ENOTDIR, "", false, true},
		{syscall.ENOSPC, "", false, true},
	} {
		code, refused, err := writeFileParentsResult(tc.err)
		if code != tc.code || refused != tc.refused || (err != nil) != tc.failed {
			t.Errorf("writeFileParentsResult(%v) = %q, %v, %v, want %q, %v, failed %v", tc.err, code, refused, err, tc.code, tc.refused, tc.failed)
		}
	}
}

// TestWriteFileParentsEarlyRefusals checks that a size above the limit and a relative path are
// refused before any level is created even with Parents, and that a directory as the target is
// answered as is-directory.
func TestWriteFileParentsEarlyRefusals(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)

	for name, tc := range map[string]struct {
		req  wire.WriteFileRequest
		want wire.Code
	}{
		"above limit":   {wire.WriteFileRequest{Path: filepath.Join(root, "a", "b", "file"), Size: 11, Limit: 10, Parents: true}, wire.CodeTooLarge},
		"relative path": {wire.WriteFileRequest{Path: "a/b/file", Size: 1, Limit: 10, Parents: true}, wire.CodeInvalid},
	} {
		exit, code, stderr := writeFileTestCall(t, bytes.NewReader(writeFileTestFrames(t, tc.req, nil, 1, false)))
		if exit != 0 || code != tc.want {
			t.Errorf("%s: exit %d (%q), code %q, want 0 and %q", name, exit, stderr, code, tc.want)
		}
		if names := writeFileTestEntries(t, root); len(names) != 0 {
			t.Errorf("%s: directory holds %v, want it empty", name, names)
		}
	}

	dir := filepath.Join(root, "sub", "dir")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if code := writeFileTestPutWith(t, dir, []byte("data"), 0, true); code != wire.CodeIsDirectory {
		t.Errorf("directory target: code = %q, want is-directory", code)
	}
	if names := writeFileTestEntries(t, dir); len(names) != 0 {
		t.Errorf("the directory holds %v, want it empty", names)
	}
}

// TestWriteFileParentsRefusesUncleanPath checks that with Parents a path that is not in its
// cleaned form, with a trailing slash or a ".." element behind a symbolic link, is invalid
// before the file system is looked at: no level is created and nothing is written where the link
// points.
func TestWriteFileParentsRefusesUncleanPath(t *testing.T) {
	root := t.TempDir()
	elsewhere := t.TempDir()
	for _, dir := range []string{
		filepath.Join(root, "x"),
		filepath.Join(elsewhere, "y", "z"),
		filepath.Join(elsewhere, "w", "z"),
		filepath.Join(elsewhere, "w", "b"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	if err := os.Symlink(filepath.Join(elsewhere, "y", "z"), filepath.Join(root, "x", "link")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := os.Symlink(filepath.Join(elsewhere, "w", "z"), filepath.Join(root, "x", "wlink")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	for _, tc := range []struct{ name, path string }{
		{"trailing slash", root + "/a/b/"},
		{"dot-dot behind a link to a missing directory", root + "/x/link/../b/file"},
		{"dot-dot behind a link to an existing directory", root + "/x/wlink/../b/file"},
	} {
		if code := writeFileTestPutWith(t, tc.path, []byte("data"), 0, true); code != wire.CodeInvalid {
			t.Errorf("%s: code = %q, want invalid", tc.name, code)
		}
	}
	if names := writeFileTestEntries(t, root); !slices.Equal(names, []string{"x"}) {
		t.Errorf("root holds %v, want only x", names)
	}
	if names := writeFileTestEntries(t, filepath.Join(root, "x")); !slices.Equal(names, []string{"link", "wlink"}) {
		t.Errorf("x holds %v, want only link and wlink", names)
	}
	if names := writeFileTestEntries(t, filepath.Join(elsewhere, "y")); !slices.Equal(names, []string{"z"}) {
		t.Errorf("the directory above the link's target holds %v, want only z", names)
	}
	if names := writeFileTestEntries(t, filepath.Join(elsewhere, "w", "b")); len(names) != 0 {
		t.Errorf("the directory reached through the link holds %v, want it empty", names)
	}
}

// TestWriteFileRefusesUncleanPath checks that without Parents a path that is not in its cleaned
// form is invalid too: nothing is created, no temporary file is left, and nothing is written
// where a symbolic link behind a ".." element points.
func TestWriteFileRefusesUncleanPath(t *testing.T) {
	root := t.TempDir()
	elsewhere := t.TempDir()
	for _, dir := range []string{
		filepath.Join(root, "x"),
		filepath.Join(elsewhere, "w", "z"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	if err := os.Symlink(filepath.Join(elsewhere, "w", "z"), filepath.Join(root, "x", "wlink")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	for _, tc := range []struct{ name, path string }{
		{"dot-dot behind a link", root + "/x/wlink/../file"},
		{"dot element", root + "/x/./f"},
		{"repeated slash", root + "/x//f"},
		{"trailing slash", root + "/x/f/"},
	} {
		if code := writeFileTestPutWith(t, tc.path, []byte("data"), 0, false); code != wire.CodeInvalid {
			t.Errorf("%s: code = %q, want invalid", tc.name, code)
		}
	}
	if names := writeFileTestEntries(t, filepath.Join(root, "x")); !slices.Equal(names, []string{"wlink"}) {
		t.Errorf("x holds %v, want only wlink", names)
	}
	if names := writeFileTestEntries(t, filepath.Join(elsewhere, "w")); !slices.Equal(names, []string{"z"}) {
		t.Errorf("the directory reached through the link holds %v, want only z", names)
	}
}

// TestWriteFileUncleanPathNeedsNoData checks that an unclean path is answered as invalid from the
// header alone, before the size is compared with the limit and before any data is read.
func TestWriteFileUncleanPathNeedsNoData(t *testing.T) {
	dir := t.TempDir()
	for name, tc := range map[string]struct {
		req  wire.WriteFileRequest
		want wire.Code
	}{
		"unclean path":                 {wire.WriteFileRequest{Path: dir + "/./f", Size: 5, Limit: 10}, wire.CodeInvalid},
		"unclean path above the limit": {wire.WriteFileRequest{Path: dir + "//f", Size: 11, Limit: 10}, wire.CodeInvalid},
		"unclean path with Parents":    {wire.WriteFileRequest{Path: dir + "/a/../f", Size: 5, Limit: 10, Parents: true}, wire.CodeInvalid},
	} {
		exit, code, stderr := writeFileTestCall(t, bytes.NewReader(writeFileTestFrames(t, tc.req, nil, 1, false)))
		if exit != 0 || code != tc.want {
			t.Errorf("%s: exit %d (%q), code %q, want 0 and %q", name, exit, stderr, code, tc.want)
		}
	}
	if names := writeFileTestEntries(t, dir); len(names) != 0 {
		t.Errorf("directory holds %v, want it empty", names)
	}
}
