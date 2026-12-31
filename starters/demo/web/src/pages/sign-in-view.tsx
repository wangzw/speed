import Alert from '@mui/material/Alert'
import Button from '@mui/material/Button'
import { SignInScreen } from '@speed/auth-ui'
import type {
  SignInContext,
  SignInMode,
  SocialSignInOptions,
} from '@speed/auth-ui'
import { useTranslation } from '@speed/i18n'
import { useLocationPath, useNavigate } from '@speed/route-kit'
import { useMemo, useState } from 'react'
import type { ReactElement } from 'react'
import { useAppServices } from '../app-services.js'
import { rememberInvitationReturn, rememberSignInReturn } from '../sign-in-return.js'
import {
  ACCOUNT_PATH,
  AUTH_CALLBACK_PATH,
  PASSWORD_RESET_PATH,
} from '../paths.js'
import { DEMO_NAMESPACE } from '../resources.js'
import { navigateToAuthorizationUrl } from '../sign-in-navigation.js'
import { useCallbackLanding } from '../use-callback-landing.js'
import { AuthCard } from './auth-card.js'
import { TENANT_HOME_PATH } from './not-found-page.js'
import { StandaloneFrame } from './standalone-frame.js'

function socialSignIn(returnTo: string): SocialSignInOptions {
  return {
    returnTo: AUTH_CALLBACK_PATH,
    onAuthorizeUrl: (_provider: string, authorizeUrl: string): void => {
      rememberSignInReturn(returnTo)
      navigateToAuthorizationUrl(authorizeUrl)
    },
  }
}

/**
 * The application's sign-in card. `keepLanding` leaves out the
 * forgot-password entry and keeps a viewer who registers through a channel
 * other than a password at the current address. `sessionEnded` shows the
 * session-ended notice above the form while the card is in the sign-in
 * mode; the
 * notice is not a live region. `landmark` false renders the frame without a
 * main landmark of its own, for a container that is already one.
 */
export function SignInView({
  keepLanding = false,
  initialMode = 'sign-in',
  onBack,
  onSignedIn: onSignedInCallback,
  sessionEnded = false,
  landmark = true,
}: {
  readonly keepLanding?: boolean
  readonly initialMode?: SignInMode
  readonly onBack?: () => void
  readonly onSignedIn?: () => void
  readonly sessionEnded?: boolean
  readonly landmark?: boolean
} = {}): ReactElement {
  const { session } = useAppServices()
  const { t } = useTranslation(DEMO_NAMESPACE)
  const navigate = useNavigate()
  const { path: pathname, search } = useLocationPath()
  const returnTo = `${pathname}${search}`
  const social = useMemo(() => socialSignIn(returnTo), [returnTo])
  const [mode, setMode] = useState<SignInMode>(initialMode)
  const [defaultUsername] = useState(
    () => session.getSnapshot().signInAgain?.loginName,
  )
  const { landing, dismiss } = useCallbackLanding()
  const initialError = landing?.code
  const initialErrorEmail = landing?.email
  const onSignedIn = (context: SignInContext): void => {
    onSignedInCallback?.()
    if (context.mode !== 'register') {
      return
    }
    if (context.channel === 'password') {
      rememberInvitationReturn(pathname)
      navigate(`${ACCOUNT_PATH}?verify=1`)
      return
    }
    if (keepLanding) {
      return
    }
    if (context.channel !== 'sms') {
      return
    }
    const features = session.getSnapshot().features
    const personalServed =
      features.state === 'ready' && features.names.has('org.personal')
    if (personalServed) {
      navigate(TENANT_HOME_PATH)
      return
    }
    navigate(ACCOUNT_PATH)
  }
  return (
    <StandaloneFrame landmark={landmark}>
      <AuthCard
        title={
          mode === 'register' ? t('signIn.registerHeading') : t('signIn.heading')
        }
        subtitle={
          mode === 'register'
            ? t('signIn.registerSubtitle')
            : t('signIn.subtitle')
        }
      >
        {sessionEnded && mode === 'sign-in' ? (
          <Alert severity="info" role="none" sx={{ mb: 3 }}>
            {t('signIn.sessionEnded')}
          </Alert>
        ) : null}
        <SignInScreen
          session={session}
          mode={mode}
          onModeChange={setMode}
          onSignedIn={onSignedIn}
          social={social}
          slots={
            onBack === undefined
              ? undefined
              : {
                  aboveChannels: (
                    <Button type="button" onClick={onBack}>
                      {t('signIn.back')}
                    </Button>
                  ),
                }
          }
          initialError={initialError}
          initialErrorEmail={initialErrorEmail}
          onInitialErrorDismiss={dismiss}
          onForgotPassword={
            keepLanding ? undefined : () => navigate(PASSWORD_RESET_PATH)
          }
          defaultUsername={defaultUsername}
        />
      </AuthCard>
    </StandaloneFrame>
  )
}
