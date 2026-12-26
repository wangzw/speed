/**
 * Service accounts: one shared page for platform mode (the system tenant) and
 * tenant mode (the host's current organization), with the list, create panel
 * and detail writes.
 */

import { useEffect, useMemo, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import Box from '@mui/material/Box'
import Skeleton from '@mui/material/Skeleton'
import TextField from '@mui/material/TextField'
import Typography from '@mui/material/Typography'
import { useForm } from 'react-hook-form'
import type { SubmitHandler } from 'react-hook-form'
import type { UseMutationResult } from '@tanstack/react-query'
import { useStepUpGate } from '@speed/auth-core'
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
import { AdminPageHeader } from './internal/page-header.js'
import { useAdminHasFeature } from './internal/features.js'
import { useAdminSession } from './internal/session.js'
import { StepUpChallenge } from './internal/step-up-challenge.js'
import { useAdminUiTranslation } from './internal/translation.js'
import { WriteFeedbackRegion } from './internal/write-feedback.js'
import { useServiceAccountOperations } from './internal/service-account-operations.js'
import { ServiceAccountRolesSection } from './internal/service-account-roles.js'
import { ServiceAccountSecretsSection } from './internal/service-account-secrets.js'
import type { ServiceAccountSecretNotice } from './internal/service-account-secrets.js'
import type {
  AdminCreateServiceAccountInput,
  AdminServiceAccount,
} from './operations.js'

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
}: {
  readonly form: ReturnType<typeof useForm<CreateFields>>
  readonly feedback: WriteFeedback
  readonly createAccount: UseMutationResult<
    AdminServiceAccount,
    unknown,
    AdminCreateServiceAccountInput
  >
  readonly onCreated: (created: AdminServiceAccount) => void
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
        size="wide"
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
        />
      </SidePanel>
      <ConfirmDialog
        open={discardOpen}
        title={t('serviceAccounts.create.discardTitle')}
        message={t('serviceAccounts.create.discardMessage')}
        confirmLabel={t('serviceAccounts.create.discardConfirm')}
        cancelLabel={t('common.cancel')}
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
      <Box sx={{ mt: 2 }}>
        <Typography component="h3" variant="subtitle1" sx={{ mb: 1 }}>
          {t('serviceAccounts.name.title')}
        </Typography>
        <Box
          sx={{
            display: 'flex',
            flexWrap: 'wrap',
            alignItems: 'flex-end',
            columnGap: 2,
            rowGap: 1,
          }}
        >
          <TextField
            size="small"
            value={displayName}
            onChange={(event) => setDisplayName(event.target.value)}
            label={t('serviceAccounts.name.label')}
            slotProps={{ input: { readOnly: feedback.name.pending } }}
          />
          <ActionButton
            type="button"
            busy={feedback.name.pending}
            unavailable={trimmedName === '' || nameUnchanged}
            unavailableReason={t('serviceAccounts.name.unavailable')}
            onClick={() => saveName()}
          >
            {t('serviceAccounts.name.submit')}
          </ActionButton>
        </Box>
        <WriteFeedbackRegion outcome={feedback.name.outcome} />
      </Box>

      <Box sx={{ mt: 2 }}>
        <Typography component="h3" variant="subtitle1" sx={{ mb: 1 }}>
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
          <Typography variant="body2">
            {statusLabel(currentStatus, t)}
          </Typography>
          <ActionButton
            type="button"
            busy={feedback.status.pending}
            onClick={() => void writeStatus(nextStatus)}
          >
            {statusSubmitLabel}
          </ActionButton>
        </Box>
        <WriteFeedbackRegion outcome={feedback.status.outcome} />
      </Box>

      {children}

      <Box sx={{ mt: 2 }}>
        <Typography component="h3" variant="subtitle1" sx={{ mb: 1 }}>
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
export function ServiceAccountsPage({
  tenant,
}: ServiceAccountsPageProps = {}) {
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
  const [discardSecretOpen, setDiscardSecretOpen] = useState(false)
  const [accountSnapshot, setAccountSnapshot] = useState<AdminServiceAccount | null>(null)
  const [deleteInFlight, setDeleteInFlight] = useState(false)
  const [deleteLanded, setDeleteLanded] = useState(false)
  const [pendingDeleteClose, setPendingDeleteClose] = useState(false)
  const createTrigger = useRef<HTMLButtonElement | null>(null)
  const detailTrigger = useRef<HTMLButtonElement | null>(null)
  const detailOrder = useRef<readonly string[]>([])
  const deletedId = useRef<string | null>(null)
  const manageButtons = useRef(new Map<string, HTMLButtonElement>())
  const listRegion = useRef<HTMLDivElement | null>(null)
  const createSuccess = useRef<string | null>(null)
  const deleteSuccess = useRef<string | null>(null)

  const listWrite = useWriteFeedback()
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

  function openDetail(id: string, trigger: HTMLButtonElement): void {
    detailTrigger.current = trigger
    setOneTimeSecret(null)
    setAccountSnapshot(null)
    setDeleteInFlight(false)
    setDeleteLanded(false)
    setPendingDeleteClose(false)
    nameWrite.reset()
    statusWrite.reset()
    rolesWrite.reset()
    secretsWrite.reset()
    deleteWrite.reset()
    detailOrder.current = (accounts.data?.entries ?? []).map((row) => row.id)
    setSelectedId(id)
    setDetailOpen(true)
  }

  function accountCreated(created: AdminServiceAccount): void {
    createSuccess.current = t('serviceAccounts.create.created', {
      name: created.display_name,
    })
    setCreateOpen(false)
  }

  function createPanelExited(): void {
    const message = createSuccess.current
    createSuccess.current = null
    if (message !== null) {
      listWrite.succeed(message)
    }
    const trigger = createTrigger.current
    createTrigger.current = null
    if (trigger !== null && trigger.isConnected) {
      trigger.focus()
    }
  }

  function requestDetailClose(): void {
    if (oneTimeSecret !== null) {
      setDiscardSecretOpen(true)
      return
    }
    setDetailOpen(false)
  }

  function accountDeleted(name: string): void {
    deleteSuccess.current = t('serviceAccounts.delete.saved', { name })
    deletedId.current = selectedId
    setOneTimeSecret(null)
    setDeleteInFlight(false)
    setDeleteLanded(true)
    setPendingDeleteClose(true)
  }

  function detailExited(): void {
    setSelectedId('')
    nameWrite.reset()
    statusWrite.reset()
    rolesWrite.reset()
    secretsWrite.reset()
    deleteWrite.reset()
    setOneTimeSecret(null)
    setAccountSnapshot(null)
    setDeleteInFlight(false)
    setDeleteLanded(false)
    setPendingDeleteClose(false)
    const message = deleteSuccess.current
    deleteSuccess.current = null
    if (message !== null) {
      listWrite.succeed(message)
    }
    const removed = deletedId.current
    deletedId.current = null
    const trigger = detailTrigger.current
    detailTrigger.current = null
    if (removed === null && trigger !== null && trigger.isConnected) {
      trigger.focus()
    } else if (removed !== null) {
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

  const columns: DataTableColumn<AdminServiceAccount>[] = [
    {
      id: 'displayName',
      header: t('serviceAccounts.column.displayName'),
      cellWrap: 'nowrap',
      cellFullValue: (row) => row.display_name,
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
      id: 'status',
      header: t('serviceAccounts.column.status'),
      priority: 'high',
      cellWrap: 'nowrap',
      cell: (row) => statusLabel(row.status, t),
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
              type="button"
              emphasis="primary"
              size="small"
              aria-haspopup="dialog"
              onClick={(event) => {
                createTrigger.current = event.currentTarget
                setCreateOpen(true)
              }}
            >
              {t('serviceAccounts.createButton')}
            </ActionButton>
          </Box>
        }
        sx={{ mb: 2 }}
      />

      <ServiceAccountCreatePanel
        open={createOpen}
        createAccount={createAccount}
        onClose={() => setCreateOpen(false)}
        onCreated={accountCreated}
        onExited={createPanelExited}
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
            empty={rows !== undefined && rows.length === 0}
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
            emptyState={{
              title: t('serviceAccounts.empty.title'),
              description: t('serviceAccounts.empty.description'),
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
                emptyDescription={t('serviceAccounts.empty.description')}
                emptyHeadingLevel="h2"
              />
            )}
          </AdminAsyncSection>
        </Box>
      </SectionCard>

      <Box sx={{ mt: 2 }}>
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
      </Box>

      <WriteFeedbackRegion outcome={listWrite.outcome} sx={{ mb: 2 }} />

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
              {(settled) => {
                const organization =
                  tenant ?? (settled.tenant === '' ? t('common.emptyValue') : settled.tenant)
                return (
                  <Box sx={{ mb: 2 }}>
                    <Box
                      sx={{
                        display: 'flex',
                        flexWrap: 'wrap',
                        alignItems: 'center',
                        columnGap: 1,
                        rowGap: 0.5,
                        mb: 0.5,
                      }}
                    >
                      <Typography variant="body2">
                        {t('serviceAccounts.detail.identifierLabel')}
                      </Typography>
                      <Typography
                        variant="body2"
                        sx={(theme) => ({
                          fontFamily: theme.typography.fontFamilyMono,
                          wordBreak: 'break-all',
                        })}
                      >
                        {settled.id}
                      </Typography>
                      <CopyButton
                        value={settled.id}
                        label={t('serviceAccounts.detail.copyIdentifier')}
                        visibleLabel={t('serviceAccounts.detail.copyIdentifier')}
                      />
                    </Box>
                    <Typography variant="body2">
                      {t('serviceAccounts.detail.line', {
                        label: t('serviceAccounts.detail.organizationLabel'),
                        value: organization,
                      })}
                    </Typography>
                    <Typography variant="body2">
                      {t('serviceAccounts.detail.line', {
                        label: t('serviceAccounts.detail.createdAtLabel'),
                        value: formatTime(settled.created_at),
                      })}
                    </Typography>
                  </Box>
                )
              }}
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
                <ServiceAccountSecretsSection
                  operations={operations}
                  accountId={selectedId}
                  accountName={displayNameOfAccount(displayedAccount, '', t)}
                  feedback={secretsWrite}
                  oneTimeSecret={oneTimeSecret}
                  onIssued={setOneTimeSecret}
                  onCloseOneTime={() => setOneTimeSecret(null)}
                  readEnabled={!deleteInFlight && !deleteLanded}
                />
              </ServiceAccountDetailWrites>
            )}
          </>
        )}
      </SidePanel>

      <PendingConfirmDialog state={confirm} cancelLabel={t('common.cancel')} />

      <ConfirmDialog
        open={discardSecretOpen}
        title={t('serviceAccounts.secrets.discardTitle')}
        message={t('serviceAccounts.secrets.discardMessage')}
        confirmLabel={t('serviceAccounts.secrets.discardConfirm')}
        cancelLabel={t('common.cancel')}
        onConfirm={() => {
          setDiscardSecretOpen(false)
          setOneTimeSecret(null)
          setDetailOpen(false)
        }}
        onCancel={() => setDiscardSecretOpen(false)}
      />
    </Box>
  )
}
