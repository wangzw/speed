/** The shape section of the speed token tree (SpeedTokens["shape"]). */
export interface ShapeTokens {
  readonly borderRadius: number
  /** Corner radius of the input controls; absent means `borderRadius`. */
  readonly controlRadius?: number
  /** Corner radius of an outlined card nested in another raised surface; absent means `borderRadius`. */
  readonly nestedRadius?: number
}

export const shapeTokens: ShapeTokens = {
  borderRadius: 8,
}
