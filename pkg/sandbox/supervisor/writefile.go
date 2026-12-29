//go:build linux

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// writeFileFailed is the exit code of a write-file call that failed as a call: an unreadable
// request, standard input closing before the end frame, a write that failed.
const writeFileFailed = 1

// writeFileTempPrefix starts the name of the temporary file, which sits in the target's
// directory: ".speed-write-" and 32 lowercase hex digits. A SIGKILL leaves it behind.
const writeFileTempPrefix = ".speed-write-"

func init() { register(wire.SubWriteFile, writeFileHandler) }

// writeFileTempCreated, when set, runs right after the temporary file has been created.
var writeFileTempCreated func()

// writeFileHandler answers a write-file call: the request header and exactly Size bytes of data
// frames and an end frame in, then a WriteFileResponse and an end frame. It writes as the
// sandbox's run identity.
//
// The bytes go to a new file in the target's directory, mode 0644 under the umask, and replace
// the target by rename only after the end frame has arrived with exactly Size bytes. An existing
// file is replaced by the new one with the new mode; a symbolic link is replaced itself. A
// refusal known before any data arrives is answered at once, without reading the data frames.
// The temporary file is removed on every failure and on a signal. Standard error never names
// the path.
func writeFileHandler(ctx context.Context, inv invocation) int {
	req, ok := writeFileReadRequest(inv.Stdin)
	if !ok {
		complain(inv.Stderr, "supervisor: write-file: unreadable request\n")
		return writeFileFailed
	}
	if code, refused := writeFilePrecheck(req); refused {
		return writeFileAnswer(inv, code)
	}
	ctx, stopSignals := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stopSignals()

	dir := filepath.Dir(req.Path)
	f, name, err := writeFileCreateTemp(dir)
	if err != nil {
		if code, ok := writeFileCode(err); ok {
			return writeFileAnswer(inv, code)
		}
		complain(inv.Stderr, "supervisor: write-file: cannot create the temporary file\n")
		return writeFileFailed
	}
	if writeFileTempCreated != nil {
		writeFileTempCreated()
	}

	var mu sync.Mutex
	abandoned := false
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(name)
	}

	type result struct {
		code wire.Code
		ok   bool
	}
	done := make(chan result, 1)
	go func() {
		code, err := writeFileReceive(inv.Stdin, f, req.Size)
		if err != nil {
			cleanup()
			done <- result{}
			return
		}
		if code == wire.CodeOK {
			mu.Lock()
			if abandoned {
				mu.Unlock()
				done <- result{}
				return
			}
			if err := f.Close(); err != nil {
				_ = os.Remove(name)
				mu.Unlock()
				done <- result{}
				return
			}
			rerr := os.Rename(name, req.Path)
			mu.Unlock()
			if rerr != nil {
				_ = os.Remove(name)
				c, ok := writeFileRenameCode(rerr)
				done <- result{code: c, ok: ok}
				return
			}
			done <- result{code: wire.CodeOK, ok: true}
			return
		}
		cleanup()
		done <- result{code: code, ok: true}
	}()

	select {
	case <-ctx.Done():
		mu.Lock()
		abandoned = true
		cleanup()
		mu.Unlock()
		complain(inv.Stderr, "supervisor: write-file: interrupted\n")
		return writeFileFailed
	case res := <-done:
		if !res.ok {
			complain(inv.Stderr, "supervisor: write-file: the write failed\n")
			return writeFileFailed
		}
		return writeFileAnswer(inv, res.code)
	}
}

// writeFileReadRequest reads the request header; the data frames stay in r.
func writeFileReadRequest(r io.Reader) (wire.WriteFileRequest, bool) {
	var req wire.WriteFileRequest
	head, err := wire.ReadFrame(r, wire.MaxHeaderPayload)
	if err != nil || head.Kind != wire.KindHeader {
		return req, false
	}
	if err := wire.DecodeMessage(head.Payload, &req); err != nil {
		return req, false
	}
	return req, true
}

// writeFilePrecheck returns the refusal that is known before any data arrives.
func writeFilePrecheck(req wire.WriteFileRequest) (code wire.Code, refused bool) {
	if !filepath.IsAbs(req.Path) {
		return wire.CodeInvalid, true
	}
	if req.Size > req.Limit {
		return wire.CodeTooLarge, true
	}
	info, err := os.Lstat(req.Path)
	switch {
	case err == nil:
		if info.IsDir() {
			return wire.CodeIsDirectory, true
		}
	case errors.Is(err, syscall.ENOENT):
	default:
		if c, ok := writeFileCode(err); ok {
			return c, true
		}
	}
	return "", false
}

// writeFileCreateTemp creates the temporary file in dir, exclusively and without following a
// symbolic link.
func writeFileCreateTemp(dir string) (*os.File, string, error) {
	var suffix [16]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return nil, "", err
	}
	name := filepath.Join(dir, writeFileTempPrefix+hex.EncodeToString(suffix[:]))
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o644) //nolint:gosec // G302, G304: the mode is 0644 by contract and the name is a fresh random one in the caller's directory.
	if err != nil {
		return nil, "", err
	}
	return f, name, nil
}

// writeFileReceive copies the data frames into f until the end frame. It answers CodeOK when
// exactly size bytes arrived and CodeInvalid otherwise; bytes past size are read and dropped. A
// read or write that fails, or standard input ending before the end frame, is an error.
func writeFileReceive(r io.Reader, f *os.File, size int64) (wire.Code, error) {
	var received int64
	for {
		frame, err := wire.ReadFrame(r, wire.MaxDataPayload)
		if err != nil {
			return "", err
		}
		switch frame.Kind {
		case wire.KindEnd:
			if received != size {
				return wire.CodeInvalid, nil
			}
			return wire.CodeOK, nil
		case wire.KindData:
			if received > size-int64(len(frame.Payload)) {
				received = size + 1
				continue
			}
			if _, err := f.Write(frame.Payload); err != nil {
				return "", err
			}
			received += int64(len(frame.Payload))
		default:
			return "", wire.ErrMalformed
		}
	}
}

func writeFileAnswer(inv invocation, code wire.Code) int {
	payload, err := wire.EncodeMessage(wire.WriteFileResponse{Code: code})
	if err == nil {
		err = wire.WriteFrame(inv.Stdout, wire.Frame{Kind: wire.KindHeader, Payload: payload})
	}
	if err == nil {
		err = wire.WriteFrame(inv.Stdout, wire.Frame{Kind: wire.KindEnd})
	}
	if err != nil {
		complain(inv.Stderr, "supervisor: write-file: cannot write the answer\n")
		return writeFileFailed
	}
	return 0
}

// writeFileCode maps the error of looking up or creating in the target's directory to a Code.
func writeFileCode(err error) (code wire.Code, ok bool) {
	switch {
	case errors.Is(err, syscall.ENOENT), errors.Is(err, syscall.ENOTDIR):
		return wire.CodeNotFound, true
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM), errors.Is(err, syscall.EROFS):
		return wire.CodePermission, true
	}
	return "", false
}

// writeFileRenameCode maps the error of the final rename to a Code. Only EBUSY, which a
// mounted file answers, is mount-target.
func writeFileRenameCode(err error) (code wire.Code, ok bool) {
	switch {
	case errors.Is(err, syscall.EBUSY):
		return wire.CodeMountTarget, true
	case errors.Is(err, syscall.EISDIR):
		return wire.CodeIsDirectory, true
	}
	return writeFileCode(err)
}
