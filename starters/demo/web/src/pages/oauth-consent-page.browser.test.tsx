import { act, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it } from 'vitest'
import { page } from 'vitest/browser'
import { authUiResources } from '@speed/auth-ui'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import type { RequestFn, RequestOptions } from '@speed/api-client'
import { createBackend } from '../a11y/backends.js'
import demoEnUS from '../locales/en-US.json' with { type: 'json' }
import { CONSENT_PATH } from '../paths.js'
import { renderDemoApp } from '../test-utils/render.js'
import {
  authenticatedSnapshot,
  createTestSession,
} from '../test-utils/session.js'

const authorizeEn = authUiResources['en-US'] as unknown as {
  readonly authorize: { readonly title: string }
}

const SUMMARY = {
  client: { id: 'sample-cli', name: 'Sample CLI', self_described: false },
  redirect_host: '127.0.0.1',
  resource: '',
  tenants: ['acme'],
}

function backend(): RequestFn {
  const host = createBackend('data')
  return (async (path: string, options?: RequestOptions) => {
    if (path === '/api/v1/auth/authorize/requests/req-1') {
      return SUMMARY
    }
    return host(path, options)
  }) as RequestFn
}

beforeEach(() => {
  window.history.replaceState({}, '', `${CONSENT_PATH}?request=req-1`)
})

describe('consent page focus in Chromium', () => {
  it('lands on the consent heading when the embedded sign-in turns into the consent screen', async () => {
    await page.viewport(1280, 900)
    bindRequestFn(backend())
    const session = createTestSession()
    renderDemoApp({ session })

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.signIn.heading,
      }),
    ).toBeInTheDocument()

    act(() => {
      session.set(authenticatedSnapshot())
    })

    const heading = await screen.findByRole('heading', {
      level: 1,
      name: authorizeEn.authorize.title,
    })
    await waitFor(() => {
      expect(document.activeElement).toBe(heading)
    })
  })

  it('leaves focus where the viewer moved it while the request loads', async () => {
    await page.viewport(1280, 900)
    const host = createBackend('data')
    let release: (() => void) | undefined
    const read = new Promise<void>((resolve) => {
      release = resolve
    })
    bindRequestFn((async (path: string, options?: RequestOptions) => {
      if (path === '/api/v1/auth/authorize/requests/req-1') {
        await read
        return SUMMARY
      }
      return host(path, options)
    }) as RequestFn)
    const session = createTestSession()
    renderDemoApp({ session })
    await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.signIn.heading,
    })

    act(() => {
      session.set(authenticatedSnapshot())
    })

    const elsewhere = document.createElement('button')
    elsewhere.textContent = 'elsewhere'
    document.body.appendChild(elsewhere)
    try {
      elsewhere.focus()
      expect(elsewhere).toHaveFocus()

      act(() => {
        release?.()
      })
      const heading = await screen.findByRole('heading', {
        level: 1,
        name: authorizeEn.authorize.title,
      })
      expect(elsewhere).toHaveFocus()
      expect(heading).not.toHaveFocus()
    } finally {
      elsewhere.remove()
    }
  })
})
