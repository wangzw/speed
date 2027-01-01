import { afterEach, describe, expect, it, vi } from 'vitest'
import { waitForCondition } from '@speed/test-utils/wait'
import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { buttonClasses } from '@mui/material/Button'
import { attachSession } from '@speed/auth-core'
import { ServiceAccountsPage } from './ServiceAccountsPage.js'
import type {
  AdminServiceAccount,
  AdminSetServiceAccountStatusInput,
  AdminPatchServiceAccountInput,
} from './operations.js'
import type { AdminBackend } from '../test-utils/operations.js'
import {
  createAdminOperations,
  makeAdminBackend,
  profileFixture,
  serviceAccountFixture,
  serviceSecretFixture,
  tenantFixture,
} from '../test-utils/operations.js'
import { renderWithProviders } from '../test-utils/render.js'
import { OrganizationAdminProvider } from './OrganizationAdminProvider.js'
import { organizationAdminRoutes } from './organization-routes.js'
import {
  AUTHENTICATED_SNAPSHOT,
  createStepUpSession,
} from '../test-utils/session.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import { enableThemeExitDuration } from '../test-utils/motion.js'
import {
  COPY_VALUE_TEMPLATE,
  NEXT_PAGE_LABEL,
  PANEL_CLOSE_LABEL,
  PREVIOUS_PAGE_LABEL,
  UNKNOWN_TOTAL_LABEL,
  fill,
  stepUpRefusal,
} from '../test-utils/accounts-page.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const ACCOUNT = serviceAccountFixture({
  id: 'sa-1',
  tenant: 'system',
  display_name: 'Build agent',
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

interface Seeded {
  readonly operations: ReturnType<typeof createAdminOperations>
  readonly base: AdminBackend
}

async function seeded(
  overrides: (base: AdminBackend) => Partial<AdminBackend> = () => ({}),
  tenant?: string,
): Promise<Seeded> {
  const base = makeAdminBackend()
  if (tenant === undefined) {
    await base.createServiceAccount({ display_name: ACCOUNT.display_name })
  } else {
    await base.createTenantServiceAccount({
      tenant,
      display_name: ACCOUNT.display_name,
    })
  }
  const backend = makeAdminBackend({ ...base, ...overrides(base) })
  return { operations: createAdminOperations(backend), base }
}

async function openDetail(
  user: ReturnType<typeof userEvent.setup>,
  name = ACCOUNT.display_name,
): Promise<HTMLElement> {
  await user.click(
    screen.getByRole('button', {
      name: fill(zhCN.serviceAccounts.manageAria, { name }),
    }),
  )
  return screen.findByRole('dialog', { name })
}

function headerCreateButton(): HTMLElement {
  return within(screen.getByRole('banner')).getByRole('button', {
    name: zhCN.serviceAccounts.createButton,
  })
}

function listRegion(): HTMLElement {
  return screen.getByRole('group', {
    name: zhCN.serviceAccounts.listRegion,
  })
}

function emptyCreateButton(): HTMLElement {
  return within(listRegion()).getByRole('button', {
    name: zhCN.serviceAccounts.createButton,
  })
}

async function confirmOnce(
  user: ReturnType<typeof userEvent.setup>,
): Promise<void> {
  const dialog = await screen.findByRole('dialog', {
    name: fill(zhCN.serviceAccounts.delete.confirmTitle, {
      name: ACCOUNT.display_name,
    }),
  })
  await user.click(
    within(dialog).getByRole('checkbox', {
      name: zhCN.common.acknowledgeIrreversible,
    }),
  )
  await user.click(
    within(dialog).getByRole('button', {
      name: zhCN.serviceAccounts.delete.confirmLabel,
    }),
  )
}

afterEach(() => {
  attachSession(createStepUpSession(AUTHENTICATED_SNAPSHOT))
})

function watchSuccessDuringPanel(successText: string, panelName: string) {
  let appeared = false
  const check = () => {
    const panel = screen.queryByRole('dialog', {
      name: panelName,
      hidden: true,
    })
    if (panel !== null && screen.queryByText(successText) !== null) {
      appeared = true
    }
  }
  const observer = new MutationObserver(check)
  observer.observe(document.body, {
    subtree: true,
    childList: true,
    characterData: true,
  })
  check()
  return { stop: () => observer.disconnect(), appeared: () => appeared }
}

function watchCreateFollowUp(
  panelName: string,
  detailName: string,
  successText: string,
) {
  let appeared = false
  const check = () => {
    const panel = screen.queryByRole('dialog', {
      name: panelName,
      hidden: true,
    })
    if (panel === null) {
      return
    }
    const detail = screen.queryByRole('dialog', {
      name: detailName,
      hidden: true,
    })
    if (detail !== null || screen.queryByText(successText) !== null) {
      appeared = true
    }
  }
  const observer = new MutationObserver(check)
  observer.observe(document.body, {
    subtree: true,
    childList: true,
    characterData: true,
  })
  check()
  return { stop: () => observer.disconnect(), appeared: () => appeared }
}

function watchDetailResultFrames(detailName: string, successText: string) {
  const frames: boolean[] = []
  const check = () => {
    const detail = screen.queryByRole('dialog', {
      name: detailName,
      hidden: true,
    })
    if (detail === null) {
      return
    }
    const hasSuccess = (detail.textContent ?? '').includes(successText)
    if (
      frames.length === 0 ||
      frames[frames.length - 1] !== hasSuccess
    ) {
      frames.push(hasSuccess)
    }
  }
  const observer = new MutationObserver(check)
  observer.observe(document.body, {
    subtree: true,
    childList: true,
    characterData: true,
  })
  check()
  return { stop: () => observer.disconnect(), frames }
}

describe('ServiceAccountsPage', () => {
  it('platform mode renders no tenant selector and issues no roster or tenant read', async () => {
    const listTenants = vi.fn(() => Promise.resolve([]))
    const listServiceAccounts = vi.fn(() =>
      Promise.resolve({ entries: [ACCOUNT], next_cursor: '' }),
    )
    const listTenantServiceAccounts = vi.fn(() =>
      Promise.resolve({ entries: [], next_cursor: '' }),
    )
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants,
        listServiceAccounts,
        listTenantServiceAccounts,
      }),
    )
    renderWithProviders(<ServiceAccountsPage />, { operations })
    expect(await screen.findByText(ACCOUNT.display_name)).toBeInTheDocument()
    expect(screen.queryByRole('combobox')).toBeNull()
    expect(
      screen.getByRole('button', { name: zhCN.common.refresh }),
    ).toBeInTheDocument()
    expect(listServiceAccounts).toHaveBeenCalled()
    expect(listTenants).not.toHaveBeenCalled()
    expect(listTenantServiceAccounts).not.toHaveBeenCalled()
  })

  it('tenant mode issues no platform read and renders no refresh action', async () => {
    const listServiceAccounts = vi.fn(() =>
      Promise.resolve({ entries: [], next_cursor: '' }),
    )
    const listTenantServiceAccounts = vi.fn(
      (tenant: string) => {
        void tenant
        return Promise.resolve({
          entries: [{ ...ACCOUNT, tenant: 'acme' }],
          next_cursor: '',
        })
      },
    )
    const operations = createAdminOperations(
      makeAdminBackend({
        listServiceAccounts,
        listTenantServiceAccounts,
      }),
    )
    renderWithProviders(
      <OrganizationAdminProvider
        tenant="acme"
        operations={operations}
        hasFeature={() => true}
        routes={organizationAdminRoutes}
      >
        <ServiceAccountsPage tenant="acme" />
      </OrganizationAdminProvider>,
      { operations },
    )
    expect(await screen.findByText(ACCOUNT.display_name)).toBeInTheDocument()
    expect(screen.queryByRole('combobox')).toBeNull()
    expect(
      screen.queryByRole('button', { name: zhCN.common.refresh }),
    ).toBeNull()
    expect(listTenantServiceAccounts).toHaveBeenCalledWith('acme', {
      limit: 100,
    })
    expect(listServiceAccounts).not.toHaveBeenCalled()
  })

  it('states no range when the page holds no rows', async () => {
    const listServiceAccounts = vi.fn(() =>
      Promise.resolve({ entries: [], next_cursor: '' }),
    )
    const operations = createAdminOperations(
      makeAdminBackend({ listServiceAccounts }),
    )
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await waitFor(() => {
      expect(listServiceAccounts).toHaveBeenCalled()
    })
    expect(
      (await screen.findAllByText(zhCN.serviceAccounts.empty.title)).length,
    ).toBeGreaterThan(0)
    expect(screen.queryByText(/\d+–\d+/)).not.toBeInTheDocument()
  })

  it('states the range of the single row the page holds', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listServiceAccounts: () =>
          Promise.resolve({ entries: [ACCOUNT], next_cursor: '' }),
      }),
    )
    renderWithProviders(<ServiceAccountsPage />, { operations })
    expect(await screen.findByText(ACCOUNT.display_name)).toBeInTheDocument()
    expect(
      screen.getByText(fill(UNKNOWN_TOTAL_LABEL, { from: '1', to: '1' })),
    ).toBeInTheDocument()
  })

  it('shows each account status in the table as a status tag', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listServiceAccounts: () =>
          Promise.resolve({
            entries: [
              serviceAccountFixture({
                id: 'sa-on',
                display_name: 'On agent',
                status: 'active',
              }),
              serviceAccountFixture({
                id: 'sa-off',
                display_name: 'Off agent',
                status: 'disabled',
              }),
              serviceAccountFixture({
                id: 'sa-odd',
                display_name: 'Odd agent',
                status: 'mystery' as never,
              }),
            ],
            next_cursor: '',
          }),
      }),
    )
    renderWithProviders(<ServiceAccountsPage />, { operations })
    const tagIn = async (name: string, label: string) => {
      const row = (await screen.findByText(name)).closest('tr')
      expect(row).not.toBeNull()
      return within(row as HTMLElement)
        .getByText(label)
        .closest('.MuiChip-root')
    }
    const on = await tagIn('On agent', zhCN.serviceAccounts.status.active)
    expect(on).not.toBeNull()
    expect(on!.className).toContain('MuiChip-colorSuccess')
    const off = await tagIn('Off agent', zhCN.serviceAccounts.status.disabled)
    expect(off).not.toBeNull()
    expect(off!.className).toContain('MuiChip-colorDefault')
    const odd = await tagIn('Odd agent', zhCN.serviceAccounts.status.other)
    expect(odd).not.toBeNull()
    expect(odd!.className).toContain('MuiChip-colorDefault')
  })

  it('shows the detail status as a status tag beside the toggle', async () => {
    const user = userEvent.setup()
    const { operations } = await seeded()
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    const tag = within(panel)
      .getByText(zhCN.serviceAccounts.status.active)
      .closest('.MuiChip-root')
    expect(tag).not.toBeNull()
    expect(tag!.className).toContain('MuiChip-colorSuccess')
    expect(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.status.submitActive,
      }),
    ).toBeInTheDocument()
  })

  it('pages the list with TablePager and no total count', async () => {
    const user = userEvent.setup()
    const listServiceAccounts = vi.fn(
      (query?: { readonly after?: string }) =>
        Promise.resolve(
          query?.after === undefined
            ? {
                entries: [serviceAccountFixture({ id: 'sa-1', display_name: 'Ada' })],
                next_cursor: 'sa-1',
              }
            : {
                entries: [
                  serviceAccountFixture({ id: 'sa-2', display_name: 'Grace' }),
                ],
                next_cursor: '',
              },
        ),
    )
    const operations = createAdminOperations(
      makeAdminBackend({ listServiceAccounts }),
    )
    renderWithProviders(<ServiceAccountsPage />, { operations })
    expect(await screen.findByText('Ada')).toBeInTheDocument()
    expect(
      screen.getByText(fill(UNKNOWN_TOTAL_LABEL, { from: '1', to: '1' })),
    ).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    expect(await screen.findByText('Grace')).toBeInTheDocument()
    expect(listServiceAccounts).toHaveBeenLastCalledWith({
      limit: 100,
      after: 'sa-1',
    })
  })

  it('explains what a service account is for and opens creation from the empty state', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenantServiceAccounts: () =>
          Promise.resolve({ entries: [], next_cursor: '' }),
      }),
    )
    renderWithProviders(
      <OrganizationAdminProvider
        tenant="acme"
        operations={operations}
        hasFeature={() => true}
        routes={organizationAdminRoutes}
      >
        <ServiceAccountsPage tenant="acme" />
      </OrganizationAdminProvider>,
      { operations },
    )
    expect(
      await screen.findByText(zhCN.serviceAccounts.empty.title),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.serviceAccounts.empty.description),
    ).toBeInTheDocument()
    expect(headerCreateButton()).toBeInTheDocument()
    const emptyCreate = emptyCreateButton()
    await user.click(emptyCreate)
    const panel = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.create.title,
    })
    expect(
      within(panel).getByText(zhCN.serviceAccounts.create.hint),
    ).toBeInTheDocument()
    await user.click(
      within(panel).getByRole('button', { name: PANEL_CLOSE_LABEL }),
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', {
          name: zhCN.serviceAccounts.create.title,
        }),
      ).toBeNull(),
    )
    await waitFor(() => expect(emptyCreate).toHaveFocus())
  })

  it('keeps the header create button the only solid action beside the empty state', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listServiceAccounts: () =>
          Promise.resolve({ entries: [], next_cursor: '' }),
      }),
    )
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(zhCN.serviceAccounts.empty.title)
    expect(headerCreateButton()).toHaveClass(buttonClasses.contained)
    expect(emptyCreateButton()).toHaveClass(buttonClasses.text)
    expect(emptyCreateButton()).not.toHaveClass(buttonClasses.contained)
  })

  it('keeps both pager directions inside the table card', async () => {
    const { operations } = await seeded()
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const card = listRegion().closest('.MuiCard-root')
    expect(card).not.toBeNull()
    for (const name of [PREVIOUS_PAGE_LABEL, NEXT_PAGE_LABEL]) {
      expect(
        screen.getByRole('button', { name }).closest('.MuiCard-root'),
        name,
      ).toBe(card)
    }
  })

  it('shows an identifier column whose copy control carries the full identifier', async () => {
    const user = userEvent.setup()
    const fullId = 'sa-abcdef123456'
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
    const operations = createAdminOperations(
      makeAdminBackend({
        listServiceAccounts: () =>
          Promise.resolve({
            entries: [
              serviceAccountFixture({ id: fullId, display_name: 'Build agent' }),
            ],
            next_cursor: '',
          }),
      }),
    )
    renderWithProviders(<ServiceAccountsPage />, { operations })
    const displayName = await screen.findByText('Build agent')
    const table = screen.getByRole('table')
    expect(
      within(table).getByRole('columnheader', {
        name: zhCN.serviceAccounts.column.identifier,
      }),
    ).toBeInTheDocument()
    expect(
      within(table).getByText(fullId.slice(0, 8)),
    ).toBeInTheDocument()
    const displayCell = displayName.closest('td')
    expect(displayCell).not.toBeNull()
    expect(
      within(displayCell as HTMLElement).queryByRole('button'),
    ).toBeNull()
    await user.click(
      within(table).getByRole('button', {
        name: fill(COPY_VALUE_TEMPLATE, { value: fullId }),
      }),
    )
    expect(writeText).toHaveBeenCalledWith(fullId)
  })

  it('creates an account from a display name, opens its detail with the result and focuses its row on close', async () => {
    enableThemeExitDuration()
    const user = userEvent.setup()
    const createdInputs: unknown[] = []
    const base = makeAdminBackend()
    const operations = createAdminOperations({
      ...base,
      createServiceAccount: async (input) => {
        createdInputs.push(input)
        return base.createServiceAccount(input)
      },
    })
    renderWithProviders(<ServiceAccountsPage />, { operations })
    expect(
      await screen.findByText(zhCN.serviceAccounts.empty.title),
    ).toBeInTheDocument()
    await user.click(emptyCreateButton())
    const panel = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.create.title,
    })
    expect(
      within(panel).getByText(
        fill(zhCN.serviceAccounts.create.hintPlatform, {
          organization: 'system',
        }),
      ),
    ).toBeInTheDocument()
    const submit = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.create.submit,
    })
    expect(submit).toHaveAttribute('aria-disabled', 'true')
    expect(submit).toHaveAccessibleDescription(
      zhCN.serviceAccounts.create.submitUnavailable,
    )
    await user.click(submit)
    await user.click(submit)
    expect(createdInputs).toEqual([])

    const field = within(panel).getByLabelText(
      zhCN.serviceAccounts.create.displayNameLabel,
    )
    await user.type(field, '   ')
    expect(submit).toHaveAttribute('aria-disabled', 'true')
    await user.clear(field)
    await user.type(field, 'Build agent')
    expect(submit).not.toHaveAttribute('aria-disabled', 'true')
    const success = fill(zhCN.serviceAccounts.create.created, {
      name: 'Build agent',
    })
    const followUp = watchCreateFollowUp(
      zhCN.serviceAccounts.create.title,
      'Build agent',
      success,
    )
    const resultFrames = watchDetailResultFrames('Build agent', success)
    await user.click(submit)
    expect(
      screen.getByRole('dialog', {
        name: zhCN.serviceAccounts.create.title,
      }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('dialog', { name: 'Build agent', hidden: true }),
    ).toBeNull()
    expect(screen.queryByText(success)).toBeNull()
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', {
          name: zhCN.serviceAccounts.create.title,
        }),
      ).toBeNull(),
    )
    followUp.stop()
    expect(followUp.appeared()).toBe(false)
    expect(createdInputs).toEqual([{ display_name: 'Build agent' }])
    const detail = await screen.findByRole('dialog', { name: 'Build agent' })
    expect(await within(detail).findByText(success)).toBeInTheDocument()
    resultFrames.stop()
    expect(resultFrames.frames[0]).toBe(false)
    expect(resultFrames.frames.at(-1)).toBe(true)
    expect(screen.getAllByText(success)).toHaveLength(1)
    expect(
      document.querySelector('[role="group"]')?.textContent ?? '',
    ).not.toContain(success)
    const manage = await screen.findByRole('button', {
      name: fill(zhCN.serviceAccounts.manageAria, { name: 'Build agent' }),
      hidden: true,
    })
    await user.click(
      within(detail).getByRole('button', {
        name: fill(zhCN.serviceAccounts.detail.closeAria, {
          name: 'Build agent',
        }),
      }),
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Build agent' }),
      ).toBeNull(),
    )
    await waitFor(() => expect(manage).toHaveFocus())
  })

  it('returns focus to the header create button when the created row is absent from the list', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listServiceAccounts: () =>
          Promise.resolve({ entries: [], next_cursor: '' }),
      }),
    )
    renderWithProviders(<ServiceAccountsPage />, { operations })
    expect(
      await screen.findByText(zhCN.serviceAccounts.empty.title),
    ).toBeInTheDocument()
    await user.click(emptyCreateButton())
    const panel = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.create.title,
    })
    await user.type(
      within(panel).getByLabelText(zhCN.serviceAccounts.create.displayNameLabel),
      'Build agent',
    )
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.create.submit,
      }),
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', {
          name: zhCN.serviceAccounts.create.title,
        }),
      ).toBeNull(),
    )
    const detail = await screen.findByRole('dialog', { name: 'Build agent' })
    await user.click(
      within(detail).getByRole('button', {
        name: fill(zhCN.serviceAccounts.detail.closeAria, {
          name: 'Build agent',
        }),
      }),
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Build agent' }),
      ).toBeNull(),
    )
    await waitFor(() => expect(headerCreateButton()).toHaveFocus())
  })

  it('clears an earlier list result when the create panel opens and after a create succeeds', async () => {
    enableThemeExitDuration()
    const user = userEvent.setup()
    const { operations } = await seeded()
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.delete.button,
      }),
    )
    await confirmOnce(user)
    const deleted = fill(zhCN.serviceAccounts.delete.saved, {
      name: ACCOUNT.display_name,
    })
    expect(await screen.findByText(deleted)).toBeInTheDocument()

    await user.click(headerCreateButton())
    const createPanel = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.create.title,
    })
    expect(screen.queryByText(deleted)).toBeNull()
    await user.click(
      within(createPanel).getByRole('button', { name: PANEL_CLOSE_LABEL }),
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', {
          name: zhCN.serviceAccounts.create.title,
        }),
      ).toBeNull(),
    )

    await user.click(headerCreateButton())
    const secondPanel = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.create.title,
    })
    await user.type(
      within(secondPanel).getByLabelText(
        zhCN.serviceAccounts.create.displayNameLabel,
      ),
      'New Bot',
    )
    await user.click(
      within(secondPanel).getByRole('button', {
        name: zhCN.serviceAccounts.create.submit,
      }),
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', {
          name: zhCN.serviceAccounts.create.title,
        }),
      ).toBeNull(),
    )
    const detail = await screen.findByRole('dialog', { name: 'New Bot' })
    expect(screen.queryByText(deleted)).toBeNull()
    const success = fill(zhCN.serviceAccounts.create.created, {
      name: 'New Bot',
    })
    expect(await within(detail).findByText(success)).toBeInTheDocument()
    await user.click(
      within(detail).getByRole('button', {
        name: fill(zhCN.serviceAccounts.detail.closeAria, { name: 'New Bot' }),
      }),
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'New Bot' }),
      ).toBeNull(),
    )
    expect(screen.queryByText(deleted)).toBeNull()
  })

  it('guards the create panel against unsaved changes', async () => {
    const user = userEvent.setup()
    const createServiceAccount = vi.fn(() =>
      Promise.resolve(serviceAccountFixture()),
    )
    const operations = createAdminOperations(
      makeAdminBackend({
        listServiceAccounts: () =>
          Promise.resolve({ entries: [], next_cursor: '' }),
        createServiceAccount,
      }),
    )
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(zhCN.serviceAccounts.empty.title)
    await user.click(headerCreateButton())
    let panel = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.create.title,
    })
    await user.type(
      within(panel).getByLabelText(zhCN.serviceAccounts.create.displayNameLabel),
      'Draft',
    )
    await user.click(
      within(panel).getByRole('button', { name: PANEL_CLOSE_LABEL }),
    )
    const discard = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.create.discardTitle,
    })
    const keepEditing = within(discard).getByRole('button', {
      name: zhCN.serviceAccounts.create.discardCancel,
    })
    const discardButton = within(discard).getByRole('button', {
      name: zhCN.serviceAccounts.create.discardConfirm,
    })
    expect(discardButton).toHaveClass(buttonClasses.colorError)
    expect(discardButton).not.toHaveClass(buttonClasses.colorPrimary)
    expect(keepEditing).not.toHaveClass(buttonClasses.colorError)
    await waitFor(() => expect(keepEditing).toHaveFocus())
    await user.click(keepEditing)
    expect(panel).toBeInTheDocument()
    expect(
      within(panel).getByLabelText(zhCN.serviceAccounts.create.displayNameLabel),
    ).toHaveValue('Draft')
    await user.click(
      within(panel).getByRole('button', { name: PANEL_CLOSE_LABEL }),
    )
    const discardAgain = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.create.discardTitle,
    })
    await user.click(
      within(discardAgain).getByRole('button', {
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
    expect(createServiceAccount).not.toHaveBeenCalled()

    await user.click(headerCreateButton())
    panel = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.create.title,
    })
    expect(
      within(panel).getByLabelText(zhCN.serviceAccounts.create.displayNameLabel),
    ).toHaveValue('')
  })

  it('shows the display name title, definition rows and the copyable identifier', async () => {
    const user = userEvent.setup()
    const { operations } = await seeded()
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    expect(within(panel).getByRole('heading', { level: 2 })).toHaveTextContent(
      ACCOUNT.display_name,
    )
    const terms = Array.from(panel.querySelectorAll('dt'))
    const definitions = Array.from(panel.querySelectorAll('dd'))
    expect(terms.map((term) => term.textContent)).toEqual([
      zhCN.serviceAccounts.detail.identifierLabel,
      zhCN.serviceAccounts.detail.organizationLabel,
      zhCN.serviceAccounts.detail.createdAtLabel,
    ])
    expect(definitions).toHaveLength(3)
    expect(definitions[0]).toHaveTextContent('sa-1')
    expect(definitions[1]).toHaveTextContent('system')
    expect(definitions[2]?.textContent).not.toBe('')
    expect(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.detail.copyIdentifier,
      }),
    ).toBeInTheDocument()
    expect(within(panel).queryByText('sa-2')).toBeNull()
  })

  it('shows the current organization name in tenant mode without profile permission', async () => {
    const user = userEvent.setup()
    const getTenantProfile = vi.fn(() => Promise.resolve(profileFixture()))
    const { operations } = await seeded(
      () => ({ getTenantProfile }),
      'acme',
    )
    renderWithProviders(
      <OrganizationAdminProvider
        tenant="acme"
        operations={operations}
        hasFeature={() => true}
        routes={organizationAdminRoutes}
      >
        <ServiceAccountsPage tenant="acme" />
      </OrganizationAdminProvider>,
      { operations },
    )
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    const definitions = Array.from(panel.querySelectorAll('dd'))
    expect(definitions[1]).toHaveTextContent('acme')
    expect(getTenantProfile).not.toHaveBeenCalled()
  })

  it('shows the tenant profile display name when the caller can read the profile', async () => {
    attachSession(
      createStepUpSession({
        ...AUTHENTICATED_SNAPSHOT,
        permissionSets: { system: null, tenant: ['tenant.profile.read'] },
      }),
    )
    const user = userEvent.setup()
    const getTenantProfile = vi.fn(() =>
      Promise.resolve(
        profileFixture({ name: 'acme', display_name: 'Acme Corp' }),
      ),
    )
    const { operations } = await seeded(
      () => ({ getTenantProfile }),
      'acme',
    )
    renderWithProviders(
      <OrganizationAdminProvider
        tenant="acme"
        operations={operations}
        hasFeature={() => true}
        routes={organizationAdminRoutes}
      >
        <ServiceAccountsPage tenant="acme" />
      </OrganizationAdminProvider>,
      { operations },
    )
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    expect(
      await within(panel).findByText('Acme Corp'),
    ).toBeInTheDocument()
    expect(getTenantProfile).toHaveBeenCalledWith('acme')
    expect(getTenantProfile).toHaveBeenCalledTimes(1)
    expect(
      within(screen.getByRole('banner', { hidden: true })).queryByText(
        /平台组织/,
      ),
    ).toBeNull()
  })

  it('falls back to the tenant name when the tenant profile read fails', async () => {
    attachSession(
      createStepUpSession({
        ...AUTHENTICATED_SNAPSHOT,
        permissionSets: { system: null, tenant: ['tenant.profile.read'] },
      }),
    )
    const user = userEvent.setup()
    const getTenantProfile = vi.fn(() =>
      Promise.reject({ status: 503, code: 'client.http.503' }),
    )
    const { operations } = await seeded(
      () => ({ getTenantProfile }),
      'acme',
    )
    renderWithProviders(
      <OrganizationAdminProvider
        tenant="acme"
        operations={operations}
        hasFeature={() => true}
        routes={organizationAdminRoutes}
      >
        <ServiceAccountsPage tenant="acme" />
      </OrganizationAdminProvider>,
      { operations },
    )
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    const definitions = Array.from(panel.querySelectorAll('dd'))
    expect(definitions[1]).toHaveTextContent('acme')
  })

  it('names the platform organization in the header, empty state and create hint', async () => {
    attachSession(
      createStepUpSession({
        ...AUTHENTICATED_SNAPSHOT,
        permissionSets: { system: ['tenant.read'], tenant: null },
      }),
    )
    const user = userEvent.setup()
    const getTenant = vi.fn(() =>
      Promise.resolve(tenantFixture({ name: 'system', display_name: 'Platform' })),
    )
    const operations = createAdminOperations(
      makeAdminBackend({
        listServiceAccounts: () =>
          Promise.resolve({ entries: [], next_cursor: '' }),
        getTenant,
      }),
    )
    renderWithProviders(<ServiceAccountsPage />, { operations })
    expect(
      await screen.findByText(
        fill(zhCN.serviceAccounts.platformDescription, {
          organization: 'Platform',
        }),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.serviceAccounts.empty.descriptionPlatform),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.serviceAccounts.empty.description),
    ).toBeNull()
    await user.click(headerCreateButton())
    const panel = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.create.title,
    })
    expect(
      within(panel).getByText(
        fill(zhCN.serviceAccounts.create.hintPlatform, {
          organization: 'Platform',
        }),
      ),
    ).toBeInTheDocument()
    expect(
      within(panel).queryByText(zhCN.serviceAccounts.create.hint),
    ).toBeNull()
    expect(getTenant).toHaveBeenCalledTimes(1)
  })

  it('shows the platform organization display name in the detail without reading the roster again', async () => {
    attachSession(
      createStepUpSession({
        ...AUTHENTICATED_SNAPSHOT,
        permissionSets: { system: ['tenant.read'], tenant: null },
      }),
    )
    const user = userEvent.setup()
    const getTenant = vi.fn(() =>
      Promise.resolve(tenantFixture({ name: 'system', display_name: 'Platform' })),
    )
    const { operations } = await seeded(() => ({ getTenant }))
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    expect(await within(panel).findByText('Platform')).toBeInTheDocument()
    expect(getTenant).toHaveBeenCalledTimes(1)
  })

  it('falls back to the system name without roster permission and on a failed roster read', async () => {
    const user = userEvent.setup()
    const getTenant = vi.fn(() =>
      Promise.resolve(tenantFixture({ name: 'system', display_name: 'Platform' })),
    )
    const operations = createAdminOperations(
      makeAdminBackend({
        listServiceAccounts: () =>
          Promise.resolve({ entries: [], next_cursor: '' }),
        getTenant,
      }),
    )
    const first = renderWithProviders(<ServiceAccountsPage />, { operations })
    expect(
      await screen.findByText(
        fill(zhCN.serviceAccounts.platformDescription, {
          organization: 'system',
        }),
      ),
    ).toBeInTheDocument()
    await user.click(headerCreateButton())
    const panel = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.create.title,
    })
    expect(
      within(panel).getByText(
        fill(zhCN.serviceAccounts.create.hintPlatform, {
          organization: 'system',
        }),
      ),
    ).toBeInTheDocument()
    expect(getTenant).not.toHaveBeenCalled()
    first.unmount()

    attachSession(
      createStepUpSession({
        ...AUTHENTICATED_SNAPSHOT,
        permissionSets: { system: ['tenant.read'], tenant: null },
      }),
    )
    const failing = vi.fn(() =>
      Promise.reject({ status: 503, code: 'client.http.503' }),
    )
    const failed = createAdminOperations(
      makeAdminBackend({
        listServiceAccounts: () =>
          Promise.resolve({ entries: [ACCOUNT], next_cursor: '' }),
        getServiceAccount: () => Promise.resolve(ACCOUNT),
        getTenant: failing,
      }),
    )
    const second = renderWithProviders(<ServiceAccountsPage />, {
      operations: failed,
    })
    await screen.findByText(ACCOUNT.display_name)
    const detail = await openDetail(user)
    const organization = await within(detail).findByText(
      zhCN.serviceAccounts.detail.organizationLabel,
    )
    expect(organization.nextElementSibling).toHaveTextContent('system')
    second.unmount()
  })

  it('keeps tenant-mode empty and create copy without a platform header description', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenantServiceAccounts: () =>
          Promise.resolve({ entries: [], next_cursor: '' }),
      }),
    )
    renderWithProviders(
      <OrganizationAdminProvider
        tenant="acme"
        operations={operations}
        hasFeature={() => true}
        routes={organizationAdminRoutes}
      >
        <ServiceAccountsPage tenant="acme" />
      </OrganizationAdminProvider>,
      { operations },
    )
    expect(
      await screen.findByText(zhCN.serviceAccounts.empty.title),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.serviceAccounts.empty.description),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.serviceAccounts.empty.descriptionPlatform),
    ).toBeNull()
    expect(within(screen.getByRole('banner')).queryByText(/平台组织/)).toBeNull()
    await user.click(emptyCreateButton())
    const panel = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.create.title,
    })
    expect(
      within(panel).getByText(zhCN.serviceAccounts.create.hint),
    ).toBeInTheDocument()
    expect(within(panel).queryByText(/平台组织/)).toBeNull()
  })

  it('saves a changed display name only', async () => {
    const user = userEvent.setup()
    const patches: AdminPatchServiceAccountInput[] = []
    const { operations } = await seeded((base) => ({
      patchServiceAccount: (input) => {
        patches.push(input)
        return base.patchServiceAccount(input)
      },
    }))
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    const save = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.name.submit,
    })
    expect(save).toHaveAttribute('aria-disabled', 'true')
    expect(save).toHaveAccessibleDescription(
      zhCN.serviceAccounts.name.unavailable,
    )
    const field = within(panel).getByLabelText(zhCN.serviceAccounts.name.label)
    await user.clear(field)
    await user.type(field, '   ')
    expect(save).toHaveAttribute('aria-disabled', 'true')
    await user.clear(field)
    await user.type(field, 'Renamed agent')
    expect(save).not.toHaveAttribute('aria-disabled', 'true')
    await user.click(save)

    await waitForCondition(() => {
      expect(patches).toEqual([{ id: 'sa-1', display_name: 'Renamed agent' }])
    })
    expect(
      await screen.findByText(
        fill(zhCN.serviceAccounts.name.saved, { name: 'Renamed agent' }),
      ),
    ).toBeInTheDocument()
  })

  it('toggles the status and replays it once after a successful step-up', async () => {
    const user = userEvent.setup()
    const session = createStepUpSession()
    const startFlow = vi.spyOn(session, 'startAuthenticatedFlow')
    const calls: AdminSetServiceAccountStatusInput[] = []
    let attempts = 0
    const { operations } = await seeded((base) => ({
      setServiceAccountStatus: (input) => {
        calls.push(input)
        attempts += 1
        return attempts === 1
          ? Promise.reject(stepUpRefusal())
          : base.setServiceAccountStatus(input)
      },
    }))
    renderWithProviders(<ServiceAccountsPage />, {
      operations,
      session,
    })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    const disable = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.status.submitActive,
    })
    expect(disable).toHaveClass(buttonClasses.outlined)
    expect(disable).toHaveClass(buttonClasses.colorError)
    expect(
      within(panel).getByText(zhCN.serviceAccounts.status.disableNote),
    ).toBeInTheDocument()
    await user.click(disable)
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.serviceAccounts.status.disableConfirm.confirmLabel,
      }),
    )
    await waitForCondition(() => expect(calls).toHaveLength(2))
    expect(calls).toEqual([
      { id: 'sa-1', status: 'disabled' },
      { id: 'sa-1', status: 'disabled' },
    ])
    expect(startFlow).toHaveBeenCalled()
    const enable = await screen.findByRole('button', {
      name: zhCN.serviceAccounts.status.submitDisabled,
    })
    expect(enable).toBeInTheDocument()
    expect(enable).toHaveClass(buttonClasses.text)
    expect(enable).not.toHaveClass(buttonClasses.colorError)
    expect(
      screen.queryByText(zhCN.serviceAccounts.status.disableNote),
    ).toBeNull()
    expect(calls).toHaveLength(2)
  })

  it('does not replay a status write after the step-up dialog is cancelled', async () => {
    const user = userEvent.setup()
    const session = createStepUpSession()
    const calls: AdminSetServiceAccountStatusInput[] = []
    const { operations } = await seeded(() => ({
      setServiceAccountStatus: (input) => {
        calls.push(input)
        return Promise.reject({
          status: 401,
          code: 'authn.sso_required',
          message: 'sso',
          auth: true,
        })
      },
    }))
    renderWithProviders(<ServiceAccountsPage />, {
      operations,
      session,
    })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.status.submitActive,
      }),
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.serviceAccounts.status.disableConfirm.confirmLabel,
      }),
    )
    expect(await screen.findByText(zhCN.stepUp.ssoRequired)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: zhCN.common.cancel }))
    await waitFor(() =>
      expect(screen.queryByText(zhCN.stepUp.ssoRequired)).toBeNull(),
    )
    expect(calls).toHaveLength(1)
  })

  it('confirms disabling a service account once and names the consequence', async () => {
    const user = userEvent.setup()
    const calls: AdminSetServiceAccountStatusInput[] = []
    const { operations } = await seeded((base) => ({
      setServiceAccountStatus: (input) => {
        calls.push(input)
        return base.setServiceAccountStatus(input)
      },
    }))
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.status.submitActive,
      }),
    )
    const title = fill(zhCN.serviceAccounts.status.disableConfirm.title, {
      name: ACCOUNT.display_name,
    })
    const dialog = await screen.findByRole('dialog', { name: title })
    expect(
      within(dialog).getByText(
        zhCN.serviceAccounts.status.disableConfirm.message,
      ),
    ).toBeInTheDocument()
    expect(zhCN.serviceAccounts.status.disableConfirm.message).toContain(
      '立即失去访问',
    )
    const confirm = within(dialog).getByRole('button', {
      name: zhCN.serviceAccounts.status.disableConfirm.confirmLabel,
    })
    expect(confirm).toHaveClass(buttonClasses.colorError)
    expect(confirm).not.toHaveClass(buttonClasses.colorPrimary)
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.common.cancel }),
    )
    await waitFor(() =>
      expect(screen.queryByRole('dialog', { name: title })).not.toBeInTheDocument(),
    )
    expect(calls).toEqual([])
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.status.submitActive,
      }),
    )
    const again = await screen.findByRole('dialog', { name: title })
    await user.click(
      within(again).getByRole('button', {
        name: zhCN.serviceAccounts.status.disableConfirm.confirmLabel,
      }),
    )
    await waitForCondition(() => {
      expect(calls).toEqual([{ id: 'sa-1', status: 'disabled' }])
    })
  })

  it('enables a service account without a confirmation', async () => {
    const user = userEvent.setup()
    const calls: AdminSetServiceAccountStatusInput[] = []
    const { operations } = await seeded((base) => ({
      listServiceAccounts: async (query) => {
        const answer = await base.listServiceAccounts(query)
        return {
          ...answer,
          entries: answer.entries.map((entry) => ({
            ...entry,
            status: 'disabled',
          })),
        }
      },
      getServiceAccount: async (id) => ({
        ...(await base.getServiceAccount(id)),
        status: 'disabled',
      }),
      setServiceAccountStatus: (input) => {
        calls.push(input)
        return base.setServiceAccountStatus(input)
      },
    }))
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    expect(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.status.submitDisabled,
      }),
    ).toBeInTheDocument()
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.status.submitDisabled,
      }),
    )
    await waitForCondition(() => {
      expect(calls).toEqual([{ id: 'sa-1', status: 'active' }])
    })
    expect(
      screen.queryByRole('button', {
        name: zhCN.serviceAccounts.status.disableConfirm.confirmLabel,
      }),
    ).not.toBeInTheDocument()
  })

  it('deletes after ticking the acknowledgement and lands the success above the list after exit', async () => {
    enableThemeExitDuration()
    const user = userEvent.setup()
    const calls: unknown[] = []
    const { operations } = await seeded((base) => ({
      deleteServiceAccount: (input) => {
        calls.push(input)
        return base.deleteServiceAccount(input)
      },
    }))
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.delete.button,
      }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: fill(zhCN.serviceAccounts.delete.confirmTitle, {
        name: ACCOUNT.display_name,
      }),
    })
    expect(dialog).toHaveTextContent(zhCN.serviceAccounts.delete.message)
    const confirm = within(dialog).getByRole('button', {
      name: zhCN.serviceAccounts.delete.confirmLabel,
    })
    expect(confirm).toHaveAttribute('aria-disabled', 'true')
    await user.click(confirm)
    expect(calls).toEqual([])
    await user.click(
      within(dialog).getByRole('checkbox', {
        name: zhCN.common.acknowledgeIrreversible,
      }),
    )
    expect(confirm).not.toHaveAttribute('aria-disabled', 'true')
    const success = fill(zhCN.serviceAccounts.delete.saved, {
      name: ACCOUNT.display_name,
    })
    const watcher = watchSuccessDuringPanel(success, ACCOUNT.display_name)
    await user.click(confirm)
    await waitForCondition(() => expect(calls).toEqual([{ id: 'sa-1' }]))
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: ACCOUNT.display_name }),
      ).toBeNull(),
    )
    watcher.stop()
    expect(watcher.appeared()).toBe(false)
    const successElement = await screen.findByText(success)
    expect(
      successElement.compareDocumentPosition(screen.getByRole('table')) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
  })

  it('replays a step-up-refused delete once and closes the panel on success', async () => {
    const user = userEvent.setup()
    const session = createStepUpSession()
    const startFlow = vi.spyOn(session, 'startAuthenticatedFlow')
    const calls: unknown[] = []
    let attempts = 0
    const { operations } = await seeded((base) => ({
      deleteServiceAccount: (input) => {
        calls.push(input)
        attempts += 1
        return attempts === 1
          ? Promise.reject(stepUpRefusal())
          : base.deleteServiceAccount(input)
      },
    }))
    renderWithProviders(<ServiceAccountsPage />, {
      operations,
      session,
    })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.delete.button,
      }),
    )
    await confirmOnce(user)
    await waitForCondition(() => expect(calls).toHaveLength(2))
    expect(calls).toEqual([{ id: 'sa-1' }, { id: 'sa-1' }])
    expect(startFlow).toHaveBeenCalled()
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: ACCOUNT.display_name }),
      ).toBeNull(),
    )
  })

  it('keeps the detail panel busy while any of its writes is in flight', async () => {
    const user = userEvent.setup()
    const pending = deferred<AdminServiceAccount>()
    const { operations } = await seeded((base) => ({
      patchServiceAccount: async (input) => {
        await pending.promise
        return base.patchServiceAccount(input)
      },
    }))
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    const field = within(panel).getByLabelText(zhCN.serviceAccounts.name.label)
    await user.clear(field)
    await user.type(field, 'Renamed')
    await user.click(
      within(panel).getByRole('button', { name: zhCN.serviceAccounts.name.submit }),
    )
    const close = within(panel).getByRole('button', {
      name: fill(zhCN.serviceAccounts.detail.closeAria, {
        name: ACCOUNT.display_name,
      }),
    })
    await waitFor(() => expect(close).toHaveAttribute('aria-disabled', 'true'))
    await user.click(close)
    expect(panel).toBeInTheDocument()

    await act(async () => {
      pending.resolve(serviceAccountFixture({ display_name: 'Renamed' }))
    })
    await waitFor(() => expect(close).not.toHaveAttribute('aria-disabled'))
  })

  it('asks to discard an unclosed service secret before closing the detail panel', async () => {
    const user = userEvent.setup()
    const { operations } = await seeded()
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    await user.type(
      within(panel).getByLabelText(zhCN.serviceAccounts.secrets.labelLabel),
      'ci',
    )
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.secrets.issue,
      }),
    )
    expect(
      await within(panel).findByText('one-time-secret-value'),
    ).toBeInTheDocument()
    const close = within(panel).getByRole('button', {
      name: fill(zhCN.serviceAccounts.detail.closeAria, {
        name: ACCOUNT.display_name,
      }),
    })
    await user.click(close)
    const discard = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.secrets.discardTitle,
    })
    expect(discard).toHaveTextContent(
      zhCN.serviceAccounts.secrets.discardMessage,
    )
    const keepViewing = within(discard).getByRole('button', {
      name: zhCN.serviceAccounts.secrets.discardCancel,
    })
    const discardButton = within(discard).getByRole('button', {
      name: zhCN.serviceAccounts.secrets.discardConfirm,
    })
    expect(discardButton).toHaveClass(buttonClasses.colorPrimary)
    expect(discardButton).not.toHaveClass(buttonClasses.colorError)
    await waitFor(() => expect(keepViewing).toHaveFocus())
    await user.click(keepViewing)
    expect(
      screen.getByRole('dialog', { name: ACCOUNT.display_name }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByText('one-time-secret-value'),
    ).toBeInTheDocument()

    await user.click(close)
    const discardAgain = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.secrets.discardTitle,
    })
    await user.click(
      within(discardAgain).getByRole('button', {
        name: zhCN.serviceAccounts.secrets.discardConfirm,
      }),
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: ACCOUNT.display_name }),
      ).toBeNull(),
    )
    expect(screen.queryByText('one-time-secret-value')).toBeNull()
  })

  it('asks the same confirmation from the one-time panel close and keeps the detail after confirming', async () => {
    const user = userEvent.setup()
    const { operations } = await seeded()
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    await user.type(
      within(panel).getByLabelText(zhCN.serviceAccounts.secrets.labelLabel),
      'ci',
    )
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.secrets.issue,
      }),
    )
    expect(
      await within(panel).findByText('one-time-secret-value'),
    ).toBeInTheDocument()
    const panelClose = within(panel).getByRole('button', {
      name: fill(zhCN.serviceAccounts.secrets.closeAria, {
        account: ACCOUNT.display_name,
        label: 'ci',
      }),
    })
    await user.click(panelClose)
    const discard = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.secrets.discardTitle,
    })
    expect(discard).toHaveTextContent(
      zhCN.serviceAccounts.secrets.discardMessage,
    )
    await user.click(
      within(discard).getByRole('button', {
        name: zhCN.serviceAccounts.secrets.discardCancel,
      }),
    )
    expect(
      screen.getByRole('dialog', { name: ACCOUNT.display_name }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByText('one-time-secret-value'),
    ).toBeInTheDocument()
    await waitFor(() => expect(panelClose).toHaveFocus())

    await user.click(panelClose)
    const discardAgain = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.secrets.discardTitle,
    })
    await user.click(
      within(discardAgain).getByRole('button', {
        name: zhCN.serviceAccounts.secrets.discardConfirm,
      }),
    )
    await waitFor(() =>
      expect(screen.queryByText('one-time-secret-value')).toBeNull(),
    )
    expect(
      screen.getByRole('dialog', { name: ACCOUNT.display_name }),
    ).toBeInTheDocument()
  })

  it('has no axe violations', async () => {
    const { operations } = await seeded()
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    await expectNoAxeViolations()
  })
})

describe('ServiceAccountsPage fix-round blocking cases', () => {
  it('does not refetch the deleted account during the exit and keeps the panel title', async () => {
    const user = userEvent.setup()
    const getCalls: string[] = []
    let deleted = false
    const { operations } = await seeded((base) => ({
      getServiceAccount: (id) => {
        getCalls.push(id)
        return deleted
          ? Promise.reject({ status: 404, code: 'client.http.404' })
          : base.getServiceAccount(id)
      },
      deleteServiceAccount: (input) => {
        deleted = true
        return base.deleteServiceAccount(input)
      },
    }))
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    const titleReads: string[] = []
    const observer = new MutationObserver(() => {
      titleReads.push(panel.querySelector('h2')?.textContent ?? '')
    })
    observer.observe(panel, { subtree: true, childList: true, characterData: true })

    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.delete.button,
      }),
    )
    await confirmOnce(user)
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: ACCOUNT.display_name }),
      ).toBeNull(),
    )
    observer.disconnect()
    expect(getCalls.filter((_, index) => index > 0)).toEqual([])
    expect(titleReads).not.toContain('—')
  })

  it('stops reading the deleted account secrets during the exit and shows no secrets load error', async () => {
    enableThemeExitDuration()
    const user = userEvent.setup()
    const events: string[] = []
    let deleted = false
    const { operations } = await seeded((base) => ({
      getServiceAccount: (id) => {
        events.push(`get ${id} deleted=${deleted}`)
        return deleted
          ? Promise.reject({ status: 404, code: 'client.http.404' })
          : base.getServiceAccount(id)
      },
      listServiceSecrets: (id) => {
        events.push(`secrets ${id} deleted=${deleted}`)
        return deleted
          ? Promise.reject({ status: 404, code: 'client.http.404' })
          : base.listServiceSecrets(id)
      },
      deleteServiceAccount: (input) => {
        events.push(`delete ${input.id}`)
        deleted = true
        return base.deleteServiceAccount(input)
      },
    }))
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    await within(panel).findByText(zhCN.serviceAccounts.secrets.none)
    const seen = new Set<string>()
    const observer = new MutationObserver(() => {
      const text = panel.textContent ?? ''
      for (const probe of [
        zhCN.serviceAccounts.secrets.error.title,
        zhCN.detail.notFound.title,
        zhCN.serviceAccounts.secrets.loading,
      ]) {
        if (text.includes(probe)) {
          seen.add(probe)
        }
      }
    })
    observer.observe(panel, {
      subtree: true,
      childList: true,
      characterData: true,
    })
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.delete.button,
      }),
    )
    await confirmOnce(user)
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: ACCOUNT.display_name }),
      ).toBeNull(),
    )
    observer.disconnect()
    expect(events.filter((event) => event.includes('deleted=true'))).toEqual([])
    expect(seen.has(zhCN.serviceAccounts.secrets.error.title)).toBe(false)
  })

  it('updates the panel baseline from the patch response before the refetch settles', async () => {
    const user = userEvent.setup()
    const held = deferred<AdminServiceAccount>()
    let reads = 0
    const { operations } = await seeded((base) => ({
      getServiceAccount: (id) => {
        reads += 1
        return reads === 1 ? base.getServiceAccount(id) : held.promise
      },
    }))
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    const field = within(panel).getByLabelText(zhCN.serviceAccounts.name.label)
    await user.clear(field)
    await user.type(field, 'Renamed')
    const save = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.name.submit,
    })
    await user.click(save)
    await waitFor(() =>
      expect(
        screen.getByText(
          fill(zhCN.serviceAccounts.name.saved, { name: 'Renamed' }),
        ),
      ).toBeInTheDocument(),
    )
    expect(save).toHaveAttribute('aria-disabled', 'true')
    expect(reads).toBeGreaterThanOrEqual(2)
    held.resolve({ ...ACCOUNT, display_name: 'Renamed' })
  })

  it('flips the status toggle from the status response before the refetch settles', async () => {
    const user = userEvent.setup()
    const held = deferred<AdminServiceAccount>()
    let reads = 0
    const { operations } = await seeded((base) => ({
      getServiceAccount: (id) => {
        reads += 1
        return reads === 1 ? base.getServiceAccount(id) : held.promise
      },
    }))
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.status.submitActive,
      }),
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.serviceAccounts.status.disableConfirm.confirmLabel,
      }),
    )
    await waitFor(() =>
      expect(
        screen.getByText(
          fill(zhCN.serviceAccounts.status.disabledSaved, {
            name: ACCOUNT.display_name,
          }),
        ),
      ).toBeInTheDocument(),
    )
    expect(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.status.submitDisabled,
      }),
    ).toBeInTheDocument()
    held.resolve({ ...ACCOUNT, status: 'disabled' })
  })

  it('does not close the panel for a landed delete while another write is still pending', async () => {
    const user = userEvent.setup()
    const statusWrite = deferred<AdminServiceAccount>()
    const { operations } = await seeded((base) => ({
      setServiceAccountStatus: () => statusWrite.promise,
      deleteServiceAccount: (input) => base.deleteServiceAccount(input),
    }))
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.status.submitActive,
      }),
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.serviceAccounts.status.disableConfirm.confirmLabel,
      }),
    )
    expect(
      await within(panel).findByRole('progressbar'),
    ).toBeInTheDocument()
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.delete.button,
      }),
    )
    await confirmOnce(user)
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 50))
    })
    expect(
      screen.getByRole('dialog', { name: ACCOUNT.display_name }),
    ).toBeInTheDocument()
    await act(async () => {
      statusWrite.resolve({ ...ACCOUNT, status: 'disabled' })
    })
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: ACCOUNT.display_name }),
      ).toBeNull(),
    )
  })

  it('renders the secrets section impersonation refusal text for issue and revoke in tenant mode', async () => {
    const user = userEvent.setup()
    const tenantAccount = { ...ACCOUNT, tenant: 'acme' }
    const issueRefusal = vi.fn(() =>
      Promise.reject({
        status: 403,
        code: 'authn.impersonation_restricted',
        message: 'refused',
        auth: true,
      }),
    )
    const revokeRefusal = vi.fn(() =>
      Promise.reject({
        status: 403,
        code: 'authn.impersonation_restricted',
        message: 'refused',
        auth: true,
      }),
    )
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenantServiceAccounts: () =>
          Promise.resolve({ entries: [tenantAccount], next_cursor: '' }),
        getTenantServiceAccount: () => Promise.resolve(tenantAccount),
        listTenantServiceSecrets: () =>
          Promise.resolve([
            serviceSecretFixture({ id: 'sec-1', label: 'ci', status: 'active' }),
          ]),
        createTenantServiceSecret: issueRefusal,
        revokeTenantServiceSecret: revokeRefusal,
      }),
    )
    renderWithProviders(
      <OrganizationAdminProvider
        tenant="acme"
        operations={operations}
        hasFeature={() => true}
        routes={organizationAdminRoutes}
      >
        <ServiceAccountsPage tenant="acme" />
      </OrganizationAdminProvider>,
      { operations },
    )
    await screen.findByText(tenantAccount.display_name)
    const panel = await openDetail(user)
    await user.type(
      within(panel).getByLabelText(zhCN.serviceAccounts.secrets.labelLabel),
      'ci',
    )
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.secrets.issue,
      }),
    )
    expect(
      await within(panel).findByText(
        zhCN.serviceAccounts.secrets.impersonationRestrictedIssue,
      ),
    ).toBeInTheDocument()
    await user.click(
      within(panel).getByRole('button', { name: '撤销密钥 ci' }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.secrets.revokeTitle,
    })
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.serviceAccounts.secrets.revokeConfirm,
      }),
    )
    expect(
      await within(panel).findByText(
        zhCN.serviceAccounts.secrets.impersonationRestrictedRevoke,
      ),
    ).toBeInTheDocument()
  })
})


describe('ServiceAccountsPage fix-round test gaps', () => {
  it('does not show the old secret value when the same account is reopened after a discard', async () => {
    const user = userEvent.setup()
    const { operations } = await seeded()
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    let panel = await openDetail(user)
    await user.type(
      within(panel).getByLabelText(zhCN.serviceAccounts.secrets.labelLabel),
      'ci',
    )
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.secrets.issue,
      }),
    )
    expect(
      await within(panel).findByText('one-time-secret-value'),
    ).toBeInTheDocument()
    await user.click(
      within(panel).getByRole('button', {
        name: fill(zhCN.serviceAccounts.detail.closeAria, {
          name: ACCOUNT.display_name,
        }),
      }),
    )
    const discard = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.secrets.discardTitle,
    })
    await user.click(
      within(discard).getByRole('button', {
        name: zhCN.serviceAccounts.secrets.discardConfirm,
      }),
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: ACCOUNT.display_name }),
      ).toBeNull(),
    )
    panel = await openDetail(user)
    expect(
      within(panel).queryByText('one-time-secret-value'),
    ).toBeNull()
    expect(
      within(panel).queryByRole('button', {
        name: fill(zhCN.serviceAccounts.secrets.closeAria, {
          account: ACCOUNT.display_name,
          label: 'ci',
        }),
      }),
    ).toBeNull()
  })

  it('renders the not-found placeholder when the detail read answers 404', async () => {
    const user = userEvent.setup()
    const { operations } = await seeded(() => ({
      getServiceAccount: () =>
        Promise.reject({ status: 404, code: 'client.http.404' }),
    }))
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    expect(
      await within(panel).findByText(zhCN.detail.notFound.title),
    ).toBeInTheDocument()
    expect(
      within(panel).getByText(zhCN.detail.notFound.description),
    ).toBeInTheDocument()
  })

  it('keeps the detail panel busy for a status write in flight', async () => {
    const user = userEvent.setup()
    const pending = deferred<AdminServiceAccount>()
    const { operations } = await seeded(() => ({
      setServiceAccountStatus: () => pending.promise,
    }))
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.status.submitActive,
      }),
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.serviceAccounts.status.disableConfirm.confirmLabel,
      }),
    )
    const close = within(panel).getByRole('button', {
      name: fill(zhCN.serviceAccounts.detail.closeAria, {
        name: ACCOUNT.display_name,
      }),
    })
    await waitFor(() => expect(close).toHaveAttribute('aria-disabled', 'true'))
    await user.click(close)
    expect(panel).toBeInTheDocument()
    await act(async () => {
      pending.resolve({ ...ACCOUNT, status: 'disabled' })
    })
    await waitFor(() => expect(close).not.toHaveAttribute('aria-disabled'))
  })

  it('keeps the detail panel busy for a confirmed delete in flight', async () => {
    const user = userEvent.setup()
    const pending = deferred<void>()
    const { operations } = await seeded(() => ({
      deleteServiceAccount: () => pending.promise,
    }))
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    const close = within(panel).getByRole('button', {
      name: fill(zhCN.serviceAccounts.detail.closeAria, {
        name: ACCOUNT.display_name,
      }),
    })
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.delete.button,
      }),
    )
    await confirmOnce(user)
    await waitFor(() => expect(close).toHaveAttribute('aria-disabled', 'true'))
    await user.click(close)
    expect(panel).toBeInTheDocument()
    await act(async () => {
      pending.resolve()
    })
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: ACCOUNT.display_name }),
      ).toBeNull(),
    )
  })

  it('keeps the detail panel busy for a secret issue in flight', async () => {
    const user = userEvent.setup()
    const pending = deferred<ReturnType<typeof serviceSecretFixture>>()
    const { operations } = await seeded(() => ({
      createServiceSecret: () => pending.promise,
    }))
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.secrets.issue,
      }),
    )
    const close = within(panel).getByRole('button', {
      name: fill(zhCN.serviceAccounts.detail.closeAria, {
        name: ACCOUNT.display_name,
      }),
    })
    await waitFor(() => expect(close).toHaveAttribute('aria-disabled', 'true'))
    await user.click(close)
    expect(panel).toBeInTheDocument()
    await act(async () => {
      pending.resolve(serviceSecretFixture({ secret: 'held' }))
    })
    await waitFor(() => expect(close).not.toHaveAttribute('aria-disabled'))
  })

  it('keeps the detail panel busy for a role bind in flight', async () => {
    const user = userEvent.setup()
    attachSession(
      createStepUpSession({
        ...AUTHENTICATED_SNAPSHOT,
        permissionSets: { system: ['authz.role.read', 'authz.role.manage'], tenant: null },
      }),
    )
    const pending = deferred<AdminServiceAccount>()
    const { operations } = await seeded(() => ({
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
      bindRole: () => pending.promise.then(() => undefined),
    }))
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    const select = await within(panel).findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await user.click(select)
    await user.click(await screen.findByRole('option', { name: /^ops\b/ }))
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.roles.bind,
      }),
    )
    const close = within(panel).getByRole('button', {
      name: fill(zhCN.serviceAccounts.detail.closeAria, {
        name: ACCOUNT.display_name,
      }),
    })
    await waitFor(() => expect(close).toHaveAttribute('aria-disabled', 'true'))
    await user.click(close)
    expect(panel).toBeInTheDocument()
    await act(async () => {
      pending.resolve(ACCOUNT)
    })
    await waitFor(() => expect(close).not.toHaveAttribute('aria-disabled'))
  })

  it('closes the detail panel after a delete and hands focus to the next row', async () => {
    const user = userEvent.setup()
    let rows = [
      serviceAccountFixture({ id: 'sa-1', display_name: 'First agent' }),
      serviceAccountFixture({ id: 'sa-2', display_name: 'Second agent' }),
    ]
    const operations = createAdminOperations(
      makeAdminBackend({
        listServiceAccounts: () =>
          Promise.resolve({ entries: [...rows], next_cursor: '' }),
        getServiceAccount: (id) =>
          Promise.resolve(rows.find((row) => row.id === id) as AdminServiceAccount),
        deleteServiceAccount: (input) => {
          rows = rows.filter((row) => row.id !== input.id)
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText('First agent')
    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.serviceAccounts.manageAria, { name: 'First agent' }),
      }),
    )
    const panel = await screen.findByRole('dialog', { name: 'First agent' })
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.delete.button,
      }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: fill(zhCN.serviceAccounts.delete.confirmTitle, {
        name: 'First agent',
      }),
    })
    await user.click(
      within(dialog).getByRole('checkbox', {
        name: zhCN.common.acknowledgeIrreversible,
      }),
    )
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.serviceAccounts.delete.confirmLabel,
      }),
    )
    const next = await screen.findByRole('button', {
      name: fill(zhCN.serviceAccounts.manageAria, { name: 'Second agent' }),
    })
    await waitFor(() => expect(next).toHaveFocus())
  })

  it('does not replay a delete after the step-up dialog is cancelled', async () => {
    const user = userEvent.setup()
    const session = createStepUpSession()
    const calls: unknown[] = []
    const { operations } = await seeded(() => ({
      deleteServiceAccount: (input) => {
        calls.push(input)
        return Promise.reject({
          status: 401,
          code: 'authn.sso_required',
          message: 'sso',
          auth: true,
        })
      },
    }))
    renderWithProviders(<ServiceAccountsPage />, { operations, session })
    await screen.findByText(ACCOUNT.display_name)
    const panel = await openDetail(user)
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.serviceAccounts.delete.button,
      }),
    )
    await confirmOnce(user)
    expect(await screen.findByText(zhCN.stepUp.ssoRequired)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: zhCN.common.cancel }))
    await waitFor(() =>
      expect(screen.queryByText(zhCN.stepUp.ssoRequired)).toBeNull(),
    )
    expect(calls).toHaveLength(1)
    expect(
      screen.getByRole('dialog', { name: ACCOUNT.display_name }),
    ).toBeInTheDocument()
  })

  it('has no axe violations with the create panel open', async () => {
    const { operations } = await seeded()
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const user = userEvent.setup()
    await user.click(
      screen.getByRole('button', { name: zhCN.serviceAccounts.createButton }),
    )
    await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.create.title,
    })
    await expectNoAxeViolations()
  })

  it('has no axe violations with the detail panel open', async () => {
    const user = userEvent.setup()
    const { operations } = await seeded()
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    await openDetail(user)
    expect(
      await screen.findByRole('heading', {
        name: zhCN.serviceAccounts.secrets.title,
      }),
    ).toBeInTheDocument()
    await expectNoAxeViolations()
  })
})

describe('ServiceAccountsPage roles section feature mount', () => {
  async function openAccountDetail(
    user: ReturnType<typeof userEvent.setup>,
  ): Promise<HTMLElement> {
    await screen.findByText(ACCOUNT.display_name)
    return openDetail(user)
  }

  it('mounts the roles section and reads bindings in platform mode when authz.admin is present', async () => {
    const user = userEvent.setup()
    attachSession(
      createStepUpSession({
        ...AUTHENTICATED_SNAPSHOT,
        permissionSets: { system: ['authz.role.read'], tenant: null },
      }),
    )
    const listAccountBindings = vi.fn(() => Promise.resolve([]))
    const listRoles = vi.fn(() => Promise.resolve([]))
    const operations = createAdminOperations(
      makeAdminBackend({
        listServiceAccounts: () =>
          Promise.resolve({ entries: [ACCOUNT], next_cursor: '' }),
        getServiceAccount: () => Promise.resolve(ACCOUNT),
        listAccountBindings,
        listRoles,
      }),
    )
    renderWithProviders(<ServiceAccountsPage />, { operations })
    const panel = await openAccountDetail(user)
    expect(
      await within(panel).findByRole('heading', {
        name: zhCN.serviceAccounts.roles.title,
      }),
    ).toBeInTheDocument()
    await waitFor(() => expect(listAccountBindings).toHaveBeenCalled())
  })

  it('omits the roles section and reads no bindings in platform mode when authz.admin is absent', async () => {
    const user = userEvent.setup()
    const listAccountBindings = vi.fn(() => Promise.resolve([]))
    const listRoles = vi.fn(() => Promise.resolve([]))
    const operations = createAdminOperations(
      makeAdminBackend({
        listServiceAccounts: () =>
          Promise.resolve({ entries: [ACCOUNT], next_cursor: '' }),
        getServiceAccount: () => Promise.resolve(ACCOUNT),
        listAccountBindings,
        listRoles,
      }),
    )
    renderWithProviders(<ServiceAccountsPage />, {
      operations,
      hasFeature: (name) => name !== 'authz.admin',
    })
    const panel = await openAccountDetail(user)
    expect(
      within(panel).queryByRole('heading', {
        name: zhCN.serviceAccounts.roles.title,
      }),
    ).toBeNull()
    expect(listAccountBindings).not.toHaveBeenCalled()
    expect(listRoles).not.toHaveBeenCalled()
  })

  it('mounts the roles section and reads bindings in tenant mode when authz.tenantadmin is present', async () => {
    const user = userEvent.setup()
    attachSession(
      createStepUpSession({
        ...AUTHENTICATED_SNAPSHOT,
        permissionSets: {
          system: null,
          tenant: ['authz.tenant.role.read'],
        },
      }),
    )
    const tenantAccount = { ...ACCOUNT, tenant: 'acme' }
    const listTenantAccountBindings = vi.fn(() => Promise.resolve([]))
    const listTenantRoles = vi.fn(() => Promise.resolve([]))
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenantServiceAccounts: () =>
          Promise.resolve({ entries: [tenantAccount], next_cursor: '' }),
        getTenantServiceAccount: () => Promise.resolve(tenantAccount),
        listTenantAccountBindings,
        listTenantRoles,
      }),
    )
    renderWithProviders(
      <OrganizationAdminProvider
        tenant="acme"
        operations={operations}
        hasFeature={() => true}
        routes={organizationAdminRoutes}
      >
        <ServiceAccountsPage tenant="acme" />
      </OrganizationAdminProvider>,
      { operations, hasFeature: () => true },
    )
    const panel = await openAccountDetail(user)
    expect(
      await within(panel).findByRole('heading', {
        name: zhCN.serviceAccounts.roles.title,
      }),
    ).toBeInTheDocument()
    await waitFor(() => expect(listTenantAccountBindings).toHaveBeenCalled())
  })

  it('omits the roles section and reads no bindings in tenant mode when authz.tenantadmin is absent', async () => {
    const user = userEvent.setup()
    const tenantAccount = { ...ACCOUNT, tenant: 'acme' }
    const listTenantAccountBindings = vi.fn(() => Promise.resolve([]))
    const listTenantRoles = vi.fn(() => Promise.resolve([]))
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenantServiceAccounts: () =>
          Promise.resolve({ entries: [tenantAccount], next_cursor: '' }),
        getTenantServiceAccount: () => Promise.resolve(tenantAccount),
        listTenantAccountBindings,
        listTenantRoles,
      }),
    )
    const hasFeature = (name: string): boolean => name !== 'authz.tenantadmin'
    renderWithProviders(
      <OrganizationAdminProvider
        tenant="acme"
        operations={operations}
        hasFeature={hasFeature}
        routes={organizationAdminRoutes}
      >
        <ServiceAccountsPage tenant="acme" />
      </OrganizationAdminProvider>,
      { operations, hasFeature },
    )
    const panel = await openAccountDetail(user)
    expect(
      within(panel).queryByRole('heading', {
        name: zhCN.serviceAccounts.roles.title,
      }),
    ).toBeNull()
    expect(listTenantAccountBindings).not.toHaveBeenCalled()
    expect(listTenantRoles).not.toHaveBeenCalled()
  })
})

describe('ServiceAccountsPage create focus cycles', () => {
  it('returns focus to the New button after each discarded create panel', async () => {
    const user = userEvent.setup()
    const { operations } = await seeded()
    renderWithProviders(<ServiceAccountsPage />, { operations })
    await screen.findByText(ACCOUNT.display_name)
    const create = screen.getByRole('button', {
      name: zhCN.serviceAccounts.createButton,
    })
    for (let cycle = 0; cycle < 2; cycle += 1) {
      await user.click(create)
      const panel = await screen.findByRole('dialog', {
        name: zhCN.serviceAccounts.create.title,
      })
      await user.type(
        within(panel).getByLabelText(
          zhCN.serviceAccounts.create.displayNameLabel,
        ),
        'Draft',
      )
      await user.click(
        within(panel).getByRole('button', { name: PANEL_CLOSE_LABEL }),
      )
      const discard = await screen.findByRole('dialog', {
        name: zhCN.serviceAccounts.create.discardTitle,
      })
      await user.click(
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
      await waitFor(() => expect(create).toHaveFocus())
    }
  })
})
