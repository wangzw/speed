import { useEffect, useMemo, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import Box from '@mui/material/Box'
import Skeleton from '@mui/material/Skeleton'
import TextField from '@mui/material/TextField'
import Typography from '@mui/material/Typography'
import {
  ActionButton,
  ActionRow,
  DataTable,
  FormField,
  ListSkeleton,
  SectionCard,
  TablePager,
  errorCodeOf,
  useFormatInstant,
  useResolvedTimeZone,
} from '@speed/ui-kit'
import { instantToWallClock, wallClockToInstant } from '@speed/i18n'
import {
  inclusiveUntil,
  toWallClock,
  wallClockProblem as boundProblem,
} from './internal/datetime.js'
import type { WallClockProblem as BoundProblem } from './internal/datetime.js'
import type { WallClock } from '@speed/i18n'
import { AdminAsyncSection } from './internal/async-section.js'
import { auditRecordColumns } from './internal/audit-record-columns.js'
import { AuditTermFilter, uniqueTerms } from './internal/audit-term-filter.js'
import { useAuditVocabulary } from './internal/audit-vocabulary.js'
import {
  countExportedRecords,
  exportFileName,
  saveBlob,
} from './internal/export-file.js'
import { InlineError } from './internal/inline-error.js'
import { RefreshButton } from '@speed/ui-kit'
import { RefreshStatus } from './internal/refresh-status.js'
import { useAdminUiTranslation } from './internal/translation.js'
import {
  pageRefreshRead,
  usePageRefresh,
} from '@speed/ui-kit'
import { useAdminOperations } from './operations.js'
import { AdminPageHeader } from './internal/page-header.js'

const DEFAULT_LIMIT = 25

const EXPORT_NOTE_ID = 'audit-export-note'

const EXPORT_APPLY_FIRST_ID = 'audit-export-apply-first'

const EXPORT_NOTHING_ID = 'audit-export-nothing'

const FILTER_FIELD_MIN_WIDTH = '13rem'

interface ExportResult {
  readonly fileName: string
  readonly count: number
}

interface FilterDrafts {
  readonly since: string
  readonly until: string
  readonly actor: string
}

const EMPTY_FILTER_DRAFTS: FilterDrafts = {
  since: '',
  until: '',
  actor: '',
}

const ADDRESS_KEYS = [
  'since',
  'until',
  'action',
  'outcome',
  'actor',
  'cursor',
] as const

interface AddressState {
  readonly since: string | undefined
  readonly until: string | undefined
  readonly action: string
  readonly outcome: string
  readonly actor: string
  readonly cursors: readonly string[]
}

function parseAddressInstant(value: string | null): string | undefined {
  if (value === null || value === '') {
    return undefined
  }
  const time = Date.parse(value)
  return Number.isNaN(time) ? undefined : new Date(time).toISOString()
}

function readAddress(search: string): AddressState {
  const query = new URLSearchParams(search)
  return {
    since: parseAddressInstant(query.get('since')),
    until: parseAddressInstant(query.get('until')),
    action: query.get('action') ?? '',
    outcome: query.get('outcome') ?? '',
    actor: query.get('actor') ?? '',
    cursors: query.getAll('cursor').filter((cursor) => cursor !== ''),
  }
}

/** The query string for `state`, keeping every parameter of `base` the page does not own. */
function buildSearch(base: string, state: AddressState): string {
  const query = new URLSearchParams(base)
  for (const key of ADDRESS_KEYS) {
    query.delete(key)
  }
  if (state.since !== undefined) {
    query.set('since', state.since)
  }
  if (state.until !== undefined) {
    query.set('until', state.until)
  }
  for (const key of ['action', 'outcome', 'actor'] as const) {
    if (state[key] !== '') {
      query.set(key, state[key])
    }
  }
  for (const cursor of state.cursors) {
    query.append('cursor', cursor)
  }
  const text = query.toString()
  return text === '' ? '' : `?${text}`
}

function parseSet(text: string): string[] {
  return uniqueTerms(
    text
      .split(/[\s,]+/)
      .map((part) => part.trim())
      .filter((part) => part !== ''),
  )
}

function draftTerms(
  values: readonly string[],
  input: string,
  normalize: (value: string) => string,
): string[] {
  return uniqueTerms([
    ...values.map(normalize),
    ...parseSet(input).map(normalize),
  ])
}

function sameTerms(left: readonly string[], right: readonly string[]): boolean {
  return (
    left.length === right.length &&
    left.every((value, index) => value === right[index])
  )
}

function sameTermSet(left: readonly string[], right: readonly string[]): boolean {
  const leftSet = new Set(left)
  const rightSet = new Set(right)
  if (leftSet.size !== rightSet.size) {
    return false
  }
  for (const value of leftSet) {
    if (!rightSet.has(value)) {
      return false
    }
  }
  return true
}

function toInstant(
  local: string,
  timeZone: string,
  occurrence: 'earlier' | 'later',
  preserved?: string,
): string | undefined {
  if (local === '') {
    return undefined
  }
  const wallClock = toWallClock(local)
  if (wallClock === undefined) {
    return undefined
  }
  const resolved = wallClockToInstant(wallClock, timeZone, {
    overlap: occurrence,
  })
  if (resolved === null) {
    return undefined
  }
  if (preserved !== undefined) {
    const preservedClock = instantToWallClock(preserved, timeZone)
    if (
      preservedClock !== null &&
      sameReading(preservedClock, wallClock)
    ) {
      return preserved
    }
  }
  return resolved.toISOString()
}

function sameReading(left: WallClock, right: WallClock): boolean {
  return (
    left.year === right.year &&
    left.month === right.month &&
    left.day === right.day &&
    left.hour === right.hour &&
    left.minute === right.minute &&
    (left.second ?? 0) === (right.second ?? 0)
  )
}


function wallClockDraft(clock: WallClock): string {
  const pad = (value: number, width = 2): string =>
    String(value).padStart(width, '0')
  const base = `${pad(clock.year, 4)}-${pad(clock.month)}-${pad(clock.day)}T${pad(clock.hour)}:${pad(clock.minute)}`
  const second = clock.second ?? 0
  return second === 0 ? base : `${base}:${pad(second)}`
}

function instantDraft(instant: string | undefined, timeZone: string): string {
  if (instant === undefined) {
    return ''
  }
  const clock = instantToWallClock(instant, timeZone)
  return clock === null ? '' : wallClockDraft(clock)
}

function draftMatchesInstant(
  local: string,
  instant: string | undefined,
  timeZone: string,
  occurrence: 'earlier' | 'later',
): boolean {
  if (local === '') {
    return instant === undefined
  }
  const resolved = toInstant(local, timeZone, occurrence, instant)
  return resolved !== undefined && resolved === instant
}

function boundProblemKey(problem: BoundProblem): string {
  return problem === 'outOfRange'
    ? 'audit.filters.timeOutOfRange'
    : 'audit.filters.timeUnavailable'
}

/** AuditPage reads, exports and links the platform's audit records. `basePath`
 * is the query page's matched path; a row's action links to the record's
 * detail page below it, and absent leaves the action as plain text. */
export function AuditPage({ basePath }: { readonly basePath?: string }) {
  const { t, i18n } = useAdminUiTranslation()
  const operations = useAdminOperations()
  const formatTime = useFormatInstant()
  const displayTimeZone = useResolvedTimeZone()

  const [initial] = useState(() => readAddress(window.location.search))
  const [sinceInstant, setSinceInstant] = useState<string | undefined>(
    initial.since,
  )
  const [untilInstant, setUntilInstant] = useState<string | undefined>(
    initial.until,
  )
  const [actionValues, setActionValues] = useState<readonly string[]>(() =>
    parseSet(initial.action),
  )
  const [outcomeValues, setOutcomeValues] = useState<readonly string[]>(() =>
    parseSet(initial.outcome),
  )
  const [actionInput, setActionInput] = useState('')
  const [outcomeInput, setOutcomeInput] = useState('')
  const [appliedActions, setAppliedActions] = useState<readonly string[]>(() =>
    parseSet(initial.action),
  )
  const [appliedOutcomes, setAppliedOutcomes] = useState<readonly string[]>(() =>
    parseSet(initial.outcome),
  )
  const [actor, setActor] = useState(initial.actor)
  const form = useForm<FilterDrafts>({
    defaultValues: {
      since: instantDraft(initial.since, displayTimeZone),
      until: instantDraft(initial.until, displayTimeZone),
      actor: initial.actor,
    },
  })
  const drafts = form.watch()
  const sinceInput = useRef<HTMLInputElement>(null)
  const untilInput = useRef<HTMLInputElement>(null)
  const filterGroup = useRef<HTMLDivElement>(null)
  const [cursors, setCursors] = useState<readonly string[]>(() => [
    '',
    ...initial.cursors,
  ])
  const [page, setPage] = useState(initial.cursors.length)
  // The ref guards a second activation in the same tick, before the re-render
  // that loads the control.
  const [exporting, setExporting] = useState(false)
  const [exportError, setExportError] = useState<string | null>(null)
  const [exportResult, setExportResult] = useState<ExportResult | null>(null)
  const exportInFlight = useRef(false)

  const auditVocabulary = useAuditVocabulary()
  const vocabularyLookup = auditVocabulary.lookup
  const vocabularyPending = auditVocabulary.status === 'pending'
  const vocabularyFailed = auditVocabulary.status === 'failed'

  const appliedActors = useMemo(() => parseSet(actor), [actor])
  const canonicalActions = useMemo(
    () => uniqueTerms(appliedActions.map(vocabularyLookup.normalizeAction)),
    [appliedActions, vocabularyLookup],
  )
  const canonicalOutcomes = useMemo(
    () => uniqueTerms(appliedOutcomes.map(vocabularyLookup.normalizeOutcome)),
    [appliedOutcomes, vocabularyLookup],
  )
  const draftActions = draftTerms(
    actionValues,
    actionInput,
    vocabularyLookup.normalizeAction,
  )
  const draftOutcomes = draftTerms(
    outcomeValues,
    outcomeInput,
    vocabularyLookup.normalizeOutcome,
  )
  const cursor = cursors[page] ?? ''

  useEffect(() => {
    const nextActions = uniqueTerms(
      appliedActions.map(vocabularyLookup.normalizeAction),
    )
    if (!sameTerms(nextActions, appliedActions)) {
      setAppliedActions(nextActions)
    }
    const nextActionValues = uniqueTerms(
      actionValues.map(vocabularyLookup.normalizeAction),
    )
    if (!sameTerms(nextActionValues, actionValues)) {
      setActionValues(nextActionValues)
    }
    const nextOutcomes = uniqueTerms(
      appliedOutcomes.map(vocabularyLookup.normalizeOutcome),
    )
    if (!sameTerms(nextOutcomes, appliedOutcomes)) {
      setAppliedOutcomes(nextOutcomes)
    }
    const nextOutcomeValues = uniqueTerms(
      outcomeValues.map(vocabularyLookup.normalizeOutcome),
    )
    if (!sameTerms(nextOutcomeValues, outcomeValues)) {
      setOutcomeValues(nextOutcomeValues)
    }
  }, [
    vocabularyLookup,
    appliedActions,
    actionValues,
    appliedOutcomes,
    outcomeValues,
  ])

  const draftsDirty =
    !draftMatchesInstant(
      drafts.since,
      sinceInstant,
      displayTimeZone,
      'earlier',
    ) ||
    !draftMatchesInstant(
      drafts.until,
      untilInstant,
      displayTimeZone,
      'later',
    ) ||
    !sameTermSet(draftActions, canonicalActions) ||
    !sameTermSet(draftOutcomes, canonicalOutcomes) ||
    drafts.actor !== actor

  const previousTimeZone = useRef(displayTimeZone)
  useEffect(() => {
    if (previousTimeZone.current === displayTimeZone) {
      return
    }
    previousTimeZone.current = displayTimeZone
    const current = form.getValues()
    const regenerate = (instant: string | undefined, draft: string): string => {
      if (instant === undefined) {
        return draft
      }
      const clock = instantToWallClock(instant, displayTimeZone)
      return clock === null ? draft : wallClockDraft(clock)
    }
    const since = regenerate(sinceInstant, current.since)
    const until = regenerate(untilInstant, current.until)
    form.setValue('since', since)
    form.setValue('until', until)
    const sinceProblem = boundProblem(since, displayTimeZone)
    const untilProblem = boundProblem(until, displayTimeZone)
    if (sinceProblem === null) {
      form.clearErrors('since')
    } else {
      form.setError('since', {
        type: 'manual',
        message: boundProblemKey(sinceProblem),
      })
    }
    if (untilProblem === null) {
      form.clearErrors('until')
    } else {
      form.setError('until', {
        type: 'manual',
        message: boundProblemKey(untilProblem),
      })
    }
  }, [displayTimeZone, sinceInstant, untilInstant, form])

  // An until whose following minute no Date represents excludes nothing, so
  // the read and the export carry no until for it.
  const readUntil =
    untilInstant === undefined ? undefined : inclusiveUntil(untilInstant)
  const appliedFilters = useMemo(
    () => ({
      ...(sinceInstant === undefined ? {} : { since: sinceInstant }),
      ...(readUntil === undefined ? {} : { until: readUntil }),
      ...(canonicalActions.length === 0
        ? {}
        : { action: vocabularyLookup.expandActions(canonicalActions) }),
      ...(canonicalOutcomes.length === 0
        ? {}
        : { outcome: vocabularyLookup.expandOutcomes(canonicalOutcomes) }),
      ...(appliedActors.length === 0 ? {} : { actor: appliedActors }),
    }),
    [
      sinceInstant,
      readUntil,
      canonicalActions,
      canonicalOutcomes,
      vocabularyLookup,
      appliedActors,
    ],
  )

  const params = useMemo(
    () => ({
      ...appliedFilters,
      ...(cursor === '' ? {} : { cursor }),
      limit: DEFAULT_LIMIT,
    }),
    [appliedFilters, cursor],
  )

  const addressState: AddressState = {
    since: sinceInstant,
    until: untilInstant,
    action: canonicalActions.join(','),
    outcome: canonicalOutcomes.join(','),
    actor,
    cursors: cursors.slice(1, page + 1),
  }
  const addressSearch = buildSearch(window.location.search, addressState)
  useEffect(() => {
    if (addressSearch === window.location.search) {
      return
    }
    const { pathname, hash } = window.location
    window.history.replaceState(
      window.history.state,
      '',
      `${pathname}${addressSearch}${hash}`,
    )
  }, [addressSearch])

  const records = operations.useAuditRecords(params)
  const pageData = records.data

  const pageRefresh = usePageRefresh(
    [pageRefreshRead('audit-records', records)],
    () => undefined,
  )

  useEffect(() => {
    const next = pageData?.next
    if (next === undefined || next === '' || page + 1 < cursors.length) {
      return
    }
    setCursors((previous) => {
      const grown = [...previous]
      grown[page + 1] = next
      return grown
    })
  }, [pageData, page, cursors.length])

  const columns = auditRecordColumns({
    headers: {
      time: t('audit.column.time'),
      action: t('audit.column.action'),
      actor: t('audit.column.actor'),
      outcome: t('audit.column.outcome'),
    },
    formatTime: (occurredAt) => formatTime(occurredAt),
    detailHref:
      basePath === undefined
        ? undefined
        : (record) =>
            `${basePath}/${encodeURIComponent(record.id)}${addressSearch}`,
    vocabulary: vocabularyLookup,
  })

  const rows = pageData?.entries
  const hasNextPage = pageData?.next !== undefined && pageData.next !== ''
  const pending =
    (records.isPending && pageData === undefined) || vocabularyPending
  const hasAppliedFilters =
    sinceInstant !== undefined ||
    untilInstant !== undefined ||
    canonicalActions.length > 0 ||
    canonicalOutcomes.length > 0 ||
    appliedActors.length > 0
  const settledEmpty =
    !records.isError && rows !== undefined && rows.length === 0 && page === 0
  const timeWindow =
    sinceInstant !== undefined && untilInstant !== undefined
      ? t('audit.timeWindow.range', {
          since: formatTime(sinceInstant, { style: 'medium' }),
          until: formatTime(untilInstant, { style: 'medium' }),
        })
      : sinceInstant !== undefined
        ? t('audit.timeWindow.from', {
            since: formatTime(sinceInstant, { style: 'medium' }),
          })
        : untilInstant !== undefined
          ? t('audit.timeWindow.until', {
              until: formatTime(untilInstant, { style: 'medium' }),
            })
          : null
  const exportUnavailable = draftsDirty || settledEmpty

  const changePage = (nextPage: number) => {
    if (nextPage > page) {
      setCursors((previous) => {
        const grown = [...previous]
        grown[page + 1] = pageData?.next ?? ''
        return grown
      })
    }
    setPage(Math.max(0, nextPage))
  }

  const setBoundProblem = (
    name: 'since' | 'until',
    problem: BoundProblem | null,
  ) => {
    if (problem === null) {
      form.clearErrors(name)
      return
    }
    form.setError(name, {
      type: 'manual',
      message: boundProblemKey(problem),
    })
  }

  const draftsMatchApplied = (values: FilterDrafts): boolean =>
    draftMatchesInstant(
      values.since,
      sinceInstant,
      displayTimeZone,
      'earlier',
    ) &&
    draftMatchesInstant(
      values.until,
      untilInstant,
      displayTimeZone,
      'later',
    ) &&
    sameTermSet(draftActions, canonicalActions) &&
    sameTermSet(draftOutcomes, canonicalOutcomes) &&
    values.actor === actor

  const applyFilters = () => {
    const values = form.getValues()
    const sinceProblem = boundProblem(values.since, displayTimeZone)
    const untilProblem = boundProblem(values.until, displayTimeZone)
    setExportError(null)
    setExportResult(null)
    setBoundProblem('since', sinceProblem)
    setBoundProblem('until', untilProblem)
    if (sinceProblem !== null || untilProblem !== null) {
      if (sinceProblem !== null) {
        sinceInput.current?.focus()
      } else {
        untilInput.current?.focus()
      }
      return
    }
    const nextActions = draftTerms(
      actionValues,
      actionInput,
      vocabularyLookup.normalizeAction,
    )
    const nextOutcomes = draftTerms(
      outcomeValues,
      outcomeInput,
      vocabularyLookup.normalizeOutcome,
    )
    setSinceInstant(
      toInstant(values.since, displayTimeZone, 'earlier', sinceInstant),
    )
    setUntilInstant(
      toInstant(values.until, displayTimeZone, 'later', untilInstant),
    )
    setActionValues(nextActions)
    setActionInput('')
    setAppliedActions(nextActions)
    setOutcomeValues(nextOutcomes)
    setOutcomeInput('')
    setAppliedOutcomes(nextOutcomes)
    setActor(values.actor)
    setCursors([''])
    setPage(0)
  }

  const resetFilters = () => {
    form.reset(EMPTY_FILTER_DRAFTS)
    setSinceInstant(undefined)
    setUntilInstant(undefined)
    setActionValues([])
    setActionInput('')
    setAppliedActions([])
    setOutcomeValues([])
    setOutcomeInput('')
    setAppliedOutcomes([])
    setActor('')
    setExportError(null)
    setExportResult(null)
    setCursors([''])
    setPage(0)
  }

  // Clear filters unmounts with the filtered empty state, so focus moves to
  // the filter field group before the reset commits.
  const clearFilters = () => {
    filterGroup.current?.focus()
    resetFilters()
  }

  const startExport = async () => {
    const exportRecords = operations.exportAuditRecords
    if (
      vocabularyPending ||
      exportRecords === undefined ||
      exportInFlight.current
    ) {
      return
    }
    setExportError(null)
    setExportResult(null)
    // The control's unavailable state reflects the last render only: a draft
    // edited just before the click still reaches this handler, so this guard
    // is not redundant.
    if (!draftsMatchApplied(form.getValues())) {
      return
    }
    exportInFlight.current = true
    setExporting(true)
    const startedAt = new Date()
    try {
      const blob = await exportRecords(appliedFilters)
      const fileName = exportFileName(startedAt)
      const count = await countExportedRecords(blob.stream())
      saveBlob(blob, fileName)
      setExportResult({ fileName, count })
    } catch (error) {
      setExportError(errorCodeOf(error))
    } finally {
      exportInFlight.current = false
      setExporting(false)
    }
  }

  return (
    <Box>
      <AdminPageHeader
        title={t('audit.title')}
        breadcrumbs={[
          { label: t('shell.title') },
          { label: t('audit.title') },
        ]}
        actions={
          <>
            <RefreshStatus
              updatedAt={pageRefresh.updatedAt}
              announcements={pageRefresh.announcements}
            />
            <RefreshButton
              busy={pageRefresh.busy}
              label={t('common.refresh')}
              onClick={pageRefresh.refresh}
            />
          </>
        }
        sx={{ mb: 2 }}
      />

      <SectionCard sx={{ mb: 2 }}>
        <Box
          ref={filterGroup}
          role="group"
          aria-label={t('audit.filters.label')}
          tabIndex={-1}
          sx={{
            display: 'grid',
            gridTemplateColumns: `repeat(auto-fill, minmax(min(100%, ${FILTER_FIELD_MIN_WIDTH}), 1fr))`,
            columnGap: 2,
            rowGap: 2,
            alignItems: 'start',
          }}
        >
          <FormField
            name="since"
            control={form.control}
            render={({ field, invalid, errorMessage }) => (
              <TextField
                {...field}
                inputRef={sinceInput}
                size="small"
                type="datetime-local"
                onChange={(event) => {
                  field.onChange(event)
                  form.clearErrors('since')
                }}
                label={t('audit.filters.since')}
                error={invalid}
                helperText={errorMessage === null ? undefined : t(errorMessage)}
                slotProps={{
                  inputLabel: { shrink: true },
                  htmlInput: { lang: i18n.language },
                }}
              />
            )}
          />
          <FormField
            name="until"
            control={form.control}
            render={({ field, invalid, errorMessage }) => (
              <TextField
                {...field}
                inputRef={untilInput}
                size="small"
                type="datetime-local"
                onChange={(event) => {
                  field.onChange(event)
                  form.clearErrors('until')
                }}
                label={t('audit.filters.until')}
                error={invalid}
                helperText={errorMessage === null ? undefined : t(errorMessage)}
                slotProps={{
                  inputLabel: { shrink: true },
                  htmlInput: { lang: i18n.language },
                }}
              />
            )}
          />
          <AuditTermFilter
            label={t('audit.filters.action')}
            options={vocabularyLookup.actionOptions}
            value={actionValues}
            onChange={setActionValues}
            inputValue={actionInput}
            onInputChange={setActionInput}
            displayText={(value) =>
              vocabularyLookup.actionDisplayName(value) ?? value
            }
            normalize={vocabularyLookup.normalizeAction}
            placeholder={t('audit.filters.termPlaceholder')}
          />
          <AuditTermFilter
            label={t('audit.filters.outcome')}
            options={vocabularyLookup.outcomeOptions}
            value={outcomeValues}
            onChange={setOutcomeValues}
            inputValue={outcomeInput}
            onInputChange={setOutcomeInput}
            displayText={(value) =>
              vocabularyLookup.outcomeDisplayName(value) ?? value
            }
            normalize={vocabularyLookup.normalizeOutcome}
            placeholder={t('audit.filters.termPlaceholder')}
          />
          <FormField
            name="actor"
            control={form.control}
            render={({ field }) => (
              <TextField
                {...field}
                size="small"
                label={t('audit.filters.actor')}
                placeholder={t('audit.filters.valuePlaceholder')}
                slotProps={{ inputLabel: { shrink: true } }}
              />
            )}
          />
        </Box>
        {vocabularyFailed ? (
          <Box
            sx={{
              mt: 2,
              display: 'flex',
              flexWrap: 'wrap',
              alignItems: 'center',
              columnGap: 1,
              rowGap: 0.5,
            }}
          >
            <Typography variant="body2" color="text.secondary">
              {t('audit.vocabulary.unavailable')}
            </Typography>
            <ActionButton type="button" onClick={auditVocabulary.refetch}>
              {t('audit.vocabulary.retry')}
            </ActionButton>
          </Box>
        ) : null}
        <Box
          sx={{
            mt: 2,
            display: 'flex',
            flexWrap: 'wrap',
            alignItems: 'center',
            columnGap: 2,
            rowGap: 1,
          }}
        >
          {timeWindow === null ? null : (
            <Typography variant="body2" color="text.secondary">
              {timeWindow}
            </Typography>
          )}
          <ActionRow sx={{ flexGrow: 1 }}>
            <ActionButton type="button" onClick={resetFilters}>
              {t('audit.filters.reset')}
            </ActionButton>
            <ActionButton type="button" emphasis="primary" onClick={applyFilters}>
              {t('audit.filters.apply')}
            </ActionButton>
          </ActionRow>
        </Box>
      </SectionCard>

      {operations.exportAuditRecords === undefined ? null : (
        <Box
          sx={{
            mb: 1,
            display: 'flex',
            flexDirection: 'column',
            alignItems: 'flex-end',
            rowGap: 0.5,
          }}
        >
          <Box
            sx={{
              display: 'flex',
              flexWrap: 'wrap',
              justifyContent: 'flex-end',
              alignItems: 'center',
              columnGap: 2,
              rowGap: 0.5,
            }}
          >
            <Typography
              id={EXPORT_NOTE_ID}
              variant="caption"
              color="text.secondary"
            >
              {t('audit.export.note')}
            </Typography>
            <ActionButton
              type="button"
              busy={exporting || vocabularyPending}
              unavailable={exportUnavailable}
              unavailableDescribedBy={
                draftsDirty ? EXPORT_APPLY_FIRST_ID : EXPORT_NOTHING_ID
              }
              aria-describedby={EXPORT_NOTE_ID}
              onClick={() => {
                void startExport()
              }}
            >
              {t('audit.export.label')}
            </ActionButton>
          </Box>
          {draftsDirty ? (
            <Typography
              id={EXPORT_APPLY_FIRST_ID}
              variant="caption"
              color="text.secondary"
            >
              {t('audit.export.applyFirst')}
            </Typography>
          ) : settledEmpty ? (
            <Typography
              id={EXPORT_NOTHING_ID}
              variant="caption"
              color="text.secondary"
            >
              {t('audit.export.nothing')}
            </Typography>
          ) : null}
          <Typography
            role="status"
            variant="caption"
            color="text.secondary"
          >
            {exportResult === null
              ? null
              : t('audit.export.result', {
                  count: exportResult.count,
                  fileName: exportResult.fileName,
                })}
          </Typography>
          {exportError === null ? null : <InlineError code={exportError} />}
        </Box>
      )}

      <SectionCard flushContent>
        <AdminAsyncSection
          pending={pending}
          payload={rows}
          error={records.error}
          refreshing={records.isFetching}
          empty={false}
          headingLevel="h2"
          loading={
            <ListSkeleton
              label={t('audit.loading')}
              rows={[
                <Skeleton key="a" variant="text" width="62%" />,
                <Skeleton key="b" variant="text" width="48%" />,
              ]}
            />
          }
          errorState={{
            title: t('audit.error.title'),
            description: t('audit.error.description'),
            retryLabel: t('audit.retry'),
            onRetry: () => void records.refetch(),
          }}
        >
          {(settled) => (
            <DataTable
              rowVerticalAlign="top"
              rows={settled}
              columns={columns}
              rowKey={(record) => record.id}
              emptyHeadingLevel="h2"
              emptyTitle={
                hasAppliedFilters
                  ? t('audit.emptyFiltered.title')
                  : t('audit.empty.title')
              }
              emptyDescription={
                hasAppliedFilters
                  ? t('audit.emptyFiltered.description')
                  : t('audit.empty.description')
              }
              emptyAction={
                hasAppliedFilters ? (
                  <ActionButton type="button" onClick={clearFilters}>
                    {t('audit.emptyFiltered.clear')}
                  </ActionButton>
                ) : undefined
              }
            />
          )}
        </AdminAsyncSection>
      </SectionCard>

      {settledEmpty ? null : (
        <Box sx={{ mt: 2 }}>
          <TablePager
            key={JSON.stringify(appliedFilters)}
            count={-1}
            page={page}
            rowsPerPage={DEFAULT_LIMIT}
            rowsPerPageOptions={[DEFAULT_LIMIT]}
            onPageChange={changePage}
            onRowsPerPageChange={() => undefined}
            hasNext={hasNextPage}
            rowsOnPage={rows?.length}
            reading={records.isFetching}
          />
        </Box>
      )}
    </Box>
  )
}
