//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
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
		{syscall.EIO, "", false},
	} {
		if got, ok := writeFileCode(tc.err); got != tc.want || ok != tc.ok {
			t.Errorf("writeFileCode(%v) = %q, %v, want %q, %v", tc.err, got, ok, tc.want, tc.ok)
		}
	}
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
