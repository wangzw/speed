/**
 * Service accounts: one shared page for platform mode (the system tenant) and
 * tenant mode (the host's current organization), with the list, create panel
 * and detail writes.
 */

import { useEffect, useMemo, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import Box from '@mui/material/Box'
import Divider from '@mui/material/Divider'
import Skeleton from '@mui/material/Skeleton'
import TextField from '@mui/material/TextField'
import Typography from '@mui/material/Typography'
import { useForm } from 'react-hook-form'
import type { SubmitHandler } from 'react-hook-form'
import type { UseMutationResult } from '@tanstack/react-query'
import { usePermission, useStepUpGate } from '@speed/auth-core'
import {
  ActionButton,
  ConfirmDialog,
  CopyButton,
  DataTable,
  FormField,
  FormLayout,
  ListSkeleton,
  PRIMARY_COLUMN_MAX_WIDTH,
  RefreshButton,
  SectionCard,
  SidePanel,
  TablePager,
  pageRefreshRead,
  primaryColumnMaxWidthSx,
  useActivationGuard,
  useFormatInstant,
  usePageRefresh,
  useWriteFeedback,
} from '@speed/ui-kit'
import type { DataTableColumn, WriteFeedback } from '@speed/ui-kit'
import { AdminAsyncSection } from './internal/async-section.js'
import { PendingConfirmDialog, usePendingConfirm } from './internal/confirm.js'
import type { PendingConfirmState } from './internal/confirm.js'
import { identifierPrefix } from './internal/identifier-prefix.js'
import { DefinitionRow } from './internal/layout.js'
import { AdminPageHeader } from './internal/page-header.js'
import { useAdminHasFeature } from './internal/features.js'
import { FilterRow } from './internal/filter-row.js'
import { useAdminSession } from './internal/session.js'
import { StatusTag } from './internal/status-tag.js'
import { StepUpChallenge } from './internal/step-up-challenge.js'
import { useAdminUiTranslation } from './internal/translation.js'
import { WriteFeedbackRegion } from './internal/write-feedback.js'
import { useServiceAccountOperations } from './internal/service-account-operations.js'
import { ServiceAccountRolesSection } from './internal/service-account-roles.js'
import { ServiceAccountSecretsSection } from './internal/service-account-secrets.js'
import type { ServiceAccountSecretNotice } from './internal/service-account-secrets.js'
import { useAdminOperations } from './operations.js'
import type {
  AdminCreateServiceAccountInput,
  AdminServiceAccount,
} from './operations.js'
import { useOrganizationAdminOperations } from './organization-operations.js'

const PAGE_SIZE = 100

/** Props for ServiceAccountsPage; absent `tenant` mounts platform mode. */
export type ServiceAccountsPageProps = {
  /** The tenant in tenant mode; absent mounts the platform mode. */
  readonly tenant?: string
}

type ServiceAccountStatusValue = 'active' | 'disabled'

function statusLabel(
  status: string,
  t: (key: string) => string,
): string {
  if (status === 'active') {
    return t('serviceAccounts.status.active')
  }
  if (status === 'disabled') {
    return t('serviceAccounts.status.disabled')
  }
  return t('serviceAccounts.status.other')
}

function statusTag(status: string, t: (key: string) => string) {
  return (
    <StatusTag
      label={statusLabel(status, t)}
      tone={status === 'active' ? 'success' : 'default'}
    />
  )
}

function displayNameOfAccount(
  account: AdminServiceAccount | undefined,
  fallback: string,
  t: (key: string) => string,
): string {
  const name = account?.display_name ?? fallback
  return name === '' ? t('common.emptyValue') : name
}

interface CreateFields {
  displayName: string
}

function ServiceAccountCreateForm({
  form,
  feedback,
  createAccount,
  onCreated,
  hint,
}: {
  readonly form: ReturnType<typeof useForm<CreateFields>>
  readonly feedback: WriteFeedback
  readonly createAccount: UseMutationResult<
    AdminServiceAccount,
    unknown,
    AdminCreateServiceAccountInput
  >
  readonly onCreated: (created: AdminServiceAccount) => void
  readonly hint: string
}) {
  const { t } = useAdminUiTranslation()
  const watched = form.watch()
  const namesAccount = watched.displayName.trim() !== ''

  const onSubmit: SubmitHandler<CreateFields> = (values) => {
    const displayName = values.displayName.trim()
    if (displayName === '') {
      feedback.reset()
      return
    }
    void feedback.run(async () => {
      const created = await createAccount.mutateAsync({
        display_name: displayName,
      })
      form.reset()
      onCreated(created)
      return null
    })
  }

  const guardedSubmit = useActivationGuard(onSubmit, {
    busy: feedback.pending,
    unavailable: !namesAccount,
  })

  return (
    <>
      <FormLayout
        form={form}
        onSubmit={guardedSubmit}
        columns={1}
        maxWidth={false}
        actions={
          <ActionButton
            type="submit"
            emphasis="primary"
            busy={feedback.pending}
            unavailable={!namesAccount}
            unavailableReason={
              namesAccount
                ? undefined
                : t('serviceAccounts.create.submitUnavailable')
            }
          >
            {t('serviceAccounts.create.submit')}
          </ActionButton>
        }
      >
        <FormField
          name="displayName"
          render={({ field }) => (
            <TextField
              {...field}
              size="small"
              fullWidth
              label={t('serviceAccounts.create.displayNameLabel')}
              slotProps={{ input: { readOnly: feedback.pending } }}
            />
          )}
        />
        <Typography variant="body2" sx={{ color: 'text.secondary' }}>
          {hint}
        </Typography>
      </FormLayout>
      <WriteFeedbackRegion outcome={feedback.outcome} />
    </>
  )
}

function ServiceAccountCreatePanel({
  open,
  createAccount,
  onClose,
  onCreated,
  onExited,
  hint,
}: {
  readonly open: boolean
  readonly createAccount: UseMutationResult<
    AdminServiceAccount,
    unknown,
    AdminCreateServiceAccountInput
  >
  readonly onClose: () => void
  readonly onCreated: (created: AdminServiceAccount) => void
  readonly onExited: () => void
  readonly hint: string
}) {
  const { t } = useAdminUiTranslation()
  const feedback = useWriteFeedback()
  const form = useForm<CreateFields>({
    defaultValues: { displayName: '' },
  })
  // Reading isDirty subscribes render to dirty tracking for the close guard.
  const dirty = form.formState.isDirty
  const [discardOpen, setDiscardOpen] = useState(false)

  useEffect(() => {
    if (!open) {
      return
    }
    form.reset()
    feedback.reset()
    setDiscardOpen(false)
  }, [open, form, feedback.reset])

  function requestClose(): void {
    if (feedback.pending) {
      return
    }
    if (dirty) {
      setDiscardOpen(true)
      return
    }
    onClose()
  }

  return (
    <>
      <SidePanel
        open={open}
        title={t('serviceAccounts.create.title')}
        size="medium"
        busy={feedback.pending}
        onClose={requestClose}
        onExited={() => {
          form.reset()
          feedback.reset()
          onExited()
        }}
      >
        <ServiceAccountCreateForm
          form={form}
          feedback={feedback}
          createAccount={createAccount}
          onCreated={onCreated}
          hint={hint}
        />
      </SidePanel>
      <ConfirmDialog
        open={discardOpen}
        variant="danger"
        title={t('serviceAccounts.create.discardTitle')}
        message={t('serviceAccounts.create.discardMessage')}
        confirmLabel={t('serviceAccounts.create.discardConfirm')}
        cancelLabel={t('serviceAccounts.create.discardCancel')}
        onConfirm={() => {
          setDiscardOpen(false)
          onClose()
        }}
        onCancel={() => setDiscardOpen(false)}
      />
    </>
  )
}

interface DetailFeedback {
  readonly name: WriteFeedback
  readonly status: WriteFeedback
  readonly remove: WriteFeedback
}

function ServiceAccountDetailWrites({
  tenant,
  account,
  feedback,
  confirm,
  onDeleted,
  onDeleteStart,
  onDeleteFailed,
  children,
}: {
  readonly tenant?: string
  readonly account: AdminServiceAccount
  readonly feedback: DetailFeedback
  readonly confirm: PendingConfirmState
  readonly onDeleted: (name: string) => void
  readonly onDeleteStart: () => void
  readonly onDeleteFailed: () => void
  readonly children?: ReactNode
}) {
  const { t } = useAdminUiTranslation()
  const operations = useServiceAccountOperations(tenant)
  const session = useAdminSession()
  const gate = useStepUpGate<() => void>(
    (retry) => retry(),
    (error) => session !== null && session.isStepUpShortfall(error),
  )
  const patchAccount = operations.usePatchServiceAccount()
  const setStatus = operations.useSetServiceAccountStatus()
  const deleteAccount = operations.useDeleteServiceAccount()
  const [displayName, setDisplayName] = useState(account.display_name)

  const accountName = displayNameOfAccount(account, '', t)
  const trimmedName = displayName.trim()
  const nameUnchanged = trimmedName === account.display_name
  const currentStatus: ServiceAccountStatusValue =
    account.status === 'disabled' ? 'disabled' : 'active'

  function saveName(): void {
    if (trimmedName === '' || nameUnchanged) {
      feedback.name.reset()
      return
    }
    void feedback.name.run(async () => {
      await patchAccount.mutateAsync({
        id: account.id,
        display_name: trimmedName,
      })
      setDisplayName(trimmedName)
      return t('serviceAccounts.name.saved', { name: trimmedName })
    })
  }

  function writeStatus(next: ServiceAccountStatusValue): Promise<void> {
    return feedback.status.run(async () => {
      try {
        await setStatus.mutateAsync({ id: account.id, status: next })
      } catch (error) {
        if (gate.intercept(error, () => void writeStatus(next))) {
          return null
        }
        throw error
      }
      return t(
        next === 'disabled'
          ? 'serviceAccounts.status.disabledSaved'
          : 'serviceAccounts.status.enabledSaved',
        { name: accountName },
      )
    })
  }

  function requestStatus(next: ServiceAccountStatusValue): void {
    if (next === 'active') {
      void writeStatus(next)
      return
    }
    confirm.ask({
      title: t('serviceAccounts.status.disableConfirm.title', {
        name: accountName,
      }),
      message: t('serviceAccounts.status.disableConfirm.message'),
      confirmLabel: t('serviceAccounts.status.disableConfirm.confirmLabel'),
      variant: 'danger',
      run: () => void writeStatus('disabled'),
    })
  }

  function deleteOne(): Promise<void> {
    return feedback.remove.run(async () => {
      onDeleteStart()
      try {
        await deleteAccount.mutateAsync({ id: account.id })
      } catch (error) {
        if (gate.intercept(error, () => void deleteOne())) {
          onDeleteFailed()
          return null
        }
        onDeleteFailed()
        throw error
      }
      onDeleted(accountName)
      return null
    })
  }

  const nextStatus: ServiceAccountStatusValue =
    currentStatus === 'active' ? 'disabled' : 'active'
  const statusSubmitLabel =
    nextStatus === 'disabled'
      ? t('serviceAccounts.status.submitActive')
      : t('serviceAccounts.status.submitDisabled')

  return (
    <>
      <Box>
        <Typography
          component="h3"
          variant="subtitle1"
          sx={(theme) => ({
            mb: 1,
            fontWeight: theme.typography.fontWeightBold,
          })}
        >
          {t('serviceAccounts.name.title')}
        </Typography>
        <FilterRow
          actions={
            <ActionButton
              type="button"
              busy={feedback.name.pending}
              unavailable={trimmedName === '' || nameUnchanged}
              unavailableReason={t('serviceAccounts.name.unavailable')}
              onClick={() => saveName()}
            >
              {t('serviceAccounts.name.submit')}
            </ActionButton>
          }
        >
          <TextField
            size="small"
            value={displayName}
            onChange={(event) => setDisplayName(event.target.value)}
            label={t('serviceAccounts.name.label')}
            slotProps={{
              input: { readOnly: feedback.name.pending },
              inputLabel: { shrink: true },
            }}
          />
        </FilterRow>
        <WriteFeedbackRegion outcome={feedback.name.outcome} />
      </Box>

      <Divider sx={{ my: 2 }} />

      <Box>
        <Typography
          component="h3"
          variant="subtitle1"
          sx={(theme) => ({
            mb: 1,
            fontWeight: theme.typography.fontWeightBold,
          })}
        >
          {t('serviceAccounts.status.title')}
        </Typography>
        <Box
          sx={{
            display: 'flex',
            flexWrap: 'wrap',
            alignItems: 'center',
            columnGap: 2,
            rowGap: 1,
          }}
        >
          {statusTag(currentStatus, t)}
          <ActionButton
            type="button"
            tone={nextStatus === 'disabled' ? 'danger' : 'default'}
            busy={feedback.status.pending}
            onClick={() => requestStatus(nextStatus)}
          >
            {statusSubmitLabel}
          </ActionButton>
        </Box>
        {nextStatus === 'disabled' && (
          <Typography
            variant="body2"
            sx={{ mt: 1, color: 'text.secondary' }}
          >
            {t('serviceAccounts.status.disableNote')}
          </Typography>
        )}
        <WriteFeedbackRegion outcome={feedback.status.outcome} />
      </Box>

      {children}

      <Divider sx={{ my: 2 }} />

      <Box>
        <Typography
          component="h3"
          variant="subtitle1"
          sx={(theme) => ({
            mb: 1,
            fontWeight: theme.typography.fontWeightBold,
          })}
        >
          {t('serviceAccounts.delete.title')}
        </Typography>
        <ActionButton
          type="button"
          tone="danger"
          busy={feedback.remove.pending}
          onClick={() =>
            confirm.ask({
              title: t('serviceAccounts.delete.confirmTitle', {
                name: accountName,
              }),
              message: t('serviceAccounts.delete.message'),
              confirmLabel: t('serviceAccounts.delete.confirmLabel'),
              acknowledgement: t('common.acknowledgeIrreversible'),
              run: () => void deleteOne(),
            })
          }
        >
          {t('serviceAccounts.delete.button')}
        </ActionButton>
        <WriteFeedbackRegion outcome={feedback.remove.outcome} />
      </Box>

      {session !== null && (
        <StepUpChallenge
          open={gate.open}
          reason={gate.reason}
          session={session}
          onSuccess={gate.succeed}
          onCancel={gate.cancel}
        />
      )}
    </>
  )
}

/** The shared service accounts page; absent `tenant` is platform mode, present is tenant mode for it. */
export function ServiceAccountsPage({ tenant }: ServiceAccountsPageProps = {}) {
  if (tenant !== undefined) {
    return <TenantServiceAccountsPage tenant={tenant} />
  }
  return <PlatformServiceAccountsPage />
}

function TenantServiceAccountsPage({ tenant }: { readonly tenant: string }) {
  const canReadProfile = usePermission('tenant', 'tenant.profile.read')
  const operations = useOrganizationAdminOperations()
  const profile = operations.useTenantProfile(canReadProfile ? tenant : '')
  const displayName = profile.data?.display_name ?? ''
  return (
    <ServiceAccountsPageContent
      tenant={tenant}
      organizationName={displayName === '' ? tenant : displayName}
    />
  )
}

function PlatformServiceAccountsPage() {
  const canReadRoster = usePermission('system', 'tenant.read')
  const operations = useAdminOperations()
  const tenant = operations.useTenant({
    name: canReadRoster ? 'system' : undefined,
  })
  const displayName = tenant.data?.display_name ?? ''
  return (
    <ServiceAccountsPageContent
      organizationName={displayName === '' ? 'system' : displayName}
    />
  )
}

function ServiceAccountsPageContent({
  tenant,
  organizationName,
}: {
  readonly tenant?: string
  readonly organizationName: string
}) {
  const { t } = useAdminUiTranslation()
  const formatTime = useFormatInstant()
  const confirm = usePendingConfirm()
  const hasFeature = useAdminHasFeature()
  const rolesPresent = hasFeature(
    tenant === undefined ? 'authz.admin' : 'authz.tenantadmin',
  )
  const operations = useServiceAccountOperations(tenant)
  const [cursors, setCursors] = useState<readonly string[]>([''])
  const [page, setPage] = useState(0)
  const [selectedId, setSelectedId] = useState('')
  const [detailOpen, setDetailOpen] = useState(false)
  const [createOpen, setCreateOpen] = useState(false)
  const [oneTimeSecret, setOneTimeSecret] = useState<ServiceAccountSecretNotice | null>(null)
  const [discardSecretSource, setDiscardSecretSource] = useState<
    'detail' | 'panel' | null
  >(null)
  const [accountSnapshot, setAccountSnapshot] = useState<AdminServiceAccount | null>(null)
  const [deleteInFlight, setDeleteInFlight] = useState(false)
  const [deleteLanded, setDeleteLanded] = useState(false)
  const [pendingDeleteClose, setPendingDeleteClose] = useState(false)
  const [createdResult, setCreatedResult] = useState<string | null>(null)
  const [focusSecretsAfterDiscard, setFocusSecretsAfterDiscard] =
    useState(false)
  const createTrigger = useRef<HTMLButtonElement | null>(null)
  const headerCreateTrigger = useRef<HTMLButtonElement | null>(null)
  const detailTrigger = useRef<HTMLButtonElement | null>(null)
  const detailOrder = useRef<readonly string[]>([])
  const deletedId = useRef<string | null>(null)
  const createdAccount = useRef<AdminServiceAccount | null>(null)
  const createdDetailId = useRef<string | null>(null)
  const manageButtons = useRef(new Map<string, HTMLButtonElement>())
  const listRegion = useRef<HTMLDivElement | null>(null)
  const secretsSectionRef = useRef<HTMLDivElement | null>(null)
  const deleteSuccess = useRef<string | null>(null)

  const listWrite = useWriteFeedback()
  const detailNotice = useWriteFeedback()
  const nameWrite = useWriteFeedback()
  const statusWrite = useWriteFeedback()
  const rolesWrite = useWriteFeedback()
  const secretsWrite = useWriteFeedback()
  const deleteWrite = useWriteFeedback()
  const detailFeedback: DetailFeedback = {
    name: nameWrite,
    status: statusWrite,
    remove: deleteWrite,
  }

  const cursor = cursors[page] ?? ''
  const query = useMemo(
    () => ({
      limit: PAGE_SIZE,
      ...(cursor === '' ? {} : { after: cursor }),
    }),
    [cursor],
  )
  const accounts = operations.useServiceAccounts(query)
  const account = operations.useServiceAccount(
    selectedId === '' || deleteInFlight || deleteLanded
      ? undefined
      : selectedId,
  )
  const createAccount = operations.useCreateServiceAccount()

  useEffect(() => {
    if (account.data !== undefined) {
      setAccountSnapshot(account.data)
    }
  }, [account.data])
  const pageRefresh = usePageRefresh(
    [pageRefreshRead('serviceAccounts', accounts)],
    () => {
      listWrite.reset()
    },
  )

  const detailBusy =
    nameWrite.pending ||
    statusWrite.pending ||
    rolesWrite.pending ||
    secretsWrite.pending ||
    deleteWrite.pending

  useEffect(() => {
    if (pendingDeleteClose && !detailBusy) {
      setPendingDeleteClose(false)
      setDetailOpen(false)
    }
  }, [pendingDeleteClose, detailBusy])

  const succeedDetailNotice = detailNotice.succeed

  useEffect(() => {
    if (createdResult === null || selectedId === '' || !detailOpen) {
      return undefined
    }
    const message = createdResult
    const timer = window.setTimeout(() => {
      setCreatedResult(null)
      succeedDetailNotice(message)
    }, 0)
    return () => window.clearTimeout(timer)
  }, [createdResult, selectedId, detailOpen, succeedDetailNotice])

  useEffect(() => {
    if (!focusSecretsAfterDiscard || oneTimeSecret !== null || !detailOpen) {
      return
    }
    setFocusSecretsAfterDiscard(false)
    secretsSectionRef.current
      ?.querySelector<HTMLElement>('h3')
      ?.focus()
  }, [focusSecretsAfterDiscard, oneTimeSecret, detailOpen])

  function changePage(nextPage: number): void {
    if (listWrite.pending) {
      return
    }
    if (nextPage === page - 1 && page > 0) {
      listWrite.reset()
      setPage(nextPage)
      return
    }
    if (nextPage !== page + 1) {
      return
    }
    const nextCursor = accounts.data?.next_cursor ?? ''
    if (nextCursor === '') {
      return
    }
    listWrite.reset()
    setCursors((previous) => {
      const grown = [...previous]
      grown[page + 1] = nextCursor
      return grown
    })
    setPage(nextPage)
  }

  function resetDetailWrites(): void {
    setOneTimeSecret(null)
    setAccountSnapshot(null)
    setDeleteInFlight(false)
    setDeleteLanded(false)
    setPendingDeleteClose(false)
    setDiscardSecretSource(null)
    setCreatedResult(null)
    setFocusSecretsAfterDiscard(false)
    nameWrite.reset()
    statusWrite.reset()
    rolesWrite.reset()
    secretsWrite.reset()
    deleteWrite.reset()
    detailNotice.reset()
  }

  function openDetail(id: string, trigger: HTMLButtonElement): void {
    detailTrigger.current = trigger
    createdDetailId.current = null
    resetDetailWrites()
    detailOrder.current = (accounts.data?.entries ?? []).map((row) => row.id)
    setSelectedId(id)
    setDetailOpen(true)
  }

  function openCreatePanel(trigger: HTMLButtonElement): void {
    listWrite.reset()
    createTrigger.current = trigger
    setCreateOpen(true)
  }

  function openCreatedDetail(created: AdminServiceAccount): void {
    detailTrigger.current = null
    createdDetailId.current = created.id
    resetDetailWrites()
    setCreatedResult(
      t('serviceAccounts.create.created', { name: created.display_name }),
    )
    detailOrder.current = (accounts.data?.entries ?? []).map((row) => row.id)
    setSelectedId(created.id)
    setDetailOpen(true)
  }

  function accountCreated(created: AdminServiceAccount): void {
    createdAccount.current = created
    setCreateOpen(false)
  }

  function createPanelExited(): void {
    const trigger = createTrigger.current
    createTrigger.current = null
    const created = createdAccount.current
    createdAccount.current = null
    if (created !== null) {
      openCreatedDetail(created)
      return
    }
    if (trigger !== null && trigger.isConnected) {
      trigger.focus()
    }
  }

  function requestDetailClose(): void {
    if (oneTimeSecret !== null) {
      setDiscardSecretSource('detail')
      return
    }
    setDetailOpen(false)
  }

  function requestOneTimeClose(): void {
    if (oneTimeSecret === null) {
      return
    }
    setDiscardSecretSource('panel')
  }

  function accountDeleted(name: string): void {
    deleteSuccess.current = t('serviceAccounts.delete.saved', { name })
    deletedId.current = selectedId
    createdDetailId.current = null
    setOneTimeSecret(null)
    setDeleteInFlight(false)
    setDeleteLanded(true)
    setPendingDeleteClose(true)
  }

  function detailExited(): void {
    setSelectedId('')
    const createdId = createdDetailId.current
    createdDetailId.current = null
    resetDetailWrites()
    const message = deleteSuccess.current
    deleteSuccess.current = null
    if (message !== null) {
      listWrite.succeed(message)
    }
    const removed = deletedId.current
    deletedId.current = null
    const trigger = detailTrigger.current
    detailTrigger.current = null
    if (removed === null) {
      if (createdId !== null) {
        const button = manageButtons.current.get(createdId)
        if (button !== undefined && button.isConnected) {
          button.focus()
        } else {
          headerCreateTrigger.current?.focus()
        }
      } else if (trigger !== null && trigger.isConnected) {
        trigger.focus()
      }
    } else {
      const order = detailOrder.current
      const index = order.indexOf(removed)
      const candidates =
        index === -1
          ? [...order]
          : [
              ...order.slice(index + 1),
              ...order.slice(0, index).reverse(),
            ]
      for (const id of candidates) {
        if (id === removed) {
          continue
        }
        const button = manageButtons.current.get(id)
        if (button !== undefined && button.isConnected) {
          button.focus()
          return
        }
      }
      listRegion.current?.focus()
    }
  }

  const rows = accounts.data?.entries
  const hasNextPage =
    accounts.data !== undefined && accounts.data.next_cursor !== ''
  const selectedRow = rows?.find((row) => row.id === selectedId)
  const displayedAccount =
    account.data ??
    (accountSnapshot !== null && accountSnapshot.id === selectedId
      ? accountSnapshot
      : undefined)
  const detailName = displayNameOfAccount(
    displayedAccount,
    selectedRow?.display_name ?? '',
    t,
  )

  const createHint =
    tenant === undefined
      ? t('serviceAccounts.create.hintPlatform', {
          organization: organizationName,
        })
      : t('serviceAccounts.create.hint')

  const columns: DataTableColumn<AdminServiceAccount>[] = [
    {
      id: 'displayName',
      header: t('serviceAccounts.column.displayName'),
      cellWrap: 'nowrap',
      contentMaxWidth: PRIMARY_COLUMN_MAX_WIDTH,
      cell: (row) => (
        <Typography
          variant="body2"
          noWrap
          sx={primaryColumnMaxWidthSx}
          title={row.display_name === '' ? undefined : row.display_name}
        >
          {row.display_name === ''
            ? t('common.emptyValue')
            : row.display_name}
        </Typography>
      ),
    },
    {
      id: 'identifier',
      header: t('serviceAccounts.column.identifier'),
      priority: 'medium',
      cellWrap: 'nowrap',
      cellFullValue: (row) => row.id,
      cell: (row) => (
        <Typography variant="body2">{identifierPrefix(row.id)}</Typography>
      ),
    },
    {
      id: 'status',
      header: t('serviceAccounts.column.status'),
      priority: 'high',
      cellWrap: 'nowrap',
      cell: (row) => statusTag(row.status, t),
    },
    {
      id: 'createdAt',
      header: t('serviceAccounts.column.createdAt'),
      cellWrap: 'nowrap',
      cell: (row) => formatTime(row.created_at),
    },
    {
      id: 'actions',
      align: 'right',
      header: t('serviceAccounts.column.actions'),
      cellWrap: 'nowrap',
      cell: (row) => {
        const name = row.display_name === '' ? t('common.emptyValue') : row.display_name
        return (
          <ActionButton
            ref={(element) => {
              if (element === null) {
                manageButtons.current.delete(row.id)
              } else {
                manageButtons.current.set(row.id, element)
              }
            }}
            type="button"
            size="small"
            aria-label={t('serviceAccounts.manageAria', { name })}
            aria-haspopup="dialog"
            onClick={(event) => openDetail(row.id, event.currentTarget)}
          >
            {t('serviceAccounts.manage')}
          </ActionButton>
        )
      },
    },
  ]

  return (
    <Box>
      <AdminPageHeader
        title={t('serviceAccounts.title')}
        description={
          tenant === undefined
            ? t('serviceAccounts.platformDescription', {
                organization: organizationName,
              })
            : undefined
        }
        breadcrumbs={[
          { label: t('shell.title') },
          { label: t('serviceAccounts.title') },
        ]}
        actions={
          <Box sx={{ display: 'flex', gap: 1 }}>
            {tenant === undefined && (
              <RefreshButton
                busy={pageRefresh.busy}
                writePending={listWrite.pending || detailBusy}
                label={t('common.refresh')}
                onClick={pageRefresh.refresh}
              />
            )}
            <ActionButton
              ref={headerCreateTrigger}
              type="button"
              emphasis="primary"
              size="small"
              aria-haspopup="dialog"
              onClick={(event) => openCreatePanel(event.currentTarget)}
            >
              {t('serviceAccounts.createButton')}
            </ActionButton>
          </Box>
        }
        sx={{ mb: 2 }}
      />

      <WriteFeedbackRegion outcome={listWrite.outcome} sx={{ mb: 2 }} />

      <ServiceAccountCreatePanel
        open={createOpen}
        createAccount={createAccount}
        onClose={() => setCreateOpen(false)}
        onCreated={accountCreated}
        onExited={createPanelExited}
        hint={createHint}
      />

      <SectionCard flushContent>
        <Box
          ref={listRegion}
          tabIndex={-1}
          role="group"
          aria-label={t('serviceAccounts.listRegion')}
        >
          <AdminAsyncSection
            pending={accounts.isPending && rows === undefined}
            payload={rows}
            error={accounts.error}
            refreshing={accounts.isFetching}
            empty={false}
            headingLevel="h2"
            loading={
              <ListSkeleton
                label={t('serviceAccounts.loading')}
                rows={[
                  <Skeleton key="a" variant="text" width="58%" />,
                  <Skeleton key="b" variant="text" width="46%" />,
                ]}
              />
            }
            errorState={{
              title: t('serviceAccounts.error.title'),
              description: t('serviceAccounts.error.description'),
              retryLabel: t('serviceAccounts.retry'),
              onRetry: () => void accounts.refetch(),
            }}
          >
            {(settled) => (
              <DataTable
                rows={settled}
                columns={columns}
                rowKey={(row) => row.id}
                pinLastColumn
                rowVerticalAlign="top"
                emptyTitle={t('serviceAccounts.empty.title')}
                emptyDescription={
                  tenant === undefined
                    ? t('serviceAccounts.empty.descriptionPlatform')
                    : t('serviceAccounts.empty.description')
                }
                emptyHeadingLevel="h2"
                emptyAction={
                  <ActionButton
                    type="button"
                    aria-haspopup="dialog"
                    onClick={(event) => openCreatePanel(event.currentTarget)}
                  >
                    {t('serviceAccounts.createButton')}
                  </ActionButton>
                }
              />
            )}
          </AdminAsyncSection>
        </Box>
        <TablePager
          count={-1}
          page={page}
          rowsPerPage={PAGE_SIZE}
          rowsPerPageOptions={[PAGE_SIZE]}
          onPageChange={(nextPage) => changePage(nextPage)}
          onRowsPerPageChange={() => undefined}
          hasNext={hasNextPage}
          rowsOnPage={rows?.length}
          unavailable={listWrite.pending}
          reading={accounts.isFetching}
        />
      </SectionCard>

      <SidePanel
        open={detailOpen}
        size="wide"
        title={detailName}
        busy={detailBusy}
        closeLabel={t('serviceAccounts.detail.closeAria', { name: detailName })}
        onClose={requestDetailClose}
        onExited={detailExited}
      >
        {selectedId !== '' && (
          <>
            <WriteFeedbackRegion outcome={detailNotice.outcome} sx={{ mb: 2 }} />

            <AdminAsyncSection
              pending={account.isPending && displayedAccount === undefined}
              payload={displayedAccount}
              error={account.error}
              refreshing={account.isFetching}
              empty={false}
              headingLevel="h3"
              loading={
                <ListSkeleton
                  label={t('serviceAccounts.detail.loading')}
                  rows={[
                    <Skeleton key="a" variant="text" width="42%" />,
                    <Skeleton key="b" variant="text" width="34%" />,
                  ]}
                />
              }
              errorState={{
                title: t('serviceAccounts.detail.error.title'),
                description: t('serviceAccounts.detail.error.description'),
                retryLabel: t('serviceAccounts.detail.retry'),
                onRetry: () => void account.refetch(),
              }}
              notFoundState={{
                title: t('detail.notFound.title'),
                description: t('detail.notFound.description'),
                retryLabel: t('serviceAccounts.detail.retry'),
                onRetry: () => void account.refetch(),
              }}
            >
              {(settled) => (
                <Box component="dl" sx={{ margin: 0, mb: 2 }}>
                  <DefinitionRow
                    label={t('serviceAccounts.detail.identifierLabel')}
                    value={
                      <Box
                        component="span"
                        sx={{
                          display: 'inline-flex',
                          flexWrap: 'wrap',
                          alignItems: 'center',
                          columnGap: 1,
                          rowGap: 0.5,
                          minWidth: 0,
                        }}
                      >
                        <Box
                          component="span"
                          sx={(theme) => ({
                            fontFamily: theme.typography.fontFamilyMono,
                            wordBreak: 'break-all',
                          })}
                        >
                          {settled.id}
                        </Box>
                        <CopyButton
                          value={settled.id}
                          label={t('serviceAccounts.detail.copyIdentifier')}
                          visibleLabel={t('serviceAccounts.detail.copyIdentifier')}
                        />
                      </Box>
                    }
                  />
                  <DefinitionRow
                    label={t('serviceAccounts.detail.organizationLabel')}
                    value={organizationName}
                  />
                  <DefinitionRow
                    label={t('serviceAccounts.detail.createdAtLabel')}
                    value={formatTime(settled.created_at)}
                  />
                </Box>
              )}
            </AdminAsyncSection>

            {displayedAccount !== undefined && (
              <ServiceAccountDetailWrites
                key={selectedId}
                tenant={tenant}
                account={displayedAccount}
                feedback={detailFeedback}
                confirm={confirm}
                onDeleted={accountDeleted}
                onDeleteStart={() => {
                  if (account.data !== undefined) {
                    setAccountSnapshot(account.data)
                  }
                  setDeleteInFlight(true)
                }}
                onDeleteFailed={() => setDeleteInFlight(false)}
              >
                {rolesPresent && (
                  <ServiceAccountRolesSection
                    tenant={tenant}
                    accountId={selectedId}
                    accountName={displayNameOfAccount(displayedAccount, '', t)}
                    feedback={rolesWrite}
                  />
                )}
                <Box ref={secretsSectionRef}>
                  <ServiceAccountSecretsSection
                    operations={operations}
                    accountId={selectedId}
                    accountName={displayNameOfAccount(displayedAccount, '', t)}
                    feedback={secretsWrite}
                    oneTimeSecret={oneTimeSecret}
                    onIssued={setOneTimeSecret}
                    onCloseOneTime={requestOneTimeClose}
                    readEnabled={!deleteInFlight && !deleteLanded}
                  />
                </Box>
              </ServiceAccountDetailWrites>
            )}
          </>
        )}
      </SidePanel>

      <PendingConfirmDialog state={confirm} cancelLabel={t('common.cancel')} />

      <ConfirmDialog
        open={discardSecretSource !== null}
        initialFocus="cancel"
        title={t('serviceAccounts.secrets.discardTitle')}
        message={t('serviceAccounts.secrets.discardMessage')}
        confirmLabel={t('serviceAccounts.secrets.discardConfirm')}
        cancelLabel={t('serviceAccounts.secrets.discardCancel')}
        onConfirm={() => {
          const fromDetail = discardSecretSource === 'detail'
          setDiscardSecretSource(null)
          setOneTimeSecret(null)
          if (fromDetail) {
            setDetailOpen(false)
          } else {
            setFocusSecretsAfterDiscard(true)
          }
        }}
        onCancel={() => setDiscardSecretSource(null)}
      />
    </Box>
  )
}
