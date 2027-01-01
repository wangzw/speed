import { describe, expect, it } from 'vitest'
import { act, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import Typography from '@mui/material/Typography'
import { page } from 'vitest/browser'
import {
  LOGIN_START,
  apiError,
  makeHarness,
  methodList,
} from '@speed/test-utils/session-harness'
import { renderWithProviders } from '../test-utils/render.js'
import { SignInScreen } from './SignInScreen.js'
import enUS from './locales/en-US.json' with { type: 'json' }

const HOST_PAGE_TITLE = enUS.mode.registerEntry

describe('SignInScreen register heading in Chromium', () => {
  it('keeps one heading carrying the host page title at 375', async () => {
    await page.viewport(375, 900)
    const harness = makeHarness({})
    renderWithProviders(
      <>
        <h1>{HOST_PAGE_TITLE}</h1>
        <SignInScreen
          session={harness.session}
          discovery={methodList(
            [{ name: 'sms', kind: 'form', opens_account: true }],
            { signup: true },
          )}
          mode="register"
        />
      </>,
      { language: 'en-US' },
    )

    expect(
      screen.getAllByRole('heading', { name: HOST_PAGE_TITLE }),
    ).toHaveLength(1)
  })

  it('set the register title a step below the page title and centre it with its hint over a left-aligned body', async () => {
    await page.viewport(1512, 982)
    const harness = makeHarness({})
    renderWithProviders(
      <>
        <Typography variant="h5" data-testid="h5-reference">
          {HOST_PAGE_TITLE}
        </Typography>
        <Typography variant="subtitle1" data-testid="subtitle1-reference">
          {HOST_PAGE_TITLE}
        </Typography>
        <SignInScreen
          session={harness.session}
          discovery={methodList([{ name: 'password', kind: 'form' }], {
            signup: true,
            signupPassword: true,
          })}
          mode="register"
        />
      </>,
      { language: 'en-US' },
    )

    const title = screen.getByRole('heading', { name: enUS.mode.registerTitle })
    const hint = screen.getByText(enUS.mode.registerHint)
    const body = screen.getByText(enUS.register.description)
    const fontSize = (element: Element): number =>
      Number.parseFloat(getComputedStyle(element).fontSize)
    expect(fontSize(title)).toBe(
      fontSize(screen.getByTestId('subtitle1-reference')),
    )
    expect(fontSize(title)).toBeLessThan(
      fontSize(screen.getByTestId('h5-reference')),
    )
    expect(getComputedStyle(title).textAlign).toBe('center')
    expect(getComputedStyle(hint).textAlign).toBe('center')
    expect(['left', 'start']).toContain(getComputedStyle(body).textAlign)
  })
})

describe('SignInScreen password channel layout in Chromium', () => {
  it('space the submit key one flex gap below the last field', async () => {
    await page.viewport(420, 900)
    const harness = makeHarness({})
    renderWithProviders(
      <SignInScreen
        session={harness.session}
        discovery={methodList([{ name: 'password', kind: 'form' }])}
      />,
      { language: 'en-US' },
    )

    const password = screen.getByLabelText(enUS.passwordSignIn.passwordLabel)
    const field = password.closest('.MuiFormControl-root')
    const form = password.closest('form')
    expect(field).not.toBeNull()
    expect(form).not.toBeNull()
    const gap = Number.parseFloat(getComputedStyle(form!).gap)
    const submit = screen.getByRole('button', {
      name: enUS.passwordSignIn.submit,
    })

    const distance =
      submit.getBoundingClientRect().top -
      field!.getBoundingClientRect().bottom
    expect(distance).toBeCloseTo(gap, 0)
  })

  it('keep the forgot entry in the action row, right-aligned on the line above the full-width submit', async () => {
    await page.viewport(420, 900)
    const harness = makeHarness({})
    renderWithProviders(
      <SignInScreen
        session={harness.session}
        discovery={methodList([{ name: 'password', kind: 'form' }], {
          passwordReset: true,
          passwordResetMethods: ['email'],
        })}
        onForgotPassword={() => undefined}
      />,
      { language: 'en-US' },
    )

    const password = screen.getByLabelText(enUS.passwordSignIn.passwordLabel)
    const field = password.closest('.MuiFormControl-root')!
    const forgot = screen.getByRole('button', {
      name: enUS.passwordSignIn.forgotPassword,
    })
    const submit = screen.getByRole('button', {
      name: enUS.passwordSignIn.submit,
    })

    const forgotBox = forgot.getBoundingClientRect()
    const submitBox = submit.getBoundingClientRect()
    const fieldBox = field.getBoundingClientRect()
    expect(forgotBox.top).toBeGreaterThan(fieldBox.bottom)
    expect(submitBox.top - forgotBox.bottom).toBeCloseTo(8, 0)
    expect(Math.abs(submitBox.width - fieldBox.width)).toBeLessThanOrEqual(1)
    const row = submit.closest<HTMLElement>('[data-action-row]')
    expect(row).not.toBeNull()
    expect(forgot.closest('[data-action-row]')).toBe(row)
    expect(
      Math.abs(forgotBox.right - contentRightOf(row as HTMLElement)),
    ).toBeLessThanOrEqual(1)
  })
})

describe('SignInScreen sign-in card hierarchy in Chromium', () => {
  it.each([
    {
      channel: 'password',
      discovery: methodList([{ name: 'password', kind: 'form' }]),
      mode: 'sign-in',
      submit: enUS.passwordSignIn.submit,
    },
    {
      channel: 'sms',
      discovery: methodList([{ name: 'sms', kind: 'form' }]),
      mode: 'sign-in',
      submit: enUS.smsSignIn.sendCode,
    },
    {
      channel: 'password registration',
      discovery: methodList([{ name: 'password', kind: 'form' }], {
        signup: true,
        signupPassword: true,
      }),
      mode: 'register',
      submit: enUS.register.submit,
    },
  ] as const)(
    'span the $channel primary action across its form',
    async ({ discovery, mode, submit }) => {
      await page.viewport(1512, 982)
      const harness = makeHarness({})
      renderWithProviders(
        <SignInScreen
          session={harness.session}
          discovery={discovery}
          mode={mode}
        />,
        { language: 'en-US' },
      )

      const button = screen.getByRole('button', { name: submit })
      const form = button.closest('form')
      expect(form).not.toBeNull()
      expect(
        Math.abs(
          button.getBoundingClientRect().width -
            form!.getBoundingClientRect().width,
        ),
      ).toBeLessThanOrEqual(1)
    },
  )

  it('set the group divider title at the body2 size', async () => {
    await page.viewport(1512, 982)
    const harness = makeHarness({})
    renderWithProviders(
      <>
        <Typography variant="body2" data-testid="body2-reference">
          {enUS.mode.registerHint}
        </Typography>
        <SignInScreen
          session={harness.session}
          discovery={methodList([
            { name: 'password', kind: 'form' },
            { name: 'passkey', kind: 'webauthn', label: 'Passkey' },
          ])}
        />
      </>,
      { language: 'en-US' },
    )

    const title = screen.getByText(enUS.passkey.title)
    const reference = screen.getByTestId('body2-reference')
    expect(getComputedStyle(title).fontSize).toBe(
      getComputedStyle(reference).fontSize,
    )
  })

  it('underline the mode switches and the forgot entry', async () => {
    await page.viewport(1512, 982)
    const harness = makeHarness({})
    renderWithProviders(
      <SignInScreen
        session={harness.session}
        discovery={methodList(
          [
            { name: 'password', kind: 'form' },
            { name: 'sms', kind: 'form', opens_account: true },
          ],
          { signup: true, passwordReset: true, passwordResetMethods: ['email'] },
        )}
        onForgotPassword={() => undefined}
      />,
      { language: 'en-US' },
    )
    const underlined = (name: string): string =>
      getComputedStyle(screen.getByRole('button', { name })).textDecorationLine

    expect(underlined(enUS.passwordSignIn.forgotPassword)).toContain('underline')
    expect(underlined(enUS.mode.registerEntry)).toContain('underline')
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: enUS.mode.registerEntry }))
    expect(underlined(enUS.mode.signInEntry)).toContain('underline')
  })
})

describe('SignInScreen registration auto-login handoff in Chromium', () => {
  const REGISTRATION = {
    state: 'registered',
    account_id: 'account-1',
    verification: { state: 'pending', email: 'ada@example.com' },
  }

  async function fillAndSubmitRegistration(
    user: ReturnType<typeof userEvent.setup>,
  ): Promise<void> {
    await user.click(
      screen.getByRole('button', { name: enUS.mode.registerEntry }),
    )
    await user.type(screen.getByLabelText(enUS.register.usernameLabel), 'ada')
    await user.type(
      screen.getByLabelText(enUS.register.emailLabel),
      'ada@example.com',
    )
    await user.type(screen.getByLabelText(enUS.register.passwordLabel), 's3cret-pass')
    await user.type(
      screen.getByLabelText(enUS.register.confirmPasswordLabel),
      's3cret-pass',
    )
    await user.click(
      screen.getByRole('button', { name: enUS.register.submit }),
    )
  }

  it("lands focus on the sign-in form's first field when a refused auto-login replaces the registration form", async () => {
    await page.viewport(420, 900)
    const harness = makeHarness({
      'POST /api/v1/auth/register': () => REGISTRATION,
      [LOGIN_START]: () => {
        throw apiError(401, 'authn.login_failed')
      },
    })
    renderWithProviders(
      <SignInScreen
        session={harness.session}
        discovery={methodList(
          [{ name: 'password', kind: 'form' }],
          { signup: true, signupPassword: true },
        )}
      />,
      { language: 'en-US' },
    )
    const user = userEvent.setup()
    await fillAndSubmitRegistration(user)

    const identifier = await screen.findByLabelText(
      enUS.passwordSignIn.identifierLabel,
    )
    expect(document.activeElement).toBe(identifier)
  })

  it('leaves the focus the operator moved during the auto-login where it is', async () => {
    await page.viewport(420, 900)
    let rejectLogin: (reason?: unknown) => void = () => {}
    const loginGate = new Promise((_resolve, reject) => {
      rejectLogin = reject
    })
    const harness = makeHarness({
      'POST /api/v1/auth/register': () => REGISTRATION,
      [LOGIN_START]: () => loginGate,
    })
    renderWithProviders(
      <>
        <SignInScreen
          session={harness.session}
          discovery={methodList(
            [{ name: 'password', kind: 'form' }],
            { signup: true, signupPassword: true },
          )}
        />
        <button type="button">outside</button>
      </>,
      { language: 'en-US' },
    )
    const user = userEvent.setup()
    await fillAndSubmitRegistration(user)
    await waitFor(() =>
      expect(
        harness.calls.some(
          (call) => `${call.method} ${call.path}` === LOGIN_START,
        ),
      ).toBe(true),
    )
    const outside = screen.getByRole('button', { name: 'outside' })
    await user.click(outside)
    expect(document.activeElement).toBe(outside)

    await act(async () => {
      rejectLogin(apiError(401, 'authn.login_failed'))
      await Promise.resolve()
    })
    const identifier = await screen.findByLabelText(
      enUS.passwordSignIn.identifierLabel,
    )
    expect(document.activeElement).toBe(outside)
    expect(document.activeElement).not.toBe(identifier)
  })
})

function contentRightOf(row: HTMLElement): number {
  const rowBox = row.getBoundingClientRect()
  return rowBox.right - Number.parseFloat(getComputedStyle(row).paddingRight)
}
