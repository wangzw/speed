/**
 * Renders an audit outcome as a status tag, taking its label and tone from the
 * audit vocabulary and falling back to the recorded value and the generic
 * spellings when no vocabulary is supplied.
 */

import Box from '@mui/material/Box'
import { FailureMarkIcon, SuccessMarkIcon } from './icons.js'
import { EMPTY_VOCABULARY } from './audit-vocabulary.js'
import type { AuditVocabularyLookup } from './audit-vocabulary.js'
import { StatusTag } from './status-tag.js'
import { useAdminUiTranslation } from './translation.js'

const ICON_SIZE = 16

/**
 * Renders `value` as a status tag. A matching vocabulary term gives the tag
 * its readable title and the tone of its kind; an empty title or an unmatched
 * value keeps `value` as the label, and an unmatched value takes a tone only
 * for the generic `success` and `failed` spellings. When the label differs
 * from `value`, the tag is wrapped with `value` as its hover title. An empty
 * value renders the empty-value placeholder.
 */
export function AuditOutcome({
  value,
  vocabulary = EMPTY_VOCABULARY,
}: {
  readonly value: string
  /** The vocabulary lookup; omitted resolves no terms. */
  readonly vocabulary?: AuditVocabularyLookup
}) {
  const { t } = useAdminUiTranslation()
  if (value === '') {
    return <>{t('common.emptyValue')}</>
  }
  const label = vocabulary.outcomeDisplayName(value) ?? value
  const tone = vocabulary.outcomeTone(value)
  const tag =
    tone === 'success' ? (
      <StatusTag
        label={label}
        tone="success"
        icon={<SuccessMarkIcon size={ICON_SIZE} />}
      />
    ) : tone === 'failure' ? (
      <StatusTag
        label={label}
        tone="error"
        icon={<FailureMarkIcon size={ICON_SIZE} />}
      />
    ) : (
      <StatusTag label={label} />
    )
  if (label === value) {
    return tag
  }
  return (
    <Box component="span" title={value}>
      {tag}
    </Box>
  )
}
