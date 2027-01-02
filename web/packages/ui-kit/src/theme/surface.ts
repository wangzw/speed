/** The surface system at the theme layer: role resolution, `theme.surface` and the component overrides. */

import { alertClasses } from '@mui/material/Alert'
import type { AlertProps } from '@mui/material/Alert'
import { alpha } from '@mui/material/styles'
import type { CSSObject, Theme, ThemeOptions } from '@mui/material/styles'
import { deepMerge } from '@speed/tokens'
import type { SpeedTokens, SurfaceRoleTokens } from '@speed/tokens'

/** The light a surface catches, resolved for the mode: each present field is a CSS color. */
export interface SurfaceThemeSheen {
  /** The 1px highlight along the top inner edge. */
  readonly rim?: string
  /** The 1px shade along the bottom inner edge. */
  readonly shade?: string
  /** The gloss color at the top edge, fading to transparent at half the height. */
  readonly gloss?: string
  /** A soft inner glow along every edge, fading inward over 12px. */
  readonly glow?: string
}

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
  /** The light the surface catches, present only when the token gives a sheen for the mode. */
  readonly sheen?: SurfaceThemeSheen
  /**
   * The opaque `#RRGGBB` fill painted under `prefers-reduced-transparency:
   * reduce`, present only for a translucent `#RRGGBB` fill: that fill
   * composited over the mode's first canvas stop (the page's default
   * background without a canvas), or over the container for the nested card.
   */
  readonly solidFill?: string
  /** The edge refraction in pixels, present only beside a backdrop filter. */
  readonly refraction?: number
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
  /**
   * The outlined card inside another raised surface, present only when the
   * tokens give `surface.nested`; it never carries a backdrop filter.
   */
  readonly nested?: SurfaceThemeRole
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
 * A translucent `#RRGGBB` fill composited over an opaque `#RRGGBB` base, as
 * `#RRGGBB`; undefined for an opaque fill or any other CSS color.
 */
function solidOver(fill: string, opacity: number | undefined, base: string): string | undefined {
  const hex = /^#[0-9a-fA-F]{6}$/
  if (opacity === undefined || opacity >= 1 || !hex.test(fill) || !hex.test(base)) {
    return undefined
  }
  const front = Number.parseInt(fill.slice(1), 16)
  const back = Number.parseInt(base.slice(1), 16)
  const mix = (shift: number): number =>
    Math.round(opacity * ((front >> shift) & 0xff) + (1 - opacity) * ((back >> shift) & 0xff))
  const value = (mix(16) << 16) | (mix(8) << 8) | mix(0)
  return `#${value.toString(16).padStart(6, '0').toUpperCase()}`
}

/** The id of the SVG filter that refracts a surface's edges by `strength` pixels. */
export function refractionFilterId(strength: number): string {
  return `speed-refraction-${strength}`
}

/**
 * Resolves the optional surface tokens for `mode`. Dark mode reads each
 * `…Dark` field before its shared field, light mode the shared field only;
 * what neither gives inherits the theme's own slot: page from
 * `background.default`, container and overlay from `background.paper`,
 * borders from `divider`, header from neutral 50 in light mode and the
 * dark ramp's 900 (`neutralDark`, else `neutral`) in dark mode. The
 * picked alpha applies to the resolved fill, and a translucent fill also
 * resolves its solid fallback. Dark mode takes `sheenDark` as a whole
 * before `sheen`; `refraction` stays only beside a backdrop filter. `backdrop` is present only when the tokens
 * give `surface.backdrop`, and `nested` only when they give
 * `surface.nested`: the container role with those fields laid over it,
 * its backdrop filter dropped.
 */
export function resolveSurfaceTheme(
  tokens: SpeedTokens,
  palette: SurfacePaletteSlots,
  mode: 'light' | 'dark',
): SurfaceTheme {
  const dark = mode === 'dark'
  const solidBase = tokens.color.background.canvas?.[mode].from ?? palette.background.default
  const resolve = (
    role: SurfaceRoleTokens,
    fill: string,
    base: string = solidBase,
  ): SurfaceThemeRole => {
    const backdropFilter = (dark ? role.backdropFilterDark : undefined) ?? role.backdropFilter
    const { rim, shade, gloss, glow } = (dark ? role.sheenDark : undefined) ?? role.sheen ?? {}
    const sheen: SurfaceThemeSheen = {
      ...(rim === undefined ? {} : { rim }),
      ...(shade === undefined ? {} : { shade }),
      ...(gloss === undefined ? {} : { gloss }),
      ...(glow === undefined ? {} : { glow }),
    }
    const picked = (dark ? role.fillDark : undefined) ?? role.fill ?? fill
    const opacity = (dark ? role.opacityDark : undefined) ?? role.opacity
    const solidFill = solidOver(picked, opacity, base)
    const refraction = backdropFilter === undefined ? undefined : role.refraction
    return {
      fill: withOpacity(picked, opacity),
      borderColor: (dark ? role.borderColorDark : undefined) ?? role.borderColor ?? palette.divider,
      borderWidth: role.borderWidth ?? 0,
      ...(role.elevation === undefined ? {} : { elevation: role.elevation }),
      ...(backdropFilter === undefined ? {} : { backdropFilter }),
      ...(dark && role.fillDark !== undefined ? { elevationOverlay: false as const } : {}),
      ...(Object.keys(sheen).length === 0 ? {} : { sheen }),
      ...(solidFill === undefined ? {} : { solidFill }),
      ...(refraction === undefined || refraction <= 0 ? {} : { refraction }),
    }
  }
  const container = resolve(tokens.surface.container, palette.background.paper)
  const nested = tokens.surface.nested
  const backdrop = tokens.surface.backdrop
  const backdropColor = (dark ? backdrop?.colorDark : undefined) ?? backdrop?.color
  const backdropFilter =
    (dark ? backdrop?.backdropFilterDark : undefined) ?? backdrop?.backdropFilter
  return {
    page: resolve(tokens.surface.page, palette.background.default),
    container,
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
    ...(nested === undefined
      ? {}
      : {
          nested: resolve(
            {
              ...deepMerge(tokens.surface.container, nested),
              backdropFilter: undefined,
              backdropFilterDark: undefined,
            },
            palette.background.paper,
            container.solidFill ?? container.fill,
          ),
        }),
  }
}

/**
 * The role's box shadow: the sheen's rim, shade and glow as inset layers
 * before the elevation shadow. A role without an elevation keeps its
 * component's own shadow and draws none of them.
 */
function shadowStyle(role: SurfaceThemeRole, theme: Theme): CSSObject {
  if (role.elevation === undefined) {
    return {}
  }
  const elevation = theme.shadows[role.elevation]
  const layers = [
    ...(role.sheen?.rim === undefined ? [] : [`inset 0 1px 0 0 ${role.sheen.rim}`]),
    ...(role.sheen?.shade === undefined ? [] : [`inset 0 -1px 0 0 ${role.sheen.shade}`]),
    ...(role.sheen?.glow === undefined ? [] : [`inset 0 0 12px 0 ${role.sheen.glow}`]),
    ...(elevation === 'none' ? [] : [elevation]),
  ]
  return { boxShadow: layers.length === 0 ? elevation : layers.join(', ') }
}

const REDUCED_TRANSPARENCY = '@media (prefers-reduced-transparency: reduce)'

const FULL_TRANSPARENCY = '@media (prefers-reduced-transparency: no-preference)'

/**
 * Under reduced transparency a translucent or blurred role paints solid:
 * its solid fill, no backdrop filter and, on a slot that paints the sheen,
 * no gloss and no rim, shade or glow. Nothing for any other role.
 */
function reducedStyle(role: SurfaceThemeRole, theme: Theme, sheen: boolean): CSSObject {
  const lit = sheen ? role.sheen : undefined
  const edged = lit?.rim !== undefined || lit?.shade !== undefined || lit?.glow !== undefined
  const declarations: CSSObject = {
    ...(role.solidFill === undefined ? {} : { backgroundColor: role.solidFill }),
    ...(role.backdropFilter === undefined ? {} : { backdropFilter: 'none' }),
    ...(lit?.gloss === undefined ? {} : { backgroundImage: 'none' }),
    ...(edged && role.elevation !== undefined ? { boxShadow: theme.shadows[role.elevation] } : {}),
  }
  return Object.keys(declarations).length === 0 ? {} : { [REDUCED_TRANSPARENCY]: declarations }
}

/**
 * The edge refraction after the backdrop filter, applied while its SVG
 * filter is on the page (only Chromium gets one) and transparency is not
 * reduced. `*:where(...)` keeps the rule at the slot's own specificity, and
 * the leading `*` keeps the stylesheet compiler from attaching the
 * selector to the slot's class as a pseudo-class.
 */
function refractionStyle(role: SurfaceThemeRole): CSSObject {
  if (role.refraction === undefined || role.backdropFilter === undefined) {
    return {}
  }
  const id = refractionFilterId(role.refraction)
  return {
    [FULL_TRANSPARENCY]: {
      [`*:where(:root:has(#${id})) &`]: { backdropFilter: `${role.backdropFilter} url(#${id})` },
    },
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
    ...(role.sheen?.gloss === undefined ? {} : { backgroundImage: glossImage(role.sheen.gloss) }),
    ...shadowStyle(role, theme),
    ...reducedStyle(role, theme, true),
    ...refractionStyle(role),
  }
}

function glossImage(gloss: string): string {
  return `linear-gradient(180deg, ${gloss}, transparent 50%)`
}

/**
 * Where an outlined card sits inside another raised surface: an outlined
 * card, a dialog, a drawer or a popover paper (menus included).
 */
const NESTED_SELECTOR =
  '.MuiCard-root.MuiPaper-outlined &, .MuiDialog-paper &, .MuiDrawer-paper &, .MuiPopover-paper &'

function containerCardStyle(theme: Theme): CSSObject {
  const nested = theme.surface.nested
  const { borderRadius, nestedRadius } = theme.shape
  const nestedStyle: CSSObject = {
    ...(nested === undefined ? {} : { ...roleStyle(nested, theme), backdropFilter: 'none' }),
    ...(nestedRadius === borderRadius ? {} : { borderRadius: nestedRadius }),
  }
  return {
    ...roleStyle(theme.surface.container, theme),
    ...(Object.keys(nestedStyle).length === 0 ? {} : { [NESTED_SELECTOR]: nestedStyle }),
  }
}

function overlayStyle(theme: Theme): CSSObject {
  return roleStyle(theme.surface.overlay, theme)
}

/** MUI paints its dark elevation tint as an elevation-variant Paper's background image. */
function paperTintStyle(role: SurfaceThemeRole): CSSObject {
  return role.elevationOverlay === false ? { backgroundImage: 'none' } : {}
}

/** A gloss the overlay paints takes the place of MUI's tint on its papers. */
function overlayPaperStyle(theme: Theme): CSSObject {
  const role = theme.surface.overlay
  return {
    ...overlayStyle(theme),
    ...paperTintStyle(role),
    ...(role.sheen?.gloss === undefined ? {} : { backgroundImage: glossImage(role.sheen.gloss) }),
  }
}

/** MUI's default elevation for a popover paper, menus included. */
const POPOVER_ELEVATION = 8

/**
 * The autocomplete listbox paper: the popover face. MUI renders it as a
 * Paper at elevation 1, so where the overlay role gives no elevation it
 * takes the popover's own shadow to stand off the card beneath it.
 */
function autocompletePaperStyle(theme: Theme): CSSObject {
  return {
    ...overlayPaperStyle(theme),
    ...(theme.surface.overlay.elevation === undefined
      ? { boxShadow: theme.shadows[POPOVER_ELEVATION] }
      : {}),
  }
}

/** Where a group heading sits inside an overlay paper: a popover (menus included) or an autocomplete. */
const OVERLAY_PAPER_SELECTOR = '.MuiPopover-paper &, .MuiAutocomplete-paper &'

/**
 * A group heading in an overlay paper. On a translucent overlay it neither
 * sticks nor paints, since a sticky fill would need a second blur to hide the
 * rows scrolling under it; on an opaque one it keeps sticking over the
 * overlay fill.
 */
function groupHeadingStyle(theme: Theme): CSSObject {
  const { overlay } = theme.surface
  return overlay.solidFill !== undefined || overlay.backdropFilter !== undefined
    ? { position: 'static', backgroundColor: 'transparent' }
    : { backgroundColor: overlay.fill }
}

/**
 * The role tint a standard alert lays over the container fill, per mode. The
 * dark alpha keeps the role tone readable at 4.5:1 on the tinted container
 * and overlay of every shipped preset.
 */
const ALERT_TINT_ALPHA = { light: 0.1, dark: 0.08 } as const

const ALERT_RING_ALPHA = 0.4

/**
 * A standard alert: the container surface with a role tint over it and a
 * role-colored ring. It takes the container's blur and solid fallback, not
 * its sheen, and inside a raised surface it paints the tint alone, so no
 * second fill or blur stacks in the outer one. Dark mode sets the text and
 * icon in the role tone; light mode keeps MUI's.
 */
function alertStandardStyle({
  theme,
  ownerState,
}: {
  theme: Theme
  ownerState: AlertProps
}): CSSObject {
  const { mode } = theme.palette
  const { main } = theme.palette[ownerState.color ?? ownerState.severity ?? 'success']
  const container = theme.surface.container
  const tint = alpha(main, ALERT_TINT_ALPHA[mode])
  return {
    backgroundColor: container.fill,
    backgroundImage: `linear-gradient(${tint}, ${tint})`,
    boxShadow: `inset 0 0 0 1px ${alpha(main, ALERT_RING_ALPHA)}`,
    ...(container.backdropFilter === undefined ? {} : { backdropFilter: container.backdropFilter }),
    ...(mode === 'dark' ? { color: main, [`& .${alertClasses.icon}`]: { color: main } } : {}),
    ...reducedStyle(container, theme, false),
    [NESTED_SELECTOR]: { backgroundColor: 'transparent', backdropFilter: 'none' },
  }
}

/** The theme's surface overrides: the component slots each surface role paints, and the visible modal backdrop. */
export const surfaceComponents: ThemeOptions['components'] = {
  MuiCard: {
    variants: [
      {
        props: { variant: 'outlined' },
        style: ({ theme }) => containerCardStyle(theme),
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
        ...reducedStyle(theme.surface.container, theme, false),
        ...refractionStyle(theme.surface.container),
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
  MuiAutocomplete: {
    styleOverrides: {
      paper: ({ theme }) => autocompletePaperStyle(theme),
      groupLabel: ({ theme }) => groupHeadingStyle(theme),
    },
  },
  MuiListSubheader: {
    styleOverrides: {
      root: ({ theme }) => ({ [OVERLAY_PAPER_SELECTOR]: groupHeadingStyle(theme) }),
    },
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
            : {
                backdropFilter: backdrop.backdropFilter,
                [REDUCED_TRANSPARENCY]: { backdropFilter: 'none' },
              }),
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
          ...reducedStyle(role, theme, false),
          ...refractionStyle(role),
        }
      },
    },
  },
  MuiAlert: {
    styleOverrides: { standard: alertStandardStyle },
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
        ...reducedStyle(theme.surface.header, theme, false),
        ...refractionStyle(theme.surface.header),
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
