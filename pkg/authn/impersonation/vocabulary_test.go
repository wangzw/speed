package impersonation

import (
	"reflect"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/i18n"
)

// The descriptor declares exactly the three actions and the granted outcome
// this module writes, under their title keys, and its catalog carries all four
// titles in zh-CN and en-US. The relaxed-setting row is declared by authn.account.
func TestDescriptorDeclaresTheImpersonationVocabulary(t *testing.T) {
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
	wantActions := []audit.ActionTerm{
		{Name: actionStart, TitleKey: "authn.impersonation.start.title"},
		{Name: actionEnd, TitleKey: "authn.impersonation.end.title"},
		{Name: actionRevoke, TitleKey: "authn.impersonation.revoke.title"},
	}
	if !reflect.DeepEqual(vocabularies[0].Actions, wantActions) {
		t.Fatalf("actions = %+v, want %+v", vocabularies[0].Actions, wantActions)
	}
	wantOutcomes := []audit.OutcomeTerm{
		{Name: outcomeGranted, TitleKey: "authn.impersonation.outcome.granted", Kind: audit.OutcomeKindSuccess},
	}
	if !reflect.DeepEqual(vocabularies[0].Outcomes, wantOutcomes) {
		t.Fatalf("outcomes = %+v, want %+v", vocabularies[0].Outcomes, wantOutcomes)
	}
	if len(catalogs) != 1 {
		t.Fatalf("descriptor carries %d catalogs, want 1", len(catalogs))
	}
	keys := []string{
		"authn.impersonation.start.title",
		"authn.impersonation.end.title",
		"authn.impersonation.revoke.title",
		"authn.impersonation.outcome.granted",
	}
	for _, locale := range []string{"zh-CN", "en-US"} {
		messages := localeKeys(t, catalogs[0].FS, "locales/"+locale+".json")
		for _, key := range keys {
			if messages[key] == "" {
				t.Errorf("%s catalog lacks %q", locale, key)
			}
		}
	}
}
