package http

import (
	"bytes"
	"context"
	"encoding/json"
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

func countMaxBytesErrors(errs []error) int {
	count := 0
	for _, err := range errs {
		if isMaxBytesError(err) {
			count++
		}
	}
	return count
}

func chunkedBody(content string) io.ReadCloser {
	return io.NopCloser(strings.NewReader(content))
}

// TestAnOverLimitChunkedBodyIsAnswered413RegardlessOfHandler checks that a body
// read crossing the endpoint's limit is answered 413 by the body-limit layer
// whether the handler binds it and answers 400 itself or binds it through this
// module's BindJSON.
func TestAnOverLimitChunkedBodyIsAnswered413RegardlessOfHandler(t *testing.T) {
	t.Run("gin binding and a handler's own 400", func(t *testing.T) {
		logger, records := newRecordingLogger()
		s := testSettings("public")
		s.maxBodyBytes = 16
		localizer := refusalCatalog()

		var bindErr error
		var errsAfter []error
		handler, err := assembleEndpointWith(t, s, logger, logger, nil, localizer, func(e Endpoint) {
			e.Use(acceptLanguageLayer())
			e.Use(Middleware{Name: "watcher", Stage: StageObserve, Handler: func(c *gin.Context) {
				c.Next()
				for _, gerr := range c.Errors {
					errsAfter = append(errsAfter, gerr.Err)
				}
			}})
			e.Route("POST", "/things", func(c *gin.Context) {
				var dst struct {
					Name string `json:"name"`
				}
				bindErr = c.ShouldBindJSON(&dst)
				if bindErr != nil {
					c.JSON(nethttp.StatusBadRequest, gin.H{"error": "bad request"})
				}
			})
		})
		if err != nil {
			t.Fatalf("assembling the endpoint: %v", err)
		}

		request := httptest.NewRequest(nethttp.MethodPost, "/things",
			chunkedBody(`{"name":"`+strings.Repeat("x", 64)+`"}`))
		request.Header.Set("Accept-Language", "zh-CN")
		if request.ContentLength > s.maxBodyBytes {
			t.Fatalf("the request declares %d bytes, so this case would exercise the declared-length "+
				"step instead of the read crossing the limit", request.ContentLength)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)

		if recorder.Code != nethttp.StatusRequestEntityTooLarge {
			t.Fatalf("the response is %d, want %d: %s", recorder.Code,
				nethttp.StatusRequestEntityTooLarge, recorder.Body.String())
		}
		if got := recorder.Header().Get("Content-Type"); got != problemMediaType {
			t.Errorf("the response media type is %q, want %q", got, problemMediaType)
		}
		body := problemBodyOf(t, recorder)
		if got := body["status"]; got != float64(nethttp.StatusRequestEntityTooLarge) {
			t.Errorf("the problem document reports status %v, want %d", got,
				nethttp.StatusRequestEntityTooLarge)
		}
		wantTitle := localizer.index[localeZH][refusalKey(nethttp.StatusRequestEntityTooLarge)]
		if got := body["title"]; got != wantTitle {
			t.Errorf("the problem title is %v, want the localized %q", got, wantTitle)
		}
		var tooLarge *nethttp.MaxBytesError
		if !errors.As(bindErr, &tooLarge) || tooLarge.Limit != s.maxBodyBytes {
			t.Errorf("the binding failed with %v, want an *http.MaxBytesError carrying limit %d",
				bindErr, s.maxBodyBytes)
		}
		if count := countMaxBytesErrors(errsAfter); count != 1 {
			t.Errorf("the gin context carries %d MaxBytesErrors, want exactly one: %v",
				count, errsAfter)
		}
		if written := records.at(slog.LevelWarn); len(written) != 1 {
			t.Errorf("the body limit wrote %d warning records, want one: %v", len(written), written)
		}
	})

	t.Run("this module's BindJSON gets the layer's localized title", func(t *testing.T) {
		logger, _ := newRecordingLogger()
		s := testSettings("public")
		s.maxBodyBytes = 16
		localizer := refusalCatalog()

		handler, err := assembleEndpointWith(t, s, logger, logger, nil, localizer, func(e Endpoint) {
			e.Use(acceptLanguageLayer())
			e.Route("POST", "/things", func(c *gin.Context) {
				var dst struct {
					Name string `json:"name"`
				}
				BindJSON(c, &dst)
			})
		})
		if err != nil {
			t.Fatalf("assembling the endpoint: %v", err)
		}

		request := httptest.NewRequest(nethttp.MethodPost, "/things",
			chunkedBody(`{"name":"`+strings.Repeat("x", 64)+`"}`))
		request.Header.Set("Accept-Language", "zh-CN")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)

		if recorder.Code != nethttp.StatusRequestEntityTooLarge {
			t.Fatalf("the response is %d, want %d: %s", recorder.Code,
				nethttp.StatusRequestEntityTooLarge, recorder.Body.String())
		}
		wantTitle := localizer.index[localeZH][refusalKey(nethttp.StatusRequestEntityTooLarge)]
		if got := problemBodyOf(t, recorder)["title"]; got != wantTitle {
			t.Errorf("the problem title is %v, want the layer's localized %q", got, wantTitle)
		}
	})
}

// TestAnOverTheLimitBodyReadIsAnswered413AndDiscardsLaterWrites checks that the layer
// answers 413 with the headers present when the request reached the layer and
// drops the handler's header changes, status and body, and that a delivered
// responder receives the crossing's cause.
func TestAnOverTheLimitBodyReadIsAnswered413AndDiscardsLaterWrites(t *testing.T) {
	register := func(e Endpoint) {
		e.Use(Middleware{Name: "guard-header", Stage: StageGuard, Order: OrderOutermost, Handler: func(c *gin.Context) {
			c.Header("X-Guard", "guard")
			c.Next()
		}})
		e.Route("POST", "/things", func(c *gin.Context) {
			c.Header("X-Before", "before")
			_, _ = io.ReadAll(c.Request.Body)
			c.Header("X-After", "after")
			c.Status(nethttp.StatusCreated)
			_, _ = c.Writer.Write([]byte("handler-body"))
			_, _ = c.Writer.WriteString(" and-more")
		})
	}

	t.Run("default shape", func(t *testing.T) {
		logger, records := newRecordingLogger()
		s := testSettings("public")
		s.maxBodyBytes = 16
		var readErr, writeErr, stringErr error
		var writeN, stringN int
		handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
			e.Use(Middleware{Name: "guard-header", Stage: StageGuard, Order: OrderOutermost, Handler: func(c *gin.Context) {
				c.Header("X-Guard", "guard")
				c.Next()
			}})
			e.Route("POST", "/things", func(c *gin.Context) {
				c.Header("X-Before", "before")
				_, readErr = io.ReadAll(c.Request.Body)
				c.Header("X-After", "after")
				c.Status(nethttp.StatusCreated)
				writeN, writeErr = c.Writer.Write([]byte("handler-body"))
				stringN, stringErr = c.Writer.WriteString(" and-more")
			})
		})

		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder,
			httptest.NewRequest(nethttp.MethodPost, "/things", chunkedBody(strings.Repeat("x", 64))))

		var tooLarge *nethttp.MaxBytesError
		if !errors.As(readErr, &tooLarge) || tooLarge.Limit != s.maxBodyBytes {
			t.Errorf("the read failed with %v, want an *http.MaxBytesError carrying limit %d",
				readErr, s.maxBodyBytes)
		}
		if recorder.Code != nethttp.StatusRequestEntityTooLarge {
			t.Fatalf("the response is %d, want %d: %s", recorder.Code,
				nethttp.StatusRequestEntityTooLarge, recorder.Body.String())
		}
		if got := recorder.Header().Get("Content-Type"); got != problemMediaType {
			t.Errorf("the response media type is %q, want %q", got, problemMediaType)
		}
		body := problemBodyOf(t, recorder)
		if got := body["status"]; got != float64(nethttp.StatusRequestEntityTooLarge) {
			t.Errorf("the problem document reports status %v, want %d", got,
				nethttp.StatusRequestEntityTooLarge)
		}
		if got, want := body["title"], nethttp.StatusText(nethttp.StatusRequestEntityTooLarge); got != want {
			t.Errorf("the problem title is %v, want %q", got, want)
		}
		if strings.Contains(recorder.Body.String(), "handler-body") {
			t.Errorf("the response body %q carries the handler's body", recorder.Body.String())
		}
		if got := recorder.Header().Get("X-Guard"); got != "guard" {
			t.Errorf("the guard layer's header is %q, want %q", got, "guard")
		}
		if got := recorder.Header().Get("X-Before"); got != "" {
			t.Errorf("the handler's header set before the crossing is %q, want it discarded", got)
		}
		if got := recorder.Header().Get("X-After"); got != "" {
			t.Errorf("the header set after the crossing is %q, want it discarded", got)
		}
		if writeN != len("handler-body") || writeErr != nil {
			t.Errorf("Write after the crossing reported %d, %v; want %d, nil",
				writeN, writeErr, len("handler-body"))
		}
		if stringN != len(" and-more") || stringErr != nil {
			t.Errorf("WriteString after the crossing reported %d, %v; want %d, nil",
				stringN, stringErr, len(" and-more"))
		}
		if written := records.at(slog.LevelWarn); len(written) != 1 {
			t.Errorf("the body limit wrote %d warning records, want one: %v", len(written), written)
		}
	})

	t.Run("delivered responder sees the cause", func(t *testing.T) {
		logger, _ := newRecordingLogger()
		s := testSettings("public")
		s.maxBodyBytes = 16
		responder := &recordingResponder{}
		handler, err := assembleEndpointWith(t, s, logger, logger, responder, nil, register)
		if err != nil {
			t.Fatalf("assembling the endpoint: %v", err)
		}

		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder,
			httptest.NewRequest(nethttp.MethodPost, "/things", chunkedBody(strings.Repeat("x", 64))))

		if recorder.Code != nethttp.StatusRequestEntityTooLarge {
			t.Fatalf("the response is %d, want %d: %s", recorder.Code,
				nethttp.StatusRequestEntityTooLarge, recorder.Body.String())
		}
		if calls := responder.calls(); calls != 1 {
			t.Fatalf("the responder was asked %d times, want once", calls)
		}
		problem := responder.problem(t, 0)
		if problem.Status != nethttp.StatusRequestEntityTooLarge {
			t.Errorf("the responder was given status %d, want %d",
				problem.Status, nethttp.StatusRequestEntityTooLarge)
		}
		var tooLarge *nethttp.MaxBytesError
		if !errors.As(problem.Cause, &tooLarge) || tooLarge.Limit != s.maxBodyBytes {
			t.Errorf("the responder's cause %v is not an *http.MaxBytesError with limit %d",
				problem.Cause, s.maxBodyBytes)
		}
		headers := responder.headerSeen(t, 0)
		if got := headers.Get("X-Guard"); got != "guard" {
			t.Errorf("the responder saw X-Guard %q, want %q", got, "guard")
		}
		if got := headers.Get("X-Before"); got != "" {
			t.Errorf("the responder saw X-Before %q, want it discarded", got)
		}
		if got := headers.Get("X-After"); got != "" {
			t.Errorf("the responder saw X-After %q, want it discarded", got)
		}
	})
}

// TestUnmatchedAndMethodNotAllowedAreNotAnswered413ByTheBodyLimit checks that
// a request matching no route, and one whose method the path does not allow,
// still have their body bounded while the answer stays the 404 or 405.
func TestUnmatchedAndMethodNotAllowedAreNotAnswered413ByTheBodyLimit(t *testing.T) {
	logger, records := newRecordingLogger()
	s := testSettings("public")
	s.maxBodyBytes = 16

	var readErr error
	var reads int
	handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
		e.Use(Middleware{Name: "identify-reader", Stage: StageIdentify, Handler: func(c *gin.Context) {
			_, readErr = io.ReadAll(c.Request.Body)
			reads++
			c.Next()
		}})
		e.Route("GET", "/things", filler)
	})

	t.Run("unknown path", func(t *testing.T) {
		readErr, reads = nil, 0
		warningsBefore := len(records.at(slog.LevelWarn))
		request := httptest.NewRequest(nethttp.MethodPost, "/nowhere", strings.NewReader(strings.Repeat("x", 64)))
		if request.ContentLength <= s.maxBodyBytes {
			t.Fatalf("the request declares %d bytes, want a declared length over the limit %d",
				request.ContentLength, s.maxBodyBytes)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)

		if recorder.Code != nethttp.StatusNotFound {
			t.Fatalf("the response is %d, want %d: %s", recorder.Code, nethttp.StatusNotFound,
				recorder.Body.String())
		}
		if reads != 1 {
			t.Errorf("the identify layer read the body %d times, want once", reads)
		}
		var tooLarge *nethttp.MaxBytesError
		if !errors.As(readErr, &tooLarge) || tooLarge.Limit != s.maxBodyBytes {
			t.Errorf("the bounded read ended with %v, want an *http.MaxBytesError with limit %d",
				readErr, s.maxBodyBytes)
		}
		if got := len(records.at(slog.LevelWarn)); got != warningsBefore+1 {
			t.Errorf("the body limit wrote %d warnings, want one more than before", got-warningsBefore)
		}
	})

	t.Run("disallowed method", func(t *testing.T) {
		readErr, reads = nil, 0
		warningsBefore := len(records.at(slog.LevelWarn))
		request := httptest.NewRequest(nethttp.MethodPost, "/things", strings.NewReader(strings.Repeat("x", 64)))
		if request.ContentLength <= s.maxBodyBytes {
			t.Fatalf("the request declares %d bytes, want a declared length over the limit %d",
				request.ContentLength, s.maxBodyBytes)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)

		if recorder.Code != nethttp.StatusMethodNotAllowed {
			t.Fatalf("the response is %d, want %d: %s", recorder.Code,
				nethttp.StatusMethodNotAllowed, recorder.Body.String())
		}
		if got := recorder.Header().Get("Allow"); got != "GET" {
			t.Errorf("the 405's Allow header is %q, want %q", got, "GET")
		}
		if reads != 1 {
			t.Errorf("the identify layer read the body %d times, want once", reads)
		}
		var tooLarge *nethttp.MaxBytesError
		if !errors.As(readErr, &tooLarge) || tooLarge.Limit != s.maxBodyBytes {
			t.Errorf("the bounded read ended with %v, want an *http.MaxBytesError with limit %d",
				readErr, s.maxBodyBytes)
		}
		if got := len(records.at(slog.LevelWarn)); got != warningsBefore+1 {
			t.Errorf("the body limit wrote %d warnings, want one more than before", got-warningsBefore)
		}
	})
}

// TestAnOverTheLimitBodyReadAfterTheResponseIsCommittedKeepsTheHandlerResponse checks
// that a crossing after the handler committed its response leaves that response
// standing, does not suppress the handler's later writes, and still records the
// crossing once.
func TestAnOverTheLimitBodyReadAfterTheResponseIsCommittedKeepsTheHandlerResponse(t *testing.T) {
	logger, records := newRecordingLogger()
	s := testSettings("public")
	s.maxBodyBytes = 16

	var readErr, writeErr error
	var errsAfter []error
	var innerStatus int
	handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
		e.Use(Middleware{Name: "watcher", Stage: StageObserve, Handler: func(c *gin.Context) {
			c.Next()
			for _, gerr := range c.Errors {
				errsAfter = append(errsAfter, gerr.Err)
			}
		}})
		e.Use(Middleware{Name: "journal", Stage: StageRecord, Handler: func(c *gin.Context) {
			c.Next()
			innerStatus = c.Writer.Status()
		}})
		e.Route("POST", "/things", func(c *gin.Context) {
			c.Header("X-Stream", "yes")
			c.Status(nethttp.StatusAccepted)
			c.Writer.Flush()
			_, readErr = io.ReadAll(c.Request.Body)
			_, writeErr = c.Writer.WriteString("after-read")
		})
	})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder,
		httptest.NewRequest(nethttp.MethodPost, "/things", chunkedBody(strings.Repeat("x", 64))))

	if recorder.Code != nethttp.StatusAccepted {
		t.Fatalf("the response is %d, want the handler's committed %d: %s", recorder.Code,
			nethttp.StatusAccepted, recorder.Body.String())
	}
	if recorder.Body.String() != "after-read" {
		t.Errorf("the response body is %q, want the handler's later write %q",
			recorder.Body.String(), "after-read")
	}
	if writeErr != nil {
		t.Errorf("the write after the committed crossing returned %v", writeErr)
	}
	if innerStatus != nethttp.StatusAccepted {
		t.Errorf("the inner layer saw status %d, want the handler's %d",
			innerStatus, nethttp.StatusAccepted)
	}
	if !recorder.Flushed {
		t.Error("the handler's flush did not reach the response writer")
	}
	if got := recorder.Header().Get("X-Stream"); got != "yes" {
		t.Errorf("the committed response's X-Stream header is %q, want %q", got, "yes")
	}
	var tooLarge *nethttp.MaxBytesError
	if !errors.As(readErr, &tooLarge) || tooLarge.Limit != s.maxBodyBytes {
		t.Errorf("the read ended with %v, want an *http.MaxBytesError with limit %d",
			readErr, s.maxBodyBytes)
	}
	if count := countMaxBytesErrors(errsAfter); count != 1 {
		t.Errorf("the gin context carries %d MaxBytesErrors, want exactly one: %v", count, errsAfter)
	}
	if written := records.at(slog.LevelWarn); len(written) != 1 {
		t.Errorf("the body limit wrote %d warning records, want one: %v", len(written), written)
	}
}

// TestInnerLayerSeesWritten413AfterAnOverTheLimitBodyReadAndLaterFailChangesNothing
// checks that an inner layer reads a written 413 after the chain, and that a
// handler's Fail after the crossing writes and records nothing.
func TestInnerLayerSeesWritten413AfterAnOverTheLimitBodyReadAndLaterFailChangesNothing(t *testing.T) {
	logger, records := newRecordingLogger()
	s := testSettings("public")
	s.maxBodyBytes = 16
	responder := &recordingResponder{}
	var status int
	var written bool
	var errsAfter []error
	var outcome Outcome
	var outcomeOK bool
	handler, err := assembleEndpointWith(t, s, logger, logger, responder, nil, func(e Endpoint) {
		e.Use(Middleware{Name: "watcher", Stage: StageObserve, Handler: func(c *gin.Context) {
			c.Next()
			for _, gerr := range c.Errors {
				errsAfter = append(errsAfter, gerr.Err)
			}
			outcome, outcomeOK = OutcomeOf(c.Request.Context())
		}})
		e.Use(Middleware{Name: "journal", Stage: StageRecord, Handler: func(c *gin.Context) {
			c.Next()
			status, written = c.Writer.Status(), c.Writer.Written()
		}})
		e.Route("POST", "/things", func(c *gin.Context) {
			_, _ = io.ReadAll(c.Request.Body)
			Fail(c, Problem{Status: nethttp.StatusBadRequest, Title: "handler failure"})
		})
	})
	if err != nil {
		t.Fatalf("assembling the endpoint: %v", err)
	}

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder,
		httptest.NewRequest(nethttp.MethodPost, "/things", chunkedBody(strings.Repeat("x", 64))))

	if status != nethttp.StatusRequestEntityTooLarge || !written {
		t.Errorf("the inner layer saw status %d and written %v after Next; want %d and true",
			status, written, nethttp.StatusRequestEntityTooLarge)
	}
	if recorder.Code != nethttp.StatusRequestEntityTooLarge {
		t.Fatalf("the response is %d, want %d: %s", recorder.Code,
			nethttp.StatusRequestEntityTooLarge, recorder.Body.String())
	}
	if calls := responder.calls(); calls != 1 {
		t.Fatalf("the responder was asked %d times, want once: %+v", calls, responder.problems)
	}
	problem := responder.problem(t, 0)
	if problem.Status != nethttp.StatusRequestEntityTooLarge {
		t.Errorf("the responder was given status %d, want %d; the handler's later Fail must not "+
			"write or record anything", problem.Status, nethttp.StatusRequestEntityTooLarge)
	}
	if problem.Title == "handler failure" {
		t.Error("the response carries the title of the handler's later Fail instead of the layer's")
	}
	var tooLarge *nethttp.MaxBytesError
	if !errors.As(problem.Cause, &tooLarge) || tooLarge.Limit != s.maxBodyBytes {
		t.Errorf("the responder's cause %v is not an *http.MaxBytesError with limit %d",
			problem.Cause, s.maxBodyBytes)
	}
	if count := countMaxBytesErrors(errsAfter); count != 1 {
		t.Errorf("the gin context carries %d MaxBytesErrors, want exactly one: %v", count, errsAfter)
	}
	if !outcomeOK || !outcome.Failed || outcome.Panicked {
		t.Errorf("OutcomeOf after Next = (%+v, %v), want a failed, unpanicked outcome", outcome, outcomeOK)
	}
	if outcome.Problem.Status != nethttp.StatusRequestEntityTooLarge {
		t.Errorf("the recorded outcome status is %d, want %d", outcome.Problem.Status,
			nethttp.StatusRequestEntityTooLarge)
	}
	var outcomeCause *nethttp.MaxBytesError
	if !errors.As(outcome.Problem.Cause, &outcomeCause) || outcomeCause.Limit != s.maxBodyBytes {
		t.Errorf("the recorded outcome cause %v is not an *http.MaxBytesError with limit %d",
			outcome.Problem.Cause, s.maxBodyBytes)
	}
	if written := records.at(slog.LevelWarn); len(written) != 1 {
		t.Errorf("the body limit wrote %d warning records, want one: %v", len(written), written)
	}
}

// TestADecodedOverLimitBodyIsAnswered413ByTheBodyLimitLayer checks that a body
// decoded by http:body-decode past max-decoded-body-bytes is answered 413 by
// the body-limit layer like a raw crossing, while an unmatched path keeps its
// 404.
func TestADecodedOverLimitBodyIsAnswered413ByTheBodyLimitLayer(t *testing.T) {
	const decodedLimit int64 = 64
	plain := []byte(`{"name":"` + strings.Repeat("x", 512) + `"}`)

	t.Run("gin binding and a handler's own 400", func(t *testing.T) {
		logger, records := newRecordingLogger()
		s := decodeSettings([]string{"gzip"}, decodedLimit)
		s.maxBodyBytes = 4096
		localizer := refusalCatalog()
		responder := &recordingResponder{}
		compressed := gzipBody(t, plain)
		if len(compressed) >= int(s.maxBodyBytes) {
			t.Fatalf("the compressed body is %d bytes, not under the %d-byte raw limit",
				len(compressed), s.maxBodyBytes)
		}

		var bindErr error
		var errsAfter []error
		handler, err := assembleEndpointWith(t, s, logger, logger, responder, localizer, func(e Endpoint) {
			e.Use(acceptLanguageLayer())
			e.Use(decodeWatcher(&errsAfter))
			e.Route("POST", "/things", func(c *gin.Context) {
				var dst struct {
					Name string `json:"name"`
				}
				bindErr = c.ShouldBindJSON(&dst)
				if bindErr != nil {
					c.JSON(nethttp.StatusBadRequest, gin.H{"error": "bad request"})
				}
			})
		})
		if err != nil {
			t.Fatalf("assembling the endpoint: %v", err)
		}

		request := encodedRequest(nethttp.MethodPost, "/things", compressed, "gzip")
		request.Header.Set("Accept-Language", "zh-CN")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)

		if recorder.Code != nethttp.StatusRequestEntityTooLarge {
			t.Fatalf("the response is %d, want %d: %s", recorder.Code,
				nethttp.StatusRequestEntityTooLarge, recorder.Body.String())
		}
		wantTitle := localizer.index[localeZH][refusalKey(nethttp.StatusRequestEntityTooLarge)]
		if strings.Contains(recorder.Body.String(), "bad request") {
			t.Errorf("the response body %q carries the handler's answer", recorder.Body.String())
		}
		var tooLarge *nethttp.MaxBytesError
		if !errors.As(bindErr, &tooLarge) || tooLarge.Limit != decodedLimit {
			t.Errorf("the binding failed with %v, want an *http.MaxBytesError carrying limit %d",
				bindErr, decodedLimit)
		}
		if calls := responder.calls(); calls != 1 {
			t.Fatalf("the responder was asked %d times, want once: %+v", calls, responder.problems)
		}
		problem := responder.problem(t, 0)
		if problem.Status != nethttp.StatusRequestEntityTooLarge {
			t.Errorf("the responder was given status %d, want %d", problem.Status,
				nethttp.StatusRequestEntityTooLarge)
		}
		if got := problem.Title; got != wantTitle {
			t.Errorf("the problem title is %q, want the layer's localized %q", got, wantTitle)
		}
		var cause *nethttp.MaxBytesError
		if !errors.As(problem.Cause, &cause) || cause.Limit != decodedLimit {
			t.Errorf("the responder's cause %v is not an *http.MaxBytesError with limit %d",
				problem.Cause, decodedLimit)
		}
		if len(errsAfter) != 1 || countMaxBytesErrors(errsAfter) != 1 {
			t.Errorf("the gin context recorded errors %v, want only one MaxBytesError", errsAfter)
		}
		warns := records.at(slog.LevelWarn)
		if len(warns) != 1 || !strings.Contains(warns[0], "a decoded request body reached the endpoint's decoded limit while being read") {
			t.Errorf("the decoded overrun wrote warnings %v, want the decoded-limit warning once", warns)
		}
	})

	t.Run("handler ignores the read error and answers 201", func(t *testing.T) {
		logger, records := newRecordingLogger()
		s := decodeSettings([]string{"gzip"}, decodedLimit)
		s.maxBodyBytes = 4096
		compressed := gzipBody(t, plain)

		var readErr error
		handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
			e.Route("POST", "/things", func(c *gin.Context) {
				c.Header("X-Before", "before")
				_, readErr = io.ReadAll(c.Request.Body)
				c.Header("X-After", "after")
				c.Status(nethttp.StatusCreated)
				_, _ = c.Writer.Write([]byte("handler-body"))
			})
		})

		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, encodedRequest(nethttp.MethodPost, "/things", compressed, "gzip"))

		if recorder.Code != nethttp.StatusRequestEntityTooLarge {
			t.Fatalf("the response is %d, want %d: %s", recorder.Code,
				nethttp.StatusRequestEntityTooLarge, recorder.Body.String())
		}
		if strings.Contains(recorder.Body.String(), "handler-body") {
			t.Errorf("the response body %q carries the handler's body", recorder.Body.String())
		}
		if got := recorder.Header().Get("X-Before"); got != "" {
			t.Errorf("the handler's header set before the crossing is %q, want it discarded", got)
		}
		if got := recorder.Header().Get("X-After"); got != "" {
			t.Errorf("the header set after the crossing is %q, want it discarded", got)
		}
		var tooLarge *nethttp.MaxBytesError
		if !errors.As(readErr, &tooLarge) || tooLarge.Limit != decodedLimit {
			t.Errorf("the read failed with %v, want an *http.MaxBytesError carrying limit %d",
				readErr, decodedLimit)
		}
		warns := records.at(slog.LevelWarn)
		if len(warns) != 1 || !strings.Contains(warns[0], "a decoded request body reached the endpoint's decoded limit while being read") {
			t.Errorf("the decoded overrun wrote warnings %v, want the decoded-limit warning once", warns)
		}
	})

	t.Run("unmatched path keeps its 404", func(t *testing.T) {
		logger, records := newRecordingLogger()
		s := decodeSettings([]string{"gzip"}, decodedLimit)
		s.maxBodyBytes = 4096
		compressed := gzipBody(t, plain)

		var readErr error
		handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
			e.Use(Middleware{Name: "identify-reader", Stage: StageIdentify, Handler: func(c *gin.Context) {
				_, readErr = io.ReadAll(c.Request.Body)
				c.Next()
			}})
			e.Route("GET", "/things", filler)
		})

		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, encodedRequest(nethttp.MethodPost, "/nowhere", compressed, "gzip"))

		if recorder.Code != nethttp.StatusNotFound {
			t.Fatalf("the response is %d, want %d: %s", recorder.Code, nethttp.StatusNotFound,
				recorder.Body.String())
		}
		var tooLarge *nethttp.MaxBytesError
		if !errors.As(readErr, &tooLarge) || tooLarge.Limit != decodedLimit {
			t.Errorf("the bounded read ended with %v, want an *http.MaxBytesError carrying limit %d",
				readErr, decodedLimit)
		}
		warns := records.at(slog.LevelWarn)
		if len(warns) != 1 || !strings.Contains(warns[0], "a decoded request body reached the endpoint's decoded limit while being read") {
			t.Errorf("the decoded overrun wrote warnings %v, want the decoded-limit warning once", warns)
		}
	})
}

// TestAPanicAfterAnOverTheLimitBodyReadIsAnsweredAs500 checks that the writer is
// restored when a handler panics after a crossing, so the recovery layer
// answers 500 on the original writer.
func TestAPanicAfterAnOverTheLimitBodyReadIsAnsweredAs500(t *testing.T) {
	logger, records := newRecordingLogger()
	s := testSettings("public")
	s.maxBodyBytes = 16
	handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
		e.Route("POST", "/things", func(c *gin.Context) {
			_, _ = io.ReadAll(c.Request.Body)
			panic("after the crossing")
		})
	})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder,
		httptest.NewRequest(nethttp.MethodPost, "/things", chunkedBody(strings.Repeat("x", 64))))

	if recorder.Code != nethttp.StatusInternalServerError {
		t.Fatalf("the response is %d, want the recovery layer's %d: %s", recorder.Code,
			nethttp.StatusInternalServerError, recorder.Body.String())
	}
	if got := problemBodyOf(t, recorder)["status"]; got != float64(nethttp.StatusInternalServerError) {
		t.Errorf("the problem document reports status %v, want %d", got,
			nethttp.StatusInternalServerError)
	}
	if written := records.at(slog.LevelWarn); len(written) != 1 {
		t.Errorf("the body limit wrote %d warning records, want one: %v", len(written), written)
	}
}

type concurrentRaceKey struct{}

type concurrentRaceState struct {
	err error
}

// TestAnOverTheLimitBodyReadRacingAWriteIsEitherTheHandlerOr413 checks that a body
// read on another goroutine crossing the limit while the handler writes yields
// either the handler's committed response or the layer's 413, never a mix, and
// is free of data races.
func TestAnOverTheLimitBodyReadRacingAWriteIsEitherTheHandlerOr413(t *testing.T) {
	t.Run("write committed before the crossing", func(t *testing.T) {
		logger, records := newRecordingLogger()
		s := testSettings("public")
		s.maxBodyBytes = 16
		var readErr error
		handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
			e.Route("POST", "/things", func(c *gin.Context) {
				c.Status(nethttp.StatusCreated)
				_, _ = c.Writer.Write([]byte("handler-body"))
				done := make(chan error, 1)
				go func() {
					_, err := io.ReadAll(c.Request.Body)
					done <- err
				}()
				readErr = <-done
			})
		})

		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder,
			httptest.NewRequest(nethttp.MethodPost, "/things", chunkedBody(strings.Repeat("x", 64))))

		if recorder.Code != nethttp.StatusCreated || recorder.Body.String() != "handler-body" {
			t.Errorf("the response is %d %q, want the handler's %d %q", recorder.Code,
				recorder.Body.String(), nethttp.StatusCreated, "handler-body")
		}
		var tooLarge *nethttp.MaxBytesError
		if !errors.As(readErr, &tooLarge) || tooLarge.Limit != s.maxBodyBytes {
			t.Errorf("the read ended with %v, want an *http.MaxBytesError with limit %d",
				readErr, s.maxBodyBytes)
		}
		if written := records.at(slog.LevelWarn); len(written) != 1 {
			t.Errorf("the body limit wrote %d warning records, want one: %v", len(written), written)
		}
	})

	t.Run("crossing completed before the write", func(t *testing.T) {
		logger, records := newRecordingLogger()
		s := testSettings("public")
		s.maxBodyBytes = 16
		var readErr error
		handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
			e.Route("POST", "/things", func(c *gin.Context) {
				done := make(chan error, 1)
				go func() {
					_, err := io.ReadAll(c.Request.Body)
					done <- err
				}()
				readErr = <-done
				c.Header("X-Writer", "after")
				c.Status(nethttp.StatusCreated)
				_, _ = c.Writer.Write([]byte("handler-body"))
			})
		})

		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder,
			httptest.NewRequest(nethttp.MethodPost, "/things", chunkedBody(strings.Repeat("x", 64))))

		if recorder.Code != nethttp.StatusRequestEntityTooLarge {
			t.Fatalf("the response is %d, want %d: %s", recorder.Code,
				nethttp.StatusRequestEntityTooLarge, recorder.Body.String())
		}
		if strings.Contains(recorder.Body.String(), "handler-body") {
			t.Errorf("the response body %q carries the handler's body", recorder.Body.String())
		}
		if got := recorder.Header().Get("X-Writer"); got != "" {
			t.Errorf("the response header X-Writer is %q, want it discarded", got)
		}
		var tooLarge *nethttp.MaxBytesError
		if !errors.As(readErr, &tooLarge) || tooLarge.Limit != s.maxBodyBytes {
			t.Errorf("the read ended with %v, want an *http.MaxBytesError with limit %d",
				readErr, s.maxBodyBytes)
		}
		if written := records.at(slog.LevelWarn); len(written) != 1 {
			t.Errorf("the body limit wrote %d warning records, want one: %v", len(written), written)
		}
	})

	t.Run("concurrent read and write", func(t *testing.T) {
		logger, _ := newRecordingLogger()
		s := testSettings("public")
		s.maxBodyBytes = 16
		handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
			e.Route("POST", "/things", func(c *gin.Context) {
				state := c.Request.Context().Value(concurrentRaceKey{}).(*concurrentRaceState)
				start := make(chan struct{})
				done := make(chan struct{})
				go func() {
					<-start
					_, err := io.ReadAll(c.Request.Body)
					state.err = err
					close(done)
				}()
				close(start)
				c.Status(nethttp.StatusCreated)
				_, _ = c.Writer.Write([]byte("handler-body"))
				<-done
			})
		})

		for i := 0; i < 25; i++ {
			state := &concurrentRaceState{}
			request := httptest.NewRequest(nethttp.MethodPost, "/things", chunkedBody(strings.Repeat("x", 64)))
			request = request.WithContext(context.WithValue(request.Context(), concurrentRaceKey{}, state))
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)

			var tooLarge *nethttp.MaxBytesError
			if !errors.As(state.err, &tooLarge) || tooLarge.Limit != s.maxBodyBytes {
				t.Errorf("iteration %d: the read ended with %v, want an *http.MaxBytesError with limit %d",
					i, state.err, s.maxBodyBytes)
			}
			body := recorder.Body.String()
			switch recorder.Code {
			case nethttp.StatusCreated:
				if body != "handler-body" {
					t.Errorf("iteration %d: the handler's status 201 came with body %q, want "+
						"the handler's %q", i, body, "handler-body")
				}
			case nethttp.StatusRequestEntityTooLarge:
				if strings.Contains(body, "handler-body") {
					t.Errorf("iteration %d: the 413 carried the handler's body %q", i, body)
				}
				var members map[string]any
				if err := json.Unmarshal(recorder.Body.Bytes(), &members); err != nil {
					t.Errorf("iteration %d: the 413 body %q is not a problem document: %v", i, body, err)
					continue
				}
				if got := members["status"]; got != float64(nethttp.StatusRequestEntityTooLarge) {
					t.Errorf("iteration %d: the problem document reports status %v, want %d", i, got,
						nethttp.StatusRequestEntityTooLarge)
				}
			default:
				t.Errorf("iteration %d: the response is %d %q, want the handler's 201 or a 413",
					i, recorder.Code, body)
			}
		}
	})
}

// TestAMatchedRouteWithinTheLimitKeepsTheHeaderOfA204Response checks that a
// handler which reads a body within the limit and answers 204 keeps the
// response header it set.
func TestAMatchedRouteWithinTheLimitKeepsTheHeaderOfA204Response(t *testing.T) {
	logger, _ := newRecordingLogger()
	s := testSettings("public")
	s.maxBodyBytes = 16
	handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
		e.Route("POST", "/things", func(c *gin.Context) {
			if _, err := io.ReadAll(c.Request.Body); err != nil {
				c.Status(nethttp.StatusBadRequest)
				return
			}
			c.Header("X-Answer", "kept")
			c.Status(nethttp.StatusNoContent)
		})
	})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder,
		httptest.NewRequest(nethttp.MethodPost, "/things", chunkedBody("within")))

	response := recorder.Result()
	if response.StatusCode != nethttp.StatusNoContent {
		t.Fatalf("the response is %d, want %d", response.StatusCode, nethttp.StatusNoContent)
	}
	if got := response.Header.Get("X-Answer"); got != "kept" {
		t.Errorf("the response header X-Answer is %q, want %q", got, "kept")
	}
}

// TestBodiesWithinTheLimitLimitSwitchedOffAndFlushedResponsesKeepTheirAnswer checks
// that a body within the limit, a limit switched off and a response flushed
// before any read crossing keep the handler's status and body, and the flushed
// response its headers too.
func TestBodiesWithinTheLimitLimitSwitchedOffAndFlushedResponsesKeepTheirAnswer(t *testing.T) {
	t.Run("within the limit", func(t *testing.T) {
		logger, records := newRecordingLogger()
		s := testSettings("public")
		s.maxBodyBytes = 16
		var readErr error
		var data []byte
		handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
			e.Route("POST", "/things", func(c *gin.Context) {
				data, readErr = io.ReadAll(c.Request.Body)
				c.String(nethttp.StatusOK, "got:%s", string(data))
			})
		})

		request := httptest.NewRequest(nethttp.MethodPost, "/things", chunkedBody("within"))
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)

		if recorder.Code != nethttp.StatusOK || recorder.Body.String() != "got:within" {
			t.Errorf("the response is %d %q, want 200 %q", recorder.Code, recorder.Body.String(),
				"got:within")
		}
		if readErr != nil {
			t.Errorf("reading a body within the limit ended with %v", readErr)
		}
		if written := records.at(slog.LevelWarn); len(written) != 0 {
			t.Errorf("the body limit wrote %d warnings for a body within the limit: %v",
				len(written), written)
		}
	})

	t.Run("limit switched off", func(t *testing.T) {
		logger, records := newRecordingLogger()
		s := testSettings("public")
		s.maxBodyBytes = 0
		var readErr error
		var data []byte
		handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
			e.Route("POST", "/things", func(c *gin.Context) {
				data, readErr = io.ReadAll(c.Request.Body)
				c.String(nethttp.StatusOK, "got:%d", len(data))
			})
		})

		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder,
			httptest.NewRequest(nethttp.MethodPost, "/things", chunkedBody(strings.Repeat("x", 64))))

		if recorder.Code != nethttp.StatusOK || recorder.Body.String() != "got:64" {
			t.Errorf("the response is %d %q, want 200 %q", recorder.Code, recorder.Body.String(),
				"got:64")
		}
		if readErr != nil {
			t.Errorf("reading with the limit switched off ended with %v", readErr)
		}
		if written := records.at(slog.LevelWarn); len(written) != 0 {
			t.Errorf("the body limit wrote %d warnings with the limit switched off: %v",
				len(written), written)
		}
	})

	t.Run("flush before any crossing", func(t *testing.T) {
		logger, records := newRecordingLogger()
		s := testSettings("public")
		s.maxBodyBytes = 16
		var flushErr, writeErr error
		var writtenN int
		handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
			e.Route("POST", "/things", func(c *gin.Context) {
				c.Header("X-Stream", "yes")
				flushErr = nethttp.NewResponseController(c.Writer).Flush()
				writtenN, writeErr = io.WriteString(c.Writer, "streamed")
			})
		})

		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder,
			httptest.NewRequest(nethttp.MethodPost, "/things", chunkedBody("within")))

		if flushErr != nil {
			t.Errorf("flushing before any crossing returned %v", flushErr)
		}
		if !recorder.Flushed {
			t.Error("the flush did not reach the response writer")
		}
		if recorder.Code != nethttp.StatusOK || recorder.Body.String() != "streamed" {
			t.Errorf("the response is %d %q, want 200 %q", recorder.Code, recorder.Body.String(),
				"streamed")
		}
		if writtenN != len("streamed") || writeErr != nil {
			t.Errorf("the write after the flush reported %d, %v; want %d, nil",
				writtenN, writeErr, len("streamed"))
		}
		if got := recorder.Header().Get("X-Stream"); got != "yes" {
			t.Errorf("the flushed response's X-Stream header is %q, want %q", got, "yes")
		}
		if written := records.at(slog.LevelWarn); len(written) != 0 {
			t.Errorf("the body limit wrote %d warnings before any crossing: %v", len(written), written)
		}
	})
}

// TestAChunkedOverLimitBodyOverARealListenerIsAnswered413 checks the whole path
// over a real listener bound to 127.0.0.1:0: a client sending a chunked body
// over the limit reads 413.
func TestAChunkedOverLimitBodyOverARealListenerIsAnswered413(t *testing.T) {
	logger, _ := newRecordingLogger()
	s := testSettings("public")
	s.maxBodyBytes = 16
	lengths := make(chan int64, 1)
	handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
		e.Route("POST", "/things", func(c *gin.Context) {
			lengths <- c.Request.ContentLength
			if _, err := io.ReadAll(c.Request.Body); err != nil {
				c.Status(nethttp.StatusBadRequest)
				return
			}
			c.Status(nethttp.StatusNoContent)
		})
	})

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	if addr := server.Listener.Addr().String(); !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("the listener bound %q, want an address on 127.0.0.1", addr)
	}
	request, err := nethttp.NewRequest(nethttp.MethodPost, server.URL+"/things",
		io.NopCloser(strings.NewReader(strings.Repeat("x", 64))))
	if err != nil {
		t.Fatalf("building the request: %v", err)
	}
	client := &nethttp.Client{Timeout: waitDeadline()}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("sending the chunked body: %v", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("reading the response: %v", err)
	}

	if response.StatusCode != nethttp.StatusRequestEntityTooLarge {
		t.Fatalf("the client read status %d, want %d: %s", response.StatusCode,
			nethttp.StatusRequestEntityTooLarge, body)
	}
	if got := response.Header.Get("Content-Type"); got != problemMediaType {
		t.Errorf("the response media type is %q, want %q", got, problemMediaType)
	}
	var members map[string]any
	if err := json.Unmarshal(body, &members); err != nil {
		t.Fatalf("the response body %q is not a problem document: %v", body, err)
	}
	if got := members["status"]; got != float64(nethttp.StatusRequestEntityTooLarge) {
		t.Errorf("the problem document reports status %v, want %d", got,
			nethttp.StatusRequestEntityTooLarge)
	}
	select {
	case declared := <-lengths:
		if declared > s.maxBodyBytes {
			t.Errorf("the request declared %d bytes, want an unknown length this case sends chunked",
				declared)
		}
	default:
		t.Error("the handler never ran")
	}
}

// TestHeadersSetOnARetainedMapAndBeforeTheOverTheLimitReadAreDiscarded checks that
// the 413 carries only the headers present when the request reached the body-limit
// layer: a header an outer layer set before the layer is kept, while headers the
// handler set before or after the crossing, including on a map retained before
// the crossing, are discarded.
func TestHeadersSetOnARetainedMapAndBeforeTheOverTheLimitReadAreDiscarded(t *testing.T) {
	logger, _ := newRecordingLogger()
	s := testSettings("public")
	s.maxBodyBytes = 16
	handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
		e.Use(Middleware{Name: "outer-header", Stage: StageGuard, Order: OrderOutermost, Handler: func(c *gin.Context) {
			c.Header("X-Outer", "outer")
			c.Next()
		}})
		e.Route("POST", "/things", func(c *gin.Context) {
			held := c.Writer.Header()
			held.Set("X-Held-Before", "before")
			c.Header("X-Before", "before")
			_, _ = io.ReadAll(c.Request.Body)
			held.Set("X-Held-After", "after")
			held.Set("Content-Length", "2")
			held.Set("Content-Encoding", "gzip")
			c.Header("X-After", "after")
			c.Status(nethttp.StatusCreated)
		})
	})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder,
		httptest.NewRequest(nethttp.MethodPost, "/things", chunkedBody(strings.Repeat("x", 64))))

	if recorder.Code != nethttp.StatusRequestEntityTooLarge {
		t.Fatalf("the response is %d, want %d: %s", recorder.Code,
			nethttp.StatusRequestEntityTooLarge, recorder.Body.String())
	}
	if got := recorder.Header().Get("X-Outer"); got != "outer" {
		t.Errorf("the outer layer's header X-Outer is %q, want %q", got, "outer")
	}
	for _, name := range []string{
		"X-Held-Before", "X-Held-After", "X-Before", "X-After", "Content-Length", "Content-Encoding",
	} {
		if got := recorder.Header().Get(name); got != "" {
			t.Errorf("the 413 carries header %s %q, want it discarded", name, got)
		}
	}
}

// TestAnOverTheLimitBodyReadRacingHandlerHeaderWritesIsClean checks that a body
// read on another goroutine crossing the limit while the handler writes headers
// is free of data races and still answered 413.
func TestAnOverTheLimitBodyReadRacingHandlerHeaderWritesIsClean(t *testing.T) {
	logger, _ := newRecordingLogger()
	s := testSettings("public")
	s.maxBodyBytes = 16
	handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
		e.Route("POST", "/things", func(c *gin.Context) {
			start := make(chan struct{})
			done := make(chan struct{})
			go func() {
				<-start
				_, _ = io.ReadAll(c.Request.Body)
				close(done)
			}()
			close(start)
			for i := 0; i < 200; i++ {
				c.Header("X-W"+strconv.Itoa(i), "v")
			}
			<-done
			c.Status(nethttp.StatusCreated)
		})
	})

	for i := 0; i < 300; i++ {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder,
			httptest.NewRequest(nethttp.MethodPost, "/things", chunkedBody(strings.Repeat("x", 64))))
		if recorder.Code != nethttp.StatusRequestEntityTooLarge {
			t.Fatalf("iteration %d: the response is %d, want %d: %s", i, recorder.Code,
				nethttp.StatusRequestEntityTooLarge, recorder.Body.String())
		}
	}
}

// TestAnErrorFromAnotherLimitIsNotACrossing checks that an error from a smaller
// limit than the endpoint's is left to the handler: a handler's own MaxBytesReader
// keeps its 400, and a smaller reader a guard layer installed keeps the handler's
// 201 when the handler ignores the read error.
func TestAnErrorFromAnotherLimitIsNotACrossing(t *testing.T) {
	t.Run("the handler's own reader keeps the handler's 400", func(t *testing.T) {
		logger, records := newRecordingLogger()
		s := testSettings("public")
		s.maxBodyBytes = 16
		var bindErr error
		handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
			e.Route("POST", "/things", func(c *gin.Context) {
				c.Request.Body = nethttp.MaxBytesReader(c.Writer, c.Request.Body, 4)
				var dst struct {
					Name string `json:"name"`
				}
				bindErr = c.ShouldBindJSON(&dst)
				if bindErr != nil {
					_ = c.Error(bindErr)
					c.JSON(nethttp.StatusBadRequest, gin.H{"error": "own limit"})
				}
			})
		})

		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder,
			httptest.NewRequest(nethttp.MethodPost, "/things", chunkedBody(`{"name":"ab"}`)))

		if recorder.Code != nethttp.StatusBadRequest {
			t.Fatalf("the response is %d, want the handler's %d: %s", recorder.Code,
				nethttp.StatusBadRequest, recorder.Body.String())
		}
		if !strings.Contains(recorder.Body.String(), "own limit") {
			t.Errorf("the response body is %q, want the handler's answer", recorder.Body.String())
		}
		var tooLarge *nethttp.MaxBytesError
		if !errors.As(bindErr, &tooLarge) || tooLarge.Limit != 4 {
			t.Errorf("the read failed with %v, want an *http.MaxBytesError carrying limit 4", bindErr)
		}
		if written := records.at(slog.LevelWarn); len(written) != 0 {
			t.Errorf("the body limit wrote %d warning records, want none: %v", len(written), written)
		}
	})

	t.Run("a guard layer's smaller reader keeps the handler's 201", func(t *testing.T) {
		logger, records := newRecordingLogger()
		s := testSettings("public")
		s.maxBodyBytes = 16
		var readErr error
		handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
			e.Use(Middleware{Name: "smaller-limit", Stage: StageGuard, Order: OrderOutermost, Handler: func(c *gin.Context) {
				c.Request.Body = nethttp.MaxBytesReader(c.Writer, c.Request.Body, 4)
				c.Next()
			}})
			e.Route("POST", "/things", func(c *gin.Context) {
				_, readErr = io.ReadAll(c.Request.Body)
				c.String(nethttp.StatusCreated, "handler")
			})
		})

		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder,
			httptest.NewRequest(nethttp.MethodPost, "/things", chunkedBody("0123456789")))

		if recorder.Code != nethttp.StatusCreated || recorder.Body.String() != "handler" {
			t.Fatalf("the response is %d %q, want the handler's %d %q", recorder.Code,
				recorder.Body.String(), nethttp.StatusCreated, "handler")
		}
		var tooLarge *nethttp.MaxBytesError
		if !errors.As(readErr, &tooLarge) || tooLarge.Limit != 4 {
			t.Errorf("the read ended with %v, want an *http.MaxBytesError carrying limit 4", readErr)
		}
		if written := records.at(slog.LevelWarn); len(written) != 0 {
			t.Errorf("the body limit wrote %d warning records, want none: %v", len(written), written)
		}
	})
}

// TestAnOverTheLimitOperationBodyCarriesItsDeclared413Type checks that an
// operation declaring a 413 response with ProblemResponseOf gets that problem
// type in the layer's answer body, OutcomeOf and access log, for a raw and a
// decoded overrun.
func TestAnOverTheLimitOperationBodyCarriesItsDeclared413Type(t *testing.T) {
	const declaredType = "https://example.test/too-large"
	run := func(t *testing.T, s endpointSettings, build func() *nethttp.Request,
		wantLimit int64, wantWarn string,
	) {
		t.Helper()
		var access bytes.Buffer
		injected := slog.New(slog.NewTextHandler(&access, nil))
		logger, _ := newRecordingLogger()
		var outcome Outcome
		var outcomeOK bool
		var journal int
		ran := false
		operation := NewOperation[readInput, readReply](
			"the.module.read", nethttp.MethodPost, "/items/:id", "", "",
			requestBody("application/json"),
			[]Response{
				{Status: nethttp.StatusOK, Description: "ok", Body: &Body{MediaType: "application/json"}},
				ProblemResponseOf(nethttp.StatusRequestEntityTooLarge, "too large", declaredType),
			},
		)
		handler, err := assembleEndpointWith(t, s, injected, logger, nil, nil, func(e Endpoint) {
			e.Use(Middleware{Name: "probe-observe", Stage: StageObserve, Handler: func(c *gin.Context) {
				c.Next()
				outcome, outcomeOK = OutcomeOf(c.Request.Context())
			}})
			e.Use(Middleware{Name: "probe-journal", Stage: StageRecord, Handler: func(c *gin.Context) {
				c.Next()
				journal = c.Writer.Status()
			}})
			e.Route("POST", "/items/:id", operation.Handle(func(_ context.Context, in readInput) (readReply, error) {
				ran = true
				return readReply{Seen: in}, nil
			}))
		})
		if err != nil {
			t.Fatalf("assembling the endpoint: %v", err)
		}

		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, build())

		if recorder.Code != nethttp.StatusRequestEntityTooLarge || ran {
			t.Fatalf("the response is %d and handler ran %v, want %d without the handler: %s",
				recorder.Code, ran, nethttp.StatusRequestEntityTooLarge, recorder.Body.String())
		}
		if got := problemBodyOf(t, recorder)["type"]; got != declaredType {
			t.Errorf("the response body's problem type is %v, want the declared %q",
				got, declaredType)
		}
		if journal != nethttp.StatusRequestEntityTooLarge {
			t.Errorf("the inner layer saw status %d, want %d", journal,
				nethttp.StatusRequestEntityTooLarge)
		}
		if !outcomeOK || !outcome.Failed ||
			outcome.Problem.Status != nethttp.StatusRequestEntityTooLarge ||
			outcome.Problem.Type != declaredType {
			t.Errorf("OutcomeOf = (%+v, %v), want a 413 failure with type %q",
				outcome, outcomeOK, declaredType)
		}
		var tooLarge *nethttp.MaxBytesError
		if !errors.As(outcome.Problem.Cause, &tooLarge) || tooLarge.Limit != wantLimit {
			t.Errorf("the outcome's cause is %v, want an *http.MaxBytesError with limit %d",
				outcome.Problem.Cause, wantLimit)
		}
		accessLine := access.String()
		if !strings.Contains(accessLine, "status=413") ||
			!strings.Contains(accessLine, "problem_type="+declaredType) {
			t.Errorf("the access log entry is %q, want status 413 with problem_type %q",
				accessLine, declaredType)
		}
		if strings.Count(accessLine, "level=WARN") != 1 || !strings.Contains(accessLine, wantWarn) {
			t.Errorf("the request logged %q, want one warning containing %q", accessLine, wantWarn)
		}
	}

	t.Run("raw overrun", func(t *testing.T) {
		s := testSettings("public")
		s.maxBodyBytes = 16
		plain := []byte(`{"mode":"` + strings.Repeat("x", 64) + `"}`)
		run(t, s, func() *nethttp.Request {
			request := httptest.NewRequest(nethttp.MethodPost, "/items/a",
				io.NopCloser(bytes.NewReader(plain)))
			request.Header.Set("Content-Type", "application/json")
			return request
		}, s.maxBodyBytes, "a request body reached the endpoint's limit while being read")
	})

	t.Run("decoded overrun", func(t *testing.T) {
		const decodedLimit int64 = 64
		s := decodeSettings([]string{"gzip"}, decodedLimit)
		s.maxBodyBytes = 4096
		plain := []byte(`{"mode":"` + strings.Repeat("x", 512) + `"}`)
		compressed := gzipBody(t, plain)
		run(t, s, func() *nethttp.Request {
			request := encodedRequest(nethttp.MethodPost, "/items/a", compressed, "gzip")
			request.Header.Set("Content-Type", "application/json")
			return request
		}, decodedLimit,
			"a decoded request body reached the endpoint's decoded limit while being read")
	})
}

// TestHijackAfterAnOverTheLimitBodyReadTakesOverTheResponse checks that a
// handler that hijacks the connection after a crossing keeps control of the
// response and the layer does not write its own answer.
func TestHijackAfterAnOverTheLimitBodyReadTakesOverTheResponse(t *testing.T) {
	logger, _ := newRecordingLogger()
	s := testSettings("public")
	s.maxBodyBytes = 16
	hijackResult := make(chan error, 1)
	handler := mustAssemble(t, s, logger, logger, func(e Endpoint) {
		e.Route("POST", "/hijack", func(c *gin.Context) {
			_, _ = io.ReadAll(c.Request.Body)
			conn, buf, err := c.Writer.Hijack()
			if err != nil {
				hijackResult <- err
				return
			}
			_, writeErr := buf.WriteString("HTTP/1.1 299 Hijacked\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			if writeErr == nil {
				writeErr = buf.Flush()
			}
			_ = conn.Close()
			hijackResult <- writeErr
		})
	})

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	request, err := nethttp.NewRequest(nethttp.MethodPost, server.URL+"/hijack",
		io.NopCloser(strings.NewReader(strings.Repeat("x", 64))))
	if err != nil {
		t.Fatalf("building the request: %v", err)
	}
	client := &nethttp.Client{Timeout: waitDeadline()}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("sending the over-limit body to the hijacking handler: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != 299 {
		t.Fatalf("the client read status %d, want the hijacked %d", response.StatusCode, 299)
	}
	if err := <-hijackResult; err != nil {
		t.Errorf("the handler's hijack failed: %v", err)
	}
}
