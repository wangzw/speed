import { describe, expect, it } from 'vitest'
import { defaultTokens, deepMerge } from '@speed/tokens'
import type { SpeedTokens } from '@speed/tokens'
import {
  asciiThemePreset,
  classicThemePreset,
  compactThemePreset,
  defaultThemePreset,
  glassThemePreset,
  modernThemePreset,
  themePresets,
} from './index'
import type { ThemePresetTokens } from './index'

type ColorMode = 'light' | 'dark'

type Role = 'page' | 'container' | 'overlay' | 'header'

const forbiddenBreakpoints: ThemePresetTokens = {
  // @ts-expect-error breakpoints are a layout contract, not a style
  breakpoints: { values: { md: 900 } },
}
const forbiddenZIndex: ThemePresetTokens = {
  // @ts-expect-error z-index is a stacking contract, not a style
  zIndex: { values: { drawer: 1400 } },
}
void forbiddenBreakpoints
void forbiddenZIndex

interface Rgb {
  readonly r: number
  readonly g: number
  readonly b: number
}

function parseHex(hex: string): Rgb {
  const match = /^#([0-9a-fA-F]{6})$/.exec(hex)
  if (match === null) {
    throw new Error(`expected a #RRGGBB color, got ${hex}`)
  }
  const value = Number.parseInt(match[1]!.slice(0, 6), 16)
  return {
    r: (value >> 16) & 0xff,
    g: (value >> 8) & 0xff,
    b: value & 0xff,
  }
}

interface Rgba extends Rgb {
  readonly a: number
}

function parseColor(value: string): Rgba {
  if (value.startsWith('#')) {
    return { ...parseHex(value), a: 1 }
  }
  const match = /^rgba?\(([^)]+)\)$/.exec(value)
  if (match === null) {
    throw new Error(`expected a #RRGGBB or rgb()/rgba() color, got ${value}`)
  }
  const [r = 0, g = 0, b = 0, a = 1] = (match[1] ?? '')
    .split(/[,\s/]+/)
    .filter(Boolean)
    .map(Number)
  return { r, g, b, a }
}

function compositeRgba(foreground: Rgba, background: Rgb): Rgb {
  const mix = (front: number, back: number): number =>
    Math.round(front * foreground.a + back * (1 - foreground.a))
  return {
    r: mix(foreground.r, background.r),
    g: mix(foreground.g, background.g),
    b: mix(foreground.b, background.b),
  }
}

function composite(fill: Rgb, opacity: number, backdrop: Rgb): Rgb {
  const blend = (front: number, back: number): number =>
    Math.round(opacity * front + (1 - opacity) * back)
  return {
    r: blend(fill.r, backdrop.r),
    g: blend(fill.g, backdrop.g),
    b: blend(fill.b, backdrop.b),
  }
}

function linear(channel: number): number {
  const value = channel / 255
  return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4
}

function luminance(color: Rgb): number {
  return 0.2126 * linear(color.r) + 0.7152 * linear(color.g) + 0.0722 * linear(color.b)
}

function contrastRatio(first: Rgb, second: Rgb): number {
  const a = luminance(first)
  const b = luminance(second)
  const lighter = Math.max(a, b)
  const darker = Math.min(a, b)
  return (lighter + 0.05) / (darker + 0.05)
}

/** The HSL hue in degrees, from 0 up to 360; NaN for a gray, which has no hue. */
function hue(color: Rgb): number {
  const { r, g, b } = color
  const max = Math.max(r, g, b)
  const chroma = max - Math.min(r, g, b)
  if (chroma === 0) return Number.NaN
  if (max === r) return (((g - b) / chroma + 6) % 6) * 60
  if (max === g) return ((b - r) / chroma + 2) * 60
  return ((r - g) / chroma + 4) * 60
}

/** The ramp dark mode reads: `neutralDark`, else the neutral ramp. */
function darkNeutral(tokens: SpeedTokens): SpeedTokens['color']['neutral'] {
  return tokens.color.neutralDark ?? tokens.color.neutral
}

function inheritedFill(tokens: SpeedTokens, mode: ColorMode, role: Role): string {
  if (mode === 'light') {
    if (role === 'page') return tokens.color.background.default
    if (role === 'header') return tokens.color.neutral[50]
    return tokens.color.background.paper
  }
  if (role === 'page' || role === 'header') return darkNeutral(tokens)[900]
  return darkNeutral(tokens)[800]
}

/** MUI's own modal backdrop color, painted where the tokens declare none. */
const MUI_BACKDROP = 'rgba(0, 0, 0, 0.5)'

/** MUI's `getOverlayAlpha`: the white tint's alpha for a Paper elevation. */
function overlayAlpha(elevation: number): number {
  const value = elevation < 1 ? 5.11916 * elevation ** 2 : 4.5 * Math.log(elevation + 1) + 2
  return Math.round(value * 10) / 1000
}

/** The role's fill and alpha for the mode, in ui-kit's order: dark field, shared field, slot. */
function pickedFill(
  tokens: SpeedTokens,
  mode: ColorMode,
  role: Role,
): { readonly fill: string; readonly opacity: number | undefined } {
  const surface = tokens.surface[role]
  return {
    fill:
      (mode === 'dark' ? surface.fillDark : undefined) ??
      surface.fill ??
      inheritedFill(tokens, mode, role),
    opacity: (mode === 'dark' ? surface.opacityDark : undefined) ?? surface.opacity,
  }
}

/**
 * The `saturate()` amount in the role's backdrop filter for the mode, as a
 * factor; undefined without one.
 */
function saturation(tokens: SpeedTokens, mode: ColorMode, role: Role): number | undefined {
  const surface = tokens.surface[role]
  const filter = (mode === 'dark' ? surface.backdropFilterDark : undefined) ?? surface.backdropFilter
  const match = /saturate\((\d+(?:\.\d+)?)(%?)\)/.exec(filter ?? '')
  if (match === null) {
    return undefined
  }
  return match[2] === '%' ? Number(match[1]) / 100 : Number(match[1])
}

function encode(value: number): number {
  const clamped = Math.min(1, Math.max(0, value))
  const encoded = clamped <= 0.0031308 ? clamped * 12.92 : 1.055 * clamped ** (1 / 2.4) - 0.055
  return Math.round(encoded * 255)
}

/**
 * The CSS `saturate()` matrix applied to `color` twice, on the sRGB-encoded
 * values and on linear light, each clamped: which space a browser filters
 * in is not pinned, so both results count.
 */
function saturated(color: Rgb, amount: number): Rgb[] {
  const matrix = (r: number, g: number, b: number): [number, number, number] => [
    (0.213 + 0.787 * amount) * r + (0.715 - 0.715 * amount) * g + (0.072 - 0.072 * amount) * b,
    (0.213 - 0.213 * amount) * r + (0.715 + 0.285 * amount) * g + (0.072 - 0.072 * amount) * b,
    (0.213 - 0.213 * amount) * r + (0.715 - 0.715 * amount) * g + (0.072 + 0.928 * amount) * b,
  ]
  const clampChannel = (value: number): number => Math.round(Math.min(255, Math.max(0, value)))
  const [er, eg, eb] = matrix(color.r, color.g, color.b)
  const [lr, lg, lb] = matrix(linear(color.r), linear(color.g), linear(color.b))
  return [
    { r: clampChannel(er), g: clampChannel(eg), b: clampChannel(eb) },
    { r: encode(lr), g: encode(lg), b: encode(lb) },
  ]
}

/**
 * The role composited over each base it can land on; a transparent role
 * shows the bases. A role with a backdrop filter first saturates each base
 * by the filter's `saturate()`.
 */
function layered(tokens: SpeedTokens, mode: ColorMode, role: Role, bases: readonly Rgb[]): Rgb[] {
  const { fill, opacity } = pickedFill(tokens, mode, role)
  if (fill === 'transparent') {
    return [...bases]
  }
  const color = parseHex(fill)
  if (opacity === undefined || opacity >= 1) {
    return [color]
  }
  const amount = saturation(tokens, mode, role)
  const seen = amount === undefined ? bases : bases.flatMap((base) => saturated(base, amount))
  return seen.map((base) => composite(color, opacity, base))
}

/**
 * The bodies with the white tint MUI paints over an elevation-variant Paper
 * in dark mode, or none where the theme drops it (light mode, or a role that
 * gives `fillDark`).
 */
function tinted(
  tokens: SpeedTokens,
  mode: ColorMode,
  role: Role,
  bodies: readonly Rgb[],
  elevation: number,
): Rgb[] {
  const glossy = role === 'overlay' && sheenFor(tokens.surface.overlay, mode)?.gloss !== undefined
  if (mode !== 'dark' || tokens.surface[role].fillDark !== undefined || glossy) {
    return []
  }
  const white: Rgba = { r: 255, g: 255, b: 255, a: overlayAlpha(elevation) }
  return bodies.map((body) => compositeRgba(white, body))
}

/** The role's sheen for the mode, in ui-kit's order: the dark sheen as a whole, then the shared one. */
function sheenFor(
  surface: SpeedTokens['surface']['container'],
  mode: ColorMode,
): SpeedTokens['surface']['container']['sheen'] {
  return (mode === 'dark' ? surface.sheenDark : undefined) ?? surface.sheen
}

/** The bodies, plus each one under the gloss at its top edge, where the gloss is strongest. */
function glossed(
  bodies: readonly Rgb[],
  surface: SpeedTokens['surface']['container'],
  mode: ColorMode,
): Rgb[] {
  const gloss = sheenFor(surface, mode)?.gloss
  if (gloss === undefined) {
    return [...bodies]
  }
  return [...bodies, ...bodies.map((body) => compositeRgba(parseColor(gloss), body))]
}

/**
 * The tree with the nested card, which never filters its backdrop, in the
 * container's place; undefined without one.
 */
function nestedTokens(tokens: SpeedTokens): SpeedTokens | undefined {
  const nested = tokens.surface.nested
  if (nested === undefined) {
    return undefined
  }
  const container = {
    ...deepMerge(tokens.surface.container, nested),
    backdropFilter: undefined,
    backdropFilterDark: undefined,
  }
  return { ...tokens, surface: { ...tokens.surface, container } }
}

function backdropColor(tokens: SpeedTokens, mode: ColorMode): Rgba {
  const backdrop = tokens.surface.backdrop
  return parseColor(
    (mode === 'dark' ? backdrop?.colorDark : undefined) ?? backdrop?.color ?? MUI_BACKDROP,
  )
}

interface PaintedSurface {
  readonly label: string
  readonly bodies: readonly Rgb[]
}

/**
 * Every color a surface can show in the mode, component by component: the
 * container over the page layer, the header over the container, the nested
 * card over a container or a dialog, menus, popovers and tooltips over the
 * page layer, a container or a nested card, and dialogs and temporary
 * drawers over that same set seen through the modal backdrop. A role's
 * gloss counts at its top edge. MUI's dark tint uses each component's
 * elevation: the app bar's default 4, menus and popovers 8, the temporary
 * drawer 16, the dialog 24; an overlay gloss takes the tint's place.
 */
function paintedSurfaces(tokens: SpeedTokens, mode: ColorMode): PaintedSurface[] {
  const { container: containerRole, overlay: overlayRole } = tokens.surface
  const canvas = canvasColors(tokens, mode)
  const pageLayer = backdropStops(tokens, mode)
  const card = layered(tokens, mode, 'container', pageLayer)
  const container = glossed([...card, ...tinted(tokens, mode, 'container', card, 4)], containerRole, mode)
  const inner = nestedTokens(tokens)
  const nestedOn = (bases: readonly Rgb[]): Rgb[] =>
    inner === undefined
      ? []
      : glossed(layered(inner, mode, 'container', bases), inner.surface.container, mode)
  const nestedInPage = nestedOn(container)
  const floatingBases = [...pageLayer, ...container, ...nestedInPage]
  const dim = backdropColor(tokens, mode)
  const modalBases = floatingBases.map((base) => compositeRgba(dim, base))
  const floating = layered(tokens, mode, 'overlay', floatingBases)
  const modal = layered(tokens, mode, 'overlay', modalBases)
  const modalTinted = [
    ...tinted(tokens, mode, 'overlay', modal, 16),
    ...tinted(tokens, mode, 'overlay', modal, 24),
  ]
  const dialog = glossed(modalTinted.length > 0 ? modalTinted : modal, overlayRole, mode)
  return [
    { label: 'page', bodies: canvas ?? pageLayer },
    { label: 'container', bodies: container },
    { label: 'header', bodies: layered(tokens, mode, 'header', container) },
    { label: 'nested card', bodies: [...nestedInPage, ...nestedOn(dialog)] },
    {
      label: 'menu, popover and tooltip',
      bodies: glossed([...floating, ...tinted(tokens, mode, 'overlay', floating, 8)], overlayRole, mode),
    },
    { label: 'dialog and temporary drawer', bodies: dialog },
  ]
}

function bodyText(tokens: SpeedTokens, mode: ColorMode): string {
  return mode === 'light' ? tokens.color.text.primary : darkNeutral(tokens)[50]
}

function secondaryText(tokens: SpeedTokens, mode: ColorMode): string {
  return mode === 'light' ? tokens.color.text.secondary : darkNeutral(tokens)[300]
}

function semanticText(
  tokens: SpeedTokens,
  mode: ColorMode,
  role: keyof SpeedTokens['color']['semantic'],
): string {
  const tone = tokens.color.semantic[role]
  return mode === 'light' ? tone.main : (tone.lightDark ?? tone.light)
}

/**
 * The page fill the theme paints on the body for the mode: a translucent fill
 * composited over its inherited slot; a transparent one shows that slot.
 */
function pageColor(tokens: SpeedTokens, mode: ColorMode): Rgb {
  const slot = parseHex(inheritedFill(tokens, mode, 'page'))
  const { fill, opacity } = pickedFill(tokens, mode, 'page')
  if (fill === 'transparent') {
    return slot
  }
  const color = parseHex(fill)
  return opacity === undefined || opacity >= 1 ? color : composite(color, opacity, slot)
}

/**
 * The mode's canvas colors: both gradient stops, then each spot's center, the
 * point farthest from the gradient, composited over both stops when it is
 * translucent. Undefined without a canvas.
 */
function canvasColors(tokens: SpeedTokens, mode: ColorMode): Rgb[] | undefined {
  const canvas = tokens.color.background.canvas?.[mode]
  if (canvas === undefined) {
    return undefined
  }
  const stops = [parseHex(canvas.from), parseHex(canvas.to)]
  const spots = (canvas.spots ?? []).flatMap((spot) => {
    const { r, g, b, a } = parseColor(spot.color)
    return a >= 1 ? [{ r, g, b }] : stops.map((stop) => compositeRgba({ r, g, b, a }, stop))
  })
  return [...stops, ...spots]
}

function backdropStops(tokens: SpeedTokens, mode: ColorMode): Rgb[] {
  return [...(canvasColors(tokens, mode) ?? []), pageColor(tokens, mode)]
}

function splitLayers(value: string): string[] {
  const layers: string[] = []
  let depth = 0
  let current = ''
  for (const char of value) {
    if (char === '(') depth += 1
    if (char === ')') depth -= 1
    if (char === ',' && depth === 0) {
      layers.push(current)
      current = ''
      continue
    }
    current += char
  }
  layers.push(current)
  return layers
}

function isTextShadow(value: string): boolean {
  const length = '(?:0|-?\\d+(?:\\.\\d+)?px)'
  const layer = new RegExp(
    `^${length}\\s+${length}(?:\\s+${length})?\\s+(?:#[0-9a-fA-F]{3,8}|rgba?\\([^)]*\\)|[a-zA-Z]+)$`,
  )
  return splitLayers(value).every((part) => layer.test(part.trim()))
}

describe('the shipped shelf', () => {
  it('ships default, classic, modern, compact, glass and ascii, baseline first', () => {
    expect(themePresets.map((preset) => preset.id)).toEqual([
      'default',
      'classic',
      'modern',
      'compact',
      'glass',
      'ascii',
    ])
    expect(themePresets[0]).toBe(defaultThemePreset)
  })

  it('uses unique ids', () => {
    const ids = themePresets.map((preset) => preset.id)
    expect(new Set(ids).size).toBe(ids.length)
  })

  it('ships the baseline as an empty diff', () => {
    expect(defaultThemePreset.tokens).toEqual({})
  })

  it('freezes the shelf and every preset', () => {
    expect(Object.isFrozen(themePresets)).toBe(true)
    for (const preset of themePresets) {
      expect(Object.isFrozen(preset)).toBe(true)
      expect(Object.isFrozen(preset.tokens)).toBe(true)
    }
  })
})

describe('the allowed override surface', () => {
  it('never carries breakpoints or zIndex', () => {
    for (const preset of themePresets) {
      expect('breakpoints' in preset.tokens).toBe(false)
      expect('zIndex' in preset.tokens).toBe(false)
    }
  })

  it('leaves the breakpoints and zIndex branches shared with the defaults', () => {
    for (const preset of themePresets) {
      const tokens = deepMerge(defaultTokens, preset.tokens)
      expect(tokens.breakpoints).toBe(defaultTokens.breakpoints)
      expect(tokens.zIndex).toBe(defaultTokens.zIndex)
    }
  })
})

describe('every preset', () => {
  it('merges onto the default tree into a complete token tree without throwing', () => {
    for (const preset of themePresets) {
      const build = (): SpeedTokens => deepMerge(defaultTokens, preset.tokens)
      expect(build, preset.id).not.toThrow()
      const tokens = build()
      for (const section of [
        'color',
        'typography',
        'spacing',
        'shape',
        'breakpoints',
        'zIndex',
        'shadows',
        'surface',
      ] as const) {
        expect(tokens[section], `${preset.id}.${section}`).toBeDefined()
      }
    }
  })
})

describe('classic and modern are visibly distinct', () => {
  it('differs from the default and from each other in radius, shadows and leading', () => {
    const classic = deepMerge(defaultTokens, classicThemePreset.tokens)
    const modern = deepMerge(defaultTokens, modernThemePreset.tokens)

    expect(classic.shape.borderRadius).not.toBe(defaultTokens.shape.borderRadius)
    expect(modern.shape.borderRadius).not.toBe(defaultTokens.shape.borderRadius)
    expect(classic.shape.borderRadius).not.toBe(modern.shape.borderRadius)

    expect(classic.shadows).not.toEqual(defaultTokens.shadows)
    expect(modern.shadows).not.toEqual(defaultTokens.shadows)
    expect(classic.shadows).not.toEqual(modern.shadows)

    expect(classic.typography.lineHeight).not.toEqual(defaultTokens.typography.lineHeight)
    expect(modern.typography.lineHeight).not.toEqual(defaultTokens.typography.lineHeight)
    expect(classic.typography.lineHeight).not.toEqual(modern.typography.lineHeight)

    expect(classic.spacing.unit).toBeLessThan(defaultTokens.spacing.unit)
    expect(modern.spacing.unit).toBeGreaterThan(defaultTokens.spacing.unit)
    expect(classic.color.semantic.primary.main).not.toBe(
      modern.color.semantic.primary.main,
    )
  })
})

describe('compact', () => {
  it('shrinks the type scale, tightens leading and drops the spacing base to 6', () => {
    const tokens = deepMerge(defaultTokens, compactThemePreset.tokens)
    expect(tokens.spacing.unit).toBe(6)
    expect(tokens.typography.fontSize.md).toBeLessThan(defaultTokens.typography.fontSize.md)
    expect(tokens.typography.lineHeight.normal).toBeLessThan(
      defaultTokens.typography.lineHeight.normal,
    )
  })
})

describe('the default family in light mode', () => {
  const family = [defaultThemePreset, compactThemePreset, classicThemePreset, modernThemePreset]

  for (const preset of family) {
    it(`${preset.id} sets the page apart from the paper and draws a divider that reads on the paper`, () => {
      const tokens = deepMerge(defaultTokens, preset.tokens)
      const paper = parseHex(tokens.color.background.paper)
      expect(
        contrastRatio(parseHex(tokens.color.background.default), paper),
        `${preset.id}: page against paper`,
      ).toBeGreaterThanOrEqual(1.08)
      expect(
        contrastRatio(parseHex(tokens.color.divider), paper),
        `${preset.id}: divider on paper`,
      ).toBeGreaterThanOrEqual(1.35)
    })
  }
})

describe('glass', () => {
  it('rounds input controls at 12, below its surface radius, and is the only preset to set a control radius', () => {
    const shape = glassThemePreset.tokens.shape
    expect(shape?.controlRadius).toBe(12)
    expect(shape?.controlRadius).toBeLessThan(shape?.borderRadius ?? 0)
    for (const preset of themePresets) {
      if (preset === glassThemePreset) continue
      expect(preset.tokens.shape?.controlRadius, preset.id).toBeUndefined()
    }
  })

  it('makes container and overlay translucent, blurred and softly elevated', () => {
    for (const role of ['container', 'overlay'] as const) {
      const surface = glassThemePreset.tokens.surface?.[role]
      expect(surface?.backdropFilter, role).toBeTruthy()
      expect(surface?.opacity, role).toBeLessThan(1)
    }
  })

  it('gives the raised surfaces a border that reads on either page', () => {
    for (const role of ['container', 'overlay'] as const) {
      const surface = glassThemePreset.tokens.surface?.[role]
      expect(surface?.borderColor, role).toBeTruthy()
      expect(surface?.borderColorDark, role).toBeTruthy()
      expect(surface?.borderColor, role).not.toBe(surface?.borderColorDark)
    }
  })

  it('ships both stops of the canvas gradient for both modes', () => {
    const canvas = glassThemePreset.tokens.color?.background?.canvas
    for (const mode of ['light', 'dark'] as const) {
      expect(canvas?.[mode]?.from, mode).toMatch(/^#[0-9a-fA-F]{6}$/)
      expect(canvas?.[mode]?.to, mode).toMatch(/^#[0-9a-fA-F]{6}$/)
    }
  })

  it('keeps light spots no darker than the stops, lights dark ones above them, and saturates both', () => {
    const tokens = deepMerge(defaultTokens, glassThemePreset.tokens)
    const chroma = (color: Rgb): number =>
      Math.max(color.r, color.g, color.b) - Math.min(color.r, color.g, color.b)
    for (const mode of ['light', 'dark'] as const) {
      const canvas = tokens.color.background.canvas?.[mode]
      const stops = [parseHex(canvas?.from ?? ''), parseHex(canvas?.to ?? '')]
      const spots = (canvas?.spots ?? []).map((spot) => parseHex(spot.color))
      expect(spots.length, mode).toBeGreaterThanOrEqual(2)
      const stopLight = stops.map(luminance)
      const spotLight = spots.map(luminance)
      if (mode === 'light') {
        expect(Math.min(...spotLight), mode).toBeGreaterThanOrEqual(Math.min(...stopLight))
        expect(Math.max(...spotLight), mode).toBeGreaterThanOrEqual(Math.max(...stopLight) + 0.1)
        expect(Math.max(...spots.map(chroma)), mode).toBeGreaterThan(Math.max(...stops.map(chroma)))
      } else {
        // Dark spots glow above the stops; the contrast floors below bound them.
        expect(Math.max(...spotLight), mode).toBeGreaterThanOrEqual(Math.max(...stopLight) * 1.2)
        expect(Math.min(...spotLight), mode).toBeLessThanOrEqual(Math.min(...stopLight) / 2)
        expect(Math.max(...spots.map(chroma)), mode).toBeGreaterThanOrEqual(
          2 * Math.max(...stops.map(chroma)),
        )
      }
    }
  })

  it('keeps the canvas, the primary role and the light backdrop in one teal hue band, dark spots out to indigo', () => {
    const tokens = deepMerge(defaultTokens, glassThemePreset.tokens)
    const canvas = tokens.color.background.canvas
    const primary = tokens.color.semantic.primary
    const colors = [
      ['light canvas from', canvas?.light.from],
      ['light canvas to', canvas?.light.to],
      ['dark canvas from', canvas?.dark.from],
      ['dark canvas to', canvas?.dark.to],
      ...(canvas?.light.spots ?? []).map((spot, index) => [`light canvas spot ${index}`, spot.color] as const),
      ['primary main', primary.main],
      ['primary dark', primary.dark],
      ['primary light', primary.light],
      ['primary lightDark', primary.lightDark],
      ['light backdrop', tokens.surface.backdrop?.color],
    ] as const
    for (const [label, color] of colors) {
      const angle = hue(parseColor(color ?? ''))
      expect(angle, label).toBeGreaterThanOrEqual(160)
      expect(angle, label).toBeLessThanOrEqual(200)
    }
    for (const [index, spot] of (canvas?.dark.spots ?? []).entries()) {
      const angle = hue(parseColor(spot.color))
      expect(angle, `dark canvas spot ${index}`).toBeGreaterThanOrEqual(160)
      expect(angle, `dark canvas spot ${index}`).toBeLessThanOrEqual(240)
    }
  })

  it('sets info apart from secondary by at least 20 degrees of hue in both modes', () => {
    const tokens = deepMerge(defaultTokens, glassThemePreset.tokens)
    for (const mode of ['light', 'dark'] as const) {
      const apart = Math.abs(
        hue(parseHex(semanticText(tokens, mode, 'info'))) -
          hue(parseHex(semanticText(tokens, mode, 'secondary'))),
      )
      expect(Math.min(apart, 360 - apart), mode).toBeGreaterThanOrEqual(20)
    }
  })

  it('makes the light overlay more opaque than the container beneath it', () => {
    const surface = glassThemePreset.tokens.surface
    expect(surface?.overlay?.opacity).toBeGreaterThan(surface?.container?.opacity ?? 1)
  })

  it('lifts the dark raised surfaces above the canvas with a translucent light fill', () => {
    const tokens = deepMerge(defaultTokens, glassThemePreset.tokens)
    const stops = backdropStops(tokens, 'dark').slice(0, 2)
    for (const role of ['container', 'overlay'] as const) {
      const surface = tokens.surface[role]
      expect(surface.fillDark, role).toBeDefined()
      expect(surface.opacityDark, role).toBeLessThan(1)
      const lifted = layered(tokens, 'dark', role, stops)
      stops.forEach((stop, index) => {
        expect(luminance(lifted[index] ?? stop), `${role} over stop ${index}`).toBeGreaterThan(
          luminance(stop),
        )
      })
    }
  })

  it('lowers the saturation boost of the backdrop filter in dark mode', () => {
    const boost = (filter: string | undefined): number =>
      Number(/saturate\((\d+(?:\.\d+)?)%\)/.exec(filter ?? '')?.[1] ?? Number.NaN)
    for (const role of ['container', 'overlay'] as const) {
      const surface = glassThemePreset.tokens.surface?.[role]
      expect(boost(surface?.backdropFilterDark), role).toBeLessThan(boost(surface?.backdropFilter))
    }
  })

  it('tints and blurs the light backdrop and dims the dark one without a blur', () => {
    const backdrop = glassThemePreset.tokens.surface?.backdrop
    const light = parseColor(backdrop?.color ?? MUI_BACKDROP)
    expect(light.b).toBeGreaterThan(light.r)
    expect(light.b).toBeGreaterThan(light.g)
    expect(light.a).toBeLessThan(parseColor(MUI_BACKDROP).a)
    const blur = Number(/blur\((\d+)px\)/.exec(backdrop?.backdropFilter ?? '')?.[1])
    expect(blur).toBeGreaterThanOrEqual(4)
    expect(blur).toBeLessThanOrEqual(8)
    expect(backdrop?.colorDark).toBeDefined()
    expect(backdrop?.backdropFilterDark).toBeDefined()
    expect(backdrop?.backdropFilterDark).not.toContain('blur(')
  })

  it('lights the raised surfaces: a rim on top and a shade below in both modes, a gloss in light mode only', () => {
    for (const role of ['container', 'overlay'] as const) {
      const surface = glassThemePreset.tokens.surface?.[role]
      for (const sheen of [surface?.sheen, surface?.sheenDark]) {
        const rim = parseColor(sheen?.rim ?? '')
        const shade = parseColor(sheen?.shade ?? '')
        expect(luminance(rim), role).toBeGreaterThan(luminance(shade))
      }
      expect(parseColor(surface?.sheen?.gloss ?? '').a, role).toBeGreaterThan(0)
      expect(surface?.sheenDark?.gloss, role).toBeUndefined()
    }
  })

  it('lifts the dark raised surfaces with edge light only: a rim over a fainter border and a faint inner glow', () => {
    for (const role of ['container', 'overlay'] as const) {
      const surface = glassThemePreset.tokens.surface?.[role]
      const rim = parseColor(surface?.sheenDark?.rim ?? '')
      const border = parseColor(surface?.borderColorDark ?? '')
      expect(rim.a, role).toBeGreaterThanOrEqual(border.a + 0.2)
      const glow = parseColor(surface?.sheenDark?.glow ?? '')
      expect(glow.a, role).toBeGreaterThan(0)
      expect(glow.a, role).toBeLessThanOrEqual(0.2)
      expect(hue(glow), role).toBeGreaterThanOrEqual(160)
      expect(hue(glow), role).toBeLessThanOrEqual(240)
      expect(surface?.sheen?.glow, role).toBeUndefined()
    }
  })

  it('sets the nested card apart from the card it sits in: more opaque in light mode, darker in dark mode', () => {
    const tokens = deepMerge(defaultTokens, glassThemePreset.tokens)
    const { container, nested } = tokens.surface
    expect(nested?.opacity).toBeGreaterThan(container.opacity ?? 1)
    const nestedTokens = { ...tokens, surface: { ...tokens.surface, container: deepMerge(container, nested ?? {}) } }
    for (const stop of backdropStops(tokens, 'dark').slice(0, 2)) {
      const [card] = layered(tokens, 'dark', 'container', [stop])
      const [inner] = layered(nestedTokens, 'dark', 'container', [card ?? stop])
      expect(luminance(inner ?? stop)).toBeLessThan(luminance(card ?? stop))
    }
  })

  it('refracts the edges of the blurred raised surfaces by a few pixels, and nothing else', () => {
    const surface = glassThemePreset.tokens.surface
    for (const role of ['container', 'overlay'] as const) {
      expect(surface?.[role]?.backdropFilter, role).toBeTruthy()
      expect(surface?.[role]?.refraction, role).toBeGreaterThanOrEqual(4)
      expect(surface?.[role]?.refraction, role).toBeLessThanOrEqual(12)
    }
    expect(surface?.header?.refraction).toBeUndefined()
    expect(surface?.nested?.refraction).toBeUndefined()
  })

  it('keeps text readable on the six solid fills reduced transparency paints', () => {
    const tokens = deepMerge(defaultTokens, glassThemePreset.tokens)
    const inner = nestedTokens(tokens)
    const solidOver = (source: SpeedTokens, mode: ColorMode, role: Role, base: Rgb): Rgb => {
      const { fill, opacity } = pickedFill(source, mode, role)
      return composite(parseHex(fill), opacity ?? 1, base)
    }
    for (const mode of ['light', 'dark'] as const) {
      const from = parseHex(tokens.color.background.canvas?.[mode].from ?? '')
      const card = solidOver(tokens, mode, 'container', from)
      const solids = [
        ['container', card],
        ['overlay', solidOver(tokens, mode, 'overlay', from)],
        ['nested card', solidOver(inner ?? tokens, mode, 'container', card)],
      ] as const
      const texts = [
        ['body', bodyText(tokens, mode)],
        ['secondary-text', secondaryText(tokens, mode)],
        ...(['primary', 'secondary', 'error', 'warning', 'info', 'success'] as const).map(
          (role) => [role, semanticText(tokens, mode, role)] as const,
        ),
      ]
      for (const [surface, solid] of solids) {
        for (const [label, color] of texts) {
          expect(
            contrastRatio(parseHex(color), solid),
            `${mode} ${label} text on the ${surface} solid fill`,
          ).toBeGreaterThanOrEqual(mode === 'light' ? 5 : 4.5)
        }
      }
    }
  })

  it('casts soft teal shadows that widen with the elevation', () => {
    const shadows = glassThemePreset.tokens.shadows ?? {}
    const slots = [1, 2, 4, 8, 16, 24] as const
    const widest = slots.map((slot) => {
      const cast = splitLayers(shadows[slot] ?? '').filter((layer) => !layer.trim().startsWith('inset'))
      for (const layer of cast) {
        const angle = hue(parseColor(/rgba?\([^)]*\)/.exec(layer)?.[0] ?? ''))
        expect(angle, `shadow ${slot}`).toBeGreaterThanOrEqual(160)
        expect(angle, `shadow ${slot}`).toBeLessThanOrEqual(200)
      }
      return Math.max(...cast.map((layer) => Number(/^\s*\S+\s+\S+\s+(\d+)px/.exec(layer)?.[1] ?? 0)))
    })
    widest.slice(1).forEach((blur, index) => {
      expect(blur, `shadow ${slots[index + 1]}`).toBeGreaterThan(widest[index] ?? 0)
    })
    expect(widest[1], 'shadow 2').toBeGreaterThanOrEqual(30)
  })

  it('adds an inset top highlight to the 8, 16 and 24 shadows only', () => {
    const shadows = glassThemePreset.tokens.shadows ?? {}
    const highlighted = (slot: 1 | 2 | 4 | 8 | 16 | 24): boolean =>
      splitLayers(shadows[slot] ?? '').some((layer) =>
        /^inset\s+0\s+1px\s+0\s+rgba\(255,\s*255,\s*255,/.test(layer.trim()),
      )
    for (const slot of [8, 16, 24] as const) {
      expect(highlighted(slot), `shadow ${slot}`).toBe(true)
    }
    for (const slot of [1, 2, 4] as const) {
      expect(highlighted(slot), `shadow ${slot}`).toBe(false)
    }
  })

  it('declares a divider for both modes that reads on every glass surface', () => {
    const tokens = deepMerge(defaultTokens, glassThemePreset.tokens)
    for (const mode of ['light', 'dark'] as const) {
      const declared =
        mode === 'light' ? tokens.color.divider : tokens.color.dividerDark
      expect(declared, mode).toBeDefined()
      const divider = parseColor(declared ?? '')
      for (const surface of paintedSurfaces(tokens, mode)) {
        for (const body of surface.bodies) {
          const drawn = compositeRgba(divider, body)
          expect(
            contrastRatio(drawn, body),
            `glass: ${mode} mode divider on ${surface.label}`,
          ).toBeGreaterThanOrEqual(1.5)
        }
      }
    }
  })
})

describe('ascii', () => {
  const ascii = deepMerge(defaultTokens, asciiThemePreset.tokens)

  it('leads with the monospace stack and keeps a CJK fallback before the generic family', () => {
    const monoFamilies = defaultTokens.typography.fontFamily.mono.replace(/,\s*monospace\s*$/, '')
    const sans = ascii.typography.fontFamily.sans
    expect(sans.startsWith(monoFamilies)).toBe(true)
    expect(sans).toContain("'PingFang SC'")
    expect(sans).toContain("'Hiragino Sans GB'")
    expect(sans.trim().endsWith('monospace')).toBe(true)
  })

  it('drops every radius and every shadow', () => {
    expect(ascii.shape.borderRadius).toBe(0)
    expect(Object.values(ascii.shadows)).toEqual(['none', 'none', 'none', 'none', 'none', 'none'])
  })

  it('gives every surface role a hard green rule and inherits its fill', () => {
    for (const role of ['page', 'container', 'overlay', 'header'] as const) {
      const surface = ascii.surface[role]
      expect(surface.fill, role).toBeUndefined()
      expect(surface.borderWidth, role).toBe(1)
      expect(surface.borderColor, role).toBe('#16A34A')
    }
  })

  it('paints the two modes as different terminal papers', () => {
    const lightPage = parseHex(inheritedFill(ascii, 'light', 'page'))
    const darkPage = parseHex(inheritedFill(ascii, 'dark', 'page'))
    expect(luminance(lightPage)).toBeGreaterThan(0.8)
    expect(luminance(darkPage)).toBeLessThan(0.02)
    expect(luminance(parseHex(ascii.color.text.primary))).toBeLessThan(0.05)
    expect(luminance(parseHex(ascii.color.neutral[50]))).toBeGreaterThan(0.7)
  })

  it('carries a legal text glow', () => {
    expect(ascii.typography.textGlow).toBeDefined()
    expect(isTextShadow(ascii.typography.textGlow!)).toBe(true)
  })
})

describe('the contrast model', () => {
  it('reads the page fill the theme paints, dark field first, when there is no canvas', () => {
    const tokens = deepMerge(defaultTokens, { surface: { page: { fillDark: '#FFFFFF' } } })
    const white = parseHex('#FFFFFF')
    const page = paintedSurfaces(tokens, 'dark').find(({ label }) => label === 'page')
    expect(page?.bodies).toEqual([white])
    expect(backdropStops(tokens, 'dark')).toEqual([white])
    expect(backdropStops(tokens, 'light')).toEqual([parseHex(defaultTokens.color.background.default)])
  })

  it('counts each canvas spot center as a page-layer color, a translucent one over both stops', () => {
    const from = '#102030'
    const to = '#203040'
    const shade: Rgba = { r: 0, g: 0, b: 0, a: 0.5 }
    const tokens = deepMerge(defaultTokens, {
      color: {
        background: {
          canvas: {
            light: {
              from,
              to,
              spots: [
                { color: '#FFFFFF', x: 10, y: 10, radius: 30 },
                { color: 'rgba(0, 0, 0, 0.5)', x: 90, y: 90, radius: 30 },
              ],
            },
            dark: { from, to },
          },
        },
      },
    })
    const canvas = [
      parseHex(from),
      parseHex(to),
      parseHex('#FFFFFF'),
      compositeRgba(shade, parseHex(from)),
      compositeRgba(shade, parseHex(to)),
    ]
    const page = paintedSurfaces(tokens, 'light').find(({ label }) => label === 'page')
    expect(page?.bodies).toEqual(canvas)
    expect(backdropStops(tokens, 'light')).toEqual([...canvas, pageColor(tokens, 'light')])
    expect(backdropStops(tokens, 'dark')).toEqual([
      parseHex(from),
      parseHex(to),
      pageColor(tokens, 'dark'),
    ])
  })

  it('saturates the bases of a filtered role in both color spaces before compositing it', () => {
    expect(saturated({ r: 100, g: 150, b: 200 }, 2)[0]).toEqual({ r: 57, g: 157, b: 255 })
    const tokens = deepMerge(defaultTokens, {
      surface: { container: { fill: '#FFFFFF', opacity: 0.5, backdropFilter: 'blur(8px) saturate(200%)' } },
    })
    const page = parseHex(defaultTokens.color.background.default)
    const card = paintedSurfaces(tokens, 'light').find(({ label }) => label === 'container')
    expect(card?.bodies).toEqual(
      saturated(page, 2).map((base) => composite(parseHex('#FFFFFF'), 0.5, base)),
    )
  })

  it('counts the gloss at its top edge and lays the nested card over cards and dialogs, menus over it', () => {
    const tokens = deepMerge(defaultTokens, {
      surface: {
        container: { fill: '#808080', opacity: 0.5, sheen: { gloss: 'rgba(255, 255, 255, 0.5)' } },
        overlay: { fill: '#FFFFFF', opacity: 0.5 },
        nested: { fill: '#000000', opacity: 0.5 },
      },
    })
    const surfaces = paintedSurfaces(tokens, 'light')
    const bodies = (label: string): readonly Rgb[] =>
      surfaces.find((surface) => surface.label === label)?.bodies ?? []
    const gloss: Rgba = { r: 255, g: 255, b: 255, a: 0.5 }
    const page = parseHex(defaultTokens.color.background.default)
    const card = composite(parseHex('#808080'), 0.5, page)
    expect(bodies('container')).toEqual([card, compositeRgba(gloss, card)])
    const inner = composite(parseHex('#000000'), 0.5, card)
    const dialog = composite(parseHex('#FFFFFF'), 0.5, compositeRgba(parseColor(MUI_BACKDROP), page))
    expect(bodies('nested card')).toEqual(
      expect.arrayContaining([
        inner,
        compositeRgba(gloss, inner),
        composite(parseHex('#000000'), 0.5, dialog),
      ]),
    )
    expect(bodies('menu, popover and tooltip')).toContainEqual(composite(parseHex('#FFFFFF'), 0.5, inner))
  })

  it('composites a translucent page fill over its slot and falls back to the slot for a transparent one', () => {
    const slot = parseHex(defaultTokens.color.background.default)
    const translucent = deepMerge(defaultTokens, {
      surface: { page: { fill: '#000000', opacity: 0.5 } },
    })
    expect(backdropStops(translucent, 'light')).toEqual([composite(parseHex('#000000'), 0.5, slot)])
    const transparent = deepMerge(defaultTokens, { surface: { page: { fill: 'transparent' } } })
    expect(backdropStops(transparent, 'light')).toEqual([slot])
  })
})

describe('contrast', () => {
  const SEMANTIC_ROLES = [
    'primary',
    'secondary',
    'error',
    'warning',
    'info',
    'success',
  ] as const

  /** The surfaces a contained control sits on; menus, popovers, tooltips and table heads carry none. */
  const CONTAINED_CONTROL_HOSTS = ['page', 'container', 'nested card', 'dialog and temporary drawer']

  /** The worst contrast of `color` on what the theme paints, MUI's dark elevation tint included where it is kept. */
  function worstOn(tokens: SpeedTokens, mode: ColorMode, color: string): number {
    const ratios = paintedSurfaces(tokens, mode).flatMap((surface) =>
      surface.bodies.map((body) => contrastRatio(parseHex(color), body)),
    )
    return Math.min(...ratios)
  }

  for (const preset of themePresets) {
    it(`${preset.id} keeps body text at 4.5:1 on every surface in both modes`, () => {
      const tokens = deepMerge(defaultTokens, preset.tokens)
      for (const mode of ['light', 'dark'] as const) {
        for (const [label, color] of [
          ['primary', bodyText(tokens, mode)],
          ['secondary', secondaryText(tokens, mode)],
        ] as const) {
          expect(
            worstOn(tokens, mode, color),
            `${preset.id}: ${mode} mode, ${label} text`,
          ).toBeGreaterThanOrEqual(4.5)
        }
      }
    })

    it(`${preset.id} keeps semantic text roles readable in both modes`, () => {
      const tokens = deepMerge(defaultTokens, preset.tokens)
      for (const mode of ['light', 'dark'] as const) {
        for (const role of SEMANTIC_ROLES) {
          expect(
            worstOn(tokens, mode, semanticText(tokens, mode, role)),
            `${preset.id}: ${mode} mode, ${role} text`,
          ).toBeGreaterThanOrEqual(4.5)
        }
      }
    })

    it(`${preset.id} keeps filled-control labels at 4.5:1`, () => {
      const tokens = deepMerge(defaultTokens, preset.tokens)
      for (const role of SEMANTIC_ROLES) {
        expect(
          contrastRatio(
            parseHex(tokens.color.semantic[role].contrastText),
            parseHex(semanticText(tokens, 'light', role)),
          ),
          `${preset.id}: light mode, ${role} filled label`,
        ).toBeGreaterThanOrEqual(4.5)
        expect(
          contrastRatio(
            parseHex(darkNeutral(tokens)[900]),
            parseHex(semanticText(tokens, 'dark', role)),
          ),
          `${preset.id}: dark mode, ${role} filled label`,
        ).toBeGreaterThanOrEqual(4.5)
      }
    })

    it(`${preset.id} keeps the focus ring at 3:1 on every surface`, () => {
      const tokens = deepMerge(defaultTokens, preset.tokens)
      for (const mode of ['light', 'dark'] as const) {
        expect(
          worstOn(tokens, mode, semanticText(tokens, mode, 'primary')),
          `${preset.id}: ${mode} mode focus ring`,
        ).toBeGreaterThanOrEqual(3)
      }
    })

    it(`${preset.id} keeps the disabled ink at 3:1 on every surface, and on the fill where contained controls sit`, () => {
      const tokens = deepMerge(defaultTokens, preset.tokens)
      for (const mode of ['light', 'dark'] as const) {
        const action = tokens.color.action?.[mode]
        expect(action, `${preset.id}: ${mode} mode disabled colors`).toBeDefined()
        const ink = parseColor(action?.disabled ?? '')
        const fill = parseColor(action?.disabledBackground ?? '')
        for (const surface of paintedSurfaces(tokens, mode)) {
          for (const body of surface.bodies) {
            const label = `${preset.id}: ${mode} mode, ${surface.label} at ${JSON.stringify(body)}`
            expect(contrastRatio(compositeRgba(ink, body), body), `${label}, ink`).toBeGreaterThanOrEqual(3)
            if (!CONTAINED_CONTROL_HOSTS.includes(surface.label)) continue
            const filled = compositeRgba(fill, body)
            expect(
              contrastRatio(compositeRgba(ink, filled), filled),
              `${label}, ink on the fill`,
            ).toBeGreaterThanOrEqual(3)
          }
        }
      }
    })
  }

  describe('glass in light mode', () => {
    const tokens = deepMerge(defaultTokens, glassThemePreset.tokens)
    const tiered: readonly (readonly [string, string])[] = [
      ['secondary', secondaryText(tokens, 'light')],
      ...SEMANTIC_ROLES.map((role) => [role, semanticText(tokens, 'light', role)] as const),
    ]
    const allText: readonly (readonly [string, string])[] = [
      ['body', bodyText(tokens, 'light')],
      ...tiered,
    ]

    it('keeps text and filled-control labels at 5:1, a margin over the 4.5:1 contract', () => {
      for (const [label, color] of allText) {
        expect(
          worstOn(tokens, 'light', color),
          `glass: light mode, ${label} text`,
        ).toBeGreaterThanOrEqual(5)
      }
      for (const role of SEMANTIC_ROLES) {
        expect(
          contrastRatio(
            parseHex(tokens.color.semantic[role].contrastText),
            parseHex(semanticText(tokens, 'light', role)),
          ),
          `glass: light mode, ${role} filled label`,
        ).toBeGreaterThanOrEqual(5)
      }
    })

    it('sets secondary and semantic text apart from body text', () => {
      const body = parseHex(bodyText(tokens, 'light'))
      for (const [label, color] of tiered) {
        expect(
          contrastRatio(parseHex(color), body),
          `glass: light mode, ${label} text against body text`,
        ).toBeGreaterThanOrEqual(1.5)
      }
    })
  })

  describe('default in dark mode', () => {
    const tokens = deepMerge(defaultTokens, defaultThemePreset.tokens)

    /**
     * The alpha at which `ink` laid over `body` reproduces `color`, averaged
     * over the channels: how much of the ink an opaque color carries there.
     */
    function effectiveAlpha(color: Rgb, ink: Rgb, body: Rgb): number {
      const channels = ['r', 'g', 'b'] as const
      const sum = channels.reduce(
        (total, channel) =>
          total + (color[channel] - body[channel]) / (ink[channel] - body[channel]),
        0,
      )
      return sum / channels.length
    }

    it('keeps the disabled ink thinner than secondary text on every surface', () => {
      const action = tokens.color.action?.dark
      expect(action, 'default: dark mode disabled colors').toBeDefined()
      const disabled = parseColor(action?.disabled ?? '')
      const ink: Rgb = { r: disabled.r, g: disabled.g, b: disabled.b }
      const secondary = parseHex(secondaryText(tokens, 'dark'))
      for (const surface of paintedSurfaces(tokens, 'dark')) {
        for (const body of surface.bodies) {
          expect(
            disabled.a,
            `default: dark mode, ${surface.label} at ${JSON.stringify(body)}`,
          ).toBeLessThan(effectiveAlpha(secondary, ink, body))
        }
      }
    })
  })
})
