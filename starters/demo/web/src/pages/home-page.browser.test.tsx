import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it } from 'vitest'
import { page } from 'vitest/browser'
import { createAppTheme } from '@speed/ui-kit'
import demoEnUS from '../locales/en-US.json' with { type: 'json' }
import { renderDemoApp } from '../test-utils/render.js'
import {
  authenticatedSnapshot,
  createTestSession,
} from '../test-utils/session.js'

const { palette, spacing: SPACING } = createAppTheme().theme
const PRIMARY_MAIN = palette.primary.main
const MAX_TABS = 40

beforeEach(() => {
  window.history.replaceState({}, '', '/')
})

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

describe('the home page start cards', () => {
  it('draw the theme focus ring in full when reached by keyboard', async () => {
    await page.viewport(1280, 900)
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    const user = userEvent.setup()

    const heading = await screen.findByRole('heading', {
      level: 2,
      name: demoEnUS.home.cards.account.title,
    })
    const card = heading.closest('a')
    expect(card).not.toBeNull()
    const link = card as HTMLAnchorElement

    for (let i = 0; i < MAX_TABS && document.activeElement !== link; i += 1) {
      await user.tab()
    }
    expect(document.activeElement).toBe(link)

    const style = getComputedStyle(link)
    expect(style.outlineStyle).toBe('solid')
    expect(style.outlineWidth).toBe('2px')
    expect(style.outlineColor).toBe(resolvedColor(PRIMARY_MAIN))

    const section = link.closest('main') ?? document.body
    const clipper = outlineClipper(link, section)
    const clipperLabel =
      clipper === null
        ? 'none'
        : `${clipper.tagName.toLowerCase()}.${clipper.className}`
    expect(clipperLabel, 'ancestor that clips the focus ring').toBe('none')
  })

  it('leave every description at least 270px wide at 390x844', async () => {
    await page.viewport(390, 844)
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    const descriptions = await startCardDescriptions()
    for (const { title, description } of descriptions) {
      const width = description.getBoundingClientRect().width
      expect(width, `${title}: description ${width}px wide`).toBeGreaterThanOrEqual(
        270,
      )
    }
  })

  it('keep the section and card padding around every description at 1280x900', async () => {
    await page.viewport(1280, 900)
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    const descriptions = await startCardDescriptions()
    const cards = descriptions.map(
      ({ description }) => description.closest('.MuiCard-root') as HTMLElement,
    )
    descriptions.forEach(({ title, description }, index) => {
      const card = cards[index] as HTMLElement
      const expected =
        parsePx(getComputedStyle(card).borderLeftWidth) + parsePx(SPACING(2.5))
      const inset =
        description.getBoundingClientRect().left -
        card.getBoundingClientRect().left
      expect(
        Math.abs(inset - expected),
        `${title}: description ${inset}px from the card edge, expected ${expected}px`,
      ).toBeLessThanOrEqual(0.5)
    })

    const section = cards[0]?.parentElement?.closest('section') as HTMLElement
    const sectionBox = section.getBoundingClientRect()
    const sectionStyle = getComputedStyle(section)
    const left = Math.min(...cards.map((card) => card.getBoundingClientRect().left))
    const right = Math.max(...cards.map((card) => card.getBoundingClientRect().right))
    const leftGap = left - sectionBox.left - parsePx(sectionStyle.borderLeftWidth)
    const rightGap = sectionBox.right - right - parsePx(sectionStyle.borderRightWidth)
    for (const [side, gap] of [
      ['left', leftGap],
      ['right', rightGap],
    ] as const) {
      expect(
        Math.abs(gap - parsePx(SPACING(3))),
        `cards ${gap}px from the section's ${side} edge, expected ${SPACING(3)}`,
      ).toBeLessThanOrEqual(0.5)
    }
  })
})

async function startCardDescriptions(): Promise<
  readonly { readonly title: string; readonly description: HTMLElement }[]
> {
  await screen.findByRole('heading', {
    level: 2,
    name: demoEnUS.home.cards.account.title,
  })
  const headings = within(screen.getByRole('main')).getAllByRole('heading', {
    level: 2,
  })
  return headings.map((heading) => ({
    title: heading.textContent ?? '',
    description: heading.nextElementSibling as HTMLElement,
  }))
}
