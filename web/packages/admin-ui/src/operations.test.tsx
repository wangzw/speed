import { useState } from 'react'
import type { ReactNode } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { restoreRealTimers } from '@speed/test-utils/timers'
import { act, render, renderHook, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import {
  QueryClient,
  QueryClientProvider,
  useIsFetching,
  useIsMutating,
} from '@tanstack/react-query'
import {
  getAuthnAdminAccountsSessionsQueryKey,
  getAuthnServiceaccountAccountsGetQueryKey,
  getAuthnServiceaccountAccountsListQueryKey,
  getAuthnServiceaccountAccountsSecretsListQueryKey,
} from '@speed/api-sdk'
import { switchLanguage } from '@speed/i18n'
import {
  adminOperations,
  settingKeyRest,
  useAdminOperations,
} from './operations.js'
import type {
  AdminAuditVocabulary,
  AdminImpersonation,
  AdminImpersonationPage,
  AdminInvitation,
  AdminInvitationPage,
  AdminMember,
  AdminMemberPage,
} from './operations.js'
import { renderWithProviders } from '../test-utils/render.js'
import { bindAdminRequest } from '../test-utils/request-rig.js'
import {
  createAdminOperations,
  makeAdminBackend,
  recordFixture,
  serviceSecretFixture,
} from '../test-utils/operations.js'

describe('useAdminOperations', () => {
  it('falls back to the shipped bundle when no provider is mounted', async () => {
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/system/tenants') {
        return { tenants: [{ name: 'acme', display_name: 'Acme', kind: 'business', status: 'active' }] }
      }
      throw new Error(`unexpected request: ${call.path}`)
    })
    function Roster() {
      const { data } = useAdminOperations().useTenants()
      return <p>{data ? `roster:${data.map((t) => t.name).join(',')}` : 'loading'}</p>
    }
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    })
    render(
      <QueryClientProvider client={queryClient}>
        <Roster />
      </QueryClientProvider>,
    )
    expect(await screen.findByText('roster:acme')).toBeInTheDocument()
    expect(calls).toContainEqual({ method: 'GET', path: '/api/v1/system/tenants' })
  })
})

describe('adminOperations', () => {
  it('reads the roster from the generated tenant endpoint', async () => {
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/system/tenants') {
        return { tenants: [{ name: 'acme', display_name: 'Acme', kind: 'business', status: 'active' }] }
      }
      throw new Error(`unexpected request: ${call.path}`)
    })
    function Roster() {
      const { data } = adminOperations.useTenants()
      return <p>{data ? `roster:${data.map((t) => t.name).join(',')}` : 'loading'}</p>
    }
    renderWithProviders(<Roster />, { operations: adminOperations })
    expect(await screen.findByText('roster:acme')).toBeInTheDocument()
    expect(calls).toContainEqual({ method: 'GET', path: '/api/v1/system/tenants' })
  })

  it('re-reads the permission catalog when the interface language changes', async () => {
    let answers = 0
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/system/permissions') {
        answers += 1
        return {
          permissions: [
            { permission: `catalog.${answers}`, description: `d${answers}` },
          ],
        }
      }
      throw new Error(`unexpected request: ${call.path}`)
    })
    function Catalog() {
      const { data } = adminOperations.usePermissions()
      return <p>{data ? data.map((p) => p.permission).join(',') : 'loading'}</p>
    }
    const { i18n } = renderWithProviders(<Catalog />, {
      operations: adminOperations,
    })
    const reads = () =>
      calls.filter((call) => call.path === '/api/v1/system/permissions').length
    expect(await screen.findByText('catalog.1')).toBeInTheDocument()
    expect(reads()).toBe(1)

    await act(async () => {
      await switchLanguage(i18n, 'en-US')
    })

    expect(await screen.findByText('catalog.2')).toBeInTheDocument()
    expect(reads()).toBe(2)
  })

  it('writes a new tenant and its profile to the generated registration endpoint', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest(
      (call) => {
        if (call.path === '/api/v1/system/tenants') {
          return {
            tenant: {
              name: 'acme',
              kind: 'business',
              system: false,
              status: 'active',
              display_name: 'Acme Ltd',
              description: '',
              contact_email: '',
              website: '',
              owner_account: '',
              owner_display_name: '',
              owner_username: '',
              created_at: '2026-10-15T12:00:00Z',
            },
          }
        }
        throw new Error(`unexpected request: ${call.path}`)
      },
      { recordBody: true },
    )
    function Create() {
      const create = adminOperations.useCreateTenant()
      return (
        <button
          type="button"
          onClick={() => {
            create.mutate({
              name: 'acme',
              displayName: 'Acme Ltd',
              description: '',
              contactEmail: '',
              website: '',
            })
          }}
        >
          register
        </button>
      )
    }
    renderWithProviders(<Create />, { operations: adminOperations })
    await user.click(screen.getByRole('button', { name: 'register' }))
    await waitFor(() => {
      expect(calls).toContainEqual({
        method: 'POST',
        path: '/api/v1/system/tenants',
        body: { name: 'acme', display_name: 'Acme Ltd' },
      })
    })
  })

  it('reads the global settings layer from the generated settings endpoint', async () => {
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/system/settings') {
        return [
          {
            key: 'mail.retry',
            namespace: 'mail',
            type: 'int',
            title: '',
            description: '',
            control: '',
            options: [],
            domain: '',
            sensitive: false,
            default: '3',
            written: '',
            has_row: false,
            value: '3',
          },
        ]
      }
      throw new Error(`unexpected request: ${call.path}`)
    })
    function Settings() {
      const { data } = adminOperations.useSettings(undefined)
      return <p>{data ? `settings:${data.length}` : 'loading'}</p>
    }
    renderWithProviders(<Settings />, { operations: adminOperations })
    expect(await screen.findByText('settings:1')).toBeInTheDocument()
    expect(calls).toContainEqual({
      method: 'GET',
      path: '/api/v1/system/settings',
      query: { layer: 'global' },
    })
  })

  describe.each([
    { label: 'the unfiltered settings read', namespace: undefined, path: '/api/v1/system/settings' },
    { label: 'the namespace settings read', namespace: 'mail', path: '/api/v1/system/settings/mail' },
  ])('re-reads $label when the interface language changes', ({ namespace, path }) => {
    it('fetches again and renders the second answer', async () => {
      let answers = 0
      const calls = bindAdminRequest((call) => {
        if (call.path === path) {
          answers += 1
          return [settingFixture(`mail.answer-${answers}`)]
        }
        throw new Error(`unexpected request: ${call.path}`)
      })
      function Settings() {
        const { data } = adminOperations.useSettings(namespace)
        return <p>{data ? data.map((s) => s.key).join(',') : 'loading'}</p>
      }
      const { i18n } = renderWithProviders(<Settings />, {
        operations: adminOperations,
      })
      const reads = () => calls.filter((call) => call.path === path).length
      expect(await screen.findByText('mail.answer-1')).toBeInTheDocument()
      expect(reads()).toBe(1)

      await act(async () => {
        await switchLanguage(i18n, 'en-US')
      })

      expect(await screen.findByText('mail.answer-2')).toBeInTheDocument()
      expect(reads()).toBe(2)
    })
  })

  it('refreshes both settings reads after a write or a removal in the current language', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest((call) => {
      if (call.method === 'GET') {
        return [settingFixture('mail.retry')]
      }
      return undefined
    })
    function Settings() {
      const all = adminOperations.useSettings(undefined)
      const one = adminOperations.useSettings('mail')
      const set = adminOperations.useSetSetting()
      const remove = adminOperations.useRemoveSetting()
      return (
        <>
          <p>{all.data && one.data ? 'ready' : 'loading'}</p>
          <button
            onClick={() =>
              set.mutate({ namespace: 'mail', key: 'mail.retry', value: '5' })
            }
          >
            setSetting
          </button>
          <button
            onClick={() =>
              remove.mutate({ namespace: 'mail', key: 'mail.retry' })
            }
          >
            removeSetting
          </button>
        </>
      )
    }
    renderWithProviders(<Settings />, { operations: adminOperations })
    await screen.findByText('ready')
    const reads = (path: string): number =>
      calls.filter((call) => call.method === 'GET' && call.path === path).length
    expect(reads('/api/v1/system/settings')).toBe(1)
    expect(reads('/api/v1/system/settings/mail')).toBe(1)

    await user.click(screen.getByRole('button', { name: 'setSetting' }))
    await waitFor(() => {
      expect(reads('/api/v1/system/settings')).toBe(2)
      expect(reads('/api/v1/system/settings/mail')).toBe(2)
    })

    await user.click(screen.getByRole('button', { name: 'removeSetting' }))
    await waitFor(() => {
      expect(reads('/api/v1/system/settings')).toBe(3)
      expect(reads('/api/v1/system/settings/mail')).toBe(3)
    })
  })

  it("addresses a named tenant's layer and sends no read while the tenant is empty", async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest((call) =>
      call.method === 'GET' ? [settingFixture('mail.retry')] : undefined,
    )
    function Settings() {
      const none = adminOperations.useSettings(undefined, '')
      const all = adminOperations.useSettings(undefined, 'acme')
      const one = adminOperations.useSettings('mail', 'acme')
      const set = adminOperations.useSetSetting()
      const remove = adminOperations.useRemoveSetting()
      return (
        <>
          <p>{all.data && one.data && none.fetchStatus === 'idle' ? 'ready' : 'loading'}</p>
          <button
            onClick={() =>
              set.mutate({ namespace: 'mail', key: 'retry', value: '5', tenant: 'acme' })
            }
          >
            setSetting
          </button>
          <button
            onClick={() => remove.mutate({ namespace: 'mail', key: 'retry', tenant: 'acme' })}
          >
            removeSetting
          </button>
        </>
      )
    }
    renderWithProviders(<Settings />, { operations: adminOperations })
    await screen.findByText('ready')
    const tenantLayer = { layer: 'tenant', tenant: 'acme' }
    expect(calls).toEqual([
      { method: 'GET', path: '/api/v1/system/settings', query: tenantLayer },
      { method: 'GET', path: '/api/v1/system/settings/mail', query: tenantLayer },
    ])

    await user.click(screen.getByRole('button', { name: 'setSetting' }))
    await user.click(screen.getByRole('button', { name: 'removeSetting' }))
    await waitFor(() => {
      expect(calls).toContainEqual({
        method: 'PUT',
        path: '/api/v1/system/settings/mail/retry',
        query: tenantLayer,
      })
      expect(calls).toContainEqual({
        method: 'DELETE',
        path: '/api/v1/system/settings/mail/retry',
        query: tenantLayer,
      })
    })
  })

  it("refreshes a tenant layer's reads after a global write, whose row that layer falls back to", async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest((call) =>
      call.method === 'GET' ? [settingFixture('mail.retry')] : undefined,
    )
    function Settings() {
      const all = adminOperations.useSettings(undefined, 'acme')
      const one = adminOperations.useSettings('mail', 'acme')
      const set = adminOperations.useSetSetting()
      return (
        <>
          <p>{all.data && one.data ? 'ready' : 'loading'}</p>
          <button onClick={() => set.mutate({ namespace: 'mail', key: 'retry', value: '5' })}>
            setSetting
          </button>
        </>
      )
    }
    renderWithProviders(<Settings />, { operations: adminOperations })
    await screen.findByText('ready')
    const reads = (path: string): number =>
      calls.filter((call) => call.method === 'GET' && call.path === path).length

    await user.click(screen.getByRole('button', { name: 'setSetting' }))
    await waitFor(() => {
      expect(reads('/api/v1/system/settings')).toBe(2)
      expect(reads('/api/v1/system/settings/mail')).toBe(2)
    })
  })

  it("re-reads only the written tenant's layer after a tenant write or removal", async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest((call) =>
      call.method === 'GET' ? [settingFixture('mail.retry')] : undefined,
    )
    function Settings() {
      const reads = [
        adminOperations.useSettings(undefined, 'acme'),
        adminOperations.useSettings('mail', 'acme'),
        adminOperations.useSettings(undefined, 'globex'),
        adminOperations.useSettings(undefined),
      ]
      const set = adminOperations.useSetSetting()
      const remove = adminOperations.useRemoveSetting()
      // Nothing in flight: every read a write invalidated has been sent.
      const idle = useIsFetching() + useIsMutating() === 0
      const target = { namespace: 'mail', key: 'retry', tenant: 'acme' }
      return (
        <>
          <p>{idle && reads.every((read) => read.data) ? 'idle' : 'busy'}</p>
          <button onClick={() => set.mutate({ ...target, value: '5' })}>setSetting</button>
          <button onClick={() => remove.mutate(target)}>removeSetting</button>
        </>
      )
    }
    renderWithProviders(<Settings />, { operations: adminOperations })
    const counts = () =>
      [
        ['/api/v1/system/settings', 'acme'],
        ['/api/v1/system/settings/mail', 'acme'],
        ['/api/v1/system/settings', 'globex'],
        ['/api/v1/system/settings', undefined],
      ].map(
        ([path, tenant]) =>
          calls.filter(
            (call) =>
              call.method === 'GET' && call.path === path && call.query?.['tenant'] === tenant,
          ).length,
      )
    await screen.findByText('idle')
    expect(counts()).toEqual([1, 1, 1, 1])

    await user.click(screen.getByRole('button', { name: 'setSetting' }))
    await waitFor(() => {
      expect(screen.getByText('idle')).toBeInTheDocument()
      expect(counts()).toEqual([2, 2, 1, 1])
    })
    await user.click(screen.getByRole('button', { name: 'removeSetting' }))
    await waitFor(() => {
      expect(screen.getByText('idle')).toBeInTheDocument()
      expect(counts()).toEqual([3, 3, 1, 1])
    })
  })

  it('reads the audit journal from the generated records endpoint', async () => {
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/system/audit/records') {
        return { entries: [], next: '' }
      }
      throw new Error(`unexpected request: ${call.path}`)
    })
    function Audit() {
      const { data } = adminOperations.useAuditRecords()
      return <p>{data ? `audit:${data.entries.length}` : 'loading'}</p>
    }
    renderWithProviders(<Audit />, { operations: adminOperations })
    expect(await screen.findByText('audit:0')).toBeInTheDocument()
    expect(calls).toContainEqual({
      method: 'GET',
      path: '/api/v1/system/audit/records',
    })
  })

  it('streams the audit export from the generated endpoint', async () => {
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/system/audit/export') {
        return new Blob(['{"id":"rec-1"}\n'], {
          type: 'application/x-ndjson',
        })
      }
      throw new Error(`unexpected request: ${call.path}`)
    })
    const exportRecords = adminOperations.exportAuditRecords
    expect(exportRecords).toBeDefined()
    const body = await exportRecords!({
      since: '2026-10-15T00:00:00Z',
      action: ['tenant.create'],
    })
    expect(body).toBeInstanceOf(Blob)
    expect(calls).toContainEqual({
      method: 'GET',
      path: '/api/v1/system/audit/export',
      query: { since: '2026-10-15T00:00:00Z', action: ['tenant.create'] },
    })
  })

  it('reads the audit vocabulary from the generated endpoint', async () => {
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/system/audit/vocabulary') {
        return {
          actions: [],
          outcomes: [
            { name: 'success', title: '', kind: 'success', aliases: ['ok'] },
          ],
        }
      }
      throw new Error(`unexpected request: ${call.path}`)
    })
    function Vocabulary() {
      const { data } = adminOperations.useAuditVocabulary()
      return <p>{data ? `outcomes:${data.outcomes.length}` : 'loading'}</p>
    }
    renderWithProviders(<Vocabulary />, { operations: adminOperations })
    expect(await screen.findByText('outcomes:1')).toBeInTheDocument()
    expect(calls).toContainEqual({
      method: 'GET',
      path: '/api/v1/system/audit/vocabulary',
    })
  })

  it('re-reads the audit vocabulary on a language switch and keeps the previous answer until the new one settles', async () => {
    let answers = 0
    let settleSecond: ((vocabulary: AdminAuditVocabulary) => void) | undefined
    const calls = bindAdminRequest((call) => {
      if (call.path !== '/api/v1/system/audit/vocabulary') {
        throw new Error(`unexpected request: ${call.path}`)
      }
      answers += 1
      if (answers === 1) {
        return {
          actions: [],
          outcomes: [
            { name: 'success', title: '成功', kind: 'success', aliases: ['ok'] },
          ],
        }
      }
      return new Promise<AdminAuditVocabulary>((resolve) => {
        settleSecond = resolve
      })
    })
    function Vocabulary() {
      const { data } = adminOperations.useAuditVocabulary()
      return (
        <p>{data ? `title:${data.outcomes[0]?.title ?? ''}` : 'loading'}</p>
      )
    }
    const { i18n } = renderWithProviders(<Vocabulary />, {
      operations: adminOperations,
    })
    expect(await screen.findByText('title:成功')).toBeInTheDocument()
    const reads = () =>
      calls.filter((call) => call.path === '/api/v1/system/audit/vocabulary')
        .length
    expect(reads()).toBe(1)

    await act(async () => {
      await switchLanguage(i18n, 'en-US')
    })
    await waitFor(() => {
      expect(reads()).toBe(2)
    })
    expect(screen.getByText('title:成功')).toBeInTheDocument()
    expect(screen.queryByText('loading')).not.toBeInTheDocument()

    await act(async () => {
      settleSecond?.({
        actions: [],
        outcomes: [
          { name: 'success', title: 'Succeeded', kind: 'success', aliases: ['ok'] },
        ],
      })
    })
    expect(await screen.findByText('title:Succeeded')).toBeInTheDocument()
    expect(reads()).toBe(2)
  })

  it('reads a single tenant from the generated detail endpoint', async () => {
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/system/tenants/acme') {
        return { tenant: { name: 'acme', display_name: 'Acme', kind: 'business', status: 'active' } }
      }
      throw new Error(`unexpected request: ${call.path}`)
    })
    function Detail() {
      const { data } = adminOperations.useTenant({ name: 'acme' })
      return <p>{data ? `tenant:${data.name}` : 'loading'}</p>
    }
    renderWithProviders(<Detail />, { operations: adminOperations })
    expect(await screen.findByText('tenant:acme')).toBeInTheDocument()
    expect(calls).toContainEqual({
      method: 'GET',
      path: '/api/v1/system/tenants/acme',
    })
  })

  it('reads a single audit record from the generated detail endpoint', async () => {
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/system/audit/records/rec-1') {
        return recordFixture({ id: 'rec-1' })
      }
      throw new Error(`unexpected request: ${call.path}`)
    })
    function Detail() {
      const { data } = adminOperations.useAuditRecord({ id: 'rec-1' })
      return <p>{data ? `record:${data.id}` : 'loading'}</p>
    }
    renderWithProviders(<Detail />, { operations: adminOperations })
    expect(await screen.findByText('record:rec-1')).toBeInTheDocument()
    expect(calls).toContainEqual({
      method: 'GET',
      path: '/api/v1/system/audit/records/rec-1',
    })
  })

  it('drives the tenant status write endpoint', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest(answer)
    function Writes() {
      const status = adminOperations.useSetTenantStatus()
      return (
        <button
          onClick={() => status.mutate({ name: 'acme', status: 'disabled' })}
        >
          setStatus
        </button>
      )
    }
    renderWithProviders(<Writes />, { operations: adminOperations })
    await user.click(screen.getByRole('button', { name: 'setStatus' }))
    await waitFor(() => {
      expect(calls).toContainEqual({
        method: 'POST',
        path: '/api/v1/system/tenants/acme/status',
      })
    })
  })

  it('drives the owner-transfer request, cancel and tenant-delete endpoints', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest(answer, { recordBody: true })
    function Writes() {
      const request = adminOperations.useRequestTenantOwner()
      const cancel = adminOperations.useCancelTenantOwner()
      const remove = adminOperations.useDeleteTenant()
      return (
        <>
          <button
            onClick={() =>
              request.mutate({ name: 'acme', account: 'acc-2' })
            }
          >
            requestOwner
          </button>
          <button
            onClick={() =>
              cancel.mutate({ name: 'acme', request: 'transfer-1' })
            }
          >
            cancelOwner
          </button>
          <button onClick={() => remove.mutate({ name: 'acme' })}>
            deleteTenant
          </button>
        </>
      )
    }
    renderWithProviders(<Writes />, { operations: adminOperations })
    await user.click(screen.getByRole('button', { name: 'requestOwner' }))
    await user.click(screen.getByRole('button', { name: 'cancelOwner' }))
    await user.click(screen.getByRole('button', { name: 'deleteTenant' }))
    await waitFor(() => {
      expect(calls).toContainEqual({
        method: 'POST',
        path: '/api/v1/system/tenants/acme/owner/requests',
        body: { account: 'acc-2' },
      })
      expect(calls).toContainEqual({
        method: 'DELETE',
        path: '/api/v1/system/tenants/acme/owner/requests/transfer-1',
      })
      expect(calls).toContainEqual({
        method: 'DELETE',
        path: '/api/v1/system/tenants/acme',
      })
    })
  })

  it('drives the settings write endpoints', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest(answer)
    function Writes() {
      const set = adminOperations.useSetSetting()
      const remove = adminOperations.useRemoveSetting()
      return (
        <>
          <button
            onClick={() =>
              set.mutate({ namespace: 'mail', key: 'mail.retry', value: '5' })
            }
          >
            setSetting
          </button>
          <button
            onClick={() =>
              remove.mutate({ namespace: 'mail', key: 'mail.retry' })
            }
          >
            removeSetting
          </button>
        </>
      )
    }
    renderWithProviders(<Writes />, { operations: adminOperations })
    await user.click(screen.getByRole('button', { name: 'setSetting' }))
    await user.click(screen.getByRole('button', { name: 'removeSetting' }))
    await waitFor(() => {
      expect(calls).toContainEqual({
        method: 'PUT',
        path: '/api/v1/system/settings/mail/mail.retry',
        query: { layer: 'global' },
      })
      expect(calls).toContainEqual({
        method: 'DELETE',
        path: '/api/v1/system/settings/mail/mail.retry',
        query: { layer: 'global' },
      })
    })
  })

  it('refreshes the detail read after a status write, which the list key does not cover', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest((call) => {
      if (call.method === 'GET' && call.path === '/api/v1/system/tenants/acme') {
        return { tenant: { name: 'acme', display_name: 'Acme', kind: 'business', status: 'active' } }
      }
      if (call.method === 'POST' && call.path === '/api/v1/system/tenants/acme/status') {
        return undefined
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    const detailReads = (): number =>
      calls.filter(
        (call) =>
          call.method === 'GET' && call.path === '/api/v1/system/tenants/acme',
      ).length
    function Detail() {
      const query = adminOperations.useTenant({ name: 'acme' })
      const status = adminOperations.useSetTenantStatus()
      return (
        <>
          <p>{query.data ? `tenant:${query.data.name}` : 'loading'}</p>
          <button
            onClick={() => status.mutate({ name: 'acme', status: 'disabled' })}
          >
            disable
          </button>
        </>
      )
    }
    renderWithProviders(<Detail />, { operations: adminOperations })
    await screen.findByText('tenant:acme')
    expect(detailReads()).toBe(1)
    await user.click(screen.getByRole('button', { name: 'disable' }))
    await waitFor(() => {
      expect(detailReads()).toBeGreaterThan(1)
    })
  })
})

describe('the scripted audit vocabulary backend', () => {
  it('answers the five general outcomes with empty titles by default', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    function Vocabulary() {
      const { data } = operations.useAuditVocabulary()
      if (data === undefined) {
        return <p>loading</p>
      }
      return (
        <ul>
          {data.outcomes.map((term) => (
            <li key={term.name}>
              {`${term.name}|${term.kind}|${term.aliases.join(',')}|${term.title}`}
            </li>
          ))}
          <li>{`actions:${data.actions.length}`}</li>
        </ul>
      )
    }
    renderWithProviders(<Vocabulary />, { operations })
    expect(await screen.findByText('denied|failure||')).toBeInTheDocument()
    expect(
      screen.getAllByRole('listitem').map((item) => item.textContent),
    ).toEqual([
      'denied|failure||',
      'failed|failure|failure|',
      'refused|failure||',
      'success|success|ok|',
      'throttled|failure||',
      'actions:0',
    ])
  })

  it('answers a vocabulary override', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        getVocabulary: () =>
          Promise.resolve({
            actions: [
              { name: 'db.update', title: 'Update database', aliases: ['update'] },
            ],
            outcomes: [
              { name: 'success', title: 'Succeeded', kind: 'success', aliases: ['ok'] },
            ],
          }),
      }),
    )
    function Vocabulary() {
      const { data } = operations.useAuditVocabulary()
      return (
        <p>
          {data
            ? `${data.actions[0]?.name}:${data.actions[0]?.title}:${data.actions[0]?.aliases.join(',')}/${data.outcomes[0]?.title}`
            : 'loading'}
        </p>
      )
    }
    renderWithProviders(<Vocabulary />, { operations })
    expect(
      await screen.findByText('db.update:Update database:update/Succeeded'),
    ).toBeInTheDocument()
  })
})

describe('settingKeyRest', () => {
  it('strips the namespace prefix from the full key', () => {
    expect(settingKeyRest('mail.retry', 'mail')).toBe('retry')
  })

  it('splits by the known namespace, not the first dot', () => {
    expect(settingKeyRest('authn.session.timeout', 'authn.session')).toBe(
      'timeout',
    )
  })

  it('leaves a key that does not carry the namespace prefix unchanged', () => {
    expect(settingKeyRest('retry', 'mail')).toBe('retry')
  })
})

function settingFixture(key: string) {
  return {
    key,
    namespace: 'mail',
    type: 'int',
    title: '',
    description: '',
    control: '',
    options: [],
    domain: '',
    sensitive: false,
    default: '3',
    written: '',
    has_row: false,
    value: '3',
  }
}

function answer(): unknown {
  return {}
}

function AuthzReads() {
  const permissions = adminOperations.usePermissions()
  const roles = adminOperations.useRoles('acme')
  const grants = adminOperations.useGrants('acme', 'editor')
  const bindings = adminOperations.useBindings('acme')
  const accountBindings = adminOperations.useAccountBindings({
    tenant: 'acme',
    account: 'acc-1',
  })
  const settled = [permissions, roles, grants, bindings, accountBindings].every(
    (query) => query.isSuccess,
  )
  return <p>{settled ? 'ready' : 'loading'}</p>
}

function AuthzWrites() {
  const writeRole = adminOperations.useWriteRole()
  const removeRole = adminOperations.useRemoveRole()
  const grant = adminOperations.useGrantPermission()
  const revoke = adminOperations.useRevokePermission()
  const bind = adminOperations.useBindRole()
  const unbind = adminOperations.useUnbindRole()
  return (
    <>
      <button onClick={() => writeRole.mutate({ tenant: 'acme', role: 'editor', description: 'd' })}>writeRole</button>
      <button onClick={() => removeRole.mutate({ tenant: 'acme', role: 'editor' })}>removeRole</button>
      <button onClick={() => grant.mutate({ tenant: 'acme', role: 'editor', permission: 'deal:read' })}>grant</button>
      <button onClick={() => revoke.mutate({ tenant: 'acme', role: 'editor', permission: 'deal:read' })}>revoke</button>
      <button onClick={() => bind.mutate({ tenant: 'acme', account: 'acc-1', role: 'editor' })}>bind</button>
      <button onClick={() => unbind.mutate({ tenant: 'acme', account: 'acc-1', role: 'editor' })}>unbind</button>
    </>
  )
}

function AccountReads() {
  const accounts = adminOperations.useAccounts()
  const account = adminOperations.useAccount({ id: 'acc-1' })
  const factors = adminOperations.useAccountFactors({ id: 'acc-1' })
  const sessions = adminOperations.useAccountSessions({ id: 'acc-1' })
  const impersonations = adminOperations.useImpersonations({ tenant: 'acme' })
  const settled = [accounts, account, factors, sessions, impersonations].every(
    (query) => query.isSuccess,
  )
  return <p>{settled ? 'ready' : 'loading'}</p>
}

function AccountWrites() {
  const createAccount = adminOperations.useCreateAccount()
  const patchAccount = adminOperations.usePatchAccount()
  const setStatus = adminOperations.useSetAccountStatus()
  const setMFARequired = adminOperations.useSetMFARequired()
  const resetPassword = adminOperations.useResetPassword()
  const addIdentifier = adminOperations.useAddIdentifier()
  const del = adminOperations.useDeleteAccount()
  const removeIdentifier = adminOperations.useRemoveIdentifier()
  const resetMFA = adminOperations.useResetMFA()
  const revokeSessions = adminOperations.useRevokeAccountSessions()
  const revokeSession = adminOperations.useRevokeSession()
  const revokeImpersonation = adminOperations.useRevokeImpersonation()
  return (
    <>
      <button onClick={() => createAccount.mutate({ kind: 'user' })}>createAccount</button>
      <button onClick={() => patchAccount.mutate({ id: 'acc-1', display_name: 'X' })}>patchAccount</button>
      <button onClick={() => setStatus.mutate({ id: 'acc-1', status: 'disabled' })}>setStatus</button>
      <button onClick={() => setMFARequired.mutate({ id: 'acc-1', required: true })}>setMFARequired</button>
      <button onClick={() => resetPassword.mutate({ id: 'acc-1', password: 'p' })}>resetPassword</button>
      <button onClick={() => addIdentifier.mutate({ id: 'acc-1', kind: 'username', value: 'x' })}>addIdentifier</button>
      <button onClick={() => del.mutate({ id: 'acc-1' })}>del</button>
      <button onClick={() => removeIdentifier.mutate({ id: 'acc-1', identifier: 'ada@example.com' })}>removeIdentifier</button>
      <button onClick={() => resetMFA.mutate({ id: 'acc-1' })}>resetMFA</button>
      <button onClick={() => revokeSessions.mutate({ id: 'acc-1' })}>revokeSessions</button>
      <button onClick={() => revokeSession.mutate({ accountId: 'acc-1', sessionId: 'sess-1' })}>revokeSession</button>
      <button onClick={() => revokeImpersonation.mutate({ id: 'imp-1', tenant: 'acme' })}>revokeImpersonation</button>
    </>
  )
}

function TenantReads() {
  const invitations = adminOperations.useInvitations('acme')
  const members = adminOperations.useMembers('acme')
  const providers = adminOperations.useSsoProviders('acme')
  const provider = adminOperations.useSsoProvider({ tenant: 'acme', id: 'idp-1' })
  const settled = [invitations, members, providers, provider].every((query) => query.isSuccess)
  return <p>{settled ? 'ready' : 'loading'}</p>
}

function TenantWrites() {
  const issue = adminOperations.useIssueInvitation()
  const revoke = adminOperations.useRevokeInvitation()
  const resend = adminOperations.useResendInvitation()
  const writeMember = adminOperations.useWriteMember()
  const setMemberSsoExempt = adminOperations.useSetMemberSsoExempt()
  const removeMember = adminOperations.useRemoveMember()
  const createProvider = adminOperations.useCreateSsoProvider()
  const updateProvider = adminOperations.useUpdateSsoProvider()
  const claimDomain = adminOperations.useClaimSsoDomain()
  const deleteProvider = adminOperations.useDeleteSsoProvider()
  const removeDomain = adminOperations.useRemoveSsoDomain()
  const verifyDomain = adminOperations.useVerifySsoDomain()
  const refresh = adminOperations.useRefreshSsoMetadata()
  const reverify = adminOperations.useReverifySsoDomains()
  return (
    <>
      <button onClick={() => issue.mutate({ tenant: 'acme', email: 'a@b.co', expiresAt: undefined })}>issue</button>
      <button onClick={() => revoke.mutate({ tenant: 'acme', id: 'inv-1' })}>revokeInvite</button>
      <button onClick={() => resend.mutate({ tenant: 'acme', id: 'inv-1' })}>resendInvite</button>
      <button onClick={() => writeMember.mutate({ tenant: 'acme', account: 'acc-1', active: true, sso_exempt: false })}>writeMember</button>
      <button onClick={() => setMemberSsoExempt.mutate({ tenant: 'acme', account: 'acc-1', sso_exempt: true })}>setMemberSsoExempt</button>
      <button onClick={() => removeMember.mutate({ tenant: 'acme', account: 'acc-1' })}>removeMember</button>
      <button onClick={() => createProvider.mutate({ tenant: 'acme', protocol: 'oidc', name: 'n', provisioning: 'p' })}>createProvider</button>
      <button onClick={() => updateProvider.mutate({ id: 'idp-1', tenant: 'acme', protocol: 'oidc', name: 'n', provisioning: 'p' })}>updateProvider</button>
      <button onClick={() => claimDomain.mutate({ id: 'idp-1', tenant: 'acme', domain: 'acme.com' })}>claimDomain</button>
      <button onClick={() => deleteProvider.mutate({ id: 'idp-1', tenant: 'acme' })}>deleteProvider</button>
      <button onClick={() => removeDomain.mutate({ id: 'idp-1', tenant: 'acme', domain: 'acme.com' })}>removeDomain</button>
      <button onClick={() => verifyDomain.mutate({ id: 'idp-1', tenant: 'acme', domain: 'acme.com' })}>verifyDomain</button>
      <button onClick={() => refresh.mutate({ id: 'idp-1', tenant: 'acme' })}>refresh</button>
      <button onClick={() => reverify.mutate({ id: 'idp-1', tenant: 'acme' })}>reverify</button>
    </>
  )
}

function SmsSurface() {
  const templates = adminOperations.useSmsTemplates()
  const register = adminOperations.useRegisterSmsTemplate()
  const offer = adminOperations.useOfferSmsTemplate()
  const setEnabled = adminOperations.useSetSmsTemplateEnabled()
  const remove = adminOperations.useRemoveSmsTemplate()
  return (
    <>
      <p>{templates.isSuccess ? 'ready' : 'loading'}</p>
      <button onClick={() => register.mutate({ name: 'n', params: ['p'], codes: { 'zh-CN': '1' } })}>register</button>
      <button onClick={() => offer.mutate({ name: 'n', content: 'c', kind: 'k', locale: 'zh-CN', params: ['p'], remark: 'r' })}>offer</button>
      <button onClick={() => setEnabled.mutate({ name: 'n', enabled: false })}>setEnabled</button>
      <button onClick={() => remove.mutate({ name: 'n' })}>remove</button>
    </>
  )
}

describe('adminOperations administration surfaces', () => {
  it('drives the authorization read endpoints', async () => {
    const calls = bindAdminRequest(answer)
    renderWithProviders(<AuthzReads />, { operations: adminOperations })
    expect(await screen.findByText('ready')).toBeInTheDocument()
    for (const path of [
      '/api/v1/system/permissions',
      '/api/v1/system/tenants/acme/roles',
      '/api/v1/system/tenants/acme/roles/editor/grants',
      '/api/v1/system/tenants/acme/bindings',
      '/api/v1/system/tenants/acme/bindings/acc-1',
    ]) {
      expect(calls).toContainEqual({ method: 'GET', path })
    }
  })

  it('drives the authorization write endpoints', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest(answer)
    renderWithProviders(<AuthzWrites />, { operations: adminOperations })
    for (const name of ['writeRole', 'removeRole', 'grant', 'revoke', 'bind', 'unbind']) {
      await user.click(screen.getByRole('button', { name }))
    }
    await waitFor(() => {
      expect(calls).toContainEqual({ method: 'PUT', path: '/api/v1/system/tenants/acme/roles/editor' })
      expect(calls).toContainEqual({ method: 'DELETE', path: '/api/v1/system/tenants/acme/roles/editor' })
      expect(calls).toContainEqual({ method: 'PUT', path: '/api/v1/system/tenants/acme/roles/editor/grants/deal%3Aread' })
      expect(calls).toContainEqual({ method: 'DELETE', path: '/api/v1/system/tenants/acme/roles/editor/grants/deal%3Aread' })
      expect(calls).toContainEqual({ method: 'PUT', path: '/api/v1/system/tenants/acme/bindings/acc-1/editor' })
      expect(calls).toContainEqual({ method: 'DELETE', path: '/api/v1/system/tenants/acme/bindings/acc-1/editor' })
    })
  })

  it('drives the account, session and impersonation read endpoints', async () => {
    const calls = bindAdminRequest(answer)
    renderWithProviders(<AccountReads />, { operations: adminOperations })
    expect(await screen.findByText('ready')).toBeInTheDocument()
    for (const path of [
      '/api/v1/system/auth/accounts',
      '/api/v1/system/auth/accounts/acc-1',
      '/api/v1/system/auth/accounts/acc-1/factors',
      '/api/v1/system/auth/accounts/acc-1/sessions',
      '/api/v1/system/tenants/acme/impersonations',
    ]) {
      expect(calls.some((c) => c.method === 'GET' && c.path === path)).toBe(true)
    }
  })

  it('holds the impersonation record read while its caller disables it', async () => {
    const calls = bindAdminRequest(answer)
    function Held() {
      const impersonations = adminOperations.useImpersonations(
        { tenant: 'acme' },
        { enabled: false },
      )
      return <p>{impersonations.isPending ? 'held' : 'settled'}</p>
    }
    renderWithProviders(<Held />, { operations: adminOperations })
    expect(await screen.findByText('held')).toBeInTheDocument()
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0))
    })
    expect(
      calls.some(
        (call) =>
          call.method === 'GET' && call.path === '/api/v1/system/tenants/acme/impersonations',
      ),
    ).toBe(false)
  })

  it('drives the account, session and impersonation write endpoints', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest(answer)
    renderWithProviders(<AccountWrites />, { operations: adminOperations })
    for (const name of ['createAccount', 'patchAccount', 'setStatus', 'setMFARequired', 'resetPassword', 'addIdentifier', 'del', 'removeIdentifier', 'resetMFA', 'revokeSessions', 'revokeSession', 'revokeImpersonation']) {
      await user.click(screen.getByRole('button', { name }))
    }
    await waitFor(() => {
      expect(calls).toContainEqual({ method: 'POST', path: '/api/v1/system/auth/accounts' })
      expect(calls).toContainEqual({ method: 'PATCH', path: '/api/v1/system/auth/accounts/acc-1' })
      expect(calls).toContainEqual({ method: 'POST', path: '/api/v1/system/auth/accounts/acc-1/status' })
      expect(calls).toContainEqual({ method: 'POST', path: '/api/v1/system/auth/accounts/acc-1/mfa-required' })
      expect(calls).toContainEqual({ method: 'POST', path: '/api/v1/system/auth/accounts/acc-1/password' })
      expect(calls).toContainEqual({ method: 'POST', path: '/api/v1/system/auth/accounts/acc-1/identifiers' })
      expect(calls).toContainEqual({ method: 'DELETE', path: '/api/v1/system/auth/accounts/acc-1' })
      expect(calls).toContainEqual({ method: 'DELETE', path: '/api/v1/system/auth/accounts/acc-1/identifiers/ada%40example.com' })
      expect(calls).toContainEqual({ method: 'POST', path: '/api/v1/system/auth/accounts/acc-1/mfa-reset' })
      expect(calls).toContainEqual({ method: 'POST', path: '/api/v1/system/auth/accounts/acc-1/revoke-sessions' })
      expect(calls).toContainEqual({ method: 'DELETE', path: '/api/v1/system/auth/sessions/sess-1' })
      expect(calls).toContainEqual({ method: 'DELETE', path: '/api/v1/system/tenants/acme/impersonations/imp-1' })
    })
  })

  it('drives the invitation, membership and SSO read endpoints', async () => {
    const calls = bindAdminRequest(answer)
    renderWithProviders(<TenantReads />, { operations: adminOperations })
    expect(await screen.findByText('ready')).toBeInTheDocument()
    for (const path of [
      '/api/v1/tenants/acme/invitations',
      '/api/v1/tenants/acme/members',
      '/api/v1/tenants/acme/sso/providers',
      '/api/v1/tenants/acme/sso/providers/idp-1',
    ]) {
      expect(calls).toContainEqual({ method: 'GET', path })
    }
  })

  it('drives the invitation, membership and SSO write endpoints', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest(answer)
    renderWithProviders(<TenantWrites />, { operations: adminOperations })
    for (const name of ['issue', 'revokeInvite', 'resendInvite', 'writeMember', 'setMemberSsoExempt', 'removeMember', 'createProvider', 'updateProvider', 'claimDomain', 'deleteProvider', 'removeDomain', 'verifyDomain', 'refresh', 'reverify']) {
      await user.click(screen.getByRole('button', { name }))
    }
    await waitFor(() => {
      expect(calls).toContainEqual({ method: 'POST', path: '/api/v1/tenants/acme/invitations' })
      expect(calls).toContainEqual({ method: 'DELETE', path: '/api/v1/tenants/acme/invitations/inv-1' })
      expect(calls).toContainEqual({ method: 'POST', path: '/api/v1/tenants/acme/invitations/inv-1/resend' })
      expect(calls).toContainEqual({ method: 'PUT', path: '/api/v1/tenants/acme/members/acc-1' })
      expect(calls).toContainEqual({ method: 'PUT', path: '/api/v1/tenants/acme/members/acc-1/sso-exempt' })
      expect(calls).toContainEqual({ method: 'POST', path: '/api/v1/tenants/acme/sso/providers' })
      expect(calls).toContainEqual({ method: 'PUT', path: '/api/v1/tenants/acme/sso/providers/idp-1' })
      expect(calls).toContainEqual({ method: 'POST', path: '/api/v1/tenants/acme/sso/providers/idp-1/domains' })
      expect(calls).toContainEqual({ method: 'DELETE', path: '/api/v1/tenants/acme/members/acc-1' })
      expect(calls).toContainEqual({ method: 'DELETE', path: '/api/v1/tenants/acme/sso/providers/idp-1' })
      expect(calls).toContainEqual({ method: 'DELETE', path: '/api/v1/tenants/acme/sso/providers/idp-1/domains/acme.com' })
      expect(calls).toContainEqual({ method: 'POST', path: '/api/v1/tenants/acme/sso/providers/idp-1/domains/acme.com/verify' })
      expect(calls).toContainEqual({ method: 'POST', path: '/api/v1/tenants/acme/sso/providers/idp-1/metadata/refresh' })
      expect(calls).toContainEqual({ method: 'POST', path: '/api/v1/tenants/acme/sso/providers/idp-1/reverify-domains' })
    })
  })

  it('sends the issue role in the invitation issue body', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest(answer, { recordBody: true })
    function IssueWithRole() {
      const issue = adminOperations.useIssueInvitation()
      return (
        <button
          type="button"
          onClick={() =>
            issue.mutate({
              tenant: 'acme',
              email: 'a@b.co',
              expiresAt: undefined,
              role: 'tenant-operator',
            })
          }
        >
          issueWithRole
        </button>
      )
    }
    renderWithProviders(<IssueWithRole />, { operations: adminOperations })
    await user.click(screen.getByRole('button', { name: 'issueWithRole' }))
    await waitFor(() => {
      expect(calls).toContainEqual({
        method: 'POST',
        path: '/api/v1/tenants/acme/invitations',
        query: undefined,
        body: expect.objectContaining({ role: 'tenant-operator' }),
      })
    })
  })

  it('drives the SMS template endpoints', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest(answer)
    renderWithProviders(<SmsSurface />, { operations: adminOperations })
    await screen.findByText('ready')
    for (const name of ['register', 'offer', 'setEnabled', 'remove']) {
      await user.click(screen.getByRole('button', { name }))
    }
    await waitFor(() => {
      expect(calls).toContainEqual({ method: 'GET', path: '/api/v1/system/sms/templates' })
      expect(calls).toContainEqual({ method: 'POST', path: '/api/v1/system/sms/templates' })
      expect(calls).toContainEqual({ method: 'POST', path: '/api/v1/system/sms/templates/submissions' })
      expect(calls).toContainEqual({ method: 'POST', path: '/api/v1/system/sms/templates/n/enabled' })
      expect(calls).toContainEqual({ method: 'DELETE', path: '/api/v1/system/sms/templates/n' })
    })
  })
})

describe('adminOperations write invalidation', () => {
  it('re-reads every account-binding query under the tenant after a role removal', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest(answer)
    function Probe() {
      const roles = adminOperations.useRoles('acme')
      const grants = adminOperations.useGrants('acme', 'editor')
      const bindings = adminOperations.useBindings('acme')
      const own = adminOperations.useAccountBindings({
        tenant: 'acme',
        account: 'acc-1',
      })
      const foreign = adminOperations.useAccountBindings({
        tenant: 'other',
        account: 'acc-1',
      })
      const removeRole = adminOperations.useRemoveRole()
      const settled = [roles, grants, bindings, own, foreign].every(
        (query) => query.isSuccess,
      )
      return (
        <>
          <p>{settled ? 'ready' : 'loading'}</p>
          <button
            type="button"
            onClick={() =>
              removeRole.mutate({ tenant: 'acme', role: 'editor' })
            }
          >
            removeRole
          </button>
        </>
      )
    }
    renderWithProviders(<Probe />, { operations: adminOperations })
    await screen.findByText('ready')
    const reads = (path: string): number =>
      calls.filter((call) => call.method === 'GET' && call.path === path).length
    const paths = {
      roles: '/api/v1/system/tenants/acme/roles',
      grants: '/api/v1/system/tenants/acme/roles/editor/grants',
      bindings: '/api/v1/system/tenants/acme/bindings',
      accountBindings: '/api/v1/system/tenants/acme/bindings/acc-1',
      otherTenant: '/api/v1/system/tenants/other/bindings/acc-1',
    }
    for (const path of Object.values(paths)) {
      expect(reads(path)).toBe(1)
    }
    await user.click(screen.getByRole('button', { name: 'removeRole' }))
    await waitFor(() => {
      for (const path of [
        paths.roles,
        paths.grants,
        paths.bindings,
        paths.accountBindings,
      ]) {
        expect(reads(path)).toBeGreaterThan(1)
      }
    })
    expect(reads(paths.otherTenant)).toBe(1)
  })

  it('re-reads the search page after an identifier removal, symmetric with adding one', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest(answer)
    function Probe() {
      const accounts = adminOperations.useAccounts({
        identifier_prefix: 'ada',
        identifier_kind: 'email',
      })
      const account = adminOperations.useAccount({ id: 'acc-1' })
      const removeIdentifier = adminOperations.useRemoveIdentifier()
      const settled = accounts.isSuccess && account.isSuccess
      return (
        <>
          <p>{settled ? 'ready' : 'loading'}</p>
          <button
            type="button"
            onClick={() =>
              removeIdentifier.mutate({
                id: 'acc-1',
                identifier: 'ada@example.com',
              })
            }
          >
            removeIdentifier
          </button>
        </>
      )
    }
    renderWithProviders(<Probe />, { operations: adminOperations })
    await screen.findByText('ready')
    const reads = (path: string): number =>
      calls.filter((call) => call.method === 'GET' && call.path === path).length
    expect(reads('/api/v1/system/auth/accounts')).toBe(1)
    expect(reads('/api/v1/system/auth/accounts/acc-1')).toBe(1)
    await user.click(screen.getByRole('button', { name: 'removeIdentifier' }))
    await waitFor(() => {
      expect(reads('/api/v1/system/auth/accounts')).toBeGreaterThan(1)
      expect(reads('/api/v1/system/auth/accounts/acc-1')).toBeGreaterThan(1)
    })
  })

  it('re-reads the account sessions when a status write disables it', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest(answer)
    function Probe() {
      const sessions = adminOperations.useAccountSessions({ id: 'acc-1' })
      const otherSessions = adminOperations.useAccountSessions({
        id: 'acc-2',
      })
      const setStatus = adminOperations.useSetAccountStatus()
      const settled = sessions.isSuccess && otherSessions.isSuccess
      return (
        <>
          <p>{settled ? 'ready' : 'loading'}</p>
          <button
            type="button"
            onClick={() =>
              setStatus.mutate({ id: 'acc-1', status: 'disabled' })
            }
          >
            disable
          </button>
        </>
      )
    }
    renderWithProviders(<Probe />, { operations: adminOperations })
    await screen.findByText('ready')
    const reads = (path: string): number =>
      calls.filter((call) => call.method === 'GET' && call.path === path).length
    expect(reads('/api/v1/system/auth/accounts/acc-1/sessions')).toBe(1)
    expect(reads('/api/v1/system/auth/accounts/acc-2/sessions')).toBe(1)
    await user.click(screen.getByRole('button', { name: 'disable' }))
    await waitFor(() => {
      expect(reads('/api/v1/system/auth/accounts/acc-1/sessions')).toBeGreaterThan(1)
    })
    expect(reads('/api/v1/system/auth/accounts/acc-2/sessions')).toBe(1)
  })

  it('leaves the sessions read alone when a status write re-enables the account', async () => {
    // Fake timers advance past a retry-scale delay, flushing invalidations scheduled for a later tick.
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      const user = userEvent.setup({
        advanceTimers: vi.advanceTimersByTimeAsync,
      })
      const calls = bindAdminRequest(answer)
      function Probe() {
        const [settled, setSettled] = useState(false)
        const sessions = adminOperations.useAccountSessions({ id: 'acc-1' })
        const setStatus = adminOperations.useSetAccountStatus()
        return (
          <>
            <p>{sessions.isSuccess ? (settled ? 'settled' : 'ready') : 'loading'}</p>
            <button
              type="button"
              onClick={() =>
                setStatus.mutate(
                  { id: 'acc-1', status: 'active' },
                  { onSuccess: () => setSettled(true) },
                )
              }
            >
              enable
            </button>
          </>
        )
      }
      const { queryClient } = renderWithProviders(<Probe />, {
        operations: adminOperations,
      })
      await screen.findByText('ready')
      const reads = (): number =>
        calls.filter(
          (call) =>
            call.method === 'GET' &&
            call.path === '/api/v1/system/auth/accounts/acc-1/sessions',
        ).length
      expect(reads()).toBe(1)
      await user.click(screen.getByRole('button', { name: 'enable' }))
      await screen.findByText('settled')
      await act(async () => {
        await vi.advanceTimersByTimeAsync(2_000)
      })
      await waitFor(() => {
        expect(queryClient.isFetching()).toBe(0)
        expect(
          queryClient.getQueryState(
            getAuthnAdminAccountsSessionsQueryKey('acc-1'),
          )?.fetchStatus,
        ).toBe('idle')
      })
      expect(reads()).toBe(1)
    } finally {
      await restoreRealTimers()
    }
  })

  it('re-reads the account sessions after an MFA reset, which revokes them', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest(answer)
    function Probe() {
      const factors = adminOperations.useAccountFactors({ id: 'acc-1' })
      const sessions = adminOperations.useAccountSessions({ id: 'acc-1' })
      const otherSessions = adminOperations.useAccountSessions({
        id: 'acc-2',
      })
      const resetMFA = adminOperations.useResetMFA()
      const settled =
        factors.isSuccess && sessions.isSuccess && otherSessions.isSuccess
      return (
        <>
          <p>{settled ? 'ready' : 'loading'}</p>
          <button
            type="button"
            onClick={() => resetMFA.mutate({ id: 'acc-1' })}
          >
            resetMFA
          </button>
        </>
      )
    }
    renderWithProviders(<Probe />, { operations: adminOperations })
    await screen.findByText('ready')
    const reads = (path: string): number =>
      calls.filter((call) => call.method === 'GET' && call.path === path).length
    expect(reads('/api/v1/system/auth/accounts/acc-1/factors')).toBe(1)
    expect(reads('/api/v1/system/auth/accounts/acc-1/sessions')).toBe(1)
    expect(reads('/api/v1/system/auth/accounts/acc-2/sessions')).toBe(1)
    await user.click(screen.getByRole('button', { name: 'resetMFA' }))
    await waitFor(() => {
      expect(reads('/api/v1/system/auth/accounts/acc-1/factors')).toBeGreaterThan(1)
      expect(reads('/api/v1/system/auth/accounts/acc-1/sessions')).toBeGreaterThan(1)
    })
    expect(reads('/api/v1/system/auth/accounts/acc-2/sessions')).toBe(1)
  })
})

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((settle) => {
    resolve = settle
  })
  return { promise, resolve }
}

function memberRow(overrides: Partial<AdminMember> = {}): AdminMember {
  return {
    tenant: 'acme',
    account: 'acc-1',
    display_name: 'Ada Lovelace',
    username: 'ada',
    active: true,
    joined_at: '2026-01-01T00:00:00Z',
    roles: [],
    source: 'admin',
    sso_exempt: false,
    ...overrides,
  }
}

function invitationRow(
  overrides: Partial<AdminInvitation> = {},
): AdminInvitation {
  return {
    tenant: 'acme',
    id: 'inv-1',
    email: 'ada@example.com',
    status: 'pending',
    state: 'pending',
    invited_by: 'staff-1',
    expires_at: '2099-01-01T00:00:00Z',
    accepted_at: null,
    created_at: '2026-01-01T00:00:00Z',
    revoked_at: null,
    last_sent_at: '2026-01-01T00:00:00Z',
    send_count: 1,
    ...overrides,
  }
}

function pagerWrapper(queryClient: QueryClient) {
  return function Wrapper({ children }: { readonly children: ReactNode }) {
    return (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    )
  }
}

function freshQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
}

describe('the platform member and invitation reads keep a page within one tenant', () => {
  it('keeps the previous page while the next page of the same tenant reads', async () => {
    const nextMembers = deferred<AdminMemberPage>()
    const nextInvitations = deferred<AdminInvitationPage>()
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/tenants/acme/members') {
        return call.query?.after === undefined
          ? { members: [memberRow()], next_cursor: 'members-2' }
          : nextMembers.promise
      }
      if (call.path === '/api/v1/tenants/acme/invitations') {
        return call.query?.after === undefined
          ? { invitations: [invitationRow()], next_cursor: 'invitations-2' }
          : nextInvitations.promise
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    const { result, rerender } = renderHook(
      ({ after }: { readonly after: string | undefined }) => ({
        members: adminOperations.useMembers(
          'acme',
          after === undefined ? undefined : { after },
        ),
        invitations: adminOperations.useInvitations(
          'acme',
          after === undefined ? undefined : { after },
        ),
      }),
      {
        initialProps: { after: undefined as string | undefined },
        wrapper: pagerWrapper(freshQueryClient()),
      },
    )
    await waitFor(() => {
      expect(result.current.members.data).toBeDefined()
      expect(result.current.invitations.data).toBeDefined()
    })
    const previousMembers = result.current.members.data
    const previousInvitations = result.current.invitations.data

    rerender({ after: 'next-page' })
    await waitFor(() => {
      expect(calls.some((call) => call.query?.after === 'next-page')).toBe(true)
    })
    expect(result.current.members.data).toEqual(previousMembers)
    expect(result.current.members.isPlaceholderData).toBe(true)
    expect(result.current.invitations.data).toEqual(previousInvitations)
    expect(result.current.invitations.isPlaceholderData).toBe(true)

    await act(async () => {
      nextMembers.resolve({
        members: [memberRow({ account: 'acc-2' })],
        next_cursor: '',
      })
      nextInvitations.resolve({ invitations: [], next_cursor: '' })
    })
  })

  it('drops the previous tenant page while the switched tenant reads', async () => {
    const globexMembers = deferred<AdminMemberPage>()
    const globexInvitations = deferred<AdminInvitationPage>()
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/tenants/acme/members') {
        return { members: [memberRow()], next_cursor: '' }
      }
      if (call.path === '/api/v1/tenants/acme/invitations') {
        return { invitations: [invitationRow()], next_cursor: '' }
      }
      if (call.path === '/api/v1/tenants/globex/members') {
        return globexMembers.promise
      }
      if (call.path === '/api/v1/tenants/globex/invitations') {
        return globexInvitations.promise
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    const { result, rerender } = renderHook(
      ({ tenant }: { readonly tenant: string }) => ({
        members: adminOperations.useMembers(tenant),
        invitations: adminOperations.useInvitations(tenant),
      }),
      {
        initialProps: { tenant: 'acme' },
        wrapper: pagerWrapper(freshQueryClient()),
      },
    )
    await waitFor(() => {
      expect(result.current.members.data).toBeDefined()
      expect(result.current.invitations.data).toBeDefined()
    })

    rerender({ tenant: 'globex' })
    await waitFor(() => {
      expect(
        calls.some((call) => call.path === '/api/v1/tenants/globex/members'),
      ).toBe(true)
      expect(
        calls.some((call) => call.path === '/api/v1/tenants/globex/invitations'),
      ).toBe(true)
    })
    expect(result.current.members.data).toBeUndefined()
    expect(result.current.members.isPlaceholderData).toBe(false)
    expect(result.current.invitations.data).toBeUndefined()
    expect(result.current.invitations.isPlaceholderData).toBe(false)

    await act(async () => {
      globexMembers.resolve({ members: [], next_cursor: '' })
      globexInvitations.resolve({ invitations: [], next_cursor: '' })
    })
  })
})

describe('the impersonation record read returns one page and keeps it within one tenant', () => {
  function impersonationRow(
    overrides: Partial<AdminImpersonation> = {},
  ): AdminImpersonation {
    return {
      id: 'imp-1',
      actor: 'staff-1',
      target: 'acc-1',
      tenant: 'acme',
      session_id: 'sess-1',
      started_at: '2026-10-15T12:00:00Z',
      ends_at: '2026-10-15T13:00:00Z',
      ended_at: null,
      ...overrides,
    }
  }

  it('sends the page size and cursor and returns the page envelope', async () => {
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/system/tenants/acme/impersonations') {
        return {
          impersonations: [impersonationRow()],
          next_cursor: 'c2',
        }
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    const { result } = renderHook(
      () =>
        adminOperations.useImpersonations({
          tenant: 'acme',
          limit: 25,
          after: 'c1',
        }),
      { wrapper: pagerWrapper(freshQueryClient()) },
    )
    await waitFor(() => expect(result.current.data).toBeDefined())
    expect(calls).toContainEqual({
      method: 'GET',
      path: '/api/v1/system/tenants/acme/impersonations',
      query: { limit: 25, after: 'c1' },
    })
    expect(result.current.data?.impersonations).toEqual([impersonationRow()])
    expect(result.current.data?.next_cursor).toBe('c2')
  })

  it('keeps the previous page while the next page of the same tenant reads, and drops it when the tenant changes', async () => {
    const nextPage = deferred<AdminImpersonationPage>()
    const switchedTenant = deferred<AdminImpersonationPage>()
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/system/tenants/acme/impersonations') {
        return call.query?.after === undefined
          ? { impersonations: [impersonationRow()], next_cursor: 'c1' }
          : nextPage.promise
      }
      if (call.path === '/api/v1/system/tenants/globex/impersonations') {
        return switchedTenant.promise
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    const { result, rerender } = renderHook(
      ({
        tenant,
        after,
      }: {
        readonly tenant: string
        readonly after: string | undefined
      }) =>
        adminOperations.useImpersonations(
          after === undefined
            ? { tenant, limit: 25 }
            : { tenant, limit: 25, after },
        ),
      {
        initialProps: { tenant: 'acme', after: undefined as string | undefined },
        wrapper: pagerWrapper(freshQueryClient()),
      },
    )
    await waitFor(() => expect(result.current.data).toBeDefined())
    const previousPage = result.current.data

    rerender({ tenant: 'acme', after: 'c1' })
    await waitFor(() => {
      expect(calls.some((call) => call.query?.after === 'c1')).toBe(true)
    })
    expect(result.current.data).toEqual(previousPage)
    expect(result.current.isPlaceholderData).toBe(true)

    rerender({ tenant: 'globex', after: undefined })
    await waitFor(() => {
      expect(
        calls.some(
          (call) =>
            call.path === '/api/v1/system/tenants/globex/impersonations',
        ),
      ).toBe(true)
    })
    expect(result.current.data).toBeUndefined()
    expect(result.current.isPlaceholderData).toBe(false)

    await act(async () => {
      nextPage.resolve({ impersonations: [], next_cursor: '' })
      switchedTenant.resolve({ impersonations: [], next_cursor: '' })
    })
  })
})

describe('the service-account members of the platform operations', () => {
  const SERVICE_ACCOUNT = {
    id: 'sa-1',
    tenant: 'system',
    display_name: 'Build agent',
    status: 'active' as const,
    created_at: '2026-10-15T12:00:00Z',
  }

  function freshQueryClient(): QueryClient {
    return new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    })
  }

  function clientWrapper(client: QueryClient) {
    return function Wrapper({ children }: { readonly children: ReactNode }) {
      return (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      )
    }
  }

  it('addresses only the platform service-account routes and reads nothing for an undefined id', async () => {
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/system/auth/service-accounts') {
        return { entries: [SERVICE_ACCOUNT], next_cursor: '' }
      }
      if (call.path === '/api/v1/system/auth/service-accounts/sa-1') {
        return SERVICE_ACCOUNT
      }
      if (
        call.path === '/api/v1/system/auth/service-accounts/sa-1/secrets'
      ) {
        return { entries: [] }
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    function Probe() {
      const accounts = adminOperations.useServiceAccounts({ limit: 100 })
      const account = adminOperations.useServiceAccount('sa-1')
      const secrets = adminOperations.useServiceSecrets('sa-1')
      return (
        <p>
          {accounts.isSuccess && account.isSuccess && secrets.isSuccess
            ? 'settled'
            : 'loading'}
        </p>
      )
    }
    const { unmount } = renderWithProviders(<Probe />, {
      operations: adminOperations,
    })
    expect(await screen.findByText('settled')).toBeInTheDocument()
    expect(calls).toEqual([
      {
        method: 'GET',
        path: '/api/v1/system/auth/service-accounts',
        query: { limit: 100 },
      },
      { method: 'GET', path: '/api/v1/system/auth/service-accounts/sa-1' },
      {
        method: 'GET',
        path: '/api/v1/system/auth/service-accounts/sa-1/secrets',
      },
    ])
    unmount()

    const idleCalls = bindAdminRequest(() => {
      throw new Error('no request expected')
    })
    function Idle() {
      adminOperations.useServiceAccount(undefined)
      adminOperations.useServiceSecrets(undefined)
      return <p>idle</p>
    }
    renderWithProviders(<Idle />, { operations: adminOperations })
    await new Promise((resolve) => setTimeout(resolve, 20))
    expect(idleCalls).toEqual([])
  })

  it('writes each service-account mutation to the platform route', async () => {
    const calls = bindAdminRequest(
      (call) => {
        if (call.method === 'POST' && call.path === '/api/v1/system/auth/service-accounts') {
          return SERVICE_ACCOUNT
        }
        if (call.method === 'PATCH' && call.path === '/api/v1/system/auth/service-accounts/sa-1') {
          return SERVICE_ACCOUNT
        }
        if (call.method === 'POST' && call.path === '/api/v1/system/auth/service-accounts/sa-1/status') {
          return SERVICE_ACCOUNT
        }
        if (call.method === 'DELETE' && call.path === '/api/v1/system/auth/service-accounts/sa-1') {
          return undefined
        }
        if (call.method === 'POST' && call.path === '/api/v1/system/auth/service-accounts/sa-1/secrets') {
          return { ...SERVICE_ACCOUNT, id: 'secret-1', label: 'ci', created_at: '2026-10-15T12:00:00Z', expires_at: null, last_used_at: null, status: 'active', secret: 'one-time' }
        }
        if (call.method === 'DELETE' && call.path === '/api/v1/system/auth/service-accounts/sa-1/secrets/secret-1') {
          return undefined
        }
        throw new Error(`unexpected request: ${call.method} ${call.path}`)
      },
      { recordBody: true },
    )
    const { result } = renderHook(
      () => ({
        create: adminOperations.useCreateServiceAccount(),
        patch: adminOperations.usePatchServiceAccount(),
        status: adminOperations.useSetServiceAccountStatus(),
        remove: adminOperations.useDeleteServiceAccount(),
        issue: adminOperations.useCreateServiceSecret(),
        revoke: adminOperations.useRevokeServiceSecret(),
      }),
      { wrapper: clientWrapper(freshQueryClient()) },
    )
    await act(async () => {
      await result.current.create.mutateAsync({ display_name: 'Build agent' })
      await result.current.patch.mutateAsync({
        id: 'sa-1',
        display_name: 'Renamed',
      })
      await result.current.status.mutateAsync({
        id: 'sa-1',
        status: 'disabled',
      })
      await result.current.remove.mutateAsync({ id: 'sa-1' })
      await result.current.issue.mutateAsync({
        id: 'sa-1',
        label: 'ci',
        expires_at: '2027-01-01T00:00:00Z',
      })
      await result.current.revoke.mutateAsync({ id: 'sa-1', secret: 'secret-1' })
    })
    expect(calls).toEqual([
      {
        method: 'POST',
        path: '/api/v1/system/auth/service-accounts',
        query: undefined,
        body: { display_name: 'Build agent' },
      },
      {
        method: 'PATCH',
        path: '/api/v1/system/auth/service-accounts/sa-1',
        query: undefined,
        body: { display_name: 'Renamed' },
      },
      {
        method: 'POST',
        path: '/api/v1/system/auth/service-accounts/sa-1/status',
        query: undefined,
        body: { status: 'disabled' },
      },
      {
        method: 'DELETE',
        path: '/api/v1/system/auth/service-accounts/sa-1',
        query: undefined,
        body: undefined,
      },
      {
        method: 'POST',
        path: '/api/v1/system/auth/service-accounts/sa-1/secrets',
        query: undefined,
        body: { label: 'ci', expires_at: '2027-01-01T00:00:00Z' },
      },
      {
        method: 'DELETE',
        path: '/api/v1/system/auth/service-accounts/sa-1/secrets/secret-1',
        query: undefined,
        body: undefined,
      },
    ])
  })

  it('invalidates exactly the reads each service-account write leaves stale', async () => {
    bindAdminRequest((call) => {
      if (call.method === 'GET') {
        throw new Error(`unexpected read: ${call.path}`)
      }
      if (call.method === 'POST' && call.path.endsWith('/secrets')) {
        return { id: 'secret-1', label: 'ci', secret: 'one-time', created_at: '2026-10-15T12:00:00Z', expires_at: null, last_used_at: null, status: 'active' }
      }
      if (call.method === 'POST' || call.method === 'PATCH') {
        return SERVICE_ACCOUNT
      }
      return undefined
    })
    const client = freshQueryClient()
    const listKey = getAuthnServiceaccountAccountsListQueryKey({ limit: 100 })
    const detailKey = getAuthnServiceaccountAccountsGetQueryKey('sa-1')
    const otherDetailKey = getAuthnServiceaccountAccountsGetQueryKey('sa-2')
    const secretsKey = getAuthnServiceaccountAccountsSecretsListQueryKey('sa-1')
    const otherSecretsKey = getAuthnServiceaccountAccountsSecretsListQueryKey('sa-2')
    const seed = () => {
      client.setQueryData(listKey, { entries: [], next_cursor: '' })
      client.setQueryData(detailKey, SERVICE_ACCOUNT)
      client.setQueryData(otherDetailKey, { ...SERVICE_ACCOUNT, id: 'sa-2' })
      client.setQueryData(secretsKey, { entries: [] })
      client.setQueryData(otherSecretsKey, { entries: [] })
    }
    const state = (key: readonly unknown[]) => client.getQueryState(key)
    const fresh = () => {
      client.clear()
      seed()
    }
    const hooks = () =>
      renderHook(
        () => ({
          create: adminOperations.useCreateServiceAccount(),
          patch: adminOperations.usePatchServiceAccount(),
          status: adminOperations.useSetServiceAccountStatus(),
          remove: adminOperations.useDeleteServiceAccount(),
          issue: adminOperations.useCreateServiceSecret(),
          revoke: adminOperations.useRevokeServiceSecret(),
        }),
        { wrapper: clientWrapper(client) },
      )

    fresh()
    let current = hooks()
    await act(async () => {
      await current.result.current.create.mutateAsync({ display_name: 'New' })
    })
    expect(state(listKey)?.isInvalidated).toBe(true)
    expect(state(detailKey)?.isInvalidated).toBe(false)
    expect(state(secretsKey)?.isInvalidated).toBe(false)
    current.unmount()

    for (const write of [
      () =>
        current.result.current.patch.mutateAsync({
          id: 'sa-1',
          display_name: 'Renamed',
        }),
      () =>
        current.result.current.status.mutateAsync({
          id: 'sa-1',
          status: 'disabled',
        }),
    ]) {
      fresh()
      current = hooks()
      await act(async () => {
        await write()
      })
      expect(state(listKey)?.isInvalidated).toBe(true)
      expect(state(detailKey)?.isInvalidated).toBe(true)
      expect(state(otherDetailKey)?.isInvalidated).toBe(false)
      expect(state(secretsKey)?.isInvalidated).toBe(false)
      current.unmount()
    }

    fresh()
    current = hooks()
    await act(async () => {
      await current.result.current.remove.mutateAsync({ id: 'sa-1' })
    })
    expect(state(listKey)?.isInvalidated).toBe(true)
    expect(state(detailKey)).toBeUndefined()
    expect(state(secretsKey)).toBeUndefined()
    expect(state(otherDetailKey)?.isInvalidated).toBe(false)
    expect(state(otherSecretsKey)?.isInvalidated).toBe(false)
    current.unmount()

    for (const write of [
      () => current.result.current.issue.mutateAsync({ id: 'sa-1', label: 'ci' }),
      () =>
        current.result.current.revoke.mutateAsync({
          id: 'sa-1',
          secret: 'secret-1',
        }),
    ]) {
      fresh()
      current = hooks()
      await act(async () => {
        await write()
      })
      expect(state(secretsKey)?.isInvalidated).toBe(true)
      expect(state(otherSecretsKey)?.isInvalidated).toBe(false)
      expect(state(listKey)?.isInvalidated).toBe(false)
      expect(state(detailKey)?.isInvalidated).toBe(false)
      current.unmount()
    }
  })

  it('writes the patch and status response views into the cached detail before refetching', async () => {
    const renamed = { ...SERVICE_ACCOUNT, display_name: 'Renamed' }
    const disabled = { ...SERVICE_ACCOUNT, status: 'disabled' as const }
    bindAdminRequest((call) => {
      if (
        call.method === 'PATCH' &&
        call.path === '/api/v1/system/auth/service-accounts/sa-1'
      ) {
        return renamed
      }
      if (
        call.method === 'POST' &&
        call.path === '/api/v1/system/auth/service-accounts/sa-1/status'
      ) {
        return disabled
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    const client = freshQueryClient()
    const detailKey = getAuthnServiceaccountAccountsGetQueryKey('sa-1')
    const hooks = () =>
      renderHook(
        () => ({
          patch: adminOperations.usePatchServiceAccount(),
          status: adminOperations.useSetServiceAccountStatus(),
        }),
        { wrapper: clientWrapper(client) },
      )

    client.setQueryData(detailKey, SERVICE_ACCOUNT)
    let current = hooks()
    await act(async () => {
      await current.result.current.patch.mutateAsync({
        id: 'sa-1',
        display_name: 'Renamed',
      })
    })
    expect(client.getQueryData(detailKey)).toEqual(renamed)
    current.unmount()

    client.clear()
    client.setQueryData(detailKey, SERVICE_ACCOUNT)
    current = hooks()
    await act(async () => {
      await current.result.current.status.mutateAsync({
        id: 'sa-1',
        status: 'disabled',
      })
    })
    expect(client.getQueryData(detailKey)).toEqual(disabled)
    current.unmount()
  })
})


describe('service-account issue mutation cache lifetime', () => {
  it('leaves no issued secret value in the mutation cache after the observer unmounts', async () => {
    const secret = 'spd_cs_PROBE_VALUE'
    bindAdminRequest((call) => {
      if (
        call.method === 'POST' &&
        call.path === '/api/v1/system/auth/service-accounts/sa-1/secrets'
      ) {
        return serviceSecretFixture({ label: 'ci', secret })
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    })
    const { result, unmount } = renderHook(
      () => adminOperations.useCreateServiceSecret(),
      {
        wrapper: ({ children }: { readonly children: ReactNode }) => (
          <QueryClientProvider client={client}>{children}</QueryClientProvider>
        ),
      },
    )
    await act(async () => {
      await result.current.mutateAsync({ id: 'sa-1', label: 'ci' })
    })
    unmount()
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 50))
    })
    const states = client
      .getMutationCache()
      .getAll()
      .map((mutation) => JSON.stringify(mutation.state.data ?? null))
    expect(states.join(' ')).not.toContain(secret)
  })
})
