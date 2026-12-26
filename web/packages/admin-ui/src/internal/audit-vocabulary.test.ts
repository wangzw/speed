import { describe, expect, it } from 'vitest'
import type { AuditAdminVocabulary } from '@speed/api-sdk'
import { buildAuditVocabularyLookup } from './audit-vocabulary.js'

const vocabulary: AuditAdminVocabulary = {
  actions: [
    { name: 'authn.login', title: '', aliases: [] },
    { name: 'db.update', title: '写入数据库：更新', aliases: ['update'] },
    { name: 'settings.set', title: '修改设置', aliases: [] },
  ],
  outcomes: [
    { name: 'failed', title: '失败', kind: 'failure', aliases: ['failure'] },
    { name: 'granted', title: '已授权', kind: 'success', aliases: [] },
    { name: 'noop', title: '', kind: 'other', aliases: [] },
    { name: 'other', title: '其他', kind: 'other', aliases: [] },
    { name: 'refused', title: '拒绝', kind: 'failure', aliases: [] },
    { name: 'success', title: '成功', kind: 'success', aliases: ['ok'] },
  ],
}

describe('buildAuditVocabularyLookup', () => {
  const lookup = buildAuditVocabularyLookup(vocabulary)

  it('finds the same term by name and by an older spelling', () => {
    expect(lookup.findAction('db.update')).toBe(vocabulary.actions[1])
    expect(lookup.findAction('update')).toBe(vocabulary.actions[1])
    expect(lookup.findOutcome('success')).toBe(vocabulary.outcomes[5])
    expect(lookup.findOutcome('ok')).toBe(vocabulary.outcomes[5])
    expect(lookup.findOutcome('failed')).toBe(vocabulary.outcomes[0])
    expect(lookup.findOutcome('failure')).toBe(vocabulary.outcomes[0])
  })

  it('returns no term for a value the vocabulary does not declare', () => {
    expect(lookup.findAction('http.get')).toBeUndefined()
    expect(lookup.findOutcome('denied')).toBeUndefined()
  })

  it('gives a display name only when the matching term has a non-empty title', () => {
    expect(lookup.actionDisplayName('db.update')).toBe('写入数据库：更新')
    expect(lookup.actionDisplayName('update')).toBe('写入数据库：更新')
    expect(lookup.actionDisplayName('authn.login')).toBeUndefined()
    expect(lookup.actionDisplayName('http.get')).toBeUndefined()
    expect(lookup.outcomeDisplayName('ok')).toBe('成功')
    expect(lookup.outcomeDisplayName('noop')).toBeUndefined()
    expect(lookup.outcomeDisplayName('denied')).toBeUndefined()
  })

  it('normalizes an older spelling to its term name and leaves other values unchanged', () => {
    expect(lookup.normalizeAction('update')).toBe('db.update')
    expect(lookup.normalizeAction('settings.set')).toBe('settings.set')
    expect(lookup.normalizeAction('http.get')).toBe('http.get')
    expect(lookup.normalizeOutcome('ok')).toBe('success')
    expect(lookup.normalizeOutcome('failure')).toBe('failed')
    expect(lookup.normalizeOutcome('denied')).toBe('denied')
  })

  it('expands selected values to their names and aliases, keeps unknown values and deduplicates', () => {
    expect(
      lookup.expandActions([
        'update',
        'db.update',
        'http.get',
        'http.get',
        'settings.set',
      ]),
    ).toEqual(['db.update', 'update', 'http.get', 'settings.set'])
    expect(
      lookup.expandOutcomes([
        'ok',
        'success',
        'failed',
        'denied',
        'failure',
        'denied',
      ]),
    ).toEqual(['success', 'ok', 'failed', 'failure', 'denied'])
  })

  it('takes outcome tones from the matched term kind', () => {
    expect(lookup.outcomeTone('ok')).toBe('success')
    expect(lookup.outcomeTone('refused')).toBe('failure')
    expect(lookup.outcomeTone('other')).toBe('neutral')
    expect(lookup.outcomeTone('noop')).toBe('neutral')
    expect(lookup.isFailureOutcome('refused')).toBe(true)
    expect(lookup.isFailureOutcome('ok')).toBe(false)
  })

  it('preserves the order and fields of both option groups', () => {
    const ordered = buildAuditVocabularyLookup({
      actions: [
        { name: 'z.action', title: 'Z', aliases: ['old.z'] },
        { name: 'a.action', title: '', aliases: [] },
      ],
      outcomes: [
        {
          name: 'z.outcome',
          title: 'Zed',
          kind: 'success',
          aliases: ['old.z'],
        },
        { name: 'a.outcome', title: 'Ay', kind: 'other', aliases: [] },
      ],
    })
    expect(ordered.actionOptions).toEqual([
      { name: 'z.action', title: 'Z', aliases: ['old.z'] },
      { name: 'a.action', title: '', aliases: [] },
    ])
    expect(ordered.outcomeOptions).toEqual([
      { name: 'z.outcome', title: 'Zed', aliases: ['old.z'] },
      { name: 'a.outcome', title: 'Ay', aliases: [] },
    ])
  })
})

describe('buildAuditVocabularyLookup without a vocabulary', () => {
  const lookup = buildAuditVocabularyLookup(undefined)

  it('gives only the generic success and failed spellings a tone', () => {
    expect(lookup.outcomeTone('success')).toBe('success')
    expect(lookup.outcomeTone('failed')).toBe('failure')
    for (const value of [
      'ok',
      'failure',
      'denied',
      'refused',
      'throttled',
      'other',
      'relaxed',
    ]) {
      expect(lookup.outcomeTone(value)).toBe('neutral')
    }
    expect(lookup.isFailureOutcome('failed')).toBe(true)
    expect(lookup.isFailureOutcome('success')).toBe(false)
    expect(lookup.isFailureOutcome('ok')).toBe(false)
  })

  it('resolves no terms, has no display names and no options, and leaves values unchanged', () => {
    expect(lookup.findAction('db.update')).toBeUndefined()
    expect(lookup.findOutcome('success')).toBeUndefined()
    expect(lookup.actionDisplayName('db.update')).toBeUndefined()
    expect(lookup.outcomeDisplayName('success')).toBeUndefined()
    expect(lookup.normalizeAction('update')).toBe('update')
    expect(lookup.normalizeOutcome('ok')).toBe('ok')
    expect(lookup.expandActions(['a', 'a', 'b'])).toEqual(['a', 'b'])
    expect(lookup.expandOutcomes(['a', 'b', 'a'])).toEqual(['a', 'b'])
    expect(lookup.actionOptions).toEqual([])
    expect(lookup.outcomeOptions).toEqual([])
  })
})

describe('buildAuditVocabularyLookup fallback', () => {
  it('recognizes the generic spellings for values no term matches even with a vocabulary', () => {
    const lookup = buildAuditVocabularyLookup({
      actions: [],
      outcomes: [
        { name: 'refused', title: '拒绝', kind: 'failure', aliases: [] },
      ],
    })
    expect(lookup.outcomeTone('success')).toBe('success')
    expect(lookup.outcomeTone('failed')).toBe('failure')
    expect(lookup.outcomeTone('ok')).toBe('neutral')
    expect(lookup.outcomeTone('refused')).toBe('failure')
  })
})
