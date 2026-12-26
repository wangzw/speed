/**
 * PasswordSection: the change-password surface of the account page.
 */

import { useEffect, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import Alert from '@mui/material/Alert'
import Box from '@mui/material/Box'
import Skeleton from '@mui/material/Skeleton'
import TextField from '@mui/material/TextField'
import Typography from '@mui/material/Typography'
import { useQueryClient } from '@tanstack/react-query'
import {
  getAuthnProfileGetQueryKey,
  getAuthnSessionListQueryKey,
  useAuthnLoginChangePassword,
} from '@speed/api-sdk'
import type { AuthSession } from '@speed/auth-core'
import { useStepUpGate } from '@speed/auth-core'
import {
  ActionButton,
  AnnouncementRegion,
  errorCodeOf,
  FORM_MAX_WIDTH,
  SectionCard,
  useActivationGuard,
  useWriteFeedback,
  visuallyHiddenSx,
} from '@speed/ui-kit'
import { AccountAsyncSection } from './internal/async-section.js'
import { runIdentityTransition } from './internal/identity-transition.js'
import { useImpersonating } from './internal/impersonating.js'
import { useProfileQuery } from './internal/queries.js'
import { StepUpChallenge } from './internal/step-up-challenge.js'
import { useAccountUiTranslation } from './internal/translation.js'
import { WriteFeedbackRegion } from './internal/write-feedback.js'

/**
 * The host supplies the session and return path and chooses how an account
 * without a login name is presented.
 */
export interface PasswordSectionProps {
  /** The session whose step-up flow the dialog drives. */
  readonly session: AuthSession
  /** What to render when the account has no username or email address, the
   * state in which the route answers 409 `login-identifier-required`.
   * `'form'` (the default) keeps the form and renders the code's text on
   * refusal; `'explain'` renders the explanation up front. */
  readonly withoutLoginName?: 'form' | 'explain'
  /** The host's current path, sent as the step-up flow's `return_to`. */
  readonly returnPath?: string
}

interface ChangeAction {
  readonly current: string
  readonly newPassword: string
}

function PasswordSkeleton({ label }: { readonly label: string }) {
  return (
    <Box role="status" aria-label={label} aria-busy="true">
      <Skeleton variant="text" width="32%" />
      <Skeleton variant="text" width="48%" />
    </Box>
  )
}

/** The change-password surface: changes the password through a step-up dialog. */
export function PasswordSection({
  session,
  withoutLoginName = 'form',
  returnPath,
}: PasswordSectionProps) {
  const { t } = useAccountUiTranslation()
  const impersonating = useImpersonating(session)
  const queryClient = useQueryClient()
  const { data, isPending, isFetching, error, refetch } = useProfileQuery()
  const changePassword = useAuthnLoginChangePassword()

  const [current, setCurrent] = useState('')
  const [newPassword, setNewPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [fieldError, setFieldError] = useState<
    'missingNew' | 'mismatch' | null
  >(null)
  const feedback = useWriteFeedback()
  const [sectionFailure, setSectionFailure] = useState<
    'policy' | 'currentRejected' | null
  >(null)
  // A replay's refusal settles behind the closing step-up dialog, which hands
  // focus back to the submit button, so it is announced instead of focused.
  const [currentRejected, setCurrentRejected] = useState<
    'focused' | 'announced' | null
  >(null)
  const [notChanged, setNotChanged] = useState(false)
  const currentInput = useRef<HTMLInputElement>(null)
  // Focus moves once the attempt settles: the field is read-only while the
  // write is in flight.
  const focusCurrentPending = useRef(false)

  const gate = useStepUpGate<ChangeAction>((action) => {
    void change(action, true)
  })

  const pending = isPending && data === undefined
  // Nothing is natively disabled: a focused control that turns unfocusable
  // drops the reader's focus.
  const busy = changePassword.isPending || feedback.pending
  useEffect(() => {
    if (busy || !focusCurrentPending.current) {
      return
    }
    focusCurrentPending.current = false
    currentInput.current?.focus()
  }, [busy])
  // An answer that did not say a password is set reads as one that did; the
  // server validates the current password regardless.
  const passwordSet = data?.password_set !== false
  // An answer that did not list identifiers is not read as "none".
  const loginNamePresent =
    data?.identifiers === undefined
      ? true
      : data.identifiers.some(
          (identifier) =>
            identifier.kind === 'username' || identifier.kind === 'email',
        )
  const accountName =
    data?.identifiers?.find((identifier) => identifier.kind === 'username')
      ?.value ??
    data?.identifiers?.find(
      (identifier) => identifier.kind === 'email' && identifier.sign_in,
    )?.value
  const explainWithoutLoginName =
    withoutLoginName === 'explain' &&
    data !== undefined &&
    data.identifiers !== undefined &&
    !loginNamePresent

  function clearFields(): void {
    setCurrent('')
    setNewPassword('')
    setConfirm('')
  }

  function change(action: ChangeAction, replay = false): Promise<void> {
    // Read before the write: the refetch reports the password as set, but the
    // success text must still be the first-password one.
    const settingFirst = !passwordSet
    return feedback.run(async () => {
      setSectionFailure(null)
      setFieldError(null)
      setCurrentRejected(null)
      setNotChanged(false)
      try {
        return await runIdentityTransition(
          session,
          () =>
            changePassword.mutateAsync({
              data: {
                ...(passwordSet ? { current_password: action.current } : {}),
                new_password: action.newPassword,
              },
            }),
          async () => {
            clearFields()
            await Promise.all([
              queryClient.invalidateQueries({
                queryKey: getAuthnSessionListQueryKey(),
              }),
              queryClient.invalidateQueries({
                queryKey: getAuthnProfileGetQueryKey(),
              }),
            ])
            return t(
              settingFirst ? 'password.changedFirst' : 'password.changed',
            )
          },
        )
      } catch (error) {
        if (gate.intercept(error, action)) {
          return null
        }
        const code = errorCodeOf(error)
        if (code === 'authn.bad_request') {
          setSectionFailure('policy')
          return null
        }
        if (code === 'authn.login_failed') {
          // Also answered silently during back-off, so the sentence names no cause.
          if (passwordSet) {
            setCurrentRejected(replay ? 'announced' : 'focused')
            focusCurrentPending.current = !replay
          } else {
            setSectionFailure('currentRejected')
          }
          return null
        }
        throw error
      }
    })
  }

  function submit(event: FormEvent): void {
    event.preventDefault()
    setNotChanged(false)
    setCurrentRejected(null)
    if (newPassword === '') {
      feedback.reset()
      setSectionFailure(null)
      setFieldError('missingNew')
      return
    }
    if (confirm !== newPassword) {
      feedback.reset()
      setSectionFailure(null)
      setFieldError('mismatch')
      return
    }
    void change({ current, newPassword })
  }

  const guardedSubmit = useActivationGuard(submit, { busy })

  if (impersonating) {
    return (
      <SectionCard title={t('password.title')}>
        <Typography variant="body2" color="text.secondary">
          {t('impersonation.credentialsReadOnly')}
        </Typography>
      </SectionCard>
    )
  }

  return (
    <>
      <SectionCard title={t('password.title')}>
        <AccountAsyncSection
        pending={pending}
        payload={data}
        empty={false}
        error={error}
        refreshing={isFetching}
        loading={<PasswordSkeleton label={t('password.loading')} />}
        errorState={{
          title: t('password.error.title'),
          description: t('password.error.description'),
          retryLabel: t('password.retry'),
          onRetry: () => void refetch(),
        }}
      >
        {() =>
          explainWithoutLoginName ? (
            <Typography variant="body2" color="text.secondary">
              {t('password.loginNameRequired')}
            </Typography>
          ) : (
          <Box
            component="form"
            noValidate
            onSubmit={guardedSubmit}
            sx={{
              display: 'flex',
              flexDirection: 'column',
              alignItems: 'flex-start',
              gap: 2,
              maxWidth: FORM_MAX_WIDTH,
            }}
          >
            {accountName !== undefined && (
              <input
                type="text"
                hidden
                readOnly
                name="username"
                autoComplete="username"
                value={accountName}
              />
            )}

            {passwordSet && (
              <TextField
                fullWidth
                type="password"
                autoComplete="current-password"
                label={t('password.current.label')}
                value={current}
                inputRef={currentInput}
                slotProps={{ htmlInput: { readOnly: busy } }}
                error={currentRejected !== null}
                helperText={
                  currentRejected !== null
                    ? t('password.currentRejected')
                    : undefined
                }
                onChange={(event) => {
                  setCurrent(event.target.value)
                  setCurrentRejected(null)
                  setNotChanged(false)
                }}
              />
            )}

            <TextField
              fullWidth
              type="password"
              autoComplete="new-password"
              label={t('password.new.label')}
              value={newPassword}
              slotProps={{ htmlInput: { readOnly: busy } }}
              error={fieldError === 'missingNew'}
              helperText={
                fieldError === 'missingNew'
                  ? t('password.missingNew')
                  : passwordSet
                    ? t('password.new.helper')
                    : t('password.new.helperFirst')
              }
              onChange={(event) => {
                setNewPassword(event.target.value)
                setFieldError(null)
                setNotChanged(false)
              }}
            />

            <TextField
              fullWidth
              type="password"
              autoComplete="new-password"
              label={t('password.confirm.label')}
              value={confirm}
              slotProps={{ htmlInput: { readOnly: busy } }}
              error={fieldError === 'mismatch'}
              helperText={
                fieldError === 'mismatch' ? t('password.mismatch') : undefined
              }
              onChange={(event) => {
                setConfirm(event.target.value)
                setFieldError(null)
                setNotChanged(false)
              }}
            />

            <Box
              sx={{
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'flex-end',
                alignSelf: 'stretch',
              }}
            >
              <ActionButton type="submit" emphasis="primary" busy={busy}>
                {t(passwordSet ? 'password.submit' : 'password.submitFirst')}
              </ActionButton>
            </Box>

            <Box sx={{ alignSelf: 'stretch' }}>
              <WriteFeedbackRegion outcome={feedback.outcome} />
              <AnnouncementRegion
                message={notChanged ? t('password.notChanged') : null}
                sx={{ typography: 'body2', color: 'text.secondary' }}
              />
              <AnnouncementRegion
                message={
                  currentRejected === 'announced'
                    ? t('password.currentRejected')
                    : null
                }
                sx={visuallyHiddenSx}
              />
            </Box>

            {sectionFailure !== null && (
              <Alert severity="error" role="alert" sx={{ width: '100%' }}>
                {t(
                  sectionFailure === 'policy'
                    ? 'password.policyFailure'
                    : 'password.currentRejected',
                )}
              </Alert>
            )}
          </Box>
          )
        }
      </AccountAsyncSection>
      </SectionCard>

      <StepUpChallenge
        open={gate.open}
        reason={gate.reason}
        session={session}
        onSuccess={gate.succeed}
        onCancel={() => {
          gate.cancel()
          setNotChanged(true)
        }}
        returnPath={returnPath}
      />
    </>
  )
}
