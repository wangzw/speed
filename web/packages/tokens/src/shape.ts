/** The shape section of the speed token tree (SpeedTokens["shape"]). */
export interface ShapeTokens {
  readonly borderRadius: number
  /** Corner radius of the input controls; absent means `borderRadius`. */
  readonly controlRadius?: number
}

export const shapeTokens: ShapeTokens = {
  borderRadius: 8,
}
