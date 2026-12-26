/**
 * The shared ownership-transfer dialog for the organization profile and the
 * platform lifecycle controls: one searchable combobox over the organization's
 * active members or platform user accounts, and one confirmation that keeps a
 * refusal inside the dialog.
 */

import { useEffect, useId, useMemo, useState } from 'react'
import type { ReactElement } from 'react'
import Alert from '@mui/material/Alert'
import Autocomplete from '@mui/material/Autocomplete'
import Box from '@mui/material/Box'
import CircularProgress from '@mui/material/CircularProgress'
import TextField from '@mui/material/TextField'
import Typography from '@mui/material/Typography'
import { ActionButton, ConfirmDialog } from '@speed/ui-kit'
import { AccountSelector } from './account-selector.js'
import { accountUsername, identityLabel } from './account-identity.js'
import { useAdminUiTranslation } from './translation.js'
import type { AdminOperations } from '../operations.js'
import type { AdminAccount, AdminMember } from '../operations.js'

const MEMBER_SEARCH_LIMIT = 100

const MEMBER_SEARCH_DEBOUNCE_MS = 250

type Translate = ReturnType<typeof useAdminUiTranslation>['t']

interface ChosenTarget {
  readonly account: string
  readonly label: string
}

/** Where the dialog's target choices come from. */
export type TransferTargetSource =
  | {
      /** Active members of the organization under transfer. */
      readonly kind: 'member'
      /** The organization whose members are read. */
      readonly tenant: string
      /** The host's member reader; the dialog never reads the operations bundle itself. */
      readonly useMembers: AdminOperations['useMembers']
    }
  | {
      /** Platform user accounts, for a caller who cannot read the organization's members. */
      readonly kind: 'account'
    }

/** Props of the shared ownership-transfer dialog. */
export interface TransferOwnerDialogProps {
  /** Whether the dialog is shown; every opening starts with no target and no query. */
  readonly open: boolean
  /** The organization's name, used when it has no display name. */
  readonly name: string
  /** The organization's display name; empty falls back to `name`. */
  readonly displayName: string
  /** The current owner's account identifier, which neither list offers. */
  readonly ownerAccount: string
  /** Where the target choices come from. */
  readonly source: TransferTargetSource
  /** The host's request is in flight; both exits stay inert while true. */
  readonly busy: boolean
  /** The host's refusal text, rendered below the target choice while the dialog stays open. */
  readonly failure: string | null
  /** Fired once with the chosen account's identifier and readable label. */
  readonly onSubmit: (account: string, label: string) => void
  /** Fired on cancel, Escape or a backdrop click. */
  readonly onCancel: () => void
  /** Fired when the chosen target changes, so the host can drop a stale refusal. */
  readonly onClearFailure?: () => void
}

function memberOptionLabel(t: Translate, member: AdminMember): string {
  return (
    identityLabel(member.display_name, member.username) ??
    t('common.accountUnavailable')
  )
}

function accountOptionLabel(t: Translate, account: AdminAccount): string {
  return (
    identityLabel(
      account.display_name,
      accountUsername(account.identifiers),
    ) ?? t('common.accountUnavailable')
  )
}

/** The member target over the organization's active members. */
function MemberTarget({
  tenant,
  useMembers,
  ownerAccount,
  busy,
  onSelect,
}: {
  readonly tenant: string
  readonly useMembers: AdminOperations['useMembers']
  readonly ownerAccount: string
  readonly busy: boolean
  readonly onSelect: (target: ChosenTarget | null) => void
}): ReactElement {
  const { t } = useAdminUiTranslation()
  const memberHintId = useId()
  const [member, setMember] = useState<AdminMember | null>(null)
  const [input, setInput] = useState('')
  const [query, setQuery] = useState('')

  useEffect(() => {
    const timer = setTimeout(() => {
      setQuery(input.trim())
    }, MEMBER_SEARCH_DEBOUNCE_MS)
    return () => clearTimeout(timer)
  }, [input])

  const params =
    query === ''
      ? { limit: MEMBER_SEARCH_LIMIT }
      : { query, limit: MEMBER_SEARCH_LIMIT }
  const members = useMembers(tenant, params)
  const rows = useMemo(
    () =>
      (members.data?.members ?? []).filter(
        (candidate) =>
          candidate.active && candidate.account !== ownerAccount,
      ),
    [members.data, ownerAccount],
  )
  const truncated =
    members.data !== undefined && members.data.next_cursor !== ''
  // A retry begins as a fresh fetch with no data, so the failure stands until
  // a read succeeds; otherwise the retry button would unmount with it.
  const [readFailed, setReadFailed] = useState(false)
  useEffect(() => {
    if (members.isError) {
      setReadFailed(true)
    } else if (members.data !== undefined) {
      setReadFailed(false)
    }
  }, [members.isError, members.data])
  const failed = readFailed || members.isError
  const noOptionsText = failed
    ? t('ownershipTransfer.membersFailed')
    : query === ''
      ? t('ownershipTransfer.noOtherMembers')
      : t('ownershipTransfer.noMatches')

  return (
    <Box sx={{ mt: 2 }}>
      {/* The member read never disables this field (a native disable would drop
          the typing focus); only the dialog's write locks it, via readOnly. */}
      <Autocomplete<AdminMember>
        size="small"
        value={member}
        readOnly={busy}
        onChange={(_event, next) => {
          setMember(next)
          onSelect(
            next === null
              ? null
              : { account: next.account, label: memberOptionLabel(t, next) },
          )
        }}
        inputValue={input}
        onInputChange={(_event, nextValue) => setInput(nextValue)}
        options={rows}
        loading={members.isLoading || members.isFetching}
        filterOptions={(options) => options}
        getOptionLabel={(candidate) => memberOptionLabel(t, candidate)}
        isOptionEqualToValue={(option, current) =>
          option.account === current.account
        }
        noOptionsText={noOptionsText}
        loadingText={t('ownershipTransfer.searching')}
        clearText={t('ownershipTransfer.clear')}
        openText={t('ownershipTransfer.open')}
        closeText={t('ownershipTransfer.close')}
        renderInput={(params) => (
          <TextField
            {...params}
            size="small"
            autoFocus
            label={t('ownershipTransfer.memberLabel')}
            slotProps={{
              ...params.slotProps,
              htmlInput: {
                ...params.slotProps.htmlInput,
                'aria-describedby': memberHintId,
              },
              input: {
                ...params.slotProps.input,
                readOnly: busy,
                endAdornment: (
                  <>
                    {members.isFetching ? (
                      <CircularProgress
                        aria-label={t('ownershipTransfer.searching')}
                        color="inherit"
                        size={16}
                      />
                    ) : null}
                    {params.slotProps.input.endAdornment}
                  </>
                ),
              },
            }}
          />
        )}
        sx={{ minWidth: 0, width: '100%' }}
      />
      <Typography
        id={memberHintId}
        component="p"
        variant="caption"
        color="text.secondary"
        sx={{ display: 'block', mt: 1 }}
      >
        {t('ownershipTransfer.memberHint')}
      </Typography>
      {truncated && !failed && (
        <Typography
          component="p"
          variant="caption"
          color="text.secondary"
          sx={{ display: 'block', mt: 0.5 }}
        >
          {t('ownershipTransfer.membersNarrow')}
        </Typography>
      )}
      {failed && (
        <Box sx={{ mt: 1 }}>
          <Typography
            component="p"
            variant="body2"
            color="error"
            sx={{ mb: 0.5 }}
          >
            {t('ownershipTransfer.membersFailed')}
          </Typography>
          <ActionButton
            type="button"
            size="small"
            busy={members.isFetching}
            unavailable={busy}
            onClick={() => void members.refetch()}
          >
            {t('ownershipTransfer.membersRetry')}
          </ActionButton>
        </Box>
      )}
    </Box>
  )
}

/** The platform-account target, offering user accounts other than the current owner. */
function AccountTarget({
  ownerAccount,
  busy,
  onSelect,
}: {
  readonly ownerAccount: string
  readonly busy: boolean
  readonly onSelect: (target: ChosenTarget | null) => void
}): ReactElement {
  const { t } = useAdminUiTranslation()
  const accountHintId = useId()
  const [account, setAccount] = useState<AdminAccount | null>(null)
  return (
    <Box sx={{ mt: 2 }}>
      <AccountSelector
        label={t('ownershipTransfer.accountLabel')}
        value={account}
        onChange={(next) => {
          setAccount(next)
          onSelect(
            next === null
              ? null
              : { account: next.id, label: accountOptionLabel(t, next) },
          )
        }}
        disabled={busy}
        fullWidth
        accountKind="user"
        excludeAccount={ownerAccount}
        autoFocus
        describedBy={accountHintId}
      />
      <Typography
        id={accountHintId}
        component="p"
        variant="caption"
        color="text.secondary"
        sx={{ display: 'block', mt: 1 }}
      >
        {t('ownershipTransfer.accountHint')}
      </Typography>
    </Box>
  )
}

function OpenTransferOwnerDialog({
  name,
  displayName,
  ownerAccount,
  source,
  busy,
  failure,
  onSubmit,
  onCancel,
  onClearFailure,
}: TransferOwnerDialogProps): ReactElement {
  const { t } = useAdminUiTranslation()
  const [target, setTarget] = useState<ChosenTarget | null>(null)
  const organizationName = displayName === '' ? name : displayName

  const choose = (next: ChosenTarget | null): void => {
    setTarget(next)
    onClearFailure?.()
  }

  return (
    <ConfirmDialog
      open
      initialFocus="host"
      title={t('ownershipTransfer.title', { name: organizationName })}
      message={t('ownershipTransfer.description')}
      confirmLabel={t('ownershipTransfer.submit')}
      cancelLabel={t('common.cancel')}
      confirmLoading={busy}
      confirmDisabled={target === null}
      confirmDisabledReason={t('ownershipTransfer.targetRequired')}
      onCancel={onCancel}
      onConfirm={() => {
        if (target !== null) {
          onSubmit(target.account, target.label)
        }
      }}
    >
      {source.kind === 'member' ? (
        <MemberTarget
          tenant={source.tenant}
          useMembers={source.useMembers}
          ownerAccount={ownerAccount}
          busy={busy}
          onSelect={choose}
        />
      ) : (
        <AccountTarget
          ownerAccount={ownerAccount}
          busy={busy}
          onSelect={choose}
        />
      )}
      {failure !== null ? (
        <Alert severity="error" sx={{ mt: 2 }}>
          {failure}
        </Alert>
      ) : null}
    </ConfirmDialog>
  )
}

/**
 * The shared ownership-transfer dialog. It is mounted with `open`; every
 * opening mounts a fresh target choice and query.
 */
export function TransferOwnerDialog(
  props: TransferOwnerDialogProps,
): ReactElement | null {
  if (!props.open) {
    return null
  }
  return <OpenTransferOwnerDialog {...props} />
}
