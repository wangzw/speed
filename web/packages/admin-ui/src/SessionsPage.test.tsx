import { describe, expect, it, vi } from 'vitest'
import { formatInstant, formatInstantSegments } from '@speed/i18n'
import { TEST_TIME_ZONE } from '@speed/test-utils/render'
import { waitForCondition } from '@speed/test-utils/wait'
import { act, fireEvent, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { buttonClasses } from '@mui/material/Button'
import { uiKitResources } from '@speed/ui-kit'
import { SessionsPage } from './SessionsPage.js'
import type {
  AdminAccount,
  AdminAccountSession,
  AdminRevokeSessionInput,
} from './operations.js'
import { renderWithProviders } from '../test-utils/render.js'
import { hasCoarsePointerTouchTarget } from '@speed/test-utils/emitted-css'
import { chooseAccount } from '../test-utils/account-selector.js'
import {
  columnVisibility,
  containerMaxWidthOf,
} from '../test-utils/container-visibility.js'
import {
  createAdminOperations,
  makeAdminBackend,
  type AdminBackend,
} from '../test-utils/operations.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const COPY_VALUE = (
  uiKitResources['zh-CN'] as unknown as {
    readonly dataTable: { readonly copyValue: string }
  }
).dataTable.copyValue

const CHROME_LINUX_UA =
  'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36'

function renderedTime(instant: string): string {
  return formatInstant(instant, 'zh-CN', { timeZone: TEST_TIME_ZONE })
}

function detailLine(address: string, time: string): string {
  return zhCN.sessions.rowDetail
    .replace('{{address}}', address)
    .replace('{{time}}', time)
}

function activityLine(time: string): string {
  return zhCN.sessions.rowActivity.replace('{{time}}', time)
}

function deviceCellOf(id: string): HTMLElement {
  const row = screen.getByText(id).closest('tr') as HTMLElement
  return within(row).getAllByRole('cell')[0] as HTMLElement
}

function detailCaptionOf(id: string): HTMLElement {
  const caption = deviceCellOf(id).querySelector('.MuiTypography-caption')
  expect(caption).not.toBeNull()
  return caption as HTMLElement
}

function session(overrides: Partial<AdminAccountSession> = {}): AdminAccountSession {
  return {
    id: 'sess-1',
    kind: 'refresh',
    client_ip: '203.0.113.7',
    user_agent: CHROME_LINUX_UA,
    assurance: 2,
    auth_time: '2026-10-15T12:00:00Z',
    created_at: '2026-10-15T12:00:00Z',
    last_seen_at: '2026-10-15T12:30:00Z',
    expires_at: '2026-10-16T12:00:00Z',
    revoked: false,
    current: false,
    ...overrides,
  }
}

function sessionWithoutCurrent(): AdminAccountSession {
  const legacy: Partial<AdminAccountSession> = session()
  delete legacy.current
  return legacy as AdminAccountSession
}

function account(overrides: Partial<AdminAccount> = {}): AdminAccount {
  return {
    id: 'acc-9',
    kind: 'user',
    status: 'active',
    tenant: '',
    display_name: 'Ada',
    mfa_required: false,
    protected: false,
    password_set: true,
    identifiers: [
      { id: 'id-ada', kind: 'username', value: 'ada', proven: false, sign_in: true, contact: false, default_contact: false },
    ],
    created_at: '2026-10-15T12:00:00Z',
    ...overrides,
  }
}

function withSessions(
  overrides: Partial<AdminBackend> = {},
): ReturnType<typeof createAdminOperations> {
  return createAdminOperations(
    makeAdminBackend({
      listAccounts: () =>
        Promise.resolve({ accounts: [account()], next_cursor: '' }),
      ...overrides,
    }),
  )
}

async function loadAccount(
  user: ReturnType<typeof userEvent.setup>,
): Promise<void> {
  await chooseAccount(user, zhCN.sessions.accountLabel, 'Ada', 'Ada (ada)')
}

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((settle) => {
    resolve = settle
  })
  return { promise, resolve }
}

function revokeName(id: string): string {
  return zhCN.sessions.revokeAriaWithId.replace('{{id}}', id)
}

async function confirmRevoke(
  user: ReturnType<typeof userEvent.setup>,
  id: string,
): Promise<void> {
  await user.click(screen.getByRole('button', { name: revokeName(id) }))
  const dialog = await screen.findByRole('dialog')
  const confirm = within(dialog).getByRole('button', {
    name: zhCN.sessions.revokeConfirm,
  })
  expect(confirm).toHaveClass(buttonClasses.colorError)
  expect(confirm).not.toHaveClass(buttonClasses.colorPrimary)
  await user.click(confirm)
  await waitForCondition(() => {
    expect(screen.queryByRole('dialog')).toBeNull()
  })
}

describe('SessionsPage', () => {
  it('prompts for an account before listing', () => {
    const operations = withSessions()
    renderWithProviders(<SessionsPage />, { operations })
    expect(screen.getByText(zhCN.sessions.needAccount.title)).toBeInTheDocument()
  })

  it('sets the account prompt inside an outlined card that the refresh still points at', () => {
    const operations = withSessions()
    renderWithProviders(<SessionsPage />, { operations })

    const title = screen.getByText(zhCN.sessions.needAccount.title)
    expect(
      title.closest('.MuiCard-root.MuiPaper-outlined'),
      'outlined card around the account prompt',
    ).not.toBeNull()
    const describedBy = screen
      .getByRole('button', { name: zhCN.common.refresh })
      .getAttribute('aria-describedby')
    expect(document.getElementById(describedBy as string)).toHaveTextContent(
      zhCN.sessions.needAccount.description,
    )
  })

  it('puts the empty list placeholder below the list section heading', async () => {
    const user = userEvent.setup()
    const operations = withSessions({
      listAccountSessions: () => Promise.resolve([]),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)

    expect(
      screen.getByRole('heading', { name: zhCN.sessions.section.title }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('heading', {
        name: zhCN.sessions.empty.title,
        level: 3,
      }),
    ).toBeInTheDocument()
  })

  it('does not read an empty account scope on refresh', () => {
    const queried: string[] = []
    const operations = withSessions({
      listAccountSessions: (query) => {
        queried.push(query.id ?? '')
        return Promise.resolve([session()])
      },
    })
    renderWithProviders(<SessionsPage />, { operations })

    const refresh = screen.getByRole('button', { name: zhCN.common.refresh })
    expect(refresh).toHaveAttribute('aria-disabled', 'true')
    // The disabled control points at the page's own text, not a second copy.
    const describedBy = refresh.getAttribute('aria-describedby')
    expect(describedBy).not.toBeNull()
    expect(document.getElementById(describedBy as string)).toHaveTextContent(
      zhCN.sessions.needAccount.description,
    )
    // Never natively disabled, so the tooltip attaches to the button itself.
    expect(refresh.parentElement?.tagName).not.toBe('SPAN')
    fireEvent.click(refresh)
    expect(queried).toEqual([])
  })

  it('enables the refresh and drops its explanation once an account is chosen', async () => {
    const user = userEvent.setup()
    const operations = withSessions({
      listAccountSessions: () => Promise.resolve([session()]),
    })
    renderWithProviders(<SessionsPage />, { operations })
    const disabled = screen.getByRole('button', { name: zhCN.common.refresh })
    expect(disabled).toHaveAttribute('aria-disabled', 'true')

    await user.hover(disabled)
    expect(await screen.findByRole('tooltip')).toHaveTextContent(
      zhCN.sessions.needAccount.description,
    )

    await loadAccount(user)
    await waitForCondition(() => {
      expect(
        screen.getByRole('button', { name: zhCN.common.refresh }),
      ).not.toHaveAttribute('aria-disabled', 'true')
    })
    const enabled = screen.getByRole('button', { name: zhCN.common.refresh })
    expect(enabled).not.toHaveAttribute('aria-describedby')
    expect(enabled.parentElement?.tagName).not.toBe('SPAN')
  })

  it('keeps a refresh in flight focusable and drops a second activation', async () => {
    const user = userEvent.setup()
    let reads = 0
    let finishRefresh!: (sessions: readonly AdminAccountSession[]) => void
    const operations = withSessions({
      listAccountSessions: () => {
        reads += 1
        if (reads === 1) {
          return Promise.resolve([session()])
        }
        return new Promise<readonly AdminAccountSession[]>((resolve) => {
          finishRefresh = resolve
        })
      },
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText('sess-1')

    await user.click(screen.getByRole('button', { name: zhCN.common.refresh }))
    const refresh = screen.getByRole('button', { name: zhCN.common.refresh })
    await waitForCondition(() => {
      expect(refresh).toHaveAttribute('aria-busy', 'true')
    })
    expect(refresh).not.toBeDisabled()
    expect(refresh).toBe(document.activeElement)
    fireEvent.click(refresh)
    expect(reads).toBe(2)

    await act(async () => {
      finishRefresh([session()])
    })
    await waitForCondition(() => {
      expect(refresh).not.toHaveAttribute('aria-busy')
    })
    expect(reads).toBe(2)
    expect(refresh).toBe(document.activeElement)
  })

  it('disables the refresh while a revoke is in flight and issues no read from it', async () => {
    const user = userEvent.setup()
    const pending = deferred<void>()
    const reads: string[] = []
    const operations = withSessions({
      listAccountSessions: (query) => {
        reads.push(query.id ?? '')
        return Promise.resolve([session()])
      },
      revokeSession: () => pending.promise,
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText('sess-1')
    expect(reads).toEqual(['acc-9'])

    await user.click(
      screen.getByRole('button', {
        name: zhCN.sessions.revokeAriaWithId.replace('{{id}}', 'sess-1'),
      }),
    )
    const dialog = await screen.findByRole('dialog')
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.sessions.revokeConfirm }),
    )
    await waitForCondition(() => {
      expect(screen.queryByRole('dialog')).toBeNull()
    })

    const refresh = screen.getByRole('button', { name: zhCN.common.refresh })
    await waitForCondition(() => {
      expect(refresh).toHaveAttribute('aria-disabled', 'true')
    })
    expect(refresh).not.toHaveAttribute('aria-describedby')
    fireEvent.click(refresh)
    await act(async () => {
      await Promise.resolve()
    })
    expect(reads).toEqual(['acc-9'])

    await act(async () => {
      pending.resolve()
    })
    await waitForCondition(() => {
      expect(refresh).not.toHaveAttribute('aria-disabled', 'true')
    })
  })

  it('holds the account picker while a revoke is in flight', async () => {
    const user = userEvent.setup()
    const pending = deferred<void>()
    const operations = withSessions({
      listAccounts: () =>
        Promise.resolve({
          accounts: [
            account(),
            account({
              id: 'acc-10',
              display_name: 'Bob',
              identifiers: [
                { id: 'id-bob', kind: 'username', value: 'bob', proven: false, sign_in: true, contact: false, default_contact: false },
              ],
            }),
          ],
          next_cursor: '',
        }),
      listAccountSessions: () => Promise.resolve([session()]),
      revokeSession: () => pending.promise,
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText('sess-1')

    await user.click(
      screen.getByRole('button', {
        name: zhCN.sessions.revokeAriaWithId.replace('{{id}}', 'sess-1'),
      }),
    )
    const dialog = await screen.findByRole('dialog')
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.sessions.revokeConfirm }),
    )
    await waitForCondition(() => {
      expect(screen.queryByRole('dialog')).toBeNull()
    })

    // A change while the revoke settles would land its result under another
    // account's list, so the picker is held for the whole attempt.
    const picker = screen.getByRole('combobox', {
      name: zhCN.sessions.accountLabel,
    })
    await waitForCondition(() => {
      expect(picker).toBeDisabled()
    })

    await act(async () => {
      pending.resolve()
    })
    await waitForCondition(() => {
      expect(picker).not.toBeDisabled()
    })
    expect(
      await screen.findByText(zhCN.sessions.revokedNotice),
    ).toBeInTheDocument()
  })

  it('reads an account\'s sessions as soon as it is chosen', async () => {
    const user = userEvent.setup()
    const queried: string[] = []
    const operations = withSessions({
      listAccountSessions: (query) => {
        queried.push(query.id ?? '')
        return Promise.resolve([session()])
      },
    })
    renderWithProviders(<SessionsPage />, { operations })
    await chooseAccount(user, zhCN.sessions.accountLabel, 'Ada', 'Ada (ada)')
    await waitForCondition(() => {
      expect(queried).toEqual(['acc-9'])
    })
    expect(await screen.findByText('sess-1')).toBeInTheDocument()
  })

  it('marks the caller\'s current session and says its revoke signs them out', async () => {
    const user = userEvent.setup()
    const operations = withSessions({
      listAccountSessions: () =>
        Promise.resolve([
          session({ id: 'sess-current', current: true }),
          session({ id: 'sess-other', current: false }),
        ]),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText('sess-cur')
    const marker = screen.getByText(zhCN.sessions.current)
    expect(marker.closest('tr')).toHaveTextContent('sess-cur')
    expect(marker.closest('tr')).not.toHaveTextContent('sess-oth')
    await user.click(
      screen.getByRole('button', {
        name: zhCN.sessions.revokeAriaWithId.replace('{{id}}', 'sess-current'),
      }),
    )
    const dialog = await screen.findByRole('dialog')
    expect(
      within(dialog).getByText(
        zhCN.sessions.revokeMessageCurrent.replace('{{id}}', 'sess-current'),
      ),
    ).toBeInTheDocument()
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.common.cancel }),
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.sessions.revokeAriaWithId.replace('{{id}}', 'sess-other'),
      }),
    )
    const other = await screen.findByRole('dialog')
    expect(
      within(other).getByText(
        zhCN.sessions.revokeMessage.replace('{{id}}', 'sess-other'),
      ),
    ).toBeInTheDocument()
  })

  it('treats an answer without current as not the caller\'s session', async () => {
    const user = userEvent.setup()
    const operations = withSessions({
      listAccountSessions: () => Promise.resolve([sessionWithoutCurrent()]),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText('sess-1')
    expect(screen.queryByText(zhCN.sessions.current)).toBeNull()
    await user.click(
      screen.getByRole('button', {
        name: zhCN.sessions.revokeAriaWithId.replace('{{id}}', 'sess-1'),
      }),
    )
    const dialog = await screen.findByRole('dialog')
    expect(
      within(dialog).getByText(
        zhCN.sessions.revokeMessage.replace('{{id}}', 'sess-1'),
      ),
    ).toBeInTheDocument()
  })

  it('lists the sessions of the chosen account', async () => {
    const user = userEvent.setup()
    const operations = withSessions({
      listAccountSessions: () => Promise.resolve([session()]),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    expect(await screen.findByText('sess-1')).toBeInTheDocument()
    expect(screen.getByText(zhCN.sessions.assurance.multi)).toBeInTheDocument()
  })

  it('tags each session state with the shared status chip', async () => {
    const user = userEvent.setup()
    const operations = withSessions({
      listAccountSessions: () =>
        Promise.resolve([
          session({ id: 'sess-live' }),
          session({ id: 'sess-gone', revoked: true }),
        ]),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText('sess-liv')

    for (const [id, label] of [
      ['sess-liv', zhCN.sessions.active],
      ['sess-gon', zhCN.sessions.revoked],
    ] as const) {
      const row = screen.getByText(id).closest('tr') as HTMLElement
      expect(
        within(row).getByText(label).closest('.MuiChip-root'),
        `${id} state chip`,
      ).not.toBeNull()
    }
  })

  it('summarises the user agent into the device column with address and last activity below it', async () => {
    const user = userEvent.setup()
    const operations = withSessions({
      listAccountSessions: () =>
        Promise.resolve([
          session({
            id: 'sess-chrome',
            client_ip: '203.0.113.7',
            user_agent: CHROME_LINUX_UA,
          }),
        ]),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText('sess-chr')

    expect(
      screen.getByRole('columnheader', { name: '设备' }),
    ).toBeInTheDocument()
    const device = screen.getByText('Chrome · Linux')
    expect(device).toHaveAttribute('title', 'Chrome · Linux')
    const detail = detailLine(
      '203.0.113.7',
      renderedTime('2026-10-15T12:30:00Z'),
    )
    const caption = detailCaptionOf('sess-chr')
    expect(caption).toHaveTextContent(detail)
    const segments = formatInstantSegments(
      '2026-10-15T12:30:00Z',
      'zh-CN',
      { timeZone: TEST_TIME_ZONE },
    )
    const dateSegment = within(caption).getByText(segments.date)
    const timeSegment = within(caption).getByText(segments.time)
    expect(dateSegment).toHaveStyle({ whiteSpace: 'nowrap' })
    expect(timeSegment).toHaveStyle({ whiteSpace: 'nowrap' })
    const instantGroup = dateSegment.parentElement
    expect(instantGroup).not.toBeNull()
    expect(instantGroup).toBe(timeSegment.parentElement)
    expect(instantGroup).toHaveStyle({ whiteSpace: 'nowrap' })
    expect(instantGroup).toHaveTextContent(
      `${segments.date}${segments.separator}${segments.time}`,
    )
    expect(
      within(caption).getByText(
        zhCN.sessions.rowActivity.replace('{{time}}', '').trim(),
      ),
    ).toHaveStyle({ whiteSpace: 'nowrap' })
    expect(caption).toHaveStyle({ overflowWrap: 'normal' })
    expect(screen.queryByText(CHROME_LINUX_UA)).toBeNull()
    expect(document.body).not.toHaveTextContent('Mozilla/5.0')
  })

  it('writes the device detail line from the address and last activity, omitting either missing part', async () => {
    const user = userEvent.setup()
    const activity = renderedTime('2026-10-15T12:30:00Z')
    const operations = withSessions({
      listAccountSessions: () =>
        Promise.resolve([
          session({
            id: 'd-both-1',
            client_ip: '203.0.113.7',
            last_seen_at: '2026-10-15T12:30:00Z',
          }),
          session({
            id: 'd-addr-2',
            client_ip: '198.51.100.4',
            last_seen_at: '',
          }),
          session({
            id: 'd-act-3',
            client_ip: '',
            last_seen_at: '2026-10-15T12:30:00Z',
          }),
          session({ id: 'd-none-4', client_ip: '', last_seen_at: '' }),
        ]),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText('d-both-1')

    expect(detailCaptionOf('d-both-1')).toHaveTextContent(
      detailLine('203.0.113.7', activity),
    )

    const addressed = deviceCellOf('d-addr-2').querySelector(
      '.MuiTypography-caption',
    )
    expect(addressed).toHaveTextContent('198.51.100.4')
    expect(addressed).not.toHaveTextContent('最近活动')

    expect(detailCaptionOf('d-act-3')).toHaveTextContent(
      activityLine(activity),
    )

    expect(
      deviceCellOf('d-none-4').querySelector('.MuiTypography-caption'),
    ).toBeNull()
    expect(deviceCellOf('d-none-4')).not.toHaveTextContent('最近活动')
  })

  it('writes the unknown device when the user agent is missing or unrecognised', async () => {
    const user = userEvent.setup()
    const activity = renderedTime('2026-10-15T12:30:00Z')
    const operations = withSessions({
      listAccountSessions: () =>
        Promise.resolve([
          session({
            id: 'sess-empty',
            user_agent: '',
            client_ip: '203.0.113.7',
            last_seen_at: '2026-10-15T12:30:00Z',
          }),
          session({
            id: 'sess-odd',
            user_agent: 'raw-unknown-agent',
            client_ip: '',
            last_seen_at: '',
          }),
        ]),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText('sess-emp')

    const emptyDevice = deviceCellOf('sess-emp')
    const oddDevice = deviceCellOf('sess-odd')
    expect(emptyDevice).toHaveTextContent('未知设备')
    expect(oddDevice).toHaveTextContent('未知设备')
    expect(detailCaptionOf('sess-emp')).toHaveTextContent(
      detailLine('203.0.113.7', activity),
    )
    expect(oddDevice.querySelector('.MuiTypography-caption')).toBeNull()
    expect(screen.queryByText('raw-unknown-agent')).toBeNull()
  })

  it('puts the current-session chip in the device column, not the created column', async () => {
    const user = userEvent.setup()
    const operations = withSessions({
      listAccountSessions: () =>
        Promise.resolve([
          session({ id: 'sess-current', current: true }),
          session({ id: 'sess-other', current: false }),
        ]),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText('sess-cur')

    const headers = screen
      .getAllByRole('columnheader')
      .map((cell) => cell.textContent)
    const deviceIndex = headers.indexOf('设备')
    const createdIndex = headers.indexOf(zhCN.sessions.column.created)
    expect(deviceIndex).toBe(0)
    expect(createdIndex).toBeGreaterThan(deviceIndex)

    const currentRow = screen
      .getByText('sess-cur')
      .closest('tr') as HTMLElement
    const currentCells = within(currentRow).getAllByRole('cell')
    expect(
      within(currentCells[deviceIndex] as HTMLElement).getByText(
        zhCN.sessions.current,
      ),
    ).toBeInTheDocument()
    expect(
      within(currentCells[createdIndex] as HTMLElement).queryByText(
        zhCN.sessions.current,
      ),
    ).toBeNull()

    const otherRow = screen
      .getByText('sess-oth')
      .closest('tr') as HTMLElement
    expect(within(otherRow).queryByText(zhCN.sessions.current)).toBeNull()
  })

  it('names session kinds and verification strength in product wording', async () => {
    const user = userEvent.setup()
    const operations = withSessions({
      listAccountSessions: () =>
        Promise.resolve([
          session({ id: 'kind-browser', kind: 'browser', assurance: 2 }),
          session({ id: 'kind-token', kind: 'token', assurance: 1 }),
          session({ id: 'kind-other', kind: 'workload', assurance: 0 }),
          session({ id: 'kind-unknown', kind: 'service', assurance: 3 }),
        ]),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText('kind-bro')

    expect(
      screen.getByRole('columnheader', { name: '验证强度' }),
    ).toBeInTheDocument()
    expect(screen.getByRole('columnheader', { name: '类型' })).toBeInTheDocument()
    expect(screen.getByText('浏览器')).toBeInTheDocument()
    expect(screen.getByText('令牌')).toBeInTheDocument()
    expect(screen.getAllByText('其他')).toHaveLength(2)
    expect(screen.getByText('两步验证')).toBeInTheDocument()
    expect(screen.getByText('未经两步验证')).toBeInTheDocument()
    expect(screen.getAllByText('未声明')).toHaveLength(2)
    expect(document.body).not.toHaveTextContent('多因子')
    expect(document.body).not.toHaveTextContent('单因子')
    expect(document.body).not.toHaveTextContent('保证级别')
    expect(screen.queryByText('browser')).toBeNull()
    expect(screen.queryByText('token')).toBeNull()
  })

  it('raises its compact actions to the 44px floor under a coarse pointer', async () => {
    const user = userEvent.setup()
    const operations = withSessions({
      listAccountSessions: () => Promise.resolve([session()]),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    const revoke = await screen.findByRole('button', {
      name: zhCN.sessions.revokeAriaWithId.replace('{{id}}', 'sess-1'),
    })
    expect(hasCoarsePointerTouchTarget(revoke)).toBe(true)
    expect(
      hasCoarsePointerTouchTarget(
        screen.getByRole('button', { name: zhCN.common.refresh }),
      ),
    ).toBe(true)
  })

  it('labels each assurance level', async () => {
    const user = userEvent.setup()
    const operations = withSessions({
      listAccountSessions: () =>
        Promise.resolve([
          session({ id: 'a', assurance: 0 }),
          session({ id: 'b', assurance: 1 }),
          session({ id: 'c', assurance: 2 }),
        ]),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    expect(await screen.findByText(zhCN.sessions.assurance.none)).toBeInTheDocument()
    expect(screen.getByText(zhCN.sessions.assurance.single)).toBeInTheDocument()
    expect(screen.getByText(zhCN.sessions.assurance.multi)).toBeInTheDocument()
  })

  it('revokes a session through the bundle', async () => {
    const user = userEvent.setup()
    const revoked: string[] = []
    const operations = withSessions({
      listAccountSessions: () => Promise.resolve([session()]),
      revokeSession: (input) => {
        revoked.push(input.sessionId)
        return Promise.resolve()
      },
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText('sess-1')
    await user.click(
      screen.getByRole('button', {
        name: zhCN.sessions.revokeAriaWithId.replace('{{id}}', 'sess-1'),
      }),
    )
    const dialog = await screen.findByRole('dialog')
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.sessions.revokeConfirm }),
    )
    await waitForCondition(() => {
      expect(revoked).toEqual(['sess-1'])
    })
    expect(
      await screen.findByText(zhCN.sessions.revokedNotice),
    ).toBeInTheDocument()
  })

  it('keeps focus on the revoke control while its write is in flight', async () => {
    const user = userEvent.setup()
    const pending = deferred<void>()
    let rows = [session({ id: 'sess-a' }), session({ id: 'sess-b' })]
    const operations = withSessions({
      listAccountSessions: () => Promise.resolve(rows),
      revokeSession: (input) => {
        rows = rows.filter((row) => row.id !== input.sessionId)
        return pending.promise
      },
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText('sess-a')

    await confirmRevoke(user, 'sess-a')

    const revoke = screen.getByRole('button', { name: revokeName('sess-a') })
    expect(revoke).toBe(document.activeElement)
    expect(revoke).toHaveAttribute('aria-disabled', 'true')
    expect(revoke).toHaveAttribute('aria-busy', 'true')

    await act(async () => {
      pending.resolve()
    })
  })

  it('holds sibling revoke controls back while one row is in flight', async () => {
    const user = userEvent.setup()
    const pending = deferred<void>()
    let rows = [
      session({ id: 'sess-a' }),
      session({ id: 'sess-b' }),
      session({ id: 'sess-c' }),
    ]
    const revokeSession = vi.fn((input: AdminRevokeSessionInput) => {
      rows = rows.filter((row) => row.id !== input.sessionId)
      return pending.promise
    })
    const operations = withSessions({
      listAccountSessions: () => Promise.resolve(rows),
      revokeSession,
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText('sess-b')

    await confirmRevoke(user, 'sess-b')
    expect(revokeSession).toHaveBeenCalledTimes(1)

    const sibling = screen.getByRole('button', { name: revokeName('sess-a') })
    expect(sibling).toHaveAttribute('aria-disabled', 'true')
    expect(sibling).not.toHaveAttribute('aria-busy', 'true')
    expect(sibling).not.toHaveAccessibleDescription()

    await user.click(sibling)
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(revokeSession).toHaveBeenCalledTimes(1)

    await act(async () => {
      pending.resolve()
    })
  })

  it('clears a landed revoke confirmation on the page refresh', async () => {
    const user = userEvent.setup()
    const operations = withSessions({
      listAccountSessions: () => Promise.resolve([session()]),
      revokeSession: () => Promise.resolve(),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText('sess-1')

    await user.click(
      screen.getByRole('button', {
        name: zhCN.sessions.revokeAriaWithId.replace('{{id}}', 'sess-1'),
      }),
    )
    const dialog = await screen.findByRole('dialog')
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.sessions.revokeConfirm }),
    )

    expect(
      await screen.findByText(zhCN.sessions.revokedNotice),
    ).toBeInTheDocument()
    await waitForCondition(() => {
      expect(screen.queryByRole('dialog')).toBeNull()
    })

    await user.click(
      screen.getByRole('button', { name: zhCN.common.refresh }),
    )
    await waitForCondition(() => {
      expect(screen.queryByText(zhCN.sessions.revokedNotice)).toBeNull()
    })
  })

  it('clears a refused revoke through the page refresh', async () => {
    const user = userEvent.setup()
    const operations = withSessions({
      listAccountSessions: () => Promise.resolve([session()]),
      revokeSession: () => Promise.reject({ code: 'authn.conflict' }),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText('sess-1')

    await user.click(
      screen.getByRole('button', {
        name: zhCN.sessions.revokeAriaWithId.replace('{{id}}', 'sess-1'),
      }),
    )
    const dialog = await screen.findByRole('dialog')
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.sessions.revokeConfirm }),
    )

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(zhCN.errors.authn.conflict)
    await waitForCondition(() => {
      expect(screen.queryByRole('dialog')).toBeNull()
    })

    await user.click(
      screen.getByRole('button', { name: zhCN.common.refresh }),
    )
    await waitForCondition(() => {
      expect(screen.queryByRole('alert')).toBeNull()
    })
  })

  it('clears the revoke result when another account is chosen', async () => {
    const user = userEvent.setup()
    const operations = withSessions({
      listAccounts: () =>
        Promise.resolve({
          accounts: [
            account(),
            account({
              id: 'acc-10',
              display_name: 'Bob',
              identifiers: [
                { id: 'id-bob', kind: 'username', value: 'bob', proven: false, sign_in: true, contact: false, default_contact: false },
              ],
            }),
          ],
          next_cursor: '',
        }),
      listAccountSessions: () => Promise.resolve([session()]),
      revokeSession: () => Promise.resolve(),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await chooseAccount(user, zhCN.sessions.accountLabel, 'Ada', 'Ada (ada)')
    await screen.findByText('sess-1')

    await user.click(
      screen.getByRole('button', {
        name: zhCN.sessions.revokeAriaWithId.replace('{{id}}', 'sess-1'),
      }),
    )
    const dialog = await screen.findByRole('dialog')
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.sessions.revokeConfirm }),
    )
    expect(
      await screen.findByText(zhCN.sessions.revokedNotice),
    ).toBeInTheDocument()
    await waitForCondition(() => {
      expect(screen.queryByRole('dialog')).toBeNull()
    })

    await chooseAccount(user, zhCN.sessions.accountLabel, 'Bob', 'Bob (bob)')
    await waitForCondition(() => {
      expect(screen.queryByText(zhCN.sessions.revokedNotice)).toBeNull()
    })
  })

  it('renders the retryable error placeholder when the read fails', async () => {
    const user = userEvent.setup()
    const operations = withSessions({
      listAccountSessions: () => Promise.reject(new Error('boom')),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    expect(await screen.findByText(zhCN.sessions.error.title)).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.sessions.error.description),
    ).toBeInTheDocument()
  })

  it('renders the permission placeholder with no retry when the read is refused with 403', async () => {
    const user = userEvent.setup()
    const operations = withSessions({
      listAccountSessions: () =>
        Promise.reject({ status: 403, code: 'client.http.403' }),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    expect(await screen.findByText(zhCN.forbidden.title)).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.sessions.retry }),
    ).toBeNull()
  })

  it('declares the designed column priorities and caps the primary identity', async () => {
    const user = userEvent.setup()
    const id = 'sess-0123456789abcdef'
    const operations = withSessions({
      listAccountSessions: () =>
        Promise.resolve([session({ id, current: true })]),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText(id.slice(0, 8))

    const header = (label: string): Element =>
      screen.getByRole('columnheader', { name: label })
    expect(columnVisibility(header('设备'))).toBeNull()
    expect(columnVisibility(header(zhCN.sessions.column.id))).toEqual({
      hiddenAt: 0,
      visibleFrom: 1152,
    })
    expect(columnVisibility(header(zhCN.sessions.column.kind))).toEqual({
      hiddenAt: 0,
      visibleFrom: 1152,
    })
    expect(columnVisibility(header(zhCN.sessions.column.assurance))).toEqual({
      hiddenAt: 0,
      visibleFrom: 900,
    })
    expect(columnVisibility(header(zhCN.sessions.column.created))).toEqual({
      hiddenAt: 0,
      visibleFrom: 600,
    })
    expect(columnVisibility(header(zhCN.sessions.column.expires))).toEqual({
      hiddenAt: 0,
      visibleFrom: 1152,
    })
    expect(columnVisibility(header(zhCN.sessions.column.state))).toEqual({
      hiddenAt: 0,
      visibleFrom: 600,
    })
    expect(columnVisibility(header(zhCN.sessions.column.actions))).toBeNull()

    const headerLabels = screen
      .getAllByRole('columnheader')
      .map((cell) => cell.textContent)
    expect(
      screen.queryByRole('columnheader', {
        name: zhCN.sessions.column.lastSeen,
      }),
    ).toBeNull()
    expect(headerLabels).toEqual([
      '设备',
      zhCN.sessions.column.id,
      zhCN.sessions.column.kind,
      zhCN.sessions.column.assurance,
      zhCN.sessions.column.created,
      zhCN.sessions.column.expires,
      zhCN.sessions.column.state,
      zhCN.sessions.column.actions,
    ])

    const row = screen.getByText(id.slice(0, 8)).closest('tr') as HTMLElement
    const rowCells = within(row).getAllByRole('cell')
    const deviceCell = rowCells[0] as HTMLElement
    const idCell = rowCells[1] as HTMLElement
    const createdIndex = headerLabels.indexOf(zhCN.sessions.column.created)
    const createdCell = rowCells[createdIndex] as HTMLElement

    expect(
      within(deviceCell).getByText(zhCN.sessions.current),
    ).toBeInTheDocument()
    expect(
      within(createdCell).queryByText(zhCN.sessions.current),
    ).toBeNull()
    expect(within(idCell).queryByText(zhCN.sessions.current)).toBeNull()

    const deviceText = within(deviceCell).getByText('Chrome · Linux')
    expect(deviceText).toHaveAttribute('title', 'Chrome · Linux')
    const deviceWrapper = deviceCell.firstElementChild
    expect(deviceWrapper).not.toBeNull()
    expect(containerMaxWidthOf(deviceWrapper as Element)).toEqual(
      new Map([
        [0, 160],
        [900, 200],
      ]),
    )

    const prefix = screen.getByText(id.slice(0, 8))
    expect(prefix.closest('td')).toBe(idCell)
    expect(within(idCell).queryByText(id)).toBeNull()
    expect(idCell).toHaveAttribute('title', id)
    expect(
      within(idCell).getByRole('button', {
        name: COPY_VALUE.replace('{{value}}', id),
      }),
    ).toBeInTheDocument()

    for (const label of [zhCN.sessions.column.expires]) {
      const index = headerLabels.indexOf(label)
      expect(index).toBeGreaterThanOrEqual(0)
      expect(header(label)).toHaveStyle({ whiteSpace: 'nowrap' })
      const wrapper = rowCells[index]?.firstElementChild
      expect(wrapper).not.toBeNull()
      expect(wrapper).toHaveStyle({ whiteSpace: 'normal' })
      const segments = Array.from(wrapper?.children ?? [])
      expect(segments).toHaveLength(2)
      for (const segment of segments) {
        expect(segment).toHaveStyle({ whiteSpace: 'nowrap' })
      }
    }
  })

  it('re-reads the chosen account sessions on refresh', async () => {
    const user = userEvent.setup()
    const listAccountSessions = vi.fn(() => Promise.resolve([session()]))
    const operations = withSessions({ listAccountSessions })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText('sess-1')

    const before = listAccountSessions.mock.calls.length
    await user.click(
      screen.getByRole('button', { name: zhCN.common.refresh }),
    )
    await waitForCondition(() =>
      expect(listAccountSessions.mock.calls.length).toBe(before + 1),
    )
  })

  it('has no axe violations', async () => {
    const user = userEvent.setup()
    const operations = withSessions({
      listAccountSessions: () => Promise.resolve([session()]),
    })
    renderWithProviders(<SessionsPage />, { operations })
    await loadAccount(user)
    await screen.findByText('sess-1')
    await expectNoAxeViolations()
  })
})
