import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { ReactNode, Ref } from 'react'
import Box from '@mui/material/Box'
import Button from '@mui/material/Button'
import Checkbox from '@mui/material/Checkbox'
import Chip from '@mui/material/Chip'
import Divider from '@mui/material/Divider'
import FormControlLabel from '@mui/material/FormControlLabel'
import MenuItem from '@mui/material/MenuItem'
import Skeleton from '@mui/material/Skeleton'
import TextField from '@mui/material/TextField'
import Typography from '@mui/material/Typography'
import { useForm } from 'react-hook-form'
import type { SubmitHandler, UseFormReturn } from 'react-hook-form'
import type { UseMutationResult } from '@tanstack/react-query'
import { useAuthState, useStepUpGate } from '@speed/auth-core'
import {
  ActionButton,
  ConfirmDialog,
  DataTable,
  FormField,
  FormLayout,
  ListSkeleton,
  LONG_TEXT_COLUMN_MAX_WIDTH,
  PRIMARY_COLUMN_MAX_WIDTH,
  RefreshButton,
  SectionCard,
  SidePanel,
  TablePager,
  errorCodeOf,
  pageRefreshRead,
  primaryColumnMaxWidthSx,
  useFormatInstant,
  useActivationGuard,
  useInertSelectMenu,
  usePageRefresh,
  useWriteFeedback,
} from '@speed/ui-kit'
import type {
  DataTableColumn,
  DataTableColumnPriority,
  WriteFeedback,
} from '@speed/ui-kit'
import { AccountAttributesEditor } from './internal/account-attributes.js'
import { AdminAsyncSection } from './internal/async-section.js'
import {
  accountIdentityValue,
  accountLabel,
  accountNotice,
  accountUsername,
  type AccountIdentityValue,
} from './internal/account-identity.js'
import {
  PendingConfirmDialog,
  usePendingConfirm,
  type PendingConfirmState,
} from './internal/confirm.js'
import { useAdminHasFeature } from './internal/features.js'
import { FilterRow } from './internal/filter-row.js'
import {
  identifierPrefix,
  MIN_IDENTIFIER_PREFIX_CHARS,
} from './internal/identifier-prefix.js'
import { MarkedIdentity } from './internal/service-account-marker.js'
import { useAdminSession } from './internal/session.js'
import { StatusTag, type StatusTone } from './internal/status-tag.js'
import { StepUpChallenge } from './internal/step-up-challenge.js'
import { useAdminUiTranslation } from './internal/translation.js'
import { WriteFeedbackRegion } from './internal/write-feedback.js'
import { useAdminOperations } from './operations.js'
import { ADMIN_UI_NAMESPACE } from './resources.js'
import { AdminPageHeader } from './internal/page-header.js'
import type {
  AdminAccount,
  AdminAccountSession,
  AdminAccountFactor,
  AdminCreateAccountInput,
} from './operations.js'

const ACCOUNT_STATUSES = new Set<string>(['active', 'disabled', 'deleted'])

const IDENTIFIER_KINDS = ['username', 'email', 'phone'] as const
type IdentifierKind = (typeof IDENTIFIER_KINDS)[number]

const ACCOUNT_KINDS = ['user', 'service'] as const

const FILTER_STATUSES = ['active', 'disabled', 'deleted'] as const

const ACCOUNTS_PAGE_SIZE = 100

// The identity cell's cap plus the cell's horizontal padding: a fixed width
// keeps a shorter name from narrowing the column and moving the status column.
const IDENTITY_COLUMN_WIDTH = PRIMARY_COLUMN_MAX_WIDTH.fromMd + 32

interface AccountDetailFeedback {
  readonly status: WriteFeedback
  readonly mfa: WriteFeedback
  readonly patch: WriteFeedback
  readonly password: WriteFeedback
  readonly addIdentifier: WriteFeedback
  readonly removeIdentifier: WriteFeedback
  readonly resetMfa: WriteFeedback
}

function DetailSection({
  title,
  headingRef,
  children,
}: {
  readonly title: string
  readonly headingRef?: Ref<HTMLHeadingElement>
  readonly children: ReactNode
}) {
  const headingId = useId()
  return (
    <>
      <Divider sx={{ my: 2 }} />
      <Box component="section" aria-labelledby={headingId}>
        <Typography
          id={headingId}
          ref={headingRef}
          component="h3"
          variant="subtitle1"
          {...(headingRef === undefined ? {} : { tabIndex: -1 })}
          sx={(theme) => ({
            mb: 1,
            fontWeight: theme.typography.fontWeightBold,
          })}
        >
          {title}
        </Typography>
        {children}
      </Box>
    </>
  )
}

/** Focus on the body or a detached node also counts as caused by the removal. */
function focusFellWithRow(removed: HTMLElement | null): boolean {
  const active = document.activeElement
  if (active === null || active === document.body) {
    return true
  }
  if (!(active instanceof HTMLElement) || !active.isConnected) {
    return true
  }
  return removed !== null && removed.contains(active)
}

function statusLabel(status: string, t: (key: string) => string): string {
  return ACCOUNT_STATUSES.has(status)
    ? t(`accounts.status.${status}`)
    : t('accounts.status.other')
}

function closedSetLabel(
  prefix: string,
  value: string,
  t: (key: string) => string,
  i18n: { exists: (key: string, options?: { ns?: string }) => boolean },
): string {
  const key = `${prefix}.${value}`
  return i18n.exists(key, { ns: ADMIN_UI_NAMESPACE }) ? t(key) : value
}

function factorStatusTone(status: string): StatusTone {
  if (status === 'pending') {
    return 'info'
  }
  return status === 'active' ? 'success' : 'default'
}

interface RetainedAccounts {
  readonly order: readonly string[]
  readonly accounts: ReadonlyMap<string, AdminAccount>
}

function emptyRetainedAccounts(): RetainedAccounts {
  return { order: [], accounts: new Map() }
}

function withRetainedAccounts(
  rows: readonly AdminAccount[],
  retained: RetainedAccounts,
): readonly AdminAccount[] {
  if (retained.accounts.size === 0) {
    return rows
  }
  const result = [...rows]
  const present = new Set(result.map((row) => row.id))
  for (const id of retained.order) {
    if (present.has(id)) {
      continue
    }
    const account = retained.accounts.get(id)
    if (account === undefined) {
      continue
    }
    const orderIndex = retained.order.indexOf(id)
    let inserted = false
    for (let index = orderIndex + 1; index < retained.order.length; index += 1) {
      const neighbour = retained.order[index]
      if (neighbour === undefined || !present.has(neighbour)) {
        continue
      }
      const nextIndex = result.findIndex((row) => row.id === neighbour)
      if (nextIndex !== -1) {
        result.splice(nextIndex, 0, account)
        present.add(id)
        inserted = true
        break
      }
    }
    if (inserted) {
      continue
    }
    for (let index = orderIndex - 1; index >= 0; index -= 1) {
      const neighbour = retained.order[index]
      if (neighbour === undefined || !present.has(neighbour)) {
        continue
      }
      const previousIndex = result.findIndex((row) => row.id === neighbour)
      if (previousIndex !== -1) {
        result.splice(previousIndex + 1, 0, account)
        present.add(id)
        inserted = true
        break
      }
    }
    if (inserted) {
      continue
    }
    const insertAt =
      orderIndex < 0 ? result.length : Math.min(orderIndex, result.length)
    result.splice(insertAt, 0, account)
    present.add(id)
  }
  return result
}

function AccountIdentityCell({ account }: { readonly account: AdminAccount }) {
  const { t } = useAdminUiTranslation()
  const displayName =
    account.display_name === '' ? undefined : account.display_name
  const username = accountUsername(account.identifiers)
  const primary = displayName ?? username
  const secondary =
    displayName !== undefined && username !== undefined ? username : undefined
  const inactive =
    account.status === 'disabled' || account.status === 'deleted'
  return (
    <Box
      sx={{
        display: 'flex',
        flexDirection: 'column',
        alignItems: 'stretch',
        minWidth: 0,
        '& > span': { minWidth: 0, maxWidth: '100%' },
        '& > span > span:not(.MuiChip-root)': { minWidth: 0 },
      }}
    >
      <MarkedIdentity
        marked={account.kind === 'service'}
        content={
          <Typography
            component="span"
            variant="body2"
            noWrap
            title={primary}
            sx={{
              display: 'block',
              minWidth: 0,
              ...(inactive ? { color: 'text.secondary' } : {}),
            }}
          >
            {primary ?? t('common.accountUnavailable')}
          </Typography>
        }
      />
      {secondary !== undefined && (
        <Typography
          component="span"
          variant="caption"
          noWrap
          title={secondary}
          sx={{
            display: 'block',
            minWidth: 0,
            color: 'text.secondary',
          }}
        >
          {secondary}
        </Typography>
      )}
    </Box>
  )
}

/** A host-supplied list column inserted before the row-actions column; its
 * priority decides when a narrow container sheds it. */
export type AccountsPageExtraColumn = DataTableColumn<AdminAccount> & {
  readonly priority: DataTableColumnPriority
}

/** One account attribute the host offers as a plain text field. */
export interface AccountsPageAttributeField {
  /** The attribute's key in the account's attribute map. */
  readonly key: string
  /** The field's visible label. */
  readonly label: ReactNode
}

/** Props for AccountsPage: optional host columns and attribute fields. */
export interface AccountsPageProps {
  /** Host columns inserted before the row-actions column. */
  readonly extraColumns?: readonly AccountsPageExtraColumn[]
  /** Host-declared attribute fields replacing the raw-JSON editor; undeclared
   * keys an edited account already carries are preserved. */
  readonly attributeFields?: readonly AccountsPageAttributeField[]
}

/** AccountsPage lists, creates and edits platform accounts and their
 * factors and sessions. */
export function AccountsPage({
  extraColumns,
  attributeFields,
}: AccountsPageProps = {}) {
  const { t, i18n } = useAdminUiTranslation()
  const formatTime = useFormatInstant()
  const operations = useAdminOperations()
  const confirm = usePendingConfirm()
  const session = useAdminSession()
  const auth = useAuthState()
  const selfAccount = auth.principal?.account_id
  const hasFeature = useAdminHasFeature()
  const factorsPresent = hasFeature('authn.admin.factors')
  const sessionsPresent = hasFeature('authn.admin.sessions')
  const gate = useStepUpGate<() => void>(
    (retry) => retry(),
    (error) => session !== null && session.isStepUpShortfall(error),
  )

  const identifierKindMenu = useInertSelectMenu()
  const statusFilterMenu = useInertSelectMenu()
  const accountKindFilterMenu = useInertSelectMenu()
  const [identifierDraft, setIdentifierDraft] = useState('')
  const [identifier, setIdentifier] = useState('')
  const [identifierInvalid, setIdentifierInvalid] = useState(false)
  const [kindDraft, setKindDraft] = useState<IdentifierKind>('username')
  const [identifierKind, setIdentifierKind] = useState<IdentifierKind>('username')
  const [displayNameDraft, setDisplayNameDraft] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [statusDraft, setStatusDraft] = useState('')
  const [status, setStatus] = useState('')
  const [accountKindDraft, setAccountKindDraft] = useState('')
  const [accountKind, setAccountKind] = useState('')
  const [cursors, setCursors] = useState<readonly string[]>([''])
  const [page, setPage] = useState(0)
  const [selectedId, setSelectedId] = useState('')
  const [detailOpen, setDetailOpen] = useState(false)
  const [createOpen, setCreateOpen] = useState(false)
  const [retainedAccounts, setRetainedAccounts] =
    useState<RetainedAccounts>(emptyRetainedAccounts)
  const [removingIdentifier, setRemovingIdentifier] = useState<string | null>(
    null,
  )
  const [accountSnapshot, setAccountSnapshot] = useState<
    AdminAccount | undefined
  >(undefined)
  const [deleteInFlight, setDeleteInFlight] = useState(false)
  const [deleteLanded, setDeleteLanded] = useState(false)
  const [pendingDeleteClose, setPendingDeleteClose] = useState(false)
  const identifierInput = useRef<HTMLInputElement | null>(null)
  // A discard-confirmed close unmounts the panel's own close control with it,
  // so the page restores focus to the opener once the panel has exited.
  const createTrigger = useRef<HTMLButtonElement | null>(null)
  const detailTrigger = useRef<HTMLButtonElement | null>(null)
  // Written after `onExited`: the page behind an open modal is aria-hidden,
  // so a notice written then would never be announced.
  const createSuccess = useRef<string | null>(null)
  const deleteSuccess = useRef<string | null>(null)
  const deletedId = useRef<string | null>(null)
  const deletedAccountIds = useRef(new Set<string>())
  const deleteOrder = useRef<readonly string[]>([])
  const manageButtons = useRef(new Map<string, HTMLButtonElement>())
  const listRegion = useRef<HTMLDivElement | null>(null)

  function clearRetainedAccounts(): void {
    deletedAccountIds.current.clear()
    setRetainedAccounts(emptyRetainedAccounts())
  }

  const sessionButtons = useRef(new Map<string, HTMLButtonElement>())
  const [revokingSessionId, setRevokingSessionId] = useState<string | null>(
    null,
  )
  const sessionRevokeFocus = useRef<{
    readonly id: string
    readonly order: readonly string[]
    readonly row: HTMLElement | null
  } | null>(null)
  const sessionsHeading = useRef<HTMLHeadingElement | null>(null)

  const listWrite = useWriteFeedback()
  const detailStatusWrite = useWriteFeedback()
  const detailMfaWrite = useWriteFeedback()
  const detailPatchWrite = useWriteFeedback()
  const detailPasswordWrite = useWriteFeedback()
  const detailAddIdentifierWrite = useWriteFeedback()
  const detailIdentifierRemoveWrite = useWriteFeedback()
  const detailResetMfaWrite = useWriteFeedback()
  const detailRevokeSessionsWrite = useWriteFeedback()
  const detailDeleteWrite = useWriteFeedback()
  const detailSessionWrite = useWriteFeedback()

  const cursor = cursors[page] ?? ''
  const accountParams = useMemo(
    () => ({
      ...(identifier === ''
        ? {}
        : { identifier_prefix: identifier, identifier_kind: identifierKind }),
      ...(displayName === '' ? {} : { display_name_prefix: displayName }),
      ...(status === '' ? {} : { status }),
      ...(accountKind === '' ? {} : { kind: accountKind }),
      ...(cursor === '' ? {} : { after: cursor }),
      limit: ACCOUNTS_PAGE_SIZE,
    }),
    [identifier, identifierKind, displayName, status, accountKind, cursor],
  )
  const accounts = operations.useAccounts(accountParams)
  const rows = accounts.data?.accounts
  const displayRows = useMemo(
    () =>
      rows === undefined
        ? undefined
        : withRetainedAccounts(rows, retainedAccounts),
    [rows, retainedAccounts],
  )
  // Keyed by the applied filters so a filter change drops the recorded
  // direction; the cursor and page size stay out of the key.
  const pagerScope = JSON.stringify(accountParams, (field, value) =>
    field === 'after' || field === 'limit' ? undefined : value,
  )

  function changePage(nextPage: number): void {
    if (listWrite.pending) {
      return
    }
    if (nextPage === page - 1 && page > 0) {
      listWrite.reset()
      clearRetainedAccounts()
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
    clearRetainedAccounts()
    setCursors((previous) => {
      const grown = [...previous]
      grown[page + 1] = nextCursor
      return grown
    })
    setPage(nextPage)
  }

  function applyFilters(): void {
    const nextIdentifier = identifierDraft.trim()
    if (
      nextIdentifier !== '' &&
      nextIdentifier.length < MIN_IDENTIFIER_PREFIX_CHARS
    ) {
      setIdentifierInvalid(true)
      identifierInput.current?.focus()
      return
    }
    setIdentifierInvalid(false)
    listWrite.reset()
    clearRetainedAccounts()
    setIdentifier(nextIdentifier)
    setIdentifierKind(kindDraft)
    setDisplayName(displayNameDraft.trim())
    setStatus(statusDraft)
    setAccountKind(accountKindDraft)
    setCursors([''])
    setPage(0)
  }

  function clearFilters(): void {
    listWrite.reset()
    identifierInput.current?.focus()
    setIdentifierInvalid(false)
    setIdentifierDraft('')
    setIdentifier('')
    setKindDraft('username')
    setIdentifierKind('username')
    setDisplayNameDraft('')
    setDisplayName('')
    setStatusDraft('')
    setStatus('')
    setAccountKindDraft('')
    setAccountKind('')
    setCursors([''])
    setPage(0)
    clearRetainedAccounts()
  }

  const account = operations.useAccount({
    id: selectedId === '' || deleteInFlight || deleteLanded ? undefined : selectedId,
  })
  useEffect(() => {
    if (account.data !== undefined) {
      setAccountSnapshot(account.data)
    }
  }, [account.data])
  const displayedAccount = account.data ?? accountSnapshot
  const selectedRow =
    accounts.data?.accounts.find((row) => row.id === selectedId) ??
    retainedAccounts.accounts.get(selectedId)
  const selectedKind = displayedAccount?.kind ?? selectedRow?.kind
  const userWritesAllowed =
    selectedKind !== undefined && selectedKind !== 'service'
  const selectedIdentity: AccountIdentityValue =
    displayedAccount !== undefined
      ? accountIdentityValue(displayedAccount)
      : selectedRow !== undefined
        ? accountIdentityValue(selectedRow)
        : { name: undefined, username: undefined }
  const sessions = operations.useAccountSessions({
    id: selectedId === '' || !sessionsPresent ? undefined : selectedId,
  })
  const sessionsIncludeCurrent =
    sessions.data?.some((row) => row.current === true) ?? false

  const deleteAccount = operations.useDeleteAccount()
  const resetMFA = operations.useResetMFA()
  const revokeSessions = operations.useRevokeAccountSessions()
  const revokeSession = operations.useRevokeSession()
  const removeIdentifier = operations.useRemoveIdentifier()

  const pageRefresh = usePageRefresh(
    [pageRefreshRead('accounts', accounts)],
    () => {
      listWrite.reset()
      clearRetainedAccounts()
    },
  )

  const detailFeedback: AccountDetailFeedback = {
    status: detailStatusWrite,
    mfa: detailMfaWrite,
    patch: detailPatchWrite,
    password: detailPasswordWrite,
    addIdentifier: detailAddIdentifierWrite,
    removeIdentifier: detailIdentifierRemoveWrite,
    resetMfa: detailResetMfaWrite,
  }

  const detailBusy =
    detailStatusWrite.pending ||
    detailMfaWrite.pending ||
    detailPatchWrite.pending ||
    detailPasswordWrite.pending ||
    detailAddIdentifierWrite.pending ||
    detailIdentifierRemoveWrite.pending ||
    detailResetMfaWrite.pending ||
    detailRevokeSessionsWrite.pending ||
    detailDeleteWrite.pending ||
    detailSessionWrite.pending
  const otherDetailWritesPending =
    detailBusy && !detailDeleteWrite.pending

  useEffect(() => {
    if (!detailIdentifierRemoveWrite.pending) {
      setRemovingIdentifier(null)
    }
  }, [detailIdentifierRemoveWrite.pending])

  useEffect(() => {
    if (pendingDeleteClose && !detailBusy) {
      setPendingDeleteClose(false)
      setDetailOpen(false)
    }
  }, [pendingDeleteClose, detailBusy])

  function openDetail(id: string): void {
    setAccountSnapshot(undefined)
    setDeleteInFlight(false)
    setDeleteLanded(false)
    setPendingDeleteClose(false)
    setSelectedId(id)
    setDetailOpen(true)
  }

  function requestDetailClose(): void {
    setDetailOpen(false)
  }

  function detailExited(): void {
    setSelectedId('')
    setAccountSnapshot(undefined)
    setDeleteInFlight(false)
    setDeleteLanded(false)
    setPendingDeleteClose(false)
    detailStatusWrite.reset()
    detailMfaWrite.reset()
    detailPatchWrite.reset()
    detailPasswordWrite.reset()
    detailAddIdentifierWrite.reset()
    detailIdentifierRemoveWrite.reset()
    detailResetMfaWrite.reset()
    detailRevokeSessionsWrite.reset()
    detailDeleteWrite.reset()
    detailSessionWrite.reset()
    setRemovingIdentifier(null)
    sessionRevokeFocus.current = null
    setRevokingSessionId(null)
    const message = deleteSuccess.current
    deleteSuccess.current = null
    if (message !== null) {
      listWrite.succeed(message)
    }
    const removed = deletedId.current
    deletedId.current = null
    const trigger = detailTrigger.current
    detailTrigger.current = null
    if (removed !== null) {
      const order = deleteOrder.current
      deleteOrder.current = []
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
      return
    }
    if (trigger !== null && trigger.isConnected) {
      trigger.focus()
    }
  }

  function accountCreated(created: AdminAccount): void {
    createSuccess.current = accountNotice(
      t,
      { named: 'accounts.created', unnamed: 'accounts.createdUnnamed' },
      accountIdentityValue(created),
    )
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

  function deleteSelected(): Promise<void> {
    const id = selectedId
    const identity = selectedIdentity
    const order = (displayRows ?? []).map((row) => row.id)
    setDeleteInFlight(true)
    deleteOrder.current = order
    if (account.data !== undefined) {
      setAccountSnapshot(account.data)
    }
    return detailDeleteWrite.run(async () => {
      try {
        await deleteAccount.mutateAsync({ id })
      } catch (error) {
        setDeleteInFlight(false)
        if (gate.intercept(error, () => void deleteSelected())) {
          return null
        }
        throw error
      }
      deletedAccountIds.current.add(id)
      setRetainedAccounts((current) => {
        if (!current.accounts.has(id)) {
          return current
        }
        const accounts = new Map(current.accounts)
        accounts.delete(id)
        return { order: current.order, accounts }
      })
      deletedId.current = id
      deleteSuccess.current = accountNotice(
        t,
        { named: 'accounts.deleted', unnamed: 'accounts.deletedUnnamed' },
        identity,
      )
      setDeleteInFlight(false)
      setDeleteLanded(true)
      setPendingDeleteClose(true)
      return null
    })
  }

  function requestDelete(): void {
    if (otherDetailWritesPending) {
      return
    }
    confirm.ask({
      title: t('accounts.deleteTitle'),
      message: deleteMessageFor(displayedAccount ?? selectedRow),
      confirmLabel: t('accounts.deleteConfirm'),
      acknowledgement: t('common.acknowledgeIrreversible'),
      run: () => void deleteSelected(),
    })
  }

  function deleteMessageFor(accountView: AdminAccount | undefined): string {
    if (accountView === undefined) {
      return t('accounts.deleteMessageUnnamed')
    }
    const username = accountUsername(accountView.identifiers)
    if (accountView.display_name !== '') {
      return username === undefined
        ? t('accounts.deleteMessage', { name: accountView.display_name })
        : t('accounts.deleteMessageWithIdentifier', {
            name: accountView.display_name,
            identifier: username,
          })
    }
    return username === undefined
      ? t('accounts.deleteMessageUnnamed')
      : t('accounts.deleteMessageByIdentifier', { identifier: username })
  }

  function resetAllFactors(): Promise<void> {
    return detailResetMfaWrite.run(async () => {
      try {
        await resetMFA.mutateAsync({ id: selectedId })
      } catch (error) {
        if (gate.intercept(error, () => void resetAllFactors())) {
          return null
        }
        throw error
      }
      return accountNotice(
        t,
        { named: 'accounts.mfaReset', unnamed: 'accounts.mfaResetUnnamed' },
        selectedIdentity,
      )
    })
  }

  function revokeAllSessions(): Promise<void> {
    return detailRevokeSessionsWrite.run(async () => {
      try {
        await revokeSessions.mutateAsync({ id: selectedId })
      } catch (error) {
        if (gate.intercept(error, () => void revokeAllSessions())) {
          return null
        }
        throw error
      }
      return accountNotice(
        t,
        {
          named: 'accounts.sessionsRevoked',
          unnamed: 'accounts.sessionsRevokedUnnamed',
        },
        selectedIdentity,
      )
    })
  }

  function removeOne(
    identifierId: string,
    identifierValue: string,
  ): Promise<void> {
    setRemovingIdentifier(identifierId)
    return detailIdentifierRemoveWrite.run(async () => {
      try {
        await removeIdentifier.mutateAsync({
          id: selectedId,
          identifier: identifierId,
        })
      } catch (error) {
        if (
          gate.intercept(error, () =>
            void removeOne(identifierId, identifierValue),
          )
        ) {
          return null
        }
        throw error
      }
      return accountNotice(
        t,
        {
          named: 'accounts.identifierRemoved',
          unnamed: 'accounts.identifierRemovedUnnamed',
        },
        selectedIdentity,
        { loginIdentifier: identifierValue },
      )
    })
  }

  function revokeOneSession(row: AdminAccountSession): Promise<void> {
    setRevokingSessionId(row.id)
    sessionRevokeFocus.current = {
      id: row.id,
      order: (sessions.data ?? []).map((entry) => entry.id),
      row: sessionButtons.current.get(row.id)?.closest('tr') ?? null,
    }
    return detailSessionWrite.run(async () => {
      try {
        await revokeSession.mutateAsync({
          accountId: selectedId,
          sessionId: row.id,
        })
      } catch (error) {
        sessionRevokeFocus.current = null
        if (gate.intercept(error, () => void revokeOneSession(row))) {
          return null
        }
        throw error
      }
      return accountNotice(
        t,
        {
          named: 'accounts.sessionRevoked',
          unnamed: 'accounts.sessionRevokedUnnamed',
        },
        selectedIdentity,
        { session: row.id },
      )
    })
  }

  const columns: DataTableColumn<AdminAccount>[] = [
    {
      id: 'identity',
      header: t('accounts.column.identity'),
      width: IDENTITY_COLUMN_WIDTH,
      cellWrap: 'nowrap',
      cellFullValue: (row) => accountUsername(row.identifiers),
      contentMaxWidth: PRIMARY_COLUMN_MAX_WIDTH,
      cell: (row) => <AccountIdentityCell account={row} />,
    },
    {
      id: 'status',
      header: t('accounts.column.status'),
      priority: 'high',
      cellWrap: 'nowrap',
      cell: (row) => (
        <StatusTag
          label={statusLabel(row.status, t)}
          tone={row.status === 'active' ? 'success' : 'default'}
        />
      ),
    },
    {
      id: 'organization',
      header: t('accounts.column.organization'),
      priority: 'medium',
      cellWrap: 'wrap',
      contentMaxWidth: LONG_TEXT_COLUMN_MAX_WIDTH,
      cell: (row) => row.tenant,
    },
    {
      id: 'mfa',
      header: t('accounts.column.mfa'),
      priority: 'medium',
      cellWrap: 'nowrap',
      cell: (row) =>
        row.mfa_required ? t('accounts.mfaYes') : t('accounts.mfaNo'),
    },
    ...(extraColumns ?? []),
    {
      id: 'actions',
      align: 'right',
      header: t('accounts.column.actions'),
      cellWrap: 'nowrap',
      cell: (row) => (
        <Button
          ref={(element) => {
            if (element === null) {
              manageButtons.current.delete(row.id)
            } else {
              manageButtons.current.set(row.id, element)
            }
          }}
          type="button"
          size="small"
          variant="outlined"
          aria-label={t('accounts.manageAria', {
            name: accountLabel(t, accountIdentityValue(row)),
          })}
          aria-haspopup="dialog"
          onClick={(event) => {
            detailTrigger.current = event.currentTarget
            openDetail(row.id)
          }}
        >
          {t('accounts.manage')}
        </Button>
      ),
    },
  ]

  const sessionColumns: DataTableColumn<AdminAccountSession>[] = [
    {
      id: 'id',
      header: t('accounts.sessions.column.id'),
      priority: 'low',
      cellWrap: 'nowrap',
      cellFullValue: (row) => row.id,
      contentMaxWidth: PRIMARY_COLUMN_MAX_WIDTH,
      cell: (row) => (
        <Typography variant="body2">{identifierPrefix(row.id)}</Typography>
      ),
    },
    {
      id: 'created',
      header: t('accounts.sessions.column.created'),
      cellWrap: 'nowrap',
      cell: (row) => {
        const formatted = formatTime(row.created_at)
        return (
          <Box sx={{ display: 'flex', alignItems: 'center', columnGap: 1 }}>
            <Typography
              variant="body2"
              noWrap
              sx={primaryColumnMaxWidthSx}
              title={formatted === '' ? undefined : formatted}
            >
              {formatted}
            </Typography>
            {row.current === true && (
              <Chip
                size="small"
                variant="outlined"
                color="primary"
                label={t('accounts.sessions.current')}
                sx={{ flexShrink: 0 }}
              />
            )}
          </Box>
        )
      },
    },
    {
      id: 'kind',
      header: t('accounts.sessions.column.kind'),
      priority: 'high',
      cellWrap: 'nowrap',
      cell: (row) =>
        closedSetLabel('sessions.kind', row.kind, t, i18n),
    },
    {
      id: 'lastSeen',
      header: t('accounts.sessions.column.lastSeen'),
      priority: 'high',
      cellWrap: 'nowrap',
      cell: (row) => {
        const formatted = formatTime(row.last_seen_at)
        return (
          <Typography
            variant="body2"
            noWrap
            sx={primaryColumnMaxWidthSx}
            title={formatted === '' ? undefined : formatted}
          >
            {formatted}
          </Typography>
        )
      },
    },
    {
      id: 'state',
      header: t('accounts.sessions.column.state'),
      priority: 'high',
      cellWrap: 'nowrap',
      cell: (row) =>
        row.revoked ? (
          <StatusTag label={t('accounts.sessions.revoked')} />
        ) : (
          <StatusTag label={t('accounts.sessions.active')} tone="success" />
        ),
    },
    {
      id: 'actions',
      align: 'right',
      header: t('accounts.sessions.column.actions'),
      cellWrap: 'nowrap',
      cell: (row) => (
        <ActionButton
          ref={(element) => {
            if (element === null) {
              sessionButtons.current.delete(row.id)
            } else {
              sessionButtons.current.set(row.id, element)
            }
          }}
          type="button"
          size="small"
          tone="danger"
          aria-label={t('accounts.sessions.revokeAria', { id: row.id })}
          busy={
            detailSessionWrite.pending && revokingSessionId === row.id
          }
          unavailable={
            detailSessionWrite.pending && revokingSessionId !== row.id
          }
          onClick={() =>
            confirm.ask({
              title: t('accounts.sessions.revokeTitle'),
              message: t(
                row.current === true
                  ? 'accounts.sessions.revokeMessageCurrent'
                  : 'accounts.sessions.revokeMessage',
                { id: row.id },
              ),
              confirmLabel: t('accounts.sessions.revokeConfirm'),
              run: () => void revokeOneSession(row),
            })
          }
        >
          {t('accounts.sessions.revoke')}
        </ActionButton>
      ),
    },
  ]

  function rememberStatusRow(written: AdminAccount): void {
    if (deletedAccountIds.current.has(written.id)) {
      return
    }
    setRetainedAccounts((current) => {
      const baseOrder =
        displayRows === undefined
          ? current.order
          : displayRows.map((row) => row.id)
      const order = baseOrder.includes(written.id)
        ? baseOrder
        : [...baseOrder, written.id]
      const accounts = new Map(current.accounts)
      accounts.set(written.id, written)
      return { order, accounts }
    })
  }
  // Focus goes to the next row's revoke control, else the previous one, else
  // the section heading; a place the operator chose during the write stays.
  useLayoutEffect(() => {
    const target = sessionRevokeFocus.current
    if (target === null) {
      return
    }
    const list = sessions.data
    if (list === undefined) {
      return
    }
    const remaining = new Set(list.map((row) => row.id))
    if (remaining.has(target.id)) {
      return
    }
    sessionRevokeFocus.current = null
    if (!focusFellWithRow(target.row)) {
      return
    }
    const index = target.order.indexOf(target.id)
    const candidates =
      index === -1
        ? [...target.order]
        : [
            ...target.order.slice(index + 1),
            ...target.order.slice(0, index).reverse(),
          ]
    for (const id of candidates) {
      if (!remaining.has(id)) {
        continue
      }
      const button = sessionButtons.current.get(id)
      if (button !== undefined) {
        button.focus()
        return
      }
    }
    sessionsHeading.current?.focus()
  }, [sessions.data])
  useEffect(() => {
    if (!detailSessionWrite.pending) {
      setRevokingSessionId(null)
    }
  }, [detailSessionWrite.pending])
  const pending = accounts.isPending && rows === undefined
  const hasAppliedFilters =
    identifier !== '' ||
    displayName !== '' ||
    status !== '' ||
    accountKind !== ''
  const listEmpty =
    displayRows !== undefined && displayRows.length === 0 && page === 0
  const showFilteredEmpty = listEmpty && hasAppliedFilters
  const retainedOnlyEmpty =
    hasAppliedFilters &&
    rows !== undefined &&
    rows.length === 0 &&
    displayRows !== undefined &&
    displayRows.length > 0
  const hasNextPage =
    accounts.data !== undefined && accounts.data.next_cursor !== ''
  const detailIsSelf =
    selectedId !== '' && selfAccount !== undefined && selfAccount === selectedId

  return (
    <Box>
      <AdminPageHeader
        title={t('accounts.title')}
        breadcrumbs={[
          { label: t('shell.title') },
          { label: t('accounts.title') },
        ]}
        actions={
          <Box sx={{ display: 'flex', gap: 1 }}>
            <RefreshButton
              busy={pageRefresh.busy}
              writePending={listWrite.pending || detailBusy}
              label={t('common.refresh')}
              onClick={pageRefresh.refresh}
            />
            <Button
              type="button"
              variant="contained"
              size="small"
              aria-haspopup="dialog"
              onClick={(event) => {
                createTrigger.current = event.currentTarget
                setCreateOpen(true)
              }}
            >
              {t('accounts.create.title')}
            </Button>
          </Box>
        }
        sx={{ mb: 2 }}
      />

      <AccountCreatePanel
        open={createOpen}
        attributeFields={attributeFields}
        onClose={() => setCreateOpen(false)}
        onCreated={accountCreated}
        onExited={createPanelExited}
      />

      <SectionCard sx={{ mb: 3 }}>
        <FilterRow
          actions={
            <>
              <ActionButton
                type="button"
                emphasis="primary"
                unavailable={listWrite.pending || detailBusy}
                onClick={applyFilters}
              >
                {t('accounts.search')}
              </ActionButton>
              {retainedOnlyEmpty && (
                <ActionButton type="button" onClick={clearFilters}>
                  {t('accounts.clearFilters')}
                </ActionButton>
              )}
            </>
          }
        >
          <TextField
            select
            slotProps={{ select: identifierKindMenu }}
            size="small"
            value={kindDraft}
            onChange={(event) => setKindDraft(event.target.value as IdentifierKind)}
            label={t('accounts.identifierKindLabel')}
            sx={{ minWidth: 140 }}
          >
            {IDENTIFIER_KINDS.map((kind) => (
              <MenuItem key={kind} value={kind}>
                {t(`accounts.identifierKind.${kind}`)}
              </MenuItem>
            ))}
          </TextField>
          <TextField
            size="small"
            inputRef={identifierInput}
            value={identifierDraft}
            onChange={(event) => {
              setIdentifierDraft(event.target.value)
              setIdentifierInvalid(false)
            }}
            label={t('accounts.identifierLabel')}
            error={identifierInvalid}
            helperText={
              identifierInvalid
                ? t('accounts.identifierTooShort')
                : t('accounts.identifierHelper')
            }
            slotProps={{ inputLabel: { shrink: true } }}
          />
          <TextField
            size="small"
            value={displayNameDraft}
            onChange={(event) => setDisplayNameDraft(event.target.value)}
            label={t('accounts.displayNamePrefixLabel')}
            slotProps={{ inputLabel: { shrink: true } }}
          />
          <TextField
            select
            slotProps={{
              select: { ...statusFilterMenu, displayEmpty: true },
              inputLabel: { shrink: true },
            }}
            size="small"
            value={statusDraft}
            onChange={(event) => setStatusDraft(event.target.value)}
            label={t('accounts.filter.status')}
            sx={{ minWidth: 140 }}
          >
            <MenuItem value="">{t('accounts.filter.all')}</MenuItem>
            {FILTER_STATUSES.map((value) => (
              <MenuItem key={value} value={value}>
                {t(`accounts.status.${value}`)}
              </MenuItem>
            ))}
          </TextField>
          <TextField
            select
            slotProps={{
              select: { ...accountKindFilterMenu, displayEmpty: true },
              inputLabel: { shrink: true },
            }}
            size="small"
            value={accountKindDraft}
            onChange={(event) => setAccountKindDraft(event.target.value)}
            label={t('accounts.filter.kind')}
            sx={{ minWidth: 140 }}
          >
            <MenuItem value="">{t('accounts.filter.all')}</MenuItem>
            {ACCOUNT_KINDS.map((value) => (
              <MenuItem key={value} value={value}>
                {t(`accounts.create.kind.${value}`)}
              </MenuItem>
            ))}
          </TextField>
        </FilterRow>
      </SectionCard>

      <SectionCard flushContent>
        <Box
          ref={listRegion}
          tabIndex={-1}
          role="group"
          aria-label={t('accounts.listRegion')}
        >
          <AdminAsyncSection
            pending={pending}
            payload={displayRows}
            error={accounts.error}
            refreshing={accounts.isFetching}
            empty={listEmpty && !hasAppliedFilters}
            headingLevel="h2"
            loading={
              <ListSkeleton
                label={t('accounts.loading')}
                rows={[
                  <Skeleton key="a" variant="text" width="58%" />,
                  <Skeleton key="b" variant="text" width="46%" />,
                ]}
              />
            }
            errorState={{
              title: t('accounts.error.title'),
              description: t('accounts.error.description'),
              retryLabel: t('accounts.retry'),
              onRetry: () => void accounts.refetch(),
            }}
            emptyState={{
              title: t('accounts.empty.title'),
              description: t('accounts.empty.description'),
            }}
          >
            {(settled) => (
              <DataTable
                rows={settled}
                columns={columns}
                rowKey={(row) => row.id}
                pinLastColumn
                rowVerticalAlign="top"
                emptyTitle={
                  showFilteredEmpty
                    ? t('accounts.emptyFiltered.title')
                    : t('accounts.empty.title')
                }
                emptyDescription={
                  showFilteredEmpty
                    ? t('accounts.emptyFiltered.description')
                    : t('accounts.empty.description')
                }
                emptyAction={
                  showFilteredEmpty ? (
                    <ActionButton type="button" onClick={clearFilters}>
                      {t('accounts.clearFilters')}
                    </ActionButton>
                  ) : undefined
                }
                emptyHeadingLevel="h2"
              />
            )}
          </AdminAsyncSection>
        </Box>
        {/* The footer sits outside the async branches so the control that
            started the page read survives a pending, failed or empty page. */}
        <TablePager
          key={pagerScope}
          count={-1}
          page={page}
          rowsPerPage={ACCOUNTS_PAGE_SIZE}
          rowsPerPageOptions={[ACCOUNTS_PAGE_SIZE]}
          onPageChange={(nextPage) => changePage(nextPage)}
          onRowsPerPageChange={() => undefined}
          hasNext={hasNextPage}
          rowsOnPage={displayRows?.length}
          unavailable={listWrite.pending || detailBusy}
          reading={accounts.isFetching}
        />
      </SectionCard>

      <WriteFeedbackRegion outcome={listWrite.outcome} sx={{ mb: 2 }} />

      <SidePanel
        open={detailOpen}
        size="wide"
        title={accountLabel(t, selectedIdentity)}
        busy={detailBusy}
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
                  label={t('accounts.detail.loading')}
                  rows={[
                    <Skeleton key="a" variant="text" width="42%" />,
                    <Skeleton key="b" variant="text" width="34%" />,
                  ]}
                />
              }
              errorState={{
                title: t('accounts.detail.error.title'),
                description: t('accounts.detail.error.description'),
                retryLabel: t('accounts.detail.retry'),
                onRetry: () => void account.refetch(),
              }}
              notFoundState={{
                title: t('detail.notFound.title'),
                description: t('detail.notFound.description'),
                retryLabel: t('accounts.detail.retry'),
                onRetry: () => void account.refetch(),
              }}
            >
              {(settled) => (
                <Box sx={{ mb: 2 }}>
                  <Typography variant="body2">
                    {t('accounts.detail.displayNameLine', {
                      value:
                        settled.display_name === ''
                          ? t('common.emptyValue')
                          : settled.display_name,
                    })}
                  </Typography>
                  {accountUsername(settled.identifiers) !== undefined && (
                    <Typography variant="body2">
                      {t('accounts.detail.usernameLine', {
                        value: accountUsername(settled.identifiers) ?? '',
                      })}
                    </Typography>
                  )}
                  <Typography component="div" variant="body2">
                    {t('accounts.detail.statusLabel')}
                    <StatusTag
                      label={statusLabel(settled.status, t)}
                      tone={settled.status === 'active' ? 'success' : 'default'}
                    />
                  </Typography>
                  <Typography variant="body2">
                    {t('accounts.detail.kindLine', {
                      value: closedSetLabel(
                        'accounts.create.kind',
                        settled.kind,
                        t,
                        i18n,
                      ),
                    })}
                  </Typography>
                  {settled.kind === 'service' && (
                    <Typography variant="body2">
                      {t('accounts.detail.organizationLine', {
                        value:
                          settled.tenant === ''
                            ? t('common.emptyValue')
                            : settled.tenant,
                      })}
                    </Typography>
                  )}
                </Box>
              )}
            </AdminAsyncSection>

            <AccountDetailWrites
              key={selectedId}
              account={displayedAccount}
              detailIsSelf={detailIsSelf}
              userWritesAllowed={userWritesAllowed}
              feedback={detailFeedback}
              confirm={confirm}
              attributeFields={attributeFields}
              onStatusWritten={rememberStatusRow}
              onResetMFA={() => void resetAllFactors()}
              onRemoveIdentifier={(identifierId, identifierValue) =>
                void removeOne(identifierId, identifierValue)
              }
              removingIdentifier={removingIdentifier}
            />

            {factorsPresent && userWritesAllowed && (
              <DetailSection title={t('accounts.factors.title')}>
                <AccountFactorsSection accountId={selectedId} />
              </DetailSection>
            )}

            {sessionsPresent && (
              <DetailSection title={t('accounts.sessions.title')} headingRef={sessionsHeading}>
                <AdminAsyncSection
                  pending={sessions.isPending && sessions.data === undefined}
                  payload={sessions.data}
                  error={sessions.error}
                  refreshing={sessions.isFetching}
                  empty={sessions.data !== undefined && sessions.data.length === 0}
                  headingLevel="h3"
                  loading={
                    <ListSkeleton
                      label={t('accounts.sessions.loading')}
                      rows={[<Skeleton key="a" variant="text" width="48%" />]}
                    />
                  }
                  errorState={{
                    title: t('accounts.sessions.error.title'),
                    description: t('accounts.sessions.error.description'),
                    retryLabel: t('accounts.sessions.retry'),
                    onRetry: () => void sessions.refetch(),
                  }}
                  emptyState={{
                    title: t('accounts.sessions.empty.title'),
                    description: t('accounts.sessions.empty.description'),
                  }}
                >
                  {(settled) => (
                    <DataTable
                      rows={settled}
                      columns={sessionColumns}
                      rowKey={(row) => row.id}
                    />
                  )}
                </AdminAsyncSection>
                <WriteFeedbackRegion outcome={detailSessionWrite.outcome} />
                <Box sx={{ mt: 1.5 }}>
                  <ActionButton
                    type="button"
                    tone="danger"
                    busy={detailRevokeSessionsWrite.pending}
                    onClick={() =>
                      confirm.ask({
                        title: t('accounts.revokeSessionsTitle'),
                        message: t(
                          sessionsIncludeCurrent
                            ? 'accounts.revokeSessionsMessageCurrent'
                            : 'accounts.revokeSessionsMessage',
                        ),
                        confirmLabel: t('accounts.revokeSessionsConfirm'),
                        run: () => void revokeAllSessions(),
                      })
                    }
                  >
                    {t('accounts.revokeSessions')}
                  </ActionButton>
                </Box>
                <WriteFeedbackRegion outcome={detailRevokeSessionsWrite.outcome} />
              </DetailSection>
            )}

            {!detailIsSelf && (
              <DetailSection title={t('accounts.section.delete')}>
                <ActionButton
                  type="button"
                  tone="danger"
                  busy={detailDeleteWrite.pending}
                  unavailable={otherDetailWritesPending}
                  onClick={requestDelete}
                >
                  {t('accounts.deleteTitle')}
                </ActionButton>
                <WriteFeedbackRegion outcome={detailDeleteWrite.outcome} />
              </DetailSection>
            )}
          </>
        )}
      </SidePanel>

      <PendingConfirmDialog state={confirm} cancelLabel={t('common.cancel')} />

      {session !== null && (
        <StepUpChallenge
          open={gate.open}
          reason={gate.reason}
          session={session}
          onSuccess={gate.succeed}
          onCancel={gate.cancel}
        />
      )}
    </Box>
  )
}

function ResetMfaControl({
  feedback,
  confirm,
  onResetMFA,
}: {
  readonly feedback: WriteFeedback
  readonly confirm: PendingConfirmState
  readonly onResetMFA: () => void
}) {
  const { t } = useAdminUiTranslation()
  return (
    <Box>
      <ActionButton
        type="button"
        tone="danger"
        busy={feedback.pending}
        onClick={() =>
          confirm.ask({
            title: t('accounts.resetMFATitle'),
            message: t('accounts.resetMFAMessage'),
            confirmLabel: t('accounts.resetMFAConfirm'),
            run: onResetMFA,
          })
        }
      >
        {t('accounts.resetMFA')}
      </ActionButton>
      <WriteFeedbackRegion outcome={feedback.outcome} />
    </Box>
  )
}

function AccountFactorsSection({ accountId }: { readonly accountId: string }) {
  const { t, i18n } = useAdminUiTranslation()
  const operations = useAdminOperations()
  const factors = operations.useAccountFactors({ id: accountId })
  const columns: DataTableColumn<AdminAccountFactor>[] = [
    {
      id: 'kind',
      header: t('accounts.factors.column.kind'),
      priority: 'high',
      cellWrap: 'nowrap',
      cell: (row) =>
        closedSetLabel('accounts.factors.kind', row.kind, t, i18n),
    },
    {
      id: 'label',
      header: t('accounts.factors.column.label'),
      cellWrap: 'nowrap',
      cell: (row) => {
        const name =
          row.label === ''
            ? closedSetLabel('accounts.factors.kind', row.kind, t, i18n)
            : row.label
        return (
          <Typography
            variant="body2"
            noWrap
            sx={primaryColumnMaxWidthSx}
            title={name}
          >
            {name}
          </Typography>
        )
      },
    },
    {
      id: 'status',
      header: t('accounts.factors.column.status'),
      priority: 'high',
      cellWrap: 'nowrap',
      cell: (row) => (
        <StatusTag
          label={closedSetLabel('accounts.factors.status', row.status, t, i18n)}
          tone={factorStatusTone(row.status)}
        />
      ),
    },
  ]
  return (
    <AdminAsyncSection
      pending={factors.isPending && factors.data === undefined}
      payload={factors.data}
      error={factors.error}
      refreshing={factors.isFetching}
      empty={factors.data !== undefined && factors.data.length === 0}
      headingLevel="h3"
      loading={
        <ListSkeleton
          label={t('accounts.factors.loading')}
          rows={[<Skeleton key="a" variant="text" width="48%" />]}
        />
      }
      errorState={{
        title: t('accounts.factors.error.title'),
        description: t('accounts.factors.error.description'),
        retryLabel: t('accounts.factors.retry'),
        onRetry: () => void factors.refetch(),
      }}
      emptyState={{
        title: t('accounts.factors.empty.title'),
        description: t('accounts.factors.empty.description'),
      }}
    >
      {(settled) => (
        <DataTable
          rows={settled}
          columns={columns}
          rowKey={(row, index) => `${row.kind}:${row.label}:${index}`}
        />
      )}
    </AdminAsyncSection>
  )
}

function parseStringMap(text: string): Record<string, string> | null {
  try {
    const parsed: unknown = JSON.parse(text)
    if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return null
    }
    const out: Record<string, string> = {}
    for (const [key, value] of Object.entries(parsed)) {
      if (typeof value !== 'string') {
        return null
      }
      out[key] = value
    }
    return out
  } catch {
    return null
  }
}

function sameAttributeMap(
  left: Readonly<Record<string, string>>,
  right: Readonly<Record<string, string>>,
): boolean {
  const keys = Object.keys(left)
  return (
    keys.length === Object.keys(right).length &&
    keys.every((key) => right[key] === left[key])
  )
}

function attributeValueOf(text: string, key: string): string {
  const parsed = text.trim() === '' ? null : parseStringMap(text)
  return parsed?.[key] ?? ''
}

function withAttributeValue(text: string, key: string, value: string): string {
  const parsed = text.trim() === '' ? {} : (parseStringMap(text) ?? {})
  const next = { ...parsed }
  if (value === '') {
    delete next[key]
  } else {
    next[key] = value
  }
  return JSON.stringify(next)
}

type VerifiedVia = '' | 'admin' | 'import-unverified'

type CreateAccountFields = {
  displayName: string
  username: string
  email: string
  emailVia: VerifiedVia
  phone: string
  phoneVia: VerifiedVia
  password: string
  mfaRequired: boolean
  attributes: string
}

const CREATE_ACCOUNT_DEFAULTS: CreateAccountFields = {
  displayName: '',
  username: '',
  email: '',
  emailVia: '',
  phone: '',
  phoneVia: '',
  password: '',
  mfaRequired: false,
  attributes: '',
}

type CreateAccountMutation = UseMutationResult<
  AdminAccount,
  unknown,
  AdminCreateAccountInput
>

function createFailureKey(code: string): string | null {
  switch (code) {
    case 'authn.username_taken':
      return 'accounts.create.usernameTaken'
    case 'authn.username_reserved':
      return 'accounts.create.usernameReserved'
    case 'authn.username_invalid':
      return 'accounts.create.usernameInvalid'
    default:
      return null
  }
}

function AccountCreateForm({
  form,
  feedback,
  createAccount,
  attributeFields,
  onCreated,
}: {
  readonly form: UseFormReturn<CreateAccountFields>
  readonly feedback: WriteFeedback
  readonly createAccount: CreateAccountMutation
  readonly attributeFields?: readonly AccountsPageAttributeField[]
  readonly onCreated: (created: AdminAccount) => void
}) {
  const { t } = useAdminUiTranslation()
  const usernameInput = useRef<HTMLInputElement | null>(null)
  const emailViaMenu = useInertSelectMenu()
  const phoneViaMenu = useInertSelectMenu()

  // An array, not a fragment: MUI's Select walks its children to build the
  // options and warns when one of them is a Fragment.
  const viaOptions = [
    <MenuItem key="none" value="">
      {t('accounts.create.via.none')}
    </MenuItem>,
    <MenuItem key="admin" value="admin">
      {t('accounts.create.via.admin')}
    </MenuItem>,
    <MenuItem key="import-unverified" value="import-unverified">
      {t('accounts.create.via.importUnverified')}
    </MenuItem>,
  ]

  const watched = form.watch()
  const namesAnAccount =
    watched.displayName.trim() !== '' &&
    watched.username.trim() !== ''
  const submitUnavailableKey =
    watched.displayName.trim() === ''
      ? 'accounts.create.submitUnavailable'
      : watched.username.trim() === ''
        ? 'accounts.create.usernameUnavailable'
        : undefined

  const onSubmit: SubmitHandler<CreateAccountFields> = (values) => {
    const username = values.username.trim()
    const phone = values.phone.trim()
    if (values.displayName.trim() === '' || username === '') {
      feedback.reset()
      form.clearErrors('username')
      return
    }
    const parsed =
      values.attributes.trim() === '' ? null : parseStringMap(values.attributes)
    void feedback.run(async () => {
      form.clearErrors('username')
      let created: AdminAccount
      try {
        created = await createAccount.mutateAsync({
          kind: 'user',
          ...(values.displayName === '' ? {} : { display_name: values.displayName }),
          ...(username === '' ? {} : { username }),
          ...(values.email === '' ? {} : { email: values.email }),
          ...(values.emailVia === '' ? {} : { email_verified_via: values.emailVia }),
          ...(phone === '' ? {} : { phone }),
          ...(values.phoneVia === '' ? {} : { phone_verified_via: values.phoneVia }),
          ...(values.password === '' ? {} : { password: values.password }),
          ...(parsed === null ? {} : { attributes: parsed }),
          ...(values.mfaRequired ? { mfa_required: true } : {}),
        })
      } catch (error) {
        const key = createFailureKey(errorCodeOf(error))
        if (key === null) {
          throw error
        }
        form.setError('username', { type: 'server', message: t(key) })
        usernameInput.current?.focus()
        return null
      }
      form.reset()
      onCreated(created)
      return null
    })
  }

  const guardedSubmit = useActivationGuard(onSubmit, {
    busy: feedback.pending,
    unavailable: !namesAnAccount,
  })

  return (
    <>
      <FormLayout
        form={form}
        onSubmit={guardedSubmit}
        columns={2}
        maxWidth={false}
        actions={
          <ActionButton
            type="submit"
            emphasis="primary"
            busy={feedback.pending}
            unavailable={!namesAnAccount}
            unavailableReason={
              submitUnavailableKey === undefined
                ? undefined
                : t(submitUnavailableKey)
            }
          >
            {t('accounts.create.submit')}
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
              label={t('accounts.create.displayNameLabel')}
            />
          )}
        />
        <FormField
          name="username"
          render={({ field, invalid, errorText }) => (
            <TextField
              {...field}
              size="small"
              fullWidth
              inputRef={usernameInput}
              label={t('accounts.create.usernameLabel')}
              error={invalid}
              helperText={errorText ?? undefined}
              slotProps={{ htmlInput: { 'aria-required': true } }}
            />
          )}
        />
        <FormField
          name="email"
          render={({ field }) => (
            <TextField
              {...field}
              size="small"
              fullWidth
              label={t('accounts.create.emailLabel')}
            />
          )}
        />
        <FormField
          name="emailVia"
          render={({ field }) => (
            <TextField
              {...field}
              select
              slotProps={{ select: emailViaMenu }}
              size="small"
              fullWidth
              label={t('accounts.create.emailViaLabel')}
            >
              {viaOptions}
            </TextField>
          )}
        />
        <FormField
          name="phone"
          render={({ field }) => (
            <TextField
              {...field}
              size="small"
              fullWidth
              label={t('accounts.create.phoneLabel')}
            />
          )}
        />
        <FormField
          name="phoneVia"
          render={({ field }) => (
            <TextField
              {...field}
              select
              slotProps={{ select: phoneViaMenu }}
              size="small"
              fullWidth
              label={t('accounts.create.phoneViaLabel')}
            >
              {viaOptions}
            </TextField>
          )}
        />
        <FormField
          name="password"
          render={({ field }) => (
            <TextField
              {...field}
              size="small"
              fullWidth
              type="password"
              label={t('accounts.create.passwordLabel')}
            />
          )}
        />
        {attributeFields === undefined ? (
          <FormField
            name="attributes"
            sx={{ gridColumn: '1 / -1' }}
            rules={{
              validate: (value) =>
                value.trim() === '' ||
                parseStringMap(value) !== null ||
                t('accounts.create.attributesHelper'),
            }}
            render={({ field, invalid, errorText }) => (
              <TextField
                {...field}
                size="small"
                fullWidth
                multiline
                minRows={2}
                label={t('accounts.create.attributesLabel')}
                error={invalid}
                helperText={errorText ?? t('accounts.create.attributesHelper')}
              />
            )}
          />
        ) : (
          attributeFields.map((declared) => (
            <FormField
              key={declared.key}
              name="attributes"
              render={({ field }) => (
                <TextField
                  size="small"
                  fullWidth
                  label={declared.label}
                  value={attributeValueOf(
                    typeof field.value === 'string' ? field.value : '',
                    declared.key,
                  )}
                  onChange={(event) =>
                    field.onChange(
                      withAttributeValue(
                        typeof field.value === 'string' ? field.value : '',
                        declared.key,
                        event.target.value,
                      ),
                    )
                  }
                  onBlur={field.onBlur}
                  name={field.name}
                />
              )}
            />
          ))
        )}
        <FormField
          name="mfaRequired"
          render={({ field }) => (
            <FormControlLabel
              control={
                <Checkbox
                  checked={field.value}
                  onChange={(event) => field.onChange(event.target.checked)}
                  onBlur={field.onBlur}
                  name={field.name}
                />
              }
              label={t('accounts.create.mfaLabel')}
            />
          )}
        />
      </FormLayout>
      <WriteFeedbackRegion outcome={feedback.outcome} />
    </>
  )
}

function AccountCreatePanel({
  open,
  attributeFields,
  onClose,
  onCreated,
  onExited,
}: {
  readonly open: boolean
  readonly attributeFields?: readonly AccountsPageAttributeField[]
  readonly onClose: () => void
  readonly onCreated: (created: AdminAccount) => void
  readonly onExited: () => void
}) {
  const { t } = useAdminUiTranslation()
  const operations = useAdminOperations()
  const createAccount = operations.useCreateAccount()
  const feedback = useWriteFeedback()
  const form = useForm<CreateAccountFields>({
    defaultValues: CREATE_ACCOUNT_DEFAULTS,
  })
  // Reading `isDirty` during render subscribes the form state to dirty
  // tracking, so the close guard below judges the current draft rather than
  // a value that was never computed.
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
        title={t('accounts.create.title')}
        size="wide"
        busy={feedback.pending}
        onClose={requestClose}
        onExited={() => {
          form.reset()
          feedback.reset()
          onExited()
        }}
      >
        <AccountCreateForm
          form={form}
          feedback={feedback}
          createAccount={createAccount}
          attributeFields={attributeFields}
          onCreated={onCreated}
        />
      </SidePanel>
      <ConfirmDialog
        open={discardOpen}
        variant="danger"
        title={t('accounts.create.discardTitle')}
        message={t('accounts.create.discardMessage')}
        confirmLabel={t('accounts.create.discardConfirm')}
        cancelLabel={t('accounts.create.discardCancel')}
        onConfirm={() => {
          setDiscardOpen(false)
          onClose()
        }}
        onCancel={() => setDiscardOpen(false)}
      />
    </>
  )
}

const EMPTY_IDENTIFIERS: AdminAccount['identifiers'] = []

function AccountDetailWrites({
  account,
  detailIsSelf,
  userWritesAllowed,
  feedback,
  confirm,
  attributeFields,
  onStatusWritten,
  onResetMFA,
  onRemoveIdentifier,
  removingIdentifier,
}: {
  readonly account: AdminAccount | undefined
  readonly detailIsSelf: boolean
  readonly userWritesAllowed: boolean
  readonly feedback: AccountDetailFeedback
  readonly confirm: PendingConfirmState
  readonly attributeFields?: readonly AccountsPageAttributeField[]
  readonly onStatusWritten: (written: AdminAccount) => void
  readonly onResetMFA: () => void
  readonly onRemoveIdentifier: (
    identifierId: string,
    identifierValue: string,
  ) => void
  readonly removingIdentifier: string | null
}) {
  const { t, i18n } = useAdminUiTranslation()
  const operations = useAdminOperations()
  const hasFeature = useAdminHasFeature()
  const auth = useAuthState()
  const selfAccount = auth.principal?.account_id
  const isSelf =
    account === undefined
      ? detailIsSelf
      : selfAccount !== undefined && selfAccount === account.id
  const serviceAccount = account?.kind === 'service'
  const hasFactors = hasFeature('authn.admin.factors')
  const factorsPresent = hasFactors && !serviceAccount
  const session = useAdminSession()
  const gate = useStepUpGate<() => void>(
    (retry) => retry(),
    (error) => session !== null && session.isStepUpShortfall(error),
  )
  const patchAccount = operations.usePatchAccount()
  const statusMenu = useInertSelectMenu()
  const mfaMenu = useInertSelectMenu()
  const protectedMenu = useInertSelectMenu()
  const identifierKindMenu = useInertSelectMenu()
  const setStatus = operations.useSetAccountStatus()
  const setMfaRequired = operations.useSetMFARequired()
  const resetPassword = operations.useResetPassword()
  const addIdentifier = operations.useAddIdentifier()

  const id = account?.id ?? ''
  const identity: AccountIdentityValue =
    account === undefined
      ? { name: undefined, username: undefined }
      : accountIdentityValue(account)
  const identifiers = account?.identifiers ?? EMPTY_IDENTIFIERS
  const currentStatus: 'active' | 'disabled' =
    account?.status === 'disabled' ? 'disabled' : 'active'
  const currentMfaRequired = account?.mfa_required ?? false
  const currentDisplayName = account?.display_name ?? ''
  const currentAttributes =
    account?.attributes === undefined ? '' : JSON.stringify(account.attributes)
  const currentAttributeMap: Readonly<Record<string, string>> =
    account?.attributes ?? {}
  const currentProtected: 'true' | 'false' = account?.protected ? 'true' : 'false'

  const [statusDraft, setStatusDraft] = useState<'active' | 'disabled'>(currentStatus)
  const [mfaDraft, setMfaDraft] = useState<'true' | 'false'>(
    currentMfaRequired ? 'true' : 'false',
  )
  const [displayName, setDisplayName] = useState(currentDisplayName)
  const [attributes, setAttributes] = useState(currentAttributes)
  const [attributeMap, setAttributeMap] = useState<
    Readonly<Record<string, string>> | null
  >({ ...currentAttributeMap })
  const [protectedDraft, setProtectedDraft] = useState<'unchanged' | 'true' | 'false'>(
    currentProtected,
  )
  const [initializedAccountId, setInitializedAccountId] = useState<string | null>(
    account?.id ?? null,
  )
  const [tempPassword, setTempPassword] = useState('')
  const [identifierKind, setIdentifierKind] = useState<'username' | 'email'>('username')
  const [identifierValue, setIdentifierValue] = useState('')
  const attributesFieldId = useId()
  const attributesErrorId = `${attributesFieldId}-error`
  const identifierButtons = useRef(new Map<string, HTMLButtonElement>())
  const identifierRemoveFocus = useRef<{
    readonly value: string
    readonly order: readonly string[]
    readonly row: HTMLElement | null
  } | null>(null)
  const identifiersList = useRef<HTMLElement | null>(null)

  useLayoutEffect(() => {
    if (account === undefined || initializedAccountId === account.id) {
      return
    }
    setInitializedAccountId(account.id)
    setStatusDraft(currentStatus)
    setMfaDraft(currentMfaRequired ? 'true' : 'false')
    setDisplayName(currentDisplayName)
    setAttributes(currentAttributes)
    setAttributeMap({ ...currentAttributeMap })
    setProtectedDraft(currentProtected)
  }, [
    account,
    initializedAccountId,
    currentStatus,
    currentMfaRequired,
    currentDisplayName,
    currentAttributes,
    currentAttributeMap,
    currentProtected,
  ])

  const attributesInvalid =
    attributeFields === undefined
      ? attributeMap === null
      : attributes.trim() !== '' && parseStringMap(attributes) === null
  const attributesUnchanged =
    attributeFields === undefined
      ? attributeMap !== null && sameAttributeMap(attributeMap, currentAttributeMap)
      : attributes === currentAttributes
  const statusUnchanged = statusDraft === currentStatus
  const mfaUnchanged = (mfaDraft === 'true') === currentMfaRequired
  const protectedUnchanged =
    protectedDraft === 'unchanged' || protectedDraft === currentProtected
  const patchUnchanged =
    displayName === currentDisplayName &&
    attributesUnchanged &&
    protectedUnchanged

  useLayoutEffect(() => {
    const target = identifierRemoveFocus.current
    if (target === null) {
      return
    }
    const remaining = new Set(
      identifiers.map((identifier) => identifier.value),
    )
    if (remaining.has(target.value)) {
      return
    }
    identifierRemoveFocus.current = null
    if (!focusFellWithRow(target.row)) {
      return
    }
    const index = target.order.indexOf(target.value)
    const candidates =
      index === -1
        ? [...target.order]
        : [
            ...target.order.slice(index + 1),
            ...target.order.slice(0, index).reverse(),
          ]
    for (const value of candidates) {
      if (value === target.value) {
        continue
      }
      const button = identifierButtons.current.get(value)
      if (button !== undefined && button.isConnected) {
        button.focus()
        return
      }
    }
    identifiersList.current?.focus()
  }, [identifiers])

  function requestIdentifierRemove(
    identifier: AdminAccount['identifiers'][number],
    button: HTMLElement | null,
  ): void {
    identifierRemoveFocus.current = {
      value: identifier.value,
      order: identifiers.map((item) => item.value),
      row: button?.closest('li') ?? null,
    }
    confirm.ask({
      title: t('accounts.removeIdentifier.confirmTitle'),
      message: t('accounts.removeIdentifier.confirmMessage', {
        identifier: identifier.value,
      }),
      confirmLabel: t('accounts.removeIdentifier.confirmLabel'),
      run: () => onRemoveIdentifier(identifier.id, identifier.value),
    })
  }

  function writeStatus(nextStatus: 'active' | 'disabled'): void {
    void feedback.status.run(async () => {
      try {
        const written = await setStatus.mutateAsync({ id, status: nextStatus })
        onStatusWritten(written)
      } catch (error) {
        if (gate.intercept(error, () => writeStatus(nextStatus))) {
          return null
        }
        throw error
      }
      return accountNotice(
        t,
        nextStatus === 'disabled'
          ? {
              named: 'accounts.statusDisabled',
              unnamed: 'accounts.statusDisabledUnnamed',
            }
          : {
              named: 'accounts.statusEnabled',
              unnamed: 'accounts.statusEnabledUnnamed',
            },
        identity,
      )
    })
  }

  function requestStatus(nextStatus: 'active' | 'disabled'): void {
    if (nextStatus === 'active') {
      writeStatus(nextStatus)
      return
    }
    const keys = serviceAccount
      ? {
          named: 'accounts.disableServiceAccountConfirm.title',
          unnamed: 'accounts.disableServiceAccountConfirm.titleUnnamed',
          message: 'accounts.disableServiceAccountConfirm.message',
          confirmLabel: 'accounts.disableServiceAccountConfirm.confirmLabel',
        }
      : {
          named: 'accounts.disableConfirm.title',
          unnamed: 'accounts.disableConfirm.titleUnnamed',
          message: 'accounts.disableConfirm.message',
          confirmLabel: 'accounts.disableConfirm.confirmLabel',
        }
    confirm.ask({
      title: accountNotice(
        t,
        { named: keys.named, unnamed: keys.unnamed },
        identity,
      ),
      message: t(keys.message),
      confirmLabel: t(keys.confirmLabel),
      variant: 'danger',
      run: () => writeStatus('disabled'),
    })
  }

  function writeMfa(): void {
    void feedback.mfa.run(async () => {
      try {
        await setMfaRequired.mutateAsync({ id, required: mfaDraft === 'true' })
      } catch (error) {
        if (gate.intercept(error, writeMfa)) {
          return null
        }
        throw error
      }
      return accountNotice(
        t,
        { named: 'accounts.mfaSaved', unnamed: 'accounts.mfaSavedUnnamed' },
        identity,
      )
    })
  }

  function writePatch(): void {
    const parsedLegacy =
      attributeFields === undefined || attributes.trim() === ''
        ? null
        : parseStringMap(attributes)
    void feedback.patch.run(async () => {
      try {
        await patchAccount.mutateAsync({
          id,
          ...(displayName === currentDisplayName ? {} : { display_name: displayName }),
          ...(attributeFields === undefined
            ? attributeMap === null ||
              sameAttributeMap(attributeMap, currentAttributeMap)
              ? {}
              : { attributes: { ...attributeMap } }
            : attributes === currentAttributes || parsedLegacy === null
              ? {}
              : { attributes: parsedLegacy }),
          ...(protectedUnchanged ? {} : { protected: protectedDraft === 'true' }),
        })
      } catch (error) {
        if (gate.intercept(error, writePatch)) {
          return null
        }
        throw error
      }
      return accountNotice(
        t,
        { named: 'accounts.patchSaved', unnamed: 'accounts.patchSavedUnnamed' },
        identity,
      )
    })
  }

  function writePassword(): void {
    void feedback.password.run(async () => {
      try {
        await resetPassword.mutateAsync({ id, password: tempPassword })
      } catch (error) {
        if (gate.intercept(error, writePassword)) {
          return null
        }
        throw error
      }
      setTempPassword('')
      return accountNotice(
        t,
        {
          named: 'accounts.passwordReset',
          unnamed: 'accounts.passwordResetUnnamed',
        },
        identity,
      )
    })
  }

  function addOne(): void {
    void feedback.addIdentifier.run(async () => {
      try {
        await addIdentifier.mutateAsync({
          id,
          kind: identifierKind,
          value: identifierValue,
        })
      } catch (error) {
        if (gate.intercept(error, addOne)) {
          return null
        }
        throw error
      }
      setIdentifierValue('')
      return accountNotice(
        t,
        {
          named: 'accounts.identifierAdded',
          unnamed: 'accounts.identifierAddedUnnamed',
        },
        identity,
        { loginIdentifier: identifierValue },
      )
    })
  }

  const rowSx = {
    display: 'flex',
    flexWrap: 'wrap',
    alignItems: 'flex-end',
    columnGap: 2,
    rowGap: 1,
  } as const
  const stackSx = {
    display: 'flex',
    flexDirection: 'column',
    rowGap: 2.5,
  } as const

  const showSecuritySection =
    account !== undefined ||
    (userWritesAllowed && (detailIsSelf || hasFactors))
  const showResetMfa = hasFactors && userWritesAllowed

  return (
    <>
      {showSecuritySection && (
        <DetailSection title={t('accounts.section.security')}>
          <Box sx={stackSx}>
            {account === undefined ? (
              isSelf ? (
                <Typography variant="body2">
                  {t('accounts.selfNote')}
                </Typography>
              ) : null
            ) : (
              <>
                {isSelf ? (
                  <Typography variant="body2">
                    {t('accounts.selfNote')}
                  </Typography>
                ) : (
                  <Box>
                    <Box sx={rowSx}>
                      {serviceAccount ? (
                        <ActionButton
                          type="button"
                          busy={feedback.status.pending}
                          unavailable={currentStatus === 'disabled'}
                          unavailableReason={
                            currentStatus === 'disabled'
                              ? t('accounts.status.serviceAccountDisabledNote')
                              : undefined
                          }
                          onClick={() =>
                            requestStatus(
                              currentStatus === 'active' ? 'disabled' : 'active',
                            )
                          }
                        >
                          {currentStatus === 'active'
                            ? t('accounts.status.disableAction')
                            : t('accounts.status.enableAction')}
                        </ActionButton>
                      ) : (
                        <>
                          <TextField
                            select
                            slotProps={{ select: statusMenu }}
                            size="small"
                            value={statusDraft}
                            onChange={(event) =>
                              setStatusDraft(
                                event.target.value as 'active' | 'disabled',
                              )
                            }
                            label={t('accounts.status.label')}
                            sx={{ minWidth: 160 }}
                          >
                            <MenuItem value="active">
                              {t('accounts.status.active')}
                            </MenuItem>
                            <MenuItem value="disabled">
                              {t('accounts.status.disabled')}
                            </MenuItem>
                          </TextField>
                          <ActionButton
                            type="button"
                            emphasis="primary"
                            busy={feedback.status.pending}
                            unavailable={statusUnchanged}
                            unavailableReason={t('accounts.status.unchanged')}
                            onClick={() => requestStatus(statusDraft)}
                          >
                            {t('accounts.status.submit')}
                          </ActionButton>
                        </>
                      )}
                    </Box>
                    <WriteFeedbackRegion outcome={feedback.status.outcome} />
                  </Box>
                )}

                {factorsPresent && (
                  <Box>
                    <Box sx={rowSx}>
                      <TextField
                        select
                        slotProps={{ select: mfaMenu }}
                        size="small"
                        value={mfaDraft}
                        onChange={(event) =>
                          setMfaDraft(event.target.value as 'true' | 'false')
                        }
                        label={t('accounts.mfa.label')}
                        sx={{ minWidth: 160 }}
                      >
                        <MenuItem value="true">
                          {t('accounts.mfa.required')}
                        </MenuItem>
                        <MenuItem value="false">
                          {t('accounts.mfa.notRequired')}
                        </MenuItem>
                      </TextField>
                      <ActionButton
                        type="button"
                        emphasis="primary"
                        busy={feedback.mfa.pending}
                        unavailable={mfaUnchanged}
                        unavailableReason={t('accounts.mfa.unchanged')}
                        onClick={() => writeMfa()}
                      >
                        {t('accounts.mfa.submit')}
                      </ActionButton>
                    </Box>
                    <WriteFeedbackRegion outcome={feedback.mfa.outcome} />
                  </Box>
                )}

                {factorsPresent && (
                  <Box>
                    <Box sx={rowSx}>
                      <TextField
                        size="small"
                        type="password"
                        value={tempPassword}
                        onChange={(event) => setTempPassword(event.target.value)}
                        label={t('accounts.password.label')}
                      />
                      <ActionButton
                        type="button"
                        emphasis="primary"
                        busy={feedback.password.pending}
                        unavailable={tempPassword === ''}
                        unavailableReason={t('accounts.password.unavailable')}
                        onClick={() => writePassword()}
                      >
                        {t('accounts.password.submit')}
                      </ActionButton>
                    </Box>
                    <WriteFeedbackRegion outcome={feedback.password.outcome} />
                  </Box>
                )}
              </>
            )}

            {showResetMfa && (
              <ResetMfaControl
                feedback={feedback.resetMfa}
                confirm={confirm}
                onResetMFA={onResetMFA}
              />
            )}
          </Box>
        </DetailSection>
      )}

      {account !== undefined && (
        <>
      <DetailSection title={t('accounts.section.profile')}>
        <Box sx={stackSx}>
          <Box sx={rowSx}>
            <TextField
              size="small"
              value={displayName}
              onChange={(event) => setDisplayName(event.target.value)}
              label={t('accounts.patch.displayNameLabel')}
            />
            <TextField
              select
              slotProps={{ select: protectedMenu }}
              size="small"
              value={protectedDraft}
              onChange={(event) =>
                setProtectedDraft(
                  event.target.value as 'unchanged' | 'true' | 'false',
                )
              }
              label={t('accounts.patch.protectedLabel')}
              sx={{ minWidth: 180 }}
            >
              <MenuItem value="unchanged">
                {t('accounts.patch.protected.unchanged')}
              </MenuItem>
              <MenuItem value="true">
                {t('accounts.patch.protected.true')}
              </MenuItem>
              <MenuItem value="false">
                {t('accounts.patch.protected.false')}
              </MenuItem>
            </TextField>
          </Box>
          {attributeFields === undefined ? (
            <AccountAttributesEditor
              value={currentAttributeMap}
              onChange={setAttributeMap}
              invalidId={attributesErrorId}
            />
          ) : (
            attributeFields.map((declared) => (
              <TextField
                key={declared.key}
                size="small"
                value={attributeValueOf(attributes, declared.key)}
                onChange={(event) =>
                  setAttributes(
                    withAttributeValue(
                      attributes,
                      declared.key,
                      event.target.value,
                    ),
                  )
                }
                label={declared.label}
                sx={{ minWidth: 200, alignSelf: 'flex-start' }}
              />
            ))
          )}
          <Box>
            <ActionButton
              type="button"
              emphasis="primary"
              busy={feedback.patch.pending}
              unavailable={attributesInvalid || patchUnchanged}
              {...(attributesInvalid
                ? { unavailableDescribedBy: attributesErrorId }
                : { unavailableReason: t('accounts.patch.unchanged') })}
              onClick={() => writePatch()}
            >
              {t('accounts.patch.submit')}
            </ActionButton>
          </Box>
          <WriteFeedbackRegion outcome={feedback.patch.outcome} />
        </Box>
      </DetailSection>

      {!serviceAccount && (
        <DetailSection title={t('accounts.section.identifiers')}>
          <Box sx={stackSx}>
            <Box ref={identifiersList} tabIndex={-1}>
              {identifiers.length === 0 ? (
                <Typography variant="body2" color="text.secondary">
                  {t('accounts.identifiers.empty')}
                </Typography>
              ) : (
                <Box
                  component="ul"
                  sx={{
                    listStyle: 'none',
                    p: 0,
                    m: 0,
                    display: 'flex',
                    flexDirection: 'column',
                    rowGap: 1,
                  }}
                >
                  {identifiers.map((identifier) => (
                    <Box
                      component="li"
                      key={`${identifier.kind}:${identifier.value}`}
                      sx={{
                        display: 'flex',
                        flexWrap: 'wrap',
                        alignItems: 'center',
                        columnGap: 1.5,
                        rowGap: 0.5,
                      }}
                    >
                      <Typography variant="body2">
                        {closedSetLabel(
                          'accounts.identifierKind',
                          identifier.kind,
                          t,
                          i18n,
                        )}
                      </Typography>
                      <Typography
                        component="span"
                        variant="body2"
                        sx={(theme) => ({
                          fontFamily: theme.typography.fontFamilyMono,
                          wordBreak: 'break-all',
                        })}
                      >
                        {identifier.value}
                      </Typography>
                      <StatusTag
                        label={t(
                          identifier.proven
                            ? 'accounts.identifiers.proven'
                            : 'accounts.identifiers.unproven',
                        )}
                        tone={identifier.proven ? 'success' : 'default'}
                      />
                      {identifier.sign_in && (
                        <Chip
                          size="small"
                          variant="outlined"
                          color="primary"
                          label={t('accounts.identifiers.signIn')}
                        />
                      )}
                      {identifier.kind !== 'username' && (
                        <ActionButton
                          ref={(element) => {
                            if (element === null) {
                              identifierButtons.current.delete(
                                identifier.value,
                              )
                            } else {
                              identifierButtons.current.set(
                                identifier.value,
                                element,
                              )
                            }
                          }}
                          type="button"
                          size="small"
                          tone="danger"
                          aria-label={t('accounts.identifiers.removeAria', {
                            identifier: identifier.value,
                          })}
                          busy={
                            feedback.removeIdentifier.pending &&
                            removingIdentifier === identifier.id
                          }
                          unavailable={
                            feedback.removeIdentifier.pending &&
                            removingIdentifier !== identifier.id
                          }
                          onClick={(event) =>
                            requestIdentifierRemove(
                              identifier,
                              event.currentTarget,
                            )
                          }
                        >
                          {t('accounts.removeIdentifier.submit')}
                        </ActionButton>
                      )}
                    </Box>
                  ))}
                </Box>
              )}
              <WriteFeedbackRegion
                outcome={feedback.removeIdentifier.outcome}
              />
            </Box>
            <Box sx={rowSx}>
              <TextField
                select
                slotProps={{ select: identifierKindMenu }}
                size="small"
                value={identifierKind}
                onChange={(event) =>
                  setIdentifierKind(event.target.value as 'username' | 'email')
                }
                label={t('accounts.addIdentifier.kindLabel')}
                sx={{ minWidth: 140 }}
              >
                <MenuItem value="username">
                  {t('accounts.identifierKind.username')}
                </MenuItem>
                <MenuItem value="email">
                  {t('accounts.identifierKind.email')}
                </MenuItem>
              </TextField>
              <TextField
                size="small"
                value={identifierValue}
                onChange={(event) => setIdentifierValue(event.target.value)}
                label={t('accounts.addIdentifier.valueLabel')}
              />
              <ActionButton
                type="button"
                emphasis="primary"
                busy={feedback.addIdentifier.pending}
                unavailable={identifierValue === ''}
                unavailableReason={t('accounts.addIdentifier.unavailable')}
                onClick={() => addOne()}
              >
                {t('accounts.addIdentifier.submit')}
              </ActionButton>
            </Box>
            <WriteFeedbackRegion outcome={feedback.addIdentifier.outcome} />
          </Box>
        </DetailSection>
      )}
        </>
      )}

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
