import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it } from 'vitest'
import { TenantProvider, attachSession } from '@speed/auth-core'
import { avatarInitials } from '@speed/layout-kit'
import {
  NOTIFICATION_UI_NAMESPACE,
  notificationUiResources,
} from '@speed/notification-ui'
import {
  createQueryClient,
  createSpeedI18n,
  SpeedAppProviders,
} from '@speed/product-shell/bootstrap'
import type { SpeedAppServices } from '@speed/product-shell/bootstrap'
import { RouteProvider } from '@speed/route-kit'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { createBackend } from './a11y/backends.js'
import { AppServicesProvider } from './app-services.js'
import { AccountEntry, setCurrentTenant, setTenantNames, UserMenu } from './chrome.js'
import demoEnUS from './locales/en-US.json' with { type: 'json' }
import { DEMO_NAMESPACE, demoResources } from './resources.js'
import { createHarnessClient, renderDemoApp } from './test-utils/render.js'
import {
  authenticatedSnapshot,
  createTestSession,
} from './test-utils/session.js'

const textI18n = createSpeedI18n({
  supportedLanguages: ['zh-CN', 'en-US'],
  defaultLanguage: 'en-US',
  storage: null,
  urlParameterName: null,
  navigatorLanguages: [],
  namespaces: [
    { namespace: NOTIFICATION_UI_NAMESPACE, resources: notificationUiResources },
  ],
})
const tNotification = textI18n.getFixedT('en-US', NOTIFICATION_UI_NAMESPACE)

function triggerName(count: string): string {
  const displayName = authenticatedSnapshot().principal?.display_name ?? ''
  const phrase = tNotification('bell.labelWithCount', { n: count })
  return demoEnUS.userMenu.triggerWithNotifications
    .replace('{{account}}', `${avatarInitials(displayName)} ${displayName}`)
    .replace('{{notifications}}', phrase)
}

function accountName(): string {
  const displayName = authenticatedSnapshot().principal?.display_name ?? ''
  return `${avatarInitials(displayName)} ${displayName}`
}

function renderNotifiedMenus(): void {
  bindRequestFn(createBackend('data'))
  const i18n = createSpeedI18n({
    supportedLanguages: ['zh-CN', 'en-US'],
    defaultLanguage: 'en-US',
    storage: null,
    urlParameterName: null,
    navigatorLanguages: [],
    namespaces: [
      { namespace: NOTIFICATION_UI_NAMESPACE, resources: notificationUiResources },
      { namespace: DEMO_NAMESPACE, resources: demoResources },
    ],
  })
  const queryClient = createQueryClient()
  const session = createTestSession(authenticatedSnapshot())
  attachSession(session)
  const services: SpeedAppServices = {
    session,
    api: createHarnessClient(),
    queryClient,
  }
  render(
    <SpeedAppProviders i18n={i18n} queryClient={queryClient}>
      <TenantProvider tenantId="acme">
        <AppServicesProvider services={services}>
          <RouteProvider table={[]} fallback={() => null}>
            <UserMenu notifications />
            <AccountEntry notifications />
          </RouteProvider>
        </AppServicesProvider>
      </TenantProvider>
    </SpeedAppProviders>,
  )
}

beforeEach(() => {
  setCurrentTenant('acme')
  setTenantNames(new Map([['acme', 'acme']]))
})

describe('the account menu over one unread notification', () => {
  it('leaves the tenant triggers without a count while the sidebar item carries it', async () => {
    bindRequestFn(createBackend('data'))
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    const sidebarNotification = await screen.findByRole('link', {
      name: demoEnUS.nav.notificationsWithCount.replace('{{n}}', '1'),
    })
    expect(sidebarNotification).toBeInTheDocument()

    const header = await screen.findByTestId('user-menu-trigger')
    const sidebar = await screen.findByTestId('account-entry-trigger')
    expect(header).toHaveAccessibleName(accountName())
    expect(sidebar).toHaveAccessibleName(accountName())
    for (const trigger of [header, sidebar]) {
      const wrapper = trigger.parentElement as HTMLElement
      expect(within(wrapper).queryByText('1')).toBeNull()
      expect(trigger).not.toHaveTextContent('1')
    }

    const user = userEvent.setup()
    await user.click(header)
    let menu = await screen.findByRole('menu')
    expect(
      within(menu)
        .getAllByRole('menuitem')
        .map((item) => item.textContent),
    ).toEqual([demoEnUS.userMenu.signOut])
    expect(
      within(menu).queryByRole('menuitem', {
        name: demoEnUS.userMenu.messagesWithCount.replace('{{n}}', '1'),
      }),
    ).toBeNull()
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(screen.queryByRole('menu')).not.toBeInTheDocument(),
    )

    await user.click(sidebar)
    menu = await screen.findByRole('menu')
    expect(
      within(menu)
        .getAllByRole('menuitem')
        .map((item) => item.textContent),
    ).toEqual([demoEnUS.userMenu.signOut])
  })

  it('badges the triggers and the menu row when the host passes notifications', async () => {
    renderNotifiedMenus()

    const header = await screen.findByTestId('user-menu-trigger')
    const sidebar = await screen.findByTestId('account-entry-trigger')
    await waitFor(() => {
      expect(header).toHaveAccessibleName(triggerName('1'))
      expect(sidebar).toHaveAccessibleName(triggerName('1'))
    })
    for (const trigger of [header, sidebar]) {
      const wrapper = trigger.parentElement as HTMLElement
      expect(within(wrapper).getByText('1')).toBeInTheDocument()
      expect(trigger).not.toHaveTextContent('1')
    }

    await userEvent.click(sidebar)
    const row = await screen.findByRole('menuitem', {
      name: demoEnUS.userMenu.messagesWithCount.replace('{{n}}', '1'),
    })
    expect(row).toHaveTextContent('1')
  })
})
