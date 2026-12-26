import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import type { AuditAdminVocabulary } from '@speed/api-sdk'
import { renderWithProviders } from '../../test-utils/render.js'
import { expectNoAxeViolations } from '../../test-utils/axe.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }
import { buildAuditVocabularyLookup } from './audit-vocabulary.js'
import { AuditOutcome } from './audit-outcome.js'

const vocabulary: AuditAdminVocabulary = {
  actions: [],
  outcomes: [
    { name: 'failed', title: '失败', kind: 'failure', aliases: ['failure'] },
    { name: 'noop', title: '', kind: 'other', aliases: [] },
    { name: 'other', title: '其他', kind: 'other', aliases: [] },
    { name: 'refused', title: '拒绝', kind: 'failure', aliases: [] },
    { name: 'success', title: '成功', kind: 'success', aliases: ['ok'] },
  ],
}
const lookup = buildAuditVocabularyLookup(vocabulary)

function tag(label: string): HTMLElement {
  return screen.getByText(label).closest('.MuiChip-root') as HTMLElement
}

describe('AuditOutcome', () => {
  it('renders success and failed with their generic tones and icons without a vocabulary', () => {
    renderWithProviders(
      <>
        <AuditOutcome value="success" />
        <AuditOutcome value="failed" />
      </>,
    )
    expect(tag('success').className).toContain('MuiChip-colorSuccess')
    expect(tag('success').querySelector('svg[aria-hidden="true"]')).not.toBeNull()
    expect(tag('failed').className).toContain('MuiChip-colorError')
    expect(tag('failed').querySelector('svg[aria-hidden="true"]')).not.toBeNull()
  })

  it.each(['ok', 'failure', 'denied', 'refused', 'throttled', 'relaxed', 'Success'])(
    'renders %s as neutral without a vocabulary',
    (value) => {
      renderWithProviders(<AuditOutcome value={value} />)
      expect(tag(value).className).toContain('MuiChip-colorDefault')
      expect(tag(value).querySelector('svg')).toBeNull()
    },
  )

  it('takes the tone and icon of each matched outcome kind', () => {
    renderWithProviders(
      <>
        <AuditOutcome value="ok" vocabulary={lookup} />
        <AuditOutcome value="refused" vocabulary={lookup} />
        <AuditOutcome value="other" vocabulary={lookup} />
      </>,
    )
    expect(tag('成功').className).toContain('MuiChip-colorSuccess')
    expect(tag('成功').querySelector('svg[aria-hidden="true"]')).not.toBeNull()
    expect(tag('拒绝').className).toContain('MuiChip-colorError')
    expect(tag('拒绝').querySelector('svg[aria-hidden="true"]')).not.toBeNull()
    expect(tag('其他').className).toContain('MuiChip-colorDefault')
    expect(tag('其他').querySelector('svg')).toBeNull()
  })

  it('uses different icons for success and failure', () => {
    renderWithProviders(
      <>
        <AuditOutcome value="success" vocabulary={lookup} />
        <AuditOutcome value="refused" vocabulary={lookup} />
      </>,
    )
    const ok = tag('成功').querySelector('svg')?.innerHTML
    const bad = tag('拒绝').querySelector('svg')?.innerHTML
    expect(ok).not.toBe(bad)
  })

  it('labels a matched term with its title and gives the tag the recorded value as hover title', () => {
    renderWithProviders(<AuditOutcome value="ok" vocabulary={lookup} />)
    expect(screen.getByText('成功')).toBeInTheDocument()
    expect(screen.queryByText('ok')).toBeNull()
    expect(screen.getByTitle('ok')).toHaveTextContent('成功')
  })

  it('keeps the recorded value for a term with an empty title or no match, without a hover title', () => {
    renderWithProviders(
      <>
        <AuditOutcome value="noop" vocabulary={lookup} />
        <AuditOutcome value="unmatched" vocabulary={lookup} />
      </>,
    )
    expect(screen.getByText('noop')).toBeInTheDocument()
    expect(screen.getByText('unmatched')).toBeInTheDocument()
    expect(screen.queryByTitle('noop')).toBeNull()
    expect(screen.queryByTitle('unmatched')).toBeNull()
  })

  it('falls back to the generic tones for unmatched values even with a vocabulary', () => {
    const partial = buildAuditVocabularyLookup({
      actions: [],
      outcomes: [
        { name: 'refused', title: '拒绝', kind: 'failure', aliases: [] },
      ],
    })
    renderWithProviders(
      <>
        <AuditOutcome value="failed" vocabulary={partial} />
        <AuditOutcome value="ok" vocabulary={partial} />
      </>,
    )
    expect(tag('failed').className).toContain('MuiChip-colorError')
    expect(tag('ok').className).toContain('MuiChip-colorDefault')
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
        <AuditOutcome value="success" vocabulary={lookup} />
        <AuditOutcome value="refused" vocabulary={lookup} />
        <AuditOutcome value="other" vocabulary={lookup} />
        <AuditOutcome value="unmatched" vocabulary={lookup} />
      </>,
    )
    await expectNoAxeViolations()
  })
})
