package settings

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/core"
)

type optioned struct {
	Mode    string
	Enabled bool
	Count   int
}

const modeRule = "closed or open"

func modeDomain() Domain {
	return DomainOf(modeRule, func(v string) bool { return v == "closed" || v == "open" })
}

func modeOptions() []Option {
	return []Option{
		{Value: "closed", LabelKey: "test.optioned.mode.option.closed"},
		{Value: "open"},
	}
}

func modeItem() Item {
	return Item{
		Description: "who may sign up",
		Control:     ControlSelect,
		Options:     modeOptions(),
		Domain:      modeDomain(),
	}
}

func optionedModule(defaults optioned, items map[string]Item) core.Module {
	return declaring("test.optioned", Schema{
		Namespace: "optioned",
		Mounts:    []Mount{{Value: &defaults}},
		Items:     items,
	})
}

// TestAControlOrOptionsTheClosedSetRefusesIsADeclarationDefect checks each defect of the control and its options found when the key table is built.
func TestAControlOrOptionsTheClosedSetRefusesIsADeclarationDefect(t *testing.T) {
	withOptions := func(options []Option) Item {
		item := modeItem()
		item.Options = options
		return item
	}
	sensitive := func(item Item) Item {
		item.Sensitive = true
		return item
	}
	cases := []struct {
		name     string
		defaults optioned
		key      string
		item     Item
		carries  []string
		withheld []string
	}{
		{
			name:    "a control outside the closed set",
			key:     "mode",
			item:    Item{Control: "radio"},
			carries: []string{`"mode"`, `"radio"`, "closed set"},
		},
		{
			name:    "a switch on a string",
			key:     "mode",
			item:    Item{Control: ControlSwitch},
			carries: []string{`"mode"`, `"switch"`, "bool"},
		},
		{
			name:    "a switch on an integer",
			key:     "count",
			item:    Item{Control: ControlSwitch},
			carries: []string{`"count"`, `"switch"`, "bool"},
		},
		{
			name:    "a select without options",
			key:     "mode",
			item:    Item{Control: ControlSelect, Domain: modeDomain()},
			carries: []string{`"mode"`, `"select"`, "Options"},
		},
		{
			name:    "options without a select",
			key:     "mode",
			item:    Item{Options: modeOptions(), Domain: modeDomain()},
			carries: []string{`"mode"`, "Options", "ControlSelect"},
		},
		{
			name:    "options under a switch",
			key:     "enabled",
			item:    Item{Control: ControlSwitch, Options: modeOptions()},
			carries: []string{`"enabled"`, "Options", "ControlSelect"},
		},
		{
			name:    "a select on a boolean",
			key:     "enabled",
			item:    Item{Control: ControlSelect, Options: []Option{{Value: "true"}, {Value: "false"}}},
			carries: []string{`"enabled"`, `"select"`, "string"},
		},
		{
			name:    "a select on an integer",
			key:     "count",
			item:    Item{Control: ControlSelect, Options: []Option{{Value: "1"}}},
			carries: []string{`"count"`, `"select"`, "string"},
		},
		{
			name:     "an empty option value",
			defaults: optioned{Mode: "closed"},
			key:      "mode",
			item:     withOptions([]Option{{Value: "closed"}, {Value: ""}}),
			carries:  []string{`"mode"`, "empty"},
		},
		{
			name:     "a duplicate option value",
			defaults: optioned{Mode: "closed"},
			key:      "mode",
			item:     withOptions([]Option{{Value: "closed"}, {Value: "open"}, {Value: "closed"}}),
			carries:  []string{`"mode"`, `"closed"`, "twice"},
		},
		{
			name:     "an option outside the domain",
			defaults: optioned{Mode: "closed"},
			key:      "mode",
			item:     withOptions([]Option{{Value: "closed"}, {Value: "ajar"}}),
			carries:  []string{`"mode"`, `"ajar"`, modeRule},
		},
		{
			name:     "a default outside the options",
			defaults: optioned{Mode: "open"},
			key:      "mode",
			item:     withOptions([]Option{{Value: "closed"}}),
			carries:  []string{`"mode"`, `"open"`, "default"},
		},
		{
			name:     "a sensitive default outside the options",
			defaults: optioned{Mode: "open"},
			key:      "mode",
			item:     sensitive(withOptions([]Option{{Value: "closed"}})),
			carries:  []string{`"mode"`, "default", "withheld", "sensitive"},
			withheld: []string{`"open"`},
		},
	}
	for _, c := range cases {
		defaults := c.defaults
		if defaults == (optioned{}) {
			defaults = optioned{Mode: "closed"}
		}
		_, err := buildKeyTable(registryWith(t, optionedModule(defaults, map[string]Item{c.key: c.item})))
		if !errors.Is(err, ErrInvalidDeclaration) {
			t.Errorf("%s: building the key table answered %v, want ErrInvalidDeclaration", c.name, err)
			continue
		}
		for _, part := range append([]string{"test.optioned"}, c.carries...) {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("%s: the defect %q does not carry %s", c.name, err, part)
			}
		}
		for _, part := range c.withheld {
			if strings.Contains(err.Error(), part) {
				t.Errorf("%s: the defect %q quotes %s", c.name, err, part)
			}
		}
	}
}

// TestASelectOverAnUnboundedDomainJudgesOnlyItsOtherRules checks that the zero Domain admits every option, so only the other rules apply.
func TestASelectOverAnUnboundedDomainJudgesOnlyItsOtherRules(t *testing.T) {
	item := Item{Control: ControlSelect, Options: []Option{{Value: "closed"}, {Value: "anything"}}}
	table := tableOf(t, optionedModule(optioned{Mode: "closed"}, map[string]Item{"mode": item}))
	if _, ok := table.lookup("optioned.mode"); !ok {
		t.Fatal("a select over the zero Domain was not declared")
	}
}

// TestAWellFormedSelectIsDeclaredWithItsOptions checks that Declared hands back the options as declared and a switch builds.
func TestAWellFormedSelectIsDeclaredWithItsOptions(t *testing.T) {
	items := map[string]Item{
		"mode":    modeItem(),
		"enabled": {Control: ControlSwitch},
	}
	store, _ := storeOf(t, tableOf(t, optionedModule(optioned{Mode: "closed"}, items)), newRecordingBus())
	var found bool
	for _, item := range store.Declared() {
		switch item.Key {
		case "optioned.mode":
			found = true
			if item.Control != ControlSelect {
				t.Errorf("optioned.mode reports control %q, want %q", item.Control, ControlSelect)
			}
			if !reflect.DeepEqual(item.Options, modeOptions()) {
				t.Errorf("optioned.mode reports options %+v, want %+v", item.Options, modeOptions())
			}
		case "optioned.enabled":
			if len(item.Options) != 0 {
				t.Errorf("optioned.enabled reports options %+v, want none", item.Options)
			}
		}
	}
	if !found {
		t.Fatal("Declared lists no optioned.mode")
	}
}

// TestOptionsDoNotChangeWhatAWriteMayStore checks that a write is judged by the domain alone: a value outside the domain is refused, and a value inside it is stored whether or not it is among the options.
func TestOptionsDoNotChangeWhatAWriteMayStore(t *testing.T) {
	item := modeItem()
	item.Domain = DomainOf("closed, open or invite", func(v string) bool {
		return v == "closed" || v == "open" || v == "invite"
	})
	store, _ := storeOf(t, tableOf(t, optionedModule(optioned{Mode: "closed"}, map[string]Item{"mode": item})), newRecordingBus())
	ctx := context.Background()
	layer := ForTenant("acme")
	if err := store.Set(ctx, Write{Layer: layer, Key: "optioned.mode", Value: "ajar"}); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("a value outside the domain answered %v, want ErrInvalidValue", err)
	}
	for _, value := range []string{"open", "invite"} {
		if err := store.Set(ctx, Write{Layer: layer, Key: "optioned.mode", Value: value}); err != nil {
			t.Errorf("the value %q inside the domain failed: %v", value, err)
			continue
		}
		got, err := Get[string](store, layer, "optioned.mode")
		if err != nil || got != value {
			t.Errorf("after writing %q the layer reads %q, %v", value, got, err)
		}
	}
}
