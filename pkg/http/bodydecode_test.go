package http

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	nethttp "net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func gzipBody(t *testing.T, plain []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(plain); err != nil {
		t.Fatalf("writing %d bytes to a gzip writer: %v", len(plain), err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("closing a gzip writer: %v", err)
	}
	return buf.Bytes()
}

func deflateBody(t *testing.T, plain []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zlib.NewWriter(&buf)
	if _, err := w.Write(plain); err != nil {
		t.Fatalf("writing %d bytes to a zlib writer: %v", len(plain), err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("closing a zlib writer: %v", err)
	}
	return buf.Bytes()
}

func decodeSettings(encodings []string, maxDecoded int64) endpointSettings {
	s := testSettings("public")
	s.requestEncodings = encodings
	s.maxDecodedBodyBytes = maxDecoded
	return s
}

func encodedRequest(method, path string, body []byte, encodingHeaders ...string) *nethttp.Request {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	for _, header := range encodingHeaders {
		req.Header.Add("Content-Encoding", header)
	}
	return req
}

func decodeWatcher(errs *[]error) Middleware {
	return Middleware{Name: "watcher", Stage: StageObserve, Handler: func(c *gin.Context) {
		c.Next()
		for _, gerr := range c.Errors {
			*errs = append(*errs, gerr.Err)
		}
	}}
}

func infoRecordsOtherThanAccessLog(records *recordingHandler) []string {
	var out []string
	for _, record := range records.at(slog.LevelInfo) {
		if !strings.HasPrefix(record, "an HTTP request was served") {
			out = append(out, record)
		}
	}
	return out
}

func maxBytesErrorsIn(errs []error) []*nethttp.MaxBytesError {
	var found []*nethttp.MaxBytesError
	for _, err := range errs {
		var tooLarge *nethttp.MaxBytesError
		if errors.As(err, &tooLarge) {
			found = append(found, tooLarge)
		}
	}
	return found
}

// TestDecodeGzipAndDeflateBodiesReachTheHandler pins that a listed coding is decoded, that the
// request's coding and length headers are gone, and that the length is unknown.
func TestDecodeGzipAndDeflateBodiesReachTheHandler(t *testing.T) {
	plain := []byte(`{"name":"the decoded body"}`)
	cases := []struct {
		name      string
		encodings []string
		headers   []string
		encode    func(*testing.T, []byte) []byte
	}{
		{name: "gzip", encodings: []string{"gzip"}, headers: []string{"gzip"}, encode: gzipBody},
		{name: "deflate", encodings: []string{"deflate"}, headers: []string{"deflate"}, encode: deflateBody},
		{name: "x-gzip", encodings: []string{"gzip"}, headers: []string{"x-gzip"}, encode: gzipBody},
		{name: "uppercase gzip", encodings: []string{"gzip"}, headers: []string{"GZIP"}, encode: gzipBody},
		{name: "trimmed uppercase deflate", encodings: []string{"deflate"}, headers: []string{" Deflate "}, encode: deflateBody},
		{name: "identity beside gzip", encodings: []string{"gzip"}, headers: []string{"identity, gzip"}, encode: gzipBody},
		{name: "empty token beside gzip", encodings: []string{"gzip"}, headers: []string{" , gzip , "}, encode: gzipBody},
		{name: "split across header lines", encodings: []string{"gzip"}, headers: []string{"identity", "X-GZIP"}, encode: gzipBody},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logger, _ := newRecordingLogger()
			var ran bool
			var readErr error
			var gotBody []byte
			var gotEncodingHeader string
			var gotEncodingValues []string
			var gotLengthHeader string
			var gotContentLength int64
			handler := mustAssemble(t, decodeSettings(tc.encodings, 1024), logger, logger, func(e Endpoint) {
				e.Route(nethttp.MethodPost, "/things", func(c *gin.Context) {
					ran = true
					gotBody, readErr = io.ReadAll(c.Request.Body)
					gotEncodingHeader = c.Request.Header.Get("Content-Encoding")
					gotEncodingValues = c.Request.Header.Values("Content-Encoding")
					gotLengthHeader = c.Request.Header.Get("Content-Length")
					gotContentLength = c.Request.ContentLength
					c.Status(nethttp.StatusNoContent)
				})
			})
			compressed := tc.encode(t, plain)
			req := encodedRequest(nethttp.MethodPost, "/things", compressed, tc.headers...)
			req.Header.Set("Content-Length", strconv.Itoa(len(compressed)))
			req.ContentLength = int64(len(compressed))
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)

			if recorder.Code != nethttp.StatusNoContent {
				t.Fatalf("the handler was answered %d, want %d", recorder.Code, nethttp.StatusNoContent)
			}
			if !ran {
				t.Fatal("the handler did not run")
			}
			if readErr != nil {
				t.Fatalf("reading the decoded body ended with %v", readErr)
			}
			if !bytes.Equal(gotBody, plain) {
				t.Errorf("the handler read %q, want %q", gotBody, plain)
			}
			if gotEncodingHeader != "" || len(gotEncodingValues) != 0 {
				t.Errorf("the handler saw Content-Encoding values %v, want the header removed", gotEncodingValues)
			}
			if gotLengthHeader != "" {
				t.Errorf("the handler saw a Content-Length header %q, want it removed", gotLengthHeader)
			}
			if gotContentLength != -1 {
				t.Errorf("the handler saw ContentLength %d, want -1", gotContentLength)
			}
		})
	}
}

// TestDecodeIdentityLeavesTheBodyUnchanged pins that a header naming only identity passes through.
func TestDecodeIdentityLeavesTheBodyUnchanged(t *testing.T) {
	plain := []byte("the unchanged body")
	logger, _ := newRecordingLogger()
	var readErr error
	var gotBody []byte
	var gotEncoding string
	var gotContentLength int64
	handler := mustAssemble(t, decodeSettings([]string{"gzip"}, 1024), logger, logger, func(e Endpoint) {
		e.Route(nethttp.MethodPost, "/things", func(c *gin.Context) {
			gotBody, readErr = io.ReadAll(c.Request.Body)
			gotEncoding = c.Request.Header.Get("Content-Encoding")
			gotContentLength = c.Request.ContentLength
			c.Status(nethttp.StatusNoContent)
		})
	})
	req := encodedRequest(nethttp.MethodPost, "/things", plain, "identity")
	req.Header.Set("Content-Length", strconv.Itoa(len(plain)))
	req.ContentLength = int64(len(plain))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	if recorder.Code != nethttp.StatusNoContent {
		t.Fatalf("the handler was answered %d, want %d", recorder.Code, nethttp.StatusNoContent)
	}
	if readErr != nil {
		t.Fatalf("reading the body ended with %v", readErr)
	}
	if !bytes.Equal(gotBody, plain) {
		t.Errorf("the handler read %q, want %q", gotBody, plain)
	}
	if gotEncoding != "identity" {
		t.Errorf("the handler saw Content-Encoding %q, want it unchanged as %q", gotEncoding, "identity")
	}
	if gotContentLength != int64(len(plain)) {
		t.Errorf("the handler saw ContentLength %d, want %d", gotContentLength, len(plain))
	}
}

// TestBodyDecodePassesANilBody pins that a request without a body reaches the handler untouched.
func TestBodyDecodePassesANilBody(t *testing.T) {
	logger, _ := newRecordingLogger()
	var ran bool
	var bodyWasNil bool
	handler := mustAssemble(t, decodeSettings([]string{"gzip"}, 1024), logger, logger, func(e Endpoint) {
		e.Route(nethttp.MethodPost, "/things", func(c *gin.Context) {
			ran = true
			bodyWasNil = c.Request.Body == nil
			c.Status(nethttp.StatusNoContent)
		})
	})
	req := httptest.NewRequest(nethttp.MethodPost, "/things", nil)
	req.Body = nil
	req.Header.Set("Content-Encoding", "gzip")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	if recorder.Code != nethttp.StatusNoContent {
		t.Fatalf("the request was answered %d, want %d", recorder.Code, nethttp.StatusNoContent)
	}
	if !ran || !bodyWasNil {
		t.Errorf("the handler ran=%v and saw a nil body=%v, want both true", ran, bodyWasNil)
	}
}

// TestBodyDecodePassesMidStreamCorruptionThrough pins that a decoder error after the header is
// returned to the reader and records nothing.
func TestBodyDecodePassesMidStreamCorruptionThrough(t *testing.T) {
	plain := []byte(strings.Repeat("x", 256))
	compressed := gzipBody(t, plain)
	compressed[len(compressed)-1] ^= 0xff
	logger, records := newRecordingLogger()
	var ran bool
	var readErr error
	var errsAfter []error
	handler := mustAssemble(t, decodeSettings([]string{"gzip"}, 1024), logger, logger, func(e Endpoint) {
		e.Use(decodeWatcher(&errsAfter))
		e.Route(nethttp.MethodPost, "/things", func(c *gin.Context) {
			ran = true
			_, readErr = io.ReadAll(c.Request.Body)
			c.Status(nethttp.StatusNoContent)
		})
	})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, encodedRequest(nethttp.MethodPost, "/things", compressed, "gzip"))

	if !ran {
		t.Fatal("the handler did not run")
	}
	if readErr == nil {
		t.Fatal("reading a corrupted gzip stream ended without an error")
	}
	if isMaxBytesError(readErr) {
		t.Errorf("the corrupted stream ended with %v, which is a MaxBytesError", readErr)
	}
	if len(errsAfter) != 0 {
		t.Errorf("the gin context recorded errors %v for a mid-stream corruption, want none", errsAfter)
	}
	if warns := records.at(slog.LevelWarn); len(warns) != 0 {
		t.Errorf("the layer logged %v for a mid-stream corruption, want no log line", warns)
	}
}

// TestDecodeRefusesUnlistedAndStackedEncodingsAs415 pins that an unlisted or stacked coding is
// refused with the endpoint's encodings in Accept-Encoding, before the handler runs.
func TestDecodeRefusesUnlistedAndStackedEncodingsAs415(t *testing.T) {
	plain := []byte("the request body")
	cases := []struct {
		name    string
		headers []string
		body    []byte
	}{
		{name: "an unlisted coding", headers: []string{"br"}, body: plain},
		{name: "a stacked coding", headers: []string{"gzip, gzip"}, body: gzipBody(t, plain)},
		{name: "a coding across two header lines", headers: []string{"gzip", "deflate"}, body: gzipBody(t, plain)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logger, records := newRecordingLogger()
			var ran bool
			var errsAfter []error
			handler := mustAssemble(t, decodeSettings([]string{"gzip", "deflate"}, 1024), logger, logger, func(e Endpoint) {
				e.Use(decodeWatcher(&errsAfter))
				e.Route(nethttp.MethodPost, "/things", func(c *gin.Context) {
					ran = true
					c.Status(nethttp.StatusNoContent)
				})
			})
			infoBefore := len(infoRecordsOtherThanAccessLog(records))
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, encodedRequest(nethttp.MethodPost, "/things", tc.body, tc.headers...))

			if recorder.Code != nethttp.StatusUnsupportedMediaType {
				t.Fatalf("the request was answered %d, want %d", recorder.Code, nethttp.StatusUnsupportedMediaType)
			}
			if got := recorder.Header().Get("Accept-Encoding"); got != "gzip, deflate" {
				t.Errorf("Accept-Encoding is %q, want %q in configuration order", got, "gzip, deflate")
			}
			if ran {
				t.Error("the handler ran for a refused encoding")
			}
			if title, _ := problemBodyOf(t, recorder)["title"].(string); title != nethttp.StatusText(nethttp.StatusUnsupportedMediaType) {
				t.Errorf("the problem title is %q, want the standard text %q", title, nethttp.StatusText(nethttp.StatusUnsupportedMediaType))
			}
			if len(errsAfter) != 0 {
				t.Errorf("the gin context recorded errors %v, want none", errsAfter)
			}
			if warns := records.at(slog.LevelWarn); len(warns) != 0 {
				t.Errorf("the refusal wrote warn records %v, want none", warns)
			}
			if errs := records.at(slog.LevelError); len(errs) != 0 {
				t.Errorf("the refusal wrote error records %v, want none", errs)
			}
			if got := len(infoRecordsOtherThanAccessLog(records)); got != infoBefore {
				t.Errorf("the request wrote %d info records other than the access log, want %d", got, infoBefore)
			}
		})
	}
}

// TestDecodeRefusal415CarriesNoCause pins that the 415 Problem has no cause and keeps the
// Accept-Encoding header on the response.
func TestDecodeRefusal415CarriesNoCause(t *testing.T) {
	logger, _ := newRecordingLogger()
	responder := &recordingResponder{}
	var errsAfter []error
	handler, err := assembleEndpointWith(t, decodeSettings([]string{"gzip"}, 1024), logger, logger, responder, nil,
		func(e Endpoint) {
			e.Use(decodeWatcher(&errsAfter))
			e.Route(nethttp.MethodPost, "/things", filler)
		})
	if err != nil {
		t.Fatalf("assembling endpoint: %v", err)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, encodedRequest(nethttp.MethodPost, "/things", []byte("payload"), "br"))

	problem := responder.problem(t, 0)
	if problem.Status != nethttp.StatusUnsupportedMediaType {
		t.Errorf("the problem status is %d, want %d", problem.Status, nethttp.StatusUnsupportedMediaType)
	}
	if problem.Cause != nil {
		t.Errorf("the problem cause is %v, want nil", problem.Cause)
	}
	if got := responder.headerSeen(t, 0).Get("Accept-Encoding"); got != "gzip" {
		t.Errorf("Accept-Encoding seen by the responder is %q, want %q", got, "gzip")
	}
	if len(errsAfter) != 0 {
		t.Errorf("the gin context recorded errors %v, want none", errsAfter)
	}
}

// TestDecodeRefusesUnreadableEncodingHeadersAs400 pins that a corrupt header and an empty gzip
// body answer 400 with the decoder error recorded and no log line.
func TestDecodeRefusesUnreadableEncodingHeadersAs400(t *testing.T) {
	cases := []struct {
		name string
		body []byte
	}{
		{name: "a corrupt header", body: []byte("this is not a gzip stream")},
		{name: "an empty gzip body", body: []byte{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logger, records := newRecordingLogger()
			responder := &recordingResponder{}
			var ran bool
			var errsAfter []error
			handler, err := assembleEndpointWith(t, decodeSettings([]string{"gzip"}, 1024), logger, logger, responder, nil,
				func(e Endpoint) {
					e.Use(decodeWatcher(&errsAfter))
					e.Route(nethttp.MethodPost, "/things", func(c *gin.Context) {
						ran = true
						c.Status(nethttp.StatusNoContent)
					})
				})
			if err != nil {
				t.Fatalf("assembling endpoint: %v", err)
			}
			infoBefore := len(infoRecordsOtherThanAccessLog(records))
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, encodedRequest(nethttp.MethodPost, "/things", tc.body, "gzip"))

			if recorder.Code != nethttp.StatusBadRequest {
				t.Fatalf("the request was answered %d, want %d", recorder.Code, nethttp.StatusBadRequest)
			}
			if ran {
				t.Error("the handler ran for an unreadable encoded body")
			}
			problem := responder.problem(t, 0)
			if problem.Status != nethttp.StatusBadRequest {
				t.Errorf("the problem status is %d, want %d", problem.Status, nethttp.StatusBadRequest)
			}
			if problem.Title != nethttp.StatusText(nethttp.StatusBadRequest) {
				t.Errorf("the problem title is %q, want %q", problem.Title, nethttp.StatusText(nethttp.StatusBadRequest))
			}
			if problem.Cause == nil {
				t.Fatal("the problem has no cause, want the decoder error")
			}
			if len(errsAfter) != 1 {
				t.Fatalf("the gin context recorded errors %v, want exactly the decoder error", errsAfter)
			}
			if !errors.Is(errsAfter[0], problem.Cause) {
				t.Errorf("the recorded error %v differs from the problem cause %v", errsAfter[0], problem.Cause)
			}
			if warns := records.at(slog.LevelWarn); len(warns) != 0 {
				t.Errorf("the refusal wrote warn records %v, want none", warns)
			}
			if errs := records.at(slog.LevelError); len(errs) != 0 {
				t.Errorf("the refusal wrote error records %v, want none", errs)
			}
			if got := len(infoRecordsOtherThanAccessLog(records)); got != infoBefore {
				t.Errorf("the request wrote %d info records other than the access log, want %d", got, infoBefore)
			}
		})
	}
}

// TestDecodeBodyLimitBindsAs413AndRecordsOnce pins the decoded-size bound: BindJSON answers 413,
// and reading again records the MaxBytesError and the warn line only once.
func TestDecodeBodyLimitBindsAs413AndRecordsOnce(t *testing.T) {
	plain := []byte(`{"name":"` + strings.Repeat("x", 4096) + `"}`)
	compressed := gzipBody(t, plain)
	logger, records := newRecordingLogger()
	s := decodeSettings([]string{"gzip"}, 128)
	var bound bool
	var secondErr error
	var errsAfter []error
	handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
		e.Use(decodeWatcher(&errsAfter))
		e.Route(nethttp.MethodPost, "/things", func(c *gin.Context) {
			var dst struct {
				Name string `json:"name"`
			}
			bound = BindJSON(c, &dst)
			_, secondErr = io.ReadAll(c.Request.Body)
		})
	})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, encodedRequest(nethttp.MethodPost, "/things", compressed, "gzip"))

	if bound {
		t.Error("BindJSON reported success for a body over the decoded limit")
	}
	if recorder.Code != nethttp.StatusRequestEntityTooLarge {
		t.Errorf("the request was answered %d, want %d", recorder.Code, nethttp.StatusRequestEntityTooLarge)
	}
	if !isMaxBytesError(secondErr) {
		t.Errorf("reading the body again ended with %v, want a *http.MaxBytesError", secondErr)
	}
	found := maxBytesErrorsIn(errsAfter)
	if len(found) != 1 {
		t.Fatalf("the gin context recorded %d MaxBytesErrors, want one: %v", len(found), errsAfter)
	}
	if found[0].Limit != s.maxDecodedBodyBytes {
		t.Errorf("the recorded MaxBytesError has limit %d, want %d", found[0].Limit, s.maxDecodedBodyBytes)
	}
	if len(errsAfter) != 1 {
		t.Errorf("the gin context recorded %d errors, want only the MaxBytesError: %v", len(errsAfter), errsAfter)
	}
	warns := records.at(slog.LevelWarn)
	if len(warns) != 1 {
		t.Fatalf("the over-limit read wrote %d warn records, want one: %v", len(warns), warns)
	}
	if !strings.Contains(warns[0], "a decoded request body reached the endpoint's decoded limit while being read") {
		t.Errorf("the warn record is %q, want the decoded body limit message", warns[0])
	}
	if !strings.Contains(warns[0], "limit=128") {
		t.Errorf("the warn record %q carries no limit=128 attribute", warns[0])
	}
}

// TestBodyLimitStillRefusesDeclaredOversizedBodyBeforeDecode pins that a declared Content-Length
// over max-body-bytes is refused by the body limit before the decoding layer runs.
func TestBodyLimitStillRefusesDeclaredOversizedBodyBeforeDecode(t *testing.T) {
	compressed := gzipBody(t, []byte(strings.Repeat("x", 4096)))
	s := testSettings("public")
	s.maxBodyBytes = 16
	s.requestEncodings = []string{"gzip"}
	s.maxDecodedBodyBytes = 1024
	if len(compressed) <= int(s.maxBodyBytes) {
		t.Fatalf("the compressed body is %d bytes, not over the %d-byte raw limit", len(compressed), s.maxBodyBytes)
	}
	logger, records := newRecordingLogger()
	responder := &recordingResponder{}
	var ran bool
	var errsAfter []error
	handler, err := assembleEndpointWith(t, s, logger, logger, responder, nil, func(e Endpoint) {
		e.Use(decodeWatcher(&errsAfter))
		e.Route(nethttp.MethodPost, "/things", func(c *gin.Context) {
			ran = true
			c.Status(nethttp.StatusNoContent)
		})
	})
	if err != nil {
		t.Fatalf("assembling endpoint: %v", err)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, encodedRequest(nethttp.MethodPost, "/things", compressed, "gzip"))

	if recorder.Code != nethttp.StatusRequestEntityTooLarge {
		t.Fatalf("the request was answered %d, want %d", recorder.Code, nethttp.StatusRequestEntityTooLarge)
	}
	if ran {
		t.Error("the handler ran for an oversized declared body")
	}
	problem := responder.problem(t, 0)
	if problem.Status != nethttp.StatusRequestEntityTooLarge {
		t.Errorf("the problem status is %d, want %d", problem.Status, nethttp.StatusRequestEntityTooLarge)
	}
	if problem.Title != nethttp.StatusText(nethttp.StatusRequestEntityTooLarge) {
		t.Errorf("the problem title is %q, want %q", problem.Title, nethttp.StatusText(nethttp.StatusRequestEntityTooLarge))
	}
	var tooLarge *nethttp.MaxBytesError
	if !errors.As(problem.Cause, &tooLarge) || tooLarge.Limit != s.maxBodyBytes {
		t.Fatalf("the problem cause is %v, want a *http.MaxBytesError with limit %d", problem.Cause, s.maxBodyBytes)
	}
	found := maxBytesErrorsIn(errsAfter)
	if len(found) != 1 || found[0].Limit != s.maxBodyBytes {
		t.Errorf("the gin context recorded MaxBytesErrors %v, want one with limit %d", found, s.maxBodyBytes)
	}
	warns := records.at(slog.LevelWarn)
	if len(warns) != 1 {
		t.Fatalf("the refusal wrote %d warn records, want one: %v", len(warns), warns)
	}
	if !strings.Contains(warns[0], "a request body over the endpoint's limit was refused") {
		t.Errorf("the warn record is %q, want the body limit's refusal message", warns[0])
	}
	if strings.Contains(warns[0], "decoded") {
		t.Errorf("the warn record %q came from the decoding layer, which should not have run", warns[0])
	}
}

// TestDecodeHeaderReadTrippingRawBodyLimitAnswers413 pins that a decoder header read that trips
// the raw limit answers 413 with the body-limit MaxBytesError and adds no record or log.
func TestDecodeHeaderReadTrippingRawBodyLimitAnswers413(t *testing.T) {
	compressed := gzipBody(t, []byte(strings.Repeat("x", 4096)))
	s := testSettings("public")
	s.maxBodyBytes = 8
	s.requestEncodings = []string{"gzip"}
	s.maxDecodedBodyBytes = 1024
	if len(compressed) <= int(s.maxBodyBytes) {
		t.Fatalf("the compressed body is %d bytes, not over the %d-byte raw limit", len(compressed), s.maxBodyBytes)
	}
	logger, records := newRecordingLogger()
	responder := &recordingResponder{}
	var ran bool
	var errsAfter []error
	handler, err := assembleEndpointWith(t, s, logger, logger, responder, nil, func(e Endpoint) {
		e.Use(decodeWatcher(&errsAfter))
		e.Route(nethttp.MethodPost, "/things", func(c *gin.Context) {
			ran = true
			c.Status(nethttp.StatusNoContent)
		})
	})
	if err != nil {
		t.Fatalf("assembling endpoint: %v", err)
	}
	req := httptest.NewRequest(nethttp.MethodPost, "/things", io.NopCloser(bytes.NewReader(compressed)))
	req.Header.Set("Content-Encoding", "gzip")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	if recorder.Code != nethttp.StatusRequestEntityTooLarge {
		t.Fatalf("the request was answered %d, want %d", recorder.Code, nethttp.StatusRequestEntityTooLarge)
	}
	if ran {
		t.Error("the handler ran for a body whose raw bytes exceeded the limit")
	}
	problem := responder.problem(t, 0)
	if problem.Status != nethttp.StatusRequestEntityTooLarge {
		t.Errorf("the problem status is %d, want %d", problem.Status, nethttp.StatusRequestEntityTooLarge)
	}
	if problem.Title != nethttp.StatusText(nethttp.StatusRequestEntityTooLarge) {
		t.Errorf("the problem title is %q, want %q", problem.Title, nethttp.StatusText(nethttp.StatusRequestEntityTooLarge))
	}
	var tooLarge *nethttp.MaxBytesError
	if !errors.As(problem.Cause, &tooLarge) || tooLarge.Limit != s.maxBodyBytes {
		t.Fatalf("the problem cause is %v, want a *http.MaxBytesError with limit %d", problem.Cause, s.maxBodyBytes)
	}
	found := maxBytesErrorsIn(errsAfter)
	if len(found) != 1 || found[0].Limit != s.maxBodyBytes || len(errsAfter) != 1 {
		t.Errorf("the gin context recorded errors %v, want one MaxBytesError with limit %d", errsAfter, s.maxBodyBytes)
	}
	warns := records.at(slog.LevelWarn)
	if len(warns) != 1 {
		t.Fatalf("the raw-limit read wrote %d warn records, want one: %v", len(warns), warns)
	}
	if !strings.Contains(warns[0], "a request body reached the endpoint's limit while being read") {
		t.Errorf("the warn record is %q, want the body limit's read message", warns[0])
	}
	if strings.Contains(warns[0], "decoded") {
		t.Errorf("the warn record %q came from the decoding layer, want only the body limit's", warns[0])
	}
}

// TestDecodeRawLimitMidStreamRecordedOnceByBodyLimit pins that a raw byte limit tripped after the
// coding header was read is recorded once by the body limit, without a decoded-limit record or
// log line.
func TestDecodeRawLimitMidStreamRecordedOnceByBodyLimit(t *testing.T) {
	plain := make([]byte, 8192)
	if _, err := rand.Read(plain); err != nil {
		t.Fatalf("filling the random body: %v", err)
	}
	compressed := gzipBody(t, plain)
	s := decodeSettings([]string{"gzip"}, 1<<20)
	s.maxBodyBytes = 64
	if len(compressed) <= int(s.maxBodyBytes) {
		t.Fatalf("the compressed body is %d bytes, not over the %d-byte raw limit", len(compressed), s.maxBodyBytes)
	}
	logger, records := newRecordingLogger()
	var readErr error
	var errsAfter []error
	handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
		e.Use(decodeWatcher(&errsAfter))
		e.Route(nethttp.MethodPost, "/things", func(c *gin.Context) {
			_, readErr = io.ReadAll(c.Request.Body)
			c.Status(nethttp.StatusNoContent)
		})
	})
	req := httptest.NewRequest(nethttp.MethodPost, "/things", io.NopCloser(bytes.NewReader(compressed)))
	req.ContentLength = -1
	req.Header.Set("Content-Encoding", "gzip")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	if !isMaxBytesError(readErr) {
		t.Errorf("reading the body ended with %v, want a *http.MaxBytesError", readErr)
	}
	found := maxBytesErrorsIn(errsAfter)
	if len(found) != 1 || found[0].Limit != s.maxBodyBytes || len(errsAfter) != 1 {
		t.Errorf("the gin context recorded errors %v, want one MaxBytesError with limit %d",
			errsAfter, s.maxBodyBytes)
	}
	warns := records.at(slog.LevelWarn)
	if len(warns) != 1 {
		t.Fatalf("the raw-limit read wrote %d warn records, want only the body limit's: %v", len(warns), warns)
	}
	if !strings.Contains(warns[0], "a request body reached the endpoint's limit while being read") {
		t.Errorf("the warn record is %q, want the body limit's read message", warns[0])
	}
	if strings.Contains(warns[0], "decoded") {
		t.Errorf("the raw-limit trip was logged as a decoded-limit trip: %s", warns[0])
	}
	if !strings.Contains(warns[0], "limit=64") {
		t.Errorf("the warn record %q carries no limit=64 attribute", warns[0])
	}
}

// TestBindJSONDrainLimitRecordedOnce pins that a bound met while BindJSON drains a decoded body
// after the JSON value is recorded once in c.Errors and logged once by the layer whose limit was
// hit — the raw body limit or the decoded limit — and not recorded again by the drain.
func TestBindJSONDrainLimitRecordedOnce(t *testing.T) {
	first := gzipBody(t, []byte(`{"name":"a"}`))
	noise := make([]byte, 8192)
	if _, err := rand.Read(noise); err != nil {
		t.Fatalf("filling the random body: %v", err)
	}
	body := append(append([]byte(nil), first...), gzipBody(t, noise)...)
	rawLimit := int64(len(first) + 40)
	const decodedLimit int64 = 1024
	cases := []struct {
		name       string
		maxBody    int64
		maxDecoded int64
		wantLimit  int64
		wantWarn   string
	}{
		{
			name:       "raw limit",
			maxBody:    rawLimit,
			maxDecoded: 1 << 20,
			wantLimit:  rawLimit,
			wantWarn:   "a request body reached the endpoint's limit while being read",
		},
		{
			name:       "decoded limit",
			maxBody:    1 << 20,
			maxDecoded: decodedLimit,
			wantLimit:  decodedLimit,
			wantWarn:   "a decoded request body reached the endpoint's decoded limit while being read",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := decodeSettings([]string{"gzip"}, tc.maxDecoded)
			s.maxBodyBytes = tc.maxBody
			logger, records := newRecordingLogger()
			var bound bool
			var errsAfter []error
			handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
				e.Use(decodeWatcher(&errsAfter))
				e.Route(nethttp.MethodPost, "/things", func(c *gin.Context) {
					var dst struct {
						Name string `json:"name"`
					}
					bound = BindJSON(c, &dst)
					if bound {
						c.Status(nethttp.StatusNoContent)
					}
				})
			})
			req := httptest.NewRequest(nethttp.MethodPost, "/things", io.NopCloser(bytes.NewReader(body)))
			req.ContentLength = -1
			req.Header.Set("Content-Encoding", "gzip")
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)

			if bound {
				t.Error("BindJSON reported success for a decoded body over a limit")
			}
			if recorder.Code != nethttp.StatusRequestEntityTooLarge {
				t.Errorf("the request was answered %d, want %d", recorder.Code, nethttp.StatusRequestEntityTooLarge)
			}
			found := maxBytesErrorsIn(errsAfter)
			if len(errsAfter) != 1 || len(found) != 1 || found[0].Limit != tc.wantLimit {
				t.Errorf("the gin context recorded errors %v, want one MaxBytesError with limit %d",
					errsAfter, tc.wantLimit)
			}
			warns := records.at(slog.LevelWarn)
			if len(warns) != 1 {
				t.Fatalf("the request wrote %d warn records, want one for the %s: %v", len(warns), tc.name, warns)
			}
			if !strings.Contains(warns[0], tc.wantWarn) {
				t.Errorf("the warn record is %q, want the %s message %q", warns[0], tc.name, tc.wantWarn)
			}
		})
	}
}

// TestBindJSONRefusesCorruptGzipTrailer pins that BindJSON reads a decoded body to EOF, so a bad
// CRC, a bad length or a truncated trailer is refused as 400 and the read error is recorded.
func TestBindJSONRefusesCorruptGzipTrailer(t *testing.T) {
	body := gzipBody(t, []byte(`{"name":"abc"}`))
	wrongCRC := append([]byte(nil), body...)
	wrongCRC[len(wrongCRC)-8] ^= 0xff
	wrongISIZE := append([]byte(nil), body...)
	wrongISIZE[len(wrongISIZE)-1] ^= 0xff
	truncated := body[:len(body)-8]
	for _, tc := range []struct {
		name string
		body []byte
	}{
		{name: "wrong CRC32", body: wrongCRC},
		{name: "wrong ISIZE", body: wrongISIZE},
		{name: "truncated trailer", body: truncated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logger, _ := newRecordingLogger()
			var bound bool
			var errsAfter []error
			handler := mustAssemble(t, decodeSettings([]string{"gzip"}, 1024), logger, logger, func(e Endpoint) {
				e.Use(decodeWatcher(&errsAfter))
				e.Route(nethttp.MethodPost, "/things", func(c *gin.Context) {
					var dst struct {
						Name string `json:"name"`
					}
					bound = BindJSON(c, &dst)
					if bound {
						c.Status(nethttp.StatusNoContent)
					}
				})
			})
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, encodedRequest(nethttp.MethodPost, "/things", tc.body, "gzip"))

			if bound {
				t.Error("BindJSON accepted a gzip body whose trailer is invalid")
			}
			if recorder.Code != nethttp.StatusBadRequest {
				t.Errorf("the request was answered %d, want %d", recorder.Code, nethttp.StatusBadRequest)
			}
			if len(errsAfter) != 1 {
				t.Errorf("the gin context recorded errors %v, want the trailer read error once", errsAfter)
			}
		})
	}
}

// trackingBody is a request body whose Close is observable.
type trackingBody struct {
	io.Reader
	closed bool
}

func (b *trackingBody) Close() error {
	b.closed = true
	return nil
}

// TestBodyDecodeCloseClosesTheOriginalRequestBody pins that closing the body the decoding layer
// installed closes the original request body.
func TestBodyDecodeCloseClosesTheOriginalRequestBody(t *testing.T) {
	plain := []byte(`{"name":"the decoded body"}`)
	compressed := gzipBody(t, plain)
	original := &trackingBody{Reader: bytes.NewReader(compressed)}
	logger, _ := newRecordingLogger()
	var ran bool
	var closeErr error
	handler := mustAssemble(t, decodeSettings([]string{"gzip"}, 1024), logger, logger, func(e Endpoint) {
		e.Route(nethttp.MethodPost, "/things", func(c *gin.Context) {
			ran = true
			closeErr = c.Request.Body.Close()
			c.Status(nethttp.StatusNoContent)
		})
	})
	req := httptest.NewRequest(nethttp.MethodPost, "/things", nil)
	req.Body = original
	req.ContentLength = -1
	req.Header.Set("Content-Encoding", "gzip")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	if recorder.Code != nethttp.StatusNoContent {
		t.Fatalf("the request was answered %d, want %d", recorder.Code, nethttp.StatusNoContent)
	}
	if !ran {
		t.Fatal("the handler did not run")
	}
	if closeErr != nil {
		t.Errorf("closing the decoded body returned %v, want nil", closeErr)
	}
	if !original.closed {
		t.Error("closing the decoded body did not close the original request body")
	}
}

// TestDecodeIsNotInstalledOnAnEndpointWithoutEncodings pins that an encoded body reaches the
// handler unchanged on an endpoint that lists no encodings and the chain has no decoding layer.
func TestDecodeIsNotInstalledOnAnEndpointWithoutEncodings(t *testing.T) {
	plain := []byte(`{"name":"the decoded body"}`)
	compressed := gzipBody(t, plain)
	logger, records := newRecordingLogger()
	var readErr error
	var gotBody []byte
	var gotEncoding string
	var gotContentLength int64
	handler := mustAssemble(t, testSettings("public"), logger, logger, func(e Endpoint) {
		e.Route(nethttp.MethodPost, "/things", func(c *gin.Context) {
			gotBody, readErr = io.ReadAll(c.Request.Body)
			gotEncoding = c.Request.Header.Get("Content-Encoding")
			gotContentLength = c.Request.ContentLength
			c.Status(nethttp.StatusNoContent)
		})
	})
	req := encodedRequest(nethttp.MethodPost, "/things", compressed, "gzip")
	req.Header.Set("Content-Length", strconv.Itoa(len(compressed)))
	req.ContentLength = int64(len(compressed))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	if recorder.Code != nethttp.StatusNoContent {
		t.Fatalf("the handler was answered %d, want %d", recorder.Code, nethttp.StatusNoContent)
	}
	if readErr != nil {
		t.Fatalf("reading the body ended with %v", readErr)
	}
	if !bytes.Equal(gotBody, compressed) {
		t.Errorf("the handler read %d bytes, want the %d compressed bytes unchanged", len(gotBody), len(compressed))
	}
	if gotEncoding != "gzip" {
		t.Errorf("the handler saw Content-Encoding %q, want it unchanged as %q", gotEncoding, "gzip")
	}
	if gotContentLength != int64(len(compressed)) {
		t.Errorf("the handler saw ContentLength %d, want %d", gotContentLength, len(compressed))
	}
	chain := strings.Join(records.at(slog.LevelInfo), "\n")
	if strings.Contains(chain, "http:body-decode") {
		t.Errorf("the chain line %q lists http:body-decode on an endpoint that lists no encodings", chain)
	}
}

type closeRecorder struct{ closed bool }

func (c *closeRecorder) Close() error {
	c.closed = true
	return nil
}

// TestDecodedBodyCloseClosesDecoderAndOriginal pins that closing the decoded body closes both
// the decoder and the original request body.
func TestDecodedBodyCloseClosesDecoderAndOriginal(t *testing.T) {
	decoder := &closeRecorder{}
	original := &closeRecorder{}
	body := &decodedBody{
		ReadCloser: io.NopCloser(strings.NewReader("")),
		decoder:    decoder,
		original:   original,
	}
	if err := body.Close(); err != nil {
		t.Fatalf("closing the decoded body: %v", err)
	}
	if !decoder.closed {
		t.Error("closing the decoded body did not close the decoder")
	}
	if !original.closed {
		t.Error("closing the decoded body did not close the original body")
	}
}

// TestBodyDecodeRunsBetweenGuardAndIdentify pins that a guard-stage layer sees the encoded
// request and an identify-stage layer reads the decoded body.
func TestBodyDecodeRunsBetweenGuardAndIdentify(t *testing.T) {
	plain := []byte(`{"name":"decoded inside identify"}`)
	compressed := gzipBody(t, plain)
	logger, _ := newRecordingLogger()
	var guardEncoding string
	var guardLength int64
	var identifyErr error
	var identifyBody []byte
	var identifyEncoding string
	var identifyLength int64
	handler := mustAssemble(t, decodeSettings([]string{"gzip"}, 1024), logger, logger, func(e Endpoint) {
		e.Use(Middleware{Name: "guard-layer", Stage: StageGuard, Handler: func(c *gin.Context) {
			guardEncoding = c.Request.Header.Get("Content-Encoding")
			guardLength = c.Request.ContentLength
			c.Next()
		}})
		e.Use(Middleware{Name: "identify-layer", Stage: StageIdentify, Handler: func(c *gin.Context) {
			identifyBody, identifyErr = io.ReadAll(c.Request.Body)
			identifyEncoding = c.Request.Header.Get("Content-Encoding")
			identifyLength = c.Request.ContentLength
			c.Next()
		}})
		e.Route(nethttp.MethodPost, "/things", filler)
	})
	req := encodedRequest(nethttp.MethodPost, "/things", compressed, "gzip")
	req.ContentLength = int64(len(compressed))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	if recorder.Code != nethttp.StatusNoContent {
		t.Fatalf("the request was answered %d, want %d", recorder.Code, nethttp.StatusNoContent)
	}
	if guardEncoding != "gzip" || guardLength != int64(len(compressed)) {
		t.Errorf("the guard layer saw Content-Encoding %q and ContentLength %d, want %q and %d",
			guardEncoding, guardLength, "gzip", len(compressed))
	}
	if identifyErr != nil {
		t.Fatalf("the identify layer reading the body ended with %v", identifyErr)
	}
	if !bytes.Equal(identifyBody, plain) {
		t.Errorf("the identify layer read %q, want the decoded %q", identifyBody, plain)
	}
	if identifyEncoding != "" || identifyLength != -1 {
		t.Errorf("the identify layer saw Content-Encoding %q and ContentLength %d, want them removed and -1",
			identifyEncoding, identifyLength)
	}
}
