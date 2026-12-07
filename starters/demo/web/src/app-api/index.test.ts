import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { beforeEach, describe, expect, it } from 'vitest'
import type { RequestFn, RequestOptions } from '@speed/api-client'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { authnInviteAcceptView } from './index.js'

interface RecordedCall {
  path: string
  options?: RequestOptions
}

const calls: RecordedCall[] = []
const fakeRequestFn: RequestFn = (async <T>(
  path: string,
  options?: RequestOptions,
): Promise<T> => {
  calls.push({ path, options })
  return undefined as T
}) as RequestFn

beforeEach(() => {
  calls.length = 0
  bindRequestFn(fakeRequestFn)
})

describe('path parameter encoding', () => {
  it('percent-encodes a path parameter as one segment', async () => {
    await authnInviteAcceptView('a/b?c#d %')
    expect(calls).toHaveLength(1)
    expect(calls[0]?.path).toBe(
      '/api/v1/auth/invitations/a%2Fb%3Fc%23d%20%25',
    )
    expect(calls[0]?.options?.query).toBeUndefined()
  })
})

describe('generated url templates', () => {
  it('wraps every interpolated path parameter in encodeURIComponent(String(...))', () => {
    const clientSource = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), 'index.ts'),
      'utf8',
    )
    const templates = [...clientSource.matchAll(/url: `([^`]*)`/g)].map(
      (match) => match[1] ?? '',
    )
    expect(templates.length).toBeGreaterThan(0)

    const encodedParameter =
      /^\$\{encodeURIComponent\(String\([A-Za-z_$][A-Za-z0-9_$]*\)\)\}$/
    let interpolations = 0
    for (const template of templates) {
      for (const interpolation of template.match(/\$\{[^}]*\}/g) ?? []) {
        interpolations += 1
        expect(interpolation).toMatch(encodedParameter)
      }
    }
    expect(interpolations).toBeGreaterThan(0)
  })
})
