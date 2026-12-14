// @journey journey-agent-calls-tools.md
// @covers REQ-programmatic-access-001, REQ-programmatic-access-006, REQ-programmatic-access-007
import type { BrowserContext, Page } from '@playwright/test'

import { createAccounts } from '../helpers/accounts'
import {
  approveConsent,
  consentClientName,
  consentSignInHeading,
  consentTenantChoice,
  signInOnConsent,
} from '../helpers/consent'
import { copy } from '../helpers/i18n'
import {
  manageMemberButton,
  memberPanel,
  openOrganizationPage,
} from '../helpers/organization-admin'
import { e2eOrdinaryMember, e2eProgrammaticUser } from '../fixtures/config'
import { expect, test } from '../fixtures/demo'
import {
  startMcpClient,
  type McpClient,
  type McpToolCall,
} from '../fixtures/mcp-client'
import type { E2EServer } from '../fixtures/server'
import { scaledTimeout } from '../fixtures/time-scale'

test.use({ viewport: { width: 1920, height: 1080 } })

const MEMBER = e2eOrdinaryMember

const PROGRAMMATIC = e2eProgrammaticUser

const ACME = 'acme'

const CLIENT_NAME = 'E2E CLI'

function mcpURL(server: E2EServer): string {
  return `${server.url}/mcp/agent`
}

function toolCallStatus(call: McpToolCall): number | undefined {
  let parsed: unknown
  try {
    parsed = JSON.parse(call.text) as unknown
  } catch {
    return undefined
  }
  if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) {
    return undefined
  }
  const status = (parsed as Record<string, unknown>).status
  return typeof status === 'number' ? status : undefined
}

async function removeMember(page: Page, displayName: string): Promise<void> {
  await openOrganizationPage(page, 'invitations')
  await manageMemberButton(page, displayName).click()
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
    .getByRole('button', {
      name: copy('adminUi', 'common.confirm'),
      exact: true,
    })
    .click()
  await dialog
    .getByRole('button', {
      name: copy('uiKit', 'confirmDialog.confirmAgainLabel'),
      exact: true,
    })
    .click()
  await expect(panel).toHaveCount(0)
}

async function expectClientCallback(page: Page): Promise<void> {
  await expect(page).toHaveURL(/127\.0\.0\.1:\d+\/callback\?/, {
    timeout: scaledTimeout(30_000),
  })
}

test('agent-calls-tools: an agent given only the endpoint address authorizes and calls a tool', async ({
  demo,
}) => {
  const { page, server } = demo
  const client = await startMcpClient({ serverURL: mcpURL(server) })
  try {
    const authorization = await client.discover()
    await page.goto(authorization.authorizationURL)
    await expect(consentSignInHeading(page)).toBeVisible()
    await signInOnConsent(page, {
      identifier: MEMBER.identifier,
      password: MEMBER.password,
    })
    await expect(consentClientName(page, CLIENT_NAME)).toBeVisible()
    await expect(consentTenantChoice(page, ACME)).toBeVisible()

    await approveConsent(page, ACME)
    await expectClientCallback(page)
    await authorization.redeem(await authorization.waitForRedirect())

    await client.initialize()
    const tools = await client.listTools()
    // The demo enables the context fixture and the notification modules, so the
    // agent server offers the context tool beside the stream subscription and
    // the two inbox reads. Compare the set, not the listing order.
    expect(tools.map((tool) => tool.name).sort()).toEqual(
      [
        'demo.context.get',
        'notification.inbox.getUnreadCount',
        'notification.inbox.listMessages',
        'notification.stream.subscribe',
      ].sort(),
    )

    const result = await client.callTool('demo.context.get')
    expect(result.isError).toBe(false)
    const body = JSON.parse(result.text) as {
      readonly tenant: string
      readonly account_id: string
      readonly attributes: Record<string, string>
    }
    expect(body.tenant).toBe(ACME)
    expect(body.account_id).not.toBe('')
    expect(body.attributes).toEqual({})
  } finally {
    await client.dispose()
  }
})

test.describe('an agent outside a grant', () => {
  test.use({
    seedProgrammaticUser: true,
    tenantAdmins: { acme: [MEMBER.identifier, PROGRAMMATIC.identifier] },
  })

  test('agent-calls-tools: a tool call outside the approval returns an error result', async ({
    demo,
    browser,
  }) => {
    const { page, server } = demo
    const programmatic = {
      identifier: PROGRAMMATIC.username,
      password: PROGRAMMATIC.password,
    }
    let memberContext: BrowserContext | undefined
    let noTenant: McpClient | undefined
    let personal: McpClient | undefined
    const acme = await startMcpClient({ serverURL: mcpURL(server) })
    try {
      noTenant = await startMcpClient({ serverURL: mcpURL(server) })
      const noTenantAuthorization = await noTenant.discover()
      await page.goto(noTenantAuthorization.authorizationURL)
      await signInOnConsent(page, programmatic)
      await consentTenantChoice(
        page,
        copy('authUi', 'authorize.tenants.unrestricted'),
      ).check()
      await approveConsent(page)
      await expectClientCallback(page)
      await noTenantAuthorization.redeem(
        await noTenantAuthorization.waitForRedirect(),
      )
      await noTenant.initialize()
      const missing = await noTenant.callTool('demo.context.get')
      expect(missing.isError).toBe(true)
      expect(missing.text).toContain('no bound tenant')

      personal = await startMcpClient({ serverURL: mcpURL(server) })
      const personalAuthorization = await personal.discover()
      await page.goto(personalAuthorization.authorizationURL)
      await expect(
        consentTenantChoice(page, PROGRAMMATIC.username),
      ).toBeVisible()
      await approveConsent(page, PROGRAMMATIC.username)
      await expectClientCallback(page)
      await personalAuthorization.redeem(
        await personalAuthorization.waitForRedirect(),
      )
      await personal.initialize()
      const denied = await personal.callTool('demo.context.get')
      expect(denied.isError).toBe(true)
      expect(denied.text).toContain('"status":403')

      const acmeAuthorization = await acme.discover()
      await page.goto(acmeAuthorization.authorizationURL)
      await approveConsent(page, ACME)
      await expectClientCallback(page)
      await acmeAuthorization.redeem(await acmeAuthorization.waitForRedirect())
      await acme.initialize()
      expect((await acme.callTool('demo.context.get')).isError).toBe(false)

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
      await removeMember(memberPage, PROGRAMMATIC.displayName)

      await expect
        .poll(async () => toolCallStatus(await acme.callTool('demo.context.get')), {
          timeout: scaledTimeout(5_000),
          intervals: [50, 100, 250, 500],
        })
        .toBe(404)
      const lost = await acme.callTool('demo.context.get')
      expect(lost.isError).toBe(true)
      expect(toolCallStatus(lost)).toBe(404)
    } finally {
      await memberContext?.close()
      await noTenant?.dispose()
      await personal?.dispose()
      await acme.dispose()
    }
  })
})
