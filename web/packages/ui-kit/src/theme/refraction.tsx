/** The SVG filters behind the surfaces' edge refraction, rendered only where the browser applies them. */

import { useSyncExternalStore } from 'react'
import type { ReactElement } from 'react'
import Box from '@mui/material/Box'
import { useTheme } from '@mui/material/styles'
import { refractionFilterId } from './surface.js'

/** The share of a surface's width and height, from each edge, over which the pull fades to none. */
const EDGE_BAND = 0.1

/**
 * A displacement ramp stretched over the surface: the full channel at the
 * leading edge pulls the backdrop inward, the half channel across the
 * middle pulls nothing, and no channel at the trailing edge pulls it back
 * inward from that side.
 */
function ramp(channel: 'red' | 'green'): string {
  const tone = (value: number): string =>
    channel === 'red' ? `rgb(${value},0,0)` : `rgb(0,${value},0)`
  const direction = channel === 'red' ? "x2='1' y2='0'" : "x2='0' y2='1'"
  const svg =
    "<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 1 1' preserveAspectRatio='none'>" +
    `<linearGradient id='r' ${direction}>` +
    `<stop offset='0' stop-color='${tone(255)}'/>` +
    `<stop offset='${EDGE_BAND}' stop-color='${tone(128)}'/>` +
    `<stop offset='${1 - EDGE_BAND}' stop-color='${tone(128)}'/>` +
    `<stop offset='1' stop-color='${tone(0)}'/>` +
    "</linearGradient><rect width='1' height='1' fill='url(#r)'/></svg>"
  return `data:image/svg+xml,${encodeURIComponent(svg)}`
}

const RAMP_X = ramp('red')
const RAMP_Y = ramp('green')

const ROLES = ['page', 'container', 'overlay', 'header'] as const

/** Only Blink renders an SVG filter in `backdrop-filter`, and only Blink implements `navigator.userAgentData`. */
function rendersSvgBackdropFilters(): boolean {
  const { userAgentData } = navigator as Navigator & {
    readonly userAgentData?: { readonly brands?: ReadonlyArray<{ readonly brand: string }> }
  }
  return userAgentData?.brands?.some(({ brand }) => brand === 'Chromium') === true
}

function subscribe(): () => void {
  return () => {}
}

/**
 * One displacement filter per refraction strength the active theme's roles
 * carry. Rendered nothing elsewhere, the surfaces' refraction rule matches
 * nothing and they keep the plain backdrop filter.
 */
export function RefractionFilters(): ReactElement | null {
  const { surface } = useTheme()
  const applies = useSyncExternalStore(subscribe, rendersSvgBackdropFilters, () => false)
  const strengths = [
    ...new Set(
      ROLES.flatMap((role) => {
        const strength = surface[role].refraction
        return strength === undefined ? [] : [strength]
      }),
    ),
  ]
  if (!applies || strengths.length === 0) {
    return null
  }
  return (
    <Box
      component="svg"
      aria-hidden="true"
      sx={{ position: 'absolute', width: 0, height: 0, overflow: 'hidden', pointerEvents: 'none' }}
    >
      {strengths.map((strength) => (
        <filter
          key={strength}
          id={refractionFilterId(strength)}
          x="0"
          y="0"
          width="100%"
          height="100%"
          colorInterpolationFilters="sRGB"
        >
          <feImage href={RAMP_X} x="0" y="0" width="100%" height="100%" preserveAspectRatio="none" result="x" />
          <feImage href={RAMP_Y} x="0" y="0" width="100%" height="100%" preserveAspectRatio="none" result="y" />
          <feComposite in="x" in2="y" operator="arithmetic" k2={1} k3={1} result="map" />
          <feDisplacementMap
            in="SourceGraphic"
            in2="map"
            scale={strength * 2}
            xChannelSelector="R"
            yChannelSelector="G"
          />
        </filter>
      ))}
    </Box>
  )
}
