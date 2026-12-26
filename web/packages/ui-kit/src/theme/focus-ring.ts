/** The static 2px focus ring at the theme layer, the only keyboard focus indicator on button-based controls. */

import { buttonBaseClasses } from '@mui/material/ButtonBase'
import { getSwitchUtilityClass, switchClasses } from '@mui/material/Switch'
import { alpha } from '@mui/material/styles'
import type { CSSObject, Theme, ThemeOptions } from '@mui/material/styles'
import { capitalize } from '@mui/material/utils'

const FOCUS_VISIBLE = `.${buttonBaseClasses.focusVisible}`

function ringOutline(theme: Theme): string {
  return `2px solid ${theme.palette.primary.main}`
}

/** The 2px primary outline drawn for keyboard-visible focus. */
function focusRingStyle({ theme }: { theme: Theme }): CSSObject {
  return {
    '&.Mui-focusVisible': {
      outline: ringOutline(theme),
      outlineOffset: 2,
    },
  }
}

// -6 keeps the inset ring clear of the 2px selection indicator.
const tabFocusRingStyle: CSSObject = {
  [`&${FOCUS_VISIBLE}`]: { outlineOffset: -6 },
}

/** The `main` of a palette entry MUI paints a checked switch track for, if `value` is one. */
function paletteMain(value: unknown): string | undefined {
  if (typeof value !== 'object' || value === null || !('main' in value) || !('light' in value)) {
    return undefined
  }
  return typeof value.main === 'string' && typeof value.light === 'string' ? value.main : undefined
}

/**
 * The ring around the track, because the switch root clips its button. The
 * focused track takes its translucency into its fill: `opacity` would fade
 * the ring with it.
 */
function switchFocusRingStyle({ theme }: { theme: Theme }): CSSObject {
  const { palette } = theme
  const light = palette.mode === 'light'
  const onBackground = light ? palette.common.black : palette.common.white
  const unavailableOpacity = light ? 0.12 : 0.2
  const focused = `& .${switchClasses.switchBase}${FOCUS_VISIBLE}`
  const unavailable = `:has(.${switchClasses.input}[aria-disabled="true"])`
  const fill = (state: string, color: string, opacity: number): CSSObject => ({
    [`${focused}${state} + .${switchClasses.track}`]: {
      opacity: 1,
      backgroundColor: alpha(color, opacity),
    },
  })
  const style: CSSObject = {
    [focused]: { outline: 'none' },
    [`${focused} + .${switchClasses.track}`]: {
      outline: ringOutline(theme),
      outlineOffset: 2,
      opacity: 1,
      backgroundColor: alpha(onBackground, light ? 0.38 : 0.3),
    },
    ...fill(unavailable, onBackground, unavailableOpacity),
    ...fill(`.${switchClasses.checked}`, onBackground, 0.5),
    ...fill(`.${switchClasses.checked}${unavailable}`, onBackground, unavailableOpacity),
  }
  for (const [name, value] of Object.entries(palette)) {
    const main = paletteMain(value)
    if (main === undefined) continue
    const checked = `.${switchClasses.checked}.${getSwitchUtilityClass(`color${capitalize(name)}`)}`
    Object.assign(
      style,
      fill(checked, main, 0.5),
      fill(`${checked}${unavailable}`, main, unavailableOpacity),
    )
  }
  return style
}

const noFocusRipple = { defaultProps: { disableFocusRipple: true } }

export const focusRingComponents: ThemeOptions['components'] = {
  MuiButton: noFocusRipple,
  MuiIconButton: noFocusRipple,
  MuiFab: noFocusRipple,
  MuiToggleButton: noFocusRipple,
  MuiTab: { ...noFocusRipple, styleOverrides: { root: tabFocusRingStyle } },
  MuiCheckbox: noFocusRipple,
  MuiRadio: noFocusRipple,
  MuiSwitch: { ...noFocusRipple, styleOverrides: { root: switchFocusRingStyle } },
  MuiButtonBase: { styleOverrides: { root: focusRingStyle } },
  MuiLink: { styleOverrides: { root: focusRingStyle } },
}
