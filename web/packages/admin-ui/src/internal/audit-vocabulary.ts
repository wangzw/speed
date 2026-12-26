/**
 * Resolves recorded audit action and outcome values through the server's audit
 * vocabulary: terms, readable titles, tones, canonical names, older spellings
 * and selectable options.
 */

import { useCallback, useMemo } from 'react'
import type {
  AuditAdminActionTerm,
  AuditAdminOutcomeTerm,
  AuditAdminOutcomeTermKind,
  AuditAdminVocabulary,
} from '@speed/api-sdk'
import { useAdminOperations } from '../operations.js'

/** One selectable action or outcome: its name, readable title and older spellings. */
export interface AuditVocabularyOption {
  /** The term's name, as audit rows carry it. */
  readonly name: string
  /** The readable title in the request language, empty when none exists. */
  readonly title: string
  /** Spellings the same term was written under earlier. */
  readonly aliases: readonly string[]
}

/** The tone an outcome takes: success, failure, or neither. */
export type AuditOutcomeTone = 'success' | 'failure' | 'neutral'

/** The questions the audit views ask of the vocabulary. */
export interface AuditVocabularyLookup {
  /** The action term whose name or alias is `value`, or undefined when none matches. */
  readonly findAction: (value: string) => AuditAdminActionTerm | undefined
  /** The outcome term whose name or alias is `value`, or undefined when none matches. */
  readonly findOutcome: (value: string) => AuditAdminOutcomeTerm | undefined
  /** The readable action title for `value`, or undefined when no titled term matches. */
  readonly actionDisplayName: (value: string) => string | undefined
  /** The readable outcome title for `value`, or undefined when no titled term matches. */
  readonly outcomeDisplayName: (value: string) => string | undefined
  /**
   * The tone of `value`: the matched outcome term's kind, or for an unmatched
   * value `success` on `success`, `failure` on `failed` and `neutral` otherwise.
   */
  readonly outcomeTone: (value: string) => AuditOutcomeTone
  /** Whether `value` takes the failure tone. */
  readonly isFailureOutcome: (value: string) => boolean
  /** The canonical action name for `value`, or `value` unchanged when no term matches. */
  readonly normalizeAction: (value: string) => string
  /** The canonical outcome name for `value`, or `value` unchanged when no term matches. */
  readonly normalizeOutcome: (value: string) => string
  /**
   * The action values to send for `values`: each matched value becomes its
   * term's name and aliases, each unmatched value stays as given, and the
   * result is deduplicated in first-seen order.
   */
  readonly expandActions: (values: readonly string[]) => string[]
  /** The outcome values to send for `values`, expanded and deduplicated like `expandActions`. */
  readonly expandOutcomes: (values: readonly string[]) => string[]
  /** The action options in the server's order. */
  readonly actionOptions: readonly AuditVocabularyOption[]
  /** The outcome options in the server's order. */
  readonly outcomeOptions: readonly AuditVocabularyOption[]
}

// Only the audit module's two generic spellings carry a tone without a term;
// other spellings take a tone only when the vocabulary matches them.
const GENERIC_OUTCOME_TONES: Readonly<Record<string, AuditOutcomeTone>> = {
  success: 'success',
  failed: 'failure',
}

function indexByValue<
  T extends { readonly name: string; readonly aliases: readonly string[] },
>(terms: readonly T[]): ReadonlyMap<string, T> {
  const index = new Map<string, T>()
  for (const term of terms) {
    index.set(term.name, term)
    for (const alias of term.aliases) {
      index.set(alias, term)
    }
  }
  return index
}

function optionsOf(
  terms: readonly AuditVocabularyOption[],
): AuditVocabularyOption[] {
  return terms.map((term) => ({
    name: term.name,
    title: term.title,
    aliases: [...term.aliases],
  }))
}

function titleOf(term: { readonly title: string } | undefined): string | undefined {
  return term === undefined || term.title === '' ? undefined : term.title
}

function toneOfKind(kind: AuditAdminOutcomeTermKind): AuditOutcomeTone {
  switch (kind) {
    case 'success':
      return 'success'
    case 'failure':
      return 'failure'
    default:
      return 'neutral'
  }
}

function expand<T extends { readonly name: string; readonly aliases: readonly string[] }>(
  values: readonly string[],
  index: ReadonlyMap<string, T>,
): string[] {
  const expanded = new Set<string>()
  for (const value of values) {
    const term = index.get(value)
    if (term === undefined) {
      expanded.add(value)
      continue
    }
    expanded.add(term.name)
    for (const alias of term.aliases) {
      expanded.add(alias)
    }
  }
  return [...expanded]
}

/**
 * Builds the lookup over `vocabulary`. An absent vocabulary resolves no terms,
 * leaves values unchanged and gives only the generic `success` and `failed`
 * outcome spellings a tone.
 */
export function buildAuditVocabularyLookup(
  vocabulary: AuditAdminVocabulary | undefined,
): AuditVocabularyLookup {
  const actions = vocabulary?.actions ?? []
  const outcomes = vocabulary?.outcomes ?? []
  const actionIndex = indexByValue(actions)
  const outcomeIndex = indexByValue(outcomes)
  const normalizeAction = (value: string): string =>
    actionIndex.get(value)?.name ?? value
  const normalizeOutcome = (value: string): string =>
    outcomeIndex.get(value)?.name ?? value
  const outcomeTone = (value: string): AuditOutcomeTone => {
    const matched = outcomeIndex.get(value)
    if (matched !== undefined) {
      return toneOfKind(matched.kind)
    }
    return GENERIC_OUTCOME_TONES[value] ?? 'neutral'
  }

  return {
    findAction: (value) => actionIndex.get(value),
    findOutcome: (value) => outcomeIndex.get(value),
    actionDisplayName: (value) => titleOf(actionIndex.get(value)),
    outcomeDisplayName: (value) => titleOf(outcomeIndex.get(value)),
    outcomeTone,
    isFailureOutcome: (value) => outcomeTone(value) === 'failure',
    normalizeAction,
    normalizeOutcome,
    expandActions: (values) => expand(values, actionIndex),
    expandOutcomes: (values) => expand(values, outcomeIndex),
    actionOptions: optionsOf(actions),
    outcomeOptions: optionsOf(outcomes),
  }
}

/**
 * The lookup for an absent vocabulary: it resolves no terms and gives only the
 * generic `success` and `failed` outcome spellings a tone.
 */
export const EMPTY_VOCABULARY = buildAuditVocabularyLookup(undefined)

/** Whether the vocabulary read holds an answer, is still waiting or failed without one. */
export type AuditVocabularyReadStatus = 'pending' | 'ready' | 'failed'

/** The audit vocabulary read and the lookup over its answer. */
export interface AuditVocabularyRead {
  /**
   * The lookup over the answered vocabulary; until an answer arrives and after
   * a failed read it resolves no terms and gives only the generic outcome spellings a tone.
   */
  readonly lookup: AuditVocabularyLookup
  /**
   * `pending` holds no answer yet, `ready` holds one (possibly retained from
   * an earlier language), and `failed` ended without one.
   */
  readonly status: AuditVocabularyReadStatus
  /** Re-reads the vocabulary. */
  readonly refetch: () => void
}

/**
 * Reads the audit vocabulary through the operations bundle and memoizes the
 * lookup over its answer.
 */
export function useAuditVocabulary(): AuditVocabularyRead {
  const operations = useAdminOperations()
  const vocabulary = operations.useAuditVocabulary()
  const data = vocabulary.data
  const lookup = useMemo(() => buildAuditVocabularyLookup(data), [data])
  const status: AuditVocabularyReadStatus =
    data !== undefined ? 'ready' : vocabulary.isError ? 'failed' : 'pending'
  const refetch = useCallback(() => {
    void vocabulary.refetch()
  }, [vocabulary.refetch])
  return { lookup, status, refetch }
}
