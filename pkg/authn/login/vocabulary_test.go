package login

import (
	"reflect"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn/login/internal/selfservice"
	"github.com/vislake/speed/pkg/i18n"
)

// The descriptor declares the six actions the login and self-service routes write
// and the attempted outcome, with their titles in both languages; the relaxed
// row's authn.settings.relaxed and outcome relaxed are declared by authn.account.
func TestDescriptorDeclaresTheLoginAuditVocabulary(t *testing.T) {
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
		{Name: actionLogin, TitleKey: actionLogin + ".title"},
		{Name: actionSignup, TitleKey: actionSignup + ".title"},
		{Name: actionPasswordReset, TitleKey: actionPasswordReset + ".title"},
		{Name: actionBindingLink, TitleKey: actionBindingLink + ".title"},
		{Name: selfservice.ActionPasswordChange, TitleKey: selfservice.ActionPasswordChange + ".title"},
		{Name: selfservice.ActionBindingUnlink, TitleKey: selfservice.ActionBindingUnlink + ".title"},
	}
	if !reflect.DeepEqual(vocabularies[0].Actions, wantActions) {
		t.Fatalf("actions = %+v, want %+v", vocabularies[0].Actions, wantActions)
	}
	wantOutcomes := []audit.OutcomeTerm{
		{Name: outcomeAttempted, TitleKey: "authn.login.outcome." + outcomeAttempted, Kind: audit.OutcomeKindOther},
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
