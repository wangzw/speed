import { describe, expect, it, vi } from 'vitest'
import { act, screen } from '@testing-library/react'
import { userEvent } from 'vitest/browser'
import { waitForCondition } from '@speed/test-utils/wait'
import { AuthorizeConsentScreen } from './AuthorizeConsentScreen.js'
import type {
  AuthorizeOperations,
  AuthorizeRequestSummary,
} from './index.js'
import { renderWithProviders } from '../test-utils/render.js'
import enUS from './locales/en-US.json' with { type: 'json' }

const REDIRECT_TO = 'https://app.example.com/callback?code=abc'

const SUMMARY: AuthorizeRequestSummary = {
  client: { id: 'client-1', name: 'Acme CLI', selfDescribed: false },
  redirectHost: 'app.example.com',
  tenants: ['Acme', 'Beta'],
}

const ONE_TENANT: AuthorizeRequestSummary = {
  ...SUMMARY,
  tenants: ['Acme'],
}

function operations(
  overrides: Partial<AuthorizeOperations> = {},
): AuthorizeOperations {
  return {
    readRequest: () => Promise.resolve(SUMMARY),
    decide: () => Promise.resolve({ redirectTo: REDIRECT_TO }),
    ...overrides,
  }
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((settle, fail) => {
    resolve = settle
    reject = fail
  })
  return { promise, resolve, reject }
}

describe('AuthorizeConsentScreen in Chromium', () => {
  it('operates the scope radios with the arrow keys and selects one with Space', async () => {
    const decide = vi.fn(() => Promise.resolve({ redirectTo: REDIRECT_TO }))
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ decide })}
        onRedirect={() => undefined}
      />,
      { language: 'en-US' },
    )
    const acme = await screen.findByRole('radio', { name: 'Acme' })
    const beta = screen.getByRole('radio', { name: 'Beta' })
    const approve = screen.getByRole('button', {
      name: enUS.authorize.approve,
    })

    acme.focus()
    expect(acme).toHaveFocus()
    await userEvent.keyboard(' ')
    expect(acme).toBeChecked()
    expect(approve).not.toHaveAttribute('aria-disabled', 'true')

    await userEvent.keyboard('{ArrowDown}')
    await waitForCondition(() => expect(beta).toHaveFocus())
    expect(beta).toBeChecked()
    expect(acme).not.toBeChecked()

    await userEvent.click(approve)
    expect(decide).toHaveBeenCalledWith('req-1', 'approve', 'Beta')
  })

  it('keeps the unavailable approve button in the tab order and refuses its activation', async () => {
    const decide = vi.fn(() => Promise.resolve({ redirectTo: REDIRECT_TO }))
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ decide })}
        onRedirect={() => undefined}
      />,
      { language: 'en-US' },
    )
    const acme = await screen.findByRole('radio', { name: 'Acme' })
    const deny = screen.getByRole('button', { name: enUS.authorize.deny })
    const approve = screen.getByRole('button', {
      name: enUS.authorize.approve,
    })
    expect(approve).toHaveAttribute('aria-disabled', 'true')

    await userEvent.tab()
    expect(acme).toHaveFocus()
    await userEvent.tab()
    expect(deny).toHaveFocus()
    await userEvent.tab()
    expect(approve).toHaveFocus()

    await userEvent.keyboard('{Enter}')
    await userEvent.keyboard(' ')
    expect(decide).not.toHaveBeenCalled()
    expect(approve).toHaveFocus()
  })

  it('keeps both actions focusable and busy while a decision is in flight', async () => {
    const pending = deferred<{ redirectTo: string }>()
    const decide = vi.fn(() => pending.promise)
    const onRedirect = vi.fn()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide,
        })}
        onRedirect={onRedirect}
      />,
      { language: 'en-US' },
    )
    const approve = await screen.findByRole('button', {
      name: enUS.authorize.approve,
    })
    const deny = screen.getByRole('button', { name: enUS.authorize.deny })

    await userEvent.click(approve)
    expect(approve).toHaveFocus()
    expect(approve).toHaveAttribute('aria-busy', 'true')
    expect(deny).toHaveAttribute('aria-busy', 'true')
    for (const name of ['Acme', enUS.authorize.tenants.unrestricted]) {
      expect(screen.getByRole('radio', { name })).toHaveAttribute(
        'aria-disabled',
        'true',
      )
    }

    await userEvent.tab({ shift: true })
    expect(deny).toHaveFocus()
    await userEvent.keyboard('{Enter}')
    await userEvent.keyboard(' ')
    expect(decide).toHaveBeenCalledTimes(1)

    await act(async () => {
      pending.resolve({ redirectTo: REDIRECT_TO })
    })
    await waitForCondition(() =>
      expect(onRedirect).toHaveBeenCalledWith(REDIRECT_TO),
    )
    expect(deny).toHaveFocus()
  })

  it('freezes the scope selection while a decision runs and keeps it for a retry', async () => {
    const first = deferred<{ redirectTo: string }>()
    const second = deferred<{ redirectTo: string }>()
    const decide = vi
      .fn<AuthorizeOperations['decide']>()
      .mockImplementationOnce(() => first.promise)
      .mockImplementationOnce(() => second.promise)
    const onRedirect = vi.fn()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ decide })}
        onRedirect={onRedirect}
      />,
      { language: 'en-US' },
    )
    const acme = await screen.findByRole('radio', { name: 'Acme' })
    const beta = screen.getByRole('radio', { name: 'Beta' })
    const approve = screen.getByRole('button', {
      name: enUS.authorize.approve,
    })
    await userEvent.click(acme)
    expect(acme).toBeChecked()
    await userEvent.click(approve)
    expect(decide).toHaveBeenCalledTimes(1)

    acme.focus()
    await userEvent.keyboard('{ArrowDown}')
    await waitForCondition(() => expect(beta).toHaveFocus())
    await userEvent.keyboard(' ')
    expect(acme).toBeChecked()
    expect(beta).not.toBeChecked()

    await act(async () => {
      first.reject({ status: 400, code: 'authn.authorize_tenant_invalid' })
    })
    expect(await screen.findByRole('alert')).toHaveTextContent(
      enUS.errors.authn.authorize_tenant_invalid,
    )
    await userEvent.click(approve)
    expect(decide).toHaveBeenCalledTimes(2)
    expect(decide).toHaveBeenLastCalledWith('req-1', 'approve', 'Acme')
    await act(async () => {
      second.resolve({ redirectTo: REDIRECT_TO })
    })
    await waitForCondition(() =>
      expect(onRedirect).toHaveBeenCalledWith(REDIRECT_TO),
    )
  })

  it('moves focus to the terminal heading when the decision answers 404', async () => {
    const pending = deferred<{ redirectTo: string }>()
    const decide = vi.fn(() => pending.promise)
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide,
        })}
        onRedirect={() => undefined}
      />,
      { language: 'en-US' },
    )
    await userEvent.click(
      await screen.findByRole('button', { name: enUS.authorize.approve }),
    )
    await act(async () => {
      pending.reject({
        status: 404,
        code: 'authn.authorize_request_invalid',
      })
    })

    const heading = await screen.findByRole('heading', {
      name: enUS.authorize.requestInvalid.title,
    })
    await waitForCondition(() => expect(heading).toHaveFocus())
    expect(heading).toHaveAttribute('tabindex', '-1')
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })

  it('lands focus on the terminal heading of the unknown-client path', async () => {
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations()}
        initialError="authn.client_unknown"
        onRedirect={() => undefined}
      />,
      { language: 'en-US' },
    )
    const heading = screen.getByRole('heading', {
      name: enUS.authorize.clientUnknown.title,
    })
    await waitForCondition(() => expect(heading).toHaveFocus())
  })

  it('moves focus to the terminal heading when the read answers 404', async () => {
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () =>
            Promise.reject({
              status: 404,
              code: 'authn.authorize_request_invalid',
            }),
        })}
        onRedirect={() => undefined}
      />,
      { language: 'en-US' },
    )
    const heading = await screen.findByRole('heading', {
      name: enUS.authorize.requestInvalid.title,
    })
    await waitForCondition(() => expect(heading).toHaveFocus())
  })
})
