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
	"sync"
	"time"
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
		if name == t.target.remainder {
			if !pathRemainderValue(literal) {
				return nil, refuseRemainderPathArgument(name)
			}
			continue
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
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return nil, refuse("the query argument %q is null", name)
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

// pathRemainderValue reports whether value can fill the trailing path parameter
// whose value may contain slashes: non-empty, with no empty segment and no
// directory step.
func pathRemainderValue(value string) bool {
	if value == "" {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func refuseRemainderPathArgument(name string) error {
	return refuse("the path argument %q is empty, has an empty segment, or has a directory step",
		name)
}

func escapePathRemainder(value string) string {
	segments := strings.Split(value, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	return strings.Join(segments, "/")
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
// cancel function must be called once the dispatch has returned.
func (t *tool) buildReplay(r *nethttp.Request, values map[string]json.RawMessage,
	tenantName string,
) (*nethttp.Request, context.CancelFunc, error) {
	path, escapedPath, err := t.replayPath(values, tenantName)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := replayContext(r.Context())
	replay := &nethttp.Request{
		Method: t.target.method,
		URL: &url.URL{
			Path:     path,
			RawPath:  escapedPath,
			RawQuery: t.replayQuery(values),
		},
		Header:     replayHeaders(r.Header),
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
// its segment-wise escaped form. Every placeholder in the template is filled
// once in a single pass, and an argument value is never searched for
// placeholders.
func (t *tool) replayPath(values map[string]json.RawMessage, tenantName string,
) (string, string, error) {
	decodedValues := make(map[string]string, len(t.target.pathParams))
	escapedValues := make(map[string]string, len(t.target.pathParams))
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
		remainder := name == t.target.remainder && (!t.tenanted || name != "tenant")
		if remainder {
			if !pathRemainderValue(value) {
				return "", "", refuseRemainderPathArgument(name)
			}
			decodedValues[name] = value
			escapedValues[name] = escapePathRemainder(value)
			continue
		}
		if !pathSegmentValue(value) {
			if t.tenanted && name == "tenant" {
				return "", "", refuse("the tenant name %q is empty, is a directory step, or "+
					"contains a slash", value)
			}
			return "", "", refuse("the path argument %q is empty, is a directory step, or "+
				"contains a slash", name)
		}
		decodedValues[name] = value
		escapedValues[name] = url.PathEscape(value)
	}
	return fillPathTemplate(t.target.path, decodedValues),
		fillPathTemplate(t.target.path, escapedValues), nil
}

// fillPathTemplate replaces each {name} placeholder that names an entry of
// values once, scanning the template alone so an inserted value is never
// rescanned.
func fillPathTemplate(template string, values map[string]string) string {
	var out strings.Builder
	rest := template
	for {
		open := strings.IndexByte(rest, '{')
		if open < 0 {
			out.WriteString(rest)
			return out.String()
		}
		closing := strings.IndexByte(rest[open+1:], '}')
		if closing < 0 {
			out.WriteString(rest)
			return out.String()
		}
		end := open + 1 + closing
		value, ok := values[rest[open+1:end]]
		if !ok {
			out.WriteByte('{')
			rest = rest[open+1:]
			continue
		}
		out.WriteString(rest[:open])
		out.WriteString(value)
		rest = rest[end+1:]
	}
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
// the hop-by-hop ones, and asks for application/json.
func replayHeaders(from nethttp.Header) nethttp.Header {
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
	header.Set("Accept", jsonMediaType)
	return header
}

// replayContext returns a context that keeps the MCP request's deadline and
// ends with its error and cause, exposing none of its values.
func replayContext(parent context.Context) (context.Context, context.CancelFunc) {
	followed, stop := endWith(context.Background(), parent)
	var ctx context.Context
	var cancel context.CancelFunc
	if deadline, ok := parent.Deadline(); ok {
		ctx, cancel = context.WithDeadline(followed, deadline)
	} else {
		ctx, cancel = context.WithCancel(followed)
	}
	return ctx, func() {
		cancel()
		stop()
	}
}

// endWith returns a context that carries valuesSource's values and
// deadlineSource's deadline and ends when deadlineSource or any of others
// ends, with that context's Err and context.Cause. Calling the returned stop
// function ends it with context.Canceled and stops the AfterFuncs it
// registered.
func endWith(valuesSource, deadlineSource context.Context, others ...context.Context) (context.Context, func()) {
	inner, innerCancel := context.WithCancelCause(context.WithoutCancel(valuesSource))
	e := &endedBy{
		deadlineSource: deadlineSource,
		inner:          inner,
		innerCancel:    innerCancel,
		done:           make(chan struct{}),
	}
	sources := append([]context.Context{deadlineSource}, others...)
	e.mu.Lock()
	for _, source := range sources {
		e.stops = append(e.stops, context.AfterFunc(source, func() {
			e.finish(source.Err(), context.Cause(source))
		}))
	}
	e.mu.Unlock()
	for _, source := range sources {
		if err := source.Err(); err != nil {
			e.finish(err, context.Cause(source))
			<-e.done
			break
		}
	}
	return e, func() { e.finish(context.Canceled, context.Canceled) }
}

// endedBy carries one context's values and another's deadline and ends with
// the error and cause of the first source to end.
type endedBy struct {
	deadlineSource context.Context
	inner          context.Context
	innerCancel    context.CancelCauseFunc
	done           chan struct{}

	mu        sync.Mutex
	err       error
	stops     []func() bool
	callbacks map[*endedByCallback]struct{}
}

// endedByCallback is one callback registered through endedBy.AfterFunc.
type endedByCallback struct {
	f func()
}

func (e *endedBy) finish(err, cause error) {
	e.mu.Lock()
	if e.err != nil {
		e.mu.Unlock()
		return
	}
	e.err = err
	stops := e.stops
	e.stops = nil
	callbacks := e.callbacks
	e.callbacks = nil
	e.mu.Unlock()

	e.innerCancel(cause)
	close(e.done)
	for _, stop := range stops {
		stop()
	}
	for callback := range callbacks {
		callback.f()
	}
}

// AfterFunc lets a context derived from e register with e instead of starting
// a goroutine to wait for e to end.
func (e *endedBy) AfterFunc(f func()) func() bool {
	callback := &endedByCallback{f: f}
	e.mu.Lock()
	if e.err != nil {
		e.mu.Unlock()
		go callback.f()
		return func() bool { return false }
	}
	if e.callbacks == nil {
		e.callbacks = make(map[*endedByCallback]struct{})
	}
	e.callbacks[callback] = struct{}{}
	e.mu.Unlock()
	return func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		if _, ok := e.callbacks[callback]; !ok {
			return false
		}
		delete(e.callbacks, callback)
		return true
	}
}

func (e *endedBy) Deadline() (time.Time, bool) { return e.deadlineSource.Deadline() }

func (e *endedBy) Done() <-chan struct{} { return e.done }

func (e *endedBy) Err() error {
	e.mu.Lock()
	err := e.err
	e.mu.Unlock()
	if err != nil {
		<-e.done
	}
	return err
}

func (e *endedBy) Value(key any) any { return e.inner.Value(key) }
