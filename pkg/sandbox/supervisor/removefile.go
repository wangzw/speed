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

// removeFileFailed is the exit code of a remove-file call that failed as a call: an unreadable
// request, an answer that could not be written, an error that has no Code.
const removeFileFailed = 1

func init() { register(wire.SubRemoveFile, removeFileHandler) }

// removeFileHandler answers a remove-file call: the request header and an end frame in, then a
// RemoveFileResponse and an end frame. It removes as the sandbox's run identity and touches
// nothing until both request frames have been read.
//
// A path that is not absolute or not in its cleaned form (a trailing slash, a "." or ".."
// element, a repeated slash) is invalid before the file system is looked at. A path the file
// system refuses as too long is invalid too. A path that does not exist, or whose directory does
// not exist or is not a directory, is already removed. A directory is never removed, empty or
// not. Anything else is unlinked itself, a symbolic link included, whatever it points at.
// Standard error never names the path.
func removeFileHandler(_ context.Context, inv invocation) int {
	req, ok := removeFileReadRequest(inv.Stdin)
	if !ok {
		complain(inv.Stderr, "supervisor: remove-file: unreadable request\n")
		return removeFileFailed
	}
	code, ok := removeFile(req.Path)
	if !ok {
		complain(inv.Stderr, "supervisor: remove-file: cannot remove the file\n")
		return removeFileFailed
	}
	return removeFileAnswer(inv, code)
}

// removeFileReadRequest reads the request header and the end frame behind it.
func removeFileReadRequest(r io.Reader) (wire.RemoveFileRequest, bool) {
	var req wire.RemoveFileRequest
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

// removeFile removes the file at path and returns the Code to answer. ok is false for an error
// that has no Code.
func removeFile(path string) (code wire.Code, ok bool) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return wire.CodeInvalid, true
	}
	info, err := os.Lstat(path)
	if err != nil {
		return removeFileCode(err)
	}
	if info.IsDir() {
		return wire.CodeIsDirectory, true
	}
	if err := syscall.Unlink(path); err != nil {
		return removeFileCode(err)
	}
	return wire.CodeOK, true
}

func removeFileAnswer(inv invocation, code wire.Code) int {
	payload, err := wire.EncodeMessage(wire.RemoveFileResponse{Code: code})
	if err == nil {
		err = wire.WriteFrame(inv.Stdout, wire.Frame{Kind: wire.KindHeader, Payload: payload})
	}
	if err == nil {
		err = wire.WriteFrame(inv.Stdout, wire.Frame{Kind: wire.KindEnd})
	}
	if err != nil {
		complain(inv.Stderr, "supervisor: remove-file: cannot write the answer\n")
		return removeFileFailed
	}
	return 0
}

// removeFileCode maps the error of looking up or unlinking the file to a Code. A file or
// directory that is not there, or one below something that is not a directory, is gone already.
// EBUSY is what a file that is a mount's target answers. A path or element the file system refuses
// as too long is invalid.
func removeFileCode(err error) (code wire.Code, ok bool) {
	switch {
	case errors.Is(err, syscall.ENOENT), errors.Is(err, syscall.ENOTDIR):
		return wire.CodeOK, true
	case errors.Is(err, syscall.ENAMETOOLONG):
		return wire.CodeInvalid, true
	case errors.Is(err, syscall.EISDIR):
		return wire.CodeIsDirectory, true
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM), errors.Is(err, syscall.EROFS):
		return wire.CodePermission, true
	case errors.Is(err, syscall.EBUSY):
		return wire.CodeMountTarget, true
	}
	return "", false
}
