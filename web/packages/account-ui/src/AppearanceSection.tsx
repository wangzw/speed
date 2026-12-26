/**
 * AppearanceSection: the controlled theme-preset picker on the account page.
 */

import Box from '@mui/material/Box'
import MenuItem from '@mui/material/MenuItem'
import TextField from '@mui/material/TextField'
import { SectionCard, useInertSelectMenu } from '@speed/ui-kit'
import { useAccountUiTranslation } from './internal/translation.js'

/** The colors a preset's swatch is drawn from, resolved by the host for the
 * color mode currently in effect. */
export interface ThemePresetSwatch {
  /** The preset's primary color, drawn as the dot. */
  readonly primary: string
  /** The page background color, drawn as the square's fill. */
  readonly surface: string
  /** The outline color of the square, at least 3:1 against `surface`. */
  readonly border: string
}

/** One preset the host offers: its id, its host-translated label and an
 * optional swatch. */
export interface ThemePresetChoice {
  /** The preset's id, matched against the section's selected value and
   * reported by `onChange`. */
  readonly id: string
  /** The choice's visible name, translated by the host. */
  readonly label: string
  /** The preset's colors in the current color mode; without it the choice
   * renders its name only. */
  readonly swatch?: ThemePresetSwatch
}

function PresetSwatch({ swatch }: { readonly swatch: ThemePresetSwatch }) {
  return (
    <Box
      aria-hidden="true"
      data-testid="theme-preset-swatch"
      sx={{
        display: 'inline-flex',
        alignItems: 'center',
        justifyContent: 'center',
        flexShrink: 0,
        boxSizing: 'border-box',
        width: '1.25em',
        height: '1.25em',
        marginInlineEnd: 1,
        border: 1,
        borderColor: swatch.border,
        // A share of the square's own width, so no preset's radius turns it into a circle.
        borderRadius: '20%',
        bgcolor: swatch.surface,
      }}
    >
      <Box
        sx={{
          width: '50%',
          height: '50%',
          borderRadius: '50%',
          bgcolor: swatch.primary,
        }}
      />
    </Box>
  )
}

/**
 * The host owns the preset list and the current selection; the section
 * holds no state.
 */
export interface AppearanceSectionProps {
  /** The preset choices the host offers, in display order. */
  readonly presets: readonly ThemePresetChoice[]
  /** The id of the currently selected preset. */
  readonly value: string
  /** Fired with the chosen preset's id. */
  readonly onChange: (id: string) => void
  /** Drop the control's own visible label; the accessible name stays. */
  readonly hideLabel?: boolean
}

/** The controlled theme-preset picker. */
export function AppearanceSection({
  presets,
  value,
  onChange,
  hideLabel = false,
}: AppearanceSectionProps) {
  const { t } = useAccountUiTranslation()
  const menu = useInertSelectMenu()

  return (
    <SectionCard
      title={t('appearance.title')}
      description={t('appearance.description')}
    >
      <TextField
        select
        fullWidth
        sx={{ maxWidth: '24rem' }}
        slotProps={{
          // displayEmpty keeps the select rendering when no option matches the value.
          select: {
            ...menu,
            displayEmpty: true,
            slotProps: {
              input: { 'aria-label': t('appearance.theme.label') },
            },
          },
          inputLabel: hideLabel ? undefined : { shrink: true },
        }}
        label={hideLabel ? undefined : t('appearance.theme.label')}
        helperText={t('appearance.theme.helper')}
        value={value}
        onChange={(event) => {
          onChange(event.target.value)
        }}
      >
        {presets.map((preset) => (
          <MenuItem key={preset.id} value={preset.id}>
            {preset.swatch !== undefined && (
              <PresetSwatch swatch={preset.swatch} />
            )}
            {preset.label}
          </MenuItem>
        ))}
      </TextField>
    </SectionCard>
  )
}
