/** Surface tokens: the semantic layers the interface paints its chrome on. */

/**
 * The light a raised surface catches. Each field is a CSS color; an absent
 * one draws nothing.
 */
export interface SurfaceSheenTokens {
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
 * The fields a surface role may set; an omitted field inherits the theme's
 * slot. Each `…Dark` field replaces its shared field in dark mode only; where
 * the merged tree has none, the shared field serves both modes. The default
 * tree gives container, overlay and header a `fillDark`, so an override of
 * their `fill` or `opacity` alone leaves dark mode on that solid fill.
 */
export interface SurfaceRoleTokens {
  /** Surface fill color. */
  readonly fill?: string
  /**
   * Fill color in dark mode; where the merged tree has none, `fill` serves
   * both modes. The default tree gives one to container, overlay and header.
   */
  readonly fillDark?: string
  /** Fill alpha, 0-1; 1 is opaque. Applies to a resolved `#RRGGBB` fill. */
  readonly opacity?: number
  /** Fill alpha in dark mode, 0-1; absent, `opacity` serves both modes. */
  readonly opacityDark?: number
  /** Border color. */
  readonly borderColor?: string
  /** Border color in dark mode; absent, `borderColor` serves both modes. */
  readonly borderColorDark?: string
  /** Border width in pixels. */
  readonly borderWidth?: number
  /** MUI elevation slot. */
  readonly elevation?: number
  /** CSS backdrop-filter value. */
  readonly backdropFilter?: string
  /** CSS backdrop-filter value in dark mode; absent, `backdropFilter` serves both modes. */
  readonly backdropFilterDark?: string
  /** The light the surface catches; absent, none. */
  readonly sheen?: SurfaceSheenTokens
  /** The light the surface catches in dark mode, replacing `sheen` as a whole; absent, `sheen` serves both modes. */
  readonly sheenDark?: SurfaceSheenTokens
  /**
   * Edge refraction in pixels: how far the backdrop at the very edge is
   * pulled inward, tapering to none a tenth of the way in. It applies
   * after the backdrop filter, only where the role has one and the browser
   * renders SVG backdrop filters; absent, none.
   */
  readonly refraction?: number
}

/**
 * The modal backdrop between the page and an open dialog or temporary
 * drawer. Not a surface role: it carries no content, border or elevation
 * and inherits no slot. A field that resolves to nothing for the mode keeps
 * MUI's default.
 */
export interface SurfaceBackdropTokens {
  /** Backdrop CSS color, its alpha included. */
  readonly color?: string
  /** Backdrop color in dark mode; absent, `color` serves both modes. */
  readonly colorDark?: string
  /** CSS backdrop-filter value for the backdrop. */
  readonly backdropFilter?: string
  /** CSS backdrop-filter value in dark mode; absent, `backdropFilter` serves both modes. */
  readonly backdropFilterDark?: string
}

/** The four semantic surface roles: page, container, overlay and header. */
export interface SurfaceTokens {
  readonly page: SurfaceRoleTokens
  readonly container: SurfaceRoleTokens
  readonly overlay: SurfaceRoleTokens
  readonly header: SurfaceRoleTokens
  /** The modal backdrop; absent, the theme leaves MUI's backdrop unchanged. */
  readonly backdrop?: SurfaceBackdropTokens
  /**
   * The outlined card inside another raised surface. Its fields replace the
   * container role's field by field, and it applies no backdrop filter, so
   * no second blur stacks inside the outer one. Absent, a nested card paints
   * as any container.
   */
  readonly nested?: SurfaceRoleTokens
}

// Solid dark fills: a role that gives fillDark drops MUI's dark elevation
// tint, which would lift light text on dialogs and menus below 4.5:1.
export const surfaceTokens: SurfaceTokens = {
  page: {},
  container: { borderWidth: 1, fillDark: '#2B3136' },
  overlay: { fillDark: '#313840' },
  header: { fillDark: '#313840' },
}
