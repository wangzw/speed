import { afterEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import { attachSession } from '@speed/auth-core'
import type { AuthSession } from '@speed/auth-core'
import { formatInstant } from '@speed/i18n'
import { page, userEvent } from 'vitest/browser'
import { ServiceAccountsPage } from './ServiceAccountsPage.js'
import type {
  AdminServiceAccount,
  AdminServiceSecret,
  AdminServiceSecretIssued,
} from './operations.js'
import type { AdminBackend } from '../test-utils/operations.js'
import {
  createAdminOperations,
  makeAdminBackend,
  serviceAccountFixture,
  serviceSecretFixture,
} from '../test-utils/operations.js'
import { escapeRegExp } from '../test-utils/escape-regexp.js'
import { renderWithProviders } from '../test-utils/render.js'
import { expectPagerInside } from '../test-utils/browser-overflow.js'
import {
  expectActionAtRowEnd,
  expectActionCenteredOnInputs,
  expectLabelsOnOutline,
  expectStackedFilterRow,
} from '../test-utils/filter-row.js'
import {
  AUTHENTICATED_SNAPSHOT,
  createStepUpSession,
} from '../test-utils/session.js'
import {
  COPY_VALUE_TEMPLATE,
  PANEL_CLOSE_LABEL,
  fill,
  stepUpRefusal,
} from '../test-utils/accounts-page.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const ACCOUNT = serviceAccountFixture({
  id: 'sa-1',
  tenant: 'system',
  display_name: 'Build agent',
})

function secretFixture() {
  return serviceSecretFixture({ issued_by_name: undefined, issued_by_username: undefined })
}

const STEP_UP_REFUSAL = stepUpRefusal()

afterEach(() => {
  attachSession(createStepUpSession(AUTHENTICATED_SNAPSHOT))
})

function deferred<T>(): {
  readonly promise: Promise<T>
  readonly resolve: (value: T) => void
  readonly reject: (reason: unknown) => void
} {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((settle, fail) => {
    resolve = settle
    reject = fail
  })
  return { promise, resolve, reject }
}

function nextFrame(): Promise<void> {
  return new Promise((resolve) => {
    requestAnimationFrame(() => resolve())
  })
}

function parkedFlow(): Promise<never> {
  return new Promise<never>(() => {})
}

function describeActiveElement(): string {
  const active = document.activeElement
  if (active === null) {
    return 'null'
  }
  const parts = [active.tagName.toLowerCase()]
  const label = active.getAttribute('aria-label')
  const text = (active.textContent ?? '').replace(/\s+/g, ' ').trim().slice(0, 80)
  if (label !== null) {
    parts.push(`aria-label="${label}"`)
  }
  if (text !== '') {
    parts.push(`text="${text}"`)
  }
  return parts.join(' ')
}

const WALK_CONTROL_SELECTOR =
  'a[href], button, input, select, textarea, [tabindex]'

async function walkFocusTrap(root: HTMLElement, keys: string): Promise<void> {
  const controls = [
    ...root.querySelectorAll<HTMLElement>(WALK_CONTROL_SELECTOR),
  ].filter(
    (control) =>
      control.tabIndex >= 0 &&
      !control.hasAttribute('disabled') &&
      control.getClientRects().length > 0,
  )
  expect(controls.length).toBeGreaterThan(0)
  expect(
    document.activeElement instanceof HTMLElement &&
      root.contains(document.activeElement),
    `focus should start inside the panel; document.activeElement is ${describeActiveElement()}`,
  ).toBe(true)
  for (let step = 0; step <= controls.length; step += 1) {
    await userEvent.keyboard(keys)
    const active = document.activeElement
    expect(
      active instanceof HTMLElement && root.contains(active),
      `step ${step} of the ${keys} walk left the panel; document.activeElement is ${describeActiveElement()}`,
    ).toBe(true)
  }
}

async function openPage(
  overrides: Partial<AdminBackend> = {},
  session?: AuthSession,
): Promise<void> {
  const operations = createAdminOperations(
    makeAdminBackend({
      listServiceAccounts: () =>
        Promise.resolve({ entries: [ACCOUNT], next_cursor: '' }),
      getServiceAccount: () => Promise.resolve(ACCOUNT),
      ...overrides,
    }),
  )
  renderWithProviders(<ServiceAccountsPage />, { operations, session })
  await screen.findByText(ACCOUNT.display_name)
}

async function openDetail(): Promise<HTMLElement> {
  await userEvent.click(
    screen.getByRole('button', {
      name: fill(zhCN.serviceAccounts.manageAria, {
        name: ACCOUNT.display_name,
      }),
    }),
  )
  const panel = await screen.findByRole('dialog', {
    name: ACCOUNT.display_name,
  })
  await within(panel).findByLabelText(zhCN.serviceAccounts.name.label)
  return panel
}

describe('ServiceAccountsPage focus in Chromium', () => {
  it('keeps the detail panel focus trap holding over a hidden page', async () => {
    await page.viewport(1280, 900)
    await openPage()
    const panel = await openDetail()
    expect(
      screen.getByRole('table', { hidden: true }).closest('[inert]'),
    ).not.toBeNull()
    await walkFocusTrap(panel, '{Tab}')
    await walkFocusTrap(panel, '{Shift>}{Tab}{/Shift}')
  })

  it('returns focus to the delete control after the confirmation closes', async () => {
    await page.viewport(1280, 900)
    await openPage()
    const panel = await openDetail()
    const remove = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.delete.button,
    })
    await userEvent.click(remove)
    const dialog = await screen.findByRole('dialog', {
      name: fill(zhCN.serviceAccounts.delete.confirmTitle, {
        name: ACCOUNT.display_name,
      }),
    })
    await userEvent.click(
      within(dialog).getByRole('button', { name: zhCN.common.cancel }),
    )
    await waitFor(() => {
      expect(
        remove,
        `focus after the confirmation closed; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
  })

  it('returns focus to the status toggle when the step-up challenge is cancelled', async () => {
    await page.viewport(1280, 900)
    const refused = deferred<AdminServiceAccount>()
    const session: AuthSession = {
      ...createStepUpSession(),
      startAuthenticatedFlow: () => parkedFlow(),
    }
    await openPage(
      { setServiceAccountStatus: () => refused.promise },
      session,
    )
    const panel = await openDetail()
    const toggle = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.status.submitActive,
    })
    await userEvent.click(toggle)
    await userEvent.click(
      await screen.findByRole('button', {
        name: zhCN.serviceAccounts.status.disableConfirm.confirmLabel,
      }),
    )
    await waitFor(() =>
      expect(within(toggle).getByRole('progressbar')).toBeInTheDocument(),
    )
    refused.reject(STEP_UP_REFUSAL)
    const challenge = await screen.findByRole('dialog', {
      name: zhCN.stepUp.title,
    })
    await waitFor(() =>
      expect(toggle).not.toHaveAttribute('aria-disabled', 'true'),
    )
    await userEvent.click(
      within(challenge).getByRole('button', { name: zhCN.common.cancel }),
    )
    await waitFor(() => {
      expect(
        toggle,
        `focus after the step-up challenge closed; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
  })

  it('keeps focus on the display-name save through its write', async () => {
    await page.viewport(1280, 900)
    const written = deferred<AdminServiceAccount>()
    await openPage({ patchServiceAccount: () => written.promise })
    const panel = await openDetail()
    const field = within(panel).getByLabelText(zhCN.serviceAccounts.name.label)
    await userEvent.clear(field)
    await userEvent.type(field, 'Renamed')
    const save = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.name.submit,
    })
    await userEvent.click(save)
    await waitFor(() =>
      expect(within(save).getByRole('progressbar')).toBeInTheDocument(),
    )
    await nextFrame()
    expect(
      save,
      `focus while the write is in flight; document.activeElement is ${describeActiveElement()}`,
    ).toHaveFocus()

    written.resolve({ ...ACCOUNT, display_name: 'Renamed' })
    await waitFor(() =>
      expect(within(save).queryByRole('progressbar')).not.toBeInTheDocument(),
    )
    await waitFor(() => {
      expect(
        save,
        `focus after the write settled; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
  })

  it('keeps focus on the status toggle through its write', async () => {
    await page.viewport(1280, 900)
    const written = deferred<AdminServiceAccount>()
    await openPage({ setServiceAccountStatus: () => written.promise })
    const panel = await openDetail()
    const toggle = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.status.submitActive,
    })
    await userEvent.click(toggle)
    await userEvent.click(
      await screen.findByRole('button', {
        name: zhCN.serviceAccounts.status.disableConfirm.confirmLabel,
      }),
    )
    await waitFor(() =>
      expect(within(toggle).getByRole('progressbar')).toBeInTheDocument(),
    )
    await nextFrame()
    expect(
      toggle,
      `focus while the write is in flight; document.activeElement is ${describeActiveElement()}`,
    ).toHaveFocus()

    written.resolve({ ...ACCOUNT, status: 'disabled' })
    await waitFor(() =>
      expect(within(toggle).queryByRole('progressbar')).not.toBeInTheDocument(),
    )
    await waitFor(() => {
      expect(
        toggle,
        `focus after the write settled; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
  })

  it('returns focus to the panel close control after the discard dialog closes', async () => {
    await page.viewport(1280, 900)
    await openPage()
    const panel = await openDetail()
    await userEvent.type(
      within(panel).getByLabelText(zhCN.serviceAccounts.secrets.labelLabel),
      'ci',
    )
    await userEvent.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.secrets.issue,
      }),
    )
    await within(panel).findByText('one-time-secret-value')
    const close = within(panel).getByRole('button', {
      name: fill(zhCN.serviceAccounts.detail.closeAria, {
        name: ACCOUNT.display_name,
      }),
    })
    await userEvent.click(close)
    const discard = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.secrets.discardTitle,
    })
    await userEvent.click(
      within(discard).getByRole('button', {
        name: zhCN.serviceAccounts.secrets.discardCancel,
      }),
    )
    await waitFor(() => {
      expect(
        close,
        `focus after the discard dialog closed; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
  })

  it('moves focus to the secrets heading after confirming the one-time panel close', async () => {
    await page.viewport(1280, 900)
    await openPage()
    const panel = await openDetail()
    await userEvent.type(
      within(panel).getByLabelText(zhCN.serviceAccounts.secrets.labelLabel),
      'ci',
    )
    await userEvent.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.secrets.issue,
      }),
    )
    await within(panel).findByText('one-time-secret-value')
    await userEvent.click(
      within(panel).getByRole('button', {
        name: fill(zhCN.serviceAccounts.secrets.closeAria, {
          account: ACCOUNT.display_name,
          label: 'ci',
        }),
      }),
    )
    const discard = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.secrets.discardTitle,
    })
    await userEvent.click(
      within(discard).getByRole('button', {
        name: zhCN.serviceAccounts.secrets.discardConfirm,
      }),
    )
    await waitFor(() => {
      expect(
        document.activeElement,
        `document.activeElement is ${describeActiveElement()}`,
      ).toBe(
        within(panel).getByRole('heading', {
          level: 3,
          name: zhCN.serviceAccounts.secrets.title,
        }),
      )
    })
    expect(panel).toBeVisible()
  })

  it('keeps focus on the delete button through its write after ticking the acknowledgement', async () => {
    await page.viewport(1280, 900)
    const written = deferred<void>()
    await openPage({ deleteServiceAccount: () => written.promise })
    const panel = await openDetail()
    const remove = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.delete.button,
    })
    await userEvent.click(remove)
    const dialog = await screen.findByRole('dialog', {
      name: fill(zhCN.serviceAccounts.delete.confirmTitle, {
        name: ACCOUNT.display_name,
      }),
    })
    await userEvent.click(
      within(dialog).getByRole('checkbox', {
        name: zhCN.common.acknowledgeIrreversible,
      }),
    )
    await userEvent.click(
      within(dialog).getByRole('button', {
        name: zhCN.serviceAccounts.delete.confirmLabel,
      }),
    )
    await waitFor(() =>
      expect(within(remove).getByRole('progressbar')).toBeInTheDocument(),
    )
    await nextFrame()
    expect(
      remove,
      `focus while the delete runs; document.activeElement is ${describeActiveElement()}`,
    ).toHaveFocus()

    written.resolve()
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: ACCOUNT.display_name }),
      ).toBeNull(),
    )
    await waitFor(() => {
      expect(
        screen.getByRole('group', { name: zhCN.serviceAccounts.listRegion }),
        `focus after the deleted row left; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
  })

  it('returns focus to New after each discarded create panel cycle', async () => {
    await page.viewport(1280, 900)
    await openPage()
    const create = screen.getByRole('button', {
      name: zhCN.serviceAccounts.createButton,
    })
    for (let cycle = 0; cycle < 2; cycle += 1) {
      await userEvent.click(create)
      const panel = await screen.findByRole('dialog', {
        name: zhCN.serviceAccounts.create.title,
      })
      await userEvent.type(
        within(panel).getByLabelText(
          zhCN.serviceAccounts.create.displayNameLabel,
        ),
        'Draft',
      )
      await userEvent.click(
        within(panel).getByRole('button', { name: PANEL_CLOSE_LABEL }),
      )
      const discard = await screen.findByRole('dialog', {
        name: zhCN.serviceAccounts.create.discardTitle,
      })
      await userEvent.click(
        within(discard).getByRole('button', {
          name: zhCN.serviceAccounts.create.discardConfirm,
        }),
      )
      await waitFor(() =>
        expect(
          screen.queryByRole('dialog', {
            name: zhCN.serviceAccounts.create.title,
          }),
        ).toBeNull(),
      )
      await waitFor(() => {
        expect(
          create,
          `focus after create cycle ${cycle}; document.activeElement is ${describeActiveElement()}`,
        ).toHaveFocus()
      })
    }
  })

  it('keeps focus on the enable control after a service account disable settles', async () => {
    await page.viewport(1280, 900)
    const written = deferred<AdminServiceAccount>()
    let current = ACCOUNT
    await openPage({
      setServiceAccountStatus: async (input) => {
        current = { ...ACCOUNT, status: input.status }
        await written.promise
        return current
      },
      getServiceAccount: () => Promise.resolve(current),
    })
    const panel = await openDetail()
    const toggle = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.status.submitActive,
    })
    await userEvent.click(toggle)
    await userEvent.click(
      await screen.findByRole('button', {
        name: zhCN.serviceAccounts.status.disableConfirm.confirmLabel,
      }),
    )
    await waitFor(() =>
      expect(within(toggle).getByRole('progressbar')).toBeInTheDocument(),
    )
    written.resolve({ ...ACCOUNT, status: 'disabled' })
    const enable = await within(panel).findByRole('button', {
      name: zhCN.serviceAccounts.status.submitDisabled,
    })
    await waitFor(() => expect(enable).toHaveFocus())
  })

  it('keeps focus on the issue control through its write', async () => {
    await page.viewport(1280, 900)
    const written = deferred<AdminServiceSecretIssued>()
    await openPage({
      createServiceSecret: () => written.promise,
    })
    const panel = await openDetail()
    const issue = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.secrets.issue,
    })
    await userEvent.click(issue)
    await waitFor(() =>
      expect(within(issue).getByRole('progressbar')).toBeInTheDocument(),
    )
    await nextFrame()
    expect(issue).toHaveFocus()
    written.resolve(
      serviceSecretFixture({
        id: 'secret-1',
        label: 'ci',
        issued_by_name: undefined,
        issued_by_username: undefined,
        secret: 'one-time',
      }),
    )
    await waitFor(() =>
      expect(within(issue).queryByRole('progressbar')).not.toBeInTheDocument(),
    )
    await waitFor(() => expect(issue).toHaveFocus())
  })

  it('keeps focus on the revoke control while busy and moves it to the next row when revoked', async () => {
    await page.viewport(1280, 900)
    let rows: AdminServiceSecret[] = [
      { ...secretFixture(), id: 'sec-1', label: 'ci', status: 'active' },
      { ...secretFixture(), id: 'sec-2', label: 'deploy', status: 'active' },
    ]
    let resolveRevoke!: () => void
    await openPage({
      listServiceSecrets: () => Promise.resolve([...rows]),
      revokeServiceSecret: () =>
        new Promise<void>((resolve) => {
          resolveRevoke = () => {
            rows = rows.map((row) =>
              row.id === 'sec-1' ? { ...row, status: 'revoked' } : row,
            )
            resolve()
          }
        }),
    })
    const panel = await openDetail()
    const revokeCi = await within(panel).findByRole('button', {
      name: fill(zhCN.serviceAccounts.secrets.revokeAria, { label: 'ci' }),
    })
    const revokeDeploy = within(panel).getByRole('button', {
      name: fill(zhCN.serviceAccounts.secrets.revokeAria, { label: 'deploy' }),
    })
    await userEvent.click(revokeCi)
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.secrets.revokeTitle,
    })
    await userEvent.click(
      within(dialog).getByRole('button', {
        name: zhCN.serviceAccounts.secrets.revokeConfirm,
      }),
    )
    await waitFor(() =>
      expect(within(revokeCi).getByRole('progressbar')).toBeInTheDocument(),
    )
    await waitFor(() => expect(revokeCi).toHaveFocus())
    resolveRevoke()
    await waitFor(() =>
      expect(
        within(panel).queryByRole('button', {
          name: fill(zhCN.serviceAccounts.secrets.revokeAria, { label: 'ci' }),
        }),
      ).toBeNull(),
    )
    await waitFor(() => expect(revokeDeploy).toHaveFocus())
  })

  it('keeps focus on the bind control through its write and on the unbind control after removal', async () => {
    await page.viewport(1280, 900)
    const session: AuthSession = createStepUpSession({
      ...AUTHENTICATED_SNAPSHOT,
      permissionSets: {
        system: ['authz.role.read', 'authz.role.manage'],
        tenant: null,
      },
    })
    attachSession(session)
    let bindings: Array<{
      readonly tenant: string
      readonly account: string
      readonly role: string
      readonly granted_at: string
    }> = []
    let resolveBind!: () => void
    let resolveUnbind!: () => void
    await openPage(
      {
        listRoles: () =>
          Promise.resolve([
            {
              tenant: 'system',
              role: 'ops',
              builtin: false,
              description: '',
              permission_count: 0,
              member_count: null,
              can_manage: true,
              created_at: '2026-01-01T00:00:00Z',
            },
            {
              tenant: 'system',
              role: 'admin',
              builtin: false,
              description: '',
              permission_count: 0,
              member_count: null,
              can_manage: true,
              created_at: '2026-01-01T00:00:00Z',
            },
          ]),
        listAccountBindings: () => Promise.resolve([...bindings]),
        bindRole: (input) =>
          new Promise<void>((resolve) => {
            resolveBind = () => {
              bindings = [
                ...bindings,
                {
                  tenant: input.tenant,
                  account: input.account,
                  role: input.role,
                  granted_at: '2026-10-15T12:00:00Z',
                },
              ]
              resolve()
            }
          }),
        unbindRole: (input) =>
          new Promise<void>((resolve) => {
            resolveUnbind = () => {
              bindings = bindings.filter((row) => row.role !== input.role)
              resolve()
            }
          }),
      },
      session,
    )
    const panel = await openDetail()
    const select = await within(panel).findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await userEvent.click(select)
    await userEvent.click(await screen.findByRole('option', { name: /^ops\b/ }))
    const bind = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.roles.bind,
    })
    await userEvent.click(bind)
    await waitFor(() =>
      expect(within(bind).getByRole('progressbar')).toBeInTheDocument(),
    )
    await waitFor(() => expect(bind).toHaveFocus())
    resolveBind()
    await waitFor(() =>
      expect(within(bind).queryByRole('progressbar')).not.toBeInTheDocument(),
    )
    await waitFor(() => expect(bind).toHaveFocus())

    // Bind admin as well, then unbind ops and expect focus on admin's control.
    await userEvent.click(select)
    await userEvent.click(await screen.findByRole('option', { name: /^admin\b/ }))
    await userEvent.click(bind)
    await waitFor(() => expect(resolveBind).toBeDefined())
    resolveBind()
    await waitFor(() =>
      expect(
        within(panel).getByRole('button', {
          name: fill(zhCN.serviceAccounts.roles.unbindAria, { role: 'admin' }),
        }),
      ).toBeInTheDocument(),
    )
    const unbindOps = within(panel).getByRole('button', {
      name: fill(zhCN.serviceAccounts.roles.unbindAria, { role: 'ops' }),
    })
    const unbindAdmin = within(panel).getByRole('button', {
      name: fill(zhCN.serviceAccounts.roles.unbindAria, { role: 'admin' }),
    })
    await userEvent.click(unbindOps)
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.roles.unbindTitle,
    })
    await userEvent.click(
      within(dialog).getByRole('button', {
        name: zhCN.serviceAccounts.roles.unbindConfirm,
      }),
    )
    await waitFor(() =>
      expect(within(unbindOps).getByRole('progressbar')).toBeInTheDocument(),
    )
    await waitFor(() => expect(unbindOps).toHaveFocus())
    resolveUnbind()
    await waitFor(() => expect(unbindAdmin).toHaveFocus())
  })
})

describe('ServiceAccountsPage layout in Chromium', () => {
  it('shows the identifier column and its full-value copy control at 1512 x 982', async () => {
    await page.viewport(1512, 982)
    const fullId = 'sa-abcdef123456'
    await openPage({
      listServiceAccounts: () =>
        Promise.resolve({
          entries: [
            serviceAccountFixture({
              id: fullId,
              display_name: ACCOUNT.display_name,
            }),
          ],
          next_cursor: '',
        }),
    })
    expect(
      screen.getByRole('columnheader', {
        name: zhCN.serviceAccounts.column.identifier,
      }),
    ).toBeVisible()
    const cell = screen.getByText(fullId.slice(0, 8))
    expect(cell).toBeVisible()
    expect(cell.closest('td')).toHaveAttribute('title', fullId)
    expect(
      screen.getByRole('button', {
        name: fill(COPY_VALUE_TEMPLATE, { value: fullId }),
      }),
    ).toBeVisible()
  })

  it('opens the create panel at the 36rem width tier', async () => {
    await page.viewport(1200, 900)
    await openPage()
    await userEvent.click(
      screen.getByRole('button', { name: zhCN.serviceAccounts.createButton }),
    )
    const panel = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.create.title,
    })
    await waitFor(() =>
      expect(panel.getBoundingClientRect().width).toBeGreaterThan(0),
    )
    const width = panel.getBoundingClientRect().width
    expect(width).toBeGreaterThanOrEqual(560)
    expect(width).toBeLessThanOrEqual(592)
    expect(width).toBeLessThan(document.documentElement.clientWidth)
  })

  it('gives every detail section a bold h3 heading and divides the sections', async () => {
    await page.viewport(1512, 982)
    await openPage()
    const panel = await openDetail()
    const headings = [
      zhCN.serviceAccounts.name.title,
      zhCN.serviceAccounts.status.title,
      zhCN.serviceAccounts.roles.title,
      zhCN.serviceAccounts.secrets.title,
      zhCN.serviceAccounts.delete.title,
    ]
    const bodyWeight = Number(
      getComputedStyle(
        within(panel).getByText(zhCN.serviceAccounts.status.active),
      ).fontWeight,
    )
    for (const name of headings) {
      const heading = within(panel).getByRole('heading', {
        level: 3,
        name,
      })
      expect(heading).toBeVisible()
      expect(Number(getComputedStyle(heading).fontWeight)).toBeGreaterThan(
        bodyWeight,
      )
    }
    expect(panel.querySelectorAll('hr')).toHaveLength(headings.length - 1)
  })

  it('keeps the unselected role label clear of the placeholder text', async () => {
    await page.viewport(1280, 900)
    const session = createStepUpSession({
      ...AUTHENTICATED_SNAPSHOT,
      permissionSets: {
        system: ['authz.role.read', 'authz.role.manage'],
        tenant: null,
      },
    })
    attachSession(session)
    await openPage(
      {
        listRoles: () =>
          Promise.resolve([
            {
              tenant: 'system',
              role: 'ops',
              builtin: false,
              description: '',
              permission_count: 0,
              member_count: null,
              can_manage: true,
              created_at: '2026-01-01T00:00:00Z',
            },
          ]),
        listAccountBindings: () => Promise.resolve([]),
      },
      session,
    )
    const panel = await openDetail()
    const combobox = await within(panel).findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    const roleLabel = combobox
      .closest('.MuiFormControl-root')
      ?.querySelector<HTMLElement>('.MuiInputLabel-root')
    if (roleLabel === null || roleLabel === undefined) {
      throw new Error('the role select rendered no label')
    }
    const placeholder = within(combobox).getByText(
      zhCN.serviceAccounts.roles.roleNone,
    )
    const labelRect = roleLabel.getBoundingClientRect()
    const range = document.createRange()
    range.selectNodeContents(placeholder)
    const placeholderRect = range.getBoundingClientRect()
    expect(placeholderRect.width).toBeGreaterThan(0)
    expect(
      labelRect.bottom <= placeholderRect.top ||
        labelRect.top >= placeholderRect.bottom ||
        labelRect.right <= placeholderRect.left ||
        labelRect.left >= placeholderRect.right,
      `the role label and placeholder overlap: label ${JSON.stringify(labelRect)}, placeholder ${JSON.stringify(placeholderRect)}`,
    ).toBe(true)
  })

  it('keeps the detail header rows and buttons inside the panel at 390 x 844', async () => {
    await page.viewport(390, 844)
    await openPage()
    const panel = await openDetail()
    await waitFor(() =>
      expect(panel.getBoundingClientRect().width).toBeGreaterThan(0),
    )
    expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(
      document.documentElement.clientWidth + 1,
    )
    const panelRect = panel.getBoundingClientRect()
    const controls = [
      ...panel.querySelectorAll('dt'),
      ...panel.querySelectorAll('dd'),
      ...panel.querySelectorAll('button'),
    ]
    expect(controls.length).toBeGreaterThan(0)
    for (const element of controls) {
      const rect = element.getBoundingClientRect()
      if (rect.width === 0 && rect.height === 0) {
        continue
      }
      expect(
        rect.left,
        `${element.tagName} "${element.textContent ?? ''}" starts left of the panel`,
      ).toBeGreaterThanOrEqual(panelRect.left - 1)
      expect(
        rect.right,
        `${element.tagName} "${element.textContent ?? ''}" ends right of the panel`,
      ).toBeLessThanOrEqual(panelRect.right + 1)
    }
  })

  it('centres the display-name save on its field at 1512 x 982', async () => {
    await page.viewport(1512, 982)
    await openPage()
    const panel = await openDetail()
    await document.fonts.ready
    const save = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.name.submit,
    })
    expectActionCenteredOnInputs([zhCN.serviceAccounts.name.label], save, panel)
  })

  it('keeps the display-name and secret-label labels on the outline of their empty boxes', async () => {
    await page.viewport(1512, 982)
    await openPage()
    const panel = await openDetail()
    const name = within(panel).getByLabelText(zhCN.serviceAccounts.name.label)
    await userEvent.clear(name)
    name.blur()
    await nextFrame()
    expectLabelsOnOutline(
      [zhCN.serviceAccounts.name.label, zhCN.serviceAccounts.secrets.labelLabel],
      panel,
    )
  })

  it('gives the display-name field a full line and puts its save below it at the right at 390 x 844', async () => {
    await page.viewport(390, 844)
    await openPage()
    const panel = await openDetail()
    await document.fonts.ready
    const labels = [zhCN.serviceAccounts.name.label]
    const save = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.name.submit,
    })
    expectStackedFilterRow(labels, save, panel)
    expectActionAtRowEnd(labels, save, panel)
  })
})

const SECRET_INSTANT_VIEWPORTS = [
  { width: 1280, height: 900, issuer: true },
  { width: 2560, height: 1440, issuer: true },
  { width: 390, height: 844, issuer: false },
] as const

function escapePattern(text: string): RegExp {
  return new RegExp(escapeRegExp(text))
}

const SECRET_ROWS: readonly AdminServiceSecret[] = [
  {
    ...secretFixture(),
    id: 'sec-1',
    label: 'ci',
    issued_by_name: 'Operator',
    issued_by_username: 'operator',
    created_at: '2026-10-13T09:30:00Z',
    expires_at: null,
    last_used_at: null,
    status: 'active',
  },
  {
    ...secretFixture(),
    id: 'sec-2',
    label: 'deploy',
    issued_by_name: 'Build master',
    created_at: '2026-10-14T08:00:00Z',
    expires_at: '2099-01-01T00:00:00Z',
    last_used_at: '2026-10-16T13:00:00Z',
    status: 'expired',
  },
]

function shownInstant(instant: string): string {
  return formatInstant(instant, 'zh-CN', { timeZone: 'UTC' })
}

async function openSecretRowsPanel(): Promise<HTMLElement> {
  const operations = createAdminOperations(
    makeAdminBackend({
      listServiceAccounts: () =>
        Promise.resolve({ entries: [ACCOUNT], next_cursor: '' }),
      getServiceAccount: () => Promise.resolve(ACCOUNT),
      listServiceSecrets: () => Promise.resolve(SECRET_ROWS),
    }),
  )
  renderWithProviders(<ServiceAccountsPage />, {
    operations,
    timeZone: 'UTC',
  })
  await screen.findByText(ACCOUNT.display_name)
  const panel = await openDetail()
  await within(panel).findByText('ci')
  return panel
}

/** The distinct line tops the characters of `value` occupy inside `line`. */
function linesOccupiedBy(line: HTMLElement, value: string): number {
  const walker = document.createTreeWalker(line, NodeFilter.SHOW_TEXT)
  for (let node = walker.nextNode(); node !== null; node = walker.nextNode()) {
    const text = node.textContent ?? ''
    const start = text.indexOf(value)
    if (start < 0) {
      continue
    }
    const range = document.createRange()
    range.setStart(node, start)
    range.setEnd(node, start + value.length)
    const tops = new Set(
      Array.from(range.getClientRects(), (rect) => Math.round(rect.top)),
    )
    return tops.size
  }
  throw new Error(`no text node of the line holds "${value}"`)
}

describe('ServiceAccountsPage secret instants in the detail panel', () => {
  it.each(SECRET_INSTANT_VIEWPORTS)(
    'shows every secret instant and status at $width x $height',
    async ({ width, height, issuer }) => {
      await page.viewport(width, height)
      const panel = await openSecretRowsPanel()
      const shown = shownInstant
      const visible = [
        within(panel).getByText('ci'),
        within(panel).getByText('deploy'),
        within(panel).getByText(escapePattern(shown('2026-10-13T09:30:00Z'))),
        within(panel).getByText(escapePattern(shown('2026-10-14T08:00:00Z'))),
        within(panel).getByText(
          escapePattern(zhCN.serviceAccounts.secrets.neverExpires),
        ),
        within(panel).getByText(escapePattern(shown('2099-01-01T00:00:00Z'))),
        within(panel).getByText(
          escapePattern(zhCN.serviceAccounts.secrets.neverUsed),
        ),
        within(panel).getByText(escapePattern(shown('2026-10-16T13:00:00Z'))),
        within(panel).getByText(zhCN.serviceAccounts.secrets.status.active),
        within(panel).getByText(zhCN.serviceAccounts.secrets.status.expired),
      ]
      for (const element of visible) {
        expect(element).toBeVisible()
      }
      if (issuer) {
        expect(within(panel).getByText('Operator (operator)')).toBeVisible()
        expect(within(panel).getByText('Build master')).toBeVisible()
      }
    },
  )

  it('keeps each instant value on one line at 390 x 844', async () => {
    await page.viewport(390, 844)
    const panel = await openSecretRowsPanel()
    const lines: readonly [string, string][] = [
      [
        zhCN.serviceAccounts.secrets.column.created,
        shownInstant('2026-10-13T09:30:00Z'),
      ],
      [
        zhCN.serviceAccounts.secrets.column.created,
        shownInstant('2026-10-14T08:00:00Z'),
      ],
      [
        zhCN.serviceAccounts.secrets.column.expires,
        shownInstant('2099-01-01T00:00:00Z'),
      ],
      [
        zhCN.serviceAccounts.secrets.column.lastUsed,
        shownInstant('2026-10-16T13:00:00Z'),
      ],
    ]
    for (const [name, value] of lines) {
      const text = fill(zhCN.serviceAccounts.secrets.instant, { name, value })
      const line = Array.from(panel.querySelectorAll('div')).find(
        (candidate) => candidate.textContent === text,
      )
      if (line === undefined) {
        throw new Error(`no line reads "${text}"`)
      }
      expect(linesOccupiedBy(line, value), text).toBe(1)
    }
  })
})

describe('ServiceAccountsPage pager containment in Chromium', () => {
  for (const language of ['en-US', 'zh-CN'] as const) {
    it(`keeps the pager inside its column at 390×844 in ${language}`, async () => {
      await page.viewport(390, 844)
      const operations = createAdminOperations(
        makeAdminBackend({
          listServiceAccounts: () =>
            Promise.resolve({ entries: [ACCOUNT], next_cursor: '' }),
          getServiceAccount: () => Promise.resolve(ACCOUNT),
        }),
      )
      const { container } = renderWithProviders(<ServiceAccountsPage />, {
        operations,
        language,
      })

      await screen.findByText(ACCOUNT.display_name)
      await expectPagerInside((pager) => [
        pager.parentElement,
        container.firstElementChild as HTMLElement | null,
      ])
    })
  }
})
