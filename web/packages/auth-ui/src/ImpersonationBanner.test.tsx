import { useState } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it, vi } from 'vitest'
import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { alertClasses } from '@mui/material/Alert'
import Dialog from '@mui/material/Dialog'
import { I18nextProvider, formatInstant } from '@speed/i18n'
import {
  AppThemeProvider,
  createAppTheme,
  DisplayTimeZoneProvider,
} from '@speed/ui-kit'
import { emittedStyleText } from '@speed/test-utils/emitted-css'
import { TEST_TIME_ZONE } from '@speed/test-utils/render'
import { restoreRealTimers } from '@speed/test-utils/timers'
import {
  ImpersonationBanner,
  type ImpersonationBannerState,
} from './ImpersonationBanner.js'
import {
  createAuthUiI18n,
  renderWithProviders,
} from '../test-utils/render.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const SUBJECT = 'Ada Lovelace'
const TENANT = 'tenant-1'
const EXPIRES_AT = new Date('2099-10-18T12:30:00Z')
const CLOCK = new Date('2026-10-18T12:00:00Z')
const MINUTE_MS = 60_000
const EXPIRING_SOON_MINUTES = '2'

const ACTING_AS_ZH = zhCN.impersonation.actingAs.replace(
  '{{subject}}',
  SUBJECT,
)
const ACTING_AS_SHORT_ZH = zhCN.impersonation.actingAsShort.replace(
  '{{subject}}',
  SUBJECT,
)
const TENANT_ZH = zhCN.impersonation.tenant.replace('{{tenant}}', TENANT)
const EXPIRING_SOON_ZH = zhCN.impersonation.expiringSoon.replace(
  '{{minutes}}',
  EXPIRING_SOON_MINUTES,
)
const EXPIRING_ANNOUNCEMENT_ZH =
  zhCN.impersonation.expiringSoonAnnouncement.replace(
    '{{minutes}}',
    EXPIRING_SOON_MINUTES,
  )
const EXPIRY_TITLE_ZH = zhCN.impersonation.expiresAt.replace(
  '{{expiresAt}}',
  formatInstant(EXPIRES_AT, 'zh-CN', {
    timeZone: TEST_TIME_ZONE,
    style: 'long',
  }),
)

function remainingZh(count: number): string {
  return zhCN.impersonation.remaining_other.replace(
    '{{count}}',
    String(count),
  )
}

function timeOf(container: HTMLElement): HTMLElement | null {
  return container.querySelector<HTMLElement>('time')
}

function isVisuallyHidden(element: Element): boolean {
  for (
    let node: Element | null = element;
    node !== null;
    node = node.parentElement
  ) {
    const style = getComputedStyle(node)
    if (style.position !== 'absolute') {
      continue
    }
    const clipped =
      (style.clip !== '' && style.clip !== 'auto') ||
      (style.clipPath !== '' && style.clipPath !== 'none')
    if (clipped) {
      return true
    }
  }
  return false
}

function messageSlotDeclaration(
  owner: Element,
  property: string,
): string | null {
  const ownerClasses = Array.from(owner.classList)
  for (const rule of emittedStyleText().split('}')) {
    const open = rule.indexOf('{')
    if (open < 0) {
      continue
    }
    const selector = rule.slice(0, open).trim()
    const suffix = ` .${alertClasses.message}`
    if (!selector.endsWith(suffix)) {
      continue
    }
    const ancestors = selector.slice(0, -suffix.length).split(/\s+/)
    if (!ownerClasses.some((name) => ancestors.includes(`.${name}`))) {
      continue
    }
    const declarations = rule.slice(open + 1)
    const match = new RegExp(
      `(?:^|;)\\s*${property}\\s*:\\s*([^;]+)`,
    ).exec(declarations)
    if (match?.[1] !== undefined) {
      return match[1].trim()
    }
  }
  return null
}

async function flushFrames(): Promise<void> {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(50)
  })
}

describe('ImpersonationBanner', () => {
  it('renders only one empty live region while no impersonation is active', () => {
    renderWithProviders(
      <ImpersonationBanner impersonation={null} onEnd={() => {}} />,
    )
    const liveRegions = screen.getAllByRole('status')
    expect(liveRegions).toHaveLength(1)
    expect(liveRegions[0]).toHaveTextContent('')
    expect(screen.queryByRole('region')).not.toBeInTheDocument()
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })

  it('announces the impersonation and states subject, tenant, time left and the management notice', async () => {
    renderWithProviders(
      <ImpersonationBanner
        impersonation={{
          subject: SUBJECT,
          tenant: TENANT,
          expiresAt: EXPIRES_AT,
        }}
        onEnd={() => {}}
      />,
    )
    const status = screen.getByRole('status')
    expect(status).toHaveTextContent('')
    await waitFor(() => expect(status).toHaveTextContent(ACTING_AS_ZH))

    const notice = screen.getByRole('region', {
      name: zhCN.impersonation.regionLabel,
    })
    expect(notice).toHaveTextContent(ACTING_AS_ZH)
    expect(notice).toHaveTextContent(TENANT_ZH)
    expect(timeOf(notice)).not.toBeNull()
    expect(timeOf(notice)).toHaveAttribute('title', EXPIRY_TITLE_ZH)
    expect(notice).toHaveTextContent(
      zhCN.impersonation.managementUnavailable,
    )
    expect(
      screen.getByRole('button', { name: zhCN.impersonation.end }),
    ).toBeInTheDocument()
  })

  it('paints the notice with the warning role fill and its own label color', () => {
    renderWithProviders(
      <ImpersonationBanner
        impersonation={{ subject: SUBJECT }}
        onEnd={() => {}}
      />,
    )
    const notice = screen.getByRole('region', {
      name: zhCN.impersonation.regionLabel,
    })
    const { palette } = createAppTheme().theme
    expect(notice).toHaveStyle({
      backgroundColor: palette.warning.main,
      color: palette.warning.contrastText,
    })
  })

  it('pads its own fill like the body while a modal locks the page scroll, so its row-end controls stay put', async () => {
    // jsdom lays nothing out; this width stands for a 15px classic scrollbar.
    const clientWidth = vi
      .spyOn(document.documentElement, 'clientWidth', 'get')
      .mockReturnValue(window.innerWidth - 15)
    try {
      const page = (open: boolean) => (
        <>
          <ImpersonationBanner impersonation={{ subject: SUBJECT }} onEnd={() => {}} />
          <Dialog open={open} aria-label="Step-up">
            <p>Step-up</p>
          </Dialog>
        </>
      )
      const { rerender } = renderWithProviders(page(false))
      const notice = screen.getByRole('region', {
        name: zhCN.impersonation.regionLabel,
      })
      const ownPadding = parseFloat(getComputedStyle(notice).paddingRight) || 0
      rerender(page(true))
      await waitFor(() => {
        expect(document.body.style.paddingRight).toBe('15px')
      })
      expect(notice.style.paddingRight).toBe(`${ownPadding + 15}px`)
    } finally {
      clientWidth.mockRestore()
    }
  })

  it('states the remaining minutes rounded up under a time element carrying the absolute instant', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(CLOCK)
    try {
      const expiresAt = new Date(CLOCK.getTime() + 5 * MINUTE_MS + 20_000)
      const { container } = renderWithProviders(
        <ImpersonationBanner
          impersonation={{ subject: SUBJECT, expiresAt }}
          onEnd={() => {}}
        />,
      )
      const time = timeOf(container)
      expect(time).not.toBeNull()
      expect(time).toHaveTextContent(remainingZh(6))
      expect(time).toHaveAttribute('dateTime', expiresAt.toISOString())
      expect(time).toHaveAttribute(
        'title',
        zhCN.impersonation.expiresAt.replace(
          '{{expiresAt}}',
          formatInstant(expiresAt, 'zh-CN', {
            timeZone: TEST_TIME_ZONE,
            style: 'long',
          }),
        ),
      )
    } finally {
      await restoreRealTimers()
    }
  })

  it('writes the under-a-minute form when less than a minute remains', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(CLOCK)
    try {
      const expiresAt = new Date(CLOCK.getTime() + 59_000)
      const { container } = renderWithProviders(
        <ImpersonationBanner
          impersonation={{ subject: SUBJECT, expiresAt }}
          onEnd={() => {}}
        />,
      )
      const time = timeOf(container)
      expect(time).toHaveTextContent(zhCN.impersonation.remainingUnderMinute)
      expect(time).toHaveAttribute('dateTime', expiresAt.toISOString())
    } finally {
      await restoreRealTimers()
    }
  })

  it('refreshes the remaining time at each minute boundary', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(CLOCK)
    try {
      const expiresAt = new Date(CLOCK.getTime() + 5 * MINUTE_MS)
      const { container } = renderWithProviders(
        <ImpersonationBanner
          impersonation={{ subject: SUBJECT, expiresAt }}
          onEnd={() => {}}
        />,
      )
      expect(timeOf(container)).toHaveTextContent(remainingZh(5))
      act(() => {
        vi.advanceTimersByTime(MINUTE_MS)
      })
      expect(timeOf(container)).toHaveTextContent(remainingZh(4))
      act(() => {
        vi.advanceTimersByTime(MINUTE_MS)
      })
      expect(timeOf(container)).toHaveTextContent(remainingZh(3))
    } finally {
      await restoreRealTimers()
    }
  })

  it('replaces the remaining time with a bold expiring-soon warning in both forms and does not expand a collapsed banner', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(CLOCK)
    try {
      const expiresAt = new Date(CLOCK.getTime() + 3 * MINUTE_MS)
      const { container, rerender } = renderWithProviders(
        <ImpersonationBanner
          impersonation={{ subject: SUBJECT, expiresAt, grantId: 'grant-1' }}
          onEnd={() => {}}
          onToggleCollapsed={() => {}}
        />,
      )
      expect(timeOf(container)).toHaveTextContent(remainingZh(3))
      act(() => {
        vi.advanceTimersByTime(MINUTE_MS)
      })
      expect(timeOf(container)).toHaveTextContent(EXPIRING_SOON_ZH)
      expect(getComputedStyle(timeOf(container) as HTMLElement).fontWeight).toBe(
        '600',
      )

      rerender(
        <ImpersonationBanner
          impersonation={{ subject: SUBJECT, expiresAt, grantId: 'grant-1' }}
          onEnd={() => {}}
          onToggleCollapsed={() => {}}
          collapsed
        />,
      )
      const collapsed = screen.getByRole('region', {
        name: zhCN.impersonation.regionLabel,
      })
      expect(timeOf(collapsed)).toHaveTextContent(EXPIRING_SOON_ZH)
      expect(
        screen.getByRole('button', { name: zhCN.impersonation.expand }),
      ).toHaveAttribute('aria-expanded', 'false')
    } finally {
      await restoreRealTimers()
    }
  })

  it.each([
    ['with a grant id', 'grant-1'],
    ['without a grant id', undefined],
  ] as const)(
    'announces the expiring-soon warning once on entering the last two minutes %s',
    async (_label, grantId) => {
      vi.useFakeTimers()
      vi.setSystemTime(CLOCK)
      try {
        const expiresAt = new Date(CLOCK.getTime() + 3 * MINUTE_MS)
        const { rerender } = renderWithProviders(
          <ImpersonationBanner
            impersonation={{ subject: SUBJECT, expiresAt, grantId }}
            onEnd={() => {}}
          />,
        )
        await flushFrames()
        const status = screen.getByRole('status')
        expect(status).toHaveTextContent(ACTING_AS_ZH)

        await act(async () => {
          await vi.advanceTimersByTimeAsync(MINUTE_MS)
        })
        await flushFrames()
        expect(status).toHaveTextContent(EXPIRING_ANNOUNCEMENT_ZH)
        const written = status.querySelector('span')

        rerender(
          <ImpersonationBanner
            impersonation={{ subject: SUBJECT, expiresAt, grantId }}
            onEnd={() => {}}
          />,
        )
        expect(status).toHaveTextContent(EXPIRING_ANNOUNCEMENT_ZH)
        expect(status.querySelector('span')).toBe(written)

        await act(async () => {
          await vi.advanceTimersByTimeAsync(MINUTE_MS)
        })
        await flushFrames()
        expect(status).toHaveTextContent(EXPIRING_ANNOUNCEMENT_ZH)
        expect(status.querySelector('span')).toBe(written)
      } finally {
        await restoreRealTimers()
      }
    },
  )

  it('places the absolute expiry, formatted in the host display time zone, in the time element title', () => {
    const browserZone = Intl.DateTimeFormat().resolvedOptions().timeZone
    const formatter = (timeZone: string): string =>
      formatInstant(EXPIRES_AT, 'zh-CN', { timeZone, style: 'long' })
    expect(formatter('Asia/Tokyo')).not.toBe(formatter(browserZone))
    renderWithProviders(
      <DisplayTimeZoneProvider timeZone="Asia/Tokyo">
        <ImpersonationBanner
          impersonation={{ subject: SUBJECT, expiresAt: EXPIRES_AT }}
          onEnd={() => {}}
        />
      </DisplayTimeZoneProvider>,
    )
    const notice = screen.getByRole('region', {
      name: zhCN.impersonation.regionLabel,
    })
    expect(timeOf(notice)).toHaveAttribute(
      'title',
      zhCN.impersonation.expiresAt.replace(
        '{{expiresAt}}',
        formatter('Asia/Tokyo'),
      ),
    )
    expect(timeOf(notice)).not.toHaveAttribute(
      'title',
      zhCN.impersonation.expiresAt.replace(
        '{{expiresAt}}',
        formatter(browserZone),
      ),
    )
  })

  it('names the zone on the absolute expiry title', () => {
    const browserZone = Intl.DateTimeFormat().resolvedOptions().timeZone
    const longFormatter = (timeZone: string): string =>
      formatInstant(EXPIRES_AT, 'zh-CN', { timeZone, style: 'long' })
    expect(longFormatter('Europe/Berlin')).not.toBe(
      longFormatter(browserZone),
    )
    renderWithProviders(
      <DisplayTimeZoneProvider timeZone="Europe/Berlin">
        <ImpersonationBanner
          impersonation={{ subject: SUBJECT, expiresAt: EXPIRES_AT }}
          onEnd={() => {}}
        />
      </DisplayTimeZoneProvider>,
    )
    const notice = screen.getByRole('region', {
      name: zhCN.impersonation.regionLabel,
    })
    expect(timeOf(notice)).toHaveAttribute(
      'title',
      zhCN.impersonation.expiresAt.replace(
        '{{expiresAt}}',
        longFormatter('Europe/Berlin'),
      ),
    )
    expect(timeOf(notice)).not.toHaveAttribute(
      'title',
      zhCN.impersonation.expiresAt.replace(
        '{{expiresAt}}',
        longFormatter(browserZone),
      ),
    )
  })

  it('announces the start when an impersonation appears after mount', async () => {
    function Host() {
      const [impersonation, setImpersonation] =
        useState<ImpersonationBannerState | null>(null)
      return (
        <>
          <button
            type="button"
            onClick={() => {
              setImpersonation({ subject: SUBJECT })
            }}
          >
            start
          </button>
          <ImpersonationBanner
            impersonation={impersonation}
            onEnd={() => {}}
          />
        </>
      )
    }
    renderWithProviders(<Host />)
    expect(screen.getByRole('status')).toHaveTextContent('')
    await userEvent.setup().click(screen.getByRole('button', { name: 'start' }))
    await waitFor(() =>
      expect(screen.getByRole('status')).toHaveTextContent(ACTING_AS_ZH),
    )
  })

  it('mounts the live region empty on the first commit and fills it afterwards', () => {
    const i18n = createAuthUiI18n()
    const markup = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <AppThemeProvider i18n={i18n}>
          <ImpersonationBanner
            impersonation={{ subject: SUBJECT }}
            onEnd={() => {}}
          />
        </AppThemeProvider>
      </I18nextProvider>,
    )
    expect(markup).toContain('role="status"')
    const [before = '', after = ''] = zhCN.impersonation.actingAs.split(
      '{{subject}}',
    )
    if (before !== '') {
      expect(markup.split(before)).toHaveLength(2)
    }
    if (after !== '') {
      expect(markup.split(after)).toHaveLength(2)
    }
    expect(markup.split(`>${SUBJECT}<`)).toHaveLength(2)
  })

  it('announces an impersonation that is already current on first mount', async () => {
    renderWithProviders(
      <ImpersonationBanner
        impersonation={{ subject: SUBJECT }}
        onEnd={() => {}}
      />,
    )
    const status = screen.getByRole('status')
    expect(status).toHaveTextContent('')
    await waitFor(() => expect(status).toHaveTextContent(ACTING_AS_ZH))
  })

  it('keeps the end control usable when tenant and expiry are unknown', async () => {
    const onEnd = vi.fn()
    const unread = { subject: SUBJECT, expiresAt: null as unknown as Date }
    renderWithProviders(
      <ImpersonationBanner impersonation={unread} onEnd={onEnd} />,
    )
    const notice = screen.getByRole('region', {
      name: zhCN.impersonation.regionLabel,
    })
    expect(notice).not.toHaveTextContent(TENANT_ZH)
    expect(timeOf(notice)).toBeNull()
    expect(notice).toHaveTextContent(ACTING_AS_ZH)

    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: zhCN.impersonation.end }))
    expect(onEnd).toHaveBeenCalledTimes(1)
  })

  it('renders the banner for a malformed expiry instead of throwing out of Intl', () => {
    renderWithProviders(
      <ImpersonationBanner
        impersonation={{ subject: SUBJECT, expiresAt: new Date('nope') }}
        onEnd={() => {}}
      />,
    )
    const notice = screen.getByRole('region', {
      name: zhCN.impersonation.regionLabel,
    })
    expect(notice).toHaveTextContent(ACTING_AS_ZH)
    expect(timeOf(notice)).toBeNull()
    const end = screen.getByRole('button', { name: zhCN.impersonation.end })
    expect(end).not.toHaveAttribute('aria-disabled', 'true')
    expect(end).toBeEnabled()
  })

  it('falls back to the browser zone when the host’s display time zone is not an IANA name', () => {
    const browserZone = Intl.DateTimeFormat().resolvedOptions().timeZone
    expect(browserZone).not.toBe('UTC')
    const browserExpiry = formatInstant(EXPIRES_AT, 'zh-CN', {
      timeZone: browserZone,
      style: 'long',
    })
    renderWithProviders(
      <DisplayTimeZoneProvider timeZone="Asia/Shangai">
        <ImpersonationBanner
          impersonation={{ subject: SUBJECT, expiresAt: EXPIRES_AT }}
          onEnd={() => {}}
        />
      </DisplayTimeZoneProvider>,
    )
    const notice = screen.getByRole('region', {
      name: zhCN.impersonation.regionLabel,
    })
    expect(notice).toHaveTextContent(ACTING_AS_ZH)
    expect(timeOf(notice)).toHaveAttribute(
      'title',
      zhCN.impersonation.expiresAt.replace('{{expiresAt}}', browserExpiry),
    )
    const end = screen.getByRole('button', { name: zhCN.impersonation.end })
    expect(end).not.toHaveAttribute('aria-disabled', 'true')
    expect(end).toBeEnabled()
  })

  it('keeps the end control focusable and reports it unavailable and busy while the shared attempt is in flight', async () => {
    const onEnd = vi.fn()
    renderWithProviders(
      <ImpersonationBanner
        impersonation={{ subject: SUBJECT }}
        onEnd={onEnd}
        pending
      />,
    )
    const ending = screen.getByRole('button', {
      name: zhCN.impersonation.ending,
    })
    expect(ending).not.toHaveAttribute('disabled')
    expect(ending).toHaveAttribute('aria-disabled', 'true')
    expect(ending).toHaveAttribute('aria-busy', 'true')
    ending.focus()
    expect(ending).toHaveFocus()
    await userEvent.setup().click(ending)
    expect(onEnd).not.toHaveBeenCalled()
  })

  it('renders the shared attempt failure inside the banner and leaves the control retryable', async () => {
    const onEnd = vi.fn()
    renderWithProviders(
      <ImpersonationBanner
        impersonation={{ subject: SUBJECT }}
        onEnd={onEnd}
        failureCode="authn.unavailable"
      />,
    )
    const notice = screen.getByRole('region', {
      name: zhCN.impersonation.regionLabel,
    })
    const alert = within(notice).getByRole('alert')
    expect(alert).toHaveTextContent(zhCN.errors.authn.unavailable)
    const end = screen.getByRole('button', { name: zhCN.impersonation.end })
    expect(end).not.toHaveAttribute('aria-disabled', 'true')
    expect(end).toBeEnabled()
    await userEvent.setup().click(end)
    expect(onEnd).toHaveBeenCalledTimes(1)
  })

  it('announces endedMessage when the impersonation disappears and keeps the region visually hidden', async () => {
    const endedMessage = 'You ended impersonating Ada Lovelace.'
    const { rerender } = renderWithProviders(
      <ImpersonationBanner
        impersonation={{ subject: SUBJECT }}
        onEnd={() => {}}
        endedMessage={endedMessage}
      />,
    )
    const status = screen.getByRole('status')
    expect(status).toHaveTextContent('')
    await waitFor(() => expect(status).toHaveTextContent(ACTING_AS_ZH))
    expect(status).not.toHaveTextContent(endedMessage)
    expect(isVisuallyHidden(status)).toBe(true)

    rerender(
      <ImpersonationBanner
        impersonation={null}
        onEnd={() => {}}
        endedMessage={endedMessage}
      />,
    )
    expect(screen.queryByRole('region')).not.toBeInTheDocument()
    await waitFor(() =>
      expect(screen.getByRole('status')).toHaveTextContent(endedMessage),
    )
    expect(isVisuallyHidden(screen.getByRole('status'))).toBe(true)
    expect(screen.getAllByText(endedMessage)).toHaveLength(1)
  })

  it('announces the generic end sentence when no endedMessage is given', async () => {
    function Host() {
      const [impersonation, setImpersonation] =
        useState<ImpersonationBannerState | null>({ subject: SUBJECT })
      return (
        <>
          <button type="button" onClick={() => setImpersonation(null)}>
            end elsewhere
          </button>
          <ImpersonationBanner
            impersonation={impersonation}
            onEnd={() => {}}
          />
        </>
      )
    }
    const user = userEvent.setup()
    renderWithProviders(<Host />)
    await waitFor(() =>
      expect(screen.getByRole('status')).toHaveTextContent(ACTING_AS_ZH),
    )
    await user.click(screen.getByRole('button', { name: 'end elsewhere' }))
    await waitFor(() =>
      expect(screen.getByRole('status')).toHaveTextContent(
        zhCN.impersonation.ended,
      ),
    )
    expect(isVisuallyHidden(screen.getByRole('status'))).toBe(true)
  })

  it('does not move focus to the live region when the end control that started it unmounts', async () => {
    function Host() {
      const [impersonation, setImpersonation] =
        useState<ImpersonationBannerState | null>({ subject: SUBJECT })
      return (
        <ImpersonationBanner
          impersonation={impersonation}
          onEnd={() => setImpersonation(null)}
        />
      )
    }
    const user = userEvent.setup()
    renderWithProviders(<Host />)
    const end = screen.getByRole('button', { name: zhCN.impersonation.end })
    end.focus()
    expect(end).toHaveFocus()

    await user.click(end)

    expect(
      screen.queryByRole('region', {
        name: zhCN.impersonation.regionLabel,
      }),
    ).not.toBeInTheDocument()
    const status = screen.getByRole('status')
    await waitFor(() =>
      expect(status).toHaveTextContent(zhCN.impersonation.ended),
    )
    expect(document.activeElement).not.toBe(status)
    expect(status).not.toContainElement(document.activeElement as HTMLElement)
  })

  it('leaves focus alone when the operator moved it before the impersonation ended', async () => {
    function Host() {
      const [impersonation, setImpersonation] =
        useState<ImpersonationBannerState | null>({ subject: SUBJECT })
      return (
        <>
          <ImpersonationBanner
            impersonation={impersonation}
            onEnd={() => {}}
          />
          <button type="button" onClick={() => setImpersonation(null)}>
            end elsewhere
          </button>
        </>
      )
    }
    const user = userEvent.setup()
    renderWithProviders(<Host />)
    const end = screen.getByRole('button', { name: zhCN.impersonation.end })
    end.focus()
    expect(end).toHaveFocus()

    const elsewhere = screen.getByRole('button', { name: 'end elsewhere' })
    await user.click(elsewhere)

    expect(
      screen.queryByRole('region', {
        name: zhCN.impersonation.regionLabel,
      }),
    ).not.toBeInTheDocument()
    await waitFor(() =>
      expect(screen.getByRole('status')).toHaveTextContent(
        zhCN.impersonation.ended,
      ),
    )
    expect(elsewhere).toHaveFocus()
  })

  it('replaces a standing end confirmation when a new impersonation appears', async () => {
    function Host() {
      const [impersonation, setImpersonation] =
        useState<ImpersonationBannerState | null>({ subject: SUBJECT })
      return (
        <>
          <button type="button" onClick={() => setImpersonation(null)}>
            clear
          </button>
          <button
            type="button"
            onClick={() => setImpersonation({ subject: 'Bob' })}
          >
            start again
          </button>
          <ImpersonationBanner
            impersonation={impersonation}
            onEnd={() => {}}
          />
        </>
      )
    }
    const user = userEvent.setup()
    renderWithProviders(<Host />)
    await user.click(screen.getByRole('button', { name: 'clear' }))
    await waitFor(() =>
      expect(screen.getByRole('status')).toHaveTextContent(
        zhCN.impersonation.ended,
      ),
    )

    await user.click(screen.getByRole('button', { name: 'start again' }))
    const status = screen.getByRole('status')
    await waitFor(() =>
      expect(status).toHaveTextContent(
        zhCN.impersonation.actingAs.replace('{{subject}}', 'Bob'),
      ),
    )
    expect(status).not.toHaveTextContent(zhCN.impersonation.ended)
  })

  it('keeps the hidden announcement region from becoming a scroll container', () => {
    renderWithProviders(
      <ImpersonationBanner
        impersonation={{ subject: SUBJECT }}
        onEnd={() => {}}
      />,
    )
    const status = screen.getByRole('status')
    const outer = status.closest('.MuiAlert-root')?.parentElement
    expect(outer).not.toBeNull()
    expect(messageSlotDeclaration(outer as Element, 'overflow')).toBe(
      'hidden',
    )
  })

  it('keeps the announcement clipped to the hidden box while impersonating', async () => {
    renderWithProviders(
      <ImpersonationBanner
        impersonation={{ subject: SUBJECT }}
        onEnd={() => {}}
      />,
    )
    const status = screen.getByRole('status')
    await waitFor(() => expect(status).toHaveTextContent(ACTING_AS_ZH))
    expect(isVisuallyHidden(status)).toBe(true)
  })

  it('keeps the banner mounted when collapsed, showing only the short acting-as line, time left and controls', async () => {
    const { container } = renderWithProviders(
      <ImpersonationBanner
        impersonation={{
          subject: SUBJECT,
          tenant: TENANT,
          expiresAt: EXPIRES_AT,
        }}
        onEnd={() => {}}
        collapsed
        onToggleCollapsed={() => {}}
        regionId="impersonation-notice"
      />,
    )
    const notice = screen.getByRole('region', {
      name: zhCN.impersonation.regionLabel,
    })
    expect(notice).toBeInTheDocument()
    expect(document.getElementById('impersonation-notice')).toBe(notice)
    expect(notice).toHaveTextContent(ACTING_AS_SHORT_ZH)
    expect(notice).not.toHaveTextContent(ACTING_AS_ZH)
    expect(notice).not.toHaveTextContent(TENANT_ZH)
    expect(notice).not.toHaveTextContent(
      zhCN.impersonation.managementUnavailable,
    )
    expect(timeOf(container)).not.toBeNull()
    expect(
      screen.getByRole('button', { name: zhCN.impersonation.end }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: zhCN.impersonation.expand }),
    ).toHaveAttribute('aria-expanded', 'false')
    expect(notice.firstElementChild).toHaveClass('MuiTypography-body2')
    await waitFor(() =>
      expect(screen.getByRole('status')).toHaveTextContent(ACTING_AS_ZH),
    )
  })

  it('narrows the bounded subject in the collapsed form', () => {
    const longSubject = 'Alexandria Konstantinopoulos'
    renderWithProviders(
      <ImpersonationBanner
        impersonation={{ subject: longSubject, tenant: TENANT }}
        onEnd={() => {}}
        collapsed
        onToggleCollapsed={() => {}}
      />,
    )
    const subject = screen.getByText(longSubject)
    expect(subject).toHaveAttribute('title', longSubject)
    expect(getComputedStyle(subject)).toMatchObject({
      overflow: 'hidden',
      textOverflow: 'ellipsis',
      whiteSpace: 'nowrap',
      verticalAlign: 'bottom',
    })
    expect(emittedStyleText()).toMatch(/max-width:\s*min\(8ch,\s*100%\)/)
  })

  it('uses one collapse control for both forms, with aria-expanded and the matching accessible name, keeping focus on it', async () => {
    const onToggleCollapsed = vi.fn()
    const { rerender } = renderWithProviders(
      <ImpersonationBanner
        impersonation={{ subject: SUBJECT }}
        onEnd={() => {}}
        onToggleCollapsed={onToggleCollapsed}
      />,
    )
    const collapse = screen.getByRole('button', {
      name: zhCN.impersonation.collapse,
    })
    expect(collapse).toHaveAttribute('aria-expanded', 'true')
    collapse.focus()
    await userEvent.setup().click(collapse)
    expect(onToggleCollapsed).toHaveBeenCalledTimes(1)
    expect(collapse).toHaveFocus()

    rerender(
      <ImpersonationBanner
        impersonation={{ subject: SUBJECT }}
        onEnd={() => {}}
        onToggleCollapsed={onToggleCollapsed}
        collapsed
      />,
    )
    const expand = screen.getByRole('button', {
      name: zhCN.impersonation.expand,
    })
    expect(expand).toBe(collapse)
    expect(expand).toHaveAttribute('aria-expanded', 'false')
    expect(expand).toHaveFocus()
  })

  it('renders no control that hides the whole banner', () => {
    renderWithProviders(
      <ImpersonationBanner
        impersonation={{ subject: SUBJECT }}
        onEnd={() => {}}
        onToggleCollapsed={() => {}}
      />,
    )
    const buttons = screen.getAllByRole('button')
    expect(buttons).toHaveLength(2)
    expect(buttons[0]).toHaveTextContent(zhCN.impersonation.end)
    expect(buttons[1]).toHaveAttribute(
      'aria-label',
      zhCN.impersonation.collapse,
    )
  })

  it('renders no collapse control when the host supplies no toggle', () => {
    renderWithProviders(
      <ImpersonationBanner
        impersonation={{ subject: SUBJECT }}
        onEnd={() => {}}
      />,
    )
    expect(screen.getAllByRole('button')).toHaveLength(1)
    expect(
      screen.queryByRole('button', { name: zhCN.impersonation.collapse }),
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.impersonation.expand }),
    ).not.toBeInTheDocument()
  })

  it('sets the banner text in the body text variant instead of caption', () => {
    renderWithProviders(
      <ImpersonationBanner
        impersonation={{ subject: SUBJECT, expiresAt: EXPIRES_AT }}
        onEnd={() => {}}
      />,
    )
    const notice = screen.getByRole('region', {
      name: zhCN.impersonation.regionLabel,
    })
    const facts = notice.firstElementChild as HTMLElement
    expect(facts).toHaveClass('MuiTypography-body2')
    expect(facts).not.toHaveClass('MuiTypography-caption')
  })

  it('caps a long tenant identifier on one line, carrying the full value as a title', () => {
    const longTenant = 'a-very-long-tenant-identifier-that-must-not-grow'
    renderWithProviders(
      <ImpersonationBanner
        impersonation={{ subject: SUBJECT, tenant: longTenant }}
        onEnd={() => {}}
      />,
    )
    const tenant = screen.getByText(
      zhCN.impersonation.tenant.replace('{{tenant}}', longTenant),
    )
    expect(tenant).toHaveAttribute('title', longTenant)
    expect(tenant).toHaveStyle({
      whiteSpace: 'nowrap',
      textOverflow: 'ellipsis',
      overflow: 'hidden',
      verticalAlign: 'bottom',
    })
  })

  it('caps the acting-as subject so a display name cannot grow the bar', () => {
    const longSubject = 'Alexandria Konstantinopoulos'
    renderWithProviders(
      <ImpersonationBanner
        impersonation={{
          subject: longSubject,
          tenant: TENANT,
          expiresAt: EXPIRES_AT,
        }}
        onEnd={() => {}}
        onToggleCollapsed={() => {}}
      />,
    )
    expect(
      screen.getByRole('region', { name: zhCN.impersonation.regionLabel }),
    ).toHaveTextContent(
      zhCN.impersonation.actingAs.replace('{{subject}}', longSubject),
    )
    const subject = screen.getByText(longSubject)
    expect(subject).toHaveAttribute('title', longSubject)
    expect(getComputedStyle(subject)).toMatchObject({
      display: 'inline-block',
      overflow: 'hidden',
      textOverflow: 'ellipsis',
      whiteSpace: 'nowrap',
      verticalAlign: 'bottom',
    })
    expect(emittedStyleText()).toMatch(/max-width:\s*min\(16ch,\s*100%\)/)

    const notice = screen.getByRole('region', {
      name: zhCN.impersonation.regionLabel,
    })
    expect(getComputedStyle(notice).paddingLeft).toBe('8px')
    expect(getComputedStyle(notice).columnGap).toBe('4px')
  })

  it('flows the facts as one inline paragraph, the controls at the row end', () => {
    renderWithProviders(
      <ImpersonationBanner
        impersonation={{
          subject: SUBJECT,
          tenant: TENANT,
          expiresAt: EXPIRES_AT,
        }}
        onEnd={() => {}}
        onToggleCollapsed={() => {}}
      />,
    )
    const notice = screen.getByRole('region', {
      name: zhCN.impersonation.regionLabel,
    })
    expect(getComputedStyle(notice).flexWrap).toBe('wrap')
    expect(getComputedStyle(notice).paddingTop).toBe('4px')
    expect(getComputedStyle(notice).paddingBottom).toBe('4px')
    expect(getComputedStyle(notice).minHeight).toBe('40px')

    const facts = notice.firstElementChild as HTMLElement | null
    expect(facts?.tagName).toBe('P')
    expect(getComputedStyle(facts as HTMLElement).flexBasis).toBe('0px')
    expect(getComputedStyle(facts as HTMLElement).flexGrow).toBe('1')
    const statements = within(facts as HTMLElement)
    const time = facts?.querySelector('time') as HTMLElement
    expect(time).not.toBeNull()
    expect(time.tagName).toBe('TIME')
    const statementTexts = [
      TENANT_ZH,
      zhCN.impersonation.managementUnavailable,
    ]
    for (const text of statementTexts) {
      const node = statements.getByText(text)
      expect(getComputedStyle(node).display).not.toBe('block')
    }
    expect(getComputedStyle(time).display).not.toBe('block')
    const subject = statements.getByText(SUBJECT)
    expect(getComputedStyle(subject).display).toBe('inline-block')
    expect(
      getComputedStyle(subject.parentElement as HTMLElement).display,
    ).not.toBe('block')
    expect(getComputedStyle(statements.getByText(TENANT_ZH)).display).toBe(
      'inline-block',
    )

    const end = screen.getByRole('button', { name: zhCN.impersonation.end })
    const collapse = screen.getByRole('button', {
      name: zhCN.impersonation.collapse,
    })
    expect(end.parentElement).toBe(collapse.parentElement)
    const controls = end.parentElement as HTMLElement
    expect(controls.parentElement).toBe(notice)
    expect(getComputedStyle(controls).marginLeft).not.toBe('auto')

    const emotionClass = Array.from(controls.classList).find((name) =>
      name.startsWith('css-'),
    )
    expect(emotionClass).toBeDefined()
    const escaped = (emotionClass as string).replace(
      /[.*+?^${}()|[\]\\]/g,
      '\\$&',
    )
    const belowXs = new RegExp(
      `@media \\(max-width:599\\.95px\\)\\{\\.${escaped}\\{([^}]*)\\}\\}`,
    ).exec(emittedStyleText())
    expect(belowXs?.[1]).toContain('flex-basis:100%')
  })

  it('passes axe with no violations while the banner is expanded', async () => {
    renderWithProviders(
      <div>
        <h1>Page</h1>
        <ImpersonationBanner
          impersonation={{
            subject: SUBJECT,
            tenant: TENANT,
            expiresAt: EXPIRES_AT,
          }}
          onEnd={() => {}}
          onToggleCollapsed={() => {}}
          regionId="impersonation-notice"
        />
      </div>,
    )
    await expectNoAxeViolations()
  })

  it('passes axe with no violations while the notice is collapsed', async () => {
    renderWithProviders(
      <div>
        <h1>Page</h1>
        <ImpersonationBanner
          impersonation={{
            subject: SUBJECT,
            tenant: TENANT,
            expiresAt: EXPIRES_AT,
          }}
          onEnd={() => {}}
          collapsed
          onToggleCollapsed={() => {}}
          regionId="impersonation-notice"
        />
      </div>,
    )
    await expectNoAxeViolations()
  })
})
