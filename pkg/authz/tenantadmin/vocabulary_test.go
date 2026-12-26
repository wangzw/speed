package tenantadmin

import (
	"encoding/json"
	"io/fs"
	"reflect"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/i18n"
)

// The descriptor declares exactly the six actions this module writes, under
// their title keys, and its catalog carries all six titles in zh-CN and en-US.
func TestDescriptorDeclaresTheTenantManagementVocabulary(t *testing.T) {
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
		{Name: actionRolePut, TitleKey: "authz.tenant.role.put.title"},
		{Name: actionRoleDelete, TitleKey: "authz.tenant.role.delete.title"},
		{Name: actionGrantPut, TitleKey: "authz.tenant.grant.put.title"},
		{Name: actionGrantDelete, TitleKey: "authz.tenant.grant.delete.title"},
		{Name: actionBindingPut, TitleKey: "authz.tenant.binding.put.title"},
		{Name: actionBindingDelete, TitleKey: "authz.tenant.binding.delete.title"},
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
	wantKeys := map[string]bool{}
	for _, term := range want {
		wantKeys[term.TitleKey] = true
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
		if len(messages) != len(wantKeys) {
			t.Errorf("%s catalog carries %d keys, want %d", locale, len(messages), len(wantKeys))
		}
		for _, term := range want {
			if messages[term.TitleKey] == "" {
				t.Errorf("%s catalog lacks %q", locale, term.TitleKey)
			}
		}
	}
}
