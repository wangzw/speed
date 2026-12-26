// @journey journey-tenant-required-mfa-enrollment.md
// @covers REQ-security-008, REQ-security-010, REQ-security-046
import type { Locator, Page } from '@playwright/test'

import { e2eMember } from '../fixtures/config'
import { expect, test } from '../fixtures/demo'
import { scaledTimeout } from '../fixtures/time-scale'
import { switchToTenant } from '../helpers/switch-tenant'
import { copy } from '../helpers/i18n'
import { homeHeading } from '../helpers/organization-admin'
import { totpCode } from '../helpers/totp'

const MEMBER = e2eMember

const TENANT = e2eMember.tenant

const STEP_MS = 30_000

test.use({ seedMember: true, tenantRequireMFA: true })

function stepGroup(page: Page, title: string): Locator {
  return page.getByRole('group', { name: title, exact: true })
}

interface TotpWindowTracker {
  lastCodeStep: number
}

function newTotpWindowTracker(): TotpWindowTracker {
  return { lastCodeStep: -1 }
}

// A code for the next window this spec has not used: a code accepted once is refused in the same window.
async function nextCode(
  tracker: TotpWindowTracker,
  secret: string,
): Promise<string> {
  let step = Math.floor(Date.now() / STEP_MS)
  if (step <= tracker.lastCodeStep) {
    const resumeAt = (tracker.lastCodeStep + 1) * STEP_MS + 500
    const wait = resumeAt - Date.now()
    if (wait > 0) {
      await new Promise<void>((resolve) => setTimeout(resolve, wait))
    }
    step = Math.floor(Date.now() / STEP_MS)
  }
  tracker.lastCodeStep = step
  return totpCode(secret, new Date(step * STEP_MS))
}

async function revealedTotpSecret(panel: Locator): Promise<string> {
  await panel
    .getByRole('button', {
      name: copy('authUi', 'signInFlow.totpManualToggle'),
      exact: true,
    })
    .click()
  const secret = panel.locator('code')
  await expect(secret).toHaveCount(1)
  await expect(secret).toBeVisible()
  return (await secret.innerText()).replace(/\s+/gu, '')
}

test('tenant-required-mfa-enrollment: a required factor is enrolled, the password proved again, and the new factor used before the session exists', async ({
  demo,
}) => {
  test.setTimeout(scaledTimeout(180_000))
  const { page, server, accounts } = demo
  const codeWindow = newTotpWindowTracker()

  await test.step('the member signs in with the password and the flow stops at a required registration', async () => {
    await accounts.signIn({
      identifier: MEMBER.username,
      password: MEMBER.password,
    })

    const enroll = stepGroup(page, copy('authUi', 'signInFlow.enrollTitle'))
    await expect(
      page.getByRole('heading', {
        level: 2,
        name: copy('authUi', 'signInFlow.enrollTitle'),
        exact: true,
      }),
    ).toBeVisible()
    await expect(enroll).toBeVisible()
    await expect(
      enroll.getByText(
        copy('authUi', 'signInFlow.enrollRequiredBy', {
          organizations: TENANT,
        }),
        { exact: true },
      ),
    ).toBeVisible()
    const totpKind = enroll.getByRole('button', {
      name: copy('authUi', 'signInFlow.factorKind.totp'),
      exact: true,
    })
    await expect(totpKind).toBeVisible()
    const passkeyKind = copy('authUi', 'signInFlow.factorKind.webauthn')
    await expect(
      enroll.getByRole('button', { name: passkeyKind, exact: true }),
    ).toBeVisible()
    await expect(
      page.getByRole('button', { name: passkeyKind, exact: true }),
    ).toHaveCount(1)
    await expect(
      page.getByText(copy('authUi', 'passkey.title'), { exact: true }),
    ).toHaveCount(0)
    await expect(
      page.getByRole('button', {
        name: copy('authUi', 'mode.registerEntry'),
        exact: true,
      }),
    ).toHaveCount(0)
  })

  await test.step('no session exists while the login is parked at enrollment', async () => {
    const other = await page.context().newPage()
    try {
      await other.goto(`${server.url}/`)
      await expect(
        other.getByRole('heading', {
          name: copy('demo', 'signIn.heading'),
          exact: true,
        }),
      ).toBeVisible()
      await expect(homeHeading(other)).toHaveCount(0)
    } finally {
      await other.close()
    }
  })

  let secret = ''

  await test.step('the member registers an authenticator app', async () => {
    const enroll = stepGroup(page, copy('authUi', 'signInFlow.enrollTitle'))
    await enroll
      .getByRole('button', {
        name: copy('authUi', 'signInFlow.factorKind.totp'),
        exact: true,
      })
      .click()

    const totp = stepGroup(page, copy('authUi', 'signInFlow.enrollTotpTitle'))
    const guidance = totp.getByText(copy('authUi', 'signInFlow.enrollTotpHelp'), {
      exact: true,
    })
    await expect(guidance).toBeVisible()
    secret = await revealedTotpSecret(totp)

    await totp
      .getByRole('textbox', {
        name: copy('authUi', 'signInFlow.codeLabel'),
        exact: true,
      })
      .fill(await nextCode(codeWindow, secret))
    await totp
      .getByRole('button', {
        name: copy('authUi', 'signInFlow.enrollTotpSubmit'),
        exact: true,
      })
      .click()
  })

  await test.step('the registration does not complete the login: the password is proved again', async () => {
    const reprove = stepGroup(page, copy('authUi', 'signInFlow.reproveTitle'))
    await expect(reprove).toBeVisible()
    const notice = reprove.getByRole('status')
    await expect(notice).toHaveText(
      copy('authUi', 'signInFlow.enrolledNotice', {
        kind: copy('authUi', 'signInFlow.factorKind.totp'),
      }),
    )
    const identifier = reprove.getByRole('textbox', {
      name: copy('authUi', 'passwordSignIn.identifierLabel'),
      exact: true,
    })
    await expect(identifier).toBeVisible()
    await expect(identifier).toHaveValue(MEMBER.username)
    await expect(identifier).toHaveAttribute('readonly', '')
    await reprove
      .getByRole('textbox', {
        name: copy('authUi', 'passwordSignIn.passwordLabel'),
        exact: true,
      })
      .fill(MEMBER.password)
    await reprove
      .getByRole('button', {
        name: copy('authUi', 'signInFlow.reproveSubmit'),
        exact: true,
      })
      .click()
  })

  await test.step('the factor just registered is the second factor, and the login completes with it', async () => {
    const factor = stepGroup(page, copy('authUi', 'signInFlow.factorTitle'))
    await expect(factor).toBeVisible()
    await expect(
      factor.getByRole('button', {
        name: copy('authUi', 'signInFlow.factorKind.totp'),
        exact: true,
      }),
    ).toHaveCount(0)

    const code = factor.getByRole('textbox', {
      name: copy('authUi', 'smsSignIn.codeLabel'),
      exact: true,
    })
    await expect(code).toBeVisible()
    await code.fill(await nextCode(codeWindow, secret))
    await factor
      .getByRole('button', {
        name: copy('authUi', 'signInFlow.verifySubmit'),
        exact: true,
      })
      .click()
  })

  await test.step('the member reaches the organization home', async () => {
    await expect(homeHeading(page)).toBeVisible()
    await switchToTenant(page, TENANT)
    await expect(homeHeading(page)).toBeVisible()
  })
})

test.describe('a platform-wide requirement', () => {
  test.use({ tenantRequireMFA: false, platformRequireMFA: true })

  test("tenant-required-mfa-enrollment: a platform-wide requirement is explained as this site's and names no organization", async ({
    demo,
  }) => {
    test.setTimeout(scaledTimeout(180_000))
    const { page, accounts } = demo

    await accounts.signIn({
      identifier: MEMBER.username,
      password: MEMBER.password,
    })

    const enroll = stepGroup(page, copy('authUi', 'signInFlow.enrollTitle'))
    await expect(enroll).toBeVisible()
    await expect(
      enroll.getByText(copy('authUi', 'signInFlow.enrollRequiredBySite'), {
        exact: true,
      }),
    ).toBeVisible()
    await expect(
      enroll.getByText(
        copy('authUi', 'signInFlow.enrollRequiredBy', {
          organizations: TENANT,
        }),
        { exact: true },
      ),
    ).toHaveCount(0)
  })
})
