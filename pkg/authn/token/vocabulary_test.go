package token

import (
	"reflect"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/i18n"
)

// TestDescriptorDeclaresTheRefreshReuseVocabulary checks that the descriptor
// declares exactly the refresh-token reuse action and the detected outcome, and
// that the catalog carries both titles in zh-CN and en-US. The authn.settings.relaxed
// row's action and outcome are declared by authn.account, not here.
func TestDescriptorDeclaresTheRefreshReuseVocabulary(t *testing.T) {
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
		{Name: actionRefreshReuse, TitleKey: "authn.token.refresh-reuse.title"},
	}
	if !reflect.DeepEqual(vocabularies[0].Actions, wantActions) {
		t.Fatalf("actions = %+v, want %+v", vocabularies[0].Actions, wantActions)
	}
	wantOutcomes := []audit.OutcomeTerm{
		{Name: outcomeDetected, TitleKey: "authn.token.outcome.detected", Kind: audit.OutcomeKindOther},
	}
	if !reflect.DeepEqual(vocabularies[0].Outcomes, wantOutcomes) {
		t.Fatalf("outcomes = %+v, want %+v", vocabularies[0].Outcomes, wantOutcomes)
	}
	if len(catalogs) != 1 {
		t.Fatalf("descriptor carries %d catalogs, want 1", len(catalogs))
	}
	for _, locale := range []string{"zh-CN", "en-US"} {
		messages := localeKeys(t, catalogs[0].FS, "locales/"+locale+".json")
		for _, a := range wantActions {
			if messages[a.TitleKey] == "" {
				t.Errorf("%s catalog lacks %q", locale, a.TitleKey)
			}
		}
		for _, o := range wantOutcomes {
			if messages[o.TitleKey] == "" {
				t.Errorf("%s catalog lacks %q", locale, o.TitleKey)
			}
		}
	}
}
