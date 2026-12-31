/** The notice a host mounts in its app frame while the session is
 * impersonating: a presentational banner over host-supplied state. */

import { useEffect, useState } from 'react'
import type { ReactElement } from 'react'
import Alert from '@mui/material/Alert'
import Box from '@mui/material/Box'
import Button from '@mui/material/Button'
import IconButton from '@mui/material/IconButton'
import Typography from '@mui/material/Typography'
import type { Theme } from '@mui/material/styles'
import {
  AnnouncementRegion,
  useActivationGuard,
  useFormatInstant,
  visuallyHiddenSx,
} from '@speed/ui-kit'
import { useAuthUiTranslation } from './internal/translation.js'
import { InlineError } from './internal/inline-error.js'

/** What the host knows about the current impersonation. The tenant and
 * expiry come from the host's status read; when it could not read them
 * the banner and the end control still render. */
export interface ImpersonationBannerState {
  /** The impersonated account's display name, already resolved to text. */
  readonly subject: string
  /** The tenant identifier the impersonation runs in, when known. */
  readonly tenant?: string
  /** When the impersonation ends, when known. */
  readonly expiresAt?: Date
  /** The grant's stable identity: a new grant is a new impersonation, which the
   * collapse state resets on, unlike the subject, whose text may change within a
   * grant. */
  readonly grantId?: string
}

/** The host owns the impersonation status, the shared end attempt and the
 * collapse state; the banner renders the notice and announces the shared
 * live region. */
export interface ImpersonationBannerProps {
  /** The current impersonation, or null when none is active. */
  readonly impersonation: ImpersonationBannerState | null
  /** Starts the host's one end-impersonation write attempt. */
  readonly onEnd: () => void
  /** Whether that shared attempt is in flight. The end control stays
   * focusable and carries `aria-disabled` and `aria-busy` while it is,
   * and the account menu's own end item is disabled beside it. */
  readonly pending?: boolean
  /** The attempt's failure code, rendered inside the banner. */
  readonly failureCode?: string | null
  /** The end statement announced in the permanent live region when the
   * impersonation disappears; omitted or null falls back to the generic
   * ended sentence. */
  readonly endedMessage?: string | null
  /** Whether the banner renders its one-line collapsed form. Defaults to
   * false. */
  readonly collapsed?: boolean
  /** Toggles the banner between expanded and collapsed. The collapse/expand
   * control renders only when it is supplied. */
  readonly onToggleCollapsed?: () => void
  /** The visible region's id, named by the header indicator's
   * `aria-controls`. */
  readonly regionId?: string
}

const MINUTE_MS = 60_000
const EXPIRING_SOON_MINUTES = 2
const EXPIRING_SOON_MS = EXPIRING_SOON_MINUTES * MINUTE_MS
const MAX_TIMER_DELAY_MS = 2_147_483_647

const bannerSx = {
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  columnGap: 0.5,
  rowGap: 1,
  px: 1,
  py: 0.5,
  minHeight: 40,
  // The role's own fill and label pair: contrastText is chosen to read on
  // main in both modes. Painting main here is what makes that pair true.
  backgroundColor: 'warning.main',
  color: 'warning.contrastText',
} as const

const collapsedBannerSx = {
  ...bannerSx,
  flexWrap: 'nowrap',
  px: 0.5,
  columnGap: 0.25,
} as const

const detailsSx = {
  flexGrow: 1,
  flexBasis: 0,
  minWidth: 0,
  overflow: 'hidden',
  margin: 0,
} as const

const collapsedDetailsSx = {
  ...detailsSx,
  display: 'flex',
  alignItems: 'center',
  columnGap: 0.25,
  whiteSpace: 'nowrap',
} as const

const subjectSx = {
  display: 'inline-block',
  maxWidth: 'min(16ch, 100%)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  verticalAlign: 'bottom',
} as const

// An inline-block with `overflow: hidden` takes its bottom margin edge as its
// baseline, so the default alignment lifts it above the surrounding text.
const tenantSx = {
  display: 'inline-block',
  maxWidth: 'min(24ch, 100%)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  verticalAlign: 'bottom',
} as const

const shortAffixSx = {
  flexShrink: 0,
  whiteSpace: 'nowrap',
} as const

// A flex item trims trailing whitespace, so the template's spacing between an
// affix and the subject lives in its own preformatted box.
const shortGapSx = {
  flexShrink: 0,
  whiteSpace: 'pre',
} as const

const shortSubjectSx = {
  display: 'inline-block',
  maxWidth: 'min(8ch, 100%)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  verticalAlign: 'bottom',
  flexShrink: 1,
  minWidth: 0,
} as const

const shortActingAsSx = {
  display: 'inline-flex',
  alignItems: 'center',
  fontWeight: 600,
  minWidth: 0,
} as const

const controlsSx = (theme: Theme) => ({
  display: 'flex',
  alignItems: 'center',
  gap: 0.25,
  flexShrink: 0,
  [theme.breakpoints.down('sm')]: {
    flexBasis: '100%',
    justifyContent: 'flex-end',
  },
})

const collapsedControlsSx = {
  display: 'flex',
  alignItems: 'center',
  flexShrink: 0,
} as const

/** Stands in for the subject while the acting-as template is split, so
 * the subject alone can carry the bounded style. A private-use character,
 * outside anything a bundle would contain. */
const SUBJECT_SLOT = '\uE000'

/** The acting-as sentence with its subject interpolated into its own
 * bounded element. A bundle that does not carry the placeholder exactly
 * once falls back to the plain interpolated sentence. */
function ActingAs({ subject }: { readonly subject: string }): ReactElement {
  const { t } = useAuthUiTranslation()
  const parts = t('impersonation.actingAs', {
    subject: SUBJECT_SLOT,
  }).split(SUBJECT_SLOT)
  if (parts.length !== 2) {
    return <>{t('impersonation.actingAs', { subject })}</>
  }
  const [before, after] = parts as [string, string]
  return (
    <>
      {before === '' ? null : before}
      <Box component="span" title={subject} sx={subjectSx}>
        {subject}
      </Box>
      {after === '' ? null : after}
    </>
  )
}

/** The collapsed acting-as line, with a narrower bound on the subject. */
function ShortActingAs({
  subject,
}: {
  readonly subject: string
}): ReactElement {
  const { t } = useAuthUiTranslation()
  const parts = t('impersonation.actingAsShort', {
    subject: SUBJECT_SLOT,
  }).split(SUBJECT_SLOT)
  if (parts.length !== 2) {
    return <>{t('impersonation.actingAsShort', { subject })}</>
  }
  const [before, after] = parts as [string, string]
  const beforeText = before.trimEnd()
  const beforeSpace = before.slice(beforeText.length)
  const afterText = after.trimStart()
  const afterSpace = after.slice(0, after.length - afterText.length)
  return (
    <>
      {beforeText === '' ? null : (
        <Box component="span" sx={shortAffixSx}>
          {beforeText}
        </Box>
      )}
      {beforeSpace === '' ? null : (
        <Box component="span" sx={shortGapSx}>
          {beforeSpace}
        </Box>
      )}
      <Box component="span" title={subject} sx={shortSubjectSx}>
        {subject}
      </Box>
      {afterSpace === '' ? null : (
        <Box component="span" sx={shortGapSx}>
          {afterSpace}
        </Box>
      )}
      {afterText === '' ? null : (
        <Box component="span" sx={shortAffixSx}>
          {afterText}
        </Box>
      )}
    </>
  )
}

function FactSeparator({
  compact = false,
}: {
  readonly compact?: boolean
}): ReactElement {
  return (
    <Box
      component="span"
      aria-hidden="true"
      sx={{
        mx: compact ? 0 : 0.25,
        opacity: 0.75,
        '&::before': { content: '"·"' },
      }}
    />
  )
}

/** The collapse/expand glyph, decorative: the IconButton carries the accessible
 * name. */
function FoldIcon({ expanded }: { readonly expanded: boolean }): ReactElement {
  return (
    <svg
      aria-hidden="true"
      focusable="false"
      viewBox="0 0 24 24"
      width={20}
      height={20}
      fill="none"
      stroke="currentColor"
      strokeWidth={1.8}
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <path d={expanded ? 'M6 15l6-6 6 6' : 'M6 9l6 6 6-6'} />
    </svg>
  )
}

/** The absolute instant for an expiry, or null when the value is absent,
 * malformed or formats to nothing. */
function usableExpiry(
  formatTime: ReturnType<typeof useFormatInstant>,
  expiresAt: Date | null | undefined,
): { readonly date: Date; readonly formatted: string } | null {
  if (expiresAt === undefined || expiresAt === null) {
    return null
  }
  if (Number.isNaN(expiresAt.getTime())) {
    return null
  }
  const formatted = formatTime(expiresAt, { style: 'long' })
  return formatted === '' ? null : { date: expiresAt, formatted }
}

/** Milliseconds until the remaining-time display next changes, or null when
 * it is already at its last state. */
function nextRefreshDelay(remainingMs: number): number | null {
  if (remainingMs <= MINUTE_MS) {
    return null
  }
  if (remainingMs <= EXPIRING_SOON_MS) {
    return remainingMs - MINUTE_MS
  }
  const minutes = Math.ceil(remainingMs / MINUTE_MS)
  return remainingMs - (minutes - 1) * MINUTE_MS
}

/**
 * Renders the banner and its permanent live region from host-supplied state,
 * and starts the host's one end attempt; it never reads the session or changes
 * the impersonation at expiry.
 */
export function ImpersonationBanner({
  impersonation,
  onEnd,
  pending = false,
  failureCode = null,
  endedMessage = null,
  collapsed = false,
  onToggleCollapsed,
  regionId,
}: ImpersonationBannerProps) {
  const { t } = useAuthUiTranslation()
  const formatTime = useFormatInstant()
  // Refuse the click through the guard, not a native disabled state, so the
  // focused end control keeps focus while its attempt runs.
  const guardedEnd = useActivationGuard(onEnd, { busy: pending })

  const expiry = usableExpiry(formatTime, impersonation?.expiresAt)
  const expiryMs = expiry?.date.getTime() ?? null
  const [clock, setClock] = useState(() => ({ expiryMs, now: Date.now() }))
  if (clock.expiryMs !== expiryMs) {
    setClock({ expiryMs, now: Date.now() })
  }
  const now = clock.expiryMs === expiryMs ? clock.now : Date.now()
  useEffect(() => {
    if (expiryMs === null) {
      return
    }
    const delay = nextRefreshDelay(expiryMs - now)
    if (delay === null) {
      return
    }
    const timer = window.setTimeout(
      () => setClock({ expiryMs, now: Date.now() }),
      Math.min(delay, MAX_TIMER_DELAY_MS),
    )
    return () => window.clearTimeout(timer)
  }, [expiryMs, now])

  const remainingMs = expiryMs === null ? null : expiryMs - now
  const inExpiringWindow =
    remainingMs !== null && remainingMs <= EXPIRING_SOON_MS
  const underMinute = remainingMs !== null && remainingMs <= MINUTE_MS
  let expiryText: string | null = null
  if (remainingMs !== null) {
    if (underMinute) {
      expiryText = t('impersonation.remainingUnderMinute')
    } else if (inExpiringWindow) {
      expiryText = t('impersonation.expiringSoon', {
        minutes: EXPIRING_SOON_MINUTES,
      })
    } else {
      expiryText = t('impersonation.remaining', {
        count: Math.ceil(remainingMs / MINUTE_MS),
      })
    }
  }
  const emphasized = inExpiringWindow

  // The region lives for the component's whole life and writes each message
  // empty first, so a first mount that already impersonates is announced; the
  // subject and ended flag are already settled in this commit.
  const subject = impersonation?.subject ?? null
  const [displayedSubject, setDisplayedSubject] = useState<string | null>(
    subject,
  )
  const [ended, setEnded] = useState(false)
  if (subject !== displayedSubject) {
    setEnded(subject === null && displayedSubject !== null)
    setDisplayedSubject(subject)
  }

  const announcement =
    displayedSubject === null
      ? null
      : t('impersonation.actingAs', { subject: displayedSubject })
  const endedText = ended
    ? (endedMessage ?? t('impersonation.ended'))
    : null
  const expiringAnnouncement =
    inExpiringWindow && displayedSubject !== null
      ? t('impersonation.expiringSoonAnnouncement', {
          minutes: EXPIRING_SOON_MINUTES,
        })
      : null
  const liveText = endedText ?? expiringAnnouncement ?? announcement

  const timeSx = emphasized
    ? { fontWeight: 600 }
    : undefined
  const timeAttributes =
    expiry === null
      ? null
      : {
          dateTime: expiry.date.toISOString(),
          title: t('impersonation.expiresAt', {
            expiresAt: expiry.formatted,
          }),
        }

  return (
    <>
      {/* The one live region, mounted for the component's whole life. The
          always-hidden box keeps MUI's `overflow: auto` message slot from
          becoming a scroll container, which Chromium treats as a keyboard
          focus stop. */}
      <Box
        sx={{
          ...visuallyHiddenSx,
          '& .MuiAlert-message': { overflow: 'hidden' },
        }}
      >
        {/* The live role and the empty-first write belong to the shared region
            inside; the Alert carries no role, so the announcement is made
            once. */}
        <Alert severity="success" role="none" sx={{ width: '100%' }}>
          <AnnouncementRegion message={liveText} />
        </Alert>
      </Box>
      {impersonation !== null && (
        <Box
          component="section"
          id={regionId}
          aria-label={t('impersonation.regionLabel')}
          // MUI's modal scroll lock pads `mui-fixed` elements by the scrollbar width, as it pads the body; the padding falls inside this fill, so the row-end controls stay put.
          className="mui-fixed"
          sx={collapsed ? collapsedBannerSx : bannerSx}
        >
          {collapsed ? (
            <Typography
              component="p"
              variant="body2"
              sx={{
                ...collapsedDetailsSx,
                '& time': {
                  flexShrink: 0,
                  whiteSpace: 'nowrap',
                  ...(timeSx ?? {}),
                },
              }}
            >
              <Box component="span" sx={shortActingAsSx}>
                <ShortActingAs subject={impersonation.subject} />
              </Box>
              {expiryText !== null && timeAttributes !== null && (
                <>
                  <FactSeparator compact />
                  <time {...timeAttributes}>{expiryText}</time>
                </>
              )}
            </Typography>
          ) : (
            <Typography
              component="p"
              variant="body2"
              sx={{
                ...detailsSx,
                ...(timeSx === undefined ? {} : { '& time': timeSx }),
              }}
            >
              <Box component="span" sx={{ fontWeight: 600 }}>
                <ActingAs subject={impersonation.subject} />
              </Box>
              {impersonation.tenant !== undefined && (
                <>
                  <FactSeparator />
                  <Box
                    component="span"
                    title={impersonation.tenant}
                    sx={tenantSx}
                  >
                    {t('impersonation.tenant', {
                      tenant: impersonation.tenant,
                    })}
                  </Box>
                </>
              )}
              {expiryText !== null && timeAttributes !== null && (
                <>
                  <FactSeparator />
                  <time {...timeAttributes}>{expiryText}</time>
                </>
              )}
              <FactSeparator />
              <Box component="span">
                {t('impersonation.managementUnavailable')}
              </Box>
            </Typography>
          )}
          <Box sx={collapsed ? collapsedControlsSx : controlsSx}>
            <Button
              type="button"
              size="small"
              variant={collapsed ? 'text' : 'outlined'}
              color="inherit"
              aria-disabled={pending || undefined}
              aria-busy={pending || undefined}
              onClick={guardedEnd}
              sx={{ px: collapsed ? 0.25 : 0.75 }}
            >
              {t(
                pending
                  ? 'impersonation.ending'
                  : 'impersonation.end',
              )}
            </Button>
            {onToggleCollapsed !== undefined && (
              <IconButton
                size="small"
                color="inherit"
                aria-label={t(
                  collapsed
                    ? 'impersonation.expand'
                    : 'impersonation.collapse',
                )}
                aria-expanded={!collapsed}
                onClick={onToggleCollapsed}
                sx={collapsed ? { p: 0.25 } : undefined}
              >
                <FoldIcon expanded={!collapsed} />
              </IconButton>
            )}
          </Box>
          {failureCode !== null && (
            <Box sx={{ flexBasis: '100%' }}>
              <InlineError code={failureCode} />
            </Box>
          )}
        </Box>
      )}
    </>
  )
}
