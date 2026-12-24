/**
 * Mode-neutral service-account operations: the platform members when no tenant
 * is given, the organization members bound to the tenant otherwise. The mode is
 * fixed for a mounted page.
 */

import type {
  MutateOptions,
  UseMutationResult,
  UseQueryResult,
} from '@tanstack/react-query'
import { useAdminOperations } from '../operations.js'
import type {
  AdminCreateServiceAccountInput,
  AdminCreateServiceSecretInput,
  AdminPatchServiceAccountInput,
  AdminRevokeServiceSecretInput,
  AdminServiceAccount,
  AdminServiceAccountPage,
  AdminServiceAccountQuery,
  AdminServiceAccountRef,
  AdminServiceSecret,
  AdminServiceSecretIssued,
  AdminSetServiceAccountStatusInput,
} from '../operations.js'
import { useOrganizationAdminOperations } from '../organization-operations.js'

/** The service-account members both modes expose under the platform names. */
export interface ServiceAccountOperations {
  readonly useServiceAccounts: (
    query: AdminServiceAccountQuery,
  ) => UseQueryResult<AdminServiceAccountPage, unknown>
  readonly useServiceAccount: (
    id: string | undefined,
  ) => UseQueryResult<AdminServiceAccount, unknown>
  readonly useCreateServiceAccount: () => UseMutationResult<
    AdminServiceAccount,
    unknown,
    AdminCreateServiceAccountInput
  >
  readonly usePatchServiceAccount: () => UseMutationResult<
    AdminServiceAccount,
    unknown,
    AdminPatchServiceAccountInput
  >
  readonly useSetServiceAccountStatus: () => UseMutationResult<
    AdminServiceAccount,
    unknown,
    AdminSetServiceAccountStatusInput
  >
  readonly useDeleteServiceAccount: () => UseMutationResult<
    void,
    unknown,
    AdminServiceAccountRef
  >
  readonly useServiceSecrets: (
    id: string | undefined,
  ) => UseQueryResult<readonly AdminServiceSecret[], unknown>
  readonly useCreateServiceSecret: () => UseMutationResult<
    AdminServiceSecretIssued,
    unknown,
    AdminCreateServiceSecretInput
  >
  readonly useRevokeServiceSecret: () => UseMutationResult<
    void,
    unknown,
    AdminRevokeServiceSecretInput
  >
}

/**
 * The tenant-bound form of a platform-shaped mutation: each call spreads the
 * input and adds the tenant, so callers keep the inputs without a tenant.
 */
function bindingTenant<TInput extends object, TResult>(
  mutation: UseMutationResult<
    TResult,
    unknown,
    TInput & { readonly tenant: string }
  >,
  tenant: string,
): UseMutationResult<TResult, unknown, TInput> {
  const bound = (input: TInput): TInput & { readonly tenant: string } => ({
    ...input,
    tenant,
  })
  const mutate = ((
    input: TInput,
    options?: MutateOptions<TResult, unknown, TInput, unknown>,
  ): void => {
    mutation.mutate(bound(input), options as never)
  }) as unknown as UseMutationResult<TResult, unknown, TInput>['mutate']
  const mutateAsync = ((
    input: TInput,
    options?: MutateOptions<TResult, unknown, TInput, unknown>,
  ): Promise<TResult> =>
    mutation.mutateAsync(bound(input), options as never)) as unknown as UseMutationResult<
    TResult,
    unknown,
    TInput
  >['mutateAsync']
  return { ...mutation, mutate, mutateAsync }
}

/** The service-account operations for the page's mode: platform or bound tenant. */
export function useServiceAccountOperations(
  tenant: string | undefined,
): ServiceAccountOperations {
  const platform = useAdminOperations()
  const organization = useOrganizationAdminOperations()
  if (tenant === undefined) {
    return {
      useServiceAccounts: platform.useServiceAccounts,
      useServiceAccount: platform.useServiceAccount,
      useCreateServiceAccount: platform.useCreateServiceAccount,
      usePatchServiceAccount: platform.usePatchServiceAccount,
      useSetServiceAccountStatus: platform.useSetServiceAccountStatus,
      useDeleteServiceAccount: platform.useDeleteServiceAccount,
      useServiceSecrets: platform.useServiceSecrets,
      useCreateServiceSecret: platform.useCreateServiceSecret,
      useRevokeServiceSecret: platform.useRevokeServiceSecret,
    }
  }
  return {
    useServiceAccounts: (query) =>
      organization.useTenantServiceAccounts(tenant, query),
    useServiceAccount: (id) => organization.useTenantServiceAccount(tenant, id),
    useCreateServiceAccount: () =>
      bindingTenant(organization.useTenantCreateServiceAccount(), tenant),
    usePatchServiceAccount: () =>
      bindingTenant(organization.useTenantPatchServiceAccount(), tenant),
    useSetServiceAccountStatus: () =>
      bindingTenant(organization.useTenantSetServiceAccountStatus(), tenant),
    useDeleteServiceAccount: () =>
      bindingTenant(organization.useTenantDeleteServiceAccount(), tenant),
    useServiceSecrets: (id) => organization.useTenantServiceSecrets(tenant, id),
    useCreateServiceSecret: () =>
      bindingTenant(organization.useTenantCreateServiceSecret(), tenant),
    useRevokeServiceSecret: () =>
      bindingTenant(organization.useTenantRevokeServiceSecret(), tenant),
  }
}
