/**
 * TenantScope: the tenant selector for tenant-addressed pages; its value is a
 * request argument, seeded by the `tenant` query parameter.
 */

import { useEffect, useRef, useState } from 'react'
import type { ReactNode, RefObject } from 'react'
import Box from '@mui/material/Box'
import Button from '@mui/material/Button'
import MenuItem from '@mui/material/MenuItem'
import TextField from '@mui/material/TextField'
import Typography from '@mui/material/Typography'
import { useInertSelectMenu } from '@speed/ui-kit'
import { isForbidden } from './async-section.js'
import { SelectorRow } from './selector-row.js'
import { useAdminUiTranslation } from './translation.js'
import { useAdminOperations } from '../operations.js'
import { displayNameOf } from '../TenantProfileFields.js'

/** The query parameter a tenant-addressed page reads its tenant from. */
export const TENANT_QUERY_PARAM = 'tenant'

/** The tenant name a query string names, or '' when the parameter is absent. */
export function tenantFromSearch(search: string): string {
  return new URLSearchParams(search).get(TENANT_QUERY_PARAM)?.trim() ?? ''
}

/** The tenant a page opens on from the current URL; '' outside a browser. */
export function tenantFromLocation(): string {
  return typeof window === 'undefined'
    ? ''
    : tenantFromSearch(window.location.search)
}

export interface TenantUrlSeed {
  /** The `tenant` query parameter's tenant, or '' when `defaultTenant` wins. */
  readonly tenant: string
  /** False once the seed has been judged; the page holds it across remounts. */
  readonly pending: RefObject<boolean>
}

/** The URL-seeded tenant and the ref that marks the seed judged. */
export function useTenantUrlSeed(defaultTenant: string | undefined): TenantUrlSeed {
  const [tenant] = useState(() =>
    defaultTenant === undefined ? tenantFromLocation() : '',
  )
  const pending = useRef(tenant !== '')
  return { tenant, pending }
}

export interface TenantScopeProps {
  /** The chosen tenant name, or '' when none is chosen. */
  readonly value: string
  /** Reports the chosen tenant name ('' clears the selection). */
  readonly onSelect: (tenant: string) => void
  /**
   * The tenant the page seeded from the URL ('' when none). Once the roster
   * first settles listing it as deleted, it is cleared through
   * `onSeedCleared`.
   */
  readonly seed?: string
  /** The seed's pending flag; the page holds it so a remount does not re-judge. */
  readonly seedPending?: RefObject<boolean>
  /** Clears a URL-seeded tenant the roster first settled listing as deleted. */
  readonly onSeedCleared?: () => void
  /**
   * Whether the selector is disabled. It stays natively disabled while a
   * write into any scope the chosen tenant addresses is in flight; the
   * write starts from another control, so focus is not on the selector.
   */
  readonly disabled?: boolean
  /** A control rendered in the selector's own row, to its right (the refresh). */
  readonly trailing?: ReactNode
  /** The id of text that describes the selector. */
  readonly describedBy?: string
}

/** The tenant selector, fed by the platform roster read. */
export function TenantScope({
  value,
  onSelect,
  seed,
  seedPending,
  onSeedCleared,
  disabled = false,
  trailing,
  describedBy,
}: TenantScopeProps) {
  const { t } = useAdminUiTranslation()
  const operations = useAdminOperations()
  const tenantMenu = useInertSelectMenu()
  const tenants = operations.useTenants()
  const roster = tenants.data
  const visible =
    roster === undefined
      ? []
      : roster.filter((tenant) => tenant.status !== 'deleted')
  const options = [
    ...visible.filter((tenant) => tenant.kind === 'business'),
    ...visible.filter((tenant) => tenant.kind !== 'business'),
  ]
  // A value seeded from the query string shows before the roster read
  // settles (and stays shown if the roster does not list it).
  const listed = options.some((tenant) => tenant.name === value)
  // value === seed: no re-selection has replaced the seed.
  const seedJudged = seed !== undefined && seed !== '' && value === seed
  const localSeedPending = useRef(seed !== undefined && seed !== '')
  const seedPendingRef = seedPending ?? localSeedPending

  useEffect(() => {
    if (!seedPendingRef.current || roster === undefined) {
      return
    }
    seedPendingRef.current = false
    const seededDeleted =
      seedJudged &&
      roster.some(
        (tenant) => tenant.name === seed && tenant.status === 'deleted',
      )
    if (seededDeleted) {
      onSeedCleared?.()
    }
  }, [seedPendingRef, roster, seed, seedJudged, onSeedCleared])

  const loading = tenants.isPending
  const forbidden = isForbidden(tenants.error)
  const failed =
    !loading && !forbidden && tenants.error !== null && tenants.error !== undefined
  const empty = roster !== undefined && roster.length === 0

  let helperText: ReactNode
  if (loading) {
    helperText = t('common.tenantLoading')
  } else if (forbidden) {
    helperText = t('common.tenantForbidden')
  } else if (failed) {
    helperText = (
      <Box component="span">
        {t('common.tenantLoadFailed')}{' '}
        <Button
          type="button"
          size="small"
          variant="text"
          onClick={() => void tenants.refetch()}
        >
          {t('common.tenantRetry')}
        </Button>
      </Box>
    )
  } else if (empty) {
    helperText = t('common.tenantEmpty')
  }

  const selectedLabel = (selected: string): string => {
    if (selected === '') {
      return t('common.tenantNone')
    }
    const listedTenant = options.find((tenant) => tenant.name === selected)
    return listedTenant === undefined
      ? selected
      : displayNameOf(listedTenant.display_name, listedTenant.name)
  }

  const selector = (
    <TextField
      select
      slotProps={{
        select: {
          ...tenantMenu,
          ...(describedBy === undefined
            ? {}
            : { SelectDisplayProps: { 'aria-describedby': describedBy } }),
          renderValue: (selected) => selectedLabel(selected as string),
        },
      }}
      size="small"
      label={t('common.tenant')}
      value={value}
      disabled={disabled || loading}
      helperText={helperText}
      onChange={(event) => {
        seedPendingRef.current = false
        onSelect(event.target.value)
      }}
      sx={{ minWidth: trailing === undefined ? 240 : 0 }}
    >
      <MenuItem value="">{t('common.tenantNone')}</MenuItem>
      {value !== '' && !listed && <MenuItem value={value}>{value}</MenuItem>}
      {options.map((tenant) => {
        const markerKey = tenant.system
          ? 'common.tenantKind.platform'
          : tenant.kind === 'personal'
            ? 'common.tenantKind.personal'
            : null
        return (
          <MenuItem key={tenant.name} value={tenant.name}>
            {displayNameOf(tenant.display_name, tenant.name)}
            {markerKey !== null && (
              <Typography
                component="span"
                variant="caption"
                color="text.secondary"
                sx={{ ml: 1 }}
              >
                {' '}
                {t(markerKey)}
              </Typography>
            )}
          </MenuItem>
        )
      })}
    </TextField>
  )
  if (trailing === undefined) {
    return selector
  }
  return (
    <SelectorRow selectorMaxWidth={240} trailing={trailing}>
      {selector}
    </SelectorRow>
  )
}
