/**
 * Whether an administration record carries no instant, the sentinel the
 * views use for "never" (an impersonation still in force). Both `null` and
 * an absent field read as "never"; any other value is a real instant.
 */
export function isNullInstant(value: string | null | undefined): boolean {
  return value === null || value === undefined
}

import { wallClockToInstant } from '@speed/i18n'
import type { WallClock } from '@speed/i18n'

/** Parse a local `datetime-local` reading, or undefined when the text is malformed. */
export function toWallClock(local: string): WallClock | undefined {
  const match =
    /^(\d{4,})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2}))?$/.exec(local)
  if (match === null) {
    return undefined
  }
  return {
    year: Number(match[1]),
    month: Number(match[2]),
    day: Number(match[3]),
    hour: Number(match[4]),
    minute: Number(match[5]),
    second: match[6] === undefined ? 0 : Number(match[6]),
  }
}

/** Whether the fields name a real Gregorian date and clock reading. */
export function isRepresentableReading(clock: WallClock): boolean {
  const second = clock.second ?? 0
  const fields = [
    clock.year,
    clock.month,
    clock.day,
    clock.hour,
    clock.minute,
    second,
  ]
  if (!fields.every((field) => Number.isInteger(field))) {
    return false
  }
  if (
    clock.year < 1 ||
    clock.year > 9999 ||
    clock.month < 1 ||
    clock.month > 12 ||
    clock.day < 1 ||
    clock.day > 31 ||
    clock.hour < 0 ||
    clock.hour > 23 ||
    clock.minute < 0 ||
    clock.minute > 59 ||
    second < 0 ||
    second > 59
  ) {
    return false
  }
  const date = new Date(0)
  date.setUTCFullYear(clock.year, clock.month - 1, clock.day)
  date.setUTCHours(clock.hour, clock.minute, second, 0)
  return (
    date.getUTCFullYear() === clock.year &&
    date.getUTCMonth() === clock.month - 1 &&
    date.getUTCDate() === clock.day &&
    date.getUTCHours() === clock.hour &&
    date.getUTCMinutes() === clock.minute &&
    date.getUTCSeconds() === second
  )
}

/** Why a non-empty local reading has no instant in `timeZone`, or null when it has one. */
export type WallClockProblem = 'outOfRange' | 'timeUnavailable'

export function wallClockProblem(
  local: string,
  timeZone: string,
): WallClockProblem | null {
  if (local === '') {
    return null
  }
  const wallClock = toWallClock(local)
  if (wallClock === undefined || !isRepresentableReading(wallClock)) {
    return 'outOfRange'
  }
  return wallClockToInstant(wallClock, timeZone, {
    overlap: 'earlier',
  }) === null
    ? 'timeUnavailable'
    : null
}

const MINUTE_MS = 60_000

/**
 * The exclusive read boundary that includes the minute `instant` falls in: the
 * start of the following minute, as ISO 8601. Returns undefined when `instant`
 * does not parse or the following minute lies past the last instant a `Date`
 * represents.
 */
export function inclusiveUntil(instant: string): string | undefined {
  const time = Date.parse(instant)
  if (Number.isNaN(time)) {
    return undefined
  }
  const next = new Date(Math.floor(time / MINUTE_MS) * MINUTE_MS + MINUTE_MS)
  return Number.isNaN(next.getTime()) ? undefined : next.toISOString()
}
