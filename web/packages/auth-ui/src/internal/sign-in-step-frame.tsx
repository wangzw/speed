/** The sign-in step frame: the step's own heading and sentence above its
 * content, the single-factor shortcut, and the way back to another factor. */

import { useEffect, useId, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import Box from '@mui/material/Box'
import Typography from '@mui/material/Typography'
import { ActionButton, ActionRow, AnnouncementRegion } from '@speed/ui-kit'
import type { AuthnOrganization } from '@speed/auth-core'
import { parseOtpauth } from '@speed/auth-core/otpauth'
import { webauthnStepOf } from '@speed/auth-core/webauthn'
import type { OpenFlowState } from './flow.js'
import { firstControl } from './step-focus.js'
import { useAuthUiTranslation } from './translation.js'

/** The factor kinds the sign-in family labels; anything else is shown as given. */
export const FACTOR_KINDS = ['totp', 'sms', 'webauthn'] as const

/** One offered factor, as the step carries it. */
export interface FactorChoice {
  /** The factor's identifier in the step; an answer selects it by this id. */
  readonly id?: string
  /** The factor kind; known kinds are translated and an unknown kind is shown as given. */
  readonly kind: string
  /** The optional display name the server gave the factor, used to tell repeated kinds apart. */
  readonly label?: string
}

/** One label per offered factor: the kind alone unless one kind repeats, then
 * "Kind · Name" or an ordinal ("Kind (2)") so two entries never read the same. */
export function factorChoiceLabels(
  factors: readonly FactorChoice[],
  kindLabel: (kind: string) => string,
  named: (kind: string, name: string) => string,
  ordinal: (kind: string, position: number) => string,
): string[] {
  const counts = new Map<string, number>()
  for (const factor of factors) {
    counts.set(factor.kind, (counts.get(factor.kind) ?? 0) + 1)
  }
  const positions = new Map<string, number>()
  return factors.map((factor) => {
    const kind = kindLabel(factor.kind)
    const position = (positions.get(factor.kind) ?? 0) + 1
    positions.set(factor.kind, position)
    if ((counts.get(factor.kind) ?? 0) <= 1) {
      return kind
    }
    const name = factor.label ?? ''
    if (name.trim() !== '') {
      return named(kind, name)
    }
    return position === 1 ? kind : ordinal(kind, position)
  })
}

/** The organization's display name, or its name when it has none. */
function organizationLabel(organization: AuthnOrganization): string {
  const display = organization.display_name
  return display !== undefined && display !== '' ? display : organization.name
}

/** The translated label of a known factor kind; an unknown kind is returned as given. */
export function factorKindLabel(
  kind: string,
  t: (key: string) => string,
): string {
  return (FACTOR_KINDS as readonly string[]).includes(kind)
    ? t(`signInFlow.factorKind.${kind}`)
    : kind
}

/** One selectable row of the shared choice stack. */
export interface Choice {
  /** The identifier passed back to `onChoose` when the choice is activated. */
  readonly key: string
  /** The visible label and accessible name of the choice's button. */
  readonly label: string
  /** A sentence shown under the button; omitted renders none. */
  readonly hint?: string
}

/** Props of the shared choice stack. */
export type ChoicesProps = {
  /** A request is in flight: the chosen choice reports busy and the cancel action refuses activation. */
  readonly busy: boolean
  /** The choices in display order; the chosen one reports busy while its siblings are unavailable. */
  readonly choices: readonly Choice[]
  /** Report the chosen key. */
  readonly onChoose: (key: string) => void
  /** Cancel the sign-in; omitted renders no cancel row. */
  readonly onCancel?: () => void
  /** Whether mounting moves focus to the first choice, or the stack when empty. */
  readonly focusOnMount?: boolean
  /** Content between the choices and the cancel row. */
  readonly footer?: ReactNode
}

/** A stack of buttons, one per choice: the chosen one reports busy, its
 * siblings unavailable; a choice may carry a sentence under its button. */
export function Choices({
  busy,
  choices,
  onChoose,
  onCancel,
  focusOnMount = false,
  footer,
}: ChoicesProps) {
  const { t } = useAuthUiTranslation()
  const [chosen, setChosen] = useState<string | null>(null)
  const containerRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!focusOnMount) {
      return
    }
    const first = containerRef.current?.querySelector<HTMLElement>('button')
    ;(first ?? containerRef.current)?.focus()
  }, [focusOnMount])

  return (
    <Box
      ref={containerRef}
      tabIndex={focusOnMount ? -1 : undefined}
      sx={{ display: 'flex', flexDirection: 'column', gap: 1, width: '100%' }}
    >
      {choices.map((choice) => (
        <Box
          key={choice.key}
          sx={{ display: 'flex', flexDirection: 'column', gap: 0.5 }}
        >
          <ActionButton
            fullWidth
            busy={busy && chosen === choice.key}
            unavailable={busy && chosen !== choice.key}
            onClick={() => {
              setChosen(choice.key)
              onChoose(choice.key)
            }}
          >
            {choice.label}
          </ActionButton>
          {choice.hint === undefined ? null : (
            <Typography variant="body2" color="text.secondary">
              {choice.hint}
            </Typography>
          )}
        </Box>
      ))}
      {footer}
      {onCancel === undefined ? null : (
        <ActionRow>
          <ActionButton type="button" unavailable={busy} onClick={onCancel}>
            {t('signInFlow.cancelSignIn')}
          </ActionButton>
        </ActionRow>
      )}
    </Box>
  )
}

export type SignInStepFrameProps = {
  /** The parked step whose copy and controls the frame renders. */
  readonly step: OpenFlowState
  /** A request or held answer is in flight; controls stay focusable and refuse activation. */
  readonly busy: boolean
  /** Report an answer for the current step. */
  readonly onAnswer: (input: Record<string, string>) => void
  /** Cancel the sign-in and return the channel to its first step; omitted renders no cancel row. */
  readonly onCancel?: () => void
  /** The factors enrolled during this flow, in answer order. */
  readonly enrolledKinds?: readonly string[]
  /** The identifier the password channel started with; shown under the title when this step has no identifier field. */
  readonly accountIdentifier?: string
  /** The refusal code of an answer that left this step parked; a sole factor falls back to its list. */
  readonly failure?: string | null
  /** True after a held answer for the current step was cancelled; a sole factor falls back to its list. */
  readonly heldCanceled?: boolean
  /** True while a held answer waits for its proof; the human-verification block replaces the factor fallback. */
  readonly answerHeld?: boolean
  /** Render the step's own content; `answer` reports an answer for the step and `showContent` is false while a switch list or a sole factor's direct answer replaces it. */
  readonly children: (
    answer: (input: Record<string, string>) => void,
    showContent: boolean,
  ) => ReactNode
}

function totpEnrollmentParseable(options: unknown): boolean {
  if (typeof options !== 'object' || options === null) {
    return false
  }
  const uri = (options as Record<string, unknown>).otpauth_uri
  if (typeof uri !== 'string' || uri === '') {
    return false
  }
  return parseOtpauth(uri).ok
}

/**
 * Wraps a parked sign-in step's content with the copy that names it and the
 * controls that belong to the step as a whole.
 */
export function SignInStepFrame({
  step,
  busy,
  onAnswer,
  onCancel,
  enrolledKinds = [],
  accountIdentifier,
  failure = null,
  heldCanceled = false,
  answerHeld = false,
  children,
}: SignInStepFrameProps) {
  const { t } = useAuthUiTranslation()
  const titleId = useId()
  const [factorChoices, setFactorChoices] = useState<
    readonly (FactorChoice & { readonly id: string })[]
  >([])
  const [chosenKind, setChosenKind] = useState<string | null>(null)
  const [chosenFactorId, setChosenFactorId] = useState<string | null>(null)
  // The step number the list was opened on: a new step hides the list in the
  // same render, never after an effect.
  const [switchingSeq, setSwitchingSeq] = useState<number | null>(null)
  const [singleFallback, setSingleFallback] = useState(false)
  const answerRef = useRef(onAnswer)
  answerRef.current = onAnswer
  const autoAnswered = useRef<number | null>(null)
  const frameRef = useRef<HTMLDivElement>(null)
  const focusContentAfterSwitch = useRef(false)
  const switching = switchingSeq === step.seq

  const kindLabel = (kind: string): string => factorKindLabel(kind, t)

  const isSecond = step.state === 'second'
  const isEnroll = step.state === 'enroll'
  const isReprove = step.state === 'reprove'
  const factorFactors =
    isSecond && step.next.kind === 'factor' ? step.next.factors : null
  const singleFactor = factorFactors !== null && factorFactors.length === 1
  const webauthnKind =
    step.next.kind === 'webauthn' ? webauthnStepOf(step.next.options) : null
  const isTotpEnroll = isEnroll && webauthnKind === 'totp'
  const isPasskeyEnroll = isEnroll && webauthnKind === 'register'
  const isPasskeyAssert = webauthnKind === 'assert'
  const isFactorChallenge = isSecond && step.next.kind === 'challenge'

  useEffect(() => {
    if (step.state === 'second' && step.next.kind === 'factor') {
      setFactorChoices(
        step.next.factors.map((factor) => ({
          id: factor.id,
          kind: factor.kind,
          ...(factor.label === undefined ? {} : { label: factor.label }),
        })),
      )
    }
  }, [step])

  useEffect(() => {
    setSwitchingSeq(null)
    setSingleFallback(false)
  }, [step.seq])

  // Choosing the current factor unmounts the list with its button, so the
  // step's first control takes the focus the button dropped.
  useEffect(() => {
    if (switching || !focusContentAfterSwitch.current) {
      return
    }
    focusContentAfterSwitch.current = false
    const frame = frameRef.current
    if (frame !== null) {
      firstControl(frame)?.focus()
    }
  }, [switching])

  useEffect(() => {
    if (singleFactor && (failure !== null || heldCanceled)) {
      setSingleFallback(true)
    }
  }, [singleFactor, failure, heldCanceled])

  const recordFactorChoice = (input: Record<string, string>): void => {
    if (typeof input.factor !== 'string') {
      return
    }
    const factors =
      step.state === 'second' && step.next.kind === 'factor'
        ? step.next.factors
        : factorChoices
    const chosen = factors.find((factor) => factor.id === input.factor)
    if (chosen !== undefined) {
      setChosenKind(chosen.kind)
      setChosenFactorId(chosen.id)
    }
  }

  const answer = (input: Record<string, string>): void => {
    recordFactorChoice(input)
    onAnswer(input)
  }

  useEffect(() => {
    if (
      step.state !== 'second' ||
      step.next.kind !== 'factor' ||
      step.next.factors.length !== 1
    ) {
      return
    }
    if (autoAnswered.current === step.seq) {
      return
    }
    const only = step.next.factors[0]
    if (only === undefined) {
      return
    }
    autoAnswered.current = step.seq
    setChosenKind(only.kind)
    setChosenFactorId(only.id)
    answerRef.current({ factor: only.id })
  }, [step])

  const codeHint = (kind: string | null): string | null => {
    if (kind === 'totp') {
      return t('signInFlow.codeHint.totp')
    }
    if (kind === 'sms') {
      return t('signInFlow.codeHint.sms')
    }
    return null
  }

  let title: string | null = null
  let description: string | null = null
  let notice: string | null = null
  if (isReprove) {
    title = t('signInFlow.reproveTitle')
    description = t('signInFlow.reproveDescription')
    const kind = enrolledKinds.at(-1)
    if (kind !== undefined) {
      notice = t('signInFlow.enrolledNotice', { kind: kindLabel(kind) })
    }
  } else if (isTotpEnroll) {
    title = t('signInFlow.enrollTotpTitle')
    description = totpEnrollmentParseable(step.next.options)
      ? t('signInFlow.enrollTotpHelp')
      : null
  } else if (isPasskeyEnroll) {
    title = t('signInFlow.enrollPasskeyTitle')
    description = t('signInFlow.passkeyRegisterPrompt')
  } else if (isEnroll && step.next.kind === 'enroll') {
    title = t('signInFlow.enrollTitle')
    const organizations = step.next.organizations ?? []
    if (step.next.required_by_platform === true) {
      description = t('signInFlow.enrollRequiredBySite')
    } else if (organizations.length > 0) {
      description = t('signInFlow.enrollRequiredBy', {
        organizations: organizations
          .map((organization) => organizationLabel(organization))
          .join(t('signInFlow.organizationSeparator')),
      })
    } else {
      description = t('signInFlow.enrollDescription')
    }
  } else if (isSecond && step.next.kind === 'factor') {
    title = t('signInFlow.factorTitle')
    description = singleFactor ? null : t('signInFlow.factorDescription')
  } else if (isFactorChallenge) {
    title = t('signInFlow.factorTitle')
    description = switching
      ? t('signInFlow.factorDescription')
      : codeHint(chosenKind)
  } else if (isPasskeyAssert) {
    if (isSecond) {
      title = t('signInFlow.factorTitle')
    }
    description = t('signInFlow.passkeyPrompt')
  }

  const canSwitchMethod =
    isSecond &&
    !switching &&
    factorChoices.length > 1 &&
    (step.next.kind === 'challenge' || isPasskeyAssert)

  const showsIdentifierField =
    isReprove &&
    step.next.kind === 'challenge' &&
    step.next.fields.some((field) => field.name === 'identifier')
  const shownAccount =
    accountIdentifier !== undefined &&
    accountIdentifier !== '' &&
    !showsIdentifierField
      ? accountIdentifier
      : null

  const named = (kind: string, name: string): string =>
    t('signInFlow.factorOptionNamed', { kind, name })
  const ordinal = (kind: string, position: number): string =>
    t('signInFlow.factorOptionOrdinal', { kind, position })
  const choiceLabels = factorChoiceLabels(
    factorChoices,
    kindLabel,
    named,
    ordinal,
  )
  const singleFactorChoice = singleFactor ? factorFactors?.[0] : undefined
  const singleFallbackChoice =
    singleFactorChoice === undefined
      ? null
      : {
          key: singleFactorChoice.id,
          label:
            factorChoiceLabels(
              [singleFactorChoice],
              kindLabel,
              named,
              ordinal,
            )[0] ?? kindLabel(singleFactorChoice.kind),
        }
  const showSingleFallback =
    singleFactorChoice !== undefined &&
    !answerHeld &&
    (singleFallback || failure !== null || heldCanceled)
  const switchChoices = factorChoices.map((factor, index) => ({
    key: factor.id,
    label: choiceLabels[index] ?? kindLabel(factor.kind),
  }))

  const chooseSwitch = (id: string): void => {
    if (id === chosenFactorId) {
      focusContentAfterSwitch.current = true
      setSwitchingSeq(null)
      return
    }
    answer({ factor: id })
  }

  return (
    <Box
      ref={frameRef}
      role={title === null ? undefined : 'group'}
      aria-labelledby={title === null ? undefined : titleId}
      sx={{ display: 'flex', flexDirection: 'column', gap: 1.5, width: '100%' }}
    >
      {title === null ? null : (
        <Typography id={titleId} component="h2" variant="h6">
          {title}
        </Typography>
      )}
      {shownAccount === null ? null : (
        <Typography variant="body2" color="text.secondary">
          {shownAccount}
        </Typography>
      )}
      {notice === null ? null : (
        <AnnouncementRegion
          message={notice}
          sx={{ typography: 'body2', color: 'text.primary' }}
        />
      )}
      {description === null ? null : (
        <Typography variant="body2" color="text.secondary">
          {description}
        </Typography>
      )}
      {showSingleFallback && singleFallbackChoice !== null ? (
        <Choices
          busy={busy}
          choices={[singleFallbackChoice]}
          onChoose={(id) => answer({ factor: id })}
          onCancel={onCancel}
          focusOnMount
        />
      ) : null}
      {switching ? (
        <Choices
          busy={busy}
          choices={switchChoices}
          onChoose={chooseSwitch}
          onCancel={onCancel}
          focusOnMount
        />
      ) : null}
      {children(answer, !switching && !singleFactor)}
      {canSwitchMethod ? (
        <Box>
          <ActionButton
            type="button"
            unavailable={busy}
            onClick={() => setSwitchingSeq(step.seq)}
          >
            {t('signInFlow.otherMethod')}
          </ActionButton>
        </Box>
      ) : null}
    </Box>
  )
}
