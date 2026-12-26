import { describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import { userEvent } from 'vitest/browser'
import Switch from '@mui/material/Switch'
import Tab from '@mui/material/Tab'
import Tabs from '@mui/material/Tabs'
import { createAppTheme } from './createAppTheme.js'
import { renderWithProviders } from '../../test-utils/render.js'

const PRIMARY_MAIN = createAppTheme().theme.palette.primary.main

const SWITCHES = [
  { name: 'off', checked: false, unavailable: false },
  { name: 'on', checked: true, unavailable: false },
  { name: 'unavailable off', checked: false, unavailable: true },
  { name: 'unavailable on', checked: true, unavailable: true },
] as const

function resolvedColor(color: string): string {
  const probe = document.createElement('span')
  probe.style.color = color
  document.body.append(probe)
  const resolved = getComputedStyle(probe).color
  probe.remove()
  return resolved
}

function parsePx(value: string): number {
  return Number.parseFloat(value)
}

function isClipped(overflow: CSSStyleDeclaration): boolean {
  return [overflow.overflowX, overflow.overflowY].some(
    (value) => value !== 'visible',
  )
}

/**
 * The first ancestor, up to and including `stop`, whose clip box does not
 * contain the whole outline of `target`, or null when none cuts it.
 */
function outlineClipper(
  target: HTMLElement,
  stop: HTMLElement,
): HTMLElement | null {
  const style = getComputedStyle(target)
  const reach = parsePx(style.outlineWidth) + parsePx(style.outlineOffset)
  const box = target.getBoundingClientRect()
  for (
    let node = target.parentElement;
    node !== null;
    node = node === stop ? null : node.parentElement
  ) {
    const ancestor = getComputedStyle(node)
    if (isClipped(ancestor)) {
      const clip = node.getBoundingClientRect()
      const border = parsePx(ancestor.borderWidth)
      if (
        box.left - reach < clip.left + border ||
        box.top - reach < clip.top + border ||
        box.right + reach > clip.right - border ||
        box.bottom + reach > clip.bottom - border
      ) {
        return node
      }
    }
  }
  return null
}

/** The visible element inside `root`, root included, that paints an outline. */
function ringCarrier(root: Element): HTMLElement {
  const carriers = [root, ...root.querySelectorAll('*')].filter(
    (element): element is HTMLElement =>
      element instanceof HTMLElement &&
      getComputedStyle(element).outlineStyle !== 'none' &&
      getComputedStyle(element).opacity !== '0',
  )
  expect(carriers, 'elements that paint the focus ring').toHaveLength(1)
  return carriers[0] as HTMLElement
}

/** The opacity `element` is composited with, its ancestors' included. */
function effectiveOpacity(element: Element): number {
  let opacity = 1
  for (let node: Element | null = element; node !== null; node = node.parentElement) {
    opacity *= Number.parseFloat(getComputedStyle(node).opacity)
  }
  return opacity
}

/** The track's colour as painted: its fill with its own opacity folded in. */
function trackPaint(root: Element): string {
  const track = root.querySelector('.MuiSwitch-track')
  expect(track).not.toBeNull()
  const style = getComputedStyle(track as Element)
  const [r, g, b, a = 1] = (style.backgroundColor.match(/[\d.]+/g) ?? []).map(Number)
  return `rgba(${r}, ${g}, ${b}, ${(a * Number(style.opacity)).toFixed(2)})`
}

async function expectWholeRing(root: Element, label: string): Promise<void> {
  const carrier = ringCarrier(root)
  await waitFor(() =>
    expect(effectiveOpacity(carrier), `${label}: opacity the ring is painted with`).toBe(1),
  )
  const style = getComputedStyle(carrier)
  expect.soft(style.outlineStyle, `${label}: outline style`).toBe('solid')
  expect.soft(style.outlineWidth, `${label}: outline width`).toBe('2px')
  expect.soft(style.outlineColor, `${label}: outline colour`).toBe(resolvedColor(PRIMARY_MAIN))
  const clipper = outlineClipper(carrier, document.body)
  const clipperLabel =
    clipper === null ? 'none' : `${clipper.tagName.toLowerCase()}.${clipper.className}`
  expect.soft(clipperLabel, `${label}: ancestor that clips the focus ring`).toBe('none')
}

describe('the unified focus ring on clipping MUI controls', () => {
  it('draws the whole ring for a keyboard-focused switch in every state, with the track looking unchanged', async () => {
    renderWithProviders(
      <>
        {SWITCHES.map(({ name, checked, unavailable }) => (
          <Switch
            key={name}
            defaultChecked={checked}
            slotProps={{
              input: {
                'aria-label': name,
                'aria-disabled': unavailable ? 'true' : undefined,
              },
            }}
          />
        ))}
      </>,
    )
    const roots = SWITCHES.map(({ name }) => {
      const root = screen.getByRole('switch', { name }).closest('.MuiSwitch-root')
      expect(root).not.toBeNull()
      return root as Element
    })
    const restingPaint = roots.map(trackPaint)

    for (const [index, { name }] of SWITCHES.entries()) {
      const root = roots[index] as Element
      await userEvent.tab()
      await waitFor(() => expect(root.querySelector('.Mui-focusVisible')).not.toBeNull())
      await expectWholeRing(root, name)
      await waitFor(() => expect(trackPaint(root), `${name}: track paint`).toBe(restingPaint[index]))
    }
  })

  it('draws the whole ring on each keyboard-focused tab of a full-width tab bar', async () => {
    renderWithProviders(
      <div style={{ width: 360 }}>
        <Tabs value={0} variant="fullWidth" aria-label="methods">
          <Tab label="first" />
          <Tab label="second" />
        </Tabs>
      </div>,
    )
    const bar = screen.getByRole('tablist', { name: 'methods' }).closest('.MuiTabs-root')
    expect(bar).not.toBeNull()

    for (const [name, keys] of [
      ['first', '{Tab}'],
      ['second', '{ArrowRight}'],
    ] as const) {
      await userEvent.keyboard(keys)
      const tab = screen.getByRole('tab', { name })
      await waitFor(() => expect(tab).toHaveClass('Mui-focusVisible'))
      await expectWholeRing(bar as Element, name)
    }
  })
})
