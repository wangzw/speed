/** Surface tokens: the semantic layers the interface paints its chrome on. */

/**
 * The fields a surface role may set; an omitted field inherits the theme's
 * slot. Each `…Dark` field replaces its shared field in dark mode only;
 * absent, the shared field serves both modes.
 */
export interface SurfaceRoleTokens {
  /** Surface fill color. */
  readonly fill?: string
  /** Fill color in dark mode; absent, `fill` serves both modes. */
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
}

export const surfaceTokens: SurfaceTokens = {
  page: {},
  container: { borderWidth: 1 },
  overlay: {},
  header: {},
}
