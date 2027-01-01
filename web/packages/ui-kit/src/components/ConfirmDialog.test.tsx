
import { createRef, useState } from 'react'
import { act, fireEvent, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { buttonClasses } from '@mui/material/Button'
import { useTheme } from '@mui/material/styles'
import { switchLanguage } from '@speed/i18n'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }
import enUS from '../locales/en-US.json' with { type: 'json' }
import { renderWithProviders } from '../../test-utils/render.js'
import { expectNoAxeViolations } from '../../test-utils/axe.js'
import { ConfirmDialog } from './ConfirmDialog.js'

function OpenFromPage() {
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

function ErrorMainProbe() {
  return (
    <span
      data-testid="error-main"
      style={{ color: useTheme().palette.error.main }}
    />
  )
}

function setup(overrides: Record<string, unknown> = {}) {
  const onConfirm = vi.fn()
  const onCancel = vi.fn()
  const utils = renderWithProviders(
    <ConfirmDialog open onConfirm={onConfirm} onCancel={onCancel} {...overrides} />,
  )
  return { onConfirm, onCancel, ...utils }
}

describe('ConfirmDialog', () => {
  it('renders nothing while closed', () => {
    const { queryByRole } = renderWithProviders(
      <ConfirmDialog open={false} onConfirm={vi.fn()} onCancel={vi.fn()} />,
    )
    expect(queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('renders the built-in zh-CN title, message and button labels', () => {
    const { getByRole, getByText } = setup()
    expect(getByRole('dialog')).toBeInTheDocument()
    expect(getByText(zhCN.confirmDialog.title)).toBeInTheDocument()
    expect(getByText(zhCN.confirmDialog.message)).toBeInTheDocument()
    expect(
      getByRole('button', { name: zhCN.confirmDialog.confirmLabel }),
    ).toBeInTheDocument()
    expect(
      getByRole('button', { name: zhCN.confirmDialog.cancelLabel }),
    ).toBeInTheDocument()
  })

  it('switches built-in texts to en-US when the language changes', async () => {
    const { i18n, getByRole, getByText, queryByText } = setup()
    await act(async () => {
      await switchLanguage(i18n, 'en-US')
    })
    expect(getByText(enUS.confirmDialog.title)).toBeInTheDocument()
    expect(getByText(enUS.confirmDialog.message)).toBeInTheDocument()
    expect(
      getByRole('button', { name: enUS.confirmDialog.confirmLabel }),
    ).toBeInTheDocument()
    expect(queryByText(zhCN.confirmDialog.title)).not.toBeInTheDocument()
  })

  it('lets title, message and both labels be overridden', () => {
    const { getByRole, getByText, queryByText } = setup({
      title: 'Remove patient record?',
      message: 'All scans and attachments are deleted permanently.',
      confirmLabel: 'Delete permanently',
      cancelLabel: 'Keep record',
    })
    expect(getByText('Remove patient record?')).toBeInTheDocument()
    expect(
      getByText('All scans and attachments are deleted permanently.'),
    ).toBeInTheDocument()
    expect(getByRole('button', { name: 'Delete permanently' })).toBeInTheDocument()
    expect(getByRole('button', { name: 'Keep record' })).toBeInTheDocument()
    expect(queryByText(zhCN.confirmDialog.title)).not.toBeInTheDocument()
  })

  it('fires onConfirm once on the confirm click and never onCancel', async () => {
    const { onConfirm, onCancel, getByRole } = setup()
    const user = userEvent.setup()
    await user.click(getByRole('button', { name: zhCN.confirmDialog.confirmLabel }))
    expect(onConfirm).toHaveBeenCalledTimes(1)
    expect(onCancel).not.toHaveBeenCalled()
  })

  it('fires onCancel on the cancel button and never onConfirm', async () => {
    const { onConfirm, onCancel, getByRole } = setup()
    const user = userEvent.setup()
    await user.click(getByRole('button', { name: zhCN.confirmDialog.cancelLabel }))
    expect(onCancel).toHaveBeenCalledTimes(1)
    expect(onConfirm).not.toHaveBeenCalled()
  })

  it('fires onCancel on Escape and never onConfirm', () => {
    const { onConfirm, onCancel, getByRole } = setup()
    fireEvent.keyDown(getByRole('dialog'), { key: 'Escape' })
    expect(onCancel).toHaveBeenCalledTimes(1)
    expect(onConfirm).not.toHaveBeenCalled()
  })

  it('paints the danger variant confirm button with the error role', () => {
    const { getByRole } = setup({ variant: 'danger' })
    expect(getByRole('button', { name: zhCN.confirmDialog.confirmLabel })).toHaveClass(
      buttonClasses.colorError,
    )
  })

  it('keeps the default variant confirm button in the primary role', () => {
    const { getByRole } = setup()
    expect(getByRole('button', { name: zhCN.confirmDialog.confirmLabel })).toHaveClass(
      buttonClasses.colorPrimary,
    )
  })

  it('leads the danger variant title with an error-coloured warning icon outside its name', () => {
    const { getByRole, getByTestId } = renderWithProviders(
      <>
        <ErrorMainProbe />
        <ConfirmDialog
          open
          variant="danger"
          title="Delete Acme?"
          onConfirm={vi.fn()}
          onCancel={vi.fn()}
        />
      </>,
    )
    const title = getByRole('heading', { name: 'Delete Acme?' })
    const icon = title.querySelector('svg')
    expect(icon).not.toBeNull()
    expect(icon).toHaveAttribute('aria-hidden', 'true')
    expect(title.firstElementChild?.contains(icon)).toBe(true)
    expect(getByRole('dialog', { name: 'Delete Acme?' })).toBeInTheDocument()
    expect(getComputedStyle(icon?.parentElement as HTMLElement).color).toBe(
      getComputedStyle(getByTestId('error-main')).color,
    )
  })

  it('keeps the default variant title to its text alone', () => {
    const { getByRole } = setup({ title: 'Publish the draft?' })
    const title = getByRole('heading', { name: 'Publish the draft?' })
    expect(title.querySelector('svg')).toBeNull()
    expect(title.childNodes).toHaveLength(1)
    expect(title.firstChild?.nodeType).toBe(Node.TEXT_NODE)
  })

  it('non-danger variant confirms on exactly one click', async () => {
    const { onConfirm, onCancel, getByRole } = setup({ variant: 'default' })
    const user = userEvent.setup()
    await user.click(getByRole('button', { name: zhCN.confirmDialog.confirmLabel }))
    expect(onConfirm).toHaveBeenCalledTimes(1)
    expect(onCancel).not.toHaveBeenCalled()
  })

  it('danger variant confirms on one click, keeps its label and renders no live region', async () => {
    const { onConfirm, onCancel, getByRole, queryByRole } = setup({
      variant: 'danger',
      confirmLabel: 'Delete account',
    })
    const user = userEvent.setup()
    const confirm = getByRole('button', { name: 'Delete account' })
    await user.click(confirm)
    expect(onConfirm).toHaveBeenCalledTimes(1)
    expect(onCancel).not.toHaveBeenCalled()
    expect(getByRole('button', { name: 'Delete account' })).toBe(confirm)
    expect(queryByRole('status')).not.toBeInTheDocument()
  })

  it('acknowledgement: keeps the confirm button unavailable with a reason until the box is ticked', async () => {
    const ACK = 'I understand this cannot be undone'
    const { onConfirm, getByRole } = setup({
      variant: 'danger',
      acknowledgement: ACK,
    })
    const user = userEvent.setup()
    const confirm = getByRole('button', { name: zhCN.confirmDialog.confirmLabel })
    expect(confirm).toHaveAttribute('aria-disabled', 'true')
    expect(confirm).toHaveAccessibleDescription(
      zhCN.confirmDialog.acknowledgeRequired,
    )
    fireEvent.click(confirm)
    expect(onConfirm).not.toHaveBeenCalled()

    const box = getByRole('checkbox', { name: ACK })
    expect(box).not.toBeChecked()
    await user.click(box)
    expect(box).toBeChecked()
    expect(confirm).not.toHaveAttribute('aria-disabled', 'true')
    await user.click(confirm)
    expect(onConfirm).toHaveBeenCalledTimes(1)
  })

  it('acknowledgement: stays outside aria-describedby, after message and children', () => {
    const ACK = 'I understand this cannot be undone'
    const CHILD_TEXT = 'typed name'
    const { getByRole } = setup({
      acknowledgement: ACK,
      children: <p>{CHILD_TEXT}</p>,
    })
    const dialog = getByRole('dialog')
    const description = document.getElementById(dialog.getAttribute('aria-describedby')!)
    expect(description).not.toHaveTextContent(ACK)
    expect(description).not.toHaveTextContent(CHILD_TEXT)
    const box = getByRole('checkbox', { name: ACK })
    const child = screen.getByText(CHILD_TEXT)
    expect(
      child.compareDocumentPosition(box) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
  })

  it('acknowledgement: starts unticked every time the dialog opens', async () => {
    const ACK = 'I understand this cannot be undone'
    const user = userEvent.setup()
    const { getByRole, rerender, onConfirm, onCancel } = setup({
      variant: 'danger',
      acknowledgement: ACK,
    })
    await user.click(getByRole('checkbox', { name: ACK }))
    expect(getByRole('checkbox', { name: ACK })).toBeChecked()

    rerender(
      <ConfirmDialog
        open={false}
        variant="danger"
        acknowledgement={ACK}
        onConfirm={onConfirm}
        onCancel={onCancel}
      />,
    )
    rerender(
      <ConfirmDialog
        open
        variant="danger"
        acknowledgement={ACK}
        onConfirm={onConfirm}
        onCancel={onCancel}
      />,
    )
    expect(getByRole('checkbox', { name: ACK })).not.toBeChecked()
    expect(
      getByRole('button', { name: zhCN.confirmDialog.confirmLabel }),
    ).toHaveAttribute('aria-disabled', 'true')
  })

  it('acknowledgement: stays ticked while the host keeps the dialog open busy', async () => {
    const ACK = 'I understand this cannot be undone'
    const user = userEvent.setup()
    function Harness() {
      const [loading, setLoading] = useState(false)
      return (
        <ConfirmDialog
          open
          variant="danger"
          acknowledgement={ACK}
          confirmLoading={loading}
          onConfirm={() => setLoading(true)}
          onCancel={() => undefined}
        />
      )
    }
    renderWithProviders(<Harness />)
    const box = screen.getByRole('checkbox', { name: ACK })
    await user.click(box)
    await user.click(
      screen.getByRole('button', { name: zhCN.confirmDialog.confirmLabel }),
    )
    const confirm = screen.getByRole('button', {
      name: zhCN.confirmDialog.confirmLabel,
    })
    await waitFor(() => expect(confirm).toHaveAttribute('aria-busy', 'true'))
    expect(box).toBeChecked()
  })

  it('acknowledgement and confirmDisabled: both must be satisfied and confirmDisabledReason wins', async () => {
    const ACK = 'I understand this cannot be undone'
    const REASON = 'Accept the terms first.'
    const user = userEvent.setup()
    const onConfirm = vi.fn()
    function Harness() {
      const [disabled, setDisabled] = useState(true)
      return (
        <ConfirmDialog
          open
          variant="danger"
          acknowledgement={ACK}
          confirmDisabled={disabled}
          confirmDisabledReason={REASON}
          onConfirm={onConfirm}
          onCancel={() => undefined}
        >
          <button type="button" onClick={() => setDisabled(false)}>
            enable
          </button>
        </ConfirmDialog>
      )
    }
    renderWithProviders(<Harness />)
    const confirm = () =>
      screen.getByRole('button', { name: zhCN.confirmDialog.confirmLabel })
    expect(confirm()).toHaveAttribute('aria-disabled', 'true')
    expect(confirm()).toHaveAccessibleDescription(REASON)

    await user.click(screen.getByRole('checkbox', { name: ACK }))
    expect(confirm()).toHaveAttribute('aria-disabled', 'true')
    expect(confirm()).toHaveAccessibleDescription(REASON)

    await user.click(screen.getByRole('button', { name: 'enable' }))
    expect(confirm()).not.toHaveAttribute('aria-disabled', 'true')
    await user.click(confirm())
    expect(onConfirm).toHaveBeenCalledTimes(1)
  })

  it('danger variant puts initial focus on the cancel button', () => {
    const { getByRole } = setup({ variant: 'danger' })
    expect(
      getByRole('button', { name: zhCN.confirmDialog.cancelLabel }),
    ).toHaveFocus()
  })

  it('danger variant with initialFocus="host" leaves focus to the host children', () => {
    const { getByRole } = setup({
      variant: 'danger',
      initialFocus: 'host',
      children: <input autoFocus aria-label="name" />,
    })
    expect(getByRole('textbox', { name: 'name' })).toHaveFocus()
    expect(
      getByRole('button', { name: zhCN.confirmDialog.cancelLabel }),
    ).not.toHaveFocus()
  })

  it('default variant keeps its existing initial focus', () => {
    const { getByRole } = setup()
    expect(getByRole('dialog')).toHaveFocus()
    expect(
      getByRole('button', { name: zhCN.confirmDialog.cancelLabel }),
    ).not.toHaveFocus()
  })

  it('confirmLoading: both exits are inert, focusable and report unavailable', () => {
    const { onConfirm, onCancel, getByRole } = setup({ confirmLoading: true })
    const confirm = getByRole('button', { name: zhCN.confirmDialog.confirmLabel })
    expect(confirm).toHaveAttribute('aria-disabled', 'true')
    fireEvent.click(confirm)
    expect(onConfirm).not.toHaveBeenCalled()

    const cancel = getByRole('button', { name: zhCN.confirmDialog.cancelLabel })
    expect(cancel).toHaveAttribute('aria-disabled', 'true')
    fireEvent.click(cancel)
    expect(onCancel).not.toHaveBeenCalled()
  })

  it('confirmLoading: Escape does not cancel while busy', () => {
    const { onCancel, getByRole } = setup({ confirmLoading: true })
    fireEvent.keyDown(getByRole('dialog'), { key: 'Escape' })
    expect(onCancel).not.toHaveBeenCalled()
  })

  it('confirmDisabled: makes only the confirm button unavailable, leaving cancel live', () => {
    const { onConfirm, onCancel, getByRole } = setup({ confirmDisabled: true })
    const confirm = getByRole('button', { name: zhCN.confirmDialog.confirmLabel })
    expect(confirm).toHaveAttribute('aria-disabled', 'true')
    fireEvent.click(confirm)
    expect(onConfirm).not.toHaveBeenCalled()

    const cancel = getByRole('button', { name: zhCN.confirmDialog.cancelLabel })
    expect(cancel).not.toHaveAttribute('aria-disabled', 'true')
    fireEvent.click(cancel)
    expect(onCancel).toHaveBeenCalledTimes(1)
  })

  it('confirmDisabled: carries the host-supplied reason as its accessible description', () => {
    const REASON = 'Accept the terms first.'
    const { getByRole } = setup({
      confirmDisabled: true,
      confirmDisabledReason: REASON,
    })
    const confirm = getByRole('button', {
      name: zhCN.confirmDialog.confirmLabel,
    })
    expect(confirm).toHaveAccessibleDescription(REASON)
  })

  it('confirmDisabled: can be cleared to confirm on one click', async () => {
    const user = userEvent.setup()
    const onConfirm = vi.fn()
    function Harness() {
      const [disabled, setDisabled] = useState(true)
      return (
        <ConfirmDialog
          open
          variant="danger"
          confirmDisabled={disabled}
          onConfirm={onConfirm}
          onCancel={() => undefined}
        >
          <button type="button" onClick={() => setDisabled(false)}>
            enable
          </button>
        </ConfirmDialog>
      )
    }
    renderWithProviders(<Harness />)
    const confirm = screen.getByRole('button', {
      name: zhCN.confirmDialog.confirmLabel,
    })
    expect(confirm).toHaveAttribute('aria-disabled', 'true')

    await user.click(screen.getByRole('button', { name: 'enable' }))
    const enabled = screen.getByRole('button', {
      name: zhCN.confirmDialog.confirmLabel,
    })
    await user.click(enabled)
    expect(onConfirm).toHaveBeenCalledTimes(1)
  })

  it('renders host children below the message, outside aria-describedby', () => {
    const CHILD_TEXT = 'I understand this cannot be undone'
    const utils = setup({ children: <p>{CHILD_TEXT}</p> })
    const dialog = utils.getByRole('dialog')
    const describedBy = dialog.getAttribute('aria-describedby')
    expect(describedBy).not.toBeNull()
    const description = document.getElementById(describedBy!)
    expect(description).toHaveTextContent(zhCN.confirmDialog.message)
    expect(description).not.toHaveTextContent(CHILD_TEXT)
    expect(utils.getByText(CHILD_TEXT)).toBeInTheDocument()
  })

  it('wires the dialog to its title and message ids', () => {
    const { getByRole } = setup()
    const dialog = getByRole('dialog')
    expect(dialog).toHaveAttribute('aria-labelledby')
    expect(dialog).toHaveAttribute('aria-describedby')
  })

  it('marks the page behind the dialog inert while open and lifts it on close', async () => {
    const user = userEvent.setup()
    const { container, getByRole } = renderWithProviders(<OpenFromPage />)
    expect(container).not.toHaveAttribute('inert')

    await user.click(getByRole('button', { name: 'Open dialog' }))
    await waitFor(() => expect(container).toHaveAttribute('inert'))
    expect(document.querySelector('.MuiModal-root')).not.toHaveAttribute('inert')

    await user.click(getByRole('button', { name: zhCN.confirmDialog.cancelLabel }))
    await waitFor(() => expect(container).not.toHaveAttribute('inert'))
  })

  it('passes axe over an open dialog', async () => {
    setup()
    await expectNoAxeViolations()
  })

  it('forwards sx, className and ref to the dialog root', () => {
    const ref = createRef<HTMLDivElement>()
    renderWithProviders(
      <ConfirmDialog
        open
        ref={ref}
        className="host-dialog"
        sx={{ mt: 4 }}
        onConfirm={vi.fn()}
        onCancel={vi.fn()}
      />,
    )
    expect(ref.current).not.toBeNull()
    expect(ref.current).toHaveClass('host-dialog')
    expect(ref.current).toHaveStyle({ marginTop: '32px' })
  })
})
