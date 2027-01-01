// Container queries, column priorities and real font metrics are only
// measurable in a browser, as are the browser's own focus rules.
import { beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { page } from 'vitest/browser'
import { attachSession } from '@speed/auth-core'
import { TenantRosterPage } from './TenantRosterPage.js'
import { renderWithProviders } from '../test-utils/render.js'
import {
  createAdminOperations,
  makeAdminBackend,
  tenantFixture,
  transferFixture,
} from '../test-utils/operations.js'
import {
  AUTHENTICATED_SNAPSHOT,
  createStepUpSession,
} from '../test-utils/session.js'
import { expectNoHorizontalOverflow } from '../test-utils/browser-overflow.js'
import enUS from './locales/en-US.json' with { type: 'json' }
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const FLOOR_WIDTHS = [390, 600, 900, 1200] as const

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

function nextFrame(): Promise<void> {
  return new Promise((resolve) => {
    requestAnimationFrame(() => resolve())
  })
}

function describeActiveElement(): string {
  const active = document.activeElement
  if (active === null) {
    return 'null'
  }
  const label = active.getAttribute('aria-label')
  const textContent = (active.textContent ?? '').replace(/\s+/g, ' ').trim()
  return [active.tagName.toLowerCase(), label, textContent]
    .filter((part) => part !== null && part !== '')
    .join(' ')
}

const TENANTS = [
  tenantFixture({
    name: 'acme-corporation',
    display_name: 'Acme Corporation',
    status: 'active',
    owner_display_name: 'Ada Lovelace',
    owner_username: 'ada',
  }),
  tenantFixture({
    name: 'beta-industries',
    display_name: 'Beta Industries',
    status: 'disabled',
    disabled_by: 'operator',
  }),
]

beforeEach(() => {
  attachSession(
    createStepUpSession({
      ...AUTHENTICATED_SNAPSHOT,
      permissionSets: { system: ['tenant.manage'], tenant: null },
    }),
  )
})

describe('TenantRosterPage horizontal overflow in Chromium', () => {
  for (const width of FLOOR_WIDTHS) {
    it(`keeps the roster table inside a ${width}px viewport`, async () => {
      await page.viewport(width, 900)
      const operations = createAdminOperations(
        makeAdminBackend({
          listTenants: () => Promise.resolve(TENANTS),
        }),
      )
      renderWithProviders(<TenantRosterPage />, { operations, language: 'en-US' })

      await screen.findByText('Acme Corporation')
      if (width === 390) {
        expect(
          screen
            .getByRole('columnheader', {
              name: enUS.tenants.column.status,
            })
            .getClientRects().length,
        ).toBeGreaterThan(0)
        expect(
          screen
            .getByRole('switch', {
              name: enUS.tenants.status.switchAria.replace(
                '{{name}}',
                'acme-corporation',
              ),
            })
            .getClientRects().length,
        ).toBeGreaterThan(0)
      }
      await expectNoHorizontalOverflow()
    })
  }
})

describe('TenantRosterPage row actions at the phone content width in Chromium', () => {
  // The shell's content column at a 390px viewport, inside 24px page margins.
  const PHONE_CONTENT_WIDTH = 342

  function textLineTops(element: HTMLElement): Set<number> {
    const walker = document.createTreeWalker(element, NodeFilter.SHOW_TEXT)
    const tops = new Set<number>()
    for (let node = walker.nextNode(); node !== null; node = walker.nextNode()) {
      const range = document.createRange()
      range.selectNodeContents(node)
      for (const rect of range.getClientRects()) {
        tops.add(Math.round(rect.top))
      }
    }
    return tops
  }

  it('keeps the row menu trigger on one line and inside the scrolling table', async () => {
    await page.viewport(390, 844)
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({ name: 'acme', display_name: 'acme', status: 'active' }),
            tenantFixture({ name: 'globex', display_name: 'globex', status: 'active' }),
          ]),
      }),
    )
    renderWithProviders(
      <div style={{ width: PHONE_CONTENT_WIDTH }}>
        <TenantRosterPage />
      </div>,
      { operations, language: 'zh-CN' },
    )

    const trigger = await screen.findByRole('button', {
      name: zhCN.tenants.actionsAria.replace('{{name}}', 'acme'),
    })
    await document.fonts.ready
    expect(textLineTops(trigger).size, 'lines of the trigger label').toBe(1)
    const container = trigger.closest('.MuiTableContainer-root')
    if (container === null) {
      throw new Error('the trigger sits in no table container')
    }
    await waitFor(() =>
      expect(
        trigger.getBoundingClientRect().right,
        'the trigger right edge against the table container right edge',
      ).toBeLessThanOrEqual(container.getBoundingClientRect().right + 1),
    )
  })
})

describe('TenantRosterPage columns and row heights in Chromium', () => {
  it('shows the kind and owner columns beside the status and actions at 1512x982', async () => {
    await page.viewport(1512, 982)
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({
              name: 'acme',
              display_name: 'Acme',
              status: 'active',
              owner_display_name: 'Ada Lovelace',
              owner_username: 'ada',
            }),
          ]),
      }),
    )
    renderWithProviders(<TenantRosterPage />, {
      operations,
      language: 'zh-CN',
    })
    await screen.findByText('Acme')

    for (const header of [
      '显示名',
      '名称',
      '类别',
      '所有者',
      '状态',
      '操作',
    ]) {
      const cell = screen.getByRole('columnheader', { name: header })
      expect(cell.getClientRects().length).toBeGreaterThan(0)
    }
    expect(screen.getByText('Ada Lovelace (ada)')).toBeVisible()
    expect(screen.getByText('业务')).toBeVisible()
  })

  it('keeps business, personal and platform rows the same height', async () => {
    await page.viewport(1512, 982)
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({
              name: 'acme',
              display_name: 'Acme',
              kind: 'business',
              status: 'active',
              owner_display_name: 'Ada Lovelace',
              owner_username: 'ada',
            }),
            tenantFixture({
              name: 'alice',
              display_name: 'Alice',
              kind: 'personal',
              status: 'active',
            }),
            tenantFixture({
              name: 'system',
              display_name: 'System',
              system: true,
              status: 'active',
            }),
          ]),
      }),
    )
    renderWithProviders(<TenantRosterPage />, {
      operations,
      language: 'zh-CN',
    })
    await screen.findByText('Acme')

    const rows = [
      { shown: 'Acme', name: 'acme' },
      { shown: 'Alice', name: 'alice' },
      { shown: 'System', name: 'system' },
    ]
    const heights = rows.map(
      (entry) =>
        screen.getByText(entry.shown).closest('tr')?.getBoundingClientRect()
          .height ?? -1,
    )
    expect(Math.max(...heights) - Math.min(...heights)).toBeLessThanOrEqual(1)

    for (const entry of rows) {
      const row = screen.getByText(entry.shown).closest('tr')
      if (row === null) {
        throw new Error(`no row for ${entry.shown}`)
      }
      const statusText = within(row).getByText(zhCN.tenants.status.active)
      const nameCell = within(row).getByText(entry.name)
      const statusRect = statusText.getBoundingClientRect()
      const nameRect = nameCell.getBoundingClientRect()
      expect(
        Math.abs(
          statusRect.top +
            statusRect.height / 2 -
            (nameRect.top + nameRect.height / 2),
        ),
        `${entry.shown} status and name centres`,
      ).toBeLessThanOrEqual(2)
    }
  })

  for (const [width, height] of [
    [1512, 982],
    [2560, 1440],
  ] as const) {
    it(`keeps the pending transfer tag on the status line and every row the same height at ${width}x${height}`, async () => {
      await page.viewport(width, height)
      const operations = createAdminOperations(
        makeAdminBackend({
          listTenants: () =>
            Promise.resolve([
              tenantFixture({
                name: 'acme',
                display_name: 'Acme',
                status: 'active',
              }),
              tenantFixture({
                name: 'globex',
                display_name: 'Globex',
                status: 'active',
              }),
              tenantFixture({
                name: 'alice',
                display_name: 'Alice',
                kind: 'personal',
                status: 'active',
              }),
              tenantFixture({
                name: 'system',
                display_name: 'System',
                system: true,
                status: 'active',
              }),
            ]),
          getPendingTenantOwner: (name) =>
            Promise.resolve(
              name === 'acme'
                ? transferFixture({
                    target_display_name: 'Ada Lovelace',
                    target_username: 'ada',
                  })
                : null,
            ),
        }),
      )
      renderWithProviders(<TenantRosterPage />, {
        operations,
        language: 'zh-CN',
      })
      await screen.findByText('Acme')
      const tag = await screen.findByText(zhCN.tenants.pendingTransfer)
      const acmeRow = screen.getByText('Acme').closest('tr')
      if (acmeRow === null) {
        throw new Error('no acme row')
      }
      const statusText = within(acmeRow).getByText(
        zhCN.tenants.status.active,
      )
      const tagRect = tag.getBoundingClientRect()
      const statusRect = statusText.getBoundingClientRect()
      expect(
        Math.abs(
          tagRect.top +
            tagRect.height / 2 -
            (statusRect.top + statusRect.height / 2),
        ),
      ).toBeLessThanOrEqual(2)

      const heights = ['Acme', 'Globex', 'Alice', 'System'].map(
        (shown) =>
          screen.getByText(shown).closest('tr')?.getBoundingClientRect()
            .height ?? -1,
      )
      expect(Math.max(...heights) - Math.min(...heights)).toBeLessThanOrEqual(1)
    })
  }
})

describe('TenantRosterPage write focus in Chromium', () => {
  it('keeps focus on the row status switch through an in-flight write', async () => {
    await page.viewport(1200, 900)
    const written = deferred<void>()
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({
              name: 'acme-corporation',
              display_name: 'Acme Corporation',
              status: 'active',
            }),
          ]),
        setTenantStatus: () => written.promise,
      }),
    )
    renderWithProviders(<TenantRosterPage />, {
      operations,
      language: 'en-US',
    })
    await screen.findByText('Acme Corporation')

    const user = userEvent.setup()
    const toggle = screen.getByRole('switch', {
      name: enUS.tenants.status.switchAria.replace('{{name}}', 'acme-corporation'),
    })
    await user.click(toggle)
    const dialog = await screen.findByRole('dialog')
    await user.click(
      within(dialog).getByRole('button', {
        name: enUS.tenants.status.disableConfirm,
      }),
    )

    await nextFrame()
    expect(
      toggle,
      `focus while the status write is in flight; document.activeElement is ${describeActiveElement()}`,
    ).toHaveFocus()
    expect(toggle).toHaveAttribute('aria-busy', 'true')
    expect(toggle).toHaveAttribute('aria-disabled', 'true')
    expect(toggle).toBeChecked()

    await user.click(toggle)
    expect(toggle).toBeChecked()
    expect(toggle).toHaveFocus()

    written.resolve()
    await waitFor(() => expect(toggle).not.toHaveAttribute('aria-busy'))
    expect(toggle).toHaveFocus()
  })
})
