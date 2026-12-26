package admin

import (
	"encoding/json"
	"io/fs"
	"reflect"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/i18n"
)

// TestDescriptorDeclaresTheManagementVocabulary checks that the descriptor
// declares the twelve management actions and one catalog carrying eleven
// titles in zh-CN and en-US.
func TestDescriptorDeclaresTheManagementVocabulary(t *testing.T) {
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
		{Name: actionAccountCreate, TitleKey: "authn.account.create.title"},
		{Name: actionAccountUpdate, TitleKey: "authn.account.update.title"},
		{Name: actionAccountDisable, TitleKey: "authn.account.disable.title"},
		{Name: actionAccountDelete, TitleKey: "authn.account.delete.title"},
		{Name: actionAccountAuthReset, TitleKey: "authn.account.password.title"},
		{Name: actionMFAReset, TitleKey: "authn.mfa.reset.title"},
		{Name: actionSessionRevoke, TitleKey: "authn.session.revoke.title"},
		{Name: actionMembershipSet, TitleKey: "authn.membership.set.title"},
		{Name: actionMembershipRemove, TitleKey: "authn.membership.remove.title"},
		{Name: actionIDPPut, TitleKey: "authn.idp.put.title"},
		{Name: actionIDPDelete, TitleKey: "authn.idp.delete.title"},
		{Name: actionIDPDomain, TitleKey: "authn.idp.domain.title"},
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
		if len(messages) != len(want)-1 {
			t.Errorf("%s catalog carries %d keys, want %d", locale, len(messages), len(want)-1)
		}
		if _, ok := messages["authn.session.revoke.title"]; ok {
			t.Errorf("%s catalog carries %q; its text lives in authn.session", locale, "authn.session.revoke.title")
		}
		for _, a := range want {
			if a.Name == actionSessionRevoke {
				continue
			}
			if messages[a.TitleKey] == "" {
				t.Errorf("%s catalog lacks %q", locale, a.TitleKey)
			}
		}
	}
}
