//go:build linux

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// readFileFailed is the exit code of a read-file call that failed as a call: an unreadable
// request, a broken pipe, a file that shrank while it was read.
const readFileFailed = 1

func init() { register(wire.SubReadFile, readFileHandler) }

// readFileHandler answers a read-file call: the request header and an end frame in, then a
// ReadFileResponse, and on CodeOK the file's bytes as data frames and an end frame. It reads as
// the sandbox's run identity and never follows a symbolic link in the last path component.
//
// The announced Size is the file's size when it was opened. A file that grows afterwards is sent
// only up to Size; one that shrinks fails the call without an end frame. Standard input closing
// stops the call. A path the file system refuses as too long is invalid. Standard error never
// names the path.
func readFileHandler(ctx context.Context, inv invocation) int {
	req, ok := readFileReadRequest(inv.Stdin)
	if !ok {
		complain(inv.Stderr, "supervisor: read-file: unreadable request\n")
		return readFileFailed
	}
	ctx, stop := cancelOnStdinHangup(ctx, inv.Stdin)
	defer stop()

	if !filepath.IsAbs(req.Path) {
		return readFileAnswer(inv, wire.CodeInvalid, 0)
	}
	f, err := wire.OpenRegular(req.Path, os.O_RDONLY, 0)
	if err != nil {
		code, ok := readFileOpenCode(req.Path, err)
		if !ok {
			complain(inv.Stderr, "supervisor: read-file: cannot open the file\n")
			return readFileFailed
		}
		return readFileAnswer(inv, code, 0)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		complain(inv.Stderr, "supervisor: read-file: cannot stat the file\n")
		return readFileFailed
	}
	size := info.Size()
	if size > req.Limit {
		return readFileAnswer(inv, wire.CodeTooLarge, 0)
	}
	if err := readFileWriteHeader(inv.Stdout, wire.CodeOK, size); err != nil {
		complain(inv.Stderr, "supervisor: read-file: cannot write the answer\n")
		return readFileFailed
	}
	buf := make([]byte, wire.MaxDataPayload)
	for remaining := size; remaining > 0; {
		if ctx.Err() != nil {
			complain(inv.Stderr, "supervisor: read-file: the caller is gone\n")
			return readFileFailed
		}
		chunk := buf[:min(int64(len(buf)), remaining)]
		if _, err := io.ReadFull(f, chunk); err != nil {
			complain(inv.Stderr, "supervisor: read-file: the file ended early\n")
			return readFileFailed
		}
		if err := wire.WriteFrame(inv.Stdout, wire.Frame{Kind: wire.KindData, Payload: chunk}); err != nil {
			complain(inv.Stderr, "supervisor: read-file: cannot write the answer\n")
			return readFileFailed
		}
		remaining -= int64(len(chunk))
	}
	if err := wire.WriteFrame(inv.Stdout, wire.Frame{Kind: wire.KindEnd}); err != nil {
		complain(inv.Stderr, "supervisor: read-file: cannot write the answer\n")
		return readFileFailed
	}
	return 0
}

// readFileReadRequest reads the request header and the end frame behind it.
func readFileReadRequest(r io.Reader) (wire.ReadFileRequest, bool) {
	var req wire.ReadFileRequest
	head, err := wire.ReadFrame(r, wire.MaxHeaderPayload)
	if err != nil || head.Kind != wire.KindHeader {
		return req, false
	}
	if wire.DecodeMessage(head.Payload, &req) != nil {
		return req, false
	}
	end, err := wire.ReadFrame(r, 0)
	if err != nil || end.Kind != wire.KindEnd {
		return req, false
	}
	return req, true
}

// readFileAnswer writes a refusal: the response header and the end frame.
func readFileAnswer(inv invocation, code wire.Code, size int64) int {
	if err := readFileWriteHeader(inv.Stdout, code, size); err != nil {
		complain(inv.Stderr, "supervisor: read-file: cannot write the answer\n")
		return readFileFailed
	}
	if code != wire.CodeOK {
		if err := wire.WriteFrame(inv.Stdout, wire.Frame{Kind: wire.KindEnd}); err != nil {
			complain(inv.Stderr, "supervisor: read-file: cannot write the answer\n")
			return readFileFailed
		}
	}
	return 0
}

func readFileWriteHeader(w io.Writer, code wire.Code, size int64) error {
	payload, err := wire.EncodeMessage(wire.ReadFileResponse{Code: code, Size: size})
	if err != nil {
		return err
	}
	return wire.WriteFrame(w, wire.Frame{Kind: wire.KindHeader, Payload: payload})
}

// readFileOpenCode maps the error of opening path to a Code. A refusal as a non-regular file is
// a directory when lstat says so. ok is false for an error that has no Code.
func readFileOpenCode(path string, err error) (code wire.Code, ok bool) {
	if errors.Is(err, wire.ErrNotRegular) {
		if info, lerr := os.Lstat(path); lerr == nil && info.IsDir() {
			return wire.CodeIsDirectory, true
		}
		return wire.CodeNotRegular, true
	}
	return readFileErrnoCode(err)
}

// readFileErrnoCode maps an errno-carrying error to the Code a missing, forbidden, misplaced or
// overlong path answers.
func readFileErrnoCode(err error) (code wire.Code, ok bool) {
	switch {
	case errors.Is(err, syscall.ENOENT), errors.Is(err, syscall.ENOTDIR):
		return wire.CodeNotFound, true
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return wire.CodePermission, true
	case errors.Is(err, syscall.EISDIR):
		return wire.CodeIsDirectory, true
	case errors.Is(err, syscall.ENAMETOOLONG):
		return wire.CodeInvalid, true
	}
	return "", false
}
