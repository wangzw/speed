package local

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/tenant"
)

var (
	_ delivery.Deliveries = (*fakeDeliveries)(nil)
	_ delivery.Helpers    = (*fakeHelpers)(nil)
	_ tenant.Catalog      = (*enterCatalog)(nil)
)

// enterCatalog is a tenant.Catalog whose EnterRegistered answers the error
// enter returns for the context it is given, and that context when enter
// returns nil. Only EnterRegistered is served.
type enterCatalog struct {
	tenant.Catalog

	enter func(ctx context.Context) error
}

func (c *enterCatalog) EnterRegistered(ctx context.Context, _ tenant.ID) (context.Context, error) {
	if err := c.enter(ctx); err != nil {
		return nil, err
	}
	return ctx, nil
}

// errFakeUnexpected answers a stand-in method no case of this package calls.
var errFakeUnexpected = errors.New("fake: unexpected call")

// tenantIn returns the tenant ctx carries, empty when it carries none.
func tenantIn(ctx context.Context) string {
	id, _ := tenant.FromContext(ctx)
	return string(id)
}

// deliveriesCall is one call a fakeDeliveries received: the method, the
// environment and the tenant its context carried.
type deliveriesCall struct {
	Method string
	Env    delivery.Environment
	Tenant string
}

// fakeDeliveries stands in for the delivery layer. Sync, Withdraw, Status and
// Forget record each call and then run their function field, which may call
// back into the carrier; a nil field answers nil and the zero status. The
// other methods answer errFakeUnexpected. Set the fields before the carrier
// runs.
type fakeDeliveries struct {
	SyncFunc     func(ctx context.Context, env delivery.Environment) error
	WithdrawFunc func(ctx context.Context, env delivery.Environment) error
	StatusFunc   func(ctx context.Context, env delivery.Environment) (delivery.PlanStatus, error)
	ForgetFunc   func(ctx context.Context, env delivery.Environment) error

	mu    sync.Mutex
	calls []deliveriesCall
}

func (f *fakeDeliveries) record(ctx context.Context, method string, env delivery.Environment) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, deliveriesCall{Method: method, Env: env, Tenant: tenantIn(ctx)})
}

// Calls returns the calls received so far, in order.
func (f *fakeDeliveries) Calls() []deliveriesCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// CallsTo returns the calls of one method received so far, in order.
func (f *fakeDeliveries) CallsTo(method string) []deliveriesCall {
	var out []deliveriesCall
	for _, call := range f.Calls() {
		if call.Method == method {
			out = append(out, call)
		}
	}
	return out
}

func (f *fakeDeliveries) Prepare(context.Context, string, delivery.Plan) (delivery.Prepared, error) {
	return delivery.Prepared{}, errFakeUnexpected
}

func (f *fakeDeliveries) Apply(context.Context, delivery.Environment, delivery.Plan) error {
	return errFakeUnexpected
}

func (f *fakeDeliveries) Env(context.Context, delivery.Environment) (delivery.EnvResult, error) {
	return delivery.EnvResult{}, errFakeUnexpected
}

func (f *fakeDeliveries) Sync(ctx context.Context, env delivery.Environment) error {
	f.record(ctx, "Sync", env)
	if f.SyncFunc == nil {
		return nil
	}
	return f.SyncFunc(ctx, env)
}

func (f *fakeDeliveries) Forget(ctx context.Context, env delivery.Environment) error {
	f.record(ctx, "Forget", env)
	if f.ForgetFunc == nil {
		return nil
	}
	return f.ForgetFunc(ctx, env)
}

func (f *fakeDeliveries) Status(ctx context.Context, env delivery.Environment) (delivery.PlanStatus, error) {
	f.record(ctx, "Status", env)
	if f.StatusFunc == nil {
		return delivery.PlanStatus{}, nil
	}
	return f.StatusFunc(ctx, env)
}

func (f *fakeDeliveries) Withdraw(ctx context.Context, env delivery.Environment) error {
	f.record(ctx, "Withdraw", env)
	if f.WithdrawFunc == nil {
		return nil
	}
	return f.WithdrawFunc(ctx, env)
}

// helperCall is one call a fakeHelpers received: the environment, the tenant
// its context carried and the request.
type helperCall struct {
	Env     delivery.Environment
	Tenant  string
	Request delivery.HelperRequest
}

// fakeHelpers stands in for the helper answers. Answer records each call and
// then runs AnswerFunc; a nil field answers the zero reply. Set the field
// before the carrier runs.
type fakeHelpers struct {
	AnswerFunc func(ctx context.Context, env delivery.Environment, r delivery.HelperRequest) (delivery.HelperReply, error)

	mu    sync.Mutex
	calls []helperCall
}

// Calls returns the calls received so far, in order.
func (f *fakeHelpers) Calls() []helperCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeHelpers) Answer(ctx context.Context, env delivery.Environment, r delivery.HelperRequest) (delivery.HelperReply, error) {
	f.mu.Lock()
	f.calls = append(f.calls, helperCall{Env: env, Tenant: tenantIn(ctx), Request: r})
	f.mu.Unlock()
	if f.AnswerFunc == nil {
		return delivery.HelperReply{}, nil
	}
	return f.AnswerFunc(ctx, env, r)
}
