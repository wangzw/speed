/** The control boundary at the theme layer: the resting border lifted to 3:1, and the input-control corner radius. */

import { switchClasses } from '@mui/material/Switch'
import { alpha } from '@mui/material/styles'
import type { CSSObject, Theme, ThemeOptions } from '@mui/material/styles'

// The inner input carries the unavailable attribute; the outline stays reserved for the focus ring.
const UNCHECKED_AVAILABLE_SWITCH = `:not(:has(.${switchClasses.input}[aria-disabled="true"])) .${switchClasses.switchBase}:not(.${switchClasses.checked}):not(.${switchClasses.disabled})`

function switchBoundaryStyle({ theme }: { theme: Theme }): CSSObject {
  const { palette, shadows } = theme
  const boundary = `0 0 0 1px ${palette.text.secondary}`
  const restingThumbShadow = shadows[1] as string
  const thumbShadow = restingThumbShadow === 'none' ? boundary : `${restingThumbShadow}, ${boundary}`
  const onBackground = palette.mode === 'light' ? palette.common.black : palette.common.white
  const trackOpacity = palette.mode === 'light' ? 0.38 : 0.3
  return {
    [`&${UNCHECKED_AVAILABLE_SWITCH} .${switchClasses.thumb}`]: {
      boxShadow: thumbShadow,
    },
    [`&${UNCHECKED_AVAILABLE_SWITCH} + .${switchClasses.track}`]: {
      opacity: 1,
      backgroundColor: alpha(onBackground, trackOpacity),
      boxShadow: `inset 0 0 0 1px ${palette.text.secondary}`,
    },
  }
}

export const controlBorderComponents: ThemeOptions['components'] = {
  MuiOutlinedInput: {
    styleOverrides: {
      // The notched outline's radius inherits from the root, so the border follows.
      root: ({ theme }) => ({
        borderRadius: theme.shape.controlRadius,
      }),
      notchedOutline: ({ theme }) => ({
        borderColor: theme.palette.text.secondary,
      }),
    },
  },
  MuiButton: {
    styleOverrides: {
      // MUI 9.5 composes no `outlinedPrimary` slot, so an override keyed that way never lands.
      outlined: () => ({
        borderColor: 'currentColor',
      }),
    },
  },
  MuiChip: {
    styleOverrides: {
      outlined: {
        borderColor: 'currentColor',
      },
    },
  },
  MuiSwitch: {
    styleOverrides: {
      root: switchBoundaryStyle,
    },
  },
}
