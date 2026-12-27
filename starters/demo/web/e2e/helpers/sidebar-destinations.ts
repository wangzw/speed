import { expect, type Locator, type Page } from '@playwright/test'

import { copy } from './i18n'

// AppShell swaps the permanent sidebar for the temporary drawer below MUI's `md` breakpoint.
const PERSISTENT_SIDEBAR_MIN_WIDTH = 900

function escapeRegExp(text: string): string {
  return text.replace(/[.*+?^${}()|[\]\\]/gu, '\\$&')
}

/** The pattern of the account menu's notifications row, with or without its unread count. */
function notificationsItemName(): RegExp {
  const label = escapeRegExp(copy('demo', 'userMenu.messages'))
  const template = copy('demo', 'userMenu.messagesWithCount', { n: '\u0000' })
  const withCount = template
    .split('\u0000')
    .map((part) => escapeRegExp(part))
    .join('\\d+\\+?')
  return new RegExp(`^(?:${label}|${withCount})$`)
}

/** The unread phrase the account trigger adds to its accessible name, with the count captured. */
export function unreadPhrase(): RegExp {
  const template = copy('notificationUi', 'bell.labelWithCount', {
    n: '\u0000',
  })
  return new RegExp(
    template
      .split('\u0000')
      .map((part) => escapeRegExp(part))
      .join('(\\d+)\\+?'),
  )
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

/** The sidebar's account menu trigger, which carries the unread count in its accessible name. */
export function accountEntryTrigger(page: Page): Locator {
  expectPersistentSidebar(page)
  return page
    .getByRole('complementary', {
      name: copy('layoutKit', 'appShell.sidebarRegionLabel'),
      exact: true,
    })
    .getByTestId('account-entry-trigger')
}

/** The unread count the account trigger announces, 0 while it announces none. */
export async function unreadCount(page: Page): Promise<number> {
  const label = await accountEntryTrigger(page).getAttribute('aria-label')
  const match = label === null ? null : unreadPhrase().exec(label)
  return match?.[1] === undefined ? 0 : Number(match[1])
}

export type AccountMenuSurface = 'header' | 'sidebar'

function accountMenuTrigger(
  page: Page,
  surface: AccountMenuSurface,
): Locator {
  return page.getByTestId(
    surface === 'header' ? 'user-menu-trigger' : 'account-entry-trigger',
  )
}

const ACCOUNT_MENU_TRIGGER =
  "*[@data-testid='user-menu-trigger' or @data-testid='account-entry-trigger']"

/** The account menu itself: the menu inside the popup the open account trigger names in aria-controls, which sets it apart from the organization submenu. */
export function accountMenu(page: Page): Locator {
  return page.locator(
    `xpath=//*[@id = //${ACCOUNT_MENU_TRIGGER}/@aria-controls]//*[@role='menu']`,
  )
}

// aria-expanded decides whether to click, so an already-open menu is not toggled closed.
export async function openAccountMenu(
  page: Page,
  surface: AccountMenuSurface = 'sidebar',
): Promise<Locator> {
  const trigger = accountMenuTrigger(page, surface)
  await expect(trigger).toBeVisible()
  if ((await trigger.getAttribute('aria-expanded')) !== 'true') {
    await trigger.click()
  }
  const menu = accountMenu(page)
  await expect(menu).toBeVisible()
  return menu
}

// MUI's Grow keeps role=menu in the DOM after aria-expanded=false; wait for it to leave so the next open matches exactly one menu. An open organization submenu takes the first Escape and the account menu the next.
export async function closeAccountMenu(
  page: Page,
  surface: AccountMenuSurface = 'sidebar',
): Promise<void> {
  const trigger = accountMenuTrigger(page, surface)
  await expect(async () => {
    if ((await trigger.getAttribute('aria-expanded')) === 'true') {
      await page.keyboard.press('Escape')
    }
    await expect(trigger).toHaveAttribute('aria-expanded', 'false', {
      timeout: 1_000,
    })
  }).toPass()
  await expect(page.getByRole('menu')).toHaveCount(0)
}

/** The sidebar link of an area (account settings, organization admin, admin console) that returns to the app. */
export function backToApp(page: Page): Locator {
  return page
    .getByRole('complementary', {
      name: copy('layoutKit', 'appShell.sidebarRegionLabel'),
      exact: true,
    })
    .getByRole('link', {
      name: copy('demo', 'admin.backToApp'),
      exact: true,
    })
}

/** Returns to the app's home: the sidebar's Home link in the app, its back link inside an area. */
export async function goHome(page: Page): Promise<void> {
  const sidebar = page.getByRole('complementary', {
    name: copy('layoutKit', 'appShell.sidebarRegionLabel'),
    exact: true,
  })
  const home = sidebar
    .getByRole('link', { name: copy('demo', 'nav.home'), exact: true })
    .or(backToApp(page))
  await home.click()
}

/** The notifications row of the open account menu, with or without its unread count. */
export function notificationsLink(page: Page): Locator {
  return accountMenu(page).getByRole('menuitem', {
    name: notificationsItemName(),
  })
}

/** The admin console row of the open account menu. */
export function adminEntry(page: Page): Locator {
  return accountMenu(page).getByRole('menuitem', {
    name: copy('demo', 'nav.admin'),
    exact: true,
  })
}

/** Opens the account menu, asserts the admin console row is offered, and closes the menu. */
export async function expectAdminEntryPresent(page: Page): Promise<void> {
  await openAccountMenu(page)
  await expect(adminEntry(page)).toBeVisible()
  await closeAccountMenu(page)
}

/** Opens the account menu, asserts the admin console row is not offered, and closes the menu. */
export async function expectAdminEntryAbsent(page: Page): Promise<void> {
  await openAccountMenu(page)
  await expect(adminEntry(page)).toHaveCount(0)
  await closeAccountMenu(page)
}

/** Opens notifications from the account menu and waits for its page heading. */
export async function openNotifications(page: Page): Promise<void> {
  await openAccountMenu(page)
  await notificationsLink(page).click()
  await expect(
    page.getByRole('heading', {
      level: 1,
      name: copy('notificationUi', 'inbox.title'),
      exact: true,
    }),
  ).toBeVisible()
  await expect(page.getByRole('menu')).toHaveCount(0)
}

/**
 * Opens notifications from the account menu and returns the pending ownership
 * transfer requests section the page shows above the inbox.
 */
export async function openPendingTransferRequests(
  page: Page,
): Promise<Locator> {
  await openNotifications(page)
  const section = page.getByRole('region', {
    name: copy('accountUi', 'transferRequests.sectionTitle'),
    exact: true,
  })
  await expect(section).toBeVisible()
  return section
}

/** Enters the admin area through the account menu and waits for the admin navigation. */
export async function enterAdmin(page: Page): Promise<void> {
  await openAccountMenu(page)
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
