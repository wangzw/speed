import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import Avatar from '@mui/material/Avatar'
import { ThemeProvider } from '@mui/material/styles'
import { themePresets } from '@speed/theme-presets'
import { createAppTheme } from './createAppTheme.js'
import { contrastRatio, parseRgba } from '../../test-utils/color.js'

/** A CSS color as jsdom computes it. */
function normalized(color: string): string {
  const probe = document.createElement('span')
  probe.style.color = color
  document.body.appendChild(probe)
  const computed = getComputedStyle(probe).color
  probe.remove()
  return computed
}

describe('initials avatar', () => {
  for (const preset of themePresets) {
    for (const mode of ['light', 'dark'] as const) {
      it(`paints the initials in the primary role's label color on its main (${preset.id}, ${mode})`, () => {
        const { theme } = createAppTheme(preset.tokens, undefined, mode)
        render(
          <ThemeProvider theme={theme}>
            <Avatar>DO</Avatar>
          </ThemeProvider>,
        )
        const style = getComputedStyle(screen.getByText('DO'))
        expect(style.backgroundColor).toBe(normalized(theme.palette.primary.main))
        expect(style.color).toBe(normalized(theme.palette.primary.contrastText))
        expect(
          contrastRatio(parseRgba(style.color).rgb, parseRgba(style.backgroundColor).rgb),
        ).toBeGreaterThanOrEqual(4.5)
      })
    }
  }
})
