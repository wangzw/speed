import { createContext, useContext } from 'react'
import type { ReactElement, ReactNode } from 'react'
import Link from '@mui/material/Link'
import Typography from '@mui/material/Typography'
import { useTranslation } from '@speed/i18n'
import { useLocationPath, useRouteLinkProps } from '@speed/route-kit'
import { EmptyState, SectionCard } from '@speed/ui-kit'
import { ACCOUNT_CALLBACK_PATH, AUTH_CALLBACK_PATH } from '../paths.js'
import { DEMO_NAMESPACE } from '../resources.js'

export const TENANT_HOME_PATH = '/'

export type NotFoundHome = {
  readonly path: string
  readonly labelKey: 'notFound.home' | 'notFound.adminHome'
}

const NotFoundHomeContext = createContext<NotFoundHome>({
  path: TENANT_HOME_PATH,
  labelKey: 'notFound.home',
})

export function NotFoundHomeProvider({
  home,
  children,
}: {
  readonly home: NotFoundHome
  readonly children: ReactNode
}): ReactElement {
  return (
    <NotFoundHomeContext.Provider value={home}>
      {children}
    </NotFoundHomeContext.Provider>
  )
}

const CALLBACK_PATHS: ReadonlySet<string> = new Set([
  AUTH_CALLBACK_PATH,
  ACCOUNT_CALLBACK_PATH,
])

export function NotFoundPage({
  path,
}: {
  readonly path: string
}): ReactElement {
  const { t } = useTranslation(DEMO_NAMESPACE)
  const home = useContext(NotFoundHomeContext)
  const homeLink = useRouteLinkProps(home.path)
  const { search } = useLocationPath()
  const requested = CALLBACK_PATHS.has(path) ? path : `${path}${search}`
  return (
    <SectionCard>
      <EmptyState
        variant="empty"
        headingLevel="h1"
        title={t('notFound.heading')}
        description={t('notFound.body')}
        action={
          <Link href={homeLink.href} onClick={homeLink.onClick}>
            {t(home.labelKey)}
          </Link>
        }
      />
      <Typography
        component="p"
        variant="caption"
        color="text.secondary"
        sx={{ textAlign: 'center', wordBreak: 'break-all' }}
      >
        {t('notFound.path', { path: requested })}
      </Typography>
    </SectionCard>
  )
}
