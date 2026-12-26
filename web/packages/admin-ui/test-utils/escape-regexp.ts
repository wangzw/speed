/** Escapes every character of `value` that a regular expression treats as syntax. */
export function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}
