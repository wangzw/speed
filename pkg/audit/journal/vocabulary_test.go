package journal

import (
	"encoding/json"
	"io/fs"
	"reflect"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/i18n"
)

// The descriptor declares the three statement-level actions with their
// earlier spellings, and the titles exist in both languages.
func TestTheDescriptorDeclaresTheStatementActionVocabulary(t *testing.T) {
	var vocab *audit.Vocabulary
	var catalog *i18n.Catalog
	for _, res := range Module().Resources {
		switch v := res.(type) {
		case audit.Vocabulary:
			vocab = &v
		case i18n.Catalog:
			catalog = &v
		}
	}
	if vocab == nil || catalog == nil {
		t.Fatalf("the descriptor carries a vocabulary (%v) and a catalog (%v), want both", vocab != nil, catalog != nil)
	}
	want := []audit.ActionTerm{
		{Name: "db.create", TitleKey: "db.create.title", Aliases: []string{"create"}},
		{Name: "db.update", TitleKey: "db.update.title", Aliases: []string{"update"}},
		{Name: "db.delete", TitleKey: "db.delete.title", Aliases: []string{"delete"}},
	}
	if !reflect.DeepEqual(vocab.Actions, want) {
		t.Errorf("the declared actions are %+v, want %+v", vocab.Actions, want)
	}
	if len(vocab.Outcomes) != 0 {
		t.Errorf("the declared outcomes are %+v, want none: the general outcomes belong to audit.admin", vocab.Outcomes)
	}
	for _, lang := range []string{"zh-CN", "en-US"} {
		raw, err := fs.ReadFile(catalog.FS, "locales/"+lang+".json")
		if err != nil {
			t.Fatalf("reading the %s messages: %v", lang, err)
		}
		var messages map[string]string
		if err := json.Unmarshal(raw, &messages); err != nil {
			t.Fatalf("decoding the %s messages: %v", lang, err)
		}
		for _, term := range want {
			if messages[term.TitleKey] == "" {
				t.Errorf("the %s messages have no text for %q", lang, term.TitleKey)
			}
		}
	}
}
