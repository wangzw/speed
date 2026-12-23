package inbox_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/gate"
	changelogdb "github.com/vislake/speed/pkg/changelog/db"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db/sqlite"
	"github.com/vislake/speed/pkg/event/memory"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/mcp"
	"github.com/vislake/speed/pkg/notification"
	"github.com/vislake/speed/pkg/notification/inbox"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
	"github.com/vislake/speed/pkg/tenant/resolve"
)

const (
	hostModuleName = "host.tenantless"
	authScheme     = "localsession"
	accountPrefix  = "host."
	keyA           = "key-a"
	keyB           = "key-b"
	sessionA       = "session-a"
	sessionB       = "session-b"
	tenantID       = tenant.ID("local")
	tenantName     = "local"
	recipientA     = accountPrefix + sessionA
	recipientB     = accountPrefix + sessionB
	messagesPath   = "/api/v1/notifications/messages"
	agentPath      = "/mcp/agent"
	eventName      = "notification.inbox.message_created"
	protocolVer    = "2026-07-28"
)

// hostVerifier is the test host's own backend: it recognises two per-start
// session keys and names each session by an account that never carries the key.
type hostVerifier struct{}

func (hostVerifier) Name() string { return "host-session" }

func (hostVerifier) Accepts() authn.Accepts {
	return authn.Accepts{Schemes: []string{authScheme}, Accounts: accountPrefix}
}

func (hostVerifier) Verify(_ context.Context, c authn.Credential) authn.Verdict {
	var session string
	switch c.Value {
	case keyA:
		session = sessionA
	case keyB:
		session = sessionB
	default:
		return authn.Denied(nil)
	}
	return authn.Authenticated(authn.Principal{
		Account:     authn.AccountID(accountPrefix + session),
		Methods:     []authn.Method{authn.MethodPassword},
		Assurance:   authn.AssuranceSingle,
		AuthTime:    time.Now(),
		BoundTenant: string(tenantID),
	})
}

func hostModule() core.Module {
	return core.Module{
		Name:     hostModuleName,
		Provides: []core.Provision{{Token: (*authn.Verifier)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return hostVerifier{}, nil },
	}
}

type notificationView struct {
	ID      string `json:"id"`
	TypeKey string `json:"type_key"`
	Group   string `json:"group"`
	Title   string `json:"title"`
	Body    string `json:"body"`
}

type messagePage struct {
	Messages []notificationView `json:"messages"`
	Total    int                `json:"total"`
}

func decodePage(body string) (messagePage, error) {
	var page messagePage
	if err := json.Unmarshal([]byte(body), &page); err != nil {
		return messagePage{}, fmt.Errorf("decoding the message page %q: %w", body, err)
	}
	return page, nil
}

func findMessage(page messagePage, id string) (notificationView, bool) {
	for _, message := range page.Messages {
		if message.ID == id {
			return message, true
		}
	}
	return notificationView{}, false
}

func directGet(ctx context.Context, address, path, key, tenantHeader string,
	wait time.Duration,
) (int, string, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+path, nil)
	if err != nil {
		return 0, "", fmt.Errorf("building the direct request: %w", err)
	}
	req.Header.Set("Authorization", authScheme+" "+key)
	if tenantHeader != "" {
		req.Header.Set("X-Tenant", tenantHeader)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("the direct request got no response: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, "", fmt.Errorf("reading the direct answer: %w", err)
	}
	return resp.StatusCode, string(payload), nil
}

type schemeTransport struct{ key string }

func (t schemeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	clone.Header.Set("Authorization", authScheme+" "+t.key)
	return http.DefaultTransport.RoundTrip(clone)
}

func mcpSession(t *testing.T, address, key string) (*mcpsdk.ClientSession, error) {
	t.Helper()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "tenantless-host-test", Version: "1"}, nil)
	attached, err := client.Connect(t.Context(), &mcpsdk.StreamableClientTransport{
		Endpoint:             "http://" + address + agentPath,
		HTTPClient:           &http.Client{Transport: schemeTransport{key: key}},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("connecting the MCP client with key %q: %w", key, err)
	}
	t.Cleanup(func() { _ = attached.Close() })
	return attached, nil
}

func toolText(result *mcpsdk.CallToolResult) (string, error) {
	if len(result.Content) == 0 {
		return "", errors.New("the tool result carries no content")
	}
	text, ok := result.Content[0].(*mcpsdk.TextContent)
	if !ok {
		return "", fmt.Errorf("the tool result is %T", result.Content[0])
	}
	return text.Text, nil
}

func eventStreamRequest(ctx context.Context, address, key, id string) (*http.Request, error) {
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "events/stream",
		"params": map[string]any{
			"_meta": map[string]any{
				"io.modelcontextprotocol/protocolVersion":    protocolVer,
				"io.modelcontextprotocol/clientCapabilities": map[string]any{},
				"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "test", "version": "1"},
			},
			"name":      eventName,
			"arguments": map[string]any{},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("encoding the events/stream request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"http://"+address+agentPath, strings.NewReader(string(body)))
	if err != nil {
		return nil, fmt.Errorf("building the events/stream request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", protocolVer)
	req.Header.Set("Mcp-Method", "events/stream")
	req.Header.Set("Mcp-Name", eventName)
	req.Header.Set("Authorization", authScheme+" "+key)
	return req, nil
}

type streamFrame struct {
	message map[string]any
	err     error
}

type eventStream struct {
	resp      *http.Response
	cancel    context.CancelFunc
	frames    chan streamFrame
	closeOnce sync.Once
}

func openEventStream(ctx context.Context, address, key, id string) (*eventStream, error) {
	streamCtx, cancel := context.WithCancel(ctx)
	req, err := eventStreamRequest(streamCtx, address, key, id)
	if err != nil {
		cancel()
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("opening the event stream with key %q: %w", key, err)
	}
	if resp.StatusCode != http.StatusOK {
		payload, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("the event stream with key %q answered %d: %s",
			key, resp.StatusCode, payload)
	}
	if contentType := resp.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "text/event-stream") {
		payload, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("the event stream with key %q answered %s: %s",
			key, contentType, payload)
	}
	stream := &eventStream{
		resp:   resp,
		cancel: cancel,
		frames: make(chan streamFrame, 32),
	}
	go stream.read()
	return stream, nil
}

func (s *eventStream) read() {
	defer close(s.frames)
	reader := bufio.NewReader(s.resp.Body)
	for {
		message, err := readEventFrame(reader)
		if err != nil {
			s.frames <- streamFrame{err: err}
			return
		}
		s.frames <- streamFrame{message: message}
	}
}

func readEventFrame(reader *bufio.Reader) (map[string]any, error) {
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
		if value, ok := strings.CutPrefix(line, "data: "); ok {
			data = append(data, value)
		}
	}
}

func (s *eventStream) next(what string, wait time.Duration) (map[string]any, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case frame, ok := <-s.frames:
		if !ok {
			return nil, fmt.Errorf("%s: the event stream ended before a frame arrived", what)
		}
		if frame.err != nil {
			return nil, fmt.Errorf("%s: reading the event stream: %w", what, frame.err)
		}
		return frame.message, nil
	case <-timer.C:
		return nil, fmt.Errorf("%s: timed out after %s waiting for an SSE frame", what, wait)
	}
}

func frameMethod(frame map[string]any) string {
	method, _ := frame["method"].(string)
	return method
}

func eventFrameID(frame map[string]any) string {
	params, _ := frame["params"].(map[string]any)
	id, _ := params["eventId"].(string)
	return id
}

func (s *eventStream) expectNoEvent(what string, messageID string, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case frame, ok := <-s.frames:
			if !ok {
				return fmt.Errorf("%s: the event stream ended while waiting", what)
			}
			if frame.err != nil {
				return fmt.Errorf("%s: reading the event stream: %w", what, frame.err)
			}
			if frameMethod(frame.message) != "notifications/events/event" {
				continue
			}
			if id := eventFrameID(frame.message); id == messageID {
				return fmt.Errorf("%s: received the event for message %s", what, messageID)
			}
			return fmt.Errorf("%s: received an unexpected event %q", what, eventFrameID(frame.message))
		case <-timer.C:
			return nil
		}
	}
}

func (s *eventStream) Close() {
	s.closeOnce.Do(func() {
		s.cancel()
		_ = s.resp.Body.Close()
	})
}

func addressOf(ctx context.Context, reg *core.Registry) (string, error) {
	router, err := core.Resolve[speedhttp.Router](reg)
	if err != nil {
		return "", fmt.Errorf("resolving the HTTP router: %w", err)
	}
	addresses, ok := router.(speedhttp.ListenerAddresses)
	if !ok {
		return "", fmt.Errorf("the delivered router %T does not implement ListenerAddresses", router)
	}
	address, err := addresses.ListenAddr("backend")
	if err != nil {
		return "", fmt.Errorf("reading the bound listener address: %w", err)
	}
	return address, nil
}

func exerciseHost(ctx context.Context, t *testing.T, reg *core.Registry) error {
	address, err := addressOf(ctx, reg)
	if err != nil {
		return err
	}
	roster, err := core.Resolve[tenant.Catalog](reg)
	if err != nil {
		return fmt.Errorf("resolving the tenant roster: %w", err)
	}
	inboxFace, err := core.Resolve[notification.Inbox](reg)
	if err != nil {
		return fmt.Errorf("resolving the inbox: %w", err)
	}

	one := tenant.Tenant{ID: tenantID, Name: tenantName, Status: tenant.StatusActive}
	if err = roster.Create(ctx, one); err != nil {
		return fmt.Errorf("registering the one tenant: %w", err)
	}
	if err = roster.Create(ctx, one); !errors.Is(err, tenant.ErrTenantExists) {
		t.Errorf("registering the same tenant a second time returned %v, want ErrTenantExists", err)
	}

	entered, err := roster.Enter(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("entering tenant %q: %w", tenantID, err)
	}
	message := notification.Message{
		TypeKey: "host.notice",
		Group:   "local",
		Title:   "Local notice",
		Body:    "Written by a host without a request",
	}
	first, err := inboxFace.Write(entered, recipientA, message, string(tenantID)+":notice")
	if err != nil {
		return fmt.Errorf("writing the message without a request: %w", err)
	}
	repeat, err := inboxFace.Write(entered, recipientA, message, string(tenantID)+":notice")
	if err != nil {
		return fmt.Errorf("repeating the write on the same dedupe key: %w", err)
	}
	if repeat.ID != first.ID {
		t.Errorf("the repeated write returned message %q, want the first message %q", repeat.ID, first.ID)
	}
	stored, err := inboxFace.List(entered, recipientA, notification.ListQuery{})
	if err != nil {
		return fmt.Errorf("listing the recipient's messages: %w", err)
	}
	if stored.Total != 1 || len(stored.Items) != 1 || stored.Items[0].ID != first.ID {
		t.Errorf("the repeated write left total %d with %d items, want only message %q",
			stored.Total, len(stored.Items), first.ID)
	}

	wait := coretest.Scale(30 * time.Second)
	poll := coretest.Scale(time.Second)

	status, body, err := directGet(ctx, address, messagesPath, keyA, tenantName, wait)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("the route with key A answered %d: %s", status, body)
	}
	page, err := decodePage(body)
	if err != nil {
		return err
	}
	if _, ok := findMessage(page, first.ID); !ok {
		t.Errorf("the route with key A listed %+v, want message %q", page.Messages, first.ID)
	}

	status, body, err = directGet(ctx, address, messagesPath, keyB, tenantName, wait)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("the route with key B answered %d: %s", status, body)
	}
	otherPage, err := decodePage(body)
	if err != nil {
		return err
	}
	if otherPage.Total != 0 || len(otherPage.Messages) != 0 {
		t.Errorf("the route with key B listed %d messages, want none", otherPage.Total)
	}

	status, body, err = directGet(ctx, address, messagesPath, "unknown-key", tenantName, wait)
	if err != nil {
		return err
	}
	if status != http.StatusUnauthorized {
		t.Errorf("the route with an unknown key answered %d, want 401: %s", status, body)
	}

	session, err := mcpSession(t, address, keyA)
	if err != nil {
		return err
	}
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		return fmt.Errorf("listing the MCP tools: %w", err)
	}
	found := false
	for _, tool := range listed.Tools {
		if tool.Name == "notification.inbox.listMessages" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("the MCP tool list does not contain notification.inbox.listMessages")
	}
	result, err := session.CallTool(t.Context(), &mcpsdk.CallToolParams{
		Name:      "notification.inbox.listMessages",
		Arguments: map[string]any{},
	})
	if err != nil {
		return fmt.Errorf("calling notification.inbox.listMessages: %w", err)
	}
	if result.IsError {
		text, _ := toolText(result)
		return fmt.Errorf("the MCP tool answered an error: %s", text)
	}
	text, err := toolText(result)
	if err != nil {
		return err
	}
	toolPage, err := decodePage(text)
	if err != nil {
		return err
	}
	if _, ok := findMessage(toolPage, first.ID); !ok {
		t.Errorf("the MCP tool listed %+v, want message %q", toolPage.Messages, first.ID)
	}

	streamA, err := openEventStream(ctx, address, keyA, "sub-a")
	if err != nil {
		return err
	}
	defer streamA.Close()
	activeA, err := streamA.next("the stream with key A to open", wait)
	if err != nil {
		return err
	}
	if frameMethod(activeA) != "notifications/events/active" {
		return fmt.Errorf("the first frame for key A is %v, want the active frame", activeA)
	}

	streamB, err := openEventStream(ctx, address, keyB, "sub-b")
	if err != nil {
		return err
	}
	defer streamB.Close()
	activeB, err := streamB.next("the stream with key B to open", wait)
	if err != nil {
		return err
	}
	if frameMethod(activeB) != "notifications/events/active" {
		return fmt.Errorf("the first frame for key B is %v, want the active frame", activeB)
	}

	written, err := inboxFace.Write(entered, recipientA, notification.Message{
		TypeKey: "host.notice",
		Group:   "local",
		Title:   "Event notice",
		Body:    "Written after the subscription opened",
	}, string(tenantID)+":event")
	if err != nil {
		return fmt.Errorf("writing the message after the subscription opened: %w", err)
	}
	event, err := streamA.next("the event for message "+written.ID, wait)
	if err != nil {
		return err
	}
	if frameMethod(event) != "notifications/events/event" {
		return fmt.Errorf("the frame for key A is %v, want an event notification", event)
	}
	if id := eventFrameID(event); id != written.ID {
		t.Errorf("the event identifier is %q, want the message id %q", id, written.ID)
	}
	if err := streamB.expectNoEvent("the stream with key B", written.ID, 2*poll); err != nil {
		return err
	}
	return nil
}

// TestTheSupportedInboxPathForAHostWithoutAccounts assembles the inbox for a
// host with no accounts or tenants: one tenant registered at startup, a host
// verifier on its own Authorization scheme, header tenant resolution and, with
// mcp, the change-log module. It shows writes, listing, the MCP tool and the
// MCP event subscription over one loopback listener.
func TestTheSupportedInboxPathForAHostWithoutAccounts(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "tenantless-host.db")
	document := map[string]any{
		"db": map[string]any{"sqlite": map[string]any{"dsn": dsn}},
		"http": map[string]any{
			"listeners": map[string]any{
				"backend": map[string]any{"address": "127.0.0.1:0"},
			},
			"endpoints": map[string]any{
				"api": map[string]any{"listener": "backend", "prefixes": []any{"/api"}},
				"mcp": map[string]any{"listener": "backend", "prefixes": []any{"/mcp"}},
			},
		},
		"authn": map[string]any{
			"gate": map[string]any{"endpoints": []any{"mcp", "api"}},
		},
		"tenant": map[string]any{
			"resolve": map[string]any{"endpoints": []any{"api"}, "extractor": "header"},
		},
		"mcp": map[string]any{
			"servers": map[string]any{
				"agent": map[string]any{"endpoint": "mcp", "path": agentPath},
			},
		},
		"notification": map[string]any{
			"inbox": map[string]any{"endpoints": []any{"api"}},
		},
	}
	body, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("encoding the configuration: %v", err)
	}

	modules := []core.Module{
		sqlite.Module(),
		changelogdb.Module(),
		speedhttp.Module(),
		gate.Module(),
		catalog.Module(),
		resolve.Module(),
		memory.Module(),
		mcp.Module(),
		inbox.Module(),
	}
	reader := authntest.ConfigReaderAll(t, string(body), modules...)

	reg := core.New()
	reg.Register(config.Module())
	for _, module := range modules {
		reg.Register(module)
	}
	reg.Register(hostModule())
	reg.Supply(reader, config.ModuleName)
	participants := []string{
		config.ModuleName,
		sqlite.ModuleName,
		changelogdb.ModuleName,
		speedhttp.ModuleName,
		gate.ModuleName,
		catalog.ModuleName,
		resolve.ModuleName,
		memory.ModuleName,
		mcp.ModuleName,
		inbox.ModuleName,
		hostModuleName,
	}
	err = reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageServe,
		Participants: participants,
		Action: func(ctx context.Context, reg *core.Registry) error {
			return exerciseHost(ctx, t, reg)
		},
	})
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
}
