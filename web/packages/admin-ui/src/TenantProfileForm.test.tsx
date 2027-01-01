import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import { glassThemePreset } from '@speed/theme-presets'
import { renderWithProviders } from '../test-utils/render.js'
import { TenantProfileForm } from './TenantProfileForm.js'
import type { TenantProfileFields } from './TenantProfileFields.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const EMPTY_FIELDS: TenantProfileFields = {
  displayName: '',
  description: '',
  contactEmail: '',
  website: '',
}

describe('TenantProfileForm', () => {
  it('rounds the single-line and multiline fields at the glass control radius', () => {
    renderWithProviders(
      <TenantProfileForm
        value={EMPTY_FIELDS}
        onChange={() => {}}
        onSubmit={() => {}}
        saving={false}
      />,
      { presets: [glassThemePreset], defaultPreset: glassThemePreset.id },
    )

    for (const label of [
      zhCN.tenantProfile.field.displayName,
      zhCN.tenantProfile.field.description,
    ]) {
      const root = screen
        .getByRole('textbox', { name: label })
        .closest('.MuiOutlinedInput-root')
      expect(root, label).not.toBeNull()
      expect(getComputedStyle(root as Element).borderRadius, label).toBe('12px')
    }
  })
})
