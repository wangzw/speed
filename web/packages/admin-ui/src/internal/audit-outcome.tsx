/**
 * The audit outcome as a status tag: the recorded value verbatim, with a tone
 * and icon so a failed record is recognisable without relying on colour.
 */

import { FailureMarkIcon, SuccessMarkIcon } from './icons.js'
import { StatusTag } from './status-tag.js'
import { useAdminUiTranslation } from './translation.js'

const SUCCESS_OUTCOMES: ReadonlySet<string> = new Set(['success', 'ok'])
const FAILURE_OUTCOMES: ReadonlySet<string> = new Set([
  'failed',
  'failure',
  'denied',
  'refused',
  'throttled',
])

const ICON_SIZE = 16

/** Reports whether `value` takes the failure tone. */
export function isFailureOutcome(value: string): boolean {
  return FAILURE_OUTCOMES.has(value)
}

/**
 * Renders `value` as a status tag: `success` and `ok` take the success tone
 * with a success icon, `failed`, `failure`, `denied`, `refused` and `throttled`
 * the error tone with a failure icon, and any other value the neutral tone without
 * an icon. The label is the recorded value, untranslated; an empty value
 * renders the empty-value placeholder.
 */
export function AuditOutcome({ value }: { readonly value: string }) {
  const { t } = useAdminUiTranslation()
  if (value === '') {
    return <>{t('common.emptyValue')}</>
  }
  if (SUCCESS_OUTCOMES.has(value)) {
    return <StatusTag label={value} tone="success" icon={<SuccessMarkIcon size={ICON_SIZE} />} />
  }
  if (isFailureOutcome(value)) {
    return <StatusTag label={value} tone="error" icon={<FailureMarkIcon size={ICON_SIZE} />} />
  }
  return <StatusTag label={value} />
}
