import { waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it } from 'vitest'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import type { RequestFn } from '@speed/api-client'
import { renderDemoApp } from './test-utils/render.js'

const RESERVED_TOKEN = 'a?b'

const INVITATION_VIEW = {
  state: 'pending',
  invitation: {
    tenant: 'acme',
    tenant_display_name: 'Acme',
    invited_by_name: 'Ada Lovelace',
    email: 'i***@demo.test',
    expires_at: new Date(Date.now() + 7 * 24 * 60 * 60 * 1000).toISOString(),
  },
}

beforeEach(() => {
  window.history.replaceState({}, '', '/')
})

describe('the invitation token route parameter', () => {
  it('reaches the generated invitation read percent-encoded exactly once', async () => {
    const requested: string[] = []
    bindRequestFn((async (path: string) => {
      requested.push(path)
      return path.startsWith('/api/v1/auth/invitations/')
        ? INVITATION_VIEW
        : undefined
    }) as RequestFn)
    window.history.replaceState(
      {},
      '',
      `/invitations/${encodeURIComponent(RESERVED_TOKEN)}`,
    )

    renderDemoApp()

    await waitFor(() =>
      expect(
        requested.filter((path) =>
          path.startsWith('/api/v1/auth/invitations/'),
        ),
      ).toEqual(['/api/v1/auth/invitations/a%3Fb']),
    )
  })
})
