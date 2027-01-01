import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { page } from 'vitest/browser'
import { formatInstantSegments } from '@speed/i18n'
import { themePresets } from '@speed/theme-presets'
import { TEST_TIME_ZONE } from '@speed/test-utils/render'
import { SessionsPage } from './SessionsPage.js'
import { renderWithProviders } from '../test-utils/render.js'
import { chooseAccount } from '../test-utils/account-selector.js'
import {
  accountFixture,
  createAdminOperations,
  makeAdminBackend,
} from '../test-utils/operations.js'
import {
  expectColumnsVisibleAtContainerWidths,
  expectNoHorizontalOverflow,
} from '../test-utils/browser-overflow.js'
import type {
  AdminAccountSession,
  AdminRevokeSessionInput,
} from './operations.js'
import enUS from './locales/en-US.json' with { type: 'json' }
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const FLOOR_WIDTHS = [600, 900, 1200] as const

function lineTopsOfText(root: HTMLElement, text: string): Set<number> {
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
  for (let node = walker.nextNode(); node !== null; node = walker.nextNode()) {
    const content = node.textContent ?? ''
    const start = content.indexOf(text)
    if (start < 0) continue
    const range = document.createRange()
    range.setStart(node, start)
    range.setEnd(node, start + text.length)
    return new Set(
      Array.from(range.getClientRects(), (rect) => Math.round(rect.top)),
    )
  }
  throw new Error(`the detail line holds no "${text}" text`)
}

function detailLineTops(root: HTMLElement): Set<number> {
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
  const tops = new Set<number>()
  for (let node = walker.nextNode(); node !== null; node = walker.nextNode()) {
    if ((node.textContent ?? '').trim() === '') continue
    const range = document.createRange()
    range.selectNodeContents(node)
    for (const rect of range.getClientRects()) {
      tops.add(Math.round(rect.top))
    }
  }
  return tops
}

const ACCOUNT = accountFixture({
  id: 'acc-9',
  display_name: 'Ada',
})

const SAMSUNG_CHROMEOS_UA =
  'Mozilla/5.0 (X11; CrOS x86_64 14541.0.0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36 SamsungBrowser/25.0'

const SESSIONS: readonly AdminAccountSession[] = [
  {
    id: 'session-identifier-with-a-long-value-0001',
    kind: 'browser',
    client_ip: '2001:0db8:85a3:0000:0000:8a2e:0370:7334',
    user_agent: SAMSUNG_CHROMEOS_UA,
    assurance: 1,
    auth_time: '2026-09-28T16:38:00Z',
    created_at: '2026-09-28T16:38:00Z',
    last_seen_at: '2026-09-28T16:38:00Z',
    expires_at: '2026-09-29T16:38:00Z',
    revoked: true,
    current: false,
  },
  {
    id: 'session-identifier-with-a-long-value-0002',
    kind: 'token',
    client_ip: '203.0.113.7',
    user_agent:
      'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36',
    assurance: 1,
    auth_time: '2026-09-28T16:38:00Z',
    created_at: '2026-09-28T16:38:00Z',
    last_seen_at: '2026-09-28T16:38:00Z',
    expires_at: '2026-09-29T16:38:00Z',
    revoked: false,
    current: true,
  },
]

function deferred<T>(): {
  readonly promise: Promise<T>
  readonly resolve: (value: T) => void
} {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((settle) => {
    resolve = settle
  })
  return { promise, resolve }
}

function sessionRow(id: string): AdminAccountSession {
  return {
    id,
    kind: 'refresh',
    client_ip: '203.0.113.7',
    user_agent:
      'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36',
    assurance: 2,
    auth_time: '2026-09-28T16:38:00Z',
    created_at: '2026-09-28T16:38:00Z',
    last_seen_at: '2026-09-28T16:38:00Z',
    expires_at: '2026-09-29T16:38:00Z',
    revoked: false,
    current: false,
  }
}

function revokeName(id: string): string {
  return enUS.sessions.revokeAriaWithId.replace('{{id}}', id)
}

async function revokeRow(
  ids: readonly string[],
  target: string,
  gate?: Promise<void>,
): Promise<void> {
  let rows = ids.map(sessionRow)
  const operations = createAdminOperations(
    makeAdminBackend({
      listAccounts: () =>
        Promise.resolve({ accounts: [ACCOUNT], next_cursor: '' }),
      listAccountSessions: () => Promise.resolve(rows),
      revokeSession: (input: AdminRevokeSessionInput) => {
        rows = rows.filter((row) => row.id !== input.sessionId)
        return gate ?? Promise.resolve()
      },
    }),
  )
  renderWithProviders(<SessionsPage />, { operations, language: 'en-US' })
  const user = userEvent.setup()
  await chooseAccount(user, enUS.sessions.accountLabel, 'Ada', 'Ada')
  await screen.findByText(ids[0]!)
  await user.click(screen.getByRole('button', { name: revokeName(target) }))
  const dialog = await screen.findByRole('dialog')
  await user.click(
    within(dialog).getByRole('button', { name: enUS.sessions.revokeConfirm }),
  )
  await waitFor(() => {
    expect(screen.queryByRole('dialog')).toBeNull()
  })
}

describe('SessionsPage revoke focus in Chromium', () => {
  it('keeps the activating control focused, then moves to the next row', async () => {
    await page.viewport(1200, 900)
    const pending = deferred<void>()
    await revokeRow(['sess-a', 'sess-b', 'sess-c'], 'sess-b', pending.promise)

    const revoke = screen.getByRole('button', { name: revokeName('sess-b') })
    await waitFor(() => expect(revoke).toHaveAttribute('aria-busy', 'true'))
    await waitFor(() => expect(revoke).toHaveFocus())

    pending.resolve()
    await waitFor(() => expect(screen.queryByText('sess-b')).toBeNull())
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: revokeName('sess-c') }),
      ).toHaveFocus(),
    )
    expect(document.activeElement).not.toBe(document.body)
  })

  it('moves focus to the previous row when the last row is revoked', async () => {
    await page.viewport(1200, 900)
    await revokeRow(['sess-a', 'sess-b', 'sess-c'], 'sess-c')

    await waitFor(() => expect(screen.queryByText('sess-c')).toBeNull())
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: revokeName('sess-b') }),
      ).toHaveFocus(),
    )
    expect(document.activeElement).not.toBe(document.body)
  })

  it('moves focus to the section heading when the only row is revoked', async () => {
    await page.viewport(1200, 900)
    await revokeRow(['sess-a'], 'sess-a')

    await waitFor(() => expect(screen.queryByText('sess-a')).toBeNull())
    await waitFor(() => expect(document.activeElement).not.toBe(document.body))
    const heading = screen.getByRole('heading', {
      name: enUS.sessions.section.title,
    })
    expect(heading).toHaveFocus()
    expect(heading).toHaveAttribute('tabindex', '-1')
  })
})

describe('SessionsPage horizontal overflow in Chromium', () => {
  for (const width of FLOOR_WIDTHS) {
    it(`keeps the session table inside a ${width}px viewport`, async () => {
      await page.viewport(width, 900)

      const operations = createAdminOperations(
        makeAdminBackend({
          listAccounts: () =>
            Promise.resolve({ accounts: [ACCOUNT], next_cursor: '' }),
          listAccountSessions: () => Promise.resolve(SESSIONS),
        }),
      )
      renderWithProviders(<SessionsPage />, { operations, language: 'en-US' })

      const user = userEvent.setup()
      await chooseAccount(user, enUS.sessions.accountLabel, 'Ada', 'Ada')

      await expectNoHorizontalOverflow()
    })
  }
})

describe('SessionsPage columns at laptop width in Chromium', () => {
  it('shows the eight designed columns at 1184px and 1152px laptop containers', async () => {
    await page.viewport(1512, 982)

    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({ accounts: [ACCOUNT], next_cursor: '' }),
        listAccountSessions: () => Promise.resolve(SESSIONS),
      }),
    )
    renderWithProviders(<SessionsPage />, { operations, language: 'en-US' })

    const user = userEvent.setup()
    await chooseAccount(user, enUS.sessions.accountLabel, 'Ada', 'Ada')
    await screen.findByRole('columnheader', {
      name: enUS.sessions.column.device,
    })

    const columns = [
      enUS.sessions.column.device,
      enUS.sessions.column.id,
      enUS.sessions.column.kind,
      enUS.sessions.column.assurance,
      enUS.sessions.column.created,
      enUS.sessions.column.expires,
      enUS.sessions.column.state,
      enUS.sessions.column.actions,
    ]
    const headers = Array.from(
      document.querySelectorAll('.MuiTableContainer-root thead th'),
    ).map((cell) => cell.textContent)
    expect(headers).toEqual(columns)

    await expectColumnsVisibleAtContainerWidths({
      widths: [1184, 1152],
      columns,
    })
  })
})

describe('SessionsPage device detail wrapping in Chromium', () => {
  for (const { width, preset, language } of [
    { width: 1512, preset: 'default', language: 'zh-CN' },
    { width: 1512, preset: 'compact', language: 'zh-CN' },
    { width: 1512, preset: 'compact', language: 'en-US' },
    { width: 390, preset: 'default', language: 'zh-CN' },
  ] as const) {
    it(`keeps the date and clock segments whole when the detail line wraps at ${width}px (${preset}, ${language})`, async () => {
      await page.viewport(width, width === 390 ? 844 : 982)
      const copy = language === 'en-US' ? enUS : zhCN
      const lastSeen = '2026-12-27T15:00:00Z'
      const segments = formatInstantSegments(lastSeen, language, {
        timeZone: TEST_TIME_ZONE,
      })
      const operations = createAdminOperations(
        makeAdminBackend({
          listAccounts: () =>
            Promise.resolve({ accounts: [ACCOUNT], next_cursor: '' }),
          listAccountSessions: () =>
            Promise.resolve([
              {
                ...sessionRow('wrap-session'),
                client_ip: '203.0.113.7',
                last_seen_at: lastSeen,
              },
            ]),
        }),
      )
      renderWithProviders(<SessionsPage />, {
        operations,
        language,
        presets: themePresets,
        defaultPreset: preset,
      })

      const user = userEvent.setup()
      await chooseAccount(user, copy.sessions.accountLabel, 'Ada', 'Ada')
      await screen.findByText('wrap-ses')

      const detail = document.querySelector(
        '.MuiTypography-caption',
      ) as HTMLElement | null
      expect(detail).not.toBeNull()
      const detailElement = detail as HTMLElement
      expect(detailElement.textContent).toContain(segments.date)
      expect(detailElement.textContent).toContain(segments.time)
      expect(detailLineTops(detailElement).size).toBeGreaterThan(1)
      const addressTops = lineTopsOfText(detailElement, '203.0.113.7')
      const activityTops = lineTopsOfText(
        detailElement,
        copy.sessions.rowActivity.replace('{{time}}', '').trim(),
      )
      const dateTops = lineTopsOfText(detailElement, segments.date)
      const timeTops = lineTopsOfText(detailElement, segments.time)
      expect(addressTops.size).toBe(1)
      expect(activityTops.size).toBe(1)
      expect(dateTops.size).toBe(1)
      expect(timeTops.size).toBe(1)
      expect(dateTops).toEqual(timeTops)
    })
  }
})

describe('SessionsPage account selector width in Chromium', () => {
  it('shows a chosen "name (username)" label whole at 1512x982', async () => {
    await page.viewport(1512, 982)
    const operator = accountFixture({
      id: 'acc-op',
      display_name: 'Demo Operator',
      identifiers: [
        { id: 'id-op', kind: 'username', value: 'operator', proven: false, sign_in: true, contact: false, default_contact: false },
      ],
    })
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({ accounts: [operator], next_cursor: '' }),
        listAccountSessions: () => Promise.resolve([sessionRow('sess-op')]),
      }),
    )
    renderWithProviders(<SessionsPage />, { operations, language: 'zh-CN' })

    const user = userEvent.setup()
    await chooseAccount(
      user,
      zhCN.sessions.accountLabel,
      'Demo',
      'Demo Operator (operator)',
    )
    await document.fonts.ready
    const input = screen.getByRole('combobox', {
      name: zhCN.sessions.accountLabel,
    })
    expect(input).toHaveValue('Demo Operator (operator)')
    expect(
      input.scrollWidth,
      'the chosen label overflows the account box',
    ).toBeLessThanOrEqual(input.clientWidth)
  })
})

describe('SessionsPage pinned actions column in Chromium', () => {
  // Narrow enough that the session table scrolls: at the phone content width
  // the device column truncates and the table fits.
  const NARROW_CONTAINER_WIDTH = 240

  it('pins the actions column to the right edge while the session table scrolls', async () => {
    await page.viewport(390, 844)
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({ accounts: [ACCOUNT], next_cursor: '' }),
        listAccountSessions: () => Promise.resolve([sessionRow('sess-pin')]),
      }),
    )
    renderWithProviders(
      <div style={{ width: NARROW_CONTAINER_WIDTH }}>
        <SessionsPage />
      </div>,
      { operations, language: 'en-US' },
    )
    const user = userEvent.setup()
    await chooseAccount(user, enUS.sessions.accountLabel, 'Ada', 'Ada')
    await screen.findByRole('button', { name: revokeName('sess-pin') })
    await document.fonts.ready

    // Queried on every attempt: the table may re-render between attempts.
    await waitFor(() => {
      const revoke = screen.getByRole('button', { name: revokeName('sess-pin') })
      const cell = revoke.closest('td')!
      const container = revoke.closest('.MuiTableContainer-root')!
      expect(
        container.scrollWidth,
        'the session table scrolls at this width',
      ).toBeGreaterThan(container.clientWidth + 1)
      expect(
        cell.getBoundingClientRect().right,
        'the actions cell right edge',
      ).toBeLessThanOrEqual(container.getBoundingClientRect().right + 1)
    })
  })
})

describe('SessionsPage current-session chip at phone width in Chromium', () => {
  it('keeps the current-session chip inside the device cell and truncates the device name', async () => {
    await page.viewport(390, 844)

    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({ accounts: [ACCOUNT], next_cursor: '' }),
        listAccountSessions: () =>
          Promise.resolve([
            {
              ...sessionRow('sess-phone'),
              client_ip: '2001:db8::1',
              user_agent: SAMSUNG_CHROMEOS_UA,
              current: true,
            },
          ]),
      }),
    )
    renderWithProviders(<SessionsPage />, { operations, language: 'en-US' })

    const user = userEvent.setup()
    await chooseAccount(user, enUS.sessions.accountLabel, 'Ada', 'Ada')
    await screen.findByText('sess-pho')

    const deviceName = screen.getByTitle('Samsung Internet · ChromeOS')
    const chip = screen
      .getByText(enUS.sessions.current)
      .closest('.MuiChip-root') as HTMLElement
    const deviceCell = chip.closest('td') as HTMLElement
    expect(deviceCell).not.toBeNull()

    const cellRect = deviceCell.getBoundingClientRect()
    const chipRect = chip.getBoundingClientRect()
    expect(chipRect.width).toBeGreaterThan(0)
    expect(chipRect.right).toBeLessThanOrEqual(cellRect.right + 1)
    expect(chipRect.left).toBeGreaterThanOrEqual(cellRect.left - 1)
    expect(deviceName.scrollWidth).toBeGreaterThan(deviceName.clientWidth)
  })
})
