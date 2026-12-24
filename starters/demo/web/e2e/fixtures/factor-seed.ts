import { FACTOR_SEED_NAME } from './paths'

export interface SeededFactors {
  readonly totp: string
  readonly sms: string
}

function failure(
  stdout: string,
  stderr: string,
  what: string,
  reason: string,
): Error {
  return new Error(
    `${what} ${reason}\nstandard output:\n${stdout}\nstandard error:\n${stderr}`,
  )
}

function parseSeededRecord(
  stdout: string,
  stderr: string,
  what: string,
): Record<string, unknown> {
  const lines = stdout.split('\n').filter((line) => line.trim() !== '')
  const [line] = lines
  if (lines.length !== 1 || line === undefined) {
    throw failure(
      stdout,
      stderr,
      what,
      `wrote ${lines.length} non-empty lines instead of one JSON line`,
    )
  }
  let parsed: unknown
  try {
    parsed = JSON.parse(line)
  } catch (error) {
    throw failure(stdout, stderr, what, `wrote no JSON line: ${String(error)}`)
  }
  if (typeof parsed !== 'object' || parsed === null) {
    throw failure(
      stdout,
      stderr,
      what,
      'wrote a JSON line that is not an object',
    )
  }
  return parsed as Record<string, unknown>
}

function reportStderr(stderr: string, what: string): void {
  if (stderr !== '') {
    const ending = stderr.endsWith('\n') ? '' : '\n'
    process.stderr.write(
      `${FACTOR_SEED_NAME} (${what}) wrote to standard error:\n${stderr}${ending}`,
    )
  }
}

/**
 * Reads the factor identifiers from the command's standard output, which must
 * be exactly one JSON line; a successful run's standard error is written to
 * the run's output.
 */
export function readSeededFactors(
  stdout: string,
  stderr: string,
  what: string,
): SeededFactors {
  const record = parseSeededRecord(stdout, stderr, what)
  const { totp, sms } = record
  if (typeof totp !== 'string' || totp === '') {
    throw failure(stdout, stderr, what, 'wrote no totp factor')
  }
  if (typeof sms !== 'string' || sms === '') {
    throw failure(stdout, stderr, what, 'wrote no sms factor')
  }
  reportStderr(stderr, what)
  return { totp, sms }
}

/**
 * Reads the TOTP factor identifier from a TOTP-only run, on the same strict
 * one-line standard output and writes a successful run's standard error to the
 * run's output.
 */
export function readSeededTOTP(
  stdout: string,
  stderr: string,
  what: string,
): string {
  const record = parseSeededRecord(stdout, stderr, what)
  const { totp } = record
  if (typeof totp !== 'string' || totp === '') {
    throw failure(stdout, stderr, what, 'wrote no totp factor')
  }
  reportStderr(stderr, what)
  return totp
}
