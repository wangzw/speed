package admin

import "github.com/vislake/speed/pkg/authz"

const (
	// PermissionRead is what a caller needs to list and read the tenant's
	// credentials and the kinds available to register.
	PermissionRead authz.Permission = "credential.read"
	// PermissionManage is what a caller needs to register, replace, change,
	// disable, enable or delete the tenant's credentials. Holding it lets the
	// holder swap a credential every user of it in the tenant then uses.
	PermissionManage authz.Permission = "credential.manage"
)

const (
	credentialObject = "credential"
	permissionGroup  = "credential"
)

func permissionSpec() authz.PermissionSpec {
	return authz.PermissionSpec{
		Permissions:    []authz.Permission{PermissionRead, PermissionManage},
		TenantGoverned: []authz.Permission{PermissionRead, PermissionManage},
		DescriptionKeys: map[authz.Permission]string{
			PermissionRead:   "credential.permission.read",
			PermissionManage: "credential.permission.manage",
		},
		Metadata: map[authz.Permission]authz.PermissionMeta{
			PermissionRead:   {Group: permissionGroup},
			PermissionManage: {Group: permissionGroup, Dangerous: true},
		},
	}
}

func translationSpec() authz.TranslationSpec {
	return authz.TranslationSpec{Rows: map[authz.Permission]authz.Translation{
		PermissionRead:   {Object: credentialObject, Action: "read"},
		PermissionManage: {Object: credentialObject, Action: "manage"},
	}}
}
