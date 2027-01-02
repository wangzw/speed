
import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import { alpha, createTheme, ThemeProvider } from '@mui/material/styles'
import type { Theme } from '@mui/material/styles'
import { enUS } from '@mui/material/locale'
import Alert from '@mui/material/Alert'
import type { AlertColor } from '@mui/material/Alert'
import AppBar from '@mui/material/AppBar'
import Autocomplete from '@mui/material/Autocomplete'
import { backdropClasses } from '@mui/material/Backdrop'
import Card from '@mui/material/Card'
import Dialog, { dialogClasses } from '@mui/material/Dialog'
import Drawer, { drawerClasses } from '@mui/material/Drawer'
import ListSubheader from '@mui/material/ListSubheader'
import Menu, { menuClasses } from '@mui/material/Menu'
import MenuItem from '@mui/material/MenuItem'
import Popover, { popoverClasses } from '@mui/material/Popover'
import TextField from '@mui/material/TextField'
import Tooltip, { tooltipClasses } from '@mui/material/Tooltip'
import { themePresets } from '@speed/theme-presets'
import { deepMerge, defaultTokens } from '@speed/tokens'
import type { SurfaceTokens, TokensOverride } from '@speed/tokens'
import { emittedStyleText } from '@speed/test-utils/emitted-css'
import { createAppTheme } from './createAppTheme.js'
import { POINTER_COARSE_QUERY, TOUCH_TARGET_MIN_PX } from '../internal/pointer.js'
import { touchFloorComponents } from './touch-floor.js'
import { mergeThemeComponents, resolveSurfaceTheme, surfaceComponents } from './surface.js'

const UNIQUE_FILL = '#123456'

/**
 * A surface section without dark fills. The default tree gives container,
 * overlay and header one, so only such a tree reaches a role that inherits
 * its dark slot and keeps MUI's tint.
 */
const BARE_SURFACE: SurfaceTokens = {
  page: {},
  container: { borderWidth: 1 },
  overlay: {},
  header: {},
}

/** The default dark theme with its surface roles resolved from `surface` instead of the default tree's. */
function darkThemeWithSurface(surface: SurfaceTokens): Theme {
  const { tokens, theme } = createAppTheme(undefined, undefined, 'dark')
  return { ...theme, surface: resolveSurfaceTheme({ ...tokens, surface }, theme.palette, 'dark') }
}

const MIN_BODY_CONTRAST = 4.5

interface Rgba {
  readonly r: number
  readonly g: number
  readonly b: number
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
  const parts = (match[1] ?? '').split(/[,\s/]+/).filter(Boolean).map(Number)
  const [r = 0, g = 0, b = 0, a = 1] = parts
  return { r, g, b, a }
}

function compositeOver(foreground: Rgba, background: Rgba): Rgba {
  const mix = (fg: number, bg: number) => fg * foreground.a + bg * (1 - foreground.a)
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
  const [lighter, darker] = [relativeLuminance(first), relativeLuminance(second)].sort(
    (left, right) => right - left,
  ) as [number, number]
  return (lighter + 0.05) / (darker + 0.05)
}

describe('theme.surface resolution', () => {
  it('resolves every light surface through the palette slots', () => {
    const { theme } = createAppTheme()
    expect(theme.surface.page.fill).toBe(theme.palette.background.default)
    expect(theme.surface.container.fill).toBe(theme.palette.background.paper)
    expect(theme.surface.overlay.fill).toBe(theme.palette.background.paper)
    expect(theme.surface.container.borderColor).toBe(theme.palette.divider)
    expect(theme.surface.page.borderColor).toBe(theme.palette.divider)
    expect(theme.surface.overlay.borderColor).toBe(theme.palette.divider)
    expect(theme.surface.header.borderColor).toBe(theme.palette.divider)
    expect(theme.surface.container.borderWidth).toBe(
      defaultTokens.surface.container.borderWidth,
    )
    expect(theme.surface.overlay.borderWidth).toBe(0)
    expect(theme.surface.page.borderWidth).toBe(0)
    expect(theme.surface.header.borderWidth).toBe(0)
    expect(theme.surface.header.fill).toBe(defaultTokens.color.neutral[50])
  })

  it('resolves the dark page from the dark ramp and the raised roles from their dark fills', () => {
    const { theme } = createAppTheme(undefined, undefined, 'dark')
    const { container, overlay, header } = defaultTokens.surface
    expect(theme.surface.page.fill).toBe(theme.palette.background.default)
    expect(theme.surface.container.fill).toBe(container.fillDark)
    expect(theme.surface.overlay.fill).toBe(overlay.fillDark)
    expect(theme.surface.header.fill).toBe(header.fillDark)
    expect(theme.surface.container.borderColor).toBe(theme.palette.divider)
  })

  it('inherits the dark ramp for a role without a dark fill, and the neutral ramp for the light header', () => {
    const ramp = { ...defaultTokens.color.neutral, 900: UNIQUE_FILL }
    const tokens = { ...deepMerge(defaultTokens, { color: { neutralDark: ramp } }), surface: BARE_SURFACE }
    const dark = createAppTheme({ color: { neutralDark: ramp } }, undefined, 'dark').theme
    const resolvedDark = resolveSurfaceTheme(tokens, dark.palette, 'dark')
    expect(resolvedDark.header.fill).toBe(UNIQUE_FILL)
    expect(resolvedDark.container.fill).toBe(ramp[800])
    expect(resolvedDark.overlay.fill).toBe(ramp[800])
    const light = createAppTheme().theme
    expect(resolveSurfaceTheme(tokens, light.palette, 'light').header.fill).toBe(
      defaultTokens.color.neutral[50],
    )
  })

  it('follows an overridden background.paper with no surface override', () => {
    const { theme } = createAppTheme({
      color: { background: { paper: UNIQUE_FILL } },
    })
    expect(theme.surface.container.fill).toBe(UNIQUE_FILL)
    expect(theme.surface.overlay.fill).toBe(UNIQUE_FILL)
  })

  it('carries declared token values onto theme.surface', () => {
    const { theme } = createAppTheme({
      surface: {
        container: {
          fill: UNIQUE_FILL,
          borderColor: '#654321',
          borderWidth: 2,
          elevation: 4,
        },
        overlay: {
          fill: 'rgba(1, 2, 3, 0.5)',
          backdropFilter: 'blur(8px)',
        },
      },
    })
    expect(theme.surface.container).toMatchObject({
      fill: UNIQUE_FILL,
      borderColor: '#654321',
      borderWidth: 2,
      elevation: 4,
    })
    expect(theme.surface.overlay.fill).toBe('rgba(1, 2, 3, 0.5)')
    expect(theme.surface.overlay.backdropFilter).toBe('blur(8px)')
    expect(theme.surface.overlay.elevation).toBeUndefined()
    expect(theme.surface.container.backdropFilter).toBeUndefined()
  })

  it('takes the dark border from borderColorDark when one is given', () => {
    const tokens = {
      surface: {
        container: { borderColor: '#111111', borderColorDark: '#EEEEEE' },
      },
    }
    const light = createAppTheme(tokens)
    const dark = createAppTheme(tokens, undefined, 'dark')
    expect(light.theme.surface.container.borderColor).toBe('#111111')
    expect(dark.theme.surface.container.borderColor).toBe('#EEEEEE')
  })

  it('serves both modes from borderColor when no dark border is given', () => {
    const tokens = { surface: { container: { borderColor: '#222222' } } }
    expect(createAppTheme(tokens).theme.surface.container.borderColor).toBe('#222222')
    expect(
      createAppTheme(tokens, undefined, 'dark').theme.surface.container.borderColor,
    ).toBe('#222222')
  })

  it('survives the locale merge AppThemeProvider performs', () => {
    const { theme } = createAppTheme()
    const localized = createTheme(theme, enUS)
    expect(localized.surface).toEqual(theme.surface)
  })
})

describe('surface fill opacity', () => {
  it('applies the token alpha to the resolved fill in both color modes', () => {
    const override: TokensOverride = {
      surface: { container: { fill: '#123456', fillDark: '#123456', opacity: 0.5 } },
    }
    expect(createAppTheme(override).theme.surface.container.fill).toBe(
      'rgba(18, 52, 86, 0.5)',
    )
    expect(
      createAppTheme(override, undefined, 'dark').theme.surface.container.fill,
    ).toBe('rgba(18, 52, 86, 0.5)')
  })

  it('applies the alpha to an inherited fill as well', () => {
    const override: TokensOverride = {
      surface: { page: { opacity: 0.5 } },
    }
    expect(createAppTheme(override).theme.surface.page.fill).toBe(
      'rgba(242, 244, 240, 0.5)',
    )
    expect(
      createAppTheme(override, undefined, 'dark').theme.surface.page.fill,
    ).toBe('rgba(34, 39, 43, 0.5)')
  })

  it('leaves an opaque alpha and non-hex fills untouched', () => {
    const opaque = createAppTheme({ surface: { page: { opacity: 1 } } }).theme
    expect(opaque.surface.page.fill).toBe(opaque.palette.background.default)
    const nonHex = createAppTheme({
      surface: { overlay: { fill: 'rgba(1, 2, 3, 0.5)', opacity: 0.4 } },
    }).theme
    expect(nonHex.surface.overlay.fill).toBe('rgba(1, 2, 3, 0.5)')
  })

  it('paints the alpha fill on the component override', () => {
    const card = renderCard({
      surface: { container: { fill: '#123456', opacity: 0.5 } },
    })
    const carriers = classesDeclaringBackground(
      emittedStyleText(),
      'rgba(18, 52, 86, 0.5)',
    )
    expect(carriers.some((name) => card.classList.contains(name))).toBe(true)
  })
})

function renderCard(projectTokens?: TokensOverride): Element {
  const { theme } = createAppTheme(projectTokens)
  render(
    <ThemeProvider theme={theme}>
      <Card variant="outlined">card</Card>
    </ThemeProvider>,
  )
  return screen.getByText('card')
}

function classesDeclaringBackground(css: string, fill: string): string[] {
  return classesDeclaring(css, `background-color:${fill}`)
}

function classesDeclaring(css: string, declaration: string): string[] {
  const names: string[] = []
  const normalized = declaration.replace(/\s+/g, '')
  for (const rule of css.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    const [, selector = '', declarations = ''] = rule
    if (!declarations.replace(/\s+/g, '').includes(normalized)) {
      continue
    }
    for (const name of selector.matchAll(/\.([A-Za-z0-9_-]+)/g)) {
      const className = name[1]
      if (className !== undefined) names.push(className)
    }
  }
  return names
}

describe('surface component overrides', () => {
  it('paints the resolved container fill on an outlined Card', () => {
    const card = renderCard({ surface: { container: { fill: UNIQUE_FILL } } })
    const carriers = classesDeclaringBackground(emittedStyleText(), UNIQUE_FILL)
    expect(carriers.some((name) => card.classList.contains(name))).toBe(true)
  })

  it('does not paint the container surface on an elevated Card', () => {
    const { theme } = createAppTheme({
      surface: { container: { fill: UNIQUE_FILL } },
    })
    render(
      <ThemeProvider theme={theme}>
        <Card variant="elevation">elevated card</Card>
      </ThemeProvider>,
    )
    const card = screen.getByText('elevated card')
    const carriers = classesDeclaringBackground(emittedStyleText(), UNIQUE_FILL)
    expect(carriers.some((name) => card.classList.contains(name))).toBe(false)
  })

  it('gives the app bar the container fill and a bottom divider', () => {
    const containerFill = '#56789a'
    const { theme } = createAppTheme({
      surface: { container: { fill: containerFill } },
    })
    render(
      <ThemeProvider theme={theme}>
        <AppBar position="static" color="inherit">
          app bar
        </AppBar>
      </ThemeProvider>,
    )
    const bar = screen.getByRole('banner')
    const carriers = classesDeclaringBackground(
      emittedStyleText(),
      containerFill,
    )
    expect(carriers.some((name) => bar.classList.contains(name))).toBe(true)
    expect(bar).toHaveStyle({
      borderBottomStyle: 'solid',
      borderBottomColor: theme.surface.container.borderColor,
      borderBottomWidth: `${theme.surface.container.borderWidth}px`,
    })
  })

  it('does not redefine MuiPaper.root', () => {
    const { theme } = createAppTheme()
    expect(theme.components?.MuiPaper).toBeUndefined()
  })

  it('leaves TableContainer without a surface', () => {
    const { theme } = createAppTheme()
    expect(surfaceComponents?.MuiTableContainer).toBeUndefined()
    expect(theme.components?.MuiTableContainer).toBeUndefined()
  })

  it('paints the overlay surface on a Dialog paper', () => {
    const overlayFill = '#234567'
    const { theme } = createAppTheme({
      surface: { overlay: { fill: overlayFill } },
    })
    render(
      <ThemeProvider theme={theme}>
        <Dialog open>dialog body</Dialog>
      </ThemeProvider>,
    )
    const paper = document.querySelector(`.${dialogClasses.paper}`)
    expect(paper).not.toBeNull()
    const carriers = classesDeclaringBackground(
      emittedStyleText(),
      overlayFill,
    )
    expect(
      carriers.some((name) => (paper as Element).classList.contains(name)),
    ).toBe(true)
  })

  it('gives a permanent drawer the container surface and a temporary one the overlay surface', () => {
    const containerFill = '#345678'
    const overlayFill = '#456789'
    const { theme } = createAppTheme({
      surface: {
        container: { fill: containerFill },
        overlay: { fill: overlayFill },
      },
    })
    const { unmount } = render(
      <ThemeProvider theme={theme}>
        <Drawer variant="permanent" open>
          permanent drawer
        </Drawer>
      </ThemeProvider>,
    )
    const permanentPaper = document.querySelector(`.${drawerClasses.paper}`) as Element
    const css = emittedStyleText()
    expect(
      classesDeclaringBackground(css, containerFill).some((name) =>
        permanentPaper.classList.contains(name),
      ),
    ).toBe(true)
    expect(
      classesDeclaringBackground(css, overlayFill).some((name) =>
        permanentPaper.classList.contains(name),
      ),
    ).toBe(false)
    unmount()

    render(
      <ThemeProvider theme={theme}>
        <Drawer variant="temporary" open>
          temporary drawer
        </Drawer>
      </ThemeProvider>,
    )
    const temporaryPaper = document.querySelector(`.${drawerClasses.paper}`) as Element
    const temporaryCss = emittedStyleText()
    expect(
      classesDeclaringBackground(temporaryCss, overlayFill).some((name) =>
        temporaryPaper.classList.contains(name),
      ),
    ).toBe(true)
    expect(
      classesDeclaringBackground(temporaryCss, containerFill).some((name) =>
        temporaryPaper.classList.contains(name),
      ),
    ).toBe(false)
  })

  it('runs a standing drawer edge to edge with one divider, not a card rim', () => {
    const { theme } = createAppTheme({
      surface: {
        container: { fill: '#345678', borderColor: '#abcdef', borderWidth: 2 },
        overlay: { fill: '#456789', borderWidth: 1 },
      },
    })
    const { unmount } = render(
      <ThemeProvider theme={theme}>
        <Drawer variant="permanent" open>
          permanent drawer
        </Drawer>
      </ThemeProvider>,
    )
    const permanent = getComputedStyle(
      document.querySelector(`.${drawerClasses.paper}`) as Element,
    )
    expect(permanent.borderRadius).toBe('0px')
    expect(permanent.borderRightWidth).toBe('2px')
    expect(permanent.borderTopWidth).toBe('0px')
    expect(permanent.borderLeftWidth).toBe('0px')
    expect(permanent.borderBottomWidth).toBe('0px')
    unmount()

    render(
      <ThemeProvider theme={theme}>
        <Drawer variant="temporary" open>
          temporary drawer
        </Drawer>
      </ThemeProvider>,
    )
    const temporary = getComputedStyle(
      document.querySelector(`.${drawerClasses.paper}`) as Element,
    )
    expect(temporary.borderTopWidth).toBe('1px')
    expect(temporary.borderRightWidth).toBe('1px')
  })
})

describe('tooltip text color', () => {
  for (const preset of themePresets) {
    for (const mode of ['light', 'dark'] as const) {
      it(`keeps the tooltip text at 4.5:1 on its surface (${preset.id}, ${mode})`, () => {
        const { theme } = createAppTheme(preset.tokens, undefined, mode)
        render(
          <ThemeProvider theme={theme}>
            <Tooltip open title="Reason the action is unavailable">
              <button type="button">anchor</button>
            </Tooltip>
          </ThemeProvider>,
        )
        const tooltip = document.querySelector(
          `.${tooltipClasses.tooltip}`,
        ) as HTMLElement
        const style = getComputedStyle(tooltip)
        const text = parseColor(style.color)
        const fill = parseColor(style.backgroundColor)
        const canvas = deepMerge(defaultTokens, preset.tokens).color.background.canvas
        const backdrops = [
          parseColor(theme.surface.page.fill),
          ...(canvas === undefined
            ? []
            : [parseColor(canvas[mode].from), parseColor(canvas[mode].to)]),
        ]
        const worst = Math.min(
          ...backdrops.map((backdrop) =>
            contrastRatio(text, compositeOver(fill, backdrop)),
          ),
        )
        expect(worst, `${preset.id}: ${mode} mode`).toBeGreaterThanOrEqual(
          MIN_BODY_CONTRAST,
        )
      })
    }
  }
})

describe('dark-mode surface fields', () => {
  it('takes the fill, alpha and backdrop filter from the dark fields in dark mode only', () => {
    const tokens: TokensOverride = {
      surface: {
        overlay: {
          fill: '#111111',
          fillDark: '#FFFFFF',
          opacity: 0.6,
          opacityDark: 0.1,
          backdropFilter: 'blur(4px) saturate(180%)',
          backdropFilterDark: 'blur(4px) saturate(120%)',
        },
      },
    }
    const light = createAppTheme(tokens).theme.surface.overlay
    const dark = createAppTheme(tokens, undefined, 'dark').theme.surface.overlay
    expect(light.fill).toBe('rgba(17, 17, 17, 0.6)')
    expect(light.backdropFilter).toBe('blur(4px) saturate(180%)')
    expect(dark.fill).toBe('rgba(255, 255, 255, 0.1)')
    expect(dark.backdropFilter).toBe('blur(4px) saturate(120%)')
  })

  it('falls back field by field to the shared field, then to the inherited slot', () => {
    const fillOnly = createAppTheme(
      { surface: { container: { opacity: 0.5, fillDark: '#E0E7FF' } } },
      undefined,
      'dark',
    ).theme
    expect(fillOnly.surface.container.fill).toBe('rgba(224, 231, 255, 0.5)')

    const alphaOnly: TokensOverride = { surface: { page: { opacityDark: 0.2 } } }
    expect(createAppTheme(alphaOnly, undefined, 'dark').theme.surface.page.fill).toBe(
      'rgba(34, 39, 43, 0.2)',
    )
    const light = createAppTheme(alphaOnly).theme
    expect(light.surface.page.fill).toBe(light.palette.background.default)

    const sharedFill = createAppTheme(
      { surface: { overlay: { fill: '#111111' } } },
      undefined,
      'dark',
    ).theme
    expect(sharedFill.surface.overlay.fill).toBe(defaultTokens.surface.overlay.fillDark)

    const filterShared = createAppTheme(
      { surface: { overlay: { backdropFilter: 'blur(8px)' } } },
      undefined,
      'dark',
    ).theme
    expect(filterShared.surface.overlay.backdropFilter).toBe('blur(8px)')
  })

  it('drops MUI’s dark tint on every shipped preset’s raised roles and leaves the backdrop to glass alone', () => {
    for (const preset of themePresets) {
      const light = createAppTheme(preset.tokens).theme
      const dark = createAppTheme(preset.tokens, undefined, 'dark').theme
      for (const role of ['page', 'container', 'overlay', 'header'] as const) {
        expect('elevationOverlay' in light.surface[role], `${preset.id} light ${role}`).toBe(false)
      }
      expect('elevationOverlay' in dark.surface.page, `${preset.id} dark page`).toBe(false)
      for (const role of ['container', 'overlay'] as const) {
        expect(dark.surface[role].elevationOverlay, `${preset.id} dark ${role}`).toBe(false)
      }
      if (preset.id !== 'glass') {
        expect(light.surface.backdrop, `${preset.id} light`).toBeUndefined()
        expect(dark.surface.backdrop, `${preset.id} dark`).toBeUndefined()
      }
    }
  })
})

/** The `MuiBackdrop` root override evaluated for one backdrop. */
function backdropRootStyle(theme: Theme, invisible: boolean): unknown {
  const root = theme.components?.MuiBackdrop?.styleOverrides?.root
  if (typeof root !== 'function') {
    return root ?? {}
  }
  const call = root as unknown as (props: {
    theme: Theme
    ownerState: { invisible: boolean; open: boolean }
  }) => unknown
  return call({ theme, ownerState: { invisible, open: true } })
}

describe('modal backdrop', () => {
  const backdrop: TokensOverride = {
    surface: {
      backdrop: {
        color: 'rgba(1, 2, 3, 0.2)',
        colorDark: 'rgba(4, 5, 6, 0.6)',
        backdropFilter: 'blur(6px)',
        backdropFilterDark: 'none',
      },
    },
  }

  it('leaves theme.surface.backdrop absent when the tokens carry none', () => {
    expect(createAppTheme().theme.surface.backdrop).toBeUndefined()
    expect(createAppTheme(undefined, undefined, 'dark').theme.surface.backdrop).toBeUndefined()
  })

  it('resolves the backdrop color and filter per mode', () => {
    expect(createAppTheme(backdrop).theme.surface.backdrop).toEqual({
      color: 'rgba(1, 2, 3, 0.2)',
      backdropFilter: 'blur(6px)',
    })
    expect(createAppTheme(backdrop, undefined, 'dark').theme.surface.backdrop).toEqual({
      color: 'rgba(4, 5, 6, 0.6)',
      backdropFilter: 'none',
    })
  })

  it('falls back to the shared backdrop fields in dark mode and leaves an unset one absent', () => {
    const shared: TokensOverride = { surface: { backdrop: { color: 'rgba(1, 2, 3, 0.2)' } } }
    expect(createAppTheme(shared, undefined, 'dark').theme.surface.backdrop).toEqual({
      color: 'rgba(1, 2, 3, 0.2)',
    })
  })

  it('emits no backdrop declaration without a backdrop token or for an invisible backdrop', () => {
    for (const mode of ['light', 'dark'] as const) {
      const plain = createAppTheme(undefined, undefined, mode).theme
      expect(backdropRootStyle(plain, false), mode).toEqual({})
      expect(backdropRootStyle(plain, true), mode).toEqual({})
      const tokened = createAppTheme(backdrop, undefined, mode).theme
      expect(backdropRootStyle(tokened, true), mode).toEqual({})
    }
  })

  it('paints the token color and filter on a dialog backdrop', () => {
    const { theme } = createAppTheme(backdrop)
    render(
      <ThemeProvider theme={theme}>
        <Dialog open>dialog body</Dialog>
      </ThemeProvider>,
    )
    const style = getComputedStyle(document.querySelector(`.${backdropClasses.root}`) as Element)
    expect(style.backgroundColor).toBe('rgba(1, 2, 3, 0.2)')
    expect(style.getPropertyValue('backdrop-filter')).toBe('blur(6px)')
  })

  it('leaves a menu backdrop invisible: neither tinted nor filtered', () => {
    const { theme } = createAppTheme(backdrop)
    render(
      <ThemeProvider theme={theme}>
        <Menu open anchorReference="anchorPosition" anchorPosition={{ top: 0, left: 0 }}>
          <MenuItem>menu item</MenuItem>
        </Menu>
      </ThemeProvider>,
    )
    const element = document.querySelector(`.${backdropClasses.invisible}`) as Element
    expect(element).not.toBeNull()
    const css = emittedStyleText()
    for (const declaration of ['background-color:rgba(1, 2, 3, 0.2)', 'backdrop-filter']) {
      expect(
        classesDeclaring(css, declaration).some((name) => element.classList.contains(name)),
        declaration,
      ).toBe(false)
    }
  })

  it('keeps MUI’s own dialog backdrop without a backdrop token', () => {
    const { theme } = createAppTheme()
    render(
      <ThemeProvider theme={theme}>
        <Dialog open>dialog body</Dialog>
      </ThemeProvider>,
    )
    const element = document.querySelector(`.${backdropClasses.root}`) as Element
    expect(getComputedStyle(element).backgroundColor).toBe('rgba(0, 0, 0, 0.5)')
    expect(
      classesDeclaring(emittedStyleText(), 'backdrop-filter').some((name) =>
        element.classList.contains(name),
      ),
    ).toBe(false)
  })
})

describe('MUI dark elevation overlay', () => {
  const darkFilled: TokensOverride = {
    surface: {
      container: { fillDark: '#FFFFFF', opacityDark: 0.07 },
      overlay: { fillDark: '#FFFFFF', opacityDark: 0.1 },
    },
  }

  function paperDropsOverlay(paper: Element): boolean {
    return getComputedStyle(paper).backgroundImage === 'none'
  }

  interface PaperProbe {
    /** The paper's computed `background-image` is `none`. */
    readonly drops: boolean
    /** A class on the paper declares `background-image: none`. */
    readonly resets: boolean
    /** The paper's inline `--Paper-overlay`, empty when MUI set none. */
    readonly overlay: string
  }

  function renderOverlays(theme: Theme): Record<string, PaperProbe> {
    const papers: Record<string, PaperProbe> = {}
    const cases = [
      ['dialog', <Dialog key="dialog" open>dialog body</Dialog>, dialogClasses.paper],
      [
        'temporary drawer',
        <Drawer key="drawer" variant="temporary" open>
          drawer body
        </Drawer>,
        drawerClasses.paper,
      ],
      [
        'menu',
        <Menu key="menu" open anchorReference="anchorPosition" anchorPosition={{ top: 0, left: 0 }}>
          <MenuItem>menu item</MenuItem>
        </Menu>,
        menuClasses.paper,
      ],
      [
        'popover',
        <Popover
          key="popover"
          open
          anchorReference="anchorPosition"
          anchorPosition={{ top: 0, left: 0 }}
        >
          popover body
        </Popover>,
        popoverClasses.paper,
      ],
    ] as const
    for (const [label, element, paperClass] of cases) {
      const { unmount } = render(<ThemeProvider theme={theme}>{element}</ThemeProvider>)
      const paper = document.querySelector(`.${paperClass}`) as HTMLElement
      papers[label] = {
        drops: paperDropsOverlay(paper),
        resets: classesDeclaring(emittedStyleText(), 'background-image:none').some((name) =>
          paper.classList.contains(name),
        ),
        overlay: paper.style.getPropertyValue('--Paper-overlay'),
      }
      unmount()
    }
    return papers
  }

  const OVERLAY_PAPERS = ['dialog', 'temporary drawer', 'menu', 'popover'] as const

  it('drops the overlay on dialog, temporary drawer, menu and popover papers when the overlay role gives a dark fill', () => {
    const { theme } = createAppTheme(darkFilled, undefined, 'dark')
    expect(theme.surface.overlay.elevationOverlay).toBe(false)
    const papers = renderOverlays(theme)
    for (const label of OVERLAY_PAPERS) {
      expect(papers[label]?.drops, label).toBe(true)
    }
  })

  it('drops the overlay on the app bar when the container role gives a dark fill', () => {
    const { theme } = createAppTheme(darkFilled, undefined, 'dark')
    expect(theme.surface.container.elevationOverlay).toBe(false)
    render(
      <ThemeProvider theme={theme}>
        <AppBar position="static" color="inherit">
          app bar
        </AppBar>
      </ThemeProvider>,
    )
    expect(paperDropsOverlay(screen.getByRole('banner'))).toBe(true)
  })

  it('decides per role: the overlay papers drop the tint while a container without a dark fill keeps it', () => {
    const theme = darkThemeWithSurface({
      ...BARE_SURFACE,
      overlay: { fillDark: '#FFFFFF', opacityDark: 0.1 },
    })
    expect('elevationOverlay' in theme.surface.container).toBe(false)
    const papers = renderOverlays(theme)
    for (const label of OVERLAY_PAPERS) {
      expect(papers[label]?.drops, label).toBe(true)
    }
    render(
      <ThemeProvider theme={theme}>
        <AppBar position="static" color="inherit">
          app bar
        </AppBar>
      </ThemeProvider>,
    )
    expect(paperDropsOverlay(screen.getByRole('banner'))).toBe(false)
  })

  it('keeps MUI’s overlay where the role gives no dark fill', () => {
    for (const surface of [BARE_SURFACE, { ...BARE_SURFACE, overlay: { opacity: 0.44 } }]) {
      const theme = darkThemeWithSurface(surface)
      expect('elevationOverlay' in theme.surface.overlay).toBe(false)
      const papers = renderOverlays(theme)
      for (const label of OVERLAY_PAPERS) {
        expect(papers[label]?.drops, label).toBe(false)
        expect(papers[label]?.overlay, label).toContain('linear-gradient')
      }
    }
  })

  it('emits no overlay reset in light mode, where MUI paints no overlay', () => {
    const { theme } = createAppTheme(darkFilled)
    expect('elevationOverlay' in theme.surface.overlay).toBe(false)
    expect('elevationOverlay' in theme.surface.container).toBe(false)
    const papers = renderOverlays(theme)
    for (const label of OVERLAY_PAPERS) {
      expect(papers[label]?.resets, label).toBe(false)
    }
  })
})

/** The outlined-card variant style the theme paints, evaluated for `theme`. */
function outlinedCardStyle(theme: Theme): Record<string, unknown> {
  const variant = theme.components?.MuiCard?.variants?.find(
    (entry) => (entry.props as { variant?: string }).variant === 'outlined',
  )
  const style = variant?.style
  return (typeof style === 'function' ? style({ theme } as never) : (style ?? {})) as Record<
    string,
    unknown
  >
}

const NESTED_SELECTOR =
  '.MuiCard-root.MuiPaper-outlined &, .MuiDialog-paper &, .MuiDrawer-paper &, .MuiPopover-paper &'

const REDUCED = '@media (prefers-reduced-transparency: reduce)'
const NO_PREFERENCE = '@media (prefers-reduced-transparency: no-preference)'

describe('surface sheen', () => {
  const sheen: TokensOverride = {
    surface: {
      container: {
        elevation: 2,
        sheen: { rim: '#FFFFFF', shade: '#000000', gloss: 'rgba(255, 255, 255, 0.5)' },
        sheenDark: { rim: '#EEEEEE' },
      },
    },
  }

  it('resolves the sheen for the mode, the dark sheen replacing the shared one, and leaves it absent without one', () => {
    expect(createAppTheme(sheen).theme.surface.container.sheen).toEqual({
      rim: '#FFFFFF',
      shade: '#000000',
      gloss: 'rgba(255, 255, 255, 0.5)',
    })
    expect(createAppTheme(sheen, undefined, 'dark').theme.surface.container.sheen).toEqual({
      rim: '#EEEEEE',
    })
    expect('sheen' in createAppTheme().theme.surface.container).toBe(false)
  })

  it('paints the gloss over the fill and the rim and shade before the elevation shadow', () => {
    const { theme } = createAppTheme(sheen)
    const style = outlinedCardStyle(theme)
    expect(style.backgroundImage).toBe(
      'linear-gradient(180deg, rgba(255, 255, 255, 0.5), transparent 50%)',
    )
    expect(style.boxShadow).toBe(
      `inset 0 1px 0 0 #FFFFFF, inset 0 -1px 0 0 #000000, ${theme.shadows[2]}`,
    )
  })

  it('paints the glow as a soft inset layer after the rim and shade, and drops it with them when transparency is reduced', () => {
    const glowing: TokensOverride = {
      surface: {
        container: {
          fillDark: '#FFFFFF',
          opacityDark: 0.1,
          elevation: 2,
          sheenDark: { rim: '#EEEEEE', shade: '#000000', glow: 'rgba(0, 255, 255, 0.1)' },
        },
      },
    }
    const { theme } = createAppTheme(glowing, undefined, 'dark')
    expect(theme.surface.container.sheen?.glow).toBe('rgba(0, 255, 255, 0.1)')
    const style = outlinedCardStyle(theme)
    expect(style.boxShadow).toBe(
      `inset 0 1px 0 0 #EEEEEE, inset 0 -1px 0 0 #000000, inset 0 0 12px 0 rgba(0, 255, 255, 0.1), ${theme.shadows[2]}`,
    )
    expect((style[REDUCED] as Record<string, unknown>).boxShadow).toBe(theme.shadows[2])
    const glowOnly = createAppTheme(
      { surface: { container: { elevation: 0, sheen: { glow: '#00FFFF' } } } },
    ).theme
    expect(outlinedCardStyle(glowOnly).boxShadow).toBe('inset 0 0 12px 0 #00FFFF')
  })

  it('draws the rim alone at elevation 0 and no rim on a role without an elevation', () => {
    const flat = createAppTheme({
      surface: { container: { elevation: 0, sheen: { rim: '#FFFFFF' } } },
    }).theme
    expect(outlinedCardStyle(flat).boxShadow).toBe('inset 0 1px 0 0 #FFFFFF')
    const loose = createAppTheme({ surface: { container: { sheen: { rim: '#FFFFFF' } } } }).theme
    expect('boxShadow' in outlinedCardStyle(loose)).toBe(false)
  })

  it('paints the gloss in place of MUI’s dark tint on an overlay paper', () => {
    const { theme } = createAppTheme(
      {
        surface: {
          overlay: {
            fillDark: '#FFFFFF',
            opacityDark: 0.1,
            sheenDark: { gloss: 'rgba(255, 255, 255, 0.2)' },
          },
        },
      },
      undefined,
      'dark',
    )
    render(
      <ThemeProvider theme={theme}>
        <Dialog open>dialog body</Dialog>
      </ThemeProvider>,
    )
    const paper = document.querySelector(`.${dialogClasses.paper}`) as HTMLElement
    const css = emittedStyleText().replace(/@media[^{]*\{(?:[^{}]*\{[^{}]*\})*\s*\}/g, '')
    const glossed = classesDeclaring(
      css,
      'background-image:linear-gradient(180deg, rgba(255, 255, 255, 0.2), transparent 50%)',
    )
    expect(glossed.some((name) => paper.classList.contains(name))).toBe(true)
    const reset = classesDeclaring(css, 'background-image:none')
    expect(reset.some((name) => paper.classList.contains(name))).toBe(false)
  })
})

describe('nested card', () => {
  const nested: TokensOverride = {
    surface: {
      container: {
        fill: '#FFFFFF',
        opacity: 0.5,
        borderColor: '#123456',
        backdropFilter: 'blur(8px)',
        elevation: 2,
      },
      nested: { opacity: 0.8, elevation: 0 },
    },
  }

  it('resolves the nested card from the container role, without a backdrop filter', () => {
    expect(createAppTheme(nested).theme.surface.nested).toEqual({
      fill: 'rgba(255, 255, 255, 0.8)',
      borderColor: '#123456',
      borderWidth: 1,
      elevation: 0,
      solidFill: '#FEFEFE',
    })
    expect('nested' in createAppTheme().theme.surface).toBe(false)
  })

  it('paints it on an outlined card inside a raised surface and drops the backdrop filter there', () => {
    const { theme } = createAppTheme(nested)
    expect(outlinedCardStyle(theme)[NESTED_SELECTOR]).toEqual({
      backgroundColor: 'rgba(255, 255, 255, 0.8)',
      borderColor: '#123456',
      borderStyle: 'solid',
      borderWidth: 1,
      boxShadow: 'none',
      backdropFilter: 'none',
      [REDUCED]: { backgroundColor: '#FEFEFE' },
    })
    render(
      <ThemeProvider theme={theme}>
        <Card variant="outlined">
          outer
          <Card variant="outlined">inner</Card>
        </Card>
      </ThemeProvider>,
    )
    expect(getComputedStyle(screen.getByText('inner')).backgroundColor).toBe(
      'rgba(255, 255, 255, 0.8)',
    )
    expect(getComputedStyle(screen.getByText('outer')).backgroundColor).toBe(
      'rgba(255, 255, 255, 0.5)',
    )
  })

  function renderedRadii(tokens: TokensOverride): { inner: string; outer: string } {
    render(
      <ThemeProvider theme={createAppTheme(tokens).theme}>
        <Card variant="outlined">
          outer
          <Card variant="outlined">inner</Card>
        </Card>
      </ThemeProvider>,
    )
    const radiusOf = (text: string) => getComputedStyle(screen.getByText(text)).borderRadius
    return { inner: radiusOf('inner'), outer: radiusOf('outer') }
  }

  it('rounds it at shape.nestedRadius while the outer card keeps borderRadius', () => {
    expect(renderedRadii({ ...nested, shape: { nestedRadius: 5 } })).toEqual({
      inner: '5px',
      outer: '8px',
    })
  })

  it('rounds it at shape.nestedRadius without a nested surface role', () => {
    const { theme } = createAppTheme({ shape: { nestedRadius: 5 } })
    expect(outlinedCardStyle(theme)[NESTED_SELECTOR]).toEqual({ borderRadius: 5 })
  })

  it('rounds it like the outer card when the tokens omit nestedRadius', () => {
    expect(NESTED_SELECTOR in outlinedCardStyle(createAppTheme().theme)).toBe(false)
    expect(renderedRadii(nested)).toEqual({ inner: '8px', outer: '8px' })
  })
})

describe('reduced transparency and edge refraction', () => {
  const glassy: TokensOverride = {
    color: {
      background: {
        canvas: {
          light: { from: '#000000', to: '#FFFFFF' },
          dark: { from: '#000000', to: '#FFFFFF' },
        },
      },
    },
    surface: {
      container: {
        fill: '#FFFFFF',
        opacity: 0.5,
        backdropFilter: 'blur(8px)',
        elevation: 2,
        refraction: 6,
        sheen: { rim: '#FFFFFF', gloss: 'rgba(255, 255, 255, 0.4)' },
      },
      nested: { fill: '#000000', opacity: 0.5 },
      backdrop: { color: 'rgba(0, 0, 0, 0.2)', backdropFilter: 'blur(6px)' },
    },
  }

  it('resolves a solid fill over the first canvas stop and keeps the refraction only beside a backdrop filter', () => {
    const { surface } = createAppTheme(glassy).theme
    expect(surface.container.solidFill).toBe('#808080')
    expect(surface.container.refraction).toBe(6)
    expect(surface.nested?.solidFill).toBe('#404040')
    expect('refraction' in (surface.nested ?? {})).toBe(false)
    const bare = createAppTheme({ surface: { overlay: { refraction: 6 } } }).theme.surface.overlay
    expect('refraction' in bare).toBe(false)
    expect('solidFill' in bare).toBe(false)
  })

  it('paints the solid fill with no filter, gloss or rim under prefers-reduced-transparency: reduce', () => {
    const { theme } = createAppTheme(glassy)
    const card = outlinedCardStyle(theme)
    expect(card[REDUCED]).toEqual({
      backgroundColor: '#808080',
      backdropFilter: 'none',
      backgroundImage: 'none',
      boxShadow: theme.shadows[2],
    })
    expect((card[NESTED_SELECTOR] as Record<string, unknown>)[REDUCED]).toEqual({
      backgroundColor: '#404040',
      backgroundImage: 'none',
      boxShadow: theme.shadows[2],
    })
    const bar = theme.components?.MuiAppBar?.styleOverrides?.root as (props: {
      theme: Theme
    }) => Record<string, unknown>
    expect(bar({ theme })[REDUCED]).toEqual({ backgroundColor: '#808080', backdropFilter: 'none' })
    expect(backdropRootStyle(theme, false)).toMatchObject({ [REDUCED]: { backdropFilter: 'none' } })
  })

  it('layers the refraction after the backdrop filter while its filter is on the page and transparency is not reduced', () => {
    const { theme } = createAppTheme(glassy)
    const refracted = {
      '*:where(:root:has(#speed-refraction-6)) &': {
        backdropFilter: 'blur(8px) url(#speed-refraction-6)',
      },
    }
    expect(outlinedCardStyle(theme)[NO_PREFERENCE]).toEqual(refracted)
    const bar = theme.components?.MuiAppBar?.styleOverrides?.root as (props: {
      theme: Theme
    }) => Record<string, unknown>
    expect(bar({ theme })[NO_PREFERENCE]).toEqual(refracted)
    const card = renderCard(glassy)
    const carrier = card.className.split(' ').find((name) => name.startsWith('css-'))
    expect(emittedStyleText().replace(/\s+/g, ' ')).toContain(
      `*:where(:root:has(#speed-refraction-6)) .${carrier}`,
    )
  })
})

describe('presets without the glass surface fields', () => {
  it('resolve and paint every preset but glass as before', () => {
    const roleKeys = ['fill', 'borderColor', 'borderWidth', 'elevation', 'backdropFilter', 'elevationOverlay']
    for (const preset of themePresets.filter(({ id }) => id !== 'glass')) {
      for (const mode of ['light', 'dark'] as const) {
        const { theme } = createAppTheme(preset.tokens, undefined, mode)
        const label = `${preset.id} ${mode}`
        expect(Object.keys(theme.surface).sort(), label).toEqual([
          'container',
          'header',
          'overlay',
          'page',
        ])
        for (const role of ['page', 'container', 'overlay', 'header'] as const) {
          for (const key of Object.keys(theme.surface[role])) {
            expect(roleKeys, `${label} ${role}`).toContain(key)
          }
        }
        expect(Object.keys(outlinedCardStyle(theme)).sort(), label).toEqual([
          'backgroundColor',
          'borderColor',
          'borderStyle',
          'borderWidth',
        ])
        const bar = theme.components?.MuiAppBar?.styleOverrides?.root as (props: {
          theme: Theme
        }) => Record<string, unknown>
        expect(Object.keys(bar({ theme })).filter((key) => /[@&]/.test(key)), label).toEqual([])
      }
    }
  })
})

describe('component map merge', () => {
  it('keeps every touch-floor override alongside the surface overrides', () => {
    const merged = mergeThemeComponents(touchFloorComponents, surfaceComponents)
    const buttonRoot = merged?.MuiButton?.styleOverrides?.root as
      | Record<string, unknown>
      | undefined
    expect(buttonRoot?.[POINTER_COARSE_QUERY]).toMatchObject({
      minWidth: TOUCH_TARGET_MIN_PX,
      minHeight: TOUCH_TARGET_MIN_PX,
    })
    expect(merged?.MuiCard).toEqual(surfaceComponents?.MuiCard)
    expect(merged?.MuiTableCell).toEqual(surfaceComponents?.MuiTableCell)
  })

  it('merges two sources at the same slot instead of replacing it', () => {
    const merged = mergeThemeComponents(
      { MuiCard: { styleOverrides: { root: { color: 'red' } } } },
      { MuiCard: { styleOverrides: { root: { backgroundColor: 'blue' } } } },
    )
    expect(merged?.MuiCard?.styleOverrides?.root).toEqual({
      color: 'red',
      backgroundColor: 'blue',
    })
  })

  it('composes two style callbacks at the same slot', () => {
    const merged = mergeThemeComponents(
      { MuiCard: { styleOverrides: { root: () => ({ color: 'red' }) } } },
      {
        MuiCard: {
          styleOverrides: { root: () => ({ backgroundColor: 'blue' }) },
        },
      },
    )
    const root = merged?.MuiCard?.styleOverrides?.root as
      | ((props: unknown) => unknown)
      | undefined
    expect(root?.({})).toEqual([{ color: 'red' }, { backgroundColor: 'blue' }])
  })

  it('concatenates theme variants declared by different sources', () => {
    const merged = mergeThemeComponents(
      { MuiCard: { variants: [{ props: { variant: 'outlined' }, style: {} }] } },
      { MuiCard: { variants: [{ props: { variant: 'elevation' }, style: {} }] } },
    )
    expect(merged?.MuiCard?.variants).toHaveLength(2)
  })
})

/** The paper style the theme paints on `component`, evaluated for `theme`. */
function paperStyle(theme: Theme, component: 'MuiAutocomplete' | 'MuiPopover'): Record<string, unknown> {
  const paper = theme.components?.[component]?.styleOverrides?.paper
  return (typeof paper === 'function' ? paper({ theme } as never) : (paper ?? {})) as Record<
    string,
    unknown
  >
}

describe('autocomplete paper', () => {
  it('paints the popover face, with the popover elevation where the overlay role gives none', () => {
    for (const mode of ['light', 'dark'] as const) {
      const { theme } = createAppTheme(undefined, undefined, mode)
      expect(theme.surface.overlay.elevation, mode).toBeUndefined()
      expect(paperStyle(theme, 'MuiAutocomplete'), mode).toEqual({
        ...paperStyle(theme, 'MuiPopover'),
        boxShadow: theme.shadows[8],
      })
    }
  })

  it('takes the overlay role whole where it gives an elevation, glass included', () => {
    const glass = themePresets.find(({ id }) => id === 'glass')
    for (const mode of ['light', 'dark'] as const) {
      const { theme } = createAppTheme(glass?.tokens, undefined, mode)
      const style = paperStyle(theme, 'MuiAutocomplete')
      expect(style, mode).toEqual(paperStyle(theme, 'MuiPopover'))
      expect(style.backgroundColor, mode).toBe(theme.surface.overlay.fill)
      expect(style.backdropFilter, mode).toBe(theme.surface.overlay.backdropFilter)
    }
  })
})

const POPOVER_AND_AUTOCOMPLETE_PAPER = '.MuiPopover-paper &, .MuiAutocomplete-paper &'

const TRANSPARENT = 'rgba(0, 0, 0, 0)'

type GroupHeadingSlot = 'listSubheader' | 'autocompleteGroupLabel'

/** The group heading style the theme paints in `slot`, evaluated for `theme`. */
function groupHeadingStyle(theme: Theme, slot: GroupHeadingSlot): Record<string, unknown> {
  const override =
    slot === 'listSubheader'
      ? theme.components?.MuiListSubheader?.styleOverrides?.root
      : theme.components?.MuiAutocomplete?.styleOverrides?.groupLabel
  const style = (typeof override === 'function' ? override({ theme } as never) : (override ?? {})) as Record<
    string,
    unknown
  >
  return slot === 'listSubheader'
    ? ((style[POPOVER_AND_AUTOCOMPLETE_PAPER] ?? {}) as Record<string, unknown>)
    : style
}

const GROUP_HEADING_SLOTS: readonly GroupHeadingSlot[] = ['listSubheader', 'autocompleteGroupLabel']

function presetTheme(id: string, mode: 'light' | 'dark') {
  return createAppTheme(themePresets.find((preset) => preset.id === id)?.tokens, undefined, mode)
}

describe('group heading inside an overlay paper', () => {
  it('is static and transparent on the translucent glass overlay', () => {
    for (const mode of ['light', 'dark'] as const) {
      const { theme } = presetTheme('glass', mode)
      for (const slot of GROUP_HEADING_SLOTS) {
        const style = groupHeadingStyle(theme, slot)
        expect(style, `${mode} ${slot}`).toEqual({ position: 'static', backgroundColor: 'transparent' })
      }
    }
  })

  for (const id of ['classic', 'ascii']) {
    it(`keeps sticking and takes the overlay fill on the opaque ${id} overlay`, () => {
      for (const mode of ['light', 'dark'] as const) {
        const { theme } = presetTheme(id, mode)
        for (const slot of GROUP_HEADING_SLOTS) {
          const style = groupHeadingStyle(theme, slot)
          expect(style, `${mode} ${slot}`).toEqual({ backgroundColor: theme.surface.overlay.fill })
        }
      }
    })
  }

  it('matches the dark classic overlay rather than the page paper color', () => {
    const { theme } = presetTheme('classic', 'dark')
    for (const slot of GROUP_HEADING_SLOTS) {
      const { backgroundColor } = groupHeadingStyle(theme, slot)
      expect(backgroundColor).toBe('#313840')
      expect(backgroundColor).not.toBe(theme.palette.background.paper)
    }
  })

  it('reads the overlay surface signal, not the preset id', () => {
    const base = presetTheme('classic', 'dark')
    const translucent = darkThemeWithSurface({
      ...base.tokens.surface,
      overlay: { ...base.tokens.surface.overlay, opacityDark: 0.5, backdropFilterDark: 'blur(8px)' },
    })
    for (const slot of GROUP_HEADING_SLOTS) {
      expect(groupHeadingStyle(translucent, slot), slot).toEqual({
        position: 'static',
        backgroundColor: 'transparent',
      })
    }

    const glass = presetTheme('glass', 'dark')
    const opaque = darkThemeWithSurface({
      ...glass.tokens.surface,
      overlay: {
        ...glass.tokens.surface.overlay,
        opacity: undefined,
        opacityDark: undefined,
        backdropFilter: undefined,
        backdropFilterDark: undefined,
      },
    })
    for (const slot of GROUP_HEADING_SLOTS) {
      expect(groupHeadingStyle(opaque, slot), slot).toEqual({
        backgroundColor: opaque.surface.overlay.fill,
      })
    }
  })

  function renderGroupedAutocomplete(theme: Theme): void {
    render(
      <ThemeProvider theme={theme}>
        <Autocomplete
          open
          disablePortal
          options={['alpha', 'beta']}
          groupBy={(option) => option.slice(0, 1)}
          renderInput={(params) => <TextField {...params} label="pick" />}
        />
      </ThemeProvider>,
    )
  }

  function renderMenuSubheader(theme: Theme): void {
    render(
      <ThemeProvider theme={theme}>
        <Menu open anchorEl={document.body} disablePortal>
          <ListSubheader>section</ListSubheader>
          <MenuItem>item</MenuItem>
        </Menu>
      </ThemeProvider>,
    )
  }

  it('paints the group label of an open autocomplete from the overlay surface', () => {
    const glass = presetTheme('glass', 'dark').theme
    renderGroupedAutocomplete(glass)
    const label = document.querySelector('.MuiAutocomplete-groupLabel')
    expect(label).not.toBeNull()
    expect(getComputedStyle(label as Element).position).toBe('static')
    expect(getComputedStyle(label as Element).backgroundColor).toBe(TRANSPARENT)
  })

  it('keeps the group label of an open autocomplete sticking on an opaque overlay', () => {
    const { theme } = presetTheme('classic', 'dark')
    renderGroupedAutocomplete(theme)
    const label = document.querySelector('.MuiAutocomplete-groupLabel')
    expect(label).not.toBeNull()
    expect(getComputedStyle(label as Element).position).toBe('sticky')
    expect(getComputedStyle(label as Element).backgroundColor).toBe(
      normalizedColor(theme.surface.overlay.fill),
    )
  })

  it('paints a list subheader inside a menu from the overlay surface', () => {
    const glass = presetTheme('glass', 'dark').theme
    renderMenuSubheader(glass)
    const heading = screen.getByText('section')
    expect(getComputedStyle(heading).position).toBe('static')
    expect(getComputedStyle(heading).backgroundColor).toBe(TRANSPARENT)
  })

  it('keeps a list subheader inside a menu sticking on an opaque overlay', () => {
    const { theme } = presetTheme('classic', 'dark')
    renderMenuSubheader(theme)
    const heading = screen.getByText('section')
    expect(getComputedStyle(heading).position).toBe('sticky')
    expect(getComputedStyle(heading).backgroundColor).toBe(normalizedColor(theme.surface.overlay.fill))
  })
})

/** The standard alert style the theme paints for `severity`, evaluated for `theme`. */
function alertStandardStyle(theme: Theme, severity: AlertColor): Record<string, unknown> {
  const standard = theme.components?.MuiAlert?.styleOverrides?.standard
  const ownerState = { severity, variant: 'standard' }
  return (
    typeof standard === 'function' ? standard({ theme, ownerState } as never) : (standard ?? {})
  ) as Record<string, unknown>
}

describe('standard alert', () => {
  const SEVERITIES = ['error', 'warning', 'info', 'success'] as const

  it('lays a role tint over the container fill and rings it in the role, in both modes', () => {
    for (const mode of ['light', 'dark'] as const) {
      const { theme } = createAppTheme(undefined, undefined, mode)
      const { main } = theme.palette.error
      const tint = alpha(main, mode === 'light' ? 0.1 : 0.08)
      const style = alertStandardStyle(theme, 'error')
      expect(style.backgroundColor, mode).toBe(theme.surface.container.fill)
      expect(style.backgroundImage, mode).toBe(`linear-gradient(${tint}, ${tint})`)
      expect(style.boxShadow, mode).toBe(`inset 0 0 0 1px ${alpha(main, 0.4)}`)
    }
  })

  it('sets dark-mode text and icon in the role tone and leaves light-mode text to MUI', () => {
    const dark = createAppTheme(undefined, undefined, 'dark').theme
    expect(alertStandardStyle(dark, 'info')).toMatchObject({
      color: dark.palette.info.main,
      '& .MuiAlert-icon': { color: dark.palette.info.main },
    })
    const light = alertStandardStyle(createAppTheme().theme, 'info')
    expect('color' in light).toBe(false)
    expect('& .MuiAlert-icon' in light).toBe(false)
  })

  it('replaces MUI’s near-black dark fill with the container surface', () => {
    const { theme } = createAppTheme(undefined, undefined, 'dark')
    render(
      <ThemeProvider theme={theme}>
        <Alert severity="info">banner</Alert>
      </ThemeProvider>,
    )
    const alert = screen.getByRole('alert')
    expect(getComputedStyle(alert).backgroundColor).toBe(normalizedColor(theme.surface.container.fill))
  })

  it('takes the container blur and solid fallback, and drops fill and blur inside a raised surface', () => {
    const glass = themePresets.find(({ id }) => id === 'glass')
    const { theme } = createAppTheme(glass?.tokens)
    const style = alertStandardStyle(theme, 'warning')
    expect(style.backdropFilter).toBe(theme.surface.container.backdropFilter)
    expect(style[REDUCED]).toEqual({
      backgroundColor: theme.surface.container.solidFill,
      backdropFilter: 'none',
    })
    expect(style[NESTED_SELECTOR]).toEqual({ backgroundColor: 'transparent', backdropFilter: 'none' })
    const plain = alertStandardStyle(createAppTheme().theme, 'warning')
    expect('backdropFilter' in plain).toBe(false)
    expect(REDUCED in plain).toBe(false)
  })

  for (const preset of themePresets) {
    it(`keeps dark-mode alert text at 4.5:1 on the tinted container and overlay (${preset.id})`, () => {
      const { theme } = createAppTheme(preset.tokens, undefined, 'dark')
      const canvas = deepMerge(defaultTokens, preset.tokens).color.background.canvas
      const backdrops = [
        parseColor(theme.surface.page.fill),
        ...(canvas === undefined ? [] : [parseColor(canvas.dark.from), parseColor(canvas.dark.to)]),
      ]
      const surfaces = [theme.surface.container.fill, theme.surface.overlay.fill].flatMap((fill) =>
        backdrops.map((backdrop) => compositeOver(parseColor(fill), backdrop)),
      )
      for (const severity of SEVERITIES) {
        const style = alertStandardStyle(theme, severity)
        const text = parseColor(String(style.color))
        const tintColor = /^linear-gradient\((rgba?\([^)]*\))/.exec(String(style.backgroundImage))
        const tint = parseColor(tintColor?.[1] ?? String(style.backgroundImage))
        const worst = Math.min(
          ...surfaces.map((surface) => contrastRatio(text, compositeOver(tint, surface))),
        )
        expect(worst, `${preset.id}: ${severity}`).toBeGreaterThanOrEqual(MIN_BODY_CONTRAST)
      }
    })
  }
})
