import { beforeEach, describe, expect, it, vi } from 'vitest'
import { buttonClasses } from '@mui/material/Button'
import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { attachSession } from '@speed/auth-core'
import type { AdminMember, AdminMemberRef, AdminSetMemberSSOExemptInput, AdminWriteMemberInput } from '../operations.js'
import type {
  AdminTenantBinding,
  AdminTenantBindingRef,
  AdminTenantRole,
} from '../organization-operations.js'
import { fill } from '../../test-utils/accounts-page.js'
import { renderWithProviders } from '../../test-utils/render.js'
import { createAdminOperations, makeAdminBackend } from '../../test-utils/operations.js'
import type { AdminBackend } from '../../test-utils/operations.js'
import { AUTHENTICATED_SNAPSHOT, createStepUpSession } from '../../test-utils/session.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }
import { MemberPanel } from './member-panel.js'
import type {
  MemberInvitationCapabilities,
  MemberInvitationOperations,
  MemberInvitationSource,
} from './member-section.js'

const TENANT = 'acme'

const ADA: AdminMember = {
  account: 'acc-1',
  tenant: TENANT,
  active: true,
  display_name: 'Ada Lovelace',
  username: 'ada',
  source: 'admin',
  sso_exempt: false,
  roles: ['tenant-operator'],
  joined_at: '2026-10-15T12:00:00Z',
}

const ROLE_OPERATOR: AdminTenantRole = {
  tenant: TENANT,
  role: 'tenant-operator',
  builtin: false,
  description: '',
  permission_count: 0,
  member_count: null,
  can_manage: true,
  created_at: '2026-01-01T00:00:00Z',
}

const ROLE_SUPER: AdminTenantRole = {
  ...ROLE_OPERATOR,
  role: 'tenant-super',
  can_manage: false,
}

const OPERATOR_BINDING: AdminTenantBinding = {
  tenant: TENANT,
  account: ADA.account,
  role: ROLE_OPERATOR.role,
  granted_at: '2026-10-15T12:00:00Z',
}

interface Recorder {
  readonly binds: AdminTenantBindingRef[]
  readonly unbinds: AdminTenantBindingRef[]
  readonly writes: AdminWriteMemberInput[]
  readonly removes: AdminMemberRef[]
  readonly ssoExempt: AdminSetMemberSSOExemptInput[]
  readonly grantReads: Array<{
    readonly tenant: string
    readonly role: string | undefined
  }>
  readonly accountBindingReads: string[]
  readonly roleReads: string[]
}

function setup(
  overrides: (recorder: Recorder) => Partial<AdminBackend> = () => ({}),
): {
  readonly recorder: Recorder
  readonly operations: MemberInvitationOperations
} {
  const recorder: Recorder = {
    binds: [],
    unbinds: [],
    writes: [],
    removes: [],
    ssoExempt: [],
    grantReads: [],
    accountBindingReads: [],
    roleReads: [],
  }
  const backend = makeAdminBackend({
    listTenantRoles: (tenant) => {
      recorder.roleReads.push(tenant)
      return Promise.resolve([ROLE_OPERATOR, ROLE_SUPER])
    },
    listTenantAccountBindings: (_tenant, account) => {
      recorder.accountBindingReads.push(account ?? '')
      return Promise.resolve([OPERATOR_BINDING])
    },
    listTenantGrants: (tenant, role) => {
      recorder.grantReads.push({ tenant, role })
      return Promise.resolve([])
    },
    bindTenantRole: (input) => {
      recorder.binds.push(input)
      return Promise.resolve()
    },
    unbindTenantRole: (input) => {
      recorder.unbinds.push(input)
      return Promise.resolve()
    },
    writeMember: (input) => {
      recorder.writes.push(input)
      return Promise.resolve()
    },
    removeMember: (input) => {
      recorder.removes.push(input)
      return Promise.resolve()
    },
    setMemberSsoExempt: (input) => {
      recorder.ssoExempt.push(input)
      return Promise.resolve()
    },
    ...overrides(recorder),
  })
  return { recorder, operations: createAdminOperations(backend) }
}

function sourceFor(
  operations: MemberInvitationOperations,
  capabilities: Partial<MemberInvitationCapabilities> = {},
): MemberInvitationSource {
  return {
    operations,
    tenant: TENANT,
    capabilities: {
      canManageMembers: true,
      roleTier: 'manage',
      escalationPreCheck: false,
      canSetSsoExempt: false,
      ...capabilities,
    },
    showSourceColumn: true,
  }
}

function deferred<T>(): {
  readonly promise: Promise<T>
  readonly resolve: (value: T | PromiseLike<T>) => void
} {
  let resolve!: (value: T | PromiseLike<T>) => void
  const promise = new Promise<T>((res) => {
    resolve = res
  })
  return { promise, resolve }
}

function panelElement(
  source: MemberInvitationSource,
  member: AdminMember = ADA,
  onRemoved: (message: string) => void = () => undefined,
) {
  return (
    <MemberPanel
      open
      source={source}
      member={member}
      onClose={() => undefined}
      onExited={() => undefined}
      onRemoved={onRemoved}
    />
  )
}

async function renderPanel(
  source: MemberInvitationSource,
  member: AdminMember = ADA,
): Promise<HTMLElement> {
  renderWithProviders(panelElement(source, member))
  return screen.findByRole('dialog', { name: member.display_name })
}

beforeEach(() => {
  attachSession(
    createStepUpSession({
      ...AUTHENTICATED_SNAPSHOT,
      permissionSets: { tenant: [], system: null },
    }),
  )
})

describe('MemberPanel platform data source', () => {
  it('shows role bindings and binding controls in the manage tier, without the escalation pre-check or SSO section', async () => {
    const user = userEvent.setup()
    const { recorder, operations } = setup()
    const source = sourceFor(operations, { roleTier: 'manage' })
    const panel = await renderPanel(source)

    expect(
      await within(panel).findByText(OPERATOR_BINDING.role),
    ).toBeInTheDocument()
    const select = within(panel).getByRole('combobox', {
      name: zhCN.members.panel.roleLabel,
    })
    await waitFor(() => expect(select).toBeEnabled())
    expect(
      within(panel).getByRole('button', { name: zhCN.members.panel.bind }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('button', { name: zhCN.members.panel.unbind }),
    ).toBeInTheDocument()

    await user.click(select)
    await user.click(
      await screen.findByRole('option', { name: ROLE_SUPER.role }),
    )
    await waitFor(() =>
      expect(select).toHaveTextContent(ROLE_SUPER.role),
    )
    expect(recorder.grantReads).toEqual([])
    expect(
      within(panel).queryByRole('heading', {
        name: zhCN.members.panel.ssoExempt,
      }),
    ).toBeNull()
    expect(
      within(panel).queryByRole('button', {
        name: zhCN.members.ssoExemptSet,
      }),
    ).toBeNull()
  })

  it('keeps the role bindings read-only in the read tier', async () => {
    const { recorder, operations } = setup()
    const source = sourceFor(operations, { roleTier: 'read' })
    const panel = await renderPanel(source)

    expect(
      await within(panel).findByText(OPERATOR_BINDING.role),
    ).toBeInTheDocument()
    expect(
      within(panel).getByText(zhCN.members.panel.rolesReadOnly),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('heading', {
        name: zhCN.members.panel.rolesLabel,
      }),
    ).toBeInTheDocument()
    expect(
      within(panel).queryByRole('combobox', {
        name: zhCN.members.panel.roleLabel,
      }),
    ).toBeNull()
    expect(
      within(panel).queryByRole('button', { name: zhCN.members.panel.bind }),
    ).toBeNull()
    expect(
      within(panel).queryByRole('button', { name: zhCN.members.panel.unbind }),
    ).toBeNull()
    expect(recorder.roleReads).toEqual([])
  })

  it('does not read roles or bindings and shows no role controls in the none tier', async () => {
    const { recorder, operations } = setup((current) => ({
      listTenantRoles: (tenant) => {
        current.roleReads.push(tenant)
        return Promise.reject({ status: 403, code: 'authz.forbidden' })
      },
    }))
    const source = sourceFor(operations, { roleTier: 'none' })
    const panel = await renderPanel(source)

    expect(
      within(panel).getByText(zhCN.members.panel.rolesNoRead),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('heading', {
        name: zhCN.members.panel.rolesLabel,
      }),
    ).toBeInTheDocument()
    expect(
      within(panel).queryByRole('combobox', {
        name: zhCN.members.panel.roleLabel,
      }),
    ).toBeNull()
    expect(
      within(panel).queryByRole('button', { name: zhCN.members.panel.bind }),
    ).toBeNull()
    expect(
      within(panel).queryByRole('button', { name: zhCN.members.panel.unbind }),
    ).toBeNull()
    expect(recorder.accountBindingReads).toEqual([])
    expect(recorder.roleReads).toEqual([])
  })

  it('offers the bind control without the escalation pre-check in the manage tier', async () => {
    const user = userEvent.setup()
    const { recorder, operations } = setup((current) => ({
      listTenantAccountBindings: (_tenant, account) => {
        current.accountBindingReads.push(account ?? '')
        return Promise.resolve([])
      },
    }))
    const source = sourceFor(operations, { roleTier: 'manage' })
    const panel = await renderPanel(source)

    const select = within(panel).getByRole('combobox', {
      name: zhCN.members.panel.roleLabel,
    })
    await waitFor(() => expect(select).toBeEnabled())
    await user.click(select)
    await user.click(
      await screen.findByRole('option', { name: ROLE_OPERATOR.role }),
    )
    const bind = within(panel).getByRole('button', {
      name: zhCN.members.panel.bind,
    })
    expect(bind).not.toHaveAttribute('aria-disabled', 'true')
    expect(
      within(panel).queryByText(zhCN.members.panel.escalationChecking),
    ).toBeNull()
    await user.click(bind)
    await waitFor(() => expect(recorder.binds).toHaveLength(1))
    expect(recorder.grantReads).toEqual([])
  })

  it('hides the membership writes when the page disallows managing members', async () => {
    const { operations } = setup()
    const source = sourceFor(operations, {
      roleTier: 'none',
      canManageMembers: false,
    })
    const panel = await renderPanel(source)

    expect(
      within(panel).queryByRole('heading', {
        name: zhCN.members.panel.membership,
      }),
    ).toBeNull()
    for (const name of [
      zhCN.members.panel.suspend,
      zhCN.members.panel.resume,
      zhCN.members.remove,
    ]) {
      expect(
        within(panel).queryByRole('button', { name }),
      ).toBeNull()
    }
  })

  it("disables unbinding the caller's own protected binding", async () => {
    const user = userEvent.setup()
    attachSession(
      createStepUpSession({
        ...AUTHENTICATED_SNAPSHOT,
        principal:
          AUTHENTICATED_SNAPSHOT.principal === null
            ? null
            : {
                ...AUTHENTICATED_SNAPSHOT.principal,
                account_id: ADA.account,
              },
        permissionSets: { tenant: [], system: null },
      }),
    )
    const protectedBinding: AdminTenantBinding = {
      ...OPERATOR_BINDING,
      role: 'tenant-admin',
    }
    const { recorder, operations } = setup((current) => ({
      listTenantAccountBindings: (_tenant, account) => {
        current.accountBindingReads.push(account ?? '')
        return Promise.resolve([protectedBinding])
      },
    }))
    const source = {
      ...sourceFor(operations, { roleTier: 'manage' }),
      protectedRoles: ['tenant-admin'],
    }
    const panel = await renderPanel(source)

    expect(
      await within(panel).findByText('tenant-admin'),
    ).toBeInTheDocument()
    const unbind = within(panel).getByRole('button', {
      name: zhCN.members.panel.unbind,
    })
    expect(unbind).toHaveAttribute('aria-disabled', 'true')
    expect(unbind).toHaveAccessibleDescription(
      zhCN.members.panel.cannotUnbindOwnAdmin,
    )
    await user.click(unbind)
    expect(recorder.unbinds).toEqual([])
  })

  it('renders the refusal text when a bind answers 403 protected', async () => {
    const user = userEvent.setup()
    const { recorder, operations } = setup((current) => ({
      listTenantAccountBindings: (_tenant, account) => {
        current.accountBindingReads.push(account ?? '')
        return Promise.resolve([])
      },
      bindTenantRole: (input) => {
        current.binds.push(input)
        return Promise.reject(
          Object.assign(new Error('protected'), {
            code: 'authz.protected',
            status: 403,
          }),
        )
      },
    }))
    const source = sourceFor(operations, { roleTier: 'manage' })
    const panel = await renderPanel(source)

    const select = within(panel).getByRole('combobox', {
      name: zhCN.members.panel.roleLabel,
    })
    await waitFor(() => expect(select).toBeEnabled())
    await user.click(select)
    await user.click(
      await screen.findByRole('option', { name: ROLE_OPERATOR.role }),
    )
    await user.click(
      within(panel).getByRole('button', { name: zhCN.members.panel.bind }),
    )

    await waitFor(() => expect(recorder.binds).toHaveLength(1))
    expect(recorder.binds[0]).toEqual({
      tenant: TENANT,
      account: ADA.account,
      role: ROLE_OPERATOR.role,
    })
    expect(
      await within(panel).findAllByText(zhCN.errors.authz.protected),
    ).not.toHaveLength(0)
  })

  it('sets and clears the SSO exemption when the capability allows it', async () => {
    const user = userEvent.setup()
    const { recorder, operations } = setup()
    const source = sourceFor(operations, {
      roleTier: 'none',
      canSetSsoExempt: true,
    })
    const view = renderWithProviders(panelElement(source, ADA))
    const panel = await screen.findByRole('dialog', { name: ADA.display_name })

    expect(
      within(panel).getByRole('heading', {
        name: zhCN.members.panel.ssoExempt,
      }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByText(zhCN.members.panel.ssoExemptOff),
    ).toBeInTheDocument()
    await user.click(
      within(panel).getByRole('button', { name: zhCN.members.ssoExemptSet }),
    )
    await waitFor(() =>
      expect(recorder.ssoExempt).toEqual([
        { tenant: TENANT, account: ADA.account, sso_exempt: true },
      ]),
    )
    const reference = fill(zhCN.common.accountReference.nameWithIdentifier, {
      name: ADA.display_name,
      identifier: ADA.username,
    })
    expect(
      await within(panel).findByText(
        fill(zhCN.members.ssoExemptSaved, { account: reference }),
      ),
    ).toBeInTheDocument()

    view.rerender(panelElement(source, { ...ADA, sso_exempt: true }))
    const updated = await screen.findByRole('dialog', {
      name: ADA.display_name,
    })
    expect(
      within(updated).getByText(zhCN.members.panel.ssoExemptOn),
    ).toBeInTheDocument()
    await user.click(
      within(updated).getByRole('button', {
        name: zhCN.members.ssoExemptClear,
      }),
    )
    await waitFor(() => expect(recorder.ssoExempt).toHaveLength(2))
    expect(recorder.ssoExempt[1]).toEqual({
      tenant: TENANT,
      account: ADA.account,
      sso_exempt: false,
    })
    expect(
      await within(updated).findByText(
        fill(zhCN.members.ssoExemptCleared, { account: reference }),
      ),
    ).toBeInTheDocument()
  })

  it('names the member by display name only in the removal confirmation', async () => {
    const user = userEvent.setup()
    const { operations } = setup()
    const panel = await renderPanel(sourceFor(operations, { roleTier: 'none' }))

    await user.click(
      within(panel).getByRole('button', { name: zhCN.members.remove }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.members.removeTitle,
    })
    expect(
      within(dialog).getByText(
        fill(zhCN.members.removeMessage, { name: ADA.display_name }),
      ),
    ).toBeInTheDocument()
    expect(dialog).not.toHaveTextContent(ADA.username)
    expect(dialog).not.toHaveTextContent(ADA.account)
  })

  it('confirms and reports an unnamed member removal without an identifier', async () => {
    const user = userEvent.setup()
    const onRemoved = vi.fn()
    const { recorder, operations } = setup()
    const unnamed: AdminMember = {
      ...ADA,
      display_name: '',
      username: '',
    }
    renderWithProviders(
      panelElement(
        sourceFor(operations, { roleTier: 'none' }),
        unnamed,
        onRemoved,
      ),
    )
    const panel = await screen.findByRole('dialog', {
      name: zhCN.common.accountUnavailable,
    })

    await user.click(
      within(panel).getByRole('button', { name: zhCN.members.remove }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.members.removeTitle,
    })
    expect(
      within(dialog).getByText(zhCN.members.removeMessageUnnamed),
    ).toBeInTheDocument()
    await user.click(
      screen.getByRole('checkbox', {
        name: zhCN.common.acknowledgeIrreversible,
      }),
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.members.removeConfirm }),
    )
    await waitFor(() =>
      expect(recorder.removes).toEqual([
        { tenant: TENANT, account: ADA.account },
      ]),
    )
    await waitFor(() =>
      expect(onRemoved).toHaveBeenCalledWith(zhCN.members.removedUnnamed),
    )
  })

  it('marks the SSO control unavailable without busy while removal runs', async () => {
    const user = userEvent.setup()
    const pending = deferred<void>()
    const { operations } = setup((current) => ({
      removeMember: (input) => {
        current.removes.push(input)
        return pending.promise
      },
    }))
    const panel = await renderPanel(
      sourceFor(operations, {
        roleTier: 'none',
        canSetSsoExempt: true,
      }),
    )

    await user.click(
      within(panel).getByRole('button', { name: zhCN.members.remove }),
    )
    await user.click(
      await screen.findByRole('checkbox', {
        name: zhCN.common.acknowledgeIrreversible,
      }),
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.members.removeConfirm }),
    )
    const remove = within(panel).getByRole('button', {
      name: zhCN.members.remove,
    })
    await waitFor(() => expect(remove).toHaveAttribute('aria-busy', 'true'))
    const sso = within(panel).getByRole('button', {
      name: zhCN.members.ssoExemptSet,
    })
    expect(sso).toHaveAttribute('aria-disabled', 'true')
    expect(sso).not.toHaveAttribute('aria-busy')

    await act(async () => {
      pending.resolve()
      await pending.promise
    })
    await waitFor(() => expect(remove).not.toHaveAttribute('aria-busy', 'true'))
    expect(sso).not.toHaveAttribute('aria-disabled', 'true')
  })

  // Checks that a pending page role read shows the role loading state in the member panel without reading bindings or the roles list.
  it('shows the role loading while the page role read is pending and reads no bindings or roles list', async () => {
    const retry = vi.fn()
    const { recorder, operations } = setup()
    const source = {
      ...sourceFor(operations, { roleTier: 'none' }),
      roleRead: { state: 'pending' as const, retry },
    }
    const panel = await renderPanel(source)

    expect(
      within(panel).getByRole('status', {
        name: zhCN.members.panel.rolesLoading,
      }),
    ).toBeInTheDocument()
    expect(
      within(panel).queryByText(zhCN.members.panel.rolesNoRead),
    ).toBeNull()
    expect(recorder.roleReads).toEqual([])
    expect(recorder.accountBindingReads).toEqual([])
    expect(retry).not.toHaveBeenCalled()
  })

  // Checks that a failed page role read shows the error and retry in the member panel without reading bindings.
  it('shows the role read failure with a retry that re-reads the tenant roles and reads no bindings', async () => {
    const user = userEvent.setup()
    const retry = vi.fn()
    const { recorder, operations } = setup()
    const source = {
      ...sourceFor(operations, { roleTier: 'none' }),
      roleRead: { state: 'failed' as const, retry },
    }
    const panel = await renderPanel(source)

    expect(
      within(panel).getByText(zhCN.members.panel.rolesErrorTitle),
    ).toBeInTheDocument()
    expect(
      within(panel).getByText(zhCN.members.panel.rolesErrorDescription),
    ).toBeInTheDocument()
    expect(
      within(panel).queryByText(zhCN.members.panel.rolesNoRead),
    ).toBeNull()
    expect(recorder.roleReads).toEqual([])
    expect(recorder.accountBindingReads).toEqual([])
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.members.panel.rolesRetry,
      }),
    )
    expect(retry).toHaveBeenCalledTimes(1)
  })

  it('marks removal unavailable without busy while the SSO write runs', async () => {
    const user = userEvent.setup()
    const pending = deferred<void>()
    const { recorder, operations } = setup((current) => ({
      setMemberSsoExempt: (input) => {
        current.ssoExempt.push(input)
        return pending.promise
      },
    }))
    const panel = await renderPanel(
      sourceFor(operations, {
        roleTier: 'none',
        canSetSsoExempt: true,
      }),
    )

    const sso = within(panel).getByRole('button', {
      name: zhCN.members.ssoExemptSet,
    })
    await user.click(sso)
    await waitFor(() => expect(sso).toHaveAttribute('aria-busy', 'true'))
    const remove = within(panel).getByRole('button', {
      name: zhCN.members.remove,
    })
    expect(remove).toHaveAttribute('aria-disabled', 'true')
    expect(remove).not.toHaveAttribute('aria-busy')

    await act(async () => {
      pending.resolve()
      await pending.promise
    })
    await waitFor(() => expect(sso).not.toHaveAttribute('aria-busy', 'true'))
    expect(recorder.ssoExempt).toEqual([
      { tenant: TENANT, account: ADA.account, sso_exempt: true },
    ])
  })
})

describe('MemberPanel confirmation labels and tones', () => {
  it('resumes a member through a primary-toned confirmation named for the action', async () => {
    const user = userEvent.setup()
    const { operations } = setup()
    const panel = await renderPanel(
      sourceFor(operations, { roleTier: 'none' }),
      { ...ADA, active: false },
    )

    await user.click(
      within(panel).getByRole('button', { name: zhCN.members.panel.resume }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.members.resumeTitle,
    })
    const confirm = within(dialog).getByRole('button', {
      name: zhCN.members.resumeConfirm,
    })
    expect(confirm).toHaveClass(buttonClasses.colorPrimary)
    expect(confirm).not.toHaveClass(buttonClasses.colorError)
    expect(
      within(dialog).queryByRole('button', { name: zhCN.common.confirm }),
    ).toBeNull()
  })

  it('suspends a member through a danger-toned confirmation named for the action', async () => {
    const user = userEvent.setup()
    const { operations } = setup()
    const panel = await renderPanel(
      sourceFor(operations, { roleTier: 'none' }),
    )

    await user.click(
      within(panel).getByRole('button', { name: zhCN.members.panel.suspend }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.members.suspendTitle,
    })
    const confirm = within(dialog).getByRole('button', {
      name: zhCN.members.suspendConfirm,
    })
    expect(confirm).toHaveClass(buttonClasses.colorError)
    expect(confirm).not.toHaveClass(buttonClasses.colorPrimary)
    expect(
      within(dialog).queryByRole('button', { name: zhCN.common.confirm }),
    ).toBeNull()
  })

  it('unbinds a role through a danger-toned confirmation named for the action', async () => {
    const user = userEvent.setup()
    const { operations } = setup()
    const panel = await renderPanel(sourceFor(operations, { roleTier: 'manage' }))
    await within(panel).findByText(OPERATOR_BINDING.role)

    await user.click(
      within(panel).getByRole('button', { name: zhCN.members.panel.unbind }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.members.panel.unbindTitle,
    })
    const confirm = within(dialog).getByRole('button', {
      name: zhCN.members.panel.unbindConfirm,
    })
    expect(confirm).toHaveClass(buttonClasses.colorError)
    expect(confirm).not.toHaveClass(buttonClasses.colorPrimary)
    expect(
      within(dialog).queryByRole('button', { name: zhCN.common.confirm }),
    ).toBeNull()
  })
})
