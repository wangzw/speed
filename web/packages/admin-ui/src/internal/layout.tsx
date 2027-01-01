/** The console page-layout primitives: the detail page's main/side split. */

import type { ReactNode } from 'react'
import Box from '@mui/material/Box'
import Typography from '@mui/material/Typography'

const SIDE_COLUMN_WIDTH = '16rem'

export interface DetailLayoutProps {
  readonly main: ReactNode
  readonly side: ReactNode
  /**
   * Places the side column before the main column in the document. It still
   * renders on the right from `md` and above the main column below `md`.
   */
  readonly sideFirst?: boolean
}

/** A detail page's main + fixed-width side skeleton, stacked below `md`. */
export function DetailLayout({ main, side, sideFirst = false }: DetailLayoutProps) {
  const mainColumn = (
    <Box sx={{ flex: 1, minWidth: 0, ...(sideFirst ? { order: { md: 1 } } : {}) }}>
      {main}
    </Box>
  )
  const sideColumn = (
    <Box
      component="aside"
      sx={{
        width: { xs: '100%', md: SIDE_COLUMN_WIDTH },
        flexShrink: 0,
        ...(sideFirst ? { order: { md: 2 } } : {}),
      }}
    >
      {side}
    </Box>
  )
  // An empty side renders no landmark.
  const hasSide = side !== undefined && side !== null && side !== false
  return (
    <Box
      sx={{
        display: 'flex',
        flexDirection: { xs: 'column', md: 'row' },
        gap: 3,
        alignItems: { xs: 'stretch', md: 'flex-start' },
      }}
    >
      {sideFirst && hasSide && sideColumn}
      {mainColumn}
      {!sideFirst && hasSide && sideColumn}
    </Box>
  )
}

export interface DefinitionRowProps {
  readonly label: string
  readonly value: ReactNode
  /** Puts the value under its label at every width, for a narrow column. */
  readonly stacked?: boolean
  /** How the label and the value align across the row; defaults to the flex default. */
  readonly alignItems?: 'center'
}

/** One label/value row of a detail page's definition list. */
export function DefinitionRow({
  label,
  value,
  stacked = false,
  alignItems,
}: DefinitionRowProps) {
  return (
    <Box
      sx={{
        display: 'flex',
        columnGap: 2,
        rowGap: 0.5,
        alignItems,
        ...(stacked ? { flexDirection: 'column' } : { flexWrap: 'wrap' }),
        paddingY: 1,
        borderBottom: 1,
        borderColor: 'divider',
      }}
    >
      <Typography
        component="dt"
        variant="body2"
        color="text.secondary"
        sx={{ minWidth: '8ch' }}
      >
        {label}
      </Typography>
      <Typography component="dd" variant="body2" sx={{ margin: 0, wordBreak: 'break-all' }}>
        {value}
      </Typography>
    </Box>
  )
}
