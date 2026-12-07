import { expect, type Locator, type Page } from '@playwright/test'

import { copy } from './i18n'

export interface ConsentSignIn {
  readonly identifier: string
  readonly password: string
}

export function consentHeading(page: Page): Locator {
  return page.getByRole('heading', {
    level: 1,
    name: copy('authUi', 'authorize.title'),
    exact: true,
  })
}

export function consentSignInHeading(page: Page): Locator {
  return page.getByRole('heading', {
    level: 1,
    name: copy('demo', 'signIn.heading'),
    exact: true,
  })
}

export function consentErrorHeading(page: Page, key: string): Locator {
  return page.getByRole('heading', {
    level: 1,
    name: copy('authUi', key),
    exact: true,
  })
}

export function consentClientName(page: Page, name: string): Locator {
  return page.getByText(
    copy('authUi', 'authorize.clientName', { name }),
    { exact: true },
  )
}

export function consentRedirectHost(page: Page, host: string): Locator {
  return page.getByText(
    copy('authUi', 'authorize.redirectHost', { host }),
    { exact: true },
  )
}

export function consentTenantChoice(page: Page, tenant: string): Locator {
  return page.getByRole('radio', { name: tenant, exact: true })
}

// The embedded sign-in fills on the consent page itself: a password or SMS
// sign-in stays on the address, and the page re-renders as the consent screen.
export async function signInOnConsent(
  page: Page,
  input: ConsentSignIn,
): Promise<void> {
  const identifier = page.getByRole('textbox', {
    name: copy('authUi', 'passwordSignIn.identifierLabel'),
    exact: true,
  })
  await identifier.fill(input.identifier)
  await page
    .getByRole('textbox', {
      name: copy('authUi', 'passwordSignIn.passwordLabel'),
      exact: true,
    })
    .fill(input.password)
  await page
    .getByRole('button', {
      name: copy('authUi', 'passwordSignIn.submit'),
      exact: true,
    })
    .click()
  await identifier.waitFor({ state: 'detached' })
}

export async function approveConsent(
  page: Page,
  tenant?: string,
): Promise<void> {
  await expect(consentHeading(page)).toBeVisible()
  if (tenant !== undefined) {
    await consentTenantChoice(page, tenant).check()
  }
  await page
    .getByRole('button', {
      name: copy('authUi', 'authorize.approve'),
      exact: true,
    })
    .click()
}

export async function denyConsent(page: Page): Promise<void> {
  await expect(consentHeading(page)).toBeVisible()
  await page
    .getByRole('button', {
      name: copy('authUi', 'authorize.deny'),
      exact: true,
    })
    .click()
}

export function isDemoOrigin(url: string, origin: string): boolean {
  return new URL(url).origin === new URL(origin).origin
}
