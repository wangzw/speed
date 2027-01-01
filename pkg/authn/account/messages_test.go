package account

import (
	"encoding/json"
	"io/fs"
	"testing"

	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/settings"
)

// TestTheModuleDeclaresItsMessageCatalog checks that the module carries a
// catalog whose two locale files hold the same keys and every title,
// description and option label its settings name.
func TestTheModuleDeclaresItsMessageCatalog(t *testing.T) {
	var catalog i18n.Catalog
	found := false
	for _, res := range Module().Resources {
		if c, ok := res.(i18n.Catalog); ok {
			catalog, found = c, true
		}
	}
	if !found {
		t.Fatal("the module declares no i18n.Catalog resource")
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

	items := settingsSchema().Items
	if len(items) != 16 {
		t.Fatalf("the module declares %d settings, want 16", len(items))
	}
	for name, item := range items {
		full := ConfigNamespace + "." + name
		if item.TitleKey != full+".title" {
			t.Errorf("%s has title key %q, want %q", full, item.TitleKey, full+".title")
		}
		if item.DescriptionKey != full+".description" {
			t.Errorf("%s has description key %q, want %q", full, item.DescriptionKey, full+".description")
		}
		keys := []string{item.TitleKey, item.DescriptionKey}
		wantRule := ""
		if name == reservedKey {
			wantRule = full + ".rule"
			keys = append(keys, wantRule)
			if item.Domain.Kind() != settings.RuleText {
				t.Errorf("%s has domain kind %q, want %q", full, item.Domain.Kind(), settings.RuleText)
			}
		} else {
			switch item.Domain.Kind() {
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
			if _, ok := en[key]; !ok {
				t.Errorf("the English catalog carries no %q", key)
			}
			if _, ok := zh[key]; !ok {
				t.Errorf("the Chinese catalog carries no %q", key)
			}
		}
	}
}

// TestTheChoiceSettingsDeclareTheirOptions checks that the three single-choice
// settings declare a select over exactly the listed values, and that no other
// setting declares a control or options.
func TestTheChoiceSettingsDeclareTheirOptions(t *testing.T) {
	items := settingsSchema().Items
	want := map[string][]string{
		algorithmKey:      {"argon2id", "pbkdf2-sha256"},
		signupKey:         {signupClosed, signupOpen},
		passwordSignupKey: {signupClosed, signupOpen},
	}
	for key, values := range want {
		item := items[key]
		if item.Control != settings.ControlSelect {
			t.Errorf("%s declares control %q, want %q", key, item.Control, settings.ControlSelect)
		}
		var got []string
		for _, opt := range item.Options {
			got = append(got, opt.Value)
		}
		if len(got) != len(values) {
			t.Fatalf("%s declares options %v, want %v", key, got, values)
		}
		for i := range values {
			if got[i] != values[i] {
				t.Errorf("%s declares options %v, want %v", key, got, values)
			}
		}
	}
	for key, item := range items {
		if _, ok := want[key]; !ok && (item.Control != settings.ControlNone || len(item.Options) != 0) {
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
