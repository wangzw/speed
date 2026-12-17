package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"

	_ "github.com/vislake/speed/pkg/db/sqlite" // registers the sqlite driver these cases write their rows through
)

const (
	e2eMCPEventName       = "notification.inbox.message_created"
	e2eMCPEventsExtension = "io.modelcontextprotocol/events"
	e2eMCPEventsVersion   = "2026-07-28"
)

func e2eEventWait() time.Duration { return coretest.Scale(60 * time.Second) }

type e2eEventServer struct {
	base       string
	child      *process
	configPath string
	dbPath     string
	ports      []int
}

func e2eEventStart(t *testing.T, edit func(*testing.T, string) string) *e2eEventServer {
	t.Helper()
	binary := e2eBinary(t)
	var configPath, dbPath string
	child, ports := startServing(t, func(ports []int) *process {
		backend := fmt.Sprintf("127.0.0.1:%d", ports[backendListener])
		root := t.TempDir()
		dbPath = filepath.Join(root, "e2e.db")
		body := e2eConfigBody(t, root, backend, dbPath)
		if edit != nil {
			body = edit(t, body)
		}
		configPath = filepath.Join(root, "e2e.yaml")
		if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
			t.Fatalf("writing the e2e configuration: %v", err)
		}
		config := "file://" + configPath
		seedE2E(t, binary, config)
		return startE2E(t, binary, config)
	})
	return &e2eEventServer{
		base:       fmt.Sprintf("http://127.0.0.1:%d", ports[backendListener]),
		child:      child,
		configPath: configPath,
		dbPath:     dbPath,
		ports:      ports,
	}
}

func (s *e2eEventServer) startAgain(t *testing.T) *process {
	t.Helper()
	binary := e2eBinary(t)
	deadline := time.Now().Add(startLimit())
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatalf("starting the server again on the same configuration, ports and database: " +
				"the port stayed taken past the start limit")
		}
		child := startE2E(t, binary, "file://"+s.configPath)
		err := child.waitReadyErr(remaining)
		if err == nil {
			s.child = child
			return child
		}
		if !child.bindFailure() {
			t.Fatalf("starting the server again on the same configuration, ports and database: %v\n%s",
				err, child.output())
		}
		child.stop(t)
		if !time.Now().Before(deadline) {
			t.Fatalf("starting the server again on the same configuration, ports and database: %v\n%s",
				err, child.output())
		}
		delay := time.Until(deadline)
		if delay > 250*time.Millisecond {
			delay = 250 * time.Millisecond
		}
		time.Sleep(delay)
	}
}

func e2eEventWithoutFixture(t *testing.T, body string) string {
	t.Helper()
	const enabled = "  notification:\n    enabled: true\n"
	if got := strings.Count(body, enabled); got != 1 {
		t.Fatalf("the e2e template holds %d notification fixture switches, want one", got)
	}
	return strings.Replace(body, enabled, "  notification:\n    enabled: false\n", 1)
}

func withMCPNoticeAccountNoFixture(t *testing.T, body string) string {
	t.Helper()
	return e2eEventWithoutFixture(t, withMCPNoticeAccount(t, body))
}

func e2eEventModernMessage(t *testing.T, id any, method string, params map[string]any) []byte {
	t.Helper()
	meta := map[string]any{
		"io.modelcontextprotocol/protocolVersion":    e2eMCPEventsVersion,
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "e2e-events", "version": "1"},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}
	full := make(map[string]any, len(params)+1)
	for name, value := range params {
		full[name] = value
	}
	full["_meta"] = meta
	encoded, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  full,
	})
	if err != nil {
		t.Fatalf("encoding the JSON-RPC request: %v", err)
	}
	return encoded
}

func e2eEventModernHeaders(req *http.Request, token, method, name string) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Mcp-Protocol-Version", e2eMCPEventsVersion)
	req.Header.Set("Mcp-Method", method)
	if name != "" {
		req.Header.Set("Mcp-Name", name)
	}
}

func e2eEventModernPost(t *testing.T, base, token string, id any, method, name string,
	params map[string]any,
) (int, []byte) {
	t.Helper()
	body := e2eEventModernMessage(t, id, method, params)
	req, err := http.NewRequest(http.MethodPost, base+e2eMCPPath, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("building the %s request: %v", method, err)
	}
	e2eEventModernHeaders(req, token, method, name)
	res, err := (&http.Client{Timeout: probeTimeout()}).Do(req)
	if err != nil {
		t.Fatalf("POST the %s request: %v", method, err)
	}
	defer func() { _ = res.Body.Close() }()
	answer, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("reading the %s answer: %v", method, err)
	}
	return res.StatusCode, answer
}

func e2eEventCapabilitiesOf(t *testing.T, result json.RawMessage) map[string]any {
	t.Helper()
	var decoded struct {
		Capabilities map[string]any `json:"capabilities"`
	}
	if err := json.Unmarshal(result, &decoded); err != nil {
		t.Fatalf("the answer result is not JSON: %v\n%s", err, result)
	}
	if decoded.Capabilities == nil {
		t.Fatalf("the answer carries no capabilities: %s", result)
	}
	return decoded.Capabilities
}

func e2eEventExtensionsOf(t *testing.T, capabilities map[string]any) map[string]any {
	t.Helper()
	raw, present := capabilities["extensions"]
	if !present {
		return nil
	}
	extensions, ok := raw.(map[string]any)
	if !ok {
		t.Fatalf("the extensions capability is %v, not an object", raw)
	}
	return extensions
}

func e2eEventLegacyInitialize(t *testing.T, base, token string) map[string]any {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      "initialize-legacy",
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-11-25",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "e2e-events", "version": "1"},
		},
	})
	if err != nil {
		t.Fatalf("encoding the initialize request: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, base+e2eMCPPath, bytes.NewReader(encoded))
	if err != nil {
		t.Fatalf("building the initialize request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Mcp-Protocol-Version", "2025-11-25")
	res, err := (&http.Client{Timeout: probeTimeout()}).Do(req)
	if err != nil {
		t.Fatalf("POST the initialize request: %v", err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("reading the initialize answer: %v", err)
	}
	envelope := e2eMCPEnvelopeOf(t, res.StatusCode, body)
	return e2eEventCapabilitiesOf(t, envelope.Result)
}

type e2eEventSpec struct {
	id        string
	token     string
	arguments map[string]any
	cursor    *string
	heartbeat time.Duration
}

func e2eEventStreamRequest(t *testing.T, base string, spec e2eEventSpec,
	ctx context.Context,
) *http.Request {
	t.Helper()
	arguments := spec.arguments
	if arguments == nil {
		arguments = map[string]any{}
	}
	params := map[string]any{
		"name":      e2eMCPEventName,
		"arguments": arguments,
	}
	if spec.cursor != nil {
		params["cursor"] = *spec.cursor
	}
	if spec.heartbeat > 0 {
		params["heartbeatMs"] = spec.heartbeat.Milliseconds()
	}
	body := e2eEventModernMessage(t, spec.id, "events/stream", params)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+e2eMCPPath, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("building the events/stream request: %v", err)
	}
	e2eEventModernHeaders(req, spec.token, "events/stream", e2eMCPEventName)
	return req
}

type e2eEventFrame struct {
	message map[string]any
	err     error
}

type e2eEventStream struct {
	resp      *http.Response
	cancel    context.CancelFunc
	frames    chan e2eEventFrame
	closeOnce sync.Once
}

func e2eEventOpen(t *testing.T, base string, spec e2eEventSpec) *e2eEventStream {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	req := e2eEventStreamRequest(t, base, spec, ctx)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("opening the event stream: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		cancel()
		t.Fatalf("the event stream answered %d:\n%s", resp.StatusCode, body)
	}
	if contentType := resp.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "text/event-stream") {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		cancel()
		t.Fatalf("the event stream answered Content-Type %q:\n%s", contentType, body)
	}
	stream := &e2eEventStream{
		resp:   resp,
		cancel: cancel,
		frames: make(chan e2eEventFrame, 64),
	}
	go stream.read()
	t.Cleanup(stream.Close)
	return stream
}

func (s *e2eEventStream) read() {
	defer close(s.frames)
	reader := bufio.NewReader(s.resp.Body)
	for {
		message, err := e2eEventReadMessage(reader)
		if err != nil {
			s.frames <- e2eEventFrame{err: err}
			return
		}
		s.frames <- e2eEventFrame{message: message}
	}
}

func e2eEventReadMessage(reader *bufio.Reader) (map[string]any, error) {
	var data []string
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if line == "" {
			if len(data) == 0 {
				continue
			}
			var message map[string]any
			if err := json.Unmarshal([]byte(strings.Join(data, "\n")), &message); err != nil {
				return nil, err
			}
			return message, nil
		}
		if line == "data:" {
			data = append(data, "")
		} else if value, ok := strings.CutPrefix(line, "data: "); ok {
			data = append(data, value)
		}
	}
}

func (s *e2eEventStream) Close() {
	s.closeOnce.Do(func() {
		s.cancel()
		_ = s.resp.Body.Close()
	})
}

func (s *e2eEventStream) Next(t *testing.T, bound time.Duration) map[string]any {
	t.Helper()
	select {
	case frame, ok := <-s.frames:
		if !ok {
			t.Fatal("the event stream ended before a frame arrived")
		}
		if frame.err != nil {
			t.Fatalf("reading the event stream: %v", frame.err)
		}
		return frame.message
	case <-time.After(bound):
		t.Fatalf("no SSE frame arrived within %s", bound)
		return nil
	}
}

func (s *e2eEventStream) Remaining(t *testing.T, bound time.Duration) []map[string]any {
	t.Helper()
	var out []map[string]any
	timer := time.NewTimer(bound)
	defer timer.Stop()
	for {
		select {
		case frame, ok := <-s.frames:
			if !ok {
				return out
			}
			if frame.err != nil {
				if errors.Is(frame.err, io.EOF) {
					return out
				}
				t.Fatalf("reading the event stream: %v", frame.err)
			}
			out = append(out, frame.message)
		case <-timer.C:
			t.Fatalf("the event stream did not end within %s; received %d frames", bound, len(out))
			return nil
		}
	}
}

func e2eEventReply(t *testing.T, base string, spec e2eEventSpec) (int, http.Header, []byte) {
	t.Helper()
	req := e2eEventStreamRequest(t, base, spec, t.Context())
	res, err := (&http.Client{Timeout: probeTimeout()}).Do(req)
	if err != nil {
		t.Fatalf("the events/stream request got no answer: %v", err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("reading the events/stream answer: %v", err)
	}
	return res.StatusCode, res.Header, body
}

func e2eEventExpectRefusal(t *testing.T, base string, spec e2eEventSpec, wantCode int) {
	t.Helper()
	status, header, body := e2eEventReply(t, base, spec)
	if status != http.StatusOK {
		t.Errorf("the refused subscription answered HTTP %d, want 200:\n%s", status, body)
	}
	if contentType := header.Get("Content-Type"); contentType != "application/json" {
		t.Errorf("the refusal has Content-Type %q, want application/json", contentType)
	}
	if strings.Contains(string(body), "data:") {
		t.Errorf("the refusal carries an SSE byte: %s", body)
	}
	var answer struct {
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatalf("the refusal is not JSON: %v\n%s", err, body)
	}
	if answer.Error == nil {
		t.Fatalf("the refusal carries no error: %s", body)
	}
	if answer.Error.Code != wantCode {
		t.Errorf("the refusal code is %d, want %d: %s", answer.Error.Code, wantCode, body)
	}
}

func e2eEventFrameMethod(frame map[string]any) string {
	method, _ := frame["method"].(string)
	return method
}

func e2eEventFrameParams(t *testing.T, frame map[string]any) map[string]any {
	t.Helper()
	params, ok := frame["params"].(map[string]any)
	if !ok {
		t.Fatalf("the SSE frame carries no params object: %v", frame)
	}
	return params
}

func e2eEventActive(t *testing.T, frame map[string]any) (cursor string, truncated bool) {
	t.Helper()
	if method := e2eEventFrameMethod(frame); method != "notifications/events/active" {
		t.Fatalf("the frame is %v, want notifications/events/active", frame)
	}
	params := e2eEventFrameParams(t, frame)
	cursor, _ = params["cursor"].(string)
	truncated, _ = params["truncated"].(bool)
	return cursor, truncated
}

type e2eEventStreamEvent struct {
	ID     string
	Cursor string
	Data   map[string]any
}

func e2eEventOf(t *testing.T, frame map[string]any) e2eEventStreamEvent {
	t.Helper()
	if method := e2eEventFrameMethod(frame); method != "notifications/events/event" {
		t.Fatalf("the frame is %v, want notifications/events/event", frame)
	}
	params := e2eEventFrameParams(t, frame)
	if name, _ := params["name"].(string); name != e2eMCPEventName {
		t.Errorf("the event notification names %q, want %q", name, e2eMCPEventName)
	}
	id, _ := params["eventId"].(string)
	if id == "" {
		t.Fatalf("the event notification carries no eventId: %v", params)
	}
	cursor, _ := params["cursor"].(string)
	if cursor == "" {
		t.Errorf("the event notification for %q carries no cursor: %v", id, params)
	}
	data, ok := params["data"].(map[string]any)
	if !ok {
		t.Fatalf("the event notification carries data %v, want a JSON object", params["data"])
	}
	if payloadID, _ := data["id"].(string); payloadID != id {
		t.Errorf("the event notification's id %q differs from its payload id %q", id, payloadID)
	}
	return e2eEventStreamEvent{ID: id, Cursor: cursor, Data: data}
}

func e2eEventNextEvent(t *testing.T, stream *e2eEventStream, bound time.Duration) e2eEventStreamEvent {
	t.Helper()
	deadline := time.Now().Add(bound)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatalf("the event stream delivered no event within %s", bound)
		}
		frame := stream.Next(t, remaining)
		switch e2eEventFrameMethod(frame) {
		case "notifications/events/heartbeat":
			continue
		case "notifications/events/event":
			return e2eEventOf(t, frame)
		default:
			t.Fatalf("the stream emitted %v while waiting for an event", frame)
		}
	}
}

func e2eEventCollectUntil(t *testing.T, stream *e2eEventStream,
	lastID string,
) []e2eEventStreamEvent {
	t.Helper()
	bound := e2eEventWait()
	deadline := time.Now().Add(bound)
	var events []e2eEventStreamEvent
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatalf("the event stream delivered %d events without %q within %s",
				len(events), lastID, bound)
		}
		frame := stream.Next(t, remaining)
		switch e2eEventFrameMethod(frame) {
		case "notifications/events/heartbeat":
			continue
		case "notifications/events/event":
			event := e2eEventOf(t, frame)
			events = append(events, event)
			if event.ID == lastID {
				return events
			}
		default:
			t.Fatalf("the stream emitted %v while collecting events up to %q", frame, lastID)
		}
	}
}

func e2eEventExpectIDs(t *testing.T, label string, events []e2eEventStreamEvent, want []string) {
	t.Helper()
	got := make([]string, len(events))
	for i, event := range events {
		got[i] = event.ID
	}
	if !slices.Equal(got, want) {
		t.Errorf("%s delivered event ids %v, want %v", label, got, want)
	}
}

func e2eEventFinalResult(t *testing.T, frame map[string]any, wantID string) {
	t.Helper()
	if method := e2eEventFrameMethod(frame); method != "" {
		t.Fatalf("the frame is %v, want the final result", frame)
	}
	if got, _ := frame["id"].(string); got != wantID {
		t.Errorf("the final result's id is %v, want %q", frame["id"], wantID)
	}
	result, ok := frame["result"].(map[string]any)
	if !ok {
		t.Fatalf("the final frame carries no result: %v", frame)
	}
	if result["resultType"] != "complete" {
		t.Errorf("the final result's resultType is %v, want complete", result["resultType"])
	}
}

type e2eEventToolResult struct {
	IsError bool
	Text    string
}

func e2eEventCallTool(t *testing.T, base, token, name string, arguments map[string]any,
) e2eEventToolResult {
	t.Helper()
	if arguments == nil {
		arguments = map[string]any{}
	}
	status, body := e2eEventModernPost(t, base, token, "tool-call", "tools/call", name,
		map[string]any{"name": name, "arguments": arguments})
	envelope := e2eMCPEnvelopeOf(t, status, body)
	var result struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(envelope.Result, &result); err != nil {
		t.Fatalf("the %s result is not JSON: %v\n%s", name, err, envelope.Result)
	}
	text := ""
	for _, content := range result.Content {
		if content.Type == "text" {
			text = content.Text
			break
		}
	}
	return e2eEventToolResult{IsError: result.IsError, Text: text}
}

func e2eEventListMessages(t *testing.T, base, token string) []map[string]any {
	t.Helper()
	result := e2eEventCallTool(t, base, token, e2eMCPListTool, nil)
	if result.IsError {
		t.Fatalf("the %s tool answered an error result: %s", e2eMCPListTool, result.Text)
	}
	var page struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal([]byte(result.Text), &page); err != nil {
		t.Fatalf("the %s result is not JSON: %v\n%s", e2eMCPListTool, err, result.Text)
	}
	return page.Messages
}

func e2eEventInboxMessage(messages []map[string]any, id string) (map[string]any, bool) {
	for _, message := range messages {
		if got, _ := message["id"].(string); got == id {
			return message, true
		}
	}
	return nil, false
}

type e2eEventRow struct {
	Tenant    string
	Recipient string
	Group     string
	Title     string
	Body      string
	Params    map[string]any
	CreatedAt time.Time
}

func e2eEventInsertRow(t *testing.T, dbPath string, row e2eEventRow) string {
	t.Helper()
	if row.Tenant == "" || row.Recipient == "" {
		t.Fatal("an inserted inbox row needs a tenant and a recipient")
	}
	if row.CreatedAt.IsZero() || row.CreatedAt.After(time.Now().Add(-2*time.Second)) {
		t.Fatalf("the inserted row's write time %v is not at least 2 seconds in the past",
			row.CreatedAt)
	}
	id := e2eEventUUID(t)
	params := "null"
	if row.Params != nil {
		encoded, err := json.Marshal(row.Params)
		if err != nil {
			t.Fatalf("encoding the row's params: %v", err)
		}
		params = string(encoded)
	}
	database, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("opening the case's database: %v", err)
	}
	defer func() { _ = database.Close() }()
	database.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(t.Context(), probeTimeout())
	defer cancel()
	var tenantID string
	if err := database.QueryRowContext(ctx, `SELECT id FROM tenants WHERE name = ?`,
		row.Tenant).Scan(&tenantID); err != nil {
		t.Fatalf("looking up the tenant %q: %v", row.Tenant, err)
	}
	var accountID string
	if err := database.QueryRowContext(ctx,
		`SELECT account_id FROM authn_identifiers WHERE kind = ? AND value = ?`,
		"username", row.Recipient).Scan(&accountID); err != nil {
		t.Fatalf("looking up the account %q: %v", row.Recipient, err)
	}
	created := row.CreatedAt.UnixMilli()
	if _, err := database.ExecContext(ctx, `INSERT INTO in_app_messages
		(tenant_id, id, recipient_user_id, type_key, "group", title, body, params, link,
		 dedupe_key, expires_at, read_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, ?, ?)`,
		tenantID, id, accountID, "demo.notice", row.Group, row.Title, row.Body,
		params, "", "e2e-event:"+id, created, created); err != nil {
		t.Fatalf("inserting the inbox row: %v", err)
	}
	return id
}

func e2eEventUUID(t *testing.T) string {
	t.Helper()
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatalf("generating a row identifier: %v", err)
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(raw[:])
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" +
		encoded[16:20] + "-" + encoded[20:32]
}

// TestE2EInboxEventsReachAnOpenSubscription holds that the demo offers the inbox
// message event on the agent server, that a subscription opened from now
// receives the fixture's next notice without another request with content equal
// to the inbox listing without read_at, that the push tool stays listed, and
// that the mcp module warns about nothing.
func TestE2EInboxEventsReachAnOpenSubscription(t *testing.T) {
	t.Parallel()
	server := e2eEventStart(t, withMCPNoticeAccount)
	token := e2eMCPToken(t, server.base, e2eMCPNoticeUser, e2eMCPNoticePassword, e2eMCPTenant)

	status, body := e2eEventModernPost(t, server.base, token, "discover", "server/discover", "", nil)
	discover := e2eMCPEnvelopeOf(t, status, body)
	capabilities := e2eEventCapabilitiesOf(t, discover.Result)
	extensions := e2eEventExtensionsOf(t, capabilities)
	settings, declared := extensions[e2eMCPEventsExtension]
	if !declared {
		t.Errorf("server/discover at %s declares no %s extension:\n%s",
			e2eMCPEventsVersion, e2eMCPEventsExtension, body)
	} else if object, ok := settings.(map[string]any); !ok || len(object) != 0 {
		t.Errorf("the events extension settings are %v, want an empty object", settings)
	}

	legacy := e2eEventLegacyInitialize(t, server.base, token)
	if _, present := e2eEventExtensionsOf(t, legacy)[e2eMCPEventsExtension]; present {
		t.Errorf("initialize at 2025-11-25 declares the events extension: %v", legacy)
	}

	status, body = e2eEventModernPost(t, server.base, token, "events-list", "events/list", "", nil)
	eventsEnvelope := e2eMCPEnvelopeOf(t, status, body)
	var listing struct {
		Events []struct {
			Name     string   `json:"name"`
			Title    string   `json:"title"`
			Delivery []string `json:"delivery"`
		} `json:"events"`
		ResultType string `json:"resultType"`
	}
	if err := json.Unmarshal(eventsEnvelope.Result, &listing); err != nil {
		t.Fatalf("the events/list result is not JSON: %v\n%s", err, eventsEnvelope.Result)
	}
	if listing.ResultType != "complete" {
		t.Errorf("events/list resultType is %q, want complete", listing.ResultType)
	}
	var offered bool
	for _, event := range listing.Events {
		if event.Name != e2eMCPEventName {
			continue
		}
		offered = true
		if event.Title != "New in-app message" {
			t.Errorf("the event title is %q, want %q", event.Title, "New in-app message")
		}
		if !slices.Equal(event.Delivery, []string{"push"}) {
			t.Errorf("the event delivery is %v, want [push]", event.Delivery)
		}
	}
	if !offered {
		t.Errorf("events/list on agent does not offer %s:\n%s", e2eMCPEventName, body)
	}

	status, body = e2eEventModernPost(t, server.base, token, "tools-list", "tools/list", "", nil)
	toolsEnvelope := e2eMCPEnvelopeOf(t, status, body)
	var toolsResult struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(toolsEnvelope.Result, &toolsResult); err != nil {
		t.Fatalf("the tools/list result is not JSON: %v\n%s", err, toolsEnvelope.Result)
	}
	names := make([]string, 0, len(toolsResult.Tools))
	for _, tool := range toolsResult.Tools {
		names = append(names, tool.Name)
	}
	if !slices.Contains(names, e2eMCPStreamTool) {
		t.Errorf("tools/list no longer offers the push tool %s: %v", e2eMCPStreamTool, names)
	}

	stream := e2eEventOpen(t, server.base, e2eEventSpec{
		id: "reach-1", token: token, heartbeat: 60 * time.Second,
	})
	active := stream.Next(t, e2eEventWait())
	if got := e2eEventFrameParams(t, active)["heartbeatMs"]; got != float64(60000) {
		t.Errorf("the opening active frame grants heartbeatMs %v, want 60000", got)
	}
	cursor, truncated := e2eEventActive(t, active)
	if cursor == "" {
		t.Error("the opening active frame carries no cursor")
	}
	if truncated {
		t.Error("the opening active frame is truncated, want false")
	}
	arrivalBound := coretest.DeclaredAgainst(t, 0, 30*time.Second, 60*time.Second)
	event := e2eEventNextEvent(t, stream, arrivalBound)
	if got, _ := event.Data["type_key"].(string); got != demoNotificationTypeKey {
		t.Errorf("the event's type_key is %q, want the fixture's %q", got, demoNotificationTypeKey)
	}
	if got, _ := event.Data["group"].(string); got != demoNotificationGroup {
		t.Errorf("the event's group is %q, want the fixture's %q", got, demoNotificationGroup)
	}
	params, _ := event.Data["params"].(map[string]any)
	if got, _ := params["to"].(string); got != e2eMCPNoticeEmail {
		t.Errorf("the event's params to is %v, want %q", params["to"], e2eMCPNoticeEmail)
	}
	for {
		next := e2eEventNextEvent(t, stream, e2eEventWait())
		if next.ID == event.ID {
			t.Errorf("the subscription delivered the notice %q more than once", event.ID)
			continue
		}
		break
	}
	stream.Close()

	messages := e2eEventListMessages(t, server.base, token)
	listed, found := e2eEventInboxMessage(messages, event.ID)
	if !found {
		t.Fatalf("the inbox listing holds no message %q: %v", event.ID, messages)
	}
	if _, present := listed["read_at"]; !present {
		t.Errorf("the listed message carries no read_at field: %v", listed)
	}
	delete(listed, "read_at")
	if !reflect.DeepEqual(listed, event.Data) {
		t.Errorf("the event data differs from the listed message without read_at:\n event: %v\n listed: %v",
			event.Data, listed)
	}
	e2eMCPNoWarning(t, server.child)
}

// TestE2EInboxEventsStayWithTheirRecipient holds that each token receives the
// rows of its own recipient in its own organization and that a group argument
// narrows the subscription to that group.
func TestE2EInboxEventsStayWithTheirRecipient(t *testing.T) {
	t.Parallel()
	server := e2eEventStart(t, withMCPNoticeAccountNoFixture)
	noticeAcme := e2eMCPToken(t, server.base, e2eMCPNoticeUser, e2eMCPNoticePassword, e2eMCPTenant)
	memberAcme := e2eMCPToken(t, server.base, "member", "member-dev-secret", e2eMCPTenant)
	noticeGlobex := e2eMCPToken(t, server.base, e2eMCPNoticeUser, e2eMCPNoticePassword, "globex")

	baseTime := time.Now().Add(-90 * time.Second)
	at := func(second int) time.Time {
		return baseTime.Add(time.Duration(second) * time.Second)
	}
	insert := func(tenant, recipient, group, title string, second int) string {
		return e2eEventInsertRow(t, server.dbPath, e2eEventRow{
			Tenant: tenant, Recipient: recipient, Group: group, Title: title, Body: title,
			CreatedAt: at(second),
		})
	}
	noticeAlpha1 := insert("acme", e2eMCPNoticeUser, "alpha", "notice acme alpha one", 0)
	memberAlpha := insert("acme", "member", "alpha", "member acme alpha", 1)
	globexAlpha := insert("globex", e2eMCPNoticeUser, "alpha", "notice globex alpha", 2)
	noticeBeta := insert("acme", e2eMCPNoticeUser, "beta", "notice acme beta", 3)
	memberBeta := insert("acme", "member", "beta", "member acme beta", 4)
	globexBeta := insert("globex", e2eMCPNoticeUser, "beta", "notice globex beta", 5)
	noticeAlpha2 := insert("acme", e2eMCPNoticeUser, "alpha", "notice acme alpha two", 6)

	begin := "0:"
	check := func(label string, token string, group string, lastID string, want []string) {
		t.Helper()
		var arguments map[string]any
		if group != "" {
			arguments = map[string]any{"group": group}
		}
		stream := e2eEventOpen(t, server.base, e2eEventSpec{
			id: label, token: token, arguments: arguments, cursor: &begin,
		})
		cursor, truncated := e2eEventActive(t, stream.Next(t, e2eEventWait()))
		if cursor != "0:" || truncated {
			t.Errorf("%s opened with active cursor %q truncated %v, want %q false",
				label, cursor, truncated, "0:")
		}
		events := e2eEventCollectUntil(t, stream, lastID)
		e2eEventExpectIDs(t, label, events, want)
		stream.Close()
	}

	noticeSentinel := insert("acme", e2eMCPNoticeUser, "alpha", "notice acme sentinel", 10)
	check("notice in acme", noticeAcme, "", noticeSentinel,
		[]string{noticeAlpha1, noticeBeta, noticeAlpha2, noticeSentinel})

	memberSentinel := insert("acme", "member", "alpha", "member acme sentinel", 11)
	check("member in acme", memberAcme, "", memberSentinel,
		[]string{memberAlpha, memberBeta, memberSentinel})

	globexSentinel := insert("globex", e2eMCPNoticeUser, "alpha", "notice globex sentinel", 12)
	check("notice in globex", noticeGlobex, "", globexSentinel,
		[]string{globexAlpha, globexBeta, globexSentinel})

	groupSentinel := insert("acme", e2eMCPNoticeUser, "alpha", "notice acme group sentinel", 13)
	check("notice in acme with group alpha", noticeAcme, "alpha", groupSentinel,
		[]string{noticeAlpha1, noticeAlpha2, noticeSentinel, groupSentinel})
}

// TestE2EInboxEventsResumeAfterADisconnect holds that a subscription resumed
// from the last cursor receives exactly the later rows in order, one resumed
// from an earlier cursor repeats the earlier ids, an unknown cursor opens
// truncated and replays every row, and a row inserted after the client closed
// stays in the inbox for the next subscriber.
func TestE2EInboxEventsResumeAfterADisconnect(t *testing.T) {
	t.Parallel()
	server := e2eEventStart(t, withMCPNoticeAccountNoFixture)
	token := e2eMCPToken(t, server.base, e2eMCPNoticeUser, e2eMCPNoticePassword, e2eMCPTenant)

	baseTime := time.Now().Add(-90 * time.Second)
	at := func(second int) time.Time {
		return baseTime.Add(time.Duration(second) * time.Second)
	}
	insert := func(second int, title string) string {
		return e2eEventInsertRow(t, server.dbPath, e2eEventRow{
			Tenant: "acme", Recipient: e2eMCPNoticeUser, Group: "alpha",
			Title: title, Body: title, CreatedAt: at(second),
		})
	}
	a := insert(0, "row a")
	b := insert(1, "row b")
	c := insert(2, "row c")

	begin := "0:"
	first := e2eEventOpen(t, server.base, e2eEventSpec{id: "resume-1", token: token, cursor: &begin})
	cursor, truncated := e2eEventActive(t, first.Next(t, e2eEventWait()))
	if cursor != "0:" || truncated {
		t.Errorf("the first subscription opened with active cursor %q truncated %v, want %q false",
			cursor, truncated, "0:")
	}
	firstEvents := e2eEventCollectUntil(t, first, c)
	e2eEventExpectIDs(t, "the first subscription", firstEvents, []string{a, b, c})
	var cursorA, cursorC string
	for _, event := range firstEvents {
		switch event.ID {
		case a:
			cursorA = event.Cursor
		case c:
			cursorC = event.Cursor
		}
	}
	if cursorA == "" || cursorC == "" {
		t.Fatalf("the first subscription gave no cursor for %q and %q", a, c)
	}
	first.Close()

	d := insert(3, "row d")
	e := insert(4, "row e")

	second := e2eEventOpen(t, server.base, e2eEventSpec{id: "resume-2", token: token, cursor: &cursorC})
	activeCursor, activeTruncated := e2eEventActive(t, second.Next(t, e2eEventWait()))
	if activeCursor != cursorC || activeTruncated {
		t.Errorf("resuming from the last cursor opened with active cursor %q truncated %v, want %q false",
			activeCursor, activeTruncated, cursorC)
	}
	secondEvents := e2eEventCollectUntil(t, second, e)
	e2eEventExpectIDs(t, "the subscription resumed from the last cursor", secondEvents,
		[]string{d, e})
	second.Close()

	third := e2eEventOpen(t, server.base, e2eEventSpec{id: "resume-3", token: token, cursor: &cursorA})
	activeCursor, activeTruncated = e2eEventActive(t, third.Next(t, e2eEventWait()))
	if activeCursor != cursorA || activeTruncated {
		t.Errorf("resuming from an earlier cursor opened with active cursor %q truncated %v, want %q false",
			activeCursor, activeTruncated, cursorA)
	}
	thirdEvents := e2eEventCollectUntil(t, third, e)
	e2eEventExpectIDs(t, "the subscription resumed from an earlier cursor", thirdEvents,
		[]string{b, c, d, e})
	third.Close()

	unknown := "not-a-cursor"
	fourth := e2eEventOpen(t, server.base, e2eEventSpec{id: "resume-4", token: token, cursor: &unknown})
	activeCursor, activeTruncated = e2eEventActive(t, fourth.Next(t, e2eEventWait()))
	if activeCursor != "0:" || !activeTruncated {
		t.Errorf("an unknown cursor opened with active cursor %q truncated %v, want %q true",
			activeCursor, activeTruncated, "0:")
	}
	fourthEvents := e2eEventCollectUntil(t, fourth, e)
	e2eEventExpectIDs(t, "the subscription with an unknown cursor", fourthEvents,
		[]string{a, b, c, d, e})
	var cursorE string
	for _, event := range fourthEvents {
		if event.ID == e {
			cursorE = event.Cursor
		}
	}
	if cursorE == "" {
		t.Fatalf("the unknown-cursor subscription gave no cursor for %q", e)
	}
	fourth.Close()

	z := insert(5, "row z")
	messages := e2eEventListMessages(t, server.base, token)
	if _, found := e2eEventInboxMessage(messages, z); !found {
		t.Fatalf("the inbox listing after the client closed holds no row %q: %v", z, messages)
	}

	fifth := e2eEventOpen(t, server.base, e2eEventSpec{id: "resume-5", token: token, cursor: &cursorE})
	activeCursor, activeTruncated = e2eEventActive(t, fifth.Next(t, e2eEventWait()))
	if activeCursor != cursorE || activeTruncated {
		t.Errorf("resuming after the closed client opened with active cursor %q truncated %v, want %q false",
			activeCursor, activeTruncated, cursorE)
	}
	fifthEvents := e2eEventCollectUntil(t, fifth, z)
	e2eEventExpectIDs(t, "the subscription resumed after the client closed", fifthEvents,
		[]string{z})
	fifth.Close()
}

// TestE2EInboxEventsResumeAfterARestart holds that SIGTERM ends an open
// subscription with its final result and no terminated, the process leaves in
// time, and a subscription restarted on the same configuration, ports and
// database from the same token and cursor receives the rows inserted while the
// server was down once.
func TestE2EInboxEventsResumeAfterARestart(t *testing.T) {
	t.Parallel()
	server := e2eEventStart(t, withMCPNoticeAccountNoFixture)
	token := e2eMCPToken(t, server.base, e2eMCPNoticeUser, e2eMCPNoticePassword, e2eMCPTenant)

	baseTime := time.Now().Add(-120 * time.Second)
	at := func(second int) time.Time {
		return baseTime.Add(time.Duration(second) * time.Second)
	}
	firstID := e2eEventInsertRow(t, server.dbPath, e2eEventRow{
		Tenant: "acme", Recipient: e2eMCPNoticeUser, Group: "alpha",
		Title: "row before restart", Body: "row before restart", CreatedAt: at(0),
	})

	stream := e2eEventOpen(t, server.base, e2eEventSpec{id: "restart-1", token: token})
	cursor, truncated := e2eEventActive(t, stream.Next(t, e2eEventWait()))
	wantCursor := fmt.Sprintf("%d:%s", baseTime.UnixMilli(), firstID)
	if cursor != wantCursor {
		t.Errorf("the opening active cursor is %q, want the position of the existing row %q",
			cursor, wantCursor)
	}
	if truncated {
		t.Error("the opening active frame is truncated, want false")
	}

	if err := server.child.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signalling the server to stop: %v", err)
	}
	frames := stream.Remaining(t, stopLimit())
	for _, frame := range frames {
		switch e2eEventFrameMethod(frame) {
		case "notifications/events/terminated", "notifications/events/error":
			t.Errorf("the ended stream carried %v, want no terminated or error frame", frame)
		}
	}
	if len(frames) != 1 {
		t.Errorf("the stream ended with %d frames, want only the final result: %v", len(frames), frames)
	} else {
		e2eEventFinalResult(t, frames[0], "restart-1")
	}
	select {
	case <-server.child.done:
	case <-time.After(stopLimit()):
		t.Fatal("the server did not leave within the stop bound after SIGTERM")
	}
	server.child.stop(t)
	stream.Close()

	second := e2eEventInsertRow(t, server.dbPath, e2eEventRow{
		Tenant: "acme", Recipient: e2eMCPNoticeUser, Group: "alpha",
		Title: "row after restart one", Body: "row after restart one", CreatedAt: at(10),
	})
	third := e2eEventInsertRow(t, server.dbPath, e2eEventRow{
		Tenant: "acme", Recipient: e2eMCPNoticeUser, Group: "alpha",
		Title: "row after restart two", Body: "row after restart two", CreatedAt: at(20),
	})
	server.startAgain(t)

	resumed := e2eEventOpen(t, server.base, e2eEventSpec{
		id: "restart-2", token: token, cursor: &cursor,
	})
	activeCursor, activeTruncated := e2eEventActive(t, resumed.Next(t, e2eEventWait()))
	if activeCursor != cursor || activeTruncated {
		t.Errorf("the restarted subscription opened with active cursor %q truncated %v, want %q false",
			activeCursor, activeTruncated, cursor)
	}
	events := e2eEventCollectUntil(t, resumed, third)
	e2eEventExpectIDs(t, "the restarted subscription", events, []string{second, third})
	resumed.Close()
}

// TestE2EInboxEventsNeedAccessToTheInbox holds that a token with no bound
// organization is refused with -32024 and no stream, and that a member the
// organization suspended is refused with -32024 when it opens a new
// subscription.
func TestE2EInboxEventsNeedAccessToTheInbox(t *testing.T) {
	t.Parallel()
	base, _ := e2eMCPRun(t, withMCPTestAccounts, nil)

	noTenant := e2eMCPToken(t, base, "member", "member-dev-secret", "")
	e2eEventExpectRefusal(t, base, e2eEventSpec{id: "no-tenant", token: noTenant}, -32024)

	token := e2eMCPToken(t, base, e2eMCPMemberIdentifier, e2eMCPMemberPassword, e2eMCPTenant)
	stream := e2eEventOpen(t, base, e2eEventSpec{id: "before-suspension", token: token})
	_, truncated := e2eEventActive(t, stream.Next(t, e2eEventWait()))
	if truncated {
		t.Error("the member's opening active frame is truncated, want false")
	}

	operatorBearer := signIn(t, base, e2eOperatorUsername, e2eOperatorPassword)
	memberID := e2eAccountID(t, base,
		map[string]string{"Authorization": "Bearer " + operatorBearer},
		"username", e2eMCPMemberIdentifier)
	adminToken := signIn(t, base, e2eMCPAdminIdentifier, e2eMCPAdminPassword)
	suspended := send(t, &http.Client{Timeout: probeTimeout()}, http.MethodPut,
		base+"/api/v1/tenants/"+e2eMCPTenant+"/members/"+memberID,
		map[string]any{"active": false},
		map[string]string{"Authorization": "Bearer " + adminToken, "X-Tenant": e2eMCPTenant})
	if suspended.status != http.StatusNoContent {
		t.Fatalf("suspending the member answered %d:\n%s", suspended.status, suspended.body)
	}
	e2eMCPWaitForAdmissionRefusal(t, base, token, e2eMCPTenant)
	e2eEventExpectRefusal(t, base, e2eEventSpec{id: "after-suspension", token: token}, -32024)
	stream.Close()
}
