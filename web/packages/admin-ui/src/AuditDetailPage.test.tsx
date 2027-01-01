import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AuditDetailPage } from './AuditDetailPage.js'
import { renderWithProviders } from '../test-utils/render.js'
import { hasCoarsePointerTouchTarget } from '@speed/test-utils/emitted-css'
import {
  accountFixture,
  createAdminOperations,
  makeAdminBackend,
  recordFixture,
} from '../test-utils/operations.js'
import type { AdminAuditRecord } from './operations.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import { SPEED_MONO, VOCABULARY } from '../test-utils/audit.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }

beforeEach(() => {
  window.history.replaceState(null, '', '/')
})

describe('AuditDetailPage', () => {
  it('renders the outcome as a tag that marks a failure with an icon', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        getRecord: () => Promise.resolve(recordFixture({ outcome: 'failed' })),
      }),
    )
    renderWithProviders(<AuditDetailPage id="rec-1" />, { operations })
    const label = await screen.findByText('failed')
    const chip = label.closest('.MuiChip-root')
    expect(chip).not.toBeNull()
    expect(chip!.querySelector('svg')).not.toBeNull()
  })

  it('appends its own query string to the back link and the breadcrumb link', async () => {
    window.history.replaceState(null, '', '/admin/audit/rec-1?outcome=failed&cursor=c1')
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(
      <AuditDetailPage id="rec-1" parentHref="/admin/audit" />,
      { operations },
    )
    await screen.findByRole('heading', { level: 1, name: zhCN.auditDetail.title })
    const expected = '/admin/audit?outcome=failed&cursor=c1'
    expect(
      screen.getByRole('link', { name: zhCN.auditDetail.back }),
    ).toHaveAttribute('href', expected)
    expect(
      within(screen.getByRole('navigation')).getByRole('link', {
        name: zhCN.audit.title,
      }),
    ).toHaveAttribute('href', expected)
  })

  it('renders the record fields read by id', async () => {
    const getRecord = vi.fn(() =>
      Promise.resolve(
        recordFixture({
          id: 'rec-7',
          action: 'tenant.rename',
          outcome: 'allowed',
          detail: { alias: 'Acme' },
        }),
      ),
    )
    const operations = createAdminOperations(makeAdminBackend({ getRecord }))
    renderWithProviders(<AuditDetailPage id="rec-7" />, { operations })

    expect(
      await screen.findByRole('heading', { level: 1, name: 'tenant.rename acme' }),
    ).toBeInTheDocument()
    expect(screen.getByText('allowed')).toBeInTheDocument()
    expect(screen.getByText('alias')).toBeInTheDocument()
    expect(screen.getByText('Acme')).toBeInTheDocument()
    expect(getRecord).toHaveBeenCalledWith({ id: 'rec-7' })
  })

  it("shows the actor's display name, or the recorded id marked unresolved when the account read is refused", async () => {
    const resolved = createAdminOperations(
      makeAdminBackend({
        getRecord: () =>
          Promise.resolve(recordFixture({ actor: 'acc-9' })),
        getAccount: () =>
          Promise.resolve(
            accountFixture({ id: 'acc-9', display_name: 'Demo Operator' }),
          ),
      }),
    )
    const first = renderWithProviders(<AuditDetailPage id="rec-9" />, {
      operations: resolved,
    })
    expect(await screen.findByText('Demo Operator')).toBeInTheDocument()
    expect(screen.queryByText('acc-9')).not.toBeInTheDocument()
    first.unmount()

    const refused = createAdminOperations(
      makeAdminBackend({
        getRecord: () =>
          Promise.resolve(recordFixture({ actor: 'acc-9' })),
        getAccount: () => Promise.reject(new Error('forbidden')),
      }),
    )
    renderWithProviders(<AuditDetailPage id="rec-9" />, {
      operations: refused,
    })
    const cell = await screen.findByTitle(zhCN.common.accountUnresolved)
    expect(cell).toHaveTextContent(zhCN.common.accountUnavailable)
    expect(cell).not.toHaveTextContent('acc-9')
    expect(cell).toHaveAttribute('title', zhCN.common.accountUnresolved)
  })

  it('shows the empty-value placeholder for fields the record carries empty', async () => {
    const getRecord = vi.fn(() =>
      Promise.resolve(
        recordFixture({ purpose: '', tenant: '', detail: { note: '' } }),
      ),
    )
    const operations = createAdminOperations(makeAdminBackend({ getRecord }))
    renderWithProviders(<AuditDetailPage id="rec-1" />, { operations })

    await screen.findByRole('heading', { level: 1, name: 'tenant.read acme' })
    for (const label of [
      zhCN.auditDetail.field.purpose,
      zhCN.auditDetail.field.tenant,
      'note',
    ]) {
      const row = screen.getByText(label).parentElement as HTMLElement
      expect(within(row).getByText(zhCN.common.emptyValue)).toBeInTheDocument()
    }
    expect(screen.getAllByText(zhCN.common.emptyValue)).toHaveLength(3)
  })

  it('raises its refresh action to the 44px floor under a coarse pointer', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(<AuditDetailPage id="rec-1" />, { operations })
    const refresh = await screen.findByRole('button', {
      name: zhCN.common.refresh,
    })
    expect(hasCoarsePointerTouchTarget(refresh)).toBe(true)
  })

  it('links back to the audit query when given its path', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(
      <AuditDetailPage id="rec-1" parentHref="/admin/audit" />,
      { operations },
    )
    await screen.findByRole('heading', { level: 1, name: 'tenant.read acme' })
    expect(
      screen.getByRole('link', { name: zhCN.auditDetail.back }),
    ).toHaveAttribute('href', '/admin/audit')
  })

  it('names the record in the breadcrumb rather than repeating the query page', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(
      <AuditDetailPage id="rec-1" parentHref="/admin/audit" />,
      { operations },
    )
    await screen.findByRole('heading', { level: 1, name: 'tenant.read acme' })
    const breadcrumb = screen.getByRole('navigation')
    expect(
      within(breadcrumb).getByRole('link', { name: zhCN.audit.title }),
    ).toHaveAttribute('href', '/admin/audit')
    expect(
      within(breadcrumb).getByText(
        zhCN.auditDetail.crumb.replace('{{id}}', 'rec-1'),
      ),
    ).toHaveAttribute('aria-current', 'page')
  })

  it('renders the permission placeholder with no retry when the read is refused with 403', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        getRecord: () => Promise.reject({ status: 403, code: 'client.http.403' }),
      }),
    )
    renderWithProviders(<AuditDetailPage id="rec-1" />, { operations })
    expect(await screen.findByText(zhCN.forbidden.title)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: zhCN.auditDetail.retry })).toBeNull()
  })

  it('renders the unavailable placeholder with a retry that re-reads a 404', async () => {
    const user = userEvent.setup()
    let calls = 0
    const getRecord = vi.fn(() => {
      calls += 1
      return calls === 1
        ? Promise.reject({ status: 404, code: 'client.http.404' })
        : Promise.resolve(recordFixture({ id: 'rec-1', action: 'tenant.read' }))
    })
    const operations = createAdminOperations(makeAdminBackend({ getRecord }))
    renderWithProviders(<AuditDetailPage id="rec-1" />, { operations })

    expect(await screen.findByText(zhCN.detail.notFound.title)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: zhCN.auditDetail.retry }))
    expect(
      await screen.findByRole('heading', { level: 1, name: 'tenant.read acme' }),
    ).toBeInTheDocument()
    expect(getRecord).toHaveBeenCalledTimes(2)
  })

  it('renders the not-found placeholder for an id the route cannot parse, and keeps the 404 and failure branches', async () => {
    const malformed = createAdminOperations(
      makeAdminBackend({
        getRecord: () =>
          Promise.reject({ status: 400, code: 'audit.bad-request' }),
      }),
    )
    const first = renderWithProviders(
      <AuditDetailPage id="does-not-exist" />,
      { operations: malformed },
    )
    expect(await screen.findByText(zhCN.detail.notFound.title)).toBeInTheDocument()
    first.unmount()

    const missing = createAdminOperations(
      makeAdminBackend({
        getRecord: () => Promise.reject({ status: 404, code: 'client.http.404' }),
      }),
    )
    const second = renderWithProviders(<AuditDetailPage id="999999999" />, {
      operations: missing,
    })
    expect(await screen.findByText(zhCN.detail.notFound.title)).toBeInTheDocument()
    second.unmount()

    const failed = createAdminOperations(
      makeAdminBackend({
        getRecord: () => Promise.reject({ status: 500, code: 'client.http.500' }),
      }),
    )
    renderWithProviders(<AuditDetailPage id="rec-1" />, { operations: failed })
    expect(await screen.findByText(zhCN.auditDetail.error.title)).toBeInTheDocument()
    expect(screen.getByText(zhCN.auditDetail.error.description)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: zhCN.auditDetail.retry })).toBeInTheDocument()
  })

  it('renders the retryable error placeholder when the read fails otherwise', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        getRecord: () => Promise.reject(new Error('boom')),
      }),
    )
    renderWithProviders(<AuditDetailPage id="rec-1" />, { operations })
    expect(await screen.findByText(zhCN.auditDetail.error.title)).toBeInTheDocument()
    expect(screen.getByText(zhCN.auditDetail.error.description)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: zhCN.auditDetail.retry })).toBeInTheDocument()
  })

  it('has no axe violations', async () => {
    renderDetail()
    await screen.findByRole('heading', {
      level: 1,
      name: 'settings.set ratelimit.limit',
    })
    expect(
      screen.getByRole('heading', {
        level: 2,
        name: zhCN.auditDetail.detailTitle,
      }),
    ).toBeInTheDocument()
    await expectNoAxeViolations()
  })
})

const detailRecord = () =>
  recordFixture({
    id: 'rec-93',
    action: 'settings.set',
    object: 'ratelimit.limit',
    tenant: '',
    source: 'statement',
    outcome: 'allowed',
    detail: {
      action_id: 'abc',
      key: 'ratelimit.limit',
      layer: 'global',
      tenant: 'acme',
      zz_custom: 'v',
    },
  })

function renderDetail(record = detailRecord()) {
  const operations = createAdminOperations(
    makeAdminBackend({ getRecord: () => Promise.resolve(record) }),
  )
  return renderWithProviders(
    <AuditDetailPage id="rec-93" parentHref="/admin/audit" />,
    { operations },
  )
}

describe('AuditDetailPage title', () => {
  it('writes the action followed by the object', async () => {
    renderDetail()
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: 'settings.set ratelimit.limit',
      }),
    ).toBeInTheDocument()
  })

  it('resolves an account object to its display name and username', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        getRecord: () =>
          Promise.resolve(
            recordFixture({ action: 'account.update', object: 'account:acc-9' }),
          ),
        getAccount: () =>
          Promise.resolve(
            accountFixture({
              id: 'acc-9',
              display_name: 'Ada Lovelace',
              identifiers: [
                {
                  id: 'id-ada',
                  kind: 'username',
                  value: 'ada',
                  proven: false,
                  sign_in: true,
                  contact: false,
                  default_contact: false,
                },
              ],
            }),
          ),
      }),
    )
    renderWithProviders(<AuditDetailPage id="rec-1" />, { operations })
    const heading = await screen.findByRole('heading', {
      level: 1,
      name: 'account.update Ada Lovelace (ada)',
    })
    expect(heading).not.toHaveTextContent('acc-9')
  })

  it('writes only the action when the object is empty', async () => {
    renderDetail(recordFixture({ action: 'tenant.read', object: '' }))
    expect(
      await screen.findByRole('heading', { level: 1, name: 'tenant.read' }),
    ).toBeInTheDocument()
  })

  it('keeps the generic title before the read settles and when the action is empty', async () => {
    const pending = createAdminOperations(
      makeAdminBackend({ getRecord: () => new Promise(() => undefined) }),
    )
    const first = renderWithProviders(<AuditDetailPage id="rec-1" />, {
      operations: pending,
    })
    expect(
      screen.getByRole('heading', { level: 1, name: zhCN.auditDetail.title }),
    ).toBeInTheDocument()
    first.unmount()

    renderDetail(recordFixture({ action: '', object: 'acme' }))
    expect(
      await screen.findByRole('heading', { level: 2, name: '记录' }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('heading', { level: 1, name: zhCN.auditDetail.title }),
    ).toBeInTheDocument()
  })
})

describe('AuditDetailPage layout', () => {
  it('puts outcome, time and actor in the summary side card with the back link and no identifier', async () => {
    renderDetail()
    await screen.findByRole('heading', { level: 1, name: /settings.set/ })
    const side = screen.getByRole('complementary')
    expect(
      within(side).getByRole('heading', { level: 2, name: '概要' }),
    ).toBeInTheDocument()
    const labels = within(side)
      .getAllByRole('term')
      .map((term) => term.textContent)
    expect(labels).toEqual(['结果', '时间', '操作者'])
    expect(within(side).getByText('allowed')).toBeInTheDocument()
    expect(
      within(side).getByRole('link', { name: zhCN.auditDetail.back }),
    ).toHaveAttribute('href', '/admin/audit')
    expect(within(side).queryByText('rec-93')).toBeNull()
    expect(within(side).queryByText('标识')).toBeNull()
  })

  it('lists the record fields in order in the main column', async () => {
    renderDetail()
    await screen.findByRole('heading', { level: 1, name: /settings.set/ })
    const record = screen.getByRole('region', { name: '记录' })
    const labels = within(record)
      .getAllByRole('term')
      .map((term) => term.textContent)
    expect(labels).toEqual(['标识', '动作', '对象', '用途', '组织', '来源'])
    expect(within(record).getByText('rec-93')).toBeInTheDocument()
  })

  it('renders the detail as its own card at the record heading level, and none without detail', async () => {
    const first = renderDetail()
    await screen.findByRole('heading', { level: 1, name: /settings.set/ })
    expect(
      screen.getByRole('heading', { level: 2, name: '详情' }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('heading', { level: 2, name: '记录' }),
    ).toBeInTheDocument()
    expect(
      within(screen.getByRole('region', { name: '记录' })).queryByText('操作编号'),
    ).toBeNull()
    first.unmount()

    renderDetail(recordFixture({ detail: {} }))
    await screen.findByRole('heading', { level: 1, name: /tenant.read/ })
    expect(screen.queryByRole('heading', { name: '详情' })).toBeNull()
  })

  it('places the side column before the main column in the document', async () => {
    renderDetail()
    await screen.findByRole('heading', { level: 1, name: /settings.set/ })
    const side = screen.getByRole('complementary')
    const record = screen.getByRole('region', { name: '记录' })
    expect(
      side.compareDocumentPosition(record) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
  })
})

describe('AuditDetailPage summary without a record to show', () => {
  it('drops the summary rows and the record title when a refresh is refused, answers not found or answers a malformed id', async () => {
    for (const [refusal, placeholder] of [
      [{ status: 403, code: 'client.http.403' }, zhCN.forbidden.title],
      [{ status: 404, code: 'client.http.404' }, zhCN.detail.notFound.title],
      [{ status: 400, code: 'client.http.400' }, zhCN.detail.notFound.title],
    ] as const) {
      const user = userEvent.setup()
      let calls = 0
      const getRecord = vi.fn(() => {
        calls += 1
        return calls === 1 ? Promise.resolve(detailRecord()) : Promise.reject(refusal)
      })
      const operations = createAdminOperations(makeAdminBackend({ getRecord }))
      const rendered = renderWithProviders(
        <AuditDetailPage id="rec-93" parentHref="/admin/audit" />,
        { operations },
      )
      await screen.findByRole('heading', {
        level: 1,
        name: 'settings.set ratelimit.limit',
      })
      await user.click(screen.getByRole('button', { name: zhCN.common.refresh }))
      expect(await screen.findByText(placeholder)).toBeInTheDocument()
      expect(
        within(screen.getByRole('complementary')).queryAllByRole('term'),
      ).toHaveLength(0)
      expect(
        screen.getByRole('heading', { level: 1, name: zhCN.auditDetail.title }),
      ).toBeInTheDocument()
      rendered.unmount()
    }
  })

  it('shows placeholder rows in the summary card while the read is pending', () => {
    const operations = createAdminOperations(
      makeAdminBackend({ getRecord: () => new Promise(() => undefined) }),
    )
    renderWithProviders(
      <AuditDetailPage id="rec-93" parentHref="/admin/audit" />,
      { operations },
    )
    const side = screen.getByRole('complementary')
    expect(
      within(side).getByRole('heading', {
        level: 2,
        name: zhCN.auditDetail.sideTitle,
      }),
    ).toBeInTheDocument()
    expect(within(side).queryAllByRole('term')).toHaveLength(0)
    expect(side.querySelectorAll('.MuiSkeleton-root')).toHaveLength(3)
    expect(
      within(side).getByRole('link', { name: zhCN.auditDetail.back }),
    ).toHaveAttribute('href', '/admin/audit')
  })

  it('renders no summary card when the read fails, and keeps the back link', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        getRecord: () => Promise.reject({ status: 500, code: 'client.http.500' }),
      }),
    )
    renderWithProviders(
      <AuditDetailPage id="rec-93" parentHref="/admin/audit" />,
      { operations },
    )
    expect(await screen.findByText(zhCN.auditDetail.error.title)).toBeInTheDocument()
    const side = screen.getByRole('complementary')
    expect(
      within(side).queryByRole('heading', { name: zhCN.auditDetail.sideTitle }),
    ).toBeNull()
    expect(
      within(side).getByRole('link', { name: zhCN.auditDetail.back }),
    ).toHaveAttribute('href', '/admin/audit')
  })

  it('sets the not-found and retryable error placeholders in a card', async () => {
    for (const [failure, placeholder] of [
      [{ status: 404, code: 'client.http.404' }, zhCN.detail.notFound.title],
      [{ status: 500, code: 'client.http.500' }, zhCN.auditDetail.error.title],
    ] as const) {
      const operations = createAdminOperations(
        makeAdminBackend({ getRecord: () => Promise.reject(failure) }),
      )
      const rendered = renderWithProviders(
        <AuditDetailPage id="rec-93" parentHref="/admin/audit" />,
        { operations },
      )
      const heading = await screen.findByText(placeholder)
      expect(heading.closest('.MuiCard-root.MuiPaper-outlined')).not.toBeNull()
      rendered.unmount()
    }
  })

  it('renders no side column when the read fails and no back link is given', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        getRecord: () => Promise.reject({ status: 500, code: 'client.http.500' }),
      }),
    )
    renderWithProviders(<AuditDetailPage id="rec-93" />, { operations })
    expect(await screen.findByText(zhCN.auditDetail.error.title)).toBeInTheDocument()
    expect(screen.queryByRole('complementary')).toBeNull()
  })
})

describe('AuditDetailPage known values', () => {
  it('translates the four known sources and keeps an unknown one as recorded', async () => {
    const expected: Record<string, string> = {
      statement: '数据写入',
      event: '事件',
      request: '接口请求',
      seam: '模块上报',
      console: 'console',
    }
    for (const [source, shown] of Object.entries(expected)) {
      const rendered = renderDetail(recordFixture({ source }))
      await screen.findByRole('heading', { level: 1, name: /tenant.read/ })
      const record = screen.getByRole('region', { name: '记录' })
      const row = within(record).getByText('来源').parentElement as HTMLElement
      expect(row).toHaveTextContent(`来源${shown}`)
      rendered.unmount()
    }
  })

  it('translates known detail keys, keeps unknown keys and all values as recorded, and sorts by the recorded key', async () => {
    renderDetail()
    await screen.findByRole('heading', { level: 1, name: /settings.set/ })
    const detail = screen.getByRole('region', { name: '详情' })
    const labels = within(detail)
      .getAllByRole('term')
      .map((term) => term.textContent)
    expect(labels).toEqual(['操作编号', '键', '层级', '目标组织', 'zz_custom'])
    expect(within(detail).getByText('global')).toBeInTheDocument()
    expect(within(detail).queryByText('action_id')).toBeNull()
  })
})

describe('AuditDetailPage audit actor marker', () => {
  it('marks by actor_kind regardless of the account read and not for user or empty actor_kind', async () => {
    const service = createAdminOperations(
      makeAdminBackend({
        getRecord: () =>
          Promise.resolve(
            recordFixture({
              actor: 'acc-service',
              actor_kind: 'service',
              object: 'tenant/acme',
            }),
          ),
        getAccount: () =>
          Promise.reject({ status: 404, code: 'client.http.404' }),
      }),
    )
    const first = renderWithProviders(<AuditDetailPage id="rec-1" />, {
      operations: service,
    })
    expect(
      await screen.findByText(zhCN.serviceAccounts.marker),
    ).toBeInTheDocument()
    expect(await screen.findByTitle(zhCN.common.accountMissing)).toBeInTheDocument()
    first.unmount()

    for (const actorKind of ['user', '']) {
      const operations = createAdminOperations(
        makeAdminBackend({
          getRecord: () =>
            Promise.resolve(
              recordFixture({
                actor: 'acc-service',
                actor_kind: actorKind,
                object: 'tenant/acme',
              }),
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
      const rendered = renderWithProviders(<AuditDetailPage id="rec-1" />, {
        operations,
      })
      expect(await screen.findByText('Build agent')).toBeInTheDocument()
      expect(screen.queryByText(zhCN.serviceAccounts.marker)).toBeNull()
      rendered.unmount()
    }
  })
})

describe('AuditDetailPage vocabulary', () => {
  function renderWithVocabulary(
    overrides: Parameters<typeof recordFixture>[0],
  ) {
    const operations = createAdminOperations(
      makeAdminBackend({
        getVocabulary: () => Promise.resolve(VOCABULARY),
        getRecord: () => Promise.resolve(recordFixture(overrides)),
      }),
    )
    return renderWithProviders(<AuditDetailPage id="rec-1" />, { operations })
  }

  it('writes the readable action title followed by the object in the heading', async () => {
    renderWithVocabulary({ action: 'settings.set', object: 'ratelimit.limit' })
    const heading = await screen.findByRole('heading', {
      level: 1,
      name: '修改设置 ratelimit.limit',
    })
    expect(heading).not.toHaveTextContent('settings.set')
  })

  it.each(['authn.login', 'http.get'])(
    'writes the recorded action followed by the object when %s has no title',
    async (action) => {
      renderWithVocabulary({ action, object: 'acme' })
      expect(
        await screen.findByRole('heading', {
          level: 1,
          name: `${action} acme`,
        }),
      ).toBeInTheDocument()
    },
  )

  it('shows the readable title and recorded value in the main action row and outcome label and value in the side row', async () => {
    renderWithVocabulary({
      action: 'settings.set',
      object: 'ratelimit.limit',
      outcome: 'ok',
    })
    await screen.findByRole('heading', {
      level: 1,
      name: '修改设置 ratelimit.limit',
    })
    const record = screen.getByRole('region', { name: zhCN.auditDetail.summary })
    const actionRow = within(record).getByText(
      zhCN.auditDetail.field.action,
    ).parentElement as HTMLElement
    expect(actionRow).toHaveTextContent('修改设置 settings.set')
    const rawAction = within(actionRow).getByText('settings.set')
    expect(rawAction).toBeVisible()
    expect(getComputedStyle(rawAction).fontFamily.replace(/['"]/g, '')).toBe(
      SPEED_MONO,
    )

    const side = screen.getByRole('complementary')
    const outcomeRow = within(side).getByText(zhCN.auditDetail.field.outcome)
      .parentElement as HTMLElement
    expect(outcomeRow).toHaveTextContent('成功 ok')
    const tag = within(outcomeRow).getByText('成功').closest('.MuiChip-root')
    expect(tag?.className).toContain('MuiChip-colorSuccess')
    expect(within(outcomeRow).getByTitle('ok')).toHaveTextContent('成功')
  })

  it('shows the generic title and skeletons while the vocabulary read has no answer', async () => {
    let releaseRecord: ((record: AdminAuditRecord) => void) | undefined
    const operations = createAdminOperations(
      makeAdminBackend({
        getVocabulary: () => new Promise(() => undefined),
        getRecord: () =>
          new Promise((resolve) => {
            releaseRecord = resolve
          }),
      }),
    )
    renderWithProviders(
      <AuditDetailPage id="rec-1" parentHref="/admin/audit" />,
      { operations },
    )
    await waitFor(() => expect(releaseRecord).toBeDefined())
    await act(async () => {
      releaseRecord!(
        recordFixture({ action: 'settings.set', object: 'ratelimit.limit' }),
      )
      await Promise.resolve()
    })
    expect(
      screen.getByRole('heading', { level: 1, name: zhCN.auditDetail.title }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('status', { name: zhCN.auditDetail.loading }),
    ).toBeInTheDocument()
    const side = screen.getByRole('complementary')
    expect(side.querySelectorAll('.MuiSkeleton-root')).toHaveLength(3)
    expect(screen.queryByText('settings.set')).toBeNull()
  })

  it.each([
    ['failed', 'MuiChip-colorError'],
    ['ok', 'MuiChip-colorDefault'],
  ] as const)(
    'falls back to recorded values when the vocabulary read fails for outcome %s',
    async (outcome, chipClass) => {
      const operations = createAdminOperations(
        makeAdminBackend({
          getVocabulary: () => Promise.reject(new Error('boom')),
          getRecord: () =>
            Promise.resolve(
              recordFixture({
                action: 'settings.set',
                object: 'ratelimit.limit',
                outcome,
              }),
            ),
        }),
      )
      renderWithProviders(<AuditDetailPage id="rec-1" />, { operations })
      await waitFor(() => {
        expect(
          screen.queryByRole('status', { name: zhCN.auditDetail.loading }),
        ).toBeNull()
      })
      expect(
        screen.getByRole('heading', {
          level: 1,
          name: 'settings.set ratelimit.limit',
        }),
      ).toBeInTheDocument()
      const record = screen.getByRole('region', {
        name: zhCN.auditDetail.summary,
      })
      const actionRow = within(record).getByText(
        zhCN.auditDetail.field.action,
      ).parentElement as HTMLElement
      expect(actionRow).toHaveTextContent('settings.set')
      expect(actionRow).not.toHaveTextContent('修改设置')

      const side = screen.getByRole('complementary')
      const outcomeRow = within(side).getByText(zhCN.auditDetail.field.outcome)
        .parentElement as HTMLElement
      expect(outcomeRow).toHaveTextContent(outcome)
      const tag = within(outcomeRow).getByText(outcome).closest('.MuiChip-root')
      expect(tag?.className).toContain(chipClass)
      expect(within(outcomeRow).queryByTitle(outcome)).toBeNull()
      expect(screen.queryByText(zhCN.auditDetail.error.title)).toBeNull()
      expect(
        screen.queryByRole('button', { name: zhCN.auditDetail.retry }),
      ).toBeNull()
    },
  )
})
