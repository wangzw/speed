/** Formats a duration in seconds in the interface language. */
export function formatDuration(seconds: number, language: string): string {
  const wholeMinutes = seconds > 0 && seconds % 60 === 0
  return new Intl.NumberFormat(language, {
    style: 'unit',
    unit: wholeMinutes ? 'minute' : 'second',
    unitDisplay: 'long',
  }).format(wholeMinutes ? seconds / 60 : seconds)
}
