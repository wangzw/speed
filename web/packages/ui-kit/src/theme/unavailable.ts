/**
 * The unavailable appearance at the theme layer: the disabled face for a
 * control that carries `aria-disabled="true"` and stays focusable. The
 * switch's track and thumb face is painted for its native disabled state too.
 */

import { buttonClasses } from '@mui/material/Button'
import { switchClasses } from '@mui/material/Switch'
import { listItemButtonClasses } from '@mui/material/ListItemButton'
import { alpha, darken, lighten } from '@mui/material/styles'
import type { CSSObject, Theme, ThemeOptions } from '@mui/material/styles'

const UNAVAILABLE = '[aria-disabled="true"]'

/** The role colours MUI's switch disabled rules distinguish when checked. */
const SWITCH_COLORS = [
  'primary',
  'secondary',
  'error',
  'warning',
  'info',
  'success',
] as const

const SWITCH_COLOR_CLASS_PREFIX = switchClasses.colorPrimary.slice(
  0,
  -'Primary'.length,
)

function capitalize(value: string): string {
  return `${value.charAt(0).toUpperCase()}${value.slice(1)}`
}

// An unavailable error button keeps its role colour, so a destructive action
// still reads as one while it cannot run: its label, outline and text in a
// thinned `error.main`, its contained fill thinner still. The label stays at
// 3:1 on that fill over the container in both modes, like the disabled ink.
const UNAVAILABLE_ERROR = `&.${buttonClasses.colorError}${UNAVAILABLE}`

const ERROR_INK_ALPHA = 0.76

const ERROR_FILL_ALPHA = 0.16

function fadedError(theme: Theme): string {
  return alpha(theme.palette.error.main, ERROR_INK_ALPHA)
}

// `pointer-events` stays: hover is needed to show an unavailable reason in a tooltip.
function buttonRootStyle({ theme }: { theme: Theme }): CSSObject {
  return {
    [`&${UNAVAILABLE}`]: {
      cursor: 'default',
      color: theme.palette.action.disabled,
      '&:hover': { backgroundColor: 'transparent' },
      '&:active': { backgroundColor: 'transparent' },
    },
    [UNAVAILABLE_ERROR]: { color: fadedError(theme) },
  }
}

function buttonContainedStyle({ theme }: { theme: Theme }): CSSObject {
  const { action, error } = theme.palette
  const errorFill = alpha(error.main, ERROR_FILL_ALPHA)
  return {
    [`&${UNAVAILABLE}`]: {
      color: action.disabled,
      backgroundColor: action.disabledBackground,
      boxShadow: theme.shadows[0],
      '&:hover': {
        backgroundColor: action.disabledBackground,
        boxShadow: theme.shadows[0],
      },
      '&:active': {
        backgroundColor: action.disabledBackground,
        boxShadow: theme.shadows[0],
      },
    },
    [UNAVAILABLE_ERROR]: {
      color: fadedError(theme),
      backgroundColor: errorFill,
      '&:hover': { backgroundColor: errorFill },
      '&:active': { backgroundColor: errorFill },
    },
  }
}

function buttonOutlinedStyle({ theme }: { theme: Theme }): CSSObject {
  const errorTone = fadedError(theme)
  return {
    [`&${UNAVAILABLE}`]: {
      border: `1px solid ${theme.palette.action.disabledBackground}`,
      '&:hover': { backgroundColor: 'transparent' },
      '&:active': { backgroundColor: 'transparent' },
    },
    [UNAVAILABLE_ERROR]: {
      color: errorTone,
      border: `1px solid ${errorTone}`,
    },
  }
}

function iconButtonStyle({ theme }: { theme: Theme }): CSSObject {
  return {
    [`&${UNAVAILABLE}`]: {
      cursor: 'default',
      color: theme.palette.action.disabled,
      backgroundColor: 'transparent',
      '&:hover': { backgroundColor: 'transparent' },
      '&:active': { backgroundColor: 'transparent' },
    },
  }
}

function listItemButtonStyle({ theme }: { theme: Theme }): CSSObject {
  return {
    [`&${UNAVAILABLE}`]: {
      cursor: 'default',
      color: theme.palette.action.disabled,
      '&:hover': { backgroundColor: 'transparent' },
      '&:active': { backgroundColor: 'transparent' },
      [`&.${listItemButtonClasses.selected}`]: {
        color: theme.palette.action.disabled,
        backgroundColor: 'transparent',
      },
      [`&.${listItemButtonClasses.selected}:hover`]: {
        backgroundColor: 'transparent',
      },
    },
  }
}

// MUI 9.5's `checkboxClasses` has no `input` key, so the input is selected by element.
function checkboxStyle({ theme }: { theme: Theme }): CSSObject {
  return {
    '&:has(input[aria-disabled="true"])': {
      cursor: 'default',
      color: theme.palette.action.disabled,
      '&:hover': { backgroundColor: 'transparent' },
      '&:active': { backgroundColor: 'transparent' },
    },
  }
}

/**
 * The switch base in either disabled state: natively disabled, it carries
 * MUI's disabled class; unavailable, it holds the input with the attribute.
 */
const SWITCH_DISABLED_BASES = [
  `.${switchClasses.switchBase}.${switchClasses.disabled}`,
  `.${switchClasses.switchBase}:has(.${switchClasses.input}${UNAVAILABLE})`,
] as const

/**
 * The thumb takes MUI's disabled colours. Both disabled states share one
 * track and thumb face: the track's translucency folds into its fill, so the
 * 1px ring in the disabled ink around track and thumb keeps its contrast.
 */
function switchStyle({ theme }: { theme: Theme }): CSSObject {
  const { palette, shadows } = theme
  const light = palette.mode === 'light'
  const uncheckedThumb = light ? palette.grey[100] : palette.grey[600]
  const trackAlpha = light ? 0.12 : 0.2
  const onBackground = light ? palette.common.black : palette.common.white
  const ring = `0 0 0 1px ${palette.action.disabled}`
  const restingThumbShadow = shadows[1] as string
  const style: CSSObject = {
    [`&:has(.${switchClasses.input}${UNAVAILABLE})`]: {
      cursor: 'default',
      [`& .${switchClasses.switchBase}`]: { cursor: 'default' },
      [`& .${switchClasses.switchBase}:hover`]: {
        backgroundColor: 'transparent',
      },
    },
    [`& .${switchClasses.input}${UNAVAILABLE} ~ .${switchClasses.thumb}`]: {
      color: uncheckedThumb,
    },
  }
  for (const base of SWITCH_DISABLED_BASES) {
    style[`& ${base} + .${switchClasses.track}`] = {
      opacity: 1,
      backgroundColor: alpha(onBackground, trackAlpha),
      boxShadow: `inset ${ring}`,
    }
    style[`& ${base} .${switchClasses.thumb}`] = {
      boxShadow: restingThumbShadow === 'none' ? ring : `${restingThumbShadow}, ${ring}`,
    }
  }
  for (const color of SWITCH_COLORS) {
    const main = palette[color].main
    const checkedThumb = light ? lighten(main, 0.62) : darken(main, 0.55)
    const colorClass = `${SWITCH_COLOR_CLASS_PREFIX}${capitalize(color)}`
    style[
      `& .${colorClass}.${switchClasses.checked} .${switchClasses.input}${UNAVAILABLE} ~ .${switchClasses.thumb}`
    ] = { color: checkedThumb }
    for (const base of SWITCH_DISABLED_BASES) {
      style[`& ${base}.${colorClass}.${switchClasses.checked} + .${switchClasses.track}`] = {
        backgroundColor: alpha(main, trackAlpha),
      }
    }
  }
  return style
}

export const unavailableComponents: ThemeOptions['components'] = {
  MuiButton: {
    styleOverrides: {
      root: buttonRootStyle,
      contained: buttonContainedStyle,
      outlined: buttonOutlinedStyle,
    },
  },
  MuiIconButton: { styleOverrides: { root: iconButtonStyle } },
  MuiListItemButton: { styleOverrides: { root: listItemButtonStyle } },
  MuiCheckbox: { styleOverrides: { root: checkboxStyle } },
  MuiSwitch: { styleOverrides: { root: switchStyle } },
}
