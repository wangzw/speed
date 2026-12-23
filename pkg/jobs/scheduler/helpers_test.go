package scheduler

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/jobs"
	"github.com/vislake/speed/pkg/tenant"
)

type tenantID = tenant.ID

type tenantKey struct{}

func tenantOf(ctx context.Context) tenant.ID {
	id, _ := ctx.Value(tenantKey{}).(tenant.ID)
	return id
}

type fakeQueue struct {
	mu       sync.Mutex
	accepted []enqueued
	attempts int
	seen     map[string]bool
	fail     error
}

type enqueued struct {
	tenant tenant.ID
	task   jobs.Task
}

func newQueue() *fakeQueue { return &fakeQueue{seen: map[string]bool{}} }

func (q *fakeQueue) Enqueue(ctx context.Context, t jobs.Task, _ ...jobs.EnqueueOption) (jobs.JobID, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.attempts++
	if q.fail != nil {
		return "", q.fail
	}
	if t.IdempotencyKey != "" {
		key := string(tenantOf(ctx)) + "\x00" + t.IdempotencyKey
		if q.seen[key] {
			return jobs.JobID("existing"), nil
		}
		q.seen[key] = true
	}
	q.accepted = append(q.accepted, enqueued{tenant: tenantOf(ctx), task: t})
	return jobs.JobID(fmt.Sprintf("job-%d", len(q.accepted))), nil
}

func (q *fakeQueue) Get(context.Context, jobs.JobID) (*jobs.Job, error) {
	return nil, jobs.ErrJobNotFound
}
func (q *fakeQueue) Cancel(context.Context, jobs.JobID) error { return nil }

func (q *fakeQueue) count() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.accepted)
}

func (q *fakeQueue) tried() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.attempts
}

func (q *fakeQueue) acceptedJobs() []enqueued {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]enqueued(nil), q.accepted...)
}

type fakeHandlers struct {
	types []string
}

func handlersFor(types ...string) *fakeHandlers { return &fakeHandlers{types: types} }

func (h *fakeHandlers) Register(jobs.Handler) error { return nil }
func (h *fakeHandlers) Registered() []string        { return append([]string(nil), h.types...) }

type fakeCatalog struct {
	mu       sync.Mutex
	tenants  []tenant.Tenant
	listErr  error
	enters   map[tenant.ID]int
	enterErr map[tenant.ID]error
}

func newCatalog(tenants ...tenant.Tenant) *fakeCatalog {
	return &fakeCatalog{tenants: tenants, enters: map[tenant.ID]int{}}
}

func active(id tenant.ID) tenant.Tenant {
	return tenant.Tenant{ID: id, Name: string(id), Status: tenant.StatusActive}
}

func disabled(id tenant.ID) tenant.Tenant {
	return tenant.Tenant{ID: id, Name: string(id), Status: tenant.StatusDisabled}
}

func deleted(id tenant.ID) tenant.Tenant {
	return tenant.Tenant{ID: id, Name: string(id), Status: tenant.StatusDeleted}
}

func (c *fakeCatalog) List(context.Context) ([]tenant.Tenant, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.listErr != nil {
		return nil, c.listErr
	}
	return append([]tenant.Tenant(nil), c.tenants...), nil
}

func (c *fakeCatalog) Enter(ctx context.Context, id tenant.ID) (context.Context, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.enters[id]++
	if err, ok := c.enterErr[id]; ok {
		return ctx, err
	}
	for _, t := range c.tenants {
		if t.ID != id {
			continue
		}
		switch t.Status {
		case tenant.StatusActive:
			return context.WithValue(ctx, tenantKey{}, id), nil
		case tenant.StatusDeleted:
			return ctx, tenant.ErrTenantDeleted
		default:
			return ctx, tenant.ErrTenantDisabled
		}
	}
	return ctx, tenant.ErrInvalidTenant
}

// entered counts the Enter calls the roster received for one tenant.
func (c *fakeCatalog) entered(id tenant.ID) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enters[id]
}

// setStatus changes a row between two ticks, as the roster row would change.
func (c *fakeCatalog) setStatus(id tenant.ID, status tenant.Status) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.tenants {
		if c.tenants[i].ID == id {
			c.tenants[i].Status = status
		}
	}
}

// failEnter makes Enter refuse one tenant, as a row deleted after List does.
func (c *fakeCatalog) failEnter(id tenant.ID, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.enterErr == nil {
		c.enterErr = map[tenant.ID]error{}
	}
	c.enterErr[id] = err
}

func (c *fakeCatalog) Get(context.Context, tenant.ID) (tenant.Tenant, bool, error) {
	return tenant.Tenant{}, false, nil
}

func (c *fakeCatalog) ByName(context.Context, string) (tenant.Tenant, bool, error) {
	return tenant.Tenant{}, false, nil
}

func (c *fakeCatalog) Put(context.Context, tenant.Tenant) error    { return nil }
func (c *fakeCatalog) Create(context.Context, tenant.Tenant) error { return nil }
func (c *fakeCatalog) SetStatus(context.Context, tenant.ID, tenant.Status) error {
	return nil
}

func (c *fakeCatalog) SetStatusByAccount(context.Context, tenant.ID, tenant.Status) error {
	return nil
}
func (c *fakeCatalog) Delete(context.Context, tenant.ID) error           { return nil }
func (c *fakeCatalog) SetOwner(context.Context, tenant.ID, string) error { return nil }
func (c *fakeCatalog) SetOwnerIfEmpty(context.Context, tenant.ID, string) (bool, error) {
	return false, nil
}

func (c *fakeCatalog) SetProfile(context.Context, tenant.ID, tenant.Profile) error {
	return nil
}

func (c *fakeCatalog) EnterRegistered(ctx context.Context, id tenant.ID) (context.Context, error) {
	return context.WithValue(ctx, tenantKey{}, id), nil
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type captureHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *captureHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}

func (h *captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureHandler) WithGroup(string) slog.Handler      { return h }

func (h *captureHandler) snapshot() []slog.Record {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]slog.Record(nil), h.records...)
}

// captureLogger returns a logger that keeps every record it is handed.
func captureLogger() (*slog.Logger, *captureHandler) {
	h := &captureHandler{}
	return slog.New(h), h
}

// recordAttr reads one attribute's string value out of a captured record.
func recordAttr(r slog.Record, key string) string {
	var out string
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == key {
			out = a.Value.String()
			return false
		}
		return true
	})
	return out
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(time.Second))
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func newTestScheduler(q jobs.Queue, h jobs.Handlers, c tenant.Catalog, tick time.Duration, now time.Time, schedules ...jobs.Schedule) *scheduler {
	return &scheduler{
		queue:     q,
		handlers:  h,
		catalog:   c,
		logger:    discardLogger(),
		tick:      tick,
		schedules: schedules,
		clock:     clocktest.New(now),
	}
}

type noConfig struct{}

func (noConfig) Decode(string, any) error { return nil }

type configWith struct{ tick time.Duration }

func (c configWith) Decode(_ string, target any) error {
	if cfg, ok := target.(*moduleConfig); ok {
		cfg.Tick = c.tick
	}
	return nil
}

func providingQueue(q jobs.Queue) core.Module {
	return core.Module{
		Name:     "test.queue",
		Provides: []core.Provision{{Token: (*jobs.Queue)(nil), Exclusive: true}},
		New:      func(context.Context, *core.Registry) (any, error) { return q, nil },
	}
}

func providingQueueExplicitly(q jobs.Queue) core.Module {
	return core.Module{
		Name:     "test.queue",
		Provides: []core.Provision{{Token: (*jobs.Queue)(nil), Exclusive: true}},
		Prepare: func(context.Context, *core.Registry) (core.Enablement, error) {
			return core.Enablement{State: core.StateEnabled}, nil
		},
		New: func(context.Context, *core.Registry) (any, error) { return q, nil },
	}
}

func alsoProvidesQueue(name string, schedules ...jobs.Schedule) core.Module {
	res := make([]any, 0, len(schedules))
	for _, s := range schedules {
		res = append(res, s)
	}
	return core.Module{
		Name:      name,
		Provides:  []core.Provision{{Token: (*jobs.Queue)(nil), Exclusive: true}},
		Resources: res,
		New:       func(context.Context, *core.Registry) (any, error) { return newQueue(), nil },
	}
}

func providingHandlers(h jobs.Handlers) core.Module {
	return core.Module{
		Name:     "test.handlers",
		Provides: []core.Provision{{Token: (*jobs.Handlers)(nil), Exclusive: true}},
		New:      func(context.Context, *core.Registry) (any, error) { return h, nil },
	}
}

func providingCatalog(c tenant.Catalog) core.Module {
	return core.Module{
		Name:     "test.catalog",
		Provides: []core.Provision{{Token: (*tenant.Catalog)(nil), Exclusive: true}},
		New:      func(context.Context, *core.Registry) (any, error) { return c, nil },
	}
}

func declaringSchedules(name string, schedules ...jobs.Schedule) core.Module {
	res := make([]any, 0, len(schedules))
	for _, s := range schedules {
		res = append(res, s)
	}
	return core.Module{Name: name, Resources: res}
}
