/**
 * TenantStatusControl: the enable/disable switch shared by the roster's status
 * column and the detail page's summary. Its accessible name states the setting
 * it controls; disabling asks once, enabling writes directly. The result is
 * reported to the page, which renders it in its own feedback region.
 */

import { useEffect, useRef, useState } from 'react'
import Switch from '@mui/material/Switch'
import { ConfirmDialog, useActivationGuard } from '@speed/ui-kit'
import { useAdminUiTranslation } from './translation.js'
import { isPersonalTenant } from './tenant-lifecycle.js'
import { useAdminOperations } from '../operations.js'
import type { AdminTenant } from '../operations.js'

/** The kind label an organization shows: platform, personal or business. */
export function tenantKindLabel(
  tenant: Pick<AdminTenant, 'system' | 'kind'>,
  t: (key: string) => string,
): string {
  if (tenant.system) {
    return t('common.tenantKind.platform')
  }
  return t(
    tenant.kind === 'personal'
      ? 'common.tenantKind.personal'
      : 'common.tenantKind.business',
  )
}

export interface TenantStatusControlProps {
  /** The organization whose state the switch changes. */
  readonly tenant: AdminTenant
  /** Receives the landed write's confirmation, already named after the organization. */
  readonly onSuccess: (message: string) => void
  /** Receives a refused write for the page's failure region. */
  readonly onFailure: (error: unknown) => void
  /** Reports that a write is starting, so the page can clear its previous result. */
  readonly onWriteStart?: (name: string) => void
  /**
   * The id of the page's failure text; the switch points at it while its last
   * write stands refused.
   */
  readonly failureId: string
  /** A change clears the refusal mark, as the page's refresh does. */
  readonly refreshGeneration?: number
  /** Reports whether this organization's status write is in flight. */
  readonly onWritePendingChange?: (name: string, pending: boolean) => void
  /** The page's failure mark for this row; overrides the control's own refusal mark when given. */
  readonly invalid?: boolean
}

/** The enable/disable switch for a live business organization. */
export function TenantStatusControl({
  tenant,
  onSuccess,
  onFailure,
  onWriteStart,
  failureId,
  refreshGeneration = 0,
  onWritePendingChange,
  invalid: pageInvalid,
}: TenantStatusControlProps) {
  const { t } = useAdminUiTranslation()
  const operations = useAdminOperations()
  const setStatus = operations.useSetTenantStatus()
  const [failed, setFailed] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const identity = `${tenant.name}:${refreshGeneration}`
  const lastIdentity = useRef(identity)
  useEffect(() => {
    if (lastIdentity.current === identity) {
      return
    }
    lastIdentity.current = identity
    setFailed(false)
    setConfirming(false)
  }, [identity])

  const name = tenant.name
  const disabled = tenant.status === 'disabled'
  const busy = setStatus.isPending
  const invalid = pageInvalid ?? failed
  useEffect(() => {
    onWritePendingChange?.(name, busy)
    return () => onWritePendingChange?.(name, false)
  }, [busy, name, onWritePendingChange])

  const runWrite = (status: 'active' | 'disabled') => {
    setFailed(false)
    setConfirming(false)
    onWriteStart?.(name)
    void (async () => {
      try {
        await setStatus.mutateAsync({ name, status })
        onSuccess(
          t(
            status === 'disabled'
              ? 'tenants.status.disabledSaved'
              : 'tenants.status.enabledSaved',
            { name },
          ),
        )
      } catch (error) {
        setFailed(true)
        onFailure(error)
      }
    })()
  }

  const toggle = useActivationGuard(
    () => {
      if (disabled) {
        runWrite('active')
      } else {
        setConfirming(true)
      }
    },
    { busy },
  )

  if (tenant.system || isPersonalTenant(tenant.kind) || tenant.status === 'deleted') {
    return null
  }

  return (
    <>
      <Switch
        checked={!disabled}
        slotProps={{
          input: {
            'aria-label': t('tenants.status.switchAria', { name }),
            'aria-invalid': invalid ? true : undefined,
            'aria-describedby': invalid ? failureId : undefined,
            'aria-busy': busy ? 'true' : undefined,
            'aria-disabled': busy ? 'true' : undefined,
          },
        }}
        onChange={toggle}
      />
      <ConfirmDialog
        open={confirming}
        variant="danger"
        title={t('tenants.status.disableTitle', { name })}
        message={t('tenants.status.disableMessage', { name })}
        confirmLabel={t('tenants.status.disableConfirm')}
        cancelLabel={t('common.cancel')}
        confirmLoading={busy}
        onConfirm={() => runWrite('disabled')}
        onCancel={() => setConfirming(false)}
      />
    </>
  )
}
