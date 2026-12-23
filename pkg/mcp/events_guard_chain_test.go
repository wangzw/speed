package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	nethttp "net/http"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/authz/authztest"
	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/mcp"
	"github.com/vislake/speed/pkg/mcp/events"
)

type guardCheckRecord struct {
	path  string
	event string
	ok    bool
}

type guardCheckRecorder struct {
	mu      sync.Mutex
	records []guardCheckRecord
}

func (r *guardCheckRecorder) record(path, event string, ok bool) {
	r.mu.Lock()
	r.records = append(r.records, guardCheckRecord{path: path, event: event, ok: ok})
	r.mu.Unlock()
}

func (r *guardCheckRecorder) all() []guardCheckRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]guardCheckRecord(nil), r.records...)
}

type guardCheckSource struct {
	*chainEventStore

	mu        sync.Mutex
	openEvent string
	openOK    bool
	openSeen  bool
}

func (s *guardCheckSource) Open(ctx context.Context, caller events.Caller,
	arguments json.RawMessage,
) (events.Stream, error) {
	event, ok := mcp.GuardCheckOf(ctx)
	s.mu.Lock()
	s.openEvent, s.openOK, s.openSeen = event, ok, true
	s.mu.Unlock()
	return s.chainEventStore.Open(ctx, caller, arguments)
}

func (s *guardCheckSource) openCheck() (event string, ok, seen bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.openEvent, s.openOK, s.openSeen
}

func guardCheckModule(source events.Source, recorder *guardCheckRecorder) core.Module {
	typ := events.Type{
		Name:        chainEventName,
		Title:       "A notice",
		Description: "A notice for the caller.",
		Servers:     []string{"agent"},
		Arguments: json.RawMessage(
			`{"type":"object","properties":{"task":{"type":"string"}},"required":["task"]}`),
		Payload: json.RawMessage(`{"type":"object","properties":{"n":{"type":"number"}}}`),
		Guard:   "tasks.get",
	}
	return core.Module{
		Name:      "test.events",
		Requires:  []core.Requirement{{Token: (*events.Registry)(nil), Optional: true}},
		Resources: []any{typ},
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			router, err := core.Resolve[speedhttp.Router](reg)
			if err != nil {
				return err
			}
			endpoint, err := router.Endpoint("api")
			if err != nil {
				return err
			}
			endpoint.Use(speedhttp.Middleware{
				Name:  "test.guard-check",
				Stage: speedhttp.StageObserve,
				Handler: func(c *gin.Context) {
					event, ok := mcp.GuardCheckOf(c.Request.Context())
					recorder.record(c.Request.URL.Path, event, ok)
					c.Next()
				},
			})
			registry, err := core.Resolve[events.Registry](reg)
			if err != nil {
				if errors.Is(err, core.ErrMissingProvider) {
					return nil
				}
				return err
			}
			return registry.Register(chainEventName, source)
		},
	}
}

// TestChainGuardReplayCarriesTheGuardCheckMark checks that the guard endpoint's
// middleware sees the event type's name and true on the opening and a periodic
// guard replay, and "", false on a tool-call replay, a direct request, and the
// source's Open context.
func TestChainGuardReplayCarriesTheGuardCheckMark(t *testing.T) {
	store := newChainEventStore()
	source := &guardCheckSource{chainEventStore: store}
	recorder := &guardCheckRecorder{}
	enforcer := authztest.NewEnforcer()
	enforcer.Answer(func(q authz.Query) bool { return q.Action == "read" })
	guardEvery := 100 * time.Millisecond
	mcpModule := mcp.ModuleWithGuardEvery(guardEvery)
	setup := chainSetup{
		modules:   []core.Module{guardCheckModule(source, recorder)},
		mcpModule: &mcpModule,
		enforcer:  enforcer,
	}
	assemblyWithSetup(t, setup,
		func(t *testing.T, _ context.Context, _ *core.Registry, apiAddress, mcpAddress string,
			_ *syncBuffer,
		) {
			stream := openChainSSE(t, mcpAddress, "alice", "guard-mark-1", chainEventName,
				chainEventArguments(), nil)
			_ = stream.next(t)
			chainWaitFor(t, "an opening and a periodic guard run", func() bool {
				return len(enforcer.Asked()) >= 2
			})
			stream.Close()
			chainWaitFor(t, "the source stream to close", func() bool {
				return store.closeCount() >= 1
			})

			attached := session(t, mcpAddress, "alice")
			result := call(t, attached, "tasks.get", map[string]any{"task": "42"})
			if result.IsError {
				t.Fatalf("the tool call is an error: %s", resultText(t, result))
			}
			directReply := direct(t, apiAddress, "/api/v1/tenants/acme/tasks/42", "alice", "acme")
			if directReply.status != nethttp.StatusOK {
				t.Fatalf("the direct call answered %d: %s", directReply.status, directReply.body)
			}

			const taskPath = "/api/v1/tenants/acme/tasks/42"
			records := recorder.all()
			if len(records) < 4 {
				t.Fatalf("the api middleware recorded %d requests, want at least four: %+v",
					len(records), records)
			}
			guards := 0
			for i, record := range records {
				if record.path != taskPath {
					t.Errorf("record %d is for path %q, want %q", i, record.path, taskPath)
				}
				if i < len(records)-2 {
					guards++
					if record.event != chainEventName || !record.ok {
						t.Errorf("guard replay %d recorded %q, %v, want %q, true",
							i, record.event, record.ok, chainEventName)
					}
					continue
				}
				if record.event != "" || record.ok {
					t.Errorf("non-guard request %d recorded %q, %v, want \"\", false",
						i, record.event, record.ok)
				}
			}
			if guards < 2 {
				t.Errorf("only %d guard replays were recorded, want the opening and a periodic run",
					guards)
			}
			event, ok, seen := source.openCheck()
			if !seen {
				t.Fatal("the source's Open was not called")
			}
			if event != "" || ok {
				t.Errorf("the source's Open ctx recorded %q, %v, want \"\", false", event, ok)
			}
		})
}
