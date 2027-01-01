
import { describe, expect, it } from 'vitest'
import { render } from '@testing-library/react'
import CssBaseline from '@mui/material/CssBaseline'
import { alpha, createTheme, ThemeProvider } from '@mui/material/styles'
import type { CSSInterpolation, Theme } from '@mui/material/styles'
import { enUS } from '@mui/material/locale'
import { emittedStyleText } from '@speed/test-utils/emitted-css'
import { createAppTheme } from './createAppTheme.js'
import { POINTER_COARSE_QUERY, TOUCH_TARGET_MIN_PX } from '../internal/pointer.js'

type BodyStyle = Record<string, unknown>

function bodyStyle(theme: Theme): BodyStyle {
  const overrides = theme.components?.MuiCssBaseline?.styleOverrides
  if (typeof overrides !== 'function') {
    throw new Error('MuiCssBaseline.styleOverrides is not a theme callback')
  }
  const styles = (overrides as (theme: Theme) => CSSInterpolation)(theme) as {
    body?: BodyStyle
  }
  if (styles.body === undefined) {
    throw new Error('MuiCssBaseline body slot is missing')
  }
  return styles.body
}

describe('page baseline', () => {
  it('paints the page surface on the body with no optional declarations by default', () => {
    const { theme } = createAppTheme()
    const body = bodyStyle(theme)
    expect(body.backgroundColor).toBe(theme.surface.page.fill)
    expect(body.backgroundColor).toBe(theme.palette.background.default)
    expect('textShadow' in body).toBe(false)
    expect('backgroundImage' in body).toBe(false)
    expect('backgroundAttachment' in body).toBe(false)
  })

  it('paints a translucent page fill resolved through the role opacity', () => {
    const { theme } = createAppTheme({
      surface: { page: { fill: '#112233', opacity: 0.4 } },
    })
    expect(bodyStyle(theme).backgroundColor).toBe('rgba(17, 34, 51, 0.4)')
  })

  it('maps the typography glow onto the body text shadow', () => {
    const glow = '0 0 6px rgba(74, 222, 128, 0.8)'
    const { theme } = createAppTheme({ typography: { textGlow: glow } })
    expect(bodyStyle(theme).textShadow).toBe(glow)
  })

  it('paints the active mode canvas stops as a fixed gradient', () => {
    const canvas = {
      light: { from: '#F8FAFC', to: '#DBEAFE' },
      dark: { from: '#020617', to: '#0F172A' },
    }
    const light = createAppTheme({
      color: { background: { canvas } },
    }).theme
    expect(bodyStyle(light).backgroundImage).toBe(
      'linear-gradient(160deg, #F8FAFC, #DBEAFE)',
    )
    expect(bodyStyle(light).backgroundAttachment).toBe('fixed')

    const dark = createAppTheme(
      { color: { background: { canvas } } },
      undefined,
      'dark',
    ).theme
    expect(bodyStyle(dark).backgroundImage).toBe(
      'linear-gradient(160deg, #020617, #0F172A)',
    )
    expect(bodyStyle(dark).backgroundAttachment).toBe('fixed')
  })

  it('paints the active mode spots as radial layers over the gradient, the first on top', () => {
    const canvas = {
      light: {
        from: '#F8FAFC',
        to: '#DBEAFE',
        spots: [
          { color: '#FFFFFF', x: 10, y: 20, radius: 40 },
          { color: 'rgba(0, 128, 128, 0.5)', x: 90, y: 75.5, radius: 32 },
        ],
      },
      dark: { from: '#020617', to: '#0F172A', spots: [{ color: '#000000', x: 50, y: 0, radius: 60 }] },
    }
    const light = createAppTheme({ color: { background: { canvas } } }).theme
    expect(bodyStyle(light).backgroundImage).toBe(
      'radial-gradient(circle 40vmax at 10% 20%, #FFFFFF, transparent), ' +
        'radial-gradient(circle 32vmax at 90% 75.5%, rgba(0, 128, 128, 0.5), transparent), ' +
        'linear-gradient(160deg, #F8FAFC, #DBEAFE)',
    )
    expect(bodyStyle(light).backgroundAttachment).toBe('fixed')
    const dark = createAppTheme({ color: { background: { canvas } } }, undefined, 'dark').theme
    expect(bodyStyle(dark).backgroundImage).toBe(
      'radial-gradient(circle 60vmax at 50% 0%, #000000, transparent), linear-gradient(160deg, #020617, #0F172A)',
    )
  })

  it('drops the spots and keeps the gradient under prefers-reduced-transparency: reduce', () => {
    const canvas = {
      light: {
        from: '#F8FAFC',
        to: '#DBEAFE',
        spots: [{ color: '#FFFFFF', x: 10, y: 20, radius: 40 }],
      },
      dark: { from: '#020617', to: '#0F172A' },
    }
    const body = bodyStyle(createAppTheme({ color: { background: { canvas } } }).theme)
    expect(body['@media (prefers-reduced-transparency: reduce)']).toEqual({
      backgroundImage: 'linear-gradient(160deg, #F8FAFC, #DBEAFE)',
    })
  })

  it('paints only the gradient, byte for byte, for an empty spot list', () => {
    const canvas = {
      light: { from: '#F8FAFC', to: '#DBEAFE', spots: [] },
      dark: { from: '#020617', to: '#0F172A' },
    }
    const { theme } = createAppTheme({ color: { background: { canvas } } })
    const body = bodyStyle(theme)
    expect(body.backgroundImage).toBe('linear-gradient(160deg, #F8FAFC, #DBEAFE)')
    expect(Object.keys(body).sort()).toEqual([
      'backgroundAttachment',
      'backgroundColor',
      'backgroundImage',
    ])
  })

  it('emits the body declarations through the rendered baseline', () => {
    const glow = '0 0 6px #4ADE80'
    const canvas = {
      light: { from: '#F8FAFC', to: '#DBEAFE' },
      dark: { from: '#020617', to: '#0F172A' },
    }
    const { theme } = createAppTheme({
      surface: { page: { fill: '#112233', opacity: 0.4 } },
      typography: { textGlow: glow },
      color: { background: { canvas } },
    })
    render(
      <ThemeProvider theme={theme}>
        <CssBaseline />
      </ThemeProvider>,
    )
    const css = emittedStyleText().replace(/\s+/g, '')
    expect(css).toContain('background-color:rgba(17,34,51,0.4)')
    expect(css).toContain(`text-shadow:${glow.replace(/\s+/g, '')}`)
    expect(css).toContain(
      `background-image:linear-gradient(160deg,${canvas.light.from},${canvas.light.to})`,
    )
    expect(css).toContain('background-attachment:fixed')
  })

  it('survives the locale merge AppThemeProvider performs', () => {
    const glow = '0 0 2px #4ADE80'
    const { theme } = createAppTheme({ typography: { textGlow: glow } })
    const localized = createTheme(theme, enUS)
    expect(bodyStyle(localized).textShadow).toBe(glow)
    expect(bodyStyle(localized).backgroundColor).toBe(
      localized.surface.page.fill,
    )
  })

  it('emits the programmatic-landing rule and leaves the other declarations as they were', () => {
    const { theme } = createAppTheme()
    render(
      <ThemeProvider theme={theme}>
        <CssBaseline />
      </ThemeProvider>,
    )
    const css = emittedStyleText().replace(/\s+/g, '')
    expect(css).toMatch(/\[tabindex="-1"\][^{]*:focus[^{]*\{outline:none/)
    const body = bodyStyle(theme)
    expect(Object.keys(body).sort()).toEqual(['backgroundColor'])
  })

  it('coexists with the touch floor, focus ring, surface and reduced-motion layers', () => {
    const { theme } = createAppTheme({
      typography: { textGlow: '0 0 2px #4ADE80' },
    })
    const buttonRoot = theme.components?.MuiButton?.styleOverrides?.root as
      | ((props: { theme: Theme }) => unknown[])
      | undefined
    expect(typeof buttonRoot).toBe('function')
    const contributions = buttonRoot?.({ theme }) ?? []
    expect(contributions[0]).toMatchObject({
      [POINTER_COARSE_QUERY]: {
        minWidth: TOUCH_TARGET_MIN_PX,
        minHeight: TOUCH_TARGET_MIN_PX,
      },
    })
    expect(theme.components?.MuiButtonBase?.styleOverrides?.root).toBeTypeOf(
      'function',
    )
    expect(theme.components?.MuiCard).toBeDefined()
    expect(theme.components?.MuiSkeleton).toBeDefined()
    expect(theme.components?.MuiCssBaseline).toBeDefined()
  })
})

function baselineStyles(theme: Theme): Record<string, unknown> {
  const overrides = theme.components?.MuiCssBaseline?.styleOverrides
  return (overrides as (theme: Theme) => CSSInterpolation)(theme) as Record<string, unknown>
}

describe('page baseline scrollbars, selection and wrapping', () => {
  it('thins every scrollbar and draws its thumb in the body ink over a transparent track', () => {
    for (const mode of ['light', 'dark'] as const) {
      const { theme } = createAppTheme(undefined, undefined, mode)
      const styles = baselineStyles(theme)
      expect(styles.html, mode).toMatchObject({
        scrollbarColor: `${alpha(theme.palette.text.primary, 0.4)} transparent`,
      })
      expect(styles['*'], mode).toEqual({ scrollbarWidth: 'thin' })
    }
  })

  it('tints selected text with the primary role, stronger in dark mode', () => {
    for (const [mode, strength] of [
      ['light', 0.24],
      ['dark', 0.36],
    ] as const) {
      const { theme } = createAppTheme(undefined, undefined, mode)
      expect(baselineStyles(theme)['::selection'], mode).toEqual({
        backgroundColor: alpha(theme.palette.primary.main, strength),
      })
    }
  })

  it('wraps text pretty from the root and balances headings', () => {
    const styles = baselineStyles(createAppTheme().theme)
    expect(styles.html).toMatchObject({ textWrap: 'pretty' })
    expect(styles['h1, h2, h3, h4, h5, h6']).toEqual({ textWrap: 'balance' })
    const { theme } = createAppTheme()
    render(
      <ThemeProvider theme={theme}>
        <CssBaseline />
      </ThemeProvider>,
    )
    const css = emittedStyleText().replace(/\s+/g, '')
    expect(css).toMatch(/html\{[^}]*text-wrap:pretty/)
    expect(css).toContain('h1,h2,h3,h4,h5,h6{text-wrap:balance')
  })

  it('emits the scrollbar and selection rules through the rendered baseline', () => {
    const { theme } = createAppTheme()
    render(
      <ThemeProvider theme={theme}>
        <CssBaseline />
      </ThemeProvider>,
    )
    const css = emittedStyleText().replace(/\s+/g, '')
    expect(css).toContain('scrollbar-width:thin')
    expect(css).toContain(
      `scrollbar-color:${alpha(theme.palette.text.primary, 0.4).replace(/\s+/g, '')}transparent`,
    )
    expect(css).toContain(
      `::selection{background-color:${alpha(theme.palette.primary.main, 0.24).replace(/\s+/g, '')}`,
    )
  })
})
