// @journey journey-client-program-authorization.md
// @covers REQ-programmatic-access-001, REQ-programmatic-access-002, REQ-programmatic-access-003, REQ-programmatic-access-004
import type { BrowserContext, Locator, Page } from '@playwright/test'

import { createAccounts, type Accounts } from '../helpers/accounts'
import {
  adminEntry,
  openAccountMenu,
} from '../helpers/account-menu'
import {
  expandAccountRows,
  openAccountSection,
  selectAccountSection,
} from '../helpers/account-sections'
import {
  approveConsent,
  consentClientName,
  consentErrorHeading,
  consentHeading,
  consentRedirectHost,
  consentSignInHeading,
  consentTenantChoice,
  denyConsent,
  signInOnConsent,
} from '../helpers/consent'
import { copy, copyPattern } from '../helpers/i18n'
import {
  manageMemberButton,
  memberPanel,
  openOrganizationPage,
} from '../helpers/organization-admin'
import { chooseSelectOption } from '../helpers/select-option'
import { settingControlName } from '../helpers/settings'
import { switchToTenant } from '../helpers/switch-tenant'
import { approveSocialSignIn } from '../helpers/social'
import { totpCode } from '../helpers/totp'
import {
  e2eImpersonationFactors,
  e2eOrdinaryMember,
  e2eProgrammaticUser,
  platformOrganization,
} from '../fixtures/config'
import { expect, test } from '../fixtures/demo'
import { waitForVerificationCode } from '../fixtures/log'
import {
  startOAuthClient,
  type OAuthClient,
} from '../fixtures/oauth-client'
import type { E2EServer } from '../fixtures/server'
import { scaledTimeout } from '../fixtures/time-scale'

test.use({ viewport: { width: 1920, height: 1080 } })

const OPERATOR = {
  identifier: 'operator@demo.test',
  username: 'operator',
  password: 'operator-dev-secret',
} as const

const PROGRAMMATIC = e2eProgrammaticUser

const MEMBER = e2eOrdinaryMember

const ACME = 'acme'

const GLOBEX = 'globex'

const UNKNOWN_ORG = 'no-such-organization'

const CLIENT_NAME = 'E2E CLI'

const NEW_PASSWORD = 'e2e-Programmatic-New-123'

const CLIENT_METADATA_SETTING = 'authn.authorize.client-metadata'

// The first administrator of a seeded organization owns it, and an owner's
// account cannot be suspended; the member owns both and the programmatic user
// is the second administrator.
const PROGRAMMATIC_TENANTS = {
  acme: [MEMBER.identifier, PROGRAMMATIC.identifier],
  globex: [MEMBER.identifier, PROGRAMMATIC.identifier],
} as const

function clientOptions(server: E2EServer): Parameters<typeof startOAuthClient>[0] {
  return {
    issuer: server.url,
    authorizationEndpoint: `${server.url}/api/v1/auth/authorize`,
    tokenEndpoint: `${server.url}/api/v1/auth/token`,
    clientID: 'e2e-cli',
  }
}

async function callProfile(
  client: OAuthClient,
  server: E2EServer,
  tenant: string,
): Promise<{ readonly status: number; readonly body: string }> {
  return client.callOperation({
    url: `${server.url}/api/v1/tenants/${tenant}/profile`,
    headers: { 'X-Tenant': tenant },
  })
}

async function expectClientCallback(page: Page): Promise<void> {
  await expect(page).toHaveURL(/127\.0\.0\.1:\d+\/callback\?/, {
    timeout: scaledTimeout(30_000),
  })
}

function sessionsSection(page: Page): Locator {
  return page.getByRole('region', {
    name: copy('demo', 'account.blocks.devices'),
    exact: true,
  })
}

function adminNav(page: Page): Locator {
  return page.getByRole('navigation', {
    name: copy('adminUi', 'shell.navLabel'),
    exact: true,
  })
}

async function openConsole(page: Page): Promise<void> {
  await switchToTenant(page, platformOrganization.displayName)
  await openAccountMenu(page)
  await expect(adminEntry(page)).toBeVisible()
  await adminEntry(page).click()
  await expect(adminNav(page)).toBeVisible()
}

async function proveOperatorEmail(
  page: Page,
  server: E2EServer,
): Promise<void> {
  await selectAccountSection(page, 'profile')
  await expandAccountRows(page)
  const email = page.getByRole('region', {
    name: copy('demo', 'account.rows.label.email'),
    exact: true,
  })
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

async function signInOperatorWithFactor(
  page: Page,
  accounts: Accounts,
): Promise<void> {
  await accounts.signIn({
    identifier: OPERATOR.username,
    password: OPERATOR.password,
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
  await codeField.fill(
    totpCode(e2eImpersonationFactors.totpSeed),
  )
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

async function removeAcmeMember(
  page: Page,
  member: { readonly displayName: string; readonly username: string },
): Promise<void> {
  await openOrganizationPage(page, 'invitations')
  await manageMemberButton(page, member.displayName).click()
  const panel = memberPanel(page)
  await expect(panel).toBeVisible()
  await panel
    .getByRole('button', {
      name: copy('adminUi', 'members.remove'),
      exact: true,
    })
    .click()
  const dialog = page.getByRole('dialog', {
    name: copy('adminUi', 'members.removeTitle'),
    exact: true,
  })
  await dialog
    .getByRole('checkbox', {
      name: copy('adminUi', 'common.acknowledgeIrreversible'),
      exact: true,
    })
    .check()
  await dialog
    .getByRole('button', {
      name: copy('adminUi', 'members.removeConfirm'),
      exact: true,
    })
    .click()
  // The panel is a modal and the confirmation is another; while the
  // confirmation is open MUI marks the panel aria-hidden, so the panel's role
  // locator counts zero before the server has answered. The success notice
  // renders only after the removal commits and the panel exits, so it is the
  // signal that the server removed the membership.
  await expect(
    page.getByText(
      copy('adminUi', 'members.removed', {
        account: `${member.displayName} (${member.username})`,
      }),
      { exact: true },
    ),
  ).toBeVisible()
}

async function changePassword(page: Page): Promise<void> {
  await openAccountSection(page, 'security')
  await expandAccountRows(page)
  const password = page.getByRole('region', {
    name: copy('demo', 'account.rows.label.password'),
    exact: true,
  })
  await password
    .getByRole('textbox', {
      name: copy('accountUi', 'password.current.label'),
      exact: true,
    })
    .fill(PROGRAMMATIC.password)
  await password
    .getByRole('textbox', {
      name: copy('accountUi', 'password.new.label'),
      exact: true,
    })
    .fill(NEW_PASSWORD)
  await password
    .getByRole('textbox', {
      name: copy('accountUi', 'password.confirm.label'),
      exact: true,
    })
    .fill(NEW_PASSWORD)
  await password
    .getByRole('button', {
      name: copy('accountUi', 'password.submit'),
      exact: true,
    })
    .click()
  await expect(
    page.getByText(copy('accountUi', 'password.changed'), { exact: true }),
  ).toBeVisible()
}

function accountsTable(page: Page): Locator {
  return page.getByRole('table', {
    name: copy('uiKit', 'dataTable.ariaLabel'),
    exact: true,
  })
}

async function disableAccount(page: Page): Promise<void> {
  await openConsole(page)
  await adminNav(page)
    .getByRole('link', {
      name: copy('adminUi', 'accounts.title'),
      exact: true,
    })
    .click()
  await expect(
    page.getByRole('heading', {
      level: 1,
      name: copy('adminUi', 'accounts.title'),
      exact: true,
    }),
  ).toBeVisible()

  await chooseSelectOption(
    page.getByRole('combobox', {
      name: copy('adminUi', 'accounts.identifierKindLabel'),
      exact: true,
    }),
    page.getByRole('option', {
      name: copy('adminUi', 'accounts.identifierKind.username'),
      exact: true,
    }),
  )
  await page
    .getByRole('textbox', {
      name: copy('adminUi', 'accounts.identifierLabel'),
      exact: true,
    })
    .fill(PROGRAMMATIC.username)
  await page
    .getByRole('button', {
      name: copy('adminUi', 'accounts.search'),
      exact: true,
    })
    .click()

  const row = accountsTable(page)
    .locator('tbody tr')
    .filter({ hasText: PROGRAMMATIC.displayName })
  await expect(row).toHaveCount(1)
  await row
    .getByRole('button', {
      name: copyPattern('adminUi', 'accounts.manageAria', { name: '[^"]*' }),
    })
    .click()
  const dialog = page
    .getByRole('dialog')
    .filter({ hasText: PROGRAMMATIC.displayName })
    .first()
  await expect(dialog).toBeVisible()
  await chooseSelectOption(
    dialog.getByRole('combobox', {
      name: copy('adminUi', 'accounts.status.label'),
      exact: true,
    }),
    page.getByRole('option', {
      name: copy('adminUi', 'accounts.status.disabled'),
      exact: true,
    }),
  )
  await dialog
    .getByRole('button', {
      name: copy('adminUi', 'accounts.status.submit'),
      exact: true,
    })
    .click()
  const disableConfirm = page.getByRole('dialog').filter({
    has: page.getByRole('button', {
      name: copy('adminUi', 'accounts.disableConfirm.confirmLabel'),
      exact: true,
    }),
  })
  await expect(disableConfirm).toBeVisible()
  await disableConfirm
    .getByRole('button', {
      name: copy('adminUi', 'accounts.disableConfirm.confirmLabel'),
      exact: true,
    })
    .click()
  await expect(
    dialog.getByText(
      copy('adminUi', 'accounts.detail.statusLine', {
        value: copy('adminUi', 'accounts.status.disabled'),
      }),
      { exact: true },
    ),
  ).toBeVisible()
  await dialog
    .getByRole('button', {
      name: copy('uiKit', 'sidePanel.closeLabel'),
      exact: true,
    })
    .click()
  await expect(dialog).toHaveCount(0)
}

async function setPlatformSetting(
  page: Page,
  key: string,
  value: string,
): Promise<void> {
  await openConsole(page)
  await adminNav(page)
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
  const control = page.getByRole('switch', { name: settingControlName(key) })
  await expect(control).toBeVisible()
  if (value === 'true') {
    await control.check()
    await expect(control).toBeChecked()
  } else if (value === 'false') {
    await control.uncheck()
    await expect(control).not.toBeChecked()
  } else {
    throw new Error(
      `setting ${key} is a switch; expected 'true' or 'false', got '${value}'`,
    )
  }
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

// The six walkthroughs share the setup below: a registered client, a signed-in
// user, and the browser the user approves in.

test.describe('a registered tool', () => {
  test.use({ seedProgrammaticUser: true, tenantAdmins: PROGRAMMATIC_TENANTS })

  test('client-program-authorization: a user approves a registered tool for one organization and revokes it', async ({
    demo,
  }) => {
    const { page, server } = demo
    const client = await startOAuthClient(clientOptions(server))
    const second = await startOAuthClient(clientOptions(server))
    try {
      await page.goto(client.authorizationURL())
      await expect(consentSignInHeading(page)).toBeVisible()
      await signInOnConsent(page, {
        identifier: PROGRAMMATIC.username,
        password: PROGRAMMATIC.password,
      })

      await expect(consentClientName(page, CLIENT_NAME)).toBeVisible()
      await expect(
        page.getByText(copy('authUi', 'authorize.registered'), {
          exact: true,
        }),
      ).toBeVisible()
      await expect(
        consentRedirectHost(page, new URL(client.redirectURI).host),
      ).toBeVisible()
      await expect(consentTenantChoice(page, ACME)).toBeVisible()
      await expect(consentTenantChoice(page, GLOBEX)).toBeVisible()

      await approveConsent(page, ACME)
      await expectClientCallback(page)
      const callback = await client.waitForRedirect()
      expect(callback.kind).toBe('code')
      const tokens = await client.redeem(callback)
      expect(tokens.refreshToken).toBeDefined()

      expect((await callProfile(client, server, ACME)).status).toBe(200)

      const foreign = await callProfile(client, server, GLOBEX)
      const absent = await callProfile(client, server, UNKNOWN_ORG)
      expect(foreign.status).toBe(404)
      expect(absent.status).toBe(404)
      expect(foreign.body).toBe(absent.body)

      const denied = await client.callOperation({
        url: `${server.url}/api/v1/system/auth/accounts`,
      })
      expect(denied.status).toBe(403)

      await page.goto(second.authorizationURL())
      await approveConsent(page, ACME)
      await expectClientCallback(page)
      const secondCallback = await second.waitForRedirect()
      expect(secondCallback.kind).toBe('code')
      await second.redeem(secondCallback)
      expect((await callProfile(second, server, ACME)).status).toBe(200)

      await page.goto(`${server.url}/`)
      await openAccountSection(page, 'sessions')
      const sessions = sessionsSection(page)
      const rows = sessions
        .getByRole('listitem')
        .filter({ hasText: CLIENT_NAME })
      await expect(rows).toHaveCount(2)
      await expect(client.refresh()).resolves.toBeDefined()
      expect((await callProfile(client, server, ACME)).status).toBe(200)
      const firstGrant = rows.last()
      await expect(
        firstGrant.getByText(copy('accountUi', 'sessions.clientRowActivity', { time: '' }), {
          exact: false,
        }),
      ).toBeVisible()
      await firstGrant
        .getByRole('button', {
          name: copyPattern('accountUi', 'sessions.revokeAriaWithDevice', {
            device: '.+',
          }),
        })
        .click()

      await expect
        .poll(async () => (await callProfile(client, server, ACME)).status)
        .toBe(401)
      await expect(client.refresh()).rejects.toThrow(
        /answered 400: .*invalid_grant/,
      )

      expect((await callProfile(second, server, ACME)).status).toBe(200)
      await expect(second.refresh()).resolves.toBeDefined()

      await expect(rows).toHaveCount(1)

      await page.goto(`${server.url}/`)
      await expect(
        page.getByRole('heading', {
          level: 1,
          name: copy('demo', 'home.heading'),
          exact: true,
        }),
      ).toBeVisible()
    } finally {
      await client.dispose()
      await second.dispose()
    }
  })

  test('client-program-authorization: a denial leaves the tool without access', async ({
    demo,
  }) => {
    const { page, server } = demo
    const client = await startOAuthClient(clientOptions(server))
    try {
      await page.goto(client.authorizationURL())
      await signInOnConsent(page, {
        identifier: PROGRAMMATIC.username,
        password: PROGRAMMATIC.password,
      })
      await denyConsent(page)

      const callback = await client.waitForRedirect()
      expect(callback).toMatchObject({ kind: 'error', error: 'access_denied' })
      await expect(client.redeem(callback)).rejects.toThrow()
      await expect(
        client.callOperation(`${server.url}/api/v1/auth/me`),
      ).rejects.toThrow()
    } finally {
      await client.dispose()
    }
  })

  test('client-program-authorization: an unknown tool or a foreign return address stops on the consent page', async ({
    demo,
  }) => {
    const { page, server } = demo
    const client = await startOAuthClient(clientOptions(server))
    try {
      await page.goto(client.authorizationURL({ clientID: 'unregistered-tool' }))
      await expect(
        consentErrorHeading(page, 'authorize.clientUnknown.title'),
      ).toBeVisible()
      expect(new URL(page.url()).origin).toBe(new URL(server.url).origin)

      await page.goto(
        client.authorizationURL({
          redirectURI: 'https://attacker.example/callback',
        }),
      )
      await expect(
        consentErrorHeading(page, 'authorize.redirectMismatch.title'),
      ).toBeVisible()
      expect(new URL(page.url()).origin).toBe(new URL(server.url).origin)
    } finally {
      await client.dispose()
    }
  })
})

test.describe('a redirect sign-in', () => {
  test.use({ socialIdentityProvider: true })

  test('client-program-authorization: a redirect sign-in returns to the same request', async ({
    demo,
  }) => {
    const { page, server, accounts } = demo
    const client = await startOAuthClient(clientOptions(server))
    try {
      await page.goto(client.authorizationURL())
      const consentAddress = new URL(page.url())

      await page
        .getByRole('button', {
          name: copy('authUi', 'social.provider.google'),
          exact: true,
        })
        .click()
      await approveSocialSignIn(page)

      await accounts.answerSocialSignup({
        username: 'consent-social',
        password: 'e2e-Social-Password-123',
      })

      await expect(consentHeading(page)).toBeVisible()
      expect(new URL(page.url()).pathname).toBe(consentAddress.pathname)
      expect(new URL(page.url()).search).toBe(consentAddress.search)

      await approveConsent(page)
      const callback = await client.waitForRedirect()
      expect(callback.kind).toBe('code')
      const tokens = await client.redeem(callback)
      expect(tokens.accessToken).not.toBe('')
    } finally {
      await client.dispose()
    }
  })
})

test.describe('the user loses access', () => {
  test.use({
    seedProgrammaticUser: true,
    seedImpersonation: true,
    tenantAdmins: PROGRAMMATIC_TENANTS,
  })

  test("client-program-authorization: the tool loses access with the user's", async ({
    demo,
    browser,
  }) => {
    const { page, server, accounts } = demo
    const client = await startOAuthClient(clientOptions(server))
    let memberContext: BrowserContext | undefined
    try {
      await page.goto(client.authorizationURL())
      await signInOnConsent(page, {
        identifier: PROGRAMMATIC.username,
        password: PROGRAMMATIC.password,
      })
      await approveConsent(page, ACME)
      await expectClientCallback(page)
      await client.redeem(await client.waitForRedirect())
      expect((await callProfile(client, server, ACME)).status).toBe(200)

      await page.goto(`${server.url}/`)
      await changePassword(page)
      expect((await callProfile(client, server, ACME)).status).toBe(401)
      await expect(client.refresh()).rejects.toThrow(
        /answered 400: .*invalid_grant/,
      )

      await page.goto(client.authorizationURL())
      await approveConsent(page, ACME)
      await expectClientCallback(page)
      await client.redeem(await client.waitForRedirect())
      expect((await callProfile(client, server, ACME)).status).toBe(200)

      memberContext = await browser.newContext({
        locale: 'en-US',
        timezoneId: 'UTC',
        viewport: page.viewportSize(),
      })
      const memberPage = await memberContext.newPage()
      const member = createAccounts({ page: memberPage, server })
      await member.signIn({
        identifier: MEMBER.identifier,
        password: MEMBER.password,
      })
      await removeAcmeMember(memberPage, PROGRAMMATIC)

      // The bound is the template's check-ttl (five seconds), relaxed by
      // GATE_TIME_SCALE.
      await expect
        .poll(async () => (await callProfile(client, server, ACME)).status, {
          timeout: scaledTimeout(5_000),
          intervals: [50, 100, 250, 500],
        })
        .toBe(404)
      const foreign = await callProfile(client, server, ACME)
      const absent = await callProfile(client, server, UNKNOWN_ORG)
      expect(foreign.status).toBe(404)
      expect(absent.status).toBe(404)
      expect(foreign.body).toBe(absent.body)

      await page.goto(`${server.url}/`)
      await accounts.signOut()
      await signInOperatorWithFactor(page, accounts)
      await proveOperatorEmail(page, server)
      await disableAccount(page)

      expect((await callProfile(client, server, ACME)).status).toBe(401)
      await expect(client.refresh()).rejects.toThrow(
        /answered 400: .*invalid_grant/,
      )
    } finally {
      await memberContext?.close()
      await client.dispose()
    }
  })
})

test.describe('a self-described tool', () => {
  test.use({ clientMetadataDocument: { clientName: 'Ad-hoc Tool' } })

  test('client-program-authorization: a self-described tool is accepted only while the operator allows it', async ({
    demo,
  }) => {
    const { page, server, accounts } = demo
    const document = server.clientMetadataDocument
    if (document === undefined) {
      throw new Error('the server fixture started no client metadata document')
    }
    const client = await startOAuthClient({
      ...clientOptions(server),
      clientID: document.clientID,
    })
    try {
      await accounts.signIn({
        identifier: OPERATOR.username,
        password: OPERATOR.password,
      })
      await proveOperatorEmail(page, server)
      await setPlatformSetting(page, CLIENT_METADATA_SETTING, 'true')

      await page.goto(client.authorizationURL())
      await expect(
        page.getByText(copy('authUi', 'authorize.selfDescribed'), {
          exact: true,
        }),
      ).toBeVisible()
      await approveConsent(page, ACME)
      await expectClientCallback(page)
      await client.redeem(await client.waitForRedirect())
      expect(
        (await client.callOperation(`${server.url}/api/v1/auth/me`)).status,
      ).toBe(200)

      await page.goto(`${server.url}/`)
      await setPlatformSetting(page, CLIENT_METADATA_SETTING, 'false')
      await page.goto(client.authorizationURL())
      await expect(
        consentErrorHeading(page, 'authorize.clientUnknown.title'),
      ).toBeVisible()
    } finally {
      await client.dispose()
    }
  })
})
