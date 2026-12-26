import Box from '@mui/material/Box'
import { useFormatInstantSegments } from '@speed/ui-kit'

/** Props for InstantCell: the instant to render. */
export interface InstantCellProps {
  readonly value: string
}

/**
 * An instant rendered as its date and clock segments joined by the locale's
 * separator: each segment stays unbroken, so a narrow cell wraps at most once.
 */
export function InstantCell({ value }: InstantCellProps) {
  const formatSegments = useFormatInstantSegments()
  const { date, separator, time } = formatSegments(value)
  return (
    <Box component="span" sx={{ whiteSpace: 'normal' }}>
      <Box component="span" sx={{ whiteSpace: 'nowrap' }}>
        {date}
      </Box>
      {separator}
      <Box component="span" sx={{ whiteSpace: 'nowrap' }}>
        {time}
      </Box>
    </Box>
  )
}
