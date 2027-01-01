/**
 * The organization lifecycle controls: request an ownership transfer or delete the
 * organization, both judged with `tenant.manage`, with local 403/404/409 text.
 */

import { useEffect, useId, useRef, useState } from 'react'
import Box from '@mui/material/Box'
import Typography from '@mui/material/Typography'
import { usePermission } from '@speed/auth-core'
import {
  ActionButton,
  ConfirmDialog,
  errorCodeOf,
  httpStatusOf,
  useFormatInstant,
  visuallyHiddenSx,
} from '@speed/ui-kit'
import { DeleteOrganizationDialog } from './delete-organization-dialog.js'
import { useAdminUiErrorText } from './error-text.js'
import { identityLabel } from './account-identity.js'
import { RowActionMenu } from './row-action-menu.js'
import { TransferOwnerDialog } from './transfer-owner-dialog.js'
import { useAdminUiTranslation } from './translation.js'
import { removedControlHeldFocus } from './section-heading-focus.js'
import { useAdminOperations } from '../operations.js'
import { displayNameOf } from '../TenantProfileFields.js'
import type { AdminTenant } from '../operations.js'

type Translate = ReturnType<typeof useAdminUiTranslation>['t']

/** The platform permission that admits both lifecycle writes. */
const TENANT_MANAGE = 'tenant.manage'

const MEMBERSHIP_MANAGE = 'authn.membership.manage'

/** Whether the tenant's kind names an account's own personal organization. */
export function isPersonalTenant(kind: string): boolean {
  return kind === 'personal'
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
    return t('ownershipTransfer.failedNotFound')
  }
  const code = errorCodeOf(error)
  if (status === 409) {
    return code === 'tenant.owner_not_user'
      ? resolve(code)
      : t('ownershipTransfer.failedConflict')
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
 * The host side of the shared transfer dialog: it owns the request write and
 * maps its refusal into the dialog's failure text.
 */
function LifecycleTransferDialog({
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
  const [pending, setPending] = useState(false)
  const [failure, setFailure] = useState<string | null>(null)
  // The heading names the organization as its profile does; the request uses the name.
  const organizationName = displayNameOf(tenant.display_name, tenant.name)

  // A close unmounts the draft; a tenant or permission change remounts it by
  // the key below and clears the previous refusal.
  useEffect(() => {
    setFailure(null)
  }, [open, tenant.name, canReadMembers])

  const write = (account: string, label: string): void => {
    setFailure(null)
    setPending(true)
    void (async () => {
      try {
        await request.mutateAsync({ name: tenant.name, account })
        onTransferred(
          t('ownershipTransfer.success', {
            name: tenant.name,
            target: label,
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
    <TransferOwnerDialog
      key={`${tenant.name}:${canReadMembers ? 'member' : 'account'}`}
      open={open}
      name={tenant.name}
      displayName={organizationName}
      ownerAccount={tenant.owner_account}
      source={
        canReadMembers
          ? {
              kind: 'member',
              tenant: tenant.name,
              useMembers: operations.useMembers,
            }
          : { kind: 'account' }
      }
      busy={pending}
      failure={failure}
      onSubmit={write}
      onCancel={onClose}
      onClearFailure={() => setFailure(null)}
    />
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
          emphasis="moderate"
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

      <LifecycleTransferDialog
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
        cancelLabel={t('ownershipTransfer.pendingKeep')}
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
      <LifecycleTransferDialog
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
