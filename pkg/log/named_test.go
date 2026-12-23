package log

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/core"
)

type namingProduct struct {
	buf   bytes.Buffer
	names []string
}

func (p *namingProduct) Named(name string) *slog.Logger {
	p.names = append(p.names, name)
	return slog.New(slog.NewTextHandler(&p.buf, nil)).With(ModuleAttrKey, name)
}

func (p *namingProduct) Redaction() Redaction { return processRedaction }

var _ Logger = (*namingProduct)(nil)

// TestNamedForNamesTheLoggerAfterTheModule checks that NamedFor returns a logger named orders
// through the supplied instance.
func TestNamedForNamesTheLoggerAfterTheModule(t *testing.T) {
	product := &namingProduct{}
	reg := core.New()
	reg.Register(Module())
	reg.Supply(product, ModuleName)
	driveTo(t, reg, core.StageNew)

	logger, err := NamedFor(reg, "orders")
	if err != nil {
		t.Fatalf("NamedFor failed with the capability present: %v", err)
	}
	if logger == nil {
		t.Fatal("NamedFor returned no logger with the capability present")
	}

	logger.Info("a record")

	if out := product.buf.String(); !strings.Contains(out, ModuleAttrKey+"=orders") {
		t.Errorf("the record through the returned logger is %q, want it to carry %s=orders",
			out, ModuleAttrKey)
	}
	if len(product.names) != 1 || product.names[0] != "orders" {
		t.Errorf("the instance's Named was called with %v, want [orders]", product.names)
	}
}

// TestNamedForReportsAMissingCapability checks that NamedFor with no provider returns
// ErrMissingProvider and no logger.
func TestNamedForReportsAMissingCapability(t *testing.T) {
	reg := core.New()

	logger, err := NamedFor(reg, "orders")
	if !errors.Is(err, core.ErrMissingProvider) {
		t.Errorf("with no provider NamedFor returned %v, want core.ErrMissingProvider", err)
	}
	if logger != nil {
		t.Errorf("with no provider NamedFor returned the logger %v, want none", logger)
	}
}

type hostContextKey struct{}

// TestContextForNamesTheLoggerAfterTheModule checks that ContextFor puts a logger named after
// the module into the returned context.
func TestContextForNamesTheLoggerAfterTheModule(t *testing.T) {
	product := &namingProduct{}
	reg := core.New()
	reg.Register(Module())
	reg.Supply(product, ModuleName)
	driveTo(t, reg, core.StageNew)

	ctx, err := ContextFor(context.Background(), reg, "orders")
	if err != nil {
		t.Fatalf("ContextFor failed with the capability present: %v", err)
	}

	FromContext(ctx).Info("a record")

	if out := product.buf.String(); !strings.Contains(out, ModuleAttrKey+"=orders") {
		t.Errorf("the record through the context's logger is %q, want it to carry %s=orders",
			out, ModuleAttrKey)
	}
	if len(product.names) != 1 || product.names[0] != "orders" {
		t.Errorf("the instance's Named was called with %v, want [orders]", product.names)
	}
}

// TestContextForKeepsTheParentContextValues checks that the returned context still carries the
// values set on the parent context.
func TestContextForKeepsTheParentContextValues(t *testing.T) {
	product := &namingProduct{}
	reg := core.New()
	reg.Register(Module())
	reg.Supply(product, ModuleName)
	driveTo(t, reg, core.StageNew)

	parent := context.WithValue(context.Background(), hostContextKey{}, "parent-value")
	ctx, err := ContextFor(parent, reg, "orders")
	if err != nil {
		t.Fatalf("ContextFor failed with the capability present: %v", err)
	}

	if got := ctx.Value(hostContextKey{}); got != "parent-value" {
		t.Errorf("the returned context carries %v for the parent's key, want parent-value", got)
	}
}

// TestContextForDropsAttributesBoundOnTheParent checks that attributes bound with WithAttrs
// before ContextFor are not on records written through the returned context.
func TestContextForDropsAttributesBoundOnTheParent(t *testing.T) {
	product := &namingProduct{}
	reg := core.New()
	reg.Register(Module())
	reg.Supply(product, ModuleName)
	driveTo(t, reg, core.StageNew)

	parent := WithAttrs(context.Background(), "trace_id", "t-parent")
	ctx, err := ContextFor(parent, reg, "orders")
	if err != nil {
		t.Fatalf("ContextFor failed with the capability present: %v", err)
	}

	FromContext(ctx).Info("a record")

	out := product.buf.String()
	if !strings.Contains(out, ModuleAttrKey+"=orders") {
		t.Errorf("the record lacks %s=orders: %q", ModuleAttrKey, out)
	}
	if strings.Contains(out, "trace_id") {
		t.Errorf("the record carries an attribute bound before ContextFor: %q", out)
	}
}

// TestContextForReportsAMissingCapability checks that ContextFor with no provider returns the
// context it was given and ErrMissingProvider.
func TestContextForReportsAMissingCapability(t *testing.T) {
	reg := core.New()
	parent := context.WithValue(context.Background(), hostContextKey{}, "parent-value")

	ctx, err := ContextFor(parent, reg, "orders")
	if !errors.Is(err, core.ErrMissingProvider) {
		t.Errorf("with no provider ContextFor returned %v, want core.ErrMissingProvider", err)
	}
	if ctx != parent {
		t.Error("with no provider ContextFor returned another context, want the one it was given")
	}
}

// TestLifecycleContextsCarryNoLogger checks that Prepare, New, Start, Serve and the action see
// the context the host passed to Drive, with no logger put in.
func TestLifecycleContextsCarryNoLogger(t *testing.T) {
	const hostValue = "from-the-host"
	var stages []string
	check := func(stage string, ctx context.Context) {
		stages = append(stages, stage)
		if got := ctx.Value(hostContextKey{}); got != hostValue {
			t.Errorf("in %s the context carries %v for the host's key, want %q", stage, got, hostValue)
		}
		if got := FromContext(ctx); got != Default() {
			t.Errorf("in %s FromContext returned %p, want the default logger %p", stage, got, Default())
		}
	}

	reg := core.New()
	reg.Register(core.Module{
		Name: "test.lifecycle",
		Prepare: func(ctx context.Context, _ *core.Registry) (core.Enablement, error) {
			check("prepare", ctx)
			return core.Enablement{}, nil
		},
		New: func(ctx context.Context, _ *core.Registry) (any, error) {
			check("new", ctx)
			return struct{}{}, nil
		},
		Start: func(ctx context.Context, _ *core.Registry, _ any) error {
			check("start", ctx)
			return nil
		},
		Serve: func(ctx context.Context, _ *core.Registry, _ any) error {
			check("serve", ctx)
			return nil
		},
	})
	hostCtx := context.WithValue(t.Context(), hostContextKey{}, hostValue)
	err := reg.Drive(hostCtx, core.Drive{
		Depth:        core.StageServe,
		Participants: []string{"test.lifecycle"},
		Action: func(ctx context.Context, _ *core.Registry) error {
			check("action", ctx)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("the drive failed: %v", err)
	}
	if want := []string{"prepare", "new", "start", "serve", "action"}; !slices.Equal(stages, want) {
		t.Errorf("the callbacks ran in %v, want %v", stages, want)
	}
}
