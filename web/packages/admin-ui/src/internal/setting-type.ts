/** The declared setting type names that have a translated reading. */

const TYPE_KEYS: Readonly<Record<string, string>> = {
  string: 'settings.type.text',
  int: 'settings.type.integer',
  int8: 'settings.type.integer',
  int16: 'settings.type.integer',
  int32: 'settings.type.integer',
  int64: 'settings.type.integer',
  uint: 'settings.type.unsigned',
  uint8: 'settings.type.unsigned',
  uint16: 'settings.type.unsigned',
  uint32: 'settings.type.unsigned',
  uint64: 'settings.type.unsigned',
  float32: 'settings.type.decimal',
  float64: 'settings.type.decimal',
  bool: 'settings.type.switch',
  'time.Duration': 'settings.type.duration',
}

/**
 * Returns the admin-ui language key that reads a declared setting type name,
 * or null for a name outside the table (a named type or a text-decoded type),
 * which the page shows as declared.
 */
export function settingTypeKey(type: string): string | null {
  return Object.hasOwn(TYPE_KEYS, type) ? (TYPE_KEYS[type] ?? null) : null
}
