import { describe, expect, it, vi } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { containerMaxWidthOf } from '@speed/test-utils/emitted-css'
import { auditRecordColumns } from './audit-record-columns.js'
import type { AuditRecordColumnsOptions } from './audit-record-columns.js'
import { buildAuditVocabularyLookup } from './audit-vocabulary.js'
import type { AdminAuditRecord } from '../operations.js'
import { recordFixture } from '../../test-utils/operations.js'
import { renderWithProviders } from '../../test-utils/render.js'
import { VOCABULARY } from '../../test-utils/audit.js'

function renderAuditColumnCells(
  record: AdminAuditRecord,
  options: Partial<AuditRecordColumnsOptions> = {},
): ReturnType<typeof renderWithProviders> {
  const columns = auditRecordColumns({
    headers: {
      time: 'time',
      action: 'action',
      actor: 'actor',
      outcome: 'outcome',
    },
    formatTime: (occurredAt) => occurredAt,
    ...options,
  })
  const action = columns.find((column) => column.id === 'action')
  const outcome = columns.find((column) => column.id === 'outcome')
  if (action === undefined || outcome === undefined) {
    throw new Error('missing action or outcome column')
  }
  return renderWithProviders(
    <>
      <div data-testid="action-cell">{action.cell(record, 0)}</div>
      <div data-testid="outcome-cell">{outcome.cell(record, 0)}</div>
    </>,
  )
}

describe('auditRecordColumns with a vocabulary', () => {
  it('shows the readable title before the recorded value and copies the recorded value', async () => {
    const user = userEvent.setup()
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
    renderAuditColumnCells(
      recordFixture({ id: 'rec-9', action: 'settings.set', object: '' }),
      {
        vocabulary: buildAuditVocabularyLookup(VOCABULARY),
        detailHref: (record) => `/admin/audit/${record.id}`,
      },
    )
    const actionCell = screen.getByTestId('action-cell')
    const link = within(actionCell).getByRole('link', { name: '修改设置' })
    expect(link).toHaveAttribute('href', '/admin/audit/rec-9')
    expect(within(actionCell).getByText('settings.set')).toBeVisible()
    expect(within(actionCell).getByTitle('修改设置 settings.set')).toHaveTextContent(
      '修改设置 settings.set',
    )
    await user.click(screen.getByRole('button', { name: '复制 settings.set' }))
    expect(writeText).toHaveBeenCalledWith('settings.set')
  })

  it('repeats a failed outcome tag in the action cell by the vocabulary kind', async () => {
    renderAuditColumnCells(
      recordFixture({ id: 'rec-9', action: 'settings.set', object: '', outcome: 'refused' }),
      { vocabulary: buildAuditVocabularyLookup(VOCABULARY) },
    )
    const actionCell = screen.getByTestId('action-cell')
    const repeated = within(actionCell).getByText('拒绝')
    expect(repeated.closest('.MuiChip-root')?.className).toContain(
      'MuiChip-colorError',
    )
    const outcomeCell = screen.getByTestId('outcome-cell')
    expect(within(outcomeCell).getByTitle('refused')).toHaveTextContent('拒绝')
  })
})

describe('auditRecordColumns without a vocabulary', () => {
  it('writes the recorded action as the link text and copies the recorded value', async () => {
    const user = userEvent.setup()
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
    renderAuditColumnCells(
      recordFixture({ id: 'rec-9', action: 'tenant.read', object: '', outcome: 'ok' }),
      { detailHref: (record) => `/admin/audit/${record.id}` },
    )
    const actionCell = screen.getByTestId('action-cell')
    const link = within(actionCell).getByRole('link', { name: 'tenant.read' })
    expect(link).toHaveAttribute('href', '/admin/audit/rec-9')
    expect(link).toHaveTextContent('tenant.read')
    expect(within(actionCell).getByTitle('tenant.read')).toHaveTextContent(
      'tenant.read',
    )
    await user.click(screen.getByRole('button', { name: '复制 tenant.read' }))
    expect(writeText).toHaveBeenCalledWith('tenant.read')

    const outcomeCell = screen.getByTestId('outcome-cell')
    const tag = within(outcomeCell).getByText('ok').closest('.MuiChip-root')
    expect(tag?.className).toContain('MuiChip-colorDefault')
    expect(within(actionCell).queryByText('ok')).toBeNull()
  })

  it('lets the action line fill its column, the primary cap being the width it asks for', () => {
    renderAuditColumnCells(
      recordFixture({ id: 'rec-9', action: 'tenant.read', object: '' }),
    )
    const actionCell = screen.getByTestId('action-cell')
    const actionLine = within(actionCell).getByTitle('tenant.read').parentElement
    if (actionLine === null) throw new Error('the action line box is missing')
    expect(actionLine).toHaveStyle({ minWidth: '100%' })
    expect(containerMaxWidthOf(actionLine)).toEqual(
      new Map([
        [0, 160],
        [900, 200],
      ]),
    )
  })

  it.each([
    ['success', 'MuiChip-colorSuccess', false],
    ['failed', 'MuiChip-colorError', true],
    ['ok', 'MuiChip-colorDefault', false],
    ['denied', 'MuiChip-colorDefault', false],
  ] as const)(
    'gives %s its generic tone without a vocabulary',
    (outcome, className, repeated) => {
      renderAuditColumnCells(
        recordFixture({ id: 'rec-9', action: 'tenant.read', object: '', outcome }),
      )
      const outcomeCell = screen.getByTestId('outcome-cell')
      const tag = within(outcomeCell)
        .getByText(outcome)
        .closest('.MuiChip-root')
      expect(tag?.className).toContain(className)
      const actionCell = screen.getByTestId('action-cell')
      expect(within(actionCell).queryByText(outcome) !== null).toBe(repeated)
    },
  )
})
