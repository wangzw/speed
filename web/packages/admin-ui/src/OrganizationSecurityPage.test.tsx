import { act, cleanup, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { getAuthnMfaFactorsQueryKey } from '@speed/api-sdk'
import { restoreRealTimers } from '@speed/test-utils/timers'
import { OrganizationSecurityPage } from './OrganizationSecurityPage.js'
import {
  OrganizationAdminOperationsProvider,
  type AdminTenantSetSettingInput,
  type AdminTenantSetting,
  type AdminTenantSettings,
} from './organization-operations.js'
import type { AdminSsoProvider } from './operations.js'
import { buttonClasses } from '@mui/material/Button'
import { renderWithProviders } from '../test-utils/render.js'
import {
  createAdminOperations,
  makeAdminBackend,
  providerFixture,
} from '../test-utils/operations.js'
import { bindAdminRequest } from '../test-utils/request-rig.js'
import { createStepUpSession } from '../test-utils/session.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import { AdminAccountHrefProvider } from './internal/account-href.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }
import enUS from './locales/en-US.json' with { type: 'json' }

const TENANT = 'acme'

const ACTIVE_FACTOR = {
  id: 'factor-1',
  kind: 'totp',
  label: 'Authenticator app',
  status: 'active',
  created_at: '2026-01-01T00:00:00Z',
}

type FactorRead = readonly unknown[] | 'error' | 'pending'

function fill(template: string, values: Readonly<Record<string, string>>): string {
  let text = template
  for (const [key, value] of Object.entries(values)) {
    text = text.replace(`{{${key}}}`, value)
  }
  return text
}

async function awaitFactorRead(
  queryClient: ReturnType<typeof renderWithProviders>['queryClient'],
  status: 'pending' | 'success' | 'error' = 'success',
): Promise<void> {
  await waitFor(() => {
    expect(
      queryClient.getQueryState(getAuthnMfaFactorsQueryKey())?.status,
    ).toBe(status)
  })
}

const MFA: AdminTenantSetting = {
  key: 'tenant.admission.require-mfa',
  title: 'Require multi-factor authentication',
  description: 'Members must sign in with a second factor.',
  type: 'bool',
  control: 'switch',
  danger: 'critical',
  effect: 'immediate',
  tenant_access: 'read-write',
  effective_value: 'false',
  platform_value: 'false',
  tenant_value: 'false',
  locked_by_platform: false,
  has_row: false,
  source: 'default',
}

const SSO: AdminTenantSetting = {
  key: 'tenant.admission.require-sso',
  title: 'Require enterprise single sign-on',
  description: "Members must sign in through the organization's identity provider.",
  type: 'bool',
  control: 'switch',
  danger: 'critical',
  effect: 'immediate',
  tenant_access: 'read-write',
  effective_value: 'false',
  platform_value: 'false',
  tenant_value: 'false',
  locked_by_platform: false,
  has_row: false,
  source: 'default',
}

function envelope(
  settings: readonly AdminTenantSetting[],
  writable = true,
  readOnlyReason = writable ? '' : 'protected',
): AdminTenantSettings {
  return {
    settings: [...settings],
    writable,
    read_only_reason: readOnlyReason,
  }
}

function renderPage({
  settings = envelope([MFA, SSO]),
  listTenantSettings,
  writeTenantSetting,
  ssoProviders = [],
  listSsoProviders,
  session,
  language = 'zh-CN',
  hasFeature,
  accountHref,
  factors = [ACTIVE_FACTOR],
}: {
  readonly settings?: AdminTenantSettings
  readonly listTenantSettings?: (
    answer: AdminTenantSettings,
  ) => Promise<AdminTenantSettings>
  readonly writeTenantSetting?: (
    input: AdminTenantSetSettingInput,
  ) => Promise<void>
  readonly ssoProviders?: readonly AdminSsoProvider[]
  readonly listSsoProviders?: () => Promise<readonly AdminSsoProvider[]>
  readonly session?: ReturnType<typeof createStepUpSession>
  readonly language?: string
  readonly hasFeature?: (feature: string) => boolean
  readonly accountHref?: string
  readonly factors?: FactorRead
} = {}) {
  const factorCalls = bindAdminRequest((call) => {
    if (call.method === 'GET' && call.path === '/api/v1/auth/factors') {
      if (factors === 'error') {
        throw { status: 503 }
      }
      if (factors === 'pending') {
        return new Promise(() => undefined)
      }
      return { factors }
    }
    throw new Error(`unexpected ${call.method} ${call.path}`)
  })
  const operations = createAdminOperations(
    makeAdminBackend({
      listTenantSettings: () =>
        listTenantSettings === undefined
          ? Promise.resolve(settings)
          : listTenantSettings(settings),
      listSsoProviders:
        listSsoProviders ?? (() => Promise.resolve(ssoProviders)),
      ...(writeTenantSetting === undefined ? {} : { writeTenantSetting }),
    }),
  )
  const page = (
    <OrganizationAdminOperationsProvider operations={operations}>
      <OrganizationSecurityPage tenant={TENANT} />
    </OrganizationAdminOperationsProvider>
  )
  const rendered = renderWithProviders(
    accountHref === undefined ? (
      page
    ) : (
      <AdminAccountHrefProvider accountHref={accountHref}>
        {page}
      </AdminAccountHrefProvider>
    ),
    {
      language,
      ...(session === undefined ? {} : { session }),
      ...(hasFeature === undefined ? {} : { hasFeature }),
    },
  )
  return { ...rendered, factorCalls }
}

describe('OrganizationSecurityPage', () => {
  it('renders the two sign-in policies and no key/value table', async () => {
    renderPage()

    expect(
      await screen.findByRole('heading', {
        level: 3,
        name: MFA.title,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('heading', { level: 3, name: SSO.title }),
    ).toBeInTheDocument()
    expect(screen.getAllByRole('switch')).toHaveLength(2)
    expect(screen.queryByRole('table')).toBeNull()
    expect(
      screen.queryByRole('navigation', { name: zhCN.settings.nav.label }),
    ).toBeNull()
    expect(
      screen.queryByRole('button', { name: zhCN.settings.saveBar.save }),
    ).toBeNull()
    expect(screen.queryByText(MFA.key)).toBeNull()
    expect(screen.queryByText(SSO.key)).toBeNull()
    expect(
      screen.getAllByText(
        new RegExp(zhCN.organization.security.effect.nextSignIn),
      ),
    ).toHaveLength(2)
    expect(
      screen.queryByText(
        new RegExp(zhCN.organization.security.effect.immediate),
      ),
    ).toBeNull()
  })

  it('draws a platform-enforced policy as an enabled switch the tenant cannot move', async () => {
    renderPage({
      settings: envelope([
        {
          ...MFA,
          effective_value: 'true',
          platform_value: 'true',
          locked_by_platform: true,
          source: 'global',
        },
        SSO,
      ]),
    })

    const mfaSwitch = await screen.findByRole('switch', {
      name: zhCN.organization.security.switchAria.replace(
        '{{title}}',
        MFA.title,
      ),
    })
    expect(mfaSwitch).toBeChecked()
    expect(mfaSwitch).toHaveAttribute('aria-disabled', 'true')
    expect(mfaSwitch).toHaveAccessibleDescription(
      zhCN.organization.security.platformLocked,
    )
    expect(
      screen.getByText(zhCN.organization.security.platformLocked),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        zhCN.organization.security.status.platformEnforced,
      ),
    ).toBeInTheDocument()

    expect(screen.queryByRole('dialog')).toBeNull()
  })

  for (const activation of ['a click', 'the space key'] as const) {
    it(`refuses ${activation} on a platform-enforced switch`, async () => {
      const user = userEvent.setup()
      const writes: AdminTenantSetSettingInput[] = []
      renderPage({
        settings: envelope([
          {
            ...MFA,
            danger: '',
            effective_value: 'true',
            platform_value: 'true',
            locked_by_platform: true,
            source: 'global',
          },
        ]),
        writeTenantSetting: (input) => {
          writes.push(input)
          return Promise.resolve()
        },
      })

      const mfaSwitch = await screen.findByRole('switch', {
        name: zhCN.organization.security.switchAria.replace(
          '{{title}}',
          MFA.title,
        ),
      })
      expect(mfaSwitch).toBeChecked()
      expect(mfaSwitch).toHaveAttribute('aria-disabled', 'true')

      if (activation === 'a click') {
        await user.click(mfaSwitch)
      } else {
        mfaSwitch.focus()
        expect(mfaSwitch).toHaveFocus()
        await user.keyboard(' ')
      }
      expect(writes).toHaveLength(0)
      expect(mfaSwitch).toBeChecked()
      expect(screen.queryByRole('dialog')).toBeNull()
    })
  }

  it('asks once before turning a policy off, with the action label in the default tone', async () => {
    const user = userEvent.setup()
    const writes: unknown[] = []
    renderPage({
      settings: envelope([
        {
          ...MFA,
          effective_value: 'true',
          tenant_value: 'true',
          has_row: true,
          source: 'tenant',
        },
      ]),
      writeTenantSetting: (input) => {
        writes.push(input)
        return Promise.resolve()
      },
    })

    const mfaSwitch = await screen.findByRole('switch', {
      name: zhCN.organization.security.switchAria.replace(
        '{{title}}',
        MFA.title,
      ),
    })
    expect(mfaSwitch).toBeChecked()
    await user.click(mfaSwitch)

    const dialog = await screen.findByRole('dialog')
    expect(dialog).toHaveTextContent(zhCN.organization.security.confirm.title.replace('{{title}}', MFA.title))
    expect(writes).toHaveLength(0)

    const confirm = screen.getByRole('button', {
      name: zhCN.organization.security.confirm.confirmLabel,
    })
    expect(confirm).toHaveClass(buttonClasses.colorPrimary)
    expect(confirm).not.toHaveClass(buttonClasses.colorError)
    await user.click(confirm)

    await waitFor(() => expect(writes).toHaveLength(1))
    expect(writes[0]).toEqual({
      tenant: TENANT,
      namespace: 'tenant.admission',
      key: 'require-mfa',
      value: 'false',
    })
    expect(
      await screen.findByText(
        fill(zhCN.organization.security.result.disabled, {
          title: MFA.title,
          effect: zhCN.organization.security.effect.nextSignIn,
        }),
      ),
    ).toBeInTheDocument()
    expect(mfaSwitch).not.toBeChecked()
  })

  it('turns a policy off without a dialog when it declares no danger', async () => {
    const user = userEvent.setup()
    const writes: unknown[] = []
    renderPage({
      settings: envelope([
        {
          ...MFA,
          danger: '',
          effective_value: 'true',
          tenant_value: 'true',
          has_row: true,
          source: 'tenant',
        },
      ]),
      writeTenantSetting: (input) => {
        writes.push(input)
        return Promise.resolve()
      },
    })

    const mfaSwitch = await screen.findByRole('switch', {
      name: zhCN.organization.security.switchAria.replace(
        '{{title}}',
        MFA.title,
      ),
    })
    expect(mfaSwitch).toBeChecked()
    await user.click(mfaSwitch)

    expect(screen.queryByRole('dialog')).toBeNull()
    await waitFor(() => expect(writes).toHaveLength(1))
    expect(writes[0]).toEqual({
      tenant: TENANT,
      namespace: 'tenant.admission',
      key: 'require-mfa',
      value: 'false',
    })
    expect(
      await screen.findByText(
        fill(zhCN.organization.security.result.disabled, {
          title: MFA.title,
          effect: zhCN.organization.security.effect.nextSignIn,
        }),
      ),
    ).toBeInTheDocument()
  })

  it('asks once for a danger outside the current closed set (forward-compatible)', async () => {
    const user = userEvent.setup()
    const writes: unknown[] = []
    renderPage({
      settings: envelope([
        {
          ...MFA,
          danger: 'warning',
          effective_value: 'true',
          tenant_value: 'true',
          has_row: true,
          source: 'tenant',
        },
      ]),
      writeTenantSetting: (input) => {
        writes.push(input)
        return Promise.resolve()
      },
    })

    const mfaSwitch = await screen.findByRole('switch', {
      name: zhCN.organization.security.switchAria.replace(
        '{{title}}',
        MFA.title,
      ),
    })
    await user.click(mfaSwitch)

    expect(await screen.findByRole('dialog')).toBeInTheDocument()
    expect(writes).toHaveLength(0)
    await user.click(
      screen.getByRole('button', {
        name: zhCN.organization.security.confirm.confirmLabel,
      }),
    )
    await waitFor(() => expect(writes).toHaveLength(1))
  })

  it('saves optimistically, marks the request busy, and rolls back on refusal', async () => {
    const user = userEvent.setup()
    let rejectWrite: (error: unknown) => void = () => undefined
    const pending = new Promise<void>((_resolve, reject) => {
      rejectWrite = reject
    })
    renderPage({
      settings: envelope([MFA]),
      writeTenantSetting: () => pending,
    })

    const mfaSwitch = await screen.findByRole('switch', {
      name: zhCN.organization.security.switchAria.replace(
        '{{title}}',
        MFA.title,
      ),
    })
    expect(mfaSwitch).not.toBeChecked()
    await user.click(mfaSwitch)

    expect(mfaSwitch).toBeChecked()
    expect(mfaSwitch).toHaveAttribute('aria-busy', 'true')
    expect(mfaSwitch).toHaveAttribute('aria-disabled', 'true')

    await act(async () => {
      rejectWrite({ code: 'settings.tenant_admission_enforced' })
    })

    await waitFor(() => expect(mfaSwitch).not.toBeChecked())
    expect(mfaSwitch).not.toHaveAttribute('aria-busy')
    expect(mfaSwitch).not.toHaveAttribute('aria-disabled', 'true')
    expect(screen.getByRole('alert')).toHaveTextContent(
      zhCN.errors.settings.tenant_admission_enforced,
    )
  })

  it('reports a refusal in its own policy result and leaves another result standing', async () => {
    const user = userEvent.setup()
    renderPage({
      settings: envelope([MFA, SSO]),
      ssoProviders: [providerFixture()],
      writeTenantSetting: (input) =>
        input.key === 'require-mfa'
          ? Promise.reject({ code: 'settings.tenant_admission_enforced' })
          : Promise.resolve(),
    })

    const ssoSwitch = await screen.findByRole('switch', {
      name: zhCN.organization.security.switchAria.replace(
        '{{title}}',
        SSO.title,
      ),
    })
    await user.click(ssoSwitch)
    const ssoResult = fill(zhCN.organization.security.result.enabled, {
      title: SSO.title,
      effect: zhCN.organization.security.effect.nextSignIn,
    })
    expect(await screen.findByText(ssoResult)).toBeInTheDocument()

    const mfaSwitch = screen.getByRole('switch', {
      name: zhCN.organization.security.switchAria.replace(
        '{{title}}',
        MFA.title,
      ),
    })
    await user.click(mfaSwitch)

    await waitFor(() => expect(mfaSwitch).not.toBeChecked())
    expect(screen.getByRole('alert')).toHaveTextContent(
      zhCN.errors.settings.tenant_admission_enforced,
    )
    expect(screen.getByText(ssoResult)).toBeInTheDocument()
  })

  it('names the enabled policy and effect in the result and keeps it standing', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      const user = userEvent.setup({
        advanceTimers: vi.advanceTimersByTimeAsync,
      })
      renderPage({
        settings: envelope([{ ...MFA, danger: '' }]),
      })

      const mfaSwitch = await screen.findByRole('switch', {
        name: zhCN.organization.security.switchAria.replace(
          '{{title}}',
          MFA.title,
        ),
      })
      expect(mfaSwitch).not.toBeChecked()
      await user.click(mfaSwitch)

      const expected = fill(zhCN.organization.security.result.enabled, {
        title: MFA.title,
        effect: zhCN.organization.security.effect.nextSignIn,
      })
      expect(await screen.findByText(expected)).toBeInTheDocument()
      expect(expected).not.toContain('。。')

      await act(async () => {
        await vi.advanceTimersByTimeAsync(10_000)
      })
      expect(screen.getByText(expected)).toBeInTheDocument()
    } finally {
      await restoreRealTimers()
    }
  })

  it('clears the standing result when the policy is toggled again', async () => {
    const user = userEvent.setup()
    let writes = 0
    let settle: () => void = () => undefined
    renderPage({
      settings: envelope([
        {
          ...MFA,
          danger: '',
          effective_value: 'true',
          tenant_value: 'true',
          has_row: true,
          source: 'tenant',
        },
      ]),
      writeTenantSetting: () => {
        writes += 1
        if (writes === 1) {
          return Promise.resolve()
        }
        return new Promise<void>((resolve) => {
          settle = resolve
        })
      },
    })

    const mfaSwitch = await screen.findByRole('switch', {
      name: zhCN.organization.security.switchAria.replace(
        '{{title}}',
        MFA.title,
      ),
    })
    await user.click(mfaSwitch)
    const disabled = fill(zhCN.organization.security.result.disabled, {
      title: MFA.title,
      effect: zhCN.organization.security.effect.nextSignIn,
    })
    expect(await screen.findByText(disabled)).toBeInTheDocument()
    await waitFor(() => expect(mfaSwitch).not.toHaveAttribute('aria-busy'))

    await user.click(mfaSwitch)
    expect(writes).toBe(2)
    expect(screen.queryByText(disabled)).toBeNull()

    await act(async () => {
      settle()
    })
    expect(
      await screen.findByText(
        fill(zhCN.organization.security.result.enabled, {
          title: MFA.title,
          effect: zhCN.organization.security.effect.nextSignIn,
        }),
      ),
    ).toBeInTheDocument()
  })

  it('clears the standing result when the page is refreshed', async () => {
    const user = userEvent.setup()
    let reads = 0
    renderPage({
      settings: envelope([{ ...MFA, danger: '' }]),
      listTenantSettings: (answer) => {
        reads += 1
        return Promise.resolve(
          reads === 1
            ? answer
            : envelope([{ ...MFA, danger: '' }], false, 'unavailable'),
        )
      },
    })

    const mfaSwitch = await screen.findByRole('switch', {
      name: zhCN.organization.security.switchAria.replace(
        '{{title}}',
        MFA.title,
      ),
    })
    await user.click(mfaSwitch)
    const enabled = fill(zhCN.organization.security.result.enabled, {
      title: MFA.title,
      effect: zhCN.organization.security.effect.nextSignIn,
    })
    expect(await screen.findByText(enabled)).toBeInTheDocument()
    await screen.findByText(
      zhCN.organization.security.readOnly.unavailable.title,
    )
    expect(screen.getByText(enabled)).toBeInTheDocument()

    await user.click(
      screen.getByRole('button', {
        name: zhCN.organization.security.retry,
      }),
    )
    expect(screen.queryByText(enabled)).toBeNull()
  })

  it('ends the effect line with a period and keeps the impact line punctuated', async () => {
    renderPage()
    await screen.findByRole('heading', { level: 3, name: MFA.title })

    const effectLine = fill(zhCN.organization.security.field.line, {
      label: zhCN.organization.security.field.effect,
      value: zhCN.organization.security.effect.nextSignIn,
    })
    expect(effectLine).toBe('生效范围：本组织全体成员，自下次登录起生效。')
    expect(screen.getAllByText(effectLine)).toHaveLength(2)

    const impactLine = fill(zhCN.organization.security.field.line, {
      label: zhCN.organization.security.field.impact,
      value: zhCN.organization.security.mfa.impact,
    })
    expect(screen.getAllByText(impactLine)[0]).toHaveTextContent(/。$/)
  })

  it('warns a caller without a second factor and links to the account setting', async () => {
    renderPage({ factors: [], accountHref: '/account/security' })

    await screen.findByRole('heading', { level: 3, name: MFA.title })
    const reminder = await screen.findByText(
      zhCN.organization.security.mfa.noOwnFactor,
    )
    expect(reminder.closest('[role="status"]')).not.toBeNull()
    expect(reminder.closest('[role="alert"]')).toBeNull()
    expect(
      screen.getByRole('link', {
        name: zhCN.organization.security.mfa.addFactor,
      }),
    ).toHaveAttribute('href', '/account/security')
  })

  it('shows the missing-factor reminder as text only without a host destination', async () => {
    renderPage({ factors: [] })

    expect(
      await screen.findByText(zhCN.organization.security.mfa.noOwnFactor),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('link', {
        name: zhCN.organization.security.mfa.addFactor,
      }),
    ).toBeNull()
  })

  it('hides the missing-factor reminder when the caller has an active factor', async () => {
    const { queryClient } = renderPage()

    await screen.findByRole('heading', { level: 3, name: MFA.title })
    await awaitFactorRead(queryClient)
    expect(
      screen.queryByText(zhCN.organization.security.mfa.noOwnFactor),
    ).toBeNull()
  })

  it('does not mount the missing-factor reminder while authn.mfa is absent', async () => {
    const { factorCalls } = renderPage({
      factors: [],
      hasFeature: (feature) => feature !== 'authn.mfa',
    })

    await screen.findByRole('heading', { level: 3, name: MFA.title })
    expect(
      screen.queryByText(zhCN.organization.security.mfa.noOwnFactor),
    ).toBeNull()
    expect(
      factorCalls.filter((call) => call.path === '/api/v1/auth/factors'),
    ).toHaveLength(0)
  })

  it('hides the missing-factor reminder for a platform-enforced or read-only policy', async () => {
    const enforced = renderPage({
      settings: envelope([
        {
          ...MFA,
          effective_value: 'true',
          platform_value: 'true',
          locked_by_platform: true,
          source: 'global',
        },
      ]),
      factors: [],
    })
    await screen.findByRole('heading', { level: 3, name: MFA.title })
    expect(
      screen.queryByText(zhCN.organization.security.mfa.noOwnFactor),
    ).toBeNull()
    expect(
      enforced.factorCalls.filter(
        (call) => call.path === '/api/v1/auth/factors',
      ),
    ).toHaveLength(0)

    cleanup()
    const readOnly = renderPage({
      settings: envelope([MFA], false),
      factors: [],
    })
    await screen.findByRole('heading', { level: 3, name: MFA.title })
    expect(
      screen.queryByText(zhCN.organization.security.mfa.noOwnFactor),
    ).toBeNull()
    expect(
      readOnly.factorCalls.filter(
        (call) => call.path === '/api/v1/auth/factors',
      ),
    ).toHaveLength(0)
  })

  it('hides the missing-factor reminder while the read is pending or failed', async () => {
    const pending = renderPage({ factors: 'pending' })
    await screen.findByRole('heading', { level: 3, name: MFA.title })
    await awaitFactorRead(pending.queryClient, 'pending')
    expect(
      screen.queryByText(zhCN.organization.security.mfa.noOwnFactor),
    ).toBeNull()

    cleanup()
    const failed = renderPage({ factors: 'error' })
    await screen.findByRole('heading', { level: 3, name: MFA.title })
    await awaitFactorRead(failed.queryClient, 'error')
    expect(
      screen.queryByText(zhCN.organization.security.mfa.noOwnFactor),
    ).toBeNull()
  })

  it('keeps an in-flight row disabled while another row saves', async () => {
    const user = userEvent.setup()
    const resolvers = new Map<string, () => void>()
    renderPage({
      settings: envelope([SSO, MFA]),
      ssoProviders: [providerFixture()],
      writeTenantSetting: (input) =>
        new Promise<void>((resolve) => {
          resolvers.set(`${input.namespace}.${input.key}`, resolve)
        }),
    })

    const ssoSwitch = await screen.findByRole('switch', {
      name: zhCN.organization.security.switchAria.replace(
        '{{title}}',
        SSO.title,
      ),
    })
    const mfaSwitch = screen.getByRole('switch', {
      name: zhCN.organization.security.switchAria.replace(
        '{{title}}',
        MFA.title,
      ),
    })

    await user.click(ssoSwitch)
    expect(ssoSwitch).toHaveAttribute('aria-disabled', 'true')
    expect(ssoSwitch).toHaveAttribute('aria-busy', 'true')

    await user.click(mfaSwitch)
    expect(mfaSwitch).toHaveAttribute('aria-disabled', 'true')
    expect(mfaSwitch).toHaveAttribute('aria-busy', 'true')
    expect(ssoSwitch).toHaveAttribute('aria-disabled', 'true')
    expect(ssoSwitch).toHaveAttribute('aria-busy', 'true')

    await act(async () => {
      resolvers.get('tenant.admission.require-sso')?.()
      resolvers.get('tenant.admission.require-mfa')?.()
    })
    await waitFor(() =>
      expect(ssoSwitch).not.toHaveAttribute('aria-disabled', 'true'),
    )
    expect(mfaSwitch).not.toHaveAttribute('aria-disabled', 'true')
  })

  it('keeps focus on a switch through an in-flight write and refuses a second activation', async () => {
    const user = userEvent.setup()
    const writes: AdminTenantSetSettingInput[] = []
    let settle: () => void = () => undefined
    renderPage({
      settings: envelope([{ ...MFA, danger: '' }]),
      writeTenantSetting: (input) => {
        writes.push(input)
        return new Promise<void>((resolve) => {
          settle = resolve
        })
      },
    })

    const mfaSwitch = await screen.findByRole('switch', {
      name: zhCN.organization.security.switchAria.replace(
        '{{title}}',
        MFA.title,
      ),
    })
    await user.click(mfaSwitch)

    expect(writes).toHaveLength(1)
    expect(document.activeElement).toBe(mfaSwitch)
    expect(mfaSwitch).toHaveAttribute('aria-busy', 'true')
    expect(mfaSwitch).toHaveAttribute('aria-disabled', 'true')
    expect(mfaSwitch).toBeChecked()

    await user.click(mfaSwitch)
    expect(writes).toHaveLength(1)
    expect(mfaSwitch).toBeChecked()
    expect(screen.queryByRole('dialog')).toBeNull()

    await act(async () => {
      settle()
    })
    await waitFor(() => expect(mfaSwitch).not.toHaveAttribute('aria-busy'))
    expect(document.activeElement).toBe(mfaSwitch)
  })

  it('does not read the SSO providers while the SSO feature is absent', async () => {
    const listSsoProviders = vi.fn(() => Promise.resolve([]))
    renderPage({
      hasFeature: (feature) => feature !== 'authn.admin.sso',
      listSsoProviders,
    })

    await screen.findByRole('heading', { level: 3, name: MFA.title })
    expect(screen.getAllByRole('switch')).toHaveLength(1)
    expect(
      screen.queryByRole('heading', { level: 3, name: SSO.title }),
    ).toBeNull()
    expect(listSsoProviders).not.toHaveBeenCalled()
  })

  it('blocks enabling require-sso until an enabled provider exists', async () => {
    renderPage()

    expect(
      await screen.findByText(zhCN.organization.security.sso.noProvider),
    ).toBeInTheDocument()
    const ssoSwitch = screen.getByRole('switch', {
      name: zhCN.organization.security.switchAria.replace(
        '{{title}}',
        SSO.title,
      ),
    })
    expect(ssoSwitch).not.toBeChecked()
    expect(ssoSwitch).toHaveAttribute('aria-disabled', 'true')
    expect(ssoSwitch).toHaveAccessibleDescription(
      zhCN.organization.security.sso.noProvider,
    )
    ssoSwitch.focus()
    expect(ssoSwitch).toHaveFocus()
  })

  for (const activation of ['a click', 'the space key'] as const) {
    it(`refuses ${activation} while require-sso is blocked`, async () => {
      const user = userEvent.setup()
      const writes: AdminTenantSetSettingInput[] = []
      renderPage({
        writeTenantSetting: (input) => {
          writes.push(input)
          return Promise.resolve()
        },
      })

      await screen.findByText(zhCN.organization.security.sso.noProvider)
      const ssoSwitch = screen.getByRole('switch', {
        name: zhCN.organization.security.switchAria.replace(
          '{{title}}',
          SSO.title,
        ),
      })
      expect(ssoSwitch).not.toBeChecked()
      expect(ssoSwitch).toHaveAttribute('aria-disabled', 'true')

      if (activation === 'a click') {
        await user.click(ssoSwitch)
      } else {
        ssoSwitch.focus()
        expect(ssoSwitch).toHaveFocus()
        await user.keyboard(' ')
      }
      expect(writes).toHaveLength(0)
      expect(ssoSwitch).not.toBeChecked()
    })
  }

  it('keeps require-sso disabled while the provider read is pending', async () => {
    renderPage({
      listSsoProviders: () => new Promise(() => undefined),
    })

    await screen.findByRole('heading', { level: 3, name: SSO.title })
    const ssoSwitch = screen.getByRole('switch', {
      name: zhCN.organization.security.switchAria.replace(
        '{{title}}',
        SSO.title,
      ),
    })
    expect(ssoSwitch).not.toBeChecked()
    expect(ssoSwitch).toHaveAttribute('aria-disabled', 'true')
    expect(ssoSwitch).toHaveAccessibleDescription(
      zhCN.organization.security.sso.providersPending,
    )
    expect(
      screen.queryByText(zhCN.organization.security.sso.noProvider),
    ).toBeNull()
  })

  it('treats a failed provider read as unknown and says so', async () => {
    renderPage({
      listSsoProviders: () => Promise.reject({ status: 503 }),
    })

    expect(
      await screen.findByText(
        zhCN.organization.security.sso.providersUnreadable,
      ),
    ).toBeInTheDocument()
    const ssoSwitch = screen.getByRole('switch', {
      name: zhCN.organization.security.switchAria.replace(
        '{{title}}',
        SSO.title,
      ),
    })
    expect(ssoSwitch).not.toBeChecked()
    expect(ssoSwitch).toHaveAttribute('aria-disabled', 'true')
    expect(ssoSwitch).toHaveAccessibleDescription(
      zhCN.organization.security.sso.providersUnreadable,
    )
    expect(
      screen.queryByText(zhCN.organization.security.sso.noProvider),
    ).toBeNull()
  })

  it('does not block a policy that is already enabled', async () => {
    renderPage({
      settings: envelope([
        MFA,
        {
          ...SSO,
          effective_value: 'true',
          tenant_value: 'true',
          has_row: true,
          source: 'tenant',
        },
      ]),
    })

    const ssoSwitch = await screen.findByRole('switch', {
      name: zhCN.organization.security.switchAria.replace(
        '{{title}}',
        SSO.title,
      ),
    })
    expect(ssoSwitch).toBeChecked()
    expect(ssoSwitch).not.toHaveAttribute('aria-disabled', 'true')
    expect(
      screen.queryByText(zhCN.organization.security.sso.noProvider),
    ).toBeNull()
  })

  it('offers the sign-in exit when the organization requires MFA', async () => {
    const user = userEvent.setup()
    const session = createStepUpSession()
    const logout = vi.spyOn(session, 'logout').mockResolvedValue(undefined)
    renderPage({
      listTenantSettings: () =>
        Promise.reject({
          status: 401,
          code: 'authn.insufficient_user_authentication',
        }),
      session,
    })

    expect(
      await screen.findByText(
        zhCN.errors.authn.insufficient_user_authentication,
      ),
    ).toBeInTheDocument()
    const relogin = screen.getByRole('button', {
      name: zhCN.stepUp.relogin,
    })
    await user.click(relogin)
    expect(logout).toHaveBeenCalledTimes(1)
    expect(logout).toHaveBeenCalledWith({ signInAgain: true })
  })

  it('renders a protected tenant read-only with no switches', async () => {
    renderPage({ settings: envelope([MFA, SSO], false) })

    expect(
      await screen.findByText(
        zhCN.organization.security.readOnly.protected.title,
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        zhCN.organization.security.readOnly.protected.description,
      ),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(
        zhCN.organization.security.readOnly.unavailable.title,
      ),
    ).toBeNull()
    expect(screen.queryAllByRole('switch')).toHaveLength(0)
    expect(
      screen.getByRole('heading', { level: 3, name: MFA.title }),
    ).toBeInTheDocument()
  })

  it('names an unanswerable write seam as temporarily read-only and re-reads on retry', async () => {
    const user = userEvent.setup()
    let reads = 0
    renderPage({
      settings: envelope([MFA, SSO], false, 'unavailable'),
      listTenantSettings: (answer) => {
        reads += 1
        return Promise.resolve(answer)
      },
    })

    expect(
      await screen.findByText(
        zhCN.organization.security.readOnly.unavailable.title,
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        zhCN.organization.security.readOnly.unavailable.description,
      ),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(
        zhCN.organization.security.readOnly.protected.title,
      ),
    ).toBeNull()
    expect(
      screen.queryByText(
        zhCN.organization.security.readOnly.protected.description,
      ),
    ).toBeNull()
    expect(screen.queryAllByRole('switch')).toHaveLength(0)

    const before = reads
    expect(before).toBeGreaterThan(0)
    await user.click(
      screen.getByRole('button', {
        name: zhCN.organization.security.retry,
      }),
    )
    await waitFor(() => expect(reads).toBeGreaterThan(before))
  })

  it('keeps focus on the retry button while its re-read is in flight', async () => {
    const user = userEvent.setup()
    let reads = 0
    let settle: () => void = () => undefined
    renderPage({
      settings: envelope([MFA, SSO], false, 'unavailable'),
      listTenantSettings: (answer) => {
        reads += 1
        if (reads === 1) {
          return Promise.resolve(answer)
        }
        return new Promise<AdminTenantSettings>((resolve) => {
          settle = () => resolve(answer)
        })
      },
    })

    const retry = await screen.findByRole('button', {
      name: zhCN.organization.security.retry,
    })
    await user.click(retry)

    await waitFor(() => expect(retry).toHaveAttribute('aria-busy', 'true'))
    expect(retry).toHaveAttribute('aria-disabled', 'true')
    expect(document.activeElement).toBe(retry)

    await act(async () => {
      settle()
    })
    await waitFor(() => expect(retry).not.toHaveAttribute('aria-busy'))
    expect(document.activeElement).toBe(retry)
  })

  it('falls back to the bundled policy copy when the server omits it', async () => {
    renderPage({
      settings: envelope([{ ...MFA, title: '', description: '' }]),
    })

    expect(
      await screen.findByRole('heading', {
        level: 3,
        name: zhCN.organization.security.mfa.title,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.organization.security.mfa.description),
    ).toBeInTheDocument()
  })

  it('speaks English when the host language is en-US', async () => {
    renderPage({ language: 'en-US' })

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: enUS.organization.nav.settings,
      }),
    ).toBeInTheDocument()
    expect(
      await screen.findByRole('heading', {
        level: 2,
        name: enUS.organization.security.section.title,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getAllByText(
        new RegExp(enUS.organization.security.field.effect),
      ),
    ).toHaveLength(2)
    expect(
      screen.getAllByText(enUS.organization.security.status.disabled),
    ).toHaveLength(2)
  })

  it('has no axe violations', async () => {
    renderPage()
    await screen.findAllByRole('switch')
    await expectNoAxeViolations()
  })

  it('has no axe violations with the missing-second-factor reminder', async () => {
    renderPage({ factors: [], accountHref: '/account/security' })
    expect(
      await screen.findByText(zhCN.organization.security.mfa.noOwnFactor),
    ).toBeInTheDocument()
    await expectNoAxeViolations()
  })

  it('has no axe violations in either read-only state', async () => {
    renderPage({ settings: envelope([MFA, SSO], false, 'protected') })
    await screen.findByText(
      zhCN.organization.security.readOnly.protected.title,
    )
    await expectNoAxeViolations()

    cleanup()
    renderPage({ settings: envelope([MFA, SSO], false, 'unavailable') })
    await screen.findByText(
      zhCN.organization.security.readOnly.unavailable.title,
    )
    await expectNoAxeViolations()
  })
})
