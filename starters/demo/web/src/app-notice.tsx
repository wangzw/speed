import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import type { ReactElement, ReactNode } from 'react'
import Alert from '@mui/material/Alert'
import Box from '@mui/material/Box'
import Typography from '@mui/material/Typography'
import { useAuthState } from '@speed/auth-core'
import { useTranslation } from '@speed/i18n'
import { useLocationPath } from '@speed/route-kit'
import { visuallyHiddenSx } from '@speed/ui-kit'
import { DEMO_NAMESPACE } from './resources.js'

export interface AppNotice {
  readonly visible: boolean
  readonly message: string
  /**
   * Announces a confirmation that shows only on `landing`, the path the
   * flow navigates to. It is discarded once dismissed, once the landing has
   * been reached and left, or when the account changes.
   */
  announce(message: string, landing: string): void
  dismiss(): void
  /** Returns true the first time it is called for the current announcement. */
  claimFocus(): boolean
}

interface Announcement {
  readonly id: number
  readonly principal: string
  readonly message: string
  readonly landing: string
}

const noNotice: AppNotice = {
  visible: false,
  message: '',
  announce: () => undefined,
  dismiss: () => undefined,
  claimFocus: () => false,
}

const AppNoticeContext = createContext<AppNotice>(noNotice)

export function AppNoticeProvider({
  principal,
  children,
}: {
  readonly principal: string
  readonly children: ReactNode
}): ReactElement {
  const { t } = useTranslation(DEMO_NAMESPACE)
  const { path } = useLocationPath()
  const [announcement, setAnnouncement] = useState<Announcement | null>(null)
  const [dismissed, setDismissed] = useState(false)
  const [reached, setReached] = useState(false)
  const nextId = useRef(0)
  const focusedId = useRef(-1)
  useEffect(() => {
    setAnnouncement(null)
    setDismissed(false)
    setReached(false)
  }, [principal])
  useEffect(() => {
    if (announcement === null) {
      return
    }
    if (path === announcement.landing) {
      setReached(true)
    } else if (reached) {
      setAnnouncement(null)
      setReached(false)
    }
  }, [path, announcement, reached])
  const announce = useCallback(
    (message: string, landing: string) => {
      nextId.current += 1
      setAnnouncement({ id: nextId.current, principal, message, landing })
      setDismissed(false)
      setReached(false)
    },
    [principal],
  )
  const dismiss = useCallback(() => {
    setDismissed(true)
  }, [])
  const current = announcement
  const visible =
    current !== null &&
    current.principal === principal &&
    current.landing === path &&
    !dismissed
  const message = visible && current !== null ? current.message : ''
  const claimFocus = useCallback((): boolean => {
    if (current === null || focusedId.current === current.id) {
      return false
    }
    focusedId.current = current.id
    return true
  }, [current])
  const value = useMemo<AppNotice>(
    () => ({ visible, message, announce, dismiss, claimFocus }),
    [visible, message, announce, dismiss, claimFocus],
  )
  return (
    <AppNoticeContext.Provider value={value}>
      {children}
      <Box
        sx={{
          ...visuallyHiddenSx,
          '& .MuiAlert-message': { overflow: 'hidden' },
        }}
      >
        <Alert
          severity="success"
          role="status"
          aria-label={t('home.notice.region')}
        >
          {message}
        </Alert>
      </Box>
    </AppNoticeContext.Provider>
  )
}

/** The visible confirmation, rendered at the top of the content area. */
export function AppNoticeBanner(): ReactElement | null {
  const { t } = useTranslation(DEMO_NAMESPACE)
  const notice = useAppNotice()
  const confirmation = useRef<HTMLDivElement>(null)
  const { visible, claimFocus } = notice
  useEffect(() => {
    if (visible && claimFocus()) {
      confirmation.current?.focus()
    }
  }, [visible, claimFocus])
  if (!visible) {
    return null
  }
  return (
    <Box sx={{ mb: 3 }}>
      <Alert
        ref={confirmation}
        severity="success"
        role="none"
        tabIndex={-1}
        onClose={notice.dismiss}
        closeText={t('home.notice.dismiss')}
      >
        <Typography variant="body2">{notice.message}</Typography>
      </Alert>
    </Box>
  )
}

export function AppNoticeHost({
  children,
}: {
  readonly children: ReactNode
}): ReactElement {
  const snapshot = useAuthState()
  const principal =
    snapshot.state === 'authenticated'
      ? (snapshot.principal?.account_id ?? '')
      : ''
  return <AppNoticeProvider principal={principal}>{children}</AppNoticeProvider>
}

export function useAppNotice(): AppNotice {
  return useContext(AppNoticeContext)
}
