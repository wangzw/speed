/**
 * RowActionMenu: a table row's controls gathered behind one trigger. The
 * trigger carries the row's accessible name; each menu item keeps its own
 * label, and a danger item is painted in the error colour with a warning icon
 * after it.
 */

import { useRef, useState, type MouseEvent, type ReactElement } from 'react'
import Box from '@mui/material/Box'
import Button from '@mui/material/Button'
import Menu from '@mui/material/Menu'
import MenuItem, { menuItemClasses } from '@mui/material/MenuItem'
import { alpha } from '@mui/material/styles'
import type { Theme } from '@mui/material/styles'
import { useActivationGuard, useInertBackground } from '@speed/ui-kit'
import { WarningIcon } from './icons.js'
import { useAdminUiTranslation } from './translation.js'

export interface RowAction {
  readonly key: string
  readonly label: string
  readonly onSelect: () => void
  readonly disabled?: boolean
  /** `'danger'` paints a destructive item in the error colour, with a warning icon after its label. */
  readonly tone?: 'danger'
}

// A dark theme's error.dark is its lighter hover shade. The neutral hover and
// focus overlays would lift the surface until no error shade holds 4.5:1, so a
// danger item tints them with the error colour instead; the focus ring, not
// the fill, is the focus indicator.
const DANGER_ITEM_SX = {
  color: (theme: Theme) =>
    theme.palette.mode === 'dark'
      ? theme.palette.error.dark
      : theme.palette.error.main,
  '&:hover': {
    backgroundColor: (theme: Theme) =>
      alpha(theme.palette.error.main, theme.palette.action.hoverOpacity),
  },
  [`&.${menuItemClasses.focusVisible}`]: {
    backgroundColor: (theme: Theme) =>
      alpha(theme.palette.error.main, theme.palette.action.focusOpacity),
  },
} as const

export interface RowActionMenuProps {
  /** Accessible name of the trigger, naming the row it belongs to. */
  readonly label: string
  readonly actions: readonly RowAction[]
  /** Whether the whole menu is unavailable, such as while a write is in flight; the trigger stays focusable and opens nothing. */
  readonly disabled?: boolean
  /** Marks the trigger when one of its actions was refused. */
  readonly invalid?: boolean
  /** The id of the failure text that describes the refused action. */
  readonly describedBy?: string
}

export function RowActionMenu({
  label,
  actions,
  disabled = false,
  invalid = false,
  describedBy,
}: RowActionMenuProps): ReactElement {
  const { t } = useAdminUiTranslation()
  const [anchor, setAnchor] = useState<HTMLElement | null>(null)
  const menuRef = useRef<HTMLDivElement>(null)
  useInertBackground(anchor !== null, menuRef)
  const openMenu = useActivationGuard(
    (event: MouseEvent<HTMLButtonElement>) => setAnchor(event.currentTarget),
    { busy: false, unavailable: disabled },
  )
  return (
    <>
      <Button
        type="button"
        size="small"
        variant="outlined"
        aria-label={label}
        aria-haspopup="menu"
        aria-expanded={anchor !== null}
        aria-invalid={invalid}
        aria-describedby={describedBy}
        aria-disabled={disabled ? true : undefined}
        onClick={openMenu}
      >
        {t('common.actions')}
      </Button>
      <Menu
        ref={menuRef}
        anchorEl={anchor}
        open={anchor !== null}
        onClose={() => setAnchor(null)}
        anchorOrigin={{ vertical: 'bottom', horizontal: 'right' }}
        transformOrigin={{ vertical: 'top', horizontal: 'right' }}
      >
        {actions.map((action) => (
          <MenuItem
            key={action.key}
            disabled={action.disabled ?? false}
            onClick={() => {
              setAnchor(null)
              action.onSelect()
            }}
            sx={action.tone === 'danger' ? DANGER_ITEM_SX : undefined}
          >
            {action.label}
            {action.tone === 'danger' && (
              <Box
                component="span"
                sx={{ display: 'inline-flex', marginLeft: 1 }}
              >
                <WarningIcon size={18} />
              </Box>
            )}
          </MenuItem>
        ))}
      </Menu>
    </>
  )
}
