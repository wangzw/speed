package admin

import (
	"strings"

	"github.com/vislake/speed/pkg/credential"
)

// createSpecOf decodes a create body into the part of a Spec the body
// decides. The caller sets ID, Owner and CreatedBy.
func createSpecOf(kinds []credential.KindInfo, name, description, kind string, fields map[string]string, unattended bool) (credential.Spec, error) {
	if isBlank(name) || isBlank(kind) {
		return credential.Spec{}, invalidRequest()
	}
	info, err := writableKind(kinds, kind)
	if err != nil {
		return credential.Spec{}, err
	}
	carriesFields := len(fields) > 0
	if info.Form == credential.FormDirectory && carriesFields || info.Form != credential.FormDirectory && !carriesFields {
		return credential.Spec{}, invalidRequest()
	}
	return credential.Spec{
		Name:        name,
		Description: description,
		Kind:        kind,
		Fields:      fieldBytes(fields),
		Unattended:  unattended,
	}, nil
}

// replacementOf decodes a replace body for a credential of the given kind.
func replacementOf(kinds []credential.KindInfo, kind string, fields map[string]string) (map[string][]byte, error) {
	info, err := writableKind(kinds, kind)
	if err != nil {
		return nil, err
	}
	if info.Form == credential.FormDirectory || len(fields) == 0 {
		return nil, invalidRequest()
	}
	return fieldBytes(fields), nil
}

func patchOf(name, description *string, unattended *bool) (credential.Patch, error) {
	if name != nil && isBlank(*name) {
		return credential.Patch{}, invalidRequest()
	}
	return credential.Patch{Name: name, Description: description, Unattended: unattended}, nil
}

// writableKind finds the kind among kinds; a kind that is not declared or can
// only be obtained through an authorization is refused.
func writableKind(kinds []credential.KindInfo, name string) (credential.KindInfo, error) {
	for _, info := range kinds {
		if info.Name != name {
			continue
		}
		if info.Auth {
			return credential.KindInfo{}, invalidRequest()
		}
		return info, nil
	}
	return credential.KindInfo{}, invalidRequest()
}

func fieldBytes(fields map[string]string) map[string][]byte {
	if len(fields) == 0 {
		return nil
	}
	out := make(map[string][]byte, len(fields))
	for name, value := range fields {
		out[name] = []byte(value)
	}
	return out
}

func isBlank(s string) bool { return strings.TrimSpace(s) == "" }
