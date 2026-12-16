package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	nethttp "net/http"
	"net/url"
	"strings"

	speedhttp "github.com/vislake/speed/pkg/http"
)

// replayRefusal is a tool call that stops before any HTTP request is made. Its
// text is the tool result's text.
type replayRefusal struct{ text string }

func (e *replayRefusal) Error() string { return e.text }

func refuse(format string, args ...any) error {
	return &replayRefusal{text: fmt.Sprintf(format, args...)}
}

// argumentValues checks one call's arguments by the declared properties and the
// path/query scalar rules and returns them by name. A call that breaks those
// rules is refused before any replay; body validation belongs to the operation's
// HTTP binding.
func (t *tool) argumentValues(args json.RawMessage) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(args)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = []byte("{}")
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &values); err != nil {
		return nil, refuse("the arguments are not one JSON object: %v", err)
	}
	properties := t.inputProperties()
	for name := range values {
		if _, declared := properties[name]; !declared {
			return nil, refuse("the argument %q is not declared by the tool", name)
		}
	}
	for _, name := range t.target.pathParams {
		if t.tenanted && name == "tenant" {
			continue
		}
		raw, present := values[name]
		if !present {
			return nil, refuse("the required path argument %q is missing", name)
		}
		literal, scalar := scalarLiteral(raw)
		if !scalar {
			return nil, refuse("the path argument %q is not a string, number or boolean", name)
		}
		if !pathSegmentValue(literal) {
			return nil, refuse("the path argument %q is empty, is a directory step, or "+
				"contains a slash", name)
		}
	}
	for _, name := range t.target.query {
		raw, present := values[name]
		if !present {
			continue
		}
		if _, scalar := scalarLiteral(raw); scalar {
			continue
		}
		if !t.queryTakesArray(name) {
			return nil, refuse("the query argument %q is declared a scalar and cannot be "+
				"an array", name)
		}
		if _, array := scalarArray(raw); !array {
			return nil, refuse("the query argument %q is not an array of scalars", name)
		}
	}
	return values, nil
}

// pathSegmentValue reports whether value can fill one path segment without
// changing the route the entry selects.
func pathSegmentValue(value string) bool {
	return value != "" && value != "." && value != ".." && !strings.Contains(value, "/")
}

// queryTakesArray reports whether the input schema declares the query parameter
// name as an array.
func (t *tool) queryTakesArray(name string) bool {
	return t.schemaType(t.inputProperties()[name]) == "array"
}

// schemaType returns the JSON Schema type of a property schema, following a
// local $defs reference.
func (t *tool) schemaType(value any) string {
	for range 8 {
		schema, ok := value.(map[string]any)
		if !ok {
			return ""
		}
		ref, ok := schema["$ref"].(string)
		if !ok {
			kind, _ := schema["type"].(string)
			return kind
		}
		def, local := strings.CutPrefix(ref, "#/$defs/")
		if !local {
			return ""
		}
		root, _ := t.def.InputSchema.(map[string]any)
		defs, _ := root["$defs"].(map[string]any)
		value = defs[def]
	}
	return ""
}

// inputProperties returns the properties of the tool's input schema.
func (t *tool) inputProperties() map[string]any {
	schema, ok := t.def.InputSchema.(map[string]any)
	if !ok {
		return nil
	}
	properties, _ := schema["properties"].(map[string]any)
	return properties
}

// scalarLiteral returns the text of a JSON string, number or boolean. Numbers
// are written as they appear in the arguments.
func scalarLiteral(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", false
	}
	switch trimmed[0] {
	case '"':
		var value string
		if err := json.Unmarshal(trimmed, &value); err != nil {
			return "", false
		}
		return value, true
	case 't', 'f':
		var value bool
		if err := json.Unmarshal(trimmed, &value); err != nil {
			return "", false
		}
		if value {
			return "true", true
		}
		return "false", true
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		if !json.Valid(trimmed) {
			return "", false
		}
		return string(trimmed), true
	}
	return "", false
}

// scalarArray returns the texts of a JSON array of scalars.
func scalarArray(raw json.RawMessage) ([]string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, false
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, false
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		value, ok := scalarLiteral(item)
		if !ok {
			return nil, false
		}
		out = append(out, value)
	}
	return out, true
}

// buildReplay constructs the HTTP request one tool call makes. The returned
// cancel function must be called once the dispatch has returned. A push replay
// asks for text/event-stream and is canceled when the MCP endpoint drains.
func (t *tool) buildReplay(r *nethttp.Request, values map[string]json.RawMessage,
	tenantName string, stream bool,
) (*nethttp.Request, context.CancelFunc, error) {
	path, escapedPath, err := t.replayPath(values, tenantName)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := replayContext(r.Context())
	if stream {
		watchDraining(r.Context(), ctx, cancel)
	}
	accept := jsonMediaType
	if stream {
		accept = "text/event-stream"
	}
	replay := &nethttp.Request{
		Method: t.target.method,
		URL: &url.URL{
			Path:     path,
			RawPath:  escapedPath,
			RawQuery: t.replayQuery(values),
		},
		Header:     replayHeaders(r.Header, accept),
		Host:       r.Host,
		RemoteAddr: r.RemoteAddr,
		TLS:        r.TLS,
		Proto:      r.Proto,
		ProtoMajor: r.ProtoMajor,
		ProtoMinor: r.ProtoMinor,
	}
	replay = replay.WithContext(ctx)
	if t.target.body {
		replay.Header.Set("Content-Type", "application/json")
	}
	if raw, present := values["body"]; present &&
		!bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		body := append([]byte(nil), raw...)
		replay.Body = io.NopCloser(bytes.NewReader(body))
		replay.ContentLength = int64(len(body))
	}
	return replay, cancel, nil
}

// replayPath fills the tool's path template and returns the decoded path and
// its segment-wise escaped form. Each value fills one segment.
func (t *tool) replayPath(values map[string]json.RawMessage, tenantName string,
) (string, string, error) {
	path := t.target.path
	escaped := t.target.path
	for _, name := range t.target.pathParams {
		var value string
		if t.tenanted && name == "tenant" {
			value = tenantName
		} else {
			raw, present := values[name]
			if !present {
				return "", "", refuse("the required path argument %q is missing", name)
			}
			literal, scalar := scalarLiteral(raw)
			if !scalar {
				return "", "", refuse("the path argument %q is not a string, number or boolean",
					name)
			}
			value = literal
		}
		if !pathSegmentValue(value) {
			if t.tenanted && name == "tenant" {
				return "", "", refuse("the tenant name %q is empty, is a directory step, or "+
					"contains a slash", value)
			}
			return "", "", refuse("the path argument %q is empty, is a directory step, or "+
				"contains a slash", name)
		}
		path = strings.ReplaceAll(path, "{"+name+"}", value)
		escaped = strings.ReplaceAll(escaped, "{"+name+"}", url.PathEscape(value))
	}
	return path, escaped, nil
}

// replayQuery writes each scalar query argument once and each array argument
// once per element.
func (t *tool) replayQuery(values map[string]json.RawMessage) string {
	query := url.Values{}
	for _, name := range t.target.query {
		raw, present := values[name]
		if !present {
			continue
		}
		if literal, scalar := scalarLiteral(raw); scalar {
			query.Add(name, literal)
			continue
		}
		if !t.queryTakesArray(name) {
			continue
		}
		items, _ := scalarArray(raw)
		for _, item := range items {
			query.Add(name, item)
		}
	}
	return query.Encode()
}

// mcpMessageHeaders describe the MCP message itself and do not reach the replay.
var mcpMessageHeaders = []string{
	"Content-Type", "Content-Length", "Content-Encoding", "Accept", "Accept-Encoding",
	"Last-Event-ID",
}

// hopByHopHeaders are the connection-specific headers the replay drops.
var hopByHopHeaders = []string{
	"Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "TE", "Trailer",
	"Transfer-Encoding", "Upgrade", "Connection",
}

// replayHeaders copies the MCP request's headers, drops the MCP message's and
// the hop-by-hop ones, and asks for the media type accept.
func replayHeaders(from nethttp.Header, accept string) nethttp.Header {
	header := from.Clone()
	for _, connection := range header.Values("Connection") {
		for _, name := range strings.Split(connection, ",") {
			if name = strings.TrimSpace(name); name != "" {
				header.Del(name)
			}
		}
	}
	for _, name := range hopByHopHeaders {
		header.Del(name)
	}
	for _, name := range mcpMessageHeaders {
		header.Del(name)
	}
	for name := range header {
		if strings.HasPrefix(strings.ToLower(name), "mcp-") {
			delete(header, name)
		}
	}
	header.Set("Accept", accept)
	return header
}

// watchDraining cancels the replay when the MCP endpoint serving the request
// begins draining. The goroutine ends with either signal, so a drained call
// does not hold the drain open.
func watchDraining(parent context.Context, replay context.Context, cancel context.CancelFunc) {
	draining := speedhttp.Draining(parent)
	if draining == nil {
		return
	}
	go func() {
		select {
		case <-draining:
			cancel()
		case <-replay.Done():
		}
	}()
}

// replayContext returns a context that follows the MCP request's cancellation
// and deadline and exposes none of its values.
func replayContext(parent context.Context) (context.Context, context.CancelFunc) {
	var ctx context.Context
	var cancel context.CancelFunc
	if deadline, ok := parent.Deadline(); ok {
		ctx, cancel = context.WithDeadline(context.Background(), deadline)
	} else {
		ctx, cancel = context.WithCancel(context.Background())
	}
	stop := context.AfterFunc(parent, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}
