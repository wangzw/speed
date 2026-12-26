import { onlineManager } from '@tanstack/react-query'
import { createContext, useCallback, useContext, useEffect, useRef, useState } from 'react'
import type { ReactElement, ReactNode } from 'react'
import { useAuthState } from '@speed/auth-core'
import {
  AUTH_UI_NAMESPACE,
  ImpersonationBanner,
  ImpersonationEndedNotice,
  ImpersonationIndicator,
  useImpersonationNotice,
} from '@speed/auth-ui'
import type {
  ImpersonationBannerState,
  ImpersonationEnding,
} from '@speed/auth-ui'
import type { AdminImpersonationStarting } from '@speed/admin-ui'
import { useTranslation } from '@speed/i18n'
import { useLocationPath, useNavigate } from '@speed/route-kit'
import { httpStatusOf, useWriteFeedback } from '@speed/ui-kit'
import {
  getAuthnImpersonationStatusQueryKey,
  useAuthnImpersonationEnd,
  useAuthnImpersonationStatus,
} from './app-api/index.js'
import type { AuthnImpersonationGrant } from './app-api/index.js'
import { useAppServices } from './app-services.js'
import { isAdminPath } from './admin-routes.js'
import { TENANT_HOME_PATH } from './pages/not-found-page.js'
import { clearSelfTenants } from './tenant-self.js'

const CHECK_TTL_MAX_MS = 60_000

const CHECK_TTL_RETRY_MS = 5_000

const ORIGIN_KEY = 'demo-web.impersonation-origin'

const ENDING_NOTICE_KEYS: Readonly<Record<ImpersonationEnding, string>> = {
  ended: 'impersonation.endedNotice.ended',
  expired: 'impersonation.endedNotice.expired',
  elsewhere: 'impersonation.endedNotice.elsewhere',
}

function isInAppPath(path: string): boolean {
  return path.startsWith('/') && !path.startsWith('//')
}

function splitInAppAddress(
  address: string,
): { readonly path: string; readonly search: string } | null {
  if (!isInAppPath(address)) {
    return null
  }
  const queryIndex = address.indexOf('?')
  const path = queryIndex === -1 ? address : address.slice(0, queryIndex)
  if (!isInAppPath(path)) {
    return null
  }
  return { path, search: queryIndex === -1 ? '' : address.slice(queryIndex) }
}

function rememberImpersonationOrigin(path: string, search: string): void {
  if (!isInAppPath(path)) {
    return
  }
  try {
    window.sessionStorage.setItem(ORIGIN_KEY, `${path}${search}`)
  } catch {
  }
}

function readImpersonationOrigin(): string | null {
  try {
    const stored = window.sessionStorage.getItem(ORIGIN_KEY)
    return stored !== null && splitInAppAddress(stored) !== null
      ? stored
      : null
  } catch {
    return null
  }
}

function forgetImpersonationOrigin(): void {
  try {
    window.sessionStorage.removeItem(ORIGIN_KEY)
  } catch {
  }
}

interface LandingAddress {
  readonly address: string
  readonly path: string
  readonly search: string
}

function landingAddress(
  origin: string | null,
  grantedTenant: string | null,
): LandingAddress {
  const address = origin === null ? null : splitInAppAddress(origin)
  if (address === null) {
    return {
      address: TENANT_HOME_PATH,
      path: TENANT_HOME_PATH,
      search: '',
    }
  }
  let search = address.search
  if (
    isAdminPath(address.path) &&
    grantedTenant !== null &&
    grantedTenant !== ''
  ) {
    const params = new URLSearchParams(search)
    const currentTenant = params.get('tenant')
    if (currentTenant === null || currentTenant === '') {
      params.set('tenant', grantedTenant)
      search = `?${params.toString()}`
    }
  }
  return { address: `${address.path}${search}`, path: address.path, search }
}

const STATUS_QUERY_KEY: readonly unknown[] = getAuthnImpersonationStatusQueryKey()

function isStatusQueryKey(key: readonly unknown[]): boolean {
  return (
    key.length === STATUS_QUERY_KEY.length &&
    key.every((part, index) => part === STATUS_QUERY_KEY[index])
  )
}

interface ReadHold {
  readonly resumeOnline: boolean
  readonly releaseTransition: () => void
  released: boolean
}

export type IdentityChange = 'started' | 'ended'

export interface IdentityChangeLanding {
  readonly ending: ImpersonationEnding
}

export interface EndedImpersonationNotice {
  readonly ending: ImpersonationEnding
  readonly subject: string
  readonly focusOnMount: boolean
}

interface IdentityChangeContextValue {
  readonly applyIdentityChange: (
    change: IdentityChange,
    landing?: IdentityChangeLanding,
  ) => Promise<void>
  readonly generation: number
  readonly onImpersonationStarting: AdminImpersonationStarting
  readonly endedNotice: EndedImpersonationNotice | null
  readonly dismissEndedNotice: () => void
  readonly endedMessage: string | null
  readonly recordImpersonationTenant: (tenant: string) => void
  readonly recordImpersonationSubject: (subject: string) => void
}

const IdentityChangeContext =
  createContext<IdentityChangeContextValue | null>(null)

export function IdentityChangeProvider({
  children,
}: {
  readonly children: ReactNode
}): ReactElement {
  const { session, queryClient } = useAppServices()
  const navigate = useNavigate()
  const location = useLocationPath()
  const snapshot = useAuthState()
  const { t } = useTranslation(AUTH_UI_NAMESPACE)
  const [generation, setGeneration] = useState(0)
  const holdRef = useRef<ReadHold | null>(null)

  const [endedNotice, setEndedNotice] =
    useState<EndedImpersonationNotice | null>(null)
  const [pendingEnding, setPendingEnding] =
    useState<ImpersonationEnding | null>(null)
  const [recordedSubject, setRecordedSubject] = useState<string | null>(null)
  const recordedSubjectRef = useRef<string | null>(null)
  const recordedTenantRef = useRef<string | null>(null)
  const landedRef = useRef(false)
  const landedPathRef = useRef<string | null>(null)
  const landedFromPathRef = useRef<string | null>(null)
  const pathWatchArmedRef = useRef(false)
  const landingPrincipalRef = useRef<string | null>(null)

  const dismissEndedNotice = useCallback((): void => {
    setEndedNotice(null)
  }, [])

  const recordImpersonationTenant = useCallback((tenant: string): void => {
    recordedTenantRef.current = tenant
    if (landedRef.current) {
      landedRef.current = false
      setEndedNotice(null)
      setPendingEnding(null)
    }
  }, [])

  const recordImpersonationSubject = useCallback((subject: string): void => {
    recordedSubjectRef.current = subject
    setRecordedSubject((current) => (current === subject ? current : subject))
    if (landedRef.current) {
      landedRef.current = false
      setEndedNotice(null)
      setPendingEnding(null)
    }
  }, [])

  const endedMessage =
    pendingEnding === null || recordedSubject === null
      ? null
      : t(ENDING_NOTICE_KEYS[pendingEnding], { subject: recordedSubject })

  useEffect(() => {
    if (endedNotice === null) {
      pathWatchArmedRef.current = false
      return
    }
    const path = location.path
    if (!pathWatchArmedRef.current) {
      if (path === landedFromPathRef.current) {
        return
      }
      pathWatchArmedRef.current = true
    }
    if (path !== landedPathRef.current) {
      setEndedNotice(null)
    }
  }, [location.path, endedNotice])

  const effectivePrincipalId =
    snapshot.state === 'authenticated'
      ? (snapshot.principal?.account_id ?? '')
      : ''
  useEffect(() => {
    if (
      endedNotice === null ||
      snapshot.impersonating ||
      effectivePrincipalId === landingPrincipalRef.current
    ) {
      return
    }
    setEndedNotice(null)
  }, [endedNotice, effectivePrincipalId, snapshot.impersonating])

  const releaseReads = useCallback((): void => {
    const hold = holdRef.current
    if (hold === null) {
      return
    }
    hold.released = true
    holdRef.current = null
    hold.releaseTransition()
    if (hold.resumeOnline) {
      onlineManager.setOnline(true)
    }
  }, [])

  const holdReads = useCallback((): (() => void) => {
    let hold = holdRef.current
    if (hold === null) {
      const releaseTransition = session.beginIdentityTransition()
      void queryClient.cancelQueries()
      const created: ReadHold = {
        resumeOnline: onlineManager.isOnline(),
        releaseTransition,
        released: false,
      }
      hold = created
      holdRef.current = created
      if (created.resumeOnline) {
        setTimeout(() => {
          if (holdRef.current === created && !created.released) {
            onlineManager.setOnline(false)
          }
        }, 0)
      }
    }
    const held = hold
    return () => {
      if (holdRef.current === held) {
        releaseReads()
      }
    }
  }, [queryClient, releaseReads, session])

  useEffect(() => releaseReads, [releaseReads])

  const navigateRef = useRef(navigate)
  navigateRef.current = navigate
  const queryClientRef = useRef(queryClient)
  queryClientRef.current = queryClient
  const sessionRef = useRef(session)
  sessionRef.current = session
  const releaseReadsRef = useRef(releaseReads)
  releaseReadsRef.current = releaseReads
  const locationRef = useRef(location)
  useEffect(() => {
    locationRef.current = location
  }, [location])

  const applyIdentityChange = useCallback(
    async (
      change: IdentityChange,
      landing?: IdentityChangeLanding,
    ): Promise<void> => {
      try {
        if (change === 'started') {
          rememberImpersonationOrigin(
            locationRef.current.path,
            locationRef.current.search,
          )
          landedRef.current = false
          landedPathRef.current = null
          landedFromPathRef.current = null
          pathWatchArmedRef.current = false
          landingPrincipalRef.current = null
          recordedSubjectRef.current = null
          recordedTenantRef.current = null
          setRecordedSubject(null)
          setEndedNotice(null)
          setPendingEnding(null)
        } else if (landing !== undefined) {
          setPendingEnding(landing.ending)
        }
        // Evict every cached row except the status read: evicting a live status observer would make it re-read at once.
        queryClientRef.current.removeQueries({
          predicate: (query) => !isStatusQueryKey(query.queryKey),
        })
        clearSelfTenants()
        await sessionRef.current.restore()
        setGeneration((current) => current + 1)
        if (change === 'started') {
          navigateRef.current(TENANT_HOME_PATH)
        } else if (landing !== undefined) {
          const restored = sessionRef.current.getSnapshot()
          if (restored.impersonating || landedRef.current) {
            return
          }
          landedRef.current = true
          const current = locationRef.current
          const destination = landingAddress(
            readImpersonationOrigin(),
            recordedTenantRef.current,
          )
          const needsNavigation =
            current.path !== destination.path ||
            current.search !== destination.search
          const focusOnMount = !needsNavigation
          landingPrincipalRef.current =
            restored.state === 'authenticated'
              ? (restored.principal?.account_id ?? '')
              : ''
          landedPathRef.current = destination.path
          landedFromPathRef.current = current.path
          pathWatchArmedRef.current = focusOnMount
          setEndedNotice({
            ending: landing.ending,
            subject: recordedSubjectRef.current ?? '',
            focusOnMount,
          })
          if (needsNavigation) {
            navigateRef.current(destination.address)
          }
          forgetImpersonationOrigin()
        }
      } catch {
      } finally {
        releaseReadsRef.current()
      }
    },
    [],
  )

  return (
    <IdentityChangeContext.Provider
      value={{
        applyIdentityChange,
        generation,
        onImpersonationStarting: holdReads,
        endedNotice,
        dismissEndedNotice,
        endedMessage,
        recordImpersonationTenant,
        recordImpersonationSubject,
      }}
    >
      {children}
    </IdentityChangeContext.Provider>
  )
}

export function useIdentityChange(): IdentityChangeContextValue {
  const value = useContext(IdentityChangeContext)
  if (value === null) {
    throw new Error('useIdentityChange must be called within an IdentityChangeProvider')
  }
  return value
}

export function isNotImpersonating(error: unknown): boolean {
  // Only the end route still answers a bare 404; the status route answers 200
  // without a grant once an impersonation has ended.
  return httpStatusOf(error) === 404
}

export function useImpersonationStatus(
  enabled: boolean,
): AuthnImpersonationGrant | undefined {
  const { session, queryClient } = useAppServices()
  const { applyIdentityChange, recordImpersonationTenant } =
    useIdentityChange()
  const status = useAuthnImpersonationStatus({ query: { enabled } })

  useEffect(() => {
    if (!enabled) {
      queryClient.removeQueries({ queryKey: STATUS_QUERY_KEY })
    }
  }, [enabled, queryClient])

  const enabledSince = useRef<number | null>(null)
  if (!enabled) {
    enabledSince.current = null
  } else if (enabledSince.current === null) {
    enabledSince.current = Date.now()
  }
  const periodStart = enabledSince.current ?? Number.POSITIVE_INFINITY

  const settled =
    status.data !== undefined && status.dataUpdatedAt >= periodStart
      ? status.data
      : undefined
  const notImpersonating = settled !== undefined && settled.grant === undefined
  const grant = settled?.grant

  const grantedTenant = grant?.tenant
  useEffect(() => {
    if (grantedTenant !== undefined) {
      recordImpersonationTenant(grantedTenant)
    }
  }, [grantedTenant, recordImpersonationTenant])

  const expiryAtRef = useRef<number | null>(null)
  const handledPeriod = useRef(false)
  useEffect(() => {
    if (!enabled) {
      handledPeriod.current = false
      return undefined
    }
    if (!notImpersonating || handledPeriod.current) {
      return undefined
    }
    handledPeriod.current = true
    let cancelled = false
    let timer: ReturnType<typeof setTimeout> | undefined
    const deadline = Date.now() + CHECK_TTL_MAX_MS
    const ending: ImpersonationEnding =
      expiryAtRef.current !== null && Date.now() >= expiryAtRef.current
        ? 'expired'
        : 'elsewhere'

    const retry = async (): Promise<void> => {
      try {
        await session.restore()
      } catch {
      }
      if (!session.getSnapshot().impersonating) {
        await applyIdentityChange('ended', { ending })
        return
      }
      if (cancelled) {
        return
      }
      scheduleRetry()
    }

    const scheduleRetry = (): void => {
      if (cancelled || Date.now() >= deadline) {
        return
      }
      timer = setTimeout(() => {
        void retry()
      }, CHECK_TTL_RETRY_MS)
    }

    void (async (): Promise<void> => {
      await applyIdentityChange('ended', { ending })
      if (cancelled || !session.getSnapshot().impersonating) {
        return
      }
      scheduleRetry()
    })()

    return () => {
      cancelled = true
      if (timer !== undefined) {
        clearTimeout(timer)
      }
    }
  }, [enabled, notImpersonating, applyIdentityChange, session])

  const endsAt =
    grant === undefined ? null : Date.parse(grant.ends_at)

  const [expiryAt, setExpiryAt] = useState<number | null>(null)
  useEffect(() => {
    expiryAtRef.current = expiryAt
  }, [expiryAt])
  useEffect(() => {
    if (!enabled) {
      expiryAtRef.current = null
      setExpiryAt(null)
    }
  }, [enabled])
  useEffect(() => {
    if (endsAt === null || Number.isNaN(endsAt)) {
      return
    }
    setExpiryAt((current) => (current === endsAt ? current : endsAt))
  }, [endsAt])

  useEffect(() => {
    if (!enabled || expiryAt === null) {
      return undefined
    }
    let cancelled = false
    let timer: ReturnType<typeof setTimeout> | undefined
    const deadline = expiryAt + CHECK_TTL_MAX_MS

    const retry = async (): Promise<void> => {
      try {
        await session.restore()
      } catch {
      }
      if (!session.getSnapshot().impersonating) {
        await applyIdentityChange('ended', { ending: 'expired' })
        return
      }
      if (cancelled) {
        return
      }
      scheduleRetry()
    }

    const scheduleRetry = (): void => {
      if (cancelled || Date.now() >= deadline) {
        return
      }
      timer = setTimeout(() => {
        void retry()
      }, CHECK_TTL_RETRY_MS)
    }

    const atExpiry = async (): Promise<void> => {
      await applyIdentityChange('ended', { ending: 'expired' })
      if (cancelled || !session.getSnapshot().impersonating) {
        return
      }
      scheduleRetry()
    }

    timer = setTimeout(
      () => {
        void atExpiry()
      },
      Math.max(0, expiryAt - Date.now()),
    )
    return () => {
      cancelled = true
      if (timer !== undefined) {
        clearTimeout(timer)
      }
    }
  }, [enabled, expiryAt, applyIdentityChange, session])

  return grant
}

export interface ImpersonationNoticeState {
  readonly impersonation: ImpersonationBannerState | null
  readonly identityKey: string
  readonly onEnd: () => void
  readonly pending: boolean
  readonly failureCode: string | null
  readonly endedMessage: string | null
}

export function useImpersonationNoticeState(
  grant: AuthnImpersonationGrant | undefined,
): ImpersonationNoticeState {
  const snapshot = useAuthState()
  const { session } = useAppServices()
  const {
    applyIdentityChange,
    generation,
    endedMessage,
    recordImpersonationSubject,
  } = useIdentityChange()
  const endImpersonation = useAuthnImpersonationEnd()
  const { t } = useTranslation(AUTH_UI_NAMESPACE)
  const feedback = useWriteFeedback()

  const impersonating =
    snapshot.state === 'authenticated' && snapshot.impersonating

  const [withheld, setWithheld] = useState(false)

  const stopReRead = useRef<(() => void) | null>(null)
  useEffect(
    () => () => {
      stopReRead.current?.()
    },
    [],
  )

  useEffect(() => {
    if (!impersonating) {
      setWithheld(false)
    }
  }, [impersonating])

  const holdUntilSettled = useCallback(async (): Promise<void> => {
    stopReRead.current?.()
    let cancelled = false
    let timer: ReturnType<typeof setTimeout> | undefined
    stopReRead.current = () => {
      cancelled = true
      if (timer !== undefined) {
        clearTimeout(timer)
      }
    }
    const deadline = Date.now() + CHECK_TTL_MAX_MS

    const scheduleOrRelease = (): void => {
      if (cancelled) {
        return
      }
      if (Date.now() >= deadline) {
        setWithheld(false)
        return
      }
      timer = setTimeout(() => {
        void retry()
      }, CHECK_TTL_RETRY_MS)
    }

    const retry = async (): Promise<void> => {
      try {
        await session.restore()
      } catch {
      }
      if (cancelled) {
        return
      }
      if (!session.getSnapshot().impersonating) {
        await applyIdentityChange('ended', { ending: 'ended' })
        return
      }
      scheduleOrRelease()
    }

    await applyIdentityChange('ended', { ending: 'ended' })
    if (cancelled || !session.getSnapshot().impersonating) {
      return
    }
    scheduleOrRelease()
  }, [applyIdentityChange, session])

  const inFlight = useRef(false)
  const end = useCallback((): void => {
    if (inFlight.current) {
      return
    }
    inFlight.current = true
    void feedback
      .run(async () => {
        try {
          await endImpersonation.mutateAsync()
        } catch (error) {
          if (!isNotImpersonating(error)) {
            throw error
          }
        }
        if (session.getSnapshot().impersonating) {
          setWithheld(true)
        }
        void holdUntilSettled()
        return null
      })
      .finally(() => {
        inFlight.current = false
      })
  }, [endImpersonation, feedback, holdUntilSettled, session])

  const principal = snapshot.principal
  const username =
    principal?.identifiers.find((identifier) => identifier.kind === 'username')
      ?.value ?? ''
  const subject =
    principal === null
      ? ''
      : principal.display_name !== '' && username !== ''
        ? `${principal.display_name} (${username})`
        : username !== ''
          ? username
          : principal.display_name !== ''
            ? principal.display_name
            : t('impersonation.accountUnavailable')

  const resetFeedback = feedback.reset
  useEffect(() => {
    if (impersonating && !withheld) {
      resetFeedback()
    }
  }, [impersonating, withheld, subject, resetFeedback])

  useEffect(() => {
    if (impersonating && subject !== '') {
      recordImpersonationSubject(subject)
    }
  }, [impersonating, subject, recordImpersonationSubject])

  const outcome = feedback.outcome

  return {
    impersonation:
      impersonating && !withheld
        ? {
            subject,
            ...(grant === undefined
              ? {}
              : {
                  tenant: grant.tenant,
                  expiresAt: new Date(grant.ends_at),
                  grantId: grant.id,
                }),
          }
        : null,
    identityKey: `${principal?.account_id ?? ''}:${generation}`,
    onEnd: end,
    pending: feedback.pending,
    failureCode: outcome?.kind === 'failure' ? outcome.code : null,
    endedMessage,
  }
}

export function ImpersonationBannerSlot(): ReactElement | null {
  const notice = useImpersonationNotice()
  if (notice === null) {
    return null
  }
  return (
    <ImpersonationBanner
      impersonation={notice.impersonation}
      onEnd={notice.end}
      pending={notice.pending}
      failureCode={notice.failureCode}
      endedMessage={notice.endedMessage}
      collapsed={notice.collapsed}
      onToggleCollapsed={notice.toggle}
      regionId={notice.regionId}
    />
  )
}

export function ImpersonationEndedNoticeSlot(): ReactElement | null {
  const value = useContext(IdentityChangeContext)
  if (value === null || value.endedNotice === null) {
    return null
  }
  return (
    <ImpersonationEndedNotice
      ending={value.endedNotice.ending}
      subject={value.endedNotice.subject}
      onDismiss={value.dismissEndedNotice}
      focusOnMount={value.endedNotice.focusOnMount}
    />
  )
}

export function ImpersonationChip({
  narrow = false,
}: {
  readonly narrow?: boolean
} = {}): ReactElement | null {
  const notice = useImpersonationNotice()
  if (notice === null) {
    return null
  }
  return (
    <ImpersonationIndicator
      impersonation={notice.impersonation}
      expanded={!notice.collapsed}
      controls={notice.regionId}
      onToggle={notice.toggle}
      compact={narrow}
    />
  )
}
