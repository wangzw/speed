
import { describe, expect, it } from 'vitest'
import { render } from '@testing-library/react'
import { ThemeProvider } from '@mui/material/styles'
import Button from '@mui/material/Button'
import Chip from '@mui/material/Chip'
import { switchClasses } from '@mui/material/Switch'
import TextField from '@mui/material/TextField'
import { alpha } from '@mui/material/styles'
import type { Theme } from '@mui/material/styles'
import {
  classicThemePreset,
  glassThemePreset,
  themePresets,
} from '@speed/theme-presets'
import { defaultTokens } from '@speed/tokens'
import { emittedStyleText } from '@speed/test-utils/emitted-css'
import { createAppTheme } from './createAppTheme.js'
import type { AppThemeMode } from './createAppTheme.js'

function normalizedColor(value: string): string {
  const probe = document.createElement('div')
  probe.style.color = value
  document.body.appendChild(probe)
  const color = getComputedStyle(probe).color
  probe.remove()
  return color
}

function outlinedOverride(theme: Theme): { borderColor?: unknown } {
  const styleOverrides = theme.components?.MuiButton?.styleOverrides
  const outlined = styleOverrides?.outlined
  if (typeof outlined !== 'function') {
    throw new Error('MuiButton.styleOverrides.outlined is not a theme callback')
  }
  const resolve = outlined as unknown as (props: {
    theme: Theme
    ownerState: Record<string, unknown>
  }) => { borderColor?: unknown } | ReadonlyArray<{ borderColor?: unknown }>
  const resolved = resolve({ theme, ownerState: {} })
  const contributions = Array.isArray(resolved) ? resolved : [resolved]
  const boundary = contributions.find(
    (contribution) => contribution.borderColor !== undefined,
  )
  if (boundary === undefined) {
    throw new Error('MuiButton.styleOverrides.outlined lost its border color')
  }
  return boundary
}

function ruleBodiesFor(button: Element): string[] {
  const css = emittedStyleText()
  return Array.from(button.classList)
    .filter((className) => className.startsWith('css-'))
    .flatMap((className) => {
      const marker = `.${className}{`
      const bodies: string[] = []
      let cursor = 0
      for (;;) {
        const start = css.indexOf(marker, cursor)
        if (start < 0) return bodies
        const open = start + marker.length - 1
        let depth = 0
        let end = open
        for (; end < css.length; end += 1) {
          if (css[end] === '{') depth += 1
          else if (css[end] === '}') {
            depth -= 1
            if (depth === 0) break
          }
        }
        bodies.push(css.slice(open + 1, end))
        cursor = end + 1
      }
    })
}

function topLevelBorderColors(body: string): string[] {
  return Array.from(body.matchAll(/border-color:([^;{}]+)/g)).map((match) =>
    (match[1] ?? '').trim(),
  )
}

function outlinedRootRadius(theme: Theme, multiline: boolean): string | undefined {
  const { container } = render(
    <ThemeProvider theme={theme}>
      <TextField label="field" multiline={multiline} />
    </ThemeProvider>,
  )
  const root = container.querySelector('.MuiOutlinedInput-root')
  if (root === null) {
    throw new Error('the text field renders no outlined input root')
  }
  const radii = ruleBodiesFor(root).flatMap((body) =>
    Array.from(body.matchAll(/border-radius:([^;{}]+)/g)).map((match) =>
      (match[1] ?? '').trim(),
    ),
  )
  return radii[radii.length - 1]
}

interface SwitchRuleEntry {
  readonly selector: string
  readonly declarations: Record<string, unknown>
}

function flattenStyleObjects(value: unknown): Record<string, unknown>[] {
  if (Array.isArray(value)) {
    return value.flatMap(flattenStyleObjects)
  }
  if (typeof value === 'object' && value !== null) {
    return [value as Record<string, unknown>]
  }
  return []
}

function switchRuleEntries(theme: Theme): SwitchRuleEntry[] {
  const styleOverrides = theme.components?.MuiSwitch?.styleOverrides
  const root = styleOverrides?.root
  if (typeof root !== 'function') {
    throw new Error('MuiSwitch.styleOverrides.root is not a theme callback')
  }
  const resolve = root as unknown as (props: {
    theme: Theme
    ownerState: Record<string, unknown>
  }) => unknown
  return flattenStyleObjects(resolve({ theme, ownerState: {} })).flatMap(
    (style) =>
      Object.entries(style).map(([selector, declarations]) => ({
        selector,
        declarations:
          typeof declarations === 'object' && declarations !== null
            ? (declarations as Record<string, unknown>)
            : {},
      })),
  )
}

function switchBoundaryRule(
  theme: Theme,
  part: string,
): SwitchRuleEntry | undefined {
  return switchRuleEntries(theme).find(
    (entry) =>
      entry.selector.includes(`.${part}`) &&
      typeof entry.declarations.boxShadow === 'string',
  )
}

describe('theme control boundaries', () => {
  for (const mode of ['light', 'dark'] as const) {
    it(`paints the outlined input's resting border in text.secondary (${mode})`, () => {
      const { theme } = createAppTheme(undefined, undefined, mode as AppThemeMode)
      render(
        <ThemeProvider theme={theme}>
          <TextField label="field" />
        </ThemeProvider>,
      )
      expect(emittedStyleText()).toContain(theme.palette.text.secondary)
    })
  }

  for (const mode of ['light', 'dark'] as const) {
    it(`paints a primary outlined button's border in its own text colour (${mode})`, () => {
      const { theme } = createAppTheme(undefined, undefined, mode as AppThemeMode)
      const primaryText = theme.palette.primary.main

      const { getByRole } = render(
        <ThemeProvider theme={theme}>
          <Button variant="outlined" sx={{ color: primaryText }}>
            action
          </Button>
        </ThemeProvider>,
      )
      const button = getByRole('button', { name: 'action' })
      const computed = getComputedStyle(button)
      expect(normalizedColor(computed.borderTopColor)).toBe(
        normalizedColor(computed.color),
      )
      expect(normalizedColor(computed.borderTopColor)).toBe(
        normalizedColor(primaryText),
      )
      expect(outlinedOverride(theme).borderColor).toBe('currentColor')
    })
  }

  for (const mode of ['light', 'dark'] as const) {
    it(`resolves an inherit outlined button's border to its inherited text colour (${mode})`, () => {
      const { theme } = createAppTheme(undefined, undefined, mode as AppThemeMode)
      const inheritedText = 'rgb(12, 34, 56)'

      const { getByRole } = render(
        <ThemeProvider theme={theme}>
          <div style={{ color: inheritedText }}>
            <Button variant="outlined" color="inherit">
              action
            </Button>
          </div>
        </ThemeProvider>,
      )
      const button = getByRole('button', { name: 'action' })
      const computed = getComputedStyle(button)
      expect(normalizedColor(computed.borderTopColor)).toBe(
        normalizedColor(computed.color),
      )
      expect(normalizedColor(computed.borderTopColor)).toBe(
        normalizedColor(inheritedText),
      )
      expect(normalizedColor(computed.borderTopColor)).not.toBe(
        normalizedColor(theme.palette.primary.main),
      )
      expect(outlinedOverride(theme).borderColor).toBe('currentColor')
    })
  }

  for (const mode of ['light', 'dark'] as const) {
    it(`keeps a secondary outlined button's border on secondary, not primary (${mode})`, () => {
      const { theme } = createAppTheme(undefined, undefined, mode as AppThemeMode)

      const { getByRole } = render(
        <ThemeProvider theme={theme}>
          <Button variant="outlined" color="secondary">
            action
          </Button>
        </ThemeProvider>,
      )
      const button = getByRole('button', { name: 'action' })
      expect(
        getComputedStyle(button).getPropertyValue('--variant-outlinedColor'),
      ).toBe(theme.palette.secondary.main)
      expect(theme.palette.secondary.main).not.toBe(theme.palette.primary.main)

      const variantBody = ruleBodiesFor(button).find((body) =>
        body.includes('--variant-outlinedColor'),
      )
      expect(variantBody).toBeDefined()
      const borderColors = topLevelBorderColors(variantBody ?? '')
      expect(borderColors).toContain(
        'var(--variant-outlinedBorder, currentColor)',
      )
      expect(borderColors[borderColors.length - 1]).toBe('currentColor')
      expect(outlinedOverride(theme).borderColor).toBe('currentColor')
    })
  }

  for (const mode of ['light', 'dark'] as const) {
    for (const color of [
      'default',
      'primary',
      'success',
      'error',
      'info',
    ] as const) {
      it(`paints an outlined chip's border in its own text colour (${mode}, ${color})`, () => {
        const { theme } = createAppTheme(
          undefined,
          undefined,
          mode as AppThemeMode,
        )
        const { container } = render(
          <ThemeProvider theme={theme}>
            <Chip
              size="small"
              variant="outlined"
              color={color}
              label="status"
            />
          </ThemeProvider>,
        )
        const chip = container.querySelector('.MuiChip-root') as HTMLElement
        const computed = getComputedStyle(chip)
        expect(normalizedColor(computed.borderTopColor)).toBe(
          normalizedColor(computed.color),
        )
      })
    }
  }

  for (const preset of themePresets) {
    for (const mode of ['light', 'dark'] as const) {
      it(`keeps the outlined button border on currentColor at full opacity on the ${preset.id} preset (${mode})`, () => {
        const { theme } = createAppTheme(preset.tokens, undefined, mode)

        const { getByRole } = render(
          <ThemeProvider theme={theme}>
            <Button variant="outlined">action</Button>
          </ThemeProvider>,
        )
        const button = getByRole('button', { name: 'action' })
        expect(
          getComputedStyle(button).getPropertyValue('--variant-outlinedColor'),
        ).toBe(theme.palette.primary.main)

        const variantBody = ruleBodiesFor(button).find((body) =>
          body.includes('--variant-outlinedColor'),
        )
        expect(variantBody).toBeDefined()
        const borderColors = topLevelBorderColors(variantBody ?? '')
        expect(borderColors).toContain(
          'var(--variant-outlinedBorder, currentColor)',
        )
        expect(borderColors[borderColors.length - 1]).toBe('currentColor')
        expect(outlinedOverride(theme).borderColor).toBe('currentColor')
      })
    }
  }

  for (const preset of themePresets) {
    for (const mode of ['light', 'dark'] as const) {
      it(`gives an unchecked available switch a text.secondary boundary at the ${preset.id} preset (${mode})`, () => {
        const { theme } = createAppTheme(preset.tokens, undefined, mode)
        const color = theme.palette.text.secondary
        const light = mode === 'light'
        const ring = `0 0 0 1px ${color}`
        const baseShadow = theme.shadows[1] as string

        const thumb = switchBoundaryRule(theme, switchClasses.thumb)
        expect(thumb, 'MuiSwitch thumb boundary rule').toBeDefined()
        expect(thumb?.selector).toContain(`.${switchClasses.switchBase}`)
        expect(thumb?.selector).toContain(`:not(.${switchClasses.checked})`)
        expect(thumb?.selector).toContain(`:not(.${switchClasses.disabled})`)
        expect(thumb?.selector).toContain('aria-disabled')
        expect(thumb?.declarations.boxShadow).toBe(
          baseShadow === 'none' ? ring : `${baseShadow}, ${ring}`,
        )
        expect(Object.keys(thumb?.declarations ?? {})).toEqual(['boxShadow'])
        if (preset.id === 'ascii') {
          expect(thumb?.declarations.boxShadow).not.toContain('none')
        }

        const track = switchBoundaryRule(theme, switchClasses.track)
        expect(track, 'MuiSwitch track boundary rule').toBeDefined()
        expect(track?.selector).toContain(`.${switchClasses.switchBase}`)
        expect(track?.selector).toContain(`:not(.${switchClasses.checked})`)
        expect(track?.selector).toContain(`:not(.${switchClasses.disabled})`)
        expect(track?.selector).toContain('aria-disabled')
        expect(track?.declarations.opacity).toBe(1)
        expect(track?.declarations.backgroundColor).toBe(
          alpha(
            light ? theme.palette.common.black : theme.palette.common.white,
            light ? 0.38 : 0.3,
          ),
        )
        expect(track?.declarations.boxShadow).toBe(`inset 0 0 0 1px ${color}`)
        expect(Object.keys(track?.declarations ?? {}).sort()).toEqual([
          'backgroundColor',
          'boxShadow',
          'opacity',
        ])
      })
    }
  }

  it('maps shape.controlRadius onto the theme and falls back to borderRadius', () => {
    const radiusOf = (tokens?: Parameters<typeof createAppTheme>[0]) =>
      createAppTheme(tokens, undefined, 'light').theme.shape.controlRadius
    expect(radiusOf(glassThemePreset.tokens)).toBe(12)
    expect(radiusOf()).toBe(defaultTokens.shape.borderRadius)
    expect(radiusOf({ shape: { borderRadius: 18 } })).toBe(18)
    expect(radiusOf({ shape: { controlRadius: 5 } })).toBe(5)
  })

  for (const mode of ['light', 'dark'] as const) {
    for (const multiline of [false, true]) {
      it(`rounds a ${multiline ? 'multiline' : 'single-line'} outlined input at the glass control radius (${mode})`, () => {
        const { theme } = createAppTheme(glassThemePreset.tokens, undefined, mode)
        expect(outlinedRootRadius(theme, multiline)).toBe('12px')
      })
    }
  }

  for (const [preset, radius] of [
    [undefined, '8px'],
    [classicThemePreset, '2px'],
  ] as const) {
    it(`keeps the outlined input on the surface radius on the ${preset?.id ?? 'default'} preset`, () => {
      const { theme } = createAppTheme(preset?.tokens, undefined, 'light')
      expect(outlinedRootRadius(theme, false)).toBe(radius)
    })
  }
})
