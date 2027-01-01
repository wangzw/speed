/** The consent screen a host renders when a client program asks to act on the
 * signed-in user's behalf: reads the pending request through host-bound
 * operations, shows its facts, and submits the user's decision. */

import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import type { ChangeEvent } from 'react'
import Box from '@mui/material/Box'
import Button from '@mui/material/Button'
import CircularProgress from '@mui/material/CircularProgress'
import FormControlLabel from '@mui/material/FormControlLabel'
import Radio from '@mui/material/Radio'
import RadioGroup from '@mui/material/RadioGroup'
import Typography from '@mui/material/Typography'
import {
  ActionButton,
  ActionRow,
  errorCodeOf,
  httpStatusOf,
  useActivationGuard,
  visuallyHiddenSx,
} from '@speed/ui-kit'
import { useAuthUiTranslation } from './internal/translation.js'
import { InlineError } from './internal/inline-error.js'
import { RetryAction } from './internal/retry-action.js'
import type { HeadingLevel } from './internal/heading.js'

/** What the viewer decides about the request. */
export type AuthorizeDecision = 'approve' | 'deny'

/** The request as the screen renders it: the client asking for access, where
 * it would send the user back, and the organizations the viewer may limit the
 * access to. */
export interface AuthorizeRequestSummary {
  /** The client program that started the request. */
  readonly client: {
    readonly id: string
    readonly name: string
    /** Whether the name is the program's own claim rather than a
     * deployment registration. */
    readonly selfDescribed: boolean
  }
  /** The host and port of the redirect address. */
  readonly redirectHost: string
  /** The viewer's organizations, offered as the access scope. */
  readonly tenants: readonly string[]
}

/**
 * The authorization operations the screen drives, bound by the host to the
 * generated authorization operations. When either operation is refused, the
 * screen reads the `status` and `code` off the error the host's API client
 * throws.
 */
export interface AuthorizeOperations {
  /** Reads the pending request a request identifier points to. */
  readonly readRequest: (request: string) => Promise<AuthorizeRequestSummary>
  /**
   * Submits the decision. `tenant` is an organization name and applies to
   * `approve` only; omitting it leaves the access unrestricted.
   */
  readonly decide: (
    request: string,
    decision: AuthorizeDecision,
    tenant?: string,
  ) => Promise<{ readonly redirectTo: string }>
}

/** The host supplies the request identifier, the bound operations, an error
 * read from the landing fragment, and the navigation callback. */
export interface AuthorizeConsentScreenProps {
  /** The pending request's identifier. May be omitted when `initialError`
   * already ends the screen. */
  readonly request?: string
  /** The host-bound authorization operations. */
  readonly operations: AuthorizeOperations
  /**
   * A failure the host read from the landing fragment and normalized to an
   * `authn.<code>` key, such as `authn.client_unknown` or
   * `authn.redirect_uri_mismatch`. When present the screen reads no request
   * and offers no decision.
   */
  readonly initialError?: string
  /** Hands the server's redirect URL to the host, which navigates. */
  readonly onRedirect: (url: string) => void
  /**
   * Navigates to the host's home page. When given, every terminal state
   * offers it as its one action; a callback that throws leaves the screen as
   * it is.
   */
  readonly onHome?: () => void
  /**
   * The heading element the screen's title renders as; `'h1'` by default (the
   * screen is normally the page).
   */
  readonly headingLevel?: HeadingLevel
}

/** The RadioGroup's value when the viewer has not chosen a scope. A symbol
 * keeps the group controlled from its first render and never equals a tenant
 * name or the unrestricted option's empty value. */
const NOTHING_CHOSEN = Symbol('nothing-chosen')

type TerminalReason =
  | 'clientUnknown'
  | 'redirectMismatch'
  | 'requestInvalid'
  | 'cannotApprove'

type Phase =
  | { readonly kind: 'loading' }
  | { readonly kind: 'readFailed'; readonly code: string }
  | { readonly kind: 'retrying'; readonly code: string }
  | {
      readonly kind: 'ready'
      readonly request: string
      readonly summary: AuthorizeRequestSummary
    }
  | { readonly kind: 'terminal'; readonly reason: TerminalReason }
  | { readonly kind: 'terminal'; readonly reason: 'generic'; readonly code: string }

function terminalReasonOf(error: unknown): TerminalReason | null {
  const status = httpStatusOf(error)
  const code = errorCodeOf(error)
  if (status === 404 || code === 'authn.authorize_request_invalid') {
    return 'requestInvalid'
  }
  if (
    status === 401 ||
    status === 403 ||
    code === 'authn.browser_session_required'
  ) {
    return 'cannotApprove'
  }
  if (code === 'authn.client_unknown') {
    return 'clientUnknown'
  }
  if (code === 'authn.redirect_uri_mismatch') {
    return 'redirectMismatch'
  }
  return null
}

function initialPhase(
  initialError: string | undefined,
  request: string | undefined,
): Phase {
  if (initialError !== undefined) {
    if (initialError === 'authn.client_unknown') {
      return { kind: 'terminal', reason: 'clientUnknown' }
    }
    if (initialError === 'authn.redirect_uri_mismatch') {
      return { kind: 'terminal', reason: 'redirectMismatch' }
    }
    if (initialError === 'authn.authorize_request_invalid') {
      return { kind: 'terminal', reason: 'requestInvalid' }
    }
    if (initialError === 'authn.browser_session_required') {
      return { kind: 'terminal', reason: 'cannotApprove' }
    }
    return { kind: 'terminal', reason: 'generic', code: initialError }
  }
  if (request === undefined) {
    return { kind: 'terminal', reason: 'requestInvalid' }
  }
  return { kind: 'loading' }
}

/**
 * Reads the pending authorization request once and renders the client, its
 * redirect host and the organization scope; the viewer approves or denies, and
 * a landed decision's redirect URL goes to the host.
 */
export function AuthorizeConsentScreen({
  request,
  operations,
  initialError,
  onRedirect,
  onHome,
  headingLevel = 'h1',
}: AuthorizeConsentScreenProps) {
  const { t } = useAuthUiTranslation()
  const legendId = useId()
  const hintId = useId()
  const [attempt, setAttempt] = useState(0)
  const [phase, setPhase] = useState<Phase>(() =>
    initialPhase(initialError, request),
  )
  // Reading operations through a ref keeps a new operations object for the
  // same request from re-arming the read.
  const operationsRef = useRef(operations)
  const onRedirectRef = useRef(onRedirect)
  useLayoutEffect(() => {
    operationsRef.current = operations
    onRedirectRef.current = onRedirect
  })
  // A decision belongs to the read it was made on: a later read, an initial
  // error or an unmount makes its outcome stale.
  const readGenerationRef = useRef(0)
  const mountedRef = useRef(true)
  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])
  // The chosen organization: null means none chosen, the empty string the
  // unrestricted option, any other value a tenant name.
  const [choice, setChoice] = useState<string | null>(null)
  const [pending, setPending] = useState(false)
  const [settled, setSettled] = useState(false)
  const [decideError, setDecideError] = useState<string | null>(null)
  // The scope stays focusable; its selection is frozen while a decision is in
  // flight and once one has landed.
  const scopeFrozen = pending || settled
  const guardedScopeChange = useActivationGuard(
    (event: ChangeEvent<HTMLInputElement>) => setChoice(event.target.value),
    { busy: scopeFrozen },
  )

  useEffect(() => {
    readGenerationRef.current += 1
    if (initialError !== undefined) {
      setPhase(initialPhase(initialError, request))
      return
    }
    if (request === undefined) {
      setPhase({ kind: 'terminal', reason: 'requestInvalid' })
      return
    }
    let cancelled = false
    // A retried read keeps its failure face mounted, so the retry control
    // stays in the document and holds focus while the read is in flight.
    setPhase((current) =>
      current.kind === 'retrying' ? current : { kind: 'loading' },
    )
    setChoice(null)
    setPending(false)
    setSettled(false)
    setDecideError(null)
    operationsRef.current.readRequest(request).then(
      (summary) => {
        if (cancelled) {
          return
        }
        setChoice(
          summary.tenants.length === 1 ? (summary.tenants[0] ?? null) : null,
        )
        setPhase({ kind: 'ready', request, summary })
      },
      (error: unknown) => {
        if (cancelled) {
          return
        }
        const reason = terminalReasonOf(error)
        setPhase(
          reason === null
            ? { kind: 'readFailed', code: errorCodeOf(error) }
            : { kind: 'terminal', reason },
        )
      },
    )
    return () => {
      cancelled = true
    }
  }, [request, initialError, attempt])

  // The terminal screen replaces whichever control held focus, so focus
  // moves to its title; a viewer who moved focus elsewhere keeps it.
  const terminalHeading = useRef<HTMLHeadingElement>(null)
  useLayoutEffect(() => {
    if (phase.kind !== 'terminal') {
      return
    }
    const active = document.activeElement
    if (
      active !== null &&
      active !== document.body &&
      (!(active instanceof HTMLElement) || active.isConnected)
    ) {
      return
    }
    terminalHeading.current?.focus()
  }, [phase])

  const readyHeading = useRef<HTMLHeadingElement>(null)
  const previousPhaseKind = useRef<Phase['kind']>(phase.kind)
  useLayoutEffect(() => {
    const retried = previousPhaseKind.current === 'retrying'
    previousPhaseKind.current = phase.kind
    if (!retried || phase.kind !== 'ready') {
      return
    }
    const active = document.activeElement
    if (
      active !== null &&
      active !== document.body &&
      (!(active instanceof HTMLElement) || active.isConnected)
    ) {
      return
    }
    readyHeading.current?.focus()
  }, [phase])

  const retry = (): void => {
    setPhase((current) =>
      current.kind === 'readFailed'
        ? { kind: 'retrying', code: current.code }
        : current,
    )
    setAttempt((value) => value + 1)
  }

  const decide = (decision: AuthorizeDecision): void => {
    if (phase.kind !== 'ready' || pending || settled) {
      return
    }
    // The decision applies to the summary on screen, which was read for this
    // request; a newer prop the screen has not read yet is not sent.
    const request = phase.request
    const generation = readGenerationRef.current
    setPending(true)
    setDecideError(null)
    const chosen =
      decision === 'approve' && choice !== null && choice !== ''
        ? choice
        : undefined
    const answer =
      chosen === undefined
        ? operations.decide(request, decision)
        : operations.decide(request, decision, chosen)
    answer.then(
      (result) => {
        if (!mountedRef.current || readGenerationRef.current !== generation) {
          return
        }
        setPending(false)
        setSettled(true)
        try {
          onRedirectRef.current(result.redirectTo)
        } catch {
          // A throwing host callback is not a failure of the decision.
        }
      },
      (error: unknown) => {
        if (!mountedRef.current || readGenerationRef.current !== generation) {
          return
        }
        setPending(false)
        const reason = terminalReasonOf(error)
        if (reason !== null) {
          setPhase({ kind: 'terminal', reason })
          return
        }
        setDecideError(errorCodeOf(error))
      },
    )
  }

  if (phase.kind === 'terminal') {
    const homeAction =
      onHome === undefined ? null : (
        <Button
          type="button"
          variant="contained"
          fullWidth
          onClick={() => {
            try {
              onHome()
            } catch {
              // A throwing host callback is not a failure of this screen.
            }
          }}
        >
          {t('authorize.home')}
        </Button>
      )
    if (phase.reason === 'generic') {
      return (
        <Box sx={{ display: 'flex', flexDirection: 'column', gap: 1 }}>
          <Typography
            ref={terminalHeading}
            component={headingLevel}
            tabIndex={-1}
            variant="h5"
          >
            {t('authorize.error.title')}
          </Typography>
          <Typography color="text.secondary">
            {t('authorize.error.description')}
          </Typography>
          <InlineError code={phase.code} />
          {homeAction}
        </Box>
      )
    }
    const copy = {
      clientUnknown: {
        title: t('authorize.clientUnknown.title'),
        description: t('authorize.clientUnknown.description'),
      },
      redirectMismatch: {
        title: t('authorize.redirectMismatch.title'),
        description: t('authorize.redirectMismatch.description'),
      },
      requestInvalid: {
        title: t('authorize.requestInvalid.title'),
        description: t('authorize.requestInvalid.description'),
      },
      cannotApprove: {
        title: t('authorize.cannotApprove.title'),
        description: t('authorize.cannotApprove.description'),
      },
    }[phase.reason]
    return (
      <Box sx={{ display: 'flex', flexDirection: 'column', gap: 1 }}>
        <Typography
          ref={terminalHeading}
          component={headingLevel}
          tabIndex={-1}
          variant="h5"
        >
          {copy.title}
        </Typography>
        <Typography color="text.secondary">{copy.description}</Typography>
        {homeAction}
      </Box>
    )
  }

  if (phase.kind === 'loading') {
    return (
      <Box
        role="status"
        sx={{ display: 'flex', alignItems: 'center', gap: 1.5, width: '100%' }}
      >
        <CircularProgress size={18} aria-hidden={true} />
        <Typography>{t('authorize.loading')}</Typography>
      </Box>
    )
  }

  if (phase.kind === 'readFailed' || phase.kind === 'retrying') {
    return (
      <Box sx={{ display: 'flex', flexDirection: 'column', gap: 1.5 }}>
        <Typography component={headingLevel} variant="h5">
          {t('authorize.error.title')}
        </Typography>
        <InlineError code={phase.code} />
        <RetryAction
          label={t('authorize.retry')}
          busy={phase.kind === 'retrying'}
          onClick={retry}
        />
      </Box>
    )
  }

  const { summary } = phase
  const needsChoice = summary.tenants.length > 1 && choice === null
  const scopeExplanation = settled
    ? t('authorize.decided')
    : needsChoice
      ? t('authorize.tenants.choose')
      : undefined

  return (
    <Box sx={{ display: 'flex', flexDirection: 'column', gap: 1.5 }}>
      <Typography
        ref={readyHeading}
        component={headingLevel}
        variant="h5"
        tabIndex={-1}
      >
        {t('authorize.title')}
      </Typography>
      <Typography>
        {t('authorize.clientName', { name: summary.client.name })}
      </Typography>
      <Typography color="text.secondary">
        {summary.client.selfDescribed
          ? t('authorize.selfDescribed')
          : t('authorize.registered')}
      </Typography>
      {summary.client.selfDescribed ? (
        <Typography color="text.secondary">
          {t('authorize.selfDescribedNote')}
        </Typography>
      ) : null}
      <Typography color="text.secondary">
        {t('authorize.redirectHost', { host: summary.redirectHost })}
      </Typography>

      {summary.tenants.length > 0 ? (
        <Box
          component="fieldset"
          sx={{ border: 0, p: 0, m: 0, minWidth: 0 }}
        >
          <Typography component="legend" id={legendId} variant="subtitle1">
            {t('authorize.tenants.legend')}
          </Typography>
          <Typography id={hintId} color="text.secondary">
            {t('authorize.tenants.hint')}
          </Typography>
          <RadioGroup
            aria-labelledby={legendId}
            aria-describedby={hintId}
            value={choice ?? NOTHING_CHOSEN}
            onChange={guardedScopeChange}
          >
            {summary.tenants.map((tenant) => (
              <FormControlLabel
                key={tenant}
                value={tenant}
                control={
                  <Radio
                    slotProps={{
                      input: {
                        'aria-disabled': scopeFrozen ? 'true' : undefined,
                      },
                    }}
                  />
                }
                label={tenant}
              />
            ))}
            <FormControlLabel
              value=""
              control={
                <Radio
                  slotProps={{
                    input: {
                      'aria-disabled': scopeFrozen ? 'true' : undefined,
                    },
                  }}
                />
              }
              label={t('authorize.tenants.unrestricted')}
            />
          </RadioGroup>
        </Box>
      ) : null}

      {/* Born empty while the request is up: a live region announces only
          changes that follow its own insertion. */}
      <Box role="status" sx={settled ? undefined : visuallyHiddenSx}>
        {settled ? t('authorize.redirecting') : null}
      </Box>

      <ActionRow>
        <ActionButton
          type="button"
          busy={pending}
          unavailable={settled}
          unavailableReason={settled ? t('authorize.decided') : undefined}
          onClick={() => decide('deny')}
        >
          {t('authorize.deny')}
        </ActionButton>
        <ActionButton
          type="button"
          emphasis="primary"
          busy={pending}
          unavailable={settled || needsChoice}
          unavailableReason={scopeExplanation}
          onClick={() => decide('approve')}
        >
          {t('authorize.approve')}
        </ActionButton>
      </ActionRow>

      <InlineError code={decideError} />
    </Box>
  )
}
