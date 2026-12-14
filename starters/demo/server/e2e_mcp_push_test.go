package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/core/coretest"
)

const (
	e2eMCPPushNoticeUser     = "push-notice"
	e2eMCPPushNoticeEmail    = "push-notice@example.test"
	e2eMCPPushNoticePassword = "push-notice-dev-secret"
	e2eMCPPushToken          = "push-1"
	e2eMCPPushToken2         = "push-2"
	e2eMCPDrainToken         = "drain-1"

	// e2eMCPSSEMetaKey is the progress notification's _meta key carrying the
	// target SSE event's name and identifier.
	e2eMCPSSEMetaKey = "io.speed/sse"
)

// e2eMCPPushWait bounds how long the case waits for a fixture window, a tool
// call, or a cancelled call to return.
func e2eMCPPushWait() time.Duration { return coretest.Scale(60 * time.Second) }

// withMCPPushNotice adds an acme member with a proved email address. The demo
// notification fixture skips a member with neither a proved phone nor an email,
// so this is the narrowest account that makes the fixture address a recipient.
func withMCPPushNotice(t *testing.T, body string) string {
	t.Helper()
	const memberName = "      display-name: Demo Member\n"
	if got := strings.Count(body, memberName); got != 1 {
		t.Fatalf("the e2e template holds %d Demo Member display names, want one", got)
	}
	account := memberName +
		"    - identifier: " + e2eMCPPushNoticeEmail + "\n" +
		"      username: " + e2eMCPPushNoticeUser + "\n" +
		"      password: " + e2eMCPPushNoticePassword + "\n" +
		"      display-name: Demo Push Notice\n"
	body = strings.Replace(body, memberName, account, 1)

	const members = "  members:\n    - tenant: acme\n      account: member\n"
	if got := strings.Count(body, members); got != 1 {
		t.Fatalf("the e2e template holds %d acme member lists, want one", got)
	}
	body = strings.Replace(body, members,
		members+
			"    - tenant: acme\n      account: "+e2eMCPPushNoticeEmail+"\n"+
			"    - tenant: globex\n      account: "+e2eMCPPushNoticeEmail+"\n", 1)

	const admins = "      admins:\n        - member\n"
	if got := strings.Count(body, admins); got != 1 {
		t.Fatalf("the e2e template holds %d acme administrator lists, want one", got)
	}
	body = strings.Replace(body, admins,
		admins+"        - "+e2eMCPPushNoticeEmail+"\n"+
			"    - name: globex\n      admins:\n        - operator@demo.test\n", 1)
	return body
}

// bearerTransport writes the case's access token onto every request the MCP
// client makes.
type bearerTransport struct {
	token string
	base  http.RoundTripper
}

func (t *bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header = r.Header.Clone()
	r.Header.Set("Authorization", "Bearer "+t.token)
	return t.base.RoundTrip(r)
}

// pushProgressLog collects the progress notifications the client receives,
// keyed by the token the call echoed.
type pushProgressLog struct {
	mu      sync.Mutex
	byToken map[string][]*mcpsdk.ProgressNotificationParams
}

func (l *pushProgressLog) handle(_ context.Context, req *mcpsdk.ProgressNotificationClientRequest) {
	if req.Params == nil {
		return
	}
	key := fmt.Sprint(req.Params.ProgressToken)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byToken == nil {
		l.byToken = make(map[string][]*mcpsdk.ProgressNotificationParams)
	}
	l.byToken[key] = append(l.byToken[key], req.Params)
}

func (l *pushProgressLog) wait(t *testing.T, token string, bound time.Duration) *mcpsdk.ProgressNotificationParams {
	t.Helper()
	deadline := time.Now().Add(bound)
	for {
		l.mu.Lock()
		got := append([]*mcpsdk.ProgressNotificationParams(nil), l.byToken[token]...)
		l.mu.Unlock()
		if len(got) > 0 {
			return got[0]
		}
		if time.Now().After(deadline) {
			t.Fatalf("no progress notification for token %q arrived within %s", token, bound)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (l *pushProgressLog) count(token string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.byToken[token])
}

// pushToolText returns the text content of a tool result.
func pushToolText(result *mcpsdk.CallToolResult) string {
	if result == nil {
		return ""
	}
	for _, content := range result.Content {
		if text, ok := content.(*mcpsdk.TextContent); ok {
			return text.Text
		}
	}
	return ""
}

// e2eMCPPushCall calls an ordinary (JSON) tool and answers its result.
func e2eMCPPushCall(t *testing.T, session *mcpsdk.ClientSession, name string) *mcpsdk.CallToolResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(20*time.Second))
	defer cancel()
	result, err := session.CallTool(ctx, &mcpsdk.CallToolParams{Name: name})
	if err != nil {
		t.Fatalf("calling %s: %v", name, err)
	}
	if result.IsError {
		t.Fatalf("calling %s answered an error result: %s", name, pushToolText(result))
	}
	return result
}

type e2eInboxMessage struct {
	ID      string         `json:"id"`
	TypeKey string         `json:"type_key"`
	Group   string         `json:"group"`
	Title   string         `json:"title"`
	Body    string         `json:"body"`
	Params  map[string]any `json:"params"`
	Link    string         `json:"link"`
}

type e2eInboxPage struct {
	Messages []e2eInboxMessage `json:"messages"`
	Total    int               `json:"total"`
}

func e2eMCPReadInbox(t *testing.T, session *mcpsdk.ClientSession) e2eInboxPage {
	t.Helper()
	var page e2eInboxPage
	text := pushToolText(e2eMCPPushCall(t, session, e2eMCPListTool))
	if err := json.Unmarshal([]byte(text), &page); err != nil {
		t.Fatalf("the %s result is not JSON: %v\n%s", e2eMCPListTool, err, text)
	}
	return page
}

// e2eMCPWaitForInbox polls the inbox until it holds at least want messages.
func e2eMCPWaitForInbox(t *testing.T, session *mcpsdk.ClientSession, want int) e2eInboxPage {
	t.Helper()
	deadline := time.Now().Add(e2eMCPPushWait())
	for {
		page := e2eMCPReadInbox(t, session)
		if page.Total >= want {
			return page
		}
		if time.Now().After(deadline) {
			t.Fatalf("the inbox holds %d messages after %s, want at least %d",
				page.Total, e2eMCPPushWait(), want)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func e2eMCPInboxIDs(page e2eInboxPage) map[string]bool {
	ids := make(map[string]bool, len(page.Messages))
	for _, message := range page.Messages {
		ids[message.ID] = true
	}
	return ids
}

func e2eMCPInboxMessageByID(page e2eInboxPage, id string) (e2eInboxMessage, bool) {
	for _, message := range page.Messages {
		if message.ID == id {
			return message, true
		}
	}
	return e2eInboxMessage{}, false
}

func e2eMCPUnreadCount(t *testing.T, session *mcpsdk.ClientSession) int {
	t.Helper()
	var unread struct {
		Unread int `json:"unread"`
	}
	text := pushToolText(e2eMCPPushCall(t, session, e2eMCPUnreadTool))
	if err := json.Unmarshal([]byte(text), &unread); err != nil {
		t.Fatalf("the %s result is not JSON: %v\n%s", e2eMCPUnreadTool, err, text)
	}
	return unread.Unread
}

// e2eMCPConnect connects an SDK client with the given bearer token and
// collects progress notifications keyed by token.
func e2eMCPConnect(t *testing.T, base, token string, log *pushProgressLog) *mcpsdk.ClientSession {
	t.Helper()
	client := mcpsdk.NewClient(
		&mcpsdk.Implementation{Name: "e2e-mcp-push", Version: "1"},
		&mcpsdk.ClientOptions{ProgressNotificationHandler: log.handle},
	)
	session, err := client.Connect(t.Context(), &mcpsdk.StreamableClientTransport{
		Endpoint:             base + e2eMCPPath,
		HTTPClient:           &http.Client{Transport: &bearerTransport{token: token, base: http.DefaultTransport}},
		DisableStandaloneSSE: true,
	}, &mcpsdk.ClientSessionOptions{ProtocolVersion: "2026-07-28"})
	if err != nil {
		t.Fatalf("connecting the MCP client: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// e2eMCPCallArgs calls a tool with explicit arguments under a short timeout.
func e2eMCPCallArgs(t *testing.T, session *mcpsdk.ClientSession, name string,
	args map[string]any, meta mcpsdk.Meta,
) *mcpsdk.CallToolResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(20*time.Second))
	defer cancel()
	result, err := session.CallTool(ctx, &mcpsdk.CallToolParams{
		Name: name, Arguments: args, Meta: meta,
	})
	if err != nil {
		t.Fatalf("calling %s: %v", name, err)
	}
	return result
}

type e2ePushOutcome struct {
	result *mcpsdk.CallToolResult
	err    error
}

// e2eMCPStreamCallArgs opens a push call with the given progress token.
func e2eMCPStreamCallArgs(t *testing.T, session *mcpsdk.ClientSession,
	token string,
) *mcpsdk.CallToolResult {
	t.Helper()
	return e2eMCPCallArgs(t, session, e2eMCPStreamTool, nil,
		mcpsdk.Meta{"progressToken": token})
}

// e2eMCPCancelOutcome checks that a cancelled call returned through its own
// cancellation, not another failure.
func e2eMCPCancelOutcome(t *testing.T, got e2ePushOutcome) {
	t.Helper()
	if got.err != nil {
		if !errors.Is(got.err, context.Canceled) &&
			!strings.Contains(got.err.Error(), context.Canceled.Error()) {
			t.Errorf("the cancelled push call returned %v, want a cancellation", got.err)
		}
		return
	}
	if got.result == nil {
		t.Fatal("the cancelled push call returned no result and no error")
	}
	if got.result.IsError {
		t.Errorf("the cancelled push call answered an error result: %s", pushToolText(got.result))
	}
}

// TestE2EPushToolDeliversInboxEvents holds the push tool end to end: a call
// carrying a progress token and using protocol 2026-07-28 forwards each inbox
// event as a progress notification, the message the event names is readable
// through the inbox tools with its fixture content and unread increment, a call
// without a token or with an undeclared tenant argument is refused before the
// subscription starts, closing the request ends the call without an error
// result, and reopening the call receives neither the old events nor the events
// published while it was closed.
func TestE2EPushToolDeliversInboxEvents(t *testing.T) {
	t.Parallel()
	base, child := e2eMCPRun(t, withMCPPushNotice, nil)
	e2eMCPNoWarning(t, child)

	token := e2eMCPToken(t, base, e2eMCPPushNoticeUser, e2eMCPPushNoticePassword, e2eMCPTenant)
	log := &pushProgressLog{}
	session := e2eMCPConnect(t, base, token, log)

	// A push call without a progress token is refused before any replay, so it
	// returns promptly instead of holding a stream open.
	refusedCtx, cancelRefused := context.WithTimeout(t.Context(), coretest.Scale(20*time.Second))
	refused, err := session.CallTool(refusedCtx, &mcpsdk.CallToolParams{Name: e2eMCPStreamTool})
	cancelRefused()
	if err != nil {
		t.Fatalf("the call without a progress token returned %v", err)
	}
	if !refused.IsError {
		t.Fatalf("the call without a progress token answered %+v, want an error result", refused)
	}
	if text := pushToolText(refused); !strings.Contains(text, "progress token") {
		t.Errorf("the refusal %q does not name the missing progress token", text)
	}

	// A tenant argument the tool does not declare is refused by argument
	// validation before any replay, and does not let the caller name a tenant.
	argRefused := e2eMCPCallArgs(t, session, e2eMCPListTool,
		map[string]any{"tenant": e2eMCPTenant}, nil)
	if !argRefused.IsError {
		t.Fatalf("naming tenant in the arguments answered %+v, want an error result", argRefused)
	}
	if text := pushToolText(argRefused); !strings.Contains(text, "not declared") {
		t.Errorf("the argument refusal %q does not name the undeclared tenant argument", text)
	}

	// Wait for a notice to exist before opening any push call, so the old event
	// can be recognised if a new call replays it.
	baselinePage := e2eMCPWaitForInbox(t, session, 1)
	baselineIDs := e2eMCPInboxIDs(baselinePage)
	baselineUnread := e2eMCPUnreadCount(t, session)

	// Subscribe and leave the call open while the fixture dispatches its next
	// window. The stream delivers only what is published after the connection
	// opens.
	callCtx, cancelCall := context.WithCancel(t.Context())
	defer cancelCall()
	done := make(chan e2ePushOutcome, 1)
	go func() {
		result, err := session.CallTool(callCtx, &mcpsdk.CallToolParams{
			Name: e2eMCPStreamTool,
			Meta: mcpsdk.Meta{"progressToken": e2eMCPPushToken},
		})
		done <- e2ePushOutcome{result: result, err: err}
	}()

	first := log.wait(t, e2eMCPPushToken, e2eMCPPushWait())
	if first.ProgressToken != e2eMCPPushToken {
		t.Errorf("the notification echoes the token %v, want %q", first.ProgressToken, e2eMCPPushToken)
	}
	if first.Progress != 1 {
		t.Errorf("the first notification carries progress %v, want 1", first.Progress)
	}
	meta, ok := first.Meta[e2eMCPSSEMetaKey].(map[string]any)
	if !ok {
		t.Fatalf("the notification carries no %s meta: %v", e2eMCPSSEMetaKey, first.Meta)
	}
	if event, _ := meta["event"].(string); event != "message" {
		t.Errorf("the notification names SSE event %v, want the stream's message event", meta["event"])
	}

	var payload struct {
		MessageID       string `json:"message_id"`
		RecipientUserID string `json:"recipient_user_id"`
		TypeKey         string `json:"type_key"`
	}
	if err := json.Unmarshal([]byte(first.Message), &payload); err != nil {
		t.Fatalf("the progress message is not the event's JSON data: %v\n%s", err, first.Message)
	}
	if payload.MessageID == "" {
		t.Errorf("the event data names no message_id: %s", first.Message)
	}
	if payload.RecipientUserID == "" {
		t.Errorf("the event data names no recipient_user_id: %s", first.Message)
	}
	if payload.TypeKey != demoNotificationTypeKey {
		t.Errorf("the event data names type_key %q, want the fixture's %q",
			payload.TypeKey, demoNotificationTypeKey)
	}
	if baselineIDs[payload.MessageID] {
		t.Errorf("the push call received the old message %q that existed before it opened",
			payload.MessageID)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(first.Message), &fields); err != nil {
		t.Fatalf("the progress message is not a JSON object: %v\n%s", err, first.Message)
	}
	if _, present := fields["tenant_id"]; present {
		t.Errorf("the event data carries a tenant_id key; the stream scopes the connection to "+
			"the tenant and does not repeat it in the frame: %s", first.Message)
	}

	page := e2eMCPReadInbox(t, session)
	message, found := e2eMCPInboxMessageByID(page, payload.MessageID)
	if !found {
		t.Fatalf("the inbox lists no message %q the push named; page total %d, messages %+v",
			payload.MessageID, page.Total, page.Messages)
	}
	if message.TypeKey != demoNotificationTypeKey {
		t.Errorf("the listed message %q names type_key %q, want %q",
			message.ID, message.TypeKey, demoNotificationTypeKey)
	}
	if message.Group != demoNotificationGroup {
		t.Errorf("the listed message %q names group %q, want %q",
			message.ID, message.Group, demoNotificationGroup)
	}
	if message.Link != "" {
		t.Errorf("the listed message %q carries link %q, want none", message.ID, message.Link)
	}
	if len(message.Params) != 1 || message.Params["to"] != e2eMCPPushNoticeEmail {
		t.Errorf("the listed message %q carries params %v, want only to=%q",
			message.ID, message.Params, e2eMCPPushNoticeEmail)
	}
	titleEN := e2eCatalogEntry(t, "en-US", "demo.notice.in_app.title")
	bodyEN := e2eCatalogEntry(t, "en-US", "demo.notice.in_app.body")
	titleZH := e2eCatalogEntry(t, "zh-CN", "demo.notice.in_app.title")
	bodyZH := e2eCatalogEntry(t, "zh-CN", "demo.notice.in_app.body")
	switch message.Title {
	case titleEN:
		if message.Body != bodyEN {
			t.Errorf("the listed message %q carries body %q, want the en-US body %q",
				message.ID, message.Body, bodyEN)
		}
	case titleZH:
		if message.Body != bodyZH {
			t.Errorf("the listed message %q carries body %q, want the zh-CN body %q",
				message.ID, message.Body, bodyZH)
		}
	default:
		t.Errorf("the listed message %q carries title %q, want the fixture's en-US %q or zh-CN %q",
			message.ID, message.Title, titleEN, titleZH)
	}
	if unread := e2eMCPUnreadCount(t, session); unread != baselineUnread+1 {
		t.Errorf("the unread count is %d after one notice landed over baseline %d, want %d",
			unread, baselineUnread, baselineUnread+1)
	}

	// Closing the request ends the call: the ToolHandler's context and the
	// replay context cancel, so the target stream stops. The call returns
	// through its cancellation, and the same session still serves the next
	// request. Establish the count baseline after the call has returned and the
	// in-flight notification handlers have settled.
	cancelCall()
	select {
	case got := <-done:
		e2eMCPCancelOutcome(t, got)
	case <-time.After(coretest.Scale(30 * time.Second)):
		t.Fatal("the cancelled push call did not return")
	}
	time.Sleep(200 * time.Millisecond)
	before := log.count(e2eMCPPushToken)

	// A notice dispatched while no push call is open reaches nobody. Poll the
	// inbox until that notice lands.
	closedPage := page
	deadline := time.Now().Add(e2eMCPPushWait())
	for {
		closedPage = e2eMCPReadInbox(t, session)
		if closedPage.Total > page.Total {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the inbox held no new notice after the push call was cancelled within %s",
				e2eMCPPushWait())
		}
		time.Sleep(200 * time.Millisecond)
	}
	if after := log.count(e2eMCPPushToken); after != before {
		t.Errorf("the cancelled push call received %d more progress notifications after the "+
			"request closed", after-before)
	}

	// Reopening the call does not replay the events published while it was
	// closed; it receives only the next window's event.
	closedIDs := e2eMCPInboxIDs(closedPage)
	reopenCtx, cancelReopen := context.WithCancel(t.Context())
	defer cancelReopen()
	reopened := make(chan e2ePushOutcome, 1)
	go func() {
		result, err := session.CallTool(reopenCtx, &mcpsdk.CallToolParams{
			Name: e2eMCPStreamTool,
			Meta: mcpsdk.Meta{"progressToken": e2eMCPPushToken2},
		})
		reopened <- e2ePushOutcome{result: result, err: err}
	}()
	second := log.wait(t, e2eMCPPushToken2, e2eMCPPushWait())
	var secondPayload struct {
		MessageID string `json:"message_id"`
	}
	if err := json.Unmarshal([]byte(second.Message), &secondPayload); err != nil {
		t.Fatalf("the reopened call's message is not JSON: %v\n%s", err, second.Message)
	}
	if closedIDs[secondPayload.MessageID] {
		t.Errorf("the reopened push call replayed the old message %q", secondPayload.MessageID)
	}
	cancelReopen()
	select {
	case got := <-reopened:
		e2eMCPCancelOutcome(t, got)
	case <-time.After(coretest.Scale(30 * time.Second)):
		t.Fatal("the reopened push call did not return after cancellation")
	}
}

// TestE2EPushToolsRefuseCallsWithoutABoundTenant checks that the inbox and
// push tools refuse a token with no bound tenant before any replay and without
// delivering any progress notification.
func TestE2EPushToolsRefuseCallsWithoutABoundTenant(t *testing.T) {
	t.Parallel()
	base, child := e2eMCPRun(t, withMCPPushNotice, nil)
	e2eMCPNoWarning(t, child)
	token := e2eMCPToken(t, base, e2eMCPPushNoticeUser, e2eMCPPushNoticePassword, "")
	log := &pushProgressLog{}
	session := e2eMCPConnect(t, base, token, log)

	for name, caseCall := range map[string]func() *mcpsdk.CallToolResult{
		"inbox listing": func() *mcpsdk.CallToolResult {
			return e2eMCPCallArgs(t, session, e2eMCPListTool, nil, nil)
		},
		"push subscription": func() *mcpsdk.CallToolResult {
			return e2eMCPCallArgs(t, session, e2eMCPStreamTool, nil,
				mcpsdk.Meta{"progressToken": "unbound-1"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			result := caseCall()
			if !result.IsError {
				t.Fatalf("the call answered %+v, want an error result", result)
			}
			if text := pushToolText(result); !strings.Contains(text, "no bound tenant") {
				t.Errorf("the refusal %q does not name the missing bound tenant", text)
			}
		})
	}
	if got := log.count("unbound-1"); got != 0 {
		t.Errorf("the refused push call delivered %d notifications, want none", got)
	}
}

// TestE2EPushToolEndsOnShutdownDrain checks that a push call opened against a
// running server ends during graceful shutdown with the empty success result,
// because the MCP endpoint drains and cancels the replay.
func TestE2EPushToolEndsOnShutdownDrain(t *testing.T) {
	t.Parallel()
	base, child := e2eMCPRun(t, withMCPPushNotice, nil)
	e2eMCPNoWarning(t, child)
	token := e2eMCPToken(t, base, e2eMCPPushNoticeUser, e2eMCPPushNoticePassword, e2eMCPTenant)
	log := &pushProgressLog{}
	session := e2eMCPConnect(t, base, token, log)

	callCtx, cancelCall := context.WithCancel(t.Context())
	defer cancelCall()
	done := make(chan e2ePushOutcome, 1)
	go func() {
		result, err := session.CallTool(callCtx, &mcpsdk.CallToolParams{
			Name: e2eMCPStreamTool,
			Meta: mcpsdk.Meta{"progressToken": e2eMCPDrainToken},
		})
		done <- e2ePushOutcome{result: result, err: err}
	}()
	_ = log.wait(t, e2eMCPDrainToken, e2eMCPPushWait())

	if err := child.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signalling the server to stop: %v", err)
	}
	drainBound := coretest.Scale(10 * time.Second)
	select {
	case got := <-done:
		if got.err != nil {
			t.Errorf("the drained push call returned %v, want the empty success result", got.err)
		}
		if got.result == nil {
			t.Fatal("the drained push call returned no result")
		}
		if got.result.IsError {
			t.Errorf("the drained push call answered an error result: %s", pushToolText(got.result))
		}
		if len(got.result.Content) != 0 {
			t.Errorf("the drained push call carries content: %v", got.result.Content)
		}
	case <-time.After(drainBound):
		t.Fatalf("the push call did not end within %s of the server beginning to drain", drainBound)
	}
	select {
	case <-child.done:
	case <-time.After(e2eMCPPushWait()):
		t.Fatal("the server did not exit after the drain completed")
	}
}

// rawPushCall opens a push tool call over the MCP endpoint and waits for the
// first target event to arrive as a progress notification, then closes the
// request. It proves the MCP request entered the endpoint and reached the
// target stream.
func rawPushCall(t *testing.T, mcpURL, token, progressToken string) {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      e2eMCPStreamTool,
			"arguments": map[string]any{},
			"_meta": map[string]any{
				"progressToken": progressToken,
				"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
				"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "e2e-push", "version": "1"},
				"io.modelcontextprotocol/clientCapabilities": map[string]any{},
			},
		},
	})
	if err != nil {
		t.Fatalf("encoding the push call: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, mcpURL, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("building the push call: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	req.Header.Set("Mcp-Method", "tools/call")
	req.Header.Set("Mcp-Name", e2eMCPStreamTool)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("opening the push call: %v", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("the push call answered %d, want 200:\n%s", res.StatusCode, body)
	}
	events := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(res.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data: ") {
				events <- line
				return
			}
		}
		close(events)
	}()
	select {
	case line, ok := <-events:
		if !ok {
			t.Fatalf("the push call closed before one progress notification arrived")
		}
		if !strings.Contains(line, progressToken) {
			t.Errorf("the first progress event %q does not echo token %q", line, progressToken)
		}
	case <-time.After(e2eMCPPushWait()):
		t.Fatal("the push call delivered no progress notification")
	}
	cancel()
}

// TestE2EPushCallsCountAgainstTheMCPEndpoint holds that one push call is one
// MCP request charged on the MCP endpoint once, and its replay into the target
// api endpoint is not charged again.
func TestE2EPushCallsCountAgainstTheMCPEndpoint(t *testing.T) {
	t.Parallel()
	var operatorSecret string
	base, _ := e2eMCPRun(t, withMCPPushNotice, func(t *testing.T, path string) {
		operatorSecret = seedE2EOperatorFactors(t, path)
	})
	operatorToken := signInWithTOTP(t, base, e2eOperatorUsername, e2eOperatorPassword, operatorSecret)
	token := e2eMCPToken(t, base, e2eMCPPushNoticeUser, e2eMCPPushNoticePassword, e2eMCPTenant)
	mcpURL := base + e2eMCPPath

	written := send(t, &http.Client{Timeout: probeTimeout()}, http.MethodPut,
		base+"/api/v1/system/settings/ratelimit/endpoint-limits?layer=global",
		map[string]any{"value": `{"mcp":{"limit":2},"api":{"limit":1}}`},
		map[string]string{"Authorization": "Bearer " + operatorToken})
	if written.status != http.StatusNoContent {
		t.Fatalf("writing the endpoint limits answered %d:\n%s", written.status, written.body)
	}

	rawPushCall(t, mcpURL, token, "rate-push")

	tool := e2eMCPCallTool(t, mcpURL, token)
	if tool.IsError {
		t.Fatalf("the ordinary tool call after one push call answered an error result, want a "+
			"success within the mcp limit of 2: %s", tool.Text)
	}
	status, body := e2eMCPPost(t, mcpURL, token, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      e2eMCPTool,
			"arguments": map[string]any{},
		},
	})
	if status != http.StatusTooManyRequests {
		t.Errorf("the MCP request past the mcp limit answered %d, want 429:\n%s", status, body)
	}

	if got, body := e2eMCPHTTPCall(t, base, token, e2eMCPTenant); got != http.StatusOK {
		t.Errorf("the direct HTTP call answered %d, want 200: the push replay must not charge "+
			"the api endpoint's quota\n%s", got, body)
	}
	if got, body := e2eMCPHTTPCall(t, base, token, e2eMCPTenant); got != http.StatusTooManyRequests {
		t.Errorf("the second direct HTTP call answered %d, want 429: the api limit of 1 must "+
			"apply to the HTTP endpoint too\n%s", got, body)
	}
}

// TestE2EPushInboxIsScopedToTheBoundTenant checks that a token bound to one
// tenant reads only that tenant's inbox messages: the acme and globex tokens of
// the same account receive different notices and each inbox holds only its own.
func TestE2EPushInboxIsScopedToTheBoundTenant(t *testing.T) {
	t.Parallel()
	base, child := e2eMCPRun(t, withMCPPushNotice, nil)
	e2eMCPNoWarning(t, child)

	acmeToken := e2eMCPToken(t, base, e2eMCPPushNoticeUser, e2eMCPPushNoticePassword, "acme")
	globexToken := e2eMCPToken(t, base, e2eMCPPushNoticeUser, e2eMCPPushNoticePassword, "globex")
	acmeSession := e2eMCPConnect(t, base, acmeToken, &pushProgressLog{})
	globexSession := e2eMCPConnect(t, base, globexToken, &pushProgressLog{})

	acmePage := e2eMCPWaitForInbox(t, acmeSession, 1)
	globexPage := e2eMCPWaitForInbox(t, globexSession, 1)
	acmeIDs := e2eMCPInboxIDs(acmePage)
	globexIDs := e2eMCPInboxIDs(globexPage)
	if len(acmeIDs) == 0 || len(globexIDs) == 0 {
		t.Fatalf("the inboxes hold %d acme and %d globex messages, want one in each",
			len(acmeIDs), len(globexIDs))
	}
	for id := range acmeIDs {
		if globexIDs[id] {
			t.Errorf("the message %q appears in both the acme and globex inboxes", id)
		}
	}
	for id := range globexIDs {
		if acmeIDs[id] {
			t.Errorf("the message %q appears in both the globex and acme inboxes", id)
		}
	}
}

// directSSEStream opens and then cancels a direct subscription to the same
// target SSE route a push call replays into.
func directSSEStream(t *testing.T, base, token, tenant string) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		base+"/api/v1/notifications/stream", nil)
	if err != nil {
		t.Fatalf("building the direct SSE request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Tenant", tenant)
	req.Header.Set("Accept", "text/event-stream")
	res, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("opening the direct SSE request: %v", err)
	}
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		t.Fatalf("the direct SSE request answered %d:\n%s", res.StatusCode, body)
	}
	cancel()
	_ = res.Body.Close()
}

// TestE2EPushCallAuditsLikeADirectSSECall enables the audit request capture for
// the notification stream route and checks that a push tool call writes the
// same audit row as a direct call to the same SSE route.
func TestE2EPushCallAuditsLikeADirectSSECall(t *testing.T) {
	t.Parallel()
	edit := func(t *testing.T, body string) string {
		t.Helper()
		body = withMCPPushNotice(t, body)
		return body + `
audit:
  journal:
    endpoints:
      - api
      - account
      - admin
    requests:
      - "GET /api/v1/notifications/stream"
`
	}
	base, child := e2eMCPRun(t, edit, nil)
	e2eMCPNoWarning(t, child)
	token := e2eMCPToken(t, base, e2eMCPPushNoticeUser, e2eMCPPushNoticePassword, e2eMCPTenant)
	operator := e2eBrowserSession(t, base, e2eOperatorUsername, e2eOperatorPassword)

	directSSEStream(t, base, token, e2eMCPTenant)
	rawPushCall(t, base+e2eMCPPath, token, "audit-push")

	const streamPath = "/api/v1/notifications/stream"
	deadline := time.Now().Add(e2eMCPPushWait())
	for {
		var rows []e2eMCPAuditRecord
		for _, row := range e2eMCPAuditRecords(t, operator, base, http.MethodGet) {
			if row.Object == streamPath {
				rows = append(rows, row)
			}
		}
		if len(rows) >= 2 {
			first, second := rows[0], rows[1]
			if first.Actor != second.Actor || first.Action != second.Action ||
				first.Object != second.Object || first.Outcome != second.Outcome {
				t.Errorf("the direct call's audit row %+v differs from the push call's %+v",
					first, second)
			}
			if first.Outcome != "200" {
				t.Errorf("the audit outcome is %q, want 200", first.Outcome)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the audit journal holds %d rows for %s within %s, want the direct and "+
				"push calls' rows", len(rows), streamPath, e2eMCPPushWait())
		}
		time.Sleep(200 * time.Millisecond)
	}
}
