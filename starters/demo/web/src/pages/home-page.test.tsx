import { act, fireEvent, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it } from 'vitest'
import { ApiError } from '@speed/api-client'
import type { RequestOptions } from '@speed/api-client'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { createBackend } from '../a11y/backends.js'
import { emittedStyleText } from '../test-utils/emitted-css.js'
import demoEnUS from '../locales/en-US.json' with { type: 'json' }
import demoZhCN from '../locales/zh-CN.json' with { type: 'json' }
import { setCurrentTenant, setTenantNames } from '../chrome.js'
import { PlatformPermissions } from '../platform-permissions.js'
import { clearSelfTenants } from '../tenant-self.js'
import { renderDemoApp } from '../test-utils/render.js'
import {
  authenticatedSnapshot,
  createTestSession,
} from '../test-utils/session.js'
import {
  ACCOUNT_PATH,
  ADMIN_PREFIX,
  NOTIFICATIONS_PATH,
  ORGANIZATION_ADMIN_PREFIX,
} from '../paths.js'

beforeEach(() => {
  window.history.replaceState({}, '', '/')
  setCurrentTenant('system')
  setTenantNames(new Map([['system', 'system']]))
  clearSelfTenants()
})

function cardFor(title: string): HTMLElement {
  const heading = screen.getByRole('heading', { level: 2, name: title })
  const anchor = heading.closest('a')
  if (anchor === null) {
    throw new Error('the card heading is not inside its link')
  }
  return anchor
}

function hasCard(title: string): boolean {
  return screen.queryByRole('heading', { level: 2, name: title }) !== null
}

describe('the start page', () => {
  it('offers every capability card to a platform administrator', () => {
    renderDemoApp({
      session: createTestSession(
        authenticatedSnapshot({ system: ['tenant.read'] }),
      ),
    })

    const heading = screen.getByRole('heading', {
      level: 1,
      name: demoEnUS.home.heading,
    })
    expect(heading).toBeInTheDocument()
    expect(heading.closest('header')?.textContent).toBe(demoEnUS.home.heading)

    expect(cardFor(demoEnUS.home.cards.account.title)).toHaveAttribute(
      'href',
      ACCOUNT_PATH,
    )
    expect(cardFor(demoEnUS.home.cards.admin.title)).toHaveAttribute(
      'href',
      ADMIN_PREFIX,
    )
    expect(cardFor(demoEnUS.home.cards.notifications.title)).toHaveAttribute(
      'href',
      NOTIFICATIONS_PATH,
    )
  })

  it('draws every capability card as an outlined Card around its link', () => {
    renderDemoApp({
      session: createTestSession(
        authenticatedSnapshot({ system: ['tenant.read'] }),
      ),
    })

    for (const card of [
      demoEnUS.home.cards.account,
      demoEnUS.home.cards.admin,
      demoEnUS.home.cards.notifications,
    ]) {
      const anchor = cardFor(card.title)
      expect(anchor.tagName).toBe('A')
      expect(anchor.parentElement).toHaveClass('MuiCard-root', 'MuiPaper-outlined')
    }
  })

  it.each(['acme', 'personal-g2visitor'])(
    'offers the admin card to a platform administrator whose current organization is %s',
    (organization) => {
      setCurrentTenant(organization)
      setTenantNames(new Map([[organization, organization]]))
      renderDemoApp({
        session: createTestSession(
          authenticatedSnapshot({ system: ['tenant.read'] }),
        ),
      })

      expect(cardFor(demoEnUS.home.cards.admin.title)).toHaveAttribute(
        'href',
        ADMIN_PREFIX,
      )
    },
  )

  it('hides the admin card from a member whose current organization is a business organization', () => {
    setCurrentTenant('acme')
    setTenantNames(new Map([['acme', 'acme']]))
    renderDemoApp({
      session: createTestSession(authenticatedSnapshot({ system: [] })),
    })

    expect(hasCard(demoEnUS.home.cards.admin.title)).toBe(false)
  })

  it('hides the admin card from an impersonating identity in a business organization', () => {
    setCurrentTenant('acme')
    setTenantNames(new Map([['acme', 'acme']]))
    renderDemoApp({
      session: createTestSession({
        ...authenticatedSnapshot({ system: ['tenant.read'] }),
        impersonating: true,
      }),
    })

    expect(hasCard(demoEnUS.home.cards.admin.title)).toBe(false)
  })

  it('hides the admin card from a member, keeping the member-facing cards', () => {
    renderDemoApp({
      session: createTestSession(authenticatedSnapshot({ system: [] })),
    })

    expect(hasCard(demoEnUS.home.cards.admin.title)).toBe(false)
    expect(cardFor(demoEnUS.home.cards.account.title)).toHaveAttribute(
      'href',
      ACCOUNT_PATH,
    )
    expect(cardFor(demoEnUS.home.cards.notifications.title)).toHaveAttribute(
      'href',
      NOTIFICATIONS_PATH,
    )
  })

  it('hides the admin card from an impersonating identity whose effective set is empty', () => {
    renderDemoApp({
      session: createTestSession({
        ...authenticatedSnapshot({ system: [] }),
        impersonating: true,
      }),
    })

    expect(hasCard(demoEnUS.home.cards.admin.title)).toBe(false)
    expect(cardFor(demoEnUS.home.cards.account.title)).toHaveAttribute(
      'href',
      ACCOUNT_PATH,
    )
    expect(cardFor(demoEnUS.home.cards.notifications.title)).toHaveAttribute(
      'href',
      NOTIFICATIONS_PATH,
    )
  })

  it('hides the admin card from an impersonating identity even when its set holds a platform permission', () => {
    renderDemoApp({
      session: createTestSession({
        ...authenticatedSnapshot({ system: ['tenant.read'] }),
        impersonating: true,
      }),
    })

    expect(hasCard(demoEnUS.home.cards.admin.title)).toBe(false)
  })

  it('keeps the admin card hidden while the platform permission set is unknown', () => {
    renderDemoApp({
      session: createTestSession(authenticatedSnapshot()),
    })

    expect(hasCard(demoEnUS.home.cards.admin.title)).toBe(false)
    expect(hasCard(demoEnUS.home.cards.account.title)).toBe(true)
  })

  it('reveals the admin card once the platform permission set lands', async () => {
    const session = createTestSession(authenticatedSnapshot())
    renderDemoApp({ session })

    expect(hasCard(demoEnUS.home.cards.admin.title)).toBe(false)

    act(() => {
      session.set(authenticatedSnapshot({ system: ['tenant.read'] }))
    })

    expect(
      await screen.findByRole('heading', {
        level: 2,
        name: demoEnUS.home.cards.admin.title,
      }),
    ).toBeInTheDocument()
  })

  it('reflows the card grid by its own container width, not the viewport', () => {
    renderDemoApp({
      session: createTestSession(
        authenticatedSnapshot({ system: ['tenant.read'] }),
      ),
    })

    const card = cardFor(demoEnUS.home.cards.account.title)
    let grid: HTMLElement | null = card.parentElement
    while (grid !== null && getComputedStyle(grid).display !== 'grid') {
      grid = grid.parentElement
    }
    expect(grid).not.toBeNull()
    expect(grid).toHaveStyle({ display: 'grid' })

    const css = emittedStyleText()
    const containerRule = (name: string): RegExp =>
      new RegExp(`\\.${name}\\s*\\{[^}]*container-type:\\s*inline-size`)
    let containerClass: string | undefined
    for (
      let element = grid?.parentElement ?? null;
      element !== null && containerClass === undefined;
      element = element.parentElement
    ) {
      containerClass = Array.from(element.classList).find(
        (name) => name.startsWith('css-') && containerRule(name).test(css),
      )
    }
    expect(containerClass).toBeDefined()

    expect(css).toMatch(
      new RegExp(
        `\\.${containerClass}\\s*\\{[^}]*container-type:\\s*inline-size`,
      ),
    )
    expect(css).toMatch(/grid-template-columns:1fr/)
    expect(css).toMatch(
      /@container \(min-width:600px\)\{[^}]*grid-template-columns:repeat\(2,\s*1fr\)/,
    )
    expect(css).not.toMatch(
      /@media \(min-width:600px\)\{[^}]*grid-template-columns:repeat\(2,\s*1fr\)/,
    )
  })

  it('shows the signed-in viewer no source-tree copy', () => {
    const { container } = renderDemoApp({
      session: createTestSession(authenticatedSnapshot()),
    })

    expect(container.textContent ?? '').not.toMatch(/src\/pages|src\/routes\.tsx/)
  })

  it('opens the capability a card names, without a reload', async () => {
    const user = userEvent.setup()
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    await user.click(cardFor(demoEnUS.home.cards.account.title))

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.account.sections.profile,
      }),
    ).toBeInTheDocument()
  })

  it('leaves a modified click on a card to the browser', () => {
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    const anchor = cardFor(demoEnUS.home.cards.account.title)
    let prevented: boolean | undefined
    const probe = (event: MouseEvent): void => {
      prevented = event.defaultPrevented
      event.preventDefault()
    }
    document.addEventListener('click', probe)
    try {
      fireEvent.click(anchor, { ctrlKey: true })
    } finally {
      document.removeEventListener('click', probe)
    }

    expect(prevented).toBe(false)
    expect(window.location.pathname).toBe('/')
  })
})

const ORGANIZATION_PAGE_PATHS = {
  profile: `${ORGANIZATION_ADMIN_PREFIX}/profile`,
  invitations: `${ORGANIZATION_ADMIN_PREFIX}/invitations`,
  sso: `${ORGANIZATION_ADMIN_PREFIX}/sso`,
  roles: `${ORGANIZATION_ADMIN_PREFIX}/roles`,
} as const

interface OrganizationHomeOptions {
  readonly language?: string
  readonly permissions?: readonly string[]
  readonly refusalCode?: string
}

function mountOrganizationHome(options: OrganizationHomeOptions = {}): void {
  setCurrentTenant('acme')
  setTenantNames(new Map([['acme', 'Acme Inc.']]))
  const base = createBackend('data')
  bindRequestFn(
    <T,>(path: string, requestOptions?: RequestOptions): Promise<T> => {
      if (path === '/api/v1/auth/me/tenants') {
        return Promise.resolve({
          tenants: [
            { name: 'acme', kind: 'business', display_name: 'Acme Inc.' },
          ],
        } as T)
      }
      if (path === '/api/v1/authz/me/permissions') {
        if (options.refusalCode !== undefined) {
          return Promise.reject(
            new ApiError({
              status: 401,
              code: options.refusalCode,
              attempts: 1,
            }),
          )
        }
        return Promise.resolve({
          platform: [],
          tenant: options.permissions ?? [],
        } as T)
      }
      return base(path, requestOptions) as Promise<T>
    },
  )
  const session = createTestSession(authenticatedSnapshot())
  renderDemoApp({
    session,
    ...(options.language === undefined ? {} : { language: options.language }),
    wrap: (app) => (
      <PlatformPermissions session={session}>{app}</PlatformPermissions>
    ),
  })
}

async function organizationAdminCard(
  language: 'zh-CN' | 'en-US',
): Promise<HTMLElement> {
  const title =
    language === 'zh-CN'
      ? demoZhCN.home.cards.organizationAdmin.title
      : demoEnUS.home.cards.organizationAdmin.title
  const heading = await screen.findByRole('heading', { level: 2, name: title })
  const anchor = heading.closest('a')
  if (anchor === null) {
    throw new Error('the card heading is not inside its link')
  }
  return anchor
}

describe('the organization admin start card', () => {
  it('lists the pages the account can open and links to the first one', async () => {
    mountOrganizationHome({
      language: 'zh-CN',
      permissions: [
        'tenant.profile.read',
        'authn.membership.manage',
        'authz.tenant.role.read',
      ],
    })

    const card = await organizationAdminCard('zh-CN')
    expect(card).toHaveAttribute('href', ORGANIZATION_PAGE_PATHS.profile)
    expect(
      within(card).getByText(
        '管理当前组织：组织资料、成员与邀请和角色与权限。',
      ),
    ).toBeInTheDocument()
    expect(card).not.toHaveTextContent('企业单点登录')
    expect(card).not.toHaveTextContent('SSO 提供方')
  })

  it('lists only the one openable page and points the card at it', async () => {
    mountOrganizationHome({
      language: 'zh-CN',
      permissions: ['authn.membership.manage'],
    })

    const card = await organizationAdminCard('zh-CN')
    expect(card).toHaveAttribute('href', ORGANIZATION_PAGE_PATHS.invitations)
    expect(
      within(card).getByText('管理当前组织：成员与邀请。'),
    ).toBeInTheDocument()
    expect(card).not.toHaveTextContent('组织资料')
    expect(card).not.toHaveTextContent('企业单点登录')
  })

  it('names the sign-in provider page only when the account can open it', async () => {
    mountOrganizationHome({
      language: 'zh-CN',
      permissions: ['authn.idp.manage'],
    })

    const card = await organizationAdminCard('zh-CN')
    expect(card).toHaveAttribute('href', ORGANIZATION_PAGE_PATHS.sso)
    expect(
      within(card).getByText('管理当前组织：SSO 提供方。'),
    ).toBeInTheDocument()
    expect(card).not.toHaveTextContent('企业单点登录')
  })

  it('joins the page list in the current interface language', async () => {
    mountOrganizationHome({
      language: 'en-US',
      permissions: [
        'tenant.profile.read',
        'authn.membership.manage',
        'authz.tenant.role.read',
      ],
    })

    const card = await organizationAdminCard('en-US')
    expect(card).toHaveAttribute('href', ORGANIZATION_PAGE_PATHS.profile)
    expect(
      within(card).getByText(
        'Manage the current organization: Organization profile, Members & invitations, and Roles & permissions.',
      ),
    ).toBeInTheDocument()
  })

  it.each([
    ['mfa', 'authn.insufficient_user_authentication'],
    ['sso', 'authn.sso_required'],
  ] as const)(
    'keeps the card with its fixed sentence under the %s refusal',
    async (reason, refusalCode) => {
      mountOrganizationHome({ language: 'zh-CN', refusalCode })

      const card = await organizationAdminCard('zh-CN')
      expect(card).toHaveAttribute('href', ORGANIZATION_PAGE_PATHS.profile)
      expect(
        within(card).getByText(
          demoZhCN.organization.refused[reason].description,
        ),
      ).toBeInTheDocument()
      expect(card).not.toHaveTextContent('组织资料')
      expect(card).not.toHaveTextContent('成员与邀请')
    },
  )
})
