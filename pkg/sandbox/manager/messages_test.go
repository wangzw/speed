package manager

import (
	"encoding/json"
	"io/fs"
	"testing"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/settings"
)

// descriptorResource returns the one resource of type T the descriptor
// declares, and fails the case when there is none or more than one.
func descriptorResource[T any](t *testing.T, m core.Module) T {
	t.Helper()
	var found []T
	for _, r := range m.Resources {
		if v, ok := r.(T); ok {
			found = append(found, v)
		}
	}
	if len(found) != 1 {
		var zero T
		t.Fatalf("the descriptor declares %d resources of type %T, want exactly one", len(found), zero)
	}
	return found[0]
}

// TestSettingsDeclareTheirTexts checks that the catalog's two locale files hold
// the same keys and a non-empty entry for every title and description the
// fourteen settings name, and that no setting declares a control.
func TestSettingsDeclareTheirTexts(t *testing.T) {
	catalog := descriptorResource[i18n.Catalog](t, Module())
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

	items := descriptorResource[settings.Schema](t, Module()).Items
	if len(items) != 14 {
		t.Fatalf("the module declares %d settings, want 14", len(items))
	}
	wantEntries := 2 * len(items)
	for _, item := range items {
		if item.RuleKey != "" {
			wantEntries++
		}
	}
	if len(en) != wantEntries {
		t.Errorf("the catalog holds %d entries, want %d", len(en), wantEntries)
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
