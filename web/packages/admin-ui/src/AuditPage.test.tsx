import { useState } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { waitForCondition } from '@speed/test-utils/wait'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type {
  AuditAdminRecordsExportParams,
  AuditAdminVocabulary,
} from '@speed/api-sdk'
import { DisplayTimeZoneProvider } from '@speed/ui-kit'
import { formatInstant } from '@speed/i18n'
import { AuditPage } from './AuditPage.js'
import type { AdminAuditRecord } from './operations.js'
import { TEST_TIME_ZONE } from '@speed/test-utils/render'
import { renderWithProviders } from '../test-utils/render.js'
import { captureDownloads } from '../test-utils/download.js'
import {
  columnVisibility,
  containerMaxWidthOf,
} from '../test-utils/container-visibility.js'
import { hasCoarsePointerTouchTarget } from '@speed/test-utils/emitted-css'
import {
  accountFixture,
  createAdminOperations,
  makeAdminBackend,
} from '../test-utils/operations.js'
import type { AdminBackend } from '../test-utils/operations.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import { VOCABULARY, chipsIn } from '../test-utils/audit.js'
import {
  NEXT_PAGE_LABEL,
  PREVIOUS_PAGE_LABEL,
  UNKNOWN_TOTAL_LABEL,
  fill,
} from '../test-utils/accounts-page.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }
import enUS from './locales/en-US.json' with { type: 'json' }

beforeEach(() => {
  window.history.replaceState(null, '', '/')
})

const COPY = zhCN.common as { readonly updatedAt: string; readonly refreshed: string; readonly refresh: string }

const record: AdminAuditRecord = {
  id: '42',
  tenant: 'acme',
  occurred_at: '2026-10-15T12:00:00Z',
  actor: 'acc-1',
  actor_kind: '',
  source: 'console',
  action: 'tenant.create',
  object: 'tenant/acme',
  outcome: 'ok',
  purpose: '',
  detail: {},
}

const page = (entries: readonly AdminAuditRecord[], next = '') => ({
  entries: [...entries],
  next,
})

const VOCABULARY_EN: AuditAdminVocabulary = {
  actions: [
    { name: 'authn.login', title: '', aliases: [] },
    { name: 'db.update', title: 'Update database: update', aliases: ['update'] },
    { name: 'settings.set', title: 'Change settings', aliases: [] },
  ],
  outcomes: [
    { name: 'denied', title: '', kind: 'failure', aliases: [] },
    { name: 'failed', title: 'Failed', kind: 'failure', aliases: ['failure'] },
    { name: 'refused', title: 'Refused', kind: 'failure', aliases: [] },
    { name: 'success', title: 'Success', kind: 'success', aliases: ['ok'] },
  ],
}

const dbRecord: AdminAuditRecord = {
  ...record,
  id: '44',
  action: 'db.update',
  outcome: 'ok',
}

function vocabularyBackend(overrides: Partial<AdminBackend> = {}): AdminBackend {
  return makeAdminBackend({
    getVocabulary: () => Promise.resolve(VOCABULARY),
    ...overrides,
  })
}

function ZoneSwitcher({
  zones,
}: {
  readonly zones: readonly string[]
}) {
  const [index, setIndex] = useState(0)
  return (
    <DisplayTimeZoneProvider timeZone={zones[index]}>
      <button
        type="button"
        onClick={() =>
          setIndex((current) => Math.min(current + 1, zones.length - 1))
        }
      >
        switch-display-zone
      </button>
      <AuditPage />
    </DisplayTimeZoneProvider>
  )
}

describe('AuditPage', () => {
  it('raises its toolbar and pager actions to the 44px floor under a coarse pointer', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () => Promise.resolve(page([record], 'next')),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    const gated = [
      await screen.findByRole('button', { name: COPY.refresh }),
      screen.getByRole('button', { name: PREVIOUS_PAGE_LABEL }),
      screen.getByRole('button', { name: NEXT_PAGE_LABEL }),
    ]
    for (const control of gated) {
      expect(hasCoarsePointerTouchTarget(control)).toBe(true)
    }
  })

  it('renders the settled empty state when no record matches', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(<AuditPage />, { operations })
    expect(await screen.findByText(zhCN.audit.empty.title)).toBeInTheDocument()
  })

  it('lists records', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    renderWithProviders(<AuditPage />, { operations })
    expect(await screen.findByText('tenant.create')).toBeInTheDocument()
    expect(screen.getByText('tenant/acme')).toBeInTheDocument()
    expect(screen.getByText('ok')).toBeInTheDocument()
  })

  it('renders records as a table with column headers', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    for (const name of [
      zhCN.audit.column.time,
      zhCN.audit.column.action,
      zhCN.audit.column.outcome,
      zhCN.audit.column.actor,
    ]) {
      expect(screen.getByRole('columnheader', { name })).toBeInTheDocument()
    }
    expect(
      screen.queryByRole('columnheader', { name: zhCN.auditDetail.field.object }),
    ).toBeNull()
  })

  it('keeps the outcome visible in a laptop-wide container alongside the actor', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    expect(
      columnVisibility(
        screen.getByRole('columnheader', { name: zhCN.audit.column.actor }),
      ),
    ).toEqual({ hiddenAt: 0, visibleFrom: 900 })
    expect(
      columnVisibility(
        screen.getByRole('columnheader', { name: zhCN.audit.column.outcome }),
      ),
    ).toEqual({ hiddenAt: 0, visibleFrom: 600 })
    expect(
      columnVisibility(screen.getByText('ok').closest('td')!),
    ).toEqual({ hiddenAt: 0, visibleFrom: 600 })
    expect(
      columnVisibility(
        screen.getByRole('columnheader', { name: zhCN.audit.column.time }),
      ),
    ).toBeNull()
    expect(
      columnVisibility(
        screen.getByRole('columnheader', { name: zhCN.audit.column.action }),
      ),
    ).toBeNull()
  })

  it('writes the object on the second line of the action cell, never in a cell of its own', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    const actionCell = screen.getByText('tenant.create').closest('td')
    expect(screen.getByText('tenant/acme').closest('td')).toBe(actionCell)
    expect(
      screen.queryByRole('columnheader', { name: zhCN.auditDetail.field.object }),
    ).toBeNull()
    expect(columnVisibility(actionCell!)).toBeNull()
  })

  it('renders no object line when the record has no object', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () =>
          Promise.resolve(page([{ ...record, object: '' }])),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    const actionCell = screen.getByText('tenant.create').closest('td')!
    expect(actionCell.textContent).toBe('tenant.create')
  })

  it('copies the recorded action, not the object, from the action cell', async () => {
    const user = userEvent.setup()
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    await user.click(screen.getByRole('button', { name: '复制 tenant.create' }))
    expect(writeText).toHaveBeenCalledWith('tenant.create')
    expect(writeText).not.toHaveBeenCalledWith('tenant/acme')
  })

  it('renders the outcome as a status tag, and a failed record repeats its tag in the action cell for narrow containers', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () =>
          Promise.resolve(
            page([
              record,
              { ...record, id: '43', action: 'tenant.delete', outcome: 'failed' },
            ]),
          ),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    const okTag = screen.getByText('ok').closest('.MuiChip-root')
    expect(okTag?.className).toContain('MuiChip-colorSuccess')
    const failedTags = screen
      .getAllByText('failed')
      .map((node) => node.closest('.MuiChip-root'))
    expect(failedTags).toHaveLength(2)
    for (const tag of failedTags) {
      expect(tag?.className).toContain('MuiChip-colorError')
    }
    const failedActionCell = screen.getByText('tenant.delete').closest('td')!
    expect(within(failedActionCell).getByText('failed')).toBeInTheDocument()
    const okActionCell = screen.getByText('tenant.create').closest('td')!
    expect(within(okActionCell).queryByText('ok')).toBeNull()
  })

  it('caps the action line and its copy control together with the primary cap, titles it, and lets the object and actor wrap or cap flat', async () => {
    const action = 'pkg.objectstore.metadata.create'
    const object = '/api/v1/objects/a-very-long-registered-route'
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () =>
          Promise.resolve(page([{ ...record, action, object }])),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText(action)

    const primaryCap = new Map([
      [0, 160],
      [900, 200],
    ])
    const actionLine = screen.getByText(action)
    const actionCell = actionLine.closest('td')
    expect(actionCell).not.toHaveAttribute('title')
    expect(actionLine).toHaveAttribute('title', action)
    expect(containerMaxWidthOf(actionLine.parentElement!)).toEqual(primaryCap)

    const objectLine = screen.getByText(object)
    expect(containerMaxWidthOf(objectLine)).toEqual(new Map())
    expect(objectLine).not.toHaveStyle({ maxWidth: '160px' })

    const actorText = await screen.findByText('Operator')
    const actorCell = actorText.closest('td')
    expect(actorCell).not.toHaveAttribute('title', 'acc-1')
    expect(
      within(actorCell as HTMLElement).queryByRole('button'),
    ).toBeNull()
    expect(actorCell!.firstElementChild).toHaveStyle({ maxWidth: '160px' })
    expect(
      containerMaxWidthOf(actorCell!.firstElementChild!),
    ).toEqual(new Map())
  })

  it("formats the recorded time in the harness's default display zone", async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    const expected = new Intl.DateTimeFormat('zh-CN', {
      dateStyle: 'medium',
      timeStyle: 'short',
      timeZone: TEST_TIME_ZONE,
    }).format(new Date(record.occurred_at))
    expect(screen.getByText(expected)).toBeInTheDocument()
  })

  it('formats the recorded time in a display zone other than the browser zone', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    renderWithProviders(<AuditPage />, {
      operations,
      timeZone: 'Asia/Tokyo',
    })
    await screen.findByText('tenant.create')
    const expected = new Intl.DateTimeFormat('zh-CN', {
      dateStyle: 'medium',
      timeStyle: 'short',
      timeZone: 'Asia/Tokyo',
    }).format(new Date(record.occurred_at))
    expect(screen.getByText(expected)).toBeInTheDocument()
  })

  it('reads the since and until inputs in the display zone', async () => {
    const user = userEvent.setup()
    const seen: { since?: string; until?: string } = {}
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) => {
          seen.since = params?.since
          seen.until = params?.until
          return Promise.resolve(page([record]))
        },
      }),
    )
    renderWithProviders(<AuditPage />, {
      operations,
      timeZone: 'Asia/Tokyo',
    })
    await screen.findByText('tenant.create')
    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.since), {
      target: { value: '2026-10-15T09:30' },
    })
    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.until), {
      target: { value: '2026-10-15T10:00' },
    })
    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.apply }))
    await waitForCondition(() => {
      expect(seen.since).toBe('2026-10-15T00:30:00.000Z')
      expect(seen.until).toBe('2026-10-15T01:01:00.000Z')
    })
  })

  it('refuses a since reading the display zone skips instead of dropping the bound', async () => {
    const user = userEvent.setup()
    const seen: Array<{ since?: string }> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) => {
          seen.push({ since: params?.since })
          return Promise.resolve(page([record]))
        },
      }),
    )
    const { queryClient } = renderWithProviders(<AuditPage />, {
      operations,
      timeZone: 'America/New_York',
    })
    await screen.findByText('tenant.create')
    const since = screen.getByLabelText(zhCN.audit.filters.since)
    const apply = screen.getByRole('button', {
      name: zhCN.audit.filters.apply,
    })

    fireEvent.change(since, { target: { value: '2026-03-08T03:30' } })
    await user.click(apply)
    await waitForCondition(() => {
      expect(seen.at(-1)?.since).toBe('2026-03-08T07:30:00.000Z')
    })

    const requestsBeforeRefusal = seen.length
    fireEvent.change(since, { target: { value: '2026-03-08T02:30' } })
    await user.click(apply)

    expect(
      await screen.findByText(zhCN.audit.filters.timeUnavailable),
    ).toBeInTheDocument()
    expect(since).toHaveAttribute('aria-invalid', 'true')
    expect(since).toHaveFocus()
    await waitFor(() => expect(queryClient.isFetching()).toBe(0))
    expect(seen).toHaveLength(requestsBeforeRefusal)
  })

  it('reports an until reading the display zone skips on its own field', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    renderWithProviders(<AuditPage />, {
      operations,
      timeZone: 'America/New_York',
    })
    await screen.findByText('tenant.create')
    const until = screen.getByLabelText(zhCN.audit.filters.until)
    fireEvent.change(until, { target: { value: '2026-03-08T02:30' } })
    await user.click(
      screen.getByRole('button', { name: zhCN.audit.filters.apply }),
    )
    expect(
      await screen.findByText(zhCN.audit.filters.timeUnavailable),
    ).toBeInTheDocument()
    expect(until).toHaveAttribute('aria-invalid', 'true')
    expect(until).toHaveFocus()
    expect(screen.getByLabelText(zhCN.audit.filters.since)).not.toHaveAttribute(
      'aria-invalid',
      'true',
    )
  })

  it('names an out-of-range reading as out of range and focuses its field', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    const since = screen.getByLabelText(zhCN.audit.filters.since)
    const until = screen.getByLabelText(zhCN.audit.filters.until)

    fireEvent.change(since, { target: { value: '10000-01-01T00:00' } })
    fireEvent.change(until, { target: { value: '2026-03-08T02:30' } })
    await user.click(
      screen.getByRole('button', { name: zhCN.audit.filters.apply }),
    )

    expect(
      await screen.findByText(zhCN.audit.filters.timeOutOfRange),
    ).toBeInTheDocument()
    expect(
      await screen.findByText(zhCN.audit.filters.timeUnavailable),
    ).toBeInTheDocument()
    expect(since).toHaveAttribute('aria-invalid', 'true')
    expect(since).toHaveFocus()
    expect(until).not.toHaveFocus()
  })

  it('presents the since and until inputs in the interface language', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    const { i18n } = renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')

    const since = screen.getByLabelText(zhCN.audit.filters.since)
    const until = screen.getByLabelText(zhCN.audit.filters.until)
    expect(since).toHaveAttribute('lang', 'zh-CN')
    expect(until).toHaveAttribute('lang', 'zh-CN')

    await act(async () => {
      await i18n.changeLanguage('en-US')
    })
    expect(screen.getByLabelText(enUS.audit.filters.since)).toHaveAttribute(
      'lang',
      'en-US',
    )
    expect(screen.getByLabelText(enUS.audit.filters.until)).toHaveAttribute(
      'lang',
      'en-US',
    )
  })

  it('translates a field refusal when it renders, not when it is set', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    const { i18n } = renderWithProviders(<AuditPage />, {
      operations,
      timeZone: 'America/New_York',
    })
    await screen.findByText('tenant.create')

    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.since), {
      target: { value: '2026-03-08T02:30' },
    })
    await user.click(
      screen.getByRole('button', { name: zhCN.audit.filters.apply }),
    )
    expect(
      await screen.findByText(zhCN.audit.filters.timeUnavailable),
    ).toBeInTheDocument()

    await act(async () => {
      await i18n.changeLanguage('en-US')
    })
    expect(
      await screen.findByText(enUS.audit.filters.timeUnavailable),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.audit.filters.timeUnavailable),
    ).not.toBeInTheDocument()
  })

  it('resolves an overlapping since to the earlier instant', async () => {
    const user = userEvent.setup()
    const seen: { since?: string } = {}
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) => {
          seen.since = params?.since
          return Promise.resolve(page([record]))
        },
      }),
    )
    renderWithProviders(<AuditPage />, {
      operations,
      timeZone: 'America/New_York',
    })
    await screen.findByText('tenant.create')

    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.since), {
      target: { value: '2026-11-01T01:30' },
    })
    await user.click(
      screen.getByRole('button', { name: zhCN.audit.filters.apply }),
    )
    await waitForCondition(() => {
      expect(seen.since).toBe('2026-11-01T05:30:00.000Z')
    })
  })

  it('resolves an overlapping until to the later instant', async () => {
    const user = userEvent.setup()
    const seen: { until?: string } = {}
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) => {
          seen.until = params?.until
          return Promise.resolve(page([record]))
        },
      }),
    )
    renderWithProviders(<AuditPage />, {
      operations,
      timeZone: 'America/New_York',
    })
    await screen.findByText('tenant.create')

    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.until), {
      target: { value: '2026-11-01T01:30' },
    })
    await user.click(
      screen.getByRole('button', { name: zhCN.audit.filters.apply }),
    )
    await waitForCondition(() => {
      expect(seen.until).toBe('2026-11-01T06:31:00.000Z')
    })
  })

  it('keeps the applied instant when a regenerated draft reads the repeated hour', async () => {
    const user = userEvent.setup()
    const seen: Array<{ since?: string }> = []
    const exports: AuditAdminRecordsExportParams[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) => {
          seen.push({ since: params?.since })
          return Promise.resolve(page([record]))
        },
        exportRecords: (params) => {
          exports.push(params ?? {})
          return Promise.resolve(new Blob([]))
        },
      }),
    )
    const { queryClient } = renderWithProviders(
      <ZoneSwitcher zones={['UTC', 'America/New_York']} />,
      { operations },
    )
    await screen.findByText('tenant.create')
    const since = screen.getByLabelText(zhCN.audit.filters.since)
    const apply = screen.getByRole('button', { name: zhCN.audit.filters.apply })

    fireEvent.change(since, { target: { value: '2026-11-01T06:30' } })
    await user.click(apply)
    await waitForCondition(() => {
      expect(seen.at(-1)?.since).toBe('2026-11-01T06:30:00.000Z')
    })

    await user.click(
      screen.getByRole('button', { name: 'switch-display-zone' }),
    )
    await waitForCondition(() => {
      expect(since).toHaveValue('2026-11-01T01:30')
    })
    const control = screen.getByRole('button', {
      name: zhCN.audit.export.label,
    })
    expect(control).not.toHaveAttribute('aria-disabled', 'true')
    expect(
      screen.queryByText(zhCN.audit.export.applyFirst),
    ).not.toBeInTheDocument()

    await user.click(apply)
    await waitFor(() => expect(queryClient.isFetching()).toBe(0))
    expect(
      seen.filter((params) => params.since === '2026-11-01T05:30:00.000Z'),
    ).toHaveLength(0)
    await user.click(control)
    await waitForCondition(() => expect(exports).toHaveLength(1))
    expect(exports[0]?.since).toBe('2026-11-01T06:30:00.000Z')
  })

  it('keeps an applied upper bound when a regenerated draft reads the repeated hour', async () => {
    const user = userEvent.setup()
    const seen: Array<{ until?: string }> = []
    const exports: AuditAdminRecordsExportParams[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) => {
          seen.push({ until: params?.until })
          return Promise.resolve(page([record]))
        },
        exportRecords: (params) => {
          exports.push(params ?? {})
          return Promise.resolve(new Blob([]))
        },
      }),
    )
    renderWithProviders(
      <ZoneSwitcher zones={['UTC', 'America/New_York']} />,
      { operations },
    )
    await screen.findByText('tenant.create')
    const until = screen.getByLabelText(zhCN.audit.filters.until)
    const apply = screen.getByRole('button', { name: zhCN.audit.filters.apply })

    fireEvent.change(until, { target: { value: '2026-11-01T05:30' } })
    await user.click(apply)
    await waitForCondition(() => {
      expect(seen.at(-1)?.until).toBe('2026-11-01T05:31:00.000Z')
    })

    await user.click(
      screen.getByRole('button', { name: 'switch-display-zone' }),
    )
    await waitForCondition(() => {
      expect(until).toHaveValue('2026-11-01T01:30')
    })
    const control = screen.getByRole('button', {
      name: zhCN.audit.export.label,
    })
    expect(control).not.toHaveAttribute('aria-disabled', 'true')
    expect(
      screen.queryByText(zhCN.audit.export.applyFirst),
    ).not.toBeInTheDocument()

    const requestsBefore = seen.length
    await user.click(apply)
    await user.click(screen.getByRole('button', { name: COPY.refresh }))
    await waitForCondition(() => {
      expect(seen.length).toBeGreaterThan(requestsBefore)
      expect(seen.at(-1)?.until).toBe('2026-11-01T05:31:00.000Z')
    })
    expect(
      seen
        .slice(requestsBefore)
        .filter((params) => params.until === '2026-11-01T06:31:00.000Z'),
    ).toHaveLength(0)
    await user.click(control)
    await waitForCondition(() => expect(exports).toHaveLength(1))
    expect(exports[0]?.until).toBe('2026-11-01T05:31:00.000Z')
  })

  it('regenerates the applied time drafts when the display zone changes', async () => {
    const user = userEvent.setup()
    const seen: { since?: string } = {}
    const exports: AuditAdminRecordsExportParams[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) => {
          seen.since = params?.since
          return Promise.resolve(page([record]))
        },
        exportRecords: (params) => {
          exports.push(params ?? {})
          return Promise.resolve(new Blob([]))
        },
      }),
    )
    renderWithProviders(<ZoneSwitcher zones={['America/New_York', 'Asia/Tokyo']} />, {
      operations,
    })
    await screen.findByText('tenant.create')
    const since = screen.getByLabelText(zhCN.audit.filters.since)
    fireEvent.change(since, { target: { value: '2026-11-01T01:30' } })
    await user.click(
      screen.getByRole('button', { name: zhCN.audit.filters.apply }),
    )
    await waitForCondition(() => {
      expect(seen.since).toBe('2026-11-01T05:30:00.000Z')
    })

    await user.click(
      screen.getByRole('button', { name: 'switch-display-zone' }),
    )
    await waitForCondition(() => {
      expect(since).toHaveValue('2026-11-01T14:30')
    })
    const control = screen.getByRole('button', {
      name: zhCN.audit.export.label,
    })
    expect(control).not.toHaveAttribute('aria-disabled', 'true')
    await user.click(control)
    await waitForCondition(() => expect(exports).toHaveLength(1))
    expect(exports[0]?.since).toBe('2026-11-01T05:30:00.000Z')
  })

  it('recomputes the unavailable marker against the new display zone', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    renderWithProviders(<ZoneSwitcher zones={['UTC', 'America/New_York']} />, {
      operations,
    })
    await screen.findByText('tenant.create')
    const since = screen.getByLabelText(zhCN.audit.filters.since)
    fireEvent.change(since, { target: { value: '2026-03-08T02:30' } })
    expect(
      screen.queryByText(zhCN.audit.filters.timeUnavailable),
    ).not.toBeInTheDocument()

    await user.click(
      screen.getByRole('button', { name: 'switch-display-zone' }),
    )
    expect(
      await screen.findByText(zhCN.audit.filters.timeUnavailable),
    ).toBeInTheDocument()
    expect(since).toHaveAttribute('aria-invalid', 'true')
    expect(since).toHaveValue('2026-03-08T02:30')
  })

  it('renders no time for a malformed timestamp', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () =>
          Promise.resolve(page([{ ...record, occurred_at: 'not-a-date' }])),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    expect(await screen.findByText('tenant.create')).toBeInTheDocument()
    expect(screen.queryByText('not-a-date')).not.toBeInTheDocument()
  })

  it('renders the actor as the account display name', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () => Promise.resolve(page([record])),
        getAccount: () =>
          Promise.resolve(accountFixture({ display_name: 'Ada Lovelace' })),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    expect(await screen.findByText('Ada Lovelace')).toBeInTheDocument()
    expect(screen.queryByText('acc-1')).not.toBeInTheDocument()
  })

  it('renders the neutral copy when the account read fails, never the recorded actor', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () =>
          Promise.resolve(page([{ ...record, actor: 'system' }])),
        getAccount: () => Promise.reject(new Error('not an account')),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    expect(
      await screen.findByText(zhCN.common.accountUnavailable),
    ).toBeInTheDocument()
    expect(screen.queryByText('system')).toBeNull()
  })

  it('marks an actor whose account read is refused as unresolved', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () => Promise.resolve(page([record])),
        getAccount: () => Promise.reject(new Error('forbidden')),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    const cell = await screen.findByTitle(zhCN.common.accountUnresolved)
    expect(cell).toHaveTextContent(zhCN.common.accountUnavailable)
    expect(cell).not.toHaveTextContent('acc-1')
    expect(cell).toHaveAttribute('title', zhCN.common.accountUnresolved)
  })

  it('applies the action filter server-side on submit', async () => {
    const user = userEvent.setup()
    const seen: { action?: string[] } = {}
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) => {
          seen.action = params?.action
          return Promise.resolve(page([record]))
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    await user.type(
      screen.getByLabelText(zhCN.audit.filters.action),
      'tenant.create, account.delete',
    )
    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.apply }))
    await waitForCondition(() => {
      expect(seen.action).toEqual(['tenant.create', 'account.delete'])
    })
  })

  it('applies the outcome and actor filters server-side on submit', async () => {
    const user = userEvent.setup()
    const seen: { outcome?: string[]; actor?: string[] } = {}
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) => {
          seen.outcome = params?.outcome
          seen.actor = params?.actor
          return Promise.resolve(page([record]))
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    await user.type(screen.getByLabelText(zhCN.audit.filters.outcome), 'ok, denied')
    await user.type(screen.getByLabelText(zhCN.audit.filters.actor), 'acc-1')
    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.apply }))
    await waitForCondition(() => {
      expect(seen.outcome).toEqual(['success', 'ok', 'denied'])
      expect(seen.actor).toEqual(['acc-1'])
    })
  })

  it('clears the action, outcome and actor filters on reset', async () => {
    const user = userEvent.setup()
    const requests: Array<{
      action?: string[]
      outcome?: string[]
      actor?: string[]
    }> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) => {
          requests.push({
            action: params?.action,
            outcome: params?.outcome,
            actor: params?.actor,
          })
          return Promise.resolve(page([record]))
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    await user.type(screen.getByLabelText(zhCN.audit.filters.action), 'tenant.create')
    await user.type(screen.getByLabelText(zhCN.audit.filters.outcome), 'ok')
    await user.type(screen.getByLabelText(zhCN.audit.filters.actor), 'acc-1')
    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.apply }))
    await waitForCondition(() => {
      expect(
        requests.some(
          (request) =>
            request.action?.[0] === 'tenant.create' &&
            request.outcome?.includes('success') === true &&
            request.outcome?.includes('ok') === true &&
            request.actor?.[0] === 'acc-1',
        ),
      ).toBe(true)
    })
    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.reset }))
    await waitForCondition(() => {
      const last = requests.at(-1)
      expect(last?.action ?? []).toEqual([])
      expect(last?.outcome ?? []).toEqual([])
      expect(last?.actor ?? []).toEqual([])
    })
  })

  it('pages forward with the cursor the read answered with', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) =>
          Promise.resolve(
            params?.cursor === 'c1'
              ? page([{ ...record, id: '43', action: 'tenant.disable' }])
              : page([record], 'c1'),
          ),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    expect(await screen.findByText('tenant.disable')).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: PREVIOUS_PAGE_LABEL }),
    ).not.toHaveAttribute('aria-disabled', 'true')
  })

  it('keeps both pager directions inside the records table card', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () => Promise.resolve(page([record], 'c1')),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    const card = screen.getByRole('table').closest('.MuiCard-root')
    expect(card).not.toBeNull()
    for (const name of [PREVIOUS_PAGE_LABEL, NEXT_PAGE_LABEL]) {
      expect(
        screen.getByRole('button', { name }).closest('.MuiCard-root'),
        name,
      ).toBe(card)
    }
  })

  it('keeps the pager focusable, refusing the first page’s previous control without a reason', async () => {
    const user = userEvent.setup()
    const requests: Array<{ cursor?: string }> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) => {
          requests.push({ cursor: params?.cursor })
          return Promise.resolve(page([record], 'c1'))
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    const prev = screen.getByRole('button', { name: PREVIOUS_PAGE_LABEL })
    expect(prev).toHaveAttribute('aria-disabled', 'true')
    expect(prev).not.toHaveAttribute('aria-describedby')
    prev.focus()
    expect(prev).toHaveFocus()

    const requestsBefore = requests.length
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    fireEvent.click(prev)
    await waitFor(() => expect(requests.length).toBe(requestsBefore))
    expect(prev).toHaveFocus()
  })

  it('keeps focus on the next control when it reaches the last page', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) =>
          Promise.resolve(
            params?.cursor === 'c1'
              ? page([{ ...record, id: '43', action: 'tenant.disable' }])
              : page([record], 'c1'),
          ),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    const next = screen.getByRole('button', { name: NEXT_PAGE_LABEL })
    expect(next).not.toHaveAttribute('aria-disabled', 'true')

    await user.click(next)
    expect(await screen.findByText('tenant.disable')).toBeInTheDocument()
    await waitForCondition(() => {
      expect(next).toHaveAttribute('aria-disabled', 'true')
    })
    expect(next).toHaveFocus()
  })

  it('renders the retryable error placeholder when the read fails', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () => Promise.reject(new Error('boom')),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    expect(await screen.findByText(zhCN.audit.error.title)).toBeInTheDocument()
    expect(screen.getByText(zhCN.audit.error.description)).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: zhCN.audit.retry }),
    ).toBeInTheDocument()
  })

  it('renders the permission placeholder with no retry when the read is refused with 403', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () => Promise.reject({ status: 403, code: 'client.http.403' }),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    expect(await screen.findByText(zhCN.forbidden.title)).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.audit.retry }),
    ).toBeNull()
  })

  it('shows the update time in the action group only once a read has settled', async () => {
    let resolveRead!: (value: ReturnType<typeof page>) => void
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () =>
          new Promise<ReturnType<typeof page>>((resolve) => {
            resolveRead = resolve
          }),
      }),
    )
    const { queryClient } = renderWithProviders(<AuditPage />, { operations })
    const header = await screen.findByRole('banner')
    const prefix = COPY.updatedAt.split('{{time}}')[0] ?? COPY.updatedAt
    expect(
      within(header).queryByText((content) => content.startsWith(prefix)),
    ).toBeNull()
    expect(within(header).getByRole('status').textContent).toBe('')

    await act(async () => {
      resolveRead(page([record]))
      await Promise.resolve()
    })
    await screen.findByText('tenant.create')

    const state = queryClient
      .getQueryCache()
      .getAll()
      .find(
        (query) =>
          Array.isArray(query.queryKey) &&
          query.queryKey[0] === 'console-test' &&
          query.queryKey[1] === 'audit',
      )
    const expected = COPY.updatedAt.replace(
      '{{time}}',
      formatInstant(state!.state.dataUpdatedAt, 'zh-CN', {
        timeZone: TEST_TIME_ZONE,
        style: 'long',
      }),
    )
    const label = await within(header).findByText(expected)
    const refresh = within(header).getByRole('button', { name: COPY.refresh })
    expect(
      label.compareDocumentPosition(refresh) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
  })

  it('announces every completed refresh, clearing the region on each click', async () => {
    const pending: ((value: ReturnType<typeof page>) => void)[] = []
    let calls = 0
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () => {
          calls += 1
          return calls === 1
            ? Promise.resolve(page([record]))
            : new Promise<ReturnType<typeof page>>((resolve) => {
                pending.push(resolve)
              })
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')

    const header = screen.getByRole('banner')
    const refresh = within(header).getByRole('button', { name: COPY.refresh })
    const status = within(header).getByRole('status')
    const user = userEvent.setup()

    await user.click(refresh)
    expect(status.textContent).toBe('')
    await act(async () => {
      pending.shift()!(page([record]))
      await Promise.resolve()
    })
    await waitFor(() => expect(status.textContent).toBe(COPY.refreshed))

    await user.click(refresh)
    expect(status.textContent).toBe('')
    await act(async () => {
      pending.shift()!(page([record]))
      await Promise.resolve()
    })
    await waitFor(() => expect(status.textContent).toBe(COPY.refreshed))
  })

  it('does not announce a refresh whose read fails', async () => {
    let calls = 0
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () => {
          calls += 1
          return calls === 1
            ? Promise.resolve(page([record]))
            : Promise.reject(new Error('boom'))
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')

    const header = screen.getByRole('banner')
    const user = userEvent.setup()
    await user.click(within(header).getByRole('button', { name: COPY.refresh }))
    await waitFor(() =>
      expect(
        within(header).getByRole('button', { name: COPY.refresh }),
      ).not.toHaveAttribute('aria-busy'),
    )
    expect(within(header).getByRole('status').textContent).toBe('')
  })

  it('has no axe violations', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    await expectNoAxeViolations()
  })

  describe('export', () => {
    let capture: ReturnType<typeof captureDownloads>

    beforeEach(() => {
      capture = captureDownloads()
    })

    afterEach(() => {
      capture.restore()
    })

    it('renders the export control above the table as a secondary action, outside the filter bar', async () => {
      const operations = createAdminOperations(
        makeAdminBackend({
          listRecords: () => Promise.resolve(page([record])),
        }),
      )
      renderWithProviders(<AuditPage />, { operations })
      const control = await screen.findByRole('button', {
        name: zhCN.audit.export.label,
      })
      const filters = screen.getByRole('group', {
        name: zhCN.audit.filters.label,
      })
      expect(filters.parentElement).not.toContainElement(control)
      const table = await screen.findByRole('table')
      expect(
        control.compareDocumentPosition(table) &
          Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy()
      expect(control.closest('[data-action-row]')).toBeNull()
    })

    it('states the export scope beside the control, whether or not an export is running', async () => {
      const user = userEvent.setup()
      let resolveExport!: (blob: Blob) => void
      const operations = createAdminOperations(
        makeAdminBackend({
          listRecords: () => Promise.resolve(page([record], 'next')),
          exportRecords: () =>
            new Promise<Blob>((resolve) => {
              resolveExport = resolve
            }),
        }),
      )
      renderWithProviders(<AuditPage />, { operations })
      await screen.findByRole('table')
      const control = screen.getByRole('button', {
        name: zhCN.audit.export.label,
      })
      const note = screen.getByText(zhCN.audit.export.note)
      expect(control.parentElement).toContainElement(note)
      expect(control).toHaveAccessibleDescription(zhCN.audit.export.note)
      expect(control).not.toHaveAttribute('aria-busy')

      await user.click(control)
      await waitForCondition(() => {
        expect(control).toHaveAttribute('aria-busy', 'true')
      })
      expect(screen.getByText(zhCN.audit.export.note)).toBeInTheDocument()

      await act(async () => {
        resolveExport(new Blob([]))
      })
      await waitForCondition(() => {
        expect(control).not.toHaveAttribute('aria-busy')
      })
      expect(screen.getByText(zhCN.audit.export.note)).toBeInTheDocument()
    })

    it('states the export scope from the English bundle in the English UI', async () => {
      const operations = createAdminOperations(makeAdminBackend())
      renderWithProviders(<AuditPage />, { operations, language: 'en-US' })
      const control = await screen.findByRole('button', {
        name: enUS.audit.export.label,
      })
      expect(screen.getByText(enUS.audit.export.note)).toBeInTheDocument()
      expect(control).toHaveAccessibleDescription(enUS.audit.export.note)
    })

    it('renders no export control when the bundle carries no export member', async () => {
      const operations = { ...createAdminOperations(makeAdminBackend()) }
      delete operations.exportAuditRecords
      renderWithProviders(<AuditPage />, { operations })
      expect(await screen.findByText(zhCN.audit.empty.title)).toBeInTheDocument()
      expect(
        screen.queryByRole('button', { name: zhCN.audit.export.label }),
      ).toBeNull()
    })

    it('gates the export on the applied filters, never on unapplied drafts', async () => {
      const user = userEvent.setup()
      const seen: AuditAdminRecordsExportParams[] = []
      const operations = createAdminOperations(
        makeAdminBackend({
          listRecords: () => Promise.resolve(page([record])),
          exportRecords: (params) => {
            seen.push(params ?? {})
            return Promise.resolve(new Blob([]))
          },
        }),
      )
      renderWithProviders(<AuditPage />, {
        operations,
        timeZone: 'Asia/Tokyo',
      })
      await screen.findByText('tenant.create')
      const control = screen.getByRole('button', {
        name: zhCN.audit.export.label,
      })
      const since = screen.getByLabelText(zhCN.audit.filters.since)
      const apply = screen.getByRole('button', {
        name: zhCN.audit.filters.apply,
      })

      fireEvent.change(since, { target: { value: '2026-10-15T09:30' } })
      await user.click(apply)
      expect(control).not.toHaveAttribute('aria-disabled', 'true')
      await user.click(control)
      await waitForCondition(() => expect(seen).toHaveLength(1))
      expect(seen[0]).toEqual({ since: '2026-10-15T00:30:00.000Z' })

      fireEvent.change(since, { target: { value: '2026-10-15T10:30' } })
      expect(control).toHaveAttribute('aria-disabled', 'true')
      expect(
        screen.getByText(zhCN.audit.export.applyFirst),
      ).toBeInTheDocument()
      expect(control).toHaveAccessibleDescription(
        `${zhCN.audit.export.note} ${zhCN.audit.export.applyFirst}`,
      )
      fireEvent.click(control)
      await act(async () => {
        await Promise.resolve()
      })
      expect(seen).toHaveLength(1)

      await user.click(apply)
      expect(control).not.toHaveAttribute('aria-disabled', 'true')
      await user.click(control)
      await waitForCondition(() => expect(seen).toHaveLength(2))
      expect(seen[1]).toEqual({ since: '2026-10-15T01:30:00.000Z' })
      expect(seen[1]).not.toHaveProperty('cursor')
      expect(seen[1]).not.toHaveProperty('limit')

      for (const [label, value] of [
        [zhCN.audit.filters.action, 'tenant.create'],
        [zhCN.audit.filters.outcome, 'failed'],
        [zhCN.audit.filters.actor, 'acc-1'],
      ] as const) {
        fireEvent.change(screen.getByLabelText(label), {
          target: { value },
        })
        expect(control).toHaveAttribute('aria-disabled', 'true')
        expect(
          screen.getByText(zhCN.audit.export.applyFirst),
        ).toBeInTheDocument()
        await user.click(apply)
        expect(control).not.toHaveAttribute('aria-disabled', 'true')
      }
    })

    it('does not export while the since field holds a reading with no instant', async () => {
      const user = userEvent.setup()
      const seen: AuditAdminRecordsExportParams[] = []
      const operations = createAdminOperations(
        makeAdminBackend({
          listRecords: () => Promise.resolve(page([record])),
          exportRecords: (params) => {
            seen.push(params ?? {})
            return Promise.resolve(new Blob([]))
          },
        }),
      )
      const { queryClient } = renderWithProviders(<AuditPage />, {
        operations,
        timeZone: 'America/New_York',
      })
      await screen.findByText('tenant.create')

      fireEvent.change(screen.getByLabelText(zhCN.audit.filters.since), {
        target: { value: '2026-03-08T02:30' },
      })
      await user.click(
        screen.getByRole('button', { name: zhCN.audit.filters.apply }),
      )
      expect(
        await screen.findByText(zhCN.audit.filters.timeUnavailable),
      ).toBeInTheDocument()

      const control = screen.getByRole('button', {
        name: zhCN.audit.export.label,
      })
      expect(control).toHaveAttribute('aria-disabled', 'true')
      expect(
        screen.getByText(zhCN.audit.export.applyFirst),
      ).toBeInTheDocument()
      fireEvent.click(control)
      await waitFor(() => expect(queryClient.isFetching()).toBe(0))
      expect(seen).toHaveLength(0)
    })

    it('clears a previous export failure when a later apply is refused', async () => {
      const user = userEvent.setup()
      const operations = createAdminOperations(
        makeAdminBackend({
          listRecords: () => Promise.resolve(page([record])),
          exportRecords: () =>
            Promise.reject({ status: 403, code: 'client.http.403' }),
        }),
      )
      renderWithProviders(<AuditPage />, {
        operations,
        timeZone: 'America/New_York',
      })
      await screen.findByText('tenant.create')

      await user.click(
        screen.getByRole('button', { name: zhCN.audit.export.label }),
      )
      expect(
        await screen.findByText(zhCN.errors.client.httpForbidden),
      ).toBeInTheDocument()

      fireEvent.change(screen.getByLabelText(zhCN.audit.filters.since), {
        target: { value: '2026-03-08T02:30' },
      })
      await user.click(
        screen.getByRole('button', { name: zhCN.audit.filters.apply }),
      )
      expect(
        await screen.findByText(zhCN.audit.filters.timeUnavailable),
      ).toBeInTheDocument()
      expect(
        screen.queryByText(zhCN.errors.client.httpForbidden),
      ).toBeNull()
    })

    it('clears a previous export failure on reset', async () => {
      const user = userEvent.setup()
      const operations = createAdminOperations(
        makeAdminBackend({
          listRecords: () => Promise.resolve(page([record])),
          exportRecords: () =>
            Promise.reject({ status: 403, code: 'client.http.403' }),
        }),
      )
      renderWithProviders(<AuditPage />, {
        operations,
        timeZone: 'America/New_York',
      })
      await screen.findByText('tenant.create')

      await user.click(
        screen.getByRole('button', { name: zhCN.audit.export.label }),
      )
      expect(
        await screen.findByText(zhCN.errors.client.httpForbidden),
      ).toBeInTheDocument()

      await user.click(
        screen.getByRole('button', { name: zhCN.audit.filters.reset }),
      )
      await waitForCondition(() => {
        expect(
          screen.queryByText(zhCN.errors.client.httpForbidden),
        ).toBeNull()
      })
    })

    it('saves the streamed export under its UTC instant', async () => {
      const user = userEvent.setup()
      const content = '{"id":"42"}\n'
      const operations = createAdminOperations(
        makeAdminBackend({
          listRecords: () => Promise.resolve(page([record])),
          exportRecords: () =>
            Promise.resolve(
              new Blob([content], { type: 'application/x-ndjson' }),
            ),
        }),
      )
      renderWithProviders(<AuditPage />, { operations })
      await screen.findByText('tenant.create')

      await user.click(
        screen.getByRole('button', { name: zhCN.audit.export.label }),
      )
      await waitForCondition(() => expect(capture.downloads()).toHaveLength(1))

      const download = capture.downloads()[0]!
      const match = /^audit-records-(\d{4})(\d{2})(\d{2})T(\d{2})(\d{2})(\d{2})Z\.ndjson$/.exec(
        download.fileName,
      )
      expect(match).not.toBeNull()
      const [, year, month, day, hour, minute, second] = match!
      const instant = Date.UTC(
        Number(year),
        Number(month) - 1,
        Number(day),
        Number(hour),
        Number(minute),
        Number(second),
      )
      expect(Math.abs(instant - Date.now())).toBeLessThan(5 * 60 * 1000)
      expect(await capture.blobs()[0]!.text()).toBe(content)
      expect(screen.queryByRole('alert')).toBeNull()
    })

    it('marks the control busy and starts no second export while one is in flight', async () => {
      const user = userEvent.setup()
      let resolveExport!: (blob: Blob) => void
      let calls = 0
      const operations = createAdminOperations(
        makeAdminBackend({
          listRecords: () => Promise.resolve(page([record])),
          exportRecords: () => {
            calls += 1
            return new Promise<Blob>((resolve) => {
              resolveExport = resolve
            })
          },
        }),
      )
      const { queryClient } = renderWithProviders(<AuditPage />, { operations })
      await screen.findByText('tenant.create')
      const control = screen.getByRole('button', {
        name: zhCN.audit.export.label,
      })

      await user.click(control)
      await waitForCondition(() => expect(calls).toBe(1))
      expect(control).toHaveAttribute('aria-busy', 'true')

      fireEvent.click(control)
      await waitFor(() => expect(queryClient.isFetching()).toBe(0))
      expect(calls).toBe(1)

      await act(async () => {
        resolveExport(new Blob([]))
      })
      await waitForCondition(() => {
        expect(control).not.toHaveAttribute('aria-busy')
      })
      expect(control).not.toHaveAttribute('aria-disabled', 'true')
    })

    it('keeps the export control focusable while an export runs and after it settles', async () => {
      const user = userEvent.setup()
      let resolveExport!: (blob: Blob) => void
      const operations = createAdminOperations(
        makeAdminBackend({
          listRecords: () => Promise.resolve(page([record])),
          exportRecords: () =>
            new Promise<Blob>((resolve) => {
              resolveExport = resolve
            }),
        }),
      )
      renderWithProviders(<AuditPage />, { operations })
      await screen.findByText('tenant.create')
      const control = screen.getByRole('button', {
        name: zhCN.audit.export.label,
      })
      control.focus()
      await user.keyboard('{Enter}')
      await waitForCondition(() => {
        expect(control).toHaveAttribute('aria-busy', 'true')
      })
      expect(control).toHaveAttribute('aria-disabled', 'true')
      expect(control).toHaveFocus()

      await act(async () => {
        resolveExport(new Blob([]))
      })
      await waitForCondition(() => {
        expect(control).not.toHaveAttribute('aria-busy')
      })
      expect(control).not.toHaveAttribute('aria-disabled', 'true')
      expect(control).toHaveFocus()
    })

    it('keeps the export control focusable while the drafts are unapplied and refuses activation', async () => {
      const user = userEvent.setup()
      const seen: AuditAdminRecordsExportParams[] = []
      const operations = createAdminOperations(
        makeAdminBackend({
          listRecords: () => Promise.resolve(page([record])),
          exportRecords: (params) => {
            seen.push(params ?? {})
            return Promise.resolve(new Blob([]))
          },
        }),
      )
      renderWithProviders(<AuditPage />, { operations })
      await screen.findByText('tenant.create')
      const control = screen.getByRole('button', {
        name: zhCN.audit.export.label,
      })
      fireEvent.change(screen.getByLabelText(zhCN.audit.filters.since), {
        target: { value: '2026-10-15T09:30' },
      })

      expect(control).toHaveAttribute('aria-disabled', 'true')
      expect(control).toHaveAccessibleDescription(
        `${zhCN.audit.export.note} ${zhCN.audit.export.applyFirst}`,
      )
      control.focus()
      expect(control).toHaveFocus()

      await user.click(control)
      await user.keyboard('{Enter}')
      await user.keyboard(' ')
      await act(async () => {
        await Promise.resolve()
      })
      expect(seen).toHaveLength(0)
      expect(control).toHaveFocus()
    })

    it.each([
      { status: 403, text: zhCN.errors.client.httpForbidden },
      {
        status: 503,
        text: zhCN.errors.client.http.replace('{{status}}', '503'),
      },
    ])(
      'reports a $status refusal in the toolbar and restores the control',
      async ({ status, text }) => {
        const user = userEvent.setup()
        const operations = createAdminOperations(
          makeAdminBackend({
            listRecords: () => Promise.resolve(page([record])),
            exportRecords: () =>
              Promise.reject({ status, code: `client.http.${status}` }),
          }),
        )
        renderWithProviders(<AuditPage />, { operations })
        await screen.findByText('tenant.create')
        const control = screen.getByRole('button', {
          name: zhCN.audit.export.label,
        })

        await user.click(control)
        expect(await screen.findByText(text)).toBeInTheDocument()
        expect(control).not.toHaveAttribute('aria-disabled', 'true')
        expect(control).not.toHaveAttribute('aria-busy')
        expect(screen.queryByText(zhCN.audit.error.title)).toBeNull()
      },
    )
  })
})

describe('AuditPage audit actor marker', () => {
  it('marks by actor_kind even when the account read is refused', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () =>
          Promise.resolve(
            page([
              {
                ...record,
                actor: 'acc-service',
                actor_kind: 'service',
                object: 'tenant/acme',
              },
            ]),
          ),
        getAccount: () =>
          Promise.reject({ status: 403, code: 'authn.forbidden' }),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    expect(
      await screen.findByText(zhCN.serviceAccounts.marker),
    ).toBeInTheDocument()
    expect(await screen.findByTitle(zhCN.common.accountUnresolved)).toBeInTheDocument()
  })

  it('does not mark a user or empty actor_kind even when the account is a service account', async () => {
    for (const actorKind of ['user', '']) {
      const operations = createAdminOperations(
        makeAdminBackend({
          listRecords: () =>
            Promise.resolve(
              page([
                {
                  ...record,
                  actor: 'acc-service',
                  actor_kind: actorKind,
                  object: 'tenant/acme',
                },
              ]),
            ),
          getAccount: () =>
            Promise.resolve(
              accountFixture({
                id: 'acc-service',
                kind: 'service',
                tenant: 'system',
                display_name: 'Build agent',
              }),
            ),
        }),
      )
      const rendered = renderWithProviders(<AuditPage />, { operations })
      expect(await screen.findByText('Build agent')).toBeInTheDocument()
      expect(screen.queryByText(zhCN.serviceAccounts.marker)).toBeNull()
      rendered.unmount()
    }
  })
})


describe('AuditPage service-account object marker', () => {
  it('marks a service account object inline and logs no DOM nesting error', async () => {
    const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {})
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () =>
          Promise.resolve(
            page([
              {
                ...record,
                actor: 'acc-1',
                actor_kind: '',
                object: 'account:acc-service',
              },
            ]),
          ),
        getAccount: (query) =>
          Promise.resolve(
            query.id === 'acc-service'
              ? accountFixture({
                  id: 'acc-service',
                  kind: 'service',
                  tenant: 'system',
                  display_name: 'Build agent',
                })
              : accountFixture({ id: 'acc-1', display_name: 'Operator' }),
          ),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    expect(await screen.findByText('Build agent')).toBeInTheDocument()
    expect(
      await screen.findByText(zhCN.serviceAccounts.marker),
    ).toBeInTheDocument()
    expect(errorSpy).not.toHaveBeenCalled()
    errorSpy.mockRestore()
  })
})

describe('AuditPage address', () => {
  it('writes the applied filters into the address and clears them on reset', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    renderWithProviders(<AuditPage />, { operations, timeZone: 'Asia/Tokyo' })
    await screen.findByText('tenant.create')
    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.since), {
      target: { value: '2026-10-15T09:30' },
    })
    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.until), {
      target: { value: '2026-10-15T10:00' },
    })
    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.action), {
      target: { value: 'tenant.create settings.set' },
    })
    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.outcome), {
      target: { value: 'failed' },
    })
    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.actor), {
      target: { value: 'acc-1' },
    })
    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.apply }))
    await waitForCondition(() => {
      const query = new URLSearchParams(window.location.search)
      expect(query.get('since')).toBe('2026-10-15T00:30:00.000Z')
      expect(query.get('until')).toBe('2026-10-15T01:00:00.000Z')
      expect(query.get('action')).toBe('tenant.create,settings.set')
      expect(query.get('outcome')).toBe('failed')
      expect(query.get('actor')).toBe('acc-1')
      expect(query.has('cursor')).toBe(false)
    })

    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.reset }))
    await waitForCondition(() => {
      expect(window.location.search).toBe('')
    })
  })

  it('keeps the other query parameters and the hash when it writes the address', async () => {
    const user = userEvent.setup()
    window.history.replaceState(null, '', '/admin/audit?tab=x#top')
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.outcome), {
      target: { value: 'failed' },
    })
    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.apply }))
    await waitForCondition(() => {
      expect(window.location.pathname).toBe('/admin/audit')
      expect(window.location.hash).toBe('#top')
      const query = new URLSearchParams(window.location.search)
      expect(query.get('tab')).toBe('x')
      expect(query.get('outcome')).toBe('failed')
    })
  })

  it('writes one cursor per page and drops them when the filters change', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) =>
          Promise.resolve(
            params?.cursor === 'c1'
              ? page([{ ...record, id: '43', action: 'tenant.disable' }], 'c2')
              : page([record], 'c1'),
          ),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    await screen.findByText('tenant.disable')
    await waitForCondition(() => {
      expect(new URLSearchParams(window.location.search).getAll('cursor')).toEqual(['c1'])
    })
    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    await waitForCondition(() => {
      expect(new URLSearchParams(window.location.search).getAll('cursor')).toEqual(['c1', 'c2'])
    })
    await user.click(screen.getByRole('button', { name: PREVIOUS_PAGE_LABEL }))
    await waitForCondition(() => {
      expect(new URLSearchParams(window.location.search).getAll('cursor')).toEqual(['c1'])
    })
    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.reset }))
    await waitForCondition(() => {
      expect(window.location.search).toBe('')
    })
  })

  it('restores the filters, the page and the inputs from the address on mount', async () => {
    window.history.replaceState(
      null,
      '',
      '/admin/audit?since=2026-10-15T00:30:00.000Z&until=2026-10-15T01:00:00.000Z&action=tenant.create&outcome=failed&actor=acc-1&cursor=c1',
    )
    const seen: Array<Record<string, unknown>> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) => {
          seen.push({ ...params })
          return Promise.resolve(page([record]))
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations, timeZone: 'Asia/Tokyo' })
    await screen.findByRole('table')
    expect(screen.getByLabelText(zhCN.audit.filters.since)).toHaveValue('2026-10-15T09:30')
    expect(screen.getByLabelText(zhCN.audit.filters.until)).toHaveValue('2026-10-15T10:00')
    expect(screen.getByLabelText(zhCN.audit.filters.action)).toHaveValue('')
    expect(screen.getByLabelText(zhCN.audit.filters.outcome)).toHaveValue('')
    expect(chipsIn(zhCN.audit.filters.action)).toEqual(['tenant.create'])
    expect(chipsIn(zhCN.audit.filters.outcome)).toEqual(['failed'])
    expect(screen.getByLabelText(zhCN.audit.filters.actor)).toHaveValue('acc-1')
    expect(seen[0]).toMatchObject({
      since: '2026-10-15T00:30:00.000Z',
      until: '2026-10-15T01:01:00.000Z',
      action: ['tenant.create'],
      outcome: ['failed'],
      actor: ['acc-1'],
      cursor: 'c1',
    })
    expect(seen.at(-1)).toMatchObject({
      since: '2026-10-15T00:30:00.000Z',
      until: '2026-10-15T01:01:00.000Z',
      action: ['tenant.create'],
      outcome: ['failed', 'failure'],
      actor: ['acc-1'],
      cursor: 'c1',
    })
    expect(
      screen.getByRole('button', { name: PREVIOUS_PAGE_LABEL }),
    ).not.toHaveAttribute('aria-disabled', 'true')
    expect(
      screen.getByRole('button', { name: zhCN.audit.export.label }),
    ).not.toHaveAttribute('aria-disabled', 'true')
  })

  it('ignores a time in the address it cannot read', async () => {
    window.history.replaceState(null, '', '/?since=yesterday&until=&outcome=failed')
    const seen: Array<Record<string, unknown>> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) => {
          seen.push({ ...params })
          return Promise.resolve(page([record]))
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    expect(screen.getByLabelText(zhCN.audit.filters.since)).toHaveValue('')
    expect(seen[0]).not.toHaveProperty('since')
    expect(seen[0]).not.toHaveProperty('until')
    expect(seen[0]).toMatchObject({ outcome: ['failed'] })
    await waitForCondition(() => {
      expect(new URLSearchParams(window.location.search).has('since')).toBe(false)
    })
  })

  it('mounts with the last representable until in the address and sends no until', async () => {
    window.history.replaceState(
      null,
      '',
      `/?${new URLSearchParams({ until: '+275760-09-13T00:00:00Z' }).toString()}`,
    )
    const seen: Array<Record<string, unknown>> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) => {
          seen.push({ ...params })
          return Promise.resolve(page([record]))
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    expect(await screen.findByText('tenant.create')).toBeInTheDocument()
    expect(seen.length).toBeGreaterThan(0)
    for (const params of seen) {
      expect(params).not.toHaveProperty('until')
    }
  })

  it('treats the last representable until in the address as an applied filter on an empty first page', async () => {
    window.history.replaceState(
      null,
      '',
      `/?${new URLSearchParams({ until: '+275760-09-13T00:00:00Z' }).toString()}`,
    )
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () => Promise.resolve(page([])),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    expect(
      await screen.findByText(zhCN.audit.emptyFiltered.title),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: zhCN.audit.emptyFiltered.clear }),
    ).toBeInTheDocument()
    expect(screen.queryByText(zhCN.audit.empty.title)).toBeNull()
  })

  it('hands replaceState the history state it found', async () => {
    const user = userEvent.setup()
    window.history.replaceState({ idx: 3 }, '', '/')
    const spy = vi.spyOn(window.history, 'replaceState')
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.outcome), {
      target: { value: 'failed' },
    })
    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.apply }))
    await waitForCondition(() => {
      expect(window.location.search).toContain('outcome=failed')
    })
    expect(spy.mock.calls.length).toBeGreaterThan(0)
    for (const call of spy.mock.calls) {
      expect(call[0]).toEqual({ idx: 3 })
    }
    expect(window.history.state).toEqual({ idx: 3 })
    spy.mockRestore()
  })

  it('adds no history entry when it writes the address', async () => {
    const user = userEvent.setup()
    const before = window.history.length
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.outcome), {
      target: { value: 'failed' },
    })
    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.apply }))
    await waitForCondition(() => {
      expect(window.location.search).toContain('outcome=failed')
    })
    expect(window.history.length).toBe(before)
  })

  it('carries the applied query string on each row link', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    renderWithProviders(<AuditPage basePath="/admin/audit" />, { operations })
    const link = await screen.findByRole('link', { name: 'tenant.create' })
    expect(link).toHaveAttribute('href', '/admin/audit/42')
    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.outcome), {
      target: { value: 'failed' },
    })
    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.apply }))
    await waitForCondition(() => {
      expect(
        screen.getByRole('link', { name: 'tenant.create' }),
      ).toHaveAttribute('href', '/admin/audit/42?outcome=failed')
    })
  })

  it('sends and exports an until one minute after the minute that was filled in', async () => {
    const user = userEvent.setup()
    const exports: AuditAdminRecordsExportParams[] = []
    const seen: Array<string | undefined> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) => {
          seen.push(params?.until)
          return Promise.resolve(page([record]))
        },
        exportRecords: (params) => {
          exports.push(params ?? {})
          return Promise.resolve(new Blob([]))
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations, timeZone: 'UTC' })
    await screen.findByText('tenant.create')
    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.until), {
      target: { value: '2026-10-15T11:59' },
    })
    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.apply }))
    await waitForCondition(() => {
      expect(seen.at(-1)).toBe('2026-10-15T12:00:00.000Z')
    })
    expect(screen.getByLabelText(zhCN.audit.filters.until)).toHaveValue('2026-10-15T11:59')
    await user.click(screen.getByRole('button', { name: zhCN.audit.export.label }))
    await waitForCondition(() => expect(exports).toHaveLength(1))
    expect(exports[0]?.until).toBe('2026-10-15T12:00:00.000Z')
  })
})

describe('AuditPage filter bar, pager, empty states and export feedback', () => {
  let capture: ReturnType<typeof captureDownloads>

  beforeEach(() => {
    capture = captureDownloads()
  })

  afterEach(() => {
    capture.restore()
  })

  it('puts reset and apply in one action group after the five fields, apply last', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(<AuditPage />, { operations })
    const reset = await screen.findByRole('button', {
      name: zhCN.audit.filters.reset,
    })
    const apply = screen.getByRole('button', { name: zhCN.audit.filters.apply })
    const group = reset.closest('[data-action-row]')
    expect(group).not.toBeNull()
    expect(group).toContainElement(apply)
    expect(Array.from(group!.querySelectorAll('button'))).toEqual([reset, apply])
    const fields = screen.getByRole('group', { name: zhCN.audit.filters.label })
    expect(fields).not.toContainElement(reset)
    expect(
      fields.compareDocumentPosition(group!) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
  })

  it('says there are no records yet when nothing is filtered, with no clear action and no pager', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(<AuditPage />, { operations })
    expect(await screen.findByText('还没有审计记录')).toBeInTheDocument()
    expect(
      screen.getByText('登录、设置写入等动作发生后会记在这里。'),
    ).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '清除筛选' })).toBeNull()
    expect(screen.queryByRole('button', { name: NEXT_PAGE_LABEL })).toBeNull()
    expect(
      screen.queryByRole('button', { name: PREVIOUS_PAGE_LABEL }),
    ).toBeNull()
  })

  it('says no record matches when filtered, offers Clear filters and renders no pager', async () => {
    const user = userEvent.setup()
    const requests: Array<readonly string[] | undefined> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) => {
          requests.push(params?.outcome)
          return Promise.resolve(
            params?.outcome === undefined ? page([record]) : page([]),
          )
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    await user.type(screen.getByLabelText(zhCN.audit.filters.outcome), 'failed')
    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.apply }))

    expect(await screen.findByText('没有符合筛选条件的记录')).toBeInTheDocument()
    expect(
      screen.getByText('放宽时间范围或修改筛选条件，或者清除筛选查看全部记录。'),
    ).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: NEXT_PAGE_LABEL })).toBeNull()
    expect(screen.queryByText('还没有审计记录')).toBeNull()
    expect(screen.getByRole('button', { name: '清除筛选' })).toBeInTheDocument()
    expect(screen.getByText('没有可导出的记录。')).toBeInTheDocument()
    await expectNoAxeViolations()

    await user.click(screen.getByRole('button', { name: '清除筛选' }))
    expect(await screen.findByText('tenant.create')).toBeInTheDocument()
    expect(requests.at(-1)).toBeUndefined()
    expect(screen.getByLabelText(zhCN.audit.filters.outcome)).toHaveValue('')
    expect(window.location.search).toBe('')
  })

  it('writes the English empty states and the clear action', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () => Promise.resolve(page([])),
      }),
    )
    renderWithProviders(<AuditPage />, { operations, language: 'en-US' })
    expect(await screen.findByText('No audit records yet')).toBeInTheDocument()
    expect(
      screen.getByText(
        'Sign-ins, settings writes and other actions are recorded here as they happen.',
      ),
    ).toBeInTheDocument()
    await user.type(screen.getByLabelText(enUS.audit.filters.actor), 'acc-1')
    await user.click(screen.getByRole('button', { name: enUS.audit.filters.apply }))
    expect(
      await screen.findByText('No records match the filters'),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        'Widen the time range or change the filters, or clear them to see every record.',
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Clear filters' }),
    ).toBeInTheDocument()
  })

  it('makes the export unavailable on an empty first page and always shows why', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(<AuditPage />, { operations })
    const control = await screen.findByRole('button', {
      name: zhCN.audit.export.label,
    })
    await screen.findByText('还没有审计记录')
    expect(control).toHaveAttribute('aria-disabled', 'true')
    expect(screen.getByText('没有可导出的记录。')).toBeInTheDocument()
    expect(control).toHaveAccessibleDescription(
      `${zhCN.audit.export.note} 没有可导出的记录。`,
    )
    control.focus()
    expect(control).toHaveFocus()
  })

  it('says the same in English', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(<AuditPage />, { operations, language: 'en-US' })
    await screen.findByText('No audit records yet')
    expect(screen.getByText('There are no records to export.')).toBeInTheDocument()
  })

  it('does not treat a pending or failed read as empty for the export', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () => Promise.reject({ status: 503, code: 'client.http.503' }),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText(zhCN.audit.error.title)
    expect(screen.queryByText('没有可导出的记录。')).toBeNull()
    expect(
      screen.getByRole('button', { name: zhCN.audit.export.label }),
    ).not.toHaveAttribute('aria-disabled', 'true')
  })

  it('writes the file name and the record count beside the export control, and clears it on the next apply', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () => Promise.resolve(page([record])),
        exportRecords: () =>
          Promise.resolve(new Blob(['{"id":"1"}\n\n{"id":"2"}\n{"id":"3"}\n'])),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    await user.click(screen.getByRole('button', { name: zhCN.audit.export.label }))
    await waitForCondition(() => expect(capture.downloads()).toHaveLength(1))
    const fileName = capture.downloads()[0]!.fileName
    const result = await screen.findByText(
      `已导出3条记录，文件名 ${fileName}`,
    )
    expect(result.closest('[role="status"]')).not.toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()

    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.apply }))
    await waitForCondition(() => {
      expect(screen.queryByText(/已导出/)).toBeNull()
    })
  })

  it('has no axe violations after an export, with the result, the time range and a failed record on screen', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () =>
          Promise.resolve(
            page([record, { ...record, id: '43', outcome: 'failed' }]),
          ),
        exportRecords: () =>
          Promise.resolve(new Blob(['{"id":"42"}\n{"id":"43"}\n'])),
      }),
    )
    renderWithProviders(<AuditPage />, { operations, timeZone: 'UTC' })
    await screen.findAllByText('tenant.create')
    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.since), {
      target: { value: '2026-10-15T09:30' },
    })
    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.apply }))
    expect(await screen.findByText(/^时间范围：/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: zhCN.audit.export.label }))
    await waitForCondition(() => expect(capture.downloads()).toHaveLength(1))
    expect(
      await screen.findByText(
        `已导出2条记录，文件名 ${capture.downloads()[0]!.fileName}`,
      ),
    ).toBeInTheDocument()
    expect(screen.getAllByText('failed').length).toBeGreaterThan(0)
    await expectNoAxeViolations()
  })

  it('counts the export from the blob stream without reading the whole file as text', async () => {
    const user = userEvent.setup()
    const blob = new Blob(['{"id":"1"}\n{"id":"2"}\n'])
    blob.text = () => Promise.reject(new Error('the export is read as text'))
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () => Promise.resolve(page([record])),
        exportRecords: () => Promise.resolve(blob),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    await user.click(screen.getByRole('button', { name: zhCN.audit.export.label }))
    await waitForCondition(() => expect(capture.downloads()).toHaveLength(1))
    expect(
      await screen.findByText(
        `已导出2条记录，文件名 ${capture.downloads()[0]!.fileName}`,
      ),
    ).toBeInTheDocument()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('clears the export result on reset and on the next export attempt', async () => {
    const user = userEvent.setup()
    let call = 0
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () => Promise.resolve(page([record])),
        exportRecords: () => {
          call += 1
          return call <= 2
            ? Promise.resolve(new Blob(['{"id":"1"}\n']))
            : Promise.reject({ status: 503, code: 'client.http.503' })
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    const control = screen.getByRole('button', { name: zhCN.audit.export.label })
    await user.click(control)
    expect(await screen.findByText(/已导出1条记录/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.reset }))
    await waitForCondition(() => {
      expect(screen.queryByText(/已导出/)).toBeNull()
    })

    await user.click(control)
    expect(await screen.findByText(/已导出1条记录/)).toBeInTheDocument()
    await user.click(control)
    await waitForCondition(() => {
      expect(screen.queryByText(/已导出/)).toBeNull()
    })
  })

  it('writes the English export result in the singular and the plural', async () => {
    const user = userEvent.setup()
    let content = '{"id":"1"}\n'
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () => Promise.resolve(page([record])),
        exportRecords: () => Promise.resolve(new Blob([content])),
      }),
    )
    renderWithProviders(<AuditPage />, { operations, language: 'en-US' })
    await screen.findByText('tenant.create')
    const control = screen.getByRole('button', { name: enUS.audit.export.label })
    await user.click(control)
    await waitForCondition(() => expect(capture.downloads()).toHaveLength(1))
    expect(
      await screen.findByText(
        `Exported 1 record to ${capture.downloads()[0]!.fileName}`,
      ),
    ).toBeInTheDocument()

    content = '{"id":"1"}\n{"id":"2"}\n'
    await user.click(control)
    await waitForCondition(() => expect(capture.downloads()).toHaveLength(2))
    expect(
      await screen.findByText(
        `Exported 2 records to ${capture.downloads()[1]!.fileName}`,
      ),
    ).toBeInTheDocument()
  })

  it('writes the applied time range in the interface language under the filter bar', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    renderWithProviders(<AuditPage />, { operations, timeZone: 'UTC' })
    await screen.findByText('tenant.create')
    expect(screen.queryByText(/时间范围/)).toBeNull()

    const since = '2026-10-15T09:30:00.000Z'
    const until = '2026-10-15T11:44:00.000Z'
    const shown = (instant: string) =>
      formatInstant(instant, 'zh-CN', { timeZone: 'UTC', style: 'medium' })

    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.since), {
      target: { value: '2026-10-15T09:30' },
    })
    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.apply }))
    expect(
      await screen.findByText(`时间范围：从${shown(since)}起`),
    ).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.until), {
      target: { value: '2026-10-15T11:44' },
    })
    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.apply }))
    expect(
      await screen.findByText(
        `时间范围：从${shown(since)}到${shown(until)}（含最后这一分钟）`,
      ),
    ).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText(zhCN.audit.filters.since), {
      target: { value: '' },
    })
    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.apply }))
    expect(
      await screen.findByText(`时间范围：到${shown(until)}为止（含这一分钟）`),
    ).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: zhCN.audit.filters.reset }))
    await waitForCondition(() => {
      expect(screen.queryByText(/时间范围/)).toBeNull()
    })
  })

  it('writes the English time range wording', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({ listRecords: () => Promise.resolve(page([record])) }),
    )
    renderWithProviders(<AuditPage />, {
      operations,
      timeZone: 'UTC',
      language: 'en-US',
    })
    await screen.findByText('tenant.create')
    const shown = (instant: string) =>
      formatInstant(instant, 'en-US', { timeZone: 'UTC', style: 'medium' })
    fireEvent.change(screen.getByLabelText(enUS.audit.filters.until), {
      target: { value: '2026-10-15T11:44' },
    })
    await user.click(screen.getByRole('button', { name: enUS.audit.filters.apply }))
    expect(
      await screen.findByText(
        `Time range: up to and including ${shown('2026-10-15T11:44:00.000Z')}`,
      ),
    ).toBeInTheDocument()
  })

  it('footers the list with the shared pager writing the range of the rows the page holds, without a total', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) =>
          Promise.resolve(
            params?.cursor === 'c1'
              ? page([{ ...record, id: '43', action: 'tenant.disable' }])
              : page([record], 'c1'),
          ),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    expect(
      screen.getByText(fill(UNKNOWN_TOTAL_LABEL, { from: '1', to: '1' })),
    ).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    expect(await screen.findByText('tenant.disable')).toBeInTheDocument()
    expect(
      screen.getByText(fill(UNKNOWN_TOTAL_LABEL, { from: '26', to: '26' })),
    ).toBeInTheDocument()
  })

  it('marks the activated direction busy and the other unavailable while a page read is in flight', async () => {
    const user = userEvent.setup()
    let release!: () => void
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) =>
          params?.cursor === 'c1'
            ? new Promise((resolve) => {
                release = () =>
                  resolve(
                    page([{ ...record, id: '43', action: 'tenant.disable' }]),
                  )
              })
            : Promise.resolve(page([record], 'c1')),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByText('tenant.create')
    const next = screen.getByRole('button', { name: NEXT_PAGE_LABEL })
    const previous = screen.getByRole('button', { name: PREVIOUS_PAGE_LABEL })
    await user.click(next)
    await waitForCondition(() => {
      expect(next).toHaveAttribute('aria-busy', 'true')
    })
    expect(previous).toHaveAttribute('aria-disabled', 'true')
    expect(next).toHaveFocus()
    await act(async () => {
      release()
    })
    expect(await screen.findByText('tenant.disable')).toBeInTheDocument()
    expect(previous).not.toHaveAttribute('aria-disabled', 'true')
  })
})

describe('AuditPage vocabulary', () => {
  it('lists action titles in the filter and sends the name with its aliases while the address records only the name', async () => {
    const user = userEvent.setup()
    const seen: Array<readonly string[] | undefined> = []
    const operations = createAdminOperations(
      vocabularyBackend({
        listRecords: (params) => {
          seen.push(params?.action)
          return Promise.resolve(page([dbRecord]))
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByRole('table')
    const actionLabel = zhCN.audit.filters.action

    await user.click(screen.getByLabelText(actionLabel))
    expect(
      await screen.findByRole('option', {
        name: '写入数据库：更新 db.update',
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('option', { name: '修改设置 settings.set' }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('option', { name: 'authn.login' }),
    ).toBeInTheDocument()

    await user.click(
      screen.getByRole('option', { name: '写入数据库：更新 db.update' }),
    )
    expect(chipsIn(actionLabel)).toEqual(['写入数据库：更新'])
    await user.click(
      screen.getByRole('button', { name: zhCN.audit.filters.apply }),
    )
    await waitForCondition(() => {
      expect(seen.at(-1)).toEqual(['db.update', 'update'])
    })
    expect(
      new URLSearchParams(window.location.search).get('action'),
    ).toBe('db.update')
    expect(chipsIn(actionLabel)).toEqual(['写入数据库：更新'])
  })

  it('labels both success spellings with the readable title and success tone and sends success with ok', async () => {
    const user = userEvent.setup()
    const seen: Array<readonly string[] | undefined> = []
    const okRow: AdminAuditRecord = {
      ...record,
      id: 'ok-1',
      action: 'tenant.create',
      outcome: 'ok',
    }
    const successRow: AdminAuditRecord = {
      ...record,
      id: 'success-1',
      action: 'tenant.delete',
      outcome: 'success',
    }
    const operations = createAdminOperations(
      vocabularyBackend({
        listRecords: (params) => {
          seen.push(params?.outcome)
          return Promise.resolve(page([okRow, successRow]))
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    const table = await screen.findByRole('table')
    for (const action of ['tenant.create', 'tenant.delete']) {
      const row = within(table).getByText(action).closest('tr')!
      const tag = within(row).getByText('成功').closest('.MuiChip-root')
      expect(tag?.className).toContain('MuiChip-colorSuccess')
    }
    const okRowElement = within(table).getByText('tenant.create').closest('tr')!
    expect(within(okRowElement).queryByText('ok')).toBeNull()
    expect(within(okRowElement).getByTitle('ok')).toHaveTextContent('成功')
    const successRowElement = within(table)
      .getByText('tenant.delete')
      .closest('tr')!
    expect(within(successRowElement).queryByText('success')).toBeNull()
    expect(within(successRowElement).getByTitle('success')).toHaveTextContent(
      '成功',
    )

    const outcomeLabel = zhCN.audit.filters.outcome
    await user.click(screen.getByLabelText(outcomeLabel))
    await user.click(
      await screen.findByRole('option', { name: '成功 success' }),
    )
    expect(chipsIn(outcomeLabel)).toEqual(['成功'])
    await user.click(
      screen.getByRole('button', { name: zhCN.audit.filters.apply }),
    )
    await waitForCondition(() => {
      expect(seen.at(-1)).toEqual(['success', 'ok'])
    })
    expect(
      new URLSearchParams(window.location.search).get('outcome'),
    ).toBe('success')
    const refreshed = await screen.findByRole('table')
    for (const action of ['tenant.create', 'tenant.delete']) {
      const row = within(refreshed).getByText(action).closest('tr')!
      expect(
        within(row).getByText('成功').closest('.MuiChip-root')?.className,
      ).toContain('MuiChip-colorSuccess')
    }
  })

  it('sends an unlisted action as typed and shows its raw value as a chip', async () => {
    const user = userEvent.setup()
    const seen: Array<readonly string[] | undefined> = []
    const operations = createAdminOperations(
      vocabularyBackend({
        listRecords: (params) => {
          seen.push(params?.action)
          return Promise.resolve(page([record]))
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByRole('table')
    const actionLabel = zhCN.audit.filters.action

    await user.type(screen.getByLabelText(actionLabel), 'http.get')
    await user.click(
      screen.getByRole('button', { name: zhCN.audit.filters.apply }),
    )
    await waitForCondition(() => {
      expect(seen.at(-1)).toEqual(['http.get'])
    })
    expect(chipsIn(actionLabel)).toEqual(['http.get'])
    expect(
      new URLSearchParams(window.location.search).get('action'),
    ).toBe('http.get')
  })

  it('turns typed text into the selected term when applied without Enter and marks the export as apply-first while typing', async () => {
    const user = userEvent.setup()
    const seen: Array<readonly string[] | undefined> = []
    const operations = createAdminOperations(
      vocabularyBackend({
        listRecords: (params) => {
          seen.push(params?.action)
          return Promise.resolve(page([record]))
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await screen.findByRole('table')
    const actionLabel = zhCN.audit.filters.action
    const exportControl = screen.getByRole('button', {
      name: zhCN.audit.export.label,
    })

    await user.type(screen.getByLabelText(actionLabel), 'update')
    expect(exportControl).toHaveAttribute('aria-disabled', 'true')
    expect(screen.getByText(zhCN.audit.export.applyFirst)).toBeInTheDocument()

    await user.click(
      screen.getByRole('button', { name: zhCN.audit.filters.apply }),
    )
    await waitForCondition(() => {
      expect(seen.at(-1)).toEqual(['db.update', 'update'])
    })
    expect(chipsIn(actionLabel)).toEqual(['写入数据库：更新'])
    expect(screen.getByLabelText(actionLabel)).toHaveValue('')
    expect(
      new URLSearchParams(window.location.search).get('action'),
    ).toBe('db.update')
    expect(exportControl).not.toHaveAttribute('aria-disabled', 'true')
    expect(screen.queryByText(zhCN.audit.export.applyFirst)).toBeNull()
  })

  it('reads names from the address and expands old spellings once the vocabulary answers', async () => {
    const user = userEvent.setup()
    window.history.replaceState(null, '', '/?action=update&outcome=success')
    let releaseVocabulary!: (value: AuditAdminVocabulary) => void
    let releaseRecords!: (value: ReturnType<typeof page>) => void
    let recordCalls = 0
    const reads: Array<Record<string, unknown>> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        getVocabulary: () =>
          new Promise<AuditAdminVocabulary>((resolve) => {
            releaseVocabulary = resolve
          }),
        listRecords: (params) => {
          reads.push({ ...params })
          recordCalls += 1
          return recordCalls === 1
            ? Promise.resolve(page([dbRecord]))
            : new Promise<ReturnType<typeof page>>((resolve) => {
                releaseRecords = resolve
              })
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await waitForCondition(() => expect(reads.length).toBeGreaterThan(0))
    expect(reads[0]).toMatchObject({
      action: ['update'],
      outcome: ['success'],
    })
    expect(
      screen.getByRole('status', { name: zhCN.audit.loading }),
    ).toBeInTheDocument()
    expect(screen.queryByRole('table')).toBeNull()

    await act(async () => {
      releaseVocabulary(VOCABULARY)
      await Promise.resolve()
    })
    await waitForCondition(() => expect(reads.length).toBeGreaterThan(1))
    expect(reads.at(-1)).toMatchObject({
      action: ['db.update', 'update'],
      outcome: ['success', 'ok'],
    })
    expect(
      screen.getByRole('status', { name: zhCN.audit.loading }),
    ).toBeInTheDocument()
    expect(screen.queryByRole('table')).toBeNull()

    await act(async () => {
      releaseRecords(page([dbRecord]))
      await Promise.resolve()
    })
    const table = await screen.findByRole('table')
    expect(chipsIn(zhCN.audit.filters.action)).toEqual(['写入数据库：更新'])
    expect(chipsIn(zhCN.audit.filters.outcome)).toEqual(['成功'])
    expect(within(table).getByText('写入数据库：更新')).toBeInTheDocument()
    expect(
      within(table).getByText('成功').closest('.MuiChip-root')?.className,
    ).toContain('MuiChip-colorSuccess')

    await user.click(
      screen.getByRole('button', { name: zhCN.audit.filters.apply }),
    )
    await waitForCondition(() => {
      const query = new URLSearchParams(window.location.search)
      expect(query.get('action')).toBe('db.update')
      expect(query.get('outcome')).toBe('success')
    })
  })

  it('sends the same expanded action and outcome to the list read and the export', async () => {
    const capture = captureDownloads()
    try {
      const user = userEvent.setup()
      const reads: Array<Record<string, unknown>> = []
      const exports: AuditAdminRecordsExportParams[] = []
      const operations = createAdminOperations(
        vocabularyBackend({
          listRecords: (params) => {
            reads.push({ ...params })
            return Promise.resolve(page([dbRecord]))
          },
          exportRecords: (params) => {
            exports.push(params ?? {})
            return Promise.resolve(new Blob([]))
          },
        }),
      )
      renderWithProviders(<AuditPage />, { operations })
      await screen.findByRole('table')
      const actionLabel = zhCN.audit.filters.action
      const outcomeLabel = zhCN.audit.filters.outcome

      await user.click(screen.getByLabelText(actionLabel))
      await user.click(
        await screen.findByRole('option', {
          name: '写入数据库：更新 db.update',
        }),
      )
      await user.click(screen.getByLabelText(outcomeLabel))
      await user.click(
        await screen.findByRole('option', { name: '成功 success' }),
      )
      await user.click(
        screen.getByRole('button', { name: zhCN.audit.filters.apply }),
      )
      await waitForCondition(() => {
        expect(reads.at(-1)).toMatchObject({
          action: ['db.update', 'update'],
          outcome: ['success', 'ok'],
        })
      })
      await user.click(
        screen.getByRole('button', { name: zhCN.audit.export.label }),
      )
      await waitForCondition(() => expect(exports).toHaveLength(1))
      expect(exports[0]?.action).toEqual(reads.at(-1)?.action)
      expect(exports[0]?.outcome).toEqual(reads.at(-1)?.outcome)
    } finally {
      capture.restore()
    }
  })

  it('keeps the table loading and the export busy while the vocabulary has no answer, and starts no export', async () => {
    let releaseVocabulary!: (value: AuditAdminVocabulary) => void
    let exportCalls = 0
    const reads: Array<Record<string, unknown>> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        getVocabulary: () =>
          new Promise<AuditAdminVocabulary>((resolve) => {
            releaseVocabulary = resolve
          }),
        listRecords: (params) => {
          reads.push({ ...params })
          return Promise.resolve(page([dbRecord]))
        },
        exportRecords: () => {
          exportCalls += 1
          return Promise.resolve(new Blob([]))
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    await waitForCondition(() => expect(reads.length).toBeGreaterThan(0))
    expect(
      screen.getByRole('status', { name: zhCN.audit.loading }),
    ).toBeInTheDocument()
    expect(screen.queryByRole('table')).toBeNull()
    const control = screen.getByRole('button', {
      name: zhCN.audit.export.label,
    })
    expect(control).toHaveAttribute('aria-busy', 'true')
    expect(control).toHaveAttribute('aria-disabled', 'true')
    fireEvent.click(control)
    expect(exportCalls).toBe(0)

    await act(async () => {
      releaseVocabulary(VOCABULARY)
      await Promise.resolve()
    })
    await screen.findByRole('table')
    await waitForCondition(() => {
      expect(control).not.toHaveAttribute('aria-busy')
    })
    expect(exportCalls).toBe(0)
  })

  it('shows the unavailable note and raw fallback, then reloads names when retried', async () => {
    const user = userEvent.setup()
    let vocabularyCalls = 0
    const operations = createAdminOperations(
      makeAdminBackend({
        getVocabulary: () => {
          vocabularyCalls += 1
          return vocabularyCalls === 1
            ? Promise.reject(new Error('boom'))
            : Promise.resolve(VOCABULARY)
        },
        listRecords: () => Promise.resolve(page([dbRecord])),
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    expect(
      await screen.findByText(zhCN.audit.vocabulary.unavailable),
    ).toBeInTheDocument()
    const retry = screen.getByRole('button', {
      name: zhCN.audit.vocabulary.retry,
    })
    const table = await screen.findByRole('table')
    expect(within(table).getByText('db.update')).toBeInTheDocument()
    expect(within(table).queryByText('写入数据库：更新')).toBeNull()
    expect(screen.queryByText('写入数据库：更新')).toBeNull()
    expect(
      within(table).getByText('ok').closest('.MuiChip-root')?.className,
    ).toContain('MuiChip-colorDefault')

    await user.click(retry)
    await waitForCondition(() => {
      expect(
        screen.queryByText(zhCN.audit.vocabulary.unavailable),
      ).toBeNull()
    })
    expect(
      screen.queryByRole('button', { name: zhCN.audit.vocabulary.retry }),
    ).toBeNull()
    const refreshed = screen.getByRole('table')
    expect(within(refreshed).getByText('写入数据库：更新')).toBeInTheDocument()
    expect(
      within(refreshed).getByText('成功').closest('.MuiChip-root')?.className,
    ).toContain('MuiChip-colorSuccess')
    expect(vocabularyCalls).toBe(2)
  })

  it('accepts typed raw values while the vocabulary read has failed', async () => {
    const user = userEvent.setup()
    const seen: Array<readonly string[] | undefined> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        getVocabulary: () => Promise.reject(new Error('boom')),
        listRecords: (params) => {
          seen.push(params?.action)
          return Promise.resolve(page([record]))
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    expect(
      await screen.findByText(zhCN.audit.vocabulary.unavailable),
    ).toBeInTheDocument()
    await screen.findByRole('table')
    const actionLabel = zhCN.audit.filters.action

    await user.click(screen.getByLabelText(actionLabel))
    expect(
      screen.queryByRole('option', { name: '修改设置 settings.set' }),
    ).toBeNull()
    await user.type(screen.getByLabelText(actionLabel), 'http.get')
    await user.click(
      screen.getByRole('button', { name: zhCN.audit.filters.apply }),
    )
    await waitForCondition(() => {
      expect(seen.at(-1)).toEqual(['http.get'])
    })
    expect(chipsIn(actionLabel)).toEqual(['http.get'])
    expect(
      new URLSearchParams(window.location.search).get('action'),
    ).toBe('http.get')
  })

  it('does not reread the vocabulary on page refresh', async () => {
    const user = userEvent.setup()
    let vocabularyCalls = 0
    let recordCalls = 0
    const operations = createAdminOperations(
      makeAdminBackend({
        getVocabulary: () => {
          vocabularyCalls += 1
          return Promise.resolve(VOCABULARY)
        },
        listRecords: () => {
          recordCalls += 1
          return Promise.resolve(page([dbRecord]))
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations })
    const table = await screen.findByRole('table')
    expect(within(table).getByText('写入数据库：更新')).toBeInTheDocument()
    const vocabularyBefore = vocabularyCalls
    const recordsBefore = recordCalls
    const header = screen.getByRole('banner')

    await user.click(
      within(header).getByRole('button', { name: COPY.refresh }),
    )
    await waitForCondition(() => {
      expect(recordCalls).toBeGreaterThan(recordsBefore)
    })
    await waitFor(() => {
      expect(
        within(header).getByRole('button', { name: COPY.refresh }),
      ).not.toHaveAttribute('aria-busy')
    })
    expect(vocabularyCalls).toBe(vocabularyBefore)
  })

  it('keeps the selection and the address when the interface language changes and shows the new titles', async () => {
    window.history.replaceState(null, '', '/?action=db.update&outcome=success')
    let language = 'zh-CN'
    const reads: Array<Record<string, unknown>> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        getVocabulary: () =>
          Promise.resolve(
            language === 'zh-CN' ? VOCABULARY : VOCABULARY_EN,
          ),
        listRecords: (params) => {
          reads.push({ ...params })
          return Promise.resolve(page([dbRecord]))
        },
      }),
    )
    const { i18n } = renderWithProviders(<AuditPage />, { operations })
    const table = await screen.findByRole('table')
    expect(within(table).getByText('写入数据库：更新')).toBeInTheDocument()
    expect(chipsIn(zhCN.audit.filters.action)).toEqual(['写入数据库：更新'])
    expect(chipsIn(zhCN.audit.filters.outcome)).toEqual(['成功'])

    language = 'en-US'
    await act(async () => {
      await i18n.changeLanguage('en-US')
    })
    await waitForCondition(() => {
      expect(chipsIn(enUS.audit.filters.action)).toEqual([
        'Update database: update',
      ])
    })
    expect(chipsIn(enUS.audit.filters.outcome)).toEqual(['Success'])
    const refreshed = screen.getByRole('table')
    expect(
      within(refreshed).getByText('Update database: update'),
    ).toBeInTheDocument()
    expect(within(refreshed).getByText('Success')).toBeInTheDocument()
    const query = new URLSearchParams(window.location.search)
    expect(query.get('action')).toBe('db.update')
    expect(query.get('outcome')).toBe('success')
    expect(reads.at(-1)).toMatchObject({
      action: ['db.update', 'update'],
      outcome: ['success', 'ok'],
    })
  })
})
