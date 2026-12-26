import Box from '@mui/material/Box'
import Button from '@mui/material/Button'
import Typography from '@mui/material/Typography'
import { useTranslation } from '@speed/i18n'
import { useLocationPath, useRouteLinkProps } from '@speed/route-kit'
import type { ReactElement } from 'react'
import { DEMO_NAMESPACE } from '../resources.js'
import { AuthCard } from './auth-card.js'
import { TENANT_HOME_PATH } from './not-found-page.js'

/** The not-found page an anonymous visitor sees, laid out like the sign-in card and linking to the home sign-in page. */
export function SignedOutNotFoundPage(): ReactElement {
  const { t } = useTranslation(DEMO_NAMESPACE)
  const { path, search } = useLocationPath()
  const homeLink = useRouteLinkProps(TENANT_HOME_PATH)
  return (
    <Box
      component="main"
      sx={{
        minHeight: '100vh',
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
        bgcolor: 'background.default',
        p: 2,
      }}
    >
      <AuthCard title={t('notFound.heading')} subtitle={t('notFound.body')}>
        <Box sx={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
          <Typography
            variant="caption"
            color="text.secondary"
            sx={{ wordBreak: 'break-all' }}
          >
            {t('notFound.path', { path: `${path}${search}` })}
          </Typography>
          <Button
            component="a"
            variant="contained"
            href={homeLink.href}
            onClick={homeLink.onClick}
          >
            {t('notFound.signIn')}
          </Button>
        </Box>
      </AuthCard>
    </Box>
  )
}
