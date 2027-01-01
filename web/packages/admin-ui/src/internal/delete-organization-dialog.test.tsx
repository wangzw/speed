import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { buttonClasses } from '@mui/material/Button'
import { renderWithProviders } from '../../test-utils/render.js'
import { DeleteOrganizationDialog } from './delete-organization-dialog.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }

function confirmButton(): HTMLElement {
  return screen.getByRole('button', {
    name: zhCN.organizationDelete.confirmLabel,
  })
}

function nameInput(): HTMLElement {
  return screen.getByLabelText(zhCN.organizationDelete.nameLabel)
}

describe('DeleteOrganizationDialog', () => {
  it('names the display name in the title and both names in the hint when they differ', async () => {
    renderWithProviders(
      <DeleteOrganizationDialog
        name="acme"
        displayName="演示组织"
        busy={false}
        onCancel={vi.fn()}
        onConfirm={vi.fn()}
      />,
    )
    expect(screen.getByText('删除组织“演示组织”')).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.organizationDelete.message),
    ).toBeInTheDocument()
    expect(
      screen.getByText('请输入组织名称“acme”，不是显示名“演示组织”。'),
    ).toBeInTheDocument()
    await waitFor(() => expect(nameInput()).toHaveFocus())
  })

  it('hints only the name when the display name matches it', () => {
    renderWithProviders(
      <DeleteOrganizationDialog
        name="acme"
        displayName="acme"
        busy={false}
        onCancel={vi.fn()}
        onConfirm={vi.fn()}
      />,
    )
    expect(screen.getByText('请输入组织名称“acme”。')).toBeInTheDocument()
    expect(
      screen.queryByText(/不是显示名/),
    ).not.toBeInTheDocument()
  })

  it('keeps confirm unavailable with the mismatch reason until the name matches, then confirms once', async () => {
    const onConfirm = vi.fn()
    const user = userEvent.setup()
    renderWithProviders(
      <DeleteOrganizationDialog
        name="acme"
        displayName="acme"
        busy={false}
        onCancel={vi.fn()}
        onConfirm={onConfirm}
      />,
    )
    expect(confirmButton()).toHaveAttribute('aria-disabled', 'true')
    expect(confirmButton()).toHaveAccessibleDescription(
      zhCN.organizationDelete.nameMismatch,
    )

    await user.type(nameInput(), 'ac')
    expect(confirmButton()).toHaveAttribute('aria-disabled', 'true')
    await user.click(confirmButton())
    expect(onConfirm).not.toHaveBeenCalled()

    await user.type(nameInput(), 'me')
    expect(confirmButton()).not.toHaveAttribute('aria-disabled', 'true')
    await user.click(confirmButton())
    expect(onConfirm).toHaveBeenCalledTimes(1)
  })

  it('starts empty every time it opens', async () => {
    const user = userEvent.setup()
    function Host() {
      const [open, setOpen] = useState(false)
      return (
        <>
          <button type="button" onClick={() => setOpen(true)}>
            open
          </button>
          {open ? (
            <DeleteOrganizationDialog
              name="acme"
              displayName="acme"
              busy={false}
              onCancel={() => setOpen(false)}
              onConfirm={vi.fn()}
            />
          ) : null}
        </>
      )
    }
    renderWithProviders(<Host />)
    await user.click(screen.getByRole('button', { name: 'open' }))
    await user.type(nameInput(), 'acme')
    expect(nameInput()).toHaveValue('acme')

    await user.click(
      screen.getByRole('button', { name: zhCN.common.cancel }),
    )
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'open' }))
    expect(nameInput()).toHaveValue('')
    expect(confirmButton()).toHaveAttribute('aria-disabled', 'true')
  })

  it('sets the name hint flush with the dialog text, as the transfer dialog sets its hint', () => {
    renderWithProviders(
      <DeleteOrganizationDialog
        name="acme"
        displayName="acme"
        busy={false}
        onCancel={vi.fn()}
        onConfirm={vi.fn()}
      />,
    )
    const hint = getComputedStyle(screen.getByText('请输入组织名称“acme”。'))
    const message = getComputedStyle(
      screen.getByText(zhCN.organizationDelete.message),
    )
    expect(hint.marginLeft).toBe(message.marginLeft)
    expect(hint.marginRight).toBe(message.marginRight)
  })

  it('paints the confirm button in the danger tone', () => {
    renderWithProviders(
      <DeleteOrganizationDialog
        name="acme"
        displayName="acme"
        busy={false}
        onCancel={vi.fn()}
        onConfirm={vi.fn()}
      />,
    )
    expect(confirmButton()).toHaveClass(buttonClasses.colorError)
  })
})
