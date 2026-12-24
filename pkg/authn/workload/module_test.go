package workload

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/authn/internal/grant/granttest"
	"github.com/vislake/speed/pkg/authn/token"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/log"
)

const (
	registrarStandIn       = "stand-in.grant"
	resolverStandIn        = "stand-in.resolver"
	accountsStandIn        = "stand-in.accounts"
	serviceAccountsStandIn = "stand-in.service-accounts"
	sessionsStandIn        = "stand-in.sessions"
	tokensStandIn          = "stand-in.tokens"
	loggerStandIn          = "stand-in.logger"
)

func standInModule(name string, token core.Token) core.Module {
	return core.Module{Name: name, Provides: []core.Provision{{Token: token, Exclusive: true}}}
}

type fakeLogger struct{ logger *slog.Logger }

type accountsStandInFake struct{ authn.Accounts }

func (l fakeLogger) Named(string) *slog.Logger { return l.logger }
func (l fakeLogger) Redaction() log.Redaction  { return nil }

func workloadReader(t *testing.T, body string) config.Reader {
	t.Helper()
	return authntest.ConfigReader(t, Module(), body)
}

func assemblyReader(t *testing.T, body string) config.Reader {
	t.Helper()
	return authntest.ConfigReaderAll(t, body, Module(), token.Module())
}

const issuerSection = `{"issuer":"https://issuer.example","audiences":["speed"]}`

func enabledBody() string {
	return `{"authn":{"token":{"issuer":"https://speed.example"},"workload":{"issuers":[` + issuerSection + `]}}}`
}

// TestPrepareStatesTheModuleFromItsIssuerList checks that an empty list stands
// the module down and a usable list enables it.
func TestPrepareStatesTheModuleFromItsIssuerList(t *testing.T) {
	t.Run("no issuer", func(t *testing.T) {
		got, err := prepare(workloadReader(t, `{"authn":{"workload":{}}}`))
		if err != nil {
			t.Fatalf("preparing: %v", err)
		}
		if got.State != core.StateDisabled || !strings.Contains(got.Reason, "issuer") {
			t.Errorf("the stance is %v (%q), want disabled and a reason naming the missing issuers", got.State, got.Reason)
		}
	})

	t.Run("one issuer", func(t *testing.T) {
		got, err := prepare(workloadReader(t, `{"authn":{"workload":{"issuers":[`+issuerSection+`]}}}`))
		if err != nil {
			t.Fatalf("preparing: %v", err)
		}
		if got.State != core.StateEnabled {
			t.Errorf("the stance is %v, want enabled", got.State)
		}
	})
}

// TestPrepareRefusesAnIssuerItCannotUse checks that a malformed issuer fails the
// profile rather than standing the module down.
func TestPrepareRefusesAnIssuerItCannotUse(t *testing.T) {
	body := `{"authn":{"workload":{"issuers":[{"issuer":"http://issuer.example","audiences":["speed"]}]}}}`
	_, err := prepare(workloadReader(t, body))
	if !errors.Is(err, authn.ErrInvalidConfig) {
		t.Fatalf("preparing a plain-http issuer answered %v, want ErrInvalidConfig", err)
	}
}

// driveAssembly registers the module beside stand-ins for its required
// capabilities and drives them to Init.
func driveAssembly(t *testing.T, body string, registrar *granttest.Registrar, logger log.Logger,
	participants []string, extra func(*core.Registry),
) error {
	t.Helper()
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(Module())
	reg.Register(standInModule(registrarStandIn, (*grant.Registrar)(nil)))
	reg.Register(standInModule(serviceAccountsStandIn, (*authn.ServiceAccounts)(nil)))
	reg.Register(standInModule(sessionsStandIn, (*authn.Sessions)(nil)))
	reg.Register(standInModule(tokensStandIn, (*authn.Tokens)(nil)))
	names := []string{ModuleName, config.ModuleName, registrarStandIn, serviceAccountsStandIn, sessionsStandIn, tokensStandIn}
	reg.Supply(assemblyReader(t, body), config.ModuleName)
	reg.Supply(registrar, registrarStandIn)
	reg.Supply(&fakeServiceAccounts{}, serviceAccountsStandIn)
	reg.Supply(&fakeSessions{}, sessionsStandIn)
	reg.Supply(&fakeTokens{}, tokensStandIn)
	if logger != nil {
		reg.Register(standInModule(loggerStandIn, (*log.Logger)(nil)))
		reg.Supply(logger, loggerStandIn)
		names = append(names, loggerStandIn)
	}
	if extra != nil {
		extra(reg)
	}
	names = append(names, participants...)
	return reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageInit,
		Participants: names,
		Action: func(_ context.Context, reg *core.Registry) error {
			return nil
		},
	})
}

// TestInitRegistersTheTokenExchange checks that a driven module puts its handler
// into the grant table.
func TestInitRegistersTheTokenExchange(t *testing.T) {
	registrar := granttest.New()
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(Module())
	reg.Register(standInModule(registrarStandIn, (*grant.Registrar)(nil)))
	reg.Register(standInModule(resolverStandIn, (*authn.WorkloadResolver)(nil)))
	reg.Register(standInModule(serviceAccountsStandIn, (*authn.ServiceAccounts)(nil)))
	reg.Register(standInModule(sessionsStandIn, (*authn.Sessions)(nil)))
	reg.Register(standInModule(tokensStandIn, (*authn.Tokens)(nil)))
	reg.Supply(assemblyReader(t, enabledBody()), config.ModuleName)
	reg.Supply(registrar, registrarStandIn)
	reg.Supply(resolverFunc(func(context.Context, authn.Workload) (authn.WorkloadGrant, error) {
		return authn.WorkloadGrant{}, nil
	}), resolverStandIn)
	reg.Supply(&fakeServiceAccounts{}, serviceAccountsStandIn)
	reg.Supply(&fakeSessions{}, sessionsStandIn)
	reg.Supply(&fakeTokens{}, tokensStandIn)

	err := reg.Drive(t.Context(), core.Drive{
		Depth: core.StageInit,
		Participants: []string{
			ModuleName, config.ModuleName, registrarStandIn, resolverStandIn,
			serviceAccountsStandIn, sessionsStandIn, tokensStandIn,
		},
	})
	if err != nil {
		t.Fatalf("driving the module: %v", err)
	}
	if _, ok := registrar.Handler(grant.TokenExchange); !ok {
		t.Error("the module registered no token-exchange handler")
	}
}

// TestADisabledModuleRegistersNothing checks that an empty issuer list keeps the
// token exchange out of the grant table, so the token endpoint answers
// unsupported_grant_type.
func TestADisabledModuleRegistersNothing(t *testing.T) {
	registrar := granttest.New()
	body := `{"authn":{"token":{"issuer":"https://speed.example"},"workload":{}}}`
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(Module())
	reg.Register(standInModule(registrarStandIn, (*grant.Registrar)(nil)))
	reg.Register(standInModule(resolverStandIn, (*authn.WorkloadResolver)(nil)))
	reg.Register(standInModule(serviceAccountsStandIn, (*authn.ServiceAccounts)(nil)))
	reg.Register(standInModule(sessionsStandIn, (*authn.Sessions)(nil)))
	reg.Register(standInModule(tokensStandIn, (*authn.Tokens)(nil)))
	reg.Supply(assemblyReader(t, body), config.ModuleName)
	reg.Supply(registrar, registrarStandIn)
	reg.Supply(resolverFunc(func(context.Context, authn.Workload) (authn.WorkloadGrant, error) {
		return authn.WorkloadGrant{}, nil
	}), resolverStandIn)
	reg.Supply(&fakeServiceAccounts{}, serviceAccountsStandIn)
	reg.Supply(&fakeSessions{}, sessionsStandIn)
	reg.Supply(&fakeTokens{}, tokensStandIn)

	var verdict core.Enablement
	var found bool
	err := reg.Drive(t.Context(), core.Drive{
		Depth: core.StageInit,
		Participants: []string{
			ModuleName, config.ModuleName, registrarStandIn, resolverStandIn,
			serviceAccountsStandIn, sessionsStandIn, tokensStandIn,
		},
		Action: func(_ context.Context, reg *core.Registry) error {
			verdict, found = reg.Enablement(ModuleName)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("driving the module: %v", err)
	}
	if !found || verdict.State != core.StateDisabled {
		t.Errorf("the module's verdict is %v (found %v), want disabled", verdict, found)
	}
	if _, ok := registrar.Handler(grant.TokenExchange); ok {
		t.Error("a disabled module registered a token-exchange handler")
	}
}

// TestADisabledModuleNeedsNoResolverOrServiceAccounts checks that an empty
// issuer list stands the module down without a host resolver or a service
// account provider in the assembly.
func TestADisabledModuleNeedsNoResolverOrServiceAccounts(t *testing.T) {
	registrar := granttest.New()
	body := `{"authn":{"token":{"issuer":"https://speed.example"},"workload":{}}}`
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(Module())
	reg.Register(standInModule(registrarStandIn, (*grant.Registrar)(nil)))
	reg.Register(standInModule(sessionsStandIn, (*authn.Sessions)(nil)))
	reg.Register(standInModule(tokensStandIn, (*authn.Tokens)(nil)))
	reg.Supply(assemblyReader(t, body), config.ModuleName)
	reg.Supply(registrar, registrarStandIn)
	reg.Supply(&fakeSessions{}, sessionsStandIn)
	reg.Supply(&fakeTokens{}, tokensStandIn)

	var verdict core.Enablement
	var found bool
	err := reg.Drive(t.Context(), core.Drive{
		Depth: core.StageInit,
		Participants: []string{
			ModuleName, config.ModuleName, registrarStandIn,
			sessionsStandIn, tokensStandIn,
		},
		Action: func(_ context.Context, reg *core.Registry) error {
			verdict, found = reg.Enablement(ModuleName)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("driving a disabled module without a resolver or service account provider: %v", err)
	}
	if !found || verdict.State != core.StateDisabled {
		t.Errorf("the module's verdict is %v (found %v), want disabled", verdict, found)
	}
	if _, ok := registrar.Handler(grant.TokenExchange); ok {
		t.Error("a disabled module registered a token-exchange handler")
	}
}

// TestTheModuleRequiresTheHostResolver checks that issuers without a resolver
// fail the assembly before any instance is constructed.
func TestTheModuleRequiresTheHostResolver(t *testing.T) {
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(Module())
	reg.Register(standInModule(registrarStandIn, (*grant.Registrar)(nil)))
	reg.Register(standInModule(serviceAccountsStandIn, (*authn.ServiceAccounts)(nil)))
	reg.Register(standInModule(sessionsStandIn, (*authn.Sessions)(nil)))
	reg.Register(standInModule(tokensStandIn, (*authn.Tokens)(nil)))
	reg.Supply(assemblyReader(t, enabledBody()), config.ModuleName)
	reg.Supply(granttest.New(), registrarStandIn)
	reg.Supply(&fakeServiceAccounts{}, serviceAccountsStandIn)
	reg.Supply(&fakeSessions{}, sessionsStandIn)
	reg.Supply(&fakeTokens{}, tokensStandIn)

	err := reg.Drive(t.Context(), core.Drive{
		Depth: core.StageInit,
		Participants: []string{
			ModuleName, config.ModuleName, registrarStandIn,
			serviceAccountsStandIn, sessionsStandIn, tokensStandIn,
		},
	})
	if !errors.Is(err, core.ErrMissingProvider) {
		t.Fatalf("driving without a resolver answered %v, want ErrMissingProvider", err)
	}
}

// TestTheModuleRequiresServiceAccounts checks that issuers without a service
// account provider fail the assembly before any instance is constructed.
func TestTheModuleRequiresServiceAccounts(t *testing.T) {
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(Module())
	reg.Register(standInModule(registrarStandIn, (*grant.Registrar)(nil)))
	reg.Register(standInModule(accountsStandIn, (*authn.Accounts)(nil)))
	reg.Register(standInModule(resolverStandIn, (*authn.WorkloadResolver)(nil)))
	reg.Register(standInModule(sessionsStandIn, (*authn.Sessions)(nil)))
	reg.Register(standInModule(tokensStandIn, (*authn.Tokens)(nil)))
	reg.Supply(assemblyReader(t, enabledBody()), config.ModuleName)
	reg.Supply(granttest.New(), registrarStandIn)
	reg.Supply(&accountsStandInFake{}, accountsStandIn)
	reg.Supply(resolverFunc(func(context.Context, authn.Workload) (authn.WorkloadGrant, error) {
		return authn.WorkloadGrant{}, nil
	}), resolverStandIn)
	reg.Supply(&fakeSessions{}, sessionsStandIn)
	reg.Supply(&fakeTokens{}, tokensStandIn)

	err := reg.Drive(t.Context(), core.Drive{
		Depth: core.StageInit,
		Participants: []string{
			ModuleName, config.ModuleName, registrarStandIn, accountsStandIn, resolverStandIn,
			sessionsStandIn, tokensStandIn,
		},
	})
	if !errors.Is(err, core.ErrMissingProvider) {
		t.Fatalf("driving without a service account provider answered %v, want ErrMissingProvider", err)
	}
	if !strings.Contains(err.Error(), "authn.ServiceAccounts") ||
		!strings.Contains(err.Error(), `required by module "`+ModuleName+`"`) {
		t.Errorf("the missing provider error %q does not name authn.ServiceAccounts required by %s",
			err, ModuleName)
	}
}

// TestTheLoopbackSwitchIsWarned checks that turning the switch on writes the one
// startup warning the design names.
func TestTheLoopbackSwitchIsWarned(t *testing.T) {
	var logs bytes.Buffer
	logger := fakeLogger{logger: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))}
	body := `{"authn":{"token":{"issuer":"https://speed.example"},"workload":{` +
		`"issuers":[` + issuerSection + `],"allow-loopback":true}}}`
	if err := driveAssembly(t, body, granttest.New(), logger, []string{resolverStandIn}, func(reg *core.Registry) {
		reg.Register(standInModule(resolverStandIn, (*authn.WorkloadResolver)(nil)))
		reg.Supply(resolverFunc(func(context.Context, authn.Workload) (authn.WorkloadGrant, error) {
			return authn.WorkloadGrant{}, nil
		}), resolverStandIn)
	}); err != nil {
		t.Fatalf("driving the module: %v", err)
	}
	if !strings.Contains(logs.String(), "allow-loopback") || !strings.Contains(logs.String(), "level=WARN") {
		t.Errorf("the startup log reads %q, want a Warn naming allow-loopback", logs.String())
	}
}
