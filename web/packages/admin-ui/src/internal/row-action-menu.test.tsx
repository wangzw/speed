import { useState } from 'react'
import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useTheme } from '@mui/material/styles'
import { renderWithProviders } from '../../test-utils/render.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }
import enUS from '../locales/en-US.json' with { type: 'json' }
import { RowActionMenu } from './row-action-menu.js'
import type { RowAction } from './row-action-menu.js'

const TRIGGER = 'Actions for Ada'

function trigger(): HTMLElement {
  return screen.getByRole('button', { name: TRIGGER })
}

function UnavailableAfterSelect({ initiallyDisabled = false }) {
  const [disabled, setDisabled] = useState(initiallyDisabled)
  const actions: readonly RowAction[] = [
    {
      key: 'revoke',
      label: 'Revoke',
      onSelect: () => setDisabled(true),
    },
  ]
  return (
    <RowActionMenu label={TRIGGER} actions={actions} disabled={disabled} />
  )
}

function ErrorMainProbe() {
  return (
    <span
      data-testid="error-main"
      style={{ color: useTheme().palette.error.main }}
    />
  )
}

const BUNDLES = [
  ['zh-CN', zhCN],
  ['en-US', enUS],
] as const

describe('RowActionMenu', () => {
  it('names the trigger for what it holds, apart from the actions column it sits in', () => {
    for (const [language, bundle] of BUNDLES) {
      const { unmount } = renderWithProviders(
        <RowActionMenu
          label={TRIGGER}
          actions={[{ key: 'revoke', label: 'Revoke', onSelect: () => undefined }]}
        />,
        { language },
      )
      const visible = trigger().textContent
      expect(visible).toBe(bundle.common.actions)
      for (const header of [
        bundle.permissions.roles.column.actions,
        bundle.invitations.column.actions,
        bundle.sso.column.actions,
      ]) {
        expect(visible).not.toBe(header)
      }
      unmount()
    }
  })

  it('keeps the visible text inside every caller accessible name', () => {
    for (const [, bundle] of BUNDLES) {
      const visible = bundle.common.actions.toLowerCase()
      for (const template of [
        bundle.permissions.roles.actionsAria,
        bundle.invitations.actionsAria,
        bundle.sso.actionsAria,
        bundle.sso.domains.actionsAria,
      ]) {
        expect(template.toLowerCase()).toContain(visible)
      }
    }
  })

  it('paints a danger-toned item, label and icon alike, in the error colour', async () => {
    const user = userEvent.setup()
    renderWithProviders(
      <>
        <ErrorMainProbe />
        <RowActionMenu
          label={TRIGGER}
          actions={[
            { key: 'edit', label: 'Edit', onSelect: () => undefined },
            {
              key: 'delete',
              label: 'Delete',
              tone: 'danger',
              onSelect: () => undefined,
            },
          ]}
        />
      </>,
    )

    await user.click(trigger())
    const danger = await screen.findByRole('menuitem', { name: 'Delete' })
    const ordinary = screen.getByRole('menuitem', { name: 'Edit' })
    expect(ordinary.querySelector('svg')).toBeNull()
    const icon = danger.querySelector('svg')
    expect(icon).not.toBeNull()
    expect(icon).toHaveAttribute('aria-hidden', 'true')
    const labelColor = getComputedStyle(danger).color
    expect(labelColor).not.toBe(getComputedStyle(ordinary).color)
    expect(labelColor).toBe(
      getComputedStyle(screen.getByTestId('error-main')).color,
    )
    expect(getComputedStyle(icon?.parentElement as HTMLElement).color).toBe(
      labelColor,
    )
  })

  it('keeps focus on the trigger and refuses reopening once its write starts', async () => {
    const user = userEvent.setup()
    renderWithProviders(<UnavailableAfterSelect />)

    await user.click(trigger())
    await user.click(await screen.findByRole('menuitem', { name: 'Revoke' }))

    expect(document.activeElement).toBe(trigger())
    expect(trigger()).toHaveAttribute('aria-disabled', 'true')

    await user.click(trigger())
    expect(screen.queryByRole('menuitem', { name: 'Revoke' })).toBeNull()
  })

  it('keeps the unavailable trigger focusable and refuses activation', async () => {
    const user = userEvent.setup()
    renderWithProviders(<UnavailableAfterSelect initiallyDisabled />)

    const unavailableTrigger = trigger()
    expect(unavailableTrigger).toHaveAttribute('aria-disabled', 'true')
    expect(unavailableTrigger).not.toBeDisabled()

    unavailableTrigger.focus()
    expect(document.activeElement).toBe(unavailableTrigger)

    await user.click(unavailableTrigger)
    expect(screen.queryByRole('menuitem', { name: 'Revoke' })).toBeNull()

    await user.keyboard('{Enter}')
    expect(screen.queryByRole('menuitem', { name: 'Revoke' })).toBeNull()

    await user.keyboard(' ')
    expect(screen.queryByRole('menuitem', { name: 'Revoke' })).toBeNull()
  })

  it('marks the page behind the open menu inert', async () => {
    const user = userEvent.setup()
    const { container } = renderWithProviders(
      <RowActionMenu
        label={TRIGGER}
        actions={[{ key: 'revoke', label: 'Revoke', onSelect: () => undefined }]}
      />,
    )

    await user.click(trigger())
    const menu = await screen.findByRole('menu')
    expect(container).toHaveAttribute('inert')
    expect(menu).not.toHaveAttribute('inert')
  })
})
