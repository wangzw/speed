/**
 * AppearanceSection checks the controlled theme-preset choice.
 */

import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen } from '@testing-library/react'
import zhCN from './locales/zh-CN.json' with { type: 'json' }
import { renderWithProviders } from '../test-utils/render.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import {
  AppearanceSection,
  type ThemePresetChoice,
} from './AppearanceSection.js'

const swatchPresets: readonly ThemePresetChoice[] = [
  {
    id: 'default',
    label: 'Default',
    swatch: { primary: '#112233', surface: '#ffffff', border: '#cccccc' },
  },
  {
    id: 'glass',
    label: 'Glass',
    swatch: { primary: '#445566', surface: '#000000', border: '#333333' },
  },
]

const presets: readonly ThemePresetChoice[] = [
  { id: 'default', label: 'Default' },
  { id: 'classic', label: 'Classic' },
  { id: 'glass', label: 'Glass' },
]

function presetSelect(): HTMLElement {
  return screen.getByRole('combobox', {
    name: zhCN.appearance.theme.label,
  })
}

describe('AppearanceSection', () => {
  it('lists every supplied preset with the current value selected, and passes axe while open', async () => {
    renderWithProviders(
      <AppearanceSection
        presets={presets}
        value="glass"
        onChange={() => {}}
      />,
    )

    expect(
      screen.getByRole('heading', { name: zhCN.appearance.title }),
    ).toBeTruthy()
    expect(screen.getByText(zhCN.appearance.description)).toBeTruthy()
    expect(presetSelect()).toHaveAccessibleDescription(
      zhCN.appearance.theme.helper,
    )

    const select = presetSelect()
    expect(select).toHaveTextContent('Glass')

    fireEvent.mouseDown(select)

    for (const preset of presets) {
      expect(screen.getByRole('option', { name: preset.label })).toBeTruthy()
    }
    expect(screen.getByRole('option', { name: 'Glass' })).toHaveAttribute(
      'aria-selected',
      'true',
    )
    expect(screen.getByRole('option', { name: 'Classic' })).toHaveAttribute(
      'aria-selected',
      'false',
    )

    await expectNoAxeViolations()
  })

  it('drops the visible label under hideLabel while the control keeps its accessible name', () => {
    renderWithProviders(
      <AppearanceSection
        presets={presets}
        value="glass"
        onChange={() => {}}
        hideLabel
      />,
    )

    expect(screen.queryByText(zhCN.appearance.theme.label)).toBeNull()
    const select = presetSelect()
    expect(select).toHaveTextContent('Glass')
    expect(
      screen.getByRole('heading', { name: zhCN.appearance.title }),
    ).toBeTruthy()
  })

  it('reports the chosen preset id through onChange and holds no selection of its own', () => {
    const onChange = vi.fn()
    renderWithProviders(
      <AppearanceSection
        presets={presets}
        value="default"
        onChange={onChange}
      />,
    )

    fireEvent.mouseDown(presetSelect())
    fireEvent.click(screen.getByRole('option', { name: 'Classic' }))

    expect(onChange).toHaveBeenCalledTimes(1)
    expect(onChange).toHaveBeenCalledWith('classic')

    expect(presetSelect()).toHaveTextContent('Default')
  })

  it('renders a single-preset list as a normal section instead of collapsing', () => {
    renderWithProviders(
      <AppearanceSection
        presets={[{ id: 'default', label: 'Default' }]}
        value="default"
        onChange={() => {}}
      />,
    )

    expect(
      screen.getByRole('heading', { name: zhCN.appearance.title }),
    ).toBeTruthy()
    const select = presetSelect()
    expect(select).toHaveTextContent('Default')

    fireEvent.mouseDown(select)
    expect(screen.getAllByRole('option')).toHaveLength(1)
  })

  it('marks the page behind an open preset menu inert and lifts it on close', () => {
    const { container } = renderWithProviders(
      <AppearanceSection presets={presets} value="glass" onChange={() => {}} />,
    )
    expect(container).not.toHaveAttribute('inert')

    fireEvent.mouseDown(presetSelect())
    expect(screen.getByRole('option', { name: 'Classic' })).toBeTruthy()
    expect(container).toHaveAttribute('inert')

    fireEvent.click(screen.getByRole('option', { name: 'Classic' }))
    expect(container).not.toHaveAttribute('inert')
  })

  it('renders an empty preset list without collapsing the section or its control', () => {
    renderWithProviders(
      <AppearanceSection presets={[]} value="" onChange={() => {}} />,
    )

    expect(
      screen.getByRole('heading', { name: zhCN.appearance.title }),
    ).toBeTruthy()
    expect(screen.getByText(zhCN.appearance.description)).toBeTruthy()

    const select = presetSelect()
    fireEvent.mouseDown(select)
    expect(screen.queryAllByRole('option')).toHaveLength(0)
    expect(select).toHaveAttribute('aria-expanded', 'true')
  })

  it('draws a decorative swatch before every option and the current value, leaves names unchanged, and passes axe while open', async () => {
    const { container } = renderWithProviders(
      <AppearanceSection
        presets={swatchPresets}
        value="glass"
        onChange={() => {}}
      />,
    )

    const collapsed = container.querySelectorAll('[data-testid="theme-preset-swatch"]')
    expect(collapsed).toHaveLength(1)
    expect(presetSelect()).toHaveTextContent('Glass')

    fireEvent.mouseDown(presetSelect())

    for (const preset of swatchPresets) {
      const option = screen.getByRole('option', { name: preset.label })
      const swatch = option.querySelector('[data-testid="theme-preset-swatch"]')
      expect(swatch).not.toBeNull()
      expect(swatch).toHaveAttribute('aria-hidden', 'true')
    }

    await expectNoAxeViolations()
  })

  it('fills the swatch with its surface color, outlines it with its border color and rounds it by a fixed share of its width of at most a quarter', () => {
    renderWithProviders(
      <AppearanceSection
        presets={swatchPresets}
        value="glass"
        onChange={() => {}}
      />,
    )

    fireEvent.mouseDown(presetSelect())

    for (const preset of swatchPresets) {
      const option = screen.getByRole('option', { name: preset.label })
      const swatch = option.querySelector<HTMLElement>(
        '[data-testid="theme-preset-swatch"]',
      )
      expect(swatch).not.toBeNull()
      expect(swatch).toHaveStyle({
        backgroundColor: preset.swatch!.surface,
        borderTopColor: preset.swatch!.border,
      })
      const radius = getComputedStyle(swatch!).borderTopLeftRadius
      expect(radius).toMatch(/^\d+(?:\.\d+)?%$/)
      expect(Number.parseFloat(radius)).toBeGreaterThan(0)
      expect(Number.parseFloat(radius)).toBeLessThanOrEqual(25)
    }
  })

  it('renders no swatch element for presets without one', () => {
    const { container } = renderWithProviders(
      <AppearanceSection presets={presets} value="glass" onChange={() => {}} />,
    )

    fireEvent.mouseDown(presetSelect())
    expect(
      container.ownerDocument.querySelector('[data-testid="theme-preset-swatch"]'),
    ).toBeNull()
  })

  it('states in the helper text that the choice is kept on this device only', () => {
    renderWithProviders(
      <AppearanceSection presets={presets} value="glass" onChange={() => {}} />,
    )

    expect(presetSelect()).toHaveAccessibleDescription(
      '界面的整体外观：配色、圆角与排版密度。只保存在这台设备上。',
    )
  })
})
