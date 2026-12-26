/**
 * AccountAttributesEditor: edits an account's free-form attributes field by
 * field, with the raw JSON behind a disclosure and the two views kept in sync.
 */

import { useId, useRef, useState } from 'react'
import Box from '@mui/material/Box'
import Button from '@mui/material/Button'
import TextField from '@mui/material/TextField'
import Typography from '@mui/material/Typography'
import { ActionButton } from '@speed/ui-kit'
import { useAdminUiTranslation } from './translation.js'

export interface AccountAttributesEditorProps {
  /** The account's attribute map the editor starts from. */
  readonly value: Readonly<Record<string, string>>
  /**
   * Receives the next valid attribute map, or null while the draft is invalid:
   * an attribute name is empty or repeated, or the JSON does not parse to a
   * string map.
   */
  readonly onChange: (next: Readonly<Record<string, string>> | null) => void
  /** The id the editor gives the visible explanation of an invalid draft. */
  readonly invalidId: string
}

interface AttributeRow {
  readonly id: number
  readonly key: string
  readonly value: string
}

type DraftError = 'keyInvalid' | 'jsonInvalid'

interface ParsedJson {
  readonly record: Record<string, string> | null
  readonly error: DraftError | null
}

function parseJsonDraft(text: string): ParsedJson {
  if (text.trim() === '') {
    return { record: {}, error: null }
  }
  let parsed: unknown
  try {
    parsed = JSON.parse(text)
  } catch {
    return { record: null, error: 'jsonInvalid' }
  }
  if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) {
    return { record: null, error: 'jsonInvalid' }
  }
  const record: Record<string, string> = {}
  const seen = new Set<string>()
  for (const [key, value] of Object.entries(parsed)) {
    if (typeof value !== 'string') {
      return { record: null, error: 'jsonInvalid' }
    }
    const normalized = key.trim()
    if (normalized === '' || seen.has(normalized)) {
      return { record: null, error: 'keyInvalid' }
    }
    seen.add(normalized)
    record[key] = value
  }
  return { record, error: null }
}

function fieldErrorOf(rows: readonly AttributeRow[]): DraftError | null {
  const seen = new Set<string>()
  for (const row of rows) {
    const normalized = row.key.trim()
    if (normalized === '' || seen.has(normalized)) {
      return 'keyInvalid'
    }
    seen.add(normalized)
  }
  return null
}

function recordOf(rows: readonly AttributeRow[]): Record<string, string> {
  const record: Record<string, string> = {}
  for (const row of rows) {
    record[row.key] = row.value
  }
  return record
}

/** The free-form field editor for an account's attributes. */
export function AccountAttributesEditor({
  value,
  onChange,
  invalidId,
}: AccountAttributesEditorProps) {
  const { t } = useAdminUiTranslation()
  const nextRowId = useRef(0)
  const makeRow = (key: string, rowValue: string): AttributeRow => {
    const row = { id: nextRowId.current, key, value: rowValue }
    nextRowId.current += 1
    return row
  }
  const rowsFromRecord = (
    record: Readonly<Record<string, string>>,
  ): AttributeRow[] =>
    Object.entries(record).map(([key, rowValue]) => makeRow(key, rowValue))

  const [rows, setRows] = useState<readonly AttributeRow[]>(() =>
    rowsFromRecord(value),
  )
  const [newKey, setNewKey] = useState('')
  const [newValue, setNewValue] = useState('')
  const [jsonOpen, setJsonOpen] = useState(false)
  const [jsonText, setJsonText] = useState('')
  const [jsonError, setJsonError] = useState<DraftError | null>(null)
  const jsonRegionId = useId()

  const fieldError = fieldErrorOf(rows)
  const error = jsonOpen ? jsonError : fieldError
  const keyCounts = new Map<string, number>()
  for (const row of rows) {
    const normalized = row.key.trim()
    keyCounts.set(normalized, (keyCounts.get(normalized) ?? 0) + 1)
  }

  function reportRows(next: readonly AttributeRow[]): void {
    const invalid = fieldErrorOf(next) !== null
    onChange(invalid ? null : recordOf(next))
  }

  function updateRowValue(id: number, nextValue: string): void {
    const next = rows.map((row) =>
      row.id === id ? { ...row, value: nextValue } : row,
    )
    setRows(next)
    reportRows(next)
  }

  function removeRow(id: number): void {
    const next = rows.filter((row) => row.id !== id)
    setRows(next)
    reportRows(next)
  }

  function addRow(): void {
    const next = [...rows, makeRow(newKey, newValue)]
    setRows(next)
    setNewKey('')
    setNewValue('')
    reportRows(next)
  }

  function changeJson(text: string): void {
    setJsonText(text)
    const parsed = parseJsonDraft(text)
    setJsonError(parsed.error)
    if (parsed.error !== null || parsed.record === null) {
      onChange(null)
      return
    }
    setRows(rowsFromRecord(parsed.record))
    onChange(parsed.record)
  }

  function toggleJson(): void {
    if (jsonOpen) {
      if (jsonError !== null) {
        return
      }
      setJsonOpen(false)
      return
    }
    if (fieldError !== null) {
      return
    }
    setJsonText(JSON.stringify(recordOf(rows), null, 2))
    setJsonError(null)
    setJsonOpen(true)
  }

  return (
    <Box>
      {jsonOpen ? (
        <Box id={jsonRegionId}>
          <TextField
            size="small"
            fullWidth
            multiline
            minRows={2}
            value={jsonText}
            onChange={(event) => changeJson(event.target.value)}
            label={t('accounts.patch.attributesLabel')}
            error={jsonError !== null}
            helperText={t('accounts.patch.attributesHelper')}
          />
        </Box>
      ) : (
        <>
          {rows.length === 0 ? (
            <Typography variant="body2" color="text.secondary">
              {t('accounts.attributes.empty')}
            </Typography>
          ) : (
            <Box
              component="ul"
              sx={{
                listStyle: 'none',
                p: 0,
                m: 0,
                display: 'flex',
                flexDirection: 'column',
                rowGap: 1,
              }}
            >
              {rows.map((row, index) => {
                const normalizedKey = row.key.trim()
                const uniqueKey =
                  normalizedKey === '' ||
                  (keyCounts.get(normalizedKey) ?? 0) > 1
                    ? null
                    : row.key
                const rowNumber = String(index + 1)
                return (
                <Box
                  component="li"
                  key={row.id}
                  sx={{
                    display: 'flex',
                    flexWrap: 'wrap',
                    alignItems: 'center',
                    columnGap: 1,
                    rowGap: 1,
                  }}
                >
                  <Typography
                    component="span"
                    variant="body2"
                    sx={(theme) => ({
                      fontFamily: theme.typography.fontFamilyMono,
                      wordBreak: 'break-all',
                      minWidth: '6ch',
                    })}
                  >
                    {row.key === '' ? t('common.emptyValue') : row.key}
                  </Typography>
                  <TextField
                    size="small"
                    multiline
                    minRows={1}
                    value={row.value}
                    onChange={(event) =>
                      updateRowValue(row.id, event.target.value)
                    }
                    placeholder={t('accounts.attributes.valueLabel')}
                    slotProps={{
                      htmlInput: {
                        'aria-label':
                          uniqueKey ??
                          t('accounts.attributes.rowValueAria', {
                            row: rowNumber,
                          }),
                      },
                    }}
                    sx={{ flex: '1 1 12rem', minWidth: 0 }}
                  />
                  <ActionButton
                    type="button"
                    size="small"
                    tone="danger"
                    aria-label={
                      uniqueKey === null
                        ? t('accounts.attributes.rowRemoveAria', {
                            row: rowNumber,
                          })
                        : t('accounts.attributes.removeAria', {
                            key: uniqueKey,
                          })
                    }
                    onClick={() => removeRow(row.id)}
                  >
                    {t('accounts.attributes.remove')}
                  </ActionButton>
                </Box>
                )
              })}
            </Box>
          )}
          <Box
            sx={{
              mt: 1.5,
              display: 'flex',
              flexWrap: 'wrap',
              alignItems: 'flex-end',
              columnGap: 1.5,
              rowGap: 1,
            }}
          >
            <TextField
              size="small"
              value={newKey}
              onChange={(event) => setNewKey(event.target.value)}
              label={t('accounts.attributes.keyLabel')}
            />
            <TextField
              size="small"
              value={newValue}
              onChange={(event) => setNewValue(event.target.value)}
              label={t('accounts.attributes.valueLabel')}
            />
            <ActionButton type="button" onClick={addRow}>
              {t('accounts.attributes.add')}
            </ActionButton>
          </Box>
        </>
      )}
      {error !== null && (
        <Typography
          id={invalidId}
          variant="body2"
          color="error"
          sx={{ mt: 1 }}
        >
          {t(`accounts.attributes.${error}`)}
        </Typography>
      )}
      <Box sx={{ mt: 1 }}>
        <Button
          type="button"
          size="small"
          variant="outlined"
          aria-expanded={jsonOpen}
          aria-controls={jsonOpen ? jsonRegionId : undefined}
          aria-disabled={error !== null ? true : undefined}
          aria-describedby={error !== null ? invalidId : undefined}
          onClick={toggleJson}
        >
          {t('accounts.attributes.advanced')}
        </Button>
      </Box>
    </Box>
  )
}
