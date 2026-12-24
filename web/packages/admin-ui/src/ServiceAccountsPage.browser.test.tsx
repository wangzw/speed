import { afterEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import { attachSession } from '@speed/auth-core'
import type { AuthSession } from '@speed/auth-core'
import { CONFIRM_ARM_LOCKOUT_MS } from '@speed/ui-kit'
import { page, userEvent } from 'vitest/browser'
import { ServiceAccountsPage } from './ServiceAccountsPage.js'
import type {
  AdminServiceAccount,
  AdminServiceSecret,
  AdminServiceSecretIssued,
} from './operations.js'
import type { AdminBackend } from '../test-utils/operations.js'
import {
  createAdminOperations,
  makeAdminBackend,
  serviceAccountFixture,
  serviceSecretFixture,
} from '../test-utils/operations.js'
import { renderWithProviders } from '../test-utils/render.js'
import {
  AUTHENTICATED_SNAPSHOT,
  createStepUpSession,
} from '../test-utils/session.js'
import {
  CONFIRM_AGAIN_LABEL,
  PANEL_CLOSE_LABEL,
  fill,
  stepUpRefusal,
} from '../test-utils/accounts-page.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const ACCOUNT = serviceAccountFixture({
  id: 'sa-1',
  tenant: 'system',
  display_name: 'Build agent',
})

function secretFixture() {
  return serviceSecretFixture({ issued_by_name: undefined, issued_by_username: undefined })
}

const STEP_UP_REFUSAL = stepUpRefusal()

afterEach(() => {
  attachSession(createStepUpSession(AUTHENTICATED_SNAPSHOT))
})

function deferred<T>(): {
  readonly promise: Promise<T>
  readonly resolve: (value: T) => void
  readonly reject: (reason: unknown) => void
} {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((settle, fail) => {
    resolve = settle
    reject = fail
  })
  return { promise, resolve, reject }
}

function nextFrame(): Promise<void> {
  return new Promise((resolve) => {
    requestAnimationFrame(() => resolve())
  })
}

function parkedFlow(): Promise<never> {
  return new Promise<never>(() => {})
}

function describeActiveElement(): string {
  const active = document.activeElement
  if (active === null) {
    return 'null'
  }
  const parts = [active.tagName.toLowerCase()]
  const label = active.getAttribute('aria-label')
  const text = (active.textContent ?? '').replace(/\s+/g, ' ').trim().slice(0, 80)
  if (label !== null) {
    parts.push(`aria-label="${label}"`)
  }
  if (text !== '') {
    parts.push(`text="${text}"`)
  }
  return parts.join(' ')
}

const WALK_CONTROL_SELECTOR =
  'a[href], button, input, select, textarea, [tabindex]'

async function walkFocusTrap(root: HTMLElement, keys: string): Promise<void> {
  const controls = [
    ...root.querySelectorAll<HTMLElement>(WALK_CONTROL_SELECTOR),
  ].filter(
    (control) =>
      control.tabIndex >= 0 &&
      !control.hasAttribute('disabled') &&
      control.getClientRects().length > 0,
  )
  expect(controls.length).toBeGreaterThan(0)
  expect(
    document.activeElement instanceof HTMLElement &&
      root.contains(document.activeElement),
    `focus should start inside the panel; document.activeElement is ${describeActiveElement()}`,
  ).toBe(true)
  for (let step = 0; step <= controls.length; step += 1) {
    await userEvent.keyboard(keys)
    const active = document.activeElement
    expect(
      active instanceof HTMLElement && root.contains(active),
      `step ${step} of the ${keys} walk left the panel; document.activeElement is ${describeActiveElement()}`,
    ).toBe(true)
  }
}

async function openPage(
  overrides: Partial<AdminBackend> = {},
  session?: AuthSession,
): Promise<void> {
  const operations = createAdminOperations(
    makeAdminBackend({
      listServiceAccounts: () =>
        Promise.resolve({ entries: [ACCOUNT], next_cursor: '' }),
      getServiceAccount: () => Promise.resolve(ACCOUNT),
      ...overrides,
    }),
  )
  renderWithProviders(<ServiceAccountsPage />, { operations, session })
  await screen.findByText(ACCOUNT.display_name)
}

async function openDetail(): Promise<HTMLElement> {
  await userEvent.click(
    screen.getByRole('button', {
      name: fill(zhCN.serviceAccounts.manageAria, {
        name: ACCOUNT.display_name,
      }),
    }),
  )
  const panel = await screen.findByRole('dialog', {
    name: ACCOUNT.display_name,
  })
  await within(panel).findByLabelText(zhCN.serviceAccounts.name.label)
  return panel
}

describe('ServiceAccountsPage focus in Chromium', () => {
  it('keeps the detail panel focus trap holding over a hidden page', async () => {
    await page.viewport(1280, 900)
    await openPage()
    const panel = await openDetail()
    expect(
      screen.getByRole('table', { hidden: true }).closest('[inert]'),
    ).not.toBeNull()
    await walkFocusTrap(panel, '{Tab}')
    await walkFocusTrap(panel, '{Shift>}{Tab}{/Shift}')
  })

  it('returns focus to the delete control after the confirmation closes', async () => {
    await page.viewport(1280, 900)
    await openPage()
    const panel = await openDetail()
    const remove = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.delete.button,
    })
    await userEvent.click(remove)
    const dialog = await screen.findByRole('dialog', {
      name: fill(zhCN.serviceAccounts.delete.confirmTitle, {
        name: ACCOUNT.display_name,
      }),
    })
    await userEvent.click(
      within(dialog).getByRole('button', { name: zhCN.common.cancel }),
    )
    await waitFor(() => {
      expect(
        remove,
        `focus after the confirmation closed; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
  })

  it('returns focus to the status toggle when the step-up challenge is cancelled', async () => {
    await page.viewport(1280, 900)
    const refused = deferred<AdminServiceAccount>()
    const session: AuthSession = {
      ...createStepUpSession(),
      startAuthenticatedFlow: () => parkedFlow(),
    }
    await openPage(
      { setServiceAccountStatus: () => refused.promise },
      session,
    )
    const panel = await openDetail()
    const toggle = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.status.submitActive,
    })
    await userEvent.click(toggle)
    await waitFor(() =>
      expect(within(toggle).getByRole('progressbar')).toBeInTheDocument(),
    )
    refused.reject(STEP_UP_REFUSAL)
    const challenge = await screen.findByRole('dialog', {
      name: zhCN.stepUp.title,
    })
    await waitFor(() =>
      expect(toggle).not.toHaveAttribute('aria-disabled', 'true'),
    )
    await userEvent.click(
      within(challenge).getByRole('button', { name: zhCN.common.cancel }),
    )
    await waitFor(() => {
      expect(
        toggle,
        `focus after the step-up challenge closed; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
  })

  it('keeps focus on the display-name save through its write', async () => {
    await page.viewport(1280, 900)
    const written = deferred<AdminServiceAccount>()
    await openPage({ patchServiceAccount: () => written.promise })
    const panel = await openDetail()
    const field = within(panel).getByLabelText(zhCN.serviceAccounts.name.label)
    await userEvent.clear(field)
    await userEvent.type(field, 'Renamed')
    const save = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.name.submit,
    })
    await userEvent.click(save)
    await waitFor(() =>
      expect(within(save).getByRole('progressbar')).toBeInTheDocument(),
    )
    await nextFrame()
    expect(
      save,
      `focus while the write is in flight; document.activeElement is ${describeActiveElement()}`,
    ).toHaveFocus()

    written.resolve({ ...ACCOUNT, display_name: 'Renamed' })
    await waitFor(() =>
      expect(within(save).queryByRole('progressbar')).not.toBeInTheDocument(),
    )
    await waitFor(() => {
      expect(
        save,
        `focus after the write settled; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
  })

  it('keeps focus on the status toggle through its write', async () => {
    await page.viewport(1280, 900)
    const written = deferred<AdminServiceAccount>()
    await openPage({ setServiceAccountStatus: () => written.promise })
    const panel = await openDetail()
    const toggle = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.status.submitActive,
    })
    await userEvent.click(toggle)
    await waitFor(() =>
      expect(within(toggle).getByRole('progressbar')).toBeInTheDocument(),
    )
    await nextFrame()
    expect(
      toggle,
      `focus while the write is in flight; document.activeElement is ${describeActiveElement()}`,
    ).toHaveFocus()

    written.resolve({ ...ACCOUNT, status: 'disabled' })
    await waitFor(() =>
      expect(within(toggle).queryByRole('progressbar')).not.toBeInTheDocument(),
    )
    await waitFor(() => {
      expect(
        toggle,
        `focus after the write settled; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
  })

  it('keeps focus on the delete button through its write after confirming twice', async () => {
    await page.viewport(1280, 900)
    const written = deferred<void>()
    await openPage({ deleteServiceAccount: () => written.promise })
    const panel = await openDetail()
    const remove = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.delete.button,
    })
    await userEvent.click(remove)
    const dialog = await screen.findByRole('dialog', {
      name: fill(zhCN.serviceAccounts.delete.confirmTitle, {
        name: ACCOUNT.display_name,
      }),
    })
    await userEvent.click(
      within(dialog).getByRole('button', {
        name: zhCN.serviceAccounts.delete.confirmLabel,
      }),
    )
    await waitFor(() =>
      expect(
        within(dialog).getByRole('button', { name: CONFIRM_AGAIN_LABEL }),
      ).toBeInTheDocument(),
    )
    await new Promise((resolve) =>
      setTimeout(resolve, CONFIRM_ARM_LOCKOUT_MS + 300),
    )
    await userEvent.click(
      within(dialog).getByRole('button', { name: CONFIRM_AGAIN_LABEL }),
    )
    await waitFor(() =>
      expect(within(remove).getByRole('progressbar')).toBeInTheDocument(),
    )
    await nextFrame()
    expect(
      remove,
      `focus while the delete runs; document.activeElement is ${describeActiveElement()}`,
    ).toHaveFocus()

    written.resolve()
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: ACCOUNT.display_name }),
      ).toBeNull(),
    )
    await waitFor(() => {
      expect(
        screen.getByRole('group', { name: zhCN.serviceAccounts.listRegion }),
        `focus after the deleted row left; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
  })

  it('returns focus to New after each discarded create panel cycle', async () => {
    await page.viewport(1280, 900)
    await openPage()
    const create = screen.getByRole('button', {
      name: zhCN.serviceAccounts.createButton,
    })
    for (let cycle = 0; cycle < 2; cycle += 1) {
      await userEvent.click(create)
      const panel = await screen.findByRole('dialog', {
        name: zhCN.serviceAccounts.create.title,
      })
      await userEvent.type(
        within(panel).getByLabelText(
          zhCN.serviceAccounts.create.displayNameLabel,
        ),
        'Draft',
      )
      await userEvent.click(
        within(panel).getByRole('button', { name: PANEL_CLOSE_LABEL }),
      )
      const discard = await screen.findByRole('dialog', {
        name: zhCN.serviceAccounts.create.discardTitle,
      })
      await userEvent.click(
        within(discard).getByRole('button', {
          name: zhCN.serviceAccounts.create.discardConfirm,
        }),
      )
      await waitFor(() =>
        expect(
          screen.queryByRole('dialog', {
            name: zhCN.serviceAccounts.create.title,
          }),
        ).toBeNull(),
      )
      await waitFor(() => {
        expect(
          create,
          `focus after create cycle ${cycle}; document.activeElement is ${describeActiveElement()}`,
        ).toHaveFocus()
      })
    }
  })

  it('keeps focus on the enable control after a service account disable settles', async () => {
    await page.viewport(1280, 900)
    const written = deferred<AdminServiceAccount>()
    let current = ACCOUNT
    await openPage({
      setServiceAccountStatus: async (input) => {
        current = { ...ACCOUNT, status: input.status }
        await written.promise
        return current
      },
      getServiceAccount: () => Promise.resolve(current),
    })
    const panel = await openDetail()
    const toggle = within(panel).getByRole('button', {
      name: zhCN.serviceAccounts.status.submitActive,
    })
    await userEvent.click(toggle)
    await waitFor(() =>
      expect(within(toggle).getByRole('progressbar')).toBeInTheDocument(),
    )
    written.resolve({ ...ACCOUNT, status: 'disabled' })
    const enable = await within(panel).findByRole('button', {
      name: zhCN.serviceAccounts.status.submitDisabled,
    })
    await waitFor(() => expect(enable).toHaveFocus())
  })

})
