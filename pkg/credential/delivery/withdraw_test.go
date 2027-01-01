package delivery

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/tenant"
)

// withdrawSeed seeds the plan of statusPlan with all its delivery rows and a
// recorded directory, and returns the plan row.
func withdrawSeed(t *testing.T, td *testDeliveries) planRow {
	t.Helper()
	dirs := []dirRecord{{Alias: "dir", Credential: planDirID, Target: "/mnt/data", Placed: true}}
	statusSeed(t, td, statusPlan(), false, dirs, statusDeliveredRows()...)
	row, _ := applyRow(t, td, applyEnv)
	return row
}

// withdrawPaths lists the paths RemoveFile is called with for the rows of
// statusDeliveredRows, in the order of the rows.
func withdrawPaths() []string {
	return []string{
		statusFilePath,
		planHelperPath, planHelperPath + ".conf",
		planAgentPath, planAgentPath + ".conf",
	}
}

// withdrawUnwritten returns a delivery row of applyEnv that should hold
// something and has never had anything written: it is not being written and
// its content is known to be absent.
func withdrawUnwritten(class, rowPath, socket string) deliveryRow {
	r := statusRow(class, rowPath, socket)
	r.WrittenDigest = ""
	return r
}

// withdrawLog records the calls the carrier gets, in order.
type withdrawLog struct {
	mu    sync.Mutex
	calls []string
}

func (l *withdrawLog) add(call string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, call)
}

func (l *withdrawLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.calls)
}

// withdrawCatalog records how the tenant is entered.
type withdrawCatalog struct {
	tenant.Catalog

	mu         sync.Mutex
	entered    []tenant.ID
	registered []tenant.ID
}

func (c *withdrawCatalog) Enter(ctx context.Context, id tenant.ID) (context.Context, error) {
	c.mu.Lock()
	c.entered = append(c.entered, id)
	c.mu.Unlock()
	return c.Catalog.Enter(ctx, id)
}

func (c *withdrawCatalog) EnterRegistered(ctx context.Context, id tenant.ID) (context.Context, error) {
	c.mu.Lock()
	c.registered = append(c.registered, id)
	c.mu.Unlock()
	return c.Catalog.EnterRegistered(ctx, id)
}

// wantNoRows fails the case when env still has delivery rows.
func wantNoRows(t *testing.T, td *testDeliveries) {
	t.Helper()
	if rows := statusRowsOf(t, td); len(rows) != 0 {
		t.Errorf("%d delivery rows remain, want none", len(rows))
	}
}

// TestWithdrawMarksAndRemoves checks that Withdraw marks the plan withdrawn
// and empties the desired digest of every row before it touches the
// environment, removes each file and each socket with the carrier method that
// fits, deletes the rows, and leaves the plan itself and its version alone.
func TestWithdrawMarksAndRemoves(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		td, ctx := applyDeliveries(t, e)
		before := withdrawSeed(t, td)

		observe := func(what string) {
			row, _ := applyRow(t, td, applyEnv)
			if !row.Withdrawn {
				t.Errorf("%s: the plan is not marked withdrawn", what)
			}
			for _, r := range statusRowsOf(t, td) {
				if r.DesiredDigest != "" {
					t.Errorf("%s: the %s row %q still has a desired digest", what, r.Class, r.Path)
				}
			}
		}
		td.carrier.removeFileFn = func(_ context.Context, _, p string) error {
			observe("RemoveFile " + p)
			return nil
		}
		td.carrier.removeSocketFn = func(context.Context, string, HelperTarget) error {
			observe("RemoveSocket")
			return nil
		}

		if err := td.d.Withdraw(ctx, applyEnv); err != nil {
			t.Fatalf("Withdraw: %v", err)
		}
		after, _ := applyRow(t, td, applyEnv)
		if !after.Withdrawn || after.PlanVersion != before.PlanVersion || after.Plan != before.Plan || after.Dirs != before.Dirs {
			t.Errorf("plan row after = withdrawn %v, version %d, want withdrawn with the plan, its version and its directories as they were",
				after.Withdrawn, after.PlanVersion)
		}
		wantNoRows(t, td)

		var removed []string
		for _, c := range td.carrier.removeFileCalls.all() {
			if c.ID != applyEnv.ID {
				t.Errorf("RemoveFile named environment %q, want %q", c.ID, applyEnv.ID)
			}
			removed = append(removed, c.Path)
		}
		slices.Sort(removed)
		if want := slices.Sorted(slices.Values(withdrawPaths())); !reflect.DeepEqual(removed, want) {
			t.Errorf("RemoveFile paths = %v, want %v", removed, want)
		}
		wantSocket := []fakeSocketCall{{ID: applyEnv.ID, Helper: HelperTarget{Path: planAgentPath, Socket: planSocket}}}
		if got := td.carrier.removeSocketCalls.all(); !reflect.DeepEqual(got, wantSocket) {
			t.Errorf("RemoveSocket calls = %+v, want %+v", got, wantSocket)
		}

		wantAcquire := []fakeAcquireCall{{Tenant: applyTenant, Env: applyEnv, FG: true}}
		if got := td.leases.acquireCalls.all(); !reflect.DeepEqual(got, wantAcquire) {
			t.Errorf("acquire calls = %+v, want %+v", got, wantAcquire)
		}
		leases := td.leases.handed()
		if len(leases) != 1 || leases[0].releaseCalls.count() != 1 || leases[0].checkCalls.count() == 0 {
			t.Errorf("the lease was not checked and released once")
		}

		t.Run("rows that never held content", func(t *testing.T) {
			td, ctx := applyDeliveries(t, e)
			statusSeed(t, td, statusPlan(), false, nil,
				withdrawUnwritten(classHelper, planHelperPath, ""), withdrawUnwritten(classSocket, planAgentPath, planSocket))
			if err := td.d.Withdraw(ctx, applyEnv); err != nil {
				t.Fatalf("Withdraw with rows that never held content: %v", err)
			}
			wantNoRows(t, td)
			if f, s := td.carrier.removeFileCalls.count(), td.carrier.removeSocketCalls.count(); f+s != 0 {
				t.Errorf("RemoveFile and RemoveSocket were called %d and %d times for rows that never held content, want never", f, s)
			}
		})

		t.Run("rows that may hold content", func(t *testing.T) {
			td, ctx := applyDeliveries(t, e)
			writing := withdrawUnwritten(classConf, planHelperPath+".conf", "")
			writing.Writing = true
			uncertain := withdrawUnwritten(classHelper, planAgentPath, "")
			uncertain.Uncertain = true
			uncertainSocket := withdrawUnwritten(classSocket, planAgentPath, planSocket)
			uncertainSocket.Uncertain = true
			statusSeed(t, td, statusPlan(), false, nil,
				statusRow(classFile, statusFilePath, ""), writing, uncertain, uncertainSocket)
			if err := td.d.Withdraw(ctx, applyEnv); err != nil {
				t.Fatalf("Withdraw with rows that may hold content: %v", err)
			}
			wantNoRows(t, td)
			var removed []string
			for _, c := range td.carrier.removeFileCalls.all() {
				removed = append(removed, c.Path)
			}
			slices.Sort(removed)
			if want := slices.Sorted(slices.Values([]string{statusFilePath, planHelperPath + ".conf", planAgentPath})); !reflect.DeepEqual(removed, want) {
				t.Errorf("RemoveFile paths = %v, want %v", removed, want)
			}
			if n := td.carrier.removeSocketCalls.count(); n != 1 {
				t.Errorf("RemoveSocket was called %d times for an uncertain socket row, want once", n)
			}
		})

		t.Run("a placeholder row", func(t *testing.T) {
			td, ctx := applyDeliveries(t, e)
			statusSeed(t, td, statusPlan(), false, nil,
				statusRow(classFile, statusFilePath, ""), statusPlaceholderRow(classHelper, planHelperPath))
			if err := td.d.Withdraw(ctx, applyEnv); err != nil {
				t.Fatalf("Withdraw with a placeholder row: %v", err)
			}
			wantNoRows(t, td)
			var removed []string
			for _, c := range td.carrier.removeFileCalls.all() {
				removed = append(removed, c.Path)
			}
			if want := []string{statusFilePath}; !reflect.DeepEqual(removed, want) {
				t.Errorf("RemoveFile paths = %v, want only %v: the placeholder row has nothing written", removed, want)
			}
		})
	})
}

// TestWithdrawSocketRowFirst checks that the signing socket is removed before
// any file, and that a socket row of an ssh-agent helper is the only one that
// goes through RemoveSocket.
func TestWithdrawSocketRowFirst(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	withdrawSeed(t, td)
	var log withdrawLog
	td.carrier.removeSocketFn = func(_ context.Context, _ string, h HelperTarget) error {
		log.add("socket " + h.Path)
		return nil
	}
	td.carrier.removeFileFn = func(_ context.Context, _, p string) error {
		log.add("file " + p)
		return nil
	}
	if err := td.d.Withdraw(ctx, applyEnv); err != nil {
		t.Fatalf("Withdraw: %v", err)
	}
	calls := log.all()
	if len(calls) != 6 || calls[0] != "socket "+planAgentPath {
		t.Errorf("carrier calls = %v, want the socket first and then the five files", calls)
	}
	for _, c := range calls[1:] {
		if c[:5] != "file " {
			t.Errorf("a call after the socket is %q, want a file", c)
		}
	}
}

// TestWithdrawHelperBeforeConf checks that the helper program of each helper
// item is removed before its conf file.
func TestWithdrawHelperBeforeConf(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	withdrawSeed(t, td)
	if err := td.d.Withdraw(ctx, applyEnv); err != nil {
		t.Fatalf("Withdraw: %v", err)
	}
	var removed []string
	for _, c := range td.carrier.removeFileCalls.all() {
		removed = append(removed, c.Path)
	}
	for _, program := range []string{planHelperPath, planAgentPath} {
		p, c := slices.Index(removed, program), slices.Index(removed, program+confSuffix)
		if p < 0 || c < 0 || p > c {
			t.Errorf("RemoveFile paths = %v, want %s before %s", removed, program, program+confSuffix)
		}
	}
}

// TestWithdrawKeepsConfWhileHelperStays checks that the conf file of a helper
// program the carrier cannot remove stays for the retry, and that the failure
// is answered.
func TestWithdrawKeepsConfWhileHelperStays(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	withdrawSeed(t, td)
	td.carrier.removeFileFn = func(_ context.Context, _, p string) error {
		if p == planHelperPath {
			return errFake
		}
		return nil
	}
	if err := td.d.Withdraw(ctx, applyEnv); !errors.Is(err, errFake) {
		t.Fatalf("Withdraw: err = %v, want it to wrap the failure", err)
	}
	var removed []string
	for _, c := range td.carrier.removeFileCalls.all() {
		removed = append(removed, c.Path)
	}
	if slices.Contains(removed, planHelperPath+confSuffix) || !slices.Contains(removed, planAgentPath+confSuffix) {
		t.Errorf("RemoveFile paths = %v, want %s kept and the other conf file removed", removed, planHelperPath+confSuffix)
	}
	var left []string
	for _, r := range statusRowsOf(t, td) {
		left = append(left, r.Path)
	}
	slices.Sort(left)
	if want := []string{planHelperPath, planHelperPath + confSuffix}; !reflect.DeepEqual(left, want) {
		t.Errorf("rows left = %v, want %v", left, want)
	}
}

// TestRemovalOrderCoversEveryClass checks that every delivery row class the
// package declares, as a string constant named class..., has a place in
// removalOrder.
func TestRemovalOrderCoversEveryClass(t *testing.T) {
	sources, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var classes []string
	for _, name := range sources {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := goparser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", name, err)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, id := range vs.Names {
					if !strings.HasPrefix(id.Name, "class") || i >= len(vs.Values) {
						continue
					}
					if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						class, err := strconv.Unquote(lit.Value)
						if err != nil {
							t.Fatalf("the value of %s: %v", id.Name, err)
						}
						classes = append(classes, class)
					}
				}
			}
		}
	}
	if len(classes) == 0 {
		t.Fatal("the package's sources declare no class constant")
	}
	for _, class := range classes {
		if removalStage(class) < 0 {
			t.Errorf("the class %q has no place in removalOrder", class)
		}
	}
}

// TestWithdrawPartialFailureThenRetry checks that a row the carrier cannot
// remove stays, with the conf file of a helper program that stays, while the
// others go, that the error wraps every cause, and that a retry once the
// carrier recovers removes what is left and nothing else.
func TestWithdrawPartialFailureThenRetry(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		td, ctx := applyDeliveries(t, e)
		withdrawSeed(t, td)
		busy := fmt.Errorf("%w: scripted", ErrBusy)
		stopped := fmt.Errorf("%w: scripted", ErrNotRunning)
		td.carrier.removeFileFn = func(_ context.Context, _, p string) error {
			switch p {
			case planHelperPath + ".conf":
				return busy
			case statusFilePath:
				return stopped
			case planAgentPath:
				return errFake
			}
			return nil
		}

		err := td.d.Withdraw(ctx, applyEnv)
		if !errors.Is(err, ErrBusy) || !errors.Is(err, ErrNotRunning) || !errors.Is(err, errFake) {
			t.Fatalf("Withdraw: err = %v, want it to wrap every cause", err)
		}
		row, _ := applyRow(t, td, applyEnv)
		if !row.Withdrawn {
			t.Error("a withdrawal that is not complete left the plan unmarked")
		}
		var left []string
		for _, r := range statusRowsOf(t, td) {
			if r.DesiredDigest != "" {
				t.Errorf("the %s row %q left behind has a desired digest", r.Class, r.Path)
			}
			left = append(left, r.Path)
		}
		slices.Sort(left)
		if want := []string{planHelperPath + ".conf", planAgentPath, planAgentPath + ".conf", statusFilePath}; !reflect.DeepEqual(left, slices.Sorted(slices.Values(want))) {
			t.Errorf("rows left = %v, want %v", left, want)
		}
		if n := td.carrier.removeSocketCalls.count(); n != 1 {
			t.Errorf("RemoveSocket was called %d times, want once", n)
		}

		td.carrier.removeFileFn = nil
		removeCalls := td.carrier.removeFileCalls.count()
		if err = td.d.Withdraw(ctx, applyEnv); err != nil {
			t.Fatalf("Withdraw after the carrier recovered: %v", err)
		}
		wantNoRows(t, td)
		if n := td.carrier.removeFileCalls.count() - removeCalls; n != 4 {
			t.Errorf("the retry called RemoveFile %d times, want 4", n)
		}
		if n := td.carrier.removeSocketCalls.count(); n != 1 {
			t.Errorf("the retry called RemoveSocket again: %d calls in all, want 1", n)
		}
		if err = td.d.Withdraw(ctx, applyEnv); err != nil {
			t.Errorf("a repeated Withdraw: %v", err)
		}
	})
}

// TestWithdrawGoneIsRemoved checks that a thing the carrier reports gone
// counts as removed.
func TestWithdrawGoneIsRemoved(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	withdrawSeed(t, td)
	gone := fmt.Errorf("%w: scripted", ErrGone)
	td.carrier.removeFileFn = func(context.Context, string, string) error { return gone }
	td.carrier.removeSocketFn = func(context.Context, string, HelperTarget) error { return gone }
	if err := td.d.Withdraw(ctx, applyEnv); err != nil {
		t.Fatalf("Withdraw when everything is gone: %v", err)
	}
	wantNoRows(t, td)
}

// TestWithdrawDisabledTenant checks that Withdraw enters the tenant with
// EnterRegistered, so a tenant that is not served is withdrawn all the same.
func TestWithdrawDisabledTenant(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	withdrawSeed(t, td)
	catalog := &withdrawCatalog{Catalog: td.d.catalog}
	td.d.catalog = catalog
	disabled := tenant.Tenant{ID: applyTenant, Name: applyTenant, Status: tenant.StatusDisabled}
	if err := td.database.roster.Put(t.Context(), disabled); err != nil {
		t.Fatalf("disabling the tenant: %v", err)
	}
	if _, err := td.database.roster.Enter(t.Context(), applyTenant); !errors.Is(err, tenant.ErrTenantDisabled) {
		t.Fatalf("Enter of the disabled tenant: err = %v, want ErrTenantDisabled", err)
	}

	if err := td.d.Withdraw(ctx, applyEnv); err != nil {
		t.Fatalf("Withdraw for a disabled tenant: %v", err)
	}
	if !reflect.DeepEqual(catalog.registered, []tenant.ID{applyTenant}) || len(catalog.entered) != 0 {
		t.Errorf("the tenant was entered with EnterRegistered %v and Enter %v, want EnterRegistered once", catalog.registered, catalog.entered)
	}
	if calls := td.leases.acquireCalls.all(); len(calls) != 1 || calls[0].Tenant != applyTenant {
		t.Errorf("acquire calls = %+v, want one in the tenant", calls)
	}
	wantNoRows(t, td)
}

// TestWithdrawTouchesNoCore checks that Withdraw leaves the uses of the core
// and the directories alone, does not converge, and writes nothing into the
// environment.
func TestWithdrawTouchesNoCore(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	before := withdrawSeed(t, td)
	if err := td.d.Withdraw(ctx, applyEnv); err != nil {
		t.Fatalf("Withdraw: %v", err)
	}
	u := td.uses
	if n := u.holdCalls.count() + u.refreshCalls.count() + u.releaseCalls.count() + u.snapshotCalls.count() +
		u.previewCalls.count() + u.directoryCalls.count() + u.valueCalls.count(); n != 0 {
		t.Errorf("Withdraw made %d calls to the core, want none", n)
	}
	c := td.carrier
	if n := c.unplaceDirCalls.count() + c.placeDirCalls.count() + c.writeFileCalls.count() + c.placeSocketCalls.count() +
		c.statCalls.count() + c.checkDirCalls.count() + c.declareDirCalls.count(); n != 0 {
		t.Errorf("Withdraw made %d calls that write or ask about the environment, want none", n)
	}
	if n := td.converger.convergeCalls.count(); n != 0 {
		t.Errorf("Withdraw converged %d times, want never", n)
	}
	if after, _ := applyRow(t, td, applyEnv); after.Dirs != before.Dirs || after.RunUID != before.RunUID {
		t.Error("Withdraw changed the recorded directories")
	}
}

// TestWithdrawNoPlan checks that an environment with no plan, or whose row is
// deleted before the lease is taken, answers nil without touching anything,
// and the refusals: a context without a tenant, an unregistered carrier kind.
func TestWithdrawNoPlan(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		td, ctx := applyDeliveries(t, e)
		if err := td.d.Withdraw(ctx, applyEnv); err != nil {
			t.Errorf("Withdraw with no row: %v", err)
		}
		if err := td.database.session(t).Create(&planRow{TenantID: applyTenant, Kind: applyEnv.Kind, ID: applyEnv.ID}).Error; err != nil {
			t.Fatalf("seeding an empty plan row: %v", err)
		}
		if err := td.d.Withdraw(ctx, applyEnv); err != nil {
			t.Errorf("Withdraw with a row that never held a plan: %v", err)
		}
		if row, _ := applyRow(t, td, applyEnv); row.Withdrawn {
			t.Error("Withdraw marked an environment that has no plan")
		}
		if n := td.leases.acquireCalls.count(); n != 0 {
			t.Errorf("the lease was taken %d times for an environment with no plan, want never", n)
		}
		if err := td.d.Withdraw(t.Context(), applyEnv); !errors.Is(err, ErrNotFound) {
			t.Errorf("Withdraw without a tenant: err = %v, want ErrNotFound", err)
		}
		other := Environment{Kind: "nowhere", ID: applyEnv.ID}
		if err := td.d.Withdraw(ctx, other); !errors.Is(err, ErrUnsupported) {
			t.Errorf("Withdraw of an unregistered kind: err = %v, want ErrUnsupported", err)
		}
	})

	td, ctx := applyDeliveries(t, engines[0])
	withdrawSeed(t, td)
	td.leases.acquireFn = func(context.Context, Environment, bool) (heldLease, error) {
		return nil, fmt.Errorf("%w: the plan row is gone", ErrNotFound)
	}
	if err := td.d.Withdraw(ctx, applyEnv); err != nil {
		t.Errorf("Withdraw when the row was forgotten before the lease: %v", err)
	}
	if n := td.carrier.removeFileCalls.count() + td.carrier.removeSocketCalls.count(); n != 0 {
		t.Errorf("the carrier was called %d times for a forgotten environment, want never", n)
	}
}

// TestWithdrawLeaseLost checks that Withdraw waits for a lease it cannot take
// yet, and that a lease lost before the first write or between two removals
// makes it give up with an error wrapping errLeaseLost and no further removal.
func TestWithdrawLeaseLost(t *testing.T) {
	t.Run("waits for the lease", func(t *testing.T) {
		td, ctx := applyDeliveries(t, engines[0])
		withdrawSeed(t, td)
		entered := make(chan struct{})
		gate := make(chan struct{})
		td.leases.acquireFn = func(ctx context.Context, _ Environment, fg bool) (heldLease, error) {
			if !fg {
				t.Error("Withdraw took the lease in the background way")
			}
			close(entered)
			select {
			case <-gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return newFakeLease(ctx), nil
		}
		done := make(chan error, 1)
		go func() { done <- td.d.Withdraw(ctx, applyEnv) }()
		limit := coretest.Scale(10 * time.Second)
		select {
		case <-entered:
		case <-time.After(limit):
			t.Fatalf("Withdraw did not ask for the lease within %v", limit)
		}
		select {
		case err := <-done:
			t.Fatalf("Withdraw returned %v before it had the lease", err)
		default:
		}
		if row, _ := applyRow(t, td, applyEnv); row.Withdrawn || td.carrier.removeFileCalls.count() != 0 {
			t.Error("Withdraw wrote before it had the lease")
		}
		close(gate)
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("Withdraw after the lease was taken: %v", err)
			}
		case <-time.After(limit):
			t.Fatalf("Withdraw did not return within %v of taking the lease", limit)
		}
		wantNoRows(t, td)
	})

	t.Run("a lease that cannot be released", func(t *testing.T) {
		logger, logs := newLockedLogger()
		td, ctx := applyDeliveries(t, engines[0], withLogger(logger))
		withdrawSeed(t, td)
		td.leases.acquireFn = unreleasableLease
		if err := td.d.Withdraw(ctx, applyEnv); err != nil {
			t.Errorf("Withdraw when the lease cannot be released: %v", err)
		}
		wantNoRows(t, td)
		if row, _ := applyRow(t, td, applyEnv); !row.Withdrawn {
			t.Error("the plan is not marked withdrawn")
		}
		wantReleaseWarning(t, logs)
	})

	t.Run("lost before the first write", func(t *testing.T) {
		td, ctx := applyDeliveries(t, engines[0])
		withdrawSeed(t, td)
		td.leases.CheckErr = errLeaseLost
		err := td.d.Withdraw(ctx, applyEnv)
		if !errors.Is(err, errLeaseLost) {
			t.Fatalf("Withdraw when the lease is lost: err = %v, want errLeaseLost wrapped", err)
		}
		for name, sentinel := range allSentinels() {
			if errors.Is(err, sentinel) {
				t.Errorf("the error of a lost lease matches %s", name)
			}
		}
		if row, _ := applyRow(t, td, applyEnv); row.Withdrawn {
			t.Error("a lost lease left the plan marked withdrawn")
		}
		for _, r := range statusRowsOf(t, td) {
			if r.DesiredDigest == "" {
				t.Errorf("a lost lease emptied the desired digest of the %s row %q", r.Class, r.Path)
			}
		}
		if n := td.carrier.removeFileCalls.count() + td.carrier.removeSocketCalls.count(); n != 0 {
			t.Errorf("the carrier was called %d times after the lease was lost, want never", n)
		}
	})

	t.Run("lost between two removals", func(t *testing.T) {
		td, ctx := applyDeliveries(t, engines[0])
		withdrawSeed(t, td)
		td.carrier.removeSocketFn = func(context.Context, string, HelperTarget) error {
			leases := td.leases.handed()
			leases[len(leases)-1].lose()
			return nil
		}
		err := td.d.Withdraw(ctx, applyEnv)
		if !errors.Is(err, errLeaseLost) {
			t.Fatalf("Withdraw when the lease ends during the removals: err = %v, want errLeaseLost wrapped", err)
		}
		if n := td.carrier.removeFileCalls.count(); n != 0 {
			t.Errorf("RemoveFile was called %d times after the lease was lost, want never", n)
		}
		if rows := statusRowsOf(t, td); len(rows) != 6 {
			t.Errorf("%d rows remain, want all 6: none was deleted under a lost lease", len(rows))
		}
	})
}

// TestWithdrawThenApplyClearsMark checks that the withdrawal is the mark and
// the emptied digests, which the next Apply clears: Withdraw leaves the plan
// version where it was.
func TestWithdrawThenApplyClearsMark(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	mustApply(t, td, ctx, validPlan())
	if err := td.d.Withdraw(ctx, applyEnv); err != nil {
		t.Fatalf("Withdraw: %v", err)
	}
	if row, _ := applyRow(t, td, applyEnv); !row.Withdrawn || row.PlanVersion != 1 {
		t.Errorf("after Withdraw: withdrawn %v, plan_version %d, want true, 1", row.Withdrawn, row.PlanVersion)
	}
	mustApply(t, td, ctx, validPlan())
	if row, _ := applyRow(t, td, applyEnv); row.Withdrawn || row.PlanVersion != 2 {
		t.Errorf("after Apply: withdrawn %v, plan_version %d, want false, 2", row.Withdrawn, row.PlanVersion)
	}
}
