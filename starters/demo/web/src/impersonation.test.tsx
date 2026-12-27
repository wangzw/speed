import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { onlineManager } from '@tanstack/react-query'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AuthDomain, AuthSession, AuthSnapshot } from '@speed/auth-core'
import type { RequestFn, RequestOptions, SpeedClient } from '@speed/api-client'
import { getAuthnImpersonationStatusQueryKey } from '@speed/api-sdk'
import type { AuthnImpersonationLimits } from '@speed/api-sdk'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { AUTH_UI_NAMESPACE } from '@speed/auth-ui'
import {
  ADMIN_UI_NAMESPACE,
  adminUiResources,
} from '@speed/admin-ui'
import { LAYOUT_KIT_NAMESPACE, avatarInitials } from '@speed/layout-kit'
import {
  NOTIFICATION_UI_NAMESPACE,
  notificationUiResources,
} from '@speed/notification-ui'
import {
  createSpeedI18n,
} from '@speed/product-shell/bootstrap'
import demoEnUS from './locales/en-US.json' with { type: 'json' }
import { PlatformPermissions } from './platform-permissions.js'
import {
  getCurrentTenantName,
  getCurrentTenant,
  setCurrentTenant,
  setTenantNames,
} from './chrome.js'
import { clearSelfTenants } from './tenant-self.js'
import { renderDemoApp } from './test-utils/render.js'
import {
  authenticatedSnapshot,
  createTestSession,
} from './test-utils/session.js'
import { restoreRealTimers } from './test-utils/timers.js'

function accountTriggerName(displayName: string): string {
  return `${avatarInitials(displayName)} ${displayName}`
}


const textI18n = createSpeedI18n({
  supportedLanguages: ['zh-CN', 'en-US'],
  defaultLanguage: 'en-US',
  storage: null,
  urlParameterName: null,
  navigatorLanguages: [],
  namespaces: [
    { namespace: ADMIN_UI_NAMESPACE, resources: adminUiResources },
    {
      namespace: NOTIFICATION_UI_NAMESPACE,
      resources: notificationUiResources,
    },
  ],
})
const tAuth = textI18n.getFixedT('en-US', AUTH_UI_NAMESPACE)
const tAdmin = textI18n.getFixedT('en-US', ADMIN_UI_NAMESPACE)
const tLayout = textI18n.getFixedT('en-US', LAYOUT_KIT_NAMESPACE)

const ORIGIN_KEY = 'demo-web.impersonation-origin'
const TARGET_SUBJECT = 'Target One'

function endedSentence(ending: 'ended' | 'expired' | 'elsewhere'): string {
  return tAuth(`impersonation.endedNotice.${ending}`, { subject: TARGET_SUBJECT })
}

function endedNotice(): HTMLElement | null {
  return (
    screen
      .queryByRole('button', {
        name: tAuth('impersonation.endedNotice.dismiss'),
      })
      ?.closest<HTMLElement>('[role="note"]') ?? null
  )
}

function announcementRegion(): HTMLElement {
  const regions = screen
    .getAllByRole('status')
    .filter(
      (region) =>
        region.getAttribute('aria-atomic') === 'true' &&
        region.getAttribute('aria-label') !==
          demoEnUS.home.notice.region,
    )
  expect(regions).toHaveLength(1)
  return regions[0]!
}

const TENANT = { name: 'acme', display_name: 'Acme', kind: 'business' as const, status: 'active' as const }

interface GrantFixture {
  readonly id: string
  readonly target: string
  readonly tenant: string
  readonly starts_at: string
  readonly ends_at: string
}

const LIMITS: AuthnImpersonationLimits = {
  max_auth_age_seconds: 300,
  max_ttl_seconds: 1800,
  max_reason_chars: 500,
}

function grantFixture(endsAt: string): GrantFixture {
  return {
    id: 'imp-1',
    target: 'acc-1',
    tenant: 'acme',
    starts_at: new Date(Date.now() - 60_000).toISOString(),
    ends_at: endsAt,
  }
}

function operatorSnapshot(): AuthSnapshot {
  const base = authenticatedSnapshot({
    system: ['tenant.read', 'authn.impersonation.read'],
  })
  return {
    ...base,
    principal: {
      ...base.principal!,
      account_id: 'staff-1',
      display_name: 'Staff One',
    },
    impersonating: false,
  }
}

function targetSnapshot(): AuthSnapshot {
  const base = authenticatedSnapshot({ system: [] })
  return {
    ...base,
    principal: {
      ...base.principal!,
      account_id: 'acc-1',
      display_name: 'Target One',
    },
    impersonating: true,
  }
}

function scriptedSession(
  initial: AuthSnapshot,
  next: () => AuthSnapshot | null,
): ReturnType<typeof createTestSession> {
  const base = createTestSession(initial)
  return {
    ...base,
    restore: () => {
      const snapshot = next()
      if (snapshot !== null) {
        base.set(snapshot)
      }
      return Promise.resolve(snapshot !== null)
    },
  }
}

function transitionTrackingSession(initial: AuthSnapshot): {
  readonly session: ReturnType<typeof createTestSession>
  readonly opens: () => number
  readonly releases: () => number
} {
  const base = createTestSession(initial)
  let opens = 0
  let releases = 0
  return {
    session: {
      ...base,
      beginIdentityTransition: () => {
        opens += 1
        let released = false
        return () => {
          if (released) {
            return
          }
          released = true
          releases += 1
        }
      },
    },
    opens: () => opens,
    releases: () => releases,
  }
}

function roundTripSession(
  initial: AuthSnapshot,
  next: () => AuthSnapshot | null,
): ReturnType<typeof createTestSession> {
  const base = createTestSession(initial)
  return {
    ...base,
    setPermissionSet: (domain, perms) => {
      const current = base.getSnapshot()
      base.set({
        ...current,
        permissionSets: {
          tenant: domain === 'tenant' ? perms : current.permissionSets.tenant,
          system: domain === 'system' ? perms : current.permissionSets.system,
        },
      })
    },
    restore: () =>
      new Promise<boolean>((resolve) => {
        setTimeout(() => {
          const snapshot = next()
          if (snapshot !== null) {
            base.set(snapshot)
          }
          resolve(snapshot !== null)
        }, 0)
      }),
  }
}

function gatedSession(
  initial: AuthSnapshot,
  next: () => AuthSnapshot | null,
): {
  readonly session: ReturnType<typeof createTestSession>
  readonly pendingRestores: () => number
  readonly releaseRestore: () => Promise<void>
} {
  const base = createTestSession(initial)
  const gates: (() => void)[] = []
  return {
    session: {
      ...base,
      restore: () =>
        new Promise<boolean>((resolve) => {
          gates.push(() => {
            const snapshot = next()
            if (snapshot !== null) {
              base.set(snapshot)
            }
            resolve(snapshot !== null)
          })
        }),
    },
    pendingRestores: () => gates.length,
    releaseRestore: async () => {
      const gate = gates.shift()
      if (gate === undefined) {
        throw new Error('no pending restore to release')
      }
      await act(async () => {
        gate()
      })
    },
  }
}

function restoreOutcomeSession(
  session: ReturnType<typeof createTestSession>,
  outcomes: ('settled' | 'rejected')[],
): ReturnType<typeof createTestSession> {
  return {
    ...session,
    restore: () => {
      const answer = session.restore()
      void answer.then(
        () => {
          outcomes.push('settled')
        },
        () => {
          outcomes.push('rejected')
        },
      )
      return answer
    },
  }
}

interface Backend {
  readonly fn: RequestFn
  readonly reads: () => number
  readonly rosterReads: () => number
  readonly selfReads: () => number
  readonly statusReads: () => number
  readonly statusReadsWithGrant: () => number
  readonly recordReads: () => number
  readonly recordsAborted: () => boolean
  readonly postReads: () => number
  readonly unreadReads: () => number
  readonly unreadTenantIds: () => readonly (string | null)[]
  readonly unreadNames: () => readonly (string | null)[]
  readonly messagesReads: () => number
  readonly deletes: () => number
  readonly tenantReads: () => number
}

function deferred(): { readonly promise: Promise<void>; readonly resolve: () => void } {
  let resolve!: () => void
  const promise = new Promise<void>((settle) => {
    resolve = settle
  })
  return { promise, resolve }
}

function makeBackend(options: {
  readonly grant?: GrantFixture
  readonly endStatus?: 'ok' | '404' | 'error'
  readonly rosterGate?: Promise<void>
  readonly selfGateAfterEnd?: Promise<void>
  readonly statusLags?: boolean
  readonly statusUnavailable?: boolean
  readonly statusWithoutGrantAfterExpiry?: boolean
  readonly statusGateAfterStart?: Promise<void>
  readonly startTenant?: string
  readonly selfTenants?: readonly {
    readonly name: string
    readonly displayName?: string
    readonly kind?: 'business' | 'personal'
  }[]
  readonly statusReadLimit?: number
  readonly statusGone?: () => boolean
  readonly postGate?: Promise<void>
  readonly recordsGate?: Promise<void>
  readonly startRefused?: boolean
} = {}): Backend {
  let grant = options.grant
  let reads = 0
  let rosterReads = 0
  let selfReads = 0
  let statusReads = 0
  let statusReadsWithGrant = 0
  let recordReads = 0
  let recordSignal: AbortSignal | undefined
  let postReads = 0
  let unreadReads = 0
  const unreadTenantIds: (string | null)[] = []
  const unreadNames: (string | null)[] = []
  let messagesReads = 0
  let deletes = 0
  let tenantReads = 0
  const fn: RequestFn = <T,>(
    path: string,
    request?: RequestOptions,
  ): Promise<T> => {
    const method = request?.method ?? 'GET'
    if (method === 'GET') {
      reads += 1
    }
    if (path.startsWith('/api/v1/notifications/')) {
      tenantReads += 1
    }
    if (path === '/api/v1/auth/me/tenants') {
      selfReads += 1
      const answered = { tenants: options.selfTenants ?? [] } as T
      if (options.selfGateAfterEnd !== undefined && deletes > 0) {
        return options.selfGateAfterEnd.then(() => answered)
      }
      return Promise.resolve(answered)
    }
    if (path === '/api/v1/system/tenants') {
      rosterReads += 1
      if (options.rosterGate !== undefined) {
        return options.rosterGate.then(() => ({ tenants: [TENANT] }) as T)
      }
      return Promise.resolve({ tenants: [TENANT] } as T)
    }
    if (path === '/api/v1/auth/impersonation') {
      if (method === 'GET') {
        statusReads += 1
        if (
          options.statusReadLimit !== undefined &&
          statusReads > options.statusReadLimit
        ) {
          return Promise.reject(new Error('the status read is looping'))
        }
        if (options.statusGone?.() === true) {
          return Promise.resolve({ limits: LIMITS } as T)
        }
        const answer = (): Promise<T> => {
          if (options.statusUnavailable === true) {
            return Promise.reject({
              status: 503,
              code: 'authn.unavailable',
            })
          }
          if (
            grant === undefined ||
            (options.statusWithoutGrantAfterExpiry === true &&
              Date.now() >= Date.parse(grant.ends_at))
          ) {
            return Promise.resolve({ limits: LIMITS } as T)
          }
          statusReadsWithGrant += 1
          return Promise.resolve({ grant, limits: LIMITS } as T)
        }
        if (
          options.statusGateAfterStart !== undefined &&
          postReads > 0
        ) {
          return options.statusGateAfterStart.then(answer)
        }
        return answer()
      }
      if (method === 'POST') {
        postReads += 1
        if (options.startRefused === true) {
          return Promise.reject({
            status: 403,
            code: 'rbac.permission_denied',
          })
        }
        grant = {
          ...grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
          ...(options.startTenant === undefined
            ? {}
            : { tenant: options.startTenant }),
        }
        const answer = { grant } as T
        if (options.postGate !== undefined) {
          return options.postGate.then(() => answer)
        }
        return Promise.resolve(answer)
      }
      if (method === 'DELETE') {
        deletes += 1
        if (options.endStatus === 'error') {
          return Promise.reject({
            status: 503,
            code: 'authn.unavailable',
          })
        }
        if (options.statusLags !== true) {
          grant = undefined
        }
        if (options.endStatus === '404') {
          return Promise.reject({ status: 404, code: 'client.http.404' })
        }
        return Promise.resolve(undefined as T)
      }
    }
    if (path === '/api/v1/system/auth/accounts') {
      return Promise.resolve({
        accounts: [PICKER_ACCOUNT],
        next_cursor: '',
      } as T)
    }
    if (path === '/api/v1/system/auth/accounts/acc-1') {
      return Promise.resolve({ account: PICKER_ACCOUNT } as T)
    }
    if (path.startsWith('/api/v1/system/tenants/') && path.endsWith('/impersonations')) {
      recordReads += 1
      recordSignal = request?.signal
      if (options.recordsGate !== undefined) {
        return options.recordsGate.then(() => ({ impersonations: [] }) as T)
      }
      return Promise.resolve({ impersonations: [] } as T)
    }
    if (path === '/api/v1/notifications/messages/unread-count') {
      unreadReads += 1
      unreadTenantIds.push(getCurrentTenant())
      unreadNames.push(getCurrentTenantName())
      return Promise.resolve({ unread: 0 } as T)
    }
    if (path === '/api/v1/notifications/messages') {
      messagesReads += 1
      return Promise.resolve({ messages: [], total: 0 } as T)
    }
    if (path === '/api/v1/notifications/types') {
      return Promise.resolve({ types: [] } as T)
    }
    if (path === '/api/v1/notifications/preferences') {
      return Promise.resolve({ preferences: [] } as T)
    }
    return Promise.reject(
      new Error(`the suite does not answer ${method} ${path}`),
    )
  }
  return {
    fn,
    reads: () => reads,
    rosterReads: () => rosterReads,
    selfReads: () => selfReads,
    statusReads: () => statusReads,
    statusReadsWithGrant: () => statusReadsWithGrant,
    recordReads: () => recordReads,
    recordsAborted: () => recordSignal?.aborted ?? false,
    postReads: () => postReads,
    unreadReads: () => unreadReads,
    unreadTenantIds: () => unreadTenantIds,
    unreadNames: () => unreadNames,
    messagesReads: () => messagesReads,
    deletes: () => deletes,
    tenantReads: () => tenantReads,
  }
}

function streamClient(): {
  readonly client: SpeedClient
  readonly opened: { closed: number }[]
  readonly tenants: (string | null)[]
} {
  const opened: { closed: number }[] = []
  const tenants: (string | null)[] = []
  const request = (() =>
    Promise.reject(new Error('the suite answers through bindRequestFn'))) as RequestFn
  const client = Object.assign(request, {
    openEventStream: () => {
      const record = { closed: 0 }
      opened.push(record)
      tenants.push(getCurrentTenant())
      return {
        close: () => {
          record.closed += 1
        },
      }
    },
  }) as SpeedClient
  return { client, opened, tenants }
}

function banner(): HTMLElement | null {
  return screen.queryByRole('region', {
    name: tAuth('impersonation.regionLabel'),
  })
}

async function openAccountMenu(
  user: ReturnType<typeof userEvent.setup>,
): Promise<HTMLElement> {
  await user.click(screen.getByTestId('user-menu-trigger'))
  return screen.findByRole('menu')
}

async function closeAccountMenu(
  user: ReturnType<typeof userEvent.setup>,
): Promise<void> {
  await user.keyboard('{Escape}')
  await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
}

async function chooseAccountMenuItem(
  user: ReturnType<typeof userEvent.setup>,
  name: string,
): Promise<void> {
  await openAccountMenu(user)
  await user.click(await screen.findByRole('menuitem', { name }))
}

interface OrganizationRowState {
  readonly context: string | null
  readonly switchLabel: string | null
  readonly createOffered: boolean
}

async function organizationRowState(
  user: ReturnType<typeof userEvent.setup>,
): Promise<OrganizationRowState> {
  const menu = await openAccountMenu(user)
  const group = within(menu).queryByRole('group')
  const switchRow = within(menu).queryByRole('menuitem', { expanded: false })
  const state = {
    context: group?.getAttribute('aria-label') ?? null,
    switchLabel: switchRow?.textContent ?? null,
    createOffered:
      within(menu).queryByText(demoEnUS.organization.create) !== null,
  }
  await closeAccountMenu(user)
  return state
}

async function waitForOrganizationRow(
  user: ReturnType<typeof userEvent.setup>,
  expected: Partial<OrganizationRowState>,
): Promise<void> {
  await waitFor(async () => {
    expect(await organizationRowState(user)).toMatchObject(expected)
  })
}

const NO_ORGANIZATION_ROW: OrganizationRowState = {
  context: null,
  switchLabel: null,
  createOffered: false,
}

const TENANT_ID = 'acme'

const PICKER_ACCOUNT = {
  id: 'acc-1',
  kind: 'user',
  status: 'active',
  tenant: '',
  display_name: 'Target One',
  mfa_required: false,
  protected: false,
  password_set: true,
  attributes: {},
  identifiers: [
    {
      id: 'id-target-one',
      kind: 'username',
      value: 'target-one',
      proven: false,
      sign_in: true,
      contact: false,
      default_contact: false,
    },
  ],
  created_at: '2026-10-15T12:00:00Z',
} as const

const START_REASON = 'Support case investigation'

async function pickStartAccount(
  user: ReturnType<typeof userEvent.setup>,
): Promise<void> {
  const picker = screen.getByRole('combobox', {
    name: tAdmin('impersonations.start.accountLabel'),
  })
  await user.click(picker)
  await user.type(picker, PICKER_ACCOUNT.display_name)
  await user.click(
    await screen.findByRole('option', {
      name: `${PICKER_ACCOUNT.display_name} (target-one)`,
    }),
  )
  await user.type(
    screen.getByLabelText(tAdmin('impersonations.start.reasonLabel')),
    START_REASON,
  )
}

function withPhase(
  backend: Backend,
  phase: { current: 'operator' | 'target' },
): RequestFn {
  return <T,>(path: string, options?: RequestOptions): Promise<T> => {
    const answer = backend.fn<T>(path, options)
    if (path === '/api/v1/auth/impersonation') {
      if (options?.method === 'POST') {
        phase.current = 'target'
      } else if (options?.method === 'DELETE') {
        phase.current = 'operator'
      }
    }
    return answer
  }
}

async function startFromAdmin(
  user: ReturnType<typeof userEvent.setup>,
): Promise<HTMLElement> {
  await screen.findByText(tAdmin('impersonations.current.none'))
  await pickStartAccount(user)
  await user.click(
    screen.getByRole('button', { name: tAdmin('impersonations.start.submit') }),
  )
  await waitFor(() => expect(window.location.pathname).toBe('/'))
  return screen.findByRole('region', {
    name: tAuth('impersonation.regionLabel'),
  })
}

async function waitForGrantedTenant(
  notice: HTMLElement,
  tenant: string,
): Promise<void> {
  await within(notice).findByText(tAuth('impersonation.tenant', { tenant }))
}

beforeEach(() => {
  window.localStorage.clear()
  window.sessionStorage.clear()
  window.history.replaceState({}, '', '/')
  setCurrentTenant(TENANT_ID)
  setTenantNames(new Map([[TENANT_ID, TENANT_ID]]))
  clearSelfTenants()
})

afterEach(() => {
  window.sessionStorage.clear()
})

describe('the impersonation shell', () => {
  it('lands a start on the tenant home with the banner, the status read and no admin entry', async () => {
    window.history.replaceState({}, '', '/admin/impersonations?tenant=acme')
    const backend = makeBackend()
    let phase: 'operator' | 'target' = 'operator'
    const request: RequestFn = <T,>(
      path: string,
      requestOptions?: RequestOptions,
    ) => {
      const answer = backend.fn<T>(path, requestOptions)
      if (path === '/api/v1/auth/impersonation' && requestOptions?.method === 'POST') {
        phase = 'target'
      }
      return answer
    }
    bindRequestFn(request)
    const session = scriptedSession(operatorSnapshot(), () =>
      phase === 'target' ? targetSnapshot() : operatorSnapshot(),
    )
    const user = userEvent.setup()

    renderDemoApp({ session })

    await screen.findByText(tAdmin('impersonations.current.none'))
    await pickStartAccount(user)
    await user.click(screen.getByRole('button', { name: tAdmin('impersonations.start.submit') }))

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.home.heading,
      }),
    ).toBeInTheDocument()
    expect(window.location.pathname).toBe('/')

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    expect(notice).toHaveTextContent(
      tAuth('impersonation.actingAs', { subject: 'Target One' }),
    )
    expect(
      within(notice).getByText(
        tAuth('impersonation.tenant', { tenant: 'acme' }),
      ),
    ).toBeInTheDocument()
    await waitFor(() =>
      expect(backend.statusReadsWithGrant()).toBeGreaterThan(0),
    )

    const menu = await openAccountMenu(user)
    expect(
      within(menu)
        .getAllByRole('menuitem')
        .map((item) => item.textContent),
    ).toEqual([
      tAuth('impersonation.end'),
      demoEnUS.userMenu.messages,
      demoEnUS.nav.account,
      demoEnUS.userMenu.signOut,
    ])
    expect(
      within(menu).queryByRole('menuitem', { name: demoEnUS.nav.admin }),
    ).toBeNull()
    await closeAccountMenu(user)
    const nav = await screen.findByRole('navigation', {
      name: tLayout('appShell.navLabel'),
    })
    expect(
      within(nav).queryByRole('link', { name: demoEnUS.nav.admin }),
    ).toBeNull()
  })

  it('keeps the banner across tenant-area pages', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
    })
    bindRequestFn(backend.fn)
    const session = scriptedSession(targetSnapshot(), () => targetSnapshot())
    const user = userEvent.setup()

    renderDemoApp({ session })
    expect(await screen.findByRole('region', { name: tAuth('impersonation.regionLabel') })).toBeInTheDocument()

    await openAccountMenu(user)
    await user.click(
      await screen.findByRole('menuitem', { name: demoEnUS.userMenu.messages }),
    )

    await waitFor(() => expect(window.location.pathname).toBe('/notifications'))
    expect(
      screen.getByRole('region', { name: tAuth('impersonation.regionLabel') }),
    ).toBeInTheDocument()
  })

  it('states the granted organization as the first account menu row while impersonating, with no switch', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
      selfTenants: [{ name: 'acme' }],
    })
    bindRequestFn(backend.fn)

    renderDemoApp({
      session: scriptedSession(targetSnapshot(), () => targetSnapshot()),
    })

    await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await waitFor(() =>
      expect(backend.statusReadsWithGrant()).toBeGreaterThan(0),
    )

    const user = userEvent.setup()
    await waitForOrganizationRow(user, {
      context: 'acme',
      switchLabel: null,
      createOffered: false,
    })
    const menus = screen
      .getAllByRole('button')
      .filter((button) => button.getAttribute('aria-haspopup') === 'menu')
    expect(menus).toHaveLength(2)
    expect(menus).toEqual(
      expect.arrayContaining([
        screen.getByTestId('user-menu-trigger'),
        screen.getByTestId('account-entry-trigger'),
      ]),
    )
    expect(screen.getByTestId('user-menu-trigger')).toHaveAccessibleName(
      accountTriggerName('Target One'),
    )
    expect(screen.getByTestId('account-entry-trigger')).toHaveAccessibleName(
      accountTriggerName('Target One'),
    )
  })

  it('renders no organization row while an impersonation has not settled its granted organization', async () => {
    window.history.replaceState({}, '', '/')
    setCurrentTenant(null)
    const backend = makeBackend({
      statusUnavailable: true,
      selfTenants: [{ name: 'acme' }],
    })
    bindRequestFn(backend.fn)
    const user = userEvent.setup()

    renderDemoApp({
      session: scriptedSession(targetSnapshot(), () => targetSnapshot()),
    })

    await waitFor(() => expect(backend.statusReads()).toBeGreaterThan(0))
    const menu = await openAccountMenu(user)
    expect(getCurrentTenant()).toBeNull()
    expect(within(menu).queryByRole('group')).toBeNull()
    expect(
      within(menu).queryByRole('menuitem', { expanded: false }),
    ).toBeNull()
    expect(
      within(menu).queryByLabelText(demoEnUS.userMenu.organizations),
    ).toBeNull()
    await closeAccountMenu(user)
  })

  it('names the granted organization as the context row when the narrowed roster does not list it', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
      selfTenants: [{ name: 'globex' }],
    })
    bindRequestFn(backend.fn)
    const user = userEvent.setup()

    renderDemoApp({
      session: scriptedSession(targetSnapshot(), () => targetSnapshot()),
    })

    await waitFor(() =>
      expect(backend.statusReadsWithGrant()).toBeGreaterThan(0),
    )
    await waitForOrganizationRow(user, {
      context: 'acme',
      switchLabel: null,
      createOffered: false,
    })
  })

  it('restores the organization submenu once the impersonation ends', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
      selfTenants: [{ name: 'acme' }, { name: 'globex' }],
    })
    bindRequestFn(backend.fn)
    const session = scriptedSession(targetSnapshot(), () => operatorSnapshot())
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await waitForOrganizationRow(user, { context: 'acme', switchLabel: null })
    const rosterBefore = backend.rosterReads()

    await user.click(
      within(notice).getByRole('button', { name: tAuth('impersonation.end') }),
    )

    await waitFor(() => expect(banner()).toBeNull())
    await waitFor(() =>
      expect(backend.rosterReads()).toBeGreaterThan(rosterBefore),
    )
    await waitForOrganizationRow(user, {
      context: null,
      switchLabel: expect.stringContaining('acme') as unknown as string,
    })
    expect(getCurrentTenant()).toBe('acme')
  })

  it('keeps the account menu organization row out while the caller tenant read settles after an impersonation ends', async () => {
    window.history.replaceState({}, '', '/')
    const self = deferred()
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
      selfTenants: [{ name: 'acme' }],
      selfGateAfterEnd: self.promise,
    })
    bindRequestFn(backend.fn)
    const session = roundTripSession(targetSnapshot(), () => operatorSnapshot())
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await waitFor(() =>
      expect(backend.statusReadsWithGrant()).toBeGreaterThan(0),
    )
    await waitForOrganizationRow(user, { context: 'acme' })

    await user.click(
      within(notice).getByRole('button', { name: tAuth('impersonation.end') }),
    )

    await waitFor(() => expect(banner()).toBeNull())
    await waitFor(() => expect(backend.selfReads()).toBe(2))
    expect(await organizationRowState(user)).toEqual(NO_ORGANIZATION_ROW)

    await act(async () => {
      self.resolve()
    })
    await waitForOrganizationRow(user, { context: 'acme' })
    expect(getCurrentTenant()).toBe('acme')
  })

  it('keeps the account menu organization row out until the caller tenant read settles after an impersonation ends', async () => {
    window.history.replaceState({}, '', '/')
    const roster = deferred()
    const self = deferred()
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
      selfTenants: [{ name: 'acme' }],
      rosterGate: roster.promise,
      selfGateAfterEnd: self.promise,
    })
    bindRequestFn(backend.fn)
    const session = roundTripSession(targetSnapshot(), () => operatorSnapshot())
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await waitFor(() =>
      expect(backend.statusReadsWithGrant()).toBeGreaterThan(0),
    )
    await waitFor(() => expect(backend.selfReads()).toBe(1))

    await user.click(
      within(notice).getByRole('button', { name: tAuth('impersonation.end') }),
    )

    await waitFor(() => expect(banner()).toBeNull())
    await waitFor(() => expect(backend.rosterReads()).toBe(1))
    await waitFor(() => expect(backend.selfReads()).toBe(2))

    await act(async () => {
      roster.resolve()
    })
    expect(await organizationRowState(user)).toEqual(NO_ORGANIZATION_ROW)

    await act(async () => {
      self.resolve()
    })
    await waitForOrganizationRow(user, { context: 'acme' })
    expect(getCurrentTenant()).toBe('acme')
  })

  it('keeps the no-current-tenant state for a viewer whose caller tenant list settles empty', async () => {
    window.history.replaceState({}, '', '/')
    setCurrentTenant(null)
    const backend = makeBackend()
    bindRequestFn(backend.fn)

    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    await waitFor(() => expect(backend.selfReads()).toBeGreaterThan(0))
    expect(backend.rosterReads()).toBe(0)
    await waitForOrganizationRow(userEvent.setup(), {
      context: null,
      switchLabel: demoEnUS.userMenu.organizations,
    })
  })

  it('shows a member who is not impersonating the current organization with no banner', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      selfTenants: [{ name: 'acme' }],
    })
    bindRequestFn(backend.fn)

    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    await waitFor(() => expect(backend.selfReads()).toBeGreaterThan(0))
    await waitForOrganizationRow(userEvent.setup(), { context: 'acme' })
    expect(banner()).toBeNull()
    expect(backend.statusReads()).toBe(0)
    expect(backend.rosterReads()).toBe(0)
  })

  it('ends from the banner, re-reads the identity and re-registers the stream', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
      selfTenants: [{ name: 'acme' }],
    })
    bindRequestFn(backend.fn)
    const { client, opened } = streamClient()
    const session = scriptedSession(targetSnapshot(), () => operatorSnapshot())
    const user = userEvent.setup()

    renderDemoApp({ session, api: client })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await waitFor(() => expect(opened.length).toBeGreaterThan(0))
    const openedBefore = opened.length
    const liveBefore = opened[openedBefore - 1]
    const rosterBefore = backend.rosterReads()

    await user.click(
      within(notice).getByRole('button', { name: tAuth('impersonation.end') }),
    )

    await waitFor(() => expect(banner()).toBeNull())
    await waitFor(() => expect(endedNotice()).not.toBeNull())
    expect(endedNotice()).toHaveTextContent(endedSentence('ended'))
    await waitFor(() =>
      expect(announcementRegion()).toHaveTextContent(endedSentence('ended')),
    )
    expect(endedNotice()).toHaveFocus()
    const header = screen.getAllByRole('banner')[0]
    if (header === undefined) {
      throw new Error('expected the shell banner landmark')
    }
    expect(
      header.compareDocumentPosition(endedNotice()!) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    expect(endedNotice()?.closest('main')).toBeNull()

    await waitFor(() =>
      expect(screen.getByTestId('user-menu-trigger')).toHaveAccessibleName(
        accountTriggerName('Staff One'),
      ),
    )
    expect(screen.getByTestId('account-entry-trigger')).toHaveAccessibleName(
      accountTriggerName('Staff One'),
    )
    await waitFor(() => expect(backend.rosterReads()).toBeGreaterThan(rosterBefore))

    expect(window.location.pathname).toBe('/')
    expect(window.sessionStorage.getItem(ORIGIN_KEY)).toBeNull()

    await waitFor(() => expect(opened.length).toBeGreaterThan(openedBefore))
    expect(liveBefore?.closed).toBe(1)

    await user.click(
      screen.getByRole('button', {
        name: tAuth('impersonation.endedNotice.dismiss'),
      }),
    )
    expect(endedNotice()).toBeNull()
  })

  it('shows the banner for a new impersonation after an end settles normally', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
    })
    const second = grantFixture(new Date(Date.now() + 3_600_000).toISOString())
    let phase: 'first' | 'second' = 'first'
    const request: RequestFn = <T,>(
      path: string,
      options?: RequestOptions,
    ) => {
      if (
        phase === 'second' &&
        path === '/api/v1/auth/impersonation' &&
        (options?.method ?? 'GET') === 'GET'
      ) {
        return Promise.resolve({ grant: second } as T)
      }
      const answer = backend.fn<T>(path, options)
      if (path === '/api/v1/auth/impersonation' && options?.method === 'DELETE') {
        phase = 'second'
      }
      return answer
    }
    bindRequestFn(request)
    const session = scriptedSession(targetSnapshot(), () => operatorSnapshot())
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await user.click(
      within(notice).getByRole('button', { name: tAuth('impersonation.end') }),
    )
    await waitFor(() => expect(banner()).toBeNull())
    await waitFor(() => expect(endedNotice()).not.toBeNull())
    expect(endedNotice()).toHaveTextContent(endedSentence('ended'))
    await waitFor(() =>
      expect(screen.getByTestId('user-menu-trigger')).toHaveAccessibleName(
        accountTriggerName('Staff One'),
      ),
    )

    act(() => {
      session.set(targetSnapshot())
    })
    const again = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    expect(again).toHaveTextContent(
      tAuth('impersonation.actingAs', { subject: 'Target One' }),
    )
    await waitFor(() => expect(endedNotice()).toBeNull())
    await waitFor(() =>
      expect(announcementRegion()).toHaveTextContent(
        tAuth('impersonation.actingAs', { subject: 'Target One' }),
      ),
    )
    expect(announcementRegion()).not.toHaveTextContent(endedSentence('ended'))
  })

  it('shows the banner for a new impersonation after a snapshot flip races the end write', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
    })
    const gate = deferred()
    let deletes = 0
    let phase: 'first' | 'second' = 'first'
    const second = grantFixture(new Date(Date.now() + 3_600_000).toISOString())
    const request: RequestFn = <T,>(
      path: string,
      options?: RequestOptions,
    ) => {
      if (
        phase === 'second' &&
        path === '/api/v1/auth/impersonation' &&
        (options?.method ?? 'GET') === 'GET'
      ) {
        return Promise.resolve({ grant: second } as T)
      }
      if (path === '/api/v1/auth/impersonation' && options?.method === 'DELETE') {
        deletes += 1
        return gate.promise.then(() => backend.fn<T>(path, options))
      }
      return backend.fn<T>(path, options)
    }
    bindRequestFn(request)
    let restores = 0
    const session = scriptedSession(targetSnapshot(), () => {
      restores += 1
      return operatorSnapshot()
    })
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await user.click(
      within(notice).getByRole('button', { name: tAuth('impersonation.end') }),
    )
    await waitFor(() => expect(deletes).toBe(1))

    act(() => {
      session.set(operatorSnapshot())
    })
    await waitFor(() => expect(banner()).toBeNull())

    await act(async () => {
      gate.resolve()
      await Promise.resolve()
    })
    await waitFor(() => expect(restores).toBeGreaterThan(0))

    phase = 'second'
    act(() => {
      session.set(targetSnapshot())
    })
    const again = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    expect(again).toHaveTextContent(
      tAuth('impersonation.actingAs', { subject: 'Target One' }),
    )
  })

  it('shows no finished impersonation while the admin page\'s status read is pending', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
    })
    const statusGate = deferred()
    let holdStatus = false
    const request: RequestFn = <T,>(
      path: string,
      options?: RequestOptions,
    ) => {
      if (path === '/api/v1/authz/me/permissions') {
        return Promise.resolve({
          platform: ['tenant.read', 'authn.impersonation.read'],
          tenant: [],
        } as T)
      }
      if (
        holdStatus &&
        path === '/api/v1/auth/impersonation' &&
        (options?.method ?? 'GET') === 'GET'
      ) {
        return statusGate.promise.then(() => backend.fn<T>(path, options))
      }
      return backend.fn<T>(path, options)
    }
    bindRequestFn(request)
    const session = scriptedSession(targetSnapshot(), () => operatorSnapshot())
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await user.click(
      within(notice).getByRole('button', { name: tAuth('impersonation.end') }),
    )
    await waitFor(() => expect(banner()).toBeNull())
    await waitFor(() =>
      expect(screen.getByTestId('user-menu-trigger')).toHaveAccessibleName(
        accountTriggerName('Staff One'),
      ),
    )

    holdStatus = true
    act(() => {
      window.history.pushState({}, '', '/admin/impersonations?tenant=acme')
      window.dispatchEvent(new PopStateEvent('popstate'))
    })

    expect(
      await screen.findByText(tAdmin('impersonations.current.title')),
    ).toBeInTheDocument()
    expect(
      screen.getByText(tAdmin('impersonations.current.loading')),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(tAdmin('impersonations.current.target'), {
        exact: false,
      }),
    ).toBeNull()
    expect(
      screen.queryByRole('button', {
        name: tAdmin('impersonations.current.end'),
      }),
    ).toBeNull()
  })

  it('shows the banner after a full reload while impersonating', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
    })
    bindRequestFn(backend.fn)

    renderDemoApp({ session: scriptedSession(targetSnapshot(), () => targetSnapshot()) })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    expect(notice).toHaveTextContent(
      tAuth('impersonation.actingAs', { subject: 'Target One' }),
    )
    expect(
      await within(notice).findByText(
        tAuth('impersonation.tenant', { tenant: 'acme' }),
      ),
    ).toBeInTheDocument()
    expect(backend.rosterReads()).toBe(0)
    expect(backend.statusReads()).toBeGreaterThan(0)
  })

  it('keeps the grant tenant named on a full page load while impersonating', async () => {
    window.history.replaceState({}, '', '/')
    setCurrentTenant(null)
    setTenantNames(new Map())
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
      selfTenants: [{ name: 'acme' }],
    })
    bindRequestFn(backend.fn)

    renderDemoApp({
      session: scriptedSession(targetSnapshot(), () => targetSnapshot()),
    })

    await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })

    await waitFor(() => expect(backend.selfReads()).toBeGreaterThan(0))

    await waitFor(() => expect(backend.unreadReads()).toBeGreaterThan(0))
    expect(backend.unreadTenantIds().every((id) => id === 'acme')).toBe(true)
    expect(backend.unreadNames().every((name) => name === 'acme')).toBe(true)
  })

  it('issues no status read and shows no banner for a visitor who is not impersonating', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend()
    bindRequestFn(backend.fn)

    renderDemoApp({ session: scriptedSession(operatorSnapshot(), () => operatorSnapshot()) })

    await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.home.heading,
    })
    await waitFor(() => expect(backend.rosterReads()).toBeGreaterThan(0))

    expect(banner()).toBeNull()
    expect(backend.statusReads()).toBe(0)
  })

  it('runs the ended path exactly once when the status read answers without a grant', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend()
    bindRequestFn(backend.fn)
    let restores = 0
    const session = scriptedSession(targetSnapshot(), () => {
      restores += 1
      return operatorSnapshot()
    })

    renderDemoApp({ session })

    await waitFor(() => expect(banner()).toBeNull())
    await waitFor(() =>
      expect(screen.getByTestId('user-menu-trigger')).toHaveAccessibleName(
        accountTriggerName('Staff One'),
      ),
    )
    expect(restores).toBe(1)
    expect(window.location.pathname).toBe('/')
  })

  it('does not end the impersonation when the status read answers 503', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({ statusUnavailable: true })
    bindRequestFn(backend.fn)
    let restores = 0
    const session = scriptedSession(targetSnapshot(), () => {
      restores += 1
      return targetSnapshot()
    })

    const { queryClient } = renderDemoApp({ session })

    await waitFor(() =>
      expect(
        queryClient.getQueryState(getAuthnImpersonationStatusQueryKey())
          ?.status,
      ).toBe('error'),
    )
    expect(restores).toBe(0)
    expect(banner()).not.toBeNull()
  })

  it('expires: the identity change runs at the recorded time and the banner goes within the check-ttl bound', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      window.history.replaceState({}, '', '/')
      const endsAt = new Date(Date.now() + 30_000).toISOString()
      const backend = makeBackend({ grant: grantFixture(endsAt) })
      bindRequestFn(backend.fn)
      const { client, opened } = streamClient()
      let restores = 0
      const session = scriptedSession(targetSnapshot(), () => {
        restores += 1
        return restores === 1 ? targetSnapshot() : operatorSnapshot()
      })

      renderDemoApp({ session, api: client })
      expect(
        await screen.findByRole('region', {
          name: tAuth('impersonation.regionLabel'),
        }),
      ).toBeInTheDocument()
      await act(async () => {
        await Promise.resolve()
      })
      await act(async () => {
        await vi.advanceTimersByTimeAsync(31_000)
      })
      expect(restores).toBe(1)
      expect(banner()).not.toBeNull()

      await act(async () => {
        await vi.advanceTimersByTimeAsync(6_000)
      })
      await waitFor(() => expect(banner()).toBeNull())
      expect(restores).toBe(3)

      expect(opened.length).toBeGreaterThanOrEqual(3)
      expect(opened[0]?.closed).toBe(1)
      expect(opened[1]?.closed).toBe(1)
    } finally {
      await restoreRealTimers()
    }
  })

  it('treats a bare 404 from the end request as a settled end', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
      endStatus: '404',
    })
    bindRequestFn(backend.fn)
    const session = scriptedSession(targetSnapshot(), () => operatorSnapshot())
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await user.click(
      within(notice).getByRole('button', { name: tAuth('impersonation.end') }),
    )

    await waitFor(() => expect(banner()).toBeNull())
    await waitFor(() => expect(endedNotice()).not.toBeNull())
    expect(endedNotice()).toHaveTextContent(endedSentence('ended'))
    expect(backend.deletes()).toBe(1)
    await waitFor(() =>
      expect(screen.getByTestId('user-menu-trigger')).toHaveAccessibleName(
        accountTriggerName('Staff One'),
      ),
    )
  })

  it('withholds the banner as soon as the end settles, before the session re-read', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
      statusLags: true,
    })
    bindRequestFn(backend.fn)
    const gated = gatedSession(targetSnapshot(), () => operatorSnapshot())
    const user = userEvent.setup()

    renderDemoApp({ session: gated.session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await user.click(
      within(notice).getByRole('button', { name: tAuth('impersonation.end') }),
    )

    await waitFor(() => expect(gated.pendingRestores()).toBe(1))
    await waitFor(() => expect(banner()).toBeNull())
    await waitFor(() =>
      expect(announcementRegion()).toHaveTextContent(endedSentence('ended')),
    )
    expect(endedNotice()).toBeNull()
    expect(
      screen.queryByRole('button', { name: tAuth('impersonation.end') }),
    ).toBeNull()

    await gated.releaseRestore()
    await waitFor(() => expect(gated.pendingRestores()).toBe(0))
    expect(banner()).toBeNull()
    await waitFor(() => expect(endedNotice()).not.toBeNull())
    expect(endedNotice()).toHaveTextContent(endedSentence('ended'))
    await waitFor(() =>
      expect(announcementRegion()).toHaveTextContent(endedSentence('ended')),
    )
  })

  it('returns the banner to the snapshot once the bounded re-read spends its check-ttl bound', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      window.history.replaceState({}, '', '/')
      const backend = makeBackend({
        grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
        endStatus: '404',
        statusLags: true,
      })
      bindRequestFn(backend.fn)
      const session = scriptedSession(targetSnapshot(), () => targetSnapshot())
      const user = userEvent.setup({
        advanceTimers: vi.advanceTimersByTimeAsync,
      })

      renderDemoApp({ session })
      const notice = await screen.findByRole('region', {
        name: tAuth('impersonation.regionLabel'),
      })
      await user.click(
        within(notice).getByRole('button', {
          name: tAuth('impersonation.end'),
        }),
      )
      await act(async () => {
        await vi.advanceTimersByTimeAsync(0)
      })
      expect(banner()).toBeNull()
      expect(backend.deletes()).toBe(1)

      await act(async () => {
        await vi.advanceTimersByTimeAsync(55_000)
      })
      expect(banner()).toBeNull()

      await act(async () => {
        await vi.advanceTimersByTimeAsync(10_000)
      })
      const restored = banner()
      expect(restored).not.toBeNull()

      await user.click(
        within(restored!).getByRole('button', {
          name: tAuth('impersonation.end'),
        }),
      )
      await act(async () => {
        await vi.advanceTimersByTimeAsync(0)
      })
      expect(banner()).toBeNull()
      expect(backend.deletes()).toBe(2)
    } finally {
      await restoreRealTimers()
    }
  })

  it('keeps the banner withdrawn when the re-read settles within the bound', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      window.history.replaceState({}, '', '/')
      const backend = makeBackend({
        grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
        statusLags: true,
      })
      bindRequestFn(backend.fn)
      let restores = 0
      const session = scriptedSession(targetSnapshot(), () => {
        restores += 1
        return restores === 1 ? targetSnapshot() : operatorSnapshot()
      })
      const user = userEvent.setup({
        advanceTimers: vi.advanceTimersByTimeAsync,
      })

      renderDemoApp({ session })
      const notice = await screen.findByRole('region', {
        name: tAuth('impersonation.regionLabel'),
      })
      await user.click(
        within(notice).getByRole('button', {
          name: tAuth('impersonation.end'),
        }),
      )
      await act(async () => {
        await vi.advanceTimersByTimeAsync(0)
      })
      expect(banner()).toBeNull()

      await act(async () => {
        await vi.advanceTimersByTimeAsync(6_000)
        await Promise.resolve()
      })
      expect(banner()).toBeNull()
      const settledRestores = restores
      await act(async () => {
        await vi.advanceTimersByTimeAsync(70_000)
      })
      expect(banner()).toBeNull()
      expect(restores).toBe(settledRestores)
      expect(endedNotice()).toHaveTextContent(endedSentence('ended'))
    } finally {
      await restoreRealTimers()
    }
  })

  it('cancels the read in flight and holds new reads until a delayed start settles', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      window.history.replaceState({}, '', '/admin/impersonations?tenant=acme')
      const post = deferred()
      const records = deferred()
      const backend = makeBackend({
        postGate: post.promise,
        recordsGate: records.promise,
      })
      let phase: 'operator' | 'target' = 'operator'
      const request: RequestFn = <T,>(
        path: string,
        requestOptions?: RequestOptions,
      ) => {
        const answer = backend.fn<T>(path, requestOptions)
        if (path === '/api/v1/auth/impersonation' && requestOptions?.method === 'POST') {
          phase = 'target'
        }
        return answer
      }
      bindRequestFn(request)
      const gated = gatedSession(operatorSnapshot(), () =>
        phase === 'target' ? targetSnapshot() : operatorSnapshot(),
      )
      const user = userEvent.setup({
        advanceTimers: vi.advanceTimersByTimeAsync,
      })

      const renderResult = renderDemoApp({ session: gated.session })

      await screen.findByText(tAdmin('impersonations.current.none'))
      await waitFor(() => expect(backend.recordReads()).toBe(1))
      await pickStartAccount(user)

      await user.click(screen.getByRole('button', { name: tAdmin('impersonations.start.submit') }))
      await waitFor(() => expect(backend.postReads()).toBe(1))
      await waitFor(() => expect(backend.recordsAborted()).toBe(true))
      expect(onlineManager.isOnline()).toBe(false)

      const readsWhileHeld = backend.reads()
      await act(async () => {
        post.resolve()
      })
      await waitFor(() => expect(gated.pendingRestores()).toBe(1))
      await waitFor(() =>
        expect(
          renderResult.queryClient.getQueryState(
            getAuthnImpersonationStatusQueryKey(),
          )?.fetchStatus,
        ).toBe('paused'),
      )
      await act(async () => {
        await vi.advanceTimersByTimeAsync(2_000)
      })
      expect(backend.reads()).toBe(readsWhileHeld)

      await gated.releaseRestore()
      await waitFor(() => expect(window.location.pathname).toBe('/'))
      expect(onlineManager.isOnline()).toBe(true)
      await waitFor(() => expect(backend.unreadReads()).toBeGreaterThan(0))
    } finally {
      await restoreRealTimers()
    }
  })

  it('releases the hold when the start is refused: no identity change follows', async () => {
    window.history.replaceState({}, '', '/admin/impersonations?tenant=acme')
    const backend = makeBackend({ startRefused: true })
    bindRequestFn(backend.fn)
    const user = userEvent.setup()
    const transitions = transitionTrackingSession(operatorSnapshot())

    renderDemoApp({ session: transitions.session })

    await screen.findByText(tAdmin('impersonations.current.none'))
    await pickStartAccount(user)
    await user.click(screen.getByRole('button', { name: tAdmin('impersonations.start.submit') }))
    await waitFor(() => expect(backend.postReads()).toBe(1))

    await waitFor(() => expect(onlineManager.isOnline()).toBe(true))
    expect(transitions.opens()).toBe(1)
    expect(transitions.releases()).toBe(1)
    const readsBefore = backend.reads()
    await user.click(screen.getByRole('button', { name: tAdmin('common.refresh') }))
    await waitFor(() => expect(backend.reads()).toBeGreaterThan(readsBefore))
    expect(transitions.opens()).toBe(1)
    expect(transitions.releases()).toBe(1)
  })

  it('holds no reads while an end settles: the hold belongs to the start path', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
    })
    bindRequestFn(backend.fn)
    const gated = gatedSession(targetSnapshot(), () => operatorSnapshot())
    const user = userEvent.setup()

    renderDemoApp({ session: gated.session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await user.click(
      within(notice).getByRole('button', { name: tAuth('impersonation.end') }),
    )

    await waitFor(() => expect(gated.pendingRestores()).toBe(1))
    expect(onlineManager.isOnline()).toBe(true)

    await gated.releaseRestore()
    await waitFor(() => expect(banner()).toBeNull())
  })

  it('leaves ordinary navigation unaffected: the destination read is issued at once', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend()
    bindRequestFn(backend.fn)
    const user = userEvent.setup()

    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    await waitFor(() => expect(backend.selfReads()).toBeGreaterThan(0))

    await chooseAccountMenuItem(user, demoEnUS.userMenu.messages)

    await waitFor(() => expect(window.location.pathname).toBe('/notifications'))
    await waitFor(() => expect(backend.messagesReads()).toBeGreaterThan(0))
    expect(onlineManager.isOnline()).toBe(true)
  })

  it('runs the ended path once per impersonation interval and bounds its re-read', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      window.history.replaceState({}, '', '/')
      const backend = makeBackend({ statusReadLimit: 40 })
      bindRequestFn(backend.fn)
      let restores = 0
      const session = scriptedSession(targetSnapshot(), () => {
        restores += 1
        return targetSnapshot()
      })

      renderDemoApp({ session })
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1_000)
      })

      expect(backend.statusReads()).toBe(1)
      expect(restores).toBe(1)
      expect(banner()).not.toBeNull()

      await act(async () => {
        await vi.advanceTimersByTimeAsync(60_000)
      })
      expect(restores).toBeGreaterThan(1)
      expect(restores).toBeLessThanOrEqual(13)
      expect(backend.statusReads()).toBe(1)

      const settled = restores
      await act(async () => {
        await vi.advanceTimersByTimeAsync(120_000)
      })
      expect(restores).toBe(settled)
      expect(backend.statusReads()).toBe(1)
      const notice = banner()
      expect(notice).not.toBeNull()
      expect(
        within(notice!).getByRole('button', {
          name: tAuth('impersonation.end'),
        }),
      ).toBeInTheDocument()
    } finally {
      await restoreRealTimers()
    }
  })

  it('stops the expiry re-read at the check-ttl upper bound', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      window.history.replaceState({}, '', '/')
      const endsAt = new Date(Date.now() + 30_000).toISOString()
      const backend = makeBackend({ grant: grantFixture(endsAt) })
      bindRequestFn(backend.fn)
      let restores = 0
      const session = scriptedSession(targetSnapshot(), () => {
        restores += 1
        return targetSnapshot()
      })

      renderDemoApp({ session })
      await screen.findByRole('region', {
        name: tAuth('impersonation.regionLabel'),
      })
      await waitFor(() =>
        expect(backend.statusReadsWithGrant()).toBeGreaterThan(0),
      )
      await act(async () => {
        await Promise.resolve()
      })
      await act(async () => {
        await vi.advanceTimersByTimeAsync(31_000)
      })
      expect(restores).toBe(1)

      await act(async () => {
        await vi.advanceTimersByTimeAsync(70_000)
      })
      expect(restores).toBeGreaterThan(1)
      expect(restores).toBeLessThanOrEqual(14)

      const settled = restores
      await act(async () => {
        await vi.advanceTimersByTimeAsync(120_000)
      })
      expect(restores).toBe(settled)
      const notice = banner()
      expect(notice).not.toBeNull()
      expect(
        within(notice!).getByRole('button', {
          name: tAuth('impersonation.end'),
        }),
      ).toBeInTheDocument()
    } finally {
      await restoreRealTimers()
    }
  })

  it('bounds the re-read when expiry answers without a grant while the session read still impersonates', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      window.history.replaceState({}, '', '/')
      const endsAt = new Date(Date.now() + 30_000).toISOString()
      const backend = makeBackend({
        grant: grantFixture(endsAt),
        statusWithoutGrantAfterExpiry: true,
        statusReadLimit: 40,
      })
      bindRequestFn(backend.fn)
      let restores = 0
      const session = scriptedSession(targetSnapshot(), () => {
        restores += 1
        return targetSnapshot()
      })

      renderDemoApp({ session })
      await screen.findByRole('region', {
        name: tAuth('impersonation.regionLabel'),
      })
      await waitFor(() =>
        expect(backend.statusReadsWithGrant()).toBeGreaterThan(0),
      )
      await act(async () => {
        await Promise.resolve()
      })
      await act(async () => {
        await vi.advanceTimersByTimeAsync(31_000)
      })
      expect(restores).toBe(1)
      expect(backend.statusReads()).toBe(1)

      await act(async () => {
        window.dispatchEvent(new Event('visibilitychange'))
        await Promise.resolve()
      })
      await act(async () => {
        await vi.advanceTimersByTimeAsync(70_000)
      })

      expect(restores).toBeGreaterThanOrEqual(2)
      expect(restores).toBeLessThanOrEqual(30)
      expect(backend.statusReads()).toBeLessThanOrEqual(3)

      const settled = restores
      await act(async () => {
        await vi.advanceTimersByTimeAsync(120_000)
      })
      expect(restores).toBe(settled)
      expect(banner()).not.toBeNull()
    } finally {
      await restoreRealTimers()
    }
  })

  it('does not restart the expiry path when the route changes', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      window.history.replaceState({}, '', '/')
      const endsAt = new Date(Date.now() - 70_000).toISOString()
      const backend = makeBackend({ grant: grantFixture(endsAt) })
      bindRequestFn(backend.fn)
      let restores = 0
      const session = scriptedSession(targetSnapshot(), () => {
        restores += 1
        return targetSnapshot()
      })
      const user = userEvent.setup({
        advanceTimers: vi.advanceTimersByTimeAsync,
      })

      renderDemoApp({ session })
      await screen.findByRole('region', {
        name: tAuth('impersonation.regionLabel'),
      })
      await waitFor(() =>
        expect(backend.statusReadsWithGrant()).toBeGreaterThan(0),
      )
      await act(async () => {
        await vi.advanceTimersByTimeAsync(0)
      })
      expect(restores).toBe(1)
      const statusReads = backend.statusReads()

      await chooseAccountMenuItem(user, demoEnUS.userMenu.messages)
      await waitFor(() =>
        expect(window.location.pathname).toBe('/notifications'),
      )
      await act(async () => {
        await vi.advanceTimersByTimeAsync(0)
      })

      expect(restores).toBe(1)
      expect(backend.statusReads()).toBe(statusReads)
    } finally {
      await restoreRealTimers()
    }
  })

  it('keeps an impersonating identity out of the admin even with a non-empty platform set', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const backend = makeBackend()
    bindRequestFn(backend.fn)
    const impersonated = {
      ...authenticatedSnapshot({ system: ['tenant.read'] }),
      impersonating: true,
    }
    renderDemoApp({
      session: scriptedSession(impersonated, () => impersonated),
    })

    await waitFor(() => expect(window.location.pathname).toBe('/'))
    expect(
      screen.queryByRole('navigation', { name: tAdmin('shell.navLabel') }),
    ).toBeNull()
    expect(screen.queryByText(demoEnUS.admin.accessFailed)).toBeNull()
  })

  it('sends an impersonating identity with an empty platform set to the tenant home', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const backend = makeBackend()
    bindRequestFn(backend.fn)
    const impersonated = {
      ...authenticatedSnapshot({ system: [] }),
      impersonating: true,
    }
    renderDemoApp({
      session: scriptedSession(impersonated, () => impersonated),
    })

    await waitFor(() => expect(window.location.pathname).toBe('/'))
  })

  it('settles the admin tenant from the caller list when the roster is refused', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    setCurrentTenant(null)
    setTenantNames(new Map())
    const request: RequestFn = <T,>(
      path: string,
    ) => {
      if (path === '/api/v1/system/tenants') {
        return Promise.reject(new Error('the roster is refused to an impersonation')) as Promise<T>
      }
      if (path === '/api/v1/auth/me/tenants') {
        return Promise.resolve({
          tenants: [{ name: 'acme', kind: 'business' }],
        } as T)
      }
      if (path === '/api/v1/authz/me/permissions') {
        return Promise.resolve({ platform: [], tenant: [] } as T)
      }
      return Promise.reject(new Error(`unexpected request: ${path}`))
    }
    bindRequestFn(request)
    const impersonated = {
      ...authenticatedSnapshot({ system: null }),
      impersonating: true,
    }
    const base = createTestSession(impersonated)
    const session = {
      ...base,
      setPermissionSet: (domain: AuthDomain, perms: readonly string[] | null) => {
        const current = base.getSnapshot()
        base.set({
          ...current,
          permissionSets: {
            tenant:
              domain === 'tenant' ? perms : current.permissionSets.tenant,
            system:
              domain === 'system' ? perms : current.permissionSets.system,
          },
        })
      },
    }

    renderDemoApp({
      session,
      wrap: (app) => (
        <PlatformPermissions session={session}>{app}</PlatformPermissions>
      ),
    })

    await waitFor(() => expect(window.location.pathname).toBe('/'))
    expect(
      screen.queryByRole('progressbar', {
        name: demoEnUS.admin.accessPending,
      }),
    ).toBeNull()
  })

  it('resets the platform set to unknown immediately before re-reading it after an impersonation ends', async () => {
    window.history.replaceState({}, '', '/')
    setCurrentTenant(null)
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
      selfTenants: [{ name: 'system', kind: 'business' }],
    })
    let impersonating = true
    const request: RequestFn = <T,>(
      path: string,
      options?: RequestOptions,
    ) => {
      if (path === '/api/v1/authz/me/permissions') {
        return impersonating
          ? Promise.reject({ status: 403, code: 'rbac.permission_denied' })
          : Promise.resolve({
              platform: ['tenant.read'],
              tenant: [],
            } as T)
      }
      const answer = backend.fn<T>(path, options)
      if (path === '/api/v1/auth/impersonation' && options?.method === 'DELETE') {
        impersonating = false
      }
      return answer
    }
    bindRequestFn(request)
    const target: AuthSnapshot = {
      ...targetSnapshot(),
      permissionSets: { tenant: null, system: [] },
    }
    const operator: AuthSnapshot = {
      ...operatorSnapshot(),
      permissionSets: { tenant: null, system: null },
    }
    const base = roundTripSession(target, () => operator)
    const attached: (readonly string[] | null)[] = []
    const session = {
      ...base,
      setPermissionSet: (domain: AuthDomain, perms: readonly string[] | null) => {
        if (domain === 'system') {
          attached.push(perms)
        }
        base.setPermissionSet(domain, perms)
      },
    }
    const user = userEvent.setup()

    renderDemoApp({
      session,
      wrap: (app) => (
        <PlatformPermissions session={session}>{app}</PlatformPermissions>
      ),
    })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await waitFor(() => expect(attached).toEqual([null]))
    const menu = await openAccountMenu(user)
    expect(
      within(menu).queryByRole('menuitem', { name: demoEnUS.nav.admin }),
    ).toBeNull()
    await closeAccountMenu(user)

    await user.click(
      within(notice).getByRole('button', { name: tAuth('impersonation.end') }),
    )
    await waitFor(() => expect(banner()).toBeNull())
    await waitFor(() =>
      expect(session.getSnapshot().permissionSets.system).toEqual([
        'tenant.read',
      ]),
    )

    expect(attached).toEqual([null, null, null, ['tenant.read']])
    await openAccountMenu(user)
    expect(
      await screen.findByRole('menuitem', { name: demoEnUS.nav.admin }),
    ).toBeInTheDocument()
    await closeAccountMenu(user)
  })

  it('keeps the settled permission set when the start\'s session re-read hangs', async () => {
    window.history.replaceState({}, '', '/admin/impersonations?tenant=acme')
    const backend = makeBackend()
    const request: RequestFn = <T,>(
      path: string,
      options?: RequestOptions,
    ) => {
      if (path === '/api/v1/authz/me/permissions') {
        return Promise.resolve({
          platform: ['tenant.read', 'authn.impersonation.read'],
          tenant: [],
        } as T)
      }
      return backend.fn<T>(path, options)
    }
    bindRequestFn(request)
    const gated = gatedSession(operatorSnapshot(), () => targetSnapshot())
    const base = gated.session
    const session = {
      ...base,
      setPermissionSet: (domain: AuthDomain, perms: readonly string[] | null) => {
        const current = base.getSnapshot()
        base.set({
          ...current,
          permissionSets: {
            tenant:
              domain === 'tenant' ? perms : current.permissionSets.tenant,
            system:
              domain === 'system' ? perms : current.permissionSets.system,
          },
        })
      },
    }
    const user = userEvent.setup()

    renderDemoApp({
      session,
      wrap: (app) => (
        <PlatformPermissions session={session}>{app}</PlatformPermissions>
      ),
    })

    await screen.findByText(tAdmin('impersonations.current.none'))
    await pickStartAccount(user)
    await user.click(screen.getByRole('button', { name: tAdmin('impersonations.start.submit') }))

    await waitFor(() => expect(gated.pendingRestores()).toBe(1))
    expect(window.location.pathname).toBe('/admin/impersonations')
    expect(
      screen.queryByRole('progressbar', {
        name: demoEnUS.admin.accessPending,
      }),
    ).toBeNull()
    expect(
      screen.getByText(tAdmin('impersonations.current.title')),
    ).toBeInTheDocument()

    await gated.releaseRestore()
    await waitFor(() => expect(window.location.pathname).toBe('/'))
  })

  it('keeps the settled permission set when the start\'s session re-read is refused', async () => {
    window.history.replaceState({}, '', '/admin/impersonations?tenant=acme')
    const backend = makeBackend()
    const request: RequestFn = <T,>(
      path: string,
      options?: RequestOptions,
    ) => {
      if (path === '/api/v1/authz/me/permissions') {
        return Promise.resolve({
          platform: ['tenant.read', 'authn.impersonation.read'],
          tenant: [],
        } as T)
      }
      return backend.fn<T>(path, options)
    }
    bindRequestFn(request)
    const base = createTestSession(operatorSnapshot())
    const restoreOutcomes: ('settled' | 'rejected')[] = []
    const session = {
      ...restoreOutcomeSession(base, restoreOutcomes),
      setPermissionSet: (domain: AuthDomain, perms: readonly string[] | null) => {
        const current = base.getSnapshot()
        base.set({
          ...current,
          permissionSets: {
            tenant:
              domain === 'tenant' ? perms : current.permissionSets.tenant,
            system:
              domain === 'system' ? perms : current.permissionSets.system,
          },
        })
      },
    }
    const user = userEvent.setup()

    renderDemoApp({
      session,
      wrap: (app) => (
        <PlatformPermissions session={session}>{app}</PlatformPermissions>
      ),
    })

    await screen.findByText(tAdmin('impersonations.current.none'))
    await pickStartAccount(user)
    await user.click(screen.getByRole('button', { name: tAdmin('impersonations.start.submit') }))
    await waitFor(() => expect(backend.postReads()).toBe(1))

    await waitFor(() => expect(restoreOutcomes).toEqual(['rejected']))
    expect(window.location.pathname).toBe('/admin/impersonations')
    expect(
      screen.queryByRole('progressbar', {
        name: demoEnUS.admin.accessPending,
      }),
    ).toBeNull()
    expect(session.getSnapshot().permissionSets.system).toEqual([
      'tenant.read',
      'authn.impersonation.read',
    ])
  })

  it('keeps the settled permission set when an end changes no identity', async () => {
    window.history.replaceState({}, '', '/admin/impersonations?tenant=acme')
    window.sessionStorage.setItem(ORIGIN_KEY, '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
    })
    const request: RequestFn = <T,>(
      path: string,
      options?: RequestOptions,
    ) => {
      if (path === '/api/v1/authz/me/permissions') {
        return Promise.resolve({
          platform: ['tenant.read', 'authn.impersonation.read'],
          tenant: [],
        } as T)
      }
      return backend.fn<T>(path, options)
    }
    bindRequestFn(request)
    const base = scriptedSession(operatorSnapshot(), () => ({
      ...operatorSnapshot(),
      permissionSets: base.getSnapshot().permissionSets,
    }))
    const restoreOutcomes: ('settled' | 'rejected')[] = []
    const session = {
      ...restoreOutcomeSession(base, restoreOutcomes),
      setPermissionSet: (domain: AuthDomain, perms: readonly string[] | null) => {
        const current = base.getSnapshot()
        base.set({
          ...current,
          permissionSets: {
            tenant:
              domain === 'tenant' ? perms : current.permissionSets.tenant,
            system:
              domain === 'system' ? perms : current.permissionSets.system,
          },
        })
      },
    }
    const user = userEvent.setup()

    renderDemoApp({
      session,
      wrap: (app) => (
        <PlatformPermissions session={session}>{app}</PlatformPermissions>
      ),
    })

    const end = await screen.findByRole('button', {
      name: tAdmin('impersonations.current.end'),
    })
    await user.click(end)
    await waitFor(() => expect(backend.deletes()).toBe(1))

    await waitFor(() => expect(restoreOutcomes).toEqual(['settled']))
    expect(window.location.pathname).toBe('/admin/impersonations')
    expect(window.location.search).toBe('?tenant=acme')
    expect(endedNotice()).toBeNull()
    expect(
      screen.queryByRole('progressbar', {
        name: demoEnUS.admin.accessPending,
      }),
    ).toBeNull()
    expect(session.getSnapshot().permissionSets.system).toEqual([
      'tenant.read',
      'authn.impersonation.read',
    ])
  })

  it('starts a newly mounted frame from an unknown tenant during an impersonation', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      window.history.replaceState({}, '', '/admin/impersonations?tenant=acme')
      setCurrentTenant('acme')
      setTenantNames(
        new Map([
          ['acme', 'acme'],
          ['beta', 'beta'],
        ]),
      )
      const status = deferred()
      const backend = makeBackend({
        statusGateAfterStart: status.promise,
        startTenant: 'beta',
      })
      const { client, opened, tenants } = streamClient()
      let phase: 'operator' | 'target' = 'operator'
      const request: RequestFn = <T,>(
        path: string,
        options?: RequestOptions,
      ) => {
        const answer = backend.fn<T>(path, options)
        if (path === '/api/v1/auth/impersonation' && options?.method === 'POST') {
          phase = 'target'
        }
        return answer
      }
      bindRequestFn(request)
      const session = scriptedSession(operatorSnapshot(), () =>
        phase === 'target' ? targetSnapshot() : operatorSnapshot(),
      )
      const user = userEvent.setup({
        advanceTimers: vi.advanceTimersByTimeAsync,
      })

      const renderResult = renderDemoApp({ session, api: client })

      await screen.findByText(tAdmin('impersonations.current.none'))
      await pickStartAccount(user)
      const tenantBefore = backend.tenantReads()
      const openedBefore = opened.length
      await user.click(screen.getByRole('button', { name: tAdmin('impersonations.start.submit') }))

      await waitFor(() => expect(window.location.pathname).toBe('/'))
      await waitFor(() =>
        expect(
          renderResult.queryClient.getQueryState(
            getAuthnImpersonationStatusQueryKey(),
          )?.fetchStatus,
        ).toBe('fetching'),
      )
      expect(getCurrentTenant()).toBeNull()
      await act(async () => {
        await vi.advanceTimersByTimeAsync(2_000)
      })
      expect(getCurrentTenant()).toBeNull()
      expect(backend.tenantReads()).toBe(tenantBefore)
      expect(opened.length).toBe(openedBefore)

      await act(async () => {
        status.resolve()
      })
      await waitFor(() => expect(backend.unreadReads()).toBeGreaterThan(0))
      expect(backend.unreadTenantIds().every((id) => id === 'beta')).toBe(true)
      await waitFor(() => expect(opened.length).toBeGreaterThan(openedBefore))
      expect(tenants.at(-1)).toBe('beta')
    } finally {
      await restoreRealTimers()
    }
  })

  it('falls back to the account identifier when the principal has no display name', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
    })
    bindRequestFn(backend.fn)
    const base = targetSnapshot()
    const noDisplayName: AuthSnapshot = {
      ...base,
      principal: { ...base.principal!, display_name: '' },
    }

    renderDemoApp({
      session: scriptedSession(noDisplayName, () => noDisplayName),
    })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    expect(notice).toHaveTextContent(
      tAuth('impersonation.actingAs', {
        subject: tAuth('impersonation.accountUnavailable'),
      }),
    )
    expect(notice).not.toHaveTextContent('acc-1')
  })

  it('starts without a blanking window: the banner appears when the re-read settles', async () => {
    window.history.replaceState({}, '', '/admin/impersonations?tenant=acme')
    const backend = makeBackend()
    let phase: 'operator' | 'target' = 'operator'
    const request: RequestFn = <T,>(
      path: string,
      requestOptions?: RequestOptions,
    ) => {
      const answer = backend.fn<T>(path, requestOptions)
      if (path === '/api/v1/auth/impersonation' && requestOptions?.method === 'POST') {
        phase = 'target'
      }
      return answer
    }
    bindRequestFn(request)
    const session = scriptedSession(operatorSnapshot(), () =>
      phase === 'target' ? targetSnapshot() : operatorSnapshot(),
    )
    const user = userEvent.setup()

    renderDemoApp({ session })

    await screen.findByText(tAdmin('impersonations.current.none'))
    await pickStartAccount(user)
    await user.click(screen.getByRole('button', { name: tAdmin('impersonations.start.submit') }))

    expect(
      await screen.findByRole('region', {
        name: tAuth('impersonation.regionLabel'),
      }),
    ).toBeInTheDocument()
    expect(endedNotice()).toBeNull()
  })

  it('collapses the notice, keeps the live region, and ends from the account menu', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
    })
    bindRequestFn(backend.fn)
    const session = scriptedSession(targetSnapshot(), () => operatorSnapshot())
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    expect(
      within(notice)
        .getAllByRole('button')
        .map(
          (button) => button.getAttribute('aria-label') ?? button.textContent,
        ),
    ).toEqual([
      tAuth('impersonation.end'),
      tAuth('impersonation.collapse'),
    ])
    await user.click(
      within(notice).getByRole('button', {
        name: tAuth('impersonation.collapse'),
      }),
    )

    expect(banner()).not.toBeNull()
    expect(banner()).toHaveTextContent(
      tAuth('impersonation.actingAsShort', { subject: TARGET_SUBJECT }),
    )
    expect(banner()).not.toHaveTextContent(
      tAuth('impersonation.tenant', { tenant: 'acme' }),
    )
    expect(banner()).not.toHaveTextContent(
      tAuth('impersonation.managementUnavailable'),
    )
    const toggle = within(banner()!).getByRole('button', {
      name: tAuth('impersonation.expand'),
    })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(toggle).toHaveFocus()
    expect(
      screen.getByRole('button', {
        name: tAuth('impersonation.impersonating'),
      }),
    ).toHaveAttribute('aria-expanded', 'false')
    await waitFor(() =>
      expect(announcementRegion()).toHaveTextContent(
        tAuth('impersonation.actingAs', { subject: TARGET_SUBJECT }),
      ),
    )

    await user.click(screen.getByTestId('account-entry-trigger'))
    await user.click(
      screen.getByRole('menuitem', { name: tAuth('impersonation.end') }),
    )

    await waitFor(() => expect(banner()).toBeNull())
    expect(
      screen.queryByRole('button', {
        name: tAuth('impersonation.impersonating'),
      }),
    ).toBeNull()
    await waitFor(() => expect(endedNotice()).not.toBeNull())
    expect(endedNotice()).toHaveTextContent(endedSentence('ended'))
    expect(endedNotice()?.querySelector('[role="status"]')).toBeNull()
    await waitFor(() =>
      expect(announcementRegion()).toHaveTextContent(endedSentence('ended')),
    )
    expect(announcementRegion()).not.toHaveTextContent(
      tAuth('impersonation.ended'),
    )
    expect(backend.deletes()).toBe(1)
  })

  it('expands a collapsed notice to show a failed end from the account menu', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
      endStatus: 'error',
    })
    bindRequestFn(backend.fn)
    const session = scriptedSession(targetSnapshot(), () => targetSnapshot())
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await user.click(
      within(notice).getByRole('button', {
        name: tAuth('impersonation.collapse'),
      }),
    )
    expect(banner()).not.toBeNull()
    expect(
      screen.getByRole('button', {
        name: tAuth('impersonation.impersonating'),
      }),
    ).toHaveAttribute('aria-expanded', 'false')

    await user.click(screen.getByTestId('account-entry-trigger'))
    await user.click(
      screen.getByRole('menuitem', { name: tAuth('impersonation.end') }),
    )

    const again = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    expect(
      within(again).getByRole('alert'),
    ).toHaveTextContent(tAuth('errors.authn.unavailable'))
    expect(again).toHaveTextContent(
      tAuth('impersonation.tenant', { tenant: 'acme' }),
    )
    expect(again).toHaveTextContent(tAuth('impersonation.managementUnavailable'))
    expect(
      within(again).getByRole('button', {
        name: tAuth('impersonation.collapse'),
      }),
    ).toHaveAttribute('aria-expanded', 'true')
    expect(
      screen.getByRole('button', {
        name: tAuth('impersonation.impersonating'),
      }),
    ).toHaveAttribute('aria-expanded', 'true')
    expect(endedNotice()).toBeNull()
    expect(backend.deletes()).toBe(1)
  })

  it('toggles the notice collapsed and expanded from the header chip and keeps focus on it', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
    })
    bindRequestFn(backend.fn)
    const session = scriptedSession(targetSnapshot(), () => targetSnapshot())
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await user.click(
      within(notice).getByRole('button', {
        name: tAuth('impersonation.collapse'),
      }),
    )
    const chip = screen.getByRole('button', {
      name: tAuth('impersonation.impersonating'),
    })
    expect(chip).toHaveAttribute('aria-expanded', 'false')
    await user.click(chip)

    expect(banner()).not.toBeNull()
    expect(banner()).toHaveTextContent(
      tAuth('impersonation.managementUnavailable'),
    )
    expect(chip).toHaveAttribute('aria-expanded', 'true')
    expect(chip).toHaveFocus()
  })

  it('keeps the notice collapsed across a tenant-area route change', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
    })
    bindRequestFn(backend.fn)
    const session = scriptedSession(targetSnapshot(), () => targetSnapshot())
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await user.click(
      within(notice).getByRole('button', {
        name: tAuth('impersonation.collapse'),
      }),
    )
    expect(banner()).not.toBeNull()

    await chooseAccountMenuItem(user, demoEnUS.nav.account)
    await waitFor(() =>
      expect(window.location.pathname).toBe('/account/profile'),
    )
    expect(banner()).not.toBeNull()
    expect(banner()).toHaveTextContent(
      tAuth('impersonation.actingAsShort', { subject: TARGET_SUBJECT }),
    )
    expect(banner()).not.toHaveTextContent(
      tAuth('impersonation.managementUnavailable'),
    )
    expect(
      screen.getByRole('button', {
        name: tAuth('impersonation.impersonating'),
      }),
    ).toHaveAttribute('aria-expanded', 'false')
  })

  it('resets the collapse when the impersonated identity changes', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
    })
    bindRequestFn(backend.fn)
    const session = scriptedSession(targetSnapshot(), () => targetSnapshot())
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await user.click(
      within(notice).getByRole('button', {
        name: tAuth('impersonation.collapse'),
      }),
    )
    expect(banner()).not.toBeNull()

    const next = targetSnapshot()
    act(() => {
      session.set({
        ...next,
        principal: {
          ...next.principal!,
          account_id: 'acc-2',
          display_name: 'Target Two',
        },
      })
    })

    expect(
      await screen.findByRole('region', {
        name: tAuth('impersonation.regionLabel'),
      }),
    ).toBeInTheDocument()
    await waitFor(() =>
      expect(announcementRegion()).toHaveTextContent(
        tAuth('impersonation.actingAs', { subject: 'Target Two' }),
      ),
    )
    expect(
      screen.getByRole('button', {
        name: tAuth('impersonation.impersonating'),
      }),
    ).toHaveAttribute('aria-expanded', 'true')
    expect(banner()).toHaveTextContent(
      tAuth('impersonation.managementUnavailable'),
    )
  })

  it('places the notice below the app bar, with header controls before banner controls in tab order', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
    })
    bindRequestFn(backend.fn)
    const session = scriptedSession(targetSnapshot(), () => targetSnapshot())
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    const header = screen.getAllByRole('banner')[0]
    if (header === undefined) {
      throw new Error('expected the shell banner landmark')
    }
    expect(
      header.compareDocumentPosition(notice) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    expect(notice.parentElement?.parentElement).toBe(header.parentElement)

    await user.tab()
    expect(
      screen.getByRole('link', { name: tLayout('appShell.skipToContent') }),
    ).toHaveFocus()

    const chip = screen.getByRole('button', {
      name: tAuth('impersonation.impersonating'),
    })
    chip.focus()
    await user.tab()
    expect(screen.getByTestId('user-menu-trigger')).toHaveFocus()
    await user.tab()
    expect(
      within(notice).getByRole('button', { name: tAuth('impersonation.end') }),
    ).toHaveFocus()
    await user.tab()
    expect(
      within(notice).getByRole('button', {
        name: tAuth('impersonation.collapse'),
      }),
    ).toHaveFocus()
  })

  it('does not make the ended notice a focus target when only the query string changes', async () => {
    window.history.replaceState({}, '', '/notifications?filter=unread')
    window.sessionStorage.setItem(ORIGIN_KEY, '/notifications?filter=read')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
    })
    bindRequestFn(backend.fn)
    const session = scriptedSession(targetSnapshot(), () =>
      operatorSnapshot(),
    )
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await waitForGrantedTenant(notice, 'acme')
    await user.click(
      within(notice).getByRole('button', { name: tAuth('impersonation.end') }),
    )

    await waitFor(() => expect(window.location.search).toBe('?filter=read'))
    await waitFor(() => expect(endedNotice()).not.toBeNull())
    expect(window.location.pathname).toBe('/notifications')
    expect(endedNotice()).not.toHaveAttribute('tabindex')
    expect(endedNotice()).not.toHaveFocus()
  })

  it('returns to the recorded start page after ending from the banner', async () => {
    window.history.replaceState({}, '', '/admin/impersonations?tenant=acme')
    const backend = makeBackend({ selfTenants: [{ name: 'acme' }] })
    const phase: { current: 'operator' | 'target' } = { current: 'operator' }
    bindRequestFn(withPhase(backend, phase))
    const session = scriptedSession(operatorSnapshot(), () =>
      phase.current === 'target' ? targetSnapshot() : operatorSnapshot(),
    )
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await startFromAdmin(user)
    await waitForGrantedTenant(notice, 'acme')
    expect(window.sessionStorage.getItem(ORIGIN_KEY)).toBe(
      '/admin/impersonations?tenant=acme',
    )

    await user.click(
      within(notice).getByRole('button', { name: tAuth('impersonation.end') }),
    )

    await waitFor(() =>
      expect(window.location.pathname).toBe('/admin/impersonations'),
    )
    expect(window.location.search).toBe('?tenant=acme')
    const heading = await screen.findByRole('heading', {
      level: 1,
      name: tAdmin('impersonations.title'),
    })
    await waitFor(() => expect(endedNotice()).not.toBeNull())
    expect(endedNotice()).toHaveTextContent(endedSentence('ended'))
    expect(
      endedNotice()!.compareDocumentPosition(heading) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    await waitFor(() => expect(heading).toHaveFocus())
    expect(window.sessionStorage.getItem(ORIGIN_KEY)).toBeNull()
  })

  it('does not navigate while the re-read still impersonates and lands once the bounded re-read reads the operator', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      window.history.replaceState({}, '', '/admin/impersonations?tenant=acme')
      const backend = makeBackend({ statusLags: true })
      const phase: { current: 'operator' | 'target' } = { current: 'operator' }
      bindRequestFn(withPhase(backend, phase))
      let restores = 0
      const session = scriptedSession(operatorSnapshot(), () => {
        restores += 1
        return restores <= 2 ? targetSnapshot() : operatorSnapshot()
      })
      const user = userEvent.setup({
        advanceTimers: vi.advanceTimersByTimeAsync,
      })

      renderDemoApp({ session })

      const notice = await startFromAdmin(user)
      await waitForGrantedTenant(notice, 'acme')

      await user.click(
        within(notice).getByRole('button', {
          name: tAuth('impersonation.end'),
        }),
      )
      await act(async () => {
        await vi.advanceTimersByTimeAsync(0)
      })
      await waitFor(() => expect(banner()).toBeNull())
      expect(restores).toBe(2)
      expect(window.location.pathname).toBe('/')
      expect(endedNotice()).toBeNull()
      expect(window.sessionStorage.getItem(ORIGIN_KEY)).toBe(
        '/admin/impersonations?tenant=acme',
      )

      await act(async () => {
        await vi.advanceTimersByTimeAsync(6_000)
      })
      await waitFor(() =>
        expect(window.location.pathname).toBe('/admin/impersonations'),
      )
      expect(window.location.search).toBe('?tenant=acme')
      await waitFor(() => expect(endedNotice()).not.toBeNull())
      expect(endedNotice()).toHaveTextContent(endedSentence('ended'))
      expect(restores).toBeGreaterThanOrEqual(4)
      expect(window.sessionStorage.getItem(ORIGIN_KEY)).toBeNull()
    } finally {
      await restoreRealTimers()
    }
  })

  it('returns to the recorded start page after ending from the account menu', async () => {
    window.history.replaceState({}, '', '/admin/impersonations?tenant=acme')
    const backend = makeBackend({ selfTenants: [{ name: 'acme' }] })
    const phase: { current: 'operator' | 'target' } = { current: 'operator' }
    bindRequestFn(withPhase(backend, phase))
    const session = scriptedSession(operatorSnapshot(), () =>
      phase.current === 'target' ? targetSnapshot() : operatorSnapshot(),
    )
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await startFromAdmin(user)
    await waitForGrantedTenant(notice, 'acme')

    await user.click(screen.getByTestId('account-entry-trigger'))
    await user.click(
      await screen.findByRole('menuitem', { name: tAuth('impersonation.end') }),
    )

    await waitFor(() =>
      expect(window.location.pathname).toBe('/admin/impersonations'),
    )
    expect(window.location.search).toBe('?tenant=acme')
    await waitFor(() => expect(endedNotice()).not.toBeNull())
    expect(endedNotice()).toHaveTextContent(endedSentence('ended'))
    expect(window.sessionStorage.getItem(ORIGIN_KEY)).toBeNull()
  })

  it('lands on the start page with the expired notice when the grant expires', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      window.history.replaceState({}, '', '/')
      window.sessionStorage.setItem(ORIGIN_KEY, '/admin/impersonations')
      const endsAt = new Date(Date.now() + 30_000).toISOString()
      const backend = makeBackend({ grant: grantFixture(endsAt) })
      bindRequestFn(backend.fn)
      const session = scriptedSession(targetSnapshot(), () =>
        operatorSnapshot(),
      )

      renderDemoApp({ session })

      const notice = await screen.findByRole('region', {
        name: tAuth('impersonation.regionLabel'),
      })
      await waitForGrantedTenant(notice, 'acme')
      await act(async () => {
        await vi.advanceTimersByTimeAsync(31_000)
      })

      await waitFor(() =>
        expect(window.location.pathname).toBe('/admin/impersonations'),
      )
      expect(window.location.search).toBe('?tenant=acme')
      await waitFor(() => expect(endedNotice()).not.toBeNull())
      expect(endedNotice()).toHaveTextContent(endedSentence('expired'))
      expect(window.sessionStorage.getItem(ORIGIN_KEY)).toBeNull()
    } finally {
      await restoreRealTimers()
    }
  })

  it('lands as elsewhere when the status read reports no impersonation before expiry', async () => {
    window.history.replaceState({}, '', '/')
    let gone = false
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
      statusGone: () => gone,
    })
    bindRequestFn(backend.fn)
    const session = scriptedSession(targetSnapshot(), () =>
      operatorSnapshot(),
    )

    const renderResult = renderDemoApp({ session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await waitForGrantedTenant(notice, 'acme')
    gone = true
    await act(async () => {
      await renderResult.queryClient.refetchQueries({
        queryKey: getAuthnImpersonationStatusQueryKey(),
      })
    })

    await waitFor(() => expect(endedNotice()).not.toBeNull())
    expect(endedNotice()).toHaveTextContent(endedSentence('elsewhere'))
    await waitFor(() =>
      expect(announcementRegion()).toHaveTextContent(
        endedSentence('elsewhere'),
      ),
    )
    expect(window.location.pathname).toBe('/')
    expect(window.sessionStorage.getItem(ORIGIN_KEY)).toBeNull()
  })

  it('lands as expired when the status read reports no impersonation after expiry', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      window.history.replaceState({}, '', '/')
      window.sessionStorage.setItem(
        ORIGIN_KEY,
        '/admin/impersonations?tenant=acme',
      )
      const endsAt = new Date(Date.now() + 30_000).toISOString()
      let gone = false
      const backend = makeBackend({
        grant: grantFixture(endsAt),
        statusGone: () => gone,
      })
      bindRequestFn(backend.fn)
      let restores = 0
      const session = scriptedSession(targetSnapshot(), () => {
        restores += 1
        return restores === 1 ? targetSnapshot() : operatorSnapshot()
      })

      const renderResult = renderDemoApp({ session })

      const notice = await screen.findByRole('region', {
        name: tAuth('impersonation.regionLabel'),
      })
      await waitForGrantedTenant(notice, 'acme')
      await act(async () => {
        await vi.advanceTimersByTimeAsync(31_000)
      })
      expect(restores).toBe(1)

      gone = true
      await act(async () => {
        await renderResult.queryClient.refetchQueries({
          queryKey: getAuthnImpersonationStatusQueryKey(),
        })
      })

      await waitFor(() =>
        expect(window.location.pathname).toBe('/admin/impersonations'),
      )
      expect(window.location.search).toBe('?tenant=acme')
      await waitFor(() => expect(endedNotice()).not.toBeNull())
      expect(endedNotice()).toHaveTextContent(endedSentence('expired'))
      expect(restores).toBe(2)
      expect(window.sessionStorage.getItem(ORIGIN_KEY)).toBeNull()
    } finally {
      await restoreRealTimers()
    }
  })

  it('returns to the recorded start page after ending following a full reload', async () => {
    window.history.replaceState({}, '', '/admin/impersonations?tenant=acme')
    const firstBackend = makeBackend({ selfTenants: [{ name: 'acme' }] })
    const phase: { current: 'operator' | 'target' } = { current: 'operator' }
    bindRequestFn(withPhase(firstBackend, phase))
    const firstSession = scriptedSession(operatorSnapshot(), () =>
      phase.current === 'target' ? targetSnapshot() : operatorSnapshot(),
    )
    const user = userEvent.setup()
    const first = renderDemoApp({ session: firstSession })

    const notice = await startFromAdmin(user)
    await waitForGrantedTenant(notice, 'acme')
    expect(window.sessionStorage.getItem(ORIGIN_KEY)).toBe(
      '/admin/impersonations?tenant=acme',
    )
    first.unmount()

    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
    })
    bindRequestFn(backend.fn)
    const session = scriptedSession(targetSnapshot(), () =>
      operatorSnapshot(),
    )
    const reloadedUser = userEvent.setup()
    renderDemoApp({ session })

    const reloaded = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await waitForGrantedTenant(reloaded, 'acme')
    expect(window.sessionStorage.getItem(ORIGIN_KEY)).toBe(
      '/admin/impersonations?tenant=acme',
    )

    await reloadedUser.click(
      within(reloaded).getByRole('button', {
        name: tAuth('impersonation.end'),
      }),
    )

    await waitFor(() =>
      expect(window.location.pathname).toBe('/admin/impersonations'),
    )
    expect(window.location.search).toBe('?tenant=acme')
    await waitFor(() => expect(endedNotice()).not.toBeNull())
    expect(endedNotice()).toHaveTextContent(endedSentence('ended'))
    expect(window.sessionStorage.getItem(ORIGIN_KEY)).toBeNull()
  })

  it('lands on the tenant home with the ended notice in the banner slot and dismisses it on a route change', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
    })
    bindRequestFn(backend.fn)
    const session = scriptedSession(targetSnapshot(), () =>
      operatorSnapshot(),
    )
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await waitForGrantedTenant(notice, 'acme')
    await user.click(
      within(notice).getByRole('button', { name: tAuth('impersonation.end') }),
    )

    await waitFor(() => expect(endedNotice()).not.toBeNull())
    expect(window.location.pathname).toBe('/')
    expect(window.sessionStorage.getItem(ORIGIN_KEY)).toBeNull()
    expect(endedNotice()).toHaveTextContent(endedSentence('ended'))
    await waitFor(() =>
      expect(announcementRegion()).toHaveTextContent(endedSentence('ended')),
    )
    const header = screen.getAllByRole('banner')[0]
    if (header === undefined) {
      throw new Error('expected the shell banner landmark')
    }
    expect(
      header.compareDocumentPosition(endedNotice()!) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    expect(endedNotice()?.closest('main')).toBeNull()

    await chooseAccountMenuItem(user, demoEnUS.userMenu.messages)
    await waitFor(() =>
      expect(window.location.pathname).toBe('/notifications'),
    )
    expect(endedNotice()).toBeNull()
  })

  it('dismisses the landed notice when the effective identity changes', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
    })
    bindRequestFn(backend.fn)
    const session = scriptedSession(targetSnapshot(), () =>
      operatorSnapshot(),
    )
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await waitForGrantedTenant(notice, 'acme')
    await user.click(
      within(notice).getByRole('button', { name: tAuth('impersonation.end') }),
    )
    await waitFor(() => expect(endedNotice()).not.toBeNull())

    const next = operatorSnapshot()
    act(() => {
      session.set({
        ...next,
        principal: {
          ...next.principal!,
          account_id: 'staff-2',
          display_name: 'Staff Two',
        },
      })
    })

    await waitFor(() => expect(endedNotice()).toBeNull())
    expect(window.location.pathname).toBe('/')
  })

  it('clears the landed notice when the next impersonation starts', async () => {
    window.history.replaceState({}, '', '/admin/impersonations?tenant=acme')
    const backend = makeBackend({ selfTenants: [{ name: 'acme' }] })
    const phase: { current: 'operator' | 'target' } = { current: 'operator' }
    bindRequestFn(withPhase(backend, phase))
    const session = scriptedSession(operatorSnapshot(), () =>
      phase.current === 'target' ? targetSnapshot() : operatorSnapshot(),
    )
    const user = userEvent.setup()

    renderDemoApp({ session })

    const notice = await startFromAdmin(user)
    await waitForGrantedTenant(notice, 'acme')
    await user.click(
      within(notice).getByRole('button', { name: tAuth('impersonation.end') }),
    )
    await waitFor(() =>
      expect(window.location.pathname).toBe('/admin/impersonations'),
    )
    await waitFor(() => expect(endedNotice()).not.toBeNull())
    expect(endedNotice()).toHaveTextContent(endedSentence('ended'))

    const again = await startFromAdmin(user)
    await waitFor(() => expect(endedNotice()).toBeNull())
    expect(again).toBeInTheDocument()
    expect(again).toHaveTextContent(
      tAuth('impersonation.actingAs', { subject: TARGET_SUBJECT }),
    )
  })
})

describe('the admin under an impersonation', () => {
  function attachable(base: ReturnType<typeof createTestSession>): AuthSession {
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

  function bindWithPermissions(
    answer: () => Promise<unknown>,
    grant: string = new Date(Date.now() + 3_600_000).toISOString(),
  ): ReturnType<typeof makeBackend> {
    const backend = makeBackend({ grant: grantFixture(grant) })
    bindRequestFn(<T,>(path: string, options?: RequestOptions): Promise<T> => {
      if (path === '/api/v1/authz/me/permissions') {
        return answer() as Promise<T>
      }
      return backend.fn<T>(path, options)
    })
    return backend
  }

  it.each([
    [
      'a refused read',
      (): Promise<unknown> =>
        Promise.reject({ status: 403, code: 'rbac.permission_denied' }),
    ],
    [
      'an answered empty document',
      (): Promise<unknown> => Promise.resolve({ platform: [], tenant: [] }),
    ],
  ])(
    'keeps an admin URL unreachable under %s, with no failure view',
    async (_label, answer) => {
      window.history.replaceState({}, '', '/admin/tenants')
      bindWithPermissions(answer)
      const session = attachable(
        createTestSession({
          ...targetSnapshot(),
          permissionSets: { tenant: null, system: null },
        }),
      )
      renderDemoApp({
        session,
        wrap: (app) => (
          <PlatformPermissions session={session}>{app}</PlatformPermissions>
        ),
      })

      await waitFor(() => expect(window.location.pathname).toBe('/'))
      expect(screen.queryByText(demoEnUS.admin.accessFailed)).toBeNull()
      expect(
        screen.queryByRole('navigation', { name: tAdmin('shell.navLabel') }),
      ).toBeNull()
      expect(
        await screen.findByRole('region', {
          name: tAuth('impersonation.regionLabel'),
        }),
      ).toBeInTheDocument()
    },
  )

  it('hides the entry and keeps an in-app admin move home even for a non-empty read', async () => {
    window.history.replaceState({}, '', '/')
    bindWithPermissions(() =>
      Promise.resolve({ platform: ['tenant.read'], tenant: [] }),
    )
    const session = attachable(createTestSession(targetSnapshot()))
    const user = userEvent.setup()
    renderDemoApp({
      session,
      wrap: (app) => (
        <PlatformPermissions session={session}>{app}</PlatformPermissions>
      ),
    })

    await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    const menu = await openAccountMenu(user)
    expect(
      within(menu).queryByRole('menuitem', { name: demoEnUS.nav.admin }),
    ).toBeNull()
    await closeAccountMenu(user)

    act(() => {
      window.history.pushState({}, '', '/admin/tenants')
      window.dispatchEvent(new PopStateEvent('popstate'))
    })
    await waitFor(() => expect(window.location.pathname).toBe('/'))
    expect(screen.queryByText(demoEnUS.admin.accessFailed)).toBeNull()
    expect(
      screen.queryByRole('navigation', { name: tAdmin('shell.navLabel') }),
    ).toBeNull()
  })

  it('hides the entry under an impersonation even in the system organization', async () => {
    window.history.replaceState({}, '', '/')
    const backend = makeBackend({
      grant: {
        ...grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
        tenant: 'system',
      },
      selfTenants: [{ name: 'system', kind: 'business' }],
    })
    bindRequestFn(<T,>(path: string, options?: RequestOptions): Promise<T> => {
      if (path === '/api/v1/authz/me/permissions') {
        return Promise.resolve({ platform: ['tenant.read'], tenant: [] }) as Promise<T>
      }
      return backend.fn<T>(path, options)
    })
    const session = attachable(createTestSession(targetSnapshot()))
    const user = userEvent.setup()
    renderDemoApp({
      session,
      wrap: (app) => (
        <PlatformPermissions session={session}>{app}</PlatformPermissions>
      ),
    })

    await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    const menu = await openAccountMenu(user)
    expect(
      within(menu).queryByRole('menuitem', { name: demoEnUS.nav.admin }),
    ).toBeNull()
  })

  it('lets the admin back in once the impersonation ends', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const backend = makeBackend({
      grant: grantFixture(new Date(Date.now() + 3_600_000).toISOString()),
      selfTenants: [{ name: 'system', kind: 'business' }],
    })
    bindRequestFn(backend.fn)
    const session = scriptedSession(targetSnapshot(), () => operatorSnapshot())
    const user = userEvent.setup()
    renderDemoApp({ session })

    await waitFor(() => expect(window.location.pathname).toBe('/'))
    const notice = await screen.findByRole('region', {
      name: tAuth('impersonation.regionLabel'),
    })
    await user.click(
      within(notice).getByRole('button', { name: tAuth('impersonation.end') }),
    )
    await waitFor(() => expect(banner()).toBeNull())

    await chooseAccountMenuItem(user, demoEnUS.nav.admin)
    expect(
      await screen.findByRole('navigation', {
        name: tAdmin('shell.navLabel'),
      }),
    ).toBeInTheDocument()
  })
})
