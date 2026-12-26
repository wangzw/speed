import { useId, useRef, useState } from 'react'
import type { ReactElement, ReactNode } from 'react'
import Box from '@mui/material/Box'
import Divider from '@mui/material/Divider'
import List from '@mui/material/List'
import ListItem from '@mui/material/ListItem'
import ListItemButton from '@mui/material/ListItemButton'
import ListItemIcon from '@mui/material/ListItemIcon'
import ListItemText from '@mui/material/ListItemText'
import Menu from '@mui/material/Menu'
import MenuItem from '@mui/material/MenuItem'
import { alpha } from '@mui/material/styles'
import Tooltip from '@mui/material/Tooltip'
import { useTranslation } from '@speed/i18n'
import { useRouteLinkProps } from '@speed/route-kit'
import { TenantMenuItems, TenantSwitchAnnouncement } from '@speed/tenancy-ui'
import type { TenantOption } from '@speed/tenancy-ui'
import { useInertBackground } from '@speed/ui-kit'
import {
  tenantDisplayName,
  TenantRosterFailure,
  usePersonalOrganization,
} from './chrome.js'
import type { DemoTenant } from './chrome.js'
import { DEMO_NAMESPACE } from './resources.js'

/** Props for the organization switch at the top of the navigation drawer. */
export interface OrganizationSwitcherProps {
  /** The organizations the account may enter, in display order. */
  readonly tenants: readonly DemoTenant[]
  /** The current organization's id; null when none has settled. */
  readonly tenantName: string | null
  /** Fired once with the id of the organization the user picked. */
  readonly onSelect: (tenantName: string) => void
  /** Whether the drawer is the collapsed icon-only rail. */
  readonly narrow?: boolean
  /** Closes a temporary drawer; called when a pick dismisses the menu. */
  readonly closeDrawer?: () => void
  /** The address of the create-organization page; absent hides the entry. */
  readonly createHref?: string
  /** Present while the roster read has failed; retries it. */
  readonly onRetryRoster?: () => void
  /** Whether the identity is an impersonation: the granted organization is stated and not switchable. */
  readonly impersonating?: boolean
}

interface OrganizationLabel {
  readonly name: string
  readonly marker: string
  readonly full: string
}

const rowIconSx = { minWidth: 0, mr: 0, justifyContent: 'center' } as const

const menuIconSx = {
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  flexShrink: 0,
  width: (theme: { spacing: (value: number) => string }) => theme.spacing(4.5),
  color: 'text.secondary',
} as const

function OrganizationTile({ name }: { readonly name: string }): ReactElement {
  const initial = (Array.from(name.trim())[0] ?? '').toUpperCase()
  return (
    <Box
      component="span"
      aria-hidden="true"
      data-initial={initial}
      sx={(theme) => ({
        display: 'inline-flex',
        alignItems: 'center',
        justifyContent: 'center',
        width: theme.spacing(3),
        height: theme.spacing(3),
        borderRadius: 0.75,
        bgcolor: 'action.hover',
        color: 'text.secondary',
        typography: 'caption',
        fontWeight: 600,
        lineHeight: 1,
        // Painted from the attribute so the row's visible text is only the name its accessible name repeats.
        '&::before': { content: 'attr(data-initial)' },
      })}
    />
  )
}

function CreateOrganizationMenuItem({
  href,
  onDismiss,
}: {
  readonly href: string
  readonly onDismiss: () => void
}): ReactElement {
  const { t } = useTranslation(DEMO_NAMESPACE)
  const link = useRouteLinkProps(href)
  return (
    <MenuItem
      component="a"
      href={link.href}
      onClick={(event) => {
        link.onClick(event)
        onDismiss()
      }}
    >
      <Box component="span" sx={menuIconSx} aria-hidden="true">
        <Box
          component="svg"
          viewBox="0 0 24 24"
          width={24}
          height={24}
          fill="none"
          stroke="currentColor"
          strokeWidth={2}
          strokeLinecap="round"
        >
          <path d="M12 5v14M5 12h14" />
        </Box>
      </Box>
      {t('organization.create')}
    </MenuItem>
  )
}

function ExpandGlyph(): ReactElement {
  return (
    <Box
      component="svg"
      aria-hidden="true"
      focusable="false"
      viewBox="0 0 24 24"
      width={16}
      height={16}
      fill="currentColor"
      sx={{ flex: '0 0 auto', ml: 1, color: 'text.secondary' }}
    >
      <path d="M12 5.83 15.17 9l1.41-1.41L12 3 7.41 7.59 8.83 9zm0 12.34L8.83 15l-1.41 1.41L12 21l4.59-4.59L15.17 15z" />
    </Box>
  )
}

function OrganizationName({
  label,
}: {
  readonly label: OrganizationLabel
}): ReactElement {
  return (
    <ListItemText
      sx={{ minWidth: 0, my: 0.5 }}
      slotProps={{ primary: { variant: 'body2', component: 'div' } }}
      primary={
        <Box component="span" sx={{ display: 'flex', minWidth: 0 }}>
          <Box
            component="span"
            aria-hidden="true"
            // A zero-width strut: the row is as tall as a body1 line, like the navigation rows.
            sx={{
              typography: 'body1',
              width: 0,
              overflow: 'hidden',
              '&::before': { content: '"\\200b"' },
            }}
          />
          <Box
            component="span"
            sx={{
              minWidth: 0,
              overflow: 'hidden',
              textOverflow: 'ellipsis',
              whiteSpace: 'nowrap',
              fontWeight: 600,
            }}
          >
            {label.name}
          </Box>
          {label.marker === '' ? null : (
            <Box
              component="span"
              sx={{
                flex: '0 0 auto',
                whiteSpace: 'pre',
                color: 'text.secondary',
                fontWeight: 400,
              }}
            >
              {label.marker}
            </Box>
          )}
        </Box>
      }
    />
  )
}

/**
 * The current organization at the top of the navigation drawer, and the menu
 * that switches it. A lone organization or an impersonation renders a plain
 * context row; the collapsed rail keeps only the initial.
 */
export function OrganizationSwitcher({
  tenants,
  tenantName,
  onSelect,
  narrow = false,
  closeDrawer,
  createHref,
  onRetryRoster,
  impersonating = false,
}: OrganizationSwitcherProps): ReactElement | null {
  const { t } = useTranslation(DEMO_NAMESPACE)
  const personal = usePersonalOrganization()
  const menuId = useId()
  const menuRef = useRef<HTMLDivElement>(null)
  const [anchorEl, setAnchorEl] = useState<HTMLElement | null>(null)
  const [anchorWidth, setAnchorWidth] = useState(0)
  const [switched, setSwitched] = useState<string | null>(null)
  const menuOpen = anchorEl !== null
  useInertBackground(menuOpen, menuRef)

  const options: readonly (TenantOption & { readonly tenant: DemoTenant })[] =
    tenants.map((tenant) => ({
      id: tenant.id,
      name: tenantDisplayName(tenant, personal.full),
      tenant,
    }))
  const current = options.find((option) => option.id === tenantName) ?? null
  if (impersonating && current === null) {
    return null
  }
  const others = options.filter((option) => option.id !== tenantName)
  const label: OrganizationLabel | null =
    current === null
      ? null
      : current.tenant.kind === 'personal'
        ? personal
        : { name: current.name, marker: '', full: current.name }
  const shownName = label?.name ?? t('userMenu.organizations')
  const fullName = label?.full ?? t('userMenu.organizations')
  const shownLabel: OrganizationLabel = label ?? {
    name: shownName,
    marker: '',
    full: fullName,
  }
  // The marker is one unbreakable run, so a wrapping tooltip never splits it across lines.
  const tooltipTitle: ReactNode =
    shownLabel.marker === '' ? (
      fullName
    ) : (
      <>
        {shownLabel.name}
        <Box component="span" sx={{ whiteSpace: 'nowrap' }}>
          {shownLabel.marker}
        </Box>
      </>
    )
  const switchable = !impersonating && others.length > 0
  const closeMenu = (): void => setAnchorEl(null)
  const dismiss = (): void => {
    closeMenu()
    closeDrawer?.()
  }
  const select = (nextId: string): void => {
    const picked = options.find((option) => option.id === nextId)
    onSelect(nextId)
    setSwitched(picked === undefined ? null : picked.name)
  }
  const rowSx = {
    px: narrow ? 1 : undefined,
    py: narrow ? undefined : 0.25,
    justifyContent: narrow ? 'center' : undefined,
  } as const
  const rowContent = (
    <>
      <ListItemIcon sx={narrow ? rowIconSx : undefined}>
        <OrganizationTile name={shownLabel.name} />
      </ListItemIcon>
      {narrow ? null : (
        <>
          <OrganizationName label={shownLabel} />
          {switchable ? <ExpandGlyph /> : null}
        </>
      )}
    </>
  )

  return (
    <Box data-testid="organization-switcher">
      <TenantSwitchAnnouncement tenantName={switched} />
      <List sx={{ pt: 1, pb: 1 }}>
        <ListItem disablePadding>
          {switchable ? (
            <Tooltip
              title={tooltipTitle}
              placement={narrow ? 'right' : 'bottom-start'}
            >
              <ListItemButton
                data-testid="organization-switcher-trigger"
                aria-label={fullName}
                aria-haspopup="menu"
                aria-expanded={menuOpen}
                aria-controls={menuOpen ? menuId : undefined}
                onClick={(event) => {
                  setAnchorWidth(event.currentTarget.offsetWidth)
                  setAnchorEl(event.currentTarget)
                }}
                sx={[
                  rowSx,
                  (theme) => ({
                    '&:hover': {
                      backgroundColor: alpha(theme.palette.primary.main, 0.08),
                    },
                  }),
                ]}
              >
                {rowContent}
              </ListItemButton>
            </Tooltip>
          ) : (
            <Tooltip
              title={tooltipTitle}
              placement={narrow ? 'right' : 'bottom-start'}
            >
              <Box
                role="group"
                aria-label={fullName}
                tabIndex={narrow ? 0 : undefined}
                sx={[
                  {
                    display: 'flex',
                    alignItems: 'center',
                    width: '100%',
                    boxSizing: 'border-box',
                    py: 1,
                    px: 2,
                    minWidth: 0,
                    typography: 'body1',
                  },
                  rowSx,
                ]}
              >
                {rowContent}
              </Box>
            </Tooltip>
          )}
        </ListItem>
      </List>
      {onRetryRoster === undefined ? null : (
        <Box sx={{ px: narrow ? 1 : 2, pb: 1 }}>
          <TenantRosterFailure onRetry={onRetryRoster} compact={narrow} />
        </Box>
      )}
      <Divider />
      {switchable ? (
        <Menu
          ref={menuRef}
          id={menuId}
          anchorEl={anchorEl}
          open={menuOpen}
          onClose={closeMenu}
          anchorOrigin={
            narrow
              ? { vertical: 'top', horizontal: 'right' }
              : { vertical: 'bottom', horizontal: 'center' }
          }
          transformOrigin={{
            vertical: 'top',
            horizontal: narrow ? 'left' : 'center',
          }}
          // Centred under a trigger that spans the drawer, the paper keeps the same inset on both sides; the default 16px edge margin would push it right of the drawer.
          marginThreshold={narrow ? undefined : 0}
          slotProps={{
            list: { 'aria-label': t('organization.switch') },
            paper: {
              sx: (theme) => ({
                ...(narrow
                  ? { minWidth: theme.spacing(30) }
                  : { width: `calc(${anchorWidth}px - ${theme.spacing(2)})` }),
                border: `1px solid ${theme.palette.divider}`,
                boxShadow: theme.shadows[12],
              }),
            },
          }}
        >
          <Box role="group" aria-label={t('userMenu.organizations')}>
            <TenantMenuItems
              tenants={others}
              currentTenantId={tenantName}
              onSelect={select}
              onDismiss={dismiss}
              leading={(tenant) => (
                <Box component="span" sx={menuIconSx}>
                  <OrganizationTile name={tenant.name} />
                </Box>
              )}
            />
          </Box>
          {createHref === undefined ? null : <Divider sx={{ my: 1 }} />}
          {createHref === undefined ? null : (
            <CreateOrganizationMenuItem href={createHref} onDismiss={dismiss} />
          )}
        </Menu>
      ) : null}
    </Box>
  )
}
