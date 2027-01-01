import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import { page } from 'vitest/browser'
import { AuditDetailPage } from './AuditDetailPage.js'
import { renderWithProviders } from '../test-utils/render.js'
import {
  createAdminOperations,
  makeAdminBackend,
  recordFixture,
} from '../test-utils/operations.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const TOLERANCE = 1

async function renderRecord(): Promise<{
  readonly side: HTMLElement
  readonly main: HTMLElement
}> {
  const operations = createAdminOperations(
    makeAdminBackend({
      getRecord: () =>
        Promise.resolve(
          recordFixture({
            action: 'settings.set',
            object: 'ratelimit.limit',
            source: 'statement',
            detail: { action_id: 'a'.repeat(120), key: 'ratelimit.limit' },
          }),
        ),
    }),
  )
  renderWithProviders(
    <AuditDetailPage id="rec-1" parentHref="/admin/audit" />,
    { operations, language: 'zh-CN' },
  )
  await screen.findByRole('heading', { level: 1, name: /settings\.set/ })
  await document.fonts.ready
  return {
    side: screen.getByRole('complementary'),
    main: screen.getByRole('region', { name: '记录' }),
  }
}

function expectNoHorizontalOverflow(): void {
  expect(
    document.documentElement.scrollWidth,
    'the page overflows the viewport horizontally',
  ).toBeLessThanOrEqual(document.documentElement.clientWidth + TOLERANCE)
}

describe('AuditDetailPage title in Chromium', () => {
  const unresolved: readonly {
    readonly when: string
    readonly note: string
    readonly getAccount?: () => Promise<never>
    readonly hasFeature?: (name: string) => boolean
  }[] = [
    {
      when: 'the account read is refused',
      note: zhCN.common.accountUnresolved,
      getAccount: () => Promise.reject({ status: 403, code: 'client.http.403' }),
    },
    {
      when: 'the account no longer exists',
      note: zhCN.common.accountMissing,
      getAccount: () => Promise.reject({ status: 404, code: 'client.http.404' }),
    },
    {
      when: 'the identity feature is absent',
      note: zhCN.common.accountUnresolved,
      hasFeature: (name) => name !== 'authn.admin',
    },
  ]

  for (const { when, note, getAccount, hasFeature } of unresolved) {
    it(`renders an unresolved account object at the heading's size when ${when}`, async () => {
      await page.viewport(1512, 982)
      const operations = createAdminOperations(
        makeAdminBackend({
          getRecord: () =>
            Promise.resolve(
              recordFixture({ action: 'account.update', object: 'account:acc-9' }),
            ),
          ...(getAccount === undefined ? {} : { getAccount }),
        }),
      )
      renderWithProviders(<AuditDetailPage id="rec-1" />, {
        operations,
        language: 'zh-CN',
        ...(hasFeature === undefined ? {} : { hasFeature }),
      })
      const heading = await screen.findByRole('heading', {
        level: 1,
        name: /^account\.update /,
      })
      const object = await within(heading).findByTitle(note)
      await document.fonts.ready
      expect(getComputedStyle(object).fontSize).toBe(
        getComputedStyle(heading).fontSize,
      )
    })
  }
})

describe('AuditDetailPage layout in Chromium', () => {
  it('puts the side column to the right of the main column at 1512px wide', async () => {
    await page.viewport(1512, 982)
    const { side, main } = await renderRecord()
    const sideBox = side.getBoundingClientRect()
    const mainBox = main.getBoundingClientRect()
    expect(sideBox.left).toBeGreaterThanOrEqual(mainBox.right - TOLERANCE)
    expectNoHorizontalOverflow()
  })

  it('puts every summary value under its label at 1512px wide', async () => {
    await page.viewport(1512, 982)
    const { side } = await renderRecord()
    const terms = within(side).getAllByRole('term')
    expect(terms).toHaveLength(3)
    for (const term of terms) {
      const value = term.nextElementSibling
      expect(value?.tagName).toBe('DD')
      expect(value?.getBoundingClientRect().top).toBeGreaterThanOrEqual(
        term.getBoundingClientRect().bottom - TOLERANCE,
      )
    }
  })

  it('puts the side column above the main column at 390px wide', async () => {
    await page.viewport(390, 844)
    const { side, main } = await renderRecord()
    const sideBox = side.getBoundingClientRect()
    const mainBox = main.getBoundingClientRect()
    expect(sideBox.bottom).toBeLessThanOrEqual(mainBox.top + TOLERANCE)
    expectNoHorizontalOverflow()
  })

  it('gives every main card the side column width at 390px wide when the record is short', async () => {
    await page.viewport(390, 844)
    const operations = createAdminOperations(
      makeAdminBackend({
        getRecord: () =>
          Promise.resolve(
            recordFixture({
              action: 'settings.set',
              object: 'ratelimit.limit',
              detail: { key: 'ratelimit.limit' },
            }),
          ),
      }),
    )
    renderWithProviders(
      <AuditDetailPage id="rec-1" parentHref="/admin/audit" />,
      { operations, language: 'zh-CN' },
    )
    await screen.findByRole('heading', { level: 1, name: /settings\.set/ })
    await document.fonts.ready
    const sideWidth = screen.getByRole('complementary').getBoundingClientRect().width
    for (const name of [zhCN.auditDetail.summary, zhCN.auditDetail.detailTitle]) {
      const width = screen.getByRole('region', { name }).getBoundingClientRect().width
      expect(
        Math.abs(width - sideWidth),
        `the ${name} card is ${width}px wide beside a ${sideWidth}px side column`,
      ).toBeLessThanOrEqual(TOLERANCE)
    }
  })
})
