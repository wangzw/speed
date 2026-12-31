import { createRef } from 'react'
import type { ReactElement } from 'react'
import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { createI18n } from '@speed/i18n'
import { themePresets } from '@speed/theme-presets'
import { AppThemeProvider } from '@speed/ui-kit'
import { StandaloneFrame } from './standalone-frame.js'

function alphaOf(color: string): number {
  if (color === 'transparent') {
    return 0
  }
  const match = /^rgba?\((.*)\)$/.exec(color)
  if (match === null) {
    throw new Error(`unparsed color ${color}`)
  }
  const channels = match[1]!.split(/[\s,/]+/).filter((part) => part !== '')
  return channels.length === 4 ? Number(channels[3]) : 1
}

function renderThemed(
  preset: string,
  mode: 'light' | 'dark',
  ui: ReactElement,
): void {
  const i18n = createI18n({
    supportedLanguages: ['zh-CN', 'en-US'],
    defaultLanguage: 'en-US',
    storage: null,
    urlParameterName: null,
    navigatorLanguages: [],
  })
  render(
    <AppThemeProvider
      i18n={i18n}
      presets={themePresets}
      defaultPreset={preset}
      defaultMode={mode}
    >
      {ui}
    </AppThemeProvider>,
  )
}

const presetModes = themePresets.flatMap((preset) =>
  (['light', 'dark'] as const).map((mode) => [preset.id, mode] as const),
)

describe('StandaloneFrame', () => {
  it.each(presetModes)(
    'paints no background of its own under the %s preset in %s mode',
    (preset, mode) => {
      renderThemed(
        preset,
        mode,
        <StandaloneFrame>
          <div />
        </StandaloneFrame>,
      )
      const background = getComputedStyle(
        screen.getByRole('main'),
      ).backgroundColor
      expect(alphaOf(background), background).toBe(0)
    },
  )

  it('hands its ref and tab index to the main landmark', () => {
    const ref = createRef<HTMLElement>()
    renderThemed(
      'default',
      'light',
      <StandaloneFrame ref={ref} tabIndex={-1}>
        <div />
      </StandaloneFrame>,
    )
    const frame = screen.getByRole('main')
    expect(ref.current).toBe(frame)
    expect(frame).toHaveAttribute('tabindex', '-1')
  })

  it('renders a plain container instead of a main landmark when landmark is false', () => {
    renderThemed(
      'default',
      'light',
      <StandaloneFrame landmark={false}>
        <p>content</p>
      </StandaloneFrame>,
    )
    expect(screen.queryByRole('main')).not.toBeInTheDocument()
    expect(screen.getByText('content')).toBeInTheDocument()
  })
})
