/**
 * SessionsSection in a real browser: every row's sign-out action closes on one right rail.
 */
import { describe, expect, it } from 'vitest'
import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { page } from 'vitest/browser'
import { formatInstant } from '@speed/i18n'
import zhCN from './locales/zh-CN.json' with { type: 'json' }
import {
  jsonResponse,
  makeRealClientRigWithoutSession,
  type RealCall,
  type RealResponder,
} from '../test-utils/real-client.js'
import { renderWithProviders } from '../test-utils/render.js'
import { summarizeUserAgent } from '@speed/ui-kit'
import { SessionsSection } from './SessionsSection.js'

const SESSIONS_PATH = '/api/v1/auth/sessions'
const PROFILE_PATH = '/api/v1/auth/me'

const DESKTOP_UA =
  'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36'
const CLI_UA = 'curl/8.4.0'
const CLIENT_NAME = 'Docs Portal'

function session(id: string, userAgent: string) {
  return {
    id,
    kind: 'browser',
    created_at: '2026-08-01T02:05:00.000Z',
    last_seen_at: '2026-08-01T02:05:00.000Z',
    expires_at: '2026-09-01T02:05:00.000Z',
    client_ip: '198.51.100.4',
    user_agent: userAgent,
    current: false,
  }
}

const responder: RealResponder = (call: RealCall) => {
  if (call.path === PROFILE_PATH) {
    return jsonResponse(200, { time_zone: '' })
  }
  if (call.method === 'GET' && call.path === SESSIONS_PATH) {
    return jsonResponse(200, {
      sessions: [
        session('session-2', DESKTOP_UA),
        session('session-3', CLI_UA),
        {
          ...session('session-client', ''),
          client: { id: 'client-1', name: CLIENT_NAME },
        },
      ],
    })
  }
  return jsonResponse(404, { code: 'client.not_found' })
}

function revokeAria(device: string): string {
  return zhCN.sessions.revokeAriaWithDevice.replace(
    '{{device}}',
    `\u2068${device}\u2069`,
  )
}

function deviceOf(userAgent: string): string {
  const label = summarizeUserAgent(userAgent)
  if (label === null) {
    throw new Error(`no device label for ${userAgent}`)
  }
  return label
}

describe('SessionsSection action rail in Chromium', () => {
  it('ends every row action on the list content edge', async () => {
    await page.viewport(900, 900)
    const rig = makeRealClientRigWithoutSession(responder)
    rig.store.set('access-1')
    renderWithProviders(<SessionsSection />)

    const first = await screen.findByRole('button', {
      name: revokeAria(deviceOf(DESKTOP_UA)),
    })
    const second = await screen.findByRole('button', {
      name: revokeAria(deviceOf(CLI_UA)),
    })
    const clientAction = await screen.findByRole('button', {
      name: revokeAria(CLIENT_NAME),
    })
    expect(first.querySelector('svg')).not.toBeNull()
    expect(second.querySelector('svg')).not.toBeNull()
    expect(clientAction.querySelector('svg')).not.toBeNull()
    expect(first).toHaveTextContent(zhCN.sessions.revokeRowLabel)
    expect(second).toHaveTextContent(zhCN.sessions.revokeRowLabel)
    expect(clientAction).toHaveTextContent(zhCN.sessions.revokeRowLabel)
    expect(screen.getByText(CLIENT_NAME)).toBeTruthy()
    await document.fonts.ready

    const firstRight = first.getBoundingClientRect().right
    const secondRight = second.getBoundingClientRect().right
    const clientRight = clientAction.getBoundingClientRect().right
    expect(
      Math.abs(firstRight - secondRight),
      `desktop=${firstRight} cli=${secondRight}`,
    ).toBeLessThanOrEqual(0.5)
    expect(
      Math.abs(firstRight - clientRight),
      `desktop=${firstRight} client=${clientRight}`,
    ).toBeLessThanOrEqual(0.5)

    const list = screen.getByRole('list')
    const listRight = list.getBoundingClientRect().right
    const buttonRight = first.getBoundingClientRect().right
    expect(
      Math.abs(buttonRight - listRight),
      `button=${buttonRight} list=${listRight}`,
    ).toBeLessThanOrEqual(0.5)
    expect(
      Math.abs(clientRight - listRight),
      `client=${clientRight} list=${listRight}`,
    ).toBeLessThanOrEqual(0.5)
  })

  it('keeps focus on a client row’s sign-out control while its revoke is in flight', async () => {
    await page.viewport(900, 900)
    let revoked = false
    let release!: (response: Response) => void
    const clientResponder: RealResponder = (call: RealCall) => {
      if (call.path === PROFILE_PATH) {
        return jsonResponse(200, { time_zone: '' })
      }
      if (call.method === 'GET' && call.path === SESSIONS_PATH) {
        return jsonResponse(200, {
          sessions: [
            { ...session('session-current', ''), current: true },
            ...(revoked
              ? []
              : [
                  {
                    ...session('session-client', ''),
                    client: { id: 'client-1', name: CLIENT_NAME },
                  },
                ]),
          ],
        })
      }
      if (
        call.method === 'DELETE' &&
        call.path === `${SESSIONS_PATH}/session-client`
      ) {
        return new Promise<Response>((resolve) => {
          release = resolve
        })
      }
      throw new Error(`unexpected ${call.method} ${call.path}`)
    }
    const rig = makeRealClientRigWithoutSession(clientResponder)
    rig.store.set('access-1')
    renderWithProviders(<SessionsSection />)
    const user = userEvent.setup()

    const revoke = await screen.findByRole('button', {
      name: revokeAria(CLIENT_NAME),
    })
    await user.click(revoke)
    await waitFor(() => expect(revoke).toHaveAttribute('aria-busy', 'true'))
    expect(document.activeElement).toBe(revoke)
    expect(revoke).toHaveAttribute('aria-disabled', 'true')
    expect(revoke).not.toHaveAttribute('disabled')

    await act(async () => {
      revoked = true
      release(new Response(null, { status: 204 }))
    })
    await waitFor(() =>
      expect(
        screen.queryByRole('button', { name: revokeAria(CLIENT_NAME) }),
      ).toBeNull(),
    )
  })

  it('lands focus on the list with a shell drawer dialog mounted', async () => {
    let revoked = false
    const bulkResponder: RealResponder = (call: RealCall) => {
      if (call.path === PROFILE_PATH) {
        return jsonResponse(200, { time_zone: '' })
      }
      if (call.method === 'GET' && call.path === SESSIONS_PATH) {
        return jsonResponse(200, {
          sessions: [
            { ...session('session-current', ''), current: true },
            ...(revoked
              ? []
              : [session('session-2', DESKTOP_UA), session('session-3', CLI_UA)]),
          ],
        })
      }
      if (call.method === 'DELETE' && call.path === SESSIONS_PATH) {
        revoked = true
        return jsonResponse(200, { revoked: 2 })
      }
      throw new Error(`unexpected ${call.method} ${call.path}`)
    }
    const rig = makeRealClientRigWithoutSession(bulkResponder)
    rig.store.set('access-1')
    renderWithProviders(
      <>
        <div role="dialog" aria-label="shell drawer" />
        <SessionsSection />
      </>,
    )
    const user = userEvent.setup()

    await user.click(
      await screen.findByRole('button', {
        name: zhCN.sessions.revokeOthers.label,
      }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.sessions.revokeOthers.confirmTitle,
    })
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.sessions.revokeOthers.confirmLabel,
      }),
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('button', {
          name: zhCN.sessions.revokeOthers.label,
        }),
      ).toBeNull(),
    )
    const list = await screen.findByRole('list', {
      name: zhCN.sessions.title,
    })
    await waitFor(() => expect(document.activeElement).toBe(list))
  })
})

function rangeOfText(element: HTMLElement, text: string): Range {
  const start = (element.textContent ?? '').indexOf(text)
  if (start < 0) {
    throw new Error(`"${text}" is not in "${element.textContent}"`)
  }
  const end = start + text.length
  const range = document.createRange()
  const walker = document.createTreeWalker(element, NodeFilter.SHOW_TEXT)
  let offset = 0
  for (let node = walker.nextNode(); node !== null; node = walker.nextNode()) {
    const length = node.textContent?.length ?? 0
    if (offset <= start && start < offset + length) {
      range.setStart(node, start - offset)
    }
    if (offset < end && end <= offset + length) {
      range.setEnd(node, end - offset)
    }
    offset += length
  }
  return range
}

describe('SessionsSection row detail in Chromium', () => {
  it('keeps the session time on one line when the row narrows', async () => {
    await page.viewport(900, 900)
    const rig = makeRealClientRigWithoutSession((call: RealCall) => {
      if (call.path === PROFILE_PATH) {
        return jsonResponse(200, { time_zone: '' })
      }
      if (call.method === 'GET' && call.path === SESSIONS_PATH) {
        return jsonResponse(200, {
          sessions: [{ ...session('session-1', DESKTOP_UA), current: true }],
        })
      }
      return jsonResponse(404, { code: 'client.not_found' })
    })
    rig.store.set('access-1')
    renderWithProviders(
      <div style={{ width: 250 }}>
        <SessionsSection />
      </div>,
      { timeZone: 'Asia/Shanghai' },
    )

    const time = formatInstant('2026-08-01T02:05:00.000Z', 'zh-CN', {
      timeZone: 'Asia/Shanghai',
    })
    const detail = await screen.findByText(
      (_content, element) =>
        element instanceof HTMLParagraphElement &&
        (element.textContent ?? '').includes(time),
    )
    await document.fonts.ready

    const tops = Array.from(
      rangeOfText(detail, time).getClientRects(),
      (rect) => rect.top,
    )
    expect(tops.length).toBeGreaterThan(0)
    expect(
      Math.max(...tops) - Math.min(...tops),
      `"${detail.textContent}" lays the time out at tops ${tops.join(', ')}`,
    ).toBeLessThanOrEqual(1)
  })
})
