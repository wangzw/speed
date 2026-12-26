/**
 * The time zone options of the preferences section: which zones are offered,
 * how they are grouped and ordered, and which of them a typed query finds.
 */

/** The fixed common time zones: the IANA identifier and the locale key of its city name. */
export const COMMON_TIME_ZONES: readonly { readonly zone: string; readonly key: string }[] = [
  { zone: 'America/Los_Angeles', key: 'losAngeles' },
  { zone: 'America/Denver', key: 'denver' },
  { zone: 'America/Chicago', key: 'chicago' },
  { zone: 'America/New_York', key: 'newYork' },
  { zone: 'America/Sao_Paulo', key: 'saoPaulo' },
  { zone: 'UTC', key: 'utc' },
  { zone: 'Europe/London', key: 'london' },
  { zone: 'Europe/Paris', key: 'paris' },
  { zone: 'Europe/Berlin', key: 'berlin' },
  { zone: 'Europe/Moscow', key: 'moscow' },
  { zone: 'Asia/Dubai', key: 'dubai' },
  { zone: 'Asia/Singapore', key: 'singapore' },
  { zone: 'Asia/Shanghai', key: 'shanghai' },
  { zone: 'Asia/Hong_Kong', key: 'hongKong' },
  { zone: 'Asia/Taipei', key: 'taipei' },
  { zone: 'Asia/Tokyo', key: 'tokyo' },
  { zone: 'Asia/Seoul', key: 'seoul' },
  { zone: 'Australia/Sydney', key: 'sydney' },
  { zone: 'Pacific/Auckland', key: 'auckland' },
]

/** One selectable time zone. */
export interface TimeZoneChoice {
  /** The IANA identifier stored on the account. */
  readonly zone: string
  /** The city name shown: localized for a common zone, the identifier's last segment otherwise. */
  readonly city: string
  /** The UTC offset text, empty when the engine gave none. */
  readonly offset: string
  /** Whether the zone belongs to the common group. */
  readonly common: boolean
}

// The engines list these zones under the city's former name; the city reads
// by its current one, and the identifier keeps the former name searchable.
const RENAMED_CITIES: ReadonlyMap<string, string> = new Map([
  ['Asia/Calcutta', 'Kolkata'],
  ['Asia/Katmandu', 'Kathmandu'],
  ['Asia/Rangoon', 'Yangon'],
  ['Asia/Saigon', 'Ho Chi Minh'],
  ['Europe/Kiev', 'Kyiv'],
])

function citySegment(zone: string): string {
  const renamed = RENAMED_CITIES.get(zone)
  if (renamed !== undefined) return renamed
  const segment = zone.slice(zone.lastIndexOf('/') + 1)
  return segment.replaceAll('_', ' ')
}

const OFFSET_PATTERN = /^utc([+-])(\d{2}):(\d{2})$/

function offsetMinutes(offset: string): number {
  const match = OFFSET_PATTERN.exec(offset.toLowerCase())
  if (match === null) return Number.POSITIVE_INFINITY
  const minutes = Number(match[2]) * 60 + Number(match[3])
  return match[1] === '-' ? -minutes : minutes
}

function makeCollator(language: string): Intl.Collator {
  try {
    return new Intl.Collator(language)
  } catch {
    return new Intl.Collator()
  }
}

/**
 * Builds the offered zones, without the "not chosen" entry: the common group
 * first, then the rest, each ordered by UTC offset and then by city name under
 * `language`. A common zone is listed when `offsetOf` gives it an offset, even
 * if `zones` lacks it; a `stored` zone found in neither group joins the rest,
 * a common zone among them under its usual city name.
 */
export function buildTimeZoneChoices(input: {
  readonly zones: readonly string[]
  readonly stored: string
  readonly language: string
  readonly offsetOf: (zone: string) => string
  readonly commonCity: (key: string) => string
}): readonly TimeZoneChoice[] {
  const { zones, stored, language, offsetOf, commonCity } = input
  const collator = makeCollator(language)
  const commonKeys = new Map(COMMON_TIME_ZONES.map((entry) => [entry.zone, entry.key]))

  const common: TimeZoneChoice[] = []
  for (const entry of COMMON_TIME_ZONES) {
    const offset = offsetOf(entry.zone)
    if (offset === '') continue
    common.push({ zone: entry.zone, city: commonCity(entry.key), offset, common: true })
  }

  const otherZones = new Set(zones.filter((zone) => !commonKeys.has(zone)))
  if (stored !== '' && !common.some((choice) => choice.zone === stored)) {
    otherZones.add(stored)
  }
  const other: TimeZoneChoice[] = [...otherZones].map((zone) => {
    const key = commonKeys.get(zone)
    return {
      zone,
      city: key === undefined ? citySegment(zone) : commonCity(key),
      offset: offsetOf(zone),
      common: false,
    }
  })

  const compare = (a: TimeZoneChoice, b: TimeZoneChoice): number => {
    const byOffset = offsetMinutes(a.offset) - offsetMinutes(b.offset)
    if (byOffset !== 0 && !Number.isNaN(byOffset)) return byOffset
    return collator.compare(a.city, b.city)
  }
  return [...common.sort(compare), ...other.sort(compare)]
}

const OFFSET_QUERY = /^(?:utc)?([+-])(\d{1,2})(?::(\d{0,2}))?$/

function matchesOffsetQuery(offset: string, query: string): boolean {
  const lowered = offset.toLowerCase()
  const match = OFFSET_QUERY.exec(query)
  if (match === null) return lowered.includes(query)
  const parsed = OFFSET_PATTERN.exec(lowered)
  if (parsed === null) return false
  const [, sign, hours, minutes] = match
  if (parsed[1] !== sign || Number(parsed[2]) !== Number(hours)) return false
  return minutes === undefined || parsed[3]!.startsWith(minutes)
}

/**
 * Reports whether `choice` matches a typed `query`: case-insensitively, by
 * city name, the identifier (an underscore reads as a space) or the offset,
 * whose hours may omit the leading zero and minutes ("+8", "utc+5:30") and
 * match exactly ("+1" does not find UTC+10:00). A blank query matches
 * everything.
 */
export function matchesTimeZoneQuery(choice: TimeZoneChoice, query: string): boolean {
  const needle = query.trim().toLowerCase().replaceAll('_', ' ')
  if (needle === '') return true
  const names = [choice.city, choice.zone, citySegment(choice.zone)]
  if (names.some((name) => name.toLowerCase().replaceAll('_', ' ').includes(needle))) return true
  return choice.offset !== '' && matchesOffsetQuery(choice.offset, needle)
}
