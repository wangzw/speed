# pkg/authn/serviceaccount

The service-account module `authn.serviceaccount`. This package currently declares
the module's surface only: no handler, store, migration, configuration or route
is present, and the running demo neither serves its routes nor reports its
feature until the module implementation completes the descriptor.

## What is declared

- `ModuleName = "authn.serviceaccount"`, also the configuration namespace and
  the static feature name `authn.serviceaccount`.
- `Module()` returns a descriptor carrying the platform and tenant
  `speedhttp.Spec` resources, the static feature `feature.Spec` and a `Prepare`
  that answers `StateEnabled`. It declares no `Requires`, `Provides`,
  configuration, settings, migrations or other callback; the implementation adds
  them. The package registers the descriptor on `core.ProcessRegistry` in
  `init`, as `authn.admin` does, so the merged contract carries its operations
  and service-account feature once the binary imports it.
- `operations.go` declares the eighteen management operations of both route
  groups, with the operation ids `authn.serviceaccount.accounts.*` and
  `authn.serviceaccount.tenant.accounts.*`. The request bodies and views in
  `views.go` and `operations.go` are named with the merged component prefix
  `AuthnServiceAccount`; both groups name the same body components, so their
  body schemas are identical.
- The fragments `openapi/serviceaccount.json` and
  `openapi/serviceaccount.tenants.json` are generated from the declarations.

## Boundaries

- The package declares the surface and nothing else. Handlers, route mounting,
  the `authn_service_secrets` table, migrations, settings and the reported
  feature belong to the module implementation.
- No package of this directory imports `pkg/tenant` or `pkg/authz`. The system
  tenant's identifier comes from `authn.SystemTenant`, and a tenant's name is
  resolved through the optional `authn.TenantNameResolver` seam.
- Views are built field by field; a new stored field does not reach a client by
  being there. The secret view never carries a secret value, and a secret's
  plaintext appears only in the issue answer.

## Running it

This directory is part of the `pkg` module:

```
go -C pkg test ./authn/serviceaccount/
```

Regenerate both fragments after changing the declarations:

```
UPDATE_FRAGMENTS=1 go -C pkg test ./authn/serviceaccount -run TestTheFragmentIsGeneratedFromTheDeclarations
```

`TestTheFragmentIsGeneratedFromTheDeclarations` holds the committed fragments to
what the declarations generate; `TestTheDescriptorDeclaresTheSurfaceWithoutProvidingAnything`
holds the descriptor's name, specs, feature and `Prepare`; and
`TestTheDeclaredOperationsCarryTheDesignedIDs` holds the operation ids.
