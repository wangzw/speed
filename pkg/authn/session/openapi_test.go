package session

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/model"
	"github.com/vislake/speed/pkg/authn/internal/routefixture"
	"github.com/vislake/speed/pkg/internal/routecontract"
)

// TestTheDeclaredOperationsAreTheRoutesTheModuleRegisters holds that the OpenAPI
// fragment and the registered routes agree.
func TestTheDeclaredOperationsAreTheRoutesTheModuleRegisters(t *testing.T) {
	stubs, config := routefixture.Assembly(t, Module())
	stubs = append(stubs, routefixture.Seams((*authn.Accounts)(nil))...)
	routecontract.Check(t, routecontract.Case{
		Module: Module(),
		Stubs:  stubs,
		Config: config,
	})
}

// TestTheContractsMethodsEnumIsTheClosedSet binds the methods enum the session
// contract declares to the closed set Method.Valid defines: every value it names
// is a method, and every method appears in it.
func TestTheContractsMethodsEnumIsTheClosedSet(t *testing.T) {
	data, err := os.ReadFile(fragmentPath)
	if err != nil {
		t.Fatalf("reading %s: %v", fragmentPath, err)
	}
	var fragment struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]struct {
					Items struct {
						Enum []string `json:"enum"`
					} `json:"items"`
				} `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(data, &fragment); err != nil {
		t.Fatalf("parsing %s: %v", fragmentPath, err)
	}
	enum := fragment.Components.Schemas["AuthnSessionView"].Properties["methods"].Items.Enum
	if len(enum) == 0 {
		t.Fatal("the contract declares no enum for the view's methods")
	}
	declared := make(map[authn.Method]bool, len(enum))
	for _, text := range enum {
		m := authn.Method(text)
		if !m.Valid() {
			t.Errorf("the contract's methods enum names %q, which is outside the closed set", text)
		}
		declared[m] = true
	}
	for _, m := range model.Methods() {
		if !declared[m] {
			t.Errorf("the closed set has the method %q but the contract's enum omits it", m)
		}
	}
}
