package registry

import (
	"encoding/json"
	"io/fs"
	"testing"

	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/settings"
)

// TestTheSettingsDeclareTheirTexts checks that the module carries one catalog
// whose two locale files hold the same keys and a non-empty entry for every
// title and description its one setting names, and that the setting is a
// switch with no options.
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
	if len(items) != 1 {
		t.Fatalf("the module declares %d settings, want 1", len(items))
	}
	for key, item := range items {
		full := ConfigNamespace + "." + key
		if item.Control != settings.ControlSwitch {
			t.Errorf("%s declares control %q, want %q", full, item.Control, settings.ControlSwitch)
		}
		if len(item.Options) != 0 {
			t.Errorf("%s declares %d options, want none", full, len(item.Options))
		}
		if item.TitleKey != full+".title" {
			t.Errorf("%s has title key %q, want %q", full, item.TitleKey, full+".title")
		}
		if item.DescriptionKey != full+".description" {
			t.Errorf("%s has description key %q, want %q", full, item.DescriptionKey, full+".description")
		}
		for _, text := range []string{item.TitleKey, item.DescriptionKey} {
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
