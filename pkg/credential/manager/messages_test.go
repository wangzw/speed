package manager

import (
	"encoding/json"
	"io/fs"
	"testing"

	"github.com/vislake/speed/pkg/settings"
)

// TestSettingsDeclareTheirTexts checks that the catalog's two locale files hold
// the same keys, every entry non-empty, a title and a description for each of
// the thirteen settings, and that no setting declares a control.
func TestSettingsDeclareTheirTexts(t *testing.T) {
	if messageCatalog.FS == nil || messageCatalog.Pattern != "locales/*.json" {
		t.Fatalf("the catalog is %+v, want a locales/*.json pattern over an embedded filesystem", messageCatalog)
	}
	en := localeKeys(t, messageCatalog.FS, "locales/en-US.json")
	zh := localeKeys(t, messageCatalog.FS, "locales/zh-CN.json")
	if len(en) == 0 {
		t.Fatal("the English catalog is empty")
	}
	for key, text := range en {
		if _, ok := zh[key]; !ok {
			t.Errorf("the key %q is in the English catalog but not the Chinese one", key)
		}
		if text == "" {
			t.Errorf("the English catalog holds an empty entry for %q", key)
		}
	}
	for key, text := range zh {
		if _, ok := en[key]; !ok {
			t.Errorf("the key %q is in the Chinese catalog but not the English one", key)
		}
		if text == "" {
			t.Errorf("the Chinese catalog holds an empty entry for %q", key)
		}
	}

	items := settingsSchema().Items
	if len(items) != 13 {
		t.Fatalf("the module declares %d settings, want 13", len(items))
	}
	for name, item := range items {
		key := settingsNamespace + "." + name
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

// TestLocaleKeysAreAllDeclared checks that every key in the catalog is the text
// of a setting or the title of a declared audit action, so no entry is left
// without an owner.
func TestLocaleKeysAreAllDeclared(t *testing.T) {
	declared := map[string]bool{}
	for name, item := range settingsSchema().Items {
		key := settingsNamespace + "." + name
		declared[key+".title"] = true
		declared[key+".description"] = true
		if item.RuleKey != "" {
			declared[item.RuleKey] = true
		}
	}
	for _, term := range vocabulary().Actions {
		declared[term.TitleKey] = true
	}
	for _, name := range []string{"locales/en-US.json", "locales/zh-CN.json"} {
		keys := localeKeys(t, messageCatalog.FS, name)
		for key := range keys {
			if !declared[key] {
				t.Errorf("%s holds %q, which no setting or audit action declares", name, key)
			}
		}
		for key := range declared {
			if _, ok := keys[key]; !ok {
				t.Errorf("%s has no entry for the declared key %q", name, key)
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
