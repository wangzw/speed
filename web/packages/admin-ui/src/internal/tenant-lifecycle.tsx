/**
 * The organization lifecycle controls: request an ownership transfer or delete the
 * organization, both judged with `tenant.manage`, with local 403/404/409 text.
 */

import { useEffect, useId, useMemo, useRef, useState } from 'react'
import Alert from '@mui/material/Alert'
import Autocomplete from '@mui/material/Autocomplete'
import Box from '@mui/material/Box'
import CircularProgress from '@mui/material/CircularProgress'
import Dialog from '@mui/material/Dialog'
import DialogActions from '@mui/material/DialogActions'
import DialogContent from '@mui/material/DialogContent'
import DialogContentText from '@mui/material/DialogContentText'
import DialogTitle from '@mui/material/DialogTitle'
import TextField from '@mui/material/TextField'
import Typography from '@mui/material/Typography'
import { usePermission } from '@speed/auth-core'
import {
  ActionButton,
  ConfirmDialog,
  errorCodeOf,
  httpStatusOf,
  useFormatInstant,
  useInertBackground,
  visuallyHiddenSx,
} from '@speed/ui-kit'
import { AccountSelector } from './account-selector.js'
import { DeleteOrganizationDialog } from './delete-organization-dialog.js'
import { useAdminUiErrorText } from './error-text.js'
import { accountUsername, identityLabel } from './account-identity.js'
import { RowActionMenu } from './row-action-menu.js'
import { useAdminUiTranslation } from './translation.js'
import { removedControlHeldFocus } from './section-heading-focus.js'
import { useAdminOperations } from '../operations.js'
import { displayNameOf } from '../TenantProfileFields.js'
import type {
  AdminAccount,
  AdminMember,
  AdminTenant,
} from '../operations.js'

type Translate = ReturnType<typeof useAdminUiTranslation>['t']

const MEMBER_SEARCH_LIMIT = 20

const MEMBER_SEARCH_DEBOUNCE_MS = 250

/** The platform permission that admits both lifecycle writes. */
const TENANT_MANAGE = 'tenant.manage'

const MEMBERSHIP_MANAGE = 'authn.membership.manage'

/** Whether the tenant's kind names an account's own personal organization. */
export function isPersonalTenant(kind: string): boolean {
  return kind === 'personal'
}

function memberOptionLabel(
  t: Translate,
  member: AdminMember,
): string {
  return (
    identityLabel(member.display_name, member.username) ??
    t('common.accountUnavailable')
  )
}

function accountOptionLabel(
  t: Translate,
  account: AdminAccount,
): string {
  return (
    identityLabel(
      account.display_name,
      accountUsername(account.identifiers),
    ) ?? t('common.accountUnavailable')
  )
}

/**
 * The transfer's failure text: a 404 is a gone organization, a 409 whose code
 * is `tenant.owner_not_user` resolves through the whitelist, any other 409 is
 * the membership/state refusal, and the rest resolves through the whitelist.
 */
function transferFailureText(
  error: unknown,
  t: Translate,
  resolve: (code: string) => string,
): string {
  const status = httpStatusOf(error)
  if (status === 404) {
    return t('tenantLifecycle.transfer.failedNotFound')
  }
  const code = errorCodeOf(error)
  if (status === 409) {
    return code === 'tenant.owner_not_user'
      ? resolve(code)
      : t('tenantLifecycle.transfer.failedConflict')
  }
  return resolve(code)
}

/**
 * The delete's failure text: a 409 is already a tombstone and a 404 means gone;
 * every other answer resolves through the whitelist.
 */
function deleteFailureText(
  error: unknown,
  t: Translate,
  resolve: (code: string) => string,
): string {
  const status = httpStatusOf(error)
  if (status === 404) {
    return t('tenantLifecycle.deleteConfirm.failedNotFound')
  }
  if (status === 409) {
    return t('tenantLifecycle.deleteConfirm.failedConflict')
  }
  return resolve(errorCodeOf(error))
}

/**
 * The member selector over the tenant's active members; it takes `readOnly`, not
 * disabled, while the dialog's write runs, so a focused field keeps its focus.
 */
function TenantMemberSelector({
  tenant,
  value,
  onChange,
  readOnly,
}: {
  readonly tenant: string
  readonly value: AdminMember | null
  readonly onChange: (member: AdminMember | null) => void
  readonly readOnly: boolean
}) {
  const { t } = useAdminUiTranslation()
  const operations = useAdminOperations()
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
  const members = operations.useMembers(tenant, params)
  const rows = useMemo(
    () => (members.data?.members ?? []).filter((member) => member.active),
    [members.data],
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

  return (
    <Box>
      {/* The member read never disables this field (a native disable would drop
          the typing focus); only the dialog's write locks it, via readOnly. */}
      <Autocomplete<AdminMember>
        size="small"
        value={value}
        readOnly={readOnly}
        onChange={(_event, next) => onChange(next)}
        inputValue={input}
        onInputChange={(_event, nextValue) => setInput(nextValue)}
        options={rows}
        loading={members.isLoading || members.isFetching}
        filterOptions={(options) => options}
        getOptionLabel={(member) => memberOptionLabel(t, member)}
        isOptionEqualToValue={(option, current) =>
          option.account === current.account
        }
        noOptionsText={
          failed
            ? t('tenantLifecycle.transfer.membersFailed')
            : t('tenantLifecycle.transfer.noMembers')
        }
        loadingText={t('tenantLifecycle.transfer.searching')}
        clearText={t('tenantLifecycle.transfer.clear')}
        openText={t('tenantLifecycle.transfer.open')}
        closeText={t('tenantLifecycle.transfer.close')}
        renderInput={(params) => (
          <TextField
            {...params}
            size="small"
            label={t('tenantLifecycle.transfer.memberLabel')}
            slotProps={{
              ...params.slotProps,
              input: {
                ...params.slotProps.input,
                readOnly,
                endAdornment: (
                  <>
                    {members.isFetching ? (
                      <CircularProgress
                        aria-label={t('tenantLifecycle.transfer.searching')}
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
      {truncated && !failed && (
        <Typography
          component="p"
          variant="caption"
          color="text.secondary"
          sx={{ display: 'block', mt: 0.5 }}
        >
          {t('tenantLifecycle.transfer.membersNarrow')}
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
            {t('tenantLifecycle.transfer.membersFailed')}
          </Typography>
          <ActionButton
            type="button"
            size="small"
            busy={members.isFetching}
            unavailable={readOnly}
            onClick={() => void members.refetch()}
          >
            {t('tenantLifecycle.transfer.membersRetry')}
          </ActionButton>
        </Box>
      )}
    </Box>
  )
}

export interface TenantLifecycleActionsProps {
  /** The organization the actions address. */
  readonly tenant: AdminTenant
  /** Reports a landed write's named confirmation to the page. */
  readonly onSuccess: (message: string) => void
  /** Reports a refused write's named failure sentence to the page. */
  readonly onFailure: (message: string) => void
  /** Reports that a write is starting, so the page can clear its previous result. */
  readonly onWriteStart?: (name: string) => void
  /**
   * Reports a landed deletion to the host, which owns the focus landing since
   * the deletion withdraws this control group.
   */
  readonly onDeleted?: (name: string) => void
}

/**
 * The transfer-request dialog: target selection and the confirm button are
 * one confirmation; it stays open on a refusal and closes once the request
 * lands.
 */
function TransferOwnerDialog({
  open,
  tenant,
  canReadMembers,
  onClose,
  onTransferred,
}: {
  readonly open: boolean
  readonly tenant: AdminTenant
  readonly canReadMembers: boolean
  readonly onClose: () => void
  readonly onTransferred: (message: string) => void
}) {
  const { t } = useAdminUiTranslation()
  const operations = useAdminOperations()
  const request = operations.useRequestTenantOwner()
  const resolveError = useAdminUiErrorText()
  const titleId = useId()
  const descriptionId = useId()
  const [member, setMember] = useState<AdminMember | null>(null)
  const [account, setAccount] = useState<AdminAccount | null>(null)
  const [pending, setPending] = useState(false)
  const [failure, setFailure] = useState<string | null>(null)
  const dialogRef = useRef<HTMLDivElement>(null)
  useInertBackground(open, dialogRef)
  // The heading names the organization as its profile does; the request uses the name.
  const name = displayNameOf(tenant.display_name, tenant.name)

  // A close, tenant change or path change withdraws the draft and its result.
  useEffect(() => {
    setMember(null)
    setAccount(null)
    setFailure(null)
  }, [open, tenant.name, canReadMembers])

  const targetAccount =
    canReadMembers ? (member?.account ?? null) : (account?.id ?? null)
  const targetLabel =
    canReadMembers
      ? member === null
        ? ''
        : memberOptionLabel(t, member)
      : account === null
        ? ''
        : accountOptionLabel(t, account)

  const write = () => {
    if (targetAccount === null) {
      return
    }
    setFailure(null)
    setPending(true)
    void (async () => {
      try {
        await request.mutateAsync({
          name: tenant.name,
          account: targetAccount,
        })
        onTransferred(
          t('tenantLifecycle.transfer.success', {
            name: tenant.name,
            target: targetLabel,
          }),
        )
      } catch (error) {
        setFailure(transferFailureText(error, t, resolveError))
      } finally {
        setPending(false)
      }
    })()
  }

  return (
    <Dialog
      ref={dialogRef}
      open={open}
      onClose={() => {
        if (!pending) {
          onClose()
        }
      }}
      fullWidth
      maxWidth="sm"
      aria-labelledby={titleId}
      aria-describedby={descriptionId}
    >
      <DialogTitle id={titleId}>
        {t('tenantLifecycle.transfer.title', { name })}
      </DialogTitle>
      <DialogContent>
        <DialogContentText id={descriptionId}>
          {t('tenantLifecycle.transfer.description')}
        </DialogContentText>
        <Box sx={{ mt: 2 }}>
          {canReadMembers ? (
            <TenantMemberSelector
              tenant={tenant.name}
              value={member}
              onChange={setMember}
              readOnly={pending}
            />
          ) : (
            <>
              <AccountSelector
                label={t('tenantLifecycle.transfer.accountLabel')}
                value={account}
                onChange={setAccount}
                disabled={pending}
                fullWidth
                accountKind="user"
              />
              <Typography
                component="p"
                variant="caption"
                color="text.secondary"
                sx={{ display: 'block', mt: 1 }}
              >
                {t('tenantLifecycle.transfer.accountHint')}
              </Typography>
            </>
          )}
        </Box>
        {failure !== null && (
          <Alert severity="error" sx={{ mt: 2 }}>
            {failure}
          </Alert>
        )}
      </DialogContent>
      <DialogActions>
        <ActionButton type="button" unavailable={pending} onClick={onClose}>
          {t('common.cancel')}
        </ActionButton>
        <ActionButton
          type="button"
          emphasis="primary"
          busy={pending}
          unavailable={targetAccount === null}
          unavailableReason={t('tenantLifecycle.transfer.targetRequired')}
          onClick={write}
        >
          {t('tenantLifecycle.transfer.submit')}
        </ActionButton>
      </DialogActions>
    </Dialog>
  )
}

/**
 * The lifecycle control group: the two entries and their dialogs; the entries
 * render only for a `tenant.manage` caller, and their results are reported to
 * the page.
 */
export function TenantLifecycleActions({
  tenant,
  onSuccess,
  onFailure,
  onWriteStart,
  onDeleted,
}: TenantLifecycleActionsProps) {
  const { t } = useAdminUiTranslation()
  const operations = useAdminOperations()
  const formatTime = useFormatInstant()
  const canManage = usePermission('system', TENANT_MANAGE)
  const canReadMembers = usePermission('tenant', MEMBERSHIP_MANAGE)
  const remove = operations.useDeleteTenant()
  const cancel = operations.useCancelTenantOwner()
  const resolveError = useAdminUiErrorText()
  const [transferOpen, setTransferOpen] = useState(false)
  const [cancelOpen, setCancelOpen] = useState(false)
  const [deleteOpen, setDeleteOpen] = useState(false)
  const pendingTitleId = useId()
  // The group's container: the landing target when a cancelled request takes
  // its panel -- and the cancel control inside it -- out of the document.
  const groupRef = useRef<HTMLDivElement | null>(null)
  // Whether the last landed write was a cancel, so focus hands on exactly once.
  const cancelLanded = useRef(false)

  const deleted = tenant.status === 'deleted'
  const personal = isPersonalTenant(tenant.kind)
  const system = tenant.system
  const organizationName = displayNameOf(tenant.display_name, tenant.name)
  // The pending read exists only where the controls render.
  const pendingRead = operations.usePendingTenantOwner(
    tenant.name,
    canManage && !deleted && !personal && !system,
  )
  const pending = pendingRead.data ?? null

  // A settled cancel withdraws the pending panel and its cancel control; focus
  // lands on the group container that stays, unless the reader moved elsewhere.
  useEffect(() => {
    if (!cancelLanded.current) {
      return
    }
    if (pending !== null) {
      return
    }
    cancelLanded.current = false
    if (removedControlHeldFocus()) {
      groupRef.current?.focus()
    }
  }, [pending])

  if (!canManage || deleted || personal || system) {
    return null
  }

  const resolveFailure = (reason: string): string =>
    t('tenantLifecycle.failedNamed', { name: tenant.name, reason })

  const requestDelete = () => {
    setDeleteOpen(true)
  }

  const runDelete = () => {
    onWriteStart?.(tenant.name)
    void (async () => {
      try {
        await remove.mutateAsync({ name: tenant.name })
        onDeleted?.(tenant.name)
        onSuccess(
          t('tenantLifecycle.deleteConfirm.success', {
            name: tenant.name,
          }),
        )
      } catch (error) {
        onFailure(resolveFailure(deleteFailureText(error, t, resolveError)))
      }
    })()
  }

  const runCancel = () => {
    if (pending === null) {
      return
    }
    onWriteStart?.(tenant.name)
    void (async () => {
      try {
        await cancel.mutateAsync({ name: tenant.name, request: pending.id })
        cancelLanded.current = true
        onSuccess(t('tenantLifecycle.transfer.pendingCancelled'))
      } catch (error) {
        onFailure(resolveFailure(transferFailureText(error, t, resolveError)))
      }
    })()
  }

  const pendingTarget =
    pending === null
      ? ''
      : (identityLabel(pending.target_display_name, pending.target_username) ??
        t('common.accountUnavailable'))

  return (
    <Box
      ref={groupRef}
      role="group"
      aria-label={t('tenantLifecycle.sectionTitle')}
      tabIndex={-1}
    >
      <Box
        sx={{
          display: 'flex',
          flexWrap: 'wrap',
          alignItems: 'flex-start',
          columnGap: 1,
          rowGap: 1,
        }}
      >
        <ActionButton
          type="button"
          size="small"
          aria-label={t('tenantLifecycle.transferAria', { name: tenant.name })}
          unavailable={remove.isPending || cancel.isPending || pending !== null}
          unavailableDescribedBy={
            pending !== null ? pendingTitleId : undefined
          }
          onClick={() => {
            setTransferOpen(true)
          }}
        >
          {t('tenantLifecycle.transferLabel')}
        </ActionButton>
        <ActionButton
          type="button"
          size="small"
          tone="danger"
          aria-label={t('tenantLifecycle.deleteAria', { name: tenant.name })}
          busy={remove.isPending}
          unavailable={cancel.isPending}
          onClick={requestDelete}
        >
          {t('tenantLifecycle.deleteLabel')}
        </ActionButton>
      </Box>
      {pending !== null ? (
        <Box
          component="section"
          aria-label={t('tenantLifecycle.transfer.pendingTitle')}
          sx={{
            mt: 1.5,
            p: 2,
            border: 1,
            borderColor: 'divider',
            borderRadius: 1,
          }}
        >
          <Typography
            id={pendingTitleId}
            variant="subtitle1"
            component="h3"
          >
            {t('tenantLifecycle.transfer.pendingTitle')}
          </Typography>
          <Box sx={{ display: 'flex', flexWrap: 'wrap', columnGap: 3, rowGap: 0.5, mt: 0.5 }}>
            <Typography variant="body2">
              {t('tenantLifecycle.transfer.pendingTarget', {
                target: pendingTarget,
              })}
            </Typography>
            <Typography variant="body2">
              {t('tenantLifecycle.transfer.pendingExpires', {
                expires: formatTime(pending.expires_at),
              })}
            </Typography>
          </Box>
          <ActionButton
            type="button"
            size="small"
            sx={{ mt: 1 }}
            busy={cancel.isPending}
            unavailable={remove.isPending}
            onClick={() => {
              setCancelOpen(true)
            }}
          >
            {t('tenantLifecycle.transfer.pendingCancel')}
          </ActionButton>
        </Box>
      ) : null}

      <TransferOwnerDialog
        open={transferOpen}
        tenant={tenant}
        canReadMembers={canReadMembers}
        onClose={() => setTransferOpen(false)}
        onTransferred={(message) => {
          setTransferOpen(false)
          onSuccess(message)
        }}
      />
      <ConfirmDialog
        open={cancelOpen}
        title={t('tenantLifecycle.transfer.pendingCancelTitle')}
        message={t('tenantLifecycle.transfer.pendingCancelMessage')}
        confirmLabel={t('tenantLifecycle.transfer.pendingCancel')}
        cancelLabel={t('common.cancel')}
        confirmLoading={cancel.isPending}
        onCancel={() => setCancelOpen(false)}
        onConfirm={() => {
          setCancelOpen(false)
          runCancel()
        }}
      />
      {deleteOpen && (
        <DeleteOrganizationDialog
          name={tenant.name}
          displayName={organizationName}
          busy={remove.isPending}
          onCancel={() => setDeleteOpen(false)}
          onConfirm={() => {
            setDeleteOpen(false)
            runDelete()
          }}
        />
      )}
    </Box>
  )
}

export interface TenantLifecycleMenuProps {
  /** The organization the menu's actions address. */
  readonly tenant: AdminTenant
  /** Reports a landed write's named confirmation to the page. */
  readonly onSuccess: (message: string) => void
  /** Reports a refused write's named failure sentence to the page. */
  readonly onFailure: (message: string) => void
  /** Reports that a write is starting, so the page can clear its previous result. */
  readonly onWriteStart?: (name: string) => void
  /** Reports a landed deletion to the host, which lands focus on a surviving control. */
  readonly onDeleted?: (name: string) => void
  /** Reports whether this organization has a pending transfer request. */
  readonly onPendingChange?: (name: string, pending: boolean) => void
  /** Marks the trigger when one of its actions was refused. */
  readonly invalid?: boolean
  /** The id of the failure text that describes the refused action. */
  readonly describedBy?: string
}

/**
 * The roster row's lifecycle entry: one actions menu with the transfer and
 * delete entries; the pending request stays on the detail page.
 */
export function TenantLifecycleMenu({
  tenant,
  onSuccess,
  onFailure,
  onWriteStart,
  onDeleted,
  onPendingChange,
  invalid = false,
  describedBy,
}: TenantLifecycleMenuProps) {
  const { t } = useAdminUiTranslation()
  const operations = useAdminOperations()
  const canManage = usePermission('system', TENANT_MANAGE)
  const canReadMembers = usePermission('tenant', MEMBERSHIP_MANAGE)
  const remove = operations.useDeleteTenant()
  const resolveError = useAdminUiErrorText()
  const [transferOpen, setTransferOpen] = useState(false)
  const [deleteOpen, setDeleteOpen] = useState(false)
  const pendingReasonId = useId()
  const reportPending = useRef(onPendingChange)
  useEffect(() => {
    reportPending.current = onPendingChange
  })

  const deleted = tenant.status === 'deleted'
  const personal = isPersonalTenant(tenant.kind)
  const system = tenant.system
  const organizationName = displayNameOf(tenant.display_name, tenant.name)
  const pendingRead = operations.usePendingTenantOwner(
    tenant.name,
    canManage && !deleted && !personal && !system,
  )
  const pending = pendingRead.data ?? null
  useEffect(() => {
    reportPending.current?.(tenant.name, pending !== null)
  }, [tenant.name, pending])
  useEffect(
    () => () => {
      reportPending.current?.(tenant.name, false)
    },
    [tenant.name],
  )

  if (!canManage || deleted || personal || system) {
    return null
  }

  const resolveFailure = (reason: string): string =>
    t('tenantLifecycle.failedNamed', { name: tenant.name, reason })

  const runDelete = () => {
    onWriteStart?.(tenant.name)
    void (async () => {
      try {
        await remove.mutateAsync({ name: tenant.name })
        onDeleted?.(tenant.name)
        onSuccess(
          t('tenantLifecycle.deleteConfirm.success', {
            name: tenant.name,
          }),
        )
      } catch (error) {
        onFailure(resolveFailure(deleteFailureText(error, t, resolveError)))
      }
    })()
  }

  const describedIds = [
    describedBy,
    pending !== null ? pendingReasonId : undefined,
  ]
    .filter((id): id is string => id !== undefined && id !== '')
    .join(' ')

  return (
    <>
      {pending !== null && (
        <Box component="span" id={pendingReasonId} sx={visuallyHiddenSx}>
          {t('tenantLifecycle.transfer.pendingTitle')}
        </Box>
      )}
      <RowActionMenu
        label={t('tenants.actionsAria', { name: tenant.name })}
        invalid={invalid}
        describedBy={describedIds === '' ? undefined : describedIds}
        disabled={remove.isPending}
        actions={[
          {
            key: 'transfer',
            label: t('tenantLifecycle.transferLabel'),
            disabled: pending !== null,
            onSelect: () => setTransferOpen(true),
          },
          {
            key: 'delete',
            label: t('tenantLifecycle.deleteLabel'),
            tone: 'danger',
            onSelect: () => setDeleteOpen(true),
          },
        ]}
      />
      <TransferOwnerDialog
        open={transferOpen}
        tenant={tenant}
        canReadMembers={canReadMembers}
        onClose={() => setTransferOpen(false)}
        onTransferred={(message) => {
          setTransferOpen(false)
          onSuccess(message)
        }}
      />
      {deleteOpen && (
        <DeleteOrganizationDialog
          name={tenant.name}
          displayName={organizationName}
          busy={remove.isPending}
          onCancel={() => setDeleteOpen(false)}
          onConfirm={() => {
            setDeleteOpen(false)
            runDelete()
          }}
        />
      )}
    </>
  )
}
