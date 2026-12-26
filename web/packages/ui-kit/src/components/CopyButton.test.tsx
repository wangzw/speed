
import { createRef } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { waitForCondition } from '@speed/test-utils/wait'
import { restoreRealTimers } from '@speed/test-utils/timers'
import { act, fireEvent, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { CopyButton } from './CopyButton.js'
import { renderWithProviders } from '../../test-utils/render.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }

function renderTemplate(
  template: string,
  vars: Record<string, string | number>,
): string {
  return Object.entries(vars).reduce(
    (out, [key, value]) => out.replaceAll(`{{${key}}}`, String(value)),
    template,
  )
}

function stubClipboard() {
  const writeText = vi.fn().mockResolvedValue(undefined)
  Object.defineProperty(navigator, 'clipboard', {
    configurable: true,
    value: { writeText },
  })
  return writeText
}

describe('CopyButton', () => {
  afterEach(() => {
    Reflect.deleteProperty(navigator, 'clipboard')
  })

  it('copies the value and announces it with the namespace default', async () => {
    const user = userEvent.setup()
    const writeText = stubClipboard()
    renderWithProviders(<CopyButton value="member-1" />)

    const button = screen.getByRole('button', {
      name: renderTemplate(zhCN.copyButton.copyLabel, { value: 'member-1' }),
    })
    await user.click(button)

    await waitForCondition(() => expect(writeText).toHaveBeenCalledWith('member-1'))
    const announcement = await screen.findByText(
      renderTemplate(zhCN.copyButton.copiedLabel, { value: 'member-1' }),
    )
    expect(announcement).toHaveAttribute('role', 'status')
  })

  it('takes the caller label and announcement over the defaults', async () => {
    const user = userEvent.setup()
    stubClipboard()
    renderWithProviders(
      <CopyButton
        value="token-1"
        label="Copy the token"
        copiedLabel="Token copied"
      />,
    )

    const button = screen.getByRole('button', { name: 'Copy the token' })
    await user.click(button)
    expect(await screen.findByText('Token copied')).toHaveAttribute(
      'role',
      'status',
    )
  })

  it('renders a text button when a visible label is given', () => {
    renderWithProviders(
      <CopyButton
        value="token-1"
        label="Copy the token"
        visibleLabel="Copy"
      />,
    )
    const button = screen.getByRole('button', { name: 'Copy the token' })
    expect(button).toHaveTextContent('Copy')
    expect(within(button).getByText('Copy')).toBeVisible()
    expect(within(button).getByText(zhCN.copyButton.copied)).not.toBeVisible()
  })

  it('confirms a copy on the text button and returns to its label after two seconds', async () => {
    vi.useFakeTimers()
    try {
      stubClipboard()
      renderWithProviders(
        <CopyButton
          value="token-1"
          label="Copy the token"
          visibleLabel="Copy"
        />,
      )
      const button = screen.getByRole('button', { name: 'Copy the token' })

      fireEvent.click(button)
      await act(async () => {
        await vi.advanceTimersByTimeAsync(0)
      })
      expect(screen.getByRole('button', { name: 'Copy the token' })).toBe(
        button,
      )
      expect(within(button).getByText(zhCN.copyButton.copied)).toBeVisible()
      expect(within(button).getByText('Copy')).not.toBeVisible()

      await act(async () => {
        await vi.advanceTimersByTimeAsync(2000)
      })
      expect(within(button).getByText('Copy')).toBeVisible()
      expect(within(button).getByText(zhCN.copyButton.copied)).not.toBeVisible()
    } finally {
      await restoreRealTimers()
    }
  })

  it('leaves the text button unchanged when the clipboard is unavailable', async () => {
    const user = userEvent.setup()
    Reflect.deleteProperty(navigator, 'clipboard')
    renderWithProviders(
      <CopyButton
        value="token-1"
        label="Copy the token"
        visibleLabel="Copy"
      />,
    )
    const button = screen.getByRole('button', { name: 'Copy the token' })
    await user.click(button)
    expect(within(button).getByText('Copy')).toBeVisible()
    expect(within(button).getByText(zhCN.copyButton.copied)).not.toBeVisible()
  })

  it('stays silent when the Clipboard API is unavailable', async () => {
    const user = userEvent.setup()
    Reflect.deleteProperty(navigator, 'clipboard')
    renderWithProviders(<CopyButton value="member-1" />)

    const button = screen.getByRole('button', {
      name: renderTemplate(zhCN.copyButton.copyLabel, { value: 'member-1' }),
    })
    await user.click(button)
    expect(
      screen.queryByText(
        renderTemplate(zhCN.copyButton.copiedLabel, { value: 'member-1' }),
      ),
    ).toBeNull()
  })

  it('refuses to shrink when pinned', () => {
    renderWithProviders(<CopyButton value="member-1" pinned />)
    expect(
      screen.getByRole('button', {
        name: renderTemplate(zhCN.copyButton.copyLabel, { value: 'member-1' }),
      }),
    ).toHaveStyle({ flexShrink: '0' })
  })

  it('forwards sx, className and ref to the copy control', () => {
    const ref = createRef<HTMLButtonElement>()
    renderWithProviders(
      <CopyButton
        value="member-1"
        ref={ref}
        className="host-copy"
        sx={{ mt: 4 }}
      />,
    )
    const button = screen.getByRole('button', {
      name: renderTemplate(zhCN.copyButton.copyLabel, { value: 'member-1' }),
    })
    expect(button).toHaveClass('host-copy')
    expect(button).toBe(ref.current)
    expect(button).toHaveStyle({ marginTop: '32px' })
  })
})
