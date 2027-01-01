/**
 * The initials avatar at the theme layer: the chip takes the primary role's
 * main with its label color, which every shipped preset holds at 4.5:1,
 * in place of MUI's grey fill under the page background color.
 */

import type { ThemeOptions } from '@mui/material/styles'

export const avatarComponents: ThemeOptions['components'] = {
  MuiAvatar: {
    styleOverrides: {
      colorDefault: ({ theme }) => ({
        backgroundColor: theme.palette.primary.main,
        color: theme.palette.primary.contrastText,
      }),
    },
  },
}
