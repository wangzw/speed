import type { ReactElement } from 'react'
import { cleanup, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { page } from 'vitest/browser'
import Box from '@mui/material/Box'
import Chip from '@mui/material/Chip'
import Divider from '@mui/material/Divider'
import type { RequestFn, RequestOptions } from '@speed/api-client'
import type { AuditAdminRecord, NotificationMessage } from '@speed/api-sdk'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { glassThemePreset, themePresets } from '@speed/theme-presets'
import { createAppTheme } from '@speed/ui-kit'
import { createBackend } from './a11y/backends.js'
import { staffSession } from './a11y/route-table.js'
import {
  setCurrentTenant,
  setTenantName,
  setTenantNames,
} from './chrome.js'
import demoZhCN from './locales/zh-CN.json' with { type: 'json' }
import { clearSelfTenants } from './tenant-self.js'
import { renderDemoApp } from './test-utils/render.js'

const COLOR_MODES = ['light', 'dark'] as const
const VIEWPORT = { width: 1512, height: 982 } as const

const MIN_DIVIDER_CONTRAST = 1.5
const MIN_TEXT_CONTRAST = 4.5
const MIN_BOUNDARY_CONTRAST = 3
const MIN_LINK_TEXT_CONTRAST = 3

const AUDIT_RECORDS: readonly AuditAdminRecord[] = (
  ['success', 'failed', 'ok'] as const
).map((outcome) => ({
  id: `rec-${outcome}`,
  tenant: 'acme',
  occurred_at: '2026-01-01T00:00:00Z',
  actor: 'account-1',
  actor_kind: '',
  source: 'test',
  action: `probe.action.${outcome}`,
  object: `probe-object-${outcome}`,
  outcome,
  purpose: '',
  detail: {},
}))

const INBOX_MESSAGES: readonly NotificationMessage[] = [
  {
    id: 'msg-unread',
    type_key: 'example.created',
    group: 'example',
    title: 'Unread probe',
    body: '',
    params: {},
    link: '',
    read_at: null,
    created_at: '2026-01-01T00:00:00Z',
  },
  {
    id: 'msg-read',
    type_key: 'example.created',
    group: 'example',
    title: 'Read probe',
    body: '',
    params: {},
    link: '',
    read_at: '2026-01-01T01:00:00Z',
    created_at: '2026-01-01T00:00:00Z',
  },
]

interface Rgb {
  readonly r: number
  readonly g: number
  readonly b: number
}

interface Rgba extends Rgb {
  readonly a: number
}

function normalizedColor(value: string): string {
  const probe = document.createElement('div')
  probe.style.color = value
  document.body.appendChild(probe)
  const color = getComputedStyle(probe).color
  probe.remove()
  return color
}

function parseColor(value: string): Rgba {
  const match = /rgba?\(([^)]+)\)/.exec(normalizedColor(value))
  if (match === null) {
    throw new Error(`unparsed colour: ${value}`)
  }
  const parts = (match[1] ?? '')
    .split(/[,\s/]+/)
    .filter(Boolean)
    .map(Number)
  const [r = 0, g = 0, b = 0, a = 1] = parts
  return { r, g, b, a }
}

function compositeOver(foreground: Rgba, background: Rgb): Rgb {
  const mix = (fg: number, bg: number): number =>
    Math.round(fg * foreground.a + bg * (1 - foreground.a))
  return {
    r: mix(foreground.r, background.r),
    g: mix(foreground.g, background.g),
    b: mix(foreground.b, background.b),
  }
}

function linearChannel(channel: number): number {
  const value = channel / 255
  return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4
}

function relativeLuminance(color: Rgb): number {
  return (
    0.2126 * linearChannel(color.r) +
    0.7152 * linearChannel(color.g) +
    0.0722 * linearChannel(color.b)
  )
}

function contrastRatio(first: Rgb, second: Rgb): number {
  const [lighter, darker] = [
    relativeLuminance(first),
    relativeLuminance(second),
  ].sort((left, right) => right - left) as [number, number]
  return (lighter + 0.05) / (darker + 0.05)
}

function ratio(value: number): string {
  return `${Math.round(value * 100) / 100}:1`
}

/**
 * The glass preset's canvas colours for `mode`, as opaque sRGB colours: both
 * gradient stops and each light spot's centre, where the spot is strongest.
 */
function canvasStops(mode: (typeof COLOR_MODES)[number]): readonly Rgb[] {
  const canvas = glassThemePreset.tokens.color?.background?.canvas?.[mode]
  if (canvas === undefined) {
    throw new Error(`the glass preset declares no ${mode} canvas`)
  }
  return [canvas.from, canvas.to, ...(canvas.spots ?? []).map((spot) => spot.color)].map(
    (color) => parseColor(normalizedColor(color)),
  )
}

/**
 * The background painted behind `element` for one canvas stop: every
 * ancestor's translucent background colour composited over the stop, stopping
 * at the opaque layer or before the body, whose canvas gradient sits above
 * its background colour.
 */
function flattenedOver(element: Element, base: Rgb): Rgb {
  const layers: Rgba[] = []
  let node: Element | null = element
  while (node !== null && node !== document.body) {
    const color = parseColor(getComputedStyle(node).backgroundColor)
    if (color.a > 0) {
      layers.push(color)
      if (color.a >= 1) {
        break
      }
    }
    node = node.parentElement
  }
  let result = base
  for (let index = layers.length - 1; index >= 0; index -= 1) {
    const layer = layers[index]
    if (layer !== undefined) {
      result = compositeOver(layer, result)
    }
  }
  return result
}

/** Worst contrast of a drawn colour over `element` across every canvas stop. */
function worstPaintedContrast(
  cssColor: string,
  element: Element,
  stops: readonly Rgb[],
): { readonly ratio: number; readonly stop: Rgb; readonly drawn: Rgb } {
  const color = parseColor(cssColor)
  let worst: { ratio: number; stop: Rgb; drawn: Rgb } | undefined
  for (const stop of stops) {
    const backdrop = flattenedOver(element, stop)
    const drawn = compositeOver(color, backdrop)
    const value = contrastRatio(drawn, backdrop)
    if (worst === undefined || value < worst.ratio) {
      worst = { ratio: value, stop, drawn }
    }
  }
  if (worst === undefined) {
    throw new Error('no canvas stop to measure against')
  }
  return worst
}

function contrastBackend(): RequestFn {
  const base = createBackend('data')
  return <T,>(path: string, options?: RequestOptions): Promise<T> => {
    if (path === '/api/v1/system/audit/records') {
      return Promise.resolve({
        entries: [...AUDIT_RECORDS],
        next: '',
      } as T)
    }
    if (path === '/api/v1/notifications/messages') {
      return Promise.resolve({
        messages: [...INBOX_MESSAGES],
        total: INBOX_MESSAGES.length,
      } as T)
    }
    if (path === '/api/v1/system/audit/vocabulary') {
      return Promise.resolve({ actions: [], outcomes: [] } as T)
    }
    return base(path, options) as Promise<T>
  }
}

function chipWithLabel(label: string): HTMLElement {
  const matches = Array.from(
    document.querySelectorAll<HTMLElement>('.MuiChip-root'),
  ).filter(
    (chip) =>
      (chip.textContent ?? '').trim() === label &&
      chip.getClientRects().length > 0,
  )
  if (matches.length !== 1) {
    throw new Error(
      `expected one chip labelled "${label}", found ${matches.length}`,
    )
  }
  return matches[0] as HTMLElement
}

function checkChip(
  issues: string[],
  chip: HTMLElement,
  label: string,
  stops: readonly Rgb[],
): void {
  const style = getComputedStyle(chip)
  if (
    style.borderTopStyle !== 'solid' ||
    Number.parseFloat(style.borderTopWidth) <= 0
  ) {
    issues.push(
      `${label}: chip boundary is ${style.borderTopWidth} ${style.borderTopStyle}`,
    )
  } else {
    if (style.borderTopColor !== style.color) {
      issues.push(
        `${label}: chip border is ${style.borderTopColor}, expected its current colour ${style.color}`,
      )
    }
    const border = worstPaintedContrast(style.borderTopColor, chip, stops)
    if (border.ratio < MIN_BOUNDARY_CONTRAST) {
      issues.push(
        `${label}: chip border contrast is ${ratio(border.ratio)}, expected at least ${MIN_BOUNDARY_CONTRAST}:1`,
      )
    }
  }
  const text = worstPaintedContrast(style.color, chip, stops)
  if (text.ratio < MIN_TEXT_CONTRAST) {
    issues.push(
      `${label}: chip text contrast is ${ratio(text.ratio)}, expected at least ${MIN_TEXT_CONTRAST}:1`,
    )
  }
}

/**
 * A status chip's boundary: its border when it draws one, otherwise its fill,
 * painted over what lies behind the chip.
 */
function checkChipBoundary(
  issues: string[],
  chip: HTMLElement,
  label: string,
  stops: readonly Rgb[],
): void {
  const style = getComputedStyle(chip)
  const bordered =
    style.borderTopStyle === 'solid' &&
    Number.parseFloat(style.borderTopWidth) > 0
  const boundary = bordered ? style.borderTopColor : style.backgroundColor
  const behind = chip.parentElement ?? chip
  const painted = worstPaintedContrast(boundary, behind, stops)
  if (painted.ratio < MIN_BOUNDARY_CONTRAST) {
    issues.push(
      `${label}: chip ${bordered ? 'border' : 'fill'} contrast is ${ratio(painted.ratio)}, expected at least ${MIN_BOUNDARY_CONTRAST}:1`,
    )
  }
  const text = worstPaintedContrast(style.color, chip, stops)
  if (text.ratio < MIN_TEXT_CONTRAST) {
    issues.push(
      `${label}: chip text contrast is ${ratio(text.ratio)}, expected at least ${MIN_TEXT_CONTRAST}:1`,
    )
  }
}

function checkRule(
  issues: string[],
  rule: Element,
  label: string,
  expectedColor: string,
  stops: readonly Rgb[],
  contrastBar: number,
): void {
  const style = getComputedStyle(rule)
  if (style.borderBottomStyle !== 'solid') {
    issues.push(`${label}: border-bottom-style is ${style.borderBottomStyle}`)
  }
  if (Number.parseFloat(style.borderBottomWidth) <= 0) {
    issues.push(`${label}: border-bottom-width is ${style.borderBottomWidth}`)
  }
  if (style.borderBottomColor !== expectedColor) {
    issues.push(
      `${label}: border-bottom-color is ${style.borderBottomColor}, theme divider is ${expectedColor}`,
    )
  }
  if (Number.parseFloat(style.borderTopWidth) !== 0) {
    issues.push(`${label}: the opposite edge is ${style.borderTopWidth} wide`)
  }
  const painted = worstPaintedContrast(style.borderBottomColor, rule, stops)
  if (painted.ratio < contrastBar) {
    issues.push(
      `${label}: divider contrast is ${ratio(painted.ratio)}, expected at least ${contrastBar}:1`,
    )
  }
}

function probeWrap(app: ReactElement): ReactElement {
  return (
    <>
      {app}
      <Box data-testid="glass-probes">
        <Box data-testid="glass-page-rule">
          <Divider />
        </Box>
        <Chip size="small" variant="outlined" label="默认" />
        <Chip size="small" variant="outlined" color="info" label="待确认" />
      </Box>
    </>
  )
}

describe('glass preset contrast in Chromium', () => {
  beforeEach(() => {
    window.history.replaceState({}, '', '/')
    clearSelfTenants()
    setCurrentTenant('acme')
    setTenantNames(new Map())
    setTenantName('acme', 'business')
  })

  afterEach(() => {
    setCurrentTenant(null)
    setTenantNames(new Map())
  })

  for (const mode of COLOR_MODES) {
    it(`keeps dividers, status chips and links legible under glass in ${mode} mode at 1512×982`, async () => {
      await page.viewport(VIEWPORT.width, VIEWPORT.height)
      const issues: string[] = []
      const theme = createAppTheme(glassThemePreset.tokens, undefined, mode).theme
      const stops = canvasStops(mode)
      const divider = normalizedColor(theme.palette.divider)

      window.history.replaceState({}, '', '/admin/audit')
      bindRequestFn(contrastBackend())
      renderDemoApp({
        language: 'zh-CN',
        session: staffSession(),
        theme: {
          presets: themePresets,
          defaultPreset: 'glass',
          defaultMode: mode,
          projectTokens: {},
        },
        wrap: probeWrap,
      })

      await screen.findByText('probe.action.success')
      await screen.findByText('probe.action.failed')
      await screen.findByText('probe.action.ok')
      await document.fonts.ready

      const backgroundImage = getComputedStyle(document.body).backgroundImage
      for (const stop of stops) {
        expect(
          backgroundImage,
          `${mode}: the body paints the canvas stop at ${stop.r}, ${stop.g}, ${stop.b}`,
        ).toContain(`rgb(${stop.r}, ${stop.g}, ${stop.b})`)
      }

      const pageRule = screen
        .getByTestId('glass-page-rule')
        .querySelector('.MuiDivider-root')
      if (pageRule === null) {
        issues.push(`${mode}: the probe divider rendered no rule`)
      } else {
        checkRule(
          issues,
          pageRule,
          `${mode} page divider`,
          divider,
          stops,
          MIN_DIVIDER_CONTRAST,
        )
      }

      const rowCell = document.querySelector('tbody td')
      if (rowCell === null) {
        issues.push(`${mode}: the audit table rendered no row cell`)
      } else {
        checkRule(
          issues,
          rowCell,
          `${mode} audit table row rule`,
          divider,
          stops,
          MIN_DIVIDER_CONTRAST,
        )
      }

      for (const label of ['success', 'failed', 'ok'] as const) {
        checkChip(issues, chipWithLabel(label), `${mode} audit ${label} chip`, stops)
      }
      for (const label of ['默认', '待确认'] as const) {
        checkChip(issues, chipWithLabel(label), `${mode} ${label} chip`, stops)
      }

      cleanup()
      window.history.replaceState({}, '', '/notifications')
      bindRequestFn(contrastBackend())
      renderDemoApp({
        language: 'zh-CN',
        session: staffSession(),
        theme: {
          presets: themePresets,
          defaultPreset: 'glass',
          defaultMode: mode,
          projectTokens: {},
        },
      })
      await screen.findByText('Unread probe')
      await screen.findByText('Read probe')
      await document.fonts.ready
      for (const label of ['未读', '已读'] as const) {
        checkChipBoundary(
          issues,
          chipWithLabel(label),
          `${mode} inbox ${label} chip`,
          stops,
        )
      }

      cleanup()
      window.history.replaceState({}, '', '/no-such-page')
      bindRequestFn(contrastBackend())
      renderDemoApp({
        language: 'zh-CN',
        session: staffSession(),
        theme: {
          presets: themePresets,
          defaultPreset: 'glass',
          defaultMode: mode,
          projectTokens: {},
        },
      })

      const link = await screen.findByRole('link', {
        name: demoZhCN.notFound.home,
      })
      await document.fonts.ready
      const linkStyle = getComputedStyle(link)
      const bodyText = screen.getByText(demoZhCN.notFound.body)
      const bodyColor = getComputedStyle(bodyText).color

      const linkContrast = worstPaintedContrast(linkStyle.color, link, stops)
      if (linkContrast.ratio < MIN_TEXT_CONTRAST) {
        issues.push(
          `${mode} 404 link: link text contrast is ${ratio(linkContrast.ratio)}, expected at least ${MIN_TEXT_CONTRAST}:1`,
        )
      }
      const underlined = linkStyle.textDecorationLine
        .split(/\s+/)
        .includes('underline')
      const linkToBody = contrastRatio(
        parseColor(linkStyle.color),
        parseColor(bodyColor),
      )
      if (!underlined && linkToBody < MIN_LINK_TEXT_CONTRAST) {
        issues.push(
          `${mode} 404 link: not underlined at rest and only ${ratio(linkToBody)} from body text, expected at least ${MIN_LINK_TEXT_CONTRAST}:1`,
        )
      }

      expect(issues, `${mode} glass contrast contract`).toEqual([])
    })
  }
})
