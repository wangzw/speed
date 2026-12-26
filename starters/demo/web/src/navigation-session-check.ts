import { useEffect, useRef } from 'react'
import { useAuthState } from '@speed/auth-core'
import { authnSessionGet } from '@speed/api-sdk'
import { useLocation, useNavigationType } from 'react-router-dom'

/**
 * Reads the current session after each in-app navigation while authenticated,
 * discarding the answer and any failure. The first mount, a navigation while a
 * read is in flight, and the first navigation when it is a REPLACE redirect
 * issue no request; every later navigation is checked, even a REPLACE to the
 * same path. Unmounting aborts an in-flight read. Mount it once in a frame
 * that persists across routes.
 */
export function useNavigationSessionCheck(): void {
  const { key } = useLocation()
  const navigationType = useNavigationType()
  const authenticated = useAuthState().state === 'authenticated'
  const previousKey = useRef(key)
  const hasNavigated = useRef(false)
  const inFlight = useRef(false)
  const inFlightAbort = useRef<AbortController | null>(null)

  useEffect(() => {
    if (key === previousKey.current) {
      return
    }
    previousKey.current = key
    const firstNavigation = !hasNavigated.current
    hasNavigated.current = true
    if (firstNavigation && navigationType === 'REPLACE') {
      return
    }
    if (!authenticated || inFlight.current) {
      return
    }
    inFlight.current = true
    const controller = new AbortController()
    inFlightAbort.current = controller
    void Promise.resolve()
      .then(() => authnSessionGet(controller.signal))
      .catch(() => undefined)
      .finally(() => {
        if (inFlightAbort.current === controller) {
          inFlightAbort.current = null
          inFlight.current = false
        }
      })
  }, [key, navigationType, authenticated])

  useEffect(
    () => () => {
      inFlightAbort.current?.abort()
      inFlightAbort.current = null
      inFlight.current = false
    },
    [],
  )
}
