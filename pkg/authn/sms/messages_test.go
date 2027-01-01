package sms

import (
	"encoding/json"
	"io/fs"
	"testing"

	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/settings"
)

// TestTheSettingsDeclareTheirTexts checks that the module carries one catalog
// whose two locale files hold the same keys and every title and description
// its settings name.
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
	if len(items) != 22 {
		t.Fatalf("the module declares %d settings, want 22", len(items))
	}
	for name, item := range items {
		full := schema.Namespace + "." + name
		if item.TitleKey != full+".title" {
			t.Errorf("%s has title key %q, want %q", full, item.TitleKey, full+".title")
		}
		if item.DescriptionKey != full+".description" {
			t.Errorf("%s has description key %q, want %q", full, item.DescriptionKey, full+".description")
		}
		if item.Control != settings.ControlNone || len(item.Options) != 0 {
			t.Errorf("%s declares a control or options and no setting in this module does", full)
		}
		keys := []string{item.TitleKey, item.DescriptionKey}
		wantRule := ""
		if name == allowedPrefixesKey {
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
			default:
				t.Errorf("%s has domain kind %q, want a structured range", full, item.Domain.Kind())
			}
		}
		if item.RuleKey != wantRule {
			t.Errorf("%s has rule key %q, want %q", full, item.RuleKey, wantRule)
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
