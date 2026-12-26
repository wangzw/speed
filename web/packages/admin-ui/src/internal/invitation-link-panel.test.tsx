
import { describe, expect, it, vi } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createAppTheme } from '@speed/ui-kit'
import { renderWithProviders } from '../../test-utils/render.js'
import { InvitationLinkPanel } from './invitation-link-panel.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }

function rgbOf(hex: string): string {
  const value = hex.replace('#', '')
  const channels = [0, 2, 4].map((offset) =>
    Number.parseInt(value.slice(offset, offset + 2), 16),
  )
  return `rgb(${channels.join(', ')})`
}

function fill(template: string, values: Record<string, string>): string {
  return Object.entries(values).reduce(
    (text, [name, value]) => text.replace(`{{${name}}}`, value),
    template,
  )
}

const EMAIL = 'someone@example.com'
const TENANT = 'Acme'
const EXPIRES_AT = '2099-01-01T00:00:00Z'
const LINK = 'https://example.test/invitations/token'

function panelOf(container: HTMLElement): HTMLElement {
  const panel = container.querySelector(':scope > [role="status"]')
  if (panel === null) {
    throw new Error('the panel root has no status role')
  }
  return panel as HTMLElement
}

describe('InvitationLinkPanel', () => {
  it('titles a handed link as shown once, sets the risk on its own line with a warning icon, and colors a failed delivery', async () => {
    const user = userEvent.setup()
    const onClose = vi.fn()
    const { container } = renderWithProviders(
      <InvitationLinkPanel
        email={EMAIL}
        tenant={TENANT}
        value={LINK}
        valueKind="link"
        expiresAt={EXPIRES_AT}
        delivery="failed"
        onClose={onClose}
      />,
    )
    const panel = panelOf(container)
    expect(
      within(panel).getByText(zhCN.invitations.issued.title),
    ).toBeInTheDocument()
    expect(
      within(panel).getByText(
        fill(zhCN.invitations.issued.link, { email: EMAIL }),
      ),
    ).toBeInTheDocument()
    const risk = within(panel).getByText(zhCN.invitations.issued.risk)
    expect(risk.parentElement?.querySelector('svg')).not.toBeNull()
    expect(risk.parentElement).toHaveStyle({ display: 'flex' })
    expect(
      getComputedStyle(
        within(panel).getByText(zhCN.invitations.issued.delivery.failed),
      ).color,
    ).toBe(rgbOf(createAppTheme().theme.palette.error.main))
    expect(
      screen.getByRole('button', { name: zhCN.invitations.issued.copyLink }),
    ).toBeInTheDocument()

    const close = screen.getByRole('button', {
      name: fill(zhCN.invitations.issued.closeAria, {
        tenant: TENANT,
        email: EMAIL,
      }),
    })
    await user.click(close)
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('titles a handed token with the token heading', () => {
    const { container } = renderWithProviders(
      <InvitationLinkPanel
        email={EMAIL}
        tenant={TENANT}
        value="tok-1"
        valueKind="token"
        expiresAt={EXPIRES_AT}
        delivery="not_configured"
        onClose={() => undefined}
      />,
    )
    const panel = panelOf(container)
    expect(
      within(panel).getByText(zhCN.invitations.issued.titleToken),
    ).toBeInTheDocument()
    expect(
      within(panel).queryByText(zhCN.invitations.issued.title),
    ).toBeNull()
    expect(
      within(panel).getByText(
        fill(zhCN.invitations.issued.token, { email: EMAIL }),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: zhCN.invitations.issued.copyToken }),
    ).toBeInTheDocument()
  })

  it('renders no heading and no copy control when the email was sent', () => {
    const { container } = renderWithProviders(
      <InvitationLinkPanel
        email={EMAIL}
        tenant={TENANT}
        valueKind="link"
        expiresAt={EXPIRES_AT}
        delivery="sent"
        onClose={() => undefined}
      />,
    )
    const panel = panelOf(container)
    expect(
      within(panel).getByText(
        fill(zhCN.invitations.issued.emailed, { email: EMAIL }),
      ),
    ).toBeInTheDocument()
    expect(panel.querySelector('.MuiTypography-subtitle2')).toBeNull()
    expect(
      within(panel).queryByRole('button', {
        name: zhCN.invitations.issued.copyLink,
      }),
    ).toBeNull()
    expect(
      within(panel).queryByRole('button', {
        name: zhCN.invitations.issued.copyToken,
      }),
    ).toBeNull()
  })
})
