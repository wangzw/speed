import type { ReactElement, ReactNode } from 'react'
import Box from '@mui/material/Box'
import Card from '@mui/material/Card'
import Typography from '@mui/material/Typography'
import { useTranslation } from '@speed/i18n'
import { DEMO_NAMESPACE } from '../resources.js'

const STANDALONE_CARD_MAX_WIDTH = 440

/**
 * The card every page outside both shells renders in: a centred head with the
 * application name, then the page's `title` as its heading and `subtitle` when
 * given, above left-aligned `children`. A page whose screen renders its own
 * heading leaves `title` out, and the head is the application name alone.
 */
export function AuthCard({
  title,
  subtitle,
  children,
}: {
  readonly title?: string
  readonly subtitle?: string
  readonly children: ReactNode
}): ReactElement {
  const { t } = useTranslation(DEMO_NAMESPACE)
  return (
    <Card
      variant="outlined"
      sx={{ width: '100%', maxWidth: STANDALONE_CARD_MAX_WIDTH, p: 4 }}
    >
      <Box sx={{ textAlign: 'center', mb: 3 }}>
        <Typography
          variant="subtitle1"
          color="text.secondary"
          sx={{ fontWeight: 600 }}
        >
          {t('app.title')}
        </Typography>
        {title === undefined ? null : (
          <Typography component="h1" variant="h5" sx={{ mt: 0.5 }}>
            {title}
          </Typography>
        )}
        {subtitle === undefined ? null : (
          <Typography variant="body2" color="text.secondary" sx={{ mt: 1 }}>
            {subtitle}
          </Typography>
        )}
      </Box>
      {children}
    </Card>
  )
}
