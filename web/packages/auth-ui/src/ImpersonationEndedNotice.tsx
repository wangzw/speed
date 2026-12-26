/** The notice a host renders at the top of its landing page after an
 * impersonation ends: a dismissible statement of the ending that does not
 * announce itself. */

import { useLayoutEffect, useRef } from 'react'
import type { ReactElement } from 'react'
import Alert from '@mui/material/Alert'
import { useAuthUiTranslation } from './internal/translation.js'

/** How the impersonation ended: by the operator, at expiry, or elsewhere. */
export type ImpersonationEnding = 'ended' | 'expired' | 'elsewhere'

/** The host supplies the ending, the subject and the dismissal; the notice
 * renders the statement and holds no state. */
export interface ImpersonationEndedNoticeProps {
  /** How the impersonation ended: `ended` by the operator, `expired` at
   * expiry, or `elsewhere` when it ended or was invalidated elsewhere. */
  readonly ending: ImpersonationEnding
  /** The impersonated account's display text, the same source as the
   * banner's `subject`. */
  readonly subject: string
  /** Fired by the close control; the host drops the notice. */
  readonly onDismiss: () => void
  /** Focuses the notice after mount; defaults to false. */
  readonly focusOnMount?: boolean
}

const ENDING_TEXT: Readonly<Record<ImpersonationEnding, string>> = {
  ended: 'impersonation.endedNotice.ended',
  expired: 'impersonation.endedNotice.expired',
  elsewhere: 'impersonation.endedNotice.elsewhere',
}

const ENDING_SEVERITY: Readonly<
  Record<ImpersonationEnding, 'success' | 'info'>
> = {
  ended: 'success',
  expired: 'info',
  elsewhere: 'info',
}

/**
 * Renders the dismissible notice stating how an impersonation ended, and takes
 * focus after mount when asked. It announces nothing and holds no state.
 */
export function ImpersonationEndedNotice({
  ending,
  subject,
  onDismiss,
  focusOnMount = false,
}: ImpersonationEndedNoticeProps): ReactElement {
  const { t } = useAuthUiTranslation()
  const noticeRef = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    if (focusOnMount) {
      noticeRef.current?.focus()
    }
  }, [focusOnMount])

  return (
    <Alert
      ref={noticeRef}
      // Alert defaults to role="alert"; the banner's live region has already
      // announced this ending.
      role="note"
      severity={ENDING_SEVERITY[ending]}
      tabIndex={focusOnMount ? -1 : undefined}
      onClose={onDismiss}
      closeText={t('impersonation.endedNotice.dismiss')}
      sx={{ width: '100%' }}
    >
      {t(ENDING_TEXT[ending], { subject })}
    </Alert>
  )
}
