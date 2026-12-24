import { FACTOR_SEED_NAME } from './paths'

export interface SeededFactors {
  readonly totp: string
  readonly sms: string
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
  const failure = (reason: string): Error =>
    new Error(
      `${what} ${reason}\nstandard output:\n${stdout}\nstandard error:\n${stderr}`,
    )
  const lines = stdout.split('\n').filter((line) => line.trim() !== '')
  const [line] = lines
  if (lines.length !== 1 || line === undefined) {
    throw failure(
      `wrote ${lines.length} non-empty lines instead of one JSON line`,
    )
  }
  let parsed: unknown
  try {
    parsed = JSON.parse(line)
  } catch (error) {
    throw failure(`wrote no JSON line: ${String(error)}`)
  }
  if (typeof parsed !== 'object' || parsed === null) {
    throw failure('wrote a JSON line that is not an object')
  }
  const record = parsed as { readonly totp?: unknown; readonly sms?: unknown }
  const { totp, sms } = record
  if (typeof totp !== 'string' || totp === '') {
    throw failure('wrote no totp factor')
  }
  if (typeof sms !== 'string' || sms === '') {
    throw failure('wrote no sms factor')
  }
  if (stderr !== '') {
    const ending = stderr.endsWith('\n') ? '' : '\n'
    process.stderr.write(
      `${FACTOR_SEED_NAME} (${what}) wrote to standard error:\n${stderr}${ending}`,
    )
  }
  return { totp, sms }
}
