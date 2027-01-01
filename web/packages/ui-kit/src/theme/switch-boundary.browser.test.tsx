import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import Switch from '@mui/material/Switch'
import { alpha } from '@mui/material/styles'
import { themePresets } from '@speed/theme-presets'
import { SectionCard } from '../components/SectionCard.js'
import { createAppTheme } from './createAppTheme.js'
import { renderWithProviders } from '../../test-utils/render.js'

const MIN_NON_TEXT_CONTRAST = 3

interface Rgba {
  readonly r: number
  readonly g: number
  readonly b: number
  readonly a: number
}

interface ParsedShadow {
  readonly color: string
  readonly inset: boolean
  readonly lengths: readonly number[]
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

function splitTopLevel(value: string): string[] {
  const parts: string[] = []
  let depth = 0
  let start = 0
  for (let index = 0; index < value.length; index += 1) {
    const char = value[index]
    if (char === '(') depth += 1
    else if (char === ')') depth -= 1
    else if (char === ',' && depth === 0) {
      parts.push(value.slice(start, index).trim())
      start = index + 1
    }
  }
  parts.push(value.slice(start).trim())
  return parts.filter((part) => part !== '')
}

function parseBoxShadow(value: string): ParsedShadow[] {
  if (value === 'none' || value.trim() === '') return []
  return splitTopLevel(value).map((item) => {
    const colorMatch = /rgba?\([^)]*\)/.exec(item)
    if (colorMatch === null) {
      throw new Error(`unparsed box-shadow colour: ${item}`)
    }
    const inset = /\binset\b/.test(item)
    const lengths = (
      item.replace(colorMatch[0], '').replace(/\binset\b/g, '').match(
        /[-+]?(?:\d*\.)?\d+px/g,
      ) ?? []
    ).map(Number.parseFloat)
    return { color: colorMatch[0], inset, lengths }
  })
}

/** The 1px spread ring at zero offset and blur inside a computed box-shadow. */
function boundaryRings(
  boxShadow: string,
): ReadonlyArray<{ readonly inset: boolean; readonly color: string }> {
  return parseBoxShadow(boxShadow)
    .filter(
      ({ lengths }) =>
        lengths.length === 4 &&
        lengths.every((length, index) => length === (index === 3 ? 1 : 0)),
    )
    .map(({ inset, color }) => ({ inset, color }))
}

function resolvedColor(value: string): string {
  const probe = document.createElement('span')
  probe.style.color = value
  document.body.append(probe)
  const resolved = getComputedStyle(probe).color
  probe.remove()
  return resolved
}

function switchParts(name: string) {
  const input = screen.getByRole('switch', { name })
  const root = input.closest('.MuiSwitch-root')
  if (root === null) throw new Error(`the switch root is missing for ${name}`)
  return {
    thumb: root.querySelector('.MuiSwitch-thumb') as Element,
    track: root.querySelector('.MuiSwitch-track') as Element,
  }
}

function surfaceColor(card: Element): Rgba {
  const container = parseColor(getComputedStyle(card).backgroundColor)
  const page = parseColor(getComputedStyle(document.body).backgroundColor)
  return compositeOver(container, page)
}

describe('unchecked switch boundary in Chromium', () => {
  for (const preset of themePresets) {
    for (const mode of ['light', 'dark'] as const) {
      it(`separates an unchecked available switch from the ${preset.id} card (${mode})`, () => {
        renderWithProviders(
          <SectionCard title="switch boundary">
            <Switch
              slotProps={{ input: { 'aria-label': 'unchecked switch' } }}
            />
            <Switch
              defaultChecked
              slotProps={{ input: { 'aria-label': 'checked switch' } }}
            />
            <Switch
              slotProps={{
                input: {
                  'aria-label': 'unavailable switch',
                  'aria-disabled': 'true',
                },
              }}
            />
          </SectionCard>,
          {
            presets: [preset],
            defaultPreset: preset.id,
            defaultMode: mode,
            language: 'en-US',
          },
        )
        const card = screen.getByRole('region', { name: 'switch boundary' })
        const surface = surfaceColor(card)
        const { theme } = createAppTheme(preset.tokens, undefined, mode)

        const unchecked = switchParts('unchecked switch')
        const thumbRings = boundaryRings(
          getComputedStyle(unchecked.thumb).boxShadow,
        )
        const trackRings = boundaryRings(
          getComputedStyle(unchecked.track).boxShadow,
        )
        expect(thumbRings, `${preset.id} ${mode} thumb boundary`).toHaveLength(1)
        expect(
          thumbRings[0]?.inset,
          `${preset.id} ${mode} thumb boundary is an outer ring`,
        ).toBe(false)
        expect(trackRings, `${preset.id} ${mode} track boundary`).toHaveLength(1)
        expect(
          trackRings[0]?.inset,
          `${preset.id} ${mode} track boundary is an inset ring`,
        ).toBe(true)
        expect(thumbRings[0]?.color).toBe(
          resolvedColor(theme.palette.text.secondary),
        )
        expect(trackRings[0]?.color).toBe(
          resolvedColor(theme.palette.text.secondary),
        )
        expect(getComputedStyle(unchecked.track).opacity).toBe('1')

        const thumbBoundary = parseColor(thumbRings[0]?.color ?? '')
        const trackBoundary = parseColor(trackRings[0]?.color ?? '')
        expect(thumbBoundary.a).toBe(1)
        expect(trackBoundary.a).toBe(1)
        expect(
          contrastRatio(thumbBoundary, surface),
          `${preset.id} ${mode} thumb boundary contrast`,
        ).toBeGreaterThanOrEqual(MIN_NON_TEXT_CONTRAST)
        expect(
          contrastRatio(trackBoundary, surface),
          `${preset.id} ${mode} track boundary contrast`,
        ).toBeGreaterThanOrEqual(MIN_NON_TEXT_CONTRAST)

        const checked = switchParts('checked switch')
        expect(
          boundaryRings(getComputedStyle(checked.thumb).boxShadow),
        ).toEqual([])
        expect(
          boundaryRings(getComputedStyle(checked.track).boxShadow),
        ).toEqual([])
        expect(getComputedStyle(checked.track).backgroundColor).toBe(
          resolvedColor(theme.palette.primary.main),
        )
        expect(getComputedStyle(checked.track).opacity).toBe('0.5')
        expect(getComputedStyle(checked.thumb).color).toBe(
          resolvedColor(theme.palette.primary.main),
        )

        const unavailable = switchParts('unavailable switch')
        const ink = resolvedColor(theme.palette.action.disabled)
        expect(
          boundaryRings(getComputedStyle(unavailable.thumb).boxShadow),
        ).toEqual([{ inset: false, color: ink }])
        expect(
          boundaryRings(getComputedStyle(unavailable.track).boxShadow),
        ).toEqual([{ inset: true, color: ink }])
        expect(getComputedStyle(unavailable.track).opacity).toBe('1')
        expect(getComputedStyle(unavailable.track).backgroundColor).toBe(
          resolvedColor(
            alpha(
              mode === 'light' ? theme.palette.common.black : theme.palette.common.white,
              mode === 'light' ? 0.12 : 0.2,
            ),
          ),
        )
        expect(
          contrastRatio(compositeOver(parseColor(ink), surface), surface),
          `${preset.id} ${mode} unavailable boundary contrast`,
        ).toBeGreaterThanOrEqual(MIN_NON_TEXT_CONTRAST)
      })
    }
  }
})
