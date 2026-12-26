// @journey journey-service-account-for-tool.md
// @covers REQ-service-account-002, REQ-service-account-006, REQ-service-account-007, REQ-service-account-008, REQ-service-account-014, REQ-service-account-017, REQ-service-account-019, REQ-service-account-022, REQ-service-account-025, REQ-service-account-026, REQ-service-account-027, REQ-service-account-028, REQ-service-account-038, REQ-service-account-039, REQ-service-account-040, REQ-service-account-043
import type { Locator, Page } from '@playwright/test'

import {
  e2eImpersonationFactors,
  e2eMemberFactors,
  e2eOrdinaryMember,
  e2eTenantAdmin,
  platformOrganization,
} from '../fixtures/config'
import { expect, test } from '../fixtures/demo'
import { waitForVerificationCode } from '../fixtures/log'
import {
  startServiceTool,
  type ServiceToolCallAnswer,
} from '../fixtures/service-tool'
import type { E2EServer } from '../fixtures/server'
import { scaledTimeout } from '../fixtures/time-scale'
import {
  expandAccountRows,
  selectAccountSection,
} from '../helpers/account-sections'
import { adminEntry, openAccountMenu } from '../helpers/account-menu'
import { createAccounts } from '../helpers/accounts'
import { copy, copyPattern } from '../helpers/i18n'
import {
  cell,
  columnIndex,
  manageMemberButton,
  memberPanel,
  openOrganizationPage,
  rolesSection,
  usageSection,
} from '../helpers/organization-admin'
import { chooseSelectOption } from '../helpers/select-option'
import { settingControlName } from '../helpers/settings'
import {
  bindServiceAccountRole,
  closeServiceAccountDetail,
  completeStepUpSms,
  copyServiceAccountIdentifier,
  createServiceAccount,
  createTenantRole,
  deleteServiceAccount,
  deleteServiceAccountButton,
  deleteServiceAccountDialog,
  disableServiceAccount,
  enableServiceAccount,
  fillServiceSecretForm,
  grantTenantRolePermission,
  issueServiceSecretButton,
  oneTimeSecretPanel,
  openOrganizationServiceAccountsPage,
  openServiceAccountDetail,
  readServiceAccountIdentifier,
  requestServiceSecret,
  revokeServiceSecret,
  secretCellText,
  secretInstantText,
  secretRow,
  serviceAccountsEmpty,
  serviceAccountsList,
  serviceAccountRow,
  serviceAccountRowStatus,
  signInWithTotp,
  stepUpDialog,
  takeOneTimeSecret,
  unbindServiceAccountRole,
} from '../helpers/service-accounts'
import { switchToTenant } from '../helpers/switch-tenant'
import { newTotpWindowTracker } from '../helpers/totp'

test.describe.configure({ timeout: scaledTimeout(300_000) })

test.use({
  seedImpersonation: true,
  tenantAdmins: {
    acme: ['operator@demo.test'],
    globex: ['operator@demo.test'],
  },
  viewport: { width: 1920, height: 1080 },
})

const OPERATOR = {
  identifier: 'operator@demo.test',
  username: 'operator',
  password: 'operator-dev-secret',
} as const

const MEMBER = e2eOrdinaryMember

const OPERATOR_TOTP_SEED = e2eImpersonationFactors.totpSeed

const OPERATOR_PHONE_COUNTRY = '86'

const OPERATOR_PHONE_NATIONAL = '13900139000'

const OPERATOR_PHONE = '+8613900139000'

const MEMBER_TOTP_SEED = e2eMemberFactors.totpSeed

const ACME = 'acme'

const GLOBEX = 'globex'

const UNKNOWN_ORG = 'no-such-organization'

const TOKEN_PATH = '/api/v1/auth/token'

const SUPPORT_ROLE = 'Support'

const SUPPORT_DESCRIPTION =
  'Reviews support requests and reads the organization profile.'

const NARROW_ROLE = 'Client Issuer'

const MAX_TTL_KEY = 'authn.serviceaccount.secret-max-ttl'

const MAX_TTL_VALUE = '24h'

const RENDERED_TIME_ZONE = ' UTC'

function profilePath(tenant: string): string {
  return `/api/v1/tenants/${tenant}/profile`
}

function rolesPath(tenant: string): string {
  return `/api/v1/tenants/${tenant}/roles`
}

function parseRenderedTime(text: string): number {
  const normalized = text.replace(/[  ]/g, ' ').trim()
  const instant = Date.parse(`${normalized}${RENDERED_TIME_ZONE}`)
  if (Number.isNaN(instant)) {
    throw new Error(
      `the page's time ${JSON.stringify(text)} is not the en-US UTC instant it renders`,
    )
  }
  return instant
}

function emailSection(page: Page): Locator {
  return page.getByRole('region', {
    name: copy('demo', 'account.rows.label.email'),
    exact: true,
  })
}

function phoneSection(page: Page): Locator {
  return page.getByRole('region', {
    name: copy('demo', 'account.rows.label.phone'),
    exact: true,
  })
}

function roleUsageRow(page: Page, accountName: string): Locator {
  return usageSection(page)
    .getByRole('table')
    .locator('tbody tr')
    .filter({ has: page.getByText(accountName, { exact: true }) })
}

async function manageRoleGrants(page: Page, role: string): Promise<void> {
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
  await expect(
    page.getByText(
      copy('adminUi', 'permissions.grants.forRole', { role }),
      { exact: true },
    ),
  ).toBeVisible()
}

async function proveOperatorEmail(
  page: Page,
  server: E2EServer,
): Promise<void> {
  await selectAccountSection(page, 'profile')
  await expandAccountRows(page)
  const email = emailSection(page)
  const before = server.log.mark()
  await email
    .getByRole('button', {
      name: copy('accountUi', 'verification.send'),
      exact: true,
    })
    .click()
  const { code } = await waitForVerificationCode(
    server.log,
    'mail',
    OPERATOR.identifier,
    { after: before },
  )
  await email
    .getByRole('textbox', {
      name: copy('accountUi', 'verification.codeLabel'),
      exact: true,
    })
    .fill(code)
  await email
    .getByRole('button', {
      name: copy('accountUi', 'verification.verify'),
      exact: true,
    })
    .click()
  await expect(
    email.getByText(copy('accountUi', 'identifiers.verified'), {
      exact: true,
    }),
  ).toBeVisible()
}

async function proveOperatorPhone(
  page: Page,
  server: E2EServer,
): Promise<void> {
  await selectAccountSection(page, 'profile')
  await expandAccountRows(page)
  const phone = phoneSection(page)
  await phone
    .getByRole('button', {
      name: copy('demo', 'account.action.add'),
      exact: true,
    })
    .click()
  await phone
    .getByRole('combobox', {
      name: copy('accountUi', 'phone.country.label'),
      exact: true,
    })
    .fill(OPERATOR_PHONE_COUNTRY)
  await page.getByRole('option', { name: /\+86$/ }).click()
  await phone
    .getByRole('textbox', {
      name: copy('accountUi', 'phone.phone.label'),
      exact: true,
    })
    .fill(OPERATOR_PHONE_NATIONAL)
  const before = server.log.mark()
  await phone
    .getByRole('button', {
      name: copy('accountUi', 'phone.send'),
      exact: true,
    })
    .click()
  const { code } = await waitForVerificationCode(
    server.log,
    'sms',
    OPERATOR_PHONE,
    { after: before },
  )
  await phone
    .getByRole('textbox', {
      name: copy('accountUi', 'phone.code.label'),
      exact: true,
    })
    .fill(code)
  await phone
    .getByRole('button', {
      name: copy('accountUi', 'phone.verify'),
      exact: true,
    })
    .click()
  await expect(
    page.getByText(copy('accountUi', 'phone.added', { phone: OPERATOR_PHONE }), {
      exact: true,
    }),
  ).toBeVisible()
}

async function signInOperator(
  page: Page,
  server: E2EServer,
  accounts: Parameters<typeof signInWithTotp>[1],
  tracker: ReturnType<typeof newTotpWindowTracker>,
): Promise<void> {
  await signInWithTotp(page, accounts, {
    identifier: OPERATOR.username,
    password: OPERATOR.password,
    totpSecret: OPERATOR_TOTP_SEED,
    tracker,
  })
  await proveOperatorEmail(page, server)
}

function wallClockOf(date: Date): string {
  const pad = (value: number): string => String(value).padStart(2, '0')
  return (
    `${date.getUTCFullYear()}-${pad(date.getUTCMonth() + 1)}-` +
    `${pad(date.getUTCDate())}T${pad(date.getUTCHours())}:` +
    `${pad(date.getUTCMinutes())}`
  )
}

async function bindMemberRole(
  page: Page,
  displayName: string,
  role: string,
): Promise<void> {
  await openOrganizationPage(page, 'invitations')
  await manageMemberButton(page, displayName).click()
  const panel = memberPanel(page)
  await expect(panel).toBeVisible()
  await chooseSelectOption(
    panel.getByRole('combobox', {
      name: copy('adminUi', 'members.panel.roleLabel'),
      exact: true,
    }),
    page.getByRole('option', { name: role, exact: true }),
  )
  await panel
    .getByRole('button', {
      name: copy('adminUi', 'members.panel.bind'),
      exact: true,
    })
    .click()
  await expect(
    panel.getByText(
      copy('adminUi', 'members.panel.bindSaved', {
        account: displayName,
        role,
      }),
      { exact: true },
    ),
  ).toBeVisible()
  await panel
    .getByRole('button', {
      name: copyPattern('adminUi', 'members.panel.closeAria', {
        name: '[^"]*',
      }),
    })
    .click()
  await expect(panel).toHaveCount(0)
}

async function setPlatformSetting(
  page: Page,
  server: E2EServer,
  key: string,
  value: string,
): Promise<void> {
  await switchToTenant(page, platformOrganization.displayName)
  await openAccountMenu(page)
  await expect(adminEntry(page)).toBeVisible()
  await adminEntry(page).click()
  const nav = page.getByRole('navigation', {
    name: copy('adminUi', 'shell.navLabel'),
    exact: true,
  })
  await expect(nav).toBeVisible()
  await nav
    .getByRole('link', {
      name: copy('adminUi', 'settings.title'),
      exact: true,
    })
    .click()
  await expect(
    page.getByRole('heading', {
      level: 1,
      name: copy('adminUi', 'settings.title'),
      exact: true,
    }),
  ).toBeVisible()
  const namespace = key.slice(0, key.lastIndexOf('.'))
  await page
    .getByRole('navigation', {
      name: copy('adminUi', 'settings.nav.label'),
      exact: true,
    })
    .getByRole('button', { name: namespace, exact: true })
    .click()
  const field = page.getByRole('textbox', { name: settingControlName(key) })
  await expect(field).toBeVisible()
  await field.fill(value)
  await page
    .getByRole('button', {
      name: copy('adminUi', 'settings.saveBar.save'),
      exact: true,
    })
    .click()
  await expect(
    page.getByText(copy('adminUi', 'settings.savedOne', { key }), {
      exact: true,
    }),
  ).toBeVisible()
}

async function returnToAcmeServiceAccounts(
  page: Page,
  server: E2EServer,
): Promise<void> {
  await page.goto(`${server.url}/`)
  await switchToTenant(page, ACME)
  await openOrganizationServiceAccountsPage(page)
}

test('service-account-for-tool: a tenant administrator issues a service account secret and a tool uses it until revocation', async ({
  demo,
}) => {
  const { page, server, accounts } = demo
  const tracker = newTotpWindowTracker()
  const accountName = 'Invoice Bot'
  const secretLabel = 'billing-sync'
  const spareLabel = 'billing-sync-spare'
  const tool = startServiceTool({ origin: server.url, tenant: ACME })
  const globexTool = startServiceTool({ origin: server.url, tenant: GLOBEX })
  const absentTool = startServiceTool({
    origin: server.url,
    tenant: UNKNOWN_ORG,
  })

  await test.step('precondition: the operator signs in with the seeded factor and proves the email', async () => {
    await signInOperator(page, server, accounts, tracker)
  })

  await test.step('precondition: the organization has the non-builtin Support role', async () => {
    await createTenantRole(page, {
      role: SUPPORT_ROLE,
      description: SUPPORT_DESCRIPTION,
      permissions: ['tenant.profile.read'],
    })
  })

  await test.step('step 1: the service accounts page lists nothing yet', async () => {
    await openOrganizationServiceAccountsPage(page)
    await expect(serviceAccountsEmpty(page)).toBeVisible()
  })

  await test.step('step 2: the administrator creates a service account whose created time, status and membership in organization A are shown, the member is refused a create, and organization B lists none', async () => {
    await createServiceAccount(page, accountName)
    const row = serviceAccountRow(page, accountName)
    await expect(row).toHaveCount(1)
    await expect.poll(() => serviceAccountRowStatus(page, accountName)).toBe(
      copy('adminUi', 'serviceAccounts.status.active'),
    )
    const table = serviceAccountsList(page).getByRole('table')
    const createdColumn = await columnIndex(
      table,
      copy('adminUi', 'serviceAccounts.column.createdAt'),
    )
    const created = (await cell(row, createdColumn).innerText()).trim()
    expect(Number.isNaN(parseRenderedTime(created))).toBe(false)

    const refusedCreate = await server.createTenantServiceAccount({
      tenant: ACME,
      identifier: MEMBER.identifier,
      password: MEMBER.password,
      displayName: 'Member Bot',
    })
    expect(refusedCreate).toEqual({
      status: 403,
      problemType: 'urn:speed:authn:forbidden',
      bodyEmpty: false,
    })
    await expect(
      serviceAccountsList(page).getByRole('table').locator('tbody tr'),
    ).toHaveCount(1)
    await expect(page.getByText('Member Bot', { exact: true })).toHaveCount(0)

    await switchToTenant(page, GLOBEX)
    await openOrganizationServiceAccountsPage(page)
    await expect(serviceAccountsEmpty(page)).toBeVisible()
    await switchToTenant(page, ACME)
    await openOrganizationServiceAccountsPage(page)
    await expect(
      serviceAccountsList(page).getByRole('table').locator('tbody tr'),
    ).toHaveCount(1)
  })

  let detail: Locator
  let secret = ''
  let accountID = ''
  let accessToken = ''
  let directCallAt = 0
  let rolesSecretResult: ServiceToolCallAnswer
  let globexSecretResult: ServiceToolCallAnswer
  let absentSecretResult: ServiceToolCallAnswer

  await test.step('step 3: the detail binds the Support role and lists it', async () => {
    detail = await openServiceAccountDetail(page, accountName)
    await bindServiceAccountRole(detail, accountName, SUPPORT_ROLE)
    await expect(
      detail.locator('li').filter({ hasText: SUPPORT_ROLE }),
    ).toHaveCount(1)
  })

  await test.step('step 4: the issue form shows the one-time secret value, which the page does not show again, with no expiry and no last use yet', async () => {
    await requestServiceSecret(detail, { label: secretLabel })
    await expect(oneTimeSecretPanel(detail, secretLabel)).toBeVisible()
    secret = await takeOneTimeSecret(detail, accountName, secretLabel)
    expect(secret).not.toBe('')
    await expect(page.getByText(secret, { exact: true })).toHaveCount(0)
    await expect
      .poll(() => secretInstantText(detail, secretLabel, 'expires'))
      .toBe(copy('adminUi', 'serviceAccounts.secrets.neverExpires'))
    await expect
      .poll(() => secretInstantText(detail, secretLabel, 'lastUsed'))
      .toBe(copy('adminUi', 'serviceAccounts.secrets.neverUsed'))
  })

  await test.step('step 5: Copy identifier yields the shown identifier and the tool calls the allowed operation in organization A directly with the secret', async () => {
    await page.context().grantPermissions([
      'clipboard-read',
      'clipboard-write',
    ])
    accountID = await copyServiceAccountIdentifier(detail)
    expect(await readServiceAccountIdentifier(detail)).toBe(accountID)
    directCallAt = Date.now()
    expect(await tool.callWithSecret(profilePath(ACME), secret)).toEqual({
      status: 200,
      problemType: '',
    })
  })

  await test.step('step 6: an operation the role denies is refused with the permission problem type, and organization B answers as a missing organization', async () => {
    rolesSecretResult = await tool.callWithSecret(rolesPath(ACME), secret)
    expect(rolesSecretResult).toEqual({
      status: 403,
      problemType: 'urn:speed:authz:forbidden',
    })
    globexSecretResult = await globexTool.callWithSecret(
      rolesPath(GLOBEX),
      secret,
    )
    absentSecretResult = await absentTool.callWithSecret(
      rolesPath(UNKNOWN_ORG),
      secret,
    )
    expect(globexSecretResult).toEqual(absentSecretResult)
    expect(globexSecretResult.status).toBe(404)
  })

  await test.step('step 7: the exchanged access token has no refresh token, lasts at most an hour, a secret or id mismatch is refused like an absent client, and the token calls the same operations with the same results', async () => {
    const exchanged = await tool.exchange(TOKEN_PATH, accountID, secret)
    expect(exchanged.status).toBe(200)
    expect(exchanged.error).toBe('')
    expect(exchanged.refreshToken).toBeUndefined()
    expect(exchanged.expiresIn).toBeDefined()
    if (exchanged.expiresIn === undefined) {
      throw new Error('the token endpoint answered no token lifetime')
    }
    expect(exchanged.expiresIn).toBeGreaterThan(0)
    expect(exchanged.expiresIn).toBeLessThanOrEqual(3600)
    if (exchanged.accessToken === undefined) {
      throw new Error('the token endpoint answered no access token')
    }
    accessToken = exchanged.accessToken
    expect(await tool.callWithToken(profilePath(ACME), accessToken)).toEqual({
      status: 200,
      problemType: '',
    })
    const wrongSecret = await tool.exchange(
      TOKEN_PATH,
      accountID,
      'not-the-secret',
    )
    const unknownClient = await tool.exchange(
      TOKEN_PATH,
      'no-such-service-account',
      secret,
    )
    expect(wrongSecret).toEqual(unknownClient)
    expect(wrongSecret).toEqual({ status: 401, error: 'invalid_client' })
    expect(
      await tool.callWithToken(rolesPath(ACME), accessToken),
    ).toEqual(rolesSecretResult)
    const globexTokenResult = await globexTool.callWithToken(
      rolesPath(GLOBEX),
      accessToken,
    )
    const absentTokenResult = await absentTool.callWithToken(
      rolesPath(UNKNOWN_ORG),
      accessToken,
    )
    expect(globexTokenResult).toEqual(absentTokenResult)
    expect(globexTokenResult).toEqual(globexSecretResult)
    expect(absentTokenResult).toEqual(absentSecretResult)
  })

  await test.step('step 7 result: role usage marks the service account, unbinding refuses the tool and removes the marker from usage, and rebinding restores it', async () => {
    await closeServiceAccountDetail(page, accountName)
    await manageRoleGrants(page, SUPPORT_ROLE)
    const usageRow = roleUsageRow(page, accountName)
    await expect(usageRow).toHaveCount(1)
    await expect(
      usageRow.getByText(copy('adminUi', 'serviceAccounts.marker'), {
        exact: true,
      }),
    ).toBeVisible()

    await openOrganizationServiceAccountsPage(page)
    detail = await openServiceAccountDetail(page, accountName)
    await unbindServiceAccountRole(detail, accountName, SUPPORT_ROLE)
    expect(await tool.callWithSecret(profilePath(ACME), secret)).toEqual({
      status: 403,
      problemType: 'urn:speed:authz:forbidden',
    })

    await closeServiceAccountDetail(page, accountName)
    await manageRoleGrants(page, SUPPORT_ROLE)
    await expect(
      usageSection(page).getByText(
        copy('adminUi', 'permissions.usage.empty.title'),
        { exact: true },
      ),
    ).toBeVisible()
    await expect(roleUsageRow(page, accountName)).toHaveCount(0)

    await openOrganizationServiceAccountsPage(page)
    detail = await openServiceAccountDetail(page, accountName)
    await bindServiceAccountRole(detail, accountName, SUPPORT_ROLE)
    expect(await tool.callWithSecret(profilePath(ACME), secret)).toEqual({
      status: 200,
      problemType: '',
    })
  })

  await test.step('step 8: the reopened key list still hides the secret and shows a parsed last-used time no earlier than the step 5 call', async () => {
    await closeServiceAccountDetail(page, accountName)
    detail = await openServiceAccountDetail(page, accountName)
    await expect(page.getByText(secret, { exact: true })).toHaveCount(0)
    await expect
      .poll(() => secretInstantText(detail, secretLabel, 'lastUsed'), {
        timeout: scaledTimeout(15_000),
      })
      .not.toBe(copy('adminUi', 'serviceAccounts.secrets.neverUsed'))
    const lastUsed = await secretInstantText(detail, secretLabel, 'lastUsed')
    const lastUsedAt = parseRenderedTime(lastUsed)
    expect(lastUsedAt).toBeGreaterThanOrEqual(
      Math.floor(directCallAt / 60_000) * 60_000,
    )
  })

  await test.step('step 9: revocation marks the secret revoked, refuses its direct call, exchange and earlier token, and leaves another secret working while the page still loads', async () => {
    await requestServiceSecret(detail, { label: spareLabel })
    await expect(oneTimeSecretPanel(detail, spareLabel)).toBeVisible()
    const spareSecret = await takeOneTimeSecret(
      detail,
      accountName,
      spareLabel,
    )
    await expect(page.getByText(spareSecret, { exact: true })).toHaveCount(0)
    await revokeServiceSecret(detail, secretLabel)
    await expect
      .poll(() => secretCellText(detail, secretLabel, 'status'))
      .toBe(copy('adminUi', 'serviceAccounts.secrets.status.revoked'))
    expect(await tool.callWithSecret(profilePath(ACME), secret)).toEqual({
      status: 401,
      problemType: 'about:blank',
    })
    expect(await tool.exchange(TOKEN_PATH, accountID, secret)).toEqual({
      status: 401,
      error: 'invalid_client',
    })
    expect(await tool.callWithToken(profilePath(ACME), accessToken)).toEqual({
      status: 401,
      problemType: 'about:blank',
    })
    expect(
      await tool.callWithSecret(profilePath(ACME), spareSecret),
    ).toEqual({ status: 200, problemType: '' })
    await page.reload()
    await expect(
      page.getByRole('heading', {
        level: 1,
        name: copy('adminUi', 'serviceAccounts.title'),
        exact: true,
      }),
    ).toBeVisible()
    await expect(serviceAccountRow(page, accountName)).toHaveCount(1)
  })
})

test.describe('the multi-factor window has elapsed before issuance', () => {
  test.use({ recentWindow: '1m' })

  test('service-account-for-tool: an issue after the multi-factor window takes the step-up and then succeeds', async ({
    demo,
  }) => {
    const { page, server, accounts } = demo
    const tracker = newTotpWindowTracker()
    const accountName = 'Step Up Bot'
    const secretLabel = 'step-up-secret'

    await signInOperator(page, server, accounts, tracker)
    await proveOperatorPhone(page, server)
    await createTenantRole(page, {
      role: SUPPORT_ROLE,
      description: SUPPORT_DESCRIPTION,
      permissions: ['tenant.profile.read'],
    })
    await openOrganizationServiceAccountsPage(page)
    await createServiceAccount(page, accountName)
    const detail = await openServiceAccountDetail(page, accountName)
    await bindServiceAccountRole(detail, accountName, SUPPORT_ROLE)

    const dialog = stepUpDialog(page)
    const badRequest = detail.getByText(
      copy('adminUi', 'errors.authn.bad_request'),
      { exact: true },
    )
    const pastExpiry = wallClockOf(new Date(Date.now() - 24 * 60 * 60 * 1000))
    await fillServiceSecretForm(detail, {
      label: secretLabel,
      expiry: pastExpiry,
    })

    await test.step('the past-expiry probe waits until the server asks for a fresh factor', async () => {
      await expect(async () => {
        if (await dialog.isVisible()) return
        const answer = page.waitForResponse(
          (response) =>
            response.request().method() === 'POST' &&
            new URL(response.url()).pathname.endsWith('/secrets'),
        )
        await issueServiceSecretButton(detail).click()
        await answer
        await dialog
          .waitFor({ state: 'visible', timeout: scaledTimeout(3_000) })
          .catch(() => undefined)
        if (!(await dialog.isVisible())) {
          await expect(badRequest).toBeVisible()
          throw new Error('the issue has not asked for a step-up yet')
        }
      }).toPass({
        timeout: scaledTimeout(120_000),
        intervals: [1_000],
      })
    })

    await test.step('the step-up is cancelled, the expiry cleared, and the replayed issue enters the SMS factor and succeeds', async () => {
      await dialog
        .getByRole('button', {
          name: copy('adminUi', 'common.cancel'),
          exact: true,
        })
        .click()
      await expect(dialog).toHaveCount(0)
      await expect(
        detail.getByText(copy('adminUi', 'serviceAccounts.secrets.empty.title'), {
          exact: true,
        }),
      ).toBeVisible()
      await fillServiceSecretForm(detail, { label: secretLabel, expiry: '' })
      await issueServiceSecretButton(detail).click()
      await completeStepUpSms(page, server, OPERATOR_PHONE)
      await expect(oneTimeSecretPanel(detail, secretLabel)).toBeVisible()
      const secret = await takeOneTimeSecret(detail, accountName, secretLabel)
      expect(secret).not.toBe('')
      await expect(secretRow(detail, secretLabel)).toHaveCount(1)
    })
  })
})

test.describe('the second administrator cannot cover the account permissions', () => {
  test.use({ seedMemberTOTP: true })

  test('service-account-for-tool: issuing under a narrow administrator is refused as a secret escalation until the permission is granted', async ({
    demo,
    browser,
  }) => {
    const { page, server, accounts } = demo
    const tracker = newTotpWindowTracker()
    const accountName = 'Escalation Bot'
    const secretLabel = 'escalated-secret'

    await test.step('precondition: the operator prepares the role, the narrow administrator and the account', async () => {
      await signInOperator(page, server, accounts, tracker)
      await createTenantRole(page, {
        role: SUPPORT_ROLE,
        description: SUPPORT_DESCRIPTION,
        permissions: ['tenant.profile.read'],
      })
      await createTenantRole(page, {
        role: NARROW_ROLE,
        description: 'Issues client credentials without holding the target roles.',
        permissions: ['authn.tenant.client.manage', 'authz.tenant.role.read'],
      })
      await openOrganizationServiceAccountsPage(page)
      await createServiceAccount(page, accountName)
      const detail = await openServiceAccountDetail(page, accountName)
      await bindServiceAccountRole(detail, accountName, SUPPORT_ROLE)
      await closeServiceAccountDetail(page, accountName)
      await bindMemberRole(page, MEMBER.displayName, NARROW_ROLE)
    })

    let memberContext: Awaited<ReturnType<typeof browser.newContext>> | undefined
    try {
      memberContext = await browser.newContext({
        baseURL: server.url,
        locale: 'en-US',
        timezoneId: 'UTC',
        viewport: { width: 1920, height: 1080 },
      })
      const memberPage = await memberContext.newPage()
      const memberAccounts = createAccounts({ page: memberPage, server })

      await test.step('the narrow administrator signs in with the seeded authenticator factor and the issue is refused as a secret escalation with no step-up and an empty key list', async () => {
        await signInWithTotp(memberPage, memberAccounts, {
          identifier: MEMBER.identifier,
          password: MEMBER.password,
          totpSecret: MEMBER_TOTP_SEED,
          tracker,
        })
        await openOrganizationServiceAccountsPage(memberPage)
        const detail = await openServiceAccountDetail(memberPage, accountName)
        await expect(
          detail.getByText(
            copy('adminUi', 'serviceAccounts.secrets.empty.title'),
            { exact: true },
          ),
        ).toBeVisible()
        await requestServiceSecret(detail, { label: secretLabel })
        await expect(
          detail.getByText(copy('adminUi', 'errors.authn.secret_escalation'), {
            exact: true,
          }),
        ).toBeVisible({ timeout: scaledTimeout(30_000) })
        await expect(stepUpDialog(memberPage)).toHaveCount(0)
        await expect(
          detail.getByText(
            copy('adminUi', 'serviceAccounts.secrets.empty.title'),
            { exact: true },
          ),
        ).toBeVisible()
        await expect(secretRow(detail, secretLabel)).toHaveCount(0)
      })

      await test.step('once the operator grants the profile permission, the narrow administrator signs in again and issues the secret', async () => {
        await grantTenantRolePermission(page, NARROW_ROLE, 'tenant.profile.read')
        await closeServiceAccountDetail(memberPage, accountName)
        await memberAccounts.signOut()
        await signInWithTotp(memberPage, memberAccounts, {
          identifier: MEMBER.identifier,
          password: MEMBER.password,
          totpSecret: MEMBER_TOTP_SEED,
          tracker,
        })
        await openOrganizationServiceAccountsPage(memberPage)
        const detail = await openServiceAccountDetail(memberPage, accountName)
        await requestServiceSecret(detail, { label: secretLabel })
        await expect(oneTimeSecretPanel(detail, secretLabel)).toBeVisible()
        const secret = await takeOneTimeSecret(
          detail,
          accountName,
          secretLabel,
        )
        expect(secret).not.toBe('')
        await expect(secretRow(detail, secretLabel)).toHaveCount(1)
      })
    } finally {
      await memberContext?.close()
    }
  })
})

test('service-account-for-tool: disabling a service account refuses its tool and enabling restores the same secret', async ({
  demo,
}) => {
  const { page, server, accounts } = demo
  const tracker = newTotpWindowTracker()
  const accountName = 'Toggle Bot'
  const secretLabel = 'toggle-secret'

  await signInOperator(page, server, accounts, tracker)
  await createTenantRole(page, {
    role: SUPPORT_ROLE,
    description: SUPPORT_DESCRIPTION,
    permissions: ['tenant.profile.read'],
  })
  await openOrganizationServiceAccountsPage(page)
  await createServiceAccount(page, accountName)
  const detail = await openServiceAccountDetail(page, accountName)
  await bindServiceAccountRole(detail, accountName, SUPPORT_ROLE)
  const accountID = await readServiceAccountIdentifier(detail)
  await requestServiceSecret(detail, { label: secretLabel })
  const secret = await takeOneTimeSecret(detail, accountName, secretLabel)
  const tool = startServiceTool({ origin: server.url, tenant: ACME })
  expect(
    await tool.callWithSecret(profilePath(ACME), secret),
  ).toEqual({ status: 200, problemType: '' })
  const exchanged = await tool.exchange(TOKEN_PATH, accountID, secret)
  expect(exchanged.status).toBe(200)
  if (exchanged.accessToken === undefined) {
    throw new Error('the token endpoint answered no access token')
  }
  const accessToken = exchanged.accessToken
  expect(
    await tool.callWithToken(profilePath(ACME), accessToken),
  ).toEqual({ status: 200, problemType: '' })

  await test.step('disabling from the detail view refuses the direct call, the exchange and the earlier token', async () => {
    await disableServiceAccount(detail, accountName)
    expect(await tool.callWithSecret(profilePath(ACME), secret)).toEqual({
      status: 401,
      problemType: 'about:blank',
    })
    expect(await tool.exchange(TOKEN_PATH, accountID, secret)).toEqual({
      status: 401,
      error: 'invalid_client',
    })
    expect(await tool.callWithToken(profilePath(ACME), accessToken)).toEqual({
      status: 401,
      problemType: 'about:blank',
    })
  })

  await test.step('enabling restores the same secret for the direct call and a new exchange while the earlier token is still refused', async () => {
    await enableServiceAccount(detail, accountName)
    await expect
      .poll(async () => (await tool.callWithSecret(profilePath(ACME), secret)).status, {
        timeout: scaledTimeout(15_000),
        intervals: [250, 500, 1_000],
      })
      .toBe(200)
    const reenabled = await tool.exchange(TOKEN_PATH, accountID, secret)
    expect(reenabled.status).toBe(200)
    expect(reenabled.accessToken).toBeDefined()
    expect(await tool.callWithToken(profilePath(ACME), accessToken)).toEqual({
      status: 401,
      problemType: 'about:blank',
    })
  })
})

test.describe('the deleted account is read by its original id', () => {
  test.use({
    seedTenantAdmin: true,
    tenantAdmins: {
      acme: ['operator@demo.test', e2eTenantAdmin.identifier],
      globex: ['operator@demo.test'],
    },
  })

  test('service-account-for-tool: deleting the service account stops its secret and removes it from the list', async ({
    demo,
  }) => {
    const { page, server, accounts } = demo
    const tracker = newTotpWindowTracker()
    const accountName = 'Delete Bot'
    const secretLabel = 'delete-secret'

    await signInOperator(page, server, accounts, tracker)
    await createTenantRole(page, {
      role: SUPPORT_ROLE,
      description: SUPPORT_DESCRIPTION,
      permissions: ['tenant.profile.read'],
    })
    await openOrganizationServiceAccountsPage(page)
    await createServiceAccount(page, accountName)
    const detail = await openServiceAccountDetail(page, accountName)
    await bindServiceAccountRole(detail, accountName, SUPPORT_ROLE)
    const accountID = await readServiceAccountIdentifier(detail)
    await requestServiceSecret(detail, { label: secretLabel })
    const secret = await takeOneTimeSecret(detail, accountName, secretLabel)
    const tool = startServiceTool({ origin: server.url, tenant: ACME })
    expect(
      await tool.callWithSecret(profilePath(ACME), secret),
    ).toEqual({ status: 200, problemType: '' })
    const exchanged = await tool.exchange(TOKEN_PATH, accountID, secret)
    expect(exchanged.status).toBe(200)
    if (exchanged.accessToken === undefined) {
      throw new Error('the token endpoint answered no access token')
    }
    const accessToken = exchanged.accessToken
    expect(
      await tool.callWithToken(profilePath(ACME), accessToken),
    ).toEqual({ status: 200, problemType: '' })
    await test.step('before the delete the same administrator reads the account by its original id', async () => {
      const beforeDelete = await server.readTenantServiceAccount({
        tenant: ACME,
        identifier: e2eTenantAdmin.identifier,
        password: e2eTenantAdmin.password,
        id: accountID,
      })
      expect(beforeDelete).toEqual({
        status: 200,
        problemType: '',
        bodyEmpty: false,
      })
    })

    await test.step('the delete confirmation names the secrets and bindings, and cancel sends no delete', async () => {
      await deleteServiceAccountButton(detail).click()
      const dialog = deleteServiceAccountDialog(page, accountName)
      await expect(dialog).toBeVisible()
      await expect(
        dialog.getByText(copy('adminUi', 'serviceAccounts.delete.message'), {
          exact: true,
        }),
      ).toBeVisible()
      await dialog
        .getByRole('button', {
          name: copy('adminUi', 'common.cancel'),
          exact: true,
        })
        .click()
      await expect(dialog).toHaveCount(0)
      await expect(detail).toBeVisible()
      await expect(secretRow(detail, secretLabel)).toHaveCount(1)
      await closeServiceAccountDetail(page, accountName)
      await expect(serviceAccountRow(page, accountName)).toHaveCount(1)
      await openServiceAccountDetail(page, accountName)
    })

    await test.step('two confirmations delete the account and remove it from the list', async () => {
      await deleteServiceAccount(page, detail, accountName)
      await expect(serviceAccountRow(page, accountName)).toHaveCount(0)
      await expect(serviceAccountsEmpty(page)).toBeVisible()
    })

    await test.step('after the delete the secret is refused for its direct call and exchange, the earlier token is refused with the same status and problem type, the original id reads an empty 404, and the detail no longer opens', async () => {
      const directAfter = await tool.callWithSecret(profilePath(ACME), secret)
      expect(directAfter).toEqual({ status: 401, problemType: 'about:blank' })
      expect(await tool.exchange(TOKEN_PATH, accountID, secret)).toEqual({
        status: 401,
        error: 'invalid_client',
      })
      const tokenAfter = await tool.callWithToken(profilePath(ACME), accessToken)
      expect(tokenAfter).toEqual(directAfter)
      const readAfter = await server.readTenantServiceAccount({
        tenant: ACME,
        identifier: e2eTenantAdmin.identifier,
        password: e2eTenantAdmin.password,
        id: accountID,
      })
      expect(readAfter).toEqual({
        status: 404,
        problemType: '',
        bodyEmpty: true,
      })
      await page.reload()
      await expect(
        page.getByRole('heading', {
          level: 1,
          name: copy('adminUi', 'serviceAccounts.title'),
          exact: true,
        }),
      ).toBeVisible()
      await expect(serviceAccountRow(page, accountName)).toHaveCount(0)
      await expect(
        page.getByRole('button', {
          name: copy('adminUi', 'serviceAccounts.manageAria', {
            name: accountName,
          }),
          exact: true,
        }),
      ).toHaveCount(0)
    })
  })
})

test('service-account-for-tool: a platform maximum lifetime refuses an open-ended issue and accepts an expiry within it', async ({
  demo,
}) => {
  const { page, server, accounts } = demo
  const tracker = newTotpWindowTracker()
  const accountName = 'Expiry Bot'
  const secretLabel = 'expiry-secret'
  const preCapLabel = 'pre-cap-secret'

  await signInOperator(page, server, accounts, tracker)
  await createTenantRole(page, {
    role: SUPPORT_ROLE,
    description: SUPPORT_DESCRIPTION,
    permissions: ['tenant.profile.read'],
  })
  await openOrganizationServiceAccountsPage(page)
  await createServiceAccount(page, accountName)
  let detail = await openServiceAccountDetail(page, accountName)
  await bindServiceAccountRole(detail, accountName, SUPPORT_ROLE)
  await requestServiceSecret(detail, { label: preCapLabel })
  await expect(oneTimeSecretPanel(detail, preCapLabel)).toBeVisible()
  const preCapSecret = await takeOneTimeSecret(
    detail,
    accountName,
    preCapLabel,
  )
  const accountID = await readServiceAccountIdentifier(detail)
  const tool = startServiceTool({ origin: server.url, tenant: ACME })
  expect(
    await tool.exchange(TOKEN_PATH, accountID, preCapSecret),
  ).toMatchObject({ status: 200, error: '' })
  await closeServiceAccountDetail(page, accountName)
  await page.goto(`${server.url}/`)
  await setPlatformSetting(page, server, MAX_TTL_KEY, MAX_TTL_VALUE)
  await returnToAcmeServiceAccounts(page, server)
  detail = await openServiceAccountDetail(page, accountName)

  const required = detail.getByText(
    copy('adminUi', 'errors.authn.secret_expiry_required'),
    { exact: true },
  )
  const tooLong = detail.getByText(
    copy('adminUi', 'errors.authn.secret_expiry_too_long'),
    { exact: true },
  )

  await test.step('the secret issued before the cap stays valid and keeps its no-expiry rendering after the cap is set', async () => {
    expect(await tool.callWithSecret(profilePath(ACME), preCapSecret)).toEqual({
      status: 200,
      problemType: '',
    })
    expect(
      await tool.exchange(TOKEN_PATH, accountID, preCapSecret),
    ).toMatchObject({ status: 200, error: '' })
    await expect(secretRow(detail, preCapLabel)).toHaveCount(1)
    await expect
      .poll(() => secretInstantText(detail, preCapLabel, 'expires'))
      .toBe(copy('adminUi', 'serviceAccounts.secrets.neverExpires'))
  })

  await test.step('an issue without an expiry is refused and the list keeps only the pre-cap secret', async () => {
    await requestServiceSecret(detail, { label: secretLabel })
    await expect(required).toBeVisible()
    await expect(secretRow(detail, secretLabel)).toHaveCount(0)
    await expect(secretRow(detail, preCapLabel)).toHaveCount(1)
  })

  await test.step('an expiry within the maximum succeeds and the expiry column shows a parsed time instead of never expires', async () => {
    const within = wallClockOf(new Date(Date.now() + 2 * 60 * 60 * 1000))
    await requestServiceSecret(detail, {
      label: secretLabel,
      expiry: within,
    })
    await expect(oneTimeSecretPanel(detail, secretLabel)).toBeVisible()
    const issued = await takeOneTimeSecret(detail, accountName, secretLabel)
    expect(issued).not.toBe('')
    await expect(secretRow(detail, secretLabel)).toHaveCount(1)
    const expires = await secretInstantText(detail, secretLabel, 'expires')
    expect(expires).not.toBe(
      copy('adminUi', 'serviceAccounts.secrets.neverExpires'),
    )
    expect(Number.isNaN(parseRenderedTime(expires))).toBe(false)
  })

  await test.step('an expiry beyond the maximum is refused and leaves the list unchanged', async () => {
    const beyond = wallClockOf(new Date(Date.now() + 48 * 60 * 60 * 1000))
    await requestServiceSecret(detail, {
      label: secretLabel,
      expiry: beyond,
    })
    await expect(tooLong).toBeVisible()
    await expect(secretRow(detail, secretLabel)).toHaveCount(1)
    await expect(secretRow(detail, preCapLabel)).toHaveCount(1)
  })
})
