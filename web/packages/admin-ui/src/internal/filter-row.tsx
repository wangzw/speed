/**
 * FilterRow: a toolbar of filter fields followed by the actions that apply
 * them. The fields top-align, so a field's helper text never lifts its input;
 * below the sm breakpoint each field and the action group take a line of
 * their own.
 */

import type { ReactNode } from 'react'
import Box from '@mui/material/Box'
import type { SxProps, Theme } from '@mui/material/styles'
import { ActionRow } from '@speed/ui-kit'

const SMALL_INPUT_HEIGHT = 40

const ROW_SX = {
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'flex-start',
  columnGap: 2,
  rowGap: 1.5,
  '& > *': { flex: { xs: '1 1 100%', sm: '0 1 auto' } },
} as const

export interface FilterRowProps {
  /** The fields, each keeping its own width from the sm breakpoint up. */
  readonly children: ReactNode
  /** The buttons that apply the fields, laid out as one action row. */
  readonly actions?: ReactNode
  /** Styles for the row's root container; spacing adjustments. */
  readonly sx?: SxProps<Theme>
}

export function FilterRow({ children, actions, sx }: FilterRowProps) {
  return (
    <Box sx={[ROW_SX, ...(Array.isArray(sx) ? sx : [sx])]}>
      {children}
      {actions !== undefined && (
        <ActionRow sx={{ minHeight: SMALL_INPUT_HEIGHT }}>{actions}</ActionRow>
      )}
    </Box>
  )
}
