import { useState } from 'react'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { page } from 'vitest/browser'
import { expectNoAxeViolations } from '../../test-utils/axe.js'
import { renderWithProviders } from '../../test-utils/render.js'
import { TotpEnrollmentPanel } from './TotpEnrollmentPanel.js'

const PANEL_PROPS = {
  otpauthUri:
    'otpauth://totp/Example%20Co:alice%40example.com?secret=JBSWY3DPEHPK3PXP&issuer=Example%20Co',
  qrLabel: 'Scan this code with an authenticator app',
  guidance: 'Scan the code, then enter the six-digit code.',
  manualToggleLabel: "Can't scan? Enter the key manually",
  secret: { value: 'JBSWY3DPEHPK3PXP', display: 'JBSW Y3DP EHPK 3PXP' },
  secretLabel: 'Setup key',
  copyLabel: 'Copy setup key',
  copiedLabel: 'Setup key copied',
  copyVisibleLabel: 'Copy',
  parameters: [
    { label: 'Algorithm', value: 'SHA1' },
    { label: 'Digits', value: '6' },
    { label: 'Period (seconds)', value: '30' },
  ] as const,
  codeLabel: 'Six-digit code',
}

function Harness(): ReactNode {
  const [code, setCode] = useState('')
  return (
    <TotpEnrollmentPanel
      {...PANEL_PROPS}
      code={code}
      onCodeChange={setCode}
      primaryAction={<button type="button">Continue</button>}
    />
  )
}

function secretGroupRects(code: HTMLElement): DOMRect[][] {
  const walker = document.createTreeWalker(code, NodeFilter.SHOW_TEXT)
  const groups: DOMRect[][] = []
  let node = walker.nextNode()
  while (node !== null) {
    const text = node.textContent ?? ''
    const pattern = /\S+/g
    let match = pattern.exec(text)
    while (match !== null) {
      const range = document.createRange()
      range.setStart(node, match.index)
      range.setEnd(node, match.index + match[0].length)
      groups.push(Array.from(range.getClientRects()))
      match = pattern.exec(text)
    }
    node = walker.nextNode()
  }
  return groups
}

describe('TotpEnrollmentPanel secret wrapping in Chromium', () => {
  it('keeps every secret group on one line box and wraps only between groups', async () => {
    const user = userEvent.setup()
    await page.viewport(900, 700)
    renderWithProviders(
      <div style={{ width: 24 }}>
        <TotpEnrollmentPanel
          {...PANEL_PROPS}
          code=""
          onCodeChange={() => undefined}
          primaryAction={<button type="button">Continue</button>}
        />
      </div>,
      { language: 'en-US' },
    )

    await user.click(
      screen.getByRole('button', { name: PANEL_PROPS.manualToggleLabel }),
    )
    await screen.findByText(PANEL_PROPS.secretLabel)
    const code = document.querySelector('code')
    expect(code).not.toBeNull()

    const groups = secretGroupRects(code as HTMLElement)
    expect(groups.length).toBeGreaterThanOrEqual(4)
    for (const rects of groups) {
      expect(rects.length).toBe(1)
    }
    const lineTops = new Set(
      groups.map((rects) => Math.round(rects[0]?.top ?? 0)),
    )
    expect(lineTops.size).toBeGreaterThanOrEqual(2)
  })
})

describe('TotpEnrollmentPanel Label in Name in Chromium', () => {
  it('settles Label in Name with the manual disclosure open', async () => {
    const user = userEvent.setup()
    renderWithProviders(
      <>
        <h1>Two-factor setup</h1>
        <Harness />
      </>,
    )

    await user.click(
      screen.getByRole('button', {
        name: PANEL_PROPS.manualToggleLabel,
      }),
    )
    await screen.findByText(PANEL_PROPS.secretLabel)
    await expectNoAxeViolations({
      decidedInBrowser: 'totpManualDisclosure',
    })
  })
})
