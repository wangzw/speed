package http

import (
	"bytes"
	"log/slog"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/log"
)

// TestTheAccessLogCarriesTheFieldsAnInnerLayerBound pins why the access log reads c.Request again
// after c.Next.
func TestTheAccessLogCarriesTheFieldsAnInnerLayerBound(t *testing.T) {
	var buf bytes.Buffer
	injected := slog.New(slog.NewTextHandler(&buf, nil))
	logger, _ := newRecordingLogger()
	handler := mustAssemble(t, testSettings("public"), injected, logger, func(e Endpoint) {
		e.Use(Middleware{Name: "binder", Stage: StageObserve, Handler: func(c *gin.Context) {
			c.Request = c.Request.WithContext(log.WithAttrs(c.Request.Context(),
				"trace_id", "trace-abc123", "span_id", "span-def456"))
			c.Next()
		}})
		e.Route("GET", "/things", filler)
	})

	serveOnce(handler, nethttp.MethodGet, "/things")

	out := buf.String()
	mustContain(t, out, `msg="an HTTP request was served"`, "the access log's record")
	mustContain(t, out, "trace_id=trace-abc123", "the trace identifier the inner layer bound")
	mustContain(t, out, "span_id=span-def456", "the span identifier the inner layer bound")
}

// TestTheAccessLogNamesTheEntryEndpointOfADerivedRequest checks the entry_endpoint
// attribute: present for a derived request and absent for a socket request or no record.
func TestTheAccessLogNamesTheEntryEndpointOfADerivedRequest(t *testing.T) {
	for _, c := range []struct {
		name  string
		set   bool
		entry Entry
		want  string
	}{
		{"no record", false, Entry{}, ""},
		{"a socket request", true, Entry{Endpoint: "public"}, ""},
		{"a derived request", true, Entry{Endpoint: "web", Derived: true}, "web"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			injected := slog.New(slog.NewTextHandler(&buf, nil))
			logger, _ := newRecordingLogger()
			handler := mustAssemble(t, testSettings("public"), injected, logger, func(e Endpoint) {
				e.Route("GET", "/things", filler)
			})

			request := httptest.NewRequest(nethttp.MethodGet, "/things", nil)
			if c.set {
				request = request.WithContext(withEntry(request.Context(), c.entry))
			}
			handler.ServeHTTP(httptest.NewRecorder(), request)

			out := buf.String()
			if c.want == "" {
				if strings.Contains(out, "entry_endpoint") {
					t.Errorf("the access log names an entry endpoint: %s", out)
				}
				return
			}
			mustContain(t, out, "entry_endpoint="+c.want, "the entry endpoint of the derived request")
		})
	}
}

// TestAnsweredWithFoldsAnInformationalStatus pins the status the access log records for a response
// that ends without a final status.
func TestAnsweredWithFoldsAnInformationalStatus(t *testing.T) {
	for _, c := range []struct{ status, want int }{
		{nethttp.StatusEarlyHints, nethttp.StatusOK},
		{nethttp.StatusProcessing, nethttp.StatusOK},
		{nethttp.StatusSwitchingProtocols, nethttp.StatusSwitchingProtocols},
		{nethttp.StatusOK, nethttp.StatusOK},
		{nethttp.StatusNotFound, nethttp.StatusNotFound},
	} {
		if got := answeredWith(c.status); got != c.want {
			t.Errorf("answeredWith(%d) is %d, want %d", c.status, got, c.want)
		}
	}
}
