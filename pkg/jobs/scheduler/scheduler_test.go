package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/jobs"
	"github.com/vislake/speed/pkg/tenant"
)

var epochAligned = time.Unix(1_700_000_040, 0).UTC()

// TestWindowStartRoundsDownToTheIntervalFromTheEpoch checks that a window start
// is the interval's largest multiple from the epoch not after now.
func TestWindowStartRoundsDownToTheIntervalFromTheEpoch(t *testing.T) {
	cases := []struct {
		name     string
		now      time.Time
		interval time.Duration
		want     time.Time
	}{
		{"on a boundary", epochAligned, time.Minute, epochAligned},
		{"within the minute", epochAligned.Add(30 * time.Second), time.Minute, epochAligned},
		{"across a minute", epochAligned.Add(90 * time.Second), time.Minute, epochAligned.Add(time.Minute)},
		{"a thirty-second window", epochAligned.Add(29 * time.Second), 30 * time.Second, epochAligned},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := windowStart(tc.now, tc.interval); !got.Equal(tc.want) {
				t.Errorf("windowStart(%s, %s) = %s, want %s", tc.now, tc.interval, got, tc.want)
			}
		})
	}
}

// TestTheWindowKeyVariesWithTheWindowAndTheKey checks that the key is stable per
// declaration and window and differs across either.
func TestTheWindowKeyVariesWithTheWindowAndTheKey(t *testing.T) {
	at := windowKey("orders.reconcile", epochAligned)
	if got := windowKey("orders.reconcile", epochAligned); got != at {
		t.Errorf("the same declaration and window gave %q and %q, want one key", at, got)
	}
	if len(at) != 64 {
		t.Errorf("the key is %q, whose length is %d, want a 64-character hex digest", at, len(at))
	}
	if other := windowKey("orders.reconcile", epochAligned.Add(time.Minute)); other == at {
		t.Errorf("two windows of one declaration share the key %q", at)
	}
	if other := windowKey("orders.sweep", epochAligned); other == at {
		t.Errorf("two declarations share the key %q", at)
	}
}

// TestRepeatedTicksOfOneWindowConvergeToOneJob checks that repeated ticks over one
// window leave one job.
func TestRepeatedTicksOfOneWindowConvergeToOneJob(t *testing.T) {
	q := newQueue()
	s := newTestScheduler(q, handlersFor("orders.reconcile"), newCatalog(active("acme")),
		time.Minute, epochAligned.Add(30*time.Second),
		jobs.Schedule{Key: "orders.reconcile", Type: "orders.reconcile", Interval: time.Minute})

	s.tickOnce(context.Background(), false)
	s.tickOnce(context.Background(), false)

	if got := q.tried(); got != 2 {
		t.Errorf("two ticks made %d enqueue attempts, want 2", got)
	}
	if got := q.count(); got != 1 {
		t.Errorf("two ticks of one window left %d jobs, want 1", got)
	}
}

// TestEachTenantGetsItsOwnJobForOneWindow checks that one window gives each tenant
// its own job under one key.
func TestEachTenantGetsItsOwnJobForOneWindow(t *testing.T) {
	q := newQueue()
	s := newTestScheduler(q, handlersFor("orders.reconcile"), newCatalog(active("acme"), active("globex")),
		time.Minute, epochAligned,
		jobs.Schedule{Key: "orders.reconcile", Type: "orders.reconcile", Interval: time.Minute})

	s.tickOnce(context.Background(), false)

	accepted := q.acceptedJobs()
	if len(accepted) != 2 {
		t.Fatalf("one window over two tenants left %d jobs, want 2", len(accepted))
	}
	if accepted[0].task.IdempotencyKey != accepted[1].task.IdempotencyKey {
		t.Errorf("the two tenants' jobs carry keys %q and %q, want one key without the tenant",
			accepted[0].task.IdempotencyKey, accepted[1].task.IdempotencyKey)
	}
	tenants := []tenantID{accepted[0].tenant, accepted[1].tenant}
	slices.Sort(tenants)
	if !slices.Equal(tenants, []tenantID{"acme", "globex"}) {
		t.Errorf("the jobs are scoped to %v, want acme and globex", tenants)
	}
}

// TestOnlyActiveTenantsAreExpanded checks that the round enters and enqueues for
// the active tenants alone: a disabled or deleted tenant is dropped after the one
// roster read, without an Enter and without a log line.
func TestOnlyActiveTenantsAreExpanded(t *testing.T) {
	q := newQueue()
	cat := newCatalog(active("acme"), disabled("globex"), deleted("initech"))
	s := newTestScheduler(q, handlersFor("orders.reconcile"), cat,
		time.Minute, epochAligned,
		jobs.Schedule{Key: "orders.reconcile", Type: "orders.reconcile", Interval: time.Minute})
	logger, captured := captureLogger()
	s.logger = logger

	s.tickOnce(context.Background(), false)
	s.tickOnce(context.Background(), false)

	accepted := q.acceptedJobs()
	if len(accepted) != 1 || accepted[0].tenant != "acme" {
		t.Fatalf("two rounds accepted %+v, want one job for acme", accepted)
	}
	if got := cat.entered("acme"); got != 2 {
		t.Errorf("the active tenant was entered %d times over two ticks, want 2", got)
	}
	for _, id := range []tenantID{"globex", "initech"} {
		if got := cat.entered(id); got != 0 {
			t.Errorf("the round entered %s %d times, want 0: a tenant not active is never entered", id, got)
		}
	}
	if records := captured.snapshot(); len(records) != 0 {
		t.Errorf("the round wrote %d log records, want none: a tenant not active is not logged about", len(records))
	}
}

// TestATenantDeletedAfterTheRosterReadIsSkippedWithAWarning checks that a tenant
// the roster lists as active but Enter then refuses as deleted gets no job and one
// warning naming it, while the other tenants still get theirs.
func TestATenantDeletedAfterTheRosterReadIsSkippedWithAWarning(t *testing.T) {
	q := newQueue()
	cat := newCatalog(active("acme"), active("globex"))
	cat.failEnter("globex", tenant.ErrTenantDeleted)
	s := newTestScheduler(q, handlersFor("orders.reconcile"), cat,
		time.Minute, epochAligned,
		jobs.Schedule{Key: "orders.reconcile", Type: "orders.reconcile", Interval: time.Minute})
	logger, captured := captureLogger()
	s.logger = logger

	s.tickOnce(context.Background(), false)

	accepted := q.acceptedJobs()
	if len(accepted) != 1 || accepted[0].tenant != "acme" {
		t.Fatalf("the round accepted %+v, want one job for acme", accepted)
	}
	records := captured.snapshot()
	if len(records) != 1 {
		t.Fatalf("the round wrote %d log records, want one warning for the tenant deleted after the read",
			len(records))
	}
	if got := records[0].Level; got != slog.LevelWarn {
		t.Errorf("the record's level is %s, want WARN", got)
	}
	if got := recordAttr(records[0], "tenant"); got != "globex" {
		t.Errorf("the warning names tenant %q, want globex", got)
	}
}

// TestADisabledTenantIsCoveredAgainOnceReEnabled checks that a tenant disabled at
// one tick and active at the next is entered and gets its job from that tick.
func TestADisabledTenantIsCoveredAgainOnceReEnabled(t *testing.T) {
	q := newQueue()
	cat := newCatalog(active("acme"), disabled("globex"))
	s := newTestScheduler(q, handlersFor("orders.reconcile"), cat,
		time.Minute, epochAligned,
		jobs.Schedule{Key: "orders.reconcile", Type: "orders.reconcile", Interval: time.Minute})

	s.tickOnce(context.Background(), false)
	if got := cat.entered("globex"); got != 0 {
		t.Fatalf("the first tick entered the disabled tenant %d times, want 0", got)
	}

	cat.setStatus("globex", tenant.StatusActive)
	s.tickOnce(context.Background(), false)

	if got := cat.entered("globex"); got != 1 {
		t.Errorf("the tick after re-enabling entered globex %d times, want 1", got)
	}
	var tenants []tenantID
	for _, j := range q.acceptedJobs() {
		tenants = append(tenants, j.tenant)
	}
	slices.Sort(tenants)
	if !slices.Equal(tenants, []tenantID{"acme", "globex"}) {
		t.Errorf("the accepted jobs are scoped to %v, want acme and globex", tenants)
	}
}

// TestTheWindowsATickCovers checks which windows the startup tick covers.
func TestTheWindowsATickCovers(t *testing.T) {
	cases := []struct {
		name     string
		tick     time.Duration
		interval time.Duration
		now      time.Time
		want     []time.Time
	}{
		{
			name:     "the window the process starts in",
			tick:     5 * time.Second,
			interval: time.Minute,
			now:      epochAligned.Add(30 * time.Second),
			want:     []time.Time{epochAligned},
		},
		{
			name:     "a window start on the backscan floor",
			tick:     30 * time.Second,
			interval: time.Minute,
			now:      epochAligned.Add(30 * time.Second),
			want:     []time.Time{epochAligned},
		},
		{
			name:     "a tick longer than the interval",
			tick:     3 * time.Minute,
			interval: time.Minute,
			now:      epochAligned.Add(30 * time.Second),
			want:     []time.Time{epochAligned, epochAligned.Add(-time.Minute), epochAligned.Add(-2 * time.Minute)},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := newQueue()
			s := newTestScheduler(q, handlersFor("orders.reconcile"), newCatalog(active("acme")),
				tc.tick, tc.now,
				jobs.Schedule{Key: "orders.reconcile", Type: "orders.reconcile", Interval: tc.interval})

			s.tickOnce(context.Background(), true)

			accepted := q.acceptedJobs()
			if len(accepted) != len(tc.want) {
				t.Fatalf("the tick left %d jobs, want %d, one per covered window", len(accepted), len(tc.want))
			}
			covered := make(map[string]bool, len(accepted))
			for _, j := range accepted {
				covered[j.task.IdempotencyKey] = true
			}
			for _, w := range tc.want {
				if !covered[windowKey("orders.reconcile", w)] {
					t.Errorf("the tick covered no window starting at %s, want one", w)
				}
			}
		})
	}
}

// TestTheStartupCoverageRepeatsNoEnqueuedWindow checks that covering the startup
// window converges on a job already enqueued.
func TestTheStartupCoverageRepeatsNoEnqueuedWindow(t *testing.T) {
	q := newQueue()
	cat := newCatalog(active("acme"))
	s := newTestScheduler(q, handlersFor("orders.reconcile"), cat,
		5*time.Second, epochAligned.Add(30*time.Second),
		jobs.Schedule{Key: "orders.reconcile", Type: "orders.reconcile", Interval: time.Minute})

	tctx, err := cat.Enter(context.Background(), "acme")
	if err != nil {
		t.Fatalf("entering the tenant: %v", err)
	}
	if _, err := q.Enqueue(tctx, jobs.Task{
		Type:           "orders.reconcile",
		IdempotencyKey: windowKey("orders.reconcile", epochAligned),
	}); err != nil {
		t.Fatalf("seeding the queue: %v", err)
	}

	s.tickOnce(context.Background(), true)

	if got := q.tried(); got != 2 {
		t.Errorf("with the window already enqueued the tick made %d enqueue attempts in total, want 2: "+
			"the startup coverage attempts the window", got)
	}
	if got := q.count(); got != 1 {
		t.Errorf("the startup coverage left %d jobs, want 1: the queue converges the repeat", got)
	}
}

// TestATickAfterTheFirstCoversOnlyTheBackscan checks that a later tick covers only
// the backscan and enqueues nothing already past.
func TestATickAfterTheFirstCoversOnlyTheBackscan(t *testing.T) {
	q := newQueue()
	s := newTestScheduler(q, handlersFor("orders.reconcile"), newCatalog(active("acme")),
		5*time.Second, epochAligned.Add(30*time.Second),
		jobs.Schedule{Key: "orders.reconcile", Type: "orders.reconcile", Interval: time.Minute})

	s.tickOnce(context.Background(), false)

	if got := q.tried(); got != 0 {
		t.Errorf("a tick after the first made %d enqueue attempts, want 0: the window now falls in "+
			"started more than one tick ago, and no window crossed while the process was stopped is "+
			"enqueued", got)
	}
}

// TestStartRunsTheCoveringTick checks that Start runs the tick covering the
// process's first window.
func TestStartRunsTheCoveringTick(t *testing.T) {
	q := newQueue()
	s := newTestScheduler(q, handlersFor("orders.reconcile"), newCatalog(active("acme")),
		5*time.Second, epochAligned.Add(30*time.Second),
		jobs.Schedule{Key: "orders.reconcile", Type: "orders.reconcile", Interval: time.Minute})

	s.start(context.Background())
	defer s.stop()

	waitFor(t, "the ticker's first tick", func() bool { return q.count() > 0 })
	if got := q.count(); got != 1 {
		t.Errorf("the running ticker left %d jobs, want 1 for the window the process started in", got)
	}
}

// TestATickCrossingSeveralWindowsEnqueuesEach checks that a tick longer than the
// interval enqueues one job per crossed window.
func TestATickCrossingSeveralWindowsEnqueuesEach(t *testing.T) {
	q := newQueue()
	s := newTestScheduler(q, handlersFor("orders.reconcile"), newCatalog(active("acme")),
		3*time.Minute, epochAligned,
		jobs.Schedule{Key: "orders.reconcile", Type: "orders.reconcile", Interval: time.Minute})

	s.tickOnce(context.Background(), false)

	if got := q.count(); got != 3 {
		t.Errorf("a three-minute tick over a one-minute interval left %d jobs, want 3", got)
	}
	seen := map[string]bool{}
	for _, j := range q.acceptedJobs() {
		if seen[j.task.IdempotencyKey] {
			t.Errorf("two windows derived the same key %q", j.task.IdempotencyKey)
		}
		seen[j.task.IdempotencyKey] = true
	}
}

// TestARosterReadFailureExpandsNothing checks that a failed roster read expands no
// window.
func TestARosterReadFailureExpandsNothing(t *testing.T) {
	q := newQueue()
	cat := newCatalog(active("acme"))
	cat.listErr = errors.New("the roster is unreachable")
	s := newTestScheduler(q, handlersFor("orders.reconcile"), cat, time.Minute, epochAligned,
		jobs.Schedule{Key: "orders.reconcile", Type: "orders.reconcile", Interval: time.Minute})

	s.tickOnce(context.Background(), false)

	if got := q.tried(); got != 0 {
		t.Errorf("a failed roster read made %d enqueue attempts, want 0", got)
	}
}

// TestAnEnqueueFailureDoesNotStopTheRound checks that a failing enqueue is
// skipped and the round carries on.
func TestAnEnqueueFailureDoesNotStopTheRound(t *testing.T) {
	q := newQueue()
	q.fail = errors.New("the queue is not running")
	s := newTestScheduler(q, handlersFor("orders.reconcile"), newCatalog(active("acme"), active("globex")),
		time.Minute, epochAligned,
		jobs.Schedule{Key: "orders.reconcile", Type: "orders.reconcile", Interval: time.Minute})

	s.tickOnce(context.Background(), false)

	if got := q.tried(); got != 2 {
		t.Errorf("with every enqueue failing the round made %d attempts, want 2, one per tenant", got)
	}
	if got := q.count(); got != 0 {
		t.Errorf("a failing queue recorded %d jobs, want 0", got)
	}
}

// TestAStepTheStopCancelsLogsNoWarning checks that a roster read, an Enter or an
// Enqueue failing once the stop cancelled the tick's context is logged at Debug,
// while the same failure under a live context or past a deadline is a warning.
func TestAStepTheStopCancelsLogsNoWarning(t *testing.T) {
	sched := jobs.Schedule{Key: "orders.reconcile", Type: "orders.reconcile", Interval: time.Minute}
	steps := map[string]func(*fakeQueue, *fakeCatalog){
		"the roster read":   func(_ *fakeQueue, c *fakeCatalog) { c.listErr = fmt.Errorf("listing: %w", context.Canceled) },
		"entering a tenant": func(_ *fakeQueue, c *fakeCatalog) { c.failEnter("acme", fmt.Errorf("entering: %w", context.Canceled)) },
		"the enqueue":       func(q *fakeQueue, _ *fakeCatalog) { q.fail = fmt.Errorf("writing: %w", context.Canceled) },
	}
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	contexts := []struct {
		name string
		ctx  context.Context
		want slog.Level
	}{
		{"cancelled by the stop", stopped, slog.LevelDebug},
		{"live", context.Background(), slog.LevelWarn},
		{"past its deadline", expired, slog.LevelWarn},
	}
	for step, fail := range steps {
		for _, c := range contexts {
			t.Run(step+"/"+c.name, func(t *testing.T) {
				q, cat := newQueue(), newCatalog(active("acme"))
				fail(q, cat)
				s := newTestScheduler(q, handlersFor(sched.Type), cat, time.Minute, epochAligned, sched)
				logger, captured := captureLogger()
				s.logger = logger
				s.tickOnce(c.ctx, false)
				if records := captured.snapshot(); len(records) != 1 || records[0].Level != c.want {
					t.Errorf("the tick wrote %v, want one record at %s", records, c.want)
				}
			})
		}
	}
}

// cancellingCatalog cancels the tick's context on every Enter, the first one
// included, and otherwise answers as the roster it wraps.
type cancellingCatalog struct {
	*fakeCatalog
	cancel context.CancelFunc
}

func (c cancellingCatalog) Enter(ctx context.Context, id tenant.ID) (context.Context, error) {
	c.cancel()
	return c.fakeCatalog.Enter(ctx, id)
}

// TestATickTheStopCancelsGoesNoFurther checks that a tick whose context the stop
// cancels during its first Enter enters no other tenant, across its schedules
// and windows, while a tick on a live context or on one past its deadline tries
// every pair however its steps fail.
func TestATickTheStopCancelsGoesNoFurther(t *testing.T) {
	schedules := []jobs.Schedule{
		{Key: "orders.reconcile", Type: "orders.reconcile", Interval: time.Minute},
		{Key: "orders.sweep", Type: "orders.sweep", Interval: time.Minute},
	}
	tenants := []tenant.ID{"acme", "globex", "initech"}
	// Two schedules, two windows each under a two-minute tick, and three tenants.
	const pairs = 12
	refuseEach := func(c *fakeCatalog, err error) {
		for _, id := range tenants {
			c.failEnter(id, err)
		}
	}
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	cases := []struct {
		name    string
		arrange func(q *fakeQueue, c *fakeCatalog) (tenant.Catalog, context.Context)
		entered int
		warned  int
	}{
		{"cancelled by the stop", func(_ *fakeQueue, c *fakeCatalog) (tenant.Catalog, context.Context) {
			ctx, cancel := context.WithCancel(context.Background())
			return cancellingCatalog{fakeCatalog: c, cancel: cancel}, ctx
		}, 1, 0},
		{"live, the queue refusing every enqueue", func(q *fakeQueue, c *fakeCatalog) (tenant.Catalog, context.Context) {
			q.fail = errors.New("the queue is not running")
			return c, context.Background()
		}, pairs, pairs},
		{"live, every Enter failing with a cancellation", func(_ *fakeQueue, c *fakeCatalog) (tenant.Catalog, context.Context) {
			refuseEach(c, fmt.Errorf("entering: %w", context.Canceled))
			return c, context.Background()
		}, pairs, pairs},
		{"past its deadline", func(_ *fakeQueue, c *fakeCatalog) (tenant.Catalog, context.Context) {
			refuseEach(c, context.DeadlineExceeded)
			return c, expired
		}, pairs, pairs},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q, cat := newQueue(), newCatalog(active("acme"), active("globex"), active("initech"))
			roster, ctx := tc.arrange(q, cat)
			s := newTestScheduler(q, handlersFor("orders.reconcile", "orders.sweep"), roster, 2*time.Minute,
				epochAligned, schedules...)
			logger, captured := captureLogger()
			s.logger = logger
			s.tickOnce(ctx, false)
			entered := 0
			for _, id := range tenants {
				entered += cat.entered(id)
			}
			warned := 0
			for _, r := range captured.snapshot() {
				if r.Level > slog.LevelDebug {
					warned++
				}
			}
			if entered != tc.entered || warned != tc.warned {
				t.Errorf("the tick entered tenants %d times and wrote %d records above Debug, want %d and %d",
					entered, warned, tc.entered, tc.warned)
			}
		})
	}
}

// TestATickAtOrBelowZeroStartsNoTicker checks that a non-positive tick leaves the
// ticker off.
func TestATickAtOrBelowZeroStartsNoTicker(t *testing.T) {
	for _, tick := range []time.Duration{0, -time.Second} {
		s := newTestScheduler(newQueue(), handlersFor("orders.reconcile"), newCatalog(active("acme")),
			tick, epochAligned,
			jobs.Schedule{Key: "orders.reconcile", Type: "orders.reconcile", Interval: time.Minute})
		s.start(context.Background())
		if s.running() {
			t.Errorf("start with tick %s left the ticker running, want it off", tick)
		}
	}
}

// TestStartRunsTheTickerAndStopWaitsForIt checks that Start runs the ticker and
// Stop leaves it stopped.
func TestStartRunsTheTickerAndStopWaitsForIt(t *testing.T) {
	s := newTestScheduler(newQueue(), handlersFor("orders.reconcile"), newCatalog(active("acme")),
		time.Hour, epochAligned,
		jobs.Schedule{Key: "orders.reconcile", Type: "orders.reconcile", Interval: time.Minute})
	s.start(context.Background())
	if !s.running() {
		t.Fatal("start with a positive tick left the ticker off")
	}
	s.stop()
	if s.running() {
		t.Error("stop left the ticker running")
	}
}

// TestReadSettingsTakesTheTick checks that the configured tick is read.
func TestReadSettingsTakesTheTick(t *testing.T) {
	settings, err := readSettings(configWith{tick: 30 * time.Second})
	if err != nil {
		t.Fatalf("reading the settings: %v", err)
	}
	if settings.tick != 30*time.Second {
		t.Errorf("the tick is %s, want 30s", settings.tick)
	}
}

// TestCheckHandlersReportsAMissingType checks that a declared type with no
// registered handler is reported.
func TestCheckHandlersReportsAMissingType(t *testing.T) {
	present := &scheduler{
		handlers:  handlersFor("orders.reconcile"),
		schedules: []jobs.Schedule{{Key: "k", Type: "orders.reconcile", Interval: time.Minute}},
	}
	if err := present.checkHandlers(); err != nil {
		t.Errorf("a registered type was reported missing: %v", err)
	}
	missing := &scheduler{
		handlers:  handlersFor("orders.sweep"),
		schedules: []jobs.Schedule{{Key: "k", Type: "orders.reconcile", Interval: time.Minute}},
	}
	if err := missing.checkHandlers(); !errors.Is(err, ErrMissingHandler) {
		t.Errorf("an unregistered type gave %v, want ErrMissingHandler", err)
	}
}

// TestStartRefusesADeclarationWhoseTypeHasNoHandler checks that Start fails when a
// declaration's type has no handler.
func TestStartRefusesADeclarationWhoseTypeHasNoHandler(t *testing.T) {
	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(noConfig{}, config.ModuleName)
	reg.Register(providingQueue(newQueue()))
	reg.Register(providingHandlers(handlersFor()))
	reg.Register(providingCatalog(newCatalog(active("acme"))))
	reg.Register(declaringSchedules("test.shop",
		jobs.Schedule{Key: "shop.reconcile", Type: "shop.reconcile", Interval: time.Minute}))
	reg.Register(Module())

	err := reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageStart,
		Participants: []string{"test.queue", "test.handlers", "test.catalog", "test.shop", ModuleName},
		Action:       func(context.Context, *core.Registry) error { return nil },
	})
	if !errors.Is(err, ErrMissingHandler) {
		t.Fatalf("driving with no handler for the declared type gave %v, want ErrMissingHandler", err)
	}
}

// TestStartFailsWhenTheRosterIsAbsent checks that an assembly without a tenant
// roster fails startup.
func TestStartFailsWhenTheRosterIsAbsent(t *testing.T) {
	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(noConfig{}, config.ModuleName)
	reg.Register(providingQueue(newQueue()))
	reg.Register(providingHandlers(handlersFor("shop.reconcile")))
	reg.Register(declaringSchedules("test.shop",
		jobs.Schedule{Key: "shop.reconcile", Type: "shop.reconcile", Interval: time.Minute}))
	reg.Register(Module())

	err := reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageNew,
		Participants: []string{"test.queue", "test.handlers", "test.shop", ModuleName},
		Action:       func(context.Context, *core.Registry) error { return nil },
	})
	if !errors.Is(err, core.ErrMissingProvider) {
		t.Fatalf("driving with no tenant roster gave %v, want core.ErrMissingProvider", err)
	}
}

// TestCollectSchedulesRefusesAMalformedDeclaration checks that an empty key, an
// empty type and a non-positive interval are refused.
func TestCollectSchedulesRefusesAMalformedDeclaration(t *testing.T) {
	cases := []struct {
		name string
		s    jobs.Schedule
	}{
		{"an empty key", jobs.Schedule{Type: "t", Interval: time.Minute}},
		{"an empty type", jobs.Schedule{Key: "k", Interval: time.Minute}},
		{"a non-positive interval", jobs.Schedule{Key: "k", Type: "t"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := core.New()
			reg.Register(declaringSchedules("test.shop", tc.s))
			err := reg.Drive(context.Background(), core.Drive{
				Depth:        core.StageNew,
				Participants: []string{"test.shop"},
				Action: func(_ context.Context, reg *core.Registry) error {
					_, e := collectSchedules(reg)
					return e
				},
			})
			if !errors.Is(err, ErrInvalidSchedule) {
				t.Fatalf("collectSchedules gave %v, want ErrInvalidSchedule", err)
			}
		})
	}
}

// TestCollectSchedulesRefusesADuplicateKey checks that two declarations sharing a
// key are refused.
func TestCollectSchedulesRefusesADuplicateKey(t *testing.T) {
	reg := core.New()
	reg.Register(declaringSchedules("test.a", jobs.Schedule{Key: "dup", Type: "t", Interval: time.Minute}))
	reg.Register(declaringSchedules("test.b", jobs.Schedule{Key: "dup", Type: "t", Interval: time.Minute}))
	err := reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageNew,
		Participants: []string{"test.a", "test.b"},
		Action: func(_ context.Context, reg *core.Registry) error {
			_, e := collectSchedules(reg)
			return e
		},
	})
	if !errors.Is(err, ErrDuplicateSchedule) {
		t.Fatalf("collectSchedules gave %v, want ErrDuplicateSchedule", err)
	}
}

// TestCollectSchedulesTakesTheParticipatingSet checks that only declarations in
// force are collected.
func TestCollectSchedulesTakesTheParticipatingSet(t *testing.T) {
	reg := core.New()
	reg.Register(providingQueueExplicitly(newQueue()))
	reg.Register(alsoProvidesQueue("test.standdown",
		jobs.Schedule{Key: "standdown.s", Type: "t", Interval: time.Minute}))
	reg.Register(declaringSchedules("test.shop",
		jobs.Schedule{Key: "shop.s", Type: "t", Interval: time.Minute}))
	reg.Register(declaringSchedules("test.other",
		jobs.Schedule{Key: "other.s", Type: "t", Interval: time.Minute}))
	reg.Register(declaringSchedules("test.extra",
		jobs.Schedule{Key: "extra.s", Type: "t", Interval: time.Minute}))
	reg.Register(declaringSchedules("test.forced",
		jobs.Schedule{Key: "forced.s", Type: "t", Interval: time.Minute}))

	var got []string
	err := reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageNew,
		Participants: []string{"test.queue", "test.standdown", "test.shop"},
		DeclaringOnly: []core.Declaration{
			{Name: "test.extra"},
			{Name: "test.forced", AllResources: true},
		},
		Action: func(_ context.Context, reg *core.Registry) error {
			schedules, err := collectSchedules(reg)
			if err != nil {
				return err
			}
			for _, s := range schedules {
				got = append(got, s.Key)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("driving: %v", err)
	}
	if want := []string{"forced.s", "shop.s"}; !slices.Equal(got, want) {
		t.Errorf("collectSchedules kept %v, want %v", got, want)
	}
}
