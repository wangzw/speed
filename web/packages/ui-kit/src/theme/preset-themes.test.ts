import { describe, expect, it } from 'vitest'
import type { Theme } from '@mui/material/styles'
import { asciiThemePreset, glassThemePreset } from '@speed/theme-presets'
import type { ThemePreset } from '@speed/theme-presets'
import { createAppTheme } from './createAppTheme.js'
import type { AppThemeMode } from './createAppTheme.js'

const ROLES = ['primary', 'secondary', 'error', 'warning', 'info', 'success'] as const

/** The palette slots and surface roles a built theme takes from the color tokens. */
function colorProjection(theme: Theme): unknown {
  const { palette } = theme
  return {
    roles: Object.fromEntries(
      ROLES.map((role) => {
        const { main, light, dark, contrastText } = palette[role]
        return [role, { main, light, dark, contrastText }]
      }),
    ),
    text: {
      primary: palette.text.primary,
      secondary: palette.text.secondary,
      disabled: palette.text.disabled,
    },
    background: { default: palette.background.default, paper: palette.background.paper },
    divider: palette.divider,
    grey: { ...palette.grey },
    surface: theme.surface,
  }
}

function tones(main: string, light: string, dark: string, contrastText: string) {
  return { main, light, dark, contrastText }
}

const SLATE_GREY = {
  50: '#F8FAFC',
  100: '#F1F5F9',
  200: '#E2E8F0',
  300: '#CBD5E1',
  400: '#94A3B8',
  500: '#64748B',
  600: '#475569',
  700: '#334155',
  800: '#1E293B',
  900: '#0F172A',
  A100: '#F1F5F9',
  A200: '#E2E8F0',
  A400: '#94A3B8',
  A700: '#334155',
}

const GLASS_DIVIDER_DARK = 'rgba(232, 248, 246, 0.28)'

const GLASS_DARK_CARD_SHEEN = {
  rim: 'rgba(236, 253, 250, 0.62)',
  shade: 'rgba(0, 0, 0, 0.45)',
  glow: 'rgba(120, 214, 226, 0.12)',
}

const GLASS_DARK = {
  roles: {
    primary: tones('#84D0CC', '#84D0CC', '#9DD9D6', '#0F172A'),
    secondary: tones('#B6C3EC', '#B6C3EC', '#C5CFF0', '#0F172A'),
    error: tones('#FFA8A6', '#FFA8A6', '#FFB9B8', '#0F172A'),
    warning: tones('#F5D06E', '#F5D06E', '#F7D98B', '#0F172A'),
    info: tones('#8DD0F0', '#8DD0F0', '#A4D9F3', '#0F172A'),
    success: tones('#A8E3A0', '#A8E3A0', '#B9E9B3', '#0F172A'),
  },
  text: { primary: '#F8FAFC', secondary: '#CBD5E1', disabled: '#64748B' },
  background: { default: '#0F172A', paper: '#1E293B' },
  divider: GLASS_DIVIDER_DARK,
  grey: SLATE_GREY,
  surface: {
    page: { fill: '#0F172A', borderColor: GLASS_DIVIDER_DARK, borderWidth: 0 },
    container: {
      fill: 'rgba(255, 255, 255, 0.07)',
      borderColor: 'rgba(228, 250, 247, 0.36)',
      borderWidth: 1,
      elevation: 2,
      backdropFilter: 'blur(22px) saturate(110%)',
      elevationOverlay: false,
      sheen: GLASS_DARK_CARD_SHEEN,
      solidFill: '#203A3C',
      refraction: 8,
    },
    overlay: {
      fill: 'rgba(255, 255, 255, 0.1)',
      borderColor: 'rgba(228, 250, 247, 0.42)',
      borderWidth: 1,
      elevation: 8,
      backdropFilter: 'blur(32px) saturate(110%)',
      elevationOverlay: false,
      sheen: {
        rim: 'rgba(236, 253, 250, 0.7)',
        shade: 'rgba(0, 0, 0, 0.5)',
        glow: 'rgba(120, 214, 226, 0.14)',
      },
      solidFill: '#274042',
      refraction: 10,
    },
    header: {
      fill: 'transparent',
      borderColor: 'rgba(228, 250, 247, 0.5)',
      borderWidth: 1,
      elevationOverlay: false,
    },
    backdrop: { color: 'rgba(2, 12, 12, 0.6)', backdropFilter: 'none' },
    nested: {
      fill: 'rgba(2, 26, 26, 0.32)',
      borderColor: 'rgba(228, 250, 247, 0.36)',
      borderWidth: 1,
      elevation: 0,
      elevationOverlay: false,
      sheen: GLASS_DARK_CARD_SHEEN,
      solidFill: '#163031',
    },
  },
}

const DEFAULT_LIGHT_GREY = {
  50: '#F6F7F4',
  100: '#F2F4F0',
  200: '#E3E7E0',
  300: '#D5DBD2',
  400: '#A7AFA5',
  500: '#858E84',
  600: '#58616C',
  700: '#3E4752',
  800: '#2B3340',
  900: '#1C2736',
  A100: '#F2F4F0',
  A200: '#E3E7E0',
  A400: '#A7AFA5',
  A700: '#3E4752',
}

const GLASS_DIVIDER = 'rgba(10, 42, 46, 0.28)'

const GLASS_LIGHT_CARD_SHEEN = {
  rim: 'rgba(255, 255, 255, 0.85)',
  shade: 'rgba(10, 42, 46, 0.14)',
  gloss: 'rgba(255, 255, 255, 0.42)',
}

const GLASS_LIGHT = {
  roles: {
    primary: tones('#0E5956', '#84D0CC', '#0A4341', '#FFFFFF'),
    secondary: tones('#34467E', '#B6C3EC', '#25325C', '#FFFFFF'),
    error: tones('#991B1B', '#FFA8A6', '#7F1D1D', '#FFFFFF'),
    warning: tones('#78350F', '#F5D06E', '#451A03', '#FFFFFF'),
    info: tones('#0C4A6E', '#8DD0F0', '#082F49', '#FFFFFF'),
    success: tones('#14532D', '#A8E3A0', '#052E16', '#FFFFFF'),
  },
  text: { primary: '#1C2736', secondary: '#475569', disabled: '#9AA19A' },
  background: { default: '#F2F4F0', paper: '#FFFFFF' },
  divider: GLASS_DIVIDER,
  grey: DEFAULT_LIGHT_GREY,
  surface: {
    page: { fill: '#F2F4F0', borderColor: GLASS_DIVIDER, borderWidth: 0 },
    container: {
      fill: 'rgba(255, 255, 255, 0.5)',
      borderColor: 'rgba(10, 42, 46, 0.30)',
      borderWidth: 1,
      elevation: 2,
      backdropFilter: 'blur(22px) saturate(180%)',
      sheen: GLASS_LIGHT_CARD_SHEEN,
      solidFill: '#EAF4F2',
      refraction: 8,
    },
    overlay: {
      fill: 'rgba(255, 255, 255, 0.7)',
      borderColor: 'rgba(10, 42, 46, 0.26)',
      borderWidth: 1,
      elevation: 8,
      backdropFilter: 'blur(32px) saturate(180%)',
      sheen: {
        rim: 'rgba(255, 255, 255, 0.9)',
        shade: 'rgba(10, 42, 46, 0.12)',
        gloss: 'rgba(255, 255, 255, 0.5)',
      },
      solidFill: '#F2F8F7',
      refraction: 10,
    },
    header: { fill: 'transparent', borderColor: 'rgba(10, 42, 46, 0.22)', borderWidth: 1 },
    backdrop: { color: 'rgba(12, 66, 82, 0.18)', backdropFilter: 'blur(6px)' },
    nested: {
      fill: 'rgba(255, 255, 255, 0.4)',
      borderColor: 'rgba(10, 42, 46, 0.14)',
      borderWidth: 1,
      elevation: 0,
      sheen: { ...GLASS_LIGHT_CARD_SHEEN, shade: 'transparent', gloss: 'transparent' },
      solidFill: '#F2F8F7',
    },
  },
}

const ASCII_GREY = {
  50: '#DCFCE7',
  100: '#BBF7D0',
  200: '#86EFAC',
  300: '#86EFAC',
  400: '#4ADE80',
  500: '#22C55E',
  600: '#16A34A',
  700: '#166534',
  800: '#08120B',
  900: '#050A06',
  A100: '#BBF7D0',
  A200: '#86EFAC',
  A400: '#4ADE80',
  A700: '#166534',
}

const ASCII_RULE = '#16A34A'

const ASCII_LIGHT = {
  roles: {
    primary: tones('#15803D', '#4ADE80', '#166534', '#F0FDF4'),
    secondary: tones('#B45309', '#FBBF24', '#92400E', '#F0FDF4'),
    error: tones('#B91C1C', '#FCA5A5', '#991B1B', '#F0FDF4'),
    warning: tones('#B45309', '#FBBF24', '#92400E', '#F0FDF4'),
    info: tones('#0369A1', '#7DD3FC', '#075985', '#F0FDF4'),
    success: tones('#15803D', '#4ADE80', '#166534', '#F0FDF4'),
  },
  text: { primary: '#052E16', secondary: '#166534', disabled: '#4D7C0F' },
  background: { default: '#F0FDF4', paper: '#DCFCE7' },
  divider: ASCII_RULE,
  grey: ASCII_GREY,
  surface: {
    page: { fill: '#F0FDF4', borderColor: ASCII_RULE, borderWidth: 1 },
    container: { fill: '#DCFCE7', borderColor: ASCII_RULE, borderWidth: 1 },
    overlay: { fill: '#DCFCE7', borderColor: ASCII_RULE, borderWidth: 1 },
    header: { fill: '#DCFCE7', borderColor: ASCII_RULE, borderWidth: 1 },
  },
}

const ASCII_DARK = {
  roles: {
    primary: tones('#4ADE80', '#4ADE80', '#6EE599', '#050A06'),
    secondary: tones('#FBBF24', '#FBBF24', '#FCCC50', '#050A06'),
    error: tones('#FCA5A5', '#FCA5A5', '#FDB7B7', '#050A06'),
    warning: tones('#FBBF24', '#FBBF24', '#FCCC50', '#050A06'),
    info: tones('#7DD3FC', '#7DD3FC', '#97DCFD', '#050A06'),
    success: tones('#4ADE80', '#4ADE80', '#6EE599', '#050A06'),
  },
  text: { primary: '#DCFCE7', secondary: '#86EFAC', disabled: '#22C55E' },
  background: { default: '#050A06', paper: '#08120B' },
  divider: '#166534',
  grey: ASCII_GREY,
  surface: {
    page: { fill: '#050A06', borderColor: ASCII_RULE, borderWidth: 1 },
    container: { fill: '#08120B', borderColor: ASCII_RULE, borderWidth: 1, elevationOverlay: false },
    overlay: { fill: '#08120B', borderColor: ASCII_RULE, borderWidth: 1, elevationOverlay: false },
    header: { fill: '#050A06', borderColor: ASCII_RULE, borderWidth: 1, elevationOverlay: false },
  },
}

const PINNED: ReadonlyArray<readonly [ThemePreset, AppThemeMode, unknown]> = [
  [glassThemePreset, 'light', GLASS_LIGHT],
  [glassThemePreset, 'dark', GLASS_DARK],
  [asciiThemePreset, 'light', ASCII_LIGHT],
  [asciiThemePreset, 'dark', ASCII_DARK],
]

describe('presets that keep their own colors', () => {
  for (const [preset, mode, expected] of PINNED) {
    it(`keeps the ${preset.id} ${mode} palette and surfaces whatever the default tree carries`, () => {
      const { theme } = createAppTheme(preset.tokens, undefined, mode)
      expect(colorProjection(theme)).toStrictEqual(expected)
    })
  }

  it('keeps the glass light canvas', () => {
    const { theme } = createAppTheme(glassThemePreset.tokens)
    const baseline = theme.components?.MuiCssBaseline?.styleOverrides as unknown as (
      theme: Theme,
    ) => { body: Record<string, unknown> }
    expect(baseline(theme).body.backgroundImage).toBe(
      'radial-gradient(circle 44vmax at 78% 82%, #E2FFF6, transparent), ' +
        'radial-gradient(circle 40vmax at 14% 16%, #8CE9DB, transparent), ' +
        'radial-gradient(circle 34vmax at 90% 8%, #ABE2FA, transparent), ' +
        'linear-gradient(160deg, #D5E9E5, #BEDCE7)',
    )
  })
})
