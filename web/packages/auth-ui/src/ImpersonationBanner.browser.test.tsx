import { useState } from 'react'
import type { ReactElement } from 'react'
import { describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import { fireEvent } from '@testing-library/react'
import axe from 'axe-core'
import { page, userEvent } from 'vitest/browser'
import { ImpersonationBanner } from './ImpersonationBanner.js'
import type { ImpersonationBannerState } from './ImpersonationBanner.js'
import { renderWithProviders } from '../test-utils/render.js'
import enUS from './locales/en-US.json' with { type: 'json' }
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const END_LABEL = enUS.impersonation.end
const ENDING_LABEL = enUS.impersonation.ending
const ENDED_TEXT = enUS.impersonation.ended

function renderBanner(ui: ReactElement) {
  return renderWithProviders(ui, { language: 'en-US' })
}

const SUBJECT = 'Ada Lovelace'
const TENANT = 'tenant-1'
const MINUTE_MS = 60_000

function futureExpiry(): Date {
  return new Date(Date.now() + 30 * MINUTE_MS)
}

async function scrollableRegionViolations(): Promise<readonly axe.Result[]> {
  const result = await axe.run(document, {
    runOnly: { type: 'rule', values: ['scrollable-region-focusable'] },
  })
  expect(result.incomplete).toEqual([])
  return result.violations
}

function lineCountWithin(element: Element): number {
  const style = getComputedStyle(element)
  return element.getBoundingClientRect().height /
    parseFloat(style.lineHeight)
}

function textGlyphEdge(element: Element, side: 'start' | 'end'): number {
  const node = element.firstChild
  if (node === null || node.nodeType !== Node.TEXT_NODE) {
    throw new Error('expected an affix whose first child is text')
  }
  const value = node.textContent ?? ''
  const trimmed = side === 'end' ? value.trimEnd() : value.trimStart()
  const start = side === 'end' ? 0 : value.length - trimmed.length
  const end = side === 'end' ? trimmed.length : value.length
  const range = document.createRange()
  range.setStart(node, start)
  range.setEnd(node, end)
  const rect = range.getBoundingClientRect()
  return side === 'end' ? rect.right : rect.left
}

describe('ImpersonationBanner end control in Chromium', () => {
  it('keeps focus on the end control through the attempt and a refusal', async () => {
    await page.viewport(900, 900)

    function Host() {
      const [pending, setPending] = useState(false)
      const [failure, setFailure] = useState<string | null>(null)
      const [attempts, setAttempts] = useState(0)
      return (
        <>
          <ImpersonationBanner
            impersonation={{ subject: SUBJECT }}
            pending={pending}
            failureCode={failure}
            onEnd={() => {
              setAttempts((count) => count + 1)
              setPending(true)
            }}
          />
          {/* The host's own failure control, after the banner in DOM
              order so the end control is the first Tab stop. */}
          <button
            type="button"
            onClick={() => {
              setPending(false)
              setFailure('authn.unavailable')
            }}
          >
            fail
          </button>
          <output data-testid="attempts">{attempts}</output>
        </>
      )
    }

    renderBanner(<Host />)
    const end = screen.getByRole('button', { name: END_LABEL })
    end.focus()
    await userEvent.click(end)

    expect(end.textContent).toBe(ENDING_LABEL)
    expect(document.activeElement).toBe(end)
    expect(end).toHaveAttribute('aria-disabled', 'true')
    expect(end).toHaveAttribute('aria-busy', 'true')

    const fail = screen.getByRole('button', { name: 'fail' })
    fail.focus()
    await userEvent.keyboard('{Shift>}{Tab}{/Shift}')
    expect(document.activeElement).toBe(end)

    fireEvent.click(fail)
    await waitFor(() => {
      expect(end).not.toHaveAttribute('aria-busy', 'true')
    })
    expect(end.textContent).toBe(END_LABEL)
    expect(end).not.toHaveAttribute('aria-disabled', 'true')
    expect(document.activeElement).toBe(end)
    expect(screen.getByTestId('attempts').textContent).toBe('1')
    await userEvent.click(end)
    expect(screen.getByTestId('attempts').textContent).toBe('2')
  })
})

describe('ImpersonationBanner live region in Chromium', () => {
  it('mounts an empty live region that is not a keyboard stop while idle', async () => {
    await page.viewport(900, 900)
    renderBanner(
      <ImpersonationBanner impersonation={null} onEnd={() => undefined} />,
    )

    const region = screen.getByRole('status')
    expect(region).toBeInTheDocument()
    expect(region.textContent ?? '').toBe('')
    expect(await scrollableRegionViolations()).toEqual([])
  })

  it('announces the acting-as sentence without becoming a scroll stop, and Tab reaches the end control', async () => {
    await page.viewport(900, 900)
    renderBanner(
      <ImpersonationBanner
        impersonation={{
          subject: SUBJECT,
          tenant: TENANT,
          expiresAt: futureExpiry(),
        }}
        onEnd={() => undefined}
        onToggleCollapsed={() => undefined}
      />,
    )

    await waitFor(() => {
      expect(screen.getByRole('status').textContent).toContain(SUBJECT)
    })
    expect(await scrollableRegionViolations()).toEqual([])

    ;(document.activeElement as HTMLElement | null)?.blur()
    document.body.focus()
    await userEvent.keyboard('{Tab}')

    expect(document.activeElement?.textContent).toBe(END_LABEL)
    expect(document.activeElement).not.toBe(screen.getByRole('status'))
  })

  it('keeps the live region mounted, visually hidden and out of the Tab order after the impersonation disappears', async () => {
    await page.viewport(900, 900)

    function Host() {
      const [impersonation, setImpersonation] =
        useState<ImpersonationBannerState | null>({ subject: SUBJECT })
      return (
        <ImpersonationBanner
          impersonation={impersonation}
          onEnd={() => setImpersonation(null)}
        />
      )
    }

    renderBanner(<Host />)
    await waitFor(() => {
      expect(screen.getByRole('status').textContent).toContain(SUBJECT)
    })

    await userEvent.click(screen.getByRole('button', { name: END_LABEL }))

    const status = screen.getByRole('status')
    await waitFor(() => {
      expect(status.textContent).toBe(ENDED_TEXT)
    })
    expect(await scrollableRegionViolations()).toEqual([])
    expect(document.activeElement).not.toBe(status)
    const alert = status.closest('.MuiAlert-root') as HTMLElement
    expect(getComputedStyle(alert.parentElement as HTMLElement).clipPath).toBe(
      'inset(50%)',
    )

    ;(document.activeElement as HTMLElement | null)?.blur()
    document.body.focus()
    await userEvent.keyboard('{Tab}')
    expect(document.activeElement).not.toBe(status)
  })

  it('keeps the live region visually hidden while the end statement is written', async () => {
    await page.viewport(900, 900)
    const ENDED_MESSAGE = 'You ended impersonating Ada Lovelace.'
    function Host() {
      const [impersonation, setImpersonation] =
        useState<ImpersonationBannerState | null>({ subject: SUBJECT })
      return (
        <>
          <button type="button" onClick={() => setImpersonation(null)}>
            clear
          </button>
          <ImpersonationBanner
            impersonation={impersonation}
            onEnd={() => undefined}
            endedMessage={ENDED_MESSAGE}
          />
        </>
      )
    }

    renderBanner(<Host />)
    const status = screen.getByRole('status')
    const alert = status.closest('.MuiAlert-root') as HTMLElement
    expect(alert).not.toBeNull()
    const skin = alert.parentElement as HTMLElement
    expect(getComputedStyle(skin).clipPath).toBe('inset(50%)')

    fireEvent.click(screen.getByRole('button', { name: 'clear' }))
    await waitFor(() => {
      expect(status.textContent).toBe(ENDED_MESSAGE)
    })
    expect(getComputedStyle(skin).clipPath).toBe('inset(50%)')
    expect(await scrollableRegionViolations()).toEqual([])
  })
})

describe('ImpersonationBanner geometry in Chromium', () => {
  const bundles = { 'en-US': enUS, 'zh-CN': zhCN } as const

  it.each(['en-US', 'zh-CN'] as const)(
    'keeps the organization segment on the text line of its siblings (%s)',
    async (language) => {
      await page.viewport(1512, 982)
      const bundle = bundles[language]
      renderWithProviders(
        <ImpersonationBanner
          impersonation={{
            subject: SUBJECT,
            tenant: TENANT,
            expiresAt: futureExpiry(),
          }}
          onEnd={() => undefined}
        />,
        { language },
      )
      await document.fonts.ready

      const tenant = screen.getByText(
        bundle.impersonation.tenant.replace('{{tenant}}', TENANT),
      )
      const subject = screen.getByText(SUBJECT)
      const paragraph = tenant.parentElement as HTMLElement
      const expiry = paragraph.querySelector('time') as HTMLElement
      expect(expiry).not.toBeNull()

      const lineHeight = parseFloat(getComputedStyle(paragraph).lineHeight)
      expect(paragraph.getBoundingClientRect().height).toBeLessThanOrEqual(
        lineHeight * 1.5,
      )

      const middle = (element: Element) => {
        const rect = element.getBoundingClientRect()
        return rect.top + rect.height / 2
      }
      expect(
        Math.abs(middle(tenant) - middle(expiry)),
      ).toBeLessThanOrEqual(1)
      expect(
        Math.abs(
          tenant.getBoundingClientRect().bottom -
            subject.getBoundingClientRect().bottom,
        ),
      ).toBeLessThanOrEqual(1)
    },
  )

  it.each(['en-US', 'zh-CN'] as const)(
    'keeps the acting-as spacing between each affix and the subject (%s)',
    async (language) => {
      await page.viewport(390, 844)
      const bundle = bundles[language]
      const template = bundle.impersonation.actingAsShort
      const parts = template.split('{{subject}}')
      const beforeTemplate = parts[0] ?? ''
      const afterTemplate = parts[1] ?? ''
      renderWithProviders(
        <ImpersonationBanner
          impersonation={{
            subject: SUBJECT,
            tenant: TENANT,
            expiresAt: futureExpiry(),
          }}
          onEnd={() => undefined}
          collapsed
          onToggleCollapsed={() => undefined}
        />,
        { language },
      )
      await document.fonts.ready

      const region = screen.getByRole('region', {
        name: bundle.impersonation.regionLabel,
      })
      const paragraph = region.firstElementChild as HTMLElement
      const actingAs = paragraph.firstElementChild as HTMLElement
      const subject = screen.getByText(SUBJECT)
      expect(actingAs.textContent).toBe(
        template.replace('{{subject}}', SUBJECT),
      )

      const subjectRect = subject.getBoundingClientRect()
      const before = actingAs.firstElementChild as HTMLElement
      const beforeGap = subjectRect.left - textGlyphEdge(before, 'end')
      if (/\s$/u.test(beforeTemplate)) {
        expect(beforeGap).toBeGreaterThan(1)
      } else {
        expect(Math.abs(beforeGap)).toBeLessThanOrEqual(1)
      }
      if (afterTemplate !== '') {
        const after = actingAs.lastElementChild as HTMLElement
        const afterGap = textGlyphEdge(after, 'start') - subjectRect.right
        if (/^\s/u.test(afterTemplate)) {
          expect(afterGap).toBeGreaterThan(1)
        } else {
          expect(Math.abs(afterGap)).toBeLessThanOrEqual(1)
        }
      }
    },
  )

  it.each(['en-US', 'zh-CN'] as const)(
    'keeps the collapsed banner to one line no taller than 48px at 390px wide (%s)',
    async (language) => {
      await page.viewport(390, 844)
      const bundle = bundles[language]
      renderWithProviders(
        <ImpersonationBanner
          impersonation={{
            subject: SUBJECT,
            tenant: TENANT,
            expiresAt: futureExpiry(),
          }}
          onEnd={() => undefined}
          collapsed
          onToggleCollapsed={() => undefined}
        />,
        { language },
      )
      await document.fonts.ready

      const region = screen.getByRole('region', {
        name: bundle.impersonation.regionLabel,
      })
      const rect = region.getBoundingClientRect()
      expect(rect.height).toBeLessThanOrEqual(48)
      expect(rect.width).toBeLessThanOrEqual(390)

      const paragraph = region.firstElementChild as HTMLElement
      expect(lineCountWithin(paragraph)).toBeLessThanOrEqual(1.5)
      const subject = screen.getByText(SUBJECT)
      expect(subject.getBoundingClientRect().width).toBeGreaterThan(0)
      expect(
        screen.getByRole('button', { name: bundle.impersonation.end }),
      ).toBeInTheDocument()
      expect(
        screen.getByRole('button', { name: bundle.impersonation.expand }),
      ).toBeInTheDocument()
      expect(region).not.toHaveTextContent(
        bundle.impersonation.tenant.replace('{{tenant}}', TENANT),
      )
    },
  )

  it.each(['en-US', 'zh-CN'] as const)(
    'keeps the expanded banner within the 40 to 48px height target at 1280px with short values (%s)',
    async (language) => {
      await page.viewport(1280, 900)
      const bundle = bundles[language]
      renderWithProviders(
        <ImpersonationBanner
          impersonation={{
            subject: SUBJECT,
            tenant: TENANT,
            expiresAt: futureExpiry(),
          }}
          onEnd={() => undefined}
          onToggleCollapsed={() => undefined}
        />,
        { language },
      )
      await document.fonts.ready

      const region = screen.getByRole('region', {
        name: bundle.impersonation.regionLabel,
      })
      const height = region.getBoundingClientRect().height
      expect(height).toBeGreaterThanOrEqual(40)
      expect(height).toBeLessThanOrEqual(48)
    },
  )

  it.each(['en-US', 'zh-CN'] as const)(
    'keeps the collapsed expiring-soon banner to one line at 390px wide (%s)',
    async (language) => {
      await page.viewport(390, 844)
      const bundle = bundles[language]
      renderWithProviders(
        <ImpersonationBanner
          impersonation={{
            subject: SUBJECT,
            tenant: TENANT,
            expiresAt: new Date(Date.now() + 90_000),
          }}
          onEnd={() => undefined}
          collapsed
          onToggleCollapsed={() => undefined}
        />,
        { language },
      )
      await document.fonts.ready

      const region = screen.getByRole('region', {
        name: bundle.impersonation.regionLabel,
      })
      const rect = region.getBoundingClientRect()
      expect(rect.height).toBeLessThanOrEqual(48)
      expect(rect.width).toBeLessThanOrEqual(390)
      expect(
        lineCountWithin(region.firstElementChild as HTMLElement),
      ).toBeLessThanOrEqual(1.5)
      expect(
        screen.getByText(
          bundle.impersonation.expiringSoon.replace('{{minutes}}', '2'),
        ),
      ).toBeInTheDocument()
      expect(
        screen.getByText(SUBJECT).getBoundingClientRect().width,
      ).toBeGreaterThan(0)
    },
  )

  it.each(['en-US', 'zh-CN'] as const)(
    'ends the acting-as sentence with the subject so a long name truncates at the sentence end (%s)',
    async (language) => {
      await page.viewport(390, 844)
      const bundle = bundles[language]
      const subjectName = 'Alexandria Konstantinopoulos-Wellington'
      const sentence = bundle.impersonation.actingAs.replace(
        '{{subject}}',
        subjectName,
      )
      renderWithProviders(
        <ImpersonationBanner
          impersonation={{
            subject: subjectName,
            tenant: TENANT,
            expiresAt: futureExpiry(),
          }}
          onEnd={() => undefined}
          onToggleCollapsed={() => undefined}
        />,
        { language },
      )
      await document.fonts.ready

      const region = screen.getByRole('region', {
        name: bundle.impersonation.regionLabel,
      })
      expect(region).toHaveTextContent(sentence)
      await waitFor(() => {
        expect(screen.getByRole('status')).toHaveTextContent(sentence)
      })

      const subject = screen.getByText(subjectName)
      expect(subject).toHaveAttribute('title', subjectName)
      expect(subject.scrollWidth).toBeGreaterThan(subject.clientWidth)

      const sentenceNode = subject.parentElement as HTMLElement
      let after = ''
      let current: Element = subject
      while (current !== sentenceNode) {
        let sibling: Node | null = current.nextSibling
        while (sibling !== null) {
          after += sibling.textContent ?? ''
          sibling = sibling.nextSibling
        }
        current = current.parentElement as Element
      }
      expect(after).toBe('')
      expect(sentenceNode.textContent).toBe(sentence)
    },
  )

  it('keeps truncated long values in the expanded banner to at most two lines at 1280px', async () => {
    await page.viewport(1280, 900)
    renderBanner(
      <ImpersonationBanner
        impersonation={{
          subject: 'Alexandria Konstantinopoulos',
          tenant: 'a-very-long-tenant-identifier-that-must-not-grow',
          expiresAt: futureExpiry(),
        }}
        onEnd={() => undefined}
        onToggleCollapsed={() => undefined}
      />,
    )
    await document.fonts.ready

    const region = screen.getByRole('region', {
      name: enUS.impersonation.regionLabel,
    })
    const paragraph = region.firstElementChild as HTMLElement
    expect(lineCountWithin(paragraph)).toBeLessThanOrEqual(2.5)
  })
})
