package eventsclient_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/mcp/eventsclient"
)

// TestStreamYieldsFramesInOrderAndEOFAfterFinal checks all six frame types, the
// parsed time of an event, and io.EOF after Final.
func TestStreamYieldsFramesInOrderAndEOFAfterFinal(t *testing.T) {
	const wantTime = "2026-02-19T15:30:00.123456789Z"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured, err := captureRequest(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		id := requestIDFromBody(captured.body)
		writeSSEHeaders(w)
		writeSSEData(w, wireNotification(id, "notifications/events/active", map[string]any{
			"cursor":      "cursor-1",
			"truncated":   true,
			"heartbeatMs": 15000,
		}))
		writeSSEData(w, wireNotification(id, "notifications/events/event", map[string]any{
			"eventId":   "evt-1",
			"name":      "orders.order_shipped",
			"timestamp": wantTime,
			"data":      map[string]any{"id": "evt-1", "warehouse": "north"},
			"cursor":    "cursor-2",
		}))
		writeSSEData(w, wireNotification(id, "notifications/events/heartbeat", map[string]any{
			"cursor": "cursor-3",
		}))
		writeSSEData(w, wireNotification(id, "notifications/events/error", map[string]any{
			"error": map[string]any{
				"code":    -32603,
				"message": "upstream failed",
				"data":    map[string]any{"reason": "timeout"},
			},
		}))
		writeSSEData(w, wireNotification(id, "notifications/events/terminated", map[string]any{
			"error": map[string]any{
				"code":    -32023,
				"message": "the source ended",
				"data":    map[string]any{"kind": "event"},
			},
		}))
		writeSSEData(w, wireFinal(id, "complete"))
	}))
	t.Cleanup(server.Close)

	ctx, cancel := context.WithTimeout(t.Context(), streamWait())
	defer cancel()
	sub, err := (&eventsclient.Client{URL: server.URL}).Stream(ctx, eventsclient.StreamRequest{
		Name: "orders.order_shipped",
	})
	if err != nil {
		t.Fatalf("Stream failed: %v", err)
	}
	defer func() { _ = sub.Close() }()

	frame, err := sub.Next()
	if err != nil {
		t.Fatalf("Next for active failed: %v", err)
	}
	active, ok := frame.(eventsclient.Active)
	if !ok {
		t.Fatalf("first frame is %T, want Active", frame)
	}
	if active.Cursor != "cursor-1" || !active.Truncated || active.Heartbeat != 15*time.Second {
		t.Errorf("active frame is %+v, want cursor-1 truncated true heartbeat 15s", active)
	}

	frame, err = sub.Next()
	if err != nil {
		t.Fatalf("Next for event failed: %v", err)
	}
	event, ok := frame.(eventsclient.Event)
	if !ok {
		t.Fatalf("second frame is %T, want Event", frame)
	}
	wantParsed, err := time.Parse(time.RFC3339Nano, wantTime)
	if err != nil {
		t.Fatalf("parsing the expected time: %v", err)
	}
	if event.ID != "evt-1" || event.Name != "orders.order_shipped" || event.Cursor != "cursor-2" {
		t.Errorf("event frame is %+v", event)
	}
	if !event.Time.Equal(wantParsed) {
		t.Errorf("event time is %s, want %s", event.Time, wantParsed)
	}
	if event.Time.Location() != time.UTC {
		t.Errorf("event time location is %v, want UTC", event.Time.Location())
	}
	assertJSONEqual(t, event.Data, `{"id":"evt-1","warehouse":"north"}`)

	frame, err = sub.Next()
	if err != nil {
		t.Fatalf("Next for heartbeat failed: %v", err)
	}
	heartbeat, ok := frame.(eventsclient.Heartbeat)
	if !ok {
		t.Fatalf("third frame is %T, want Heartbeat", frame)
	}
	if heartbeat.Cursor != "cursor-3" {
		t.Errorf("heartbeat cursor is %q, want cursor-3", heartbeat.Cursor)
	}

	frame, err = sub.Next()
	if err != nil {
		t.Fatalf("Next for stream error failed: %v", err)
	}
	streamError, ok := frame.(eventsclient.StreamError)
	if !ok {
		t.Fatalf("fourth frame is %T, want StreamError", frame)
	}
	if streamError.Code != -32603 || streamError.Message != "upstream failed" {
		t.Errorf("stream error is %+v", streamError)
	}
	assertJSONEqual(t, streamError.Data, `{"reason":"timeout"}`)

	frame, err = sub.Next()
	if err != nil {
		t.Fatalf("Next for terminated failed: %v", err)
	}
	terminated, ok := frame.(eventsclient.Terminated)
	if !ok {
		t.Fatalf("fifth frame is %T, want Terminated", frame)
	}
	if terminated.Code != -32023 || terminated.Message != "the source ended" {
		t.Errorf("terminated frame is %+v", terminated)
	}
	assertJSONEqual(t, terminated.Data, `{"kind":"event"}`)

	frame, err = sub.Next()
	if err != nil {
		t.Fatalf("Next for final failed: %v", err)
	}
	final, ok := frame.(eventsclient.Final)
	if !ok {
		t.Fatalf("sixth frame is %T, want Final", frame)
	}
	if final.ResultType != "complete" {
		t.Errorf("final resultType is %q, want complete", final.ResultType)
	}

	frame, err = sub.Next()
	if frame != nil || !errors.Is(err, io.EOF) {
		t.Errorf("after Final, Next returned frame %#v and error %v, want nil and io.EOF", frame, err)
	}
	frame, err = sub.Next()
	if frame != nil || !errors.Is(err, io.EOF) {
		t.Errorf("second call after Final returned frame %#v and error %v, want nil and io.EOF", frame, err)
	}
}

// TestStreamEventTimeIsConvertedToUTC checks that an event timestamp carrying
// a zone offset decodes to the same instant with a UTC location.
func TestStreamEventTimeIsConvertedToUTC(t *testing.T) {
	const wantTime = "2026-02-19T16:30:00.123456789+01:00"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured, err := captureRequest(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		id := requestIDFromBody(captured.body)
		writeSSEHeaders(w)
		writeSSEData(w, wireNotification(id, "notifications/events/event", map[string]any{
			"eventId":   "evt-offset",
			"name":      "orders.order_shipped",
			"timestamp": wantTime,
			"data":      map[string]any{},
			"cursor":    "cursor-1",
		}))
	}))
	t.Cleanup(server.Close)

	ctx, cancel := context.WithTimeout(t.Context(), streamWait())
	defer cancel()
	sub, err := (&eventsclient.Client{URL: server.URL}).Stream(ctx, eventsclient.StreamRequest{
		Name: "orders.order_shipped",
	})
	if err != nil {
		t.Fatalf("Stream failed: %v", err)
	}
	defer func() { _ = sub.Close() }()

	frame, err := sub.Next()
	if err != nil {
		t.Fatalf("Next for event failed: %v", err)
	}
	event, ok := frame.(eventsclient.Event)
	if !ok {
		t.Fatalf("first frame is %T, want Event", frame)
	}
	wantParsed, err := time.Parse(time.RFC3339Nano, wantTime)
	if err != nil {
		t.Fatalf("parsing the expected time: %v", err)
	}
	if !event.Time.Equal(wantParsed) {
		t.Errorf("event time is %s, want the instant %s", event.Time, wantParsed)
	}
	if event.Time.Location() != time.UTC {
		t.Errorf("event time location is %v, want UTC", event.Time.Location())
	}
}

// TestStreamMalformedFrames checks that malformed frames wrap ErrMalformed and
// that later calls keep returning the error.
func TestStreamMalformedFrames(t *testing.T) {
	cases := []struct {
		label string
		build func(id string) string
	}{
		{
			label: "subscription id differs",
			build: func(string) string {
				return wireNotification("another-id", "notifications/events/active", map[string]any{
					"cursor":      "cursor-1",
					"truncated":   false,
					"heartbeatMs": 15000,
				})
			},
		},
		{
			label: "unknown method",
			build: func(id string) string {
				return wireNotification(id, "notifications/events/unknown", map[string]any{
					"cursor": "cursor-1",
				})
			},
		},
		{
			label: "undecodable JSON",
			build: func(string) string { return `{"jsonrpc":"2.0",` },
		},
		{
			label: "final result answers another id",
			build: func(string) string { return wireFinalWithMeta("another-id", "complete", "another-id") },
		},
		{
			label: "final result answers another request id while meta matches",
			build: func(id string) string { return wireFinalWithMeta("another-id", "complete", id) },
		},
		{
			label: "frame jsonrpc is not 2.0",
			build: func(id string) string {
				return mustJSON(map[string]any{
					"jsonrpc": "1.0",
					"id":      id,
					"result": map[string]any{
						"resultType": "complete",
						"_meta":      map[string]any{"io.modelcontextprotocol/subscriptionId": id},
					},
				})
			},
		},
		{
			label: "event timestamp is not RFC 3339",
			build: func(id string) string {
				return wireNotification(id, "notifications/events/event", map[string]any{
					"eventId":   "evt-1",
					"name":      "orders.order_shipped",
					"timestamp": "yesterday",
					"data":      map[string]any{},
					"cursor":    "cursor-1",
				})
			},
		},
		{
			label: "notification carries no subscription id",
			build: func(string) string {
				return mustJSON(map[string]any{
					"jsonrpc": "2.0",
					"method":  "notifications/events/heartbeat",
					"params":  map[string]any{"cursor": "cursor-1"},
				})
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				captured, err := captureRequest(r)
				if err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				writeSSEHeaders(w)
				writeSSEData(w, tc.build(requestIDFromBody(captured.body)))
			}))
			t.Cleanup(server.Close)

			ctx, cancel := context.WithTimeout(t.Context(), streamWait())
			defer cancel()
			sub, err := (&eventsclient.Client{URL: server.URL}).Stream(ctx, eventsclient.StreamRequest{
				Name: "orders.order_shipped",
			})
			if err != nil {
				t.Fatalf("Stream failed: %v", err)
			}
			defer func() { _ = sub.Close() }()

			frame, err := sub.Next()
			if frame != nil {
				t.Errorf("Next returned frame %#v, want nil", frame)
			}
			if !errors.Is(err, eventsclient.ErrMalformed) {
				t.Fatalf("Next error is %v, want ErrMalformed", err)
			}
			frame, err = sub.Next()
			if frame != nil {
				t.Errorf("second Next returned frame %#v, want nil", frame)
			}
			if !errors.Is(err, eventsclient.ErrMalformed) {
				t.Errorf("second Next error is %v, want ErrMalformed", err)
			}
		})
	}
}

// TestStreamSSEDataJoinLineEndingsAndComments checks that multi-line data fields
// join with a newline, CR and CRLF line endings are accepted, and colon comment
// lines are ignored.
func TestStreamSSEDataJoinLineEndingsAndComments(t *testing.T) {
	cases := []struct {
		label string
		write func(w http.ResponseWriter, id string)
	}{
		{
			label: "multi-line data is joined with a newline",
			write: func(w http.ResponseWriter, id string) {
				_, _ = io.WriteString(w,
					`data: {"jsonrpc":"2.0","method":"notifications/events/heartbeat",`+"\n"+
						`data: "params":{"cursor":"cursor-1","_meta":{"io.modelcontextprotocol/subscriptionId":"`+id+`"}}}`+"\n\n")
			},
		},
		{
			label: "CRLF line endings",
			write: func(w http.ResponseWriter, id string) {
				_, _ = io.WriteString(w,
					`data: `+wireNotification(id, "notifications/events/heartbeat", map[string]any{
						"cursor": "cursor-1",
					})+"\r\n\r\n")
			},
		},
		{
			label: "CR line endings",
			write: func(w http.ResponseWriter, id string) {
				_, _ = io.WriteString(w,
					`data: `+wireNotification(id, "notifications/events/heartbeat", map[string]any{
						"cursor": "cursor-1",
					})+"\r\r")
			},
		},
		{
			label: "colon comment lines are ignored",
			write: func(w http.ResponseWriter, id string) {
				_, _ = io.WriteString(w, ": keepalive\n")
				_, _ = io.WriteString(w, "data: "+wireNotification(id, "notifications/events/heartbeat",
					map[string]any{"cursor": "cursor-1"})+"\n")
				_, _ = io.WriteString(w, ": another comment\n\n")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				captured, err := captureRequest(r)
				if err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				writeSSEHeaders(w)
				tc.write(w, requestIDFromBody(captured.body))
			}))
			t.Cleanup(server.Close)

			ctx, cancel := context.WithTimeout(t.Context(), streamWait())
			defer cancel()
			sub, err := (&eventsclient.Client{URL: server.URL}).Stream(ctx, eventsclient.StreamRequest{
				Name: "orders.order_shipped",
			})
			if err != nil {
				t.Fatalf("Stream failed: %v", err)
			}
			defer func() { _ = sub.Close() }()

			frame, err := sub.Next()
			if err != nil {
				t.Fatalf("Next failed: %v", err)
			}
			heartbeat, ok := frame.(eventsclient.Heartbeat)
			if !ok {
				t.Fatalf("frame is %T, want Heartbeat", frame)
			}
			if heartbeat.Cursor != "cursor-1" {
				t.Errorf("heartbeat cursor is %q, want cursor-1", heartbeat.Cursor)
			}
		})
	}
}

// TestStreamEndingBeforeFinalYieldsUnexpectedEOF checks that a stream ending
// without a Final frame wraps io.ErrUnexpectedEOF.
func TestStreamEndingBeforeFinalYieldsUnexpectedEOF(t *testing.T) {
	cases := []struct {
		label        string
		write        func(w http.ResponseWriter, id string)
		expectActive bool
	}{
		{
			label: "no frames",
			write: func(http.ResponseWriter, string) {},
		},
		{
			label: "after active",
			write: func(w http.ResponseWriter, id string) {
				writeSSEData(w, wireNotification(id, "notifications/events/active", map[string]any{
					"cursor":      "cursor-1",
					"truncated":   false,
					"heartbeatMs": 15000,
				}))
			},
			expectActive: true,
		},
		{
			label: "incomplete data line",
			write: func(w http.ResponseWriter, _ string) {
				_, _ = io.WriteString(w, `data: {"jsonrpc":"2.0"`)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				captured, err := captureRequest(r)
				if err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				writeSSEHeaders(w)
				tc.write(w, requestIDFromBody(captured.body))
			}))
			t.Cleanup(server.Close)

			ctx, cancel := context.WithTimeout(t.Context(), streamWait())
			defer cancel()
			sub, err := (&eventsclient.Client{URL: server.URL}).Stream(ctx, eventsclient.StreamRequest{
				Name: "orders.order_shipped",
			})
			if err != nil {
				t.Fatalf("Stream failed: %v", err)
			}
			defer func() { _ = sub.Close() }()
			if tc.expectActive {
				activeFrame, nextErr := sub.Next()
				if nextErr != nil {
					t.Fatalf("Next for active failed: %v", nextErr)
				}
				if _, ok := activeFrame.(eventsclient.Active); !ok {
					t.Fatalf("frame is %T, want Active", activeFrame)
				}
			}
			frame, err := sub.Next()
			if frame != nil {
				t.Errorf("Next returned frame %#v, want nil", frame)
			}
			if !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("Next error is %v, want io.ErrUnexpectedEOF", err)
			}
			if errors.Is(err, io.EOF) {
				t.Errorf("Next error matches io.EOF: %v", err)
			}
		})
	}
}

// TestStreamContextCancellationUnblocksNext checks that cancelling the Stream
// context ends a blocked Next with the context's error.
func TestStreamContextCancellationUnblocksNext(t *testing.T) {
	signal := &readSignalTransport{reading: make(chan struct{})}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		writeSSEHeaders(w)
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := &eventsclient.Client{URL: server.URL, HTTP: &http.Client{Transport: signal}}
	sub, err := client.Stream(ctx, eventsclient.StreamRequest{Name: "orders.order_shipped"})
	if err != nil {
		t.Fatalf("Stream failed: %v", err)
	}
	defer func() { _ = sub.Close() }()

	type answer struct {
		frame eventsclient.Frame
		err   error
	}
	results := make(chan answer, 1)
	go func() {
		frame, nextErr := sub.Next()
		results <- answer{frame: frame, err: nextErr}
	}()
	select {
	case <-signal.reading:
	case <-time.After(streamWait()):
		t.Fatal("Next did not start reading within the bound")
	}
	cancel()
	select {
	case result := <-results:
		if result.frame != nil {
			t.Errorf("Next returned frame %#v, want nil", result.frame)
		}
		if !errors.Is(result.err, context.Canceled) {
			t.Fatalf("Next error is %v, want context.Canceled", result.err)
		}
	case <-time.After(streamWait()):
		t.Fatal("Next did not return after the context was cancelled")
	}
}

// TestSubscriptionReleasesResponseBodyOnTerminalReturn checks that a Final
// frame or a terminal error releases the response body and cancels the request
// context without Close.
func TestSubscriptionReleasesResponseBodyOnTerminalReturn(t *testing.T) {
	cases := []struct {
		label       string
		write       func(w http.ResponseWriter, id string)
		expectFinal bool
		wantErr     error
	}{
		{
			label: "final",
			write: func(w http.ResponseWriter, id string) {
				writeSSEData(w, wireFinal(id, "complete"))
			},
			expectFinal: true,
		},
		{
			label: "malformed frame",
			write: func(w http.ResponseWriter, id string) {
				writeSSEData(w, wireNotification(id, "notifications/events/unknown", map[string]any{
					"cursor": "cursor-1",
				}))
			},
			wantErr: eventsclient.ErrMalformed,
		},
		{
			label:   "stream ended before final",
			write:   func(http.ResponseWriter, string) {},
			wantErr: io.ErrUnexpectedEOF,
		},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				captured, err := captureRequest(r)
				if err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				writeSSEHeaders(w)
				tc.write(w, requestIDFromBody(captured.body))
			}))
			t.Cleanup(server.Close)

			transport := &terminalReleaseTransport{}
			client := &eventsclient.Client{URL: server.URL, HTTP: &http.Client{Transport: transport}}
			sub, err := client.Stream(t.Context(), eventsclient.StreamRequest{
				Name: "orders.order_shipped",
			})
			if err != nil {
				t.Fatalf("Stream failed: %v", err)
			}
			frame, err := sub.Next()
			if tc.expectFinal {
				if err != nil {
					t.Fatalf("Next for final failed: %v", err)
				}
				if _, ok := frame.(eventsclient.Final); !ok {
					t.Fatalf("first frame is %T, want Final", frame)
				}
			} else if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Next error is %v, want %v", err, tc.wantErr)
			}
			if transport.body == nil || !transport.body.closed.Load() {
				t.Error("the response body was not released on terminal return")
			}
			if transport.requestContext == nil || transport.requestContext.Err() == nil {
				t.Error("the derived request context was not cancelled on terminal return")
			}
			if tc.expectFinal {
				frame, err = sub.Next()
				if frame != nil || !errors.Is(err, io.EOF) {
					t.Errorf("after Final, Next returned frame %#v and error %v, want nil and io.EOF", frame, err)
				}
			}
			if closeErr := sub.Close(); closeErr != nil {
				t.Errorf("Close after terminal return returned %v, want nil", closeErr)
			}
			frame, err = sub.Next()
			if tc.expectFinal {
				if frame != nil || !errors.Is(err, io.EOF) {
					t.Errorf("after Final and Close, Next returned frame %#v and error %v, want nil and io.EOF", frame, err)
				}
			} else if frame != nil || !errors.Is(err, tc.wantErr) || errors.Is(err, eventsclient.ErrClosed) {
				t.Errorf("after terminal error and Close, Next returned frame %#v and error %v, want nil and %v rather than ErrClosed",
					frame, err, tc.wantErr)
			}
		})
	}
}

type terminalReleaseTransport struct {
	base           http.RoundTripper
	body           *closingBody
	requestContext context.Context
}

func (t *terminalReleaseTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	t.requestContext = request.Context()
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	response, err := base.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	t.body = &closingBody{ReadCloser: response.Body}
	response.Body = t.body
	return response, nil
}

type closingBody struct {
	io.ReadCloser
	closed atomic.Bool
}

func (b *closingBody) Close() error {
	b.closed.Store(true)
	return b.ReadCloser.Close()
}

// TestSubscriptionCloseUnblocksNextAndIsIdempotent checks that Close from
// another goroutine ends a blocked Next with ErrClosed and returns nil twice.
func TestSubscriptionCloseUnblocksNextAndIsIdempotent(t *testing.T) {
	t.Run("while Next is blocked", func(t *testing.T) {
		signal := &readSignalTransport{reading: make(chan struct{})}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			writeSSEHeaders(w)
			<-r.Context().Done()
		}))
		t.Cleanup(server.Close)

		client := &eventsclient.Client{URL: server.URL, HTTP: &http.Client{Transport: signal}}
		sub, err := client.Stream(t.Context(), eventsclient.StreamRequest{Name: "orders.order_shipped"})
		if err != nil {
			t.Fatalf("Stream failed: %v", err)
		}

		type answer struct {
			frame eventsclient.Frame
			err   error
		}
		results := make(chan answer, 1)
		go func() {
			frame, nextErr := sub.Next()
			results <- answer{frame: frame, err: nextErr}
		}()
		select {
		case <-signal.reading:
		case <-time.After(streamWait()):
			t.Fatal("Next did not start reading within the bound")
		}
		if closeErr := sub.Close(); closeErr != nil {
			t.Errorf("first Close returned %v, want nil", closeErr)
		}
		if closeErr := sub.Close(); closeErr != nil {
			t.Errorf("second Close returned %v, want nil", closeErr)
		}
		select {
		case result := <-results:
			if result.frame != nil {
				t.Errorf("Next returned frame %#v, want nil", result.frame)
			}
			if !errors.Is(result.err, eventsclient.ErrClosed) {
				t.Fatalf("Next error is %v, want ErrClosed", result.err)
			}
		case <-time.After(streamWait()):
			t.Fatal("Next did not return after Close")
		}
		frame, err := sub.Next()
		if frame != nil || !errors.Is(err, eventsclient.ErrClosed) {
			t.Errorf("Next after Close returned frame %#v and error %v, want nil and ErrClosed", frame, err)
		}
	})

	t.Run("before Next", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			writeSSEHeaders(w)
			<-r.Context().Done()
		}))
		t.Cleanup(server.Close)

		sub, err := (&eventsclient.Client{URL: server.URL}).Stream(t.Context(), eventsclient.StreamRequest{
			Name: "orders.order_shipped",
		})
		if err != nil {
			t.Fatalf("Stream failed: %v", err)
		}
		if closeErr := sub.Close(); closeErr != nil {
			t.Errorf("first Close returned %v, want nil", closeErr)
		}
		if closeErr := sub.Close(); closeErr != nil {
			t.Errorf("second Close returned %v, want nil", closeErr)
		}
		frame, err := sub.Next()
		if frame != nil || !errors.Is(err, eventsclient.ErrClosed) {
			t.Errorf("Next after Close returned frame %#v and error %v, want nil and ErrClosed", frame, err)
		}
	})
}
