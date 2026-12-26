import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import { renderWithProviders } from '../../test-utils/render.js'
import { expectNoAxeViolations } from '../../test-utils/axe.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }
import { AuditOutcome } from './audit-outcome.js'

function tag(label: string): HTMLElement {
  return screen.getByText(label).closest('.MuiChip-root') as HTMLElement
}

describe('AuditOutcome', () => {
  it.each(['success', 'ok'])('renders %s as a success tag with an icon', (value) => {
    renderWithProviders(<AuditOutcome value={value} />)
    expect(tag(value).className).toContain('MuiChip-colorSuccess')
    expect(tag(value).querySelector('svg[aria-hidden="true"]')).not.toBeNull()
  })

  it.each(['failed', 'failure', 'denied', 'refused', 'throttled'])(
    'renders %s as a failure tag with an icon',
    (value) => {
      renderWithProviders(<AuditOutcome value={value} />)
      expect(tag(value).className).toContain('MuiChip-colorError')
      expect(tag(value).querySelector('svg[aria-hidden="true"]')).not.toBeNull()
    },
  )

  it.each(['relaxed', 'Success'])(
    'renders %s as a neutral tag without an icon',
    (value) => {
      renderWithProviders(<AuditOutcome value={value} />)
      expect(tag(value).className).toContain('MuiChip-colorDefault')
      expect(tag(value).querySelector('svg')).toBeNull()
    },
  )

  it('uses different icons for success and failure', () => {
    renderWithProviders(
      <>
        <AuditOutcome value="success" />
        <AuditOutcome value="failed" />
      </>,
    )
    const ok = tag('success').querySelector('svg')?.innerHTML
    const bad = tag('failed').querySelector('svg')?.innerHTML
    expect(ok).not.toBe(bad)
  })

  it('shows the recorded value verbatim, untranslated', () => {
    renderWithProviders(<AuditOutcome value="failed" />)
    expect(screen.getByText('failed')).toBeInTheDocument()
  })

  it('renders the empty-value placeholder for an empty outcome', () => {
    renderWithProviders(<AuditOutcome value="" />)
    expect(screen.getByText(zhCN.common.emptyValue)).toBeInTheDocument()
    expect(document.querySelector('.MuiChip-root')).toBeNull()
  })

  it('has no axe violations', async () => {
    renderWithProviders(
      <>
        <h1>Outcomes</h1>
        <AuditOutcome value="success" />
        <AuditOutcome value="failed" />
        <AuditOutcome value="relaxed" />
      </>,
    )
    await expectNoAxeViolations()
  })
})
