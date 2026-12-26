
import { describe, expect, it } from 'vitest'
import { StrictMode, useState } from 'react'
import { screen, waitFor } from '@testing-library/react'
import { page, userEvent } from 'vitest/browser'
import enUS from '../locales/en-US.json' with { type: 'json' }
import { renderWithProviders } from '../../test-utils/render.js'
import { expectFocusTrapWalk } from '../../test-utils/focus-walk.js'
import { ConfirmDialog } from './ConfirmDialog.js'

function LoadingOnConfirm() {
  const [loading, setLoading] = useState(false)
  return (
    <ConfirmDialog
      open
      confirmLoading={loading}
      onConfirm={() => setLoading(true)}
      onCancel={() => undefined}
    />
  )
}

function DialogFromPage() {
  const [open, setOpen] = useState(false)
  return (
    <>
      <button type="button" onClick={() => setOpen(true)}>
        Open dialog
      </button>
      <ConfirmDialog
        open={open}
        onConfirm={() => undefined}
        onCancel={() => setOpen(false)}
      />
    </>
  )
}

describe('ConfirmDialog in Chromium', () => {
  it('returns focus to the opener after Escape closes the dialog', async () => {
    renderWithProviders(<DialogFromPage />, { language: 'en-US' })
    const opener = await screen.findByRole('button', { name: 'Open dialog' })
    opener.focus()
    await userEvent.keyboard('{Enter}')

    const dialog = await screen.findByRole('dialog')
    await waitFor(() => expect(dialog.contains(document.activeElement)).toBe(true))

    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(document.activeElement).toBe(opener))
  })

  it('returns focus to the opener after Escape under StrictMode', async () => {
    renderWithProviders(
      <StrictMode>
        <DialogFromPage />
      </StrictMode>,
      { language: 'en-US' },
    )
    const opener = await screen.findByRole('button', { name: 'Open dialog' })
    opener.focus()
    await userEvent.keyboard('{Enter}')

    const dialog = await screen.findByRole('dialog')
    await waitFor(() => expect(dialog.contains(document.activeElement)).toBe(true))

    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(document.activeElement).toBe(opener))
  })

  it('keeps Tab and Shift+Tab inside the dialog', async () => {
    renderWithProviders(<DialogFromPage />, { language: 'en-US' })
    const opener = await screen.findByRole('button', { name: 'Open dialog' })
    opener.focus()
    await userEvent.keyboard('{Enter}')

    const dialog = await screen.findByRole('dialog')
    await waitFor(() => expect(dialog.contains(document.activeElement)).toBe(true))

    const press = (keys: string) => userEvent.keyboard(keys)
    await expectFocusTrapWalk(dialog, 'forward', { press })
    await expectFocusTrapWalk(dialog, 'backward', { press })
  })

  it('returns focus to the opener after the cancel button closes the dialog', async () => {
    renderWithProviders(<DialogFromPage />, { language: 'en-US' })
    const opener = await screen.findByRole('button', { name: 'Open dialog' })
    opener.focus()
    await userEvent.keyboard('{Enter}')

    const cancel = await screen.findByRole('button', {
      name: enUS.confirmDialog.cancelLabel,
    })
    await waitFor(() => expect(screen.getByRole('dialog').contains(document.activeElement)).toBe(true))
    await userEvent.click(cancel)

    await waitFor(() => expect(document.activeElement).toBe(opener))
  })

  it('keeps focus on the confirm button when the write starts', async () => {
    renderWithProviders(<LoadingOnConfirm />, { language: 'en-US' })

    const confirm = await screen.findByRole('button', {
      name: enUS.confirmDialog.confirmLabel,
    })
    await userEvent.click(confirm)
    await waitFor(() => {
      expect(confirm).toHaveAttribute('aria-busy', 'true')
    })
    expect(confirm).toHaveFocus()
  })

  it('confirms the danger variant on one click and keeps its label', async () => {
    let confirmed = 0
    renderWithProviders(
      <ConfirmDialog
        open
        variant="danger"
        confirmLabel="Delete account"
        onConfirm={() => {
          confirmed += 1
        }}
        onCancel={() => undefined}
      />,
      { language: 'en-US' },
    )

    const confirm = await screen.findByRole('button', {
      name: 'Delete account',
    })
    await userEvent.click(confirm)
    expect(confirmed).toBe(1)
    expect(confirm).toHaveTextContent('Delete account')
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
  })

  it('keeps the acknowledgement checkbox and label inside a 390px dialog', async () => {
    await page.viewport(390, 844)
    const label = 'I understand the consequences above; this cannot be undone'
    renderWithProviders(
      <ConfirmDialog
        open
        variant="danger"
        acknowledgement={label}
        onConfirm={() => undefined}
        onCancel={() => undefined}
      />,
      { language: 'en-US' },
    )
    const dialog = await screen.findByRole('dialog')
    const box = screen.getByRole('checkbox', { name: label })
    const labelNode = box.closest('label')
    expect(labelNode).not.toBeNull()
    const dialogBox = dialog.getBoundingClientRect()
    const boxRect = box.getBoundingClientRect()
    const labelRect = labelNode!.getBoundingClientRect()
    expect(dialog.scrollWidth).toBeLessThanOrEqual(dialog.clientWidth + 0.5)
    expect(boxRect.left).toBeGreaterThanOrEqual(dialogBox.left - 0.5)
    expect(labelRect.right).toBeLessThanOrEqual(dialogBox.right + 0.5)

    const icon = box.closest('.MuiCheckbox-root')!.querySelector('svg')!
    const labelText = labelNode!.querySelector('.MuiFormControlLabel-label')!
    const range = document.createRange()
    range.selectNodeContents(labelText)
    const lines = [...range.getClientRects()]
    expect(lines.length).toBeGreaterThan(1)
    const firstLineCenter = (lines[0]!.top + lines[0]!.bottom) / 2
    const iconBox = icon.getBoundingClientRect()
    const iconCenter = (iconBox.top + iconBox.bottom) / 2
    expect(Math.abs(firstLineCenter - iconCenter)).toBeLessThanOrEqual(2)
  })
})
