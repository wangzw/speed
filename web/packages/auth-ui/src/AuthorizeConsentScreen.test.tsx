import { useLayoutEffect } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { act, configure, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { buttonClasses } from '@mui/material/Button'
import { ownDeclarationsOf } from '@speed/test-utils/emitted-css'
import { AuthorizeConsentScreen } from './AuthorizeConsentScreen.js'
import type {
  AuthorizeConsentScreenProps,
  AuthorizeDecision,
  AuthorizeOperations,
  AuthorizeRequestSummary,
} from './index.js'
import * as entry from './index.js'
import { renderWithProviders } from '../test-utils/render.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }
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

const NO_TENANT: AuthorizeRequestSummary = {
  ...SUMMARY,
  tenants: [],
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
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((settle, fail) => {
    resolve = settle
    reject = fail
  })
  return { promise, resolve, reject }
}

function clientLine(bundle: typeof zhCN | typeof enUS, name: string): string {
  return bundle.authorize.clientName.replace('{{name}}', name)
}

/** Clicks approve in the layout phase of the render that first sees `req-2`,
 * before the screen's read effect for it runs. */
function ApproveOnRequestChange({
  request,
}: {
  readonly request: string
}): null {
  useLayoutEffect(() => {
    if (request !== 'req-2') {
      return
    }
    const approve = screen.queryByRole('button', {
      name: zhCN.authorize.approve,
    })
    if (approve !== null) {
      approve.click()
    }
  }, [request])
  return null
}

function redirectLine(
  bundle: typeof zhCN | typeof enUS,
  host: string,
): string {
  return bundle.authorize.redirectHost.replace('{{host}}', host)
}

describe('AuthorizeConsentScreen', () => {
  it('ends at the unknown-client terminal without reading or offering a decision', async () => {
    const readRequest = vi.fn(
      () => Promise.resolve(SUMMARY),
    )
    const decide = vi.fn(() => Promise.resolve({ redirectTo: REDIRECT_TO }))
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ readRequest, decide })}
        initialError="authn.client_unknown"
        onRedirect={() => undefined}
      />,
    )
    expect(
      screen.getByRole('heading', {
        name: zhCN.authorize.clientUnknown.title,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.authorize.clientUnknown.description),
    ).toBeInTheDocument()
    expect(readRequest).not.toHaveBeenCalled()
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
    await expectNoAxeViolations()
  })

  it('ends at the redirect-mismatch terminal in the active language', async () => {
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations()}
        initialError="authn.redirect_uri_mismatch"
        onRedirect={() => undefined}
      />,
      { language: 'en-US' },
    )
    expect(
      screen.getByRole('heading', {
        name: enUS.authorize.redirectMismatch.title,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByText(enUS.authorize.redirectMismatch.description),
    ).toBeInTheDocument()
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })

  it('falls back to the generic failure text for an unlisted initial error', () => {
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations()}
        initialError="authn.unlisted_failure"
        onRedirect={() => undefined}
      />,
    )
    expect(
      screen.getByRole('heading', { name: zhCN.authorize.error.title }),
    ).toBeInTheDocument()
    expect(screen.getByRole('alert')).toHaveTextContent(zhCN.errors.unknown)
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })

  it('reads the request once and announces the read with a status notice', async () => {
    const read = deferred<AuthorizeRequestSummary>()
    const readRequest = vi.fn(() => read.promise)
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ readRequest })}
        onRedirect={() => undefined}
      />,
    )
    expect(screen.getByRole('status')).toHaveTextContent(
      zhCN.authorize.loading,
    )
    expect(readRequest).toHaveBeenCalledTimes(1)
    expect(readRequest).toHaveBeenCalledWith('req-1')
    await act(async () => {
      read.resolve(SUMMARY)
    })
    expect(
      await screen.findByText(clientLine(zhCN, 'Acme CLI')),
    ).toBeInTheDocument()
    expect(screen.queryByText(zhCN.authorize.loading)).not.toBeInTheDocument()
  })

  it('shows the client, its redirect host and the registration marker', async () => {
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations()}
        onRedirect={() => undefined}
      />,
    )
    expect(
      await screen.findByText(clientLine(zhCN, 'Acme CLI')),
    ).toBeInTheDocument()
    expect(
      screen.getByText(redirectLine(zhCN, 'app.example.com')),
    ).toBeInTheDocument()
    expect(screen.getByText(zhCN.authorize.registered)).toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.authorize.selfDescribedNote),
    ).not.toBeInTheDocument()
    await expectNoAxeViolations()
  })

  it('marks a self-described client and explains the unregistered name', async () => {
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () =>
            Promise.resolve({
              ...SUMMARY,
              client: { ...SUMMARY.client, selfDescribed: true },
            }),
        })}
        onRedirect={() => undefined}
      />,
      { language: 'en-US' },
    )
    expect(
      await screen.findByText(clientLine(enUS, 'Acme CLI')),
    ).toBeInTheDocument()
    expect(screen.getByText(enUS.authorize.selfDescribed)).toBeInTheDocument()
    expect(
      screen.getByText(enUS.authorize.selfDescribedNote),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(enUS.authorize.registered),
    ).not.toBeInTheDocument()
  })

  it('leaves the scope unselected and approval unavailable when several tenants exist', async () => {
    const user = userEvent.setup()
    const decide = vi.fn(() => Promise.resolve({ redirectTo: REDIRECT_TO }))
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ decide })}
        onRedirect={() => undefined}
      />,
    )
    expect(
      await screen.findByRole('radiogroup', {
        name: zhCN.authorize.tenants.legend,
      }),
    ).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'Acme' })).not.toBeChecked()
    expect(screen.getByRole('radio', { name: 'Beta' })).not.toBeChecked()
    expect(
      screen.getByRole('radio', { name: zhCN.authorize.tenants.unrestricted }),
    ).not.toBeChecked()
    const approve = screen.getByRole('button', {
      name: zhCN.authorize.approve,
    })
    expect(approve).toHaveAttribute('aria-disabled', 'true')
    expect(
      screen.getByRole('button', { name: zhCN.authorize.deny }),
    ).not.toHaveAttribute('aria-disabled', 'true')

    await user.click(screen.getByRole('radio', { name: 'Beta' }))
    expect(approve).not.toHaveAttribute('aria-disabled', 'true')
    await user.click(approve)
    expect(decide).toHaveBeenCalledWith('req-1', 'approve', 'Beta')
  })

  it('preselects the only tenant and approves within it', async () => {
    const user = userEvent.setup()
    const decide = vi.fn(() => Promise.resolve({ redirectTo: REDIRECT_TO }))
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide,
        })}
        onRedirect={() => undefined}
      />,
    )
    expect(
      await screen.findByRole('radio', { name: 'Acme' }),
    ).toBeChecked()
    await user.click(
      screen.getByRole('button', { name: zhCN.authorize.approve }),
    )
    expect(decide).toHaveBeenCalledWith('req-1', 'approve', 'Acme')
  })

  it('approves unrestricted when the viewer chooses no organization', async () => {
    const user = userEvent.setup()
    const decide = vi.fn(() => Promise.resolve({ redirectTo: REDIRECT_TO }))
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ decide })}
        onRedirect={() => undefined}
      />,
    )
    await screen.findByRole('radiogroup', {
      name: zhCN.authorize.tenants.legend,
    })
    await user.click(
      screen.getByRole('radio', { name: zhCN.authorize.tenants.unrestricted }),
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.authorize.approve }),
    )
    expect(decide).toHaveBeenCalledWith('req-1', 'approve')
  })

  it('omits the scope group and approves unrestricted when the viewer has no tenant', async () => {
    const user = userEvent.setup()
    const decide = vi.fn(() => Promise.resolve({ redirectTo: REDIRECT_TO }))
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(NO_TENANT),
          decide,
        })}
        onRedirect={() => undefined}
      />,
    )
    expect(
      await screen.findByText(clientLine(zhCN, 'Acme CLI')),
    ).toBeInTheDocument()
    expect(screen.queryByRole('radiogroup')).not.toBeInTheDocument()
    await user.click(
      screen.getByRole('button', { name: zhCN.authorize.approve }),
    )
    expect(decide).toHaveBeenCalledWith('req-1', 'approve')
  })

  it('denies without carrying the selected organization', async () => {
    const user = userEvent.setup()
    const decide = vi.fn(() => Promise.resolve({ redirectTo: REDIRECT_TO }))
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ decide })}
        onRedirect={() => undefined}
      />,
    )
    await screen.findByRole('radiogroup', {
      name: zhCN.authorize.tenants.legend,
    })
    await user.click(screen.getByRole('radio', { name: 'Beta' }))
    await user.click(
      screen.getByRole('button', { name: zhCN.authorize.deny }),
    )
    expect(decide).toHaveBeenCalledWith('req-1', 'deny')
  })

  it('keeps both buttons focused, unavailable and busy while the decision runs', async () => {
    const pending = deferred<{ redirectTo: string }>()
    const decide = vi.fn(() => pending.promise)
    const onRedirect = vi.fn()
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide,
        })}
        onRedirect={onRedirect}
      />,
    )
    const approve = await screen.findByRole('button', {
      name: zhCN.authorize.approve,
    })
    const deny = screen.getByRole('button', { name: zhCN.authorize.deny })
    await user.click(approve)
    expect(approve).toHaveFocus()
    expect(approve).toHaveAttribute('aria-disabled', 'true')
    expect(approve).toHaveAttribute('aria-busy', 'true')
    expect(deny).toHaveAttribute('aria-disabled', 'true')
    expect(deny).toHaveAttribute('aria-busy', 'true')
    await user.click(deny)
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(decide).toHaveBeenCalledTimes(1)
    await act(async () => {
      pending.resolve({ redirectTo: REDIRECT_TO })
    })
    expect(onRedirect).toHaveBeenCalledWith(REDIRECT_TO)
  })

  it('keeps a decision in flight when the host hands over new operations', async () => {
    const pending = deferred<{ redirectTo: string }>()
    const decide = vi.fn(() => pending.promise)
    const onRedirect = vi.fn()
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide,
        })}
        onRedirect={onRedirect}
      />,
    )
    const approve = await screen.findByRole('button', {
      name: zhCN.authorize.approve,
    })
    await user.click(approve)
    const secondRead = vi.fn(() => Promise.resolve(ONE_TENANT))
    view.rerender(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ readRequest: secondRead, decide })}
        onRedirect={onRedirect}
      />,
    )
    expect(secondRead).not.toHaveBeenCalled()
    expect(decide).toHaveBeenCalledTimes(1)
    expect(approve).toHaveFocus()
    expect(approve).toHaveAttribute('aria-disabled', 'true')
    expect(
      screen.getByRole('button', { name: zhCN.authorize.deny }),
    ).toHaveAttribute('aria-disabled', 'true')
    await act(async () => {
      pending.resolve({ redirectTo: REDIRECT_TO })
    })
    expect(onRedirect).toHaveBeenCalledTimes(1)
  })

  it('does not reopen a settled decision when the host hands over new operations', async () => {
    const onRedirect = vi.fn()
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
        })}
        onRedirect={onRedirect}
      />,
    )
    const approve = await screen.findByRole('button', {
      name: zhCN.authorize.approve,
    })
    await user.click(approve)
    await waitFor(() => expect(onRedirect).toHaveBeenCalledTimes(1))
    const secondRead = vi.fn(() => Promise.resolve(ONE_TENANT))
    view.rerender(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ readRequest: secondRead })}
        onRedirect={onRedirect}
      />,
    )
    expect(secondRead).not.toHaveBeenCalled()
    expect(approve).toHaveFocus()
    expect(approve).toHaveAttribute('aria-disabled', 'true')
    expect(
      screen.getByRole('button', { name: zhCN.authorize.deny }),
    ).toHaveAttribute('aria-disabled', 'true')
    expect(screen.getByRole('status')).toHaveTextContent(
      zhCN.authorize.redirecting,
    )
    await user.click(approve)
    await user.keyboard('{Enter}')
    expect(onRedirect).toHaveBeenCalledTimes(1)
  })

  it('discards a decision outcome that lands after the request changed', async () => {
    const firstRead = deferred<AuthorizeRequestSummary>()
    const secondRead = deferred<AuthorizeRequestSummary>()
    const decision = deferred<{ redirectTo: string }>()
    const readRequest = vi.fn((request: string) =>
      request === 'req-1' ? firstRead.promise : secondRead.promise,
    )
    const decide = vi.fn(() => decision.promise)
    const onRedirect = vi.fn()
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ readRequest, decide })}
        onRedirect={onRedirect}
      />,
    )
    await act(async () => {
      firstRead.resolve(ONE_TENANT)
    })
    await user.click(
      screen.getByRole('button', { name: zhCN.authorize.approve }),
    )
    expect(decide).toHaveBeenCalledWith('req-1', 'approve', 'Acme')
    view.rerender(
      <AuthorizeConsentScreen
        request="req-2"
        operations={operations({ readRequest, decide })}
        onRedirect={onRedirect}
      />,
    )
    await act(async () => {
      secondRead.resolve(ONE_TENANT)
    })
    await act(async () => {
      decision.resolve({ redirectTo: REDIRECT_TO })
    })
    expect(onRedirect).not.toHaveBeenCalled()
    expect(screen.getByRole('status')).toBeEmptyDOMElement()
    expect(
      screen.getByRole('button', { name: zhCN.authorize.approve }),
    ).not.toHaveAttribute('aria-disabled', 'true')
  })

  it('discards a decision outcome that lands after the request was replaced and restored', async () => {
    const reads: Array<ReturnType<typeof deferred<AuthorizeRequestSummary>>> = []
    const readRequest = vi.fn(() => {
      const read = deferred<AuthorizeRequestSummary>()
      reads.push(read)
      return read.promise
    })
    const decision = deferred<{ redirectTo: string }>()
    const decide = vi.fn(() => decision.promise)
    const onRedirect = vi.fn()
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ readRequest, decide })}
        onRedirect={onRedirect}
      />,
    )
    await act(async () => {
      reads[0]?.resolve(ONE_TENANT)
    })
    await user.click(
      await screen.findByRole('button', { name: zhCN.authorize.approve }),
    )
    expect(decide).toHaveBeenCalledTimes(1)
    for (const request of ['req-2', 'req-1']) {
      view.rerender(
        <AuthorizeConsentScreen
          request={request}
          operations={operations({ readRequest, decide })}
          onRedirect={onRedirect}
        />,
      )
      await act(async () => {
        reads[reads.length - 1]?.resolve(ONE_TENANT)
      })
    }
    expect(decide).toHaveBeenCalledTimes(1)
    await act(async () => {
      decision.resolve({ redirectTo: REDIRECT_TO })
    })
    expect(onRedirect).not.toHaveBeenCalled()
  })

  it('discards a failed decision that lands after the request was replaced and restored', async () => {
    const reads: Array<ReturnType<typeof deferred<AuthorizeRequestSummary>>> = []
    const readRequest = vi.fn(() => {
      const read = deferred<AuthorizeRequestSummary>()
      reads.push(read)
      return read.promise
    })
    const decision = deferred<{ redirectTo: string }>()
    const decide = vi.fn(() => decision.promise)
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ readRequest, decide })}
        onRedirect={() => undefined}
      />,
    )
    await act(async () => {
      reads[0]?.resolve(ONE_TENANT)
    })
    await user.click(
      await screen.findByRole('button', { name: zhCN.authorize.approve }),
    )
    expect(decide).toHaveBeenCalledTimes(1)
    for (const request of ['req-2', 'req-1']) {
      view.rerender(
        <AuthorizeConsentScreen
          request={request}
          operations={operations({ readRequest, decide })}
          onRedirect={() => undefined}
        />,
      )
      await act(async () => {
        reads[reads.length - 1]?.resolve(ONE_TENANT)
      })
    }
    await act(async () => {
      decision.reject({
        status: 404,
        code: 'authn.authorize_request_invalid',
      })
    })
    expect(
      screen.queryByRole('heading', {
        name: zhCN.authorize.requestInvalid.title,
      }),
    ).not.toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: zhCN.authorize.approve }),
    ).not.toHaveAttribute('aria-disabled', 'true')
  })

  it('sends the decision for the request the screen read, not a newer prop', async () => {
    const decide = vi.fn(() => Promise.resolve({ redirectTo: REDIRECT_TO }))
    const view = renderWithProviders(
      <>
        <AuthorizeConsentScreen
          request="req-1"
          operations={operations({
            readRequest: () => Promise.resolve(ONE_TENANT),
            decide,
          })}
          onRedirect={() => undefined}
        />
        <ApproveOnRequestChange request="req-1" />
      </>,
    )
    await screen.findByRole('button', { name: zhCN.authorize.approve })
    await act(async () => {
      view.rerender(
        <>
          <AuthorizeConsentScreen
            request="req-2"
            operations={operations({
              readRequest: () => Promise.resolve(ONE_TENANT),
              decide,
            })}
            onRedirect={() => undefined}
          />
          <ApproveOnRequestChange request="req-2" />
        </>,
      )
    })
    expect(decide).toHaveBeenCalledTimes(1)
    expect(decide).toHaveBeenCalledWith('req-1', 'approve', 'Acme')
  })

  it('discards a decision outcome that lands after the screen unmounted', async () => {
    const pending = deferred<{ redirectTo: string }>()
    const decide = vi.fn(() => pending.promise)
    const onRedirect = vi.fn()
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide,
        })}
        onRedirect={onRedirect}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.authorize.approve }),
    )
    view.unmount()
    await act(async () => {
      pending.resolve({ redirectTo: REDIRECT_TO })
    })
    expect(onRedirect).not.toHaveBeenCalled()
  })

  it('discards a decision outcome that lands after an initial error appeared', async () => {
    const pending = deferred<{ redirectTo: string }>()
    const decide = vi.fn(() => pending.promise)
    const onRedirect = vi.fn()
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide,
        })}
        onRedirect={onRedirect}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.authorize.approve }),
    )
    view.rerender(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide,
        })}
        initialError="authn.client_unknown"
        onRedirect={onRedirect}
      />,
    )
    expect(
      screen.getByRole('heading', {
        name: zhCN.authorize.clientUnknown.title,
      }),
    ).toBeInTheDocument()
    await act(async () => {
      pending.resolve({ redirectTo: REDIRECT_TO })
    })
    expect(onRedirect).not.toHaveBeenCalled()
    expect(
      screen.getByRole('heading', {
        name: zhCN.authorize.clientUnknown.title,
      }),
    ).toBeInTheDocument()
  })

  it('keeps the initial-error terminal when a decision failure lands after it appeared', async () => {
    const pending = deferred<{ redirectTo: string }>()
    const decide = vi.fn(() => pending.promise)
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide,
        })}
        onRedirect={() => undefined}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.authorize.approve }),
    )
    view.rerender(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide,
        })}
        initialError="authn.client_unknown"
        onRedirect={() => undefined}
      />,
    )
    expect(
      screen.getByRole('heading', {
        name: zhCN.authorize.clientUnknown.title,
      }),
    ).toBeInTheDocument()
    await act(async () => {
      pending.reject({
        status: 404,
        code: 'authn.authorize_request_invalid',
      })
    })
    expect(
      screen.getByRole('heading', {
        name: zhCN.authorize.clientUnknown.title,
      }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('heading', {
        name: zhCN.authorize.requestInvalid.title,
      }),
    ).not.toBeInTheDocument()
  })

  it('delivers a late decision outcome to the latest redirect callback', async () => {
    const pending = deferred<{ redirectTo: string }>()
    const decide = vi.fn(() => pending.promise)
    const firstRedirect = vi.fn()
    const latestRedirect = vi.fn()
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide,
        })}
        onRedirect={firstRedirect}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.authorize.approve }),
    )
    view.rerender(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide,
        })}
        onRedirect={latestRedirect}
      />,
    )
    await act(async () => {
      pending.resolve({ redirectTo: REDIRECT_TO })
    })
    expect(latestRedirect).toHaveBeenCalledWith(REDIRECT_TO)
    expect(firstRedirect).not.toHaveBeenCalled()
  })

  it('contains a throwing redirect callback without undoing the decision', async () => {
    const onRedirect = vi.fn(() => {
      throw new Error('host navigation failed')
    })
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
        })}
        onRedirect={onRedirect}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.authorize.approve }),
    )
    await waitFor(() => expect(onRedirect).toHaveBeenCalledTimes(1))
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(screen.getByRole('status')).toHaveTextContent(
      zhCN.authorize.redirecting,
    )
    expect(
      screen.getByRole('button', { name: zhCN.authorize.approve }),
    ).toHaveAttribute('aria-disabled', 'true')
  })

  it('ends at the request-invalid terminal when a read answers 404', async () => {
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
    )
    expect(
      await screen.findByRole('heading', {
        name: zhCN.authorize.requestInvalid.title,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.authorize.requestInvalid.description),
    ).toBeInTheDocument()
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
    await expectNoAxeViolations()
  })

  it('offers the host home page as the terminal way on when the host gives one', async () => {
    const onHome = vi.fn()
    const user = userEvent.setup()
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
        onHome={onHome}
      />,
    )
    await screen.findByRole('heading', {
      name: zhCN.authorize.requestInvalid.title,
    })
    const home = screen.getByRole('button', { name: zhCN.authorize.home })
    expect(home).toHaveClass(buttonClasses.contained)
    expect(ownDeclarationsOf(home)).toContain('width:100%')

    await user.click(home)
    expect(onHome).toHaveBeenCalledTimes(1)
  })

  it('keeps the terminal on screen when the host home callback throws', async () => {
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        initialError="authn.client_unknown"
        operations={operations()}
        onRedirect={() => undefined}
        onHome={() => {
          throw new Error('host navigation failed')
        }}
      />,
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.authorize.home }),
    )
    expect(
      screen.getByRole('heading', { name: zhCN.authorize.clientUnknown.title }),
    ).toBeInTheDocument()
  })

  it('treats an impersonated read answered 401 as the cannot-approve terminal', async () => {
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () =>
            Promise.reject({ status: 401, code: 'client.http.401' }),
        })}
        onRedirect={() => undefined}
      />,
    )
    expect(
      await screen.findByRole('heading', {
        name: zhCN.authorize.cannotApprove.title,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.authorize.cannotApprove.description),
    ).toBeInTheDocument()
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('ends at the cannot-approve terminal for a 403 browser-session refusal', async () => {
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () =>
            Promise.reject({
              status: 403,
              code: 'authn.browser_session_required',
            }),
        })}
        onRedirect={() => undefined}
      />,
    )
    expect(
      await screen.findByRole('heading', {
        name: zhCN.authorize.cannotApprove.title,
      }),
    ).toBeInTheDocument()
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })

  it('ends at the unknown-client terminal when a read answers its code', async () => {
    const onRedirect = vi.fn()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () =>
            Promise.reject({ status: 400, code: 'authn.client_unknown' }),
        })}
        onRedirect={onRedirect}
      />,
    )
    const heading = await screen.findByRole('heading', {
      name: zhCN.authorize.clientUnknown.title,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
    expect(onRedirect).not.toHaveBeenCalled()
  })

  it('ends at the redirect-mismatch terminal when a read answers its code', async () => {
    const onRedirect = vi.fn()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () =>
            Promise.reject({ status: 400, code: 'authn.redirect_uri_mismatch' }),
        })}
        onRedirect={onRedirect}
      />,
    )
    const heading = await screen.findByRole('heading', {
      name: zhCN.authorize.redirectMismatch.title,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
    expect(onRedirect).not.toHaveBeenCalled()
  })

  it('ends at the cannot-approve terminal when a decision answers 401', async () => {
    const onRedirect = vi.fn()
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide: () =>
            Promise.reject({ status: 401, code: 'client.http.401' }),
        })}
        onRedirect={onRedirect}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.authorize.approve }),
    )
    const heading = await screen.findByRole('heading', {
      name: zhCN.authorize.cannotApprove.title,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
    expect(onRedirect).not.toHaveBeenCalled()
  })

  it('ends at the unknown-client terminal when a decision answers its code', async () => {
    const onRedirect = vi.fn()
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide: () =>
            Promise.reject({ status: 400, code: 'authn.client_unknown' }),
        })}
        onRedirect={onRedirect}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.authorize.approve }),
    )
    const heading = await screen.findByRole('heading', {
      name: zhCN.authorize.clientUnknown.title,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
    expect(onRedirect).not.toHaveBeenCalled()
  })

  it('ends at the redirect-mismatch terminal when a decision answers its code', async () => {
    const onRedirect = vi.fn()
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide: () =>
            Promise.reject({
              status: 400,
              code: 'authn.redirect_uri_mismatch',
            }),
        })}
        onRedirect={onRedirect}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.authorize.approve }),
    )
    const heading = await screen.findByRole('heading', {
      name: zhCN.authorize.redirectMismatch.title,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
    expect(onRedirect).not.toHaveBeenCalled()
  })

  it('ends at the request-invalid terminal when a decision answers 404', async () => {
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide: () =>
            Promise.reject({
              status: 404,
              code: 'authn.authorize_request_invalid',
            }),
        })}
        onRedirect={() => undefined}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.authorize.approve }),
    )
    expect(
      await screen.findByRole('heading', {
        name: zhCN.authorize.requestInvalid.title,
      }),
    ).toBeInTheDocument()
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })

  it('explains an unavailable organization and keeps the selection retryable', async () => {
    const decide = vi.fn(() =>
      Promise.reject({
        status: 400,
        code: 'authn.authorize_tenant_invalid',
      }),
    )
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide,
        })}
        onRedirect={() => undefined}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.authorize.approve }),
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.authorize_tenant_invalid,
    )
    expect(screen.getByRole('radio', { name: 'Acme' })).toBeChecked()
    expect(
      screen.getByRole('button', { name: zhCN.authorize.approve }),
    ).not.toHaveAttribute('aria-disabled', 'true')
    expect(
      screen.getByRole('button', { name: zhCN.authorize.deny }),
    ).not.toHaveAttribute('aria-disabled', 'true')
  })

  it('renders a read failure with a retry that reads again', async () => {
    let reads = 0
    const readRequest = vi.fn(() => {
      reads += 1
      return reads === 1
        ? Promise.reject({ status: 503, code: 'authn.unavailable' })
        : Promise.resolve(ONE_TENANT)
    })
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ readRequest })}
        onRedirect={() => undefined}
      />,
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.unavailable,
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.authorize.retry }),
    )
    expect(
      await screen.findByText(clientLine(zhCN, 'Acme CLI')),
    ).toBeInTheDocument()
    expect(readRequest).toHaveBeenCalledTimes(2)
  })

  it('keeps the retry control focused and busy through a retried read that fails again', async () => {
    const second = deferred<AuthorizeRequestSummary>()
    let reads = 0
    const readRequest = vi.fn(() => {
      reads += 1
      return reads === 1
        ? Promise.reject({ status: 503, code: 'authn.unavailable' })
        : second.promise
    })
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ readRequest })}
        onRedirect={() => undefined}
      />,
    )
    const retry = await screen.findByRole('button', {
      name: zhCN.authorize.retry,
    })
    await user.click(retry)
    expect(readRequest).toHaveBeenCalledTimes(2)
    expect(retry).toBeInTheDocument()
    expect(retry).toHaveFocus()
    expect(retry).toHaveAttribute('aria-busy', 'true')
    expect(retry).toHaveAttribute('aria-disabled', 'true')
    await user.click(retry)
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(readRequest).toHaveBeenCalledTimes(2)
    await act(async () => {
      second.reject({ status: 503, code: 'authn.unavailable' })
    })
    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.unavailable,
    )
    expect(retry).toBeInTheDocument()
    expect(retry).toHaveFocus()
  })

  it('keeps the retry control busy and unavailable while the retried read never resolves', async () => {
    const second = deferred<AuthorizeRequestSummary>()
    let reads = 0
    const readRequest = vi.fn(() => {
      reads += 1
      return reads === 1
        ? Promise.reject({ status: 503, code: 'authn.unavailable' })
        : second.promise
    })
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ readRequest })}
        onRedirect={() => undefined}
      />,
    )
    const retry = await screen.findByRole('button', {
      name: zhCN.authorize.retry,
    })
    await user.click(retry)
    expect(readRequest).toHaveBeenCalledTimes(2)
    expect(retry).toBeInTheDocument()
    expect(retry).toHaveFocus()
    expect(retry).toHaveAttribute('aria-busy', 'true')
    expect(retry).toHaveAttribute('aria-disabled', 'true')
    await user.click(retry)
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(readRequest).toHaveBeenCalledTimes(2)
  })

  it('moves focus to the title when a retried read succeeds', async () => {
    const second = deferred<AuthorizeRequestSummary>()
    let reads = 0
    const readRequest = vi.fn(() => {
      reads += 1
      return reads === 1
        ? Promise.reject({ status: 503, code: 'authn.unavailable' })
        : second.promise
    })
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ readRequest })}
        onRedirect={() => undefined}
      />,
    )
    const retry = await screen.findByRole('button', {
      name: zhCN.authorize.retry,
    })
    await user.click(retry)
    expect(retry).toBeInTheDocument()
    expect(retry).toHaveAttribute('aria-busy', 'true')
    await act(async () => {
      second.resolve(ONE_TENANT)
    })
    const heading = await screen.findByRole('heading', {
      name: zhCN.authorize.title,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(heading).toHaveAttribute('tabindex', '-1')
    expect(
      screen.queryByRole('button', { name: zhCN.authorize.retry }),
    ).not.toBeInTheDocument()
  })

  it('leaves focus where the viewer moved it through a retried read', async () => {
    const second = deferred<AuthorizeRequestSummary>()
    let reads = 0
    const readRequest = vi.fn(() => {
      reads += 1
      return reads === 1
        ? Promise.reject({ status: 503, code: 'authn.unavailable' })
        : second.promise
    })
    const user = userEvent.setup()
    renderWithProviders(
      <>
        <AuthorizeConsentScreen
          request="req-1"
          operations={operations({ readRequest })}
          onRedirect={() => undefined}
        />
        <button type="button">Elsewhere</button>
      </>,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.authorize.retry }),
    )
    const elsewhere = screen.getByRole('button', { name: 'Elsewhere' })
    await user.click(elsewhere)
    expect(elsewhere).toHaveFocus()
    await act(async () => {
      second.resolve(ONE_TENANT)
    })
    const heading = await screen.findByRole('heading', {
      name: zhCN.authorize.title,
    })
    expect(elsewhere).toHaveFocus()
    expect(heading).not.toHaveFocus()
  })

  it('renders a decision failure and restores both actions', async () => {
    const decide = vi.fn(() =>
      Promise.reject({ status: 503, code: 'authn.unavailable' }),
    )
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide,
        })}
        onRedirect={() => undefined}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.authorize.approve }),
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.unavailable,
    )
    expect(
      screen.getByRole('button', { name: zhCN.authorize.approve }),
    ).not.toHaveAttribute('aria-disabled', 'true')
    expect(
      screen.getByRole('button', { name: zhCN.authorize.deny }),
    ).not.toHaveAttribute('aria-disabled', 'true')
  })

  it('falls back to the generic text for an unlisted code on the read', async () => {
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () =>
            Promise.reject({ status: 503, code: 'authn.unlisted_failure' }),
        })}
        onRedirect={() => undefined}
      />,
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.unknown,
    )
    expect(
      screen.getByRole('button', { name: zhCN.authorize.retry }),
    ).toBeInTheDocument()
  })

  it('falls back to the generic text for an unlisted code on the decision', async () => {
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide: () =>
            Promise.reject({ status: 400, code: 'authn.unlisted_failure' }),
        })}
        onRedirect={() => undefined}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.authorize.approve }),
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.unknown,
    )
    expect(
      screen.getByRole('button', { name: zhCN.authorize.approve }),
    ).not.toHaveAttribute('aria-disabled', 'true')
  })

  it('moves focus to the terminal title when a decision answers 404', async () => {
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide: () =>
            Promise.reject({
              status: 404,
              code: 'authn.authorize_request_invalid',
            }),
        })}
        onRedirect={() => undefined}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.authorize.approve }),
    )
    const heading = await screen.findByRole('heading', {
      name: zhCN.authorize.requestInvalid.title,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(document.activeElement).toBe(heading)
  })

  it('moves focus to the terminal title when a decision answers 403', async () => {
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide: () =>
            Promise.reject({
              status: 403,
              code: 'authn.browser_session_required',
            }),
        })}
        onRedirect={() => undefined}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.authorize.approve }),
    )
    const heading = await screen.findByRole('heading', {
      name: zhCN.authorize.cannotApprove.title,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(document.activeElement).toBe(heading)
  })

  it('renders the ready title at the heading level it is given', async () => {
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations()}
        onRedirect={() => undefined}
        headingLevel="h2"
      />,
    )
    expect(
      await screen.findByRole('heading', {
        level: 2,
        name: zhCN.authorize.title,
      }),
    ).toBeInTheDocument()
  })

  it('renders a terminal title at the heading level it is given', () => {
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations()}
        initialError="authn.redirect_uri_mismatch"
        onRedirect={() => undefined}
        headingLevel="h2"
      />,
    )
    expect(
      screen.getByRole('heading', {
        level: 2,
        name: zhCN.authorize.redirectMismatch.title,
      }),
    ).toBeInTheDocument()
  })

  it('renders the read-failure title at the heading level it is given', async () => {
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () =>
            Promise.reject({ status: 503, code: 'authn.unavailable' }),
        })}
        onRedirect={() => undefined}
        headingLevel="h2"
      />,
    )
    expect(
      await screen.findByRole('heading', {
        level: 2,
        name: zhCN.authorize.error.title,
      }),
    ).toBeInTheDocument()
  })

  it('renders the generic terminal title at the heading level it is given', () => {
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations()}
        initialError="authn.unlisted_failure"
        onRedirect={() => undefined}
        headingLevel="h2"
      />,
    )
    expect(
      screen.getByRole('heading', {
        level: 2,
        name: zhCN.authorize.error.title,
      }),
    ).toBeInTheDocument()
  })

  it('ends at the cannot-approve terminal when an approval answers 403', async () => {
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({
          readRequest: () => Promise.resolve(ONE_TENANT),
          decide: () =>
            Promise.reject({
              status: 403,
              code: 'authn.browser_session_required',
            }),
        })}
        onRedirect={() => undefined}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.authorize.approve }),
    )
    expect(
      await screen.findByRole('heading', {
        name: zhCN.authorize.cannotApprove.title,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.authorize.cannotApprove.description),
    ).toBeInTheDocument()
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
    await expectNoAxeViolations()
  })

  it('mounts the decision status region empty before any decision', async () => {
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations()}
        onRedirect={() => undefined}
      />,
    )
    await screen.findByText(clientLine(zhCN, 'Acme CLI'))
    expect(screen.getByRole('status')).toBeEmptyDOMElement()
  })

  it('describes the settled approval with the decided text after a deny without a scope', async () => {
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations()}
        onRedirect={() => undefined}
      />,
    )
    await screen.findByRole('radiogroup', {
      name: zhCN.authorize.tenants.legend,
    })
    await user.click(
      screen.getByRole('button', { name: zhCN.authorize.deny }),
    )
    await waitFor(() =>
      expect(screen.getByRole('status')).toHaveTextContent(
        zhCN.authorize.redirecting,
      ),
    )
    const approve = screen.getByRole('button', {
      name: zhCN.authorize.approve,
    })
    expect(approve).toHaveAccessibleDescription(zhCN.authorize.decided)
    expect(approve).not.toHaveAccessibleDescription(
      zhCN.authorize.tenants.choose,
    )
  })

  it('disables the scope radios while a decision is in flight and after it lands', async () => {
    const pending = deferred<{ redirectTo: string }>()
    const decide = vi.fn(() => pending.promise)
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ decide })}
        onRedirect={() => undefined}
      />,
    )
    await screen.findByRole('radiogroup', {
      name: zhCN.authorize.tenants.legend,
    })
    await user.click(
      screen.getByRole('button', { name: zhCN.authorize.deny }),
    )
    for (const name of [
      'Acme',
      'Beta',
      zhCN.authorize.tenants.unrestricted,
    ]) {
      expect(screen.getByRole('radio', { name })).toHaveAttribute(
        'aria-disabled',
        'true',
      )
    }
    await act(async () => {
      pending.resolve({ redirectTo: REDIRECT_TO })
    })
    await waitFor(() =>
      expect(screen.getByRole('status')).toHaveTextContent(
        zhCN.authorize.redirecting,
      ),
    )
    for (const name of [
      'Acme',
      'Beta',
      zhCN.authorize.tenants.unrestricted,
    ]) {
      expect(screen.getByRole('radio', { name })).toHaveAttribute(
        'aria-disabled',
        'true',
      )
    }
  })

  it('freezes the scope selection while a decision is in flight', async () => {
    const pending = deferred<{ redirectTo: string }>()
    const decide = vi.fn(() => pending.promise)
    const user = userEvent.setup()
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations({ decide })}
        onRedirect={() => undefined}
      />,
    )
    const acme = await screen.findByRole('radio', { name: 'Acme' })
    const beta = screen.getByRole('radio', { name: 'Beta' })
    await user.click(acme)
    expect(acme).toBeChecked()
    await user.click(
      screen.getByRole('button', { name: zhCN.authorize.approve }),
    )
    await user.click(beta)
    expect(acme).toBeChecked()
    expect(beta).not.toBeChecked()
    expect(decide).toHaveBeenCalledTimes(1)
    expect(decide).toHaveBeenCalledWith('req-1', 'approve', 'Acme')
  })

  it('links the organization hint to the scope group', async () => {
    renderWithProviders(
      <AuthorizeConsentScreen
        request="req-1"
        operations={operations()}
        onRedirect={() => undefined}
      />,
    )
    const group = await screen.findByRole('radiogroup', {
      name: zhCN.authorize.tenants.legend,
    })
    expect(group).toHaveAccessibleDescription(
      zhCN.authorize.tenants.hint,
    )
  })

  it('still redirects after StrictMode remounts the effects', async () => {
    const onRedirect = vi.fn()
    const user = userEvent.setup()
    // RTL does not mount a StrictMode root by default.
    configure({ reactStrictMode: true })
    try {
      renderWithProviders(
        <AuthorizeConsentScreen
          request="req-1"
          operations={operations({
            readRequest: () => Promise.resolve(ONE_TENANT),
          })}
          onRedirect={onRedirect}
        />,
      )
      await user.click(
        await screen.findByRole('button', { name: zhCN.authorize.approve }),
      )
      await waitFor(() => expect(onRedirect).toHaveBeenCalledTimes(1))
      expect(onRedirect).toHaveBeenCalledWith(REDIRECT_TO)
    } finally {
      configure({ reactStrictMode: false })
    }
  })

  it('exports the consent screen and its shapes from the package entry', () => {
    const decision: AuthorizeDecision = 'approve'
    const summary: AuthorizeRequestSummary = SUMMARY
    const bound: AuthorizeOperations = operations()
    const props: AuthorizeConsentScreenProps = {
      request: 'req-1',
      operations: bound,
      onRedirect: () => undefined,
    }
    expect(entry.AuthorizeConsentScreen).toBe(AuthorizeConsentScreen)
    expect(decision).toBe('approve')
    expect(summary).toBe(SUMMARY)
    expect(props.request).toBe('req-1')
  })
})
