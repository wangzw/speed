package authorize

import (
	"reflect"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/i18n"
)

// TestDescriptorDeclaresTheAuthorizeVocabulary checks the declared actions and
// outcomes and the catalog's three titles in zh-CN and en-US; the shared
// detected title belongs to authn.token and the relaxed row to authn.account.
func TestDescriptorDeclaresTheAuthorizeVocabulary(t *testing.T) {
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
		{Name: actionDecide, TitleKey: "authn.authorize.decide.title"},
		{Name: actionCodeReuse, TitleKey: "authn.authorize.code-reuse.title"},
	}
	if !reflect.DeepEqual(vocabularies[0].Actions, wantActions) {
		t.Fatalf("actions = %+v, want %+v", vocabularies[0].Actions, wantActions)
	}
	wantOutcomes := []audit.OutcomeTerm{
		{Name: outcomeApproved, TitleKey: "authn.authorize.outcome.approved", Kind: audit.OutcomeKindSuccess},
		{Name: outcomeDetected, TitleKey: "authn.token.outcome.detected", Kind: audit.OutcomeKindOther},
	}
	if !reflect.DeepEqual(vocabularies[0].Outcomes, wantOutcomes) {
		t.Fatalf("outcomes = %+v, want %+v", vocabularies[0].Outcomes, wantOutcomes)
	}
	if len(catalogs) != 1 {
		t.Fatalf("descriptor carries %d catalogs, want 1", len(catalogs))
	}
	own := []string{wantActions[0].TitleKey, wantActions[1].TitleKey, wantOutcomes[0].TitleKey}
	for _, locale := range []string{"zh-CN", "en-US"} {
		messages := localeKeys(t, catalogs[0].FS, "locales/"+locale+".json")
		for _, key := range own {
			if messages[key] == "" {
				t.Errorf("%s catalog lacks %q", locale, key)
			}
		}
		if _, ok := messages[wantOutcomes[1].TitleKey]; ok {
			t.Errorf("%s catalog carries %q; that title belongs to authn.token", locale, wantOutcomes[1].TitleKey)
		}
	}
}
