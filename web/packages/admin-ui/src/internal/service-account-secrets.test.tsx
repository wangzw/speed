import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { waitForCondition } from '@speed/test-utils/wait'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { buttonClasses } from '@mui/material/Button'
import { useWriteFeedback } from '@speed/ui-kit'
import { formatInstant } from '@speed/i18n'
import { ServiceAccountSecretsSection } from './service-account-secrets.js'
import type { ServiceAccountSecretNotice } from './service-account-secrets.js'
import type {
  AdminCreateServiceSecretInput,
  AdminRevokeServiceSecretInput,
  AdminServiceSecret,
} from '../operations.js'
import type { AdminBackend } from '../../test-utils/operations.js'
import {
  createAdminOperations,
  makeAdminBackend,
  serviceSecretFixture,
} from '../../test-utils/operations.js'
import { renderWithProviders } from '../../test-utils/render.js'
import { createStepUpSession } from '../../test-utils/session.js'
import { stepUpRefusal } from '../../test-utils/accounts-page.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }
import enUS from '../locales/en-US.json' with { type: 'json' }

const ACCOUNT_NAME = 'Build agent'
const ACCOUNT_ID = 'sa-1'

function secretRow(
  overrides: Partial<AdminServiceSecret> = {},
): AdminServiceSecret {
  return {
    id: 'sec-1',
    label: 'ci',
    issued_by_name: 'Operator',
    issued_by_username: 'operator',
    created_at: '2026-10-15T12:00:00Z',
    expires_at: null,
    last_used_at: null,
    status: 'active',
    ...overrides,
  }
}

function fill(
  template: string,
  values: Record<string, string>,
): string {
  return Object.entries(values).reduce(
    (text, [key, value]) => text.replaceAll(`{{${key}}}`, value),
    template,
  )
}

function Harness({
  operations,
}: {
  readonly operations: ReturnType<typeof createAdminOperations>
}) {
  const feedback = useWriteFeedback()
  const [notice, setNotice] = useState<ServiceAccountSecretNotice | null>(null)
  return (
    <ServiceAccountSecretsSection
      operations={operations}
      accountId={ACCOUNT_ID}
      accountName={ACCOUNT_NAME}
      feedback={feedback}
      oneTimeSecret={notice}
      onIssued={setNotice}
      onCloseOneTime={() => setNotice(null)}
    />
  )
}

function renderSection(
  overrides: Partial<AdminBackend> = {},
  options: Parameters<typeof renderWithProviders>[1] = {},
) {
  const operations = createAdminOperations(makeAdminBackend(overrides))
  const result = renderWithProviders(<Harness operations={operations} />, {
    operations,
    ...options,
  })
  return { operations, ...result }
}

describe('ServiceAccountSecretsSection', () => {
  it('lists label, issuer, instants and the server status without a browser-clock expiry', async () => {
    const rows: readonly AdminServiceSecret[] = [
      secretRow({
        id: 'sec-1',
        label: 'ci',
        issued_by_name: 'Operator',
        issued_by_username: 'operator',
        expires_at: null,
        last_used_at: null,
        status: 'active',
      }),
      secretRow({
        id: 'sec-2',
        label: 'deploy',
        issued_by_name: 'Build master',
        issued_by_username: undefined,
        created_at: '2026-10-14T08:00:00Z',
        expires_at: '2099-01-01T00:00:00Z',
        last_used_at: '2026-10-16T13:00:00Z',
        status: 'expired',
      }),
      secretRow({
        id: 'sec-3',
        label: 'retired',
        issued_by_name: undefined,
        issued_by_username: 'hidden-user',
        created_at: '2026-10-13T08:00:00Z',
        expires_at: '2020-01-01T00:00:00Z',
        last_used_at: null,
        status: 'revoked',
      }),
    ]
    renderSection(
      {
        listServiceSecrets: () => Promise.resolve(rows),
      },
      { timeZone: 'UTC' },
    )
    await screen.findByText('ci')
    for (const key of ['label', 'issuer', 'status', 'actions'] as const) {
      expect(
        screen.getByRole('columnheader', {
          name: zhCN.serviceAccounts.secrets.column[key],
        }),
      ).toBeInTheDocument()
    }
    for (const key of ['created', 'expires', 'lastUsed'] as const) {
      expect(
        screen.queryByRole('columnheader', {
          name: zhCN.serviceAccounts.secrets.column[key],
        }),
      ).not.toBeInTheDocument()
    }
    expect(screen.getByText('Operator (operator)')).toBeInTheDocument()
    expect(screen.getByText('Build master')).toBeInTheDocument()
    const shown = (instant: string) =>
      formatInstant(instant, 'zh-CN', { timeZone: 'UTC' })
    const line = (
      name: keyof typeof zhCN.serviceAccounts.secrets.column,
      value: string,
    ) =>
      fill(zhCN.serviceAccounts.secrets.instant, {
        name: zhCN.serviceAccounts.secrets.column[name],
        value,
      })
    const readingLines = (text: string) =>
      screen.queryAllByText(
        (_content, element) =>
          element?.tagName === 'DIV' && element.textContent === text,
      )
    for (const instant of [
      '2026-10-15T12:00:00Z',
      '2026-10-14T08:00:00Z',
      '2026-10-13T08:00:00Z',
    ]) {
      expect(readingLines(line('created', shown(instant)))).toHaveLength(1)
    }
    expect(readingLines(line('expires', shown('2099-01-01T00:00:00Z')))).toHaveLength(1)
    expect(readingLines(line('expires', shown('2020-01-01T00:00:00Z')))).toHaveLength(1)
    expect(readingLines(line('lastUsed', shown('2026-10-16T13:00:00Z')))).toHaveLength(1)
    expect(
      screen.getAllByText(zhCN.common.emptyValue).length,
    ).toBeGreaterThanOrEqual(1)
    expect(screen.queryByText('hidden-user')).not.toBeInTheDocument()
    expect(screen.queryByText(ACCOUNT_ID)).not.toBeInTheDocument()
    expect(
      readingLines(line('expires', zhCN.serviceAccounts.secrets.neverExpires)),
    ).toHaveLength(1)
    expect(
      readingLines(line('lastUsed', zhCN.serviceAccounts.secrets.neverUsed)),
    ).toHaveLength(2)
    const [expiryLine] = readingLines(
      line('expires', shown('2099-01-01T00:00:00Z')),
    )
    const expiryValue = expiryLine?.querySelector('span')
    expect(expiryValue?.textContent).toBe(shown('2099-01-01T00:00:00Z'))
    expect(
      expiryValue === null || expiryValue === undefined
        ? ''
        : getComputedStyle(expiryValue).whiteSpace,
    ).toBe('nowrap')
    expect(
      screen.getByText(zhCN.serviceAccounts.secrets.status.active),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.serviceAccounts.secrets.status.expired),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.serviceAccounts.secrets.status.revoked),
    ).toBeInTheDocument()
    const toneOf = (label: string, status: string): string => {
      const row = screen.getByText(label).closest('tr')
      expect(row).not.toBeNull()
      const tag = within(row as HTMLElement)
        .getByText(status)
        .closest('.MuiChip-root')
      expect(tag).not.toBeNull()
      return tag!.className
    }
    expect(toneOf('ci', zhCN.serviceAccounts.secrets.status.active)).toContain(
      'MuiChip-colorSuccess',
    )
    expect(
      toneOf('deploy', zhCN.serviceAccounts.secrets.status.expired),
    ).toContain('MuiChip-colorDefault')
    expect(
      toneOf('retired', zhCN.serviceAccounts.secrets.status.revoked),
    ).toContain('MuiChip-colorDefault')

    expect(
      screen.getByRole('button', {
        name: fill(zhCN.serviceAccounts.secrets.revokeAria, {
          label: 'ci',
        }),
      }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', {
        name: fill(zhCN.serviceAccounts.secrets.revokeAria, {
          label: 'retired',
        }),
      }),
    ).toBeNull()
  })

  it('marks an unreadable expiry invalid and sends nothing', async () => {
    const user = userEvent.setup()
    const issued: AdminCreateServiceSecretInput[] = []
    renderSection({
      listServiceSecrets: () => Promise.resolve([]),
      createServiceSecret: (input) => {
        issued.push(input)
        return Promise.resolve(serviceSecretFixture())
      },
    })
    const expiry = screen.getByLabelText(
      zhCN.serviceAccounts.secrets.expiryLabel,
    )
    fireEvent.change(expiry, { target: { value: '10000-01-01T00:00' } })
    expect(expiry).toHaveAttribute('aria-invalid', 'true')
    expect(
      await screen.findByText(zhCN.serviceAccounts.secrets.expiryOutOfRange),
    ).toBeInTheDocument()
    const issue = screen.getByRole('button', {
      name: zhCN.serviceAccounts.secrets.issue,
    })
    expect(issue).toHaveAttribute('aria-disabled', 'true')
    expect(issue).toHaveAccessibleDescription(
      zhCN.serviceAccounts.secrets.expiryOutOfRange,
    )
    issue.focus()
    await user.keyboard('{Enter}')
    await user.click(issue)
    expect(issued).toEqual([])
  })

  it('converts a local expiry in the display zone and shows the issued value once', async () => {
    const user = userEvent.setup()
    const issued: AdminCreateServiceSecretInput[] = []
    let secretCount = 0
    renderSection(
      {
        listServiceSecrets: () => Promise.resolve([]),
        createServiceSecret: (input) => {
          issued.push(input)
          secretCount += 1
          return Promise.resolve(
            serviceSecretFixture({
              id: `secret-${secretCount}`,
              label: input.label ?? '',
              secret: `value-${secretCount}`,
              expires_at: input.expires_at ?? null,
            }),
          )
        },
      },
      { timeZone: 'Asia/Shanghai' },
    )
    const label = screen.getByLabelText(
      zhCN.serviceAccounts.secrets.labelLabel,
    )
    const expiry = screen.getByLabelText(
      zhCN.serviceAccounts.secrets.expiryLabel,
    )
    await user.type(label, 'ci')
    fireEvent.change(expiry, { target: { value: '2027-01-31T09:00' } })
    await user.click(
      screen.getByRole('button', { name: zhCN.serviceAccounts.secrets.issue }),
    )
    await waitForCondition(() => expect(issued).toHaveLength(1))
    expect(issued[0]).toEqual({
      id: ACCOUNT_ID,
      label: 'ci',
      expires_at: '2027-01-31T01:00:00.000Z',
    })
    expect(
      await screen.findByText(
        fill(zhCN.serviceAccounts.secrets.issued, {
          account: ACCOUNT_NAME,
          label: 'ci',
        }),
      ),
    ).toBeInTheDocument()
    expect(screen.getByText('value-1')).toBeInTheDocument()
    expect(
      screen.getByRole('button', {
        name: fill(zhCN.serviceAccounts.secrets.closeAria, {
          account: ACCOUNT_NAME,
          label: 'ci',
        }),
      }),
    ).toBeInTheDocument()
    expect(label).toHaveValue('')
    expect(expiry).toHaveValue('')

    // A second issue replaces the shown value.
    await user.type(label, 'second')
    await user.click(
      screen.getByRole('button', { name: zhCN.serviceAccounts.secrets.issue }),
    )
    await waitForCondition(() => expect(issued).toHaveLength(2))
    expect(await screen.findByText('value-2')).toBeInTheDocument()
    expect(screen.queryByText('value-1')).not.toBeInTheDocument()

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.serviceAccounts.secrets.closeAria, {
          account: ACCOUNT_NAME,
          label: 'second',
        }),
      }),
    )
    await waitFor(() =>
      expect(screen.queryByText('value-2')).not.toBeInTheDocument(),
    )
  })

  it('keeps the shown value when another attempt fails or resets the feedback slot', async () => {
    const user = userEvent.setup()
    let attempts = 0
    renderSection({
      listServiceSecrets: () => Promise.resolve([]),
      createServiceSecret: (input) => {
        attempts += 1
        if (attempts === 1) {
          return Promise.resolve(
            serviceSecretFixture({
              id: 'secret-1',
              label: input.label ?? '',
              secret: 'kept-value',
            }),
          )
        }
        return Promise.reject({ status: 500, code: 'client.http.500' })
      },
    })
    const label = screen.getByLabelText(
      zhCN.serviceAccounts.secrets.labelLabel,
    )
    await user.type(label, 'first')
    await user.click(
      screen.getByRole('button', { name: zhCN.serviceAccounts.secrets.issue }),
    )
    expect(await screen.findByText('kept-value')).toBeInTheDocument()

    await user.type(label, 'second')
    await user.click(
      screen.getByRole('button', { name: zhCN.serviceAccounts.secrets.issue }),
    )
    expect(
      await screen.findByText(zhCN.errors.client.http.replace('{{status}}', '500')),
    ).toBeInTheDocument()
    expect(screen.getByText('kept-value')).toBeInTheDocument()
    expect(attempts).toBe(2)
  })

  it('asks once before revoking and replays a step-up-refused revoke once', async () => {
    const user = userEvent.setup()
    const session = createStepUpSession()
    const startFlow = vi.spyOn(session, 'startAuthenticatedFlow')
    const revokes: AdminRevokeServiceSecretInput[] = []
    let attempts = 0
    const row = secretRow({ id: 'sec-1', label: 'ci' })
    renderSection(
      {
        listServiceSecrets: () => Promise.resolve([row]),
        revokeServiceSecret: (input) => {
          revokes.push(input)
          attempts += 1
          return attempts === 1
            ? Promise.reject(stepUpRefusal())
            : Promise.resolve()
        },
      },
      { session },
    )
    await screen.findByText('ci')
    const revoke = screen.getByRole('button', {
      name: fill(zhCN.serviceAccounts.secrets.revokeAria, { label: 'ci' }),
    })
    await user.click(revoke)
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.secrets.revokeTitle,
    })
    expect(dialog).toHaveTextContent(
      fill(zhCN.serviceAccounts.secrets.revokeMessage, { label: 'ci' }),
    )
    expect(revokes).toEqual([])
    const confirm = within(dialog).getByRole('button', {
      name: zhCN.serviceAccounts.secrets.revokeConfirm,
    })
    expect(confirm).toHaveClass(buttonClasses.colorError)
    expect(confirm).not.toHaveClass(buttonClasses.colorPrimary)
    await user.click(confirm)
    await waitForCondition(() => expect(revokes).toHaveLength(2))
    expect(revokes).toEqual([
      { id: ACCOUNT_ID, secret: 'sec-1' },
      { id: ACCOUNT_ID, secret: 'sec-1' },
    ])
    expect(startFlow).toHaveBeenCalled()
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', {
          name: zhCN.serviceAccounts.secrets.revokeTitle,
        }),
      ).toBeNull(),
    )
  })

  it('replays a step-up-refused issue once', async () => {
    const user = userEvent.setup()
    const session = createStepUpSession()
    const startFlow = vi.spyOn(session, 'startAuthenticatedFlow')
    const issued: AdminCreateServiceSecretInput[] = []
    let attempts = 0
    renderSection(
      {
        listServiceSecrets: () => Promise.resolve([]),
        createServiceSecret: (input) => {
          issued.push(input)
          attempts += 1
          return attempts === 1
            ? Promise.reject(stepUpRefusal())
            : Promise.resolve(
                serviceSecretFixture({
                  label: input.label ?? '',
                  secret: 'replayed-value',
                }),
              )
        },
      },
      { session },
    )
    const label = screen.getByLabelText(
      zhCN.serviceAccounts.secrets.labelLabel,
    )
    await user.type(label, 'ci')
    await user.click(
      screen.getByRole('button', { name: zhCN.serviceAccounts.secrets.issue }),
    )
    await waitForCondition(() => expect(issued).toHaveLength(2))
    expect(issued).toEqual([
      { id: ACCOUNT_ID, label: 'ci' },
      { id: ACCOUNT_ID, label: 'ci' },
    ])
    expect(startFlow).toHaveBeenCalled()
    expect(await screen.findByText('replayed-value')).toBeInTheDocument()
  })

  it('does not replay an issue after cancel', async () => {
    const user = userEvent.setup()
    const cancelled: AdminCreateServiceSecretInput[] = []
    const ssoSession = createStepUpSession()
    const ssoFlow = vi.spyOn(ssoSession, 'startAuthenticatedFlow')
    renderSection(
      {
        listServiceSecrets: () => Promise.resolve([]),
        createServiceSecret: (input) => {
          cancelled.push(input)
          return Promise.reject({
            status: 401,
            code: 'authn.sso_required',
            message: 'sso',
            auth: true,
          })
        },
      },
      { session: ssoSession },
    )
    await user.type(
      screen.getByLabelText(zhCN.serviceAccounts.secrets.labelLabel),
      'ci',
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.serviceAccounts.secrets.issue }),
    )
    expect(await screen.findByText(zhCN.stepUp.ssoRequired)).toBeInTheDocument()
    await user.click(
      screen.getByRole('button', { name: zhCN.common.cancel }),
    )
    await waitFor(() =>
      expect(screen.queryByText(zhCN.stepUp.ssoRequired)).toBeNull(),
    )
    expect(cancelled).toHaveLength(1)
    expect(ssoFlow).not.toHaveBeenCalled()
  })

  it('does not replay a revoke after the step-up dialog is cancelled', async () => {
    const user = userEvent.setup()
    const cancelled: AdminRevokeServiceSecretInput[] = []
    const ssoSession = createStepUpSession()
    const ssoFlow = vi.spyOn(ssoSession, 'startAuthenticatedFlow')
    renderSection(
      {
        listServiceSecrets: () =>
          Promise.resolve([secretRow({ id: 'sec-1', label: 'ci' })]),
        revokeServiceSecret: (input) => {
          cancelled.push(input)
          return Promise.reject({
            status: 401,
            code: 'authn.sso_required',
            message: 'sso',
            auth: true,
          })
        },
      },
      { session: ssoSession },
    )
    await screen.findByText('ci')
    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.serviceAccounts.secrets.revokeAria, { label: 'ci' }),
      }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.secrets.revokeTitle,
    })
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.serviceAccounts.secrets.revokeConfirm }),
    )
    expect(await screen.findByText(zhCN.stepUp.ssoRequired)).toBeInTheDocument()
    await user.click(
      screen.getByRole('button', { name: zhCN.common.cancel }),
    )
    await waitFor(() =>
      expect(screen.queryByText(zhCN.stepUp.ssoRequired)).toBeNull(),
    )
    expect(cancelled).toHaveLength(1)
    expect(ssoFlow).not.toHaveBeenCalled()
  })

  it.each([
    ['authn.secret_expiry_required', 'secret_expiry_required', 400],
    ['authn.secret_expiry_too_long', 'secret_expiry_too_long', 400],
    ['authn.secret_escalation', 'secret_escalation', 403],
  ] as const)(
    'renders the %s refusal in the section and keeps the inputs',
    async (code, leaf, status) => {
      const user = userEvent.setup()
      const session = createStepUpSession()
      const startFlow = vi.spyOn(session, 'startAuthenticatedFlow')
      renderSection(
        {
          listServiceSecrets: () => Promise.resolve([]),
          createServiceSecret: () =>
            Promise.reject({
              status,
              code,
              message: 'refused',
              auth: true,
            }),
        },
        { session },
      )
      const label = screen.getByLabelText(
        zhCN.serviceAccounts.secrets.labelLabel,
      )
      const expiry = screen.getByLabelText(
        zhCN.serviceAccounts.secrets.expiryLabel,
      )
      await user.type(label, 'ci')
      fireEvent.change(expiry, { target: { value: '2027-01-31T09:00' } })
      await user.click(
        screen.getByRole('button', {
          name: zhCN.serviceAccounts.secrets.issue,
        }),
      )
      const text = (
        zhCN.errors.authn as unknown as Record<string, string>
      )[leaf]
      expect(text).toBeDefined()
      expect(await screen.findByText(text ?? '')).toBeInTheDocument()
      expect(screen.queryByText(zhCN.errors.unknown)).toBeNull()
      expect(label).toHaveValue('ci')
      expect(expiry).toHaveValue('2027-01-31T09:00')
      expect(startFlow).not.toHaveBeenCalled()
      expect(
        screen.queryByRole('dialog', { name: zhCN.stepUp.title }),
      ).toBeNull()
      if (leaf === 'secret_escalation') {
        expect(
          screen.queryByText(zhCN.errors.authn.forbidden),
        ).not.toBeInTheDocument()
      }
    },
  )
})

describe('ServiceAccountSecretsSection issue mutation state', () => {
  it('clears the issue mutation data as soon as the value is handed to the page', async () => {
    const user = userEvent.setup()
    const { queryClient } = renderSection({
      listServiceSecrets: () => Promise.resolve([]),
      createServiceSecret: () =>
        Promise.resolve(
          serviceSecretFixture({ label: 'ci', secret: 'handed-value' }),
        ),
    })
    await user.click(
      screen.getByRole('button', { name: zhCN.serviceAccounts.secrets.issue }),
    )
    expect(await screen.findByText('handed-value')).toBeInTheDocument()
    const states = queryClient
      .getMutationCache()
      .getAll()
      .map((mutation) => JSON.stringify(mutation.state.data ?? null))
    expect(states.join(' ')).not.toContain('handed-value')
  })
})

describe('ServiceAccountSecretsSection fix-round blocking cases', () => {
  it('keeps focus on the revoke control while the write runs and moves it to the next row when revoked', async () => {
    const user = userEvent.setup()
    let rows: AdminServiceSecret[] = [
      secretRow({ id: 'sec-1', label: 'ci', status: 'active' }),
      secretRow({ id: 'sec-2', label: 'deploy', status: 'active' }),
    ]
    let resolveRevoke!: () => void
    renderSection({
      listServiceSecrets: () => Promise.resolve([...rows]),
      revokeServiceSecret: (input) =>
        new Promise<void>((resolve) => {
          resolveRevoke = () => {
            rows = rows.map((row) =>
              row.id === input.secret ? { ...row, status: 'revoked' } : row,
            )
            resolve()
          }
        }),
    })
    await screen.findByText('ci')
    const revokeCi = screen.getByRole('button', {
      name: fill(zhCN.serviceAccounts.secrets.revokeAria, { label: 'ci' }),
    })
    const revokeDeploy = screen.getByRole('button', {
      name: fill(zhCN.serviceAccounts.secrets.revokeAria, { label: 'deploy' }),
    })
    await user.click(revokeCi)
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.secrets.revokeTitle,
    })
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.serviceAccounts.secrets.revokeConfirm }),
    )
    await waitFor(() =>
      expect(within(revokeCi).getByRole('progressbar')).toBeInTheDocument(),
    )
    await waitFor(() => expect(revokeCi).toHaveFocus())
    await act(async () => {
      resolveRevoke()
    })
    await waitFor(() =>
      expect(
        screen.queryByRole('button', {
          name: fill(zhCN.serviceAccounts.secrets.revokeAria, { label: 'ci' }),
        }),
      ).toBeNull(),
    )
    await waitFor(() =>
      expect(
        revokeDeploy,
        `document.activeElement is ${document.activeElement?.tagName ?? 'null'}`,
      ).toHaveFocus(),
    )
  })

  it('keeps focus on the issue control through its write and after it settles', async () => {
    const user = userEvent.setup()
    let resolveIssue!: (value: ReturnType<typeof serviceSecretFixture>) => void
    renderSection({
      listServiceSecrets: () => Promise.resolve([]),
      createServiceSecret: () =>
        new Promise((resolve) => {
          resolveIssue = resolve
        }),
    })
    const issue = screen.getByRole('button', {
      name: zhCN.serviceAccounts.secrets.issue,
    })
    await user.click(issue)
    await waitFor(() =>
      expect(within(issue).getByRole('progressbar')).toBeInTheDocument(),
    )
    await waitFor(() => expect(issue).toHaveFocus())
    await act(async () => {
      resolveIssue(serviceSecretFixture({ label: 'ci', secret: 'issued' }))
    })
    await waitFor(() =>
      expect(within(issue).queryByRole('progressbar')).not.toBeInTheDocument(),
    )
    await waitFor(() => expect(issue).toHaveFocus())
  })

  it('gives two unlabeled secrets distinct revoke controls and messages without empty quotes', async () => {
    const user = userEvent.setup()
    renderSection(
      {
        listServiceSecrets: () =>
          Promise.resolve([
            secretRow({
              id: 'sec-a',
              label: '',
              created_at: '2026-10-15T12:00:00Z',
              status: 'active',
            }),
            secretRow({
              id: 'sec-b',
              label: '',
              created_at: '2026-10-16T12:00:00Z',
              status: 'active',
            }),
          ]),
        revokeServiceSecret: () => Promise.resolve(),
      },
      { timeZone: 'UTC' },
    )
    const buttons = await screen.findAllByRole('button', { name: /撤销/ })
    expect(buttons).toHaveLength(2)
    const names = buttons.map((button) => button.getAttribute('aria-label') ?? '')
    expect(new Set(names).size).toBe(2)
    for (const name of names) {
      expect(name).not.toContain('「」')
      expect(name).not.toContain('""')
    }
    expect(names[0]).toContain(
      fill(zhCN.serviceAccounts.secrets.revokeAriaUnnamed, {
        created: '2026年10月15日 12:00',
      }),
    )
    await user.click(buttons[0] as HTMLElement)
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.secrets.revokeTitle,
    })
    expect(dialog).not.toHaveTextContent('「」')
    expect(dialog).toHaveTextContent(
      fill(zhCN.serviceAccounts.secrets.revokeMessageUnnamed, {
        created: '2026年10月15日 12:00',
      }),
    )
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.serviceAccounts.secrets.revokeConfirm }),
    )
    expect(
      await screen.findByText(
        fill(zhCN.serviceAccounts.secrets.revokedUnnamed, {
          created: '2026年10月15日 12:00',
        }),
      ),
    ).toBeInTheDocument()
  })

  it('issues an empty-label secret without empty quotes and names the close control by account and creation time', async () => {
    const user = userEvent.setup()
    renderSection(
      {
        listServiceSecrets: () => Promise.resolve([]),
        createServiceSecret: () =>
          Promise.resolve(
            serviceSecretFixture({
              id: 'secret-1',
              label: '',
              created_at: '2026-10-15T12:00:00Z',
              secret: 'unnamed-secret',
            }),
          ),
      },
      { timeZone: 'UTC' },
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.serviceAccounts.secrets.issue }),
    )
    expect(await screen.findByText('unnamed-secret')).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.serviceAccounts.secrets.handedOverUnnamed),
    ).toHaveTextContent(zhCN.serviceAccounts.secrets.handedOverUnnamed)
    expect(
      screen.getByRole('button', {
        name: fill(zhCN.serviceAccounts.secrets.closeAriaUnnamed, {
          account: ACCOUNT_NAME,
          created: '2026年10月15日 12:00',
        }),
      }),
    ).toBeInTheDocument()
  })

  it('names the empty-label close control by its creation time in English', async () => {
    const user = userEvent.setup()
    renderSection(
      {
        listServiceSecrets: () => Promise.resolve([]),
        createServiceSecret: () =>
          Promise.resolve(
            serviceSecretFixture({
              id: 'secret-1',
              label: '',
              created_at: '2026-10-15T12:00:00Z',
              secret: 'unnamed-secret',
            }),
          ),
      },
      { timeZone: 'UTC', language: 'en-US' },
    )
    await user.click(
      screen.getByRole('button', { name: enUS.serviceAccounts.secrets.issue }),
    )
    expect(await screen.findByText('unnamed-secret')).toBeInTheDocument()
    expect(
      screen.getByRole('button', {
        name: fill(enUS.serviceAccounts.secrets.closeAriaUnnamed, {
          account: ACCOUNT_NAME,
          created: formatInstant('2026-10-15T12:00:00Z', 'en-US', {
            timeZone: 'UTC',
          }),
        }),
      }),
    ).toBeInTheDocument()
  })

  it('places the issue result and the one-time panel between the form and the table', async () => {
    const user = userEvent.setup()
    renderSection({
      listServiceSecrets: () =>
        Promise.resolve([secretRow({ id: 'sec-existing', label: 'existing' })]),
      createServiceSecret: () =>
        Promise.resolve(
          serviceSecretFixture({
            id: 'secret-1',
            label: 'ci',
            secret: 'one-time-value',
          }),
        ),
    })
    await screen.findByText('existing')
    const issueButton = screen.getByRole('button', {
      name: zhCN.serviceAccounts.secrets.issue,
    })
    await user.click(issueButton)
    const result = await screen.findByText(
      fill(zhCN.serviceAccounts.secrets.issued, {
        account: ACCOUNT_NAME,
        label: 'ci',
      }),
    )
    const title = await screen.findByText(
      zhCN.serviceAccounts.secrets.oneTimeTitle,
    )
    const panel = title.closest('[role="status"]')
    expect(panel).not.toBeNull()
    const table = screen.getByRole('table')
    const before = (first: Node, second: Node) =>
      first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING
    expect(before(issueButton, result)).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
    expect(before(result, panel as Node)).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
    expect(before(panel as Node, table)).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
  })

  it('places the revoke result below the table', async () => {
    const user = userEvent.setup()
    renderSection({
      listServiceSecrets: () =>
        Promise.resolve([secretRow({ id: 'sec-1', label: 'ci' })]),
      revokeServiceSecret: () => Promise.resolve(),
    })
    await screen.findByText('ci')
    const table = screen.getByRole('table')
    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.serviceAccounts.secrets.revokeAria, { label: 'ci' }),
      }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.secrets.revokeTitle,
    })
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.serviceAccounts.secrets.revokeConfirm,
      }),
    )
    const result = await screen.findByText(
      fill(zhCN.serviceAccounts.secrets.revoked, { label: 'ci' }),
    )
    expect(
      table.compareDocumentPosition(result) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
  })

  it('renders one plain line and no empty-state heading when there are no secrets', async () => {
    renderSection({ listServiceSecrets: () => Promise.resolve([]) })
    expect(
      await screen.findByText(zhCN.serviceAccounts.secrets.none),
    ).toBeInTheDocument()
    expect(screen.queryByRole('table')).toBeNull()
    const headings = screen.getAllByRole('heading')
    expect(headings).toHaveLength(1)
    expect(headings[0]).toHaveTextContent(zhCN.serviceAccounts.secrets.title)
  })

  it('downgrades revoked and expired row labels and issuers to secondary text', async () => {
    renderSection({
      listServiceSecrets: () =>
        Promise.resolve([
          secretRow({ id: 'sec-1', label: 'ci', status: 'active' }),
          secretRow({ id: 'sec-2', label: 'retired', status: 'revoked' }),
          secretRow({ id: 'sec-3', label: 'old', status: 'expired' }),
        ]),
    })
    const activeLabel = await screen.findByText('ci')
    const revokedLabel = screen.getByText('retired')
    const expiredLabel = screen.getByText('old')
    const activeColor = getComputedStyle(activeLabel).color
    expect(getComputedStyle(revokedLabel).color).not.toBe(activeColor)
    expect(getComputedStyle(expiredLabel).color).not.toBe(activeColor)
    const revokedCell = revokedLabel.closest('td')
    const expiredCell = expiredLabel.closest('td')
    if (revokedCell === null || expiredCell === null) {
      throw new Error('terminal label cells did not render')
    }
    const revokedInstant = revokedCell.querySelectorAll('div')[1]
    const expiredInstant = expiredCell.querySelectorAll('div')[1]
    if (revokedInstant === undefined || expiredInstant === undefined) {
      throw new Error('terminal instant lines did not render')
    }
    expect(getComputedStyle(revokedLabel).color).toBe(
      getComputedStyle(revokedInstant).color,
    )
    expect(getComputedStyle(expiredLabel).color).toBe(
      getComputedStyle(expiredInstant).color,
    )
    const activeIssuer = screen.getAllByText('Operator (operator)')[0]
    const revokedIssuer = screen.getAllByText('Operator (operator)')[1]
    if (activeIssuer === undefined || revokedIssuer === undefined) {
      throw new Error('issuer cells did not render')
    }
    expect(getComputedStyle(revokedIssuer).color).not.toBe(
      getComputedStyle(activeIssuer).color,
    )
  })

  it('presents the expiry input in the interface language', async () => {
    const { i18n } = renderSection({
      listServiceSecrets: () => Promise.resolve([]),
    })
    expect(
      screen.getByLabelText(zhCN.serviceAccounts.secrets.expiryLabel),
    ).toHaveAttribute('lang', 'zh-CN')

    await act(async () => {
      await i18n.changeLanguage('en-US')
    })
    expect(
      screen.getByLabelText(enUS.serviceAccounts.secrets.expiryLabel),
    ).toHaveAttribute('lang', 'en-US')
  })

  it('uses a datetime-local expiry input with distinct out-of-range and gap messages', async () => {
    const user = userEvent.setup()
    const first = renderSection(
      { listServiceSecrets: () => Promise.resolve([]) },
      { timeZone: 'UTC' },
    )
    const expiry = screen.getByLabelText(
      zhCN.serviceAccounts.secrets.expiryLabel,
    )
    expect(expiry).toHaveAttribute('type', 'datetime-local')
    fireEvent.change(expiry, { target: { value: '10000-01-01T00:00' } })
    expect(
      await screen.findByText(zhCN.serviceAccounts.secrets.expiryOutOfRange),
    ).toBeInTheDocument()
    first.unmount()

    renderSection(
      { listServiceSecrets: () => Promise.resolve([]) },
      { timeZone: 'America/New_York' },
    )
    const secondExpiry = screen.getByLabelText(
      zhCN.serviceAccounts.secrets.expiryLabel,
    )
    fireEvent.change(secondExpiry, {
      target: { value: '2027-03-14T02:30' },
    })
    expect(
      await screen.findByText(zhCN.serviceAccounts.secrets.expiryTimeUnavailable),
    ).toBeInTheDocument()
    expect(user).toBeDefined()
  })
})
