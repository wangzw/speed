package static

import (
	"context"
	"encoding/json"
	"io/fs"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/settings"
)

// TestTheSettingsDeclareTheirTexts checks that the module declares one message
// catalog whose two locale files carry the same keys with non-empty text, that
// every setting names a title and a description key present in both, and that
// every setting the store declares for the module carries its two entries.
func TestTheSettingsDeclareTheirTexts(t *testing.T) {
	var catalogs []i18n.Catalog
	for _, res := range Module().Resources {
		if c, ok := res.(i18n.Catalog); ok {
			catalogs = append(catalogs, c)
		}
	}
	if len(catalogs) != 1 {
		t.Fatalf("the module declares %d i18n.Catalog resource(s), want exactly 1", len(catalogs))
	}
	catalog := catalogs[0]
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
	for locale, entries := range map[string]map[string]string{"en-US": en, "zh-CN": zh} {
		for key, text := range entries {
			if strings.TrimSpace(text) == "" {
				t.Errorf("the %s catalog carries %q with no text behind it", locale, key)
			}
		}
	}

	items := settingsSchema().Items
	if len(items) != 4 {
		t.Fatalf("the module declares %d settings, want 4", len(items))
	}
	for name, item := range items {
		full := ConfigNamespace + "." + name
		if item.TitleKey != full+".title" {
			t.Errorf("%s has title key %q, want %q", full, item.TitleKey, full+".title")
		}
		if item.DescriptionKey != full+".description" {
			t.Errorf("%s has description key %q, want %q", full, item.DescriptionKey, full+".description")
		}
		for _, key := range []string{item.TitleKey, item.DescriptionKey} {
			if _, ok := en[key]; !ok {
				t.Errorf("the English catalog carries no %q", key)
			}
			if _, ok := zh[key]; !ok {
				t.Errorf("the Chinese catalog carries no %q", key)
			}
		}
		if item.Control != settings.ControlNone || len(item.Options) != 0 {
			t.Errorf("%s declares a control or options and is not a switch setting", full)
		}
	}

	withDeliveredStore(t, func(_ context.Context, store settings.Store) {
		var declared []settings.DeclaredItem
		for _, item := range store.Declared() {
			if item.Module == ModuleName {
				declared = append(declared, item)
			}
		}
		if len(declared) != 4 {
			t.Fatalf("the store declares %d settings of %s, want 4", len(declared), ModuleName)
		}
		for _, item := range declared {
			if item.TitleKey != item.Key+".title" {
				t.Errorf("%s has title key %q, want %q", item.Key, item.TitleKey, item.Key+".title")
			}
			if item.DescriptionKey != item.Key+".description" {
				t.Errorf("%s has description key %q, want %q", item.Key, item.DescriptionKey, item.Key+".description")
			}
			for _, key := range []string{item.TitleKey, item.DescriptionKey} {
				if strings.TrimSpace(en[key]) == "" {
					t.Errorf("the English catalog carries no text for %q of %s", key, item.Key)
				}
				if strings.TrimSpace(zh[key]) == "" {
					t.Errorf("the Chinese catalog carries no text for %q of %s", key, item.Key)
				}
			}
		}
	})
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
