/** A semantic role's tonal family: main, light and dark variants plus the text color that reads on them. */
export interface SemanticColor {
  readonly main: string
  readonly light: string
  /**
   * The light tone in dark mode, where it is also the role's main. The default
   * tree gives one for every role, so an override of `light` alone leaves dark
   * mode on the default tone; only a tree without it reads `light` in both modes.
   */
  readonly lightDark?: string
  readonly dark: string
  readonly contrastText: string
}

/** The UI roles every speed application can use. */
export type SemanticRole = 'primary' | 'secondary' | 'error' | 'warning' | 'info' | 'success'

/** Palette of the six semantic roles. */
export type SemanticPalette = { readonly [Role in SemanticRole]: SemanticColor }

/** Neutral ramp steps. */
export type NeutralTone =
  | 50
  | 100
  | 200
  | 300
  | 400
  | 500
  | 600
  | 700
  | 800
  | 900
  | 950

/** The neutral ramp, darkest at 950. */
export type NeutralScale = { readonly [Tone in NeutralTone]: string }

/** One color mode's page canvas gradient stops. */
export interface CanvasGradientTokens {
  readonly from: string
  readonly to: string
}

/** The page canvas gradient, one stop pair per color mode. */
export interface CanvasTokens {
  readonly light: CanvasGradientTokens
  readonly dark: CanvasGradientTokens
}

/** The color section of the speed token tree (SpeedTokens["color"]). */
export interface ColorTokens {
  readonly semantic: SemanticPalette
  readonly neutral: NeutralScale
  /**
   * The ramp dark mode reads its surfaces, text and grey from. The default tree
   * gives one, so an override of `neutral` alone leaves dark mode on the default
   * ramp; only a tree without it reads `neutral` in both modes.
   */
  readonly neutralDark?: NeutralScale
  readonly text: {
    readonly primary: string
    readonly secondary: string
    readonly disabled: string
  }
  readonly background: {
    readonly default: string
    readonly paper: string
    /** The page canvas gradient; absent means no gradient behind the page. */
    readonly canvas?: CanvasTokens
  }
  readonly divider: string
  /**
   * The dark-mode divider colour; absent, dark `palette.divider` falls back to
   * neutral 700 and the divider and table-row rules to a text-ink alpha.
   */
  readonly dividerDark?: string
}

export const colorTokens: ColorTokens = {
  semantic: {
    // Every main clears 4.5:1 as a white-label background and as text on the
    // light surfaces.
    primary: {
      main: '#1D5BB8',
      light: '#4F88D0',
      lightDark: '#60A5FA',
      dark: '#163A73',
      contrastText: '#FFFFFF',
    },
    secondary: {
      main: '#3B6E5F',
      light: '#7FA89A',
      lightDark: '#A78BFA',
      dark: '#2A5246',
      contrastText: '#FFFFFF',
    },
    error: {
      main: '#B42318',
      light: '#E4A59E',
      lightDark: '#F87171',
      dark: '#8F1C13',
      contrastText: '#FFFFFF',
    },
    warning: {
      main: '#8A4F00',
      light: '#DCB46A',
      lightDark: '#FBBF24',
      dark: '#6B3D00',
      contrastText: '#FFFFFF',
    },
    info: {
      main: '#2E6584',
      light: '#8FB3C8',
      lightDark: '#38BDF8',
      dark: '#1F4A62',
      contrastText: '#FFFFFF',
    },
    success: {
      main: '#1B7337',
      light: '#9CC7A7',
      lightDark: '#4ADE80',
      dark: '#145A2B',
      contrastText: '#FFFFFF',
    },
  },
  neutral: {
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
    950: '#111824',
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
  text: {
    primary: '#1C2736',
    secondary: '#58616C',
    disabled: '#9AA19A',
  },
  background: {
    default: '#F2F4F0',
    paper: '#FFFFFF',
  },
  divider: '#D5DBD2',
}
