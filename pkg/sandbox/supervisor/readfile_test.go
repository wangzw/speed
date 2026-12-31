//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// fileTestOverlongName is a path element one byte over NAME_MAX.
var fileTestOverlongName = strings.Repeat("n", 256)

// fileTestPathOfLength returns a cleaned absolute path of n bytes below dir whose elements all
// stay within NAME_MAX, so only the total length can make the kernel refuse it.
func fileTestPathOfLength(dir string, n int) string {
	p := dir
	for n-len(p) > 200 {
		p += "/" + strings.Repeat("d", 99)
	}
	return p + "/" + strings.Repeat("d", n-len(p)-1)
}

// readFileTestCall runs the read-file handler on a request and returns what it wrote.
func readFileTestCall(t *testing.T, stdout io.Writer, path string, limit int64) (exit int, stderr string) {
	t.Helper()
	var in bytes.Buffer
	payload, err := wire.EncodeMessage(wire.ReadFileRequest{Path: path, Limit: limit})
	if err != nil {
		t.Fatalf("encode the request: %v", err)
	}
	for _, f := range []wire.Frame{{Kind: wire.KindHeader, Payload: payload}, {Kind: wire.KindEnd}} {
		if err := wire.WriteFrame(&in, f); err != nil {
			t.Fatalf("write the request: %v", err)
		}
	}
	// Standard input stays open until the test ends, as the manager keeps it during a call.
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	go func() { _, _ = pw.Write(in.Bytes()) }()
	var errOut bytes.Buffer
	exit = readFileHandler(context.Background(), invocation{Stdin: pr, Stdout: stdout, Stderr: &errOut})
	return exit, errOut.String()
}

// readFileTestAnswer is a parsed read-file answer.
type readFileTestAnswer struct {
	resp    wire.ReadFileResponse
	data    []byte
	frames  []int
	ended   bool
	trailer int
}

func readFileTestParse(t *testing.T, out []byte) readFileTestAnswer {
	t.Helper()
	var a readFileTestAnswer
	r := bytes.NewReader(out)
	head, err := wire.ReadFrame(r, wire.MaxHeaderPayload)
	if err != nil || head.Kind != wire.KindHeader {
		t.Fatalf("first frame = %v, %v, want a header", head.Kind, err)
	}
	if err := wire.DecodeMessage(head.Payload, &a.resp); err != nil {
		t.Fatalf("decode the response: %v", err)
	}
	for {
		f, err := wire.ReadFrame(r, wire.MaxDataPayload)
		if errors.Is(err, io.EOF) {
			return a
		}
		if err != nil {
			t.Fatalf("read a frame: %v", err)
		}
		switch f.Kind {
		case wire.KindData:
			a.data = append(a.data, f.Payload...)
			a.frames = append(a.frames, len(f.Payload))
		case wire.KindEnd:
			a.ended = true
		default:
			t.Fatalf("unexpected frame kind %q", f.Kind)
		}
		if a.ended && r.Len() > 0 {
			a.trailer = r.Len()
		}
	}
}

func readFileTestWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// TestReadFileCodes checks that reading a file answers with the code for its kind, ok for regular
// and empty files, not-regular for links and pipes, is-directory, not-found and invalid for a
// relative path, and that a refusal carries no data.
func TestReadFileCodes(t *testing.T) {
	dir := t.TempDir()
	regular := filepath.Join(dir, "regular")
	readFileTestWrite(t, regular, []byte("hello"))
	link := filepath.Join(dir, "link")
	if err := os.Symlink(regular, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	dirLink := filepath.Join(dir, "dirlink")
	if err := os.Symlink(dir, dirLink); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	empty := filepath.Join(dir, "empty")
	readFileTestWrite(t, empty, nil)

	for name, tc := range map[string]struct {
		path string
		want wire.Code
	}{
		"regular file":      {regular, wire.CodeOK},
		"empty file":        {empty, wire.CodeOK},
		"symbolic link":     {link, wire.CodeNotRegular},
		"link to directory": {dirLink, wire.CodeNotRegular},
		"fifo":              {fifo, wire.CodeNotRegular},
		"directory":         {dir, wire.CodeIsDirectory},
		"missing file":      {filepath.Join(dir, "missing"), wire.CodeNotFound},
		"missing parent":    {filepath.Join(dir, "nodir", "file"), wire.CodeNotFound},
		"parent is a file":  {filepath.Join(regular, "file"), wire.CodeNotFound},
		"relative path":     {"regular", wire.CodeInvalid},
	} {
		var out bytes.Buffer
		exit, stderr := readFileTestCall(t, &out, tc.path, 1<<20)
		if exit != 0 {
			t.Errorf("%s: exit code = %d (%q), want 0", name, exit, stderr)
			continue
		}
		a := readFileTestParse(t, out.Bytes())
		if a.resp.Code != tc.want {
			t.Errorf("%s: code = %q, want %q", name, a.resp.Code, tc.want)
		}
		if !a.ended {
			t.Errorf("%s: the answer has no end frame", name)
		}
		if tc.want != wire.CodeOK && (len(a.data) != 0 || a.resp.Size != 0) {
			t.Errorf("%s: a refusal carries data or a size: %d bytes, size %d", name, len(a.data), a.resp.Size)
		}
	}
}

// TestReadFileNameTooLong checks that a path with an element over NAME_MAX, or one over PATH_MAX
// in total, is answered as invalid with exit code 0 and a standard error that does not name it.
func TestReadFileNameTooLong(t *testing.T) {
	dir := t.TempDir()
	for name, path := range map[string]string{
		"element over NAME_MAX": filepath.Join(dir, fileTestOverlongName),
		"total over PATH_MAX":   fileTestPathOfLength(dir, 5000),
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			exit, stderr := readFileTestCall(t, &out, path, 1<<20)
			if exit != 0 {
				t.Fatalf("exit code = %d (%q), want 0", exit, stderr)
			}
			if strings.Contains(stderr, dir) {
				t.Errorf("standard error names the path: %q", stderr)
			}
			a := readFileTestParse(t, out.Bytes())
			if a.resp.Code != wire.CodeInvalid || !a.ended || len(a.data) != 0 {
				t.Errorf("answer = code %q, ended %v, %d bytes, want invalid, ended, no data", a.resp.Code, a.ended, len(a.data))
			}
		})
	}
}

// TestReadFileLimit checks that a file larger than the requested limit is refused as too large and
// a file of exactly the limit is returned in full.
func TestReadFileLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	readFileTestWrite(t, path, []byte("0123456789"))
	for limit, want := range map[int64]wire.Code{
		9:  wire.CodeTooLarge,
		10: wire.CodeOK,
		11: wire.CodeOK,
	} {
		var out bytes.Buffer
		if exit, stderr := readFileTestCall(t, &out, path, limit); exit != 0 {
			t.Fatalf("limit %d: exit code = %d (%q)", limit, exit, stderr)
		}
		a := readFileTestParse(t, out.Bytes())
		if a.resp.Code != want {
			t.Errorf("limit %d: code = %q, want %q", limit, a.resp.Code, want)
		}
		if want == wire.CodeOK && (a.resp.Size != 10 || string(a.data) != "0123456789") {
			t.Errorf("limit %d: size %d, data %q", limit, a.resp.Size, a.data)
		}
	}
}

// TestReadFileStreamsInFrames checks that a large file is returned intact in data frames that stay
// within the payload limit, followed by an end frame.
func TestReadFileStreamsInFrames(t *testing.T) {
	data := make([]byte, 3*wire.MaxDataPayload+17)
	if _, err := rand.Read(data); err != nil {
		t.Fatalf("random bytes: %v", err)
	}
	path := filepath.Join(t.TempDir(), "big")
	readFileTestWrite(t, path, data)

	var out bytes.Buffer
	if exit, stderr := readFileTestCall(t, &out, path, int64(len(data))); exit != 0 {
		t.Fatalf("exit code = %d (%q)", exit, stderr)
	}
	a := readFileTestParse(t, out.Bytes())
	if a.resp.Code != wire.CodeOK || a.resp.Size != int64(len(data)) {
		t.Fatalf("response = %+v, want ok and size %d", a.resp, len(data))
	}
	if !bytes.Equal(a.data, data) {
		t.Errorf("the bytes differ: got %d, want %d", len(a.data), len(data))
	}
	if len(a.frames) != 4 {
		t.Errorf("data frames = %v, want 4 frames", a.frames)
	}
	for _, n := range a.frames {
		if n > wire.MaxDataPayload {
			t.Errorf("a frame carries %d bytes, above %d", n, wire.MaxDataPayload)
		}
	}
	if !a.ended || a.trailer != 0 {
		t.Errorf("end frame: ended %v, trailing bytes %d", a.ended, a.trailer)
	}
}

// readFileTestShrinker truncates a file once the first data frame has been written.
type readFileTestShrinker struct {
	buf  bytes.Buffer
	path string
	done bool
}

func (s *readFileTestShrinker) Write(p []byte) (int, error) {
	n, err := s.buf.Write(p)
	if !s.done && s.buf.Len() > wire.MaxDataPayload {
		s.done = true
		if terr := os.Truncate(s.path, 0); terr != nil {
			return n, terr
		}
	}
	return n, err
}

// TestReadFileTruncatedDuringRead checks that a file that shrinks while it is being read fails the
// call with a one-line diagnostic that does not name the path, and that no end frame is written for
// the short data.
func TestReadFileTruncatedDuringRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shrinking")
	readFileTestWrite(t, path, make([]byte, 2*wire.MaxDataPayload))
	out := &readFileTestShrinker{path: path}
	exit, stderr := readFileTestCall(t, out, path, 1<<30)
	if exit != 1 {
		t.Fatalf("exit code = %d, want 1", exit)
	}
	if stderr == "" || bytes.Contains([]byte(stderr), []byte(path)) {
		t.Errorf("standard error = %q, want one line without the path", stderr)
	}
	r := bytes.NewReader(out.buf.Bytes())
	for {
		f, err := wire.ReadFrame(r, wire.MaxDataPayload)
		if err != nil {
			break
		}
		if f.Kind == wire.KindEnd {
			t.Fatalf("a short file was answered with an end frame")
		}
	}
}

// TestReadFileErrnoMapping checks how open and read errors map to answer codes: missing paths to
// not-found, permission errors to permission, directories to is-directory and non-regular files to
// not-regular, names that are too long to invalid, with other errors left unmapped.
func TestReadFileErrnoMapping(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want wire.Code
		ok   bool
	}{
		{syscall.ENOENT, wire.CodeNotFound, true},
		{syscall.ENOTDIR, wire.CodeNotFound, true},
		{syscall.EACCES, wire.CodePermission, true},
		{syscall.EPERM, wire.CodePermission, true},
		{syscall.EISDIR, wire.CodeIsDirectory, true},
		{syscall.ENAMETOOLONG, wire.CodeInvalid, true},
		{&os.PathError{Op: "open", Path: "/x", Err: syscall.EACCES}, wire.CodePermission, true},
		{syscall.EIO, "", false},
		{errors.New("other"), "", false},
	} {
		got, ok := readFileErrnoCode(tc.err)
		if got != tc.want || ok != tc.ok {
			t.Errorf("readFileErrnoCode(%v) = %q, %v, want %q, %v", tc.err, got, ok, tc.want, tc.ok)
		}
	}

	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	readFileTestWrite(t, file, nil)
	notRegular := wire.ErrNotRegular
	if got, ok := readFileOpenCode(dir, notRegular); got != wire.CodeIsDirectory || !ok {
		t.Errorf("a directory = %q, %v, want is-directory", got, ok)
	}
	if got, ok := readFileOpenCode(file, notRegular); got != wire.CodeNotRegular || !ok {
		t.Errorf("a non-regular file = %q, %v, want not-regular", got, ok)
	}
	if got, ok := readFileOpenCode(file, syscall.EACCES); got != wire.CodePermission || !ok {
		t.Errorf("EACCES = %q, %v, want permission", got, ok)
	}
}
