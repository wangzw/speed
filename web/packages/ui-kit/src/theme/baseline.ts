/**
 * The page-level baseline at the theme layer: page fill, text glow, canvas
 * gradient and spots, scrollbars, the text selection tint, text wrapping,
 * and the programmatic-landing outline rule.
 */

import { alpha } from '@mui/material/styles'
import type { CSSObject, Theme, ThemeOptions } from '@mui/material/styles'
import type { CanvasGradientTokens, SpeedTokens } from '@speed/tokens'

const PROGRAMMATIC_LANDING_SELECTOR =
  '[tabindex="-1"]:not(.MuiButtonBase-root):not(a[href], button, input, select, textarea, summary):focus'

/**
 * The scrollbar thumb's alpha of the body ink. The track is transparent, so
 * a scrolling list on a rounded or translucent paper shows the paper.
 */
const SCROLLBAR_THUMB_ALPHA = 0.4

/**
 * The selection tint's alpha of the primary role, per mode. The text keeps
 * its own color over it.
 */
const SELECTION_ALPHA = { light: 0.24, dark: 0.36 } as const

/**
 * The canvas background, spots first so each paints over the ones after
 * it. Under reduced transparency the spots drop and the gradient stays.
 */
function canvasStyle(canvas: CanvasGradientTokens): CSSObject {
  const gradient = `linear-gradient(160deg, ${canvas.from}, ${canvas.to})`
  const spots = (canvas.spots ?? []).map(
    ({ color, x, y, radius }) =>
      `radial-gradient(circle ${radius}vmax at ${x}% ${y}%, ${color}, transparent)`,
  )
  return {
    backgroundImage: [...spots, gradient].join(', '),
    backgroundAttachment: 'fixed',
    ...(spots.length === 0
      ? {}
      : { '@media (prefers-reduced-transparency: reduce)': { backgroundImage: gradient } }),
  }
}

/**
 * The theme's page baseline overrides. An absent optional token emits no
 * declaration, so rendering is unchanged until a project asks for one.
 */
export function baselineComponents(
  tokens: SpeedTokens,
  mode: 'light' | 'dark',
): ThemeOptions['components'] {
  const textGlow = tokens.typography.textGlow
  const canvas = tokens.color.background.canvas?.[mode]
  return {
    MuiCssBaseline: {
      styleOverrides: (theme: Theme): CSSObject => ({
        [PROGRAMMATIC_LANDING_SELECTOR]: { outline: 'none' },
        // scrollbar-color and the wrap style inherit from the root;
        // scrollbar-width does not. Pretty wrapping keeps a lone word or
        // character off a paragraph's last line.
        html: {
          scrollbarColor: `${alpha(theme.palette.text.primary, SCROLLBAR_THUMB_ALPHA)} transparent`,
          textWrap: 'pretty',
        },
        '*': { scrollbarWidth: 'thin' },
        'h1, h2, h3, h4, h5, h6': { textWrap: 'balance' },
        '::selection': {
          backgroundColor: alpha(theme.palette.primary.main, SELECTION_ALPHA[mode]),
        },
        body: {
          backgroundColor: theme.surface.page.fill,
          ...(textGlow === undefined ? {} : { textShadow: textGlow }),
          ...(canvas === undefined ? {} : canvasStyle(canvas)),
        },
      }),
    },
  }
}
