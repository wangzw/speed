package login

import (
	"encoding/json"
	"io/fs"
	"testing"

	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/settings"
)

// TestTheSettingsDeclareTheirTexts checks that the module carries one catalog
// whose two locale files hold the same keys and every title, description and
// option label its settings name.
func TestTheSettingsDeclareTheirTexts(t *testing.T) {
	var catalog i18n.Catalog
	found := 0
	for _, res := range Module().Resources {
		if c, ok := res.(i18n.Catalog); ok {
			catalog, found = c, found+1
		}
	}
	if found != 1 {
		t.Fatalf("the module declares %d i18n.Catalog resources, want one", found)
	}
	if catalog.FS == nil || catalog.Pattern != "locales/*.json" {
		t.Fatalf("the catalog is %+v, want a locales/*.json pattern over an embedded filesystem", catalog)
	}
	en := localeKeys(t, catalog.FS, "locales/en-US.json")
	zh := localeKeys(t, catalog.FS, "locales/zh-CN.json")
	if len(en) == 0 {
		t.Fatal("the English catalog is empty")
	}
	for key := range en {
		if _, ok := zh[key]; !ok {
			t.Errorf("the key %q is in the English catalog but not the Chinese one", key)
		}
	}
	for key := range zh {
		if _, ok := en[key]; !ok {
			t.Errorf("the key %q is in the Chinese catalog but not the English one", key)
		}
	}

	schema := settingsSchema()
	items := schema.Items
	if len(items) != 18 {
		t.Fatalf("the module declares %d settings, want 18", len(items))
	}
	for name, item := range items {
		full := schema.Namespace + "." + name
		if item.TitleKey != full+".title" {
			t.Errorf("%s has title key %q, want %q", full, item.TitleKey, full+".title")
		}
		if item.DescriptionKey != full+".description" {
			t.Errorf("%s has description key %q, want %q", full, item.DescriptionKey, full+".description")
		}
		keys := []string{item.TitleKey, item.DescriptionKey}
		wantRule := ""
		if name == disabledMethodsKey || name == deliveryModesKey {
			wantRule = full + ".rule"
			keys = append(keys, wantRule)
			if item.Domain.Kind() != settings.RuleText {
				t.Errorf("%s has domain kind %q, want %q", full, item.Domain.Kind(), settings.RuleText)
			}
		} else {
			switch item.Domain.Kind() {
			case settings.RuleNone:
			case settings.RuleIntegersBetween, settings.RuleDurationsBetween:
				if lo, hi := item.Domain.Bounds(); lo == nil || hi == nil {
					t.Errorf("%s declares no bounds for its range", full)
				}
			case settings.RuleOneOf:
				if len(item.Domain.Values()) == 0 {
					t.Errorf("%s declares no values for its closed set", full)
				}
			default:
				t.Errorf("%s has domain kind %q, want a structured rule", full, item.Domain.Kind())
			}
		}
		if item.RuleKey != wantRule {
			t.Errorf("%s has rule key %q, want %q", full, item.RuleKey, wantRule)
		}
		for _, opt := range item.Options {
			if opt.LabelKey != "" && opt.LabelKey != full+".option."+opt.Value {
				t.Errorf("%s option %q has label key %q", full, opt.Value, opt.LabelKey)
			}
			if opt.LabelKey != "" {
				keys = append(keys, opt.LabelKey)
			}
		}
		for _, key := range keys {
			if text, ok := en[key]; !ok || text == "" {
				t.Errorf("the English catalog carries no %q", key)
			}
			if text, ok := zh[key]; !ok || text == "" {
				t.Errorf("the Chinese catalog carries no %q", key)
			}
		}
	}
}

// TestTheChoiceSettingsDeclareTheirOptions checks that password-reset declares
// a select over closed and open, and that no other setting declares a control
// or options.
func TestTheChoiceSettingsDeclareTheirOptions(t *testing.T) {
	items := settingsSchema().Items
	item := items[passwordResetKey]
	if item.Control != settings.ControlSelect {
		t.Errorf("%s declares control %q, want %q", passwordResetKey, item.Control, settings.ControlSelect)
	}
	want := []string{passwordResetClosed, passwordResetOpen}
	if len(item.Options) != len(want) {
		t.Fatalf("%s declares %d options, want %d", passwordResetKey, len(item.Options), len(want))
	}
	for i, value := range want {
		if item.Options[i].Value != value {
			t.Errorf("%s option %d is %q, want %q", passwordResetKey, i, item.Options[i].Value, value)
		}
		if item.Options[i].LabelKey != passwordResetPath+".option."+value {
			t.Errorf("%s option %q has label key %q", passwordResetKey, value, item.Options[i].LabelKey)
		}
	}
	for key, other := range items {
		if key == passwordResetKey {
			continue
		}
		if other.Control != settings.ControlNone || len(other.Options) != 0 {
			t.Errorf("%s declares a control or options and is not a single-choice setting", key)
		}
	}
}

func localeKeys(t *testing.T, fsys fs.FS, name string) map[string]string {
	t.Helper()
	raw, err := fs.ReadFile(fsys, name)
	if err != nil {
		t.Fatalf("reading %q: %v", name, err)
	}
	entries := map[string]string{}
	if err := json.Unmarshal(raw, &entries); err != nil {
		t.Fatalf("decoding %q: %v", name, err)
	}
	return entries
}
