import Alert from '@mui/material/Alert'
import Link from '@mui/material/Link'
import Stack from '@mui/material/Stack'
import Typography from '@mui/material/Typography'
import { useAuthState, useFeature } from '@speed/auth-core'
import type { AuthSnapshot } from '@speed/auth-core'
import { useTranslation } from '@speed/i18n'
import { useLocationPath, useRouteLinkProps } from '@speed/route-kit'
import { useState } from 'react'
import type { ReactElement, ReactNode } from 'react'
import {
  contactEmailMissing,
  contactVerificationPending,
} from './contact-verification.js'
import { useAuthnProfileGet } from './app-api/index.js'
import {
  ACCOUNT_PATH,
  ACCOUNT_SECTION_PATHS,
  ADD_EMAIL_LANDING,
  CHANGE_EMAIL_LANDING,
  VERIFY_LANDING,
  accountLandingPath,
  hasAccountLanding,
} from './paths.js'
import type { AccountLanding } from './paths.js'
import { DEMO_NAMESPACE } from './resources.js'

// The account page resolves its landing parameters in this order, so the
// landing it acts on is the first one the query carries.
const LANDING_ORDER: readonly AccountLanding[] = [
  CHANGE_EMAIL_LANDING,
  VERIFY_LANDING,
  ADD_EMAIL_LANDING,
]

function landingAction(path: string, search: string): AccountLanding | null {
  if (path !== ACCOUNT_SECTION_PATHS.profile && path !== ACCOUNT_PATH) {
    return null
  }
  const query = new URLSearchParams(search)
  return (
    LANDING_ORDER.find((landing) => hasAccountLanding(query, landing)) ?? null
  )
}

interface OperatorJudgment {
  readonly account: string
  readonly operator: boolean
}

// The host nulls the platform set while it rereads the same account's
// permissions, so that account's last judgment stands until the answer lands.
function usePlatformOperator(snapshot: AuthSnapshot): boolean {
  const account =
    snapshot.state === 'authenticated'
      ? (snapshot.principal?.account_id ?? '')
      : null
  const system = snapshot.permissionSets.system
  const [held, setHeld] = useState<OperatorJudgment | null>(null)
  if (account === null || system === null) {
    return held !== null && held.account === account && held.operator
  }
  const operator = system.length > 0
  if (held === null || held.account !== account || held.operator !== operator) {
    setHeld({ account, operator })
  }
  return operator
}

export function ContactVerificationBanner(): ReactElement | null {
  const { t } = useTranslation(DEMO_NAMESPACE)
  const snapshot = useAuthState()
  const authenticated = snapshot.state === 'authenticated'
  const platformOperator = usePlatformOperator(snapshot)
  const operator = authenticated && !snapshot.impersonating && platformOperator
  const emailServed = useFeature('authn.identifiers.email')
  // The profile read is tenant-independent, so it is safe before the tenant
  // settles; only the session gates it.
  const profile = useAuthnProfileGet({
    query: { enabled: authenticated },
  })
  const verifyLink = useRouteLinkProps(accountLandingPath(VERIFY_LANDING))
  const changeLink = useRouteLinkProps(accountLandingPath(CHANGE_EMAIL_LANDING))
  const addLink = useRouteLinkProps(accountLandingPath(ADD_EMAIL_LANDING))
  const { path, search } = useLocationPath()
  const here = landingAction(path, search)

  if (!authenticated) {
    return null
  }
  if (operator && emailServed && contactEmailMissing(profile.data ?? {})) {
    return (
      <BannerFrame message={t('verificationBanner.noEmail')}>
        {here === ADD_EMAIL_LANDING ? null : (
          <Link href={addLink.href} onClick={addLink.onClick} underline="hover">
            {t('verificationBanner.add')}
          </Link>
        )}
      </BannerFrame>
    )
  }
  if (!contactVerificationPending(profile.data ?? {})) {
    return null
  }
  const email = profile.data?.verification?.email ?? ''
  const message =
    email === ''
      ? t('verificationBanner.pendingNoEmail')
      : t('verificationBanner.pending', {
          email,
          interpolation: { escapeValue: false },
        })
  return (
    <BannerFrame message={message}>
      {here === VERIFY_LANDING ? null : (
        <Link
          href={verifyLink.href}
          onClick={verifyLink.onClick}
          underline="hover"
        >
          {email === ''
            ? t('verificationBanner.add')
            : t('verificationBanner.verify')}
        </Link>
      )}
      {email === '' || here === CHANGE_EMAIL_LANDING ? null : (
        <Link
          href={changeLink.href}
          onClick={changeLink.onClick}
          underline="hover"
        >
          {t('verificationBanner.change')}
        </Link>
      )}
    </BannerFrame>
  )
}

function BannerFrame({
  message,
  children,
}: {
  readonly message: string
  readonly children: ReactNode
}): ReactElement {
  const { t } = useTranslation(DEMO_NAMESPACE)
  return (
    <Alert
      severity="info"
      role="region"
      aria-label={`${t('verificationBanner.region')}: ${message}`}
      sx={{ borderRadius: 0 }}
    >
      <Stack
        direction={{ xs: 'column', sm: 'row' }}
        spacing={{ xs: 0.5, sm: 2 }}
        sx={{ alignItems: { sm: 'center' }, flexWrap: 'wrap' }}
      >
        <Typography variant="body2">{message}</Typography>
        {children}
      </Stack>
    </Alert>
  )
}
