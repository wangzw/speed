package manager

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"sync/atomic"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// ioFilePathErr checks what needs no database: p must be absolute, and req,
// the request that carries it, must be valid and encode to a header frame no
// larger than wire.MaxHeaderPayload. It returns the encoded header.
func ioFilePathErr(p string, req wire.Message) ([]byte, error) {
	if !path.IsAbs(p) {
		return nil, fmt.Errorf("%w: file path %q is not absolute", sandbox.ErrInvalidRequest, p)
	}
	header, err := wire.EncodeMessage(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", sandbox.ErrInvalidRequest, err)
	}
	if len(header) > wire.MaxHeaderPayload {
		return nil, fmt.Errorf("%w: the request header has %d bytes, over %d", sandbox.ErrInvalidRequest, len(header), wire.MaxHeaderPayload)
	}
	return header, nil
}

// ioWriteFileState is what one WriteFile call learns. Send and Recv run
// concurrently and each writes only its own fields; the method reads them
// after the call has returned.
type ioWriteFileState struct {
	// Written by Send.
	consumed bool  // bytes were read from the source, so a retry cannot replay them
	finished bool  // the end frame of the latest attempt was written
	srcErr   error // the source or ctx failed, or the source did not match size
	writeErr error // a write after the header failed

	// Written by Recv.
	resp    *wire.WriteFileResponse
	sawEnd  bool
	recvErr error
}

// WriteFile writes the size bytes r yields to the file at path in the sandbox.
// The destination is replaced only when r delivers exactly size bytes; any
// other outcome leaves it unchanged. A mode with bits beyond the permission
// bits is rejected before any lookup.
func (m *manager) WriteFile(ctx context.Context, id, filePath string, r io.Reader, size int64,
	opts sandbox.WriteOptions,
) (err error) {
	defer func() { m.recordOperation(ctx, "WriteFile", err) }()

	limit := m.tunables.fileLimit(ctx)
	req := wire.WriteFileRequest{
		Path: filePath, Size: size, Limit: limit, Mode: uint32(opts.Mode), Parents: opts.Parents,
	}
	if _, err = ioFilePathErr(filePath, req); err != nil {
		return err
	}
	if r == nil {
		return fmt.Errorf("%w: the content reader is nil", sandbox.ErrInvalidRequest)
	}
	if size > limit {
		return fmt.Errorf("%w: size %d exceeds the file limit %d", sandbox.ErrInvalidRequest, size, limit)
	}
	sb, err := m.ioSandboxTarget(ctx, id)
	if err != nil {
		return err
	}

	var st ioWriteFileState
	callErr := m.caller.call(ctx, sb, supervisorCall{
		Sub:       string(wire.SubWriteFile),
		Streaming: true,
		Send:      func(_ context.Context, w io.Writer) error { return ioWriteFileSend(ctx, &st, w, req, r) },
		Recv:      func(f frame) error { return m.ioWriteFileRecv(ctx, &st, id, f) },
	})
	return m.ioWriteFileResult(ctx, &st, id, callErr)
}

// ioWriteFileSend writes one attempt of the request. A failed header write is
// returned so that a retry starts over. Once the content has been read it
// cannot be replayed, so a later attempt fails instead of dropping data. A
// write failure after the header means the supervisor answered early; it is
// recorded and the response decides.
func ioWriteFileSend(ctx context.Context, st *ioWriteFileState, w io.Writer, req wire.WriteFileRequest, r io.Reader) error {
	if st.consumed {
		return fmt.Errorf("%w: the file content was consumed by an earlier attempt", sandbox.ErrRuntimeUnavailable)
	}
	st.finished, st.writeErr = false, nil

	payload, err := wire.EncodeMessage(req)
	if err != nil {
		return fmt.Errorf("%w: %w", sandbox.ErrInvalidRequest, err)
	}
	if err := wire.WriteFrame(w, wire.Frame{Kind: wire.KindHeader, Payload: payload}); err != nil {
		return err
	}

	buf := make([]byte, min(req.Size, int64(wire.MaxDataPayload)))
	for remaining := req.Size; remaining > 0; {
		if err := ctx.Err(); err != nil {
			st.srcErr = err
			return err
		}
		chunk := buf[:min(remaining, int64(len(buf)))]
		n, err := io.ReadFull(r, chunk)
		if n > 0 {
			st.consumed = true
		}
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				err = fmt.Errorf("%w: the content is shorter than the declared size %d", sandbox.ErrInvalidRequest, req.Size)
			}
			st.srcErr = err
			return err
		}
		remaining -= int64(len(chunk))
		if err := wire.WriteFrame(w, wire.Frame{Kind: wire.KindData, Payload: chunk}); err != nil {
			st.writeErr = err
			return nil
		}
	}

	var extra [1]byte
	switch n, err := io.ReadFull(r, extra[:]); {
	case n > 0:
		st.consumed = true
		st.srcErr = fmt.Errorf("%w: the content is longer than the declared size %d", sandbox.ErrInvalidRequest, req.Size)
		return st.srcErr
	case err != nil && !errors.Is(err, io.EOF):
		st.srcErr = err
		return err
	}
	if err := ctx.Err(); err != nil {
		st.srcErr = err
		return err
	}
	if err := wire.WriteFrame(w, wire.Frame{Kind: wire.KindEnd}); err != nil {
		st.writeErr = err
		return nil
	}
	st.finished = true
	return nil
}

// ioWriteFileRecv checks the response: one header, then the end frame.
func (m *manager) ioWriteFileRecv(ctx context.Context, st *ioWriteFileState, id string, f frame) error {
	fail := func() error {
		st.recvErr = m.ioMalformed(ctx, id, wire.SubWriteFile)
		return st.recvErr
	}
	switch {
	case st.sawEnd:
		return fail()
	case f.Kind == byte(wire.KindEnd):
		if st.resp == nil {
			return fail()
		}
		st.sawEnd = true
		return nil
	case f.Kind != byte(wire.KindHeader) || st.resp != nil:
		return fail()
	}
	var resp wire.WriteFileResponse
	if err := wire.DecodeMessage(f.Payload, &resp); err != nil {
		return fail()
	}
	st.resp = &resp
	return nil
}

func (m *manager) ioWriteFileResult(ctx context.Context, st *ioWriteFileState, id string, callErr error) error {
	switch {
	case st.recvErr != nil:
		return st.recvErr
	case st.resp != nil:
		if err := m.ioCodeErr(ctx, id, wire.SubWriteFile, st.resp.Code); err != nil {
			return err
		}
		if !st.finished {
			return m.ioMalformed(ctx, id, wire.SubWriteFile)
		}
		if !st.sawEnd {
			return ioTruncated(ctx, callErr)
		}
		return nil
	case st.srcErr != nil:
		return st.srcErr
	case callErr != nil:
		return runtimeErr(ctx, callErr)
	case st.writeErr != nil:
		return fmt.Errorf("%w: the supervisor stopped reading: %w", sandbox.ErrRuntimeUnavailable, st.writeErr)
	}
	return ioTruncated(ctx, nil)
}

// ioTruncated classifies a call that ended without a complete response.
func ioTruncated(ctx context.Context, callErr error) error {
	if callErr != nil {
		return runtimeErr(ctx, callErr)
	}
	return fmt.Errorf("%w: the response ended without an end frame", sandbox.ErrRuntimeUnavailable)
}

// RemoveFile removes the file at path in the sandbox. A path that does not
// exist is removed already.
func (m *manager) RemoveFile(ctx context.Context, id, filePath string) (err error) {
	defer func() { m.recordOperation(ctx, "RemoveFile", err) }()

	req := wire.RemoveFileRequest{Path: filePath}
	header, err := ioFilePathErr(filePath, req)
	if err != nil {
		return err
	}
	sb, err := m.ioSandboxTarget(ctx, id)
	if err != nil {
		return err
	}
	if err = ioRemoveMountTarget(sb, filePath); err != nil {
		return err
	}

	var st ioRemoveFileState
	callErr := m.caller.call(ctx, sb, supervisorCall{
		Sub:  string(wire.SubRemoveFile),
		Send: func(_ context.Context, w io.Writer) error { return ioRemoveFileSend(w, header) },
		Recv: func(f frame) error { return m.ioRemoveFileRecv(ctx, &st, id, f) },
	})
	return m.ioRemoveFileResult(ctx, &st, id, callErr)
}

// ioRemoveMountTarget rejects a path that is a declared mount's target once
// cleaned. A path inside a target, or one that reaches a target through a
// symbolic link, is left to the supervisor.
func ioRemoveMountTarget(sb sandboxRow, filePath string) error {
	mounts, err := decodeColumnList[sandbox.Mount](sb.ID, "mounts", sb.Mounts)
	if err != nil {
		return fmt.Errorf("sandbox.manager: reading mounts: %w", err)
	}
	clean := path.Clean(filePath)
	for _, mount := range mounts {
		if path.Clean(mount.Target) == clean {
			return fmt.Errorf("%w: %s is a mount target", sandbox.ErrInvalidRequest, clean)
		}
	}
	return nil
}

// ioRemoveFileState is what one RemoveFile call learns. Recv is the only
// writer.
type ioRemoveFileState struct {
	resp    *wire.RemoveFileResponse
	sawEnd  bool
	recvErr error
}

// ioRemoveFileSend writes the request. A failed header write is returned so
// that a retry starts over; a failed end frame means the supervisor already
// answered, and the response decides. The removal is idempotent, so a repeated
// attempt is harmless.
func ioRemoveFileSend(w io.Writer, header []byte) error {
	if err := wire.WriteFrame(w, wire.Frame{Kind: wire.KindHeader, Payload: header}); err != nil {
		return err
	}
	_ = wire.WriteFrame(w, wire.Frame{Kind: wire.KindEnd})
	return nil
}

// ioRemoveFileRecv checks the response: one header, then the end frame.
func (m *manager) ioRemoveFileRecv(ctx context.Context, st *ioRemoveFileState, id string, f frame) error {
	fail := func() error {
		st.recvErr = m.ioMalformed(ctx, id, wire.SubRemoveFile)
		return st.recvErr
	}
	switch {
	case st.sawEnd:
		return fail()
	case f.Kind == byte(wire.KindEnd):
		if st.resp == nil {
			return fail()
		}
		st.sawEnd = true
		return nil
	case f.Kind != byte(wire.KindHeader) || st.resp != nil:
		return fail()
	}
	var resp wire.RemoveFileResponse
	if err := wire.DecodeMessage(f.Payload, &resp); err != nil {
		return fail()
	}
	st.resp = &resp
	return nil
}

func (m *manager) ioRemoveFileResult(ctx context.Context, st *ioRemoveFileState, id string, callErr error) error {
	switch {
	case st.recvErr != nil:
		return st.recvErr
	case st.resp != nil:
		if err := m.ioCodeErr(ctx, id, wire.SubRemoveFile, st.resp.Code); err != nil {
			return err
		}
		if st.sawEnd {
			return nil
		}
	}
	if callErr != nil {
		return runtimeErr(ctx, callErr)
	}
	return m.ioMalformed(ctx, id, wire.SubRemoveFile)
}

// ReadFile returns the bytes of the file at path in the sandbox. It answers
// only after the supervisor's first frame, so an error about the file comes
// from ReadFile itself. ctx must stay valid until the reader is closed.
func (m *manager) ReadFile(ctx context.Context, id, filePath string) (rc io.ReadCloser, err error) {
	defer func() { m.recordOperation(ctx, "ReadFile", err) }()

	limit := m.tunables.fileLimit(ctx)
	req := wire.ReadFileRequest{Path: filePath, Limit: limit}
	if _, err = ioFilePathErr(filePath, req); err != nil {
		return nil, err
	}
	sb, err := m.ioSandboxTarget(ctx, id)
	if err != nil {
		return nil, err
	}

	stream := ioOpenStream(ctx, m.caller, sb, supervisorCall{
		Sub:       string(wire.SubReadFile),
		Streaming: true,
		Send:      func(_ context.Context, w io.Writer) error { return ioReadFileSend(w, req) },
	})
	size, err := m.ioReadFileFirst(ctx, stream, id)
	if err == nil && size > limit {
		err = fmt.Errorf("%w: the file is %d bytes, over the limit %d", sandbox.ErrInvalidRequest, size, limit)
	}
	if err != nil {
		_ = stream.Close()
		return nil, err
	}
	return &ioFileReader{m: m, ctx: ctx, id: id, stream: stream, limit: limit}, nil
}

// ioReadFileSend writes the request. A failed header write is returned; a
// failed end frame means the supervisor already answered, and the response
// decides.
func ioReadFileSend(w io.Writer, req wire.ReadFileRequest) error {
	payload, err := wire.EncodeMessage(req)
	if err != nil {
		return fmt.Errorf("%w: %w", sandbox.ErrInvalidRequest, err)
	}
	if err := wire.WriteFrame(w, wire.Frame{Kind: wire.KindHeader, Payload: payload}); err != nil {
		return err
	}
	_ = wire.WriteFrame(w, wire.Frame{Kind: wire.KindEnd})
	return nil
}

// ioReadFileFirst reads the response header and returns the file size it
// announces, or the error its code maps to.
func (m *manager) ioReadFileFirst(ctx context.Context, stream *ioStream, id string) (int64, error) {
	f, err := stream.next()
	if errors.Is(err, io.EOF) {
		return 0, m.ioMalformed(ctx, id, wire.SubReadFile)
	}
	if err != nil {
		return 0, err
	}
	var resp wire.ReadFileResponse
	if f.Kind != byte(wire.KindHeader) || wire.DecodeMessage(f.Payload, &resp) != nil {
		return 0, m.ioMalformed(ctx, id, wire.SubReadFile)
	}
	if err := m.ioCodeErr(ctx, id, wire.SubReadFile, resp.Code); err != nil {
		return 0, err
	}
	return resp.Size, nil
}

// ioFileReader hands out the data frames of a read-file response. It counts
// the bytes that actually arrive instead of trusting the supervisor's size.
type ioFileReader struct {
	m      *manager
	ctx    context.Context
	id     string
	stream *ioStream
	limit  int64

	closed atomic.Bool
	got    int64
	buf    []byte
	err    error // sticky
}

func (r *ioFileReader) Read(p []byte) (int, error) {
	if r.closed.Load() {
		return 0, ioStreamClosedError{}
	}
	if len(p) == 0 {
		return 0, nil
	}
	for len(r.buf) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		f, err := r.stream.next()
		switch {
		case err != nil:
			r.err = err
		case f.Kind != byte(wire.KindData):
			r.err = r.m.ioMalformed(r.ctx, r.id, wire.SubReadFile)
		default:
			r.got += int64(len(f.Payload))
			if r.got > r.limit {
				r.err = fmt.Errorf("%w: the file is larger than the limit %d", sandbox.ErrInvalidRequest, r.limit)
				_ = r.stream.Close()
				continue
			}
			r.buf = f.Payload
		}
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

// Close cancels the call and waits for it to end. It is safe to call more
// than once.
func (r *ioFileReader) Close() error {
	r.closed.Store(true)
	return r.stream.Close()
}
