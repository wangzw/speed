package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn/authntest"
	changelogdb "github.com/vislake/speed/pkg/changelog/db"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/sqlite"
	"github.com/vislake/speed/pkg/mcp/eventsclient"
	"github.com/vislake/speed/pkg/notification"
	notificationinbox "github.com/vislake/speed/pkg/notification/inbox"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
	"github.com/vislake/speed/starters/demo/server/internal/demomigrations"
)

const e2eMCPEventName = "notification.inbox.message_created"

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
		time.Sleep(min(time.Until(deadline), 250*time.Millisecond))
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

// e2eEventRawPost sends a request directly for the checks of the wire form the client hides.
func e2eEventRawPost(t *testing.T, ctx context.Context, base, token, id, method, name string,
	params map[string]any,
) (int, http.Header, []byte) {
	t.Helper()
	meta := map[string]any{
		eventsclient.MetaProtocolVersion:    eventsclient.ProtocolVersion,
		eventsclient.MetaClientInfo:         map[string]any{"name": "e2e-events", "version": "1"},
		eventsclient.MetaClientCapabilities: map[string]any{},
	}
	full := make(map[string]any, len(params)+1)
	maps.Copy(full, params)
	full["_meta"] = meta
	encoded, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  full,
	})
	if err != nil {
		t.Fatalf("encoding the %s request: %v", method, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+e2eMCPPath, bytes.NewReader(encoded))
	if err != nil {
		t.Fatalf("building the %s request: %v", method, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(eventsclient.HeaderProtocolVersion, eventsclient.ProtocolVersion)
	req.Header.Set(eventsclient.HeaderMethod, method)
	if name != "" {
		req.Header.Set(eventsclient.HeaderName, name)
	}
	res, err := (&http.Client{Timeout: probeTimeout()}).Do(req)
	if err != nil {
		t.Fatalf("POST the %s request: %v", method, err)
	}
	defer func() { _ = res.Body.Close() }()
	answer, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("reading the %s answer: %v", method, err)
	}
	return res.StatusCode, res.Header, answer
}

func e2eEventClient(base, token string) *eventsclient.Client {
	return &eventsclient.Client{
		URL:    base + e2eMCPPath,
		Header: http.Header{"Authorization": {"Bearer " + token}},
		Info:   eventsclient.Implementation{Name: "e2e-events", Version: "1"},
	}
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
	token     string
	arguments map[string]any
	cursor    *string
	heartbeat time.Duration
}

type e2eEventFrame struct {
	frame eventsclient.Frame
	err   error
}

type e2eEventStream struct {
	sub    *eventsclient.Subscription
	frames chan e2eEventFrame
}

func e2eEventOpen(t *testing.T, base string, spec e2eEventSpec) *e2eEventStream {
	t.Helper()
	var arguments json.RawMessage
	if spec.arguments != nil {
		encoded, err := json.Marshal(spec.arguments)
		if err != nil {
			t.Fatalf("encoding the subscription arguments: %v", err)
		}
		arguments = encoded
	}
	sub, err := e2eEventClient(base, spec.token).Stream(t.Context(), eventsclient.StreamRequest{
		Name:      e2eMCPEventName,
		Arguments: arguments,
		Cursor:    spec.cursor,
		Heartbeat: spec.heartbeat,
	})
	if err != nil {
		t.Fatalf("opening the event stream: %v", err)
	}
	stream := &e2eEventStream{
		sub:    sub,
		frames: make(chan e2eEventFrame, 64),
	}
	go stream.read()
	t.Cleanup(stream.Close)
	return stream
}

func (s *e2eEventStream) read() {
	defer close(s.frames)
	for {
		frame, err := s.sub.Next()
		if err != nil {
			s.frames <- e2eEventFrame{err: err}
			return
		}
		s.frames <- e2eEventFrame{frame: frame}
	}
}

func (s *e2eEventStream) Close() {
	_ = s.sub.Close()
}

func (s *e2eEventStream) Next(t *testing.T, bound time.Duration) eventsclient.Frame {
	t.Helper()
	select {
	case frame, ok := <-s.frames:
		if !ok {
			t.Fatal("the event stream ended before a frame arrived")
		}
		if frame.err != nil {
			t.Fatalf("reading the event stream: %v", frame.err)
		}
		return frame.frame
	case <-time.After(bound):
		t.Fatalf("no SSE frame arrived within %s", bound)
		return nil
	}
}

func (s *e2eEventStream) Remaining(t *testing.T, bound time.Duration) []eventsclient.Frame {
	t.Helper()
	var out []eventsclient.Frame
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
			out = append(out, frame.frame)
		case <-timer.C:
			t.Fatalf("the event stream did not end within %s; received %d frames", bound, len(out))
			return nil
		}
	}
}

func e2eEventReply(t *testing.T, base string, spec e2eEventSpec) (int, http.Header, []byte) {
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
	return e2eEventRawPost(t, t.Context(), base, spec.token, "refusal",
		eventsclient.MethodStream, e2eMCPEventName, params)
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

func e2eEventActive(t *testing.T, frame eventsclient.Frame) eventsclient.Active {
	t.Helper()
	active, ok := frame.(eventsclient.Active)
	if !ok {
		t.Fatalf("the frame is %v, want %s", frame, eventsclient.MethodActive)
	}
	return active
}

type e2eEventStreamEvent struct {
	ID     string
	Cursor string
	Data   map[string]any
}

func e2eEventOf(t *testing.T, frame eventsclient.Frame) e2eEventStreamEvent {
	t.Helper()
	event, ok := frame.(eventsclient.Event)
	if !ok {
		t.Fatalf("the frame is %v, want %s", frame, eventsclient.MethodEvent)
	}
	if event.Name != e2eMCPEventName {
		t.Errorf("the event notification names %q, want %q", event.Name, e2eMCPEventName)
	}
	if event.ID == "" {
		t.Fatalf("the event notification carries no event id: %+v", event)
	}
	if event.Cursor == "" {
		t.Errorf("the event notification for %q carries no cursor: %+v", event.ID, event)
	}
	var data map[string]any
	if err := json.Unmarshal(event.Data, &data); err != nil || data == nil {
		t.Fatalf("the event notification carries data %s, want a JSON object: %v", event.Data, err)
	}
	if payloadID, _ := data["id"].(string); payloadID != event.ID {
		t.Errorf("the event notification's id %q differs from its payload id %q", event.ID, payloadID)
	}
	return e2eEventStreamEvent{ID: event.ID, Cursor: event.Cursor, Data: data}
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
		switch frame.(type) {
		case eventsclient.Heartbeat:
			continue
		case eventsclient.Event:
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
		switch frame.(type) {
		case eventsclient.Heartbeat:
			continue
		case eventsclient.Event:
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

func e2eEventFinalResult(t *testing.T, frame eventsclient.Frame) {
	t.Helper()
	final, ok := frame.(eventsclient.Final)
	if !ok {
		t.Fatalf("the frame is %v, want the final result", frame)
	}
	if final.ResultType != eventsclient.ResultTypeComplete {
		t.Errorf("the final result's resultType is %q, want %q",
			final.ResultType, eventsclient.ResultTypeComplete)
	}
}

func e2eEventListMessages(t *testing.T, base, token string) []map[string]any {
	t.Helper()
	status, _, body := e2eEventRawPost(t, t.Context(), base, token, "tool-call",
		"tools/call", e2eMCPListTool, map[string]any{
			"name":      e2eMCPListTool,
			"arguments": map[string]any{},
		})
	envelope := e2eMCPEnvelopeOf(t, status, body)
	var result struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(envelope.Result, &result); err != nil {
		t.Fatalf("the %s result is not JSON: %v\n%s", e2eMCPListTool, err, envelope.Result)
	}
	text := ""
	for _, content := range result.Content {
		if content.Type == "text" {
			text = content.Text
			break
		}
	}
	if result.IsError {
		t.Fatalf("the %s tool answered an error result: %s", e2eMCPListTool, text)
	}
	var page struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal([]byte(text), &page); err != nil {
		t.Fatalf("the %s result is not JSON: %v\n%s", e2eMCPListTool, err, text)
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
	if row.CreatedAt.IsZero() {
		t.Fatal("an inserted inbox row needs a write time")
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

// e2eEventWriteRow writes an inbox message with its change-log record through
// the inbox, in an assembly of this test process over the case's database.
func e2eEventWriteRow(t *testing.T, server *e2eEventServer, row e2eEventRow) string {
	t.Helper()
	if row.Tenant == "" || row.Recipient == "" {
		t.Fatal("a written inbox row needs a tenant and a recipient")
	}
	body, err := json.Marshal(map[string]any{
		"db": map[string]any{"sqlite": map[string]any{
			"dsn":            server.dbPath,
			"encryption-key": e2eEncryptionKey(t, server.configPath),
		}},
	})
	if err != nil {
		t.Fatalf("encoding the assembly configuration: %v", err)
	}
	modules := []core.Module{sqlite.Module(), catalog.Module(), changelogdb.Module(), notificationinbox.Module()}
	reader := authntest.ConfigReaderAll(t, string(body), modules...)
	reg := core.New()
	reg.Register(config.Module())
	names := make([]string, 0, len(modules))
	for _, module := range modules {
		reg.Register(module)
		names = append(names, module.Name)
	}
	demomigrations.Declare(reg)
	reg.Supply(reader, config.ModuleName)

	var id string
	err = reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageInit,
		Participants: names,
		Action: func(ctx context.Context, reg *core.Registry) error {
			database, resolveErr := core.Resolve[db.Database](reg)
			if resolveErr != nil {
				return resolveErr
			}
			roster, rosterErr := core.Resolve[tenant.Catalog](reg)
			if rosterErr != nil {
				return rosterErr
			}
			inboxFace, inboxErr := core.Resolve[notification.Inbox](reg)
			if inboxErr != nil {
				return inboxErr
			}
			foundTenant, found, lookupErr := roster.ByName(ctx, row.Tenant)
			if lookupErr != nil {
				return fmt.Errorf("looking up the tenant %q: %w", row.Tenant, lookupErr)
			}
			if !found {
				return fmt.Errorf("no tenant is named %q", row.Tenant)
			}
			entered, enterErr := roster.Enter(ctx, foundTenant.ID)
			if enterErr != nil {
				return fmt.Errorf("entering the tenant %q: %w", row.Tenant, enterErr)
			}
			sqlDB, poolErr := database.DB().DB()
			if poolErr != nil {
				return fmt.Errorf("the database handle has no connection pool: %w", poolErr)
			}
			var accountID string
			if queryErr := sqlDB.QueryRowContext(ctx,
				`SELECT account_id FROM authn_identifiers WHERE kind = ? AND value = ?`,
				"username", row.Recipient).Scan(&accountID); queryErr != nil {
				return fmt.Errorf("looking up the account %q: %w", row.Recipient, queryErr)
			}
			written, writeErr := inboxFace.Write(entered, accountID, notification.Message{
				TypeKey: "demo.notice",
				Group:   row.Group,
				Title:   row.Title,
				Body:    row.Body,
				Params:  row.Params,
			}, "e2e-event:"+e2eEventUUID(t))
			if writeErr != nil {
				return fmt.Errorf("writing the inbox row: %w", writeErr)
			}
			id = written.ID
			return nil
		},
	})
	if err != nil {
		t.Fatalf("writing the inbox row through the inbox: %v", err)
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
// to the inbox listing without read_at, and that the mcp module warns about
// nothing.
func TestE2EInboxEventsReachAnOpenSubscription(t *testing.T) {
	t.Parallel()
	server := e2eEventStart(t, withMCPNoticeAccount)
	token := e2eMCPToken(t, server.base, e2eMCPNoticeUser, e2eMCPNoticePassword, e2eMCPTenant)

	status, _, body := e2eEventRawPost(t, t.Context(), server.base, token, "discover",
		"server/discover", "", nil)
	discover := e2eMCPEnvelopeOf(t, status, body)
	capabilities := e2eEventCapabilitiesOf(t, discover.Result)
	extensions := e2eEventExtensionsOf(t, capabilities)
	settings, declared := extensions[eventsclient.ExtensionID]
	if !declared {
		t.Errorf("server/discover at %s declares no %s extension:\n%s",
			eventsclient.ProtocolVersion, eventsclient.ExtensionID, body)
	} else if object, ok := settings.(map[string]any); !ok || len(object) != 0 {
		t.Errorf("the events extension settings are %v, want an empty object", settings)
	}

	legacy := e2eEventLegacyInitialize(t, server.base, token)
	if _, present := e2eEventExtensionsOf(t, legacy)[eventsclient.ExtensionID]; present {
		t.Errorf("initialize at 2025-11-25 declares the events extension: %v", legacy)
	}

	client := e2eEventClient(server.base, token)
	client.HTTP = &http.Client{Timeout: probeTimeout()}
	listing, err := client.List(t.Context(), "")
	if err != nil {
		t.Fatalf("events/list: %v", err)
	}
	if listing.ResultType != eventsclient.ResultTypeComplete {
		t.Errorf("events/list resultType is %q, want %q", listing.ResultType, eventsclient.ResultTypeComplete)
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
		if !slices.Equal(event.Delivery, []string{eventsclient.DeliveryPush}) {
			t.Errorf("the event delivery is %v, want [%s]", event.Delivery, eventsclient.DeliveryPush)
		}
	}
	if !offered {
		t.Errorf("events/list on agent does not offer %s: %+v", e2eMCPEventName, listing.Events)
	}

	stream := e2eEventOpen(t, server.base, e2eEventSpec{
		token: token, heartbeat: 60 * time.Second,
	})
	active := e2eEventActive(t, stream.Next(t, e2eEventWait()))
	if active.Heartbeat != 60*time.Second {
		t.Errorf("the opening active frame grants heartbeat %s, want %s",
			active.Heartbeat, 60*time.Second)
	}
	if active.Cursor == "" {
		t.Error("the opening active frame carries no cursor")
	}
	if active.Truncated {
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

	insert := func(tenant, recipient, group, title string) string {
		return e2eEventWriteRow(t, server, e2eEventRow{
			Tenant: tenant, Recipient: recipient, Group: group, Title: title, Body: title,
		})
	}
	noticeAlpha1 := insert("acme", e2eMCPNoticeUser, "alpha", "notice acme alpha one")
	memberAlpha := insert("acme", "member", "alpha", "member acme alpha")
	globexAlpha := insert("globex", e2eMCPNoticeUser, "alpha", "notice globex alpha")
	noticeBeta := insert("acme", e2eMCPNoticeUser, "beta", "notice acme beta")
	memberBeta := insert("acme", "member", "beta", "member acme beta")
	globexBeta := insert("globex", e2eMCPNoticeUser, "beta", "notice globex beta")
	noticeAlpha2 := insert("acme", e2eMCPNoticeUser, "alpha", "notice acme alpha two")

	begin := "0"
	check := func(label string, token string, group string, lastID string, want []string) {
		t.Helper()
		var arguments map[string]any
		if group != "" {
			arguments = map[string]any{"group": group}
		}
		stream := e2eEventOpen(t, server.base, e2eEventSpec{
			token: token, arguments: arguments, cursor: &begin,
		})
		active := e2eEventActive(t, stream.Next(t, e2eEventWait()))
		if active.Cursor != "0" || active.Truncated {
			t.Errorf("%s opened with active cursor %q truncated %v, want %q false",
				label, active.Cursor, active.Truncated, "0")
		}
		events := e2eEventCollectUntil(t, stream, lastID)
		e2eEventExpectIDs(t, label, events, want)
		stream.Close()
	}

	noticeSentinel := insert("acme", e2eMCPNoticeUser, "alpha", "notice acme sentinel")
	check("notice in acme", noticeAcme, "", noticeSentinel,
		[]string{noticeAlpha1, noticeBeta, noticeAlpha2, noticeSentinel})

	memberSentinel := insert("acme", "member", "alpha", "member acme sentinel")
	check("member in acme", memberAcme, "", memberSentinel,
		[]string{memberAlpha, memberBeta, memberSentinel})

	globexSentinel := insert("globex", e2eMCPNoticeUser, "alpha", "notice globex sentinel")
	check("notice in globex", noticeGlobex, "", globexSentinel,
		[]string{globexAlpha, globexBeta, globexSentinel})

	groupSentinel := insert("acme", e2eMCPNoticeUser, "alpha", "notice acme group sentinel")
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

	insert := func(title string) string {
		return e2eEventWriteRow(t, server, e2eEventRow{
			Tenant: "acme", Recipient: e2eMCPNoticeUser, Group: "alpha",
			Title: title, Body: title,
		})
	}
	a := insert("row a")
	b := insert("row b")
	c := insert("row c")

	begin := "0"
	first := e2eEventOpen(t, server.base, e2eEventSpec{token: token, cursor: &begin})
	active := e2eEventActive(t, first.Next(t, e2eEventWait()))
	if active.Cursor != "0" || active.Truncated {
		t.Errorf("the first subscription opened with active cursor %q truncated %v, want %q false",
			active.Cursor, active.Truncated, "0")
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

	d := insert("row d")
	e := insert("row e")

	second := e2eEventOpen(t, server.base, e2eEventSpec{token: token, cursor: &cursorC})
	active = e2eEventActive(t, second.Next(t, e2eEventWait()))
	if active.Cursor != cursorC || active.Truncated {
		t.Errorf("resuming from the last cursor opened with active cursor %q truncated %v, want %q false",
			active.Cursor, active.Truncated, cursorC)
	}
	secondEvents := e2eEventCollectUntil(t, second, e)
	e2eEventExpectIDs(t, "the subscription resumed from the last cursor", secondEvents,
		[]string{d, e})
	second.Close()

	third := e2eEventOpen(t, server.base, e2eEventSpec{token: token, cursor: &cursorA})
	active = e2eEventActive(t, third.Next(t, e2eEventWait()))
	if active.Cursor != cursorA || active.Truncated {
		t.Errorf("resuming from an earlier cursor opened with active cursor %q truncated %v, want %q false",
			active.Cursor, active.Truncated, cursorA)
	}
	thirdEvents := e2eEventCollectUntil(t, third, e)
	e2eEventExpectIDs(t, "the subscription resumed from an earlier cursor", thirdEvents,
		[]string{b, c, d, e})
	third.Close()

	unknown := "not-a-cursor"
	fourth := e2eEventOpen(t, server.base, e2eEventSpec{token: token, cursor: &unknown})
	active = e2eEventActive(t, fourth.Next(t, e2eEventWait()))
	if active.Cursor != "0" || !active.Truncated {
		t.Errorf("an unknown cursor opened with active cursor %q truncated %v, want %q true",
			active.Cursor, active.Truncated, "0")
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

	z := insert("row z")
	messages := e2eEventListMessages(t, server.base, token)
	if _, found := e2eEventInboxMessage(messages, z); !found {
		t.Fatalf("the inbox listing after the client closed holds no row %q: %v", z, messages)
	}

	fifth := e2eEventOpen(t, server.base, e2eEventSpec{token: token, cursor: &cursorE})
	active = e2eEventActive(t, fifth.Next(t, e2eEventWait()))
	if active.Cursor != cursorE || active.Truncated {
		t.Errorf("resuming after the closed client opened with active cursor %q truncated %v, want %q false",
			active.Cursor, active.Truncated, cursorE)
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

	firstID := e2eEventWriteRow(t, server, e2eEventRow{
		Tenant: "acme", Recipient: e2eMCPNoticeUser, Group: "alpha",
		Title: "row before restart", Body: "row before restart",
	})

	stream := e2eEventOpen(t, server.base, e2eEventSpec{token: token})
	active := e2eEventActive(t, stream.Next(t, e2eEventWait()))
	cursor := active.Cursor
	if firstID == "" {
		t.Fatal("the first written row carries no identifier")
	}
	if cursor != "1" {
		t.Errorf("the opening active cursor is %q, want the position of the existing row 1", cursor)
	}
	if active.Truncated {
		t.Error("the opening active frame is truncated, want false")
	}

	if err := server.child.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signalling the server to stop: %v", err)
	}
	frames := stream.Remaining(t, stopLimit())
	for _, frame := range frames {
		switch frame.(type) {
		case eventsclient.Terminated, eventsclient.StreamError:
			t.Errorf("the ended stream carried %v, want no terminated or error frame", frame)
		}
	}
	if len(frames) != 1 {
		t.Errorf("the stream ended with %d frames, want only the final result: %v", len(frames), frames)
	} else {
		e2eEventFinalResult(t, frames[0])
	}
	select {
	case <-server.child.done:
	case <-time.After(stopLimit()):
		t.Fatal("the server did not leave within the stop bound after SIGTERM")
	}
	server.child.stop(t)
	stream.Close()

	second := e2eEventWriteRow(t, server, e2eEventRow{
		Tenant: "acme", Recipient: e2eMCPNoticeUser, Group: "alpha",
		Title: "row after restart one", Body: "row after restart one",
	})
	third := e2eEventWriteRow(t, server, e2eEventRow{
		Tenant: "acme", Recipient: e2eMCPNoticeUser, Group: "alpha",
		Title: "row after restart two", Body: "row after restart two",
	})
	server.startAgain(t)

	resumed := e2eEventOpen(t, server.base, e2eEventSpec{token: token, cursor: &cursor})
	active = e2eEventActive(t, resumed.Next(t, e2eEventWait()))
	if active.Cursor != cursor || active.Truncated {
		t.Errorf("the restarted subscription opened with active cursor %q truncated %v, want %q false",
			active.Cursor, active.Truncated, cursor)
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
	e2eEventExpectRefusal(t, base, e2eEventSpec{token: noTenant}, eventsclient.CodeForbidden)

	token := e2eMCPToken(t, base, e2eMCPMemberIdentifier, e2eMCPMemberPassword, e2eMCPTenant)
	stream := e2eEventOpen(t, base, e2eEventSpec{token: token})
	active := e2eEventActive(t, stream.Next(t, e2eEventWait()))
	if active.Truncated {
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
	e2eEventExpectRefusal(t, base, e2eEventSpec{token: token}, eventsclient.CodeForbidden)
	stream.Close()
}
