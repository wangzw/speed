import { describe, expect, it } from 'vitest'
import { waitForCondition } from '@speed/test-utils/wait'
import { buttonClasses } from '@mui/material/Button'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AccountsPage } from './AccountsPage.js'
import type {
  AdminAccount,
  AdminCreateAccountInput,
  AdminPatchAccountInput,
  AdminResetPasswordInput,
  AdminSetAccountStatusInput,
} from './operations.js'
import { renderWithProviders } from '../test-utils/render.js'
import { accountFixture } from '../test-utils/operations.js'
import {
  fill,
  byName,
  byIdentifier,
  byNameAndIdentifier,
  ACCOUNT_ID,
  DETAIL_PANEL_NAME,
  MFA_SAVED,
  withAccounts,
  search,
  openDetail,
  PANEL_CLOSE_LABEL,
  confirmDeleteDialog,
  CREATE_PANEL_NAME,
  openCreate,
  confirmDialog,
  FORBIDDEN,
  FORBIDDEN_TEXT,
  USERNAME_IMMUTABLE,
  USERNAME_IMMUTABLE_TEXT,
  ALL_DETAIL_WRITES,
} from '../test-utils/accounts-page.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }
import enUS from './locales/en-US.json' with { type: 'json' }

describe('AccountsPage', () => {
  it('marks the detail panel behind its open status menu inert', async () => {
    const user = userEvent.setup()
    renderWithProviders(<AccountsPage />, { operations: withAccounts() })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', {
      name: DETAIL_PANEL_NAME,
    })
    await user.click(
      within(panel).getByLabelText(zhCN.accounts.status.label),
    )
    await screen.findByRole('option', {
      name: zhCN.accounts.status.disabled,
    })
    expect(panel.closest('[inert]')).not.toBeNull()
  })

  it('describes each unmet precondition on its write control', async () => {
    const user = userEvent.setup()
    renderWithProviders(<AccountsPage />, { operations: withAccounts() })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    const submit = (name: string): HTMLElement =>
      within(panel).getByRole('button', { name })

    expect(submit(zhCN.accounts.mfa.submit)).toHaveAccessibleDescription(
      zhCN.accounts.mfa.unchanged,
    )
    expect(submit(zhCN.accounts.patch.submit)).toHaveAccessibleDescription(
      zhCN.accounts.patch.unchanged,
    )
    expect(submit(zhCN.accounts.password.submit)).toHaveAccessibleDescription(
      zhCN.accounts.password.unavailable,
    )
    expect(
      submit(zhCN.accounts.addIdentifier.submit),
    ).toHaveAccessibleDescription(zhCN.accounts.addIdentifier.unavailable)
  })

  it('draws each write submit solid, the JSON disclosure as text and the MFA reset as danger', async () => {
    const user = userEvent.setup()
    renderWithProviders(<AccountsPage />, { operations: withAccounts() })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    for (const name of [
      zhCN.accounts.status.submit,
      zhCN.accounts.mfa.submit,
      zhCN.accounts.password.submit,
      zhCN.accounts.patch.submit,
      zhCN.accounts.addIdentifier.submit,
    ]) {
      expect(
        await within(panel).findByRole('button', { name }),
        name,
      ).toHaveClass(buttonClasses.contained)
    }
    const json = within(panel).getByRole('button', {
      name: zhCN.accounts.attributes.advanced,
    })
    expect(json).toHaveClass(buttonClasses.text)
    expect(json).not.toHaveClass(buttonClasses.outlined)
    const resetMfa = within(panel).getByRole('button', {
      name: zhCN.accounts.resetMFA,
    })
    expect(resetMfa).toHaveClass(buttonClasses.outlined)
    expect(resetMfa).toHaveClass(buttonClasses.colorError)
  })

  it('points the patch control at the field error instead of repeating it', async () => {
    const user = userEvent.setup()
    renderWithProviders(<AccountsPage />, { operations: withAccounts() })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.accounts.attributes.advanced,
      }),
    )
    const attributes = within(panel).getByLabelText(
      zhCN.accounts.patch.attributesLabel,
    )
    await user.clear(attributes)
    await user.type(attributes, 'not json')
    expect(
      within(panel).getByRole('button', { name: zhCN.accounts.patch.submit }),
    ).toHaveAccessibleDescription(zhCN.accounts.attributes.jsonInvalid)
  })

  it('refuses activation of an unavailable control by click, Enter and Space', async () => {
    const user = userEvent.setup()
    const calls: AdminResetPasswordInput[] = []
    const operations = withAccounts({
      resetPassword: (input) => {
        calls.push(input)
        return Promise.resolve()
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const submit = screen.getByRole('button', {
      name: zhCN.accounts.password.submit,
    })
    submit.focus()
    expect(submit).toHaveFocus()
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    await user.click(submit)
    expect(calls).toEqual([])
  })

  it('sends no create request from an unavailable submit by click or Enter', async () => {
    const user = userEvent.setup()
    const created: AdminCreateAccountInput[] = []
    const operations = withAccounts({
      createAccount: (input) => {
        created.push(input)
        return Promise.resolve(accountFixture())
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    const panel = await openCreate(user)
    const submit = within(panel).getByRole('button', {
      name: zhCN.accounts.create.submit,
    })
    expect(submit).toHaveAccessibleDescription(
      zhCN.accounts.create.submitUnavailable,
    )
    await user.click(submit)
    within(panel)
      .getByLabelText(zhCN.accounts.create.displayNameLabel)
      .focus()
    await user.keyboard('{Enter}')
    expect(created).toEqual([])
  })

  it('sends no second create request from a programmatic submit while the first is in flight', async () => {
    const user = userEvent.setup()
    let finish: (() => void) | undefined
    const created: AdminCreateAccountInput[] = []
    const operations = withAccounts({
      createAccount: (input) => {
        created.push(input)
        return new Promise((resolve) => {
          finish = () => resolve(accountFixture())
        })
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    const panel = await openCreate(user)
    await user.type(
      within(panel).getByLabelText(zhCN.accounts.create.displayNameLabel),
      'Grace',
    )
    await user.type(
      within(panel).getByLabelText(zhCN.accounts.create.usernameLabel),
      'grace',
    )
    const form = panel.querySelector('form') as HTMLFormElement

    fireEvent.submit(form)
    await waitFor(() => expect(created).toHaveLength(1))
    await act(async () => {
      fireEvent.submit(form)
    })
    expect(created).toHaveLength(1)

    await act(async () => {
      finish?.()
    })
  })

  it('renders a username-immutable refusal as its own text, not the generic conflict', async () => {
    const user = userEvent.setup()
    const operations = withAccounts({
      getAccount: () =>
        Promise.resolve(
          accountFixture({
            display_name: 'Operator',
            identifiers: [
              {
                id: 'ident-ada-email',
                kind: 'email',
                value: 'ada@example.com',
                proven: true,
                sign_in: false,
                contact: false,
                default_contact: false,
              },
            ],
          }),
        ),
      removeIdentifier: () => Promise.reject(USERNAME_IMMUTABLE),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    await user.click(
      await within(panel).findByRole('button', {
        name: fill(zhCN.accounts.identifiers.removeAria, {
          identifier: 'ada@example.com',
        }),
      }),
    )
    await confirmDialog(user, zhCN.accounts.removeIdentifier.confirmLabel)

    const alert = await within(panel).findByRole('alert')
    expect(alert).toHaveTextContent(USERNAME_IMMUTABLE_TEXT)
    expect(alert).not.toHaveTextContent(zhCN.errors.authn.conflict)
  })

  it('confirms before removing a named identifier', async () => {
    const user = userEvent.setup()
    const removed: string[] = []
    const operations = withAccounts({
      getAccount: () =>
        Promise.resolve(
          accountFixture({
            display_name: 'Operator',
            identifiers: [
              {
                id: 'ident-ada-email',
                kind: 'email',
                value: 'ada@example.com',
                proven: true,
                sign_in: false,
                contact: false,
                default_contact: false,
              },
            ],
          }),
        ),
      removeIdentifier: (input) => {
        removed.push(input.identifier)
        return Promise.resolve()
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    await user.click(
      await within(panel).findByRole('button', {
        name: fill(zhCN.accounts.identifiers.removeAria, {
          identifier: 'ada@example.com',
        }),
      }),
    )
    await confirmDialog(user, zhCN.accounts.removeIdentifier.confirmLabel)
    await waitForCondition(() => {
      expect(removed).toEqual(['ident-ada-email'])
    })
  })

  const WRITE_NOTICES: Readonly<
    Record<
      string,
      {
        readonly notice: string
        readonly unnamed: string
        readonly values?: Readonly<Record<string, string>>
      }
    >
  > = {
    'reset all MFA factors': {
      notice: zhCN.accounts.mfaReset,
      unnamed: zhCN.accounts.mfaResetUnnamed,
    },
    'revoke all sessions': {
      notice: zhCN.accounts.sessionsRevoked,
      unnamed: zhCN.accounts.sessionsRevokedUnnamed,
    },
    'revoke one session': {
      notice: zhCN.accounts.sessionRevoked,
      unnamed: zhCN.accounts.sessionRevokedUnnamed,
      values: { session: 'sess-1' },
    },
    'remove one sign-in identifier': {
      notice: zhCN.accounts.identifierRemoved,
      unnamed: zhCN.accounts.identifierRemovedUnnamed,
      values: { loginIdentifier: 'ada@example.com' },
    },
    'change the account status': {
      notice: zhCN.accounts.statusDisabled,
      unnamed: zhCN.accounts.statusDisabledUnnamed,
    },
    'change the MFA requirement': {
      notice: zhCN.accounts.mfaSaved,
      unnamed: zhCN.accounts.mfaSavedUnnamed,
    },
    'patch the account': {
      notice: zhCN.accounts.patchSaved,
      unnamed: zhCN.accounts.patchSavedUnnamed,
    },
    'reset the password': {
      notice: zhCN.accounts.passwordReset,
      unnamed: zhCN.accounts.passwordResetUnnamed,
    },
    'add a login identifier': {
      notice: zhCN.accounts.identifierAdded,
      unnamed: zhCN.accounts.identifierAddedUnnamed,
      values: { loginIdentifier: 'ada@example.com' },
    },
  }

  function noticeMeta(label: string): {
    readonly notice: string
    readonly unnamed: string
    readonly values?: Readonly<Record<string, string>>
  } {
    const meta = WRITE_NOTICES[label]
    if (meta === undefined) {
      throw new Error(`no notice metadata for ${label}`)
    }
    return meta
  }

  const REMOVABLE_EMAIL: AdminAccount['identifiers'][number] = {
    id: 'ident-ada-email',
    kind: 'email',
    value: 'ada@example.com',
    proven: true,
    sign_in: false,
    contact: false,
    default_contact: false,
  }

  const NOTICE_IDENTIFIERS: AdminAccount['identifiers'] = [
    { id: 'id-ada', kind: 'username', value: 'ada', proven: false, sign_in: true, contact: false, default_contact: false },
    REMOVABLE_EMAIL,
  ]

  function identityLabelOf(
    displayName: string,
    identifiers: AdminAccount['identifiers'],
  ): string {
    const username =
      identifiers.find((identifier) => identifier.kind === 'username')
        ?.value ?? ''
    if (displayName !== '' && username !== '') {
      return `${displayName} (${username})`
    }
    if (username !== '') {
      return username
    }
    return displayName !== '' ? displayName : zhCN.common.accountUnavailable
  }

  async function driveDetailNotice(
    user: ReturnType<typeof userEvent.setup>,
    entry: (typeof ALL_DETAIL_WRITES)[number],
    displayName: string,
    identifiers: AdminAccount['identifiers'],
  ): Promise<HTMLElement> {
    const operations = withAccounts({
      ...entry.operations(false),
      getAccount: () =>
        Promise.resolve(
          accountFixture({ display_name: displayName, identifiers }),
        ),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', {
      name: identityLabelOf(displayName, identifiers),
    })
    await entry.drive(user, panel)
    return panel
  }

  async function confirmDelete(
    user: ReturnType<typeof userEvent.setup>,
  ): Promise<void> {
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    await confirmDeleteDialog(user, dialog)
  }

  describe.each(ALL_DETAIL_WRITES)(
    'detail notice: $label',
    (entry) => {
      const meta = noticeMeta(entry.label)

      it('names the account by display name and first identifier, never the id', async () => {
        const user = userEvent.setup()
        const panel = await driveDetailNotice(
          user,
          entry,
          'Ada',
          NOTICE_IDENTIFIERS,
        )
        const message = await within(panel).findByText(
          fill(meta.notice, {
            account: byNameAndIdentifier('Ada', 'ada'),
            ...meta.values,
          }),
        )
        expect(message).not.toHaveTextContent(ACCOUNT_ID)
      })

      it('names the account by its first identifier when the display name is empty, never the id', async () => {
        const user = userEvent.setup()
        const panel = await driveDetailNotice(
          user,
          entry,
          '',
          NOTICE_IDENTIFIERS,
        )
        const message = await within(panel).findByText(
          fill(meta.notice, {
            account: byIdentifier('ada'),
            ...meta.values,
          }),
        )
        expect(message).not.toHaveTextContent(ACCOUNT_ID)
      })

      it('uses the neutral sentence when neither resolves, never the id', async () => {
        const user = userEvent.setup()
        const panel = await driveDetailNotice(
          user,
          entry,
          '',
          [REMOVABLE_EMAIL],
        )
        const message = await within(panel).findByText(
          fill(meta.unnamed, meta.values ?? {}),
        )
        expect(message).not.toHaveTextContent(ACCOUNT_ID)
      })
    },
  )

  describe.each<{
    label: 'create' | 'delete'
    notice: string
    unnamed: string
  }>([
    {
      label: 'create',
      notice: zhCN.accounts.created,
      unnamed: zhCN.accounts.createdUnnamed,
    },
    {
      label: 'delete',
      notice: zhCN.accounts.deleted,
      unnamed: zhCN.accounts.deletedUnnamed,
    },
  ])('list notice: $label', ({ label, notice, unnamed }) => {
    it('names the account by display name and first identifier, never the id', async () => {
      const user = userEvent.setup()
      const expected = fill(notice, {
        account: byNameAndIdentifier('Ada', 'ada'),
      })
      await driveListNotice(user, label, 'Ada', NOTICE_IDENTIFIERS)
      const message = await screen.findByText(expected)
      expect(message).not.toHaveTextContent(ACCOUNT_ID)
    })

    it('names the account by its first identifier when the display name is empty, never the id', async () => {
      const user = userEvent.setup()
      const expected = fill(notice, { account: byIdentifier('ada') })
      await driveListNotice(user, label, '', NOTICE_IDENTIFIERS)
      const message = await screen.findByText(expected)
      expect(message).not.toHaveTextContent(ACCOUNT_ID)
    })

    it('uses the neutral sentence when neither resolves, never the id', async () => {
      const user = userEvent.setup()
      await driveListNotice(user, label, '', [REMOVABLE_EMAIL])
      const message = await screen.findByText(unnamed)
      expect(message).not.toHaveTextContent(ACCOUNT_ID)
    })
  })

  async function driveListNotice(
    user: ReturnType<typeof userEvent.setup>,
    label: 'create' | 'delete',
    displayName: string,
    identifiers: AdminAccount['identifiers'],
  ): Promise<void> {
    const view = accountFixture({ display_name: displayName, identifiers })
    if (label === 'create') {
      const operations = withAccounts({
        createAccount: () => Promise.resolve(view),
      })
      renderWithProviders(<AccountsPage />, { operations })
      await search(user)
      await screen.findByText('Ada Lovelace')
      const panel = await openCreate(user)
      await user.type(
        within(panel).getByLabelText(zhCN.accounts.create.displayNameLabel),
        'Grace',
      )
      await user.type(
        within(panel).getByLabelText(zhCN.accounts.create.usernameLabel),
        'grace',
      )
      await user.click(
        within(panel).getByRole('button', { name: zhCN.accounts.create.submit }),
      )
      await waitFor(() => {
        expect(
          screen.queryByRole('dialog', { name: CREATE_PANEL_NAME }),
        ).not.toBeInTheDocument()
      })
      return
    }

    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({ accounts: [view], next_cursor: '' }),
      getAccount: () => Promise.resolve(view),
      deleteAccount: () => Promise.resolve(),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await search(user)
    const identity = identityLabelOf(displayName, identifiers)
    await user.click(
      await screen.findByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: identity }),
      }),
    )
    const panel = await screen.findByRole('dialog', { name: identity })
    await user.click(
      await within(panel).findByRole('button', {
        name: zhCN.accounts.deleteTitle,
      }),
    )
    await confirmDelete(user)
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: identity }),
      ).not.toBeInTheDocument(),
    )
  }

  it('keeps the detail panel busy while any of its scopes is in flight', async () => {    const user = userEvent.setup()
    let finish: (() => void) | undefined
    const operations = withAccounts({
      resetPassword: () =>
        new Promise<void>((resolve) => {
          finish = resolve
        }),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    await user.type(within(panel).getByLabelText(zhCN.accounts.password.label), 'secret123')
    await user.click(within(panel).getByRole('button', { name: zhCN.accounts.password.submit }))

    await waitFor(() =>
      expect(
        within(panel).getByRole('button', { name: PANEL_CLOSE_LABEL }),
      ).toHaveAttribute('aria-disabled', 'true'),
    )
    fireEvent.keyDown(panel, { key: 'Escape' })
    expect(
      screen.getByRole('dialog', { name: DETAIL_PANEL_NAME }),
    ).toBeInTheDocument()

    await act(async () => {
      finish?.()
    })
    await waitFor(() =>
      expect(
        within(panel).getByRole('button', { name: PANEL_CLOSE_LABEL }),
      ).not.toHaveAttribute('aria-disabled', 'true'),
    )
    fireEvent.click(within(panel).getByRole('button', { name: PANEL_CLOSE_LABEL }))
    await waitFor(() => {
      expect(
        screen.queryByRole('dialog', { name: DETAIL_PANEL_NAME }),
      ).not.toBeInTheDocument()
    })
  })

  it('confirms disabling a user account once, naming the immediate session end', async () => {
    const user = userEvent.setup()
    const calls: AdminSetAccountStatusInput[] = []
    const operations = withAccounts({
      setAccountStatus: (input) => {
        calls.push(input)
        return Promise.resolve(accountFixture({ status: 'disabled' }))
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    await user.click(within(panel).getByLabelText(zhCN.accounts.status.label))
    await user.click(await screen.findByRole('option', { name: zhCN.accounts.status.disabled }))
    await user.click(within(panel).getByRole('button', { name: zhCN.accounts.status.submit }))
    const title = fill(zhCN.accounts.disableConfirm.title, {
      account: byName('Operator'),
    })
    expect(title).toContain('「Operator」')
    expect(title).not.toContain('“「')
    expect(title).not.toContain('"「')
    const dialog = await screen.findByRole('dialog', { name: title })
    expect(within(dialog).getByText(zhCN.accounts.disableConfirm.message)).toBeInTheDocument()
    expect(zhCN.accounts.disableConfirm.message).toContain('全部会话立即结束')
    const confirm = within(dialog).getByRole('button', {
      name: zhCN.accounts.disableConfirm.confirmLabel,
    })
    expect(confirm).toHaveClass(buttonClasses.colorError)
    expect(confirm).not.toHaveClass(buttonClasses.colorPrimary)
    await user.click(within(dialog).getByRole('button', { name: zhCN.common.cancel }))
    await waitFor(() =>
      expect(screen.queryByRole('dialog', { name: title })).not.toBeInTheDocument(),
    )
    expect(calls).toEqual([])
    await user.click(within(panel).getByRole('button', { name: zhCN.accounts.status.submit }))
    const again = await screen.findByRole('dialog', { name: title })
    await user.click(
      within(again).getByRole('button', {
        name: zhCN.accounts.disableConfirm.confirmLabel,
      }),
    )
    await waitForCondition(() => {
      expect(calls).toEqual([{ id: ACCOUNT_ID, status: 'disabled' }])
    })
  })

  it('names the user-account disable confirmation in en-US with one pair of quotes', async () => {
    const user = userEvent.setup()
    renderWithProviders(<AccountsPage />, {
      operations: withAccounts(),
      language: 'en-US',
    })
    await user.type(
      screen.getByLabelText(enUS.accounts.identifierLabel),
      'ada',
    )
    await user.click(screen.getByRole('button', { name: enUS.accounts.search }))
    await screen.findByText('Ada Lovelace')
    await user.click(
      screen.getByRole('button', {
        name: fill(enUS.accounts.manageAria, { name: 'Ada Lovelace' }),
      }),
    )
    const panel = await screen.findByRole('dialog', { name: 'Operator' })
    await user.click(within(panel).getByLabelText(enUS.accounts.status.label))
    await user.click(
      await screen.findByRole('option', { name: enUS.accounts.status.disabled }),
    )
    await user.click(
      within(panel).getByRole('button', { name: enUS.accounts.status.submit }),
    )
    const title = fill(enUS.accounts.disableConfirm.title, {
      account: fill(enUS.common.accountReference.name, { name: 'Operator' }),
    })
    expect(title).toBe('Disable account "Operator"')
    const dialog = await screen.findByRole('dialog', { name: title })
    expect(
      within(dialog).getByRole('button', {
        name: enUS.accounts.disableConfirm.confirmLabel,
      }),
    ).toBeInTheDocument()
  })

  it('enables a user account without a confirmation', async () => {
    const user = userEvent.setup()
    const calls: AdminSetAccountStatusInput[] = []
    const operations = withAccounts({
      getAccount: () => Promise.resolve(accountFixture({ status: 'disabled' })),
      setAccountStatus: (input) => {
        calls.push(input)
        return Promise.resolve(accountFixture({ status: 'active' }))
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    await user.click(within(panel).getByLabelText(zhCN.accounts.status.label))
    await user.click(await screen.findByRole('option', { name: zhCN.accounts.status.active }))
    await user.click(within(panel).getByRole('button', { name: zhCN.accounts.status.submit }))
    await waitForCondition(() => {
      expect(calls).toEqual([{ id: ACCOUNT_ID, status: 'active' }])
    })
    expect(
      screen.queryByRole('button', {
        name: zhCN.accounts.disableConfirm.confirmLabel,
      }),
    ).not.toBeInTheDocument()
  })

  it('keeps each control group\'s outcome in its own region', async () => {
    const user = userEvent.setup()
    const operations = withAccounts({
      setAccountStatus: () => Promise.reject(FORBIDDEN),
      setMFARequired: () => Promise.resolve(),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })

    await user.click(within(panel).getByLabelText(zhCN.accounts.status.label))
    await user.click(await screen.findByRole('option', { name: zhCN.accounts.status.disabled }))
    await user.click(within(panel).getByRole('button', { name: zhCN.accounts.status.submit }))
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.accounts.disableConfirm.confirmLabel,
      }),
    )
    expect(await within(panel).findByRole('alert')).toHaveTextContent(FORBIDDEN_TEXT)

    await user.click(within(panel).getByLabelText(zhCN.accounts.mfa.label))
    await user.click(await screen.findByRole('option', { name: zhCN.accounts.mfa.required }))
    await user.click(within(panel).getByRole('button', { name: zhCN.accounts.mfa.submit }))
    expect(
      await within(panel).findByText(MFA_SAVED),
    ).toBeInTheDocument()
    expect(within(panel).getByRole('alert')).toHaveTextContent(FORBIDDEN_TEXT)
  })

  it('edits attributes field by field and saves the complete map', async () => {
    const user = userEvent.setup()
    const patched: AdminPatchAccountInput[] = []
    const operations = withAccounts({
      getAccount: () =>
        Promise.resolve(
          accountFixture({ attributes: { team: 'core', region: 'eu' } }),
        ),
      patchAccount: (input) => {
        patched.push(input)
        return Promise.resolve(accountFixture())
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    await within(panel).findByText(
      fill(zhCN.accounts.detail.displayNameLine, { value: 'Operator' }),
    )
    const profile = within(panel).getByRole('region', {
      name: zhCN.accounts.section.profile,
    })
    expect(within(profile).getByText('team')).toBeInTheDocument()
    expect(within(profile).getByText('region')).toBeInTheDocument()
    const team = within(profile).getByRole('textbox', { name: 'team' })
    expect(team).toHaveValue('core')
    await user.clear(team)
    await user.type(team, 'platform')
    await user.click(
      within(profile).getByRole('button', { name: zhCN.accounts.patch.submit }),
    )
    await waitForCondition(() => {
      expect(patched).toEqual([
        { id: ACCOUNT_ID, attributes: { team: 'platform', region: 'eu' } },
      ])
    })
  })

  it('blocks a duplicate attribute name and explains the field error', async () => {
    const user = userEvent.setup()
    renderWithProviders(<AccountsPage />, {
      operations: withAccounts({
        getAccount: () =>
          Promise.resolve(accountFixture({ attributes: { team: 'core' } })),
      }),
    })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    await within(panel).findByText(
      fill(zhCN.accounts.detail.displayNameLine, { value: 'Operator' }),
    )
    const profile = within(panel).getByRole('region', {
      name: zhCN.accounts.section.profile,
    })
    await user.type(
      within(profile).getByLabelText(zhCN.accounts.attributes.keyLabel),
      'team',
    )
    await user.type(
      within(profile).getByLabelText(zhCN.accounts.attributes.valueLabel),
      'other',
    )
    await user.click(
      within(profile).getByRole('button', { name: zhCN.accounts.attributes.add }),
    )
    expect(
      within(profile).getByText(zhCN.accounts.attributes.keyInvalid),
    ).toBeInTheDocument()
    const save = within(profile).getByRole('button', {
      name: zhCN.accounts.patch.submit,
    })
    expect(save).toHaveAttribute('aria-disabled', 'true')
    expect(save).toHaveAccessibleDescription(
      zhCN.accounts.attributes.keyInvalid,
    )
  })

  it('keeps raw JSON behind the disclosure and refuses to collapse invalid JSON', async () => {
    const user = userEvent.setup()
    renderWithProviders(<AccountsPage />, {
      operations: withAccounts({
        getAccount: () =>
          Promise.resolve(
            accountFixture({ attributes: { team: 'core', region: 'eu' } }),
          ),
      }),
    })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    await within(panel).findByText(
      fill(zhCN.accounts.detail.displayNameLine, { value: 'Operator' }),
    )
    const profile = within(panel).getByRole('region', {
      name: zhCN.accounts.section.profile,
    })
    expect(
      within(profile).queryByLabelText(zhCN.accounts.patch.attributesLabel),
    ).toBeNull()
    const disclosure = within(profile).getByRole('button', {
      name: zhCN.accounts.attributes.advanced,
    })
    await user.click(disclosure)
    const jsonField = within(profile).getByLabelText(
      zhCN.accounts.patch.attributesLabel,
    )
    expect(JSON.parse((jsonField as HTMLTextAreaElement).value)).toEqual({
      team: 'core',
      region: 'eu',
    })
    await user.clear(jsonField)
    await user.type(jsonField, 'not json')
    expect(
      within(profile).getByText(zhCN.accounts.attributes.jsonInvalid),
    ).toBeInTheDocument()
    const save = within(profile).getByRole('button', {
      name: zhCN.accounts.patch.submit,
    })
    expect(save).toHaveAttribute('aria-disabled', 'true')
    expect(save).toHaveAccessibleDescription(
      zhCN.accounts.attributes.jsonInvalid,
    )
    await user.click(disclosure)
    expect(jsonField).toBeInTheDocument()
  })

  it('states the new status and the ended sign-ins in the status result', async () => {
    const user = userEvent.setup()
    const operations = withAccounts({
      setAccountStatus: (input) =>
        Promise.resolve(accountFixture({ status: input.status })),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    await user.click(within(panel).getByLabelText(zhCN.accounts.status.label))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.disabled }),
    )
    await user.click(
      within(panel).getByRole('button', { name: zhCN.accounts.status.submit }),
    )
    await confirmDialog(user, zhCN.accounts.disableConfirm.confirmLabel)
    expect(
      await within(panel).findByText(
        fill(zhCN.accounts.statusDisabled, { account: byName('Operator') }),
      ),
    ).toBeInTheDocument()
  })

  it('states the restored status when an account is enabled', async () => {
    const user = userEvent.setup()
    const operations = withAccounts({
      getAccount: () => Promise.resolve(accountFixture({ status: 'disabled' })),
      setAccountStatus: () =>
        Promise.resolve(accountFixture({ status: 'active' })),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    await user.click(within(panel).getByLabelText(zhCN.accounts.status.label))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.active }),
    )
    await user.click(
      within(panel).getByRole('button', { name: zhCN.accounts.status.submit }),
    )
    expect(
      await within(panel).findByText(
        fill(zhCN.accounts.statusEnabled, { account: byName('Operator') }),
      ),
    ).toBeInTheDocument()
  })

  it('names the self-disabling refusal in the status feedback instead of the fallback', async () => {
    const user = userEvent.setup()
    const operations = withAccounts({
      setAccountStatus: () =>
        Promise.reject({
          status: 409,
          code: 'authn.cannot_disable_self',
          message: 'cannot disable self',
        }),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })

    await user.click(within(panel).getByLabelText(zhCN.accounts.status.label))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.disabled }),
    )
    await user.click(
      within(panel).getByRole('button', { name: zhCN.accounts.status.submit }),
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.accounts.disableConfirm.confirmLabel,
      }),
    )

    expect(zhCN.errors.authn.cannot_disable_self).toBeTypeOf('string')
    const alert = await within(panel).findByRole('alert')
    expect(alert).toHaveTextContent(zhCN.errors.authn.cannot_disable_self)
    expect(alert).not.toHaveTextContent(zhCN.errors.unknown)
    expect(
      within(panel).getByText(
        fill(zhCN.accounts.detail.statusLine, {
          value: zhCN.accounts.status.active,
        }),
      ),
    ).toBeInTheDocument()
  })
})
