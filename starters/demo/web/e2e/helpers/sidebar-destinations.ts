import { expect, type Locator, type Page } from '@playwright/test'

import { copy } from './i18n'

// AppShell swaps the permanent sidebar for the temporary drawer below MUI's `md` breakpoint.
const PERSISTENT_SIDEBAR_MIN_WIDTH = 900

function escapeRegExp(text: string): string {
  return text.replace(/[.*+?^${}()|[\]\\]/gu, '\\$&')
}

function notificationsName(): RegExp {
  const label = escapeRegExp(copy('notificationUi', 'inbox.title'))
  const template = copy('demo', 'nav.notificationsWithCount', { n: '\u0000' })
  const withCount = template
    .split('\u0000')
    .map((part) => escapeRegExp(part))
    .join('\\d+\\+?')
  return new RegExp(`^(?:${label}|${withCount})$`)
}

function expectPersistentSidebar(page: Page): void {
  const viewport = page.viewportSize()
  expect(viewport, 'the page reports a viewport').not.toBeNull()
  expect(
    viewport?.width ?? 0,
    'the viewport keeps the sidebar permanent instead of in the mobile drawer',
  ).toBeGreaterThanOrEqual(PERSISTENT_SIDEBAR_MIN_WIDTH)
}

/** The navigation landmark inside the sidebar region. */
export function sidebarNavigation(page: Page): Locator {
  expectPersistentSidebar(page)
  return page
    .getByRole('complementary', {
      name: copy('layoutKit', 'appShell.sidebarRegionLabel'),
      exact: true,
    })
    .getByRole('navigation', {
      name: copy('layoutKit', 'appShell.navLabel'),
      exact: true,
    })
}

/** The sidebar's notifications link, with or without its unread count. */
export function notificationsLink(page: Page): Locator {
  return sidebarNavigation(page).getByRole('link', {
    name: notificationsName(),
  })
}

/** The sidebar's admin entry link. */
export function adminEntry(page: Page): Locator {
  return sidebarNavigation(page).getByRole('link', {
    name: copy('demo', 'nav.admin'),
    exact: true,
  })
}

/** Opens notifications from the sidebar and waits for its page heading. */
export async function openNotifications(page: Page): Promise<void> {
  const link = notificationsLink(page)
  await expect(link).toBeVisible()
  await link.click()
  await expect(link).toHaveAttribute('aria-current', 'page')
  await expect(
    page.getByRole('heading', {
      level: 1,
      name: copy('notificationUi', 'inbox.title'),
      exact: true,
    }),
  ).toBeVisible()
}

/** Opens transfer requests from the sidebar and waits for the list heading. */
export async function openTransferRequests(page: Page): Promise<void> {
  const link = sidebarNavigation(page).getByRole('link', {
    name: copy('demo', 'nav.transferRequests'),
    exact: true,
  })
  await expect(link).toBeVisible()
  await link.click()
  await expect(link).toHaveAttribute('aria-current', 'page')
  await expect(
    page.getByRole('heading', {
      level: 1,
      name: copy('accountUi', 'transferRequests.title'),
      exact: true,
    }),
  ).toBeVisible()
}

/** Enters the admin area through the sidebar entry and waits for the admin navigation. */
export async function enterAdmin(page: Page): Promise<void> {
  const link = adminEntry(page)
  await expect(link).toBeVisible()
  await link.click()
  await expect(
    page.getByRole('navigation', {
      name: copy('adminUi', 'shell.navLabel'),
      exact: true,
    }),
  ).toBeVisible()
}
