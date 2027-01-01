/** The page-level baseline at the theme layer: page fill, text glow, canvas gradient and spots, and the programmatic-landing outline rule. */

import type { CSSObject, Theme, ThemeOptions } from '@mui/material/styles'
import type { CanvasGradientTokens, SpeedTokens } from '@speed/tokens'

const PROGRAMMATIC_LANDING_SELECTOR =
  '[tabindex="-1"]:not(.MuiButtonBase-root):not(a[href], button, input, select, textarea, summary):focus'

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
        body: {
          backgroundColor: theme.surface.page.fill,
          ...(textGlow === undefined ? {} : { textShadow: textGlow }),
          ...(canvas === undefined ? {} : canvasStyle(canvas)),
        },
      }),
    },
  }
}
