import { act, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { authUiResources } from '@speed/auth-ui'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import type { RequestFn, RequestOptions } from '@speed/api-client'
import type { AuthnAuthorizeRequest } from '../app-api/index.js'
import { createBackend } from '../a11y/backends.js'
import demoEnUS from '../locales/en-US.json' with { type: 'json' }
import { ACCOUNT_SECTION_PATHS, CONSENT_PATH } from '../paths.js'
import { pendingSignInReturn } from '../sign-in-return.js'
import { navigateToAuthorizationUrl } from '../sign-in-navigation.js'
import { renderDemoApp } from '../test-utils/render.js'
import {
  LOGIN_ANSWER,
  LOGIN_METHODS,
  LOGIN_START,
  PROFILE_GET,
  authenticatedCompletion,
  completeFlow,
  makeHarness,
  methodList,
  openFlow,
  principal,
} from '../test-utils/session-harness.js'
import {
  authenticatedSnapshot,
  createTestSession,
} from '../test-utils/session.js'

vi.mock('../sign-in-navigation.js', () => ({
  navigateToAuthorizationUrl: vi.fn(),
}))

const authorizeEn = authUiResources['en-US'] as unknown as {
  readonly authorize: {
    readonly title: string
    readonly clientName: string
    readonly redirectHost: string
    readonly registered: string
    readonly approve: string
    readonly home: string
    readonly clientUnknown: { readonly title: string }
    readonly redirectMismatch: { readonly title: string }
    readonly requestInvalid: { readonly title: string }
  }
}

const authEn = authUiResources['en-US'] as unknown as {
  readonly mode: { readonly registerEntry: string }
}

const authRegisterEn = authUiResources['en-US'] as unknown as {
  readonly register: {
    readonly usernameLabel: string
    readonly emailLabel: string
    readonly passwordLabel: string
    readonly confirmPasswordLabel: string
    readonly submit: string
  }
}

const REQUEST_ID = 'req-1'

const REGISTER_PATH = '/api/v1/auth/register'

const REGISTER = `POST ${REGISTER_PATH}`
const REDIRECT_TO = 'http://127.0.0.1/callback?code=abc&state=xyz'

const SUMMARY: AuthnAuthorizeRequest = {
  client: { id: 'sample-cli', name: 'Sample CLI', self_described: false },
  redirect_host: '127.0.0.1',
  resource: '',
  tenants: ['acme'],
}

function consentUrl(): string {
  return `${CONSENT_PATH}?request=${REQUEST_ID}`
}

interface Recorded {
  readonly path: string
  readonly method: string
}

function answerWith(
  recorded: Recorded[],
  read: () => Promise<AuthnAuthorizeRequest> = () =>
    Promise.resolve(SUMMARY),
): RequestFn {
  const host = createBackend('data')
  return (async (path: string, options?: RequestOptions) => {
    const method = options?.method ?? 'GET'
    recorded.push({ path, method })
    if (path === `/api/v1/auth/authorize/requests/${REQUEST_ID}`) {
      if (method === 'POST') {
        return { redirect_to: REDIRECT_TO }
      }
      return read()
    }
    return host(path, options)
  }) as RequestFn
}

beforeEach(() => {
  window.history.replaceState({}, '', '/')
  window.sessionStorage.clear()
  vi.mocked(navigateToAuthorizationUrl).mockClear()
})

describe('the consent page', () => {
  it('reads the request the query names and shows its facts', async () => {
    window.history.replaceState({}, '', consentUrl())
    const recorded: Recorded[] = []
    bindRequestFn(answerWith(recorded))
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: authorizeEn.authorize.title,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        authorizeEn.authorize.clientName.replace('{{name}}', 'Sample CLI'),
      ),
    ).toBeInTheDocument()
    expect(screen.getByText(authorizeEn.authorize.registered)).toBeInTheDocument()
    expect(
      screen.getByText(
        authorizeEn.authorize.redirectHost.replace('{{host}}', '127.0.0.1'),
      ),
    ).toBeInTheDocument()
    expect(
      recorded.filter(
        (call) => call.path === `/api/v1/auth/authorize/requests/${REQUEST_ID}`,
      ),
    ).toEqual([
      {
        path: `/api/v1/auth/authorize/requests/${REQUEST_ID}`,
        method: 'GET',
      },
    ])
  })

  it('hands the rejection through to the screen', async () => {
    window.history.replaceState({}, '', consentUrl())
    bindRequestFn(
      answerWith([], () =>
        Promise.reject(
          Object.assign(new Error('refused'), {
            status: 404,
            code: 'authn.authorize_request_invalid',
          }),
        ),
      ),
    )
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: authorizeEn.authorize.requestInvalid.title,
      }),
    ).toBeInTheDocument()
  })

  it('takes the viewer home from a request that is no longer valid', async () => {
    window.history.replaceState({}, '', consentUrl())
    bindRequestFn(
      answerWith([], () =>
        Promise.reject(
          Object.assign(new Error('refused'), {
            status: 404,
            code: 'authn.authorize_request_invalid',
          }),
        ),
      ),
    )
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    const user = userEvent.setup()

    await user.click(
      await screen.findByRole('button', { name: authorizeEn.authorize.home }),
    )
    await waitFor(() => expect(window.location.pathname).toBe('/'))
  })

  it('heads the card with the application name above the screen title', async () => {
    window.history.replaceState({}, '', consentUrl())
    bindRequestFn(answerWith([]))
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    const heading = await screen.findByRole('heading', {
      level: 1,
      name: authorizeEn.authorize.title,
    })
    expect(screen.queryByText(demoEnUS.app.title)).toBeInTheDocument()
    expect(
      screen.getByText(demoEnUS.app.title).compareDocumentPosition(heading),
    ).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
  })

  it('sends the viewer to the redirect address the decision answers', async () => {
    window.history.replaceState(
      {},
      '',
      `${consentUrl()}&redirect_uri=https://evil.test`,
    )
    const recorded: Recorded[] = []
    bindRequestFn(answerWith(recorded))
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    const user = userEvent.setup()

    await user.click(
      await screen.findByRole('button', {
        name: authorizeEn.authorize.approve,
      }),
    )

    await waitFor(() =>
      expect(navigateToAuthorizationUrl).toHaveBeenCalledWith(REDIRECT_TO),
    )
    expect(navigateToAuthorizationUrl).toHaveBeenCalledTimes(1)
    expect(recorded.at(-1)).toEqual({
      path: `/api/v1/auth/authorize/requests/${REQUEST_ID}`,
      method: 'POST',
    })
  })

  it('turns the embedded sign-in into the consent screen and keeps the request', async () => {
    window.history.replaceState({}, '', consentUrl())
    bindRequestFn(answerWith([]))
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

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: authorizeEn.authorize.title,
      }),
    ).toBeInTheDocument()
    expect(window.location.pathname).toBe(CONSENT_PATH)
    expect(window.location.search).toBe(`?request=${REQUEST_ID}`)
  })

  it('remembers the consent landing before leaving for a provider', async () => {
    window.history.replaceState({}, '', consentUrl())
    const harness = makeHarness({
      [LOGIN_METHODS]: () =>
        methodList([
          {
            name: 'github',
            kind: 'redirect',
            protocol: 'oauth2',
            label: 'GitHub',
          },
        ]),
      [LOGIN_START]: () =>
        openFlow({
          next: {
            kind: 'redirect',
            url: 'https://github.com/login/oauth/authorize',
            method: 'GET',
          },
        }),
    })
    renderDemoApp({ session: harness.session })
    const user = userEvent.setup()

    await user.click(await screen.findByRole('button', { name: 'GitHub' }))

    await waitFor(() =>
      expect(navigateToAuthorizationUrl).toHaveBeenCalledWith(
        'https://github.com/login/oauth/authorize',
      ),
    )
    expect(pendingSignInReturn()).toBe(consentUrl())
  })

  it('renders an unknown client from the fragment and clears it', async () => {
    window.history.replaceState(
      {},
      '',
      `${CONSENT_PATH}#authn_error=client-unknown`,
    )
    bindRequestFn(answerWith([]))
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: authorizeEn.authorize.clientUnknown.title,
      }),
    ).toBeInTheDocument()
    await waitFor(() => expect(window.location.hash).toBe(''))
  })

  it('renders a redirect-address mismatch from the fragment and clears it', async () => {
    window.history.replaceState(
      {},
      '',
      `${CONSENT_PATH}#authn_error=redirect-uri-mismatch`,
    )
    bindRequestFn(answerWith([]))
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: authorizeEn.authorize.redirectMismatch.title,
      }),
    ).toBeInTheDocument()
    await waitFor(() => expect(window.location.hash).toBe(''))
  })

  it('shows the fragment error to an anonymous visitor and clears it', async () => {
    window.history.replaceState(
      {},
      '',
      `${CONSENT_PATH}#authn_error=client-unknown`,
    )
    bindRequestFn(answerWith([]))
    renderDemoApp({ session: createTestSession() })

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: authorizeEn.authorize.clientUnknown.title,
      }),
    ).toBeInTheDocument()
    expect(window.location.hash).toBe('')
    expect(
      screen.queryByRole('heading', {
        level: 1,
        name: demoEnUS.signIn.heading,
      }),
    ).toBeNull()
  })

  it('does not record a consent landing for a password registration', async () => {
    window.history.replaceState({}, '', consentUrl())
    const harness = makeHarness({
      [LOGIN_METHODS]: () =>
        methodList([{ name: 'password', kind: 'form' }], {
          signup: true,
          signupPassword: true,
        }),
      [REGISTER]: () => ({
        state: 'registered',
        account_id: 'account-1',
        verification: { state: 'pending', email: 'ada@example.com' },
      }),
      [LOGIN_START]: () => completeFlow(1),
      [LOGIN_ANSWER]: () => authenticatedCompletion(),
      [PROFILE_GET]: () => principal(),
    })
    renderDemoApp({ session: harness.session })
    const user = userEvent.setup()

    await user.click(
      await screen.findByRole('button', { name: authEn.mode.registerEntry }),
    )
    await user.type(
      screen.getByLabelText(authRegisterEn.register.usernameLabel),
      'ada',
    )
    await user.type(
      screen.getByLabelText(authRegisterEn.register.emailLabel),
      'ada@example.com',
    )
    await user.type(
      screen.getByLabelText(authRegisterEn.register.passwordLabel),
      's3cret-pass',
    )
    await user.type(
      screen.getByLabelText(authRegisterEn.register.confirmPasswordLabel),
      's3cret-pass',
    )
    await user.click(
      screen.getByRole('button', { name: authRegisterEn.register.submit }),
    )

    await waitFor(() => {
      expect(window.location.pathname).toBe(ACCOUNT_SECTION_PATHS.profile)
      expect(window.location.search).toBe('?verify=1')
    })
    expect(
      harness.calls.some(
        (call) => `${call.method} ${call.path}` === REGISTER,
      ),
    ).toBe(true)
    expect(pendingSignInReturn()).toBeNull()
  })
})
