/** The recipient's side of an invitation: reads the invitation a token points
 * to and accepts it, through host-bound operations. */

import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import type { Ref } from 'react'
import Box from '@mui/material/Box'
import Button from '@mui/material/Button'
import CircularProgress from '@mui/material/CircularProgress'
import Typography from '@mui/material/Typography'
import {
  ActionButton,
  errorCodeOf,
  useFormatInstant,
  visuallyHiddenSx,
} from '@speed/ui-kit'
import { useAuthUiTranslation } from './internal/translation.js'
import { InlineError } from './internal/inline-error.js'
import { RetryAction } from './internal/retry-action.js'
import { nextHeadingLevel } from './internal/heading.js'
import type { HeadingLevel } from './internal/heading.js'
import { useStepFocus } from './internal/step-focus.js'

/** The invitation as the screen renders it: the public read's fields the
 * recipient needs (the host adapts the generated view to this shape). */
export interface InvitationSummary {
  /** The organization's request-surface name. */
  readonly tenant: string
  /** The organization's display name; empty when it chose none. */
  readonly tenantDisplayName?: string
  /** The invited address, masked on the server. */
  readonly email: string
  /**
   * The server-judged state: pending, expired, accepted, revoked,
   * tenant_disabled or tenant_deleted.
   */
  readonly status: string
  /** The RFC 3339 deadline; empty when the state carries none. */
  readonly expiresAt: string
  /**
   * The inviter's display name. Absent for a host-command issuance, an
   * account that no longer exists, or an account whose display name is empty.
   */
  readonly invitedByName?: string
  /** The role the invitation grants, when it carries one. */
  readonly role?: string
}

/**
 * The signed-in caller's eligibility for a token: the state the server judges
 * and whether the caller holds the invited address as a proven email. It
 * never carries the address, the inviter or the organization.
 */
export interface InvitationEligibility {
  /**
   * The server-judged state: pending, expired, accepted, revoked,
   * tenant_disabled or tenant_deleted.
   */
  readonly state: string
  /** Whether the signed-in account has proved the invited address. */
  readonly emailProved: boolean
}

/**
 * The invitation operations the screen drives, bound by the host to the
 * generated invitation operations.
 */
export interface InvitationOperations {
  /** Reads the invitation a token points to. */
  readonly readInvitation: (token: string) => Promise<InvitationSummary>
  /**
   * Reads the signed-in caller's eligibility. Its 401 means the session is not
   * usable, which the screen treats as an anonymous visitor. Omitted, the
   * screen cannot pre-flight the proof step.
   */
  readonly readEligibility?: (token: string) => Promise<InvitationEligibility>
  /** Redeems the invitation for the signed-in account. */
  readonly acceptInvitation: (token: string) => Promise<void>
}

/**
 * The signed-in account as the host reports it, so the screen can say which
 * account the viewer acts as.
 */
export interface InvitationAccount {
  /** The account's display name; empty when it has none. */
  readonly displayName: string
  /** The account's username; empty when it has none. */
  readonly username: string
  /**
   * The addresses the account has proved, unmasked. The screen only compares
   * them with the masked invited address and names the one that matches it.
   */
  readonly provedEmails: readonly string[]
}

/** The host supplies the token, the bound invitation operations, its session
 * state and the navigation callbacks; the screen owns the read, proof and
 * terminal state. */
export interface AcceptInvitationScreenProps {
  /** The token from the host's route. */
  readonly token: string
  /** The host-bound invitation operations. */
  readonly invitations: InvitationOperations
  /**
   * Whether the host's session is authenticated; the screen reads no session
   * state itself. Without a session it offers the sign-in and create-account
   * actions.
   */
  readonly signedIn?: boolean
  /**
   * The signed-in account. With `signedIn`, the screen names it above the
   * accept action, above the proof step and on a used link.
   */
  readonly account?: InvitationAccount
  /** Fired once after the acceptance lands; the host navigates. */
  readonly onAccepted?: () => void
  /** Navigates to the host's account surface, where the address is verified;
   * the proof step renders its action only when this is supplied. */
  readonly onProveEmail?: () => void
  /**
   * Ends the current session so that another account can sign in; rendered
   * beside the named account, and on a used link after the way home.
   */
  readonly onSwitchAccount?: () => void
  /** The host's sign-in action for an anonymous viewer, on the landing and on
   * a link that can no longer be accepted. */
  readonly onSignIn?: () => void
  /** The host's create-account action for an anonymous viewer. */
  readonly onRegister?: () => void
  /** Navigates to the host's home page: a signed-in viewer's way on from a
   * link that can no longer be accepted. */
  readonly onHome?: () => void
  /**
   * Opens the accepted invitation's organization. Rendered on an accepted
   * link when `isMemberOf` says the current session already belongs to it;
   * the host switches the current organization and navigates.
   */
  readonly onOpenTenant?: (tenant: string) => void
  /**
   * Whether the current session is a member of the organization, told apart
   * from "this invitation was used"; `undefined` means not settled yet, so the
   * screen waits instead of guessing.
   */
  readonly isMemberOf?: (tenant: string) => boolean | undefined
  /**
   * The heading element the screen's titles render as; `'h1'` by default
   * (the screen is normally the page). The confirmation, terminal and proof
   * blocks render one level below it.
   */
  readonly headingLevel?: HeadingLevel
}

type ReadFailure =
  | { readonly kind: 'missing' }
  | { readonly kind: 'unavailable' }
  | { readonly kind: 'error'; readonly code: string }

const UNPROVED_EMAIL_CODE = 'authn.invitation_email_unproved'

const TENANT_INACTIVE_CODE = 'authn.invitation_tenant_inactive'

const MEMBERSHIP_INACTIVE_CODE = 'authn.membership_inactive'

const INVITATION_TERMINAL_CODE = 'authn.invitation_terminal'

function isStatus(error: unknown, status: number): boolean {
  if (typeof error !== 'object' || error === null) {
    return false
  }
  const candidate = error as {
    readonly status?: unknown
    readonly code?: unknown
  }
  return (
    candidate.status === status || candidate.code === `client.http.${status}`
  )
}

/** The server's own verdict: a public read already terminal wins, and the later
 * eligibility read can move a pending link to terminal but never revive one.
 * Expiry is the server's, never derived from `expiresAt` locally. */
function terminalStateOf(
  invitation: InvitationSummary,
  eligibility: Eligibility,
): string {
  if (invitation.status !== 'pending') {
    return invitation.status
  }
  if (eligibility.kind === 'proved' || eligibility.kind === 'unproved') {
    return eligibility.state
  }
  return 'pending'
}

/** A bare 404 is the missing link, a 409 the moved state; anything else
 * renders its code. */
function classifyReadFailure(error: unknown): ReadFailure {
  if (isStatus(error, 404)) {
    return { kind: 'missing' }
  }
  if (isStatus(error, 409)) {
    return { kind: 'unavailable' }
  }
  return { kind: 'error', code: errorCodeOf(error) }
}

function organizationName(invitation: InvitationSummary): string {
  const displayName = invitation.tenantDisplayName?.trim() ?? ''
  return displayName === '' ? invitation.tenant : displayName
}

type TerminalKind =
  | 'missing'
  | 'unavailable'
  | 'expired'
  | 'revoked'
  | 'used'
  | 'tenantDisabled'
  | 'tenantDeleted'

/** Every link that can no longer be accepted renders from this table through
 * one block, so each kind gets the same way on. */
const TERMINAL_TEXT: Readonly<
  Record<
    TerminalKind,
    {
      readonly title: string
      readonly description: string
      readonly hint?: string
      readonly namesOrganization?: boolean
    }
  >
> = {
  missing: {
    title: 'acceptInvitation.missing.title',
    description: 'acceptInvitation.missing.description',
    hint: 'acceptInvitation.missing.hint',
  },
  unavailable: {
    title: 'acceptInvitation.unavailable.title',
    description: 'acceptInvitation.unavailable.description',
  },
  expired: {
    title: 'acceptInvitation.expired.title',
    description: 'acceptInvitation.expired.description',
  },
  revoked: {
    title: 'acceptInvitation.revoked.title',
    description: 'acceptInvitation.revoked.description',
  },
  used: {
    title: 'acceptInvitation.used.title',
    description: 'acceptInvitation.used.description',
  },
  tenantDisabled: {
    title: 'acceptInvitation.tenantDisabled.title',
    description: 'acceptInvitation.tenantDisabled.description',
    namesOrganization: true,
  },
  tenantDeleted: {
    title: 'acceptInvitation.tenantDeleted.title',
    description: 'acceptInvitation.tenantDeleted.description',
  },
}

function accountText(
  t: ReturnType<typeof useAuthUiTranslation>['t'],
  account: InvitationAccount | undefined,
): string {
  const name = account?.displayName.trim() ?? ''
  const username = account?.username.trim() ?? ''
  if (name !== '' && username !== '' && name !== username) {
    return t('acceptInvitation.account', { name, username })
  }
  const single = name !== '' ? name : username
  return single === '' ? '' : t('acceptInvitation.accountName', { name: single })
}

const MASKED_ADDRESS = /^([^@*]?)\*\*\*@([^@]+)$/u

/**
 * The first proved address whose domain, and first character when the mask
 * keeps one, match the masked invited address, case-insensitively. Shown only
 * where the server has judged the invited address unproved, so a match is
 * necessarily another address. A mask of any other shape matches nothing.
 */
function otherProvedAddress(
  masked: string,
  provedEmails: readonly string[],
): string | undefined {
  const match = MASKED_ADDRESS.exec(masked)
  if (match === null) {
    return undefined
  }
  const initial = (match[1] ?? '').toLowerCase()
  const domain = (match[2] ?? '').toLowerCase()
  return provedEmails.find((address) => {
    const at = address.indexOf('@')
    if (at < 0 || address.slice(at + 1).toLowerCase() !== domain) {
      return false
    }
    const first = Array.from(address.slice(0, at))[0] ?? ''
    return initial === '' || first.toLowerCase() === initial
  })
}

function runHostCallback(callback: () => void): void {
  try {
    callback()
  } catch {
    // A throwing host callback is not a failure of this view.
  }
}

type Eligibility =
  | { readonly kind: 'anonymous' }
  | { readonly kind: 'unproved'; readonly state: string }
  | { readonly kind: 'proved'; readonly state: string }
  | { readonly kind: 'unknown' }

type ScreenState =
  | { readonly status: 'loading' }
  | { readonly status: 'retrying'; readonly code: string }
  | {
      readonly status: 'loaded'
      readonly token: string
      readonly invitation: InvitationSummary
      readonly eligibility: Eligibility
      readonly accepted: boolean
    }
  | { readonly status: 'failed'; readonly failure: ReadFailure }

/**
 * Reads the invitation a token points to, pre-flights the proof step when the
 * host reports a session, and accepts on the viewer's action; acceptance never
 * creates an account.
 */
export function AcceptInvitationScreen({
  token,
  invitations,
  signedIn = false,
  account,
  onAccepted,
  onProveEmail,
  onSwitchAccount,
  onSignIn,
  onRegister,
  onHome,
  onOpenTenant,
  isMemberOf,
  headingLevel = 'h1',
}: AcceptInvitationScreenProps) {
  const { t } = useAuthUiTranslation()
  const formatInstant = useFormatInstant()
  const [attempt, setAttempt] = useState(0)
  const [state, setState] = useState<ScreenState>({ status: 'loading' })
  const [accepting, setAccepting] = useState(false)
  // A 409 re-read is in flight: the accept action stays up but cannot start a
  // second acceptance until the read answers.
  const [rereading, setRereading] = useState(false)
  const [acceptError, setAcceptError] = useState<string | null>(null)
  // The proof step replaces the accept action until a later attempt starts; a
  // retry refused the same way reopens it.
  const [unproved, setUnproved] = useState(false)
  // The explanation stands beside the accept action until the next attempt;
  // the invitation stays pending.
  const [tenantInactive, setTenantInactive] = useState(false)
  const proofRef = useStepFocus(unproved ? 'email-unproved' : null)

  // Reading operations through a ref keeps a new operations object for the
  // same token from re-arming the read.
  const invitationsRef = useRef(invitations)
  // A late acceptance outcome reaches the host callback supplied last, not the
  // one captured when the acceptance started.
  const onAcceptedRef = useRef(onAccepted)
  useLayoutEffect(() => {
    invitationsRef.current = invitations
    onAcceptedRef.current = onAccepted
  })

  // An acceptance belongs to the read it was made on: a later read or an
  // unmount makes its outcome stale.
  const readGenerationRef = useRef(0)
  const readKeyRef = useRef<string | null>(null)
  const mountedRef = useRef(true)
  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  // A different link or a different session starts over: the previous screen's
  // refusal, proof step and tenant note no longer describe this one. A re-read
  // of the same token keeps them, so the 409 re-read still shows its refusal.
  useEffect(() => {
    setAcceptError(null)
    setUnproved(false)
    setTenantInactive(false)
    setRereading(false)
  }, [token, signedIn])

  // One read per token, retry or session change; a cancelled closure never
  // writes state. The eligibility read runs only for a signed-in host: its 401
  // is an anonymous visitor, and any other failure leaves the proof decision to
  // the backend.
  useEffect(() => {
    let cancelled = false
    const operations = invitationsRef.current
    readGenerationRef.current += 1
    const readKey = `${signedIn ? '1' : '0'}:${token}`
    const startsOver = readKeyRef.current !== readKey
    readKeyRef.current = readKey
    setState((current) =>
      !startsOver &&
      (current.status === 'retrying' || current.status === 'loaded')
        ? current
        : { status: 'loading' },
    )
    setAccepting(false)
    const read = async (): Promise<void> => {
      const invitation = await operations.readInvitation(token)
      let eligibility: Eligibility = { kind: 'anonymous' }
      if (signedIn && operations.readEligibility !== undefined) {
        try {
          const answer = await operations.readEligibility(token)
          eligibility = answer.emailProved
            ? { kind: 'proved', state: answer.state }
            : { kind: 'unproved', state: answer.state }
        } catch (error: unknown) {
          eligibility = isStatus(error, 401)
            ? { kind: 'anonymous' }
            : { kind: 'unknown' }
        }
      } else if (signedIn) {
        eligibility = { kind: 'unknown' }
      }
      if (!cancelled) {
        setRereading(false)
        setState({
          status: 'loaded',
          token,
          invitation,
          eligibility,
          accepted: false,
        })
      }
    }
    read().then(undefined, (error: unknown) => {
      if (!cancelled) {
        setRereading(false)
        setState({ status: 'failed', failure: classifyReadFailure(error) })
      }
    })
    return () => {
      cancelled = true
    }
  }, [token, attempt, signedIn])

  const accepted = state.status === 'loaded' && state.accepted

  // Focus moves to the completion heading only when the removal took it; a
  // control still in the document is where the operator moved focus.
  const completionHeading = useRef<HTMLHeadingElement>(null)
  useLayoutEffect(() => {
    if (!accepted) {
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
    completionHeading.current?.focus()
  }, [accepted])

  const readyHeading = useRef<HTMLHeadingElement>(null)
  const previousStatus = useRef<ScreenState['status']>(state.status)
  useLayoutEffect(() => {
    const retried = previousStatus.current === 'retrying'
    previousStatus.current = state.status
    const landed =
      state.status === 'loaded' ||
      (state.status === 'failed' &&
        (state.failure.kind === 'missing' ||
          state.failure.kind === 'unavailable'))
    if (!retried || !landed) {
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
  }, [state])

  const retry = (): void => {
    setState((current) =>
      current.status === 'failed' && current.failure.kind === 'error'
        ? { status: 'retrying', code: current.failure.code }
        : current,
    )
    setAttempt((value) => value + 1)
  }

  const accept = (): void => {
    // The acceptance belongs to the invitation the screen read and shows; a
    // token prop committed since then has not been read yet.
    if (state.status !== 'loaded') {
      return
    }
    const acceptedToken = state.token
    const generation = readGenerationRef.current
    setAcceptError(null)
    setUnproved(false)
    setTenantInactive(false)
    setAccepting(true)
    invitations.acceptInvitation(acceptedToken).then(
      () => {
        if (!mountedRef.current || readGenerationRef.current !== generation) {
          return
        }
        setAccepting(false)
        setState((prev) =>
          prev.status === 'loaded' ? { ...prev, accepted: true } : prev,
        )
        try {
          onAcceptedRef.current?.()
        } catch {
          // A throwing host callback is not a failure of the acceptance.
        }
      },
      (error: unknown) => {
        if (!mountedRef.current || readGenerationRef.current !== generation) {
          return
        }
        setAccepting(false)
        const code = errorCodeOf(error)
        if (code === UNPROVED_EMAIL_CODE) {
          setUnproved(true)
          return
        }
        if (isStatus(error, 409)) {
          if (code === TENANT_INACTIVE_CODE) {
            // The organization is disabled, not the link, so a re-read would
            // answer pending again; explain it and keep the action.
            setTenantInactive(true)
            return
          }
          if (code === MEMBERSHIP_INACTIVE_CODE) {
            // The backend revoked the invitation as it refused; the refusal's
            // own sentence is the only remedy that exists.
            setAcceptError(code)
            return
          }
          if (code === INVITATION_TERMINAL_CODE) {
            // The link moved: re-read for the terminal state, keeping the code
            // in the banner in case the re-read still answers pending.
            setAcceptError(code)
            setRereading(true)
            setAttempt((value) => value + 1)
            return
          }
        }
        setAcceptError(code)
      },
    )
  }

  const retryFace = (code: string, busy: boolean) => (
    <Box sx={{ display: 'flex', flexDirection: 'column', gap: 1.5 }}>
      <Typography component={headingLevel} variant="h5">
        {t('acceptInvitation.error.title')}
      </Typography>
      <InlineError code={code} />
      <RetryAction
        label={t('acceptInvitation.retry')}
        busy={busy}
        onClick={retry}
      />
    </Box>
  )

  if (state.status === 'loading') {
    return (
      <Box
        role="status"
        sx={{ display: 'flex', alignItems: 'center', gap: 1.5, width: '100%' }}
      >
        <CircularProgress size={18} aria-hidden={true} />
        <Typography>{t('acceptInvitation.loading')}</Typography>
      </Box>
    )
  }

  if (state.status === 'retrying') {
    return retryFace(state.code, true)
  }

  const terminal = (kind: TerminalKind, organization = '') => (
    <TerminalBlock
      kind={kind}
      headingLevel={headingLevel}
      titleRef={readyHeading}
      signedIn={signedIn}
      account={
        kind === 'used' && signedIn ? accountText(t, account) : ''
      }
      organization={organization}
      onHome={onHome}
      onSignIn={onSignIn}
      onSwitchAccount={kind === 'used' ? onSwitchAccount : undefined}
    />
  )

  if (state.status === 'failed') {
    if (
      state.failure.kind === 'missing' ||
      state.failure.kind === 'unavailable'
    ) {
      return terminal(state.failure.kind)
    }
    return retryFace(state.failure.code, false)
  }

  const { invitation, eligibility } = state
  const judgedState = terminalStateOf(invitation, eligibility)

  if (!accepted) {
    if (judgedState === 'expired' || judgedState === 'revoked') {
      return terminal(judgedState)
    }
    if (judgedState === 'tenant_disabled') {
      return terminal('tenantDisabled', organizationName(invitation))
    }
    if (judgedState === 'tenant_deleted') {
      return terminal('tenantDeleted')
    }
    if (judgedState === 'accepted') {
      const member = isMemberOf?.(invitation.tenant)
      // undefined means the host has not settled the fact: wait rather than
      // tell a member their own link was used.
      if (signedIn && isMemberOf !== undefined && member === undefined) {
        return (
          <Box sx={{ display: 'flex', flexDirection: 'column', gap: 1.5 }}>
            <Typography
              ref={readyHeading}
              component={headingLevel}
              variant="h5"
              tabIndex={-1}
            >
              {t('acceptInvitation.title')}
            </Typography>
            <Box
              role="status"
              sx={{
                display: 'flex',
                alignItems: 'center',
                gap: 1.5,
                width: '100%',
              }}
            >
              <CircularProgress size={18} aria-hidden={true} />
              <Typography>{t('acceptInvitation.loading')}</Typography>
            </Box>
          </Box>
        )
      }
      if (member === true) {
        return (
          <Box sx={{ display: 'flex', flexDirection: 'column', gap: 1.5 }}>
            <Typography
              ref={readyHeading}
              component={headingLevel}
              variant="h5"
              tabIndex={-1}
            >
              {t('acceptInvitation.member.title', {
                tenant: organizationName(invitation),
              })}
            </Typography>
            <Typography color="text.secondary">
              {t('acceptInvitation.member.description')}
            </Typography>
            {onOpenTenant !== undefined ? (
              <Button
                type="button"
                variant="contained"
                onClick={() => {
                  try {
                    onOpenTenant(invitation.tenant)
                  } catch {
                    // A throwing host callback is not a failure of this view.
                  }
                }}
                sx={{ alignSelf: 'flex-start' }}
              >
                {t('acceptInvitation.member.open')}
              </Button>
            ) : null}
          </Box>
        )
      }
      return terminal('used')
    }
    if (judgedState !== 'pending') {
      return terminal('unavailable')
    }
  }

  const expiry = formatInstant(invitation.expiresAt)
  const role = invitation.role?.trim() ?? ''
  const anonymous =
    eligibility.kind === 'anonymous' ||
    (eligibility.kind === 'unknown' && !signedIn)
  const proofRequired =
    !accepted &&
    !anonymous &&
    (unproved || eligibility.kind === 'unproved')
  const signedInAccount = signedIn && !anonymous ? accountText(t, account) : ''
  const otherAddress =
    proofRequired && signedIn && account !== undefined
      ? otherProvedAddress(invitation.email, account.provedEmails)
      : undefined

  return (
    <Box sx={{ display: 'flex', flexDirection: 'column', gap: 1.5 }}>
      <Typography
        ref={readyHeading}
        component={headingLevel}
        variant="h5"
        tabIndex={-1}
      >
        {t('acceptInvitation.title')}
      </Typography>

      {/* Born empty while the landing is up: a live region announces only
          changes that follow its own insertion. */}
      <Box
        role="status"
        sx={
          accepted
            ? { display: 'flex', flexDirection: 'column', gap: 0.5 }
            : visuallyHiddenSx
        }
      >
        {accepted ? (
          <>
            {/* The focus landing for the unmounted action area: a
                programmatic target, not a tab stop. */}
            <Typography
              ref={completionHeading}
              component={nextHeadingLevel(headingLevel)}
              variant="h6"
              tabIndex={-1}
            >
              {t('acceptInvitation.accepted.title')}
            </Typography>
            <Typography color="text.secondary">
              {t('acceptInvitation.accepted.description')}
            </Typography>
          </>
        ) : null}
      </Box>

      {accepted ? null : (
        <>
          <Box sx={{ display: 'flex', flexDirection: 'column', gap: 0.5 }}>
            <Typography>
              {invitationSentence(t, invitation.invitedByName?.trim() ?? '')}
            </Typography>
            <Typography component="p" variant="h6">
              {organizationName(invitation)}
            </Typography>
          </Box>
          <Box sx={{ display: 'flex', flexDirection: 'column', gap: 0.5 }}>
            {role !== '' ? (
              <Typography color="text.secondary">
                {t('acceptInvitation.role', { role })}
              </Typography>
            ) : null}
            {invitation.email !== '' ? (
              <Typography color="text.secondary">
                {t('acceptInvitation.email', { email: invitation.email })}
              </Typography>
            ) : null}
            {expiry !== '' ? (
              <Typography variant="body2" color="text.secondary">
                {t('acceptInvitation.expires', { expires: expiry })}
              </Typography>
            ) : null}
          </Box>
        </>
      )}

      {accepted ||
      anonymous ||
      (signedInAccount === '' && onSwitchAccount === undefined) ? null : (
        <AccountLine
          text={signedInAccount}
          switchLabel={t('acceptInvitation.switchAccount')}
          onSwitchAccount={onSwitchAccount}
        />
      )}

      {accepted ? null : anonymous ? (
        <Box sx={{ display: 'flex', flexWrap: 'wrap', gap: 1 }}>
          {onSignIn !== undefined ? (
            <Button
              type="button"
              variant="contained"
              onClick={() => {
                try {
                  onSignIn()
                } catch {
                  // A throwing host callback is not a failure of this view.
                }
              }}
              sx={{ alignSelf: 'flex-start' }}
            >
              {t('acceptInvitation.signIn')}
            </Button>
          ) : null}
          {onRegister !== undefined ? (
            <Button
              type="button"
              variant="outlined"
              onClick={() => {
                try {
                  onRegister()
                } catch {
                  // A throwing host callback is not a failure of this view.
                }
              }}
              sx={{ alignSelf: 'flex-start' }}
            >
              {t('acceptInvitation.createAccount')}
            </Button>
          ) : null}
        </Box>
      ) : proofRequired ? (
        <Box
          ref={proofRef}
          sx={{ display: 'flex', flexDirection: 'column', gap: 1 }}
        >
          {tenantInactive ? (
            <Box sx={{ display: 'flex', flexDirection: 'column', gap: 0.5 }}>
              <Typography
                component={nextHeadingLevel(headingLevel)}
                variant="h6"
              >
                {t('acceptInvitation.tenantInactive.title')}
              </Typography>
              <Typography color="text.secondary">
                {t('acceptInvitation.tenantInactive.description')}
              </Typography>
            </Box>
          ) : null}
          <Typography component={nextHeadingLevel(headingLevel)} variant="h6">
            {t('acceptInvitation.unproved.title')}
          </Typography>
          <Typography color="text.secondary">
            {t('acceptInvitation.unproved.description', {
              email: invitation.email,
            })}
          </Typography>
          {otherAddress !== undefined ? (
            <Typography>
              {t('acceptInvitation.unproved.otherAddress', {
                email: otherAddress,
              })}
            </Typography>
          ) : null}
          <Box sx={{ display: 'flex', flexWrap: 'wrap', gap: 1 }}>
            {onProveEmail !== undefined ? (
              <ActionButton
                type="button"
                emphasis="primary"
                unavailable={accepting}
                onClick={onProveEmail}
                sx={{ alignSelf: 'flex-start' }}
              >
                {t('acceptInvitation.unproved.proveEmail')}
              </ActionButton>
            ) : null}
            <ActionButton
              type="button"
              busy={accepting || rereading}
              onClick={accept}
              sx={{ alignSelf: 'flex-start' }}
            >
              {t('acceptInvitation.unproved.retry')}
            </ActionButton>
          </Box>
          <InlineError code={acceptError} />
        </Box>
      ) : (
        <Box sx={{ display: 'flex', flexDirection: 'column', gap: 1 }}>
          {tenantInactive ? (
            <Box sx={{ display: 'flex', flexDirection: 'column', gap: 0.5 }}>
              <Typography
                component={nextHeadingLevel(headingLevel)}
                variant="h6"
              >
                {t('acceptInvitation.tenantInactive.title')}
              </Typography>
              <Typography color="text.secondary">
                {t('acceptInvitation.tenantInactive.description')}
              </Typography>
            </Box>
          ) : null}
          <ActionButton
            emphasis="primary"
            busy={accepting || rereading}
            onClick={accept}
            sx={{ alignSelf: 'flex-start' }}
          >
            {t('acceptInvitation.accept')}
          </ActionButton>
          <InlineError code={acceptError} />
        </Box>
      )}
    </Box>
  )
}

/** One key with an inviter and one without, so no sentence is built by
 * concatenating translated fragments; the organization stands on its own
 * line. */
function invitationSentence(
  t: ReturnType<typeof useAuthUiTranslation>['t'],
  inviter: string,
): string {
  return inviter !== ''
    ? t('acceptInvitation.invitedBy', { inviter })
    : t('acceptInvitation.invited')
}

function AccountLine({
  text,
  switchLabel,
  onSwitchAccount,
}: {
  readonly text: string
  readonly switchLabel: string
  readonly onSwitchAccount?: () => void
}) {
  return (
    <Box
      sx={{
        display: 'flex',
        flexWrap: 'wrap',
        alignItems: 'center',
        columnGap: 1,
        rowGap: 0.5,
      }}
    >
      {text !== '' ? (
        <Typography variant="body2" sx={{ flex: '1 1 auto', minWidth: 0 }}>
          {text}
        </Typography>
      ) : null}
      {onSwitchAccount !== undefined ? (
        <Button
          type="button"
          variant="text"
          size="small"
          onClick={() => runHostCallback(onSwitchAccount)}
        >
          {switchLabel}
        </Button>
      ) : null}
    </Box>
  )
}

/** A terminal state's title and explanation, static rather than a live region
 * because a screen reader reaches them on arrival. */
function TerminalBlock({
  kind,
  headingLevel,
  titleRef,
  signedIn,
  account,
  organization,
  onHome,
  onSignIn,
  onSwitchAccount,
}: {
  readonly kind: TerminalKind
  readonly headingLevel: HeadingLevel
  readonly titleRef?: Ref<HTMLHeadingElement>
  readonly signedIn: boolean
  readonly account: string
  readonly organization: string
  readonly onHome?: () => void
  readonly onSignIn?: () => void
  readonly onSwitchAccount?: () => void
}) {
  const { t } = useAuthUiTranslation()
  const text = TERMINAL_TEXT[kind]
  const way = signedIn ? onHome : onSignIn
  const switchAccount = signedIn ? onSwitchAccount : undefined
  return (
    <Box sx={{ display: 'flex', flexDirection: 'column', gap: 1 }}>
      <Typography
        ref={titleRef}
        component={headingLevel}
        variant="h5"
        tabIndex={-1}
      >
        {t(text.title)}
      </Typography>
      <Typography color="text.secondary">
        {text.namesOrganization === true
          ? t(text.description, { tenant: organization })
          : t(text.description)}
      </Typography>
      {text.hint !== undefined ? (
        <Typography color="text.secondary">{t(text.hint)}</Typography>
      ) : null}
      {account !== '' ? (
        <Typography variant="body2">{account}</Typography>
      ) : null}
      {way !== undefined || switchAccount !== undefined ? (
        <Box sx={{ display: 'flex', flexWrap: 'wrap', gap: 1 }}>
          {way !== undefined ? (
            <Button
              type="button"
              variant="contained"
              onClick={() => runHostCallback(way)}
              sx={{ alignSelf: 'flex-start' }}
            >
              {t(
                signedIn
                  ? 'acceptInvitation.home'
                  : 'acceptInvitation.signIn',
              )}
            </Button>
          ) : null}
          {switchAccount !== undefined ? (
            <Button
              type="button"
              variant="text"
              onClick={() => runHostCallback(switchAccount)}
              sx={{ alignSelf: 'flex-start' }}
            >
              {t('acceptInvitation.switchAccount')}
            </Button>
          ) : null}
        </Box>
      ) : null}
    </Box>
  )
}
