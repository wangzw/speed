import { afterEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import { page, userEvent } from 'vitest/browser'
import type { RequestFn, RequestOptions } from '@speed/api-client'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { ImpersonationsPage } from './ImpersonationsPage.js'
import { renderWithProviders } from '../test-utils/render.js'
import {
  accountFixture,
  createAdminOperations,
  makeAdminBackend,
  tenantFixture,
} from '../test-utils/operations.js'
import {
  expectColumnsVisibleAtContainerWidths,
  expectNoHorizontalOverflow,
} from '../test-utils/browser-overflow.js'
import { clearTenant, seedTenant } from '../test-utils/tenant-url.js'
import type { AdminImpersonation } from './operations.js'
import enUS from './locales/en-US.json' with { type: 'json' }
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const FLOOR_WIDTHS = [600, 900, 1200] as const

const TENANTS = [tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' })]

const IN_FORCE_RECORD: AdminImpersonation = {
  id: 'imp-1',
  actor: 'staff-1',
  target: 'account-identifier-with-a-long-value-0001',
  tenant: 'acme',
  session_id: 'session-identifier-with-a-long-value-0001',
  started_at: '2026-09-28T16:38:00Z',
  ends_at: '2026-09-29T16:38:00Z',
  ended_at: null,
}

const RECORDS: readonly AdminImpersonation[] = [
  IN_FORCE_RECORD,
  {
    id: 'imp-2',
    actor: 'staff-2',
    target: 'account-identifier-with-a-long-value-0002',
    tenant: 'acme',
    session_id: 'session-identifier-with-a-long-value-0002',
    started_at: '2026-09-28T16:38:00Z',
    ends_at: '2026-09-29T16:38:00Z',
    ended_at: '2026-09-28T16:38:00Z',
    end_reason: 'membership-removed',
  },
]

const CALLER_LIMITS = {
  max_auth_age_seconds: 300,
  max_ttl_seconds: 1800,
  max_reason_chars: 500,
} as const

const idleCallerSession: RequestFn = <T,>(
  path: string,
  options?: RequestOptions,
) => {
  const method = options?.method ?? 'GET'
  if (path === '/api/v1/auth/impersonation' && method === 'GET') {
    return Promise.resolve({ limits: CALLER_LIMITS } as T)
  }
  if (path === '/api/v1/auth/session' && method === 'GET') {
    return Promise.resolve({
      authenticated: true,
      assurance: 'multi',
      methods: ['pwd', 'otp'],
      auth_time: new Date().toISOString(),
    } as T)
  }
  return Promise.resolve(undefined as T)
}

afterEach(clearTenant)

describe('ImpersonationsPage horizontal overflow in Chromium', () => {
  for (const width of FLOOR_WIDTHS) {
    it(`keeps the record table inside a ${width}px viewport`, async () => {
      await page.viewport(width, 900)
      seedTenant('acme')
      bindRequestFn(idleCallerSession)

      const operations = createAdminOperations(
        makeAdminBackend({
          listTenants: () => Promise.resolve(TENANTS),
          listImpersonations: () => Promise.resolve(RECORDS),
        }),
      )
      renderWithProviders(<ImpersonationsPage />, { operations, language: 'en-US' })

      await screen.findAllByText('Operator')
      expect(screen.queryByText('staff-1')).toBeNull()
      await expectNoHorizontalOverflow()
    })
  }
})

describe('ImpersonationsPage section order in Chromium', () => {
  for (const { width, height } of [
    { width: 390, height: 844 },
    { width: 1512, height: 982 },
  ] as const) {
    it(`stacks the organization choice, current, start and records sections at ${width}px`, async () => {
      await page.viewport(width, height)
      bindRequestFn(idleCallerSession)
      const operations = createAdminOperations(
        makeAdminBackend({
          listTenants: () => Promise.resolve(TENANTS),
        }),
      )
      renderWithProviders(<ImpersonationsPage />, { operations })

      await screen.findByText(zhCN.impersonations.current.none)
      const sectionOf = (element: Element): HTMLElement => {
        const section = element.closest('section')
        expect(section).not.toBeNull()
        return section as HTMLElement
      }
      const sections = [
        sectionOf(screen.getByLabelText(zhCN.common.tenant)),
        sectionOf(
          screen.getByRole('heading', {
            level: 2,
            name: zhCN.impersonations.current.title,
          }),
        ),
        sectionOf(
          screen.getByRole('heading', {
            level: 2,
            name: zhCN.impersonations.start.title,
          }),
        ),
        sectionOf(
          screen.getByRole('heading', {
            level: 2,
            name: zhCN.impersonations.records.title,
          }),
        ),
      ]
      const rects = sections.map((section) => section.getBoundingClientRect())
      for (let index = 1; index < rects.length; index += 1) {
        const previous = rects[index - 1]
        const current = rects[index]
        if (previous === undefined || current === undefined) {
          throw new Error('expected a rect for each section')
        }
        expect(current.top).toBeGreaterThanOrEqual(previous.bottom - 1)
      }
      await document.fonts.ready
      expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(
        document.documentElement.clientWidth + 1,
      )
    })
  }
})

describe('ImpersonationsPage start form width in Chromium', () => {
  for (const { width, height } of [
    { width: 390, height: 844 },
    { width: 1512, height: 982 },
  ] as const) {
    it(`stretches the reason field to the start card content width at ${width}px`, async () => {
      await page.viewport(width, height)
      bindRequestFn(idleCallerSession)
      const operations = createAdminOperations(
        makeAdminBackend({
          listTenants: () => Promise.resolve(TENANTS),
        }),
      )
      renderWithProviders(<ImpersonationsPage />, { operations })

      await screen.findByText(zhCN.impersonations.current.none)
      const reason = screen.getByLabelText(
        zhCN.impersonations.start.reasonLabel,
      )
      const reasonControl = reason.closest('.MuiFormControl-root')
      expect(reasonControl).not.toBeNull()
      const startSection = screen
        .getByRole('heading', {
          level: 2,
          name: zhCN.impersonations.start.title,
        })
        .closest('section')
      expect(startSection).not.toBeNull()
      const contentBoxes = (startSection as HTMLElement).querySelectorAll(
        ':scope > div',
      )
      const contentBox = contentBoxes[contentBoxes.length - 1]
      expect(contentBox).toBeDefined()
      const contentStyle = getComputedStyle(contentBox as HTMLElement)
      const contentWidth =
        (contentBox as HTMLElement).getBoundingClientRect().width -
        parseFloat(contentStyle.paddingLeft) -
        parseFloat(contentStyle.paddingRight)
      const reasonRect = reasonControl!.getBoundingClientRect()
      expect(
        Math.abs(reasonRect.width - contentWidth),
      ).toBeLessThanOrEqual(1)
      await document.fonts.ready
      expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(
        document.documentElement.clientWidth + 1,
      )
    })
  }
})

describe('ImpersonationsPage start form order in Chromium', () => {
  it('orders the target, reason and duration controls top to bottom at 1512px', async () => {
    await page.viewport(1512, 982)
    bindRequestFn(idleCallerSession)
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.resolve(TENANTS),
      }),
    )
    renderWithProviders(<ImpersonationsPage />, { operations })

    await screen.findByText(zhCN.impersonations.current.none)
    const target = screen.getByRole('combobox', {
      name: zhCN.impersonations.start.accountLabel,
    })
    const reason = screen.getByLabelText(
      zhCN.impersonations.start.reasonLabel,
    )
    const ttl = screen.getByRole('combobox', {
      name: zhCN.impersonations.start.ttlLabel,
    })
    const precedes = (first: Element, second: Element): boolean =>
      (first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0
    expect(precedes(target, reason)).toBe(true)
    expect(precedes(reason, ttl)).toBe(true)
    const controlRect = (element: Element): DOMRect => {
      const control = element.closest('.MuiFormControl-root')
      expect(control).not.toBeNull()
      return (control as HTMLElement).getBoundingClientRect()
    }
    const targetRect = controlRect(target)
    const reasonRect = controlRect(reason)
    const ttlRect = controlRect(ttl)
    expect(targetRect.top).toBeLessThan(reasonRect.top)
    expect(reasonRect.top).toBeLessThan(ttlRect.top)
    expect(targetRect.bottom).toBeLessThanOrEqual(reasonRect.top)
    expect(reasonRect.bottom).toBeLessThanOrEqual(ttlRect.top)
  })
})

const singleFactorCallerSession: RequestFn = <T,>(
  path: string,
  options?: RequestOptions,
) => {
  if (path === '/api/v1/auth/session' && (options?.method ?? 'GET') === 'GET') {
    return Promise.resolve({
      authenticated: true,
      assurance: 'single',
      methods: ['pwd'],
      auth_time: new Date().toISOString(),
    } as T)
  }
  return idleCallerSession<T>(path, options)
}

describe('ImpersonationsPage unselected state layout in Chromium', () => {
  for (const { width, height } of [
    { width: 1512, height: 982 },
    { width: 390, height: 844 },
  ] as const) {
    it(`stacks both start hints above the submit button at the form left edge at ${width}px`, async () => {
      await page.viewport(width, height)
      bindRequestFn(singleFactorCallerSession)
      const operations = createAdminOperations(
        makeAdminBackend({
          listTenants: () => Promise.resolve(TENANTS),
        }),
      )
      renderWithProviders(<ImpersonationsPage />, { operations })

      await screen.findByText(zhCN.impersonations.current.none)
      const reverify = await screen.findByText(
        zhCN.impersonations.start.reverifyNeeded,
      )
      const tenantHint = screen.getByText(zhCN.impersonations.start.tenantHint)
      const submit = screen.getByRole('button', {
        name: zhCN.impersonations.start.submit,
      })
      const formLeft = (submit.closest('form') as HTMLElement)
        .getBoundingClientRect().left
      const tenantRect = tenantHint.getBoundingClientRect()
      const reverifyRect = reverify.getBoundingClientRect()
      const submitRect = submit.getBoundingClientRect()
      expect(
        Math.abs(tenantRect.left - formLeft),
        'the tenant hint should start at the form left edge',
      ).toBeLessThanOrEqual(1)
      expect(
        Math.abs(reverifyRect.left - formLeft),
        'the re-verification hint should start at the form left edge',
      ).toBeLessThanOrEqual(1)
      expect(
        tenantRect.bottom,
        'the tenant hint should sit above the re-verification hint',
      ).toBeLessThanOrEqual(reverifyRect.top + 1)
      expect(
        reverifyRect.bottom,
        'the hints should sit above the submit button',
      ).toBeLessThanOrEqual(submitRect.top + 1)
    })
  }
})

describe('ImpersonationsPage columns at laptop width in Chromium', () => {
  it('shows every column the requirements name at the laptop container widths', async () => {
    await page.viewport(1512, 982)
    seedTenant('acme')
    bindRequestFn(idleCallerSession)

    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.resolve(TENANTS),
        listImpersonations: () => Promise.resolve(RECORDS),
      }),
    )
    renderWithProviders(<ImpersonationsPage />, { operations, language: 'en-US' })

    await screen.findAllByText('Operator')
    await expectColumnsVisibleAtContainerWidths({
      widths: [1161, 1182],
      columns: [
        enUS.impersonations.column.actor,
        enUS.impersonations.column.target,
        enUS.impersonations.column.tenant,
        enUS.impersonations.column.started,
        enUS.impersonations.column.ends,
        enUS.impersonations.column.state,
      ],
    })
  })
})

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

describe('ImpersonationsPage focus in Chromium', () => {
  it('keeps focus on the terminate control while its write is in flight', async () => {
    const pending = deferred<void>()
    seedTenant('acme')
    bindRequestFn(idleCallerSession)
    const operations = createAdminOperations(
      makeAdminBackend({
        listImpersonations: () => Promise.resolve([IN_FORCE_RECORD]),
        revokeImpersonation: () => pending.promise,
      }),
    )
    renderWithProviders(<ImpersonationsPage />, { operations, language: 'en-US' })
    await screen.findAllByText('Operator')

    const terminate = screen.getByRole('button', {
      name: enUS.impersonations.terminate,
    })
    await userEvent.click(terminate)
    await waitFor(() => {
      expect(within(terminate).getByRole('progressbar')).toBeInTheDocument()
    })
    await nextFrame()
    expect(
      terminate,
      `focus while the termination is in flight; document.activeElement is ${describeActiveElement()}`,
    ).toHaveFocus()

    pending.resolve()
    await waitFor(() => {
      expect(within(terminate).queryByRole('progressbar')).not.toBeInTheDocument()
    })
    await nextFrame()
    expect(
      terminate,
      `focus after the termination settled; document.activeElement is ${describeActiveElement()}`,
    ).toHaveFocus()
  })

  it('lands focus on the current section heading after the impersonation ends', async () => {
    const pending = deferred<void>()
    let grant:
      | {
          readonly id: string
          readonly target: string
          readonly tenant: string
          readonly starts_at: string
          readonly ends_at: string
        }
      | undefined = {
      id: 'imp-1',
      target: 'acc-1',
      tenant: 'acme',
      starts_at: '2026-09-28T16:38:00Z',
      ends_at: '2026-09-29T16:38:00Z',
    }
    const caller: RequestFn = <T,>(path: string, options?: RequestOptions) => {
      const method = options?.method ?? 'GET'
      if (path === '/api/v1/auth/session' && method === 'GET') {
        return Promise.resolve({
          authenticated: true,
          assurance: 'multi',
          methods: ['pwd', 'otp'],
          auth_time: new Date().toISOString(),
        } as T)
      }
      if (path !== '/api/v1/auth/impersonation') {
        return Promise.resolve(undefined as T)
      }
      if (method === 'GET') {
        return grant === undefined
          ? Promise.resolve({ limits: CALLER_LIMITS } as T)
          : Promise.resolve({ grant, limits: CALLER_LIMITS } as T)
      }
      if (method === 'DELETE') {
        return pending.promise.then(() => {
          grant = undefined
          return undefined as T
        })
      }
      return Promise.resolve(undefined as T)
    }
    bindRequestFn(caller)
    const operations = createAdminOperations(makeAdminBackend({}))
    renderWithProviders(<ImpersonationsPage />, { operations, language: 'en-US' })
    await screen.findByText(`${enUS.impersonations.current.target}Operator`)

    const end = screen.getByRole('button', {
      name: enUS.impersonations.current.end,
    })
    await userEvent.click(end)
    await waitFor(() => {
      expect(within(end).getByRole('progressbar')).toBeInTheDocument()
    })
    await nextFrame()
    expect(
      end,
      `focus while the end is in flight; document.activeElement is ${describeActiveElement()}`,
    ).toHaveFocus()

    pending.resolve()
    const heading = await screen.findByRole('heading', {
      name: enUS.impersonations.current.title,
    })
    await waitFor(() => {
      expect(
        heading,
        `focus after the impersonation ended; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
  })

  it('keeps focus where the operator moved it while the end is in flight', async () => {
    const pending = deferred<void>()
    let grant:
      | {
          readonly id: string
          readonly target: string
          readonly tenant: string
          readonly starts_at: string
          readonly ends_at: string
        }
      | undefined = {
      id: 'imp-1',
      target: 'acc-1',
      tenant: 'acme',
      starts_at: '2026-09-28T16:38:00Z',
      ends_at: '2026-09-29T16:38:00Z',
    }
    const caller: RequestFn = <T,>(path: string, options?: RequestOptions) => {
      const method = options?.method ?? 'GET'
      if (path === '/api/v1/auth/session' && method === 'GET') {
        return Promise.resolve({
          authenticated: true,
          assurance: 'multi',
          methods: ['pwd', 'otp'],
          auth_time: new Date().toISOString(),
        } as T)
      }
      if (path !== '/api/v1/auth/impersonation') {
        return Promise.resolve(undefined as T)
      }
      if (method === 'GET') {
        return grant === undefined
          ? Promise.resolve({ limits: CALLER_LIMITS } as T)
          : Promise.resolve({ grant, limits: CALLER_LIMITS } as T)
      }
      if (method === 'DELETE') {
        return pending.promise.then(() => {
          grant = undefined
          return undefined as T
        })
      }
      return Promise.resolve(undefined as T)
    }
    bindRequestFn(caller)
    const operations = createAdminOperations(makeAdminBackend({}))
    renderWithProviders(<ImpersonationsPage />, { operations, language: 'en-US' })
    await screen.findByText(`${enUS.impersonations.current.target}Operator`)

    const end = screen.getByRole('button', {
      name: enUS.impersonations.current.end,
    })
    await userEvent.click(end)
    await waitFor(() => {
      expect(within(end).getByRole('progressbar')).toBeInTheDocument()
    })

    const elsewhere = screen.getByRole('button', { name: enUS.common.refresh })
    elsewhere.focus()
    await nextFrame()
    expect(elsewhere).toHaveFocus()

    pending.resolve()
    await waitFor(() => {
      expect(
        screen.queryByRole('button', { name: enUS.impersonations.current.end }),
      ).toBeNull()
    })
    await nextFrame()

    expect(
      elsewhere,
      `focus after the impersonation ended; document.activeElement is ${describeActiveElement()}`,
    ).toHaveFocus()
  })
})

describe('ImpersonationsPage row actions at the phone content width in Chromium', () => {
  // The shell's content column at a 390px viewport, inside 24px page margins.
  const PHONE_CONTENT_WIDTH = 342

  it('pins the actions column to the right edge while the record table scrolls', async () => {
    await page.viewport(390, 844)
    seedTenant('acme')
    bindRequestFn(idleCallerSession)
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.resolve(TENANTS),
        listImpersonations: () => Promise.resolve([IN_FORCE_RECORD]),
        getAccount: () =>
          Promise.resolve(
            accountFixture({ display_name: 'Alexandria Montgomery-Worthington' }),
          ),
      }),
    )
    renderWithProviders(
      <div style={{ width: PHONE_CONTENT_WIDTH }}>
        <ImpersonationsPage />
      </div>,
      { operations, language: 'zh-CN' },
    )
    await screen.findByRole('button', { name: zhCN.impersonations.terminate })
    await document.fonts.ready

    // Queried on every attempt: the table may re-render between attempts.
    await waitFor(() => {
      const terminate = screen.getByRole('button', {
        name: zhCN.impersonations.terminate,
      })
      const cell = terminate.closest('td')!
      const container = terminate.closest('.MuiTableContainer-root')!
      expect(
        container.scrollWidth,
        'the record table scrolls at this width',
      ).toBeGreaterThan(container.clientWidth + 1)
      expect(
        cell.getBoundingClientRect().right,
        'the actions cell right edge',
      ).toBeLessThanOrEqual(container.getBoundingClientRect().right + 1)
    })
  })
})
