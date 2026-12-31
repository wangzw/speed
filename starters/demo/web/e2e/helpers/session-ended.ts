import { expect, type Locator, type Page } from '@playwright/test'

import { scaledTimeout } from '../fixtures/time-scale'
import { copy } from './i18n'

function homeHeading(page: Page): Locator {
  return page.getByRole('heading', {
    level: 1,
    name: copy('demo', 'home.heading'),
    exact: true,
  })
}

function signInHeading(page: Page): Locator {
  return page.getByRole('heading', {
    level: 1,
    name: copy('demo', 'signIn.heading'),
    exact: true,
  })
}

/** The notice the sign-in page carries when the device's session ended without the viewer signing out. */
export function sessionEndedNotice(page: Page): Locator {
  return page.getByText(copy('demo', 'signIn.sessionEnded'), { exact: true })
}

/**
 * Drives the device until a request meets its ended session, then asserts
 * the page is the sign-in page with the session-ended notice and no
 * authenticated surface.
 */
export async function expectSessionEnded(page: Page): Promise<void> {
  const signIn = signInHeading(page)
  await expect(async () => {
    if (await signIn.isVisible()) {
      return
    }
    const profileLink = page
      .getByRole('complementary', {
        name: copy('layoutKit', 'appShell.sidebarRegionLabel'),
        exact: true,
      })
      .getByRole('link', {
        name: copy('demo', 'account.sections.profile'),
        exact: true,
      })
    const trigger = page.getByTestId('account-entry-trigger')
    if ((await profileLink.count()) > 0) {
      await profileLink
        .first()
        .click({ timeout: scaledTimeout(1_000) })
        .catch(() => undefined)
    } else if ((await trigger.count()) > 0) {
      await trigger.click({ timeout: scaledTimeout(1_000) }).catch(() => undefined)
      await page
        .getByRole('menuitem', {
          name: copy('demo', 'nav.account'),
          exact: true,
        })
        .click({ timeout: scaledTimeout(1_000) })
        .catch(() => undefined)
    } else {
      await page.reload().catch(() => undefined)
    }
    if (!(await signIn.isVisible())) {
      throw new Error(
        'the ended device still shows an authenticated surface after a request',
      )
    }
  }).toPass({ timeout: scaledTimeout(15_000), intervals: [500] })
  await expect(signIn).toBeVisible()
  await expect(sessionEndedNotice(page)).toBeVisible()
  await expect(homeHeading(page)).toHaveCount(0)
}
