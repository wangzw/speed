/**
 * Pins ESLint's shared directory cache: members sharing one cache directory
 * get distinct per-cwd files, and the content strategy re-reports a change
 * whose file mtime is restored.
 */
import { ESLint } from 'eslint'
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  rmSync,
  statSync,
  utimesSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, sep } from 'node:path'
import { afterAll, describe, expect, it } from 'vitest'

const tempDirs = []

function makeTempDir(label) {
  const dir = mkdtempSync(join(tmpdir(), `speed-eslint-cache-location-${label}-`))
  tempDirs.push(dir)
  return dir
}

function write(path, contents) {
  mkdirSync(dirname(path), { recursive: true })
  writeFileSync(path, contents)
}

async function lintFile(cwd, file, cacheLocation) {
  const eslint = new ESLint({
    cwd,
    overrideConfigFile: true,
    overrideConfig: [
      {
        files: ['**/*.js'],
        rules: { 'no-undef': 'error' },
      },
    ],
    cache: true,
    cacheStrategy: 'content',
    cacheLocation,
  })
  const [result] = await eslint.lintFiles([file])
  return result
}

afterAll(() => {
  for (const dir of tempDirs) {
    rmSync(dir, { recursive: true, force: true })
  }
})

describe('the shared directory cache', () => {
  it('writes one distinct cache file per member working directory', async () => {
    const dir = makeTempDir('shared')
    const cacheDirectory = join(dir, 'cache', 'eslint')
    const cacheLocation = cacheDirectory + sep
    const first = join(dir, 'member-a')
    const second = join(dir, 'member-b')
    const firstFile = join(first, 'src', 'sample.js')
    const secondFile = join(second, 'src', 'sample.js')
    write(firstFile, 'const answer = 42\n')
    write(secondFile, 'const answer = missing\n')

    expect(existsSync(cacheDirectory)).toBe(false)
    const firstResult = await lintFile(first, firstFile, cacheLocation)
    expect(firstResult.messages).toEqual([])
    const secondResult = await lintFile(second, secondFile, cacheLocation)
    expect(secondResult.messages.map((message) => message.ruleId)).toContain(
      'no-undef',
    )

    expect(existsSync(cacheDirectory)).toBe(true)
    const entries = readdirSync(cacheDirectory).sort()
    expect(entries).toHaveLength(2)
    expect(new Set(entries).size).toBe(2)
    for (const entry of entries) {
      expect(entry).toMatch(/^\.cache_/)
    }
  })

  it('reports a content change after the file mtime is restored', async () => {
    const dir = makeTempDir('content')
    const cacheLocation = join(dir, 'cache', 'eslint') + sep
    const member = join(dir, 'member')
    const file = join(member, 'src', 'sample.js')
    write(file, 'const answer = 42\n')

    const cold = await lintFile(member, file, cacheLocation)
    expect(cold.messages).toEqual([])
    const { atime, mtime } = statSync(file)

    write(file, 'const answer = missing\n')
    utimesSync(file, atime, mtime)
    const warm = await lintFile(member, file, cacheLocation)
    expect(warm.messages.map((message) => message.ruleId)).toContain('no-undef')
  })
})
