import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { page } from 'vitest/browser'
import { ADMIN_UI_NAMESPACE, adminUiResources } from '@speed/admin-ui'
import type { AuthDomain, AuthSession } from '@speed/auth-core'
import type { RequestOptions } from '@speed/api-client'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { avatarInitials } from '@speed/layout-kit'
import { createSpeedI18n } from '@speed/product-shell/bootstrap'
import { themePresets } from '@speed/theme-presets'
import { createBackend } from './a11y/backends.js'
import { setCurrentTenant, setTenantNames } from './chrome.js'
import { DEVICE_SESSION_STORAGE_KEY } from './device-session-history.js'
import demoEnUS from './locales/en-US.json' with { type: 'json' }
import demoZhCN from './locales/zh-CN.json' with { type: 'json' }
import { PlatformPermissions } from './platform-permissions.js'
import { renderDemoApp } from './test-utils/render.js'
import {
  ANONYMOUS_SNAPSHOT,
  authenticatedSnapshot,
  createTestSession,
} from './test-utils/session.js'
import type { TestSession } from './test-utils/session.js'

const i18n = createSpeedI18n({
  supportedLanguages: ['zh-CN', 'en-US'],
  defaultLanguage: 'en-US',
  storage: null,
  urlParameterName: null,
  navigatorLanguages: [],
  namespaces: [
    { namespace: ADMIN_UI_NAMESPACE, resources: adminUiResources },
  ],
})
const tAdmin = i18n.getFixedT('en-US', ADMIN_UI_NAMESPACE)
const tAdminZh = i18n.getFixedT('zh-CN', ADMIN_UI_NAMESPACE)

beforeEach(() => {
  window.localStorage.removeItem(DEVICE_SESSION_STORAGE_KEY)
})

afterEach(() => {
  window.localStorage.removeItem(DEVICE_SESSION_STORAGE_KEY)
})

describe('the admin entry surface', () => {
  it('is a real link in the account menu, not a sidebar entry', async () => {
    await page.viewport(1100, 900)
    setCurrentTenant('system')
    setTenantNames(new Map([['system', 'system']]))
    const session = createTestSession(
      authenticatedSnapshot({ system: ['tenant.read'] }),
    )
    renderDemoApp({ session, shellLayout: 'sidebar' })
    const user = userEvent.setup()

    expect(
      within(await screen.findByRole('navigation')).queryByRole('link', {
        name: demoEnUS.nav.admin,
      }),
    ).toBeNull()
    await user.click(await screen.findByTestId('account-entry-trigger'))
    const menu = await screen.findByRole('menu')
    const entry = await within(menu).findByRole('menuitem', {
      name: demoEnUS.nav.admin,
    })
    expect(entry.tagName).toBe('A')
    expect(entry.getAttribute('href')).not.toBeNull()
  })

  it('insets the account row’s name by one step on both sides', async () => {
    await page.viewport(1100, 900)
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    const trigger = await screen.findByTestId('account-entry-trigger')
    const avatar = trigger.querySelector('.MuiAvatar-root')
    expect(avatar).not.toBeNull()
    const name = Array.from(trigger.querySelectorAll('span')).find(
      (node) => (node.textContent ?? '').trim() === 'Test User',
    )
    expect(name).toBeDefined()

    const style = getComputedStyle(name as Element)
    expect(style.paddingLeft).toBe('8px')
    expect(style.paddingRight).toBe('8px')
    const avatarRect = (avatar as Element).getBoundingClientRect()
    const range = document.createRange()
    range.selectNodeContents(name as Element)
    expect(range.getBoundingClientRect().left - avatarRect.right).toBeCloseTo(
      12,
      0,
    )
  })

  it('badges both account triggers and the messages row with the unread count', async () => {
    await page.viewport(1100, 900)
    bindRequestFn(createBackend('data'))
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    const displayName = authenticatedSnapshot().principal?.display_name ?? ''
    const plainName = `${avatarInitials(displayName)} ${displayName}`
    for (const id of ['user-menu-trigger', 'account-entry-trigger']) {
      const trigger = await screen.findByTestId(id)
      await waitFor(() => {
        const overlay = Array.from(
          (trigger.parentElement as HTMLElement).querySelectorAll(
            '[aria-hidden="true"]',
          ),
        ).find((node) => (node.textContent ?? '').trim() === '1')
        expect(overlay).toBeDefined()
      })
      expect(trigger.getAttribute('aria-label')).toContain(plainName)
      expect(trigger).not.toHaveAccessibleName(plainName)
      expect(trigger).not.toHaveTextContent('1')
    }

    await userEvent.setup().click(screen.getByTestId('user-menu-trigger'))
    const menu = await screen.findByRole('menu')
    expect(
      within(menu).getByRole('menuitem', {
        name: demoEnUS.userMenu.messagesWithCount.replace('{{n}}', '1'),
      }),
    ).toBeInTheDocument()
  })
})

describe('the admin session gate across a sign-in', () => {
  afterEach(() => {
    window.history.replaceState({}, '', '/')
  })

  it("lands focus on the admin page's heading once the gate flips", async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    bindRequestFn(createBackend('data'))
    const session = createTestSession()
    renderDemoApp({ session })

    await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.signIn.heading,
    })
    act(() => {
      session.set(authenticatedSnapshot())
    })
    expect(document.activeElement).not.toBe(document.body)
    act(() => {
      session.set(authenticatedSnapshot({ system: ['tenant.read'] }))
    })

    const heading = await screen.findByRole('heading', {
      level: 1,
      name: tAdmin('tenants.title'),
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(heading.closest('main')).not.toBeNull()
  })

  it('leaves focus where the operator moved it when the gate flips', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    bindRequestFn(createBackend('data'))
    const session = createTestSession()
    renderDemoApp({ session })
    await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.signIn.heading,
    })

    const elsewhere = document.createElement('button')
    elsewhere.textContent = 'elsewhere'
    document.body.appendChild(elsewhere)
    try {
      elsewhere.focus()
      expect(elsewhere).toHaveFocus()

      act(() => {
        session.set(authenticatedSnapshot({ system: ['tenant.read'] }))
      })
      const heading = await screen.findByRole('heading', {
        level: 1,
        name: tAdmin('tenants.title'),
      })
      expect(elsewhere).toHaveFocus()
      expect(heading).not.toHaveFocus()
    } finally {
      elsewhere.remove()
    }
  })
  it('lands focus on the sign-in heading, without the notice, after the operator signs out', async () => {
    await page.viewport(1100, 900)
    window.history.replaceState({}, '', '/admin/tenants')
    bindRequestFn(createBackend('data'))
    const session = Object.assign(
      createTestSession(authenticatedSnapshot({ system: ['tenant.read'] })),
      {
        logout: (): Promise<void> => {
          session.set(ANONYMOUS_SNAPSHOT)
          return Promise.resolve()
        },
      },
    )
    renderDemoApp({ session })
    const user = userEvent.setup()

    await user.click(await screen.findByTestId('user-menu-trigger'))
    await user.click(
      await screen.findByRole('menuitem', { name: demoEnUS.userMenu.signOut }),
    )

    const heading = await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.signIn.heading,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(heading.closest('main')).not.toBeNull()
    expect(screen.queryByText(demoEnUS.signIn.sessionEnded)).toBeNull()
  })

  it('lands focus on the sign-in heading, with the notice, when the session ends without the menu', async () => {
    await page.viewport(1100, 900)
    window.history.replaceState({}, '', '/admin/tenants')
    bindRequestFn(createBackend('data'))
    const session = createTestSession(
      authenticatedSnapshot({ system: ['tenant.read'] }),
    )
    renderDemoApp({ session })
    const nav = await screen.findByRole('navigation', {
      name: tAdmin('shell.navLabel'),
    })
    const exit = within(nav).getAllByRole('link')[0] as HTMLElement
    exit.focus()
    expect(exit).toHaveFocus()

    act(() => {
      session.set(ANONYMOUS_SNAPSHOT)
    })

    const heading = await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.signIn.heading,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(heading.closest('main')).not.toBeNull()
    expect(screen.getByText(demoEnUS.signIn.sessionEnded)).toBeInTheDocument()
  })

  it('lands focus on the sign-in heading after a re-login exit ends the session', async () => {
    await page.viewport(1100, 900)
    window.history.replaceState({}, '', '/admin/tenants')
    bindRequestFn(createBackend('data'))
    const session = createTestSession(
      authenticatedSnapshot({ system: ['tenant.read'] }),
    )
    renderDemoApp({ session })
    const nav = await screen.findByRole('navigation', {
      name: tAdmin('shell.navLabel'),
    })
    const exit = within(nav).getAllByRole('link')[0] as HTMLElement
    exit.focus()
    expect(exit).toHaveFocus()

    act(() => {
      session.set({
        ...ANONYMOUS_SNAPSHOT,
        signInAgain: { loginName: 'alice' },
      })
    })

    const heading = await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.signIn.heading,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(heading.closest('main')).not.toBeNull()
  })
})

describe('the tenant area across a sign-out', () => {
  afterEach(() => {
    window.history.replaceState({}, '', '/')
  })

  it('lands focus on the sign-in heading inside the one main landmark after the viewer signs out', async () => {
    await page.viewport(1100, 900)
    window.history.replaceState({}, '', '/')
    bindRequestFn(createBackend('data'))
    const session = Object.assign(createTestSession(authenticatedSnapshot()), {
      logout: (): Promise<void> => {
        session.set(ANONYMOUS_SNAPSHOT)
        return Promise.resolve()
      },
    })
    renderDemoApp({ session })
    const user = userEvent.setup()

    await user.click(await screen.findByTestId('user-menu-trigger'))
    await user.click(
      await screen.findByRole('menuitem', { name: demoEnUS.userMenu.signOut }),
    )

    const heading = await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.signIn.heading,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(screen.getAllByRole('main')).toHaveLength(1)
    expect(heading.closest('main')).not.toBeNull()
    expect(screen.queryByText(demoEnUS.signIn.sessionEnded)).toBeNull()
  })
})

const OPERATOR_TENANT_PERMISSIONS = [
  'authn.membership.manage',
  'authn.idp.manage',
  'authz.tenant.role.read',
  'settings.tenant.read',
  'tenant.profile.read',
  'authn.tenant.client.manage',
] as const

const GEOMETRY_ORGANIZATION_DISPLAY_NAME = 'Acme 示例'

function bindOperatorBackend(): void {
  const base = createBackend('empty')
  bindRequestFn(
    <T,>(
      path: string,
      requestOptions?: RequestOptions,
    ): Promise<T> => {
      if (path === '/api/v1/authz/me/permissions') {
        return Promise.resolve({
          platform: ['tenant.read'],
          tenant: [...OPERATOR_TENANT_PERMISSIONS],
        } as T)
      }
      if (path === '/api/v1/auth/me/tenants') {
        return Promise.resolve({
          tenants: [
            {
              name: 'acme',
              kind: 'business',
              display_name: GEOMETRY_ORGANIZATION_DISPLAY_NAME,
            },
          ],
        } as T)
      }
      return base(path, requestOptions) as Promise<T>
    },
  )
}

function trackPermissions(base: TestSession): AuthSession {
  return {
    ...base,
    setPermissionSet: (domain: AuthDomain, perms: readonly string[] | null) => {
      const current = base.getSnapshot()
      base.set({
        ...current,
        permissionSets: { ...current.permissionSets, [domain]: perms },
      })
    },
  }
}

const GEOMETRY_LANGUAGES = [
  {
    id: 'en-US',
    bannerRegion: demoEnUS.verificationBanner.region,
    backToApp: demoEnUS.admin.backToApp,
    lastEntry: tAdmin('organization.nav.serviceAccounts'),
  },
  {
    id: 'zh-CN',
    bannerRegion: demoZhCN.verificationBanner.region,
    backToApp: demoZhCN.admin.backToApp,
    lastEntry: tAdminZh('organization.nav.serviceAccounts'),
  },
] as const

describe('the organization admin area sidebar at 1512×982', () => {
  const MODES = ['light', 'dark'] as const

  for (const preset of themePresets) {
    for (const mode of MODES) {
      for (const language of GEOMETRY_LANGUAGES) {
        it(`keeps every entry inside the navigation under ${preset.id} / ${mode} / ${language.id}`, async () => {
          window.history.replaceState({}, '', '/organization/admin/invitations')
          await page.viewport(1512, 982)
          bindOperatorBackend()
          setCurrentTenant('acme')
          setTenantNames(
            new Map([['acme', GEOMETRY_ORGANIZATION_DISPLAY_NAME]]),
          )
          const session = trackPermissions(
            createTestSession(authenticatedSnapshot()),
          )
          renderDemoApp({
            session,
            language: language.id,
            shellLayout: 'sidebar',
            theme: {
              presets: themePresets,
              defaultPreset: preset.id,
              defaultMode: mode,
              projectTokens: {},
            },
            wrap: (app) => (
              <PlatformPermissions session={session}>{app}</PlatformPermissions>
            ),
          })

          await screen.findByRole('region', {
            name: new RegExp(language.bannerRegion),
          })
          await screen.findByRole('link', { name: language.backToApp })
          const entries = await screen.findAllByRole('link', {
            name: language.lastEntry,
          })
          const admin = entries[0] as HTMLElement
          await document.fonts.ready
          const nav = admin.closest('nav')
          if (!(nav instanceof HTMLElement)) {
            throw new Error(
              'the last entry is not inside the navigation landmark',
            )
          }
          const navRect = nav.getBoundingClientRect()
          const adminRect = admin.getBoundingClientRect()
          expect(
            nav.scrollHeight,
            `${preset.id} / ${mode} / ${language.id}: nav scrollHeight ${nav.scrollHeight}px, clientHeight ${nav.clientHeight}px, admin bottom ${adminRect.bottom.toFixed(1)}px, nav bottom ${navRect.bottom.toFixed(1)}px`,
          ).toBeLessThanOrEqual(nav.clientHeight)
          expect(
            adminRect.bottom,
            `${preset.id} / ${mode} / ${language.id}: admin bottom ${adminRect.bottom.toFixed(1)}px, nav bottom ${navRect.bottom.toFixed(1)}px`,
          ).toBeLessThanOrEqual(navRect.bottom + 0.5)
        })
      }
    }
  }
})
