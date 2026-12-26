import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import axe from 'axe-core'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { page } from 'vitest/browser'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { layoutKitResources } from '@speed/layout-kit'
import { themePresets } from '@speed/theme-presets'
import { setCurrentTenant, setTenantNames } from './chrome.js'
import demoEnUS from './locales/en-US.json' with { type: 'json' }
import demoZhCN from './locales/zh-CN.json' with { type: 'json' }
import { clearSelfTenants } from './tenant-self.js'
import { renderDemoApp } from './test-utils/render.js'
import {
  authenticatedSnapshot,
  createTestSession,
} from './test-utils/session.js'

const layoutEn = layoutKitResources['en-US'] as {
  readonly appShell: {
    readonly collapseNav: string
    readonly openNav: string
  }
}

const TOLERANCE = 1

const COLOR_MODES = ['light', 'dark'] as const

const LONG_PERSONAL_NAME = 'Alexandria Montgomery-Featherstonehaugh'

const ZH_PERSONAL_MARKER = demoZhCN.organization.personalMarked.replace(
  '{{name}}',
  '',
)

function bindTenants(): void {
  bindRequestFn(<T,>(path: string): Promise<T> => {
    if (path === '/api/v1/auth/me/tenants') {
      return Promise.resolve({
        tenants: [
          { name: 'acme', display_name: 'Acme Inc.', kind: 'business' },
          { name: 'tester', display_name: '', kind: 'personal' },
          { name: 'system', display_name: 'Platform', kind: 'business' },
        ],
      } as T)
    }
    return Promise.reject(new Error(`unexpected request: ${path}`))
  })
}

function sessionNamed(displayName: string) {
  const snapshot = authenticatedSnapshot()
  return createTestSession({
    ...snapshot,
    principal:
      snapshot.principal === null
        ? null
        : { ...snapshot.principal, display_name: displayName },
  })
}

beforeEach(() => {
  window.localStorage.clear()
  window.history.replaceState({}, '', '/')
  clearSelfTenants()
  setTenantNames(new Map())
  setCurrentTenant('acme')
  bindTenants()
})

afterEach(() => {
  window.localStorage.clear()
  setCurrentTenant(null)
})

function close(actual: number, expected: number, what: string): void {
  expect(
    Math.abs(actual - expected),
    `${what}: ${actual} against ${expected}`,
  ).toBeLessThanOrEqual(TOLERANCE)
}

function navLink(): HTMLElement {
  const link = screen.getByRole('navigation').querySelector('a')
  if (link === null) {
    throw new Error('the navigation has no entry')
  }
  return link
}

function insideViewport(element: Element): void {
  const rect = element.getBoundingClientRect()
  expect(rect.left).toBeGreaterThanOrEqual(0)
  expect(rect.top).toBeGreaterThanOrEqual(0)
  expect(rect.right).toBeLessThanOrEqual(window.innerWidth + TOLERANCE)
  expect(rect.bottom).toBeLessThanOrEqual(window.innerHeight + TOLERANCE)
}

// The menu stays on the drawer paper, short of its edge line, with the same inset from the trigger on both sides.
function insideDrawer(menuPaper: Element, trigger: Element): void {
  const drawer = trigger.closest('.MuiDrawer-paper')
  if (drawer === null) {
    throw new Error('the trigger is not on a drawer paper')
  }
  const menuRect = menuPaper.getBoundingClientRect()
  const drawerRect = drawer.getBoundingClientRect()
  const triggerRect = trigger.getBoundingClientRect()
  const edgeLine = parseFloat(getComputedStyle(drawer).borderRightWidth)
  expect(menuRect.left).toBeGreaterThanOrEqual(drawerRect.left - TOLERANCE)
  expect(menuRect.right).toBeLessThanOrEqual(
    drawerRect.right - edgeLine + TOLERANCE,
  )
  close(
    menuRect.left - triggerRect.left,
    triggerRect.right - menuRect.right,
    'menu inset from the trigger, left against right',
  )
}

// The occurrence of `needle` in the text under `root`, as one range across however many text nodes carry it.
function textRange(root: Element, needle: string): Range {
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
  const nodes: Text[] = []
  for (let node = walker.nextNode(); node !== null; node = walker.nextNode()) {
    nodes.push(node as Text)
  }
  const text = nodes.map((node) => node.data).join('')
  const start = text.indexOf(needle)
  if (start < 0) {
    throw new Error(`"${needle}" is not in "${text}"`)
  }
  const end = start + needle.length
  const range = document.createRange()
  let offset = 0
  for (const node of nodes) {
    const next = offset + node.data.length
    if (start >= offset && start < next) {
      range.setStart(node, start - offset)
    }
    if (end > offset && end <= next) {
      range.setEnd(node, end - offset)
    }
    offset = next
  }
  return range
}

async function openedMenuPaper(trigger: HTMLElement): Promise<HTMLElement> {
  await userEvent.setup().click(trigger)
  const menu = await screen.findByRole('menu', {
    name: demoEnUS.organization.switch,
  })
  const paper = menu.parentElement as HTMLElement
  await waitFor(() => expect(getComputedStyle(paper).opacity).toBe('1'))
  return paper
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

describe('the organization switcher across theme presets', () => {
  for (const preset of themePresets) {
    for (const mode of COLOR_MODES) {
      it(`aligns with the navigation under ${preset.id} / ${mode}`, async () => {
        await page.viewport(1280, 900)
        renderDemoApp({
          session: createTestSession(authenticatedSnapshot()),
          theme: {
            presets: themePresets,
            defaultPreset: preset.id,
            defaultMode: mode,
            projectTokens: {},
          },
        })

        const trigger = await screen.findByTestId(
          'organization-switcher-trigger',
        )
        await document.fonts.ready
        const link = navLink()
        const navIcon = link.querySelector('.MuiListItemIcon-root svg')
        const navLabel = link.querySelector('.MuiListItemText-root')
        const tile = trigger.querySelector('.MuiListItemIcon-root > span')
        const name = trigger.querySelector('.MuiListItemText-root')
        if (navIcon === null || navLabel === null || tile === null || name === null) {
          throw new Error('the rows are missing their icon or label')
        }

        close(
          tile.getBoundingClientRect().left,
          navIcon.getBoundingClientRect().left,
          'initial block against the navigation icon, left edge',
        )
        close(
          name.getBoundingClientRect().left,
          navLabel.getBoundingClientRect().left,
          'name against the navigation label, left edge',
        )
        close(
          trigger.getBoundingClientRect().height,
          link.getBoundingClientRect().height,
          'trigger row height against the navigation row',
        )

        insideDrawer(await openedMenuPaper(trigger), trigger)
      })
    }
  }
})

describe('the expanded organization switcher', () => {
  it('opens its menu below the trigger and has no accessibility violation', async () => {
    await page.viewport(1280, 900)
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    const trigger = await screen.findByTestId('organization-switcher-trigger')
    const root = screen.getByTestId('organization-switcher')
    expect(await axeFindings(root)).toEqual([])

    const paper = await openedMenuPaper(trigger)
    insideViewport(paper)
    expect(paper.getBoundingClientRect().top).toBeGreaterThanOrEqual(
      trigger.getBoundingClientRect().bottom - TOLERANCE,
    )
    insideDrawer(paper, trigger)
    expect(await axeFindings(paper)).toEqual([])
  })

  it('returns focus to the trigger and lifts the background inert when Escape closes its menu', async () => {
    await page.viewport(1280, 900)
    const { container } = renderDemoApp({
      session: createTestSession(authenticatedSnapshot()),
    })
    const user = userEvent.setup()
    const trigger = await screen.findByTestId('organization-switcher-trigger')

    await user.click(trigger)
    const menu = await screen.findByRole('menu', {
      name: demoEnUS.organization.switch,
    })
    await waitFor(() => expect(container).toHaveAttribute('inert'))
    expect(menu.closest('.MuiModal-root')?.hasAttribute('inert')).toBe(false)

    await user.keyboard('{Escape}')

    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
    await waitFor(() => expect(trigger).toHaveFocus())
    expect(document.querySelector('[inert]')).toBeNull()
  })

  it('keeps the personal marker on one line in the tooltip of a long name, at any tooltip width', async () => {
    await page.viewport(1280, 900)
    window.localStorage.setItem(
      'demo-web.current-organization:account-1',
      'tester',
    )
    renderDemoApp({
      session: sessionNamed(LONG_PERSONAL_NAME),
      language: 'zh-CN',
    })
    const trigger = await screen.findByTestId('organization-switcher-trigger')
    await document.fonts.ready

    await userEvent.setup().hover(trigger)
    const popper = await screen.findByRole('tooltip')
    const tooltip = popper.querySelector<HTMLElement>('.MuiTooltip-tooltip')
    if (tooltip === null) {
      throw new Error('the tooltip has no content element')
    }
    const marker = textRange(tooltip, ZH_PERSONAL_MARKER)
    expect(marker.getClientRects()).toHaveLength(1)

    // The natural wrap point depends on the fonts at hand; sweeping the width puts it at every place in the text.
    const split: number[] = []
    tooltip.style.maxWidth = 'none'
    for (let width = 40; width <= 400; width += 1) {
      tooltip.style.width = `${width}px`
      if (marker.getClientRects().length !== 1) {
        split.push(width)
      }
    }
    expect(split, 'tooltip widths at which the marker breaks').toEqual([])
  })

  it('keeps the personal marker whole when a long name truncates, at the navigation row height', async () => {
    await page.viewport(1280, 900)
    window.localStorage.setItem(
      'demo-web.current-organization:account-1',
      'tester',
    )
    renderDemoApp({ session: sessionNamed(LONG_PERSONAL_NAME.repeat(2)) })
    const trigger = await screen.findByTestId('organization-switcher-trigger')
    await document.fonts.ready

    const marker = within(trigger).getByText('(Personal)', { exact: false })
    const triggerRect = trigger.getBoundingClientRect()
    const markerRect = marker.getBoundingClientRect()
    expect(markerRect.width).toBeGreaterThan(0)
    expect(markerRect.left).toBeGreaterThanOrEqual(triggerRect.left)
    expect(markerRect.right).toBeLessThanOrEqual(triggerRect.right + TOLERANCE)
    const nameNode = trigger.querySelector('.MuiListItemText-root span span:nth-of-type(2)')
    if (nameNode === null) {
      throw new Error('the trigger has no name element')
    }
    expect(nameNode.scrollWidth).toBeGreaterThan(nameNode.clientWidth)
    close(
      triggerRect.height,
      navLink().getBoundingClientRect().height,
      'trigger row height against the navigation row',
    )
  })
})

describe('the collapsed organization switcher', () => {
  it('keeps the initial on the navigation icons centre line and opens its menu inside the viewport', async () => {
    await page.viewport(1280, 900)
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    const user = userEvent.setup()
    await user.click(
      await screen.findByRole('button', { name: layoutEn.appShell.collapseNav }),
    )

    const trigger = await screen.findByTestId('organization-switcher-trigger')
    expect(trigger).toHaveAccessibleName('Acme Inc.')
    await waitFor(() => {
      const icon = navLink().querySelector('.MuiListItemIcon-root svg')
      const tile = trigger.querySelector('.MuiListItemIcon-root > span')
      if (icon === null || tile === null) {
        throw new Error('the rail rows are missing their glyph')
      }
      const iconRect = icon.getBoundingClientRect()
      const tileRect = tile.getBoundingClientRect()
      close(
        tileRect.left + tileRect.width / 2,
        iconRect.left + iconRect.width / 2,
        'initial block against the navigation icon, centre line',
      )
    })
    expect(await axeFindings(screen.getByTestId('organization-switcher'))).toEqual(
      [],
    )

    await user.click(trigger)
    const menu = await screen.findByRole('menu', {
      name: demoEnUS.organization.switch,
    })
    const paper = menu.parentElement as HTMLElement
    await waitFor(() => expect(getComputedStyle(paper).opacity).toBe('1'))
    insideViewport(paper)
    expect(paper.getBoundingClientRect().left).toBeGreaterThanOrEqual(
      trigger.getBoundingClientRect().right - TOLERANCE,
    )
  })
})

describe('the organization switcher in the narrow-viewport drawer', () => {
  it('sits above the first navigation entry, opens its menu inside the viewport and closes the drawer on a pick without dropping focus', async () => {
    await page.viewport(390, 844)
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    const user = userEvent.setup()
    const opener = await screen.findByRole('button', {
      name: layoutEn.appShell.openNav,
    })
    await user.click(opener)

    const trigger = await screen.findByTestId('organization-switcher-trigger')
    const paper = trigger.closest('.MuiDrawer-paper') as HTMLElement
    const firstEntry = within(paper).getByRole('navigation').querySelector('a')
    if (firstEntry === null) {
      throw new Error('the drawer navigation has no entry')
    }
    expect(trigger.getBoundingClientRect().top).toBeLessThan(
      firstEntry.getBoundingClientRect().top,
    )
    expect(
      await axeFindings(screen.getByTestId('organization-switcher')),
    ).toEqual([])
    // The menu is placed when it opens; let the drawer finish sliding in first.
    await waitFor(() => expect(getComputedStyle(paper).transform).toBe('none'))

    const menuPaper = await openedMenuPaper(trigger)
    insideViewport(menuPaper)
    insideDrawer(menuPaper, trigger)

    await user.click(await screen.findByRole('menuitem', { name: 'Platform' }))
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: layoutEn.appShell.openNav }),
      ).toHaveAttribute('aria-expanded', 'false'),
    )
    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
    await waitFor(() => expect(paper).not.toBeVisible())
    expect(document.activeElement).not.toBeNull()
    expect(document.activeElement).not.toBe(document.body)
    expect(document.activeElement).toBeVisible()
  })
})
