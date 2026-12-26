import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

let temporaryRoot: string

beforeEach(async () => {
  temporaryRoot = await mkdtemp(join(tmpdir(), 'speed-e2e-paths-test-'))
  vi.stubEnv('TMPDIR', temporaryRoot)
  vi.stubEnv('SPEED_E2E_RUN_ID', '4242-m1abc2de-0a1b2c3d')
  vi.resetModules()
})

afterEach(async () => {
  vi.unstubAllEnvs()
  vi.resetModules()
  await rm(temporaryRoot, { recursive: true, force: true })
})

describe('ARTIFACT_ROOT', () => {
  it('follows TMPDIR', async () => {
    const paths = await import('./paths')

    expect(paths.ARTIFACT_ROOT).toBe(join(temporaryRoot, 'speed-e2e-4242-m1abc2de-0a1b2c3d'))
    expect(paths.HARNESS_DIR.startsWith(`${paths.ARTIFACT_ROOT}/`)).toBe(true)
    expect(paths.MANIFEST_PATH.startsWith(`${paths.HARNESS_DIR}/`)).toBe(true)
  })
})
