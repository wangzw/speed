package config

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
)

type preludeOptions struct {
	DataDir string `config:"data-dir"`
}

type preludeSecretOptions struct{ Token string }

type preludeClientOptions struct{}

type preludeProduct struct{}

type preludeKeeper interface{ keep() }

type preludeKept struct{}

func (preludeKept) keep() {}

type preludeLog struct {
	mu    sync.Mutex
	steps []string
}

func (l *preludeLog) note(step string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.steps = append(l.steps, step)
}

func (l *preludeLog) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.steps)
}

type preludeHooks struct {
	content map[string]any
	newErr  error
	keeper  bool
	serve   func()
}

func preludeRegistry(t *testing.T, log *preludeLog, hooks preludeHooks) *core.Registry {
	t.Helper()
	content := hooks.content
	if content == nil {
		content = map[string]any{"engine": map[string]any{"data-dir": "/srv/data"}}
	}
	reg := core.New()
	reg.Register(Module())
	reg.Register(identifying("host", HostIdentity{Prefix: "MYAPP"}))
	reg.Register(providing("source", fakeSource{scheme: "mem", data: []byte("host-memory"), format: "yaml"}))
	reg.Register(providing("format", fakeFormat{name: "yaml", content: content}))

	engine := core.Module{
		Name: "engine",
		Resources: []any{Schema{
			Namespace: "engine",
			Mounts:    []Mount{{Value: &preludeOptions{}}},
			Items: map[string]Item{
				"data-dir": {Origins: OriginPrimary},
			},
		}},
		Prepare: func(context.Context, *core.Registry) (core.Enablement, error) {
			log.note("engine:prepare")
			return core.Enablement{State: core.StateEnabled}, nil
		},
		New: func(context.Context, *core.Registry) (any, error) {
			log.note("engine:new")
			if hooks.newErr != nil {
				return nil, hooks.newErr
			}
			return preludeProduct{}, nil
		},
		Migrate: func(context.Context, *core.Registry, any) error {
			log.note("engine:migrate")
			return nil
		},
		Stop: func(context.Context, *core.Registry, any) error {
			log.note("engine:stop")
			return nil
		},
		Close: func(context.Context, *core.Registry, any) error {
			log.note("engine:close")
			return nil
		},
	}
	if hooks.serve != nil {
		engine.Serve = func(context.Context, *core.Registry, any) error {
			log.note("engine:serve")
			hooks.serve()
			return nil
		}
	}
	if hooks.keeper {
		reg.Register(core.Module{
			Name:     "keeper",
			Provides: []core.Provision{{Token: (*preludeKeeper)(nil)}},
			New: func(context.Context, *core.Registry) (any, error) {
				log.note("keeper:new")
				return preludeKept{}, nil
			},
			Stop: func(context.Context, *core.Registry, any) error {
				log.note("keeper:stop")
				return nil
			},
			Close: func(context.Context, *core.Registry, any) error {
				log.note("keeper:close")
				return nil
			},
		})
		engine.Requires = []core.Requirement{{Token: (*preludeKeeper)(nil)}}
	}
	reg.Register(engine)
	return reg
}

func notingPrelude(log *preludeLog, name string) Prelude {
	return func(context.Context, Reader) (func(), error) {
		log.note("prelude:" + name)
		return func() { log.note("release:" + name) }, nil
	}
}

type preludeRefusalError struct{ cause error }

func (e *preludeRefusalError) Error() string { return "data directory is locked: " + e.cause.Error() }

func (e *preludeRefusalError) Unwrap() error { return e.cause }

// TestPreludesRunRootFirstAfterLoadingAndBeforeModuleCallbacks checks that root and selected preludes run in root-first order after the primary source is read and before module callbacks, with releases after shutdown.
func TestPreludesRunRootFirstAfterLoadingAndBeforeModuleCallbacks(t *testing.T) {
	log := &preludeLog{}
	reg := preludeRegistry(t, log, preludeHooks{})
	a, _, _ := treeApp(reg, "--config=mem:///host-config", "serve")

	var rootData, selectedData string
	var rootLayer, selectedLayer Layer
	a.Root().Before(func(_ context.Context, r Reader) (func(), error) {
		log.note("prelude:root")
		var opts preludeOptions
		if err := r.Decode("engine", &opts); err != nil {
			return nil, err
		}
		rootData = opts.DataDir
		layer, err := EffectiveLayer(r, "engine.data-dir")
		if err != nil {
			return nil, err
		}
		rootLayer = layer
		return func() { log.note("release:root") }, nil
	})

	serve := a.Root().Sub("serve")
	serve.Include("engine")
	serve.Before(func(_ context.Context, r Reader) (func(), error) {
		log.note("prelude:serve")
		var opts preludeOptions
		if err := r.Decode("engine", &opts); err != nil {
			return nil, err
		}
		selectedData = opts.DataDir
		layer, err := EffectiveLayer(r, "engine.data-dir")
		if err != nil {
			return nil, err
		}
		selectedLayer = layer
		return func() { log.note("release:serve") }, nil
	})
	serve.Do(core.StageMigrate, func(context.Context, *core.Registry) error {
		log.note("action")
		return nil
	})

	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("the run failed: %v", err)
	}
	if rootData != "/srv/data" || selectedData != "/srv/data" {
		t.Errorf("the preludes decoded %q and %q, want the value the primary source gave",
			rootData, selectedData)
	}
	if rootLayer != LayerPrimary || selectedLayer != LayerPrimary {
		t.Errorf("EffectiveLayer answered %v and %v, want LayerPrimary", rootLayer, selectedLayer)
	}
	want := []string{
		"prelude:root", "prelude:serve",
		"engine:prepare", "engine:new", "engine:migrate",
		"action",
		"engine:stop", "engine:close",
		"release:serve", "release:root",
	}
	if got := log.take(); !slices.Equal(got, want) {
		t.Fatalf("the run recorded %v, want %v", got, want)
	}
}

// TestPreludeReceivesExecuteContextAndSuppliedReader checks that a prelude receives Execute's context, sees its cancellation, and gets the reader the run supplies to the config module.
func TestPreludeReceivesExecuteContextAndSuppliedReader(t *testing.T) {
	reg := preludeRegistry(t, &preludeLog{}, preludeHooks{})
	a, _, _ := treeApp(reg, "--config=mem:///host-config", "serve")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var gotReader Reader
	sawCancel := false
	a.Root().Before(func(ctx context.Context, r Reader) (func(), error) {
		gotReader = r
		cancel()
		sawCancel = errors.Is(ctx.Err(), context.Canceled)
		return nil, nil
	})
	var supplied Reader
	serve := a.Root().Sub("serve")
	serve.Include("engine")
	serve.Do(core.StageMigrate, func(_ context.Context, reg *core.Registry) error {
		found, err := core.Resolve[Reader](reg)
		if err != nil {
			t.Errorf("the reader was not supplied to the config module: %v", err)
			return nil
		}
		supplied = found
		return nil
	})

	if err := a.Execute(ctx); err != nil {
		t.Fatalf("the run failed: %v", err)
	}
	if !sawCancel {
		t.Error("the prelude did not see Execute's context cancelled")
	}
	if gotReader == nil {
		t.Fatal("the prelude received no reader")
	}
	if gotReader != supplied {
		t.Error("the prelude received a different reader instance than the one supplied to config")
	}
}

// TestDiagnosticsAreWrittenBeforePreludesRun checks that the unclaimed-variable and sensitive-source diagnostics are reported before a prelude runs.
func TestDiagnosticsAreWrittenBeforePreludesRun(t *testing.T) {
	t.Setenv("MYAPP_STRAY", "x")
	reg := preludeRegistry(t, &preludeLog{}, preludeHooks{})
	reg.Register(core.Module{
		Name: "vault",
		Resources: []any{Schema{
			Namespace: "vault",
			Mounts:    []Mount{{Value: &preludeSecretOptions{}}},
			Items: map[string]Item{
				"token": {Origins: OriginPrimary, Sensitive: true, Description: "the access token"},
			},
		}},
	})
	a, _, stderr := treeApp(reg, "--config=mem:///host-config", "serve")
	var whenPreludeRan string
	a.Root().Before(func(context.Context, Reader) (func(), error) {
		whenPreludeRan = stderr.String()
		return nil, nil
	})
	serve := a.Root().Sub("serve")
	serve.Include("engine")
	serve.Do(core.StagePrepare, nil)

	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("the run failed: %v", err)
	}
	for _, want := range []string{
		`environment variable MYAPP_STRAY is set under the "MYAPP" prefix and no input item reads it, so it is ignored`,
		`sensitive item "vault.token" takes its value from its declared default`,
	} {
		if !strings.Contains(whenPreludeRan, want) {
			t.Errorf("when the prelude ran the diagnostics read %q, which does not contain %q",
				whenPreludeRan, want)
		}
	}
}

// TestPreludeReleasesRunAfterAServeWithANilActionStops checks that releases run in reverse after a StageServe drive without an action ends through ctx cancellation.
func TestPreludeReleasesRunAfterAServeWithANilActionStops(t *testing.T) {
	log := &preludeLog{}
	up := make(chan struct{})
	reg := preludeRegistry(t, log, preludeHooks{serve: func() { close(up) }})
	a, _, _ := treeApp(reg, "--config=mem:///host-config", "serve")
	a.Root().Before(notingPrelude(log, "root"))
	serve := a.Root().Sub("serve")
	serve.Include("engine")
	serve.Before(notingPrelude(log, "serve"))
	serve.Do(core.StageServe, nil)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Execute(ctx) }()

	select {
	case <-up:
	case <-time.After(coretest.Scale(5 * time.Second)):
		cancel()
		t.Fatal("the run did not reach StageServe")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the run failed: %v", err)
		}
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("Execute did not return after ctx was cancelled")
	}

	want := []string{
		"prelude:root", "prelude:serve",
		"engine:prepare", "engine:new", "engine:migrate", "engine:serve",
		"engine:stop", "engine:close",
		"release:serve", "release:root",
	}
	if got := log.take(); !slices.Equal(got, want) {
		t.Fatalf("the run recorded %v, want %v", got, want)
	}
}

// TestPreludeReleasesRunAfterAnActionError checks that an action's error is returned unchanged and the releases still run after shutdown.
func TestPreludeReleasesRunAfterAnActionError(t *testing.T) {
	log := &preludeLog{}
	reg := preludeRegistry(t, log, preludeHooks{})
	a, _, _ := treeApp(reg, "--config=mem:///host-config", "serve")
	a.Root().Before(notingPrelude(log, "root"))
	serve := a.Root().Sub("serve")
	serve.Include("engine")
	serve.Before(notingPrelude(log, "serve"))
	actionErr := errors.New("boom from action")
	serve.Do(core.StageMigrate, func(context.Context, *core.Registry) error {
		log.note("action")
		return actionErr
	})

	err := a.Execute(t.Context())
	if !errors.Is(err, actionErr) {
		t.Fatalf("the run returned %v, want it to match the action's error", err)
	}
	if got, want := err.Error(), "core: action: boom from action"; got != want {
		t.Errorf("the run returned %q, want the drive's error %q unchanged", got, want)
	}
	want := []string{
		"prelude:root", "prelude:serve",
		"engine:prepare", "engine:new", "engine:migrate",
		"action",
		"engine:stop", "engine:close",
		"release:serve", "release:root",
	}
	if got := log.take(); !slices.Equal(got, want) {
		t.Fatalf("the run recorded %v, want %v", got, want)
	}
}

// TestPreludeReleasesRunAfterAPanickingAction checks that a recovered action panic is returned matching ErrCallbackPanicked and the releases still run after shutdown.
func TestPreludeReleasesRunAfterAPanickingAction(t *testing.T) {
	log := &preludeLog{}
	reg := preludeRegistry(t, log, preludeHooks{})
	a, _, _ := treeApp(reg, "--config=mem:///host-config", "serve")
	a.Root().Before(notingPrelude(log, "root"))
	serve := a.Root().Sub("serve")
	serve.Include("engine")
	serve.Before(notingPrelude(log, "serve"))
	serve.Do(core.StageMigrate, func(context.Context, *core.Registry) error {
		log.note("action")
		panic("action exploded")
	})

	err := a.Execute(t.Context())
	if !errors.Is(err, core.ErrCallbackPanicked) {
		t.Fatalf("the run returned %v, want it to match core.ErrCallbackPanicked", err)
	}
	var callbackPanic *core.CallbackPanic
	if !errors.As(err, &callbackPanic) {
		t.Fatalf("the run returned %v, want errors.As to find a *core.CallbackPanic", err)
	}
	if callbackPanic.Callback != "Action" || callbackPanic.Value != "action exploded" {
		t.Errorf("the run returned %+v, want the action's panic value", callbackPanic)
	}
	want := []string{
		"prelude:root", "prelude:serve",
		"engine:prepare", "engine:new", "engine:migrate",
		"action",
		"engine:stop", "engine:close",
		"release:serve", "release:root",
	}
	if got := log.take(); !slices.Equal(got, want) {
		t.Fatalf("the run recorded %v, want %v", got, want)
	}
}

// TestPreludeReleasesRunAfterANewFailureRollsBack checks that a module's New failure rolls back what was constructed before the releases run.
func TestPreludeReleasesRunAfterANewFailureRollsBack(t *testing.T) {
	newErr := errors.New("cannot open data directory")
	log := &preludeLog{}
	reg := preludeRegistry(t, log, preludeHooks{newErr: newErr, keeper: true})
	a, _, _ := treeApp(reg, "--config=mem:///host-config", "serve")
	a.Root().Before(notingPrelude(log, "root"))
	serve := a.Root().Sub("serve")
	serve.Include("engine")
	serve.Before(notingPrelude(log, "serve"))
	serve.Do(core.StageMigrate, nil)

	err := a.Execute(t.Context())
	if !errors.Is(err, newErr) {
		t.Fatalf("the run returned %v, want it to match the module's New error", err)
	}
	want := []string{
		"prelude:root", "prelude:serve",
		"engine:prepare", "keeper:new", "engine:new",
		"keeper:stop", "keeper:close",
		"release:serve", "release:root",
	}
	if got := log.take(); !slices.Equal(got, want) {
		t.Fatalf("the run recorded %v, want %v", got, want)
	}
}

// TestPreludesReturningNilReleasesRunWithoutReleasing checks that a prelude returning no release runs and the run skips the nil release.
func TestPreludesReturningNilReleasesRunWithoutReleasing(t *testing.T) {
	log := &preludeLog{}
	reg := preludeRegistry(t, log, preludeHooks{})
	a, _, _ := treeApp(reg, "--config=mem:///host-config", "serve")
	a.Root().Before(func(context.Context, Reader) (func(), error) {
		log.note("prelude:root")
		return nil, nil
	})
	serve := a.Root().Sub("serve")
	serve.Include("engine")
	serve.Before(func(context.Context, Reader) (func(), error) {
		log.note("prelude:serve")
		return nil, nil
	})
	serve.Do(core.StageMigrate, func(context.Context, *core.Registry) error {
		log.note("action")
		return nil
	})

	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("the run failed: %v", err)
	}
	want := []string{
		"prelude:root", "prelude:serve",
		"engine:prepare", "engine:new", "engine:migrate",
		"action",
		"engine:stop", "engine:close",
	}
	if got := log.take(); !slices.Equal(got, want) {
		t.Fatalf("the run recorded %v, want %v", got, want)
	}
}

// TestPreludeFailureStopsTheRunBeforeDrive checks that a failing prelude releases earlier ones, skips later ones and the drive, and keeps its error matchable.
func TestPreludeFailureStopsTheRunBeforeDrive(t *testing.T) {
	sentinel := errors.New("lock held by another process")
	refusal := &preludeRefusalError{cause: sentinel}
	log := &preludeLog{}
	reg := preludeRegistry(t, log, preludeHooks{})
	a, _, _ := treeApp(reg, "--config=mem:///host-config", "grp", "serve")
	a.Root().Before(notingPrelude(log, "root"))
	grp := a.Root().Sub("grp")
	grp.Before(func(context.Context, Reader) (func(), error) {
		log.note("prelude:grp")
		return func() { log.note("release:grp") }, refusal
	})
	serve := grp.Sub("serve")
	serve.Include("engine")
	serve.Before(func(context.Context, Reader) (func(), error) {
		log.note("prelude:serve")
		return func() { log.note("release:serve") }, nil
	})
	serve.Do(core.StageMigrate, func(context.Context, *core.Registry) error {
		log.note("action")
		return nil
	})

	err := a.Execute(t.Context())
	if err == nil {
		t.Fatal("the run succeeded although a prelude refused it")
	}
	if !errors.Is(err, sentinel) {
		t.Errorf("the run returned %v, want it to match the prelude's error", err)
	}
	var matched *preludeRefusalError
	if !errors.As(err, &matched) || matched != refusal {
		t.Errorf("the run returned %v, want errors.As to find the prelude's error type", err)
	}
	if !strings.Contains(err.Error(), `"app grp"`) {
		t.Errorf("the error reads %q, want it to name the declaring command %q", err.Error(), "app grp")
	}
	if reg.Participating("engine") {
		t.Error("the module took part although a prelude refused the run")
	}
	if _, err := reg.Resolve((*Reader)(nil)); !errors.Is(err, core.ErrMissingProvider) {
		t.Errorf("looking the reader up after the refusal returned %v, want %v", err, core.ErrMissingProvider)
	}
	want := []string{"prelude:root", "prelude:grp", "release:root"}
	if got := log.take(); !slices.Equal(got, want) {
		t.Fatalf("the run recorded %v, want %v", got, want)
	}
}

// TestPreludePanicStillCallsCollectedReleases checks that releases already collected run while a prelude's panic unwinds to the caller.
func TestPreludePanicStillCallsCollectedReleases(t *testing.T) {
	log := &preludeLog{}
	reg := preludeRegistry(t, log, preludeHooks{})
	a, _, _ := treeApp(reg, "--config=mem:///host-config", "serve")
	a.Root().Before(notingPrelude(log, "root"))
	serve := a.Root().Sub("serve")
	serve.Include("engine")
	serve.Before(func(context.Context, Reader) (func(), error) {
		log.note("prelude:serve")
		panic("prelude exploded")
	})
	serve.Do(core.StageMigrate, nil)

	var raised any
	func() {
		defer func() { raised = recover() }()
		_ = a.Execute(t.Context())
	}()
	if raised != "prelude exploded" {
		t.Fatalf("the run recovered %v, want the prelude's panic to propagate", raised)
	}
	want := []string{"prelude:root", "prelude:serve", "release:root"}
	if got := log.take(); !slices.Equal(got, want) {
		t.Fatalf("the run recorded %v, want %v", got, want)
	}
}

// TestPreludeReleasePanicStillCallsEarlierReleases checks that every collected release is called once in reverse order even when a later-collected release panics.
func TestPreludeReleasePanicStillCallsEarlierReleases(t *testing.T) {
	log := &preludeLog{}
	reg := preludeRegistry(t, log, preludeHooks{})
	a, _, _ := treeApp(reg, "--config=mem:///host-config", "serve")
	a.Root().Before(func(context.Context, Reader) (func(), error) {
		log.note("prelude:root")
		return func() { log.note("release:root") }, nil
	})
	serve := a.Root().Sub("serve")
	serve.Include("engine")
	serve.Before(func(context.Context, Reader) (func(), error) {
		log.note("prelude:serve")
		return func() {
			log.note("release:serve")
			panic("release exploded")
		}, nil
	})
	serve.Do(core.StageMigrate, func(context.Context, *core.Registry) error {
		log.note("action")
		return nil
	})

	var raised any
	func() {
		defer func() { raised = recover() }()
		_ = a.Execute(t.Context())
	}()
	if raised != "release exploded" {
		t.Fatalf("the run recovered %v, want the release's panic to propagate", raised)
	}
	want := []string{
		"prelude:root", "prelude:serve",
		"engine:prepare", "engine:new", "engine:migrate",
		"action",
		"engine:stop", "engine:close",
		"release:serve", "release:root",
	}
	if got := log.take(); !slices.Equal(got, want) {
		t.Fatalf("the run recorded %v, want %v", got, want)
	}
}

// TestPreludeDoesNotRunForAClientCommandOrHelp checks that selecting a client command or asking for help runs no ancestor or selected-node prelude.
func TestPreludeDoesNotRunForAClientCommandOrHelp(t *testing.T) {
	t.Run("client command", func(t *testing.T) {
		log := &preludeLog{}
		reg := preludeRegistry(t, log, preludeHooks{})
		a, _, _ := treeApp(reg, "inspect")
		a.Root().Before(notingPrelude(log, "root"))
		serve := a.Root().Sub("serve")
		serve.Include("engine")
		serve.Before(notingPrelude(log, "serve"))
		serve.Do(core.StagePrepare, nil)
		inspect := a.Root().Sub("inspect")
		inspect.Client(ClientSpec{Short: "inspect state", Params: &preludeClientOptions{}}, func(context.Context, Invocation) error {
			log.note("client")
			return nil
		})

		if err := a.Execute(t.Context()); err != nil {
			t.Fatalf("the run failed: %v", err)
		}
		if got := log.take(); !slices.Equal(got, []string{"client"}) {
			t.Fatalf("the run recorded %v, want only the client action", got)
		}
	})

	t.Run("help", func(t *testing.T) {
		log := &preludeLog{}
		reg := preludeRegistry(t, log, preludeHooks{})
		a, stdout, stderr := treeApp(reg, "serve", "--help")
		a.Root().Before(notingPrelude(log, "root"))
		serve := a.Root().Sub("serve")
		serve.Include("engine")
		serve.Before(notingPrelude(log, "serve"))
		serve.Do(core.StageServe, nil)

		if err := a.Execute(t.Context()); err != nil {
			t.Fatalf("asking for help returned %v", err)
		}
		if got := log.take(); len(got) != 0 {
			t.Fatalf("asking for help recorded %v, want no prelude or release", got)
		}
		if stdout.Len() == 0 {
			t.Error("asking for help wrote nothing to stdout")
		}
		if stderr.Len() != 0 {
			t.Errorf("asking for help wrote %q to stderr", stderr.String())
		}
	})
}

// TestPreludesDoNotRunForAGroupingCommandsHelp checks that selecting a grouping command whose subtree holds a server command prints help without running any prelude.
func TestPreludesDoNotRunForAGroupingCommandsHelp(t *testing.T) {
	log := &preludeLog{}
	reg := preludeRegistry(t, log, preludeHooks{})
	a, stdout, stderr := treeApp(reg, "grp")
	a.Root().Before(notingPrelude(log, "root"))
	grp := a.Root().Sub("grp")
	grp.Before(notingPrelude(log, "grp"))
	serve := grp.Sub("serve")
	serve.Include("engine")
	serve.Before(notingPrelude(log, "serve"))
	serve.Do(core.StagePrepare, nil)

	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("the grouping command's help returned %v", err)
	}
	if got := log.take(); len(got) != 0 {
		t.Fatalf("the grouping command's help recorded %v, want no prelude or release", got)
	}
	if !strings.Contains(stdout.String(), "serve") {
		t.Errorf("the grouping command's help wrote %q, want it to list serve", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("the grouping command's help wrote %q to stderr", stderr.String())
	}
}

// TestPreludeDoesNotRunForCompletion checks that completion runs no ancestor or selected-node prelude.
func TestPreludeDoesNotRunForCompletion(t *testing.T) {
	log := &preludeLog{}
	reg := preludeRegistry(t, log, preludeHooks{})
	a, stdout, _ := treeApp(reg, "__complete", "serve", "--")
	a.Root().Before(notingPrelude(log, "root"))
	serve := a.Root().Sub("serve")
	serve.Include("engine")
	serve.Before(notingPrelude(log, "serve"))
	serve.Do(core.StageServe, nil)

	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("completion returned %v", err)
	}
	if got := log.take(); len(got) != 0 {
		t.Fatalf("completion recorded %v, want no prelude or release", got)
	}
	if !strings.Contains(stdout.String(), "--config") {
		t.Errorf("completion wrote %q, want it to offer --config", stdout.String())
	}
}

// TestBeforeRefusesInvalidDeclarations checks that Before panics on a nil prelude, a second declaration and a client command.
func TestBeforeRefusesInvalidDeclarations(t *testing.T) {
	t.Run("nil prelude", func(t *testing.T) {
		root := declaredTree()
		message := panicsWith(t, "Before(nil)", func() { root.Before(nil) })
		if !strings.Contains(message, "app") || !strings.Contains(message, "Before") {
			t.Fatalf("the message reads %q, want it to name the command and Before", message)
		}
	})

	t.Run("twice", func(t *testing.T) {
		serve := declaredTree().Sub("serve")
		serve.Before(func(context.Context, Reader) (func(), error) { return nil, nil })
		message := panicsWith(t, "a second Before", func() {
			serve.Before(func(context.Context, Reader) (func(), error) { return nil, nil })
		})
		if !strings.Contains(message, "app serve") || !strings.Contains(message, "Before") {
			t.Fatalf("the message reads %q, want it to name the command and Before", message)
		}
	})

	t.Run("on a client command", func(t *testing.T) {
		command := client("app")
		message := panicsWith(t, "Before on a client command", func() {
			command.Before(func(context.Context, Reader) (func(), error) { return nil, nil })
		})
		if !strings.Contains(message, "app") {
			t.Fatalf("the message reads %q, want it to name the command", message)
		}
	})
}

// TestClientRefusesANodeWithAPrelude checks that Client panics on a node that already declares Before.
func TestClientRefusesANodeWithAPrelude(t *testing.T) {
	root := declaredTree()
	root.Before(func(context.Context, Reader) (func(), error) { return nil, nil })
	message := panicsWith(t, "Client on a node with a prelude", func() { root.Client(ClientSpec{}, nil) })
	if !strings.Contains(message, "app") || !strings.Contains(message, "Before") {
		t.Fatalf("the message reads %q, want it to name the command and Before", message)
	}
}

// TestBeforeOnAGroupWithoutAServerCommandFailsAssembly checks that a prelude on a subtree with only client commands fails Execute before anything runs.
func TestBeforeOnAGroupWithoutAServerCommandFailsAssembly(t *testing.T) {
	log := &preludeLog{}
	reg := preludeRegistry(t, log, preludeHooks{})
	a, _, stderr := treeApp(reg, "tasks", "inspect")
	a.Root().Sub("serve").Do(core.StagePrepare, nil)
	tasks := a.Root().Sub("tasks")
	tasks.Before(func(context.Context, Reader) (func(), error) {
		log.note("prelude:tasks")
		return func() { log.note("release:tasks") }, nil
	})
	tasks.Sub("inspect").Client(ClientSpec{Params: &preludeClientOptions{}}, func(context.Context, Invocation) error {
		log.note("client:inspect")
		return nil
	})

	err := a.Execute(t.Context())
	if err == nil {
		t.Fatal("the run succeeded with a prelude whose subtree holds only client commands")
	}
	if !strings.Contains(err.Error(), `"app tasks"`) {
		t.Errorf("the error reads %q, want it to name %q", err.Error(), "app tasks")
	}
	if got := log.take(); len(got) != 0 {
		t.Fatalf("the run recorded %v, want nothing to run", got)
	}
	if !strings.Contains(stderr.String(), `"app tasks"`) {
		t.Errorf("the reported error reads %q, want it to name %q", stderr.String(), "app tasks")
	}
}
