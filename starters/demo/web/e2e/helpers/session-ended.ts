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

export function sessionEndedHeading(page: Page): Locator {
  return page.getByRole('heading', {
    level: 1,
    name: copy('authUi', 'sessionEnded.title'),
    exact: true,
  })
}

export async function expectSessionEnded(page: Page): Promise<void> {
  const ended = sessionEndedHeading(page)
  await expect(async () => {
    if (await ended.isVisible()) {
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
          name: copy('demo', 'account.sections.profile'),
          exact: true,
        })
        .click({ timeout: scaledTimeout(1_000) })
        .catch(() => undefined)
    } else {
      await page.reload().catch(() => undefined)
    }
    if (!(await ended.isVisible())) {
      throw new Error(
        'the ended device still shows an authenticated surface after a request',
      )
    }
  }).toPass({ timeout: scaledTimeout(15_000), intervals: [500] })
  await expect(ended).toBeVisible()
  await expect(
    page.getByRole('button', {
      name: copy('authUi', 'sessionEnded.signInAction'),
      exact: true,
    }),
  ).toBeVisible()
  await expect(homeHeading(page)).toHaveCount(0)
}
