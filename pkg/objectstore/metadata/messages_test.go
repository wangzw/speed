package metadata

import (
	"encoding/json"
	"io/fs"
	"testing"

	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/settings"
)

// TestTheSettingsDeclareTheirTexts checks that the module carries one catalog
// whose two locale files hold the same keys and a non-empty entry for every
// title and description its three settings name, and that no setting declares
// a control.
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

	items := settingsSchema().Items
	if len(items) != 3 {
		t.Fatalf("the module declares %d settings, want 3", len(items))
	}
	for key, item := range items {
		if item.Control != settings.ControlNone || len(item.Options) != 0 {
			t.Errorf("%s declares a control or options, want none", key)
		}
		if item.TitleKey != key+".title" {
			t.Errorf("%s has title key %q, want %q", key, item.TitleKey, key+".title")
		}
		if item.DescriptionKey != key+".description" {
			t.Errorf("%s has description key %q, want %q", key, item.DescriptionKey, key+".description")
		}
		texts := []string{item.TitleKey, item.DescriptionKey}
		if key == objectTTLPath {
			if item.Domain.Kind() != settings.RuleText || item.RuleKey != key+".rule" {
				t.Errorf("%s declares the rule %q with rule key %q, want a text rule keyed %q",
					key, item.Domain.Kind(), item.RuleKey, key+".rule")
			}
		} else if item.Domain.Kind() == settings.RuleText || item.RuleKey != "" {
			t.Errorf("%s declares the rule %q with rule key %q, want a structured rule and no rule key",
				key, item.Domain.Kind(), item.RuleKey)
		}
		if item.RuleKey != "" {
			texts = append(texts, item.RuleKey)
		}
		for _, text := range texts {
			if en[text] == "" {
				t.Errorf("the English catalog carries no non-empty entry for %q", text)
			}
			if zh[text] == "" {
				t.Errorf("the Chinese catalog carries no non-empty entry for %q", text)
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
