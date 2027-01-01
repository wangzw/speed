/**
 * AuditTermFilter: a multi-select for audit actions and outcomes that lists the
 * known terms in a dropdown and also accepts recorded values typed by hand.
 */

import { useRef, useState } from 'react'
import type { FocusEvent, KeyboardEvent } from 'react'
import Autocomplete from '@mui/material/Autocomplete'
import Box from '@mui/material/Box'
import TextField from '@mui/material/TextField'
import { useAdminUiTranslation } from './translation.js'

const TERM_SEPARATOR = /[\s,]+/

/** One known term offered by the filter's dropdown. */
export interface AuditTermFilterOption {
  /** The canonical value sent to the query and recorded in the address. */
  readonly name: string
  /** The display title in the interface language; empty when none is known. */
  readonly title: string
  /** Earlier spellings that resolve to this term. */
  readonly aliases: readonly string[]
}

/**
 * What a caller supplies to the audit term filter: its label and placeholder,
 * the known options, the selected values and input text the caller owns, and
 * the functions mapping values to display text and canonical names.
 */
export interface AuditTermFilterProps {
  /** The visible label, which also names the combobox. */
  readonly label: string
  /** The known terms, in the order the dropdown lists them. */
  readonly options: readonly AuditTermFilterOption[]
  /** The selected terms and recorded values. */
  readonly value: readonly string[]
  /** Called with the next selected values after any change. */
  readonly onChange: (value: readonly string[]) => void
  /** The unconfirmed input text, held by the caller so applying can read it. */
  readonly inputValue: string
  /** Called when the unconfirmed input text changes. */
  readonly onInputChange: (value: string) => void
  /** The visible text for a selected value. */
  readonly displayText: (value: string) => string
  /** Maps a typed or selected value to its canonical name, or leaves it unchanged. */
  readonly normalize: (value: string) => string
  /** The hint shown while the input is empty. */
  readonly placeholder: string
}

/** Removes empty and repeated terms, keeping first-seen order. */
export function uniqueTerms(terms: readonly string[]): string[] {
  const unique: string[] = []
  const seen = new Set<string>()
  for (const term of terms) {
    if (term === '' || seen.has(term)) {
      continue
    }
    seen.add(term)
    unique.push(term)
  }
  return unique
}

function splitTerms(
  text: string,
  normalize: (value: string) => string,
): string[] {
  return uniqueTerms(
    text
      .split(TERM_SEPARATOR)
      .filter((part) => part !== '')
      .map((part) => normalize(part)),
  )
}

function matchesQuery(option: AuditTermFilterOption, query: string): boolean {
  return (
    option.name.toLowerCase().includes(query) ||
    option.title.toLowerCase().includes(query) ||
    option.aliases.some((alias) => alias.toLowerCase().includes(query))
  )
}

/**
 * Renders the audit term selector: a dropdown of the known terms that also
 * accepts typed recorded values, confirming them on Enter or blur.
 */
export function AuditTermFilter({
  label,
  options,
  value,
  onChange,
  inputValue,
  onInputChange,
  displayText,
  normalize,
  placeholder,
}: AuditTermFilterProps) {
  const { t } = useAdminUiTranslation()
  const rootRef = useRef<HTMLDivElement>(null)
  const highlightedTerm = useRef(false)
  const [open, setOpen] = useState(false)

  const commitInput = () => {
    if (inputValue === '') {
      return
    }
    const typed = splitTerms(inputValue, normalize)
    onInputChange('')
    if (typed.length === 0) {
      return
    }
    onChange(uniqueTerms([...value.map(normalize), ...typed]))
  }

  return (
    <Box ref={rootRef} sx={{ minWidth: 0, width: '100%' }}>
      <Autocomplete<AuditTermFilterOption, true, false, true>
        multiple
        freeSolo
        fullWidth
        forcePopupIcon
        size="small"
        open={open}
        onOpen={() => setOpen(true)}
        onClose={() => {
          setOpen(false)
          highlightedTerm.current = false
        }}
        value={[...value]}
        onChange={(_event, next, reason) => {
          highlightedTerm.current = false
          if (reason === 'createOption') {
            commitInput()
            return
          }
          onChange(
            uniqueTerms(
              next.map((item) =>
                normalize(typeof item === 'string' ? item : item.name),
              ),
            ),
          )
        }}
        inputValue={inputValue}
        onInputChange={(_event, next, reason) => {
          if (reason === 'input') {
            highlightedTerm.current = false
          }
          onInputChange(next)
        }}
        onHighlightChange={(_event, option) => {
          highlightedTerm.current = option !== null
        }}
        options={options}
        filterOptions={(candidates, state) => {
          const query = state.inputValue.trim().toLowerCase()
          if (query === '') {
            return candidates
          }
          return candidates.filter((option) => matchesQuery(option, query))
        }}
        getOptionLabel={(option) =>
          typeof option === 'string' ? displayText(option) : option.name
        }
        isOptionEqualToValue={(option, current) =>
          option.name === (typeof current === 'string' ? current : current.name)
        }
        clearText={t('audit.filters.clear')}
        openText={t('audit.filters.open')}
        closeText={t('audit.filters.close')}
        renderOption={(props, option) => {
          const { key, ...optionProps } = props
          return (
            <Box
              component="li"
              key={key}
              {...optionProps}
              aria-label={
                option.title === ''
                  ? option.name
                  : `${option.title} ${option.name}`
              }
              sx={{
                display: 'flex',
                flexDirection: 'column',
                alignItems: 'flex-start',
                gap: 0.25,
                '&.MuiAutocomplete-option': {
                  alignItems: 'flex-start',
                },
              }}
            >
              {option.title === '' ? (
                <Box
                  component="span"
                  sx={(theme) => ({
                    fontFamily: theme.typography.fontFamilyMono,
                  })}
                >
                  {option.name}
                </Box>
              ) : (
                <>
                  <Box component="span">{option.title}</Box>
                  <Box
                    component="span"
                    sx={(theme) => ({
                      fontFamily: theme.typography.fontFamilyMono,
                      color: 'text.secondary',
                    })}
                  >
                    {option.name}
                  </Box>
                </>
              )}
            </Box>
          )
        }}
        renderInput={(params) => (
          <TextField
            {...params}
            size="small"
            label={label}
            placeholder={value.length === 0 ? placeholder : undefined}
            slotProps={{
              ...params.slotProps,
              inputLabel: { ...params.slotProps.inputLabel, shrink: true },
              htmlInput: {
                ...params.slotProps.htmlInput,
                onBlur: (event: FocusEvent<HTMLInputElement>) => {
                  const next = event.relatedTarget
                  if (
                    next === null ||
                    !(next instanceof Node) ||
                    rootRef.current === null ||
                    !rootRef.current.contains(next)
                  ) {
                    commitInput()
                  }
                  params.slotProps.htmlInput.onBlur?.(event)
                },
                onKeyDown: (event: KeyboardEvent<HTMLInputElement>) => {
                  if (
                    event.key === 'Enter' &&
                    !event.nativeEvent.isComposing &&
                    !highlightedTerm.current &&
                    inputValue !== ''
                  ) {
                    event.preventDefault()
                    event.stopPropagation()
                    commitInput()
                    setOpen(false)
                  }
                },
              },
            }}
          />
        )}
        sx={{ minWidth: 0, width: '100%' }}
      />
    </Box>
  )
}
