// @journey journey-member-organization.md
// @covers REQ-notifications-001, REQ-notifications-003, REQ-notifications-004, REQ-notifications-010, REQ-notifications-028, REQ-notifications-029, REQ-notifications-030, REQ-notifications-051, REQ-notifications-058, REQ-tenancy-022, REQ-tenancy-036
import type { BrowserContext, Locator, Page } from '@playwright/test'

import { e2eMember, e2eTenantAdmin } from '../fixtures/config'
import { expect, test } from '../fixtures/demo'
import {
  closeAccountMenu,
  openAccountMenu,
  organizationRow,
} from '../helpers/account-menu'
import { createAccounts } from '../helpers/accounts'
import { copy, copyKey, copyPattern, type CopyLocale } from '../helpers/i18n'
import {
  homeHeading,
  openOrganizationPage,
} from '../helpers/organization-admin'
import { requestOwnerTransfer } from '../helpers/ownership-transfer'
import { expectClippedAnnouncement } from '../helpers/tenant-switch'

test.use({ seedMember: true })

const TYPE_KEY = 'demo.notice'

const TENANT_NAME = e2eMember.tenant

function escapeRegExp(text: string): string {
  return text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

async function switchToTenant(page: Page): Promise<void> {
  const menu = await openAccountMenu(page)
  const current = menu.getByRole('menuitem', { expanded: false }).first()
  await expect(current).toBeVisible()
  await current.click()
  const others = menu.getByRole('group', {
    name: copy('demo', 'userMenu.organizations'),
    exact: true,
  })
  await expect(others).toBeVisible()
  const row = others.getByRole('menuitem', { name: TENANT_NAME, exact: true })
  if ((await row.count()) === 0) {
    await closeAccountMenu(page)
    return
  }
  await row.click()
  await expectClippedAnnouncement(
    page,
    copy('tenancyUi', 'tenantSwitcher.switchedTo', { tenant: TENANT_NAME }),
  )
  // The pick closes the menu; wait for it to leave so the next open matches exactly one menu.
  await closeAccountMenu(page)
  await openAccountMenu(page)
  await expect(organizationRow(page, TENANT_NAME)).toBeVisible()
  await closeAccountMenu(page)
}

const NOTICE_LOCALE: CopyLocale = 'en-US'

const NOTICE_TITLE = copyKey(
  'demoNotice',
  'demo.notice.in_app.title',
  NOTICE_LOCALE,
)
const NOTICE_BODY = copyKey(
  'demoNotice',
  'demo.notice.in_app.body',
  NOTICE_LOCALE,
)

function accountTrigger(page: Page): Locator {
  return page.getByTestId('account-entry-trigger')
}

function countPhrase(): RegExp {
  const template = copy('notificationUi', 'bell.labelWithCount', {
    n: '\u0000',
  })
  return new RegExp(template.split('\u0000').map(escapeRegExp).join('(\\d+)'))
}

async function unreadCount(page: Page): Promise<number> {
  const label = await accountTrigger(page).getAttribute('aria-label')
  const match = label === null ? null : countPhrase().exec(label)
  return match?.[1] === undefined ? 0 : Number(match[1])
}

function inbox(page: Page): Locator {
  return page.getByRole('list', {
    name: copy('notificationUi', 'inbox.title'),
  })
}

function matrix(page: Page): Locator {
  return page.getByRole('table', {
    name: copy('notificationUi', 'preferences.title'),
  })
}

function preferenceRow(page: Page): Locator {
  return matrix(page)
    .getByRole('row')
    .filter({ hasText: TYPE_KEY })
}

function channelToggle(
  page: Page,
  channel: 'in_app' | 'email' | 'sms',
): Locator {
  return preferenceRow(page).getByRole('checkbox', {
    name: copy('notificationUi', 'preferences.channelToggleAria', {
      type: TYPE_KEY,
      channel: copy('notificationUi', `preferences.channel.${channel}`),
    }),
  })
}

function rowsWithMark(
  page: Page,
  key: 'inbox.unread' | 'inbox.read',
): Locator {
  return inbox(page)
    .getByRole('listitem')
    .filter({ has: page.getByText(copy('notificationUi', key), { exact: true }) })
}

async function afterNextNotice(page: Page): Promise<number> {
  const previous = await unreadCount(page)
  await expect
    .poll(() => unreadCount(page), {
      message: 'the worker never dispatched another notice',
    })
    .toBeGreaterThan(previous)
  return unreadCount(page)
}

test('member-organization: a member receives, reads and configures notifications', async ({
  demo,
}) => {
  const { page, accounts } = demo

  await test.step('the member signs in and the tenant area confirms the current organization', async () => {
    await accounts.signIn({
      identifier: e2eMember.username,
      password: e2eMember.password,
    })
    await expect(
      page.getByRole('heading', {
        level: 1,
        name: copy('demo', 'home.heading'),
        exact: true,
      }),
    ).toBeVisible()

    await switchToTenant(page)

    const menu = await openAccountMenu(page)
    const current = organizationRow(page, TENANT_NAME)
    await expect(current).toBeVisible()
    await expect(current).toBeEnabled()
    await current.click()
    const others = menu.getByRole('group', {
      name: copy('demo', 'userMenu.organizations'),
      exact: true,
    })
    await expect(others).toBeVisible()
    await expect(
      others.getByRole('menuitem', { name: TENANT_NAME, exact: true }),
    ).toHaveCount(0)
    await closeAccountMenu(page)
  })

  await test.step("the inbox's precondition: it already holds an unread notice", async () => {
    await expect
      .poll(() => unreadCount(page), {
        message: 'the member never received the first notice',
      })
      .toBeGreaterThanOrEqual(1)
  })

  await test.step('a notice arrives on another page and the bell counts it without a reload', async () => {
    await afterNextNotice(page)

    await openAccountMenu(page)
    await page
      .getByRole('menu')
      .getByRole('menuitem', {
        name: copyPattern('demo', 'userMenu.messagesWithCount', {
          n: '\\d+',
        }),
      })
      .click()
    const list = inbox(page)
    const newest = list.getByRole('listitem').first()
    await expect(newest).toBeVisible()
    await expect(newest.getByText(NOTICE_TITLE, { exact: true })).toBeVisible()
    await expect(newest.getByText(NOTICE_BODY, { exact: true })).toBeVisible()
    await expect(
      newest.getByText(copy('notificationUi', 'inbox.unread'), {
        exact: true,
      }),
    ).toBeVisible()
    await expect(accountTrigger(page)).toHaveAccessibleName(countPhrase())
  })

  await test.step('marking the message read clears its mark and decrements the bell', async () => {
    const list = inbox(page)
    await expect(rowsWithMark(page, 'inbox.read')).toHaveCount(0)
    const before = await unreadCount(page)
    const newest = list.getByRole('listitem').first()
    const markRead = newest.getByRole('button', {
      name: copy('notificationUi', 'inbox.markReadAria', {
        title: NOTICE_TITLE,
      }),
    })

    await markRead.click()

    const read = rowsWithMark(page, 'inbox.read')
    await expect(read).toHaveCount(1)
    await expect(
      read.getByRole('button', {
        name: copyPattern('notificationUi', 'inbox.markReadAria', {
          title: '[^"]*',
        }),
      }),
    ).toHaveCount(0)

    await expect
      .poll(
        async () =>
          (await unreadCount(page)) -
          (await rowsWithMark(page, 'inbox.unread').count()),
        {
          message: 'the bell and the inbox disagree on the unread total',
        },
      )
      .toBe(0)
    await expect
      .poll(() => unreadCount(page), {
        message: 'the bell did not fall after the message was marked read',
      })
      .toBeLessThan(before)
  })

  await test.step('marking everything read reports the count and empties the bell', async () => {
    const list = inbox(page)
    const rows = list.getByRole('listitem')
    const rowsBefore = await rows.count()
    const unreadBefore = await rowsWithMark(page, 'inbox.unread').count()
    const before = await unreadCount(page)

    await page
      .getByRole('button', {
        name: copy('notificationUi', 'inbox.markAllRead'),
        exact: true,
      })
      .click()

    const done = page.getByText(
      copyPattern('notificationUi', 'inbox.markAllReadDone', { n: '(\\d+)' }),
    )
    await expect(done).toBeVisible()
    const matched = copyPattern('notificationUi', 'inbox.markAllReadDone', {
      n: '(\\d+)',
    }).exec(((await done.textContent()) ?? '').trim())
    const marked = matched?.[1] === undefined ? Number.NaN : Number(matched[1])
    expect(marked).toBeGreaterThanOrEqual(before)
    expect(marked).toBeGreaterThanOrEqual(unreadBefore)

    await expect
      .poll(() => rowsWithMark(page, 'inbox.read').count(), {
        message: 'a row the mark-all click saw is still unread',
      })
      .toBeGreaterThanOrEqual(rowsBefore)

    await expect(accountTrigger(page)).not.toHaveAccessibleName(countPhrase())
  })

  await test.step('the preference matrix shows the type with its default channels', async () => {
    const table = matrix(page)
    await expect(table.getByRole('row').filter({ hasText: TYPE_KEY }))
      .toHaveCount(1)

    await expect(table.getByRole('columnheader')).toHaveText([
      copy('notificationUi', 'preferences.column.type'),
      copy('notificationUi', 'preferences.channel.in_app'),
      copy('notificationUi', 'preferences.channel.email'),
      copy('notificationUi', 'preferences.channel.sms'),
    ])

    await expect(channelToggle(page, 'in_app')).toBeChecked()
    await expect(channelToggle(page, 'email')).toBeChecked()
    await expect(channelToggle(page, 'sms')).not.toBeChecked()
  })

  await test.step('turning the email channel off confirms the change and leaves in-app alone', async () => {
    await afterNextNotice(page)
    await channelToggle(page, 'email').click()

    await expect(
      page.getByText(
        copy('notificationUi', 'preferences.saved', {
          type: TYPE_KEY,
          channel: copy('notificationUi', 'preferences.channel.email'),
          state: copy('notificationUi', 'preferences.state.disabled'),
        }),
        { exact: true },
      ),
    ).toBeVisible()

    await expect(channelToggle(page, 'email')).not.toBeChecked()
    await expect(channelToggle(page, 'in_app')).toBeChecked()
  })

  await test.step('a later notice still arrives in-app with the email channel off', async () => {
    const list = inbox(page)
    const rows = list.getByRole('listitem')
    const rowsBefore = await rows.count()
    const before = await unreadCount(page)

    await expect
      .poll(() => unreadCount(page), {
        message: 'no notice reached the bell after the email channel was turned off',
      })
      .toBeGreaterThan(before)

    await expect
      .poll(() => rows.count(), {
        message: 'the inbox did not gain the notice the bell reported',
      })
      .toBeGreaterThan(rowsBefore)

    const newest = rows.first()
    await expect(newest.getByText(NOTICE_TITLE, { exact: true })).toBeVisible()
    await expect(
      newest.getByText(copy('notificationUi', 'inbox.unread'), {
        exact: true,
      }),
    ).toBeVisible()

    await expect(channelToggle(page, 'email')).not.toBeChecked()
    await expect(channelToggle(page, 'in_app')).toBeChecked()
  })
})

test.describe('a message written while the connection is down', () => {
  test.use({ seedTenantAdmin: true, periodicNotice: false })

  test('member-organization: a message written while the connection is down shows once it is back', async ({
    demo,
    browser,
    interruptibleProxy,
  }) => {
    const { page, server, accounts } = demo
    let proxiedContext: BrowserContext | undefined
    let ownerContext: BrowserContext | undefined

    const streamAnswered = (target: Page) =>
      target.waitForResponse((response) => {
        if (response.request().method() !== 'GET') {
          return false
        }
        if (
          new URL(response.url()).pathname !==
          '/api/v1/notifications/stream'
        ) {
          return false
        }
        if (response.status() !== 200) {
          return false
        }
        return response.request().headers()['x-tenant'] === TENANT_NAME
      })

    try {
      proxiedContext = await browser.newContext({
        locale: 'en-US',
        timezoneId: 'UTC',
        viewport: page.viewportSize(),
        proxy: { server: interruptibleProxy.server },
      })
      const proxiedPage = await proxiedContext.newPage()
      ownerContext = await browser.newContext({
        locale: 'en-US',
        timezoneId: 'UTC',
        viewport: page.viewportSize(),
      })
      const ownerPage = await ownerContext.newPage()

      await test.step('the member signs in twice and the second page sits behind the proxy', async () => {
        const firstStream = streamAnswered(page)
        await accounts.signIn({
          identifier: e2eMember.username,
          password: e2eMember.password,
        })
        await expect(homeHeading(page)).toBeVisible()
        await switchToTenant(page)
        await firstStream

        const proxiedStream = streamAnswered(proxiedPage)
        const proxiedAccounts = createAccounts({ page: proxiedPage, server })
        await proxiedAccounts.signIn({
          identifier: e2eMember.username,
          password: e2eMember.password,
        })
        await expect(homeHeading(proxiedPage)).toBeVisible()
        await switchToTenant(proxiedPage)
        await proxiedStream

        const menu = await openAccountMenu(proxiedPage)
        await menu
          .getByRole('menuitem', {
            name: copy('demo', 'userMenu.messages'),
            exact: true,
          })
          .click()
        await expect(
          proxiedPage.getByRole('heading', {
            name: copy('notificationUi', 'inbox.title'),
            exact: true,
          }),
        ).toBeVisible()
        await expect(
          proxiedPage.getByText(copy('notificationUi', 'inbox.empty.title'), {
            exact: true,
          }),
        ).toBeVisible()
        await expect(inbox(proxiedPage).getByRole('listitem')).toHaveCount(0)
        await expect(accountTrigger(proxiedPage)).not.toHaveAccessibleName(
          countPhrase(),
        )
      })

      await test.step('the owner signs in and opens the profile page', async () => {
        const ownerAccounts = createAccounts({ page: ownerPage, server })
        await ownerAccounts.signIn({
          identifier: e2eTenantAdmin.username,
          password: e2eTenantAdmin.password,
        })
        await expect(homeHeading(ownerPage)).toBeVisible()
        await openOrganizationPage(ownerPage, 'profile')
      })

      await test.step('the connection is cut and the owner requests the transfer', async () => {
        interruptibleProxy.interrupt()
        await requestOwnerTransfer(
          ownerPage,
          TENANT_NAME,
          `${e2eMember.displayName} (${e2eMember.username})`,
        )
        await expect
          .poll(() => unreadCount(page), {
            message: 'the first page did not count the transfer request',
          })
          .toBe(1)
        await expect(accountTrigger(proxiedPage)).not.toHaveAccessibleName(
          countPhrase(),
        )
      })

      await test.step('the connection comes back and the notice shows without an action', async () => {
        interruptibleProxy.restore()
        const transferTitle = copyKey(
          'ownershipNotice',
          'tenant.owner.transfer_requested.in_app.title',
        )
        await expect
          .poll(() => unreadCount(proxiedPage), {
            message:
              'the second page did not count the transfer request after the stream reconnected',
          })
          .toBe(1)
        const notice = inbox(proxiedPage)
          .getByRole('listitem')
          .filter({ hasText: transferTitle })
        await expect(notice).toHaveCount(1)
        await expect(
          notice.getByText(transferTitle, { exact: true }),
        ).toBeVisible()
      })
    } finally {
      await proxiedContext?.close().catch(() => undefined)
      await ownerContext?.close().catch(() => undefined)
    }
  })
})
