package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/mcp/events"
)

type (
	mcpChainContextKey struct{}
	apiChainContextKey struct{}
)

const (
	mcpChainContextValue = "stored by the mcp endpoint chain"
	apiChainContextValue = "stored by the api endpoint chain"
)

type chainContextObservation struct {
	mcpValue    string
	hasMCP      bool
	apiValue    string
	hasAPI      bool
	account     authn.AccountID
	hasIdentity bool
	draining    <-chan struct{}
}

func observeChainContext(ctx context.Context) chainContextObservation {
	mcpValue, hasMCP := ctx.Value(mcpChainContextKey{}).(string)
	apiValue, hasAPI := ctx.Value(apiChainContextKey{}).(string)
	identity, hasIdentity := authn.FromContext(ctx)
	obs := chainContextObservation{
		mcpValue:    mcpValue,
		hasMCP:      hasMCP,
		apiValue:    apiValue,
		hasAPI:      hasAPI,
		hasIdentity: hasIdentity,
		draining:    speedhttp.Draining(ctx),
	}
	if hasIdentity {
		obs.account = identity.Account()
	}
	return obs
}

type chainContextProbe struct {
	mu      sync.Mutex
	open    chainContextObservation
	latest  chainContextObservation
	reads   []chainContextObservation
	openCtx context.Context
}

func (p *chainContextProbe) recordOpen(ctx context.Context) {
	obs := observeChainContext(ctx)
	p.mu.Lock()
	p.open = obs
	p.openCtx = ctx
	p.mu.Unlock()
}

func (p *chainContextProbe) recordLatest(ctx context.Context) {
	obs := observeChainContext(ctx)
	p.mu.Lock()
	p.latest = obs
	p.mu.Unlock()
}

func (p *chainContextProbe) recordRead(ctx context.Context) {
	obs := observeChainContext(ctx)
	p.mu.Lock()
	p.reads = append(p.reads, obs)
	p.mu.Unlock()
}

func (p *chainContextProbe) snapshot() (
	open, latest chainContextObservation, reads []chainContextObservation, openCtx context.Context,
) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.open, p.latest, append([]chainContextObservation(nil), p.reads...), p.openCtx
}

type chainContextSource struct {
	store *chainEventStore
	probe *chainContextProbe
}

func (s *chainContextSource) Open(ctx context.Context, caller events.Caller,
	arguments json.RawMessage,
) (events.Stream, error) {
	s.probe.recordOpen(ctx)
	stream, err := s.store.Open(ctx, caller, arguments)
	if err != nil {
		return nil, err
	}
	return &chainContextStream{Stream: stream, probe: s.probe}, nil
}

type chainContextStream struct {
	events.Stream
	probe *chainContextProbe
}

func (s *chainContextStream) Latest(ctx context.Context) (string, error) {
	s.probe.recordLatest(ctx)
	return s.Stream.Latest(ctx)
}

func (s *chainContextStream) Read(ctx context.Context, after string,
	notBefore time.Time,
) (events.Page, error) {
	s.probe.recordRead(ctx)
	return s.Stream.Read(ctx, after, notBefore)
}

type chainEndpointRecorder struct {
	mu       sync.Mutex
	apiPaths []string
}

func (r *chainEndpointRecorder) noteAPIRequest(path string) {
	r.mu.Lock()
	r.apiPaths = append(r.apiPaths, path)
	r.mu.Unlock()
}

func (r *chainEndpointRecorder) apiRequests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.apiPaths...)
}

func chainContextModule(source events.Source, recorder *chainEndpointRecorder) core.Module {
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
		Name:      "test.events.context",
		Requires:  []core.Requirement{{Token: (*events.Registry)(nil), Optional: true}},
		Resources: []any{typ},
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			router, err := core.Resolve[speedhttp.Router](reg)
			if err != nil {
				return err
			}
			mcpEndpoint, err := router.Endpoint("mcp")
			if err != nil {
				return err
			}
			mcpEndpoint.Use(speedhttp.Middleware{
				Name:  "test.mcp-chain-value",
				Stage: speedhttp.StageObserve,
				Handler: func(c *gin.Context) {
					ctx := context.WithValue(c.Request.Context(), mcpChainContextKey{},
						mcpChainContextValue)
					c.Request = c.Request.WithContext(ctx)
					c.Next()
				},
			})
			apiEndpoint, err := router.Endpoint("api")
			if err != nil {
				return err
			}
			apiEndpoint.Use(speedhttp.Middleware{
				Name:  "test.api-chain-value",
				Stage: speedhttp.StageObserve,
				Handler: func(c *gin.Context) {
					recorder.noteAPIRequest(c.FullPath())
					ctx := context.WithValue(c.Request.Context(), apiChainContextKey{},
						apiChainContextValue)
					c.Request = c.Request.WithContext(ctx)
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

// TestChainEventsSourceContextValues checks that the source's Open, Latest and
// Read contexts carry the mcp endpoint chain's values and the identity, and not
// the values the guard endpoint's chain stored during the guard replay.
func TestChainEventsSourceContextValues(t *testing.T) {
	store := newChainEventStore()
	probe := &chainContextProbe{}
	recorder := &chainEndpointRecorder{}
	source := &chainContextSource{store: store, probe: probe}
	assemblyWithSetup(t, chainSetup{modules: []core.Module{chainContextModule(source, recorder)}},
		func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string, _ *syncBuffer) {
			stream := openChainSSE(t, mcpAddress, "alice", "context-1", chainEventName,
				chainEventArguments(), nil)
			_ = stream.next(t)
			chainWaitFor(t, "the source's Read", func() bool {
				_, _, reads, _ := probe.snapshot()
				return len(reads) >= 1
			})

			paths := recorder.apiRequests()
			if len(paths) == 0 {
				t.Fatal("the guard endpoint's chain saw no request, want the guard replay")
			}
			for _, path := range paths {
				if path != tasksRoute {
					t.Errorf("the guard endpoint's chain saw path %q, want %s", path, tasksRoute)
				}
			}

			open, latest, reads, openCtx := probe.snapshot()
			check := func(name string, obs chainContextObservation) {
				t.Helper()
				if !obs.hasMCP || obs.mcpValue != mcpChainContextValue {
					t.Errorf("%s carries the mcp endpoint chain's value as present=%v value=%q, "+
						"want %q", name, obs.hasMCP, obs.mcpValue, mcpChainContextValue)
				}
				if obs.hasAPI {
					t.Errorf("%s carries the guard endpoint chain's value %q, want none", name,
						obs.apiValue)
				}
				if !obs.hasIdentity || obs.account != "alice" {
					t.Errorf("%s carries the identity as present=%v account=%q, want alice",
						name, obs.hasIdentity, obs.account)
				}
				if obs.draining == nil {
					t.Errorf("%s carries no http.Draining channel", name)
				}
			}
			check("Open's context", open)
			check("Latest's context", latest)
			check("Read's context", reads[0])

			if openCtx == nil {
				t.Fatal("the source's Open context was not retained")
			}
			if err := openCtx.Err(); err != nil {
				t.Errorf("Open's context ended while the stream is open: %v", err)
			}
			stream.Close()
			chainWaitFor(t, "Open's context to end after the client closes the stream",
				func() bool { return openCtx.Err() != nil })
		})
}

// TestChainEventsSourceContextDrain checks that the channel http.Draining
// returns on the context Open received closes when the endpoint drains.
func TestChainEventsSourceContextDrain(t *testing.T) {
	store := newChainEventStore()
	probe := &chainContextProbe{}
	recorder := &chainEndpointRecorder{}
	source := &chainContextSource{store: store, probe: probe}
	assemblyWithSetup(t, chainSetup{modules: []core.Module{chainContextModule(source, recorder)}},
		func(t *testing.T, ctx context.Context, reg *core.Registry, _, mcpAddress string,
			_ *syncBuffer,
		) {
			stream := openChainSSE(t, mcpAddress, "alice", "context-drain-1", chainEventName,
				chainEventArguments(), nil)
			_ = stream.next(t)
			_, _, _, openCtx := probe.snapshot()
			if openCtx == nil {
				t.Fatal("the source's Open context was not retained")
			}
			draining := speedhttp.Draining(openCtx)
			if draining == nil {
				t.Fatal("http.Draining on Open's context returned nil")
			}

			router, err := core.Resolve[speedhttp.Router](reg)
			if err != nil {
				t.Fatalf("resolving the router: %v", err)
			}
			if err := speedhttp.Module().Stop(ctx, reg, router); err != nil {
				t.Fatalf("stopping the listener: %v", err)
			}
			select {
			case <-draining:
			case <-time.After(waitLimit()):
				t.Fatal("the draining channel on Open's context did not close")
			}

			frames := stream.remaining(t)
			if len(frames) != 1 {
				t.Errorf("the stream ended with %d frames, want only the final result: %v",
					len(frames), frames)
				return
			}
			if chainFrameMethod(frames[0]) != "" {
				t.Errorf("the stream ended with %v, want the final result", frames[0])
				return
			}
			chainFinalResult(t, frames[0], "context-drain-1")
		})
}
