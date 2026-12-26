/**
 * Display-timezone resolution (stored value, browser zone, UTC) and instant
 * formatting through Intl. Every Intl construction is guarded, and the module
 * carries no host state.
 */

/** The terminal tier: the platform default timezone, matching the backend default. */
const FALLBACK_TIME_ZONE = 'UTC'

/** Whether Intl accepts `zone` as a timezone name; the probe constructor is the acceptance test. */
export function isSupportedTimeZone(zone: string): boolean {
  try {
    new Intl.DateTimeFormat('en-US', { timeZone: zone })
    return true
  } catch {
    return false
  }
}

function browserTimeZone(): string | null {
  try {
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone
    return zone === '' ? null : (zone ?? null)
  } catch {
    return null
  }
}

/** Resolves the display timezone through stored value, browser zone, then UTC; the result is always usable. */
export function resolveTimeZone(stored?: string | null): string {
  const preferred = stored?.trim() ?? ''
  if (preferred !== '' && isSupportedTimeZone(preferred)) {
    return preferred
  }
  const browserZone = browserTimeZone()
  if (browserZone !== null && isSupportedTimeZone(browserZone)) {
    return browserZone
  }
  return FALLBACK_TIME_ZONE
}

const STYLE_OPTIONS = {
  short: { dateStyle: 'short', timeStyle: 'short' },
  medium: { dateStyle: 'medium', timeStyle: 'short' },
  long: { dateStyle: 'medium', timeStyle: 'long' },
} as const

const DEFAULT_STYLE = 'medium'

/** Options accepted by formatInstant. */
export interface FormatInstantOptions {
  /** IANA zone the instant renders in; absent leaves the engine's default. */
  readonly timeZone?: string
  /** Length tier: short, medium (default), or long (with seconds and the zone name last). */
  readonly style?: 'short' | 'medium' | 'long'
}

const formatters = new Map<string, Intl.DateTimeFormat>()

function formatterFor(
  language: string,
  style: 'short' | 'medium' | 'long',
  timeZone: string | undefined,
): Intl.DateTimeFormat {
  const cacheKey = `${language}\u0000${style}\u0000${timeZone ?? ''}`
  const cached = formatters.get(cacheKey)
  if (cached !== undefined) {
    return cached
  }
  const formatter = new Intl.DateTimeFormat(language, {
    ...STYLE_OPTIONS[style],
    ...(timeZone === undefined ? {} : { timeZone }),
  })
  formatters.set(cacheKey, formatter)
  return formatter
}

function zoneLastParts(
  formatter: Intl.DateTimeFormat,
  date: Date,
): Intl.DateTimeFormatPart[] {
  const parts = formatter.formatToParts(date)
  const zoneAt = parts.findIndex((part) => part.type === 'timeZoneName')
  if (zoneAt < 0 || zoneAt === parts.length - 1) {
    return parts
  }
  const following = parts[zoneAt + 1]
  if (following?.type !== 'literal' || following.value.trim() !== '') {
    return parts
  }
  const zone = parts[zoneAt]
  if (zone === undefined) {
    return parts
  }
  const rest = [...parts.slice(0, zoneAt), ...parts.slice(zoneAt + 2)].map(
    (part) => ({ ...part }),
  )
  const first = rest[0]
  if (first?.type === 'literal') {
    first.value = first.value.trimStart()
  }
  const last = rest[rest.length - 1]
  if (last?.type === 'literal') {
    last.value = last.value.trimEnd()
  }
  return [
    ...rest,
    { type: 'literal', value: ' ' },
    { type: zone.type, value: zone.value },
  ]
}

/**
 * Renders `date` with the zone-name part moved to the end, separated from the
 * rest by one space. Output whose zone name is already last, or where the part
 * following it is not plain whitespace, is returned as Intl renders it.
 */
function formatZoneLast(formatter: Intl.DateTimeFormat, date: Date): string {
  return zoneLastParts(formatter, date)
    .map((part) => part.value)
    .join('')
}

/** A localized rendering of an instant, or the empty string when the value carries no instant or the engine refuses the language. */
export function formatInstant(
  value: string | number | Date,
  language: string,
  options: FormatInstantOptions = {},
): string {
  if (typeof value === 'string' && value.trim() === '') {
    return ''
  }
  const date = value instanceof Date ? value : new Date(value)
  const instant = date.getTime()
  if (Number.isNaN(instant)) {
    return ''
  }
  try {
    const style = options.style ?? DEFAULT_STYLE
    const formatter = formatterFor(language, style, options.timeZone)
    return style === 'long' ? formatZoneLast(formatter, date) : formatter.format(date)
  } catch {
    return ''
  }
}

const TIME_PART_TYPES = new Set([
  'hour',
  'minute',
  'second',
  'fractionalSecondDigits',
  'dayPeriod',
  'timeZoneName',
])

const PUNCTUATION_ONLY = /^[\p{P}\p{S}]+$/u

/** An instant rendered as its date text, the literal between the parts, and its clock text. */
export interface InstantSegments {
  readonly date: string
  readonly separator: string
  readonly time: string
}

function splitInstantParts(parts: Intl.DateTimeFormatPart[]): InstantSegments {
  const firstTime = parts.findIndex((part) => TIME_PART_TYPES.has(part.type))
  if (firstTime < 0) {
    return {
      date: parts
        .map((part) => part.value)
        .join('')
        .trim(),
      separator: '',
      time: '',
    }
  }
  let boundary = firstTime - 1
  while (boundary >= 0 && parts[boundary]?.type === 'literal') {
    boundary -= 1
  }
  const literal = parts
    .slice(boundary + 1, firstTime)
    .map((part) => part.value)
    .join('')
  const date = parts
    .slice(0, boundary + 1)
    .map((part) => part.value)
    .join('')
    .trim()
  const time = parts
    .slice(firstTime)
    .map((part) => part.value)
    .join('')
    .trim()
  const trailing = /\s*$/.exec(literal)?.[0] ?? ''
  const prefix = literal.slice(0, literal.length - trailing.length)
  if (prefix !== '' && !PUNCTUATION_ONLY.test(prefix)) {
    return { date: `${date}${prefix}`, separator: trailing, time }
  }
  return { date, separator: literal, time }
}

/**
 * A localized rendering of an instant split into its date text, the literal
 * between the date and the clock, and its clock text, using the same options
 * as formatInstant; all parts are empty when the value carries no instant or
 * the engine refuses the language or zone. Joining the three parts yields
 * formatInstant's output for the same arguments.
 */
export function formatInstantSegments(
  value: string | number | Date,
  language: string,
  options: FormatInstantOptions = {},
): InstantSegments {
  const empty = { date: '', separator: '', time: '' }
  if (typeof value === 'string' && value.trim() === '') {
    return empty
  }
  const date = value instanceof Date ? value : new Date(value)
  if (Number.isNaN(date.getTime())) {
    return empty
  }
  try {
    const style = options.style ?? DEFAULT_STYLE
    const formatter = formatterFor(language, style, options.timeZone)
    const parts =
      style === 'long'
        ? zoneLastParts(formatter, date)
        : formatter.formatToParts(date)
    return splitInstantParts(parts)
  } catch {
    return empty
  }
}

const offsetFormatters = new Map<string, Intl.DateTimeFormat>()

function offsetFormatterFor(zone: string): Intl.DateTimeFormat {
  const cached = offsetFormatters.get(zone)
  if (cached !== undefined) {
    return cached
  }
  const formatter = new Intl.DateTimeFormat('en-US', {
    timeZone: zone,
    timeZoneName: 'longOffset',
  })
  offsetFormatters.set(zone, formatter)
  return formatter
}

const LONG_OFFSET = /^GMT(?:([+\-\u2212])(\d{1,2})(?::(\d{2}))?)?$/

/**
 * The offset of `zone` from UTC at `at` (default: now), written as `UTC+08:00`
 * with an ASCII hyphen for negative offsets and `UTC+00:00` for zero. Answers
 * the empty string for a zone Intl rejects or an invalid instant; never throws.
 */
export function formatTimeZoneOffset(zone: string, at: Date | number = new Date()): string {
  const date = at instanceof Date ? at : new Date(at)
  if (Number.isNaN(date.getTime())) {
    return ''
  }
  try {
    const name = offsetFormatterFor(zone)
      .formatToParts(date)
      .find((part) => part.type === 'timeZoneName')?.value
    const match = name === undefined ? null : LONG_OFFSET.exec(name)
    if (match === null) {
      return ''
    }
    const [, sign, hours, minutes] = match
    if (sign === undefined || hours === undefined) {
      return 'UTC+00:00'
    }
    return `UTC${sign === '+' ? '+' : '-'}${hours.padStart(2, '0')}:${minutes ?? '00'}`
  } catch {
    return ''
  }
}
