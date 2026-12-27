import { useCallback } from 'react'
import Box from '@mui/material/Box'
import type {
  AdminImpersonationStarting,
  AdminNavGroup,
  AdminRouteTable,
} from '@speed/admin-ui'
import { AdminShell, ADMIN_UI_NAMESPACE, adminNavGroups } from '@speed/admin-ui'
import { useTranslation } from '@speed/i18n'
import type { AppShellNavItem, AppShellShellLayout } from '@speed/layout-kit'
import {
  useLocationPath,
  useMatch,
  useNavigate,
  useNavItems,
  useRouteLinkProps,
} from '@speed/route-kit'
import type { FeatureName } from '@speed/api-sdk/features'
import type { ReactElement, ReactNode } from 'react'
import {
  accountEntryInNavFooter,
  accountEntryInUserSlot,
} from '../account-entry.js'
import { useAppServices } from '../app-services.js'
import { CallbackLandingNotice } from '../callback-error-notice.js'
import { ContactVerificationBanner } from '../contact-verification-banner.js'
import { AccountEntry, AppBrand, UserMenu } from '../chrome.js'
import { BackNavIcon } from '../nav-icons.js'
import { ImpersonationEndedNoticeSlot } from '../impersonation.js'
import {
  NotFoundHomeProvider,
  TENANT_HOME_PATH,
} from '../pages/not-found-page.js'
import { ADMIN_LANDING_PATH } from '../admin-routes.js'
import { invitationPath, ACCOUNT_PATH } from '../paths.js'
import { DEMO_NAMESPACE } from '../resources.js'

export interface AdminAreaProps {
  readonly routes: AdminRouteTable
  readonly navGroups?: readonly AdminNavGroup[]
  readonly hasFeature: (name: FeatureName) => boolean
  readonly children: ReactNode
  readonly shellLayout?: AppShellShellLayout
  readonly sidebarCollapsed?: boolean
  readonly onSidebarCollapsedChange?: (collapsed: boolean) => void
  readonly onImpersonationChange?: (
    change: 'started' | 'ended',
  ) => void | Promise<void>
  readonly onImpersonationStarting?: AdminImpersonationStarting
}

const ADMIN_HOME = {
  path: ADMIN_LANDING_PATH,
  labelKey: 'notFound.adminHome',
} as const

export function AdminArea({
  routes,
  navGroups,
  hasFeature,
  children,
  shellLayout,
  sidebarCollapsed,
  onSidebarCollapsedChange,
  onImpersonationChange,
  onImpersonationStarting,
}: AdminAreaProps): ReactElement {
  const navigate = useNavigate()
  const { session } = useAppServices()
  const { path: pathname } = useLocationPath()
  const items = useNavItems()
  const matched = useMatch() !== undefined
  const { t } = useTranslation(DEMO_NAMESPACE)
  const backToApp = useRouteLinkProps(TENANT_HOME_PATH)
  const leadingNavItems: readonly AppShellNavItem[] = [
    {
      id: 'back-to-app',
      label: t('admin.backToApp'),
      icon: <BackNavIcon />,
      href: backToApp.href,
      onClick: backToApp.onClick,
    },
  ]
  const isSelected = useCallback(
    (path: string): boolean =>
      matched && items.some((item) => item.id === path && item.selected),
    [items, matched],
  )
  return (
    <AdminShell
      routes={routes}
      navGroups={navGroups ?? adminNavGroups}
      leadingNavItems={leadingNavItems}
      hasFeature={hasFeature}
      title={<AppBrand />}
      headerActions={
        accountEntryInUserSlot(shellLayout)
          ? () => <UserMenu notifications={hasFeature('notification.inbox')} />
          : undefined
      }
      navFooter={(rail) =>
        !accountEntryInNavFooter(shellLayout) ? null : (
          <AccountEntry
            narrow={rail.narrow}
            closeDrawer={rail.closeDrawer}
            notifications={hasFeature('notification.inbox')}
          />
        )
      }
      onNavigate={navigate}
      session={session}
      invitationLink={invitationPath}
      accountHref={ACCOUNT_PATH}
      returnPath={pathname}
      onImpersonationChange={onImpersonationChange}
      onImpersonationStarting={onImpersonationStarting}
      isSelected={isSelected}
      shellLayout={shellLayout}
      sidebarCollapsed={sidebarCollapsed}
      onSidebarCollapsedChange={onSidebarCollapsedChange}
      banner={<ContactVerificationBanner />}
    >
      <Box sx={{ mb: 2, maxWidth: 960, '&:empty': { display: 'none' } }}>
        <ImpersonationEndedNoticeSlot />
        <CallbackLandingNotice namespace={ADMIN_UI_NAMESPACE} />
      </Box>
      <NotFoundHomeProvider home={ADMIN_HOME}>{children}</NotFoundHomeProvider>
    </AdminShell>
  )
}
