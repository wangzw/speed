import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { alpha } from '@mui/material/styles'
import axe from 'axe-core'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { page } from 'vitest/browser'
import type { RequestOptions, RequestFn } from '@speed/api-client'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { attachSession } from '@speed/auth-core'
import { AUTH_UI_NAMESPACE, authUiResources } from '@speed/auth-ui'
import {
  createQueryClient,
  createSpeedI18n,
  SpeedAppProviders,
} from '@speed/product-shell/bootstrap'
import type { SpeedAppServices } from '@speed/product-shell/bootstrap'
import { layoutKitResources } from '@speed/layout-kit'
import type { AppShellNavItem } from '@speed/layout-kit'
import { RouteProvider } from '@speed/route-kit'
import { themePresets } from '@speed/theme-presets'
import { createAppTheme } from '@speed/ui-kit'
import { AppServicesProvider } from './app-services.js'
import { AccountEntry, setCurrentTenant, setTenantNames } from './chrome.js'
import type {
  AccountMenuDestination,
  AccountMenuOrganizations,
} from './chrome.js'
import { DEMO_NAMESPACE, demoResources } from './resources.js'
import { clearSelfTenants } from './tenant-self.js'
import { createHarnessClient, renderDemoApp } from './test-utils/render.js'
import {
  authenticatedSnapshot,
  createTestSession,
} from './test-utils/session.js'

const EXPECTED = {
  menuLeftInset: 9,
  avatarInset: 16,
  iconGlyphSize: 24,
  rowBottomGap: 12,
  dividerRowGap: 12,
} as const

const TOLERANCE = 1

const DARK_RULE_ALPHA = 0.16

const MIN_DARK_RULE_CONTRAST = 1.5

const COLOR_MODES = ['light', 'dark'] as const

beforeEach(() => {
  window.history.replaceState({}, '', '/')
})

function normalizedColor(value: string): string {
  const probe = document.createElement('div')
  probe.style.color = value
  document.body.appendChild(probe)
  const color = getComputedStyle(probe).color
  probe.remove()
  return color
}

function normalizedBackground(value: string): string {
  const probe = document.createElement('div')
  probe.style.backgroundColor = value
  document.body.appendChild(probe)
  const color = getComputedStyle(probe).backgroundColor
  probe.remove()
  return color
}

function normalizedBoxShadow(value: string): string {
  const probe = document.createElement('div')
  probe.style.boxShadow = value
  document.body.appendChild(probe)
  const shadow = getComputedStyle(probe).boxShadow
  probe.remove()
  return shadow
}

function alphaOf(color: string): number {
  const match = /rgba?\(([^)]+)\)/.exec(color)
  if (match === null) {
    return 1
  }
  const parts = (match[1] ?? '').split(',').map((part) => Number(part.trim()))
  return parts.length === 4 ? (parts[3] ?? 1) : 1
}

interface Rgba {
  readonly r: number
  readonly g: number
  readonly b: number
  readonly a: number
}

function parseColor(value: string): Rgba {
  const match = /rgba?\(([^)]+)\)/.exec(value)
  if (match === null) {
    throw new Error(`unparsed colour: ${value}`)
  }
  const parts = (match[1] ?? '').split(/[,\s/]+/).filter(Boolean).map(Number)
  const [r = 0, g = 0, b = 0, a = 1] = parts
  return { r, g, b, a }
}

function compositeOver(foreground: Rgba, background: Rgba): Rgba {
  const mix = (fg: number, bg: number) =>
    fg * foreground.a + bg * (1 - foreground.a)
  return {
    r: mix(foreground.r, background.r),
    g: mix(foreground.g, background.g),
    b: mix(foreground.b, background.b),
    a: 1,
  }
}

function linearChannel(channel: number): number {
  const value = channel / 255
  return value <= 0.03928 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4
}

function relativeLuminance(color: Rgba): number {
  return (
    0.2126 * linearChannel(color.r) +
    0.7152 * linearChannel(color.g) +
    0.0722 * linearChannel(color.b)
  )
}

function contrastRatio(first: Rgba, second: Rgba): number {
  const [lighter, darker] = [
    relativeLuminance(first),
    relativeLuminance(second),
  ].sort((left, right) => right - left) as [number, number]
  return (lighter + 0.05) / (darker + 0.05)
}

function paperBehind(element: Element, pageFill: string): Rgba {
  const layers: string[] = []
  let node: Element | null = element
  while (node !== null) {
    const background = getComputedStyle(node).backgroundColor
    if (alphaOf(background) > 0) {
      layers.push(background)
      if (alphaOf(background) >= 1) {
        break
      }
    }
    node = node.parentElement
  }
  let paper = parseColor(pageFill)
  for (const layer of layers.reverse()) {
    paper = compositeOver(parseColor(layer), paper)
  }
  return paper
}

function px(value: number): number {
  return Math.round(value * 100) / 100
}

function checkClose(
  issues: string[],
  label: string,
  actual: number,
  expected: number,
): void {
  if (Math.abs(actual - expected) > TOLERANCE) {
    issues.push(
      `${label}: expected ${expected}px ±${TOLERANCE}px, measured ${px(actual)}px`,
    )
  }
}

function menuItemLabelLeft(item: HTMLElement): number | undefined {
  for (const node of Array.from(item.childNodes)) {
    if (
      node.nodeType === Node.TEXT_NODE &&
      (node.textContent ?? '').trim() !== ''
    ) {
      const range = document.createRange()
      range.selectNodeContents(node)
      return range.getBoundingClientRect().left
    }
  }
  for (const child of Array.from(item.children).slice(1)) {
    if (child.getAttribute('aria-hidden') === 'true') {
      continue
    }
    if ((child.textContent ?? '').trim() === '') {
      continue
    }
    return child.getBoundingClientRect().left
  }
  return undefined
}

async function openSettledAccountMenu(
  trigger: HTMLElement,
): Promise<HTMLElement> {
  await userEvent.setup().click(trigger)
  const menu = await screen.findByRole('menu')
  const paper = menu.parentElement as HTMLElement
  await waitFor(() => {
    const transform = getComputedStyle(paper).transform
    const settled =
      transform === 'none' ||
      /^matrix\(1, 0, 0, 1, 0, 0\)$/.test(transform)
    if (!settled) {
      throw new Error(`menu still transforming: ${transform}`)
    }
  })
  return menu
}

function checkDivider(
  issues: string[],
  divider: Element,
  label: string,
  dividerColor: string,
  pageFill: string,
  minimumContrast?: number,
): void {
  const style = getComputedStyle(divider)
  if (style.borderBottomStyle !== 'solid') {
    issues.push(`${label}: border-bottom-style is ${style.borderBottomStyle}`)
  }
  if (style.borderBottomWidth !== '1px') {
    issues.push(`${label}: border-bottom-width is ${style.borderBottomWidth}`)
  }
  if (style.borderBottomColor !== dividerColor) {
    issues.push(
      `${label}: border-bottom-color is ${style.borderBottomColor}, theme divider is ${dividerColor}`,
    )
  }
  if (minimumContrast !== undefined) {
    const paper = paperBehind(divider, pageFill)
    const drawn = compositeOver(parseColor(style.borderBottomColor), paper)
    const ratio = contrastRatio(drawn, paper)
    if (ratio < minimumContrast) {
      issues.push(
        `${label}: contrast over paper is ${px(ratio)}:1, expected at least ${minimumContrast}:1`,
      )
    }
  }
}

describe('the account menu across theme presets', () => {
  for (const preset of themePresets) {
    for (const mode of COLOR_MODES) {
      it(`places its dividers and geometry under ${preset.id} / ${mode}`, async () => {
        await page.viewport(1280, 900)
        const label = `${preset.id} / ${mode}`
        const theme = createAppTheme(preset.tokens, undefined, mode).theme
        const dividerColor = normalizedColor(
          mode === 'dark' && preset.tokens.color?.dividerDark === undefined
            ? alpha(theme.palette.text.primary, DARK_RULE_ALPHA)
            : theme.palette.divider,
        )
        const minimumContrast =
          mode === 'dark' ? MIN_DARK_RULE_CONTRAST : undefined
        const pageFill = normalizedBackground(theme.palette.background.default)
        const paperBorderColor = normalizedColor(theme.palette.divider)
        const issues: string[] = []

        renderDemoApp({
          session: createTestSession(authenticatedSnapshot()),
          theme: {
            presets: themePresets,
            defaultPreset: preset.id,
            defaultMode: mode,
            projectTokens: {},
          },
        })

        const trigger = await screen.findByTestId('account-entry-trigger')
        const column = trigger.closest('.MuiDrawer-paper') as HTMLElement | null
        if (column === null) {
          throw new Error(`${label}: the account entry is not in the drawer`)
        }
        const entry = screen.getByTestId('account-entry')
        const rowDivider = entry.firstElementChild as HTMLElement
        const avatar = trigger.querySelector('.MuiAvatar-root') as HTMLElement

        const columnRect = column.getBoundingClientRect()
        const columnContentLeft =
          columnRect.left +
          Number.parseFloat(getComputedStyle(column).borderLeftWidth || '0')
        const triggerRect = trigger.getBoundingClientRect()
        const rowDividerRect = rowDivider.getBoundingClientRect()
        const avatarRect = avatar.getBoundingClientRect()

        checkDivider(
          issues,
          rowDivider,
          `${label}: row divider`,
          dividerColor,
          pageFill,
          minimumContrast,
        )

        checkClose(
          issues,
          `${label}: avatar inset`,
          avatarRect.left - columnContentLeft,
          EXPECTED.avatarInset,
        )
        checkClose(
          issues,
          `${label}: row bottom gap`,
          columnRect.bottom - triggerRect.bottom,
          EXPECTED.rowBottomGap,
        )
        checkClose(
          issues,
          `${label}: divider-to-row gap`,
          triggerRect.top - rowDividerRect.bottom,
          EXPECTED.dividerRowGap,
        )

        const navigation = screen.getByRole('navigation')
        const navLink = navigation.querySelector('a')
        const navIconCell = navLink?.querySelector('.MuiListItemIcon-root')
        const navLabel = navLink?.querySelector('.MuiListItemText-root')
        const navIconCellRect =
          navIconCell instanceof HTMLElement
            ? navIconCell.getBoundingClientRect()
            : undefined
        const navLabelLeft =
          navLabel instanceof HTMLElement
            ? navLabel.getBoundingClientRect().left
            : undefined
        if (navIconCellRect === undefined || navLabelLeft === undefined) {
          issues.push(
            `${label}: the navigation entry has no icon cell or label`,
          )
        }
        if (navIconCell instanceof HTMLElement) {
          const navGlyph = navIconCell.querySelector('svg')
          if (navGlyph !== null) {
            checkClose(
              issues,
              `${label}: navigation glyph`,
              navGlyph.getBoundingClientRect().width,
              EXPECTED.iconGlyphSize,
            )
          }
        }

        const menu = await openSettledAccountMenu(trigger)
        const paper = menu.parentElement as HTMLElement

        const paperRect = paper.getBoundingClientRect()
        const paperStyle = getComputedStyle(paper)

        const menuLeftInset = paperRect.left - columnRect.left
        if (Math.abs(menuLeftInset - EXPECTED.menuLeftInset) > TOLERANCE) {
          issues.push(
            `${label}: menu left edge: expected ${EXPECTED.menuLeftInset}px ±${TOLERANCE}px, measured ${px(menuLeftInset)}px (computed margin-left ${paperStyle.marginLeft})`,
          )
        }
        const themeMinWidth = Number.parseFloat(theme.spacing(30))
        const inlineWidth = paper.style.width
        const inlineMinWidth = paper.style.minWidth
        paper.style.width = 'max-content'
        paper.style.minWidth = '0px'
        const contentWidth = paper.getBoundingClientRect().width
        paper.style.width = inlineWidth
        paper.style.minWidth = inlineMinWidth
        checkClose(
          issues,
          `${label}: menu width`,
          paperRect.width,
          Math.max(themeMinWidth, contentWidth),
        )

        if (navIconCellRect !== undefined && navLabelLeft !== undefined) {
          const items = within(menu).getAllByRole('menuitem')
          const menuGlyphRect = items
            .map((item) => item.firstElementChild?.querySelector('svg'))
            .find((svg) => svg != null)
            ?.getBoundingClientRect()
          const menuGlyphCentre =
            menuGlyphRect === undefined
              ? undefined
              : menuGlyphRect.left + menuGlyphRect.width / 2
          for (const item of items) {
            const text = item.textContent ?? ''
            const iconBox = item.firstElementChild
            // The organization row paints an initial tile, sized by the spacing unit, where the other rows have a 24px glyph.
            const glyph: Element | null | undefined =
              iconBox?.querySelector('svg') ?? iconBox?.querySelector('[data-initial]')
            if (!(iconBox instanceof HTMLElement) || glyph == null) {
              issues.push(
                `${label}: menu entry has no icon box or glyph (${text})`,
              )
              continue
            }
            const iconBoxRect = iconBox.getBoundingClientRect()
            checkClose(
              issues,
              `${label}: item icon cell left (${text})`,
              iconBoxRect.left,
              navIconCellRect.left,
            )
            checkClose(
              issues,
              `${label}: item icon cell width (${text})`,
              iconBoxRect.width,
              navIconCellRect.width,
            )
            if (glyph.matches('svg')) {
              checkClose(
                issues,
                `${label}: item glyph (${text})`,
                glyph.getBoundingClientRect().width,
                EXPECTED.iconGlyphSize,
              )
            } else if (menuGlyphCentre !== undefined) {
              // The tile scales with the spacing unit, so it shares the glyphs' column centre, not their left edge.
              const tileRect = glyph.getBoundingClientRect()
              checkClose(
                issues,
                `${label}: item initial tile centre (${text})`,
                tileRect.left + tileRect.width / 2,
                menuGlyphCentre,
              )
            }
            const labelLeft = menuItemLabelLeft(item)
            if (labelLeft === undefined) {
              issues.push(`${label}: menu entry has no label (${text})`)
              continue
            }
            checkClose(
              issues,
              `${label}: item label left (${text})`,
              labelLeft,
              navLabelLeft,
            )
          }
        }

        const dividers = within(paper).queryAllByRole('separator')
        if (dividers.length === 0) {
          issues.push(`${label}: the menu has no dividers between its sections`)
        }

        if (paperStyle.borderTopStyle !== 'solid') {
          issues.push(
            `${label}: menu border style is ${paperStyle.borderTopStyle}`,
          )
        }
        if (paperStyle.borderTopWidth !== '1px') {
          issues.push(
            `${label}: menu border width is ${paperStyle.borderTopWidth}`,
          )
        }
        if (paperStyle.borderTopColor !== paperBorderColor) {
          issues.push(
            `${label}: menu border colour is ${paperStyle.borderTopColor}, theme divider is ${paperBorderColor}`,
          )
        }
        const themeShadow = normalizedBoxShadow(theme.shadows[12])
        if (paperStyle.boxShadow !== themeShadow) {
          issues.push(
            `${label}: menu box-shadow is ${paperStyle.boxShadow}, theme.shadows[12] is ${themeShadow}`,
          )
        }

        const overlayFill = normalizedBackground(theme.surface.overlay.fill)
        if (paperStyle.backgroundColor !== overlayFill) {
          issues.push(
            `${label}: menu background is ${paperStyle.backgroundColor}, theme overlay fill is ${overlayFill}`,
          )
        }
        if (preset.id === 'glass') {
          const plainPaper = normalizedBackground(theme.palette.background.paper)
          if (alphaOf(paperStyle.backgroundColor) >= 1) {
            issues.push(
              `${label}: glass menu background is opaque (${paperStyle.backgroundColor})`,
            )
          }
          if (paperStyle.backgroundColor === plainPaper) {
            issues.push(
              `${label}: glass menu background collapsed to the plain paper colour (${plainPaper})`,
            )
          }
          if (paperStyle.backdropFilter === 'none') {
            issues.push(`${label}: glass menu has no backdrop filter`)
          }
        }

        expect(issues, `${label}: account menu contract`).toEqual([])
      })
    }
  }
})

const textI18n = createSpeedI18n({
  supportedLanguages: ['zh-CN', 'en-US'],
  defaultLanguage: 'en-US',
  storage: null,
  urlParameterName: null,
  navigatorLanguages: [],
  namespaces: [
    { namespace: AUTH_UI_NAMESPACE, resources: authUiResources },
    { namespace: DEMO_NAMESPACE, resources: demoResources },
  ],
})
const tAuth = textI18n.getFixedT('en-US', AUTH_UI_NAMESPACE)
const tDemo = textI18n.getFixedT('en-US', DEMO_NAMESPACE)

const layoutEn = layoutKitResources['en-US'] as {
  readonly appShell: { readonly openNav: string }
}

function activeGrant() {
  return {
    id: 'imp-1',
    target: 'account-1',
    tenant: 'acme',
    starts_at: new Date(Date.now() - 60_000).toISOString(),
    ends_at: new Date(Date.now() + 3_600_000).toISOString(),
  }
}

describe('the impersonation end item across theme presets', () => {
  for (const preset of themePresets) {
    for (const mode of COLOR_MODES) {
      it(`aligns its label with the sign-out item and keeps the dividers between sections under ${preset.id} / ${mode}`, async () => {
        await page.viewport(1280, 900)
        const label = `${preset.id} / ${mode}`
        const grant = activeGrant()
        const request = <T,>(
          path: string,
          options?: RequestOptions,
        ): Promise<T> => {
          if (
            path === '/api/v1/auth/impersonation' &&
            (options?.method ?? 'GET') === 'GET'
          ) {
            return Promise.resolve({ grant } as T)
          }
          return Promise.reject(new Error(`unscripted request: ${path}`))
        }
        bindRequestFn(request as RequestFn)

        renderDemoApp({
          session: createTestSession(
            authenticatedSnapshot({ impersonating: true }),
          ),
          theme: {
            presets: themePresets,
            defaultPreset: preset.id,
            defaultMode: mode,
            projectTokens: {},
          },
        })

        await waitFor(() => {
          expect(
            screen.getByRole('region', {
              name: tAuth('impersonation.regionLabel'),
            }),
          ).toHaveTextContent(grant.tenant)
        })

        const trigger = await screen.findByTestId('account-entry-trigger')
        const menu = await openSettledAccountMenu(trigger)
        const endItem = within(menu).getByRole('menuitem', {
          name: tAuth('impersonation.end'),
        })
        const signOut = within(menu).getByRole('menuitem', {
          name: tDemo('userMenu.signOut'),
        })
        expectDividers(menu, 3)
        const endLeft = menuItemLabelLeft(endItem)
        const signOutLeft = menuItemLabelLeft(signOut)
        if (endLeft === undefined || signOutLeft === undefined) {
          throw new Error(`${label}: missing the end or sign-out label`)
        }
        expect(
          Math.abs(endLeft - signOutLeft),
          `${label}: end label left ${px(endLeft)}px, sign-out item label left ${px(signOutLeft)}px`,
        ).toBeLessThanOrEqual(TOLERANCE)
      })
    }
  }
})

function expectDividers(menu: HTMLElement, count: number): HTMLElement[] {
  const dividers = Array.from(menu.children).filter(
    (child): child is HTMLElement =>
      child.tagName === 'HR' || child.getAttribute('role') === 'separator',
  )
  expect(dividers).toHaveLength(count)
  expect(menu.firstElementChild?.tagName).not.toBe('HR')
  expect(menu.lastElementChild?.tagName).not.toBe('HR')
  dividers.forEach((divider) => {
    expect(divider.previousElementSibling?.tagName).not.toBe('HR')
    expect(divider.nextElementSibling?.tagName).not.toBe('HR')
  })
  return dividers
}

describe("the account trigger's Label in Name", () => {
  it('keeps the visible initials and name inside its accessible name', async () => {
    await page.viewport(1280, 900)
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    const trigger = await screen.findByTestId('account-entry-trigger')
    await document.fonts.ready

    const result = await axe.run(trigger, {
      runOnly: { type: 'rule', values: ['label-content-name-mismatch'] },
    })
    const findings = [...result.violations, ...result.incomplete].flatMap(
      (rule) => rule.nodes.map((node) => `${rule.id}: ${node.html}`),
    )
    expect(findings).toEqual([])
    expect(
      result.passes.reduce((total, rule) => total + rule.nodes.length, 0),
    ).toBeGreaterThan(0)
  })
})

function renderAccountEntry(options: {
  readonly displayName?: string
  readonly notifications?: boolean
  readonly destination?: AccountMenuDestination
  readonly organizationItems?: readonly AppShellNavItem[]
  readonly organizations?: AccountMenuOrganizations
} = {}): void {
  const i18n = textI18n
  const queryClient = createQueryClient()
  const snapshot = authenticatedSnapshot()
  const session = createTestSession(
    options.displayName === undefined || snapshot.state !== 'authenticated'
      ? snapshot
      : {
          ...snapshot,
          principal: snapshot.principal && {
            ...snapshot.principal,
            display_name: options.displayName,
          },
        },
  )
  attachSession(session)
  const services: SpeedAppServices = {
    session,
    api: createHarnessClient(),
    queryClient,
  }
  render(
    <SpeedAppProviders
      i18n={i18n}
      queryClient={queryClient}
      theme={{
        presets: themePresets,
        defaultPreset: 'classic',
        defaultMode: 'light',
        projectTokens: {},
      }}
    >
      <AppServicesProvider services={services}>
        <RouteProvider table={[]} fallback={() => null}>
          <AccountEntry
            notifications={options.notifications}
            destination={options.destination}
            organizationItems={options.organizationItems}
            organizations={options.organizations}
          />
        </RouteProvider>
      </AppServicesProvider>
    </SpeedAppProviders>,
  )
}

const ORGANIZATION_ITEMS: readonly AppShellNavItem[] = [
  {
    id: '/organization/admin/invitations',
    label: 'Invitations',
    href: '/organization/admin/invitations',
  },
]

const SOLE_ORGANIZATION: AccountMenuOrganizations = {
  tenants: [{ id: 'acme', name: 'Acme Inc.', displayName: 'Acme Inc.' }],
  tenantName: 'acme',
  onSelect: () => undefined,
}

const ORGANIZATIONS: AccountMenuOrganizations = {
  tenants: [
    { id: 'acme', name: 'Acme Inc.', displayName: 'Acme Inc.' },
    { id: 'globex', name: 'Globex', displayName: 'Globex' },
  ],
  tenantName: 'acme',
  onSelect: () => undefined,
  createHref: '/organizations/new',
}

describe('the account menu section rhythm', () => {
  it('separates account settings from sign out with one divider when nothing else applies', async () => {
    await page.viewport(1280, 900)
    renderAccountEntry()

    const trigger = await screen.findByTestId('account-entry-trigger')
    const menu = await openSettledAccountMenu(trigger)

    expectDividers(menu, 1)
    expect(
      within(menu)
        .getAllByRole('menuitem')
        .map((item) => item.textContent),
    ).toEqual([tDemo('nav.account'), tDemo('userMenu.signOut')])
  })

  it('spaces every divider with the organization row, messages, the entries and sign out all present', async () => {
    await page.viewport(1280, 900)
    const preset =
      themePresets.find((candidate) => candidate.id === 'classic') ??
      themePresets[0]
    if (preset === undefined) {
      throw new Error('the theme shelf is empty')
    }
    const theme = createAppTheme(preset.tokens, undefined, 'light').theme
    const rhythm = Number.parseFloat(theme.spacing(1))
    expect(rhythm).toBeGreaterThan(0)

    renderAccountEntry({
      notifications: true,
      organizations: SOLE_ORGANIZATION,
      organizationItems: ORGANIZATION_ITEMS,
      destination: {
        id: 'admin',
        label: tDemo('nav.admin'),
        target: '/admin',
      },
    })

    const trigger = await screen.findByTestId('account-entry-trigger')
    const menu = await openSettledAccountMenu(trigger)

    const dividers = expectDividers(menu, 3)
    dividers.forEach((divider, index) => {
      const style = getComputedStyle(divider)
      expect(style.marginTop, `divider ${index + 1} margin-top`).toBe(
        `${rhythm}px`,
      )
      expect(style.marginBottom, `divider ${index + 1} margin-bottom`).toBe(
        `${rhythm}px`,
      )
    })

    const lastDivider = dividers[dividers.length - 1]
    if (lastDivider === undefined) {
      throw new Error('the menu has no last divider')
    }
    const beforeLast = lastDivider.previousElementSibling as HTMLElement
    const signOut = lastDivider.nextElementSibling as HTMLElement
    expect(beforeLast.getAttribute('role')).toBe('menuitem')
    expect(signOut.textContent).toBe(tDemo('userMenu.signOut'))

    const dividerRect = lastDivider.getBoundingClientRect()
    const destinationToDivider =
      dividerRect.top - beforeLast.getBoundingClientRect().bottom
    const dividerToSignOut =
      signOut.getBoundingClientRect().top - dividerRect.bottom
    expect(
      Math.abs(destinationToDivider - rhythm),
      `destination to last divider gap: expected ${rhythm}px, measured ${px(destinationToDivider)}px`,
    ).toBeLessThanOrEqual(TOLERANCE)
    expect(
      Math.abs(dividerToSignOut - rhythm),
      `last divider to sign-out gap: expected ${rhythm}px, measured ${px(dividerToSignOut)}px`,
    ).toBeLessThanOrEqual(TOLERANCE)
  })
})

function visibleLabel(item: Element): string {
  const clone = item.cloneNode(true) as Element
  clone.querySelectorAll('[aria-hidden="true"]').forEach((node) => node.remove())
  return (clone.textContent ?? '').trim()
}

async function axeFindings(root: Element): Promise<string[]> {
  const result = await axe.run(root, {
    runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] },
    rules: { region: { enabled: false } },
  })
  return result.violations.flatMap((rule) =>
    rule.nodes.map((node) => `${rule.id}: ${node.html}`),
  )
}

function insideViewport(element: Element): void {
  const rect = element.getBoundingClientRect()
  expect(rect.left).toBeGreaterThanOrEqual(0)
  expect(rect.top).toBeGreaterThanOrEqual(0)
  expect(rect.right).toBeLessThanOrEqual(window.innerWidth + TOLERANCE)
  expect(rect.bottom).toBeLessThanOrEqual(window.innerHeight + TOLERANCE)
}

const VIEWPORTS = [
  { name: 'laptop', width: 1512, height: 982 },
  { name: 'mobile', width: 390, height: 844 },
] as const

describe('the organization row and its submenu', () => {
  it('opens the submenu beside the menu paper inside the laptop viewport, free of accessibility violations', async () => {
    await page.viewport(1512, 982)
    renderAccountEntry({
      organizations: ORGANIZATIONS,
      organizationItems: ORGANIZATION_ITEMS,
    })
    const trigger = await screen.findByTestId('account-entry-trigger')
    const menu = await openSettledAccountMenu(trigger)
    const mainPaper = menu.parentElement as HTMLElement
    insideViewport(mainPaper)
    expect(await axeFindings(mainPaper)).toEqual([])

    const row = within(menu).getByRole('menuitem', { name: 'Acme Inc.' })
    row.focus()
    await userEvent.setup().keyboard('{ArrowRight}')
    const submenu = await screen.findByRole('menu', {
      name: tDemo('userMenu.organizations'),
    })
    const paper = submenu.parentElement as HTMLElement
    await waitFor(() => expect(getComputedStyle(paper).opacity).toBe('1'))
    insideViewport(paper)
    expect(await axeFindings(paper)).toEqual([])
    expect(
      within(submenu)
        .getAllByRole('menuitem')
        .map(visibleLabel),
    ).toEqual(['Globex', tDemo('organization.create')])
    expect(paper.getBoundingClientRect().left).toBeGreaterThanOrEqual(
      mainPaper.getBoundingClientRect().right - TOLERANCE,
    )
  })

  it('expands the organization list in place inside the menu paper in the mobile viewport, covering no row, free of accessibility violations', async () => {
    await page.viewport(390, 844)
    renderAccountEntry({
      notifications: true,
      organizations: ORGANIZATIONS,
      organizationItems: ORGANIZATION_ITEMS,
    })
    const trigger = await screen.findByTestId('account-entry-trigger')
    const menu = await openSettledAccountMenu(trigger)
    const mainPaper = menu.parentElement as HTMLElement
    const row = within(menu).getByRole('menuitem', { name: 'Acme Inc.' })
    const messages = within(menu)
      .getByText(tDemo('userMenu.messages'))
      .closest('[role="menuitem"]') as HTMLElement

    await userEvent.setup().click(row)
    const list = await screen.findByRole('menu', {
      name: tDemo('userMenu.organizations'),
    })
    const listPaper = list.closest('.MuiPaper-root') as HTMLElement
    await waitFor(() => expect(getComputedStyle(listPaper).opacity).toBe('1'))
    expect(
      within(list)
        .getAllByRole('menuitem')
        .map(visibleLabel),
    ).toEqual(['Globex', tDemo('organization.create')])
    const outer = mainPaper.getBoundingClientRect()
    const inner = list.getBoundingClientRect()
    expect(inner.left).toBeGreaterThanOrEqual(outer.left - TOLERANCE)
    expect(inner.right).toBeLessThanOrEqual(outer.right + TOLERANCE)
    expect(inner.top).toBeGreaterThanOrEqual(outer.top - TOLERANCE)
    expect(inner.bottom).toBeLessThanOrEqual(outer.bottom + TOLERANCE)
    insideViewport(mainPaper)
    for (const item of [row, messages]) {
      const rect = item.getBoundingClientRect()
      const y = (rect.top + rect.bottom) / 2
      for (const x of [rect.left + 2, (rect.left + rect.right) / 2, rect.right - 2]) {
        expect(
          item.contains(document.elementFromPoint(x, y)),
          `${visibleLabel(item)} is covered at x=${px(x)}`,
        ).toBe(true)
      }
    }
    expect(await axeFindings(mainPaper)).toEqual([])
  })

  it('moves focus into the in-place list and keeps the arrows inside it, then hands focus back to the row on Escape or a second click, in the mobile viewport', async () => {
    await page.viewport(390, 844)
    renderAccountEntry({
      organizations: {
        ...ORGANIZATIONS,
        tenants: [
          ...ORGANIZATIONS.tenants,
          { id: 'zeta', name: 'Zeta', displayName: 'Zeta' },
        ],
      },
    })
    const trigger = await screen.findByTestId('account-entry-trigger')
    const menu = await openSettledAccountMenu(trigger)
    const user = userEvent.setup()
    const row = within(menu).getByRole('menuitem', { name: 'Acme Inc.' })
    const organizationList = (): HTMLElement | null =>
      screen.queryByRole('menu', { name: tDemo('userMenu.organizations') })
    row.focus()

    await user.keyboard('{Enter}')
    const list = await screen.findByRole('menu', {
      name: tDemo('userMenu.organizations'),
    })
    expect(menu.contains(list), 'the list opens inside the account menu').toBe(
      true,
    )
    expect(row).toHaveAttribute('aria-expanded', 'true')
    expect(row).toHaveAttribute('aria-controls', list.id)
    const items = within(list).getAllByRole('menuitem')
    await waitFor(() => expect(items[0]).toHaveFocus())
    await user.keyboard('{ArrowUp}')
    expect(items[items.length - 1]).toHaveFocus()
    await user.keyboard('{ArrowDown}{ArrowDown}')
    expect(items[1]).toHaveFocus()

    await user.keyboard('{Escape}')
    await waitFor(() => expect(row).toHaveFocus())
    expect(organizationList()).toBeNull()
    expect(row).toHaveAttribute('aria-expanded', 'false')
    expect(row).not.toHaveAttribute('aria-controls')
    expect(screen.getByRole('menu')).toBe(menu)

    await user.click(row)
    const reopened = await screen.findByRole('menu', {
      name: tDemo('userMenu.organizations'),
    })
    await waitFor(() =>
      expect(within(reopened).getAllByRole('menuitem')[0]).toHaveFocus(),
    )
    await user.click(row)
    await waitFor(() => expect(organizationList()).toBeNull())
    expect(row).toHaveFocus()
    expect(screen.getByRole('menu')).toBe(menu)
  })

  it('collapses the in-place list with ArrowLeft and hands focus back to the row in the mobile viewport', async () => {
    await page.viewport(390, 844)
    renderAccountEntry({ organizations: ORGANIZATIONS })
    const trigger = await screen.findByTestId('account-entry-trigger')
    const menu = await openSettledAccountMenu(trigger)
    const user = userEvent.setup()
    const row = within(menu).getByRole('menuitem', { name: 'Acme Inc.' })
    row.focus()

    await user.keyboard('{ArrowRight}')
    const list = await screen.findByRole('menu', {
      name: tDemo('userMenu.organizations'),
    })
    await waitFor(() =>
      expect(within(list).getAllByRole('menuitem')[0]).toHaveFocus(),
    )
    await user.keyboard('{ArrowLeft}')

    await waitFor(() => expect(row).toHaveFocus())
    expect(
      screen.queryByRole('menu', { name: tDemo('userMenu.organizations') }),
    ).toBeNull()
    expect(row).toHaveAttribute('aria-expanded', 'false')
    expect(screen.getByRole('menu')).toBe(menu)
  })

  it('draws the focus ring of a menu item inside the menu paper, which clips whatever falls outside it', async () => {
    await page.viewport(1512, 982)
    renderAccountEntry({
      organizations: ORGANIZATIONS,
      organizationItems: ORGANIZATION_ITEMS,
    })
    const trigger = await screen.findByTestId('account-entry-trigger')
    const menu = await openSettledAccountMenu(trigger)
    const user = userEvent.setup()

    async function expectRingInside(list: HTMLElement): Promise<void> {
      const paper = list.parentElement as HTMLElement
      within(list).getAllByRole('menuitem')[0]?.focus()
      await user.keyboard('{ArrowDown}{ArrowUp}')
      const focused = document.activeElement as HTMLElement
      expect(focused.matches(':focus-visible')).toBe(true)
      const style = getComputedStyle(focused)
      expect(style.outlineStyle).not.toBe('none')
      const reach = Math.max(
        Number.parseFloat(style.outlineOffset) +
          Number.parseFloat(style.outlineWidth),
        0,
      )
      const row = focused.getBoundingClientRect()
      const clip = paper.getBoundingClientRect()
      const border = Number.parseFloat(getComputedStyle(paper).borderLeftWidth)
      expect(row.left - reach).toBeGreaterThanOrEqual(clip.left + border - TOLERANCE)
      expect(row.right + reach).toBeLessThanOrEqual(clip.right - border + TOLERANCE)
    }

    await expectRingInside(menu)
    within(menu).getByRole('menuitem', { name: 'Acme Inc.' }).focus()
    await user.keyboard('{ArrowRight}')
    const submenu = await screen.findByRole('menu', {
      name: tDemo('userMenu.organizations'),
    })
    await waitFor(() =>
      expect(submenu.contains(document.activeElement)).toBe(true),
    )
    await expectRingInside(submenu)
  })

  it('returns focus to the trigger and lifts the background inert after two Escapes', async () => {
    await page.viewport(1512, 982)
    renderAccountEntry({ organizations: ORGANIZATIONS })
    const trigger = await screen.findByTestId('account-entry-trigger')
    const menu = await openSettledAccountMenu(trigger)
    const user = userEvent.setup()
    within(menu).getByRole('menuitem', { name: 'Acme Inc.' }).focus()
    await user.keyboard('{ArrowRight}')
    await screen.findByRole('menu', { name: tDemo('userMenu.organizations') })

    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(
        screen.queryByRole('menu', { name: tDemo('userMenu.organizations') }),
      ).toBeNull(),
    )
    await user.keyboard('{Escape}')

    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
    await waitFor(() => expect(trigger).toHaveFocus())
    expect(document.querySelector('[inert]')).toBeNull()
  })

  it('leaves the parent menu focus and selection alone when a letter is typed in the submenu', async () => {
    await page.viewport(1512, 982)
    renderAccountEntry({
      organizations: {
        ...ORGANIZATIONS,
        tenants: [
          ...ORGANIZATIONS.tenants,
          { id: 'zeta', name: 'Zeta', displayName: 'Zeta' },
        ],
      },
      organizationItems: ORGANIZATION_ITEMS,
    })
    const trigger = await screen.findByTestId('account-entry-trigger')
    const menu = await openSettledAccountMenu(trigger)
    const user = userEvent.setup()
    const row = within(menu).getByRole('menuitem', { name: 'Acme Inc.' })
    row.focus()
    await user.keyboard('{ArrowRight}')
    const submenu = await screen.findByRole('menu', {
      name: tDemo('userMenu.organizations'),
    })
    await waitFor(() =>
      expect(submenu.contains(document.activeElement)).toBe(true),
    )

    // The background is inert, so a focus move there is lost: watch the calls instead.
    const parentFocus = Array.from(
      menu.querySelectorAll<HTMLElement>('[role="menuitem"]'),
    ).map((item) => vi.spyOn(item, 'focus'))
    expect(parentFocus.length).toBeGreaterThan(1)

    await user.keyboard('s')

    expect(parentFocus.flatMap((spy) => spy.mock.calls)).toEqual([])
    expect(submenu.contains(document.activeElement)).toBe(true)
    expect(row).toHaveAttribute('aria-expanded', 'true')
  })

  it('cuts a long personal name with an ellipsis, shows no marker, and gives the full name in a tooltip', async () => {
    await page.viewport(390, 844)
    const longName = 'Alexandria Montgomery-Featherstonehaugh Holdings International'
    renderAccountEntry({
      displayName: longName,
      organizations: {
        tenants: [{ id: 'me', name: 'me', kind: 'personal' }],
        tenantName: 'me',
        onSelect: () => undefined,
      },
    })
    const trigger = await screen.findByTestId('account-entry-trigger')
    const menu = await openSettledAccountMenu(trigger)

    const row = within(menu).getByRole('group', { name: longName })
    const name = within(row).getByText(longName)
    expect(row.textContent).toBe(longName)
    expect(name.scrollWidth).toBeGreaterThan(name.clientWidth)
    expect(name.getBoundingClientRect().right).toBeLessThanOrEqual(
      row.getBoundingClientRect().right + TOLERANCE,
    )

    await userEvent.setup().hover(name)
    const tooltip = await screen.findByRole('tooltip')
    expect(tooltip.textContent).toBe(longName)
  })

  it('keeps a long organization name on one line, cut with an ellipsis inside the row', async () => {
    await page.viewport(390, 844)
    const longName = 'Alexandria Montgomery-Featherstonehaugh Holdings International'
    renderAccountEntry({
      organizations: {
        ...SOLE_ORGANIZATION,
        tenants: [{ id: 'acme', name: longName, displayName: longName }],
      },
    })
    const trigger = await screen.findByTestId('account-entry-trigger')
    const menu = await openSettledAccountMenu(trigger)

    const row = within(menu).getByRole('group', { name: longName })
    const name = within(row).getByText(longName)
    expect(name.scrollWidth).toBeGreaterThan(name.clientWidth)
    expect(name.getBoundingClientRect().right).toBeLessThanOrEqual(
      row.getBoundingClientRect().right + TOLERANCE,
    )
    expect(name.getBoundingClientRect().height).toBeLessThan(
      2 * Number.parseFloat(getComputedStyle(name).lineHeight),
    )
  })
})

describe('the organization submenu in the narrow-viewport drawer', () => {
  beforeEach(() => {
    window.localStorage.clear()
    clearSelfTenants()
    setTenantNames(new Map())
    setCurrentTenant('acme')
    bindRequestFn(<T,>(path: string): Promise<T> => {
      if (path === '/api/v1/auth/me/tenants') {
        return Promise.resolve({
          tenants: [
            { name: 'acme', display_name: 'Acme Inc.', kind: 'business' },
            { name: 'system', display_name: 'Platform', kind: 'business' },
          ],
        } as T)
      }
      return Promise.reject(new Error(`unexpected request: ${path}`))
    })
  })

  afterEach(() => {
    window.localStorage.clear()
    setCurrentTenant(null)
  })

  it('closes the drawer with both menus on a pick without dropping focus', async () => {
    await page.viewport(390, 844)
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    const user = userEvent.setup()
    await user.click(
      await screen.findByRole('button', { name: layoutEn.appShell.openNav }),
    )
    const trigger = await screen.findByTestId('account-entry-trigger')
    const drawer = trigger.closest('.MuiDrawer-paper') as HTMLElement
    // The menu is placed when it opens; let the drawer finish sliding in first.
    await waitFor(() => expect(getComputedStyle(drawer).transform).toBe('none'))
    const menu = await openSettledAccountMenu(trigger)
    await user.click(within(menu).getByRole('menuitem', { name: 'Acme Inc.' }))

    await user.click(await screen.findByRole('menuitem', { name: 'Platform' }))

    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: layoutEn.appShell.openNav }),
      ).toHaveAttribute('aria-expanded', 'false'),
    )
    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
    await waitFor(() => expect(drawer).not.toBeVisible())
    expect(document.activeElement).not.toBe(document.body)
    expect(document.activeElement).toBeVisible()
  })

  it('places the account menu again as the organization list expands, keeping its paper on screen above the account row', async () => {
    bindRequestFn(<T,>(path: string): Promise<T> => {
      if (path === '/api/v1/auth/me/tenants') {
        return Promise.resolve({
          tenants: [
            { name: 'acme', display_name: 'Acme Inc.', kind: 'business' },
            { name: 'globex', display_name: 'Globex', kind: 'business' },
            { name: 'initech', display_name: 'Initech', kind: 'business' },
            { name: 'umbrella', display_name: 'Umbrella', kind: 'business' },
            { name: 'system', display_name: 'Platform', kind: 'business' },
          ],
        } as T)
      }
      return Promise.reject(new Error(`unexpected request: ${path}`))
    })
    await page.viewport(390, 844)
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    const user = userEvent.setup()
    await user.click(
      await screen.findByRole('button', { name: layoutEn.appShell.openNav }),
    )
    const trigger = await screen.findByTestId('account-entry-trigger')
    const drawer = trigger.closest('.MuiDrawer-paper') as HTMLElement
    await waitFor(() => expect(getComputedStyle(drawer).transform).toBe('none'))
    const menu = await openSettledAccountMenu(trigger)
    const paper = menu.parentElement as HTMLElement
    const closedBottom = paper.getBoundingClientRect().bottom

    await user.click(within(menu).getByRole('menuitem', { name: 'Acme Inc.' }))
    const list = await screen.findByRole('menu', {
      name: tDemo('userMenu.organizations'),
    })
    expect(within(list).getAllByRole('menuitem').length).toBeGreaterThanOrEqual(4)

    const bottom = paper.getBoundingClientRect().bottom
    expect(bottom).toBeLessThanOrEqual(window.innerHeight + TOLERANCE)
    expect(Math.abs(bottom - closedBottom)).toBeLessThanOrEqual(TOLERANCE)
    insideViewport(paper)
  })
})

describe('the account menu against the sidebar divider', () => {
  beforeEach(() => {
    window.localStorage.clear()
    setCurrentTenant('acme')
    bindRequestFn(<T,>(path: string): Promise<T> =>
      Promise.reject(new Error(`unexpected request: ${path}`)),
    )
  })

  afterEach(() => {
    window.localStorage.clear()
    setCurrentTenant(null)
  })

  for (const viewport of VIEWPORTS) {
    it(`ends the menu paper one spacing step above the divider over the account entry in the ${viewport.name} viewport`, async () => {
      await page.viewport(viewport.width, viewport.height)
      const preset = themePresets[0]
      if (preset === undefined) {
        throw new Error('the theme shelf is empty')
      }
      const gap = Number.parseFloat(
        createAppTheme(preset.tokens, undefined, 'light').theme.spacing(1),
      )
      renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
      const user = userEvent.setup()
      if (viewport.name === 'mobile') {
        await user.click(
          await screen.findByRole('button', { name: layoutEn.appShell.openNav }),
        )
      }
      const trigger = await screen.findByTestId('account-entry-trigger')
      const drawer = trigger.closest('.MuiDrawer-paper') as HTMLElement
      await waitFor(() => expect(getComputedStyle(drawer).transform).toBe('none'))
      const divider = (
        trigger.closest('[data-testid="account-entry"]') as HTMLElement
      ).querySelector('hr') as HTMLElement

      const menu = await openSettledAccountMenu(trigger)
      const paper = menu.parentElement as HTMLElement
      const paperRect = paper.getBoundingClientRect()

      expect(paperRect.top).toBeGreaterThanOrEqual(0)
      expect(
        paperRect.bottom,
        `menu bottom ${px(paperRect.bottom)}px against divider top ${px(divider.getBoundingClientRect().top)}px and a ${gap}px gap`,
      ).toBeLessThanOrEqual(
        divider.getBoundingClientRect().top - gap + TOLERANCE,
      )
    })
  }
})
