/**
 * OwnerTransferRequestsPage in a real browser: long unbroken names wrap at 390px.
 */

import { screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { page } from 'vitest/browser'
import {
  jsonResponse,
  makeRealClientRigWithoutSession,
  type RealCall,
  type RealResponder,
} from '../test-utils/real-client.js'
import { renderWithProviders } from '../test-utils/render.js'
import { OwnerTransferRequestsPage } from './OwnerTransferRequestsPage.js'

const LIST_PATH = '/api/v1/auth/me/owner-transfer-requests'
const DETAIL_PATH = `${LIST_PATH}/transfer-1`
const PROFILE_PATH = '/api/v1/auth/me'
const LONG_NAME = 'G'.repeat(100)
const LONG_DISPLAY = '林'.repeat(100)
const LONG_USERNAME = 'u'.repeat(100)

function requestFixture(
  overrides: Record<string, unknown> = {},
): Record<string, unknown> {
  return {
    id: 'transfer-1',
    tenant: 'g2-studio',
    tenant_display_name: 'G2 工作室',
    from_display_name: '林同事',
    from_username: 'g3colleague',
    requested_at: '2026-11-01T00:00:00Z',
    expires_at: '2026-11-08T00:00:00Z',
    status: 'pending',
    ...overrides,
  }
}

function respondWith(path: string, request: Record<string, unknown>): RealResponder {
  return (call: RealCall) => {
    if (call.path === PROFILE_PATH) {
      return jsonResponse(200, { time_zone: '' })
    }
    if (call.path === path) {
      return jsonResponse(
        200,
        path === LIST_PATH ? { requests: [request] } : { request },
      )
    }
    return jsonResponse(404, null)
  }
}

describe('OwnerTransferRequestsPage long names at 390px', () => {
  it('keeps a long unbroken list heading inside the phone viewport', async () => {
    await page.viewport(390, 844)
    const rig = makeRealClientRigWithoutSession(
      respondWith(
        LIST_PATH,
        requestFixture({ tenant_display_name: LONG_NAME }),
      ),
    )
    rig.store.set('access-1')
    renderWithProviders(
      <OwnerTransferRequestsPage
        requestHref={(id) => `/transfer-requests/${id}`}
      />,
    )

    await screen.findByRole('heading', { level: 3, name: LONG_NAME })
    await document.fonts.ready
    expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(390)
  })

  it('keeps a long unbroken from row inside the phone viewport', async () => {
    await page.viewport(390, 844)
    const rig = makeRealClientRigWithoutSession(
      respondWith(
        DETAIL_PATH,
        requestFixture({
          from_display_name: LONG_DISPLAY,
          from_username: LONG_USERNAME,
        }),
      ),
    )
    rig.store.set('access-1')
    renderWithProviders(<OwnerTransferRequestsPage request="transfer-1" />)

    await screen.findByRole('group', { name: 'G2 工作室' })
    await screen.findByText(new RegExp(`^来自：${LONG_DISPLAY}（${LONG_USERNAME}）$`))
    await document.fonts.ready
    expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(390)
  })
})
