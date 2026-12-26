/** Shared audit fixtures and chip selectors for the audit page and column suites. */

import { screen } from '@testing-library/react'
import type { AuditAdminVocabulary } from '@speed/api-sdk'
import { createAppTheme } from '@speed/ui-kit'

/** The app theme's monospace font family without its surrounding quotes. */
export const SPEED_MONO = createAppTheme().theme.typography.fontFamilyMono.replace(
  /['"]/g,
  '',
)

/** A vocabulary with titled actions, aliases and an outcome of each kind. */
export const VOCABULARY: AuditAdminVocabulary = {
  actions: [
    { name: 'authn.login', title: '', aliases: [] },
    { name: 'db.update', title: '写入数据库：更新', aliases: ['update'] },
    { name: 'settings.set', title: '修改设置', aliases: [] },
  ],
  outcomes: [
    { name: 'denied', title: '', kind: 'failure', aliases: [] },
    { name: 'failed', title: '失败', kind: 'failure', aliases: ['failure'] },
    { name: 'refused', title: '拒绝', kind: 'failure', aliases: [] },
    { name: 'success', title: '成功', kind: 'success', aliases: ['ok'] },
  ],
}

/** The visible texts of every chip in the document. */
export function chipTexts(): string[] {
  return Array.from(
    document.querySelectorAll('.MuiChip-root'),
    (chip) => chip.textContent ?? '',
  )
}

/** The visible texts of the chips in the autocomplete holding `label`'s input. */
export function chipsIn(label: string): string[] {
  const input = screen.getByLabelText(label)
  const root = input.closest('.MuiAutocomplete-root')
  return Array.from(
    root?.querySelectorAll('.MuiChip-root') ?? [],
    (chip) => chip.textContent ?? '',
  )
}
