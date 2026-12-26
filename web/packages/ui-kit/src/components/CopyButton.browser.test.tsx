
import { afterEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { page } from 'vitest/browser'
import { renderWithProviders } from '../../test-utils/render.js'
import { CopyButton } from './CopyButton.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }
import enUS from '../locales/en-US.json' with { type: 'json' }

const TOLERANCE = 0.5

interface Rgba {
  readonly r: number
  readonly g: number
  readonly b: number
  readonly a: number
}

function parseRgba(value: string): Rgba {
  const match = /^rgba?\(([^)]+)\)$/.exec(value.trim())
  if (match === null) {
    throw new Error(`unexpected computed color "${value}"`)
  }
  const parts = match[1]!.split(/[\s,/]+/).filter(Boolean).map(Number)
  if (parts.length < 3) {
    throw new Error(`unexpected computed color "${value}"`)
  }
  return {
    r: parts[0]!,
    g: parts[1]!,
    b: parts[2]!,
    a: parts[3] === undefined ? 1 : parts[3],
  }
}

function compositeLayer(front: Rgba, back: Rgba): Rgba {
  const blend = (f: number, b: number): number =>
    Math.round(front.a * f + (1 - front.a) * b)
  return {
    r: blend(front.r, back.r),
    g: blend(front.g, back.g),
    b: blend(front.b, back.b),
    a: 1,
  }
}

function flattenedBackground(element: Element): Rgba {
  const layers: Rgba[] = []
  for (
    let node: Element | null = element;
    node !== null;
    node = node.parentElement
  ) {
    const color = parseRgba(getComputedStyle(node).backgroundColor)
    if (color.a > 0) {
      layers.push(color)
      if (color.a >= 1) break
    }
  }
  let result: Rgba = { r: 255, g: 255, b: 255, a: 1 }
  for (let index = layers.length - 1; index >= 0; index -= 1) {
    result = compositeLayer(layers[index]!, result)
  }
  return result
}

function linearChannel(channel: number): number {
  const value = channel / 255
  return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4
}

function luminance(color: Rgba): number {
  return (
    0.2126 * linearChannel(color.r) +
    0.7152 * linearChannel(color.g) +
    0.0722 * linearChannel(color.b)
  )
}

function contrastRatio(first: Rgba, second: Rgba): number {
  const a = luminance(first)
  const b = luminance(second)
  const lighter = Math.max(a, b)
  const darker = Math.min(a, b)
  return (lighter + 0.05) / (darker + 0.05)
}

function stubClipboard(): void {
  Object.defineProperty(navigator, 'clipboard', {
    configurable: true,
    value: { writeText: () => Promise.resolve() },
  })
}

describe('CopyButton in Chromium', () => {
  afterEach(() => {
    Reflect.deleteProperty(navigator, 'clipboard')
  })

  for (const { language, visibleLabel, copied } of [
    { language: 'zh-CN', visibleLabel: '复制接受链接', copied: zhCN.copyButton.copied },
    { language: 'en-US', visibleLabel: 'Copy acceptance link', copied: enUS.copyButton.copied },
  ]) {
    it(`keeps the text button width after a copy in ${language}`, async () => {
      await page.viewport(900, 700)
      stubClipboard()
      const user = userEvent.setup()
      renderWithProviders(
        <CopyButton
          value="token-1"
          label="Copy the link"
          visibleLabel={visibleLabel}
        />,
        { language },
      )
      const button = screen.getByRole('button', { name: 'Copy the link' })
      const before = button.getBoundingClientRect().width
      expect(before).toBeGreaterThan(0)

      await user.click(button)
      await waitFor(() =>
        expect(within(button).getByText(copied)).toBeVisible(),
      )
      const after = button.getBoundingClientRect().width
      expect(Math.abs(after - before)).toBeLessThanOrEqual(TOLERANCE)
    })
  }

  for (const mode of ['light', 'dark'] as const) {
    it(`renders the copied confirmation with at least 4.5:1 contrast in ${mode} mode`, async () => {
      await page.viewport(900, 700)
      stubClipboard()
      const user = userEvent.setup()
      renderWithProviders(
        <CopyButton
          value="token-1"
          label="Copy the link"
          visibleLabel="复制接受链接"
        />,
        { defaultMode: mode },
      )
      const button = screen.getByRole('button', { name: 'Copy the link' })
      await user.click(button)
      const copiedText = within(button).getByText(zhCN.copyButton.copied)
      await waitFor(() => expect(copiedText).toBeVisible())

      const color = parseRgba(getComputedStyle(copiedText).color)
      const ratio = contrastRatio(color, flattenedBackground(copiedText))
      expect(ratio).toBeGreaterThanOrEqual(4.5)
    })
  }
})
