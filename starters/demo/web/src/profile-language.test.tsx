import { act, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { ADMIN_UI_NAMESPACE, adminUiResources } from '@speed/admin-ui'
import { AUTH_UI_NAMESPACE } from '@speed/auth-ui'
import { switchLanguage, SPEED_LOCALE_STORAGE_KEY } from '@speed/i18n'
import { createSpeedI18n } from '@speed/product-shell/bootstrap'
import demoEnUS from './locales/en-US.json' with { type: 'json' }
import demoZhCN from './locales/zh-CN.json' with { type: 'json' }
import { renderDemoApp } from './test-utils/render.js'
import {
  ANONYMOUS_SNAPSHOT,
  authenticatedSnapshot,
  createTestSession,
} from './test-utils/session.js'

const textI18n = createSpeedI18n({
  supportedLanguages: ['zh-CN', 'en-US'],
  defaultLanguage: 'zh-CN',
  storage: null,
  urlParameterName: null,
  navigatorLanguages: [],
  namespaces: [{ namespace: ADMIN_UI_NAMESPACE, resources: adminUiResources }],
})
const zhAdminNavLabel = textI18n.getFixedT('zh-CN', ADMIN_UI_NAMESPACE)(
  'shell.navLabel',
)
const enSessionEndedTitle = textI18n.getFixedT('en-US', AUTH_UI_NAMESPACE)(
  'sessionEnded.title',
)
const zhSessionEndedTitle = textI18n.getFixedT('zh-CN', AUTH_UI_NAMESPACE)(
  'sessionEnded.title',
)

function expectNoDeviceChoice(): void {
  expect(window.localStorage.getItem(SPEED_LOCALE_STORAGE_KEY)).toBeNull()
}

describe('account language after sign-in on a device with no language choice', () => {
  beforeEach(() => {
    window.localStorage.clear()
    window.history.replaceState({}, '', '/')
  })

  afterEach(() => {
    window.localStorage.clear()
    window.history.replaceState({}, '', '/')
  })

  it('shows the account language after a reload on a new device', async () => {
    const { i18n } = renderDemoApp({
      session: createTestSession(authenticatedSnapshot({ locale: 'zh-CN' })),
    })

    expect(
      await screen.findByRole('link', { name: demoZhCN.nav.home }),
    ).toBeInTheDocument()
    expect(i18n.language).toBe('zh-CN')
    expectNoDeviceChoice()
  })

  it('shows the account language after signing in on a new device', async () => {
    const session = createTestSession(ANONYMOUS_SNAPSHOT)
    const { i18n } = renderDemoApp({ session })

    act(() => {
      session.set(authenticatedSnapshot({ locale: 'zh-CN' }))
    })

    await waitFor(() => expect(i18n.language).toBe('zh-CN'))
    expect(
      await screen.findByRole('link', { name: demoZhCN.nav.home }),
    ).toBeInTheDocument()
    expectNoDeviceChoice()
  })

  it('keeps the language of the address parameter over the account language', async () => {
    window.history.replaceState({}, '', '/?lang=en-US')
    const session = createTestSession(ANONYMOUS_SNAPSHOT)
    const { i18n } = renderDemoApp({ session })

    act(() => {
      session.set(authenticatedSnapshot({ locale: 'zh-CN' }))
    })

    await screen.findByRole('link', { name: demoEnUS.nav.home })
    expect(i18n.language).toBe('en-US')
  })

  it('keeps the language stored on the device over the account language', async () => {
    window.localStorage.setItem(SPEED_LOCALE_STORAGE_KEY, 'en-US')
    const session = createTestSession(ANONYMOUS_SNAPSHOT)
    const { i18n } = renderDemoApp({ session })

    act(() => {
      session.set(authenticatedSnapshot({ locale: 'zh-CN' }))
    })

    await screen.findByRole('link', { name: demoEnUS.nav.home })
    expect(i18n.language).toBe('en-US')
  })

  it('applies the account language when the stored value is unsupported', async () => {
    window.localStorage.setItem(SPEED_LOCALE_STORAGE_KEY, 'fr-FR')
    const { i18n } = renderDemoApp({
      session: createTestSession(authenticatedSnapshot({ locale: 'zh-CN' })),
    })

    await waitFor(() => expect(i18n.language).toBe('zh-CN'))
  })

  it.each(['', 'fr-FR'])(
    'does not switch for the account locale %j',
    async (locale) => {
      const { i18n } = renderDemoApp({
        session: createTestSession(authenticatedSnapshot({ locale })),
      })

      await screen.findByRole('link', { name: demoEnUS.nav.home })
      expect(i18n.language).toBe('en-US')
    },
  )

  it('does not apply the language of an impersonated account', async () => {
    const { i18n } = renderDemoApp({
      session: createTestSession(
        authenticatedSnapshot({ locale: 'zh-CN', impersonating: true }),
      ),
    })

    await screen.findByRole('link', { name: demoEnUS.nav.home })
    expect(i18n.language).toBe('en-US')
  })

  it('switches back to the device language when the session ends', async () => {
    const session = createTestSession(authenticatedSnapshot({ locale: 'zh-CN' }))
    const { i18n } = renderDemoApp({ session })
    await waitFor(() => expect(i18n.language).toBe('zh-CN'))

    act(() => {
      session.set(ANONYMOUS_SNAPSHOT)
    })

    await waitFor(() => expect(i18n.language).toBe('en-US'))
    expectNoDeviceChoice()
  })

  it('keeps the account language while an impersonation starts and ends', async () => {
    const session = createTestSession(authenticatedSnapshot({ locale: 'zh-CN' }))
    const { i18n } = renderDemoApp({ session })
    expect(
      await screen.findByRole('link', { name: demoZhCN.nav.home }),
    ).toBeInTheDocument()

    act(() => {
      session.set(
        authenticatedSnapshot({
          accountId: 'account-2',
          locale: 'en-US',
          impersonating: true,
        }),
      )
    })
    expect(
      await screen.findByRole('link', { name: demoZhCN.nav.home }),
    ).toBeInTheDocument()
    expect(i18n.language).toBe('zh-CN')

    act(() => {
      session.set(authenticatedSnapshot({ locale: 'zh-CN' }))
    })
    expect(
      await screen.findByRole('link', { name: demoZhCN.nav.home }),
    ).toBeInTheDocument()
    expect(i18n.language).toBe('zh-CN')

    act(() => {
      session.set(ANONYMOUS_SNAPSHOT)
    })
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: enSessionEndedTitle,
      }),
    ).toBeInTheDocument()
    expect(i18n.language).toBe('en-US')
    expectNoDeviceChoice()
  })

  it('keeps a language chosen on the preferences page through a re-render', async () => {
    const session = createTestSession(authenticatedSnapshot({ locale: 'zh-CN' }))
    const { i18n } = renderDemoApp({ session })
    expect(
      await screen.findByRole('link', { name: demoZhCN.nav.home }),
    ).toBeInTheDocument()

    await act(async () => {
      await switchLanguage(i18n, 'en-US', window.localStorage)
    })
    act(() => {
      session.set(authenticatedSnapshot({ locale: 'zh-CN' }))
    })

    expect(
      await screen.findByRole('link', { name: demoEnUS.nav.home }),
    ).toBeInTheDocument()
    expect(i18n.language).toBe('en-US')
  })

  it('keeps a language chosen on the preferences page when the session ends', async () => {
    const session = createTestSession(authenticatedSnapshot({ locale: 'zh-CN' }))
    const { i18n } = renderDemoApp({ session })
    expect(
      await screen.findByRole('link', { name: demoZhCN.nav.home }),
    ).toBeInTheDocument()

    // The choice differs from the en-US the account language replaced, so a switch back would show.
    await act(async () => {
      await switchLanguage(i18n, 'zh-CN', window.localStorage)
    })
    act(() => {
      session.set(ANONYMOUS_SNAPSHOT)
    })

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: zhSessionEndedTitle,
      }),
    ).toBeInTheDocument()
    expect(i18n.language).toBe('zh-CN')
    expect(window.localStorage.getItem(SPEED_LOCALE_STORAGE_KEY)).toBe('zh-CN')
  })

  it('decides again for another account signing in after the session ended', async () => {
    const session = createTestSession(authenticatedSnapshot({ locale: 'zh-CN' }))
    const { i18n } = renderDemoApp({ session })
    await waitFor(() => expect(i18n.language).toBe('zh-CN'))

    act(() => {
      session.set(ANONYMOUS_SNAPSHOT)
    })
    await waitFor(() => expect(i18n.language).toBe('en-US'))

    act(() => {
      session.set(authenticatedSnapshot({ accountId: 'account-2', locale: '' }))
    })
    await screen.findByRole('link', { name: demoEnUS.nav.home })
    expect(i18n.language).toBe('en-US')

    act(() => {
      session.set(ANONYMOUS_SNAPSHOT)
    })
    act(() => {
      session.set(
        authenticatedSnapshot({ accountId: 'account-3', locale: 'zh-CN' }),
      )
    })
    await waitFor(() => expect(i18n.language).toBe('zh-CN'))
    expectNoDeviceChoice()
  })

  it('applies the account language in the admin area', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const { i18n } = renderDemoApp({
      session: createTestSession(
        authenticatedSnapshot({ locale: 'zh-CN', system: ['tenant.read'] }),
      ),
    })

    expect(
      await screen.findByRole('navigation', { name: zhAdminNavLabel }),
    ).toBeInTheDocument()
    expect(i18n.language).toBe('zh-CN')
  })
})
