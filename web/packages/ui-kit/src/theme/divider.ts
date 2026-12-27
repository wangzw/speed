/** The divider rule at the theme layer, drawn solid in both color modes. */

import { alpha } from '@mui/material/styles'
import type { Theme, ThemeOptions } from '@mui/material/styles'

/** The dark rule's alpha over `text.primary` when no dark divider colour is declared. */
const DARK_RULE_ALPHA = 0.16

function ruleColor(theme: Theme, hasDarkDivider: boolean): string {
  if (theme.palette.mode === 'dark' && !hasDarkDivider) {
    return alpha(theme.palette.text.primary, DARK_RULE_ALPHA)
  }
  return theme.palette.divider
}

export function dividerComponents(
  hasDarkDivider: boolean,
): ThemeOptions['components'] {
  return {
    MuiDivider: {
      styleOverrides: {
        root: ({ theme, ownerState }) => {
          const borderColor = ruleColor(theme, hasDarkDivider)
          if (Boolean(ownerState.children)) {
            return { borderColor }
          }
          if (ownerState.orientation === 'vertical') {
            return { borderColor, borderRightWidth: 1, borderBottomWidth: 0 }
          }
          return { borderColor, borderBottomWidth: 1, borderTopWidth: 0 }
        },
      },
    },
    MuiTableCell: {
      styleOverrides: {
        root: ({ theme }) => ({
          borderBottomColor: ruleColor(theme, hasDarkDivider),
        }),
      },
    },
  }
}
