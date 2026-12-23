package eventsclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	nethttp "net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	maxErrorBody    = 64 << 10
	mediaTypeJSON   = "application/json"
	mediaTypeStream = "text/event-stream"
)

// Implementation identifies the client implementation.
type Implementation struct {
	// Name is the implementation name; an empty Name omits the client info from requests.
	Name string
	// Version is the implementation version sent with Name.
	Version string
}

// Client lists and subscribes to the event types of one MCP server. Its fields
// are read on each call and must not change once calls begin. Its methods may
// be called concurrently. A Client must not be copied after its first use.
type Client struct {
	// URL is the MCP server's address.
	URL string
	// HTTP sends the requests; nil uses http.DefaultClient.
	HTTP *nethttp.Client
	// Info identifies the client in request metadata.
	Info Implementation
	// Header holds headers sent with every request, such as Authorization.
	// Fixed extension headers take precedence over entries here.
	Header nethttp.Header

	nextID atomic.Uint64
}

// ListResult is the answer of Client.List.
type ListResult struct {
	// Events are the event types the server offers.
	Events []EventType
	// NextCursor is the cursor of the next page; empty when there is no next page.
	NextCursor string
	// ResultType is the result's type.
	ResultType string
}

// EventType describes one event type the server offers.
type EventType struct {
	// Name is the event type's name.
	Name string
	// Title is the event type's short title.
	Title string
	// Description describes the event type.
	Description string
	// Delivery lists the delivery modes the server offers for this type.
	Delivery []string
	// InputSchema is the JSON Schema of the subscription arguments.
	InputSchema json.RawMessage
	// PayloadSchema is the JSON Schema of the event payload.
	PayloadSchema json.RawMessage
}

// StreamRequest describes a subscription to open.
type StreamRequest struct {
	// Name is the event type's name; the client also sends it in the Mcp-Name header.
	Name string
	// Arguments is the JSON object of subscription arguments; empty sends none.
	Arguments json.RawMessage
	// Cursor is the position to resume from; nil starts after all existing events.
	Cursor *string
	// MaxAge is the oldest allowed replay age; zero sends none and a negative value is an error.
	MaxAge time.Duration
	// Heartbeat is the suggested heartbeat interval; zero sends none, and a negative
	// value or a positive value below one millisecond is an error.
	Heartbeat time.Duration
}

type listParams struct {
	Meta   map[string]any `json:"_meta"`
	Cursor string         `json:"cursor,omitempty"`
}

type streamParams struct {
	Meta        map[string]any  `json:"_meta"`
	Name        string          `json:"name"`
	Arguments   json.RawMessage `json:"arguments,omitempty"`
	Cursor      *string         `json:"cursor,omitempty"`
	MaxAgeMs    *int64          `json:"maxAgeMs,omitempty"`
	HeartbeatMs *int64          `json:"heartbeatMs,omitempty"`
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      string `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

// List asks the server for its event types, sending cursor when it is not
// empty. A JSON-RPC error answer is an *RPCError and an answer that is not
// application/json is an *HTTPError; an answer that is not a valid events/list
// response, including an event stream, wraps ErrMalformed. List may be called
// concurrently.
func (c *Client) List(ctx context.Context, cursor string) (ListResult, error) {
	id := c.nextIDString()
	req, err := c.buildRequest(ctx, id, MethodList, "",
		listParams{Meta: c.meta(), Cursor: cursor})
	if err != nil {
		return ListResult{}, err
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return ListResult{}, fmt.Errorf("eventsclient: the events/list request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	mediaType := baseMediaType(resp.Header.Get("Content-Type"))
	if mediaType == mediaTypeStream {
		return ListResult{}, malformed("events/list was answered as an event stream")
	}
	if mediaType != mediaTypeJSON {
		errorBody, readErr := readErrorBody(resp.Body)
		if readErr != nil {
			return ListResult{}, fmt.Errorf("eventsclient: reading the events/list refusal: %w", readErr)
		}
		return ListResult{}, &HTTPError{
			Status: resp.StatusCode,
			Header: resp.Header.Clone(),
			Body:   errorBody,
		}
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return ListResult{}, fmt.Errorf("eventsclient: reading the events/list answer: %w", err)
	}
	result, rpcErr, err := decodeRPCEnvelope(body, id, resp.StatusCode)
	if rpcErr != nil {
		return ListResult{}, rpcErr
	}
	if err != nil {
		return ListResult{}, err
	}
	return decodeListResult(result)
}

// Stream opens an events/stream subscription and returns once the response
// headers arrive. A refusal before the stream opens is an *RPCError or an
// *HTTPError; a JSON answer that carries a result rather than an error wraps
// ErrMalformed. ctx governs the whole subscription and ends Next with an error
// wrapping ctx.Err(). A negative MaxAge, or a negative Heartbeat or one below a
// millisecond without being zero, fails before a request is sent. Stream may be
// called concurrently. Call Close when stopping before a Final frame or a
// terminal error.
func (c *Client) Stream(ctx context.Context, request StreamRequest) (*Subscription, error) {
	if err := validateStreamRequest(request); err != nil {
		return nil, err
	}
	id := c.nextIDString()
	params := streamParams{
		Meta: c.meta(),
		Name: request.Name,
	}
	if len(bytes.TrimSpace(request.Arguments)) > 0 {
		params.Arguments = request.Arguments
	}
	if request.Cursor != nil {
		cursor := *request.Cursor
		params.Cursor = &cursor
	}
	if request.MaxAge != 0 {
		ms := request.MaxAge.Milliseconds()
		params.MaxAgeMs = &ms
	}
	if request.Heartbeat != 0 {
		ms := request.Heartbeat.Milliseconds()
		params.HeartbeatMs = &ms
	}

	subCtx, cancel := context.WithCancel(ctx)
	req, err := c.buildRequest(subCtx, id, MethodStream, request.Name, params)
	if err != nil {
		cancel()
		return nil, err
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("eventsclient: the events/stream request failed: %w", err)
	}
	mediaType := baseMediaType(resp.Header.Get("Content-Type"))
	if mediaType == mediaTypeStream {
		return &Subscription{
			ctx:    ctx,
			cancel: cancel,
			body:   resp.Body,
			reader: bufio.NewReader(resp.Body),
			id:     id,
		}, nil
	}
	defer func() {
		_ = resp.Body.Close()
		cancel()
	}()
	if mediaType != mediaTypeJSON {
		errorBody, readErr := readErrorBody(resp.Body)
		if readErr != nil {
			return nil, fmt.Errorf("eventsclient: reading the events/stream refusal: %w", readErr)
		}
		return nil, &HTTPError{
			Status: resp.StatusCode,
			Header: resp.Header.Clone(),
			Body:   errorBody,
		}
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("eventsclient: reading the events/stream answer: %w", err)
	}
	_, rpcErr, err := decodeRPCEnvelope(body, id, resp.StatusCode)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if err != nil {
		return nil, err
	}
	return nil, malformed("events/stream answered with a result instead of an error")
}

func validateStreamRequest(request StreamRequest) error {
	if request.MaxAge < 0 {
		return fmt.Errorf("eventsclient: MaxAge must not be negative: %s", request.MaxAge)
	}
	if request.Heartbeat < 0 {
		return fmt.Errorf("eventsclient: Heartbeat must not be negative: %s", request.Heartbeat)
	}
	if request.Heartbeat > 0 && request.Heartbeat < time.Millisecond {
		return fmt.Errorf("eventsclient: Heartbeat must be at least 1ms when set: %s", request.Heartbeat)
	}
	return nil
}

func (c *Client) httpClient() *nethttp.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return nethttp.DefaultClient
}

func (c *Client) nextIDString() string {
	return "eventsclient-" + strconv.FormatUint(c.nextID.Add(1), 10)
}

func (c *Client) meta() map[string]any {
	meta := map[string]any{
		MetaProtocolVersion:    ProtocolVersion,
		MetaClientCapabilities: map[string]any{},
	}
	if c.Info.Name != "" {
		meta[MetaClientInfo] = map[string]string{
			"name":    c.Info.Name,
			"version": c.Info.Version,
		}
	}
	return meta
}

func (c *Client) buildRequest(ctx context.Context, id, method, name string, params any) (*nethttp.Request, error) {
	encoded, err := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	if err != nil {
		return nil, fmt.Errorf("eventsclient: encoding the %s request: %w", method, err)
	}
	req, err := nethttp.NewRequestWithContext(ctx, nethttp.MethodPost, c.URL, bytes.NewReader(encoded))
	if err != nil {
		return nil, fmt.Errorf("eventsclient: building the %s request: %w", method, err)
	}
	for key, values := range c.Header {
		req.Header[nethttp.CanonicalHeaderKey(key)] = slices.Clone(values)
	}
	req.Header.Set("Content-Type", mediaTypeJSON)
	req.Header.Set("Accept", mediaTypeJSON+", "+mediaTypeStream)
	req.Header.Set(HeaderProtocolVersion, ProtocolVersion)
	req.Header.Set(HeaderMethod, method)
	if method == MethodStream {
		req.Header.Set(HeaderName, encodeHeaderName(name))
	}
	return req, nil
}

func encodeHeaderName(name string) string {
	if plainHeaderValue(name) && !looksEncodedHeaderValue(name) {
		return name
	}
	return "=?base64?" + base64.StdEncoding.EncodeToString([]byte(name)) + "?="
}

func looksEncodedHeaderValue(value string) bool {
	return strings.HasPrefix(value, "=?base64?") && strings.HasSuffix(value, "?=")
}

func plainHeaderValue(value string) bool {
	if value == "" {
		return true
	}
	if value[0] == ' ' || value[len(value)-1] == ' ' {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < ' ' || value[i] > '~' {
			return false
		}
	}
	return true
}

func baseMediaType(value string) string {
	if parsed, _, err := mime.ParseMediaType(value); err == nil {
		return strings.ToLower(parsed)
	}
	return strings.ToLower(strings.TrimSpace(value))
}

func readErrorBody(body io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(body, maxErrorBody))
}

func decodeRPCEnvelope(body []byte, wantID string, status int) (json.RawMessage, *RPCError, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, nil, malformed("the answer is not a JSON object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil, nil, malformed(fmt.Sprintf("decoding the answer: %v", err))
	}
	if err := checkJSONRPCVersion(fields); err != nil {
		return nil, nil, err
	}
	if err := checkResponseID(fields["id"], wantID); err != nil {
		return nil, nil, err
	}
	errorRaw, hasError := fields["error"]
	resultRaw, hasResult := fields["result"]
	switch {
	case hasError && hasResult:
		return nil, nil, malformed("the answer carries both a result and an error")
	case hasError:
		rpcErr, err := decodeRPCError(errorRaw, status)
		if err != nil {
			return nil, nil, err
		}
		return nil, rpcErr, nil
	case hasResult:
		return cloneRaw(resultRaw), nil, nil
	default:
		return nil, nil, malformed("the answer carries neither a result nor an error")
	}
}

func checkJSONRPCVersion(fields map[string]json.RawMessage) error {
	raw, ok := fields["jsonrpc"]
	if !ok {
		return malformed("the answer carries no jsonrpc version")
	}
	version, ok := decodeString(raw)
	if !ok || version != "2.0" {
		return malformed("the answer's jsonrpc version is not 2.0")
	}
	return nil
}

func checkResponseID(raw json.RawMessage, wantID string) error {
	id, ok := decodeString(raw)
	if !ok {
		return malformed("the answer carries no string request id")
	}
	if id != wantID {
		return malformed(fmt.Sprintf("the answer answers id %q, not %q", id, wantID))
	}
	return nil
}

func decodeRPCError(raw json.RawMessage, status int) (*RPCError, error) {
	code, message, data, err := decodeRPCErrorFields(raw)
	if err != nil {
		return nil, err
	}
	return &RPCError{Status: status, Code: code, Message: message, Data: data}, nil
}

func decodeRPCErrorFields(raw json.RawMessage) (int, string, json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return 0, "", nil, malformed("the JSON-RPC error is not an object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return 0, "", nil, malformed(fmt.Sprintf("decoding the JSON-RPC error: %v", err))
	}
	codeRaw, ok := fields["code"]
	if !ok {
		return 0, "", nil, malformed("the JSON-RPC error carries no code")
	}
	code, ok := decodeInt(codeRaw)
	if !ok {
		return 0, "", nil, malformed("the JSON-RPC error code is not an integer")
	}
	messageRaw, ok := fields["message"]
	if !ok {
		return 0, "", nil, malformed("the JSON-RPC error carries no message")
	}
	message, ok := decodeString(messageRaw)
	if !ok {
		return 0, "", nil, malformed("the JSON-RPC error message is not a string")
	}
	var data json.RawMessage
	if rawData, ok := fields["data"]; ok {
		data = cloneRaw(rawData)
	}
	return code, message, data, nil
}

func decodeListResult(raw json.RawMessage) (ListResult, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ListResult{}, malformed("the events/list result is not an object")
	}
	var wire struct {
		Events []struct {
			Name          string          `json:"name"`
			Title         string          `json:"title"`
			Description   string          `json:"description"`
			Delivery      []string        `json:"delivery"`
			InputSchema   json.RawMessage `json:"inputSchema"`
			PayloadSchema json.RawMessage `json:"payloadSchema"`
		} `json:"events"`
		NextCursor string `json:"nextCursor"`
		ResultType string `json:"resultType"`
	}
	if err := json.Unmarshal(trimmed, &wire); err != nil {
		return ListResult{}, malformed(fmt.Sprintf("decoding the events/list result: %v", err))
	}
	result := ListResult{
		Events:     make([]EventType, len(wire.Events)),
		NextCursor: wire.NextCursor,
		ResultType: wire.ResultType,
	}
	for i, event := range wire.Events {
		result.Events[i] = EventType{
			Name:          event.Name,
			Title:         event.Title,
			Description:   event.Description,
			Delivery:      slices.Clone(event.Delivery),
			InputSchema:   cloneRaw(event.InputSchema),
			PayloadSchema: cloneRaw(event.PayloadSchema),
		}
	}
	return result, nil
}

func decodeString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", false
	}
	return value, true
}

func decodeInt(raw json.RawMessage) (int, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || (trimmed[0] != '-' && (trimmed[0] < '0' || trimmed[0] > '9')) {
		return 0, false
	}
	var value int
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return 0, false
	}
	return value, true
}

func cloneRaw(raw json.RawMessage) json.RawMessage {
	if raw == nil {
		return nil
	}
	return append(json.RawMessage(nil), raw...)
}

func malformed(detail string) error {
	return fmt.Errorf("%w: %s", ErrMalformed, detail)
}
