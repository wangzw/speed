package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/event"
	sbx "github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

// The doubles below record every call before running the function field of
// its method; a method whose function field is nil answers zero values and
// nil. The function fields are set before a double is shared between
// goroutines; the calls and the recorded state are safe for concurrent use.

// fakeCalls is the call record of one method of a double. It is safe for
// concurrent use.
type fakeCalls[T any] struct {
	mu   sync.Mutex
	list []T
}

func (c *fakeCalls[T]) record(call T) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list = append(c.list, call)
}

// all returns a copy of the calls in the order they were made.
func (c *fakeCalls[T]) all() []T {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.list)
}

// count returns how many calls were made.
func (c *fakeCalls[T]) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.list)
}

// testTenantKey is the context key under which the tests and fakeCatalog put
// a tenant, read by the product's tenantOf in newTestProduct.
type testTenantKey struct{}

// withTestTenant returns ctx carrying the tenant id under testTenantKey.
func withTestTenant(ctx context.Context, id tenant.ID) context.Context {
	return context.WithValue(ctx, testTenantKey{}, id)
}

// testTenantOf returns the tenant withTestTenant put in ctx.
func testTenantOf(ctx context.Context) (tenant.ID, bool) {
	id, ok := ctx.Value(testTenantKey{}).(tenant.ID)
	return id, ok && id != ""
}

// callCtx is what a recorded call keeps of its context: the context, the
// tenant testTenantOf reads from it and whether it had ended, both at the
// moment of the call.
type callCtx struct {
	Ctx    context.Context
	Tenant string
	Ended  bool
}

func newCallCtx(ctx context.Context) callCtx {
	id, _ := testTenantOf(ctx)
	return callCtx{Ctx: ctx, Tenant: string(id), Ended: ctx.Err() != nil}
}

type sbCreateCall struct {
	callCtx
	Decl sbx.Declaration
}

type sbIDCall struct {
	callCtx
	ID string
}

type sbListCall struct {
	callCtx
	Query sbx.ListQuery
}

type sbSuspendCall struct {
	callCtx
	ID   string
	Opts sbx.SuspendOptions
}

type sbRunCall struct {
	callCtx
	ID   string
	Spec sbx.CommandSpec
}

type sbCommandCall struct {
	callCtx
	CommandID string
}

type sbOutputCall struct {
	callCtx
	CommandID string
	Query     sbx.OutputQuery
}

type sbCommandsCall struct {
	callCtx
	ID    string
	Query sbx.CommandQuery
}

type sbWriteInputCall struct {
	callCtx
	CommandID  string
	Reader     io.Reader
	CloseAfter bool
}

type sbResizeCall struct {
	callCtx
	CommandID string
	Size      sbx.TerminalSize
}

type sbFileCall struct {
	callCtx
	ID   string
	Path string
}

// sbWriteFileCall keeps the reader WriteFile was given and, in Content, the
// bytes the double read from it.
type sbWriteFileCall struct {
	callCtx
	ID      string
	Path    string
	Reader  io.Reader
	Content []byte
	Size    int64
	Opts    sbx.WriteOptions
}

// fakeSandboxes is an sbx.Sandboxes. WriteFile reads its reader to the end
// before recording the call and hands writeFileFn a fresh reader over the
// same bytes.
type fakeSandboxes struct {
	createFn        func(ctx context.Context, d sbx.Declaration) (sbx.Sandbox, error)
	getFn           func(ctx context.Context, id string) (sbx.Sandbox, error)
	listFn          func(ctx context.Context, q sbx.ListQuery) ([]sbx.Sandbox, error)
	suspendFn       func(ctx context.Context, id string, opts sbx.SuspendOptions) error
	resumeFn        func(ctx context.Context, id string) error
	destroyFn       func(ctx context.Context, id string) error
	runFn           func(ctx context.Context, id string, spec sbx.CommandSpec) (sbx.Command, error)
	commandFn       func(ctx context.Context, commandID string) (sbx.Command, error)
	outputFn        func(ctx context.Context, commandID string, q sbx.OutputQuery) (sbx.OutputReader, error)
	discardOutputFn func(ctx context.Context, commandID string) error
	cancelFn        func(ctx context.Context, commandID string) error
	commandsFn      func(ctx context.Context, id string, q sbx.CommandQuery) ([]sbx.Command, error)
	writeInputFn    func(ctx context.Context, commandID string, r io.Reader, closeAfter bool) (int64, error)
	resizeFn        func(ctx context.Context, commandID string, size sbx.TerminalSize) error
	writeFileFn     func(ctx context.Context, id, path string, r io.Reader, size int64, opts sbx.WriteOptions) error
	readFileFn      func(ctx context.Context, id, path string) (io.ReadCloser, error)
	removeFileFn    func(ctx context.Context, id, path string) error

	createCalls        fakeCalls[sbCreateCall]
	getCalls           fakeCalls[sbIDCall]
	listCalls          fakeCalls[sbListCall]
	suspendCalls       fakeCalls[sbSuspendCall]
	resumeCalls        fakeCalls[sbIDCall]
	destroyCalls       fakeCalls[sbIDCall]
	runCalls           fakeCalls[sbRunCall]
	commandCalls       fakeCalls[sbCommandCall]
	outputCalls        fakeCalls[sbOutputCall]
	discardOutputCalls fakeCalls[sbCommandCall]
	cancelCalls        fakeCalls[sbCommandCall]
	commandsCalls      fakeCalls[sbCommandsCall]
	writeInputCalls    fakeCalls[sbWriteInputCall]
	resizeCalls        fakeCalls[sbResizeCall]
	writeFileCalls     fakeCalls[sbWriteFileCall]
	readFileCalls      fakeCalls[sbFileCall]
	removeFileCalls    fakeCalls[sbFileCall]
}

var _ sbx.Sandboxes = (*fakeSandboxes)(nil)

// callCount returns how many calls were made to all methods together.
func (f *fakeSandboxes) callCount() int {
	return f.createCalls.count() + f.getCalls.count() + f.listCalls.count() +
		f.suspendCalls.count() + f.resumeCalls.count() + f.destroyCalls.count() +
		f.runCalls.count() + f.commandCalls.count() + f.outputCalls.count() +
		f.discardOutputCalls.count() + f.cancelCalls.count() + f.commandsCalls.count() +
		f.writeInputCalls.count() + f.resizeCalls.count() + f.writeFileCalls.count() +
		f.readFileCalls.count() + f.removeFileCalls.count()
}

func (f *fakeSandboxes) Create(ctx context.Context, d sbx.Declaration) (sbx.Sandbox, error) {
	f.createCalls.record(sbCreateCall{newCallCtx(ctx), d})
	if f.createFn == nil {
		return sbx.Sandbox{}, nil
	}
	return f.createFn(ctx, d)
}

func (f *fakeSandboxes) Get(ctx context.Context, id string) (sbx.Sandbox, error) {
	f.getCalls.record(sbIDCall{newCallCtx(ctx), id})
	if f.getFn == nil {
		return sbx.Sandbox{}, nil
	}
	return f.getFn(ctx, id)
}

func (f *fakeSandboxes) List(ctx context.Context, q sbx.ListQuery) ([]sbx.Sandbox, error) {
	f.listCalls.record(sbListCall{newCallCtx(ctx), q})
	if f.listFn == nil {
		return nil, nil
	}
	return f.listFn(ctx, q)
}

func (f *fakeSandboxes) Suspend(ctx context.Context, id string, opts sbx.SuspendOptions) error {
	f.suspendCalls.record(sbSuspendCall{newCallCtx(ctx), id, opts})
	if f.suspendFn == nil {
		return nil
	}
	return f.suspendFn(ctx, id, opts)
}

func (f *fakeSandboxes) Resume(ctx context.Context, id string) error {
	f.resumeCalls.record(sbIDCall{newCallCtx(ctx), id})
	if f.resumeFn == nil {
		return nil
	}
	return f.resumeFn(ctx, id)
}

func (f *fakeSandboxes) Destroy(ctx context.Context, id string) error {
	f.destroyCalls.record(sbIDCall{newCallCtx(ctx), id})
	if f.destroyFn == nil {
		return nil
	}
	return f.destroyFn(ctx, id)
}

func (f *fakeSandboxes) Run(ctx context.Context, id string, spec sbx.CommandSpec) (sbx.Command, error) {
	f.runCalls.record(sbRunCall{newCallCtx(ctx), id, spec})
	if f.runFn == nil {
		return sbx.Command{}, nil
	}
	return f.runFn(ctx, id, spec)
}

func (f *fakeSandboxes) Command(ctx context.Context, commandID string) (sbx.Command, error) {
	f.commandCalls.record(sbCommandCall{newCallCtx(ctx), commandID})
	if f.commandFn == nil {
		return sbx.Command{}, nil
	}
	return f.commandFn(ctx, commandID)
}

func (f *fakeSandboxes) Output(ctx context.Context, commandID string, q sbx.OutputQuery) (sbx.OutputReader, error) {
	f.outputCalls.record(sbOutputCall{newCallCtx(ctx), commandID, q})
	if f.outputFn == nil {
		return nil, nil
	}
	return f.outputFn(ctx, commandID, q)
}

func (f *fakeSandboxes) DiscardOutput(ctx context.Context, commandID string) error {
	f.discardOutputCalls.record(sbCommandCall{newCallCtx(ctx), commandID})
	if f.discardOutputFn == nil {
		return nil
	}
	return f.discardOutputFn(ctx, commandID)
}

func (f *fakeSandboxes) Cancel(ctx context.Context, commandID string) error {
	f.cancelCalls.record(sbCommandCall{newCallCtx(ctx), commandID})
	if f.cancelFn == nil {
		return nil
	}
	return f.cancelFn(ctx, commandID)
}

func (f *fakeSandboxes) Commands(ctx context.Context, id string, q sbx.CommandQuery) ([]sbx.Command, error) {
	f.commandsCalls.record(sbCommandsCall{newCallCtx(ctx), id, q})
	if f.commandsFn == nil {
		return nil, nil
	}
	return f.commandsFn(ctx, id, q)
}

func (f *fakeSandboxes) WriteInput(ctx context.Context, commandID string, r io.Reader, closeAfter bool) (int64, error) {
	f.writeInputCalls.record(sbWriteInputCall{newCallCtx(ctx), commandID, r, closeAfter})
	if f.writeInputFn == nil {
		return 0, nil
	}
	return f.writeInputFn(ctx, commandID, r, closeAfter)
}

func (f *fakeSandboxes) Resize(ctx context.Context, commandID string, size sbx.TerminalSize) error {
	f.resizeCalls.record(sbResizeCall{newCallCtx(ctx), commandID, size})
	if f.resizeFn == nil {
		return nil
	}
	return f.resizeFn(ctx, commandID, size)
}

func (f *fakeSandboxes) WriteFile(ctx context.Context, id, path string, r io.Reader, size int64, opts sbx.WriteOptions) error {
	var content []byte
	var readErr error
	if r != nil {
		content, readErr = io.ReadAll(r)
	}
	f.writeFileCalls.record(sbWriteFileCall{newCallCtx(ctx), id, path, r, content, size, opts})
	if readErr != nil {
		return fmt.Errorf("fakeSandboxes.WriteFile: reading the content: %w", readErr)
	}
	if f.writeFileFn == nil {
		return nil
	}
	return f.writeFileFn(ctx, id, path, bytes.NewReader(content), size, opts)
}

func (f *fakeSandboxes) ReadFile(ctx context.Context, id, path string) (io.ReadCloser, error) {
	f.readFileCalls.record(sbFileCall{newCallCtx(ctx), id, path})
	if f.readFileFn == nil {
		return nil, nil
	}
	return f.readFileFn(ctx, id, path)
}

func (f *fakeSandboxes) RemoveFile(ctx context.Context, id, path string) error {
	f.removeFileCalls.record(sbFileCall{newCallCtx(ctx), id, path})
	if f.removeFileFn == nil {
		return nil
	}
	return f.removeFileFn(ctx, id, path)
}

// fakeOutputReader is an sbx.OutputReader over data, whose first byte sits at
// the given offset of the whole stream. Once data is read, Read answers end.
type fakeOutputReader struct {
	mu     sync.Mutex
	data   []byte
	offset int64
	end    error
	closed bool
}

var _ sbx.OutputReader = (*fakeOutputReader)(nil)

// newOutputReader returns a reader of data that answers io.EOF at its end.
func newOutputReader(offset int64, data string) *fakeOutputReader {
	return &fakeOutputReader{data: []byte(data), offset: offset, end: io.EOF}
}

// newBrokenOutputReader returns a reader of data that answers an error
// wrapping sbx.ErrRuntimeUnavailable at its end, as a stream cut off midway.
func newBrokenOutputReader(offset int64, data string) *fakeOutputReader {
	return &fakeOutputReader{
		data:   []byte(data),
		offset: offset,
		end:    fmt.Errorf("fake output stream cut off: %w", sbx.ErrRuntimeUnavailable),
	}
}

func (r *fakeOutputReader) Read(b []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.data) == 0 {
		return 0, r.end
	}
	n := copy(b, r.data)
	r.data = r.data[n:]
	r.offset += int64(n)
	return n, nil
}

func (r *fakeOutputReader) Offset() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.offset
}

func (r *fakeOutputReader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	return nil
}

// isClosed reports whether Close was called.
func (r *fakeOutputReader) isClosed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed
}

// outputSequence returns an outputFn that hands out readers in order, one per
// call, and answers an error once they are all handed out.
func outputSequence(readers ...sbx.OutputReader) func(context.Context, string, sbx.OutputQuery) (sbx.OutputReader, error) {
	var mu sync.Mutex
	next := 0
	return func(context.Context, string, sbx.OutputQuery) (sbx.OutputReader, error) {
		mu.Lock()
		defer mu.Unlock()
		if next == len(readers) {
			return nil, errors.New("outputSequence: no scripted reader left")
		}
		next++
		return readers[next-1], nil
	}
}

type envCall struct {
	callCtx
	Env delivery.Environment
}

// fakeDeliveries is a delivery.Deliveries. Prepare, Apply, Env, Status and
// Withdraw record their name in otherCalls and answer zero values and nil.
type fakeDeliveries struct {
	syncFn   func(ctx context.Context, env delivery.Environment) error
	forgetFn func(ctx context.Context, env delivery.Environment) error

	syncCalls   fakeCalls[envCall]
	forgetCalls fakeCalls[envCall]
	otherCalls  fakeCalls[string]
}

var _ delivery.Deliveries = (*fakeDeliveries)(nil)

func (f *fakeDeliveries) Prepare(context.Context, string, delivery.Plan) (delivery.Prepared, error) {
	f.otherCalls.record("Prepare")
	return delivery.Prepared{}, nil
}

func (f *fakeDeliveries) Apply(context.Context, delivery.Environment, delivery.Plan) error {
	f.otherCalls.record("Apply")
	return nil
}

func (f *fakeDeliveries) Env(context.Context, delivery.Environment) (delivery.EnvResult, error) {
	f.otherCalls.record("Env")
	return delivery.EnvResult{}, nil
}

func (f *fakeDeliveries) Sync(ctx context.Context, env delivery.Environment) error {
	f.syncCalls.record(envCall{newCallCtx(ctx), env})
	if f.syncFn == nil {
		return nil
	}
	return f.syncFn(ctx, env)
}

func (f *fakeDeliveries) Forget(ctx context.Context, env delivery.Environment) error {
	f.forgetCalls.record(envCall{newCallCtx(ctx), env})
	if f.forgetFn == nil {
		return nil
	}
	return f.forgetFn(ctx, env)
}

func (f *fakeDeliveries) Status(context.Context, delivery.Environment) (delivery.PlanStatus, error) {
	f.otherCalls.record("Status")
	return delivery.PlanStatus{}, nil
}

func (f *fakeDeliveries) Withdraw(context.Context, delivery.Environment) error {
	f.otherCalls.record("Withdraw")
	return nil
}

type answerCall struct {
	callCtx
	Env     delivery.Environment
	Request delivery.HelperRequest
}

// fakeHelpers is a delivery.Helpers.
type fakeHelpers struct {
	answerFn func(ctx context.Context, env delivery.Environment, r delivery.HelperRequest) (delivery.HelperReply, error)

	answerCalls fakeCalls[answerCall]
}

var _ delivery.Helpers = (*fakeHelpers)(nil)

func (f *fakeHelpers) Answer(ctx context.Context, env delivery.Environment, r delivery.HelperRequest) (delivery.HelperReply, error) {
	f.answerCalls.record(answerCall{newCallCtx(ctx), env, r})
	if f.answerFn == nil {
		return delivery.HelperReply{}, nil
	}
	return f.answerFn(ctx, env, r)
}

type tenantCall struct {
	callCtx
	ID tenant.ID
}

// fakeCatalog is a tenant.Catalog. Enter and EnterRegistered answer the error
// their function field returns when it is not nil, and otherwise ctx carrying
// the tenant under testTenantKey. The methods other than Enter,
// EnterRegistered and List record their name in otherCalls and answer zero
// values and nil.
type fakeCatalog struct {
	enterFn           func(ctx context.Context, id tenant.ID) error
	enterRegisteredFn func(ctx context.Context, id tenant.ID) error
	listFn            func(ctx context.Context) ([]tenant.Tenant, error)

	enterCalls           fakeCalls[tenantCall]
	enterRegisteredCalls fakeCalls[tenantCall]
	listCalls            fakeCalls[callCtx]
	otherCalls           fakeCalls[string]
}

var _ tenant.Catalog = (*fakeCatalog)(nil)

func (f *fakeCatalog) Enter(ctx context.Context, id tenant.ID) (context.Context, error) {
	f.enterCalls.record(tenantCall{newCallCtx(ctx), id})
	if f.enterFn != nil {
		if err := f.enterFn(ctx, id); err != nil {
			return nil, err
		}
	}
	return withTestTenant(ctx, id), nil
}

func (f *fakeCatalog) EnterRegistered(ctx context.Context, id tenant.ID) (context.Context, error) {
	f.enterRegisteredCalls.record(tenantCall{newCallCtx(ctx), id})
	if f.enterRegisteredFn != nil {
		if err := f.enterRegisteredFn(ctx, id); err != nil {
			return nil, err
		}
	}
	return withTestTenant(ctx, id), nil
}

func (f *fakeCatalog) List(ctx context.Context) ([]tenant.Tenant, error) {
	f.listCalls.record(newCallCtx(ctx))
	if f.listFn == nil {
		return nil, nil
	}
	return f.listFn(ctx)
}

func (f *fakeCatalog) Get(context.Context, tenant.ID) (tenant.Tenant, bool, error) {
	f.otherCalls.record("Get")
	return tenant.Tenant{}, false, nil
}

func (f *fakeCatalog) ByName(context.Context, string) (tenant.Tenant, bool, error) {
	f.otherCalls.record("ByName")
	return tenant.Tenant{}, false, nil
}

func (f *fakeCatalog) Put(context.Context, tenant.Tenant) error {
	f.otherCalls.record("Put")
	return nil
}

func (f *fakeCatalog) Create(context.Context, tenant.Tenant) error {
	f.otherCalls.record("Create")
	return nil
}

func (f *fakeCatalog) SetStatus(context.Context, tenant.ID, tenant.Status) error {
	f.otherCalls.record("SetStatus")
	return nil
}

func (f *fakeCatalog) SetStatusByAccount(context.Context, tenant.ID, tenant.Status) error {
	f.otherCalls.record("SetStatusByAccount")
	return nil
}

func (f *fakeCatalog) Delete(context.Context, tenant.ID) error {
	f.otherCalls.record("Delete")
	return nil
}

func (f *fakeCatalog) SetOwner(context.Context, tenant.ID, string) error {
	f.otherCalls.record("SetOwner")
	return nil
}

func (f *fakeCatalog) SetOwnerIfEmpty(context.Context, tenant.ID, string) (bool, error) {
	f.otherCalls.record("SetOwnerIfEmpty")
	return false, nil
}

func (f *fakeCatalog) SetProfile(context.Context, tenant.ID, tenant.Profile) error {
	f.otherCalls.record("SetProfile")
	return nil
}

type subscription struct {
	EventType string
	Name      string
	Handler   event.Handler
}

// fakeBus is an event.Bus that records subscriptions and published events and
// delivers nothing.
type fakeBus struct {
	subscribeCalls fakeCalls[subscription]
	publishCalls   fakeCalls[event.Event]
}

var _ event.Bus = (*fakeBus)(nil)

func (b *fakeBus) Publish(_ context.Context, evt event.Event) error {
	b.publishCalls.record(evt)
	return nil
}

func (b *fakeBus) Subscribe(eventType string, name string, h event.Handler) {
	b.subscribeCalls.record(subscription{eventType, name, h})
}

// handlers returns the handlers subscribed to eventType, in subscription
// order.
func (b *fakeBus) handlers(eventType string) []event.Handler {
	var out []event.Handler
	for _, s := range b.subscribeCalls.all() {
		if s.EventType == eventType {
			out = append(out, s.Handler)
		}
	}
	return out
}

// logRecorder collects what a logger writes, in slog's text format. It is safe
// for concurrent use.
type logRecorder struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logRecorder) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// String returns everything written so far.
func (l *logRecorder) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// logger returns a logger that writes every level into l.
func (l *logRecorder) logger() *slog.Logger {
	return slog.New(slog.NewTextHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// testStart is the moment the fake clock of newTestProduct starts at.
var testStart = time.Date(2026, time.March, 2, 9, 30, 0, 0, time.UTC)

// testMountSource is the mount source newTestProduct configures.
const testMountSource = "creds"

// testRig is a product built by newTestProduct together with its default
// doubles. A double an option replaced stays in the rig unused.
type testRig struct {
	p          *product
	sandboxes  *fakeSandboxes
	deliveries *fakeDeliveries
	helpers    *fakeHelpers
	catalog    *fakeCatalog
	clock      *clocktest.Manual
	logs       *logRecorder
}

// testOption changes the deps newTestProduct hands newProduct.
type testOption func(*deps)

func withSandboxes(s sbx.Sandboxes) testOption { return func(d *deps) { d.Sandboxes = s } }

func withDeliveries(s delivery.Deliveries) testOption { return func(d *deps) { d.Deliveries = s } }

func withHelpers(h delivery.Helpers) testOption { return func(d *deps) { d.Helpers = h } }

func withCatalog(c tenant.Catalog) testOption { return func(d *deps) { d.Catalog = c } }

func withClock(c clock.Clock) testOption { return func(d *deps) { d.Clock = c } }

func withLogger(l *slog.Logger) testOption { return func(d *deps) { d.Logger = l } }

func withoutMountSource() testOption { return func(d *deps) { d.MountSource = "" } }

// newTestProduct builds a product over fresh doubles, a fake clock at
// testStart, a logger into the rig's logRecorder and the mount source
// testMountSource, then applies opts. Its tenantOf reads the tenant
// withTestTenant and fakeCatalog put in a context.
func newTestProduct(t *testing.T, opts ...testOption) *testRig {
	t.Helper()
	r := &testRig{
		sandboxes:  &fakeSandboxes{},
		deliveries: &fakeDeliveries{},
		helpers:    &fakeHelpers{},
		catalog:    &fakeCatalog{},
		clock:      clocktest.New(testStart),
		logs:       &logRecorder{},
	}
	d := deps{
		Sandboxes:   r.sandboxes,
		Deliveries:  r.deliveries,
		Helpers:     r.helpers,
		Catalog:     r.catalog,
		Clock:       r.clock,
		Logger:      r.logs.logger(),
		MountSource: testMountSource,
	}
	for _, o := range opts {
		o(&d)
	}
	r.p = newProduct(d)
	r.p.tenantOf = testTenantOf
	return r
}

var errScripted = errors.New("scripted failure")

// isZero reports whether v is nil or the zero value of its type.
func isZero(v any) bool {
	return v == nil || reflect.ValueOf(v).IsZero()
}

// sandboxesCalls calls every method of s once with ctx and fixed arguments,
// returning each method's name and results.
func sandboxesCalls(ctx context.Context, s sbx.Sandboxes) []struct {
	name string
	got  any
	err  error
} {
	type result = struct {
		name string
		got  any
		err  error
	}
	var out []result
	add := func(name string, got any, err error) { out = append(out, result{name, got, err}) }
	sb, err := s.Create(ctx, sbx.Declaration{Image: "img"})
	add("Create", sb, err)
	sb, err = s.Get(ctx, "sb-1")
	add("Get", sb, err)
	list, err := s.List(ctx, sbx.ListQuery{Limit: 5})
	add("List", list, err)
	add("Suspend", nil, s.Suspend(ctx, "sb-1", sbx.SuspendOptions{Force: true}))
	add("Resume", nil, s.Resume(ctx, "sb-1"))
	add("Destroy", nil, s.Destroy(ctx, "sb-1"))
	cmd, err := s.Run(ctx, "sb-1", sbx.CommandSpec{Argv: []string{"tool"}})
	add("Run", cmd, err)
	cmd, err = s.Command(ctx, "cmd-1")
	add("Command", cmd, err)
	or, err := s.Output(ctx, "cmd-1", sbx.OutputQuery{Stream: sbx.Stdout, Offset: 3, Follow: true})
	add("Output", or, err)
	add("DiscardOutput", nil, s.DiscardOutput(ctx, "cmd-1"))
	add("Cancel", nil, s.Cancel(ctx, "cmd-1"))
	cmds, err := s.Commands(ctx, "sb-1", sbx.CommandQuery{Limit: 2})
	add("Commands", cmds, err)
	n, err := s.WriteInput(ctx, "cmd-1", nil, true)
	add("WriteInput", n, err)
	add("Resize", nil, s.Resize(ctx, "cmd-1", sbx.TerminalSize{Rows: 24, Cols: 80}))
	add("WriteFile", nil, s.WriteFile(ctx, "sb-1", "/a/b", bytes.NewReader([]byte("abc")), 3, sbx.WriteOptions{Mode: 0o600, Parents: true}))
	rc, err := s.ReadFile(ctx, "sb-1", "/a/b")
	add("ReadFile", rc, err)
	add("RemoveFile", nil, s.RemoveFile(ctx, "sb-1", "/a/b"))
	return out
}

// TestFakeSandboxesRecordsAndScripts checks that fakeSandboxes records the
// arguments of each of its methods, answers zero values and nil unscripted
// and the function field's results scripted, that its output readers end as
// scripted, and that it can be called concurrently.
func TestFakeSandboxesRecordsAndScripts(t *testing.T) {
	ctx := withTestTenant(t.Context(), "t1")
	cc := newCallCtx(ctx)
	if cc.Tenant != "t1" || cc.Ended {
		t.Fatalf("newCallCtx = %+v, want tenant t1, not ended", cc)
	}
	ended, cancel := context.WithCancel(ctx)
	cancel()
	if got := newCallCtx(ended); !got.Ended || got.Tenant != "t1" {
		t.Fatalf("newCallCtx of a cancelled context = %+v, want tenant t1, ended", got)
	}

	t.Run("unscripted", func(t *testing.T) {
		f := &fakeSandboxes{}
		results := sandboxesCalls(ctx, f)
		if len(results) != 17 {
			t.Fatalf("called %d methods, want 17", len(results))
		}
		for _, r := range results {
			if r.err != nil || !isZero(r.got) {
				t.Errorf("%s answered a value other than zero or the error %v unscripted, want the zero value and nil", r.name, r.err)
			}
		}
		if got := f.callCount(); got != 17 {
			t.Errorf("callCount = %d, want 17", got)
		}
		if got, want := f.createCalls.all(), []sbCreateCall{{cc, sbx.Declaration{Image: "img"}}}; !reflect.DeepEqual(got, want) {
			t.Errorf("createCalls holds %d calls that differ from the %d expected", len(got), len(want))
		}
		ids := []sbIDCall{{cc, "sb-1"}}
		for name, calls := range map[string]*fakeCalls[sbIDCall]{"Get": &f.getCalls, "Resume": &f.resumeCalls, "Destroy": &f.destroyCalls} {
			if got := calls.all(); !reflect.DeepEqual(got, ids) {
				t.Errorf("%s calls = %+v, want %+v", name, got, ids)
			}
		}
		cmdIDs := []sbCommandCall{{cc, "cmd-1"}}
		for name, calls := range map[string]*fakeCalls[sbCommandCall]{"Command": &f.commandCalls, "DiscardOutput": &f.discardOutputCalls, "Cancel": &f.cancelCalls} {
			if got := calls.all(); !reflect.DeepEqual(got, cmdIDs) {
				t.Errorf("%s calls = %+v, want %+v", name, got, cmdIDs)
			}
		}
		files := []sbFileCall{{cc, "sb-1", "/a/b"}}
		for name, calls := range map[string]*fakeCalls[sbFileCall]{"ReadFile": &f.readFileCalls, "RemoveFile": &f.removeFileCalls} {
			if got := calls.all(); !reflect.DeepEqual(got, files) {
				t.Errorf("%s calls = %+v, want %+v", name, got, files)
			}
		}
		checks := []struct {
			name      string
			got, want any
		}{
			{"List", f.listCalls.all(), []sbListCall{{cc, sbx.ListQuery{Limit: 5}}}},
			{"Suspend", f.suspendCalls.all(), []sbSuspendCall{{cc, "sb-1", sbx.SuspendOptions{Force: true}}}},
			{"Run", f.runCalls.all(), []sbRunCall{{cc, "sb-1", sbx.CommandSpec{Argv: []string{"tool"}}}}},
			{"Output", f.outputCalls.all(), []sbOutputCall{{cc, "cmd-1", sbx.OutputQuery{Stream: sbx.Stdout, Offset: 3, Follow: true}}}},
			{"Commands", f.commandsCalls.all(), []sbCommandsCall{{cc, "sb-1", sbx.CommandQuery{Limit: 2}}}},
			{"WriteInput", f.writeInputCalls.all(), []sbWriteInputCall{{cc, "cmd-1", nil, true}}},
			{"Resize", f.resizeCalls.all(), []sbResizeCall{{cc, "cmd-1", sbx.TerminalSize{Rows: 24, Cols: 80}}}},
		}
		for _, c := range checks {
			if !reflect.DeepEqual(c.got, c.want) {
				t.Errorf("%s calls differ from the expected ones", c.name)
			}
		}
		writes := f.writeFileCalls.all()
		if len(writes) != 1 {
			t.Fatalf("writeFileCalls holds %d calls, want one", len(writes))
		}
		w := writes[0]
		if w.callCtx != cc || w.ID != "sb-1" || w.Path != "/a/b" || string(w.Content) != "abc" || w.Size != 3 ||
			w.Opts != (sbx.WriteOptions{Mode: 0o600, Parents: true}) || w.Reader == nil {
			t.Errorf("writeFileCalls[0] is for %q %q with %d bytes read, size %d and options %+v, want sb-1, /a/b, content abc of size 3, mode 0600 with parents and the reader",
				w.ID, w.Path, len(w.Content), w.Size, w.Opts)
		}
	})

	t.Run("scripted", func(t *testing.T) {
		reader := newOutputReader(0, "")
		file := io.NopCloser(bytes.NewReader(nil))
		var written []byte
		f := &fakeSandboxes{
			createFn: func(context.Context, sbx.Declaration) (sbx.Sandbox, error) {
				return sbx.Sandbox{ID: "created"}, errScripted
			},
			getFn: func(context.Context, string) (sbx.Sandbox, error) { return sbx.Sandbox{ID: "got"}, errScripted },
			listFn: func(context.Context, sbx.ListQuery) ([]sbx.Sandbox, error) {
				return []sbx.Sandbox{{ID: "listed"}}, errScripted
			},
			suspendFn: func(context.Context, string, sbx.SuspendOptions) error { return errScripted },
			resumeFn:  func(context.Context, string) error { return errScripted },
			destroyFn: func(context.Context, string) error { return errScripted },
			runFn: func(context.Context, string, sbx.CommandSpec) (sbx.Command, error) {
				return sbx.Command{ID: "ran"}, errScripted
			},
			commandFn: func(context.Context, string) (sbx.Command, error) { return sbx.Command{ID: "cmd"}, errScripted },
			outputFn: func(context.Context, string, sbx.OutputQuery) (sbx.OutputReader, error) {
				return reader, errScripted
			},
			discardOutputFn: func(context.Context, string) error { return errScripted },
			cancelFn:        func(context.Context, string) error { return errScripted },
			commandsFn: func(context.Context, string, sbx.CommandQuery) ([]sbx.Command, error) {
				return []sbx.Command{{ID: "c"}}, errScripted
			},
			writeInputFn: func(context.Context, string, io.Reader, bool) (int64, error) { return 7, errScripted },
			resizeFn:     func(context.Context, string, sbx.TerminalSize) error { return errScripted },
			writeFileFn: func(_ context.Context, _, _ string, r io.Reader, _ int64, _ sbx.WriteOptions) error {
				written, _ = io.ReadAll(r)
				return errScripted
			},
			readFileFn:   func(context.Context, string, string) (io.ReadCloser, error) { return file, errScripted },
			removeFileFn: func(context.Context, string, string) error { return errScripted },
		}
		want := map[string]any{
			"Create":     sbx.Sandbox{ID: "created"},
			"Get":        sbx.Sandbox{ID: "got"},
			"List":       []sbx.Sandbox{{ID: "listed"}},
			"Run":        sbx.Command{ID: "ran"},
			"Command":    sbx.Command{ID: "cmd"},
			"Output":     reader,
			"Commands":   []sbx.Command{{ID: "c"}},
			"WriteInput": int64(7),
			"ReadFile":   file,
		}
		for _, r := range sandboxesCalls(ctx, f) {
			if !errors.Is(r.err, errScripted) {
				t.Errorf("%s answered error %v, want the scripted one", r.name, r.err)
			}
			if w, ok := want[r.name]; ok && !reflect.DeepEqual(r.got, w) {
				t.Errorf("%s answered a value other than the scripted one", r.name)
			}
		}
		if string(written) != "abc" {
			t.Errorf("writeFileFn read %d bytes that differ from the content WriteFile was given", len(written))
		}
		if got := f.callCount(); got != 17 {
			t.Errorf("callCount = %d, want 17", got)
		}
	})

	t.Run("output readers", func(t *testing.T) {
		r := newOutputReader(10, "abc")
		got, err := io.ReadAll(r)
		if err != nil || string(got) != "abc" || r.Offset() != 13 {
			t.Errorf("reading to the end gave %q, %v at offset %d, want abc, nil at 13", got, err, r.Offset())
		}
		if n, readErr := r.Read(make([]byte, 4)); n != 0 || !errors.Is(readErr, io.EOF) {
			t.Errorf("Read past the end = %d, %v, want 0, io.EOF", n, readErr)
		}
		broken := newBrokenOutputReader(4, "xy")
		got, err = io.ReadAll(broken)
		if string(got) != "xy" || !errors.Is(err, sbx.ErrRuntimeUnavailable) || broken.Offset() != 6 {
			t.Errorf("reading the cut-off stream gave %q, %v at offset %d, want xy, ErrRuntimeUnavailable at 6", got, err, broken.Offset())
		}
		if broken.isClosed() {
			t.Error("the reader reports closed before Close")
		}
		if err := broken.Close(); err != nil || !broken.isClosed() {
			t.Errorf("Close = %v, closed %v, want nil and closed", err, broken.isClosed())
		}
		next := outputSequence(r, broken)
		for i, want := range []sbx.OutputReader{r, broken} {
			if got, err := next(ctx, "cmd-1", sbx.OutputQuery{}); err != nil || got != want {
				t.Errorf("outputSequence call %d = %v, %v, want reader %d", i, got, err, i)
			}
		}
		if got, err := next(ctx, "cmd-1", sbx.OutputQuery{}); err == nil || got != nil {
			t.Errorf("outputSequence past its readers = %v, %v, want nil and an error", got, err)
		}
	})

	t.Run("concurrent", func(t *testing.T) {
		f := &fakeSandboxes{}
		const workers = 8
		var wg sync.WaitGroup
		for range workers {
			wg.Go(func() { sandboxesCalls(ctx, f) })
		}
		wg.Wait()
		if got := f.callCount(); got != workers*17 {
			t.Errorf("callCount = %d, want %d", got, workers*17)
		}
	})
}

// TestFakeDoublesRecordAndScript checks that fakeDeliveries, fakeHelpers,
// fakeCatalog and fakeBus record their calls and answer as scripted, that
// newTestProduct wires its doubles and applies its options, and that the
// doubles can be called concurrently.
func TestFakeDoublesRecordAndScript(t *testing.T) {
	ctx := withTestTenant(t.Context(), "t1")
	cc := newCallCtx(ctx)
	env := delivery.Environment{Kind: Kind, ID: "sb-1"}

	t.Run("deliveries", func(t *testing.T) {
		f := &fakeDeliveries{}
		if err := f.Sync(ctx, env); err != nil {
			t.Errorf("unscripted Sync = %v, want nil", err)
		}
		if err := f.Forget(ctx, env); err != nil {
			t.Errorf("unscripted Forget = %v, want nil", err)
		}
		f.syncFn = func(context.Context, delivery.Environment) error { return errScripted }
		f.forgetFn = func(context.Context, delivery.Environment) error { return errScripted }
		if err := f.Sync(ctx, env); !errors.Is(err, errScripted) {
			t.Errorf("scripted Sync = %v, want the scripted error", err)
		}
		if err := f.Forget(ctx, env); !errors.Is(err, errScripted) {
			t.Errorf("scripted Forget = %v, want the scripted error", err)
		}
		want := []envCall{{cc, env}, {cc, env}}
		if got := f.syncCalls.all(); !reflect.DeepEqual(got, want) {
			t.Errorf("syncCalls = %+v, want %+v", got, want)
		}
		if got := f.forgetCalls.all(); !reflect.DeepEqual(got, want) {
			t.Errorf("forgetCalls = %+v, want %+v", got, want)
		}
		prepared, err := f.Prepare(ctx, Kind, delivery.Plan{})
		if err != nil || !isZero(prepared) {
			t.Errorf("Prepare = %v, %v, want zero and nil", prepared, err)
		}
		envResult, err := f.Env(ctx, env)
		if err != nil || !isZero(envResult) {
			t.Errorf("Env answered a value other than zero or the error %v, want zero and nil", err)
		}
		status, err := f.Status(ctx, env)
		if err != nil || !isZero(status) {
			t.Errorf("Status = %v, %v, want zero and nil", status, err)
		}
		if err := f.Apply(ctx, env, delivery.Plan{}); err != nil {
			t.Errorf("Apply = %v, want nil", err)
		}
		if err := f.Withdraw(ctx, env); err != nil {
			t.Errorf("Withdraw = %v, want nil", err)
		}
		if got, want := f.otherCalls.all(), []string{"Prepare", "Env", "Status", "Apply", "Withdraw"}; !slices.Equal(got, want) {
			t.Errorf("otherCalls = %v, want %v", got, want)
		}
	})

	t.Run("helpers", func(t *testing.T) {
		f := &fakeHelpers{}
		req := delivery.HelperRequest{Path: "/h", Args: []string{"get"}, Stdin: []byte("in"), HostKey: []byte("hk")}
		if reply, err := f.Answer(ctx, env, req); err != nil || !isZero(reply) {
			t.Errorf("unscripted Answer answered a reply other than zero or the error %v, want zero and nil", err)
		}
		f.answerFn = func(context.Context, delivery.Environment, delivery.HelperRequest) (delivery.HelperReply, error) {
			return delivery.HelperReply{Stdout: []byte("out"), ExitCode: 3}, errScripted
		}
		reply, err := f.Answer(ctx, env, req)
		if !errors.Is(err, errScripted) || string(reply.Stdout) != "out" || reply.ExitCode != 3 {
			t.Errorf("scripted Answer answered a reply of %d bytes and exit code %d, and the error %v, want the scripted reply and error", len(reply.Stdout), reply.ExitCode, err)
		}
		want := []answerCall{{cc, env, req}, {cc, env, req}}
		if got := f.answerCalls.all(); !reflect.DeepEqual(got, want) {
			t.Errorf("answerCalls holds %d calls that differ from the %d expected", len(got), len(want))
		}
	})

	t.Run("catalog", func(t *testing.T) {
		f := &fakeCatalog{}
		base := t.Context()
		for name, enter := range map[string]func(context.Context, tenant.ID) (context.Context, error){
			"Enter": f.Enter, "EnterRegistered": f.EnterRegistered,
		} {
			entered, err := enter(base, "t2")
			if err != nil {
				t.Fatalf("unscripted %s = %v, want nil", name, err)
			}
			if id, ok := testTenantOf(entered); !ok || id != "t2" {
				t.Errorf("the context %s returned carries tenant %q, %v, want t2", name, id, ok)
			}
		}
		f.enterFn = func(context.Context, tenant.ID) error { return tenant.ErrTenantDisabled }
		f.enterRegisteredFn = func(context.Context, tenant.ID) error { return errScripted }
		if entered, err := f.Enter(base, "t3"); !errors.Is(err, tenant.ErrTenantDisabled) || entered != nil {
			t.Errorf("scripted Enter = %v, %v, want nil and the scripted error", entered, err)
		}
		if entered, err := f.EnterRegistered(base, "t3"); !errors.Is(err, errScripted) || entered != nil {
			t.Errorf("scripted EnterRegistered = %v, %v, want nil and the scripted error", entered, err)
		}
		bc := newCallCtx(base)
		want := []tenantCall{{bc, "t2"}, {bc, "t3"}}
		if got := f.enterCalls.all(); !reflect.DeepEqual(got, want) {
			t.Errorf("enterCalls = %+v, want %+v", got, want)
		}
		if got := f.enterRegisteredCalls.all(); !reflect.DeepEqual(got, want) {
			t.Errorf("enterRegisteredCalls = %+v, want %+v", got, want)
		}
		if list, err := f.List(ctx); err != nil || list != nil {
			t.Errorf("unscripted List = %v, %v, want nil and nil", list, err)
		}
		f.listFn = func(context.Context) ([]tenant.Tenant, error) {
			return []tenant.Tenant{{ID: "t4", Status: tenant.StatusDeleted}}, nil
		}
		if list, err := f.List(ctx); err != nil || len(list) != 1 || list[0].ID != "t4" {
			t.Errorf("scripted List = %v, %v, want the scripted tenants", list, err)
		}
		if got := f.listCalls.count(); got != 2 {
			t.Errorf("listCalls = %d, want 2", got)
		}
		results := []struct {
			name string
			got  any
			err  error
		}{}
		add := func(name string, got any, err error) {
			results = append(results, struct {
				name string
				got  any
				err  error
			}{name, got, err})
		}
		got, found, err := f.Get(ctx, "t1")
		add("Get", []any{got, found}, err)
		got, found, err = f.ByName(ctx, "n")
		add("ByName", []any{got, found}, err)
		add("Put", nil, f.Put(ctx, tenant.Tenant{}))
		add("Create", nil, f.Create(ctx, tenant.Tenant{}))
		add("SetStatus", nil, f.SetStatus(ctx, "t1", tenant.StatusActive))
		add("SetStatusByAccount", nil, f.SetStatusByAccount(ctx, "t1", tenant.StatusActive))
		add("Delete", nil, f.Delete(ctx, "t1"))
		add("SetOwner", nil, f.SetOwner(ctx, "t1", "o"))
		wrote, err := f.SetOwnerIfEmpty(ctx, "t1", "o")
		add("SetOwnerIfEmpty", wrote, err)
		add("SetProfile", nil, f.SetProfile(ctx, "t1", tenant.Profile{}))
		var names []string
		for _, r := range results {
			names = append(names, r.name)
			if r.err != nil {
				t.Errorf("%s = %v, want nil", r.name, r.err)
			}
			if pair, ok := r.got.([]any); ok {
				if !isZero(pair[0]) || pair[1] != false {
					t.Errorf("%s answered %v, want the zero tenant and false", r.name, pair)
				}
			} else if !isZero(r.got) {
				t.Errorf("%s answered %v, want the zero value", r.name, r.got)
			}
		}
		if got := f.otherCalls.all(); !slices.Equal(got, names) {
			t.Errorf("otherCalls = %v, want %v", got, names)
		}
	})

	t.Run("bus", func(t *testing.T) {
		b := &fakeBus{}
		var handled []string
		b.Subscribe("a.b", "sub-1", func(_ context.Context, evt event.Event) error {
			handled = append(handled, "first "+evt.Type)
			return nil
		})
		b.Subscribe("c.d", "sub-2", func(context.Context, event.Event) error { return errScripted })
		b.Subscribe("a.b", "sub-3", func(_ context.Context, evt event.Event) error {
			handled = append(handled, "second "+evt.Type)
			return nil
		})
		subs := b.subscribeCalls.all()
		if len(subs) != 3 || subs[0].EventType != "a.b" || subs[0].Name != "sub-1" ||
			subs[1].EventType != "c.d" || subs[1].Name != "sub-2" || subs[2].Name != "sub-3" {
			t.Fatalf("subscribeCalls = %+v, want the three subscriptions in order", subs)
		}
		for _, h := range b.handlers("a.b") {
			if err := h(ctx, event.Event{Type: "a.b"}); err != nil {
				t.Errorf("handler = %v, want nil", err)
			}
		}
		if want := []string{"first a.b", "second a.b"}; !slices.Equal(handled, want) {
			t.Errorf("handlers(a.b) ran %v, want %v", handled, want)
		}
		if hs := b.handlers("c.d"); len(hs) != 1 || !errors.Is(hs[0](ctx, event.Event{}), errScripted) {
			t.Errorf("handlers(c.d) = %d handlers, want the one subscribed", len(hs))
		}
		if hs := b.handlers("e.f"); len(hs) != 0 {
			t.Errorf("handlers(e.f) = %d handlers, want none", len(hs))
		}
		if err := b.Publish(ctx, event.Event{Type: "x.y"}); err != nil {
			t.Errorf("Publish = %v, want nil", err)
		}
		if got := b.publishCalls.all(); len(got) != 1 || got[0].Type != "x.y" {
			t.Errorf("publishCalls = %+v, want the published event", got)
		}
	})

	t.Run("newTestProduct", func(t *testing.T) {
		r := newTestProduct(t)
		p := r.p
		if p.sandboxes != r.sandboxes || p.deliveries != r.deliveries || p.helpers != r.helpers ||
			p.catalog != r.catalog || p.clock != r.clock || p.mountSource != testMountSource {
			t.Errorf("the product does not hold the rig's doubles and mount source %q", testMountSource)
		}
		if !p.clock.Now().Equal(testStart) {
			t.Errorf("the clock reads %v, want %v", p.clock.Now(), testStart)
		}
		if id, ok := p.tenantOf(ctx); !ok || id != "t1" {
			t.Errorf("tenantOf = %q, %v, want t1 from the test context", id, ok)
		}
		entered, err := r.catalog.Enter(t.Context(), "t5")
		if err != nil {
			t.Fatal(err)
		}
		if id, ok := p.tenantOf(entered); !ok || id != "t5" {
			t.Errorf("tenantOf = %q, %v on fakeCatalog's context, want t5", id, ok)
		}
		if _, ok := p.tenantOf(t.Context()); ok {
			t.Error("tenantOf found a tenant in a context without one")
		}
		p.logger.Debug("rig check", "sandbox_id", "sb-9")
		if got := r.logs.String(); !strings.Contains(got, `level=DEBUG msg="rig check" sandbox_id=sb-9`) {
			t.Errorf("the rig's logs hold %q, want the debug line", got)
		}

		other := &logRecorder{}
		sandboxes, deliveries, helpers, catalog := &fakeSandboxes{}, &fakeDeliveries{}, &fakeHelpers{}, &fakeCatalog{}
		manual := clocktest.New(testStart.Add(time.Hour))
		replaced := newTestProduct(t, withSandboxes(sandboxes), withDeliveries(deliveries), withHelpers(helpers),
			withCatalog(catalog), withClock(manual), withLogger(other.logger()), withoutMountSource()).p
		if replaced.sandboxes != sandboxes || replaced.deliveries != deliveries || replaced.helpers != helpers ||
			replaced.catalog != catalog || replaced.clock != manual || replaced.mountSource != "" {
			t.Error("the options did not replace every dependency and clear the mount source")
		}
		replaced.logger.Info("replaced")
		if !strings.Contains(other.String(), "msg=replaced") {
			t.Errorf("the replacing logger holds %q, want the line", other.String())
		}
	})

	t.Run("concurrent", func(t *testing.T) {
		r := newTestProduct(t)
		b := &fakeBus{}
		const workers = 8
		var wg sync.WaitGroup
		for range workers {
			wg.Go(func() {
				_ = r.deliveries.Sync(ctx, env)
				_ = r.deliveries.Forget(ctx, env)
				_, _ = r.helpers.Answer(ctx, env, delivery.HelperRequest{Path: "/h"})
				_, _ = r.catalog.Enter(ctx, "t1")
				_, _ = r.catalog.EnterRegistered(ctx, "t1")
				_, _ = r.catalog.List(ctx)
				b.Subscribe("a.b", "s", func(context.Context, event.Event) error { return nil })
				_ = b.Publish(ctx, event.Event{Type: "a.b"})
				r.p.logger.Warn("concurrent")
			})
		}
		wg.Wait()
		counts := map[string]int{
			"Sync":            r.deliveries.syncCalls.count(),
			"Forget":          r.deliveries.forgetCalls.count(),
			"Answer":          r.helpers.answerCalls.count(),
			"Enter":           r.catalog.enterCalls.count(),
			"EnterRegistered": r.catalog.enterRegisteredCalls.count(),
			"List":            r.catalog.listCalls.count(),
			"Subscribe":       b.subscribeCalls.count(),
			"Publish":         b.publishCalls.count(),
		}
		for name, n := range counts {
			if n != workers {
				t.Errorf("%s recorded %d calls, want %d", name, n, workers)
			}
		}
		if got := strings.Count(r.logs.String(), "msg=concurrent"); got != workers {
			t.Errorf("the logs hold %d lines, want %d", got, workers)
		}
	})
}
