import { describe, expect, it, vi } from 'vitest'
import { act, fireEvent, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import {
  DescriptorSignInForm,
  EnterpriseSignIn,
  PasskeySignIn,
} from './sign-in-methods.js'
import { renderWithProviders } from '../../test-utils/render.js'
import {
  CAPTCHA_CHALLENGE,
  LOGIN_ABANDON,
  LOGIN_ANSWER,
  LOGIN_START,
  SSO_DISCOVER,
  apiError,
  captchaChallenge,
  makeHarness,
  openFlow,
  ssoProviders,
} from '@speed/test-utils/session-harness'
import { installFakeTurnstile } from '@speed/test-utils/turnstile'
import type { AuthnFlowState, AuthnHumanGate } from '@speed/auth-core'
import { SignInFlowScopeContext } from './sign-in-flow-scope.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }
import uiKitZhCN from '../../../ui-kit/src/locales/zh-CN.json' with { type: 'json' }

const SECOND_FACTOR_CHALLENGE = () =>
  openFlow({
    seq: 1,
    state: 'second',
    next: {
      kind: 'challenge',
      fields: [{ name: 'code', kind: 'code', required: true }],
    },
  })

const MAIL = 'nobody@example.com'

function harnessFor(
  providers: readonly { id: string; name: string; protocol: string }[],
) {
  return makeHarness({ [SSO_DISCOVER]: () => ssoProviders(providers) })
}

async function discoverEmail(): Promise<void> {
  const user = userEvent.setup()
  await user.type(screen.getByLabelText(zhCN.enterprise.emailLabel), MAIL)
  await user.click(
    screen.getByRole('button', { name: zhCN.enterprise.continue }),
  )
}

async function findNotice(text: string): Promise<HTMLElement> {
  let notice: HTMLElement | undefined
  await waitFor(() => {
    notice = screen
      .getAllByRole('status')
      .find((region) => region.textContent === text)
    expect(notice).toBeDefined()
  })
  return notice as HTMLElement
}

function waitSentence(seconds: number): string {
  const [before = '', after = ''] = zhCN.throttle.retryAfter.split('{{seconds}}')
  return `${before}${seconds}${after}`
}

function starts(harness: ReturnType<typeof makeHarness>) {
  return harness.calls.filter((call) => call.path === '/api/v1/auth/flows')
}

const NO_GATE: AuthnHumanGate = {
  phone: { required: false, provider: 'off' },
  other: { required: false, provider: 'off' },
}

function heldRequest<T>(): {
  readonly promise: Promise<T>
  readonly refuse: (error: unknown) => void
} {
  let refuse: ((error: unknown) => void) | null = null
  const promise = new Promise<T>((_, reject) => {
    refuse = reject
  })
  return {
    promise,
    refuse: (error) => {
      refuse?.(error)
    },
  }
}

describe('EnterpriseSignIn throttled answers', () => {
  it('name the wait of a throttled discovery in the entry banner', async () => {
    const harness = makeHarness({
      [SSO_DISCOVER]: () => {
        throw apiError(429, 'authn.throttled', 3000)
      },
    })
    renderWithProviders(<EnterpriseSignIn session={harness.session} />)
    await discoverEmail()
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(waitSentence(3))
  })

  it('name the wait of a throttled provider start', async () => {
    const harness = makeHarness({
      [SSO_DISCOVER]: () =>
        ssoProviders([{ id: 'idp-1', name: 'Acme Okta', protocol: 'oidc' }]),
      [LOGIN_START]: () => {
        throw apiError(429, 'authn.throttled', 5000)
      },
    })
    renderWithProviders(<EnterpriseSignIn session={harness.session} />)
    await discoverEmail()
    const user = userEvent.setup()
    await user.click(
      await screen.findByRole('button', { name: 'Acme Okta' }),
    )
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(waitSentence(5))
  })
})

describe('EnterpriseSignIn discovery notices', () => {
  it('fill a status region that stood empty with the no-match notice', async () => {
    const harness = harnessFor([])
    renderWithProviders(<EnterpriseSignIn session={harness.session} />)
    const before = screen.getAllByRole('status')
    expect(before.every((region) => region.textContent === '')).toBe(true)
    await discoverEmail()
    const notice = await findNotice(zhCN.enterprise.noProviders)
    expect(before).toContain(notice)
    expect(screen.getAllByRole('status')).toContain(notice)
  })

  it('fill the same region with the providers title', async () => {
    const harness = harnessFor([
      { id: 'idp-1', name: 'Acme Okta', protocol: 'oidc' },
    ])
    renderWithProviders(<EnterpriseSignIn session={harness.session} />)
    const before = screen.getAllByRole('status')
    expect(before.every((region) => region.textContent === '')).toBe(true)
    await discoverEmail()
    const notice = await findNotice(zhCN.enterprise.providersTitle)
    expect(before).toContain(notice)
    expect(
      screen.getByRole('button', { name: 'Acme Okta' }),
    ).toBeInTheDocument()
  })

  it('empties the notice again when the viewer returns to the email field', async () => {
    const harness = harnessFor([])
    renderWithProviders(<EnterpriseSignIn session={harness.session} />)
    await discoverEmail()
    const notice = await findNotice(zhCN.enterprise.noProviders)
    const user = userEvent.setup()
    await user.click(
      screen.getByRole('button', { name: zhCN.enterprise.editEmail }),
    )
    await waitFor(() => expect(notice.textContent).toBe(''))
  })
})

function heldReply<T>(): {
  readonly promise: Promise<T>
  readonly resolve: (value: T) => void
} {
  let settle: ((value: T) => void) | null = null
  const promise = new Promise<T>((resolve) => {
    settle = resolve
  })
  return {
    promise,
    resolve: (value) => {
      settle?.(value)
    },
  }
}

describe('EnterpriseSignIn focus when the email step is replaced', () => {
  it('lands on the first provider button when the discovery lists providers', async () => {
    const harness = harnessFor([
      { id: 'idp-1', name: 'Acme Okta', protocol: 'oidc' },
      { id: 'idp-2', name: 'Acme Azure', protocol: 'oidc' },
    ])
    renderWithProviders(<EnterpriseSignIn session={harness.session} />)
    await discoverEmail()
    const first = await screen.findByRole('button', { name: 'Acme Okta' })
    await waitFor(() => expect(first).toHaveFocus())
  })

  it('lands on the way back to the email field when nothing matched', async () => {
    const harness = harnessFor([])
    renderWithProviders(<EnterpriseSignIn session={harness.session} />)
    await discoverEmail()
    const edit = await screen.findByRole('button', {
      name: zhCN.enterprise.editEmail,
    })
    await waitFor(() => expect(edit).toHaveFocus())
  })

  it('lands on the email field when the viewer returns to the form', async () => {
    const harness = harnessFor([])
    renderWithProviders(<EnterpriseSignIn session={harness.session} />)
    await discoverEmail()
    const user = userEvent.setup()
    await user.click(
      await screen.findByRole('button', { name: zhCN.enterprise.editEmail }),
    )
    const email = await screen.findByLabelText(zhCN.enterprise.emailLabel)
    await waitFor(() => expect(email).toHaveFocus())
  })

  it('leaves focus where the viewer moved it when the discovery lands', async () => {
    const held = heldReply<ReturnType<typeof ssoProviders>>()
    const harness = makeHarness({ [SSO_DISCOVER]: () => held.promise })
    renderWithProviders(
      <>
        <button type="button">elsewhere</button>
        <EnterpriseSignIn session={harness.session} />
      </>,
    )
    const user = userEvent.setup()
    await user.type(screen.getByLabelText(zhCN.enterprise.emailLabel), MAIL)
    await user.click(
      screen.getByRole('button', { name: zhCN.enterprise.continue }),
    )
    await waitFor(() =>
      expect(
        harness.calls.filter(
          (call) => call.path === '/api/v1/auth/sso/discover',
        ),
      ).toHaveLength(1),
    )
    const elsewhere = screen.getByRole('button', { name: 'elsewhere' })
    elsewhere.focus()
    await act(async () => {
      held.resolve(
        ssoProviders([{ id: 'idp-1', name: 'Acme Okta', protocol: 'oidc' }]),
      )
    })
    const first = await screen.findByRole('button', { name: 'Acme Okta' })
    expect(elsewhere).toHaveFocus()
    expect(first).not.toHaveFocus()
  })

  it('leaves focus where the viewer moved it when returning to the form', async () => {
    const harness = harnessFor([])
    renderWithProviders(
      <>
        <button type="button">elsewhere</button>
        <EnterpriseSignIn session={harness.session} />
      </>,
    )
    await discoverEmail()
    const edit = await screen.findByRole('button', {
      name: zhCN.enterprise.editEmail,
    })
    const elsewhere = screen.getByRole('button', { name: 'elsewhere' })
    elsewhere.focus()
    fireEvent.click(edit)
    const email = await screen.findByLabelText(zhCN.enterprise.emailLabel)
    expect(elsewhere).toHaveFocus()
    expect(email).not.toHaveFocus()
  })
})

const PHONE_CAPTCHA: AuthnHumanGate = {
  phone: { required: true, provider: 'captcha' },
  other: { required: false, provider: 'off' },
}

const OTHER_CAPTCHA: AuthnHumanGate = {
  phone: { required: false, provider: 'off' },
  other: { required: true, provider: 'captcha' },
}

const OTHER_TURNSTILE: AuthnHumanGate = {
  phone: { required: false, provider: 'off' },
  other: { required: true, provider: 'turnstile', site_key: 'site-1' },
}

describe('DescriptorSignInForm human-verification surface', () => {
  it('derives the phone surface from a phone field', async () => {
    const harness = makeHarness({
      [CAPTCHA_CHALLENGE]: () => captchaChallenge(),
    })
    renderWithProviders(
      <DescriptorSignInForm
        session={harness.session}
        method="sms-code"
        fields={[{ name: 'phone', kind: 'phone', required: true }]}
        humanGate={PHONE_CAPTCHA}
      />,
    )
    expect(
      harness.calls.filter(
        (call) => call.path === '/api/v1/auth/human/captcha/challenge',
      ),
    ).toHaveLength(0)
    const user = userEvent.setup()
    await user.type(
      screen.getByLabelText(zhCN.smsSignIn.phoneLabel),
      '13800000001',
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.signInFlow.submit }),
    )
    await screen.findByLabelText(
      uiKitZhCN.humanVerification.captcha.answerLabel,
    )
    expect(
      harness.calls.filter(
        (call) => call.path === '/api/v1/auth/human/captcha/challenge',
      ),
    ).toHaveLength(1)
  })

  it('keeps the other surface for a form that does not name a phone', async () => {
    const harness = makeHarness({
      [CAPTCHA_CHALLENGE]: () => captchaChallenge(),
    })
    renderWithProviders(
      <DescriptorSignInForm
        session={harness.session}
        method="email-code"
        fields={[{ name: 'email', kind: 'text', required: true }]}
        humanGate={OTHER_CAPTCHA}
      />,
    )
    const user = userEvent.setup()
    await user.type(screen.getByLabelText(zhCN.register.emailLabel), MAIL)
    await user.click(
      screen.getByRole('button', { name: zhCN.signInFlow.submit }),
    )
    await screen.findByLabelText(
      uiKitZhCN.humanVerification.captcha.answerLabel,
    )
  })

  it('carries a send surface the host names', async () => {
    const harness = makeHarness({
      [CAPTCHA_CHALLENGE]: () => captchaChallenge(),
    })
    renderWithProviders(
      <DescriptorSignInForm
        session={harness.session}
        method="one-time-code"
        fields={[{ name: 'identifier', kind: 'text', required: true }]}
        humanGate={PHONE_CAPTCHA}
        humanScope="phone"
      />,
    )
    const user = userEvent.setup()
    await user.type(
      screen.getByLabelText(zhCN.passwordSignIn.identifierLabel),
      MAIL,
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.signInFlow.submit }),
    )
    await screen.findByLabelText(
      uiKitZhCN.humanVerification.captcha.answerLabel,
    )
  })

  it('keeps the submit busy while the deferred start is in flight', async () => {
    const fake = installFakeTurnstile()
    try {
      let releaseStart: ((reply: AuthnFlowState) => void) | null = null
      const harness = makeHarness({
        [LOGIN_START]: () =>
          new Promise<AuthnFlowState>((resolve) => {
            releaseStart = resolve
          }),
      })
      renderWithProviders(
        <DescriptorSignInForm
          session={harness.session}
          method="email-code"
          fields={[{ name: 'email', kind: 'text', required: true }]}
          humanGate={OTHER_TURNSTILE}
        />,
      )
      const user = userEvent.setup()
      await user.type(screen.getByLabelText(zhCN.register.emailLabel), MAIL)
      await user.click(
        screen.getByRole('button', { name: zhCN.signInFlow.submit }),
      )
      await waitFor(() => expect(fake.widgets).toHaveLength(1))
      expect(
        screen.getByRole('button', { name: zhCN.signInFlow.submit }),
      ).toHaveAttribute('aria-busy', 'true')
      act(() => {
        fake.token('token-1')
      })
      const submit = await screen.findByRole('button', {
        name: zhCN.signInFlow.submit,
      })
      await waitFor(() =>
        expect(submit).toHaveAttribute('aria-disabled', 'true'),
      )
      expect(submit).toHaveAttribute('aria-busy', 'true')
      fireEvent.click(submit)
      expect(
        harness.calls.filter((call) => call.path === '/api/v1/auth/flows'),
      ).toHaveLength(1)
      act(() => {
        releaseStart?.(openFlow())
      })
    } finally {
      fake.restore()
    }
  })
})

describe('sign-in entries keep the initiating control through a write', () => {
  it('keeps focus on the descriptor submit through a refused start', async () => {
    const held = heldRequest<AuthnFlowState>()
    const harness = makeHarness({ [LOGIN_START]: () => held.promise })
    renderWithProviders(
      <DescriptorSignInForm
        session={harness.session}
        method="email-code"
        fields={[{ name: 'email', kind: 'text', required: true }]}
        humanGate={NO_GATE}
      />,
    )
    const user = userEvent.setup()
    await user.type(screen.getByLabelText(zhCN.register.emailLabel), MAIL)
    const submit = screen.getByRole('button', {
      name: zhCN.signInFlow.submit,
    })
    await user.click(submit)
    await waitFor(() => expect(starts(harness)).toHaveLength(1))
    expect(submit).toHaveFocus()
    expect(submit).toHaveAttribute('aria-disabled', 'true')
    expect(submit).toHaveAttribute('aria-busy', 'true')
    await act(async () => {
      held.refuse(apiError(400, 'authn.login_failed'))
    })
    await screen.findByRole('alert')
    expect(submit).toHaveFocus()
    expect(submit).not.toHaveAttribute('aria-disabled')
    expect(submit).not.toHaveAttribute('aria-busy')
  })

  it('keeps focus on the enterprise submit through a refused discovery', async () => {
    const held = heldRequest<{ providers: never[] }>()
    const harness = makeHarness({ [SSO_DISCOVER]: () => held.promise })
    renderWithProviders(<EnterpriseSignIn session={harness.session} />)
    const user = userEvent.setup()
    await user.type(screen.getByLabelText(zhCN.enterprise.emailLabel), MAIL)
    const submit = screen.getByRole('button', {
      name: zhCN.enterprise.continue,
    })
    await user.click(submit)
    await waitFor(() =>
      expect(
        harness.calls.filter((call) => call.path === '/api/v1/auth/sso/discover'),
      ).toHaveLength(1),
    )
    expect(submit).toHaveFocus()
    expect(submit).toHaveAttribute('aria-disabled', 'true')
    expect(submit).toHaveAttribute('aria-busy', 'true')
    await act(async () => {
      held.refuse(apiError(429, 'authn.throttled', 3000))
    })
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(waitSentence(3))
    expect(submit).toHaveFocus()
    expect(submit).not.toHaveAttribute('aria-disabled')
    expect(submit).not.toHaveAttribute('aria-busy')
  })

  it('keeps focus on the clicked provider and reports its siblings unavailable', async () => {
    const held = heldRequest<AuthnFlowState>()
    const harness = makeHarness({
      [SSO_DISCOVER]: () =>
        ssoProviders([
          { id: 'idp-1', name: 'Acme Okta', protocol: 'oidc' },
          { id: 'idp-2', name: 'Acme Azure', protocol: 'oidc' },
        ]),
      [LOGIN_START]: () => held.promise,
    })
    renderWithProviders(<EnterpriseSignIn session={harness.session} />)
    await discoverEmail()
    const user = userEvent.setup()
    const clicked = await screen.findByRole('button', { name: 'Acme Okta' })
    const sibling = screen.getByRole('button', { name: 'Acme Azure' })
    const edit = screen.getByRole('button', {
      name: zhCN.enterprise.editEmail,
    })
    await user.click(clicked)
    await waitFor(() => expect(starts(harness)).toHaveLength(1))
    expect(clicked).toHaveFocus()
    expect(clicked).toHaveAttribute('aria-disabled', 'true')
    expect(clicked).toHaveAttribute('aria-busy', 'true')
    expect(sibling).toHaveAttribute('aria-disabled', 'true')
    expect(sibling).not.toHaveAttribute('aria-busy')
    expect(sibling).not.toHaveAccessibleDescription()
    expect(edit).toHaveAttribute('aria-disabled', 'true')
    expect(edit).not.toHaveAttribute('aria-busy')
    expect(edit).not.toHaveAccessibleDescription()
    await user.click(sibling)
    sibling.focus()
    await user.keyboard('{Enter}')
    expect(starts(harness)).toHaveLength(1)
    clicked.focus()
    await act(async () => {
      held.refuse(apiError(400, 'authn.login_failed'))
    })
    await screen.findByRole('alert')
    expect(clicked).toHaveFocus()
    expect(clicked).not.toHaveAttribute('aria-disabled')
    expect(clicked).not.toHaveAttribute('aria-busy')
    expect(sibling).not.toHaveAttribute('aria-disabled')
  })

  it('cancels a descriptor channel second-factor step back to its fields and reports the in-progress channel', async () => {
    const harness = makeHarness({
      [LOGIN_START]: SECOND_FACTOR_CHALLENGE,
      [LOGIN_ABANDON]: () => ({}),
    })
    const report = vi.fn()
    renderWithProviders(
      <SignInFlowScopeContext.Provider value={{ report }}>
        <DescriptorSignInForm
          session={harness.session}
          method="email-code"
          fields={[{ name: 'email', kind: 'text', required: true }]}
          humanGate={NO_GATE}
        />
      </SignInFlowScopeContext.Provider>,
    )
    const user = userEvent.setup()
    await user.type(screen.getByLabelText(zhCN.register.emailLabel), MAIL)
    await user.click(
      screen.getByRole('button', { name: zhCN.signInFlow.submit }),
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.signInFlow.cancelSignIn }),
    )

    expect(
      await screen.findByLabelText(zhCN.register.emailLabel),
    ).toBeInTheDocument()
    expect(report.mock.calls).toEqual([
      ['email-code', true],
      ['email-code', false],
    ])
  })

  it('cancels a passkey channel second-factor step back to its entry and reports the in-progress channel', async () => {
    const harness = makeHarness({
      [LOGIN_START]: SECOND_FACTOR_CHALLENGE,
      [LOGIN_ABANDON]: () => ({}),
    })
    const report = vi.fn()
    renderWithProviders(
      <SignInFlowScopeContext.Provider value={{ report }}>
        <PasskeySignIn
          session={harness.session}
          method={{ name: 'passkey', kind: 'webauthn', label: 'Passkey' }}
        />
      </SignInFlowScopeContext.Provider>,
    )
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Passkey' }))
    await user.click(
      await screen.findByRole('button', { name: zhCN.signInFlow.cancelSignIn }),
    )

    expect(
      await screen.findByRole('button', { name: 'Passkey' }),
    ).toBeInTheDocument()
    expect(report.mock.calls).toEqual([
      ['passkey', true],
      ['passkey', false],
    ])
  })

  it('keeps focus on the passkey entry through a refused start', async () => {
    const held = heldRequest<AuthnFlowState>()
    const harness = makeHarness({ [LOGIN_START]: () => held.promise })
    renderWithProviders(
      <PasskeySignIn
        session={harness.session}
        method={{ name: 'passkey', kind: 'webauthn', label: 'Passkey' }}
      />,
    )
    const user = userEvent.setup()
    const entry = screen.getByRole('button', { name: 'Passkey' })
    await user.click(entry)
    await waitFor(() => expect(starts(harness)).toHaveLength(1))
    expect(entry).toHaveFocus()
    expect(entry).toHaveAttribute('aria-disabled', 'true')
    expect(entry).toHaveAttribute('aria-busy', 'true')
    await act(async () => {
      held.refuse(apiError(401, 'authn.login_failed'))
    })
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(zhCN.signInFlow.passkeyRefused)
    expect(entry).toHaveFocus()
    expect(entry).not.toHaveAttribute('aria-disabled')
    expect(entry).not.toHaveAttribute('aria-busy')
  })

  it('shows the passkey prompt when the entry opens a first-step assertion', async () => {
    const harness = makeHarness({
      [LOGIN_START]: () =>
        openFlow({
          seq: 1,
          state: 'first',
          next: {
            kind: 'webauthn',
            options: { challenge: 'abc', rpId: 'x' },
          },
        }),
    })
    const original = Object.getOwnPropertyDescriptor(
      window.navigator,
      'credentials',
    )
    Object.defineProperty(window.navigator, 'credentials', {
      value: { get: vi.fn().mockReturnValue(new Promise(() => {})), create: vi.fn() },
      configurable: true,
    })
    try {
      renderWithProviders(
        <PasskeySignIn
          session={harness.session}
          method={{ name: 'passkey', kind: 'webauthn', label: 'Passkey' }}
        />,
      )
      const user = userEvent.setup()
      await user.click(screen.getByRole('button', { name: 'Passkey' }))

      expect(
        await screen.findByText(zhCN.signInFlow.passkeyPrompt),
      ).toBeInTheDocument()
    } finally {
      if (original === undefined) {
        delete (window.navigator as { credentials?: unknown }).credentials
      } else {
        Object.defineProperty(window.navigator, 'credentials', original)
      }
    }
  })

  it('puts a refused second-factor code on its field instead of the passkey banner', async () => {
    const harness = makeHarness({
      [LOGIN_START]: SECOND_FACTOR_CHALLENGE,
      [LOGIN_ANSWER]: () => {
        throw apiError(401, 'authn.login_failed')
      },
    })
    renderWithProviders(
      <PasskeySignIn
        session={harness.session}
        method={{ name: 'passkey', kind: 'webauthn', label: 'Passkey' }}
      />,
    )
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Passkey' }))
    const code = await screen.findByLabelText(zhCN.smsSignIn.codeLabel)
    await user.type(code, '000000')
    await user.click(
      screen.getByRole('button', { name: zhCN.signInFlow.verifySubmit }),
    )

    await waitFor(() =>
      expect(code).toHaveAttribute('aria-invalid', 'true'),
    )
    expect(code).toHaveAccessibleDescription(zhCN.signInFlow.codeRejected)
    expect(code).toHaveFocus()
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.queryByText(zhCN.signInFlow.passkeyRefused)).toBeNull()
  })
})

describe('PasskeySignIn entry appearance', () => {
  it('renders the entry as a full-width text button, the look of the social entries', () => {
    renderWithProviders(
      <PasskeySignIn
        session={makeHarness({}).session}
        method={{ name: 'passkey', kind: 'webauthn', label: 'Passkey' }}
      />,
    )

    const entry = screen.getByRole('button', { name: 'Passkey' })
    expect(entry).toHaveClass('MuiButton-text', 'MuiButton-fullWidth')
    expect(entry).not.toHaveClass('MuiButton-contained')
  })
})
