# @speed/org-create-ui

The shared organization-creation surface: one controlled form (name,
display name, description, plus the platform-only identifier, contact
address and website), the client-side validation for those fields, the
self-service creation page, and the bilingual `org-create-ui` namespace.
The name and the display name are the required fields and carry the
required marker; the other fields are optional.

The platform console renders `OrganizationCreateForm` in `platform` mode
inside its own registration page; the demo host renders
`OrganizationCreatePage` over its `org.create` operation. The server
remains authoritative on every rule: the client repeats the name shape,
the built-in reserved names, the identifier domain and the profile bounds
so a typo is caught in place.

The package owns no request, no router and no tenant state. A host that
renders the self-service page supplies the creation operation, the
hand-over that switches to the new organization, the destination, and
optionally the breadcrumb trail shown above the page title.

The form's field violations are the exported `OrganizationCreateViolation`
values; the server remains authoritative, so `nameTaken` and `nameRetired`
only come from an answer to the creation request.

| Violation | Meaning |
|---|---|
| `required` | A required field is blank. |
| `nameShape` | The name falls outside the slug rule. |
| `nameReserved` | The name is in the built-in reserved set or starts with `personal-`. |
| `nameTaken` | The name is already held by a live organization. |
| `nameRetired` | The name belonged to a deleted organization and cannot be used again. |
| `displayNameTooLong` | The display name exceeds 100 characters. |
| `descriptionTooLong` | The description exceeds 500 characters. |
| `emailShape` | The contact address is malformed. |
| `websiteShape` | The website is not an absolute http or https address. |
| `websiteTooLong` | The website exceeds 2048 bytes. |

```tsx
import {
  ORG_CREATE_UI_NAMESPACE,
  OrganizationCreatePage,
  orgCreateUiResources,
} from '@speed/org-create-ui'

registerNamespace(i18n, ORG_CREATE_UI_NAMESPACE, orgCreateUiResources)
```

The design rationale lives in `docs/design/modules/web/design-web.md` and
`docs/design/modules/tenant/design-tenant-selfcreate.md`; this package's
boundaries live in `AGENTS.md`.
