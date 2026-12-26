import { describe, expect, it, vi } from 'vitest'
import type { ReactElement } from 'react'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import MenuList from '@mui/material/MenuList'
import type { SxProps, Theme } from '@mui/material/styles'
import { I18nextProvider } from '@speed/i18n'
import { AppThemeProvider } from '@speed/ui-kit'
import {
  ImpersonationEndMenuItem,
  ImpersonationIndicator,
  ImpersonationNoticeBanner,
  ImpersonationNoticeIndicator,
  ImpersonationNoticeProvider,
  useImpersonationNotice,
} from './ImpersonationNotice.js'
import { createAuthUiI18n } from '../test-utils/render.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import type { ImpersonationBannerState } from './ImpersonationBanner.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const SUBJECT = 'Ada Lovelace'
const GRANT_ID = 'grant-1'

const IMPERSONATION: ImpersonationBannerState = {
  subject: SUBJECT,
  tenant: 'tenant-1',
  grantId: GRANT_ID,
}

interface HostProps {
  readonly impersonation: ImpersonationBannerState | null
  readonly identityKey?: string
  readonly pending?: boolean
  readonly failureCode?: string | null
  readonly onEnd?: () => void
  readonly compact?: boolean
  readonly endItemSx?: SxProps<Theme>
}

function Probe(): ReactElement {
  const notice = useImpersonationNotice()
  if (notice === null) {
    throw new Error('expected the notice provider')
  }
  return (
    <>
      <div id={notice.regionId}>notice</div>
      <button type="button" onClick={notice.dismiss}>
        dismiss
      </button>
    </>
  )
}

function Chip({
  compact = false,
}: {
  readonly compact?: boolean
} = {}): ReactElement | null {
  const notice = useImpersonationNotice()
  if (notice === null) {
    return null
  }
  return (
    <ImpersonationIndicator
      impersonation={notice.impersonation}
      expanded={!notice.dismissed}
      controls={notice.regionId}
      onToggle={notice.toggle}
      ref={notice.indicatorRef}
      compact={compact}
    />
  )
}

function Host({
  impersonation,
  identityKey,
  pending,
  failureCode = null,
  onEnd = () => {},
  compact = false,
  endItemSx,
}: HostProps) {
  return (
    <ImpersonationNoticeProvider
      impersonation={impersonation}
      identityKey={identityKey}
      pending={pending}
      failureCode={failureCode}
      onEnd={onEnd}
    >
      <h1>Page</h1>
      <Chip compact={compact} />
      <MenuList>
        <ImpersonationEndMenuItem sx={endItemSx} />
      </MenuList>
      <Probe />
    </ImpersonationNoticeProvider>
  )
}

function renderHost(initial: HostProps) {
  const i18n = createAuthUiI18n()
  const tree = (props: HostProps): ReactElement => (
    <I18nextProvider i18n={i18n}>
      <AppThemeProvider i18n={i18n}>
        <Host {...props} />
      </AppThemeProvider>
    </I18nextProvider>
  )
  const result = render(tree(initial))
  return {
    ...result,
    rerenderHost: (props: HostProps) => result.rerender(tree(props)),
  }
}

describe('ImpersonationIndicator', () => {
  it('renders the chip with its visible text as the name and the disclosure attributes', () => {
    renderHost({ impersonation: IMPERSONATION })
    const chip = screen.getByRole('button', {
      name: zhCN.impersonation.impersonating,
    })
    expect(chip).toHaveAttribute('aria-expanded', 'true')
    const controls = chip.getAttribute('aria-controls')
    expect(controls).not.toBeNull()
    expect(document.getElementById(controls as string)).not.toBeNull()
  })

  it('renders the compact chip with the label as its name and no visible text', () => {
    renderHost({ impersonation: IMPERSONATION, compact: true })
    const chip = screen.getByRole('button', {
      name: zhCN.impersonation.impersonating,
    })
    expect(chip.textContent?.trim()).toBe('')
    expect(chip.querySelector('svg')).not.toBeNull()
    expect(chip).toHaveAttribute('aria-expanded', 'true')
    expect(chip).toHaveAttribute('aria-controls')
  })

  it('toggles the notice on activation and keeps focus on the chip', async () => {
    const user = userEvent.setup()
    renderHost({ impersonation: IMPERSONATION })
    const chip = screen.getByRole('button', {
      name: zhCN.impersonation.impersonating,
    })
    expect(chip).toHaveAttribute('aria-controls')
    await user.click(chip)
    expect(chip).toHaveAttribute('aria-expanded', 'false')
    expect(chip).not.toHaveAttribute('aria-controls')
    expect(chip).toHaveFocus()
    await user.click(chip)
    expect(chip).toHaveAttribute('aria-expanded', 'true')
    expect(chip).toHaveAttribute('aria-controls')
    expect(chip).toHaveFocus()
  })

  it('describes the chip with the hide hint while expanded and the show hint while collapsed', async () => {
    const user = userEvent.setup()
    renderHost({ impersonation: IMPERSONATION })
    const chip = screen.getByRole('button', {
      name: zhCN.impersonation.impersonating,
    })
    await user.hover(chip)
    expect(
      await screen.findByRole('tooltip', {
        name: zhCN.impersonation.hideHint,
      }),
    ).toBeInTheDocument()

    await user.unhover(chip)
    await user.click(chip)
    await waitFor(() =>
      expect(chip).toHaveAttribute('aria-expanded', 'false'),
    )
    await user.hover(chip)
    expect(
      await screen.findByRole('tooltip', {
        name: zhCN.impersonation.showHint,
      }),
    ).toBeInTheDocument()
  })

  it('is the focus target a dismissal moves to', async () => {
    const user = userEvent.setup()
    renderHost({ impersonation: IMPERSONATION })
    await user.click(screen.getByRole('button', { name: 'dismiss' }))
    expect(
      screen.getByRole('button', {
        name: zhCN.impersonation.impersonating,
      }),
    ).toHaveFocus()
  })

  it('renders nothing while no impersonation is active', () => {
    renderHost({ impersonation: null })
    expect(
      screen.queryByRole('button', {
        name: zhCN.impersonation.impersonating,
      }),
    ).not.toBeInTheDocument()
  })

  it('renders nothing for a null impersonation, with no provider needed', () => {
    const i18n = createAuthUiI18n()
    render(
      <I18nextProvider i18n={i18n}>
        <AppThemeProvider i18n={i18n}>
          <ImpersonationIndicator
            impersonation={null}
            expanded
            onToggle={() => {}}
          />
        </AppThemeProvider>
      </I18nextProvider>,
    )
    expect(
      screen.queryByRole('button', {
        name: zhCN.impersonation.impersonating,
      }),
    ).not.toBeInTheDocument()
  })
})

describe('ImpersonationEndMenuItem', () => {
  it('leads with an icon slot whose decorative glyph stays out of the name', () => {
    renderHost({ impersonation: IMPERSONATION })
    const item = screen.getByRole('menuitem', {
      name: zhCN.impersonation.end,
    })
    const icon = item.querySelector('.MuiListItemIcon-root')
    expect(icon).not.toBeNull()
    const glyph = icon?.querySelector('svg')
    expect(glyph).not.toBeNull()
    expect(glyph).toHaveAttribute('aria-hidden', 'true')
  })

  it('merges the host sx onto the menu item root', () => {
    renderHost({
      impersonation: IMPERSONATION,
      endItemSx: { pl: '6px' },
    })
    expect(
      screen.getByRole('menuitem', { name: zhCN.impersonation.end }),
    ).toHaveStyle({ paddingLeft: '6px' })
  })

  it('starts the shared attempt and names itself from the auth-ui bundle', async () => {
    const onEnd = vi.fn()
    const user = userEvent.setup()
    renderHost({ impersonation: IMPERSONATION, onEnd })
    await user.click(
      screen.getByRole('menuitem', { name: zhCN.impersonation.end }),
    )
    expect(onEnd).toHaveBeenCalledTimes(1)
  })

  it('is disabled and labelled busy while the shared attempt is in flight', () => {
    renderHost({ impersonation: IMPERSONATION, pending: true })
    expect(
      screen.getByRole('menuitem', { name: zhCN.impersonation.ending }),
    ).toHaveAttribute('aria-disabled', 'true')
  })

  it('renders nothing while no impersonation is active', () => {
    renderHost({ impersonation: null })
    expect(
      screen.queryByRole('menuitem', { name: zhCN.impersonation.end }),
    ).not.toBeInTheDocument()
  })
})

describe('provider-reading consumers', () => {
  interface BoundProps {
    readonly impersonation: ImpersonationBannerState | null
    readonly onEnd?: () => void
    readonly dismissible?: boolean
  }

  function renderBound({
    impersonation,
    onEnd = () => {},
    dismissible,
  }: BoundProps) {
    const i18n = createAuthUiI18n()
    return render(
      <I18nextProvider i18n={i18n}>
        <AppThemeProvider i18n={i18n}>
          <ImpersonationNoticeProvider
            impersonation={impersonation}
            onEnd={onEnd}
          >
            <h1>Page</h1>
            <ImpersonationNoticeIndicator />
            <ImpersonationNoticeBanner dismissible={dismissible} />
          </ImpersonationNoticeProvider>
        </AppThemeProvider>
      </I18nextProvider>,
    )
  }

  const chip = (): HTMLElement =>
    screen.getByRole('button', { name: zhCN.impersonation.impersonating })

  it('render the banner and the chip from the provider’s state', () => {
    renderBound({ impersonation: IMPERSONATION })
    const region = screen.getByRole('region', {
      name: zhCN.impersonation.regionLabel,
    })
    expect(region).toBeInTheDocument()
    expect(chip()).toHaveAttribute('aria-expanded', 'true')
    expect(chip()).toHaveAttribute('aria-controls', region.id)
  })

  it('dismiss the banner from its close control and move focus to the chip', async () => {
    const user = userEvent.setup()
    renderBound({ impersonation: IMPERSONATION })
    await user.click(
      screen.getByRole('button', { name: zhCN.impersonation.hide }),
    )
    expect(
      screen.queryByRole('region', { name: zhCN.impersonation.regionLabel }),
    ).not.toBeInTheDocument()
    expect(chip()).toHaveAttribute('aria-expanded', 'false')
    expect(chip()).toHaveFocus()
  })

  it('omit the close control when the host makes the notice non-dismissible', () => {
    renderBound({ impersonation: IMPERSONATION, dismissible: false })
    expect(
      screen.queryByRole('button', { name: zhCN.impersonation.hide }),
    ).not.toBeInTheDocument()
    expect(
      screen.getByRole('region', { name: zhCN.impersonation.regionLabel }),
    ).toBeInTheDocument()
  })

  it('start the shared end attempt from the banner', async () => {
    const onEnd = vi.fn()
    const user = userEvent.setup()
    renderBound({ impersonation: IMPERSONATION, onEnd })
    await user.click(
      screen.getByRole('button', { name: zhCN.impersonation.end }),
    )
    expect(onEnd).toHaveBeenCalledTimes(1)
  })

  it('render nothing outside a provider', () => {
    const i18n = createAuthUiI18n()
    const { container } = render(
      <I18nextProvider i18n={i18n}>
        <AppThemeProvider i18n={i18n}>
          <ImpersonationNoticeIndicator />
          <ImpersonationNoticeBanner />
        </AppThemeProvider>
      </I18nextProvider>,
    )
    expect(container).toBeEmptyDOMElement()
  })
})

describe('dismissal reset', () => {
  const dismiss = async (): Promise<void> => {
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'dismiss' }))
  }

  const chip = (): HTMLElement =>
    screen.getByRole('button', { name: zhCN.impersonation.impersonating })

  it('resets on a new grant', async () => {
    const { rerenderHost } = renderHost({
      impersonation: IMPERSONATION,
      identityKey: 'account-1',
    })
    await dismiss()
    expect(chip()).toHaveAttribute('aria-expanded', 'false')

    rerenderHost({
      impersonation: { ...IMPERSONATION, grantId: 'grant-2' },
      identityKey: 'account-1',
    })
    expect(chip()).toHaveAttribute('aria-expanded', 'true')
  })

  it('resets on an identity change', async () => {
    const { rerenderHost } = renderHost({
      impersonation: IMPERSONATION,
      identityKey: 'account-1',
    })
    await dismiss()
    expect(chip()).toHaveAttribute('aria-expanded', 'false')

    rerenderHost({
      impersonation: IMPERSONATION,
      identityKey: 'account-2',
    })
    expect(chip()).toHaveAttribute('aria-expanded', 'true')
  })

  it('resets when the impersonation ends, so the next one starts visible', async () => {
    const { rerenderHost } = renderHost({
      impersonation: IMPERSONATION,
      identityKey: 'account-1',
    })
    await dismiss()
    rerenderHost({ impersonation: null, identityKey: 'account-1' })
    expect(
      screen.queryByRole('button', {
        name: zhCN.impersonation.impersonating,
      }),
    ).not.toBeInTheDocument()

    rerenderHost({
      impersonation: IMPERSONATION,
      identityKey: 'account-1',
    })
    expect(chip()).toHaveAttribute('aria-expanded', 'true')
  })

  it('resets when the shared attempt reports a failure', async () => {
    const { rerenderHost } = renderHost({ impersonation: IMPERSONATION })
    await dismiss()
    expect(chip()).toHaveAttribute('aria-expanded', 'false')

    rerenderHost({
      impersonation: IMPERSONATION,
      failureCode: 'authn.unavailable',
    })
    expect(chip()).toHaveAttribute('aria-expanded', 'true')
  })

  it('has no axe violations with the chip and the account-menu item', async () => {
    renderHost({ impersonation: IMPERSONATION })
    await expectNoAxeViolations()
  })

  it('keeps the dismissal through a re-read of the same grant', async () => {
    const { rerenderHost } = renderHost({
      impersonation: IMPERSONATION,
      identityKey: 'account-1',
    })
    await dismiss()
    rerenderHost({
      impersonation: { ...IMPERSONATION },
      identityKey: 'account-1',
    })
    expect(chip()).toHaveAttribute('aria-expanded', 'false')
  })

  it('does not reset when the grant id arrives after the dismissal', async () => {
    const { rerenderHost } = renderHost({
      impersonation: { subject: SUBJECT },
      identityKey: 'account-1',
    })
    await dismiss()
    expect(chip()).toHaveAttribute('aria-expanded', 'false')

    rerenderHost({
      impersonation: { subject: SUBJECT, grantId: GRANT_ID },
      identityKey: 'account-1',
    })
    expect(chip()).toHaveAttribute('aria-expanded', 'false')
  })
})
