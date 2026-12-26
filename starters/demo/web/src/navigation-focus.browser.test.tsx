import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it } from 'vitest'
import { page, userEvent as browserUserEvent } from 'vitest/browser'
import { accountUiResources } from '@speed/account-ui'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { layoutKitResources } from '@speed/layout-kit'
import { notificationUiResources } from '@speed/notification-ui'
import { createBackend } from './a11y/backends.js'
import demoEnUS from './locales/en-US.json' with { type: 'json' }
import { ACCOUNT_SECTION_PATHS } from './paths.js'
import { renderDemoApp } from './test-utils/render.js'
import {
  authenticatedSnapshot,
  createTestSession,
  readyFeatures,
} from './test-utils/session.js'

const layoutEnUS = layoutKitResources['en-US'] as {
  readonly appShell: { readonly openNav: string }
}

const accountEnUS = accountUiResources['en-US'] as {
  readonly identifiers: {
    readonly add: { readonly value: { readonly labelEmail: string } }
  }
}

const notificationEnUS = notificationUiResources['en-US'] as {
  readonly inbox: { readonly title: string }
}

beforeEach(() => {
  window.history.replaceState({}, '', '/')
})

describe('focus after a page change in the demo host', () => {
  it('lands on the home heading without an outline when a sidebar link navigates by keyboard', async () => {
    window.history.replaceState({}, '', ACCOUNT_SECTION_PATHS.profile)
    await page.viewport(1280, 900)
    const { container } = renderDemoApp({
      session: createTestSession(authenticatedSnapshot()),
    })
    const user = userEvent.setup()

    const homeEntry = await screen.findByRole('link', {
      name: demoEnUS.nav.home,
    })
    homeEntry.focus()
    await user.keyboard('{Enter}')

    const heading = await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.home.heading,
    })
    await waitFor(() => {
      expect(document.activeElement).toBe(heading)
    })
    expect(getComputedStyle(heading).outlineStyle).toBe('none')
    expect(container).not.toHaveAttribute('inert')
  })

  it('lands on the account page heading when a link of the sidebar account group navigates', async () => {
    await page.viewport(1280, 900)
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    const user = userEvent.setup()

    await user.click(
      await screen.findByRole('link', {
        name: demoEnUS.account.sections.profile,
      }),
    )

    const heading = await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.account.sections.profile,
    })
    await waitFor(() => {
      expect(document.activeElement).toBe(heading)
    })
  })

  it('lands on the notifications heading when a tenant account-menu entry navigates', async () => {
    await page.viewport(1280, 900)
    const { container } = renderDemoApp({
      session: createTestSession(authenticatedSnapshot()),
    })
    const user = userEvent.setup()

    const trigger = await screen.findByTestId('account-entry-trigger')
    trigger.focus()
    await user.keyboard('{Enter}')

    await waitFor(() => expect(container).toHaveAttribute('inert'))

    const entry = await screen.findByRole('menuitem', {
      name: demoEnUS.userMenu.messages,
    })
    entry.focus()
    await user.keyboard('{Enter}')

    const heading = await screen.findByRole('heading', {
      level: 1,
      name: notificationEnUS.inbox.title,
    })
    await waitFor(() => {
      expect(document.activeElement).toBe(heading)
    })
    await waitFor(() => expect(container).not.toHaveAttribute('inert'))
  })

  it('lands on the home heading when the session flips to authenticated', async () => {
    await page.viewport(1280, 900)
    const session = createTestSession()
    renderDemoApp({ session })

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.signIn.heading,
      }),
    ).toBeInTheDocument()

    act(() => {
      session.set(authenticatedSnapshot())
    })

    const heading = await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.home.heading,
    })
    await waitFor(() => {
      expect(document.activeElement).toBe(heading)
    })
  })

  it('lands on the home heading after navigating from the narrow-screen drawer', async () => {
    window.history.replaceState({}, '', ACCOUNT_SECTION_PATHS.profile)
    await page.viewport(375, 800)
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    const user = userEvent.setup()

    const toggle = await screen.findByRole('button', {
      name: layoutEnUS.appShell.openNav,
    })
    await user.click(toggle)
    const homeEntry = await screen.findByRole('link', {
      name: demoEnUS.nav.home,
    })
    await user.click(homeEntry)

    const heading = await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.home.heading,
    })
    await waitFor(() => {
      expect(document.activeElement).toBe(heading)
    })
  })

  it('lands on the profile heading with the add form open after the add-email reminder navigates', async () => {
    await page.viewport(1280, 900)
    bindRequestFn(createBackend('empty'))
    renderDemoApp({
      session: createTestSession(
        authenticatedSnapshot({
          system: ['tenant.read'],
          features: readyFeatures('authn.identifiers.email'),
        }),
      ),
    })

    const reminderRegion = {
      name: new RegExp(demoEnUS.verificationBanner.region),
    }
    const link = within(
      await screen.findByRole('region', reminderRegion),
    ).getByRole('link', { name: demoEnUS.verificationBanner.add })
    await browserUserEvent.click(link)

    const heading = await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.account.sections.profile,
    })
    await waitFor(() => {
      expect(document.activeElement).toBe(heading)
    })
    const input = await screen.findByLabelText(
      accountEnUS.identifiers.add.value.labelEmail,
    )
    expect(input).not.toHaveFocus()
    expect(
      within(screen.getByRole('region', reminderRegion)).queryByRole('link', {
        name: demoEnUS.verificationBanner.add,
      }),
    ).toBeNull()
  })

  it('lands on the account page heading and closes the drawer when an account group link is chosen there', async () => {
    await page.viewport(375, 800)
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    const user = userEvent.setup()

    await user.click(
      await screen.findByRole('button', { name: layoutEnUS.appShell.openNav }),
    )
    await user.click(
      await screen.findByRole('link', {
        name: demoEnUS.account.sections.sessions,
      }),
    )

    const heading = await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.account.sections.sessions,
    })
    await waitFor(() => {
      expect(document.activeElement).toBe(heading)
    })
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: layoutEnUS.appShell.openNav }),
      ).toHaveAttribute('aria-expanded', 'false'),
    )
  })
})
