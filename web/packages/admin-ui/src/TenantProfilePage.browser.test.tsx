// A browser is the only tier that resolves the actual layout, the coarse-pointer
// touch floor and both theme surfaces.
import { describe, expect, it } from 'vitest'
import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import Box from '@mui/material/Box'
import { useTheme } from '@mui/material/styles'
import { page } from 'vitest/browser'
import { attachSession } from '@speed/auth-core'
import { hasCoarsePointerTouchTarget } from '@speed/test-utils/emitted-css'
import { TenantProfilePage } from './TenantProfilePage.js'
import { OrganizationAdminOperationsProvider } from './organization-operations.js'
import type { AdminTenantTransfer } from './organization-operations.js'
import { renderWithProviders } from '../test-utils/render.js'
import { expectSubmitAtContentEdge } from '../test-utils/form-actions.js'
import {
  createAdminOperations,
  makeAdminBackend,
  profileFixture,
  type AdminBackend,
} from '../test-utils/operations.js'
import {
  ANONYMOUS_SNAPSHOT,
  AUTHENTICATED_SNAPSHOT,
  createStepUpSession,
} from '../test-utils/session.js'
import enUS from './locales/en-US.json' with { type: 'json' }

const FLOOR_WIDTHS = [600, 900, 1200] as const
const VIEWPORT_HEIGHT = 900
const TENANT = 'acme'

function renderPage({
  defaultMode,
  owner = false,
  backend = {},
}: {
  readonly defaultMode?: 'light' | 'dark' | 'system'
  readonly owner?: boolean
  readonly backend?: Partial<AdminBackend>
} = {}): void {
  attachSession(
    createStepUpSession(
      owner
        ? {
            ...AUTHENTICATED_SNAPSHOT,
            principal: {
              ...AUTHENTICATED_SNAPSHOT.principal!,
              account_id: 'acc-1',
            },
          }
        : ANONYMOUS_SNAPSHOT,
    ),
  )
  const operations = createAdminOperations(
    makeAdminBackend({
      getTenantProfile: () =>
        Promise.resolve(
          profileFixture({
            name: 'acme-inc',
            display_name: 'Acme Incorporated',
            description: 'A canned organization the fixture answers with.',
            contact_email: 'ops@acme.example',
            website: 'https://acme.example',
          }),
        ),
      ...backend,
    }),
  )
  renderWithProviders(
    <>
      <ModeProbe />
      <SpacingProbe />
      <OrganizationAdminOperationsProvider operations={operations}>
        <TenantProfilePage tenant={TENANT} />
      </OrganizationAdminOperationsProvider>
    </>,
    { operations, language: 'en-US', defaultMode },
  )
}

function SpacingProbe() {
  const theme = useTheme()
  return (
    <Box
      data-testid="spacing-probe"
      sx={{ height: theme.spacing(3), position: 'absolute', visibility: 'hidden' }}
    />
  )
}

function ModeProbe() {
  const theme = useTheme()
  return (
    <Box
      data-testid="mode-probe"
      data-mode={theme.palette.mode}
      sx={{ backgroundColor: theme.palette.background.default }}
    />
  )
}

async function ready(): Promise<HTMLElement> {
  await screen.findByRole('heading', {
    level: 1,
    name: enUS.organization.nav.profile,
  })
  await screen.findByRole('heading', {
    level: 2,
    name: enUS.tenantProfile.form.title,
  })
  await document.fonts.ready
  return screen.getByRole('region', {
    name: enUS.tenantProfile.form.title,
  })
}

function expectInsideBox(block: HTMLElement): void {
  expect(
    document.documentElement.scrollWidth,
    'the page overflows the viewport horizontally',
  ).toBeLessThanOrEqual(document.documentElement.clientWidth + 1)
  expect(
    block.scrollWidth,
    'the profile section overflows its own width',
  ).toBeLessThanOrEqual(block.clientWidth + 1)
}

describe('TenantProfilePage horizontal overflow in Chromium', () => {
  for (const width of FLOOR_WIDTHS) {
    it(`keeps the profile card inside a ${width}px viewport`, async () => {
      await page.viewport(width, VIEWPORT_HEIGHT)
      renderPage()
      const section = await ready()
      expectInsideBox(section)
    })
  }
})

describe('TenantProfilePage touch targets in Chromium', () => {
  it('carries the coarse-pointer floor on the save control', async () => {
    await page.viewport(900, VIEWPORT_HEIGHT)
    renderPage()
    await ready()

    const save = screen.getByRole('button', {
      name: enUS.tenantProfile.form.save,
    })
    expect(
      hasCoarsePointerTouchTarget(save),
      'the control lacks the theme 44px coarse-pointer floor',
    ).toBe(true)
    const box = save.getBoundingClientRect()
    expect(box.width).toBeGreaterThan(0)
    expect(box.height).toBeGreaterThan(0)
  })
})

describe('TenantProfilePage card spacing in Chromium', () => {
  for (const width of [390, 1512]) {
    it(`separates the three cards by the theme spacing at ${width}px`, async () => {
      await page.viewport(width, VIEWPORT_HEIGHT)
      renderPage({ owner: true })
      await ready()
      const cards = [
        enUS.tenantProfile.identity.title,
        enUS.tenantProfile.form.title,
        enUS.tenantProfile.ownership.title,
      ].map((name) => screen.getByRole('region', { name }))
      const step = parseFloat(
        getComputedStyle(screen.getByTestId('spacing-probe')).height,
      )
      expect(step).toBeGreaterThan(0)
      for (let i = 0; i < cards.length - 1; i += 1) {
        const gap =
          cards[i + 1]!.getBoundingClientRect().top -
          cards[i]!.getBoundingClientRect().bottom
        expect(Math.abs(gap - step)).toBeLessThanOrEqual(0.5)
      }
    })
  }
})

describe('TenantProfilePage save placement in Chromium', () => {
  for (const width of [390, 1512]) {
    it(`ends the save control on the form's right edge at ${width}px`, async () => {
      await page.viewport(width, VIEWPORT_HEIGHT)
      renderPage()
      const section = await ready()
      const form = within(section)
        .getByRole('button', { name: enUS.tenantProfile.form.save })
        .closest('form')
      expect(form).not.toBeNull()
      expectSubmitAtContentEdge(form!)
    })
  }
})

describe('TenantProfilePage themes in Chromium', () => {
  for (const mode of ['light', 'dark'] as const) {
    it(`renders the profile on the ${mode} theme surface`, async () => {
      await page.viewport(1200, VIEWPORT_HEIGHT)
      renderPage({ defaultMode: mode })
      const section = await ready()

      const probe = screen.getByTestId('mode-probe')
      await waitFor(() => expect(probe.dataset.mode).toBe(mode))
      expect(
        getComputedStyle(document.body).backgroundColor,
        `the ${mode} theme background is not painted onto the document`,
      ).toBe(getComputedStyle(probe).backgroundColor)
      expectInsideBox(section)
    })
  }
})

describe('TenantProfilePage ownership controls in Chromium', () => {
  for (const width of FLOOR_WIDTHS) {
    it(`keeps the ownership section inside a ${width}px viewport`, async () => {
      await page.viewport(width, VIEWPORT_HEIGHT)
      renderPage({ owner: true })
      await ready()
      const section = screen.getByRole('region', {
        name: enUS.tenantProfile.ownership.title,
      })
      expect(section).toBeVisible()
      expectInsideBox(section)
    })
  }

  it('carries the coarse-pointer floor on the transfer and delete controls', async () => {
    await page.viewport(900, VIEWPORT_HEIGHT)
    renderPage({ owner: true })
    await ready()

    for (const control of [
      screen.getByRole('button', {
        name: enUS.tenantProfile.ownership.transfer.button,
      }),
      screen.getByRole('button', {
        name: enUS.tenantProfile.ownership.delete.button,
      }),
    ]) {
      expect(
        hasCoarsePointerTouchTarget(control),
        'the control lacks the theme 44px coarse-pointer floor',
      ).toBe(true)
      const box = control.getBoundingClientRect()
      expect(box.width).toBeGreaterThan(0)
      expect(box.height).toBeGreaterThan(0)
    }
  })

  for (const mode of ['light', 'dark'] as const) {
    it(`renders the ownership controls on the ${mode} theme surface`, async () => {
      await page.viewport(1200, VIEWPORT_HEIGHT)
      renderPage({ owner: true, defaultMode: mode })
      await ready()

      const probe = screen.getByTestId('mode-probe')
      await waitFor(() => expect(probe.dataset.mode).toBe(mode))
      expect(
        getComputedStyle(document.body).backgroundColor,
        `the ${mode} theme background is not painted onto the document`,
      ).toBe(getComputedStyle(probe).backgroundColor)
      const section = screen.getByRole('region', {
        name: enUS.tenantProfile.ownership.title,
      })
      expectInsideBox(section)
    })
  }
})

describe('TenantProfilePage pending transfer line in Chromium', () => {
  const PENDING: AdminTenantTransfer = {
    id: 'transfer-1',
    target_display_name: 'Bob Stone',
    target_username: 'bob',
    requested_at: '2026-10-20T08:30:00Z',
    expires_at: '2026-10-27T08:30:00Z',
    status: 'pending',
  }

  for (const width of [390, 1512]) {
    it(`draws the pending request as a borderless line on the controls' edge at ${width}px`, async () => {
      await page.viewport(width, VIEWPORT_HEIGHT)
      renderPage({
        owner: true,
        backend: {
          getPendingOrganizationOwner: () => Promise.resolve(PENDING),
        },
      })
      await ready()

      const label = await screen.findByText(
        enUS.tenantProfile.ownership.pending.title,
      )
      const line = label.parentElement!.closest<HTMLElement>(
        '[role="group"], section',
      )!
      const style = getComputedStyle(line)
      for (const borderWidth of [
        style.borderTopWidth,
        style.borderRightWidth,
        style.borderBottomWidth,
        style.borderLeftWidth,
      ]) {
        expect(borderWidth, 'the pending line draws a border').toBe('0px')
      }
      const transfer = screen.getByRole('button', {
        name: enUS.tenantProfile.ownership.transfer.button,
      })
      const controlsLeft = transfer.getBoundingClientRect().left
      expect(
        Math.abs(line.getBoundingClientRect().left - controlsLeft),
        'the pending line starts off the controls\' left edge',
      ).toBeLessThanOrEqual(0.5)
      expect(
        Math.abs(label.getBoundingClientRect().left - controlsLeft),
        'the pending line\'s label starts off the controls\' left edge',
      ).toBeLessThanOrEqual(0.5)
      expect(line).toHaveAttribute('role', 'group')
      expect(line).toHaveAccessibleName(
        enUS.tenantProfile.ownership.pending.title,
      )
      expect(
        within(line).getByRole('button', {
          name: enUS.tenantProfile.ownership.pending.cancel,
        }),
      ).toBeInTheDocument()
      expectInsideBox(
        screen.getByRole('region', { name: enUS.tenantProfile.ownership.title }),
      )
    })
  }
})

describe('TenantProfilePage ownership focus in Chromium', () => {
  it('lands focus on the ownership heading when a cancelled request withdraws its panel', async () => {
    await page.viewport(1200, VIEWPORT_HEIGHT)
    let pending: AdminTenantTransfer | null = {
      id: 'transfer-1',
      target_display_name: 'Bob Stone',
      target_username: 'bob',
      requested_at: '2026-10-20T08:30:00Z',
      expires_at: '2026-10-27T08:30:00Z',
      status: 'pending',
    }
    renderPage({
      owner: true,
      backend: {
        getPendingOrganizationOwner: () => Promise.resolve(pending),
        cancelOrganizationOwner: () => {
          pending = null
          return Promise.resolve()
        },
      },
    })
    await ready()
    const user = userEvent.setup()

    await user.click(
      await screen.findByRole('button', {
        name: enUS.tenantProfile.ownership.pending.cancel,
      }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: enUS.tenantProfile.ownership.pending.cancelTitle,
    })
    await user.click(
      within(dialog).getByRole('button', {
        name: enUS.tenantProfile.ownership.pending.cancelConfirm,
      }),
    )

    await waitFor(() =>
      expect(
        screen.queryByRole('group', {
          name: enUS.tenantProfile.ownership.pending.title,
        }),
      ).toBeNull(),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    const heading = await screen.findByRole('heading', {
      name: enUS.tenantProfile.ownership.title,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(document.activeElement).toBe(heading)
  })

  it('lands focus on the ownership heading when a deletion withdraws the controls', async () => {
    await page.viewport(1200, VIEWPORT_HEIGHT)
    renderPage({
      owner: true,
      backend: { deleteOrganization: () => Promise.resolve() },
    })
    await ready()
    const user = userEvent.setup()

    await user.click(
      screen.getByRole('button', {
        name: enUS.tenantProfile.ownership.delete.button,
      }),
    )
    const title = enUS.organizationDelete.title.replace(
      '{{name}}',
      'Acme Incorporated',
    )
    const dialog = await screen.findByRole('dialog', { name: title })
    await user.type(
      within(dialog).getByLabelText(enUS.organizationDelete.nameLabel),
      'acme-inc',
    )
    await user.click(
      within(dialog).getByRole('button', {
        name: enUS.organizationDelete.confirmLabel,
      }),
    )

    const message = enUS.tenantProfile.ownership.delete.saved.replace(
      '{{name}}',
      'Acme Incorporated',
    )
    expect(await screen.findByText(message)).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    const heading = await screen.findByRole('heading', {
      name: enUS.tenantProfile.ownership.title,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(document.activeElement).toBe(heading)
  })
})
