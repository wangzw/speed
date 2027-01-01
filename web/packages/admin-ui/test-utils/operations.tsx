/**
 * A scripted operations bundle for the admin-ui suites: real react-query hooks
 * over an in-memory backend, so pages exercise genuine query states without an
 * HTTP transport. The backend is grouped by surface and every default settles.
 */

import {
  keepPreviousData,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { getAuthnAdminImpersonationsListQueryKey } from '@speed/api-sdk'
import type { AuditAdminRecordsExportParams } from '@speed/api-sdk'
import type {
  AdminAccount,
  AdminAccountBindingsQuery,
  AdminAccountFactor,
  AdminAccountPage,
  AdminAccountQuery,
  AdminAccountRef,
  AdminImpersonationRef,
  AdminAccountSession,
  AdminAddIdentifierInput,
  AdminAuditPage,
  AdminAuditRecord,
  AdminAuditRecordQuery,
  AdminAuditVocabulary,
  AdminBinding,
  AdminBindingRef,
  AdminClaimSsoDomainInput,
  AdminCreateAccountInput,
  AdminCreateSsoProviderInput,
  AdminCreateTenantInput,
  AdminDeleteTenantInput,
  AdminGrant,
  AdminPatchAccountInput,
  AdminResetPasswordInput,
  AdminRequestTenantOwnerInput,
  AdminCancelTenantOwnerTransferInput,
  AdminSetAccountStatusInput,
  AdminSetMFARequiredInput,
  AdminSetMemberSSOExemptInput,
  AdminSsoVerifyToken,
  AdminWriteMemberInput,
  AdminWriteSsoProviderInput,
  AdminGrantRef,
  AdminImpersonation,
  AdminImpersonationPage,
  AdminInvitationPage,
  AdminInvitationRef,
  AdminIssueInvitationInput,
  AdminIssuedInvitation,
  AdminMember,
  AdminMemberPage,
  AdminMemberRef,
  AdminOfferSmsTemplateInput,
  AdminOperations,
  AdminPermission,
  AdminRegisterSmsTemplateInput,
  AdminRemoveIdentifierInput,
  AdminRemoveSettingInput,
  AdminRevokeSessionInput,
  AdminRole,
  AdminRoleRef,
  AdminSetSettingInput,
  AdminSetSmsTemplateEnabledInput,
  AdminSetServiceAccountStatusInput,
  AdminSetTenantProfileInput,
  AdminSetTenantStatusInput,
  AdminSetting,
  AdminSmsTemplatePage,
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
  AdminSsoDomainRef,
  AdminSsoProvider,
  AdminSsoProviderRef,
  AdminSsoProviderQuery,
  AdminTenant,
  AdminTenantQuery,
  AdminWriteRoleInput,
} from '../src/operations.js'
import type {
  AdminTenantBinding,
  AdminTenantBindingRef,
  AdminTenantCreateServiceAccountInput,
  AdminTenantCreateServiceSecretInput,
  AdminTenantGrant,
  AdminTenantPatchServiceAccountInput,
  AdminTenantRevokeServiceSecretInput,
  AdminTenantServiceAccountRef,
  AdminTenantSetServiceAccountStatusInput,
  AdminTenantGrantRef,
  AdminTenantPermission,
  AdminTenantOwnerRequestInput,
  AdminTenantOwnerRequestRef,
  AdminTenantProfile,
  AdminTenantProfileWriteInput,
  AdminTenantRef,
  AdminTenantRemoveSettingInput,
  AdminTenantRole,
  AdminTenantRoleBindingPage,
  AdminTenantRoleBindingsQuery,
  AdminTenantRoleRef,
  AdminTenantSetSettingInput,
  AdminTenantTransfer,
  AdminTenantSettings,
  AdminTenantWriteRoleInput,
  OrganizationAdminOperations,
} from '../src/organization-operations.js'
import { keepPreviousPageWithinTenant } from '../src/internal/keep-previous-page.js'
import { useAdminUiTranslation } from '../src/internal/translation.js'
import { tenantQueryKey } from '@speed/auth-core'

/** The scripted backend the operations bundle calls, grouped by surface. */
export interface AdminBackend {
  listTenants: () => Promise<readonly AdminTenant[]>
  getTenant: (query: AdminTenantQuery) => Promise<AdminTenant>
  createTenant: (input: AdminCreateTenantInput) => Promise<AdminTenant>
  setTenantStatus: (input: AdminSetTenantStatusInput) => Promise<void>
  setTenantProfile: (input: AdminSetTenantProfileInput) => Promise<void>
  requestTenantOwner: (
    input: AdminRequestTenantOwnerInput,
  ) => Promise<AdminTenantTransfer>
  getPendingTenantOwner: (name: string) => Promise<AdminTenantTransfer | null>
  cancelTenantOwner: (
    input: AdminCancelTenantOwnerTransferInput,
  ) => Promise<void>
  deleteTenant: (input: AdminDeleteTenantInput) => Promise<void>
  /** `tenant` names the tenant layer read; undefined reads the global layer. */
  listSettings: (
    namespace: string | undefined,
    tenant?: string,
  ) => Promise<readonly AdminSetting[]>
  setSetting: (input: AdminSetSettingInput) => Promise<void>
  removeSetting: (input: AdminRemoveSettingInput) => Promise<void>
  listRecords: (
    params?: Parameters<AdminOperations['useAuditRecords']>[0],
  ) => Promise<AdminAuditPage>
  getRecord: (query: AdminAuditRecordQuery) => Promise<AdminAuditRecord>
  exportRecords: (params?: AuditAdminRecordsExportParams) => Promise<Blob>
  getVocabulary: () => Promise<AdminAuditVocabulary>

  listPermissions: () => Promise<readonly AdminPermission[]>
  listRoles: (tenant: string) => Promise<readonly AdminRole[]>
  writeRole: (input: AdminWriteRoleInput) => Promise<void>
  removeRole: (input: AdminRoleRef) => Promise<void>
  listGrants: (tenant: string, role: string) => Promise<readonly AdminGrant[]>
  grantPermission: (input: AdminGrantRef) => Promise<void>
  revokePermission: (input: AdminGrantRef) => Promise<void>
  listBindings: (tenant: string) => Promise<readonly AdminBinding[]>
  listAccountBindings: (
    query: AdminAccountBindingsQuery,
  ) => Promise<readonly AdminBinding[]>
  bindRole: (input: AdminBindingRef) => Promise<void>
  unbindRole: (input: AdminBindingRef) => Promise<void>

  listAccounts: (
    params?: Parameters<AdminOperations['useAccounts']>[0],
  ) => Promise<AdminAccountPage>
  getAccount: (query: AdminAccountQuery) => Promise<AdminAccount>
  listAccountFactors: (query: AdminAccountQuery) => Promise<readonly AdminAccountFactor[]>
  listAccountSessions: (query: AdminAccountQuery) => Promise<readonly AdminAccountSession[]>
  deleteAccount: (input: AdminAccountRef) => Promise<void>
  removeIdentifier: (input: AdminRemoveIdentifierInput) => Promise<void>
  resetMFA: (input: AdminAccountRef) => Promise<void>
  revokeAccountSessions: (input: AdminAccountRef) => Promise<void>
  revokeSession: (input: AdminRevokeSessionInput) => Promise<void>
  createAccount: (input: AdminCreateAccountInput) => Promise<AdminAccount>
  patchAccount: (input: AdminPatchAccountInput) => Promise<AdminAccount>
  setAccountStatus: (input: AdminSetAccountStatusInput) => Promise<AdminAccount>
  setMFARequired: (input: AdminSetMFARequiredInput) => Promise<void>
  resetPassword: (input: AdminResetPasswordInput) => Promise<void>
  addIdentifier: (input: AdminAddIdentifierInput) => Promise<void>
  listServiceAccounts: (
    query: AdminServiceAccountQuery,
  ) => Promise<AdminServiceAccountPage>
  getServiceAccount: (id: string) => Promise<AdminServiceAccount>
  createServiceAccount: (
    input: AdminCreateServiceAccountInput,
  ) => Promise<AdminServiceAccount>
  patchServiceAccount: (
    input: AdminPatchServiceAccountInput,
  ) => Promise<AdminServiceAccount>
  setServiceAccountStatus: (
    input: AdminSetServiceAccountStatusInput,
  ) => Promise<AdminServiceAccount>
  deleteServiceAccount: (input: AdminServiceAccountRef) => Promise<void>
  listServiceSecrets: (id: string) => Promise<readonly AdminServiceSecret[]>
  createServiceSecret: (
    input: AdminCreateServiceSecretInput,
  ) => Promise<AdminServiceSecretIssued>
  revokeServiceSecret: (input: AdminRevokeServiceSecretInput) => Promise<void>

  listTenantServiceAccounts: (
    tenant: string,
    query: AdminServiceAccountQuery,
  ) => Promise<AdminServiceAccountPage>
  getTenantServiceAccount: (
    tenant: string,
    id: string,
  ) => Promise<AdminServiceAccount>
  createTenantServiceAccount: (
    input: AdminTenantCreateServiceAccountInput,
  ) => Promise<AdminServiceAccount>
  patchTenantServiceAccount: (
    input: AdminTenantPatchServiceAccountInput,
  ) => Promise<AdminServiceAccount>
  setTenantServiceAccountStatus: (
    input: AdminTenantSetServiceAccountStatusInput,
  ) => Promise<AdminServiceAccount>
  deleteTenantServiceAccount: (
    input: AdminTenantServiceAccountRef,
  ) => Promise<void>
  listTenantServiceSecrets: (
    tenant: string,
    id: string,
  ) => Promise<readonly AdminServiceSecret[]>
  createTenantServiceSecret: (
    input: AdminTenantCreateServiceSecretInput,
  ) => Promise<AdminServiceSecretIssued>
  revokeTenantServiceSecret: (
    input: AdminTenantRevokeServiceSecretInput,
  ) => Promise<void>

  /**
   * A test may answer with the server's page envelope (to exercise the cursor) or
   * with bare rows; the hook normalizes both.
   */
  listImpersonations: (
    params: Parameters<AdminOperations['useImpersonations']>[0],
  ) => Promise<AdminImpersonationPage | readonly AdminImpersonation[]>
  revokeImpersonation: (input: AdminImpersonationRef) => Promise<void>

  // The invitation read forwards the same page parameters production's bundle does.
  listInvitations: (
    tenant: string,
    params?: Parameters<AdminOperations['useInvitations']>[1],
  ) => Promise<AdminInvitationPage>
  issueInvitation: (
    input: AdminIssueInvitationInput,
  ) => Promise<AdminIssuedInvitation>
  revokeInvitation: (input: AdminInvitationRef) => Promise<void>
  resendInvitation: (
    input: AdminInvitationRef,
  ) => Promise<AdminIssuedInvitation>
  /**
   * A test may answer with the server's page envelope (to exercise the cursor) or
   * with bare rows; the hook normalizes both.
   */
  listMembers: (
    tenant: string,
    params?: Parameters<AdminOperations['useMembers']>[1],
  ) => Promise<AdminMemberPage | readonly AdminMember[]>
  removeMember: (input: AdminMemberRef) => Promise<void>
  writeMember: (input: AdminWriteMemberInput) => Promise<void>
  setMemberSsoExempt: (input: AdminSetMemberSSOExemptInput) => Promise<void>

  listSsoProviders: (tenant: string) => Promise<readonly AdminSsoProvider[]>
  getSsoProvider: (query: AdminSsoProviderQuery) => Promise<AdminSsoProvider>
  deleteSsoProvider: (input: AdminSsoProviderRef) => Promise<void>
  removeSsoDomain: (input: AdminSsoDomainRef) => Promise<void>
  verifySsoDomain: (input: AdminSsoDomainRef) => Promise<void>
  refreshSsoMetadata: (input: AdminSsoProviderRef) => Promise<void>
  reverifySsoDomains: (input: AdminSsoProviderRef) => Promise<void>
  createSsoProvider: (input: AdminCreateSsoProviderInput) => Promise<AdminSsoProvider>
  updateSsoProvider: (input: AdminWriteSsoProviderInput) => Promise<AdminSsoProvider>
  claimSsoDomain: (input: AdminClaimSsoDomainInput) => Promise<AdminSsoVerifyToken>

  getTenantProfile: (tenant: string) => Promise<AdminTenantProfile>
  updateTenantProfile: (input: AdminTenantProfileWriteInput) => Promise<void>
  requestOrganizationOwner: (
    input: AdminTenantOwnerRequestInput,
  ) => Promise<AdminTenantTransfer>
  getPendingOrganizationOwner: (
    tenant: string,
  ) => Promise<AdminTenantTransfer | null>
  cancelOrganizationOwner: (
    input: AdminTenantOwnerRequestRef,
  ) => Promise<void>
  deleteOrganization: (input: AdminTenantRef) => Promise<void>
  listTenantSettings: (tenant: string) => Promise<AdminTenantSettings>
  writeTenantSetting: (input: AdminTenantSetSettingInput) => Promise<void>
  removeTenantSetting: (input: AdminTenantRemoveSettingInput) => Promise<void>
  listTenantRoles: (tenant: string) => Promise<readonly AdminTenantRole[]>
  writeTenantRole: (input: AdminTenantWriteRoleInput) => Promise<void>
  removeTenantRole: (input: AdminTenantRoleRef) => Promise<void>
  listTenantPermissions: (
    tenant: string,
  ) => Promise<readonly AdminTenantPermission[]>
  listTenantGrants: (
    tenant: string,
    role: string,
  ) => Promise<readonly AdminTenantGrant[]>
  listTenantRoleBindings: (
    tenant: string,
    role: string,
    params?: AdminTenantRoleBindingsQuery,
  ) => Promise<AdminTenantRoleBindingPage>
  grantTenantPermission: (input: AdminTenantGrantRef) => Promise<void>
  revokeTenantPermission: (input: AdminTenantGrantRef) => Promise<void>
  listTenantBindings: (tenant: string) => Promise<readonly AdminTenantBinding[]>
  listTenantAccountBindings: (
    tenant: string,
    account: string,
  ) => Promise<readonly AdminTenantBinding[]>
  bindTenantRole: (input: AdminTenantBindingRef) => Promise<void>
  unbindTenantRole: (input: AdminTenantBindingRef) => Promise<void>

  listSmsTemplates: () => Promise<AdminSmsTemplatePage>
  registerSmsTemplate: (input: AdminRegisterSmsTemplateInput) => Promise<void>
  offerSmsTemplate: (input: AdminOfferSmsTemplateInput) => Promise<void>
  setSmsTemplateEnabled: (input: AdminSetSmsTemplateEnabledInput) => Promise<void>
  removeSmsTemplate: (name: string) => Promise<void>
}

function defaultAuditVocabulary(): AdminAuditVocabulary {
  return {
    actions: [],
    outcomes: [
      { name: 'denied', title: '', kind: 'failure', aliases: [] },
      { name: 'failed', title: '', kind: 'failure', aliases: ['failure'] },
      { name: 'refused', title: '', kind: 'failure', aliases: [] },
      { name: 'success', title: '', kind: 'success', aliases: ['ok'] },
      { name: 'throttled', title: '', kind: 'failure', aliases: [] },
    ],
  }
}

/**
 * A working in-memory backend with the named behaviour overridden per test;
 * everything defaults to a settled successful answer.
 */
export function makeAdminBackend(
  overrides: Partial<AdminBackend> = {},
): AdminBackend {
  const emptyPage = <T,>(): { entries: T[]; next: string } => ({
    entries: [],
    next: '',
  })
  const serviceAccountsByScope = new Map<string, AdminServiceAccount[]>()
  const serviceSecretsById = new Map<string, AdminServiceSecret[]>()
  let accountSequence = 0
  let secretSequence = 0
  const pageOf = (
    rows: readonly AdminServiceAccount[],
    query: AdminServiceAccountQuery,
  ): AdminServiceAccount[] => {
    let start = 0
    if (query.after !== undefined && query.after !== '') {
      const index = rows.findIndex((row) => row.id === query.after)
      start = index === -1 ? rows.length : index + 1
    }
    const limit =
      query.limit === undefined || query.limit <= 0 ? 100 : query.limit
    return rows.slice(start, start + limit)
  }
  const accountsFor = (scope: string): AdminServiceAccount[] => {
    const existing = serviceAccountsByScope.get(scope)
    if (existing !== undefined) {
      return existing
    }
    const created: AdminServiceAccount[] = []
    serviceAccountsByScope.set(scope, created)
    return created
  }
  const findAccount = (scope: string, id: string): AdminServiceAccount => {
    const found = accountsFor(scope).find((account) => account.id === id)
    if (found === undefined) {
      throw { status: 404, code: 'client.http.404' }
    }
    return found
  }
  const createAccount = (
    scope: string,
    input: AdminCreateServiceAccountInput,
  ): AdminServiceAccount => {
    accountSequence += 1
    const created = serviceAccountFixture({
      id: `sa-${accountSequence}`,
      tenant: scope === 'system' ? 'system' : scope,
      display_name: input.display_name,
    })
    accountsFor(scope).push(created)
    return created
  }
  const patchAccount = (
    scope: string,
    input: AdminPatchServiceAccountInput,
  ): AdminServiceAccount => {
    const account = findAccount(scope, input.id)
    const updated = { ...account, display_name: input.display_name }
    const list = accountsFor(scope)
    list[list.indexOf(account)] = updated
    return updated
  }
  const setAccountStatus = (
    scope: string,
    input: AdminSetServiceAccountStatusInput,
  ): AdminServiceAccount => {
    const account = findAccount(scope, input.id)
    const updated = { ...account, status: input.status }
    const list = accountsFor(scope)
    list[list.indexOf(account)] = updated
    return updated
  }
  const deleteAccount = (scope: string, input: AdminServiceAccountRef): void => {
    const account = findAccount(scope, input.id)
    const list = accountsFor(scope)
    list.splice(list.indexOf(account), 1)
    serviceSecretsById.delete(input.id)
  }
  const createSecret = (
    input: AdminCreateServiceSecretInput,
  ): AdminServiceSecretIssued => {
    secretSequence += 1
    const created = serviceSecretFixture({
      id: `secret-${secretSequence}`,
      label: input.label ?? '',
      expires_at: input.expires_at ?? null,
    })
    const list = serviceSecretsById.get(input.id) ?? []
    serviceSecretsById.set(input.id, [
      ...list,
      {
        id: created.id,
        label: created.label,
        ...(created.issued_by_name === undefined
          ? {}
          : { issued_by_name: created.issued_by_name }),
        ...(created.issued_by_username === undefined
          ? {}
          : { issued_by_username: created.issued_by_username }),
        created_at: created.created_at,
        expires_at: created.expires_at,
        last_used_at: created.last_used_at,
        status: created.status,
      },
    ])
    return created
  }
  const revokeSecret = (input: AdminRevokeServiceSecretInput): void => {
    const list = serviceSecretsById.get(input.id) ?? []
    serviceSecretsById.set(
      input.id,
      list.map((row) =>
        row.id === input.secret ? { ...row, status: 'revoked' } : row,
      ),
    )
  }
  return {
    listTenants: () => Promise.resolve([]),
    getTenant: () => Promise.resolve(tenantFixture()),
    createTenant: (input) =>
      Promise.resolve(
        tenantFixture({
          name: input.name,
          display_name: input.displayName,
          description: input.description,
          contact_email: input.contactEmail,
          website: input.website,
          status: 'active',
        }),
      ),
    setTenantStatus: () => Promise.resolve(),
    setTenantProfile: () => Promise.resolve(),
    requestTenantOwner: () => Promise.resolve(transferFixture()),
    getPendingTenantOwner: () => Promise.resolve(null),
    cancelTenantOwner: () => Promise.resolve(),
    deleteTenant: () => Promise.resolve(),
    listSettings: () => Promise.resolve([]),
    setSetting: () => Promise.resolve(),
    removeSetting: () => Promise.resolve(),
    listRecords: () => Promise.resolve(emptyPage<AdminAuditRecord>()),
    getRecord: () => Promise.resolve(recordFixture()),
    exportRecords: () => Promise.resolve(new Blob([])),
    getVocabulary: () => Promise.resolve(defaultAuditVocabulary()),

    listPermissions: () => Promise.resolve([]),
    listRoles: () => Promise.resolve([]),
    writeRole: () => Promise.resolve(),
    removeRole: () => Promise.resolve(),
    listGrants: () => Promise.resolve([]),
    grantPermission: () => Promise.resolve(),
    revokePermission: () => Promise.resolve(),
    listBindings: () => Promise.resolve([]),
    listAccountBindings: () => Promise.resolve([]),
    bindRole: () => Promise.resolve(),
    unbindRole: () => Promise.resolve(),

    listAccounts: () => Promise.resolve({ accounts: [], next_cursor: '' }),
    getAccount: () => Promise.resolve(accountFixture()),
    listAccountFactors: () => Promise.resolve([]),
    listAccountSessions: () => Promise.resolve([]),
    deleteAccount: () => Promise.resolve(),
    removeIdentifier: () => Promise.resolve(),
    resetMFA: () => Promise.resolve(),
    revokeAccountSessions: () => Promise.resolve(),
    revokeSession: () => Promise.resolve(),
    createAccount: () => Promise.resolve(accountFixture()),
    patchAccount: () => Promise.resolve(accountFixture()),
    setAccountStatus: () => Promise.resolve(accountFixture()),
    setMFARequired: () => Promise.resolve(),
    resetPassword: () => Promise.resolve(),
    addIdentifier: () => Promise.resolve(),
    listServiceAccounts: (query) =>
      Promise.resolve({
        entries: pageOf(accountsFor('system'), query),
        next_cursor: '',
      }),
    getServiceAccount: async (id) => findAccount('system', id),
    createServiceAccount: async (input) =>
      createAccount('system', input),
    patchServiceAccount: async (input) =>
      patchAccount('system', input),
    setServiceAccountStatus: async (input) =>
      setAccountStatus('system', input),
    deleteServiceAccount: async (input) => deleteAccount('system', input),
    listServiceSecrets: (id) =>
      Promise.resolve([...(serviceSecretsById.get(id) ?? [])]),
    createServiceSecret: async (input) => createSecret(input),
    revokeServiceSecret: async (input) => revokeSecret(input),

    listTenantServiceAccounts: (tenant, query) =>
      Promise.resolve({
        entries: pageOf(accountsFor(tenant), query),
        next_cursor: '',
      }),
    getTenantServiceAccount: async (tenant, id) =>
      findAccount(tenant, id),
    createTenantServiceAccount: async (input) =>
      createAccount(input.tenant, input),
    patchTenantServiceAccount: async (input) =>
      patchAccount(input.tenant, input),
    setTenantServiceAccountStatus: async (input) =>
      setAccountStatus(input.tenant, input),
    deleteTenantServiceAccount: async (input) =>
      deleteAccount(input.tenant, input),
    listTenantServiceSecrets: (tenant, id) =>
      Promise.resolve(
        tenant === '' ? [] : [...(serviceSecretsById.get(id) ?? [])],
      ),
    createTenantServiceSecret: async (input) => createSecret(input),
    revokeTenantServiceSecret: async (input) => revokeSecret(input),

    listImpersonations: () => Promise.resolve([]),
    revokeImpersonation: () => Promise.resolve(),

    listInvitations: () => Promise.resolve({ invitations: [], next_cursor: '' }),
    issueInvitation: () => Promise.resolve(issuedInvitationFixture()),
    revokeInvitation: () => Promise.resolve(),
    resendInvitation: () => Promise.resolve(issuedInvitationFixture()),
    listMembers: () => Promise.resolve({ members: [], next_cursor: '' }),
    removeMember: () => Promise.resolve(),
    writeMember: () => Promise.resolve(),
    setMemberSsoExempt: () => Promise.resolve(),

    listSsoProviders: () => Promise.resolve([]),
    getSsoProvider: () => Promise.resolve(providerFixture()),
    deleteSsoProvider: () => Promise.resolve(),
    removeSsoDomain: () => Promise.resolve(),
    verifySsoDomain: () => Promise.resolve(),
    refreshSsoMetadata: () => Promise.resolve(),
    reverifySsoDomains: () => Promise.resolve(),
    createSsoProvider: () => Promise.resolve(providerFixture()),
    updateSsoProvider: () => Promise.resolve(providerFixture()),
    claimSsoDomain: () => Promise.resolve({ verify_token: 'token' }),

    getTenantProfile: () => Promise.resolve(profileFixture()),
    updateTenantProfile: () => Promise.resolve(),
    requestOrganizationOwner: () => Promise.resolve(transferFixture()),
    getPendingOrganizationOwner: () => Promise.resolve(null),
    cancelOrganizationOwner: () => Promise.resolve(),
    deleteOrganization: () => Promise.resolve(),
    listTenantSettings: () =>
      Promise.resolve({
        settings: [],
        writable: true,
        read_only_reason: '',
      }),
    writeTenantSetting: () => Promise.resolve(),
    removeTenantSetting: () => Promise.resolve(),
    listTenantRoles: () => Promise.resolve([]),
    writeTenantRole: () => Promise.resolve(),
    removeTenantRole: () => Promise.resolve(),
    listTenantPermissions: () => Promise.resolve([]),
    listTenantGrants: () => Promise.resolve([]),
    listTenantRoleBindings: () =>
      Promise.resolve({ bindings: [], next_cursor: '' }),
    grantTenantPermission: () => Promise.resolve(),
    revokeTenantPermission: () => Promise.resolve(),
    listTenantBindings: () => Promise.resolve([]),
    listTenantAccountBindings: () => Promise.resolve([]),
    bindTenantRole: () => Promise.resolve(),
    unbindTenantRole: () => Promise.resolve(),

    listSmsTemplates: () => Promise.resolve({ templates: [], next_cursor: '' }),
    registerSmsTemplate: () => Promise.resolve(),
    offerSmsTemplate: () => Promise.resolve(),
    setSmsTemplateEnabled: () => Promise.resolve(),
    removeSmsTemplate: () => Promise.resolve(),
    ...overrides,
  }
}

/** A minimal account row for the default detail read. */
export function accountFixture(
  overrides: Partial<AdminAccount> = {},
): AdminAccount {
  return {
    id: 'acc-1',
    kind: 'user',
    status: 'active',
    tenant: '',
    display_name: 'Operator',
    mfa_required: false,
    protected: false,
    password_set: true,
    identifiers: [],
    created_at: '2026-10-15T12:00:00Z',
    ...overrides,
  }
}

/** A minimal service account row. */
export function serviceAccountFixture(
  overrides: Partial<AdminServiceAccount> = {},
): AdminServiceAccount {
  return {
    id: 'sa-1',
    tenant: 'system',
    display_name: 'Build agent',
    status: 'active',
    created_at: '2026-10-15T12:00:00Z',
    ...overrides,
  }
}

/** A minimal service secret row, including the one-time value when issued. */
export function serviceSecretFixture(
  overrides: Partial<AdminServiceSecretIssued> = {},
): AdminServiceSecretIssued {
  return {
    id: 'secret-1',
    label: 'ci',
    issued_by_name: 'Operator',
    issued_by_username: 'operator',
    created_at: '2026-10-15T12:00:00Z',
    expires_at: null,
    last_used_at: null,
    status: 'active',
    secret: 'one-time-secret-value',
    ...overrides,
  }
}

/** A minimal tenant row for the default detail read. */
export function tenantFixture(
  overrides: Partial<AdminTenant> = {},
): AdminTenant {
  return {
    name: 'acme',
    display_name: 'Acme',
    kind: 'business',
    system: false,
    owner_account: 'acc-1',
    owner_display_name: '',
    owner_username: '',
    status: 'active',
    contact_email: '',
    created_at: '2026-10-15T12:00:00Z',
    description: '',
    website: '',
    ...overrides,
  }
}

/** A minimal tenant organization profile for the default profile read. */
export function profileFixture(
  overrides: Partial<AdminTenantProfile> = {},
): AdminTenantProfile {
  return {
    name: 'acme',
    kind: 'business',
    display_name: '',
    description: '',
    contact_email: '',
    website: '',
    owner_account: 'acc-1',
    owner_display_name: '',
    owner_username: '',
    status: 'active',
    created_at: '2026-10-15T12:00:00Z',
    ...overrides,
  }
}

/** A pending owner-transfer request for the default ownership reads. */
export function transferFixture(
  overrides: Partial<AdminTenantTransfer> = {},
): AdminTenantTransfer {
  return {
    id: 'transfer-1',
    target_display_name: 'Bob Stone',
    target_username: 'bob',
    requested_at: '2026-10-20T08:30:00Z',
    expires_at: '2026-10-27T08:30:00Z',
    status: 'pending',
    ...overrides,
  }
}

/** A minimal audit record for the default detail read. */
export function recordFixture(
  overrides: Partial<AdminAuditRecord> = {},
): AdminAuditRecord {
  return {
    id: 'rec-1',
    tenant: 'acme',
    occurred_at: '2026-10-15T12:00:00Z',
    actor: 'acc-1',
    actor_kind: '',
    source: 'console',
    action: 'tenant.read',
    object: 'acme',
    outcome: 'allowed',
    purpose: 'administration',
    detail: {},
    ...overrides,
  }
}

/** A minimal SSO provider row for the default detail read. */
export function providerFixture(
  overrides: Partial<AdminSsoProvider> = {},
): AdminSsoProvider {
  return {
    id: 'idp-1',
    tenant: 'acme',
    protocol: 'oidc',
    name: 'Acme IdP',
    enabled: true,
    provisioning: '',
    username_strategy: '',
    username_claim: '',
    trust_idp_mfa: false,
    allow_idp_initiated: false,
    allow_sha1: false,
    merge_existing: false,
    version: 1,
    domains: [],
    ...overrides,
  }
}

/**
 * The issued invitation: the pending row plus the one-time token. A `sent`
 * delivery carries no token.
 */
export function issuedInvitationFixture(
  overrides: Partial<AdminIssuedInvitation> = {},
): AdminIssuedInvitation {
  const fixture: AdminIssuedInvitation = {
    invitation: {
      id: 'inv-1',
      tenant: 'acme',
      email: 'ada@example.com',
      status: 'pending',
      state: 'pending',
      invited_by: 'staff-1',
      invited_by_name: 'Operator',
      invited_by_username: 'operator',
      expires_at: '2099-01-01T00:00:00Z',
      accepted_at: null,
      created_at: '2026-10-15T12:00:00Z',
      revoked_at: null,
      last_sent_at: '2026-10-15T12:00:00Z',
      send_count: 1,
    },
    token: 'spd_inv_test_token',
    email_delivery: 'not_configured',
    ...overrides,
  }
  // Unless the case names a token, a `sent` answer carries none.
  if (fixture.email_delivery === 'sent' && !('token' in overrides)) {
    const sent: AdminIssuedInvitation = { ...fixture }
    delete sent.token
    return sent
  }
  return fixture
}

const TENANTS_KEY = ['console-test', 'tenants'] as const
function tenantKey(id: string) {
  return ['console-test', 'tenant', id] as const
}
const AUDIT_KEY = ['console-test', 'audit'] as const
const AUDIT_VOCABULARY_KEY = ['console-test', 'audit-vocabulary'] as const
function auditRecordKey(id: string) {
  return ['console-test', 'audit-record', id] as const
}
function settingsKey(namespace: string | undefined, tenant: string | undefined) {
  return ['console-test', 'settings', tenant ?? null, namespace ?? null] as const
}
const PERMISSIONS_KEY = ['console-test', 'permissions'] as const
function rolesKey(tenant: string) {
  return ['console-test', 'roles', tenant] as const
}
function grantsKey(tenant: string, role: string) {
  return ['console-test', 'grants', tenant, role] as const
}
function bindingsKey(tenant: string) {
  return ['console-test', 'bindings', tenant] as const
}
function accountBindingsKey(tenant: string, account: string) {
  return ['console-test', 'bindings-of', tenant, account] as const
}
const ACCOUNTS_KEY = ['console-test', 'accounts'] as const
function accountKey(id: string) {
  return ['console-test', 'account', id] as const
}
function factorsKey(id: string) {
  return ['console-test', 'factors', id] as const
}
function sessionsKey(id: string) {
  return ['console-test', 'sessions', id] as const
}
function invitationsKey(tenant: string) {
  return ['console-test', 'invitations', tenant] as const
}
function membersKey(tenant: string) {
  return ['console-test', 'members', tenant] as const
}
function ssoProvidersKey(tenant: string) {
  return ['console-test', 'sso-providers', tenant] as const
}
function ssoProviderKey(id: string) {
  return ['console-test', 'sso-provider', id] as const
}
const SMS_TEMPLATES_KEY = ['console-test', 'sms-templates'] as const

function tenantSettingsKey(tenant: string) {
  return tenantQueryKey(tenant, 'console-test', 'tenant-settings')
}
function tenantProfileKey(tenant: string) {
  return tenantQueryKey(tenant, 'console-test', 'tenant-profile')
}
function tenantRolesKey(tenant: string) {
  return tenantQueryKey(tenant, 'console-test', 'tenant-roles')
}
function tenantPermissionsKey(tenant: string) {
  return tenantQueryKey(tenant, 'console-test', 'tenant-permissions')
}
function tenantGrantsKey(tenant: string, role: string) {
  return tenantQueryKey(tenant, 'console-test', 'tenant-grants', role)
}
function tenantEveryRoleBindingsKey(tenant: string) {
  return tenantQueryKey(tenant, 'console-test', 'tenant-role-bindings')
}
function tenantRoleBindingsKey(tenant: string, role: string) {
  return tenantQueryKey(tenant, 'console-test', 'tenant-role-bindings', role)
}
function tenantBindingsKey(tenant: string) {
  return tenantQueryKey(tenant, 'console-test', 'tenant-bindings')
}
function tenantAccountBindingsKey(tenant: string, account: string) {
  return tenantQueryKey(tenant, 'console-test', 'tenant-bindings', account)
}

const SERVICE_ACCOUNTS_KEY = ['console-test', 'service-accounts'] as const
function serviceAccountKey(id: string) {
  return ['console-test', 'service-account', id] as const
}
function serviceSecretsKey(id: string) {
  return ['console-test', 'service-account-secrets', id] as const
}
function tenantServiceAccountsKey(tenant: string) {
  return tenantQueryKey(tenant, 'console-test', 'service-accounts')
}
function tenantServiceAccountKey(tenant: string, id: string) {
  return tenantQueryKey(tenant, 'console-test', 'service-account', id)
}
function tenantServiceSecretsKey(tenant: string, id: string) {
  return tenantQueryKey(tenant, 'console-test', 'service-account-secrets', id)
}

/** Builds an AdminOperations over the backend; keep the result stable across renders. */
export function createAdminOperations(
  backend: AdminBackend,
): AdminOperations & OrganizationAdminOperations {
  return {
    useTenants: () =>
      useQuery({ queryKey: TENANTS_KEY, queryFn: () => backend.listTenants() }),
    useTenant: (query: AdminTenantQuery) =>
      useQuery({
        queryKey: tenantKey(query.name ?? ''),
        queryFn: () => backend.getTenant(query),
        enabled: query.name !== undefined && query.name !== '',
      }),
    useCreateTenant: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminCreateTenantInput) =>
          backend.createTenant(input),
        onSuccess: () => {
          void client.invalidateQueries({ queryKey: TENANTS_KEY })
        },
      })
    },
    useSetTenantStatus: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminSetTenantStatusInput) =>
          backend.setTenantStatus(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: TENANTS_KEY })
          void client.invalidateQueries({ queryKey: tenantKey(input.name) })
        },
      })
    },
    useSetTenantProfile: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminSetTenantProfileInput) =>
          backend.setTenantProfile(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: TENANTS_KEY })
          void client.invalidateQueries({ queryKey: tenantKey(input.name) })
        },
      })
    },
    usePendingTenantOwner: (name, enabled = true) =>
      useQuery({
        queryKey: ['console-test', 'pending-owner-transfer', name ?? ''],
        queryFn: () => backend.getPendingTenantOwner(name ?? ''),
        enabled: name !== undefined && name !== '' && enabled,
      }),
    useRequestTenantOwner: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminRequestTenantOwnerInput) =>
          backend.requestTenantOwner(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: ['console-test', 'pending-owner-transfer', input.name],
          })
        },
      })
    },
    useCancelTenantOwner: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminCancelTenantOwnerTransferInput) =>
          backend.cancelTenantOwner(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: ['console-test', 'pending-owner-transfer', input.name],
          })
        },
      })
    },
    useDeleteTenant: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminDeleteTenantInput) =>
          backend.deleteTenant(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: TENANTS_KEY })
          void client.invalidateQueries({ queryKey: tenantKey(input.name) })
        },
      })
    },
    useSettings: (namespace: string | undefined, tenant?: string) =>
      useQuery({
        queryKey: settingsKey(namespace, tenant),
        queryFn: () => backend.listSettings(namespace, tenant),
        enabled: tenant !== '',
      }),
    useSetSetting: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminSetSettingInput) => backend.setSetting(input),
        onSuccess: () => {
          void client.invalidateQueries({ queryKey: ['console-test', 'settings'] })
        },
      })
    },
    useRemoveSetting: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminRemoveSettingInput) =>
          backend.removeSetting(input),
        onSuccess: () => {
          void client.invalidateQueries({ queryKey: ['console-test', 'settings'] })
        },
      })
    },
    useAuditRecords: (params, options) =>
      useQuery({
        queryKey: [...AUDIT_KEY, params ?? null],
        queryFn: () => backend.listRecords(params),
        placeholderData:
          options?.keepPrevious === true ? keepPreviousData : undefined,
        refetchOnWindowFocus: options?.refetchOnWindowFocus,
        refetchOnReconnect: options?.refetchOnReconnect,
      }),
    useAuditRecord: (query: AdminAuditRecordQuery) =>
      useQuery({
        queryKey: auditRecordKey(query.id ?? ''),
        queryFn: () => backend.getRecord(query),
        enabled: query.id !== undefined && query.id !== '',
      }),
    exportAuditRecords: (params) => backend.exportRecords(params),
    useAuditVocabulary: () => {
      const { i18n } = useAdminUiTranslation()
      return useQuery({
        queryKey: [...AUDIT_VOCABULARY_KEY, i18n.language],
        queryFn: () => backend.getVocabulary(),
        placeholderData: keepPreviousData,
      })
    },

    usePermissions: () =>
      useQuery({
        queryKey: PERMISSIONS_KEY,
        queryFn: () => backend.listPermissions(),
      }),
    useRoles: (tenant: string) =>
      useQuery({
        queryKey: rolesKey(tenant),
        queryFn: () => backend.listRoles(tenant),
        enabled: tenant !== '',
      }),
    useWriteRole: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminWriteRoleInput) => backend.writeRole(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: rolesKey(input.tenant) })
        },
      })
    },
    useRemoveRole: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminRoleRef) => backend.removeRole(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: rolesKey(input.tenant) })
          void client.invalidateQueries({ queryKey: bindingsKey(input.tenant) })
          void client.invalidateQueries({
            queryKey: grantsKey(input.tenant, input.role),
          })
        },
      })
    },
    useGrants: (tenant: string, role: string | undefined) =>
      useQuery({
        queryKey: grantsKey(tenant, role ?? ''),
        queryFn: () => backend.listGrants(tenant, role ?? ''),
        enabled: role !== undefined && role !== '',
      }),
    useGrantPermission: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminGrantRef) => backend.grantPermission(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: grantsKey(input.tenant, input.role),
          })
        },
      })
    },
    useRevokePermission: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminGrantRef) => backend.revokePermission(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: grantsKey(input.tenant, input.role),
          })
        },
      })
    },
    useBindings: (tenant: string) =>
      useQuery({
        queryKey: bindingsKey(tenant),
        queryFn: () => backend.listBindings(tenant),
        enabled: tenant !== '',
      }),
    useAccountBindings: (query: AdminAccountBindingsQuery) =>
      useQuery({
        queryKey: accountBindingsKey(query.tenant, query.account ?? ''),
        queryFn: () => backend.listAccountBindings(query),
        enabled: query.account !== undefined && query.account !== '',
      }),
    useBindRole: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminBindingRef) => backend.bindRole(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: bindingsKey(input.tenant) })
          void client.invalidateQueries({
            queryKey: accountBindingsKey(input.tenant, input.account),
          })
        },
      })
    },
    useUnbindRole: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminBindingRef) => backend.unbindRole(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: bindingsKey(input.tenant) })
          void client.invalidateQueries({
            queryKey: accountBindingsKey(input.tenant, input.account),
          })
        },
      })
    },

    useAccounts: (params, options) =>
      useQuery({
        queryKey: [...ACCOUNTS_KEY, params ?? null],
        queryFn: () => backend.listAccounts(params),
        enabled: options?.enabled ?? true,
      }),
    useAccount: (query: AdminAccountQuery) =>
      useQuery({
        queryKey: accountKey(query.id ?? ''),
        queryFn: () => backend.getAccount(query),
        enabled: query.id !== undefined && query.id !== '',
      }),
    useAccountFactors: (query: AdminAccountQuery) =>
      useQuery({
        queryKey: factorsKey(query.id ?? ''),
        queryFn: () => backend.listAccountFactors(query),
        enabled: query.id !== undefined && query.id !== '',
      }),
    useAccountSessions: (query: AdminAccountQuery) =>
      useQuery({
        queryKey: sessionsKey(query.id ?? ''),
        queryFn: () => backend.listAccountSessions(query),
        enabled: query.id !== undefined && query.id !== '',
      }),
    useDeleteAccount: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminAccountRef) => backend.deleteAccount(input),
        onSuccess: () => {
          void client.invalidateQueries({ queryKey: ACCOUNTS_KEY })
        },
      })
    },
    useRemoveIdentifier: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminRemoveIdentifierInput) =>
          backend.removeIdentifier(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: accountKey(input.id) })
        },
      })
    },
    useResetMFA: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminAccountRef) => backend.resetMFA(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: factorsKey(input.id) })
          void client.invalidateQueries({ queryKey: accountKey(input.id) })
        },
      })
    },
    useRevokeAccountSessions: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminAccountRef) =>
          backend.revokeAccountSessions(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: sessionsKey(input.id) })
        },
      })
    },
    useRevokeSession: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminRevokeSessionInput) =>
          backend.revokeSession(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: sessionsKey(input.accountId) })
        },
      })
    },
    useCreateAccount: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminCreateAccountInput) =>
          backend.createAccount(input),
        onSuccess: () => {
          void client.invalidateQueries({ queryKey: ACCOUNTS_KEY })
        },
      })
    },
    usePatchAccount: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminPatchAccountInput) =>
          backend.patchAccount(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: ACCOUNTS_KEY })
          void client.invalidateQueries({ queryKey: accountKey(input.id) })
        },
      })
    },
    useSetAccountStatus: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminSetAccountStatusInput) =>
          backend.setAccountStatus(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: ACCOUNTS_KEY })
          void client.invalidateQueries({ queryKey: accountKey(input.id) })
        },
      })
    },
    useSetMFARequired: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminSetMFARequiredInput) =>
          backend.setMFARequired(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: accountKey(input.id) })
        },
      })
    },
    useResetPassword: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminResetPasswordInput) =>
          backend.resetPassword(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: sessionsKey(input.id) })
        },
      })
    },
    useAddIdentifier: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminAddIdentifierInput) =>
          backend.addIdentifier(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: accountKey(input.id) })
        },
      })
    },
    useServiceAccounts: (query: AdminServiceAccountQuery) =>
      useQuery({
        queryKey: [...SERVICE_ACCOUNTS_KEY, query],
        queryFn: () => backend.listServiceAccounts(query),
      }),
    useServiceAccount: (id: string | undefined) =>
      useQuery({
        queryKey: serviceAccountKey(id ?? ''),
        queryFn: () => backend.getServiceAccount(id ?? ''),
        enabled: id !== undefined && id !== '',
      }),
    useCreateServiceAccount: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminCreateServiceAccountInput) =>
          backend.createServiceAccount(input),
        onSuccess: () => {
          void client.invalidateQueries({ queryKey: SERVICE_ACCOUNTS_KEY })
        },
      })
    },
    usePatchServiceAccount: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminPatchServiceAccountInput) =>
          backend.patchServiceAccount(input),
        onSuccess: (answer, input) => {
          client.setQueryData(serviceAccountKey(input.id), answer)
          void client.invalidateQueries({ queryKey: SERVICE_ACCOUNTS_KEY })
          void client.invalidateQueries({
            queryKey: serviceAccountKey(input.id),
          })
        },
      })
    },
    useSetServiceAccountStatus: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminSetServiceAccountStatusInput) =>
          backend.setServiceAccountStatus(input),
        onSuccess: (answer, input) => {
          client.setQueryData(serviceAccountKey(input.id), answer)
          void client.invalidateQueries({ queryKey: SERVICE_ACCOUNTS_KEY })
          void client.invalidateQueries({
            queryKey: serviceAccountKey(input.id),
          })
        },
      })
    },
    useDeleteServiceAccount: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminServiceAccountRef) =>
          backend.deleteServiceAccount(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: SERVICE_ACCOUNTS_KEY })
          client.removeQueries({ queryKey: serviceAccountKey(input.id) })
          client.removeQueries({ queryKey: serviceSecretsKey(input.id) })
        },
      })
    },
    useServiceSecrets: (id: string | undefined) =>
      useQuery({
        queryKey: serviceSecretsKey(id ?? ''),
        queryFn: () => backend.listServiceSecrets(id ?? ''),
        enabled: id !== undefined && id !== '',
      }),
    useCreateServiceSecret: () => {
      const client = useQueryClient()
      return useMutation({
        gcTime: 0,
        mutationFn: (input: AdminCreateServiceSecretInput) =>
          backend.createServiceSecret(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: serviceSecretsKey(input.id),
          })
        },
      })
    },
    useRevokeServiceSecret: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminRevokeServiceSecretInput) =>
          backend.revokeServiceSecret(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: serviceSecretsKey(input.id),
          })
        },
      })
    },

    useImpersonations: (params, options) => {
      // The generated key factory, because the page drops this entry directly:
      // it must be the key production's read builds.
      const queryKey = getAuthnAdminImpersonationsListQueryKey(params.tenant, {
        limit: params.limit,
        after: params.after,
      })
      return useQuery({
        queryKey,
        queryFn: async (): Promise<AdminImpersonationPage> => {
          const answer = await backend.listImpersonations(params)
          return 'impersonations' in answer
            ? answer
            : { impersonations: [...answer], next_cursor: '' }
        },
        placeholderData: (previousData, previousQuery) =>
          previousQuery !== undefined &&
          JSON.stringify(previousQuery.queryKey) !== JSON.stringify(queryKey)
            ? keepPreviousPageWithinTenant<AdminImpersonationPage>(
                queryKey,
                0,
              )(previousData, previousQuery)
            : undefined,
        enabled: params.tenant !== '' && (options?.enabled ?? true),
      })
    },
    useRevokeImpersonation: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminImpersonationRef) =>
          backend.revokeImpersonation(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: getAuthnAdminImpersonationsListQueryKey(input.tenant),
          })
        },
      })
    },

    useInvitations: (tenant: string, params) => {
      // Page parameters key the read too, so a filter change is a new read; a
      // caller that passes none keeps the bare key the platform page uses.
      const queryKey =
        params === undefined
          ? invitationsKey(tenant)
          : [...invitationsKey(tenant), params]
      return useQuery({
        queryKey,
        queryFn: () =>
          params === undefined
            ? backend.listInvitations(tenant)
            : backend.listInvitations(tenant, params),
        // The tenant is the key's third element.
        placeholderData: keepPreviousPageWithinTenant<AdminInvitationPage>(
          queryKey,
          2,
        ),
        enabled: tenant !== '',
      })
    },
    useIssueInvitation: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminIssueInvitationInput) =>
          backend.issueInvitation(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: invitationsKey(input.tenant) })
        },
      })
    },
    useRevokeInvitation: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminInvitationRef) =>
          backend.revokeInvitation(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: invitationsKey(input.tenant) })
        },
      })
    },
    useResendInvitation: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminInvitationRef) =>
          backend.resendInvitation(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: invitationsKey(input.tenant) })
        },
      })
    },


    useMembers: (tenant, params) => {
      const queryKey = [...membersKey(tenant), params ?? null]
      return useQuery({
        queryKey,
        queryFn: async (): Promise<AdminMemberPage> => {
          const answer = await backend.listMembers(tenant, params)
          return 'members' in answer
            ? answer
            : { members: [...answer], next_cursor: '' }
        },
        // The tenant is the key's third element.
        placeholderData: keepPreviousPageWithinTenant<AdminMemberPage>(
          queryKey,
          2,
        ),
        enabled: tenant !== '',
      })
    },
    useRemoveMember: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminMemberRef) => backend.removeMember(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: membersKey(input.tenant) })
          void client.invalidateQueries({
            queryKey: tenantRolesKey(input.tenant),
          })
          void client.invalidateQueries({
            queryKey: tenantEveryRoleBindingsKey(input.tenant),
          })
        },
      })
    },
    useWriteMember: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminWriteMemberInput) => backend.writeMember(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: membersKey(input.tenant) })
          void client.invalidateQueries({
            queryKey: tenantRolesKey(input.tenant),
          })
          void client.invalidateQueries({
            queryKey: tenantEveryRoleBindingsKey(input.tenant),
          })
        },
      })
    },
    useSetMemberSsoExempt: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminSetMemberSSOExemptInput) =>
          backend.setMemberSsoExempt(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: membersKey(input.tenant) })
        },
      })
    },

    useSsoProviders: (tenant: string) =>
      useQuery({
        queryKey: ssoProvidersKey(tenant),
        queryFn: () => backend.listSsoProviders(tenant),
        enabled: tenant !== '',
      }),
    useSsoProvider: (query: AdminSsoProviderQuery) =>
      useQuery({
        queryKey: ssoProviderKey(query.id ?? ''),
        queryFn: () => backend.getSsoProvider(query),
        enabled: query.id !== undefined && query.id !== '',
      }),
    useDeleteSsoProvider: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminSsoProviderRef) => backend.deleteSsoProvider(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: ssoProvidersKey(input.tenant),
          })
        },
      })
    },
    useRemoveSsoDomain: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminSsoDomainRef) => backend.removeSsoDomain(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: ssoProviderKey(input.id) })
          void client.invalidateQueries({
            queryKey: ssoProvidersKey(input.tenant),
          })
        },
      })
    },
    useVerifySsoDomain: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminSsoDomainRef) => backend.verifySsoDomain(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: ssoProviderKey(input.id) })
          void client.invalidateQueries({
            queryKey: ssoProvidersKey(input.tenant),
          })
        },
      })
    },
    useRefreshSsoMetadata: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminSsoProviderRef) => backend.refreshSsoMetadata(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: ssoProviderKey(input.id) })
          void client.invalidateQueries({
            queryKey: ssoProvidersKey(input.tenant),
          })
        },
      })
    },
    useReverifySsoDomains: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminSsoProviderRef) => backend.reverifySsoDomains(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: ssoProviderKey(input.id) })
          void client.invalidateQueries({
            queryKey: ssoProvidersKey(input.tenant),
          })
        },
      })
    },
    useCreateSsoProvider: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminCreateSsoProviderInput) =>
          backend.createSsoProvider(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: ssoProvidersKey(input.tenant),
          })
        },
      })
    },
    useUpdateSsoProvider: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminWriteSsoProviderInput) =>
          backend.updateSsoProvider(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: ssoProviderKey(input.id) })
          void client.invalidateQueries({
            queryKey: ssoProvidersKey(input.tenant),
          })
        },
      })
    },
    useClaimSsoDomain: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminClaimSsoDomainInput) =>
          backend.claimSsoDomain(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({ queryKey: ssoProviderKey(input.id) })
          void client.invalidateQueries({
            queryKey: ssoProvidersKey(input.tenant),
          })
        },
      })
    },

    useTenantProfile: (tenant) =>
      useQuery({
        queryKey: tenantProfileKey(tenant),
        queryFn: () => backend.getTenantProfile(tenant),
        enabled: tenant !== '',
      }),
    useTenantProfileWrite: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminTenantProfileWriteInput) =>
          backend.updateTenantProfile(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: tenantProfileKey(input.tenant),
          })
        },
      })
    },
    useTenantOwnerPending: (tenant, enabled = true) =>
      useQuery({
        queryKey: tenantQueryKey(tenant, 'console-test', 'tenant-owner-pending'),
        queryFn: () => backend.getPendingOrganizationOwner(tenant),
        enabled: tenant !== '' && enabled,
      }),
    useTenantOwnerRequest: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminTenantOwnerRequestInput) =>
          backend.requestOrganizationOwner(input),
        onSuccess: (_answer, input) => {
          // Mirror the shipped bundle: only the pending read and the member rows
          // the dialog searches are re-read.
          void client.invalidateQueries({
            queryKey: tenantQueryKey(
              input.tenant,
              'console-test',
              'tenant-owner-pending',
            ),
          })
          void client.invalidateQueries({
            queryKey: membersKey(input.tenant),
          })
        },
      })
    },
    useTenantOwnerCancel: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminTenantOwnerRequestRef) =>
          backend.cancelOrganizationOwner(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: tenantQueryKey(
              input.tenant,
              'console-test',
              'tenant-owner-pending',
            ),
          })
          void client.invalidateQueries({
            queryKey: tenantProfileKey(input.tenant),
          })
        },
      })
    },
    useTenantOwnerDelete: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminTenantRef) => backend.deleteOrganization(input),
        onSuccess: (_answer, input) => {
          // Mirror the shipped bundle: reflect the terminal state into the cached
          // profile instead of a re-read the server would refuse.
          client.setQueryData<AdminTenantProfile>(
            tenantProfileKey(input.tenant),
            (profile) =>
              profile === undefined ? profile : { ...profile, status: 'deleted' },
          )
        },
      })
    },

    useTenantSettingsList: (tenant) =>
      useQuery({
        queryKey: tenantSettingsKey(tenant),
        queryFn: () => backend.listTenantSettings(tenant),
        enabled: tenant !== '',
      }),
    useTenantSettingsWrite: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminTenantSetSettingInput) =>
          backend.writeTenantSetting(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: tenantSettingsKey(input.tenant),
          })
        },
      })
    },
    useTenantSettingsRemove: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminTenantRemoveSettingInput) =>
          backend.removeTenantSetting(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: tenantSettingsKey(input.tenant),
          })
        },
      })
    },
    useTenantRoles: (tenant) =>
      useQuery({
        queryKey: tenantRolesKey(tenant),
        queryFn: () => backend.listTenantRoles(tenant),
        enabled: tenant !== '',
      }),
    useTenantPermissions: (tenant) =>
      useQuery({
        queryKey: tenantPermissionsKey(tenant),
        queryFn: () => backend.listTenantPermissions(tenant),
        enabled: tenant !== '',
      }),
    useTenantGrants: (tenant, role) =>
      useQuery({
        queryKey: tenantGrantsKey(tenant, role ?? ''),
        queryFn: () => backend.listTenantGrants(tenant, role ?? ''),
        enabled: tenant !== '' && role !== undefined && role !== '',
      }),
    useTenantRoleBindings: (tenant, role, params) =>
      useQuery({
        queryKey: [...tenantRoleBindingsKey(tenant, role ?? ''), params ?? null],
        queryFn: () =>
          backend.listTenantRoleBindings(tenant, role ?? '', params),
        enabled: tenant !== '' && role !== undefined && role !== '',
      }),
    useTenantBindings: (tenant) =>
      useQuery({
        queryKey: tenantBindingsKey(tenant),
        queryFn: () => backend.listTenantBindings(tenant),
        enabled: tenant !== '',
      }),
    useTenantAccountBindings: (tenant, account) =>
      useQuery({
        queryKey: tenantAccountBindingsKey(tenant, account ?? ''),
        queryFn: () =>
          backend.listTenantAccountBindings(tenant, account ?? ''),
        enabled: tenant !== '' && account !== undefined && account !== '',
      }),
    useTenantWriteRole: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminTenantWriteRoleInput) =>
          backend.writeTenantRole(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: tenantRolesKey(input.tenant),
          })
        },
      })
    },
    useTenantRemoveRole: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminTenantRoleRef) =>
          backend.removeTenantRole(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: tenantRolesKey(input.tenant),
          })
          void client.invalidateQueries({
            queryKey: tenantBindingsKey(input.tenant),
          })
          void client.invalidateQueries({
            queryKey: tenantGrantsKey(input.tenant, input.role),
          })
          void client.invalidateQueries({
            queryKey: tenantRoleBindingsKey(input.tenant, input.role),
          })
        },
      })
    },
    useTenantGrantPermission: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminTenantGrantRef) =>
          backend.grantTenantPermission(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: tenantGrantsKey(input.tenant, input.role),
          })
          void client.invalidateQueries({
            queryKey: tenantRolesKey(input.tenant),
          })
        },
      })
    },
    useTenantRevokePermission: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminTenantGrantRef) =>
          backend.revokeTenantPermission(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: tenantGrantsKey(input.tenant, input.role),
          })
          void client.invalidateQueries({
            queryKey: tenantRolesKey(input.tenant),
          })
        },
      })
    },
    useTenantBindRole: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminTenantBindingRef) =>
          backend.bindTenantRole(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: tenantBindingsKey(input.tenant),
          })
          void client.invalidateQueries({
            queryKey: tenantAccountBindingsKey(input.tenant, input.account),
          })
          void client.invalidateQueries({
            queryKey: membersKey(input.tenant),
          })
          void client.invalidateQueries({
            queryKey: tenantRolesKey(input.tenant),
          })
          void client.invalidateQueries({
            queryKey: tenantRoleBindingsKey(input.tenant, input.role),
          })
        },
      })
    },
    useTenantUnbindRole: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminTenantBindingRef) =>
          backend.unbindTenantRole(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: tenantBindingsKey(input.tenant),
          })
          void client.invalidateQueries({
            queryKey: tenantAccountBindingsKey(input.tenant, input.account),
          })
          void client.invalidateQueries({
            queryKey: membersKey(input.tenant),
          })
          void client.invalidateQueries({
            queryKey: tenantRolesKey(input.tenant),
          })
          void client.invalidateQueries({
            queryKey: tenantRoleBindingsKey(input.tenant, input.role),
          })
        },
      })
    },

    useTenantServiceAccounts: (
      tenant: string,
      query: AdminServiceAccountQuery,
    ) =>
      useQuery({
        queryKey: [...tenantServiceAccountsKey(tenant), query],
        queryFn: () => backend.listTenantServiceAccounts(tenant, query),
        enabled: tenant !== '',
      }),
    useTenantServiceAccount: (tenant: string, id: string | undefined) =>
      useQuery({
        queryKey: tenantServiceAccountKey(tenant, id ?? ''),
        queryFn: () => backend.getTenantServiceAccount(tenant, id ?? ''),
        enabled: tenant !== '' && id !== undefined && id !== '',
      }),
    useTenantCreateServiceAccount: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminTenantCreateServiceAccountInput) =>
          backend.createTenantServiceAccount(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: tenantServiceAccountsKey(input.tenant),
          })
        },
      })
    },
    useTenantPatchServiceAccount: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminTenantPatchServiceAccountInput) =>
          backend.patchTenantServiceAccount(input),
        onSuccess: (answer, input) => {
          client.setQueryData(
            tenantServiceAccountKey(input.tenant, input.id),
            answer,
          )
          void client.invalidateQueries({
            queryKey: tenantServiceAccountsKey(input.tenant),
          })
          void client.invalidateQueries({
            queryKey: tenantServiceAccountKey(input.tenant, input.id),
          })
        },
      })
    },
    useTenantSetServiceAccountStatus: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminTenantSetServiceAccountStatusInput) =>
          backend.setTenantServiceAccountStatus(input),
        onSuccess: (answer, input) => {
          client.setQueryData(
            tenantServiceAccountKey(input.tenant, input.id),
            answer,
          )
          void client.invalidateQueries({
            queryKey: tenantServiceAccountsKey(input.tenant),
          })
          void client.invalidateQueries({
            queryKey: tenantServiceAccountKey(input.tenant, input.id),
          })
          void client.invalidateQueries({
            queryKey: tenantEveryRoleBindingsKey(input.tenant),
          })
        },
      })
    },
    useTenantDeleteServiceAccount: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminTenantServiceAccountRef) =>
          backend.deleteTenantServiceAccount(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: tenantServiceAccountsKey(input.tenant),
          })
          client.removeQueries({
            queryKey: tenantServiceAccountKey(input.tenant, input.id),
          })
          client.removeQueries({
            queryKey: tenantServiceSecretsKey(input.tenant, input.id),
          })
          void client.invalidateQueries({
            queryKey: tenantEveryRoleBindingsKey(input.tenant),
          })
        },
      })
    },
    useTenantServiceSecrets: (tenant: string, id: string | undefined) =>
      useQuery({
        queryKey: tenantServiceSecretsKey(tenant, id ?? ''),
        queryFn: () => backend.listTenantServiceSecrets(tenant, id ?? ''),
        enabled: tenant !== '' && id !== undefined && id !== '',
      }),
    useTenantCreateServiceSecret: () => {
      const client = useQueryClient()
      return useMutation({
        gcTime: 0,
        mutationFn: (input: AdminTenantCreateServiceSecretInput) =>
          backend.createTenantServiceSecret(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: tenantServiceSecretsKey(input.tenant, input.id),
          })
        },
      })
    },
    useTenantRevokeServiceSecret: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminTenantRevokeServiceSecretInput) =>
          backend.revokeTenantServiceSecret(input),
        onSuccess: (_answer, input) => {
          void client.invalidateQueries({
            queryKey: tenantServiceSecretsKey(input.tenant, input.id),
          })
        },
      })
    },

    useSmsTemplates: () =>
      useQuery({
        queryKey: SMS_TEMPLATES_KEY,
        queryFn: () => backend.listSmsTemplates(),
      }),
    useRegisterSmsTemplate: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminRegisterSmsTemplateInput) =>
          backend.registerSmsTemplate(input),
        onSuccess: () => {
          void client.invalidateQueries({ queryKey: SMS_TEMPLATES_KEY })
        },
      })
    },
    useOfferSmsTemplate: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminOfferSmsTemplateInput) =>
          backend.offerSmsTemplate(input),
        onSuccess: () => {
          void client.invalidateQueries({ queryKey: SMS_TEMPLATES_KEY })
        },
      })
    },
    useSetSmsTemplateEnabled: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: AdminSetSmsTemplateEnabledInput) =>
          backend.setSmsTemplateEnabled(input),
        onSuccess: () => {
          void client.invalidateQueries({ queryKey: SMS_TEMPLATES_KEY })
        },
      })
    },
    useRemoveSmsTemplate: () => {
      const client = useQueryClient()
      return useMutation({
        mutationFn: (input: { readonly name: string }) =>
          backend.removeSmsTemplate(input.name),
        onSuccess: () => {
          void client.invalidateQueries({ queryKey: SMS_TEMPLATES_KEY })
        },
      })
    },
  }
}
