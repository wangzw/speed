/** The surface system at the theme layer: role resolution, `theme.surface` and the component overrides. */

import type { CSSObject, Theme, ThemeOptions } from '@mui/material/styles'
import type { SpeedTokens, SurfaceRoleTokens } from '@speed/tokens'

/**
 * A surface role after inheritance, for the theme's mode: every field the
 * theme paints with is concrete. An absent `elevation` keeps the
 * component's own; an absent `backdropFilter` means no filter.
 */
export interface SurfaceThemeRole {
  /**
   * The resolved fill color with the mode's alpha applied (an inheriting
   * slot when the token gives no fill for the mode).
   */
  readonly fill: string
  /** The resolved border color; surfaces only draw it at `borderWidth > 0`. */
  readonly borderColor: string
  /** The border width in px; 0 when the token declares none. */
  readonly borderWidth: number
  /** The elevation to paint with, or undefined to keep the component's own. */
  readonly elevation?: number
  /** The backdrop filter to apply, or undefined for none. */
  readonly backdropFilter?: string
  /**
   * False when the role's papers drop the white tint MUI paints over an
   * elevation-variant Paper in dark mode: set in dark mode for a role whose
   * token gives `fillDark`. Absent, MUI's tint applies as MUI decides.
   */
  readonly elevationOverlay?: false
}

/**
 * The modal backdrop resolved for the theme's mode. An absent field keeps
 * MUI's default for it.
 */
export interface SurfaceThemeBackdrop {
  /** The backdrop color, its alpha included. */
  readonly color?: string
  /** The backdrop's CSS backdrop-filter value. */
  readonly backdropFilter?: string
}

/** The resolved surface roles, read by hosts and by the component overrides. */
export interface SurfaceTheme {
  readonly page: SurfaceThemeRole
  readonly container: SurfaceThemeRole
  readonly overlay: SurfaceThemeRole
  readonly header: SurfaceThemeRole
  /** The modal backdrop, present only when the tokens give `surface.backdrop`. */
  readonly backdrop?: SurfaceThemeBackdrop
}

/** The palette slots the surface contract inherits from. */
export interface SurfacePaletteSlots {
  readonly background: {
    readonly default: string
    readonly paper: string
  }
  readonly divider: string
}

/**
 * Applies the role's alpha to its fill. `#RRGGBB` becomes `rgba(...)`; any
 * other CSS color, a missing alpha or an opaque one is returned unchanged.
 */
function withOpacity(fill: string, opacity: number | undefined): string {
  if (opacity === undefined || opacity >= 1 || !/^#[0-9a-fA-F]{6}$/.test(fill)) {
    return fill
  }
  const value = Number.parseInt(fill.slice(1), 16)
  const red = (value >> 16) & 0xff
  const green = (value >> 8) & 0xff
  const blue = value & 0xff
  return `rgba(${red}, ${green}, ${blue}, ${opacity})`
}

/**
 * Resolves the optional surface tokens for `mode`. Dark mode reads each
 * `…Dark` field before its shared field, light mode the shared field only;
 * what neither gives inherits the theme's own slot: page from
 * `background.default`, container and overlay from `background.paper`,
 * borders from `divider`, header from neutral 50 in light mode and the
 * dark ramp's 900 (`neutralDark`, else `neutral`) in dark mode. The
 * picked alpha applies to the resolved fill. `backdrop` is present only
 * when the tokens give `surface.backdrop`.
 */
export function resolveSurfaceTheme(
  tokens: SpeedTokens,
  palette: SurfacePaletteSlots,
  mode: 'light' | 'dark',
): SurfaceTheme {
  const dark = mode === 'dark'
  const resolve = (
    role: SurfaceRoleTokens,
    fill: string,
  ): SurfaceThemeRole => {
    const backdropFilter = (dark ? role.backdropFilterDark : undefined) ?? role.backdropFilter
    return {
      fill: withOpacity(
        (dark ? role.fillDark : undefined) ?? role.fill ?? fill,
        (dark ? role.opacityDark : undefined) ?? role.opacity,
      ),
      borderColor: (dark ? role.borderColorDark : undefined) ?? role.borderColor ?? palette.divider,
      borderWidth: role.borderWidth ?? 0,
      ...(role.elevation === undefined ? {} : { elevation: role.elevation }),
      ...(backdropFilter === undefined ? {} : { backdropFilter }),
      ...(dark && role.fillDark !== undefined ? { elevationOverlay: false as const } : {}),
    }
  }
  const backdrop = tokens.surface.backdrop
  const backdropColor = (dark ? backdrop?.colorDark : undefined) ?? backdrop?.color
  const backdropFilter =
    (dark ? backdrop?.backdropFilterDark : undefined) ?? backdrop?.backdropFilter
  return {
    page: resolve(tokens.surface.page, palette.background.default),
    container: resolve(tokens.surface.container, palette.background.paper),
    overlay: resolve(tokens.surface.overlay, palette.background.paper),
    header: resolve(
      tokens.surface.header,
      dark ? (tokens.color.neutralDark ?? tokens.color.neutral)[900] : tokens.color.neutral[50],
    ),
    ...(backdrop === undefined
      ? {}
      : {
          backdrop: {
            ...(backdropColor === undefined ? {} : { color: backdropColor }),
            ...(backdropFilter === undefined ? {} : { backdropFilter }),
          },
        }),
  }
}

/** `borderStyle` is explicit: a border color alone draws nothing. */
function roleStyle(role: SurfaceThemeRole, theme: Theme): CSSObject {
  return {
    backgroundColor: role.fill,
    borderColor: role.borderColor,
    borderStyle: 'solid',
    borderWidth: role.borderWidth,
    ...(role.backdropFilter === undefined
      ? {}
      : { backdropFilter: role.backdropFilter }),
    ...(role.elevation === undefined
      ? {}
      : { boxShadow: theme.shadows[role.elevation] }),
  }
}

function overlayStyle(theme: Theme): CSSObject {
  return roleStyle(theme.surface.overlay, theme)
}

/** MUI paints its dark elevation tint as an elevation-variant Paper's background image. */
function paperTintStyle(role: SurfaceThemeRole): CSSObject {
  return role.elevationOverlay === false ? { backgroundImage: 'none' } : {}
}

function overlayPaperStyle(theme: Theme): CSSObject {
  return { ...overlayStyle(theme), ...paperTintStyle(theme.surface.overlay) }
}

/** The theme's surface overrides: the component slots each surface role paints, and the visible modal backdrop. */
export const surfaceComponents: ThemeOptions['components'] = {
  MuiCard: {
    variants: [
      {
        props: { variant: 'outlined' },
        style: ({ theme }) => roleStyle(theme.surface.container, theme),
      },
    ],
  },
  MuiAppBar: {
    styleOverrides: {
      root: ({ theme }) => ({
        backgroundColor: theme.surface.container.fill,
        borderBottomColor: theme.surface.container.borderColor,
        borderBottomStyle: 'solid',
        borderBottomWidth: theme.surface.container.borderWidth,
        ...(theme.surface.container.backdropFilter === undefined
          ? {}
          : { backdropFilter: theme.surface.container.backdropFilter }),
        ...paperTintStyle(theme.surface.container),
      }),
    },
  },
  MuiDialog: {
    styleOverrides: { paper: ({ theme }) => overlayPaperStyle(theme) },
  },
  MuiMenu: {
    styleOverrides: { paper: ({ theme }) => overlayPaperStyle(theme) },
  },
  MuiPopover: {
    styleOverrides: { paper: ({ theme }) => overlayPaperStyle(theme) },
  },
  MuiBackdrop: {
    styleOverrides: {
      root: ({ theme, ownerState }) => {
        const backdrop = theme.surface.backdrop
        if (backdrop === undefined || ownerState.invisible === true) {
          return {}
        }
        return {
          ...(backdrop.color === undefined ? {} : { backgroundColor: backdrop.color }),
          ...(backdrop.backdropFilter === undefined
            ? {}
            : { backdropFilter: backdrop.backdropFilter }),
        }
      },
    },
  },
  MuiDrawer: {
    styleOverrides: {
      // Only the temporary drawer floats; permanent and persistent panels are navigation chrome.
      paper: ({ theme, ownerState }) => {
        if (ownerState.variant === 'temporary') {
          return overlayPaperStyle(theme)
        }
        // A standing column runs edge to edge with no radius and no elevation.
        const role = theme.surface.container
        return {
          backgroundColor: role.fill,
          borderRightColor: role.borderColor,
          borderRightStyle: 'solid',
          borderRightWidth: role.borderWidth,
          borderRadius: 0,
          ...(role.backdropFilter === undefined
            ? {}
            : { backdropFilter: role.backdropFilter }),
        }
      },
    },
  },
  MuiTooltip: {
    styleOverrides: {
      // Not a Paper, so MUI's white default text applies unless set here.
      tooltip: ({ theme }) => ({
        ...overlayStyle(theme),
        color: theme.palette.text.primary,
      }),
    },
  },
  MuiTableCell: {
    styleOverrides: {
      head: ({ theme }) => ({
        backgroundColor: theme.surface.header.fill,
        color: theme.palette.text.secondary,
        ...(theme.surface.header.backdropFilter === undefined
          ? {}
          : { backdropFilter: theme.surface.header.backdropFilter }),
      }),
    },
  },
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  if (typeof value !== 'object' || value === null) {
    return false
  }
  const proto = Object.getPrototypeOf(value) as unknown
  return proto === Object.prototype || proto === null
}

function asCallback(value: unknown): (props: unknown) => unknown {
  return typeof value === 'function'
    ? (value as (props: unknown) => unknown)
    : () => value
}

/**
 * Merges two values at the same path: objects key by key, variant arrays
 * concatenate, and style callbacks (or an object with a callback) compose,
 * because a callback replacing the other would drop one contribution.
 */
function mergeDeep(base: unknown, next: unknown): unknown {
  if (next === undefined) {
    return base
  }
  if (base === undefined) {
    return next
  }
  if (isPlainObject(base) && isPlainObject(next)) {
    const result: Record<string, unknown> = { ...base }
    for (const [key, value] of Object.entries(next)) {
      result[key] = mergeDeep(result[key], value)
    }
    return result
  }
  if (Array.isArray(base) && Array.isArray(next)) {
    return [...base, ...next]
  }
  const baseIsCallback = typeof base === 'function'
  const nextIsCallback = typeof next === 'function'
  if (
    (baseIsCallback && (nextIsCallback || isPlainObject(next))) ||
    (nextIsCallback && isPlainObject(base))
  ) {
    const first = asCallback(base)
    const second = asCallback(next)
    return (props: unknown) => [first(props), second(props)]
  }
  return next
}

/**
 * Merges theme component maps by slot: a shallow spread would drop the
 * earlier source's `styleOverrides` for the same `Mui*` key. Later sources
 * win per leaf.
 */
export function mergeThemeComponents(
  ...sources: ReadonlyArray<ThemeOptions['components']>
): NonNullable<ThemeOptions['components']> {
  const merged: Record<string, unknown> = {}
  for (const source of sources) {
    if (source === undefined) {
      continue
    }
    for (const [name, entry] of Object.entries(source)) {
      merged[name] = mergeDeep(merged[name], entry)
    }
  }
  return merged as NonNullable<ThemeOptions['components']>
}
