import { expect, type Locator, type Page } from '@playwright/test'

import { waitForVerificationCode } from '../fixtures/log'
import type { E2EServer } from '../fixtures/server'
import { scaledTimeout } from '../fixtures/time-scale'
import type { Accounts } from './accounts'
import { copy, copyKey } from './i18n'
import {
  cell,
  columnIndex,
  escapeRegExp,
  grantsSection,
  openAccountMenu,
  openOrganizationPage,
  rolesSection,
} from './organization-admin'
import { chooseSelectOption } from './select-option'
import { nextTotpCode, type TotpWindowTracker } from './totp'

export type SecretColumn = 'label' | 'issuer' | 'status' | 'actions'

/** The instants a secret row lists under its label. */
export type SecretInstant = 'created' | 'expires' | 'lastUsed'

/** Opens the organization admin plane's service accounts page for the current tenant. */
export async function openOrganizationServiceAccountsPage(
  page: Page,
): Promise<void> {
  await openAccountMenu(page)
  await page
    .getByRole('menu')
    .getByRole('menuitem', {
      name: copy('adminUi', 'organization.nav.serviceAccounts'),
      exact: true,
    })
    .click()
  await expect(
    page.getByRole('heading', {
      level: 1,
      name: copy('adminUi', 'serviceAccounts.title'),
      exact: true,
    }),
  ).toBeVisible()
}

/** The service accounts list region. */
export function serviceAccountsList(page: Page): Locator {
  return page.getByRole('group', {
    name: copy('adminUi', 'serviceAccounts.listRegion'),
    exact: true,
  })
}

/** The service account row holding the given display name. */
export function serviceAccountRow(
  page: Page,
  displayName: string,
): Locator {
  return serviceAccountsList(page)
    .getByRole('table')
    .locator('tbody tr')
    .filter({ has: page.getByText(displayName, { exact: true }) })
}

/** The status cell of one service account row. */
export async function serviceAccountRowStatus(
  page: Page,
  displayName: string,
): Promise<string> {
  const table = serviceAccountsList(page).getByRole('table')
  const statusColumn = await columnIndex(
    table,
    copy('adminUi', 'serviceAccounts.column.status'),
  )
  const row = serviceAccountRow(page, displayName)
  await expect(row).toHaveCount(1)
  return (await cell(row, statusColumn).innerText()).trim()
}

/** The empty state shown when the list holds no service account. */
export function serviceAccountsEmpty(page: Page): Locator {
  return serviceAccountsList(page).getByText(
    copy('adminUi', 'serviceAccounts.empty.title'),
    { exact: true },
  )
}

/** The page header's button opening the service account create form. */
export function newServiceAccountButton(page: Page): Locator {
  return page
    .getByRole('heading', {
      level: 1,
      name: copy('adminUi', 'serviceAccounts.title'),
      exact: true,
    })
    .locator('xpath=ancestor::header[1]')
    .getByRole('button', {
      name: copy('adminUi', 'serviceAccounts.createButton'),
      exact: true,
    })
}

/** The service account create panel. */
export function createServiceAccountPanel(page: Page): Locator {
  return page.getByRole('dialog', {
    name: copy('adminUi', 'serviceAccounts.create.title'),
    exact: true,
  })
}

/** Creates a service account through the create panel and waits for its notice. */
export async function createServiceAccount(
  page: Page,
  displayName: string,
): Promise<void> {
  await newServiceAccountButton(page).click()
  const panel = createServiceAccountPanel(page)
  await expect(panel).toBeVisible()
  await panel
    .getByLabel(copy('adminUi', 'serviceAccounts.create.displayNameLabel'), {
      exact: true,
    })
    .fill(displayName)
  await panel
    .getByRole('button', {
      name: copy('adminUi', 'serviceAccounts.create.submit'),
      exact: true,
    })
    .click()
  await expect(panel).toHaveCount(0)
  const detail = serviceAccountDetailPanel(page, displayName)
  await expect(detail).toBeVisible()
  await expect(
    detail.getByText(
      copy('adminUi', 'serviceAccounts.create.created', { name: displayName }),
      { exact: true },
    ),
  ).toBeVisible()
  await closeServiceAccountDetail(page, displayName)
}

/** The service account detail panel, named after the account. */
export function serviceAccountDetailPanel(
  page: Page,
  displayName: string,
): Locator {
  return page.getByRole('dialog', { name: displayName, exact: true })
}

/** The control opening one service account's detail panel. */
export function manageServiceAccountButton(
  page: Page,
  displayName: string,
): Locator {
  return serviceAccountRow(page, displayName).getByRole('button', {
    name: copy('adminUi', 'serviceAccounts.manageAria', {
      name: displayName,
    }),
    exact: true,
  })
}

/** Opens one service account's detail panel and waits for its identifier line. */
export async function openServiceAccountDetail(
  page: Page,
  displayName: string,
): Promise<Locator> {
  await manageServiceAccountButton(page, displayName).click()
  const detail = serviceAccountDetailPanel(page, displayName)
  await expect(detail).toBeVisible()
  await expect(
    detail.getByText(copy('adminUi', 'serviceAccounts.detail.identifierLabel'), {
      exact: true,
    }),
  ).toBeVisible()
  return detail
}

/** Reads the service account identifier shown in the detail panel. */
export async function readServiceAccountIdentifier(
  detail: Locator,
): Promise<string> {
  const label = detail.getByText(
    copy('adminUi', 'serviceAccounts.detail.identifierLabel'),
    { exact: true },
  )
  await expect(label).toBeVisible()
  const infoText = await label
    .locator('xpath=following-sibling::dd[1]')
    .innerText()
  const value = (infoText.split(/\r?\n/)[0] ?? '').trim()
  if (value === '') {
    throw new Error('the service account detail shows no identifier')
  }
  return value
}

/** Clicks Copy identifier and returns the identifier copied into the announcement. */
export async function copyServiceAccountIdentifier(
  detail: Locator,
): Promise<string> {
  const button = detail.getByRole('button', {
    name: copy('adminUi', 'serviceAccounts.detail.copyIdentifier'),
    exact: true,
  })
  await button.click()
  const status = button.locator('xpath=following-sibling::*[1]')
  const prefix = copy('uiKit', 'copyButton.copiedLabel', { value: '' })
  await expect(status).toContainText(prefix)
  const text = (await status.innerText()).trim()
  const value = text.slice(prefix.length).trim()
  if (value === '') {
    throw new Error('the Copy identifier control announced no identifier')
  }
  return value
}

/** Closes the service account detail panel. */
export async function closeServiceAccountDetail(
  page: Page,
  displayName: string,
): Promise<void> {
  const detail = serviceAccountDetailPanel(page, displayName)
  await detail
    .getByRole('button', {
      name: copy('adminUi', 'serviceAccounts.detail.closeAria', {
        name: displayName,
      }),
      exact: true,
    })
    .click()
  await expect(detail).toHaveCount(0)
}

/** The status section heading in the detail panel. */
export function serviceAccountStatusHeading(detail: Locator): Locator {
  return detail.getByRole('heading', {
    level: 3,
    name: copy('adminUi', 'serviceAccounts.status.title'),
    exact: true,
  })
}

/** The status action button for the requested next state. */
export function serviceAccountStatusButton(
  detail: Locator,
  next: 'disable' | 'enable',
): Locator {
  return detail.getByRole('button', {
    name: copy(
      'adminUi',
      next === 'disable'
        ? 'serviceAccounts.status.submitActive'
        : 'serviceAccounts.status.submitDisabled',
    ),
    exact: true,
  })
}

/** Disables the service account from its detail panel and waits for the notice. */
export async function disableServiceAccount(
  detail: Locator,
  accountName: string,
): Promise<void> {
  await serviceAccountStatusButton(detail, 'disable').click()
  const page = detail.page()
  const dialog = page.getByRole('dialog', {
    name: copy('adminUi', 'serviceAccounts.status.disableConfirm.title', {
      name: accountName,
    }),
    exact: true,
  })
  await expect(dialog).toBeVisible()
  await dialog
    .getByRole('button', {
      name: copy(
        'adminUi',
        'serviceAccounts.status.disableConfirm.confirmLabel',
      ),
      exact: true,
    })
    .click()
  await expect(
    detail.getByText(
      copy('adminUi', 'serviceAccounts.status.disabledSaved', {
        name: accountName,
      }),
      { exact: true },
    ),
  ).toBeVisible()
  await expect(serviceAccountStatusButton(detail, 'enable')).toBeVisible()
}

/** Enables the service account from its detail panel and waits for the notice. */
export async function enableServiceAccount(
  detail: Locator,
  accountName: string,
): Promise<void> {
  await serviceAccountStatusButton(detail, 'enable').click()
  await expect(
    detail.getByText(
      copy('adminUi', 'serviceAccounts.status.enabledSaved', {
        name: accountName,
      }),
      { exact: true },
    ),
  ).toBeVisible()
  await expect(serviceAccountStatusButton(detail, 'disable')).toBeVisible()
}

/** The roles section heading in the detail panel. */
export function serviceAccountRolesHeading(detail: Locator): Locator {
  return detail.getByRole('heading', {
    level: 3,
    name: copy('adminUi', 'serviceAccounts.roles.title'),
    exact: true,
  })
}

/** Binds a role to the service account through the detail panel's roles section. */
export async function bindServiceAccountRole(
  detail: Locator,
  accountName: string,
  role: string,
): Promise<void> {
  await expect(serviceAccountRolesHeading(detail)).toBeVisible()
  const page = detail.page()
  await chooseSelectOption(
    detail.getByRole('combobox', {
      name: copy('adminUi', 'serviceAccounts.roles.roleLabel'),
      exact: true,
    }),
    page.getByRole('option').filter({
      has: page.getByText(role, { exact: true }),
    }),
    role,
  )
  await detail
    .getByRole('button', {
      name: copy('adminUi', 'serviceAccounts.roles.bind'),
      exact: true,
    })
    .click()
  await expect(
    detail.getByText(
      copy('adminUi', 'serviceAccounts.roles.bindSaved', {
        account: accountName,
        role,
      }),
      { exact: true },
    ),
  ).toBeVisible()
  await expect(detail.locator('li').filter({ hasText: role })).toHaveCount(1)
}

/** Unbinds a role from the service account through the detail panel's roles section. */
export async function unbindServiceAccountRole(
  detail: Locator,
  accountName: string,
  role: string,
): Promise<void> {
  await detail
    .getByRole('button', {
      name: copy('adminUi', 'serviceAccounts.roles.unbindAria', { role }),
      exact: true,
    })
    .click()
  const dialog = detail.page().getByRole('dialog', {
    name: copy('adminUi', 'serviceAccounts.roles.unbindTitle'),
    exact: true,
  })
  await expect(dialog).toBeVisible()
  await expect(
    dialog.getByText(
      copy('adminUi', 'serviceAccounts.roles.unbindMessage', {
        role,
        account: accountName,
      }),
      { exact: true },
    ),
  ).toBeVisible()
  await dialog
    .getByRole('button', {
      name: copy('adminUi', 'serviceAccounts.roles.unbindConfirm'),
      exact: true,
    })
    .click()
  await expect(
    detail.getByText(
      copy('adminUi', 'serviceAccounts.roles.bindRemoved', {
        account: accountName,
        role,
      }),
      { exact: true },
    ),
  ).toBeVisible()
  await expect(detail.locator('li').filter({ hasText: role })).toHaveCount(0)
}

/** The secrets section heading in the detail panel. */
export function serviceAccountSecretsHeading(detail: Locator): Locator {
  return detail.getByRole('heading', {
    level: 3,
    name: copy('adminUi', 'serviceAccounts.secrets.title'),
    exact: true,
  })
}

/** The button issuing a service secret from the detail panel's secrets section. */
export function issueServiceSecretButton(detail: Locator): Locator {
  return detail.getByRole('button', {
    name: copy('adminUi', 'serviceAccounts.secrets.issue'),
    exact: true,
  })
}

/** Fills the issue form with the given label and optional expiry. */
export async function fillServiceSecretForm(
  detail: Locator,
  input: {
    readonly label?: string
    readonly expiry?: string
  },
): Promise<void> {
  await expect(serviceAccountSecretsHeading(detail)).toBeVisible()
  await detail
    .getByLabel(copy('adminUi', 'serviceAccounts.secrets.labelLabel'), {
      exact: true,
    })
    .fill(input.label ?? '')
  await detail
    .getByLabel(copy('adminUi', 'serviceAccounts.secrets.expiryLabel'), {
      exact: true,
    })
    .fill(input.expiry ?? '')
}

/** Fills the issue form with the given label and optional expiry, then clicks issue. */
export async function requestServiceSecret(
  detail: Locator,
  input: {
    readonly label?: string
    readonly expiry?: string
  },
): Promise<void> {
  await fillServiceSecretForm(detail, input)
  await issueServiceSecretButton(detail).click()
}

function handedOverMessage(label: string): string {
  return label === ''
    ? copy('adminUi', 'serviceAccounts.secrets.handedOverUnnamed')
    : copy('adminUi', 'serviceAccounts.secrets.handedOver', { label })
}

/** The one-time value panel for a labeled service secret. */
export function oneTimeSecretPanel(
  detail: Locator,
  label: string,
): Locator {
  return detail
    .getByRole('status')
    .filter({ hasText: handedOverMessage(label) })
}

/** The secret value shown in the one-time value panel. */
export function oneTimeSecretValue(
  detail: Locator,
  label: string,
): Locator {
  return oneTimeSecretPanel(detail, label)
    .getByText(handedOverMessage(label), { exact: true })
    .locator('xpath=following::p[1]')
}

/** Reads the one-time secret value, closes its panel, and returns the value. */
export async function takeOneTimeSecret(
  detail: Locator,
  accountName: string,
  label: string,
): Promise<string> {
  if (label === '') {
    throw new Error('taking a one-time secret needs its label')
  }
  const panel = oneTimeSecretPanel(detail, label)
  await expect(panel).toBeVisible()
  const value = (await oneTimeSecretValue(detail, label).innerText()).trim()
  if (value === '') {
    throw new Error('the one-time service secret panel shows no value')
  }
  await panel
    .getByRole('button', {
      name: copy('adminUi', 'serviceAccounts.secrets.closeAria', {
        account: accountName,
        label,
      }),
      exact: true,
    })
    .click()
  const discard = detail.page().getByRole('dialog', {
    name: copy('adminUi', 'serviceAccounts.secrets.discardTitle'),
    exact: true,
  })
  await expect(discard).toBeVisible()
  await discard
    .getByRole('button', {
      name: copy('adminUi', 'serviceAccounts.secrets.discardConfirm'),
      exact: true,
    })
    .click()
  await expect(discard).toHaveCount(0)
  await expect(panel).toHaveCount(0)
  return value
}

/** The secrets table row holding the given label. */
export function secretRow(detail: Locator, label: string): Locator {
  const page = detail.page()
  return detail
    .getByRole('table')
    .locator('tbody tr')
    .filter({ has: page.getByText(label, { exact: true }) })
}

/** Reads one column's text from a labeled secret row. */
export async function secretCellText(
  detail: Locator,
  label: string,
  column: SecretColumn,
): Promise<string> {
  const table = detail.getByRole('table')
  const index = await columnIndex(
    table,
    copy('adminUi', `serviceAccounts.secrets.column.${column}`),
  )
  const row = secretRow(detail, label)
  await expect(row).toHaveCount(1)
  await expect(cell(row, index)).toBeVisible()
  return (await cell(row, index).innerText()).trim()
}

/**
 * Reads one instant a labeled secret row lists under its label: finds the line
 * that starts with the instant's name, requires it to be visible, and returns
 * the value after the name's separator.
 */
export async function secretInstantText(
  detail: Locator,
  label: string,
  instant: SecretInstant,
): Promise<string> {
  const row = secretRow(detail, label)
  await expect(row).toHaveCount(1)
  const prefix = copy('adminUi', 'serviceAccounts.secrets.instant', {
    name: copy('adminUi', `serviceAccounts.secrets.column.${instant}`),
    value: '',
  })
  const line = row.getByText(new RegExp(`^${escapeRegExp(prefix)}`))
  await expect(line).toBeVisible()
  const text = (await line.innerText()).trim()
  expect(text.startsWith(prefix.trim())).toBe(true)
  return text.slice(prefix.trim().length).trim()
}

/** Revokes a labeled secret through its row confirmation and waits for the notice. */
export async function revokeServiceSecret(
  detail: Locator,
  label: string,
): Promise<void> {
  await secretRow(detail, label)
    .getByRole('button', {
      name: copy('adminUi', 'serviceAccounts.secrets.revokeAria', { label }),
      exact: true,
    })
    .click()
  const page = detail.page()
  const dialog = page.getByRole('dialog', {
    name: copy('adminUi', 'serviceAccounts.secrets.revokeTitle'),
    exact: true,
  })
  await expect(dialog).toBeVisible()
  await dialog
    .getByRole('button', {
      name: copy('adminUi', 'serviceAccounts.secrets.revokeConfirm'),
      exact: true,
    })
    .click()
  await expect(
    detail.getByText(
      copy('adminUi', 'serviceAccounts.secrets.revoked', { label }),
      { exact: true },
    ),
  ).toBeVisible()
}

/** The service account delete button in the detail panel. */
export function deleteServiceAccountButton(detail: Locator): Locator {
  return detail.getByRole('button', {
    name: copy('adminUi', 'serviceAccounts.delete.button'),
    exact: true,
  })
}

/** The delete confirmation dialog for one service account. */
export function deleteServiceAccountDialog(
  page: Page,
  displayName: string,
): Locator {
  return page.getByRole('dialog', {
    name: copy('adminUi', 'serviceAccounts.delete.confirmTitle', {
      name: displayName,
    }),
    exact: true,
  })
}

/** Deletes the service account through both confirmations and waits for its notice. */
export async function deleteServiceAccount(
  page: Page,
  detail: Locator,
  displayName: string,
): Promise<void> {
  await deleteServiceAccountButton(detail).click()
  const dialog = deleteServiceAccountDialog(page, displayName)
  await expect(dialog).toBeVisible()
  await dialog
    .getByRole('checkbox', {
      name: copy('adminUi', 'common.acknowledgeIrreversible'),
      exact: true,
    })
    .check()
  await dialog
    .getByRole('button', {
      name: copy('adminUi', 'serviceAccounts.delete.confirmLabel'),
      exact: true,
    })
    .click()
  await expect(
    page.getByText(
      copy('adminUi', 'serviceAccounts.delete.saved', { name: displayName }),
      { exact: true },
    ),
  ).toBeVisible()
  await expect(detail).toHaveCount(0)
}

/** The step-up dialog over an administration write. */
export function stepUpDialog(page: Page): Locator {
  return page.getByRole('dialog', {
    name: copy('adminUi', 'stepUp.title'),
    exact: true,
  })
}

/** Completes the open step-up dialog through the SMS factor sent to the proven phone. */
export async function completeStepUpSms(
  page: Page,
  server: E2EServer,
  phone: string,
): Promise<void> {
  const dialog = stepUpDialog(page)
  await expect(dialog).toBeVisible()
  const choice = dialog.getByRole('button', {
    name: copy('adminUi', 'stepUp.factorKind.sms'),
    exact: true,
  })
  await expect(choice).toBeVisible()
  const codeField = dialog.getByRole('textbox', {
    name: copy('adminUi', 'stepUp.codeLabel'),
    exact: true,
  })
  await expect(async () => {
    await expect(choice).toBeEnabled({ timeout: scaledTimeout(1_500) })
    const before = server.log.mark()
    await choice.click()
    await expect(codeField).toBeVisible({ timeout: scaledTimeout(10_000) })
    const { code } = await waitForVerificationCode(
      server.log,
      'sms',
      phone,
      { after: before, timeoutMs: scaledTimeout(10_000) },
    )
    await codeField.fill(code)
    await dialog
      .getByRole('button', {
        name: copy('adminUi', 'stepUp.submit'),
        exact: true,
      })
      .click()
    await expect(dialog).toHaveCount(0, { timeout: scaledTimeout(30_000) })
  }).toPass({
    timeout: scaledTimeout(120_000),
    intervals: [1_000],
  })
}

/** Signs in through the password form and the authenticator-app factor. */
export async function signInWithTotp(
  page: Page,
  accounts: Accounts,
  input: {
    readonly identifier: string
    readonly password: string
    readonly totpSecret: string
    readonly tracker: TotpWindowTracker
  },
): Promise<void> {
  await accounts.signIn({
    identifier: input.identifier,
    password: input.password,
  })
  const choice = page.getByRole('button', {
    name: copy('authUi', 'signInFlow.factorKind.totp'),
    exact: true,
  })
  const codeField = page.getByRole('textbox', {
    name: copy('authUi', 'smsSignIn.codeLabel'),
    exact: true,
  })
  await expect(choice.or(codeField)).toBeVisible()
  if (await choice.isVisible()) {
    await choice.click()
  }
  await expect(codeField).toBeVisible()
  await codeField.fill(await nextTotpCode(input.tracker, input.totpSecret))
  await page
    .getByRole('button', {
      name: copy('authUi', 'signInFlow.verifySubmit'),
      exact: true,
    })
    .click()
  await expect(
    page.getByRole('heading', {
      level: 1,
      name: copy('demo', 'home.heading'),
      exact: true,
    }),
  ).toBeVisible()
}

function permissionDescription(permission: string): string {
  return copyKey(
    'authzPermissions',
    `authz.permission.${permission.replace(/[.:]/g, '-')}`,
  )
}

/** Creates a tenant role through the organization roles page and grants it the permissions. */
export async function createTenantRole(
  page: Page,
  input: {
    readonly role: string
    readonly description?: string
    readonly permissions: readonly string[]
  },
): Promise<void> {
  await openOrganizationPage(page, 'roles')
  const roles = rolesSection(page)
  await roles
    .getByLabel(copy('adminUi', 'permissions.roles.create.roleLabel'), {
      exact: true,
    })
    .fill(input.role)
  if (input.description !== undefined) {
    await roles
      .getByLabel(copy('adminUi', 'permissions.roles.create.descriptionLabel'), {
        exact: true,
      })
      .fill(input.description)
  }
  await roles
    .getByRole('button', {
      name: copy('adminUi', 'permissions.roles.create.submit'),
      exact: true,
    })
    .click()
  await expect(
    page.getByText(
      copy('adminUi', 'permissions.roles.saved', { role: input.role }),
      { exact: true },
    ),
  ).toBeVisible()
  const roleRow = roles
    .getByRole('table')
    .locator('tbody tr')
    .filter({ hasText: input.role })
  await expect(roleRow).toHaveCount(1)
  await roleRow
    .getByRole('button', {
      name: copy('adminUi', 'permissions.roles.actionsAria', {
        role: input.role,
      }),
      exact: true,
    })
    .click()
  await page
    .getByRole('menuitem', {
      name: copy('adminUi', 'permissions.roles.manageGrants'),
      exact: true,
    })
    .click()
  await grantPermissionsOnOpenGrants(page, input.role, input.permissions)
}

/** Grants additional permissions to an existing role through the organization roles page. */
export async function grantTenantRolePermission(
  page: Page,
  role: string,
  permission: string,
): Promise<void> {
  await openOrganizationPage(page, 'roles')
  const roles = rolesSection(page)
  const roleRow = roles
    .getByRole('table')
    .locator('tbody tr')
    .filter({ hasText: role })
  await expect(roleRow).toHaveCount(1)
  await roleRow
    .getByRole('button', {
      name: copy('adminUi', 'permissions.roles.actionsAria', { role }),
      exact: true,
    })
    .click()
  await page
    .getByRole('menuitem', {
      name: copy('adminUi', 'permissions.roles.manageGrants'),
      exact: true,
    })
    .click()
  await grantPermissionsOnOpenGrants(page, role, [permission])
}

async function grantPermissionsOnOpenGrants(
  page: Page,
  role: string,
  permissions: readonly string[],
): Promise<void> {
  const grants = grantsSection(page)
  await expect(
    grants.getByText(
      copy('adminUi', 'permissions.grants.forRole', { role }),
      { exact: true },
    ),
  ).toBeVisible()
  for (const permission of permissions) {
    await chooseSelectOption(
      grants.getByRole('combobox', {
        name: copy('adminUi', 'permissions.grants.permissionLabel'),
        exact: true,
      }),
      page.getByRole('option', {
        name: new RegExp(
          `^${escapeRegExp(permissionDescription(permission))}`,
        ),
      }),
      permission,
    )
    await grants
      .getByRole('button', {
        name: copy('adminUi', 'permissions.grants.add'),
        exact: true,
      })
      .click()
    const granted = page.getByText(
      copy('adminUi', 'permissions.grants.granted', {
        permission,
        role,
      }),
      { exact: true },
    )
    const dangerous = page.getByRole('dialog', {
      name: copy('adminUi', 'permissions.grants.dangerousTitle'),
      exact: true,
    })
    await expect(granted.or(dangerous)).toBeVisible()
    if (await dangerous.isVisible()) {
      await dangerous
        .getByRole('button', {
          name: copy('adminUi', 'permissions.grants.dangerousConfirm'),
          exact: true,
        })
        .click()
      await expect(dangerous).toHaveCount(0)
    }
    await expect(granted).toBeVisible()
    await expect(
      grants
        .getByRole('table')
        .locator('tbody tr')
        .filter({ hasText: permission }),
    ).toHaveCount(1)
  }
}
