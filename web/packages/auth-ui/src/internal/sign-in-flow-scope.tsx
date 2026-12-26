/** The sign-in screen's in-progress flow scope: a channel whose flow has left
 * its first step reports itself so the screen renders only that channel. */

import { createContext, useContext, useEffect } from 'react'

export interface SignInFlowScope {
  /** Report a channel's flow as past its first step, or withdraw it. */
  readonly report: (channel: string, inFlow: boolean) => void
}

/** The context a sign-in screen provides to its channels; null outside one. */
export const SignInFlowScopeContext = createContext<SignInFlowScope | null>(
  null,
)

/** Reports whether this channel's flow is past its first step. A channel
 * mounted outside a sign-in screen reports nothing and renders as usual. */
export function useChannelInFlow(channel: string, inFlow: boolean): void {
  const scope = useContext(SignInFlowScopeContext)
  const report = scope?.report
  useEffect(() => {
    if (report === undefined || !inFlow) {
      return undefined
    }
    report(channel, true)
    return () => {
      report(channel, false)
    }
  }, [report, channel, inFlow])
}
