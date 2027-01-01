// The touch floor is a @media (pointer: coarse) rule a headless fine pointer never
// activates; hasCoarsePointerTouchTarget reads the emitted rule instead.
import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useTheme } from '@mui/material/styles'
import { page } from 'vitest/browser'
import { hasCoarsePointerTouchTarget } from '@speed/test-utils/emitted-css'
import { OrganizationSecurityPage } from './OrganizationSecurityPage.js'
import {
  OrganizationAdminOperationsProvider,
  type AdminTenantSetting,
  type AdminTenantSettings,
} from './organization-operations.js'
import { renderWithProviders } from '../test-utils/render.js'
import {
  createAdminOperations,
  makeAdminBackend,
} from '../test-utils/operations.js'
import { bindAdminRequest } from '../test-utils/request-rig.js'
import enUS from './locales/en-US.json' with { type: 'json' }

const FLOOR_WIDTHS = [600, 900, 1200] as const
const VIEWPORT_HEIGHT = 900
const TENANT = 'acme'

const ACTIVE_FACTOR = {
  id: 'factor-1',
  kind: 'totp',
  label: 'Authenticator app',
  status: 'active',
  created_at: '2026-01-01T00:00:00Z',
}

function bindActiveFactors(): void {
  bindAdminRequest((call) => {
    if (call.method === 'GET' && call.path === '/api/v1/auth/factors') {
      return { factors: [ACTIVE_FACTOR] }
    }
    throw new Error(`unexpected ${call.method} ${call.path}`)
  })
}

const MFA: AdminTenantSetting = {
  key: 'tenant.admission.require-mfa',
  title: enUS.organization.security.mfa.title,
  description: enUS.organization.security.mfa.description,
  type: 'bool',
  control: 'switch',
  danger: 'critical',
  effect: 'immediate',
  tenant_access: 'read-write',
  effective_value: 'false',
  platform_value: 'false',
  tenant_value: 'false',
  locked_by_platform: false,
  has_row: false,
  source: 'default',
}

const SSO: AdminTenantSetting = {
  key: 'tenant.admission.require-sso',
  title: enUS.organization.security.sso.title,
  description: enUS.organization.security.sso.description,
  type: 'bool',
  control: 'switch',
  danger: 'critical',
  effect: 'immediate',
  tenant_access: 'read-write',
  effective_value: 'false',
  platform_value: 'false',
  tenant_value: 'false',
  locked_by_platform: false,
  has_row: false,
  source: 'default',
}

function envelope(
  settings: readonly AdminTenantSetting[],
  writable = true,
): AdminTenantSettings {
  return {
    settings: [...settings],
    writable,
    read_only_reason: writable ? '' : 'protected',
  }
}

function renderPage({
  settings = envelope([MFA, SSO]),
  defaultMode,
}: {
  readonly settings?: AdminTenantSettings
  readonly defaultMode?: 'light' | 'dark' | 'system'
} = {}): void {
  bindActiveFactors()
  const operations = createAdminOperations(
    makeAdminBackend({
      listTenantSettings: () => Promise.resolve(settings),
    }),
  )
  renderWithProviders(
    <>
      <ModeProbe />
      <SpacingProbe />
      <OrganizationAdminOperationsProvider operations={operations}>
        <OrganizationSecurityPage tenant={TENANT} />
      </OrganizationAdminOperationsProvider>
    </>,
    { operations, language: 'en-US', defaultMode },
  )
}

function ModeProbe() {
  const theme = useTheme()
  return (
    <div
      data-testid="mode-probe"
      data-mode={theme.palette.mode}
      style={{ backgroundColor: theme.palette.background.default }}
    />
  )
}

function SpacingProbe() {
  const theme = useTheme()
  return (
    <div
      data-testid="spacing-probe"
      data-two-steps={theme.spacing(2)}
    />
  )
}

async function ready(): Promise<HTMLElement> {
  await screen.findByRole('heading', {
    level: 2,
    name: enUS.organization.security.section.title,
  })
  await document.fonts.ready
  return screen.getByRole('region', {
    name: enUS.organization.security.section.title,
  })
}

function expectInsideBox(block: HTMLElement): void {
  expect(
    document.documentElement.scrollWidth,
    'the page overflows the viewport horizontally',
  ).toBeLessThanOrEqual(document.documentElement.clientWidth + 1)
  expect(
    block.scrollWidth,
    'the policy section overflows its own width',
  ).toBeLessThanOrEqual(block.clientWidth + 1)
}

describe('OrganizationSecurityPage horizontal overflow in Chromium', () => {
  for (const width of FLOOR_WIDTHS) {
    it(`keeps the policy rows inside a ${width}px viewport`, async () => {
      await page.viewport(width, VIEWPORT_HEIGHT)
      renderPage()
      const section = await ready()
      expectInsideBox(section)
    })
  }

  it('keeps the read-only notice inside a 600px viewport', async () => {
    await page.viewport(600, VIEWPORT_HEIGHT)
    renderPage({ settings: envelope([MFA, SSO], false) })
    const section = await ready()
    expect(
      await screen.findByText(
        enUS.organization.security.readOnly.protected.title,
        { exact: true },
      ),
    ).toBeVisible()
    expect(screen.queryAllByRole('switch')).toHaveLength(0)
    expectInsideBox(section)
  })
})

describe('OrganizationSecurityPage touch targets in Chromium', () => {
  it('carries the coarse-pointer floor on the switch', async () => {
    await page.viewport(900, VIEWPORT_HEIGHT)
    renderPage()
    await ready()

    const switchInputs = screen.getAllByRole('switch')
    expect(switchInputs).toHaveLength(2)

    for (const switchInput of switchInputs) {
      const switchRoot = switchInput.closest('.MuiSwitch-root')
      expect(switchRoot, 'the switch renders its MuiSwitch root').not.toBeNull()

      const control = switchRoot as Element
      expect(
        hasCoarsePointerTouchTarget(control),
        'the control lacks the theme 44px coarse-pointer floor',
      ).toBe(true)
      const box = control.getBoundingClientRect()
      expect(box.width).toBeGreaterThan(0)
      expect(box.height).toBeGreaterThan(0)
    }
  })
})

describe('OrganizationSecurityPage focus in Chromium', () => {
  it('keeps focus on the switch through an in-flight write', async () => {
    await page.viewport(1200, VIEWPORT_HEIGHT)
    let settle: () => void = () => undefined
    let writes = 0
    bindActiveFactors()
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenantSettings: () =>
          Promise.resolve(envelope([{ ...MFA, danger: '' }])),
        writeTenantSetting: () => {
          writes += 1
          return new Promise<void>((resolve) => {
            settle = resolve
          })
        },
      }),
    )
    renderWithProviders(
      <OrganizationAdminOperationsProvider operations={operations}>
        <OrganizationSecurityPage tenant={TENANT} />
      </OrganizationAdminOperationsProvider>,
      { operations, language: 'en-US' },
    )
    await screen.findByRole('heading', {
      level: 2,
      name: enUS.organization.security.section.title,
    })

    const mfaSwitch = screen.getByRole('switch', {
      name: enUS.organization.security.switchAria.replace(
        '{{title}}',
        MFA.title,
      ),
    })
    const user = userEvent.setup()
    await user.click(mfaSwitch)

    expect(mfaSwitch).toHaveAttribute('aria-busy', 'true')
    expect(mfaSwitch).toHaveAttribute('aria-disabled', 'true')
    expect(document.activeElement).toBe(mfaSwitch)

    await user.click(mfaSwitch)
    expect(writes).toBe(1)
    expect(mfaSwitch).toBeChecked()
    expect(screen.queryByRole('dialog')).toBeNull()

    settle()
    await waitFor(() => expect(mfaSwitch).not.toHaveAttribute('aria-busy'))
    expect(document.activeElement).toBe(mfaSwitch)
  })
})

describe('OrganizationSecurityPage dark theme in Chromium', () => {
  it('renders the policies on the dark theme surface', async () => {
    await page.viewport(1200, VIEWPORT_HEIGHT)
    renderPage({ defaultMode: 'dark' })
    const section = await ready()

    const probe = screen.getByTestId('mode-probe')
    await waitFor(() => expect(probe.dataset.mode).toBe('dark'))
    expect(
      getComputedStyle(document.body).backgroundColor,
      'the dark theme background is not painted onto the document',
    ).toBe(getComputedStyle(probe).backgroundColor)
    expectInsideBox(section)
  })
})

describe('OrganizationSecurityPage policy row layout in Chromium', () => {
  it('puts the switch just after the state tag on the title line at 1512×982', async () => {
    await page.viewport(1512, 982)
    renderPage()
    await ready()

    const mfaSwitch = screen.getByRole('switch', {
      name: enUS.organization.security.switchAria.replace(
        '{{title}}',
        MFA.title,
      ),
    })
    const heading = screen.getByRole('heading', {
      level: 3,
      name: MFA.title,
    })
    const chip = within(heading.parentElement as HTMLElement).getByText(
      enUS.organization.security.status.disabled,
    )
    const twoSteps = Number.parseFloat(
      screen.getByTestId('spacing-probe').dataset.twoSteps ?? '0',
    )
    expect(twoSteps).toBeGreaterThan(0)

    const switchControl = mfaSwitch.closest('.MuiSwitch-root')
    expect(switchControl).not.toBeNull()
    const switchBox = (switchControl as Element).getBoundingClientRect()
    const chipBox = chip.getBoundingClientRect()
    const headingBox = heading.getBoundingClientRect()
    expect(switchBox.left - chipBox.right).toBeGreaterThanOrEqual(0)
    expect(switchBox.left - chipBox.right).toBeLessThanOrEqual(twoSteps)
    const switchMid = (switchBox.top + switchBox.bottom) / 2
    const headingMid = (headingBox.top + headingBox.bottom) / 2
    expect(Math.abs(switchMid - headingMid)).toBeLessThanOrEqual(1)
  })

  it('wraps the switch below the title and above the description at 390×844', async () => {
    await page.viewport(390, 844)
    renderPage()
    const section = await ready()
    expectInsideBox(section)

    const mfaSwitch = screen.getByRole('switch', {
      name: enUS.organization.security.switchAria.replace(
        '{{title}}',
        MFA.title,
      ),
    })
    const switchControl = mfaSwitch.closest('.MuiSwitch-root')
    expect(switchControl).not.toBeNull()
    const heading = screen.getByRole('heading', {
      level: 3,
      name: MFA.title,
    })
    const description = screen.getByText(MFA.description)
    const switchBox = (switchControl as Element).getBoundingClientRect()
    const headingBox = heading.getBoundingClientRect()
    const descriptionBox = description.getBoundingClientRect()
    expect(switchBox.top).toBeGreaterThanOrEqual(headingBox.bottom)
    expect(switchBox.bottom).toBeLessThanOrEqual(descriptionBox.top)
    expect(switchBox.right).toBeLessThanOrEqual(
      section.getBoundingClientRect().right + 1,
    )
  })

  it('adds no row padding above the first row or below the last row', async () => {
    await page.viewport(1512, 982)
    renderPage()
    const section = await ready()

    const unit =
      Number.parseFloat(
        screen.getByTestId('spacing-probe').dataset.twoSteps ?? '0',
      ) / 2
    expect(unit).toBeGreaterThan(0)
    const contentPadding = 3 * unit
    const slack = 8

    const description = screen.getByText(
      enUS.organization.security.section.description,
    )
    const firstHeading = screen.getByRole('heading', {
      level: 3,
      name: MFA.title,
    })
    expect(
      firstHeading.getBoundingClientRect().top -
        description.getBoundingClientRect().bottom,
    ).toBeLessThanOrEqual(contentPadding + slack)

    const lastHeading = screen.getByRole('heading', {
      level: 3,
      name: SSO.title,
    })
    const lastRow = lastHeading.parentElement?.parentElement
    expect(lastRow).not.toBeNull()
    const lastContent = Array.from((lastRow as HTMLElement).children)
      .reverse()
      .find((child) => child.getBoundingClientRect().height > 0)
    expect(lastContent).toBeDefined()
    expect(
      section.getBoundingClientRect().bottom -
        (lastContent as Element).getBoundingClientRect().bottom,
    ).toBeLessThanOrEqual(contentPadding + slack)
  })
})
