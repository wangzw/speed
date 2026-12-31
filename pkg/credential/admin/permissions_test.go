package admin

import (
	"slices"
	"testing"

	"github.com/vislake/speed/pkg/authz"
)

// TestPermissionsGoverned checks the two permissions: declared and tenant
// governed, grouped under credential with only manage dangerous, translated to
// the credential object, and granted to no role.
func TestPermissionsGoverned(t *testing.T) {
	if PermissionRead != "credential.read" || PermissionManage != "credential.manage" {
		t.Fatalf("the permissions are %q and %q, want credential.read and credential.manage",
			PermissionRead, PermissionManage)
	}
	want := []authz.Permission{PermissionRead, PermissionManage}

	var specs []authz.PermissionSpec
	var translations []authz.TranslationSpec
	for _, r := range Module().Resources {
		switch v := r.(type) {
		case authz.PermissionSpec:
			specs = append(specs, v)
		case authz.TranslationSpec:
			translations = append(translations, v)
		}
	}
	if len(specs) != 1 || len(translations) != 1 {
		t.Fatalf("the descriptor carries %d permission specs and %d translation specs, want one each",
			len(specs), len(translations))
	}
	spec := specs[0]
	if !slices.Equal(spec.Permissions, want) {
		t.Errorf("Permissions = %v, want %v", spec.Permissions, want)
	}
	if !slices.Equal(spec.TenantGoverned, want) {
		t.Errorf("TenantGoverned = %v, want %v", spec.TenantGoverned, want)
	}
	for _, perm := range want {
		if spec.DescriptionKeys[perm] == "" {
			t.Errorf("%s has no description key", perm)
		}
	}
	if len(spec.DescriptionKeys) != len(want) {
		t.Errorf("DescriptionKeys = %v, want exactly the two permissions", spec.DescriptionKeys)
	}

	wantMeta := map[authz.Permission]authz.PermissionMeta{
		PermissionRead:   {Group: "credential"},
		PermissionManage: {Group: "credential", Dangerous: true},
	}
	if len(spec.Metadata) != len(wantMeta) {
		t.Errorf("Metadata = %v, want an entry for each of the two permissions", spec.Metadata)
	}
	for perm, meta := range wantMeta {
		if spec.Metadata[perm] != meta {
			t.Errorf("Metadata[%s] = %+v, want %+v", perm, spec.Metadata[perm], meta)
		}
	}

	rows := translations[0].Rows
	wantRows := map[authz.Permission]authz.Translation{
		PermissionRead:   {Object: "credential", Action: "read"},
		PermissionManage: {Object: "credential", Action: "manage"},
	}
	if len(rows) != len(wantRows) {
		t.Errorf("the translation has %d rows, want %d", len(rows), len(wantRows))
	}
	for perm, row := range wantRows {
		if rows[perm] != row {
			t.Errorf("the translation of %s = %+v, want %+v", perm, rows[perm], row)
		}
	}

	for _, r := range Module().Requires {
		if r.Token == (*authz.Seeder)(nil) || r.Token == (*authz.Reconciler)(nil) {
			t.Errorf("the descriptor requires %v, the surface that would grant a permission to a role", r.Token)
		}
	}
}
