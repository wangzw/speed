import { act, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import type { ReactElement, ReactNode } from 'react'
import type { RequestOptions } from '@speed/api-client'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { ADMIN_UI_NAMESPACE, adminUiResources } from '@speed/admin-ui'
import type { AuthSnapshot } from '@speed/auth-core'
import { createSpeedI18n } from '@speed/product-shell/bootstrap'
import { useAppThemeMode } from '@speed/ui-kit'
import type { AppThemeModeControl } from '@speed/ui-kit'
import { createBackend } from './a11y/backends.js'
import { getAuthnProfileGetQueryKey } from './app-api/index.js'
import {
  COLOR_MODE_STORAGE_KEY,
  initialColorModePreference,
  setCurrentTenant,
  setTenantNames,
} from './chrome.js'
import { renderDemoApp } from './test-utils/render.js'
import type { RenderDemoAppResult } from './test-utils/render.js'
import {
  ANONYMOUS_SNAPSHOT,
  authenticatedSnapshot,
  createTestSession,
} from './test-utils/session.js'
import type { TestSession } from './test-utils/session.js'

const textI18n = createSpeedI18n({
  supportedLanguages: ['zh-CN', 'en-US'],
  defaultLanguage: 'en-US',
  storage: null,
  urlParameterName: null,
  navigatorLanguages: [],
  namespaces: [{ namespace: ADMIN_UI_NAMESPACE, resources: adminUiResources }],
})
const adminNavLabel = textI18n.getFixedT('en-US', ADMIN_UI_NAMESPACE)(
  'shell.navLabel',
)

const TENANT_ID = 'acme'
const OPERATOR = 'account-1'
const IMPERSONATED = 'account-2'
const NEXT_ACCOUNT = 'account-3'

interface AnsweredProfile {
  readonly accountId: string
  readonly colorMode: string
}

let answeredProfile: AnsweredProfile = { accountId: OPERATOR, colorMode: '' }

const themeProbe: { control: AppThemeModeControl | null } = { control: null }

function ThemeModeProbe(): null {
  themeProbe.control = useAppThemeMode()
  return null
}

function withThemeModeProbe(app: ReactElement): ReactNode {
  return (
    <>
      {app}
      <ThemeModeProbe />
    </>
  )
}

function bindProfileBackend(): void {
  const backend = createBackend('data')
  bindRequestFn(<T,>(path: string, options?: RequestOptions): Promise<T> => {
    if (path !== '/api/v1/auth/me') {
      return backend<T>(path, options)
    }
    const profile = answeredProfile
    return backend<T>(path, options).then(
      (body) =>
        ({
          ...(body as unknown as Record<string, unknown>),
          account_id: profile.accountId,
          color_mode: profile.colorMode,
        }) as T,
    )
  })
}

function renderColorModeApp(session: TestSession): RenderDemoAppResult {
  return renderDemoApp({
    session,
    wrap: withThemeModeProbe,
    theme: { defaultMode: initialColorModePreference() },
  })
}

function preference(): string | undefined {
  return themeProbe.control?.preference
}

function deviceColorMode(): string | null {
  return window.localStorage.getItem(COLOR_MODE_STORAGE_KEY)
}

async function flushRenders(): Promise<void> {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0))
  })
}

async function profileSettled(
  queryClient: RenderDemoAppResult['queryClient'],
): Promise<void> {
  await waitFor(() => {
    const state = queryClient.getQueryState(getAuthnProfileGetQueryKey())
    expect(state?.status).toBe('success')
    expect(state?.fetchStatus).toBe('idle')
  })
  await flushRenders()
}

function operatorSnapshot(): AuthSnapshot {
  return authenticatedSnapshot({ accountId: OPERATOR, system: ['tenant.read'] })
}

async function renderImpersonating(): Promise<{
  readonly session: TestSession
  readonly queryClient: RenderDemoAppResult['queryClient']
}> {
  window.localStorage.setItem(COLOR_MODE_STORAGE_KEY, 'dark')
  answeredProfile = { accountId: IMPERSONATED, colorMode: 'light' }
  const session = createTestSession(impersonatingSnapshot())
  const { queryClient } = renderColorModeApp(session)
  await profileSettled(queryClient)
  return { session, queryClient }
}

function impersonatingSnapshot(): AuthSnapshot {
  return authenticatedSnapshot({ accountId: IMPERSONATED, impersonating: true })
}

describe('the account color mode', () => {
  beforeEach(() => {
    window.localStorage.clear()
    window.history.replaceState({}, '', '/')
    setCurrentTenant(TENANT_ID)
    setTenantNames(new Map([[TENANT_ID, TENANT_ID]]))
    themeProbe.control = null
    bindProfileBackend()
  })

  afterEach(() => {
    window.localStorage.clear()
    window.history.replaceState({}, '', '/')
  })

  it('applies in the tenant area on a device without a color mode', async () => {
    answeredProfile = { accountId: OPERATOR, colorMode: 'dark' }
    renderColorModeApp(createTestSession(operatorSnapshot()))

    await waitFor(() => expect(preference()).toBe('dark'))
    expect(deviceColorMode()).toBe('dark')
  })

  it('applies in the admin area on a device without a color mode', async () => {
    answeredProfile = { accountId: OPERATOR, colorMode: 'dark' }
    window.history.replaceState({}, '', '/admin/tenants')
    renderColorModeApp(createTestSession(operatorSnapshot()))

    expect(
      await screen.findByRole('navigation', { name: adminNavLabel }),
    ).toBeInTheDocument()
    await waitFor(() => expect(preference()).toBe('dark'))
    expect(deviceColorMode()).toBe('dark')
  })

  it('leaves the preference and the device alone when the account stores no color mode', async () => {
    window.localStorage.setItem(COLOR_MODE_STORAGE_KEY, 'dark')
    answeredProfile = { accountId: OPERATOR, colorMode: '' }
    const { queryClient } = renderColorModeApp(
      createTestSession(operatorSnapshot()),
    )

    await profileSettled(queryClient)
    expect(preference()).toBe('dark')
    expect(deviceColorMode()).toBe('dark')
  })

  it('keeps a choice made after the account value was applied through a re-render', async () => {
    answeredProfile = { accountId: OPERATOR, colorMode: 'dark' }
    const session = createTestSession(operatorSnapshot())
    renderColorModeApp(session)
    await waitFor(() => expect(preference()).toBe('dark'))

    act(() => {
      themeProbe.control?.setPreference('light')
    })
    act(() => {
      session.set(operatorSnapshot())
    })

    await flushRenders()
    expect(preference()).toBe('light')
  })

  it('leaves the device color mode alone on a page loaded while impersonating', async () => {
    await renderImpersonating()

    expect(preference()).toBe('dark')
    expect(deviceColorMode()).toBe('dark')
  })

  it('leaves the device color mode alone when impersonation starts in the admin area', async () => {
    window.localStorage.setItem(COLOR_MODE_STORAGE_KEY, 'dark')
    answeredProfile = { accountId: OPERATOR, colorMode: 'dark' }
    window.history.replaceState({}, '', '/admin/tenants')
    const session = createTestSession(operatorSnapshot())
    const { queryClient } = renderColorModeApp(session)
    expect(
      await screen.findByRole('navigation', { name: adminNavLabel }),
    ).toBeInTheDocument()
    await profileSettled(queryClient)

    act(() => {
      queryClient.removeQueries()
      answeredProfile = { accountId: IMPERSONATED, colorMode: 'light' }
      session.set(impersonatingSnapshot())
    })

    await waitFor(() => expect(window.location.pathname).toBe('/'))
    await profileSettled(queryClient)
    expect(preference()).toBe('dark')
    expect(deviceColorMode()).toBe('dark')
  })

  it("applies the operator's color mode once impersonation ends", async () => {
    const { session, queryClient } = await renderImpersonating()

    act(() => {
      queryClient.removeQueries()
      answeredProfile = { accountId: OPERATOR, colorMode: 'light' }
      session.set(operatorSnapshot())
    })

    await waitFor(() => expect(preference()).toBe('light'))
    expect(deviceColorMode()).toBe('light')
  })

  it("skips the impersonated account's cached profile when the snapshot returns to the operator", async () => {
    const { session, queryClient } = await renderImpersonating()

    act(() => {
      session.set(operatorSnapshot())
    })

    await profileSettled(queryClient)
    expect(preference()).toBe('dark')
    expect(deviceColorMode()).toBe('dark')

    answeredProfile = { accountId: OPERATOR, colorMode: 'system' }
    await act(async () => {
      await queryClient.refetchQueries({
        queryKey: getAuthnProfileGetQueryKey(),
      })
    })

    await waitFor(() => expect(preference()).toBe('system'))
    expect(deviceColorMode()).toBe('system')
  })

  it('applies the next account’s color mode after a sign-out and another sign-in', async () => {
    answeredProfile = { accountId: OPERATOR, colorMode: 'dark' }
    const session = createTestSession(operatorSnapshot())
    const { queryClient } = renderColorModeApp(session)
    await waitFor(() => expect(preference()).toBe('dark'))

    act(() => {
      session.set(ANONYMOUS_SNAPSHOT)
    })
    act(() => {
      queryClient.removeQueries()
      answeredProfile = { accountId: NEXT_ACCOUNT, colorMode: 'light' }
      session.set(authenticatedSnapshot({ accountId: NEXT_ACCOUNT }))
    })

    await waitFor(() => expect(preference()).toBe('light'))
    expect(deviceColorMode()).toBe('light')
  })
})
