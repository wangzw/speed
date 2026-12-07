package mcp

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/core"
)

func instructionModule(name string, declarations ...Instructions) core.Module {
	resources := make([]any, len(declarations))
	for i, declaration := range declarations {
		resources[i] = declaration
	}
	return core.Module{Name: name, Resources: resources}
}

func disabledInstructionModule(name string, declarations ...Instructions) core.Module {
	m := instructionModule(name, declarations...)
	m.Prepare = func(context.Context, *core.Registry) (core.Enablement, error) {
		return core.Enablement{State: core.StateDisabled, Reason: "turned off for the test"}, nil
	}
	return m
}

// suppliedProduct is the product this package's Init fills, handed in so the
// test reads the merged instructions after the drive.
func suppliedProduct(t *testing.T, a *assembly) *product {
	t.Helper()
	p := &product{
		servers: map[string]*server{
			"agent": {name: "agent", endpoint: "mcp", path: "/mcp/agent"},
		},
		logger: a.logger,
	}
	a.reg.Supply(p, ModuleName)
	return p
}

func instructionsParticipants(extra ...string) []string {
	return append(append([]string(nil), defaultParticipants...), extra...)
}

// TestInstructionsAreJoinedInModuleOrder checks that one server's texts are joined
// in ascending module-name order.
func TestInstructionsAreJoinedInModuleOrder(t *testing.T) {
	a := newAssembly(t, workingSections(nil))
	p := suppliedProduct(t, a)
	a.reg.Register(instructionModule("billing", Instructions{Server: "agent", Text: "Billing text"}))
	a.reg.Register(instructionModule("accounting",
		Instructions{Server: "agent", Text: "Accounting first"},
		Instructions{Server: "agent", Text: "Accounting second"},
	))

	err := a.drive(t, core.StageInit, instructionsParticipants("accounting", "billing"), nil, nil)
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
	want := "Accounting first\n\nAccounting second\n\nBilling text"
	if got := p.servers["agent"].instructions; got != want {
		t.Errorf("the merged instructions are %q, want %q", got, want)
	}
}

// TestAnUnknownServerIsSkippedWithInfo checks that a declaration for a server the
// configuration does not define is logged at info and skipped.
func TestAnUnknownServerIsSkippedWithInfo(t *testing.T) {
	a := newAssembly(t, workingSections(nil))
	p := suppliedProduct(t, a)
	a.reg.Register(instructionModule("billing",
		Instructions{Server: "missing", Text: "Nowhere"}))
	err := a.drive(t, core.StageInit, instructionsParticipants("billing"), nil, nil)
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
	if got := p.servers["agent"].instructions; got != "" {
		t.Errorf("an unconfigured server's text reached the configured one: %q", got)
	}
	var found bool
	for _, record := range records(t, a.logs) {
		if record["msg"] != "mcp: an instructions declaration names a server the "+
			"configuration does not define" {
			continue
		}
		found = true
		if record["level"] != "INFO" {
			t.Errorf("the skipped declaration's line is at level %v, want INFO", record["level"])
		}
		if record["module"] != "billing" || record["server"] != "missing" {
			t.Errorf("the info line is %v, want module billing and server missing", record)
		}
	}
	if !found {
		t.Error("the skipped declaration wrote no info line")
	}
}

// TestAnUnusableInstructionIsRefused checks that a bad server name or a blank text is
// refused.
func TestAnUnusableInstructionIsRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		declaration Instructions
		wants       []string
	}{
		"bad server": {
			declaration: Instructions{Server: "Agent", Text: "text"},
			wants:       []string{"billing", "Agent"},
		},
		"blank text": {
			declaration: Instructions{Server: "agent", Text: "  \n"},
			wants:       []string{"billing", "agent"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAssembly(t, workingSections(nil))
			suppliedProduct(t, a)
			a.reg.Register(instructionModule("billing", tc.declaration))
			err := a.drive(t, core.StageInit, instructionsParticipants("billing"), nil, nil)
			if !errors.Is(err, ErrInvalidInstructions) {
				t.Fatalf("the assembly returned %v, want ErrInvalidInstructions", err)
			}
			for _, want := range tc.wants {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the error does not name %q: %v", want, err)
				}
			}
		})
	}
}

// TestADisabledModuleContributesNothing checks that a disabled module's declaration
// contributes nothing.
func TestADisabledModuleContributesNothing(t *testing.T) {
	a := newAssembly(t, workingSections(nil))
	p := suppliedProduct(t, a)
	a.reg.Register(disabledInstructionModule("off", Instructions{Server: "agent", Text: "Off"}))
	a.reg.Register(instructionModule("on", Instructions{Server: "agent", Text: "On"}))
	err := a.drive(t, core.StageInit, instructionsParticipants("off", "on"), nil, nil)
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
	if got := p.servers["agent"].instructions; got != "On" {
		t.Errorf("the merged instructions are %q, want only the enabled module's \"On\"", got)
	}
}

// TestAModuleReachedOnlyThroughAllResourcesContributesNothing checks that a module
// reached only through AllResources contributes nothing.
func TestAModuleReachedOnlyThroughAllResourcesContributesNothing(t *testing.T) {
	a := newAssembly(t, workingSections(nil))
	p := suppliedProduct(t, a)
	a.reg.Register(instructionModule("extra", Instructions{Server: "agent", Text: "Extra"}))
	err := a.drive(t, core.StageInit, instructionsParticipants(), []core.Declaration{
		{Name: "extra", AllResources: true},
	}, nil)
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
	if got := p.servers["agent"].instructions; got != "" {
		t.Errorf("a module reached only through AllResources contributed %q", got)
	}
}
