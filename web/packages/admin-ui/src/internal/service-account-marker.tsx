/**
 * The shared "service account" kind marker and its inline identity layout; it
 * renders beside a resolved identity or an audit actor's recorded kind.
 */

import type { ReactNode } from 'react'
import Box from '@mui/material/Box'
import Chip from '@mui/material/Chip'
import { useAdminUiTranslation } from './translation.js'

export function ServiceAccountMarker() {
  const { t } = useAdminUiTranslation()
  return (
    <Chip
      component="span"
      size="small"
      variant="outlined"
      label={t('serviceAccounts.marker')}
    />
  )
}

/**
 * `content` beside the service-account marker when `marked` is true; the bare
 * content otherwise.
 */
export function MarkedIdentity({
  content,
  marked,
}: {
  readonly content: ReactNode
  readonly marked: boolean
}) {
  if (!marked) {
    return <>{content}</>
  }
  return (
    <Box
      component="span"
      sx={{
        display: 'inline-flex',
        alignItems: 'center',
        flexWrap: 'wrap',
        columnGap: 0.5,
      }}
    >
      <Box component="span">{content}</Box>
      <ServiceAccountMarker />
    </Box>
  )
}
