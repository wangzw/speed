/**
 * SettingsPage is the console's settings read-write page over the global
 * layer or a chosen tenant's layer: a layer choice, a namespace navigation
 * beside a paged table of the declared settings and a sticky save bar that
 * writes every changed item in one batch.
 */

import { Fragment, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { ChangeEvent, ReactNode } from 'react'
import Box from '@mui/material/Box'
import List from '@mui/material/List'
import ListItem from '@mui/material/ListItem'
import ListItemButton from '@mui/material/ListItemButton'
import ListItemText from '@mui/material/ListItemText'
import MenuItem from '@mui/material/MenuItem'
import Skeleton from '@mui/material/Skeleton'
import Switch from '@mui/material/Switch'
import TextField from '@mui/material/TextField'
import Typography from '@mui/material/Typography'
import useMediaQuery from '@mui/material/useMediaQuery'
import { useTheme } from '@mui/material/styles'
import {
  ActionButton,
  CopyButton,
  DataTable,
  EmptyState,
  ListSkeleton,
  SectionCard,
  primaryColumnMaxWidthSx,
  useActivationGuard,
  useInertSelectMenu,
  useWriteFeedback,
  visuallyHiddenSx,
} from '@speed/ui-kit'
import type { DataTableColumn } from '@speed/ui-kit'
import type { Theme } from '@mui/material/styles'
import { AdminAsyncSection, isForbidden } from './internal/async-section.js'
import { PendingConfirmDialog, usePendingConfirm } from './internal/confirm.js'
import { useAdminUiErrorText } from './internal/error-text.js'
import { useAdminHasFeature } from './internal/features.js'
import { settingTypeKey } from './internal/setting-type.js'
import { TenantScope } from './internal/tenant-scope.js'
import { RefreshButton } from '@speed/ui-kit'
import { useAdminUiTranslation } from './internal/translation.js'
import {
  pageRefreshRead,
  usePageRefresh,
} from '@speed/ui-kit'
import { WriteFeedbackRegion } from './internal/write-feedback.js'
import { settingKeyRest, useAdminOperations } from './operations.js'
import { AdminPageHeader } from './internal/page-header.js'
import type {
  AdminOperations,
  AdminRemoveSettingInput,
  AdminSetSettingInput,
  AdminSetting,
} from './operations.js'
import type { UseMutationResult, UseQueryResult } from '@tanstack/react-query'

const ALL = ''

const DEFAULT_ROWS_PER_PAGE = 10

const VALUE_COLUMN_WIDTH = '12rem'

// Fixed so a row gaining its restore control, or a state label changing, does
// not move the value column.
const STATE_COLUMN_WIDTH = '8rem'

const ACTIONS_COLUMN_WIDTH = '10rem'

function settingTitleId(key: string): string {
  return `settings-title-${key}`
}

function settingKeyId(key: string): string {
  return `settings-key-${key}`
}

type ValueControl = 'select' | 'switch' | 'text'

function valueControl(setting: AdminSetting): ValueControl {
  if (setting.sensitive) {
    return 'text'
  }
  if (setting.control === 'select' && setting.options.length > 0) {
    return 'select'
  }
  if (
    setting.control === 'switch' &&
    (setting.value === 'true' || setting.value === 'false')
  ) {
    return 'switch'
  }
  return 'text'
}

type SettingOption = AdminSetting['options'][number]

function selectOptions(
  setting: AdminSetting,
  current: string,
): readonly SettingOption[] {
  return setting.options.some((option) => option.value === current)
    ? setting.options
    : [{ value: current, label: current }, ...setting.options]
}

type ValueControlProps = {
  readonly setting: AdminSetting
  readonly value: string
  readonly labelledBy: string
  readonly describedBy: string | undefined
  readonly failed: boolean
  readonly readOnly: boolean
  readonly onChange: (value: string) => void
}

function SettingSelect({
  setting,
  value,
  labelledBy,
  describedBy,
  failed,
  readOnly,
  onChange,
}: ValueControlProps) {
  const menu = useInertSelectMenu()
  return (
    <TextField
      select
      size="small"
      value={value}
      // A zero basis with a full-width minimum keeps the selected label out of
      // the table's intrinsic column width, so a long label cannot move the
      // fixed value column.
      sx={{ width: 0, minWidth: '100%' }}
      onChange={(event) => onChange(event.target.value)}
      error={failed}
      slotProps={{
        select: {
          ...menu,
          readOnly,
          SelectDisplayProps: {
            'aria-labelledby': labelledBy,
            'aria-describedby': describedBy,
            'aria-invalid': failed ? true : undefined,
          },
        },
      }}
    >
      {selectOptions(setting, value).map((option) => (
        <MenuItem key={option.value} value={option.value}>
          {option.label}
        </MenuItem>
      ))}
    </TextField>
  )
}

function SettingSwitch({
  value,
  labelledBy,
  describedBy,
  failed,
  readOnly,
  onChange,
}: ValueControlProps) {
  const { t } = useAdminUiTranslation()
  const checked = value === 'true'
  // Focusable while a write is in flight: a natively disabled switch would
  // drop the focus its activation gave it.
  const toggle = useActivationGuard(
    (event: ChangeEvent<HTMLInputElement>) =>
      onChange(event.target.checked ? 'true' : 'false'),
    { busy: false, unavailable: readOnly },
  )
  return (
    <Box sx={{ display: 'flex', alignItems: 'center', columnGap: 1 }}>
      <Switch
        edge="start"
        checked={checked}
        onChange={toggle}
        slotProps={{
          input: {
            'aria-labelledby': labelledBy,
            'aria-describedby': describedBy,
            'aria-disabled': readOnly ? 'true' : undefined,
            'aria-invalid': failed ? true : undefined,
          },
        }}
      />
      <Typography variant="body2">
        {checked ? t('settings.switch.on') : t('settings.switch.off')}
      </Typography>
    </Box>
  )
}

const INVALID_VALUE_CODE = 'settings.invalid_value'

const SAVE_STATUS_ID = 'settings-save-status'

const FEEDBACK_ID = 'settings-feedback'

const TENANT_HINT_ID = 'settings-tenant-hint'

const LAYER_HINT_ID = 'settings-layer-hint'

type SettingsLayer = 'global' | 'tenant'

const NAMED_KEY_LIMIT = 3

// The copy control's width plus its leading margin: change it with ui-kit's
// CopyButton size (a small IconButton around a 16px icon).
const COPY_CONTROL_ALLOWANCE = '2rem'

function narrowContainer(theme: Theme): string {
  return theme.containerQueries.down('md')
}

function NoBreak({ children }: { readonly children: ReactNode }) {
  return (
    <Box component="span" sx={{ whiteSpace: 'nowrap' }}>
      {children}
    </Box>
  )
}

// An inline block, so the segment wraps whole rather than at a hyphen.
function HyphenatedRun({
  children,
  carriesCopy = false,
}: {
  readonly children: ReactNode
  readonly carriesCopy?: boolean
}) {
  return (
    <Box
      component="span"
      sx={(theme) => ({
        display: 'inline-block',
        width: 'max-content',
        maxWidth: '100%',
        whiteSpace: 'normal',
        overflowWrap: 'break-word',
        ...(carriesCopy
          ? {
              // Room for the copy control past the key cap, so a segment that
              // fits the cap is not split at a hyphen for it.
              [theme.containerQueries.up('md')]: {
                maxWidth: `calc(100% + ${COPY_CONTROL_ALLOWANCE})`,
              },
            }
          : {}),
      })}
    >
      {children}
    </Box>
  )
}

// The label wraps only the last segment's key text: a label may not hold
// another labelable descendant, so the copy control sits beside it in the same
// segment.
function keyText(part: string, labelFor: string | undefined): ReactNode {
  return labelFor === undefined ? part : <label htmlFor={labelFor}>{part}</label>
}

// WebKit ignores `<wbr>` inside nowrap, so the last segment and the copy
// control are nowrap.
function keyLine(key: string, copy: ReactNode, labelFor?: string): ReactNode {
  const parts = key.split('.')
  const lastIndex = parts.length - 1
  return parts.map((part, index) => {
    if (index < lastIndex) {
      const text = `${part}.`
      return (
        <Fragment key={index}>
          {part.includes('-') ? <HyphenatedRun>{text}</HyphenatedRun> : text}
          <wbr />
        </Fragment>
      )
    }
    const cut = part.lastIndexOf('-') + 1
    if (cut === 0) {
      return (
        <NoBreak key={index}>
          {keyText(part, labelFor)}
          {copy}
        </NoBreak>
      )
    }
    return (
      <HyphenatedRun key={index} carriesCopy>
        {labelFor === undefined ? (
          <>
            {part.slice(0, cut)}
            <NoBreak>{part.slice(cut)}</NoBreak>
          </>
        ) : (
          <label htmlFor={labelFor}>
            {part.slice(0, cut)}
            <NoBreak>{part.slice(cut)}</NoBreak>
          </label>
        )}
        {copy}
      </HyphenatedRun>
    )
  })
}

function stackedRowsSx(theme: Theme) {
  return {
    // Anchors the clipped header row.
    position: 'relative',
    [narrowContainer(theme)]: {
      '& thead': visuallyHiddenSx,
      '& table, & tbody': { display: 'block' },
      '& tbody tr': {
        display: 'grid',
        gridTemplateColumns: 'minmax(0, 1fr) auto',
        columnGap: theme.spacing(2),
        alignItems: 'start',
        paddingBlock: theme.spacing(1),
        borderBottom: `1px solid ${theme.palette.divider}`,
      },
      '& tbody td': {
        display: 'block',
        width: 'auto',
        minWidth: 0,
        paddingBlock: theme.spacing(0.5),
        borderBottom: 'none',
      },
      '& tbody td:nth-of-type(-n+2)': { gridColumn: '1 / -1' },
    },
  }
}

// The empty alternative text keeps the label out of the accessibility tree,
// where the clipped header row already names the column.
function stackedLabelSx(theme: Theme) {
  return {
    [narrowContainer(theme)]: {
      '&::before': {
        content: 'attr(data-label) / ""',
        display: 'block',
        ...theme.typography.caption,
        color: theme.palette.text.secondary,
        marginBottom: theme.spacing(0.5),
      },
    },
  }
}

type SettingState = 'default' | 'overridden'

// State comes from `has_row`, not the text: a written empty string is also
// empty, and a sensitive item shows the mask.
function settingState(setting: AdminSetting): SettingState {
  return setting.has_row ? 'overridden' : 'default'
}

function removalLandingKey(
  settled: readonly AdminSetting[],
  key: string,
): string | null {
  const index = settled.findIndex((setting) => setting.key === key)
  if (index === -1) {
    return null
  }
  for (let next = index + 1; next < settled.length; next += 1) {
    const candidate = settled[next]
    if (candidate !== undefined && candidate.has_row) {
      return candidate.key
    }
  }
  for (let previous = index - 1; previous >= 0; previous -= 1) {
    const candidate = settled[previous]
    if (candidate !== undefined && candidate.has_row) {
      return candidate.key
    }
  }
  return null
}

type SettingsRow = AdminSetting

// `tenant` names the tenant layer read; undefined reads the global layer.
interface SettingsOperations {
  readonly useList: (
    tenant: string | undefined,
  ) => UseQueryResult<readonly SettingsRow[], unknown>
  readonly useNamespace: (
    namespace: string | undefined,
    tenant: string | undefined,
  ) => UseQueryResult<readonly SettingsRow[], unknown>
  readonly useSetSetting: () => UseMutationResult<
    void,
    unknown,
    AdminSetSettingInput
  >
  readonly useRemoveSetting: () => UseMutationResult<
    void,
    unknown,
    AdminRemoveSettingInput
  >
}

function usePlatformSettingsOperations(
  operations: AdminOperations,
): SettingsOperations {
  return {
    useList: (tenant) => operations.useSettings(undefined, tenant),
    useNamespace: (namespace, tenant) => operations.useSettings(namespace, tenant),
    useSetSetting: () => operations.useSetSetting(),
    useRemoveSetting: () => operations.useRemoveSetting(),
  }
}

/**
 * SettingsPage renders the platform surface's settings over the global layer,
 * or over a tenant's layer chosen from the roster while `tenant.admin` is
 * present. The organization surface mounts `OrganizationSecurityPage` instead.
 */
export function SettingsPage() {
  const operations = useAdminOperations()
  const hasFeature = useAdminHasFeature()
  const data = usePlatformSettingsOperations(operations)
  return (
    <SettingsPageBody
      operations={data}
      tenantLayerOffered={hasFeature('tenant.admin')}
    />
  )
}

function SettingsPageBody({
  operations,
  tenantLayerOffered,
}: {
  readonly operations: SettingsOperations
  readonly tenantLayerOffered: boolean
}) {
  const { t } = useAdminUiTranslation()
  const theme = useTheme()
  const wide = useMediaQuery(theme.breakpoints.up('md'))
  const namespaceMenu = useInertSelectMenu()
  const layerMenu = useInertSelectMenu()
  const [layer, setLayer] = useState<SettingsLayer>('global')
  const [tenant, setTenant] = useState('')
  // The chosen tenant stays across a trip to the global layer and back.
  const layerTenant =
    tenantLayerOffered && layer === 'tenant' ? tenant : undefined
  const needTenant = layerTenant === ''
  const scopeKey = layerTenant === undefined ? 'global' : `tenant:${layerTenant}`
  const [selected, setSelected] = useState<string>(ALL)
  const [drafts, setDrafts] = useState<Record<string, string>>({})
  const [page, setPage] = useState(0)
  const [rowsPerPage, setRowsPerPage] = useState(DEFAULT_ROWS_PER_PAGE)
  // The settlement pages by the current size, not one captured when the save
  // started.
  const rowsPerPageRef = useRef(rowsPerPage)
  useEffect(() => {
    rowsPerPageRef.current = rowsPerPage
  }, [rowsPerPage])
  const [failedKey, setFailedKey] = useState<string | null>(null)
  const feedback = useWriteFeedback()
  const resolveErrorText = useAdminUiErrorText()
  const failureCode =
    feedback.outcome !== null && feedback.outcome.kind === 'failure'
      ? feedback.outcome.code
      : null
  const failureText = failureCode === null ? null : resolveErrorText(failureCode)

  const allSettings = operations.useList(layerTenant)
  const settings = operations.useNamespace(
    selected === ALL ? undefined : selected,
    layerTenant,
  )
  const setSetting = operations.useSetSetting()
  const removeSetting = operations.useRemoveSetting()
  const confirm = usePendingConfirm()
  // Row removals share the batch's scope; this names the row whose own removal
  // is in flight.
  const [removingKey, setRemovingKey] = useState<string | null>(null)
  const removeButtons = useRef(new Map<string, HTMLButtonElement>())
  const tableContainer = useRef<HTMLDivElement | null>(null)
  const pendingRemoval = useRef<{
    readonly key: string
    readonly fallbackKey: string | null
  } | null>(null)

  const pageRefresh = usePageRefresh(
    [
      pageRefreshRead(
        `settings:${scopeKey}:${selected === ALL ? '*' : selected}`,
        settings,
      ),
      pageRefreshRead(`settings:${scopeKey}:*`, allSettings),
    ],
    () => {
      setFailedKey(null)
      feedback.reset()
    },
  )

  useEffect(() => {
    setDrafts({})
    setPage(0)
    setFailedKey(null)
    feedback.reset()
  }, [selected, feedback.reset])

  // A layer or tenant change is a context change: the previous context's
  // drafts, page and result go in the same update as the change itself.
  const switchScope = (apply: () => void) => {
    setDrafts({})
    setPage(0)
    setFailedKey(null)
    feedback.reset()
    apply()
  }

  // A settled failure scrolls the failed row into view: block 'center' clears
  // the sticky save bar, and reduced motion jumps instead of animating.
  useEffect(() => {
    if (feedback.outcome?.kind !== 'failure' || failedKey === null) {
      return
    }
    const row = Array.from(
      tableContainer.current?.querySelectorAll<HTMLElement>('[data-setting-key]') ??
        [],
    ).find((element) => element.dataset.settingKey === failedKey)
    if (row === undefined) {
      return
    }
    const reduceMotion =
      window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false
    row.scrollIntoView?.({
      behavior: reduceMotion ? 'auto' : 'smooth',
      block: 'center',
    })
  }, [feedback.outcome])

  // A landed removal takes its row's control away: focus moves to the
  // replacement control, or the table container, in the same commit.
  useLayoutEffect(() => {
    const pending = pendingRemoval.current
    if (pending === null || removeButtons.current.has(pending.key)) {
      return
    }
    pendingRemoval.current = null
    const active = document.activeElement
    if (active !== null && active !== document.body) {
      return
    }
    const fallback =
      pending.fallbackKey === null
        ? undefined
        : removeButtons.current.get(pending.fallbackKey)
    const target = fallback ?? tableContainer.current
    target?.focus()
  }, [settings.data])

  const namespaces = useMemo(() => {
    const set = new Set<string>()
    for (const setting of allSettings.data ?? []) {
      set.add(setting.namespace)
    }
    return [...set].sort((a, b) => a.localeCompare(b))
  }, [allSettings.data])
  // A language switch re-reads the namespaces; the chosen one stays an option meanwhile, so the select's value is always among its options.
  const namespaceOptions =
    selected === ALL || namespaces.includes(selected) ? namespaces : [selected, ...namespaces]

  const items = settings.data
  const pending = settings.isPending && items === undefined
  // A refusal replaces the content, so a cached payload must not leave the save
  // bar standing beside the placeholder.
  const registerItems =
    items !== undefined && items.length > 0 && !isForbidden(settings.error)
      ? items
      : undefined
  const isUnsaved = (setting: SettingsRow): boolean =>
    drafts[setting.key] !== undefined && drafts[setting.key] !== setting.value
  const changedItems = (settled: readonly SettingsRow[]): readonly SettingsRow[] =>
    settled.filter(isUnsaved)
  const changedRows =
    registerItems === undefined ? [] : changedItems(registerItems)
  // The slice is taken here so a removal's landing place is chosen among the
  // controls rendered with it.
  const pageRows =
    registerItems === undefined
      ? []
      : registerItems.slice(
          page * rowsPerPage,
          page * rowsPerPage + rowsPerPage,
        )
  // While a write is in flight the namespace buttons stay focusable but inert.
  const navigate = useActivationGuard(
    (namespace: string) => setSelected(namespace),
    { busy: false, unavailable: feedback.pending },
  )

  const savedMessage = (keys: readonly string[]): string => {
    const [only] = keys
    if (keys.length === 1 && only !== undefined) {
      return t('settings.savedOne', { key: only })
    }
    const separator = t('settings.listSeparator')
    if (keys.length <= NAMED_KEY_LIMIT) {
      return t('settings.savedFew', {
        count: keys.length,
        keys: keys.join(separator),
      })
    }
    return t('settings.savedMany', {
      count: keys.length,
      keys: keys.slice(0, NAMED_KEY_LIMIT).join(separator),
    })
  }

  const save = (settled: readonly SettingsRow[]) => {
    const changed = changedItems(settled)
    if (changed.length === 0) {
      return
    }
    setFailedKey(null)
    // One attempt for the whole batch: allSettled keeps submission order, so the
    // first rejected entry is the first failure.
    void feedback.run(async () => {
      const results = await Promise.allSettled(
        changed.map((setting) =>
          setSetting.mutateAsync({
            namespace: setting.namespace,
            key: settingKeyRest(setting.key, setting.namespace),
            value: drafts[setting.key] ?? '',
            tenant: layerTenant,
          }),
        ),
      )
      const landed = changed.filter(
        (_setting, index) => results[index]?.status === 'fulfilled',
      )
      setDrafts((previous) => {
        const next = { ...previous }
        for (const setting of landed) {
          delete next[setting.key]
        }
        return next
      })
      const failedIndex = results.findIndex(
        (result) => result.status === 'rejected',
      )
      if (failedIndex === -1) {
        return savedMessage(changed.map((setting) => setting.key))
      }
      const failedSetting = changed[failedIndex]
      if (failedSetting !== undefined) {
        setFailedKey(failedSetting.key)
        const rowIndex = settled.indexOf(failedSetting)
        setPage(Math.max(0, Math.floor(rowIndex / rowsPerPageRef.current)))
      }
      throw (results[failedIndex] as PromiseRejectedResult).reason
    })
  }

  const displayDefault = (setting: SettingsRow): string => {
    const control = valueControl(setting)
    if (control === 'select') {
      return (
        setting.options.find((option) => option.value === setting.default)
          ?.label ?? setting.default
      )
    }
    if (
      control === 'switch' &&
      (setting.default === 'true' || setting.default === 'false')
    ) {
      return setting.default === 'true'
        ? t('settings.switch.on')
        : t('settings.switch.off')
    }
    return setting.default
  }

  // A tenant layer's removal falls back to the global value or the declared
  // default, which this layer's view does not tell apart, so its copy names
  // neither value.
  const removalCopy = (setting: SettingsRow) => {
    if (layerTenant !== undefined) {
      const values = { key: setting.key, tenant: layerTenant }
      return {
        title: t('settings.tenantLayer.removeTitle'),
        message: t('settings.tenantLayer.removeMessage', values),
        confirmLabel: t('settings.tenantLayer.removeConfirm'),
        done: () => t('settings.tenantLayer.removed', values),
      }
    }
    const hasDefault = setting.default !== '' && !setting.sensitive
    const values = { key: setting.key, default: displayDefault(setting) }
    return {
      title: t('settings.restoreTitle'),
      message: hasDefault
        ? t('settings.restoreMessage', values)
        : t('settings.restoreMessageNoDefault', values),
      confirmLabel: t('settings.restoreConfirm'),
      done: () =>
        hasDefault
          ? t('settings.restored', values)
          : t('settings.restoredNoDefault', values),
    }
  }

  const restoreDefault = (setting: SettingsRow) => {
    const copy = removalCopy(setting)
    confirm.ask({
      title: copy.title,
      message: copy.message,
      confirmLabel: copy.confirmLabel,
      variant: 'default',
      run: () => {
        setFailedKey(null)
        pendingRemoval.current = {
          key: setting.key,
          fallbackKey: removalLandingKey(pageRows, setting.key),
        }
        setRemovingKey(setting.key)
        void feedback.run(async () => {
          try {
            await removeSetting.mutateAsync({
              namespace: setting.namespace,
              key: settingKeyRest(setting.key, setting.namespace),
              tenant: layerTenant,
            })
          } catch (error) {
            pendingRemoval.current = null
            throw error
          } finally {
            setRemovingKey(null)
          }
          return copy.done()
        })
      },
    })
  }

  const inlineError = (setting: SettingsRow): boolean =>
    failedKey === setting.key && failureCode === INVALID_VALUE_CODE

  const typeAndRule = (setting: SettingsRow): ReactNode => {
    const typeKey = settingTypeKey(setting.type)
    return (
      <>
        <span>{typeKey === null ? setting.type : t(typeKey)}</span>
        {setting.domain !== '' && (
          <span>{t('settings.field.allowedValues', { rule: setting.domain })}</span>
        )}
      </>
    )
  }

  const columns: DataTableColumn<SettingsRow>[] = [
    {
      id: 'key',
      header: t('settings.column.key'),
      // The key line breaks after its dots and the declaration is prose, so the
      // column sets no contentMaxWidth, which would bound the whole cell.
      cell: (setting) => {
        const unsaved = isUnsaved(setting)
        return (
          <Box
            data-setting-key={setting.key}
            data-unsaved={unsaved ? 'true' : undefined}
            data-label={t('settings.column.key')}
            sx={[
              {
                display: 'flex',
                flexDirection: 'column',
                rowGap: 0.25,
                minWidth: 0,
                ...(unsaved
                  ? {
                      borderLeft: 4,
                      borderColor: 'primary.main',
                      paddingLeft: 1,
                      marginLeft: -1.5,
                    }
                  : {}),
              },
              stackedLabelSx,
            ]}
          >
            {setting.title !== '' && (
              <Typography
                id={settingTitleId(setting.key)}
                variant="body2"
                sx={(theme) => ({
                  ...primaryColumnMaxWidthSx,
                  minWidth: 0,
                  whiteSpace: 'normal',
                  overflowWrap: 'break-word',
                  [narrowContainer(theme)]: { '&&': { maxWidth: 'none' } },
                })}
              >
                {setting.title}
              </Typography>
            )}
            <Typography
              variant={setting.title === '' ? 'body2' : 'caption'}
              color={setting.title === '' ? undefined : 'text.secondary'}
              data-setting-key-text=""
              sx={(theme) => ({
                ...primaryColumnMaxWidthSx,
                minWidth: 0,
                whiteSpace: 'normal',
                ...(setting.title === ''
                  ? {}
                  : { fontFamily: theme.typography.fontFamilyMono }),
                [narrowContainer(theme)]: { '&&': { maxWidth: 'none' } },
              })}
            >
              {keyLine(
                setting.key,
                <CopyButton
                  value={setting.key}
                  sx={{ marginLeft: 0.5, marginBlock: -0.5 }}
                />,
                valueControl(setting) === 'text'
                  ? `settings-value-${setting.key}`
                  : undefined,
              )}
            </Typography>
            <Box component="span" id={settingKeyId(setting.key)} hidden>
              {setting.key}
            </Box>
            {setting.sensitive && (
              <Typography variant="caption" color="text.secondary">
                {t('settings.field.sensitive')}
              </Typography>
            )}
            {setting.description !== '' && (
              <Typography
                variant="caption"
                color="text.secondary"
                sx={{ whiteSpace: 'normal', wordBreak: 'break-word' }}
              >
                {setting.description}
              </Typography>
            )}
            {setting.default !== '' && (
              <Typography
                variant="caption"
                color="text.secondary"
                sx={{ whiteSpace: 'normal', wordBreak: 'break-word' }}
              >
                {t('settings.field.defaultValue', { value: displayDefault(setting) })}
              </Typography>
            )}
            {inlineError(setting) && (
              <Box
                id={`settings-error-${setting.key}`}
                sx={{ display: 'flex', flexDirection: 'column', rowGap: 0.25 }}
              >
                <Typography variant="caption" color="error">
                  {failureText}
                </Typography>
                {valueControl(setting) === 'text' && (
                  <Typography
                    variant="caption"
                    color="text.secondary"
                    sx={{ display: 'flex', flexWrap: 'wrap', columnGap: 1 }}
                  >
                    {typeAndRule(setting)}
                  </Typography>
                )}
              </Box>
            )}
          </Box>
        )
      },
    },
    {
      id: 'value',
      header: t('settings.column.value'),
      width: VALUE_COLUMN_WIDTH,
      cell: (setting) => {
        const failed = failedKey !== null && setting.key === failedKey
        const control = valueControl(setting)
        const hintId = `settings-hint-${setting.key}`
        const failureTarget = inlineError(setting)
          ? `settings-error-${setting.key}`
          : FEEDBACK_ID
        const describedBy = failed
          ? failureTarget
          : control === 'text'
            ? hintId
            : undefined
        const labelledBy =
          setting.title === ''
            ? settingKeyId(setting.key)
            : `${settingTitleId(setting.key)} ${settingKeyId(setting.key)}`
        const value = drafts[setting.key] ?? setting.value
        const change = (next: string) => {
          if (failed) {
            setFailedKey(null)
            feedback.reset()
          }
          setDrafts((previous) => ({ ...previous, [setting.key]: next }))
        }
        const controlProps: ValueControlProps = {
          setting,
          value,
          labelledBy,
          describedBy,
          failed,
          readOnly: feedback.pending,
          onChange: change,
        }
        return (
          <Box
            data-label={t('settings.column.value')}
            sx={[
              { display: 'flex', flexDirection: 'column', rowGap: 0.5 },
              stackedLabelSx,
            ]}
          >
            {control === 'select' ? (
              <SettingSelect {...controlProps} />
            ) : control === 'switch' ? (
              <SettingSwitch {...controlProps} />
            ) : (
              <>
                <TextField
                  id={`settings-value-${setting.key}`}
                  size="small"
                  fullWidth
                  value={value}
                  onChange={(event) => change(event.target.value)}
                  error={failed}
                  slotProps={{
                    input: { readOnly: feedback.pending },
                    htmlInput: {
                      'aria-labelledby': labelledBy,
                      'aria-describedby': describedBy,
                    },
                  }}
                />
                <Typography
                  id={hintId}
                  variant="caption"
                  color="text.secondary"
                  sx={{
                    display: 'flex',
                    flexWrap: 'wrap',
                    columnGap: 1,
                    overflowWrap: 'anywhere',
                  }}
                >
                  {typeAndRule(setting)}
                </Typography>
              </>
            )}
          </Box>
        )
      },
    },
    {
      id: 'state',
      header: t('settings.column.state'),
      width: STATE_COLUMN_WIDTH,
      cellWrap: 'nowrap',
      cell: (setting) => (
        <Box data-label={t('settings.column.state')} sx={stackedLabelSx}>
          <Typography variant="body2" color="text.secondary">
            {t(`settings.state.${settingState(setting)}`)}
          </Typography>
          {isUnsaved(setting) && (
            <Typography variant="caption" color="primary">
              {t('settings.state.unsaved')}
            </Typography>
          )}
        </Box>
      ),
    },
    {
      id: 'actions',
      align: 'right',
      header: t('settings.column.actions'),
      width: ACTIONS_COLUMN_WIDTH,
      cellWrap: 'nowrap',
      // A declared default has no row to take back, so no restore control.
      cell: (setting) =>
        setting.has_row ? (
          <Box
            data-label={t('settings.column.actions')}
            sx={[
              { display: 'flex', flexDirection: 'column', alignItems: 'flex-end' },
              stackedLabelSx,
            ]}
          >
            <ActionButton
              ref={(element) => {
                if (element === null) {
                  removeButtons.current.delete(setting.key)
                } else {
                  removeButtons.current.set(setting.key, element)
                }
              }}
              type="button"
              size="small"
              aria-label={
                layerTenant === undefined
                  ? t('settings.restoreAria', { key: setting.key })
                  : t('settings.tenantLayer.removeAria', { key: setting.key })
              }
              busy={removingKey === setting.key}
              unavailable={removingKey !== setting.key && feedback.pending}
              onClick={() => restoreDefault(setting)}
            >
              {layerTenant === undefined
                ? t('settings.restore')
                : t('settings.tenantLayer.remove')}
            </ActionButton>
          </Box>
        ) : null,
    },
  ]

  const header = (
    <AdminPageHeader
      title={t('settings.title')}
      breadcrumbs={[{ label: t('shell.title') }, { label: t('settings.title') }]}
      actions={
        <RefreshButton
          busy={pageRefresh.busy}
          disabled={needTenant}
          writePending={feedback.pending}
          describedBy={TENANT_HINT_ID}
          disabledReason={t('settings.tenantLayer.needTenant.description')}
          label={t('common.refresh')}
          onClick={pageRefresh.refresh}
        />
      }
      sx={{ mb: 2 }}
    />
  )

  const layerChoice = tenantLayerOffered ? (
    <Box sx={{ mb: 2 }}>
      <Box sx={{ display: 'flex', flexWrap: 'wrap', alignItems: 'flex-start', gap: 1.5 }}>
        <TextField
          select
          size="small"
          label={t('settings.layer.label')}
          value={layer}
          disabled={feedback.pending}
          onChange={(event) => {
            const next = event.target.value === 'tenant' ? 'tenant' : 'global'
            switchScope(() => setLayer(next))
          }}
          slotProps={{ select: layerMenu }}
          sx={{ width: '10rem' }}
        >
          <MenuItem value="global">{t('settings.layer.global')}</MenuItem>
          <MenuItem value="tenant">{t('settings.layer.tenant')}</MenuItem>
        </TextField>
        {layer === 'tenant' && (
          <TenantScope
            value={tenant}
            onSelect={(next) => switchScope(() => setTenant(next))}
            disabled={feedback.pending}
            describedBy={LAYER_HINT_ID}
          />
        )}
      </Box>
      {layer === 'tenant' && (
        <Typography id={LAYER_HINT_ID} variant="body2" color="text.secondary" sx={{ mt: 1 }}>
          {t('settings.tenantLayer.hint')}
        </Typography>
      )}
    </Box>
  ) : null

  // With no tenant chosen there is nothing to read, and the prompt stands where
  // the namespaces and the table go. The header and the layer choice keep
  // their positions in both trees, so the selectors keep their focus.
  if (needTenant) {
    return (
      <Box>
        {header}
        {layerChoice}
        <EmptyState
          headingLevel="h2"
          title={t('settings.tenantLayer.needTenant.title')}
          description={
            <span id={TENANT_HINT_ID}>
              {t('settings.tenantLayer.needTenant.description')}
            </span>
          }
        />
        <PendingConfirmDialog state={confirm} cancelLabel={t('common.cancel')} />
      </Box>
    )
  }

  return (
    <Box>
      {header}
      {layerChoice}

      <Box
        sx={{
          display: 'flex',
          flexDirection: { xs: 'column', md: 'row' },
          gap: 3,
          // Below md the column must stretch, or the table scrolls inside a
          // min-content sliver.
          alignItems: { xs: 'stretch', md: 'flex-start' },
        }}
      >
        <Box
          component="nav"
          aria-label={t('settings.nav.label')}
          sx={{
            width: { xs: '100%', md: '13rem' },
            flexShrink: 0,
          }}
        >
          {wide ? (
            <SectionCard flushContent>
              <List dense>
                <ListItem disablePadding>
                  <ListItemButton
                    selected={selected === ALL}
                    aria-disabled={feedback.pending || undefined}
                    onClick={() => navigate(ALL)}
                  >
                    <ListItemText primary={t('settings.nav.all')} />
                  </ListItemButton>
                </ListItem>
                {namespaces.map((namespace) => (
                  <ListItem key={namespace} disablePadding>
                    <ListItemButton
                      selected={selected === namespace}
                      aria-disabled={feedback.pending || undefined}
                      onClick={() => navigate(namespace)}
                    >
                      <ListItemText primary={namespace} />
                    </ListItemButton>
                  </ListItem>
                ))}
              </List>
            </SectionCard>
          ) : (
            <TextField
              select
              fullWidth
              size="small"
              label={t('settings.nav.select')}
              value={selected}
              disabled={feedback.pending}
              onChange={(event) => navigate(event.target.value)}
              slotProps={{
                select: { ...namespaceMenu, displayEmpty: true },
                inputLabel: { shrink: true },
              }}
            >
              <MenuItem value={ALL}>{t('settings.nav.all')}</MenuItem>
              {namespaceOptions.map((namespace) => (
                <MenuItem key={namespace} value={namespace}>
                  {namespace}
                </MenuItem>
              ))}
            </TextField>
          )}
        </Box>

        {/* The sticky save bar sits under the section, not inside it, so the
            section's clipping does not pin it to the card. */}
        <Box sx={{ flex: 1, minWidth: 0 }}>
          <SectionCard flushContent>
            <AdminAsyncSection
              pending={pending}
              payload={items}
              error={settings.error}
              refreshing={settings.isFetching}
              empty={items !== undefined && items.length === 0}
              headingLevel="h2"
              loading={
                <ListSkeleton
                  label={t('settings.loading')}
                  rows={[
                    <Skeleton key="a" variant="text" width="58%" />,
                    <Skeleton key="b" variant="text" width="44%" />,
                  ]}
                />
              }
              errorState={{
                title: t('settings.error.title'),
                description: t('settings.error.description'),
                retryLabel: t('settings.retry'),
                onRetry: () => void settings.refetch(),
              }}
              emptyState={{
                title: t('settings.empty.title'),
                description: t('settings.empty.description'),
              }}
            >
              {(settled) => (
                // Programmatically focusable, not tabbable; a removal with no
                // target lands focus here.
                <Box
                  ref={tableContainer}
                  tabIndex={-1}
                  role="group"
                  aria-label={t('settings.tableLabel')}
                >
                  <Box sx={stackedRowsSx}>
                    <DataTable
                      rows={pageRows}
                      columns={columns}
                      rowKey={(setting) => `${setting.namespace}.${setting.key}`}
                      rowVerticalAlign="top"
                      pagination={{
                        page,
                        rowsPerPage,
                        count: settled.length,
                        // Paging and sizing change the slice the batch's
                        // result is read against. The handler checks stay as
                        // the layer under the pager's unavailable state.
                        unavailable: feedback.pending,
                        onPageChange: (value) => {
                          if (feedback.pending) return
                          setPage(value)
                        },
                        onRowsPerPageChange: (value) => {
                          if (feedback.pending) return
                          setRowsPerPage(value)
                          setPage(0)
                        },
                      }}
                    />
                  </Box>
                </Box>
              )}
            </AdminAsyncSection>
          </SectionCard>

          {registerItems !== undefined && (
            <Box
              component="div"
              sx={{
                position: 'sticky',
                bottom: 0,
                display: 'flex',
                flexWrap: 'wrap',
                alignItems: 'center',
                justifyContent: 'flex-end',
                gap: 2,
                paddingY: 2,
                paddingX: 3,
                borderTop: 1,
                borderColor: 'divider',
                backgroundColor: (theme) => theme.surface.container.fill,
                backdropFilter: (theme) =>
                  theme.surface.container.backdropFilter ?? 'none',
                WebkitBackdropFilter: (theme) =>
                  theme.surface.container.backdropFilter ?? 'none',
              }}
            >
              <Box id={FEEDBACK_ID} sx={{ flex: '1 1 20rem', minWidth: 0 }}>
                <WriteFeedbackRegion
                  outcome={feedback.outcome}
                  sx={{ marginTop: 0 }}
                  codeTexts={
                    failedKey === null
                      ? undefined
                      : {
                          [INVALID_VALUE_CODE]: t('settings.saveBar.invalidValue', {
                            key: failedKey,
                          }),
                        }
                  }
                />
              </Box>
              <Typography
                id={SAVE_STATUS_ID}
                variant="body2"
                color="text.secondary"
              >
                {changedRows.length > 0
                  ? t('settings.saveBar.pending', { count: changedRows.length })
                  : t('settings.saveBar.unchanged')}
              </Typography>
              <ActionButton
                type="button"
                emphasis="primary"
                // A row removal shares this scope but must not borrow the save
                // action's progress.
                busy={feedback.pending && removingKey === null}
                unavailable={feedback.pending || changedRows.length === 0}
                unavailableDescribedBy={
                  feedback.pending ? undefined : SAVE_STATUS_ID
                }
                onClick={() => save(registerItems)}
              >
                {t('settings.saveBar.save')}
              </ActionButton>
            </Box>
          )}
        </Box>
      </Box>

      <PendingConfirmDialog state={confirm} cancelLabel={t('common.cancel')} />
    </Box>
  )
}
