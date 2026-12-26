import { useState } from 'react'
import type { ReactElement } from 'react'
import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { RouteProvider, useNavigate } from '@speed/route-kit'
import type { RouteTable } from '@speed/route-kit'
import {
  AppNoticeBanner,
  AppNoticeProvider,
  useAppNotice,
} from './app-notice.js'
import demoEnUS from './locales/en-US.json' with { type: 'json' }
import { renderDemoApp } from './test-utils/render.js'

const LANDING = '/landing'
const MESSAGE = 'Something was confirmed.'

const table: RouteTable = [
  { path: '/', view: () => null },
  { path: LANDING, view: () => null },
  { path: '/elsewhere', view: () => null },
]

function Controls(): ReactElement {
  const notice = useAppNotice()
  const navigate = useNavigate()
  return (
    <>
      <button type="button" onClick={() => notice.announce(MESSAGE, LANDING)}>
        announce
      </button>
      <button type="button" onClick={() => navigate(LANDING)}>
        go landing
      </button>
      <button type="button" onClick={() => navigate('/elsewhere')}>
        go elsewhere
      </button>
    </>
  )
}

function Harness(): ReactElement {
  const [principal, setPrincipal] = useState('account-1')
  return (
    <RouteProvider table={table} fallback={() => null}>
      <AppNoticeProvider principal={principal}>
        <AppNoticeBanner />
        <Controls />
        <button type="button" onClick={() => setPrincipal('account-2')}>
          switch account
        </button>
      </AppNoticeProvider>
    </RouteProvider>
  )
}

function renderHarness() {
  window.history.replaceState({}, '', '/')
  renderDemoApp({ wrap: () => <Harness /> })
  return userEvent.setup()
}

function press(
  user: ReturnType<typeof userEvent.setup>,
  name: string,
): Promise<void> {
  return user.click(screen.getByRole('button', { name }))
}

function region(): HTMLElement {
  return screen.getByRole('status', { name: demoEnUS.home.notice.region })
}

describe('the announced confirmation', () => {
  it('is visible only on the landing path it was announced for', async () => {
    const user = renderHarness()

    await press(user, 'announce')
    expect(screen.queryByText(MESSAGE, { selector: 'p' })).not.toBeInTheDocument()

    await press(user, 'go landing')
    expect(await screen.findByText(MESSAGE, { selector: 'p' })).toBeVisible()
  })

  it('is gone after leaving the landing and does not return on coming back', async () => {
    const user = renderHarness()

    await press(user, 'announce')
    await press(user, 'go landing')
    await screen.findByText(MESSAGE, { selector: 'p' })

    await press(user, 'go elsewhere')
    expect(screen.queryByText(MESSAGE, { selector: 'p' })).not.toBeInTheDocument()
    expect(region()).toHaveTextContent('')

    await press(user, 'go landing')
    expect(screen.queryByText(MESSAGE, { selector: 'p' })).not.toBeInTheDocument()
  })

  it('is discarded when the account changes before the landing is reached', async () => {
    const user = renderHarness()

    await press(user, 'announce')
    await press(user, 'switch account')
    await press(user, 'go landing')

    expect(screen.queryByText(MESSAGE, { selector: 'p' })).not.toBeInTheDocument()
    expect(region()).toHaveTextContent('')
  })

  it('takes focus once when it appears', async () => {
    const user = renderHarness()

    await press(user, 'announce')
    await press(user, 'go landing')
    const text = await screen.findByText(MESSAGE, { selector: 'p' })

    expect(text.closest('[tabindex="-1"]')).toBe(document.activeElement)
  })

  it('keeps the same live region node, filled while visible and emptied after', async () => {
    const user = renderHarness()
    const standing = region()
    expect(standing).toHaveTextContent('')

    await press(user, 'announce')
    await press(user, 'go landing')
    await screen.findByText(MESSAGE, { selector: 'p' })
    expect(region()).toBe(standing)
    expect(standing).toHaveTextContent(MESSAGE)

    await user.click(
      screen.getByRole('button', { name: demoEnUS.home.notice.dismiss }),
    )
    expect(region()).toBe(standing)
    expect(standing).toHaveTextContent('')
  })
})
