package admin

import (
	"encoding/json"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/i18n"
)

// TestDescriptorDeclaresTheOrganizationWriteVocabulary checks that the descriptor
// declares exactly the eight organization actions this module writes, under their
// title keys, and that its catalog carries every title in zh-CN and en-US.
func TestDescriptorDeclaresTheOrganizationWriteVocabulary(t *testing.T) {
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
		{Name: actionTenantCreate, TitleKey: "tenant.create.title"},
		{Name: actionTenantStatus, TitleKey: "tenant.status.title"},
		{Name: actionTenantProfileUpdate, TitleKey: "tenant.profile.update.title"},
		{Name: actionTenantOwnerTransfer, TitleKey: "tenant.owner.transfer.title"},
		{Name: actionTenantOwnerTransferRequest, TitleKey: "tenant.owner.transfer.request.title"},
		{Name: actionTenantOwnerTransferCancel, TitleKey: "tenant.owner.transfer.cancel.title"},
		{Name: actionTenantOwnerTransferDecline, TitleKey: "tenant.owner.transfer.decline.title"},
		{Name: actionTenantDelete, TitleKey: "tenant.delete.title"},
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
			if strings.TrimSpace(messages[a.TitleKey]) == "" {
				t.Errorf("%s catalog lacks text for %q", locale, a.TitleKey)
			}
		}
	}
}
