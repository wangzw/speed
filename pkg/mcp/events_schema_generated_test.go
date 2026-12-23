package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/mcp/events"
	"github.com/vislake/speed/pkg/mcp/eventsclient"
	"github.com/vislake/speed/pkg/mcp/eventsgen"
)

type generatedShippedArguments struct {
	Group string `json:"group" required:"true" description:"The order group."`
}

type generatedShippedPayload struct {
	OrderID string `json:"order_id" required:"true" description:"The order that shipped."`
}

// TestGeneratedEventSchemasAreDeclaredAndOpenASubscription checks that an
// assembly accepts an events.Type whose Arguments and Payload come from
// eventsgen.Schema, and that a streaming subscription with a declared argument
// opens.
func TestGeneratedEventSchemasAreDeclaredAndOpenASubscription(t *testing.T) {
	arguments, err := eventsgen.Schema(generatedShippedArguments{})
	if err != nil {
		t.Fatalf("generating the arguments schema: %v", err)
	}
	payload, err := eventsgen.Schema(generatedShippedPayload{})
	if err != nil {
		t.Fatalf("generating the payload schema: %v", err)
	}
	typ := eventTestValidType()
	typ.Name = "orders.generated_shipped"
	typ.Arguments = arguments
	typ.Payload = payload
	source := newFakeSource()

	a := newAssembly(t, startSections())
	a.reg.Register(core.Module{
		Name: "test.guard",
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			router, resolveErr := core.Resolve[speedhttp.Router](reg)
			if resolveErr != nil {
				return resolveErr
			}
			endpoint, endpointErr := router.Endpoint("mcp")
			if endpointErr != nil {
				return endpointErr
			}
			endpoint.Route(http.MethodGet, "/mcp/orders", func(c *gin.Context) {
				c.JSON(http.StatusOK, map[string]any{"ok": true})
			})
			return nil
		},
	})
	spec := eventTestBaseSpec(t)
	spec.Prefix = "mcp"
	registerEventOfferingModule(a.reg, "test.generated", []events.Type{typ},
		[]eventTestRegistration{{name: typ.Name, source: source}}, spec)

	err = a.drive(t, core.StageServe, withParticipants("test.generated", "test.guard"), nil,
		func(_ context.Context, reg *core.Registry) error {
			offered := eventProduct(t, reg).servers["agent"].events
			if len(offered) != 1 {
				t.Fatalf("the server offers %d event types, want 1", len(offered))
			}
			if string(offered[0].declared.Arguments) != string(arguments) {
				t.Errorf("the offered Arguments is\n%s\nwant\n%s",
					offered[0].declared.Arguments, arguments)
			}
			if string(offered[0].declared.Payload) != string(payload) {
				t.Errorf("the offered Payload is\n%s\nwant\n%s", offered[0].declared.Payload, payload)
			}

			streamCtx, cancel := context.WithTimeout(t.Context(), testWaitLimit())
			defer cancel()
			body := serveTestModernBody(t, "generated-1", eventsclient.MethodStream, map[string]any{
				"name":      typ.Name,
				"arguments": map[string]any{"group": "north"},
			}, nil)
			request, requestErr := http.NewRequestWithContext(streamCtx, http.MethodPost,
				a.baseURL(t, "backend")+"/mcp/agent", strings.NewReader(body))
			if requestErr != nil {
				return requestErr
			}
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Accept", "application/json, text/event-stream")
			for name, value := range serveTestModernHeaders(eventsclient.MethodStream, typ.Name) {
				request.Header.Set(name, value)
			}
			response, responseErr := http.DefaultClient.Do(request)
			if responseErr != nil {
				return responseErr
			}
			defer func() { _ = response.Body.Close() }()
			if response.StatusCode != http.StatusOK {
				return fmt.Errorf("events/stream answered %d", response.StatusCode)
			}
			active := serveTestSSEFrameFromReader(t, bufio.NewReader(response.Body))
			if active["method"] != "notifications/events/active" {
				t.Errorf("the stream's first frame is %v, want active", active)
			}
			_, recorded := source.recorded()
			if len(recorded) != 1 {
				t.Fatalf("the source opened %d times, want 1", len(recorded))
			}
			var got map[string]any
			if decodeErr := json.Unmarshal(recorded[0], &got); decodeErr != nil {
				t.Fatalf("decoding the source's arguments %s: %v", recorded[0], decodeErr)
			}
			if got["group"] != "north" {
				t.Errorf("the source received arguments %v, want group north", got)
			}
			return nil
		})
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
}
