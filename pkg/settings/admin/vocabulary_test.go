package admin

import (
	"encoding/json"
	"io/fs"
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/settings"
)

// The descriptor declares exactly the two actions this module writes, under
// their title keys, and its catalog carries both titles in zh-CN and en-US.
func TestDescriptorDeclaresTheSettingsWriteVocabulary(t *testing.T) {
	var vocabularies []audit.Vocabulary
	var catalogs []i18n.Catalog
	for _, r := range Module().Resources {
		switch v := r.(type) {
		case audit.Vocabulary:
			vocabularies = append(vocabularies, v)
		case i18n.Catalog:
			catalogs = append(catalogs, v)
		}
	}
	if len(vocabularies) != 1 {
		t.Fatalf("descriptor carries %d vocabularies, want 1", len(vocabularies))
	}
	want := []audit.ActionTerm{
		{Name: actionSet, TitleKey: "settings.set.title"},
		{Name: actionDelete, TitleKey: "settings.delete.title"},
	}
	if !reflect.DeepEqual(vocabularies[0].Actions, want) {
		t.Fatalf("actions = %+v, want %+v", vocabularies[0].Actions, want)
	}
	if len(vocabularies[0].Outcomes) != 0 {
		t.Fatalf("outcomes = %+v, want none", vocabularies[0].Outcomes)
	}
	if len(catalogs) != 1 {
		t.Fatalf("descriptor carries %d catalogs, want 1", len(catalogs))
	}
	for _, locale := range []string{"zh-CN", "en-US"} {
		raw, err := fs.ReadFile(catalogs[0].FS, "locales/"+locale+".json")
		if err != nil {
			t.Fatalf("%s: %v", locale, err)
		}
		var messages map[string]string
		if err := json.Unmarshal(raw, &messages); err != nil {
			t.Fatalf("%s: %v", locale, err)
		}
		for _, a := range want {
			if messages[a.TitleKey] == "" {
				t.Errorf("%s catalog lacks %q", locale, a.TitleKey)
			}
		}
	}
}

// TestTheCatalogCarriesTheDomainTemplatesInBothLocales checks that zh-CN and
// en-US carry the same keys and that both carry every domain template.
func TestTheCatalogCarriesTheDomainTemplatesInBothLocales(t *testing.T) {
	const prefix = "settings.admin.domain."
	var keys []string
	for _, kind := range []settings.RuleKind{
		settings.RuleIntegersBetween, settings.RuleIntegersAtLeast, settings.RuleDurationsBetween,
		settings.RuleDurationsAtLeast, settings.RuleBytesAtLeast,
	} {
		keys = append(keys, prefix+string(kind))
	}
	for _, helper := range []string{
		"one-of.value", "one-of.separator", "one-of.last",
		"duration.hour", "duration.minute", "duration.second",
		"duration.millisecond", "duration.microsecond", "duration.nanosecond",
		"size.binary", "size.bytes",
	} {
		keys = append(keys, prefix+helper)
	}

	catalogs := map[string]map[string]string{}
	for _, locale := range []string{"zh-CN", "en-US"} {
		raw, err := fs.ReadFile(messageCatalog.FS, "locales/"+locale+".json")
		if err != nil {
			t.Fatalf("%s: %v", locale, err)
		}
		var messages map[string]string
		if err := json.Unmarshal(raw, &messages); err != nil {
			t.Fatalf("%s: %v", locale, err)
		}
		catalogs[locale] = messages
		for _, key := range keys {
			if messages[key] == "" {
				t.Errorf("%s catalog lacks %q", locale, key)
			}
		}
	}
	zh, en := slices.Sorted(maps.Keys(catalogs["zh-CN"])), slices.Sorted(maps.Keys(catalogs["en-US"]))
	if !slices.Equal(zh, en) {
		t.Errorf("the key sets differ: zh-CN %q, en-US %q", zh, en)
	}
}
