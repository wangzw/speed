import { describe, expect, it, vi } from 'vitest'
import { cleanup, screen, waitFor } from '@testing-library/react'
import axe from 'axe-core'
import { page, userEvent } from 'vitest/browser'
import { themePresets } from '@speed/theme-presets'
import zhCN from './locales/zh-CN.json' with { type: 'json' }
import enUS from './locales/en-US.json' with { type: 'json' }
import {
  jsonResponse,
  makeRealClientRigWithoutSession,
  type RealCall,
  type RealResponder,
} from '../test-utils/real-client.js'
import { renderWithProviders } from '../test-utils/render.js'
import { NotificationInbox } from './NotificationInbox.js'

const MESSAGES_PATH = '/api/v1/notifications/messages'
const UNREAD_PATH = '/api/v1/notifications/messages/unread-count'
const TITLE = 'Build finished'

const respond: RealResponder = (call) => {
  if (call.path === UNREAD_PATH) {
    return jsonResponse(200, { unread: 1 })
  }
  if (call.path === MESSAGES_PATH) {
    return jsonResponse(200, {
      messages: [
        {
          id: 'm1',
          type_key: 'demo.thing.happened',
          group: 'demo',
          title: TITLE,
          body: '',
          params: null,
          link: '',
          read_at: null,
          created_at: '2026-08-01T01:00:00.000Z',
        },
      ],
      total: 1,
    })
  }
  return jsonResponse(404, { code: 'notification.bad_request' })
}

describe('NotificationInbox row action Label in Name in Chromium', () => {
  it('keeps the visible mark-read text inside the accessible name', async () => {
    await page.viewport(1000, 900)
    const rig = makeRealClientRigWithoutSession(respond)
    rig.store.set('access-1')
    renderWithProviders(<NotificationInbox />, { language: 'en-US' })

    const markRead = await screen.findByRole('button', {
      name: enUS.inbox.markReadAria.replace('{{title}}', TITLE),
    })
    const result = await axe.run(markRead, {
      runOnly: { type: 'rule', values: ['label-content-name-mismatch'] },
    })
    expect(result.incomplete).toEqual([])
    expect(result.violations).toEqual([])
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

function describeActiveElement(): string {
  const active = document.activeElement
  if (active === null) {
    return 'null'
  }
  const text = (active.textContent ?? '').replace(/\s+/g, ' ').trim().slice(0, 80)
  return `${active.tagName.toLowerCase()} "${text}"`
}

interface Row {
  readonly id: string
  readonly title: string
  readonly body?: string
  readonly link: string
  read: boolean
}

function inboxResponder(rows: Row[]): RealResponder {
  const unread = () => rows.filter((row) => !row.read).length
  return (call: RealCall) => {
    if (call.path === UNREAD_PATH) {
      return jsonResponse(200, { unread: unread() })
    }
    if (call.path === MESSAGES_PATH) {
      const params = new URLSearchParams(call.query)
      const rawLimit = params.get('limit')
      const limit = rawLimit === null ? rows.length : Number(rawLimit)
      const offset = Number(params.get('offset') ?? '0')
      return jsonResponse(200, {
        messages: rows.slice(offset, offset + limit).map((row) => ({
          id: row.id,
          type_key: 'demo.thing.happened',
          group: 'demo',
          title: row.title,
          body: row.body ?? '',
          params: null,
          link: row.link,
          read_at: row.read ? '2026-08-01T02:00:00.000Z' : null,
          created_at: '2026-08-01T01:00:00.000Z',
        })),
        total: rows.length,
      })
    }
    const readMatch = /^\/api\/v1\/notifications\/messages\/(.+)\/read$/.exec(
      call.path,
    )
    if (readMatch !== null && call.method === 'POST') {
      const row = rows.find((candidate) => candidate.id === readMatch[1])
      if (row !== undefined) {
        row.read = true
      }
      return new Response(null, { status: 204 })
    }
    return jsonResponse(404, { code: 'notification.bad_request' })
  }
}

const LONG_BODY =
  'The organization owner has asked to transfer ownership of the organization to another member. Review the request and accept or decline it before it expires. The request stays visible in your notifications until you decide. Open the organization page to inspect the current members before you answer.'

function lineCountOf(element: Element): number {
  const range = document.createRange()
  range.selectNodeContents(element)
  return new Set(
    Array.from(range.getClientRects()).map((rect) => Math.round(rect.top)),
  ).size
}

function rowOf(element: Element): HTMLElement {
  const row = element.closest('li')
  expect(row).not.toBeNull()
  return row as HTMLElement
}

function rowPart(row: HTMLElement, part: 'text' | 'action'): HTMLElement {
  const found = row.querySelector<HTMLElement>(
    `[data-notification-row-${part}]`,
  )
  expect(found).not.toBeNull()
  return found as HTMLElement
}

describe('NotificationInbox row layout in Chromium', () => {
  it('wraps a long body before the action column at 1512', async () => {
    await page.viewport(1512, 982)
    const rig = makeRealClientRigWithoutSession(
      inboxResponder([
        {
          id: 'm1',
          title: TITLE,
          body: LONG_BODY,
          link: '',
          read: false,
        },
      ]),
    )
    rig.store.set('access-1')
    renderWithProviders(<NotificationInbox />, { language: 'en-US' })

    const markRead = await screen.findByRole('button', {
      name: enUS.inbox.markReadAria.replace('{{title}}', TITLE),
    })
    const body = await screen.findByText(LONG_BODY)
    await document.fonts.ready

    const row = rowOf(body)
    const bodyBox = body.getBoundingClientRect()
    const buttonBox = markRead.getBoundingClientRect()
    expect(
      bodyBox.right,
      `body right ${bodyBox.right} must not pass the button left ${buttonBox.left}`,
    ).toBeLessThanOrEqual(buttonBox.left + 0.5)
    const action = rowPart(row, 'action')
    const actionBox = action.getBoundingClientRect()
    expect(
      bodyBox.right,
      `body right ${bodyBox.right} must not pass the action left ${actionBox.left}`,
    ).toBeLessThanOrEqual(actionBox.left + 0.5)
    expect(lineCountOf(body)).toBeGreaterThan(1)
    expect(buttonBox.left).toBeGreaterThanOrEqual(actionBox.left - 0.5)
    expect(buttonBox.right).toBeLessThanOrEqual(actionBox.right + 0.5)
    expect(buttonBox.top).toBeGreaterThanOrEqual(actionBox.top - 0.5)
    expect(buttonBox.bottom).toBeLessThanOrEqual(actionBox.bottom + 0.5)
  })

  it('keeps the text column right edge and action column width equal across read and unread rows', async () => {
    await page.viewport(1512, 982)
    const rig = makeRealClientRigWithoutSession(
      inboxResponder([
        { id: 'm1', title: 'Unread row', body: 'Unread body', link: '', read: false },
        { id: 'm2', title: 'Read row', body: 'Read body', link: '', read: true },
      ]),
    )
    rig.store.set('access-1')
    renderWithProviders(<NotificationInbox />, { language: 'en-US' })

    const unreadRow = rowOf(await screen.findByText('Unread row'))
    const readRow = rowOf(await screen.findByText('Read row'))
    await document.fonts.ready

    const unreadText = rowPart(unreadRow, 'text').getBoundingClientRect()
    const readText = rowPart(readRow, 'text').getBoundingClientRect()
    const unreadAction = rowPart(unreadRow, 'action').getBoundingClientRect()
    const readAction = rowPart(readRow, 'action').getBoundingClientRect()
    expect(Math.abs(unreadText.right - readText.right)).toBeLessThanOrEqual(0.5)
    expect(Math.abs(unreadAction.width - readAction.width)).toBeLessThanOrEqual(
      0.5,
    )
  })

  it('moves the action below the body and right-aligned at 390 without horizontal scrolling', async () => {
    await page.viewport(390, 844)
    const rig = makeRealClientRigWithoutSession(
      inboxResponder([
        {
          id: 'm1',
          title: TITLE,
          body: LONG_BODY,
          link: '',
          read: false,
        },
      ]),
    )
    rig.store.set('access-1')
    renderWithProviders(<NotificationInbox />, { language: 'en-US' })

    const markRead = await screen.findByRole('button', {
      name: enUS.inbox.markReadAria.replace('{{title}}', TITLE),
    })
    const body = await screen.findByText(LONG_BODY)
    await document.fonts.ready

    const row = rowOf(body)
    const text = rowPart(row, 'text').getBoundingClientRect()
    const bodyBox = body.getBoundingClientRect()
    const buttonBox = markRead.getBoundingClientRect()
    expect(
      buttonBox.top,
      `button top ${buttonBox.top} must not rise above body bottom ${bodyBox.bottom}`,
    ).toBeGreaterThanOrEqual(bodyBox.bottom - 0.5)
    expect(Math.abs(buttonBox.right - text.right)).toBeLessThanOrEqual(0.5)
    expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(
      window.innerWidth,
    )
  })

  it('keeps the mark-read button inside the action column across presets and modes', async () => {
    await page.viewport(1512, 982)
    for (const preset of themePresets) {
      for (const mode of ['light', 'dark'] as const) {
        for (const [language, locale] of [
          ['zh-CN', zhCN],
          ['en-US', enUS],
        ] as const) {
          const rig = makeRealClientRigWithoutSession(
            inboxResponder([
              { id: 'm1', title: TITLE, body: '', link: '', read: false },
            ]),
          )
          rig.store.set('access-1')
          const view = renderWithProviders(<NotificationInbox />, {
            language,
            presets: themePresets,
            defaultPreset: preset.id,
            defaultMode: mode,
          })
          const markRead = await screen.findByRole('button', {
            name: locale.inbox.markReadAria.replace('{{title}}', TITLE),
          })
          await document.fonts.ready
          const actionBox = rowPart(
            rowOf(markRead),
            'action',
          ).getBoundingClientRect()
          const buttonBox = markRead.getBoundingClientRect()
          const context = `${preset.id} ${mode} ${language}`
          expect(
            buttonBox.width,
            `${context}: button width ${buttonBox.width} exceeds action column ${actionBox.width}`,
          ).toBeLessThanOrEqual(actionBox.width + 0.5)
          expect(
            lineCountOf(markRead),
            `${context}: button text must stay on one line`,
          ).toBe(1)
          view.unmount()
          cleanup()
        }
      }
    }
  })
})

describe('NotificationInbox write focus in Chromium', () => {
  it('keeps focus on a message title while its open write runs and after it settles', async () => {
    await page.viewport(1000, 900)
    const gate = deferred<Response>()
    const rows: Row[] = [
      { id: 'm1', title: TITLE, link: '/objects/1', read: false },
    ]
    const responder = inboxResponder(rows)
    const rig = makeRealClientRigWithoutSession((call) => {
      if (call.method === 'POST' && call.path === `${MESSAGES_PATH}/m1/read`) {
        return gate.promise.then(() => responder(call))
      }
      return responder(call)
    })
    rig.store.set('access-1')
    const onOpen = vi.fn()
    renderWithProviders(<NotificationInbox onOpen={onOpen} />, {
      language: 'en-US',
    })

    const title = await screen.findByRole('button', { name: TITLE })
    await userEvent.click(title)

    expect(
      title,
      `focus while the open write runs; document.activeElement is ${describeActiveElement()}`,
    ).toHaveFocus()
    await waitFor(() => expect(title).toHaveAttribute('aria-busy', 'true'))
    expect(title).toHaveAttribute('aria-disabled', 'true')

    gate.resolve(new Response(null, { status: 204 }))
    await waitFor(() => expect(onOpen).toHaveBeenCalledTimes(1))
    expect(
      title,
      `focus after the open write settled; document.activeElement is ${describeActiveElement()}`,
    ).toHaveFocus()
    await waitFor(() => expect(title).not.toHaveAttribute('aria-busy', 'true'))
    expect(title).not.toHaveAttribute('aria-disabled', 'true')
  })

  it('keeps focus on the pager control that reaches the last page', async () => {
    await page.viewport(1000, 900)
    const rows: Row[] = ['One', 'Two', 'Three', 'Four', 'Five'].map(
      (title, index) => ({
        id: `m${index + 1}`,
        title,
        link: '',
        read: false,
      }),
    )
    const rig = makeRealClientRigWithoutSession(inboxResponder(rows))
    rig.store.set('access-1')
    renderWithProviders(<NotificationInbox pageSize={2} />, {
      language: 'en-US',
    })

    const next = await screen.findByRole('button', { name: enUS.inbox.next })
    await userEvent.click(next)
    await screen.findByText('Three')
    await userEvent.click(next)
    await screen.findByText('Five')

    await waitFor(() =>
      expect(next).toHaveAttribute('aria-disabled', 'true'),
    )
    expect(
      next,
      `focus on the last page; document.activeElement is ${describeActiveElement()}`,
    ).toHaveFocus()
  })
})
