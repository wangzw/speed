import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { ReactElement } from 'react'
import Box from '@mui/material/Box'
import { useAuthState } from '@speed/auth-core'
import {
  AuthorizeConsentScreen,
  type AuthorizeDecision,
  type AuthorizeOperations,
  type AuthorizeRequestSummary,
} from '@speed/auth-ui'
import { useLocationPath, useNavigate } from '@speed/route-kit'
import { focusPageLanding } from '@speed/ui-kit'
import {
  authnAuthorizeDecide,
  authnAuthorizeReadRequest,
} from '../app-api/index.js'
import type { AuthnAuthorizeRequest } from '../app-api/index.js'
import {
  focusFellWithPageSwap,
  isPageHeading,
} from '../focus-handoff.js'
import { clearCallbackFragment, readCallbackError } from '../sign-in-landing.js'
import { navigateToAuthorizationUrl } from '../sign-in-navigation.js'
import { AuthCard } from './auth-card.js'
import { TENANT_HOME_PATH } from './not-found-page.js'
import { SignInView } from './sign-in-view.js'
import { StandaloneFrame } from './standalone-frame.js'

const REQUEST_PARAM = 'request'

/**
 * The consent page a client program is sent to: it reads the landing fragment
 * before the embedded sign-in can, renders the pending request to a signed-in
 * visitor, and leaves the whole page for the client's redirect address once the
 * visitor decides.
 */
export function OAuthConsentPage(): ReactElement {
  const snapshot = useAuthState()
  const { search } = useLocationPath()
  const authenticated = snapshot.state === 'authenticated'
  const request =
    new URLSearchParams(search).get(REQUEST_PARAM) ?? undefined

  // Read the fragment before the embedded sign-in renders: its own hook reads
  // the fragment during render, so the page holds the sign-in back until the
  // fragment is cleared.
  const [initialError] = useState<string | undefined>(
    () => readCallbackError()?.code,
  )
  const [fragmentCleared, setFragmentCleared] = useState(false)
  useLayoutEffect(() => {
    clearCallbackFragment()
    setFragmentCleared(true)
  }, [])

  const operations = useMemo<AuthorizeOperations>(
    () => ({
      readRequest: (id) => authnAuthorizeReadRequest(id).then(toSummary),
      decide: (id, decision, tenant) =>
        decideRequest(id, decision, tenant),
    }),
    [],
  )
  const onRedirect = useCallback((url: string): void => {
    navigateToAuthorizationUrl(url)
  }, [])
  const navigate = useNavigate()
  const onHome = useCallback((): void => {
    navigate(TENANT_HOME_PATH)
  }, [navigate])

  const landing = useRef<HTMLDivElement | null>(null)
  const previousAuthenticated = useRef(authenticated)
  const focusConsentHeading = useRef(false)
  useLayoutEffect(() => {
    const previous = previousAuthenticated.current
    previousAuthenticated.current = authenticated
    if (previous || !authenticated) {
      return
    }
    focusConsentHeading.current = true
  }, [authenticated])
  // The sign-in surface is replaced as a whole, so focus falls only when the
  // viewer did not already place it somewhere else; the consent screen's
  // heading arrives after its read resolves.
  useEffect(() => {
    if (!focusConsentHeading.current) {
      return
    }
    if (!focusFellWithPageSwap(null)) {
      focusConsentHeading.current = false
      return
    }
    const container = landing.current
    if (container === null) {
      return
    }
    let landed = false
    const landOnHeading = (): boolean => {
      if (landed) {
        return true
      }
      const active = document.activeElement
      if (
        active !== null &&
        active !== document.body &&
        active !== container
      ) {
        return true
      }
      if (container.querySelector('h1') === null) {
        return false
      }
      const target = focusPageLanding(container)
      if (target === null) {
        return false
      }
      landed = true
      focusConsentHeading.current = false
      return isPageHeading(target)
    }
    if (landOnHeading()) {
      return
    }
    const observer = new MutationObserver(() => {
      if (landOnHeading()) {
        observer.disconnect()
      }
    })
    observer.observe(container, { childList: true, subtree: true })
    return () => {
      observer.disconnect()
    }
  }, [authenticated])

  return (
    <Box ref={landing}>
      {initialError !== undefined ? (
        <CenteredConsent>
          <AuthorizeConsentScreen
            request={request}
            operations={operations}
            initialError={initialError}
            onRedirect={onRedirect}
            onHome={onHome}
          />
        </CenteredConsent>
      ) : authenticated ? (
        <CenteredConsent>
          <AuthorizeConsentScreen
            request={request}
            operations={operations}
            onRedirect={onRedirect}
            onHome={onHome}
          />
        </CenteredConsent>
      ) : fragmentCleared ? (
        <SignInView keepLanding />
      ) : null}
    </Box>
  )
}

async function decideRequest(
  request: string,
  decision: AuthorizeDecision,
  tenant: string | undefined,
): Promise<{ readonly redirectTo: string }> {
  const answer = await authnAuthorizeDecide(
    request,
    tenant === undefined ? { decision } : { decision, tenant },
  )
  return { redirectTo: answer.redirect_to }
}

function toSummary(answer: AuthnAuthorizeRequest): AuthorizeRequestSummary {
  return {
    client: {
      id: answer.client.id,
      name: answer.client.name,
      selfDescribed: answer.client.self_described,
    },
    redirectHost: answer.redirect_host,
    tenants: answer.tenants,
  }
}

function CenteredConsent({
  children,
}: {
  readonly children: ReactElement
}): ReactElement {
  return (
    <StandaloneFrame>
      <AuthCard>{children}</AuthCard>
    </StandaloneFrame>
  )
}
