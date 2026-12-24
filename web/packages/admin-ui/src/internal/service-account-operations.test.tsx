import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { act, renderHook, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { adminOperations } from '../operations.js'
import { useServiceAccountOperations } from './service-account-operations.js'
import { bindAdminRequest } from '../../test-utils/request-rig.js'

const TENANT = 'acme'

const SERVICE_ACCOUNT = {
  id: 'sa-1',
  tenant: TENANT,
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
    return <QueryClientProvider client={client}>{children}</QueryClientProvider>
  }
}

describe('useServiceAccountOperations', () => {
  it('returns the platform operations when no tenant is given', () => {
    const { result } = renderHook(() => useServiceAccountOperations(undefined))
    expect(result.current.useServiceAccounts).toBe(
      adminOperations.useServiceAccounts,
    )
    expect(result.current.useServiceAccount).toBe(
      adminOperations.useServiceAccount,
    )
    expect(result.current.useCreateServiceAccount).toBe(
      adminOperations.useCreateServiceAccount,
    )
    expect(result.current.usePatchServiceAccount).toBe(
      adminOperations.usePatchServiceAccount,
    )
    expect(result.current.useSetServiceAccountStatus).toBe(
      adminOperations.useSetServiceAccountStatus,
    )
    expect(result.current.useDeleteServiceAccount).toBe(
      adminOperations.useDeleteServiceAccount,
    )
    expect(result.current.useServiceSecrets).toBe(
      adminOperations.useServiceSecrets,
    )
    expect(result.current.useCreateServiceSecret).toBe(
      adminOperations.useCreateServiceSecret,
    )
    expect(result.current.useRevokeServiceSecret).toBe(
      adminOperations.useRevokeServiceSecret,
    )
  })

  it('binds the organization members to the tenant in tenant mode', async () => {
    const calls = bindAdminRequest(
      (call) => {
        if (
          call.method === 'GET' &&
          call.path === `/api/v1/tenants/${TENANT}/service-accounts`
        ) {
          return { entries: [SERVICE_ACCOUNT], next_cursor: '' }
        }
        if (
          call.method === 'GET' &&
          call.path === `/api/v1/tenants/${TENANT}/service-accounts/sa-1`
        ) {
          return SERVICE_ACCOUNT
        }
        if (
          call.method === 'GET' &&
          call.path === `/api/v1/tenants/${TENANT}/service-accounts/sa-1/secrets`
        ) {
          return { entries: [] }
        }
        if (call.method === 'POST' && call.path.endsWith('/service-accounts')) {
          return SERVICE_ACCOUNT
        }
        if (call.method === 'POST' && call.path.endsWith('/status')) {
          return SERVICE_ACCOUNT
        }
        if (call.method === 'PATCH') {
          return SERVICE_ACCOUNT
        }
        if (call.method === 'POST' && call.path.endsWith('/secrets')) {
          return { ...SERVICE_ACCOUNT, id: 'secret-1', label: 'ci', created_at: '2026-10-15T12:00:00Z', expires_at: null, last_used_at: null, status: 'active', secret: 'one-time' }
        }
        return undefined
      },
      { recordBody: true },
    )
    const client = freshQueryClient()
    const { result } = renderHook(
      () => {
        const operations = useServiceAccountOperations(TENANT)
        return {
          operations,
          accounts: operations.useServiceAccounts({ limit: 100 }),
          account: operations.useServiceAccount('sa-1'),
          secrets: operations.useServiceSecrets('sa-1'),
          create: operations.useCreateServiceAccount(),
          patch: operations.usePatchServiceAccount(),
          status: operations.useSetServiceAccountStatus(),
          remove: operations.useDeleteServiceAccount(),
          issue: operations.useCreateServiceSecret(),
          revoke: operations.useRevokeServiceSecret(),
        }
      },
      { wrapper: clientWrapper(client) },
    )
    await waitFor(() => {
      expect(result.current.accounts.isSuccess).toBe(true)
      expect(result.current.account.isSuccess).toBe(true)
      expect(result.current.secrets.isSuccess).toBe(true)
    })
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
      await result.current.revoke.mutateAsync({
        id: 'sa-1',
        secret: 'secret-1',
      })
    })
    for (const call of calls) {
      expect(call.path.startsWith(`/api/v1/tenants/${TENANT}/`)).toBe(true)
      expect(call.path.startsWith('/api/v1/system')).toBe(false)
    }
    expect(calls).toContainEqual({
      method: 'POST',
      path: `/api/v1/tenants/${TENANT}/service-accounts`,
      query: undefined,
      body: { display_name: 'Build agent' },
    })
    expect(calls).toContainEqual({
      method: 'PATCH',
      path: `/api/v1/tenants/${TENANT}/service-accounts/sa-1`,
      query: undefined,
      body: { display_name: 'Renamed' },
    })
    expect(calls).toContainEqual({
      method: 'POST',
      path: `/api/v1/tenants/${TENANT}/service-accounts/sa-1/status`,
      query: undefined,
      body: { status: 'disabled' },
    })
    expect(calls).toContainEqual({
      method: 'DELETE',
      path: `/api/v1/tenants/${TENANT}/service-accounts/sa-1`,
      query: undefined,
      body: undefined,
    })
    expect(calls).toContainEqual({
      method: 'POST',
      path: `/api/v1/tenants/${TENANT}/service-accounts/sa-1/secrets`,
      query: undefined,
      body: { label: 'ci', expires_at: '2027-01-01T00:00:00Z' },
    })
    expect(calls).toContainEqual({
      method: 'DELETE',
      path: `/api/v1/tenants/${TENANT}/service-accounts/sa-1/secrets/secret-1`,
      query: undefined,
      body: undefined,
    })
  })

  it('uses the platform routes when the tenant is absent', async () => {
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/system/auth/service-accounts') {
        return { entries: [], next_cursor: '' }
      }
      if (call.path === '/api/v1/system/auth/service-accounts/sa-1') {
        return { ...SERVICE_ACCOUNT, tenant: 'system' }
      }
      if (
        call.path === '/api/v1/system/auth/service-accounts/sa-1/secrets'
      ) {
        return { entries: [] }
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    const client = freshQueryClient()
    const { result } = renderHook(
      () => {
        const operations = useServiceAccountOperations(undefined)
        return {
          accounts: operations.useServiceAccounts({ limit: 100 }),
          account: operations.useServiceAccount('sa-1'),
          secrets: operations.useServiceSecrets('sa-1'),
        }
      },
      { wrapper: clientWrapper(client) },
    )
    await waitFor(() => {
      expect(result.current.accounts.isSuccess).toBe(true)
      expect(result.current.account.isSuccess).toBe(true)
      expect(result.current.secrets.isSuccess).toBe(true)
    })
    expect(calls.map((call) => call.path)).toEqual([
      '/api/v1/system/auth/service-accounts',
      '/api/v1/system/auth/service-accounts/sa-1',
      '/api/v1/system/auth/service-accounts/sa-1/secrets',
    ])
    for (const call of calls) {
      expect(call.path.startsWith(`/api/v1/tenants/${TENANT}`)).toBe(false)
    }
  })
})
