package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	nethttp "net/http"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	speedhttp "github.com/vislake/speed/pkg/http"
)

// errResultTooLarge is what a write past the result cap returns.
var errResultTooLarge = errors.New("mcp: the replay response body exceeds the result cap")

// resultRecorder records one replay's status, headers and body, keeping at most
// limit bytes of the body. It offers neither Flusher nor Hijacker.
type resultRecorder struct {
	limit     int64
	header    nethttp.Header
	body      bytes.Buffer
	status    int
	wrote     bool
	overLimit bool
}

func newResultRecorder(limit int64) *resultRecorder {
	return &resultRecorder{limit: limit, header: make(nethttp.Header)}
}

func (w *resultRecorder) Header() nethttp.Header { return w.header }

func (w *resultRecorder) WriteHeader(status int) {
	if w.wrote {
		return
	}
	w.wrote = true
	w.status = status
}

func (w *resultRecorder) Write(p []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(nethttp.StatusOK)
	}
	remaining := w.limit - int64(w.body.Len())
	if remaining <= 0 {
		w.overLimit = true
		return 0, errResultTooLarge
	}
	if int64(len(p)) > remaining {
		w.overLimit = true
		n, _ := w.body.Write(p[:remaining])
		return n, errResultTooLarge
	}
	return w.body.Write(p)
}

func (w *resultRecorder) overflowed() bool { return w.overLimit }

// errorResult is a tool result that reports a failure in text.
func errorResult(text string) *mcpsdk.CallToolResult {
	return &mcpsdk.CallToolResult{
		IsError: true,
		Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: text}},
	}
}

// callResult turns one recorded replay into a tool result.
func (t *tool) callResult(recorder *resultRecorder) *mcpsdk.CallToolResult {
	if recorder.overflowed() {
		return errorResult(fmt.Sprintf(
			"the response body exceeds the result limit of %d bytes", recorder.limit))
	}
	status := recorder.status
	body := recorder.body.Bytes()
	if status < 200 || status > 299 {
		if len(body) == 0 {
			return errorResult(fmt.Sprintf("%d %s", status, nethttp.StatusText(status)))
		}
		return errorResult(string(body))
	}
	if len(body) == 0 {
		return &mcpsdk.CallToolResult{}
	}
	result := &mcpsdk.CallToolResult{
		Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: string(body)}},
	}
	if t.def.OutputSchema != nil {
		var structured any
		if err := json.Unmarshal(body, &structured); err == nil {
			result.StructuredContent = structured
		}
	}
	return result
}

// dispatchRefusalResult turns a refused dispatch into the 503 problem document
// the tool result carries.
func dispatchRefusalResult(err error) *mcpsdk.CallToolResult {
	problem := speedhttp.Problem{
		Status: nethttp.StatusServiceUnavailable,
		Detail: err.Error(),
	}
	return errorResult(problemDocument(problem))
}

type problemDocumentBody struct {
	Type     string `json:"type"`
	Title    string `json:"title,omitempty"`
	Status   int    `json:"status"`
	Detail   string `json:"detail,omitempty"`
	Instance string `json:"instance,omitempty"`
}

// problemDocument renders p the way pkg/http's default error responder does.
func problemDocument(p speedhttp.Problem) string {
	body := problemDocumentBody{
		Type:     p.Type,
		Title:    p.Title,
		Status:   p.Status,
		Detail:   p.Detail,
		Instance: p.Instance,
	}
	if body.Type == "" {
		body.Type = "about:blank"
	}
	if body.Title == "" {
		body.Title = nethttp.StatusText(p.Status)
	}
	encoded, _ := json.Marshal(body)
	return string(encoded)
}
