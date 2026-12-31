package manager

import (
	"slices"
	"strings"
	"testing"
)

func TestAuditVocabulary(t *testing.T) {
	want := []string{
		"credential.manager.value.issued",
		"credential.manager.value.renewed",
		"credential.manager.directory.refreshed",
		"credential.manager.credential.invalidated",
		"credential.manager.credential.removed",
		"credential.manager.signature.made",
	}
	v := vocabulary()
	if len(v.Outcomes) != 0 {
		t.Errorf("the vocabulary declares outcomes %+v, want none: audit.admin declares success and failed", v.Outcomes)
	}
	var got []string
	seen := map[string]bool{}
	for _, term := range v.Actions {
		got = append(got, term.Name)
		if seen[term.Name] {
			t.Errorf("the action %q is declared twice", term.Name)
		}
		seen[term.Name] = true
		if term.TitleKey != term.Name+".title" {
			t.Errorf("%s has title key %q, want %q", term.Name, term.TitleKey, term.Name+".title")
		}
		if !strings.HasPrefix(term.Name, ModuleName+".") {
			t.Errorf("the action %q is not under the module name %q", term.Name, ModuleName)
		}
		if len(term.Aliases) != 0 {
			t.Errorf("%s declares aliases %v, want none", term.Name, term.Aliases)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the vocabulary declares %v, want %v", got, want)
	}
}

// TestAuditTitlesDeclared checks that both locales hold a non-empty title for
// every declared action, and that the two key sets are still the same.
func TestAuditTitlesDeclared(t *testing.T) {
	en := localeKeys(t, messageCatalog.FS, "locales/en-US.json")
	zh := localeKeys(t, messageCatalog.FS, "locales/zh-CN.json")
	for _, term := range vocabulary().Actions {
		if en[term.TitleKey] == "" {
			t.Errorf("the English catalog carries no non-empty entry for %q", term.TitleKey)
		}
		if zh[term.TitleKey] == "" {
			t.Errorf("the Chinese catalog carries no non-empty entry for %q", term.TitleKey)
		}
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
}
