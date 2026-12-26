import { act, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it } from 'vitest'
import { getAuthnProfileGetQueryKey } from '@speed/api-sdk'
import type { RequestFn } from '@speed/api-client'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import type { AuthSnapshot } from '@speed/auth-core'
import type { AuthnProfileProfile } from './app-api/index.js'
import demoEnUS from './locales/en-US.json' with { type: 'json' }
import { ACCOUNT_PATH } from './paths.js'
import { profileWithVerification } from './test-utils/profile.js'
import { renderDemoApp } from './test-utils/render.js'
import {
  authenticatedSnapshot,
  createTestSession,
  readyFeatures,
} from './test-utils/session.js'

const PROFILE_PATH = '/api/v1/auth/me'

function bindProfile(profile: AuthnProfileProfile): void {
  const request = async <T,>(path: string): Promise<T> => {
    if (path === PROFILE_PATH) {
      return profile as T
    }
    throw new Error(`the suite binds only the profile read: ${path}`)
  }
  bindRequestFn(request as RequestFn)
}

function renderFrame() {
  return renderDemoApp({
    session: createTestSession(
      authenticatedSnapshot({ features: readyFeatures() }),
    ),
  })
}

const EMAIL_FEATURE = 'authn.identifiers.email'

function renderFrameWith(snapshot: AuthSnapshot) {
  return renderDemoApp({ session: createTestSession(snapshot) })
}

function operatorSnapshot(
  options: {
    readonly system?: readonly string[] | null
    readonly features?: readonly string[]
  } = {},
): AuthSnapshot {
  return authenticatedSnapshot({
    system: options.system === undefined ? ['platform:read'] : options.system,
    features: readyFeatures(...(options.features ?? [EMAIL_FEATURE])),
  })
}

function bannerRegion(): HTMLElement | null {
  return screen.queryByRole('region', {
    name: new RegExp(demoEnUS.verificationBanner.region),
  })
}

async function settledProfile(
  queryClient: ReturnType<typeof renderDemoApp>['queryClient'],
): Promise<void> {
  await waitFor(() =>
    expect(
      queryClient.getQueryState(getAuthnProfileGetQueryKey())?.status,
    ).toBe('success'),
  )
}

beforeEach(() => {
  window.history.replaceState({}, '', '/')
})

describe('ContactVerificationBanner', () => {
  it('shows the target address and both actions while verification is pending', async () => {
    bindProfile(profileWithVerification('pending', 'ada@x.test'))
    renderFrame()

    const region = await screen.findByRole('region', {
      name: new RegExp(demoEnUS.verificationBanner.region),
    })
    expect(region).toHaveTextContent(
      demoEnUS.verificationBanner.pending.replace('{{email}}', 'ada@x.test'),
    )
    expect(
      screen.getByRole('link', { name: demoEnUS.verificationBanner.verify }),
    ).toHaveAttribute('href', `${ACCOUNT_PATH}?verify=1`)
    expect(
      screen.getByRole('link', { name: demoEnUS.verificationBanner.change }),
    ).toHaveAttribute('href', `${ACCOUNT_PATH}?change=email`)
    expect(within(region).queryByRole('button')).toBeNull()
  })

  it('names the add action when a pending account has no target', async () => {
    bindProfile(profileWithVerification('pending', ''))
    renderFrame()

    const region = await screen.findByRole('region', {
      name: new RegExp(demoEnUS.verificationBanner.region),
    })
    expect(region).toHaveTextContent(
      demoEnUS.verificationBanner.pendingNoEmail,
    )
    expect(
      screen.getByRole('link', { name: demoEnUS.verificationBanner.add }),
    ).toHaveAttribute('href', `${ACCOUNT_PATH}?verify=1`)
    expect(
      screen.queryByRole('link', { name: demoEnUS.verificationBanner.change }),
    ).toBeNull()
  })

  it('renders nothing once verification is complete', async () => {
    bindProfile(profileWithVerification('verified', 'ada@x.test'))
    const { queryClient } = renderFrame()

    await waitFor(() =>
      expect(
        queryClient.getQueryState(getAuthnProfileGetQueryKey())?.status,
      ).toBe('success'),
    )
    expect(
      screen.queryByRole('region', {
        name: new RegExp(demoEnUS.verificationBanner.region),
      }),
    ).toBeNull()
  })

  it('disappears once verification moves the profile to verified', async () => {
    const profile = profileWithVerification('pending', 'ada@x.test')
    bindProfile(profile)
    const { queryClient } = renderFrame()

    await screen.findByRole('region', {
      name: new RegExp(demoEnUS.verificationBanner.region),
    })

    profile.verification = { state: 'verified', email: 'ada@x.test', since: null }
    await act(async () => {
      await queryClient.invalidateQueries({
        queryKey: getAuthnProfileGetQueryKey(),
      })
    })

    await waitFor(() =>
      expect(
        screen.queryByRole('region', {
          name: new RegExp(demoEnUS.verificationBanner.region),
        }),
      ).toBeNull(),
    )
  })

  it('renders nothing for a non-operator account with no email', async () => {
    bindProfile(profileWithVerification('none', ''))
    const { queryClient } = renderFrameWith(operatorSnapshot({ system: [] }))

    await settledProfile(queryClient)
    expect(bannerRegion()).toBeNull()
  })

  it('reminds an operator without an email to add one', async () => {
    bindProfile(profileWithVerification('none', ''))
    renderFrameWith(operatorSnapshot())

    const region = await screen.findByRole('region', {
      name: new RegExp(demoEnUS.verificationBanner.region),
    })
    expect(region).toHaveTextContent(demoEnUS.verificationBanner.noEmail)
    expect(region).toHaveAccessibleName(
      `${demoEnUS.verificationBanner.region}: ${demoEnUS.verificationBanner.noEmail}`,
    )
    const links = within(region).getAllByRole('link')
    expect(links).toHaveLength(1)
    expect(links[0]).toHaveAccessibleName(demoEnUS.verificationBanner.add)
    expect(links[0]).toHaveAttribute('href', `${ACCOUNT_PATH}?add=email`)
    expect(
      screen.queryByRole('link', { name: demoEnUS.verificationBanner.change }),
    ).toBeNull()
    expect(within(region).queryByRole('button')).toBeNull()
  })

  it.each([
    ['an unknown platform permission set', operatorSnapshot({ system: null })],
    ['a deployment that cannot add an email', operatorSnapshot({ features: [] })],
    [
      'an impersonation',
      { ...operatorSnapshot(), impersonating: true } satisfies AuthSnapshot,
    ],
  ])('renders nothing for an account with no email under %s', async (_name, snapshot) => {
    bindProfile(profileWithVerification('none', ''))
    const { queryClient } = renderFrameWith(snapshot)

    await settledProfile(queryClient)
    expect(bannerRegion()).toBeNull()
  })

  it('drops the reminder once the operator has an email', async () => {
    const profile = profileWithVerification('none', '')
    bindProfile(profile)
    const { queryClient } = renderFrameWith(operatorSnapshot())

    await screen.findByRole('region', {
      name: new RegExp(demoEnUS.verificationBanner.region),
    })

    profile.verification = { state: 'verified', email: 'ada@x.test', since: null }
    await act(async () => {
      await queryClient.invalidateQueries({
        queryKey: getAuthnProfileGetQueryKey(),
      })
    })

    await waitFor(() => expect(bannerRegion()).toBeNull())
  })

  it('keeps the reminder mounted while the same account rereads its permissions', async () => {
    bindProfile(profileWithVerification('none', ''))
    const answered = operatorSnapshot()
    const session = createTestSession(answered)
    renderDemoApp({ session })

    const region = await screen.findByRole('region', {
      name: new RegExp(demoEnUS.verificationBanner.region),
    })

    act(() => {
      session.set({
        ...answered,
        permissionSets: { tenant: null, system: null },
      })
    })
    expect(bannerRegion()).toBe(region)
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0))
    })
    expect(bannerRegion()).toBe(region)

    act(() => {
      session.set(answered)
    })
    expect(bannerRegion()).toBe(region)
  })

  it('does not carry the operator judgment over to another account', async () => {
    bindProfile(profileWithVerification('none', ''))
    const answered = operatorSnapshot()
    const session = createTestSession(answered)
    renderDemoApp({ session })

    await screen.findByRole('region', {
      name: new RegExp(demoEnUS.verificationBanner.region),
    })

    const unread = operatorSnapshot({ system: null })
    act(() => {
      session.set({
        ...unread,
        principal:
          unread.principal === null
            ? null
            : { ...unread.principal, account_id: 'account-2' },
      })
    })
    expect(bannerRegion()).toBeNull()
  })

  describe('on the landing of one of its actions', () => {
    const verifyName = demoEnUS.verificationBanner.verify
    const changeName = demoEnUS.verificationBanner.change
    const addName = demoEnUS.verificationBanner.add

    async function pendingBannerAt(address: string): Promise<HTMLElement> {
      window.history.replaceState({}, '', address)
      bindProfile(profileWithVerification('pending', 'ada@x.test'))
      renderFrame()
      return screen.findByRole('region', {
        name: new RegExp(demoEnUS.verificationBanner.region),
      })
    }

    it('drops the verify action on the verification landing and keeps the rest', async () => {
      const region = await pendingBannerAt('/account/profile?verify=1')

      expect(region).toHaveTextContent(
        demoEnUS.verificationBanner.pending.replace('{{email}}', 'ada@x.test'),
      )
      expect(region).toHaveAccessibleName(
        `${demoEnUS.verificationBanner.region}: ${demoEnUS.verificationBanner.pending.replace('{{email}}', 'ada@x.test')}`,
      )
      expect(within(region).queryByRole('link', { name: verifyName })).toBeNull()
      expect(
        within(region).getByRole('link', { name: changeName }),
      ).toHaveAttribute('href', `${ACCOUNT_PATH}?change=email`)
    })

    it('drops the verify action on the verification landing before the redirect', async () => {
      const region = await pendingBannerAt('/account?verify=1')

      expect(within(region).queryByRole('link', { name: verifyName })).toBeNull()
      expect(within(region).getByRole('link', { name: changeName })).toBeVisible()
    })

    it('drops the change action on the change landing and keeps the verify action', async () => {
      const region = await pendingBannerAt('/account/profile?change=email')

      expect(within(region).queryByRole('link', { name: changeName })).toBeNull()
      expect(within(region).getByRole('link', { name: verifyName })).toBeVisible()
    })

    it('lets change take precedence when both landing parameters are present', async () => {
      const region = await pendingBannerAt(
        '/account/profile?verify=1&change=email',
      )

      expect(within(region).queryByRole('link', { name: changeName })).toBeNull()
      expect(within(region).getByRole('link', { name: verifyName })).toBeVisible()
    })

    it('keeps both actions on the profile section without a landing parameter', async () => {
      const region = await pendingBannerAt('/account/profile')

      expect(within(region).getByRole('link', { name: verifyName })).toBeVisible()
      expect(within(region).getByRole('link', { name: changeName })).toBeVisible()
    })

    it('shows an operator without an email only the text on the add landing', async () => {
      window.history.replaceState({}, '', '/account/profile?add=email')
      bindProfile(profileWithVerification('none', ''))
      renderFrameWith(operatorSnapshot())

      const region = await screen.findByRole('region', {
        name: new RegExp(demoEnUS.verificationBanner.region),
      })
      expect(region).toHaveTextContent(demoEnUS.verificationBanner.noEmail)
      expect(within(region).queryByRole('link')).toBeNull()
    })

    it('offers an operator without an email the add action away from the landing', async () => {
      bindProfile(profileWithVerification('none', ''))
      renderFrameWith(operatorSnapshot())

      const region = await screen.findByRole('region', {
        name: new RegExp(demoEnUS.verificationBanner.region),
      })
      expect(within(region).getByRole('link', { name: addName })).toBeVisible()
    })
  })
})
