/**
 * Reads whether the session snapshot carries an impersonation and re-renders when it changes.
 */

import { useCallback, useSyncExternalStore } from 'react'
import type { AuthSession } from '@speed/auth-core'

export function useImpersonating(session: AuthSession): boolean {
  const subscribe = useCallback(
    (onChange: () => void) => session.subscribe(onChange),
    [session],
  )
  const getSnapshot = useCallback(
    () => session.getSnapshot().impersonating,
    [session],
  )
  return useSyncExternalStore(subscribe, getSnapshot)
}
