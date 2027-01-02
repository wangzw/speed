/**
 * Theme presets: named, ready-made token overrides. Each preset is a
 * TokensOverride, a diff against the default tree; display names belong to
 * the host's locale resources.
 */

import type { TokensOverride } from '@speed/tokens'

/** What a preset may change: everything except the layout and stacking contracts. */
export type ThemePresetTokens = Omit<TokensOverride, 'breakpoints' | 'zIndex'>

/** One named style: a token diff relative to the default tree. */
export interface ThemePreset {
  readonly id: string
  readonly tokens: ThemePresetTokens
}

function deepFreeze<T>(value: T): T {
  if (typeof value === 'object' && value !== null) {
    for (const child of Object.values(value as Record<string, unknown>)) {
      deepFreeze(child)
    }
    Object.freeze(value)
  }
  return value
}

function createPreset(id: string, tokens: ThemePresetTokens): ThemePreset {
  return deepFreeze({ id, tokens })
}

/** The baseline: no diff at all, byte-identical to the default token tree. */
export const classicThemePreset: ThemePreset = createPreset('classic', {})

/**
 * Glass: liquid glass -- large radii, translucent surfaces over a canvas
 * gradient with soft light spots, blur and saturation. Light raised surfaces
 * declare opacity but no fill and inherit the white paper; dark ones declare
 * a translucent light fill that sits above the darker canvas, so the
 * inherited dark paper never merges into it. Dark mode keeps a slate ramp of
 * its own: over the default dark page the translucent tiers would drop
 * secondary and error text below 4.5:1.
 */
export const glassThemePreset: ThemePreset = createPreset('glass', {
  color: {
    background: {
      // Light spots never darken the canvas under dark text. The brightest
      // dark spot is a deep blue with almost no green, the channel that costs
      // the most luminance once a menu over a card lifts and saturates it;
      // light text stays at 4.5:1 there, and the teal and cyan-blue stay dim.
      canvas: {
        light: {
          from: '#D5E9E5',
          to: '#BEDCE7',
          spots: [
            { color: '#E2FFF6', x: 78, y: 82, radius: 44 },
            { color: '#8CE9DB', x: 14, y: 16, radius: 40 },
            { color: '#ABE2FA', x: 90, y: 8, radius: 34 },
          ],
        },
        dark: {
          from: '#0F2B2D',
          to: '#0A1916',
          spots: [
            { color: '#010E0C', x: 30, y: 20, radius: 28 },
            { color: '#0C188C', x: 74, y: 80, radius: 46 },
            { color: '#002B4B', x: 94, y: 12, radius: 30 },
            { color: '#00302C', x: 10, y: 74, radius: 40 },
          ],
        },
      },
    },
    text: {
      secondary: '#475569',
    },
    neutralDark: {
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
      950: '#020617',
    },
    divider: 'rgba(10, 42, 46, 0.28)',
    dividerDark: 'rgba(232, 248, 246, 0.28)',
    semantic: {
      primary: {
        main: '#0E5956',
        light: '#84D0CC',
        lightDark: '#84D0CC',
        dark: '#0A4341',
        contrastText: '#FFFFFF',
      },
      secondary: {
        main: '#34467E',
        light: '#B6C3EC',
        lightDark: '#B6C3EC',
        dark: '#25325C',
        contrastText: '#FFFFFF',
      },
      error: {
        main: '#991B1B',
        light: '#FFA8A6',
        lightDark: '#FFA8A6',
        dark: '#7F1D1D',
        contrastText: '#FFFFFF',
      },
      info: {
        main: '#0C4A6E',
        light: '#8DD0F0',
        lightDark: '#8DD0F0',
        dark: '#082F49',
        contrastText: '#FFFFFF',
      },
      success: {
        main: '#14532D',
        light: '#A8E3A0',
        lightDark: '#A8E3A0',
        dark: '#052E16',
        contrastText: '#FFFFFF',
      },
      warning: {
        main: '#78350F',
        light: '#F5D06E',
        lightDark: '#F5D06E',
        dark: '#451A03',
        contrastText: '#FFFFFF',
      },
    },
  },
  shape: {
    borderRadius: 24,
    controlRadius: 12,
    nestedRadius: 16,
  },
  surface: {
    container: {
      opacity: 0.5,
      fillDark: '#FFFFFF',
      opacityDark: 0.07,
      borderColor: 'rgba(10, 42, 46, 0.30)',
      borderColorDark: 'rgba(228, 250, 247, 0.36)',
      borderWidth: 1,
      backdropFilter: 'blur(22px) saturate(180%)',
      backdropFilterDark: 'blur(22px) saturate(110%)',
      elevation: 2,
      // A dark gloss would lift the menus above it past the light text's
      // 4.5:1 floor, so dark mode lights only the edges: a rim over a fainter
      // border, a shade below and an inner glow.
      sheen: {
        rim: 'rgba(255, 255, 255, 0.85)',
        shade: 'rgba(10, 42, 46, 0.14)',
        gloss: 'rgba(255, 255, 255, 0.42)',
      },
      sheenDark: {
        rim: 'rgba(236, 253, 250, 0.62)',
        shade: 'rgba(0, 0, 0, 0.45)',
        glow: 'rgba(120, 214, 226, 0.12)',
      },
      refraction: 8,
    },
    overlay: {
      opacity: 0.7,
      fillDark: '#FFFFFF',
      opacityDark: 0.1,
      borderColor: 'rgba(10, 42, 46, 0.26)',
      borderColorDark: 'rgba(228, 250, 247, 0.42)',
      borderWidth: 1,
      backdropFilter: 'blur(32px) saturate(180%)',
      backdropFilterDark: 'blur(32px) saturate(110%)',
      elevation: 8,
      sheen: {
        rim: 'rgba(255, 255, 255, 0.9)',
        shade: 'rgba(10, 42, 46, 0.12)',
        gloss: 'rgba(255, 255, 255, 0.5)',
      },
      sheenDark: {
        rim: 'rgba(236, 253, 250, 0.7)',
        shade: 'rgba(0, 0, 0, 0.5)',
        glow: 'rgba(120, 214, 226, 0.14)',
      },
      refraction: 10,
    },
    header: {
      // The table header is the panel's own glass: a fill or backdrop filter
      // here would stack a second layer inside the panel's blur.
      fill: 'transparent',
      fillDark: 'transparent',
      borderColor: 'rgba(10, 42, 46, 0.22)',
      borderColorDark: 'rgba(228, 250, 247, 0.5)',
      borderWidth: 1,
    },
    backdrop: {
      color: 'rgba(12, 66, 82, 0.18)',
      colorDark: 'rgba(2, 12, 12, 0.6)',
      backdropFilter: 'blur(6px)',
      backdropFilterDark: 'none',
    },
    // A card inside a glass panel takes no second blur: a faint, glossless tile
    // in light mode, a recessed well in dark mode.
    nested: {
      opacity: 0.4,
      borderColor: 'rgba(10, 42, 46, 0.14)',
      sheen: { gloss: 'transparent', shade: 'transparent' },
      fillDark: '#021A1A',
      opacityDark: 0.32,
      elevation: 0,
    },
  },
  shadows: {
    1: '0 2px 12px rgba(2, 30, 33, 0.08)',
    2: '0 12px 36px -8px rgba(2, 30, 33, 0.22), 0 2px 8px rgba(2, 30, 33, 0.08)',
    4: '0 18px 48px -10px rgba(2, 30, 33, 0.24), 0 4px 12px rgba(2, 30, 33, 0.08)',
    8: '0 28px 64px -14px rgba(2, 30, 33, 0.3), 0 6px 16px rgba(2, 30, 33, 0.1), inset 0 1px 0 rgba(255, 255, 255, 0.16)',
    16: '0 40px 88px -18px rgba(2, 30, 33, 0.34), 0 8px 20px rgba(2, 30, 33, 0.12), inset 0 1px 0 rgba(255, 255, 255, 0.16)',
    24: '0 56px 120px -24px rgba(2, 30, 33, 0.38), 0 10px 24px rgba(2, 30, 33, 0.12), inset 0 1px 0 rgba(255, 255, 255, 0.16)',
  },
})

const ASCII_FONT_STACK =
  "ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, 'Liberation Mono', 'Courier New', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', monospace"

const ASCII_NEUTRAL = {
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
  950: '#020403',
}

/** ASCII: the terminal look -- one monospaced face, no radii, hard green rules, no shadows, a text glow. */
export const asciiThemePreset: ThemePreset = createPreset('ascii', {
  color: {
    background: {
      default: '#F0FDF4',
      paper: '#DCFCE7',
    },
    text: {
      primary: '#052E16',
      secondary: '#166534',
      disabled: '#4D7C0F',
    },
    divider: '#16A34A',
    neutral: ASCII_NEUTRAL,
    neutralDark: ASCII_NEUTRAL,
    semantic: {
      primary: {
        main: '#15803D',
        light: '#4ADE80',
        lightDark: '#4ADE80',
        dark: '#166534',
        contrastText: '#F0FDF4',
      },
      secondary: {
        main: '#B45309',
        light: '#FBBF24',
        lightDark: '#FBBF24',
        dark: '#92400E',
        contrastText: '#F0FDF4',
      },
      error: {
        main: '#B91C1C',
        light: '#FCA5A5',
        lightDark: '#FCA5A5',
        dark: '#991B1B',
        contrastText: '#F0FDF4',
      },
      info: {
        main: '#0369A1',
        light: '#7DD3FC',
        lightDark: '#7DD3FC',
        dark: '#075985',
        contrastText: '#F0FDF4',
      },
      success: {
        main: '#15803D',
        light: '#4ADE80',
        lightDark: '#4ADE80',
        dark: '#166534',
        contrastText: '#F0FDF4',
      },
      warning: {
        main: '#B45309',
        light: '#FBBF24',
        lightDark: '#FBBF24',
        dark: '#92400E',
        contrastText: '#F0FDF4',
      },
    },
  },
  typography: {
    fontFamily: {
      sans: ASCII_FONT_STACK,
    },
    textGlow: '0 0 4px rgba(34, 197, 94, 0.45)',
  },
  shape: {
    borderRadius: 0,
  },
  surface: {
    page: {
      borderColor: '#16A34A',
      borderWidth: 1,
    },
    container: {
      fillDark: ASCII_NEUTRAL[800],
      borderColor: '#16A34A',
      borderWidth: 1,
    },
    overlay: {
      fillDark: ASCII_NEUTRAL[800],
      borderColor: '#16A34A',
      borderWidth: 1,
    },
    header: {
      fillDark: ASCII_NEUTRAL[900],
      borderColor: '#16A34A',
      borderWidth: 1,
    },
  },
  shadows: {
    1: 'none',
    2: 'none',
    4: 'none',
    8: 'none',
    16: 'none',
    24: 'none',
  },
})

/** The shipped shelf, baseline first (the provider's fallback reads presets[0]). */
export const themePresets: readonly ThemePreset[] = Object.freeze([
  classicThemePreset,
  glassThemePreset,
  asciiThemePreset,
])
