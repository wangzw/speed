import { describe, expect, it, vi } from 'vitest'

import { readSeededFactors, readSeededTOTP } from './factor-seed'
import { FACTOR_SEED_NAME } from './paths'

const WHAT = 'writing the impersonation operator factors'
const STDERR = 'factorseed: something went wrong'

describe('readSeededFactors', () => {
  it('reads both identifiers from the line', () => {
    const line = JSON.stringify({ totp: 'totp-factor', sms: 'sms-factor' })
    expect(readSeededFactors(`${line}\n`, '', WHAT)).toEqual({
      totp: 'totp-factor',
      sms: 'sms-factor',
    })
  })

  it.each(['totp', 'sms'] as const)(
    'rejects a line that omits %s, naming both streams',
    (missing) => {
      const line = JSON.stringify(
        missing === 'totp' ? { sms: 'sms-factor' } : { totp: 'totp-factor' },
      )
      const read = (): unknown => readSeededFactors(`${line}\n`, STDERR, WHAT)
      expect(read).toThrow(`wrote no ${missing} factor`)
      expect(read).toThrow(`standard output:\n${line}\n\nstandard error:\n${STDERR}`)
    },
  )

  it('rejects an empty factor value', () => {
    const line = JSON.stringify({ totp: '', sms: 'sms-factor' })
    expect(() => readSeededFactors(`${line}\n`, STDERR, WHAT)).toThrow(
      'wrote no totp factor',
    )
  })

  it('rejects standard output that carries no JSON line', () => {
    expect(() => readSeededFactors('no line here\n', STDERR, WHAT)).toThrow(
      'wrote no JSON line',
    )
    expect(() => readSeededFactors('no line here\n', STDERR, WHAT)).toThrow(
      'standard output:\nno line here\n\nstandard error:\nfactorseed: something went wrong',
    )
  })

  it('rejects standard output with a record line before the JSON line', () => {
    const line = JSON.stringify({ totp: 'totp-factor', sms: 'sms-factor' })
    const record = 'level=WARN msg="unknown migrations" module=db.sqlite'
    const stdout = `${record}\n${line}\n`
    const read = (): unknown => readSeededFactors(stdout, STDERR, WHAT)
    expect(read).toThrow('wrote 2 non-empty lines instead of one JSON line')
    expect(read).toThrow(
      `standard output:\n${stdout}\nstandard error:\n${STDERR}`,
    )
  })

  it("writes a successful run's standard error to the run's output", () => {
    const write = vi.spyOn(process.stderr, 'write').mockReturnValue(true)
    try {
      const line = JSON.stringify({ totp: 'totp-factor', sms: 'sms-factor' })
      const warning = 'level=WARN msg="unknown migrations" module=db.sqlite\n'
      expect(readSeededFactors(`${line}\n`, warning, WHAT)).toEqual({
        totp: 'totp-factor',
        sms: 'sms-factor',
      })
      expect(write).toHaveBeenCalledWith(
        `${FACTOR_SEED_NAME} (${WHAT}) wrote to standard error:\n${warning}`,
      )
    } finally {
      write.mockRestore()
    }
  })
})

describe('readSeededTOTP', () => {
  it('reads the TOTP identifier from a TOTP-only run', () => {
    const line = JSON.stringify({ totp: 'totp-factor' })
    expect(readSeededTOTP(`${line}\n`, '', WHAT)).toBe('totp-factor')
  })

  it('rejects a TOTP-only run without a totp factor', () => {
    const line = JSON.stringify({ sms: 'sms-factor' })
    expect(() => readSeededTOTP(`${line}\n`, STDERR, WHAT)).toThrow(
      'wrote no totp factor',
    )
  })

  it("writes a successful run's standard error to the run's output", () => {
    const write = vi.spyOn(process.stderr, 'write').mockReturnValue(true)
    try {
      const line = JSON.stringify({ totp: 'totp-factor' })
      const warning = 'level=WARN msg="unknown migrations" module=db.sqlite\n'
      expect(readSeededTOTP(`${line}\n`, warning, WHAT)).toBe('totp-factor')
      expect(write).toHaveBeenCalledWith(
        `${FACTOR_SEED_NAME} (${WHAT}) wrote to standard error:\n${warning}`,
      )
    } finally {
      write.mockRestore()
    }
  })

  it('rejects standard output with a record line before the TOTP JSON line', () => {
    const line = JSON.stringify({ totp: 'totp-factor' })
    const record = 'level=WARN msg="unknown migrations" module=db.sqlite'
    const stdout = `${record}\n${line}\n`
    const read = (): string => readSeededTOTP(stdout, STDERR, WHAT)
    expect(read).toThrow('wrote 2 non-empty lines instead of one JSON line')
    expect(read).toThrow(
      `standard output:\n${stdout}\nstandard error:\n${STDERR}`,
    )
  })
})
