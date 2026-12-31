import { useState } from 'react'
import { describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { buttonClasses } from '@mui/material/Button'
import { enableThemeExitDuration } from '../../test-utils/motion.js'
import { renderWithProviders } from '../../test-utils/render.js'
import { PendingConfirmDialog, usePendingConfirm } from './confirm.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }

interface HostProps {
  readonly variant?: 'default' | 'danger'
  readonly acknowledgement?: string
}

function Host({ variant, acknowledgement }: HostProps) {
  const state = usePendingConfirm()
  const [ran, setRan] = useState(0)
  return (
    <>
      <button
        type="button"
        onClick={() =>
          state.ask({
            title: 'Title',
            message: 'Message',
            confirmLabel: 'Do it',
            variant,
            acknowledgement,
            run: () => setRan((count) => count + 1),
          })
        }
      >
        open
      </button>
      <span data-testid="ran">{ran}</span>
      <PendingConfirmDialog state={state} cancelLabel={zhCN.common.cancel} />
    </>
  )
}

describe('PendingConfirmDialog', () => {
  it('keeps the default variant confirm button out of the danger tone', async () => {
    enableThemeExitDuration()
    const user = userEvent.setup()
    renderWithProviders(<Host variant="default" />)
    await user.click(screen.getByRole('button', { name: 'open' }))

    const confirm = screen.getByRole('button', { name: 'Do it' })
    expect(confirm).toHaveClass(buttonClasses.colorPrimary)
    expect(confirm).not.toHaveClass(buttonClasses.colorError)
    await user.click(confirm)
    expect(screen.getByTestId('ran')).toHaveTextContent('1')
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument(),
    )
  })

  it('hands the acknowledgement to the dialog as a required checkbox', async () => {
    const user = userEvent.setup()
    renderWithProviders(<Host acknowledgement="I understand" />)
    await user.click(screen.getByRole('button', { name: 'open' }))

    const confirm = screen.getByRole('button', { name: 'Do it' })
    expect(confirm).toHaveAttribute('aria-disabled', 'true')
    await user.click(confirm)
    expect(screen.getByTestId('ran')).toHaveTextContent('0')

    await user.click(screen.getByRole('checkbox', { name: 'I understand' }))
    expect(confirm).not.toHaveAttribute('aria-disabled', 'true')
    await user.click(confirm)
    expect(screen.getByTestId('ran')).toHaveTextContent('1')
  })
})
