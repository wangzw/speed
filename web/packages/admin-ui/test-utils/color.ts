/**
 * Colour reading for the browser-tier cases: computed CSS colours as opaque
 * sRGB, the flattened background behind an element, pixels sampled from a
 * screenshot, and the WCAG 2.1 contrast ratio.
 */
/** An opaque sRGB colour, channels 0-255. */
export type Rgb = readonly [number, number, number]

/** A computed colour with its alpha, 0-1. */
export interface Rgba {
  readonly rgb: Rgb
  readonly alpha: number
}

const WHITE: Rgb = [255, 255, 255]

/** Parses a computed `rgb()` or `rgba()` value. */
export function parseRgba(value: string): Rgba {
  const match = /^rgba?\(([^)]+)\)$/.exec(value.trim())
  const parts = match?.[1]?.split(/[\s,/]+/).filter(Boolean).map(Number)
  if (parts === undefined || parts.length < 3 || parts.some(Number.isNaN)) {
    throw new Error(`unexpected computed colour "${value}"`)
  }
  const [red = 0, green = 0, blue = 0, alpha = 1] = parts
  return { rgb: [red, green, blue], alpha }
}

/** Parses a `#rrggbb` token. */
export function hexRgb(value: string): Rgb {
  const hex = value.replace(/^#/, '')
  return [
    Number.parseInt(hex.slice(0, 2), 16),
    Number.parseInt(hex.slice(2, 4), 16),
    Number.parseInt(hex.slice(4, 6), 16),
  ]
}

/** Composites a translucent colour over an opaque one. */
export function compositeOver(front: Rgba, back: Rgb): Rgb {
  const blend = (index: 0 | 1 | 2): number =>
    Math.round(front.alpha * front.rgb[index] + (1 - front.alpha) * back[index])
  return [blend(0), blend(1), blend(2)]
}

/**
 * A computed colour as opaque sRGB: a translucent value is composited over
 * `backdrop`, and refused when no backdrop is given, because its contrast
 * depends on what lies under it.
 */
export function opaqueColor(value: string, backdrop?: Rgb): Rgb {
  const color = parseRgba(value)
  if (color.alpha >= 1) {
    return color.rgb
  }
  if (backdrop === undefined) {
    throw new Error(
      `"${value}" is translucent; name the backdrop it is composited over`,
    )
  }
  return compositeOver(color, backdrop)
}

/**
 * The background painted behind `element`: the element's and its ancestors'
 * background colours composited from the first opaque one, or from `base`,
 * walking up to and excluding `stopAt`.
 */
export function flattenedBackground(
  element: Element,
  options: { readonly base?: Rgb; readonly stopAt?: Element } = {},
): Rgb {
  const layers: Rgba[] = []
  for (
    let node: Element | null = element;
    node !== null && node !== options.stopAt;
    node = node.parentElement
  ) {
    const color = parseRgba(getComputedStyle(node).backgroundColor)
    if (color.alpha > 0) {
      layers.push(color)
      if (color.alpha >= 1) break
    }
  }
  let result = options.base ?? WHITE
  for (let index = layers.length - 1; index >= 0; index -= 1) {
    const layer = layers[index]
    if (layer !== undefined) {
      result = compositeOver(layer, result)
    }
  }
  return result
}

function linearChannel(channel: number): number {
  const value = channel / 255
  return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4
}

function luminance(color: Rgb): number {
  return (
    0.2126 * linearChannel(color[0]) +
    0.7152 * linearChannel(color[1]) +
    0.0722 * linearChannel(color[2])
  )
}

/** The WCAG 2.1 contrast ratio of two opaque colours. */
export function contrastRatio(first: Rgb, second: Rgb): number {
  const a = luminance(first)
  const b = luminance(second)
  return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05)
}

/**
 * Takes a PNG of one element as base64; a browser case passes
 * `page.screenshot` from `vitest/browser`. This module stays free of that
 * import because it augments the matchers of every jsdom program that
 * compiles `test-utils/`.
 */
export type ElementScreenshot = (element: HTMLElement) => Promise<string>

/** Samples screenshot pixels of `frame` at points given in CSS pixels relative to its box. */
export async function sampleColors(
  frame: HTMLElement,
  points: readonly (readonly [number, number])[],
  screenshot: ElementScreenshot,
): Promise<Rgb[]> {
  const base64 = await screenshot(frame)
  const image = new Image()
  image.src = base64.startsWith('data:')
    ? base64
    : `data:image/png;base64,${base64}`
  await image.decode()
  const canvas = document.createElement('canvas')
  canvas.width = image.naturalWidth
  canvas.height = image.naturalHeight
  const context = canvas.getContext('2d')
  if (context === null) {
    throw new Error('the browser exposed no 2D canvas context')
  }
  context.drawImage(image, 0, 0)
  const scale = canvas.width / frame.getBoundingClientRect().width
  return points.map(([x, y]) => {
    const [red, green, blue] = context.getImageData(
      Math.floor(x * scale),
      Math.floor(y * scale),
      1,
      1,
    ).data
    if (red === undefined || green === undefined || blue === undefined) {
      throw new Error('the sampled pixel carries no colour channels')
    }
    return [red, green, blue] as const
  })
}
