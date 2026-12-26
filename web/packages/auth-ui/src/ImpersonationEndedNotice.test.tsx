import { describe, expect, it, vi } from 'vitest'
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { alertClasses } from '@mui/material/Alert'
import { switchLanguage } from '@speed/i18n'
import {
  ImpersonationEndedNotice,
  type ImpersonationEnding,
} from './ImpersonationEndedNotice.js'
import { renderWithProviders } from '../test-utils/render.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }
import enUS from './locales/en-US.json' with { type: 'json' }

const SUBJECT = 'Ada Lovelace'

const ENDINGS: readonly {
  readonly ending: ImpersonationEnding
  readonly severityClass: string
  readonly zh: string
  readonly en: string
}[] = [
  {
    ending: 'ended',
    severityClass: alertClasses.colorSuccess,
    zh: zhCN.impersonation.endedNotice.ended.replace('{{subject}}', SUBJECT),
    en: enUS.impersonation.endedNotice.ended.replace('{{subject}}', SUBJECT),
  },
  {
    ending: 'expired',
    severityClass: alertClasses.colorInfo,
    zh: zhCN.impersonation.endedNotice.expired.replace('{{subject}}', SUBJECT),
    en: enUS.impersonation.endedNotice.expired.replace('{{subject}}', SUBJECT),
  },
  {
    ending: 'elsewhere',
    severityClass: alertClasses.colorInfo,
    zh: zhCN.impersonation.endedNotice.elsewhere.replace(
      '{{subject}}',
      SUBJECT,
    ),
    en: enUS.impersonation.endedNotice.elsewhere.replace(
      '{{subject}}',
      SUBJECT,
    ),
  },
]

describe('ImpersonationEndedNotice', () => {
  it.each(ENDINGS)(
    'states the $ending ending with the subject and its severity',
    ({ ending, severityClass, zh }) => {
      renderWithProviders(
        <ImpersonationEndedNotice
          ending={ending}
          subject={SUBJECT}
          onDismiss={() => {}}
        />,
      )
      const notice = screen.getByRole('note')
      expect(notice).toHaveTextContent(zh)
      expect(notice).toHaveClass(severityClass)
    },
  )

  it.each(ENDINGS)(
    'states the $ending ending in en-US',
    ({ ending, en }) => {
      renderWithProviders(
        <ImpersonationEndedNotice
          ending={ending}
          subject={SUBJECT}
          onDismiss={() => {}}
        />,
        { language: 'en-US' },
      )
      expect(screen.getByRole('note')).toHaveTextContent(en)
    },
  )

  it('re-renders the sentence in the switched language', async () => {
    const { i18n } = renderWithProviders(
      <ImpersonationEndedNotice
        ending="expired"
        subject={SUBJECT}
        onDismiss={() => {}}
      />,
    )
    expect(screen.getByRole('note')).toHaveTextContent(
      zhCN.impersonation.endedNotice.expired.replace('{{subject}}', SUBJECT),
    )
    await switchLanguage(i18n, 'en-US')
    expect(screen.getByRole('note')).toHaveTextContent(
      enUS.impersonation.endedNotice.expired.replace('{{subject}}', SUBJECT),
    )
  })

  it('renders a close control named by the bundle and fires onDismiss', async () => {
    const onDismiss = vi.fn()
    renderWithProviders(
      <ImpersonationEndedNotice
        ending="ended"
        subject={SUBJECT}
        onDismiss={onDismiss}
      />,
    )
    const close = screen.getByRole('button', {
      name: zhCN.impersonation.endedNotice.dismiss,
    })
    await userEvent.setup().click(close)
    expect(onDismiss).toHaveBeenCalledTimes(1)
  })

  it('names the close control in en-US when the instance starts English', () => {
    renderWithProviders(
      <ImpersonationEndedNotice
        ending="ended"
        subject={SUBJECT}
        onDismiss={() => {}}
      />,
      { language: 'en-US' },
    )
    expect(
      screen.getByRole('button', {
        name: enUS.impersonation.endedNotice.dismiss,
      }),
    ).toBeInTheDocument()
  })

  it('renders no live region and does not announce', () => {
    const { container } = renderWithProviders(
      <ImpersonationEndedNotice
        ending="ended"
        subject={SUBJECT}
        onDismiss={() => {}}
      />,
    )
    expect(container.querySelector('[role="status"]')).toBeNull()
    expect(container.querySelector('[role="alert"]')).toBeNull()
    expect(container.querySelector('[aria-live]')).toBeNull()
  })

  it('takes focus on mount when focusOnMount is true', () => {
    renderWithProviders(
      <ImpersonationEndedNotice
        ending="ended"
        subject={SUBJECT}
        onDismiss={() => {}}
        focusOnMount
      />,
    )
    const notice = screen.getByRole('note')
    expect(notice).toHaveAttribute('tabindex', '-1')
    expect(notice).toHaveFocus()
  })

  it('leaves focus where it is when focusOnMount is false', () => {
    renderWithProviders(
      <button type="button">anchor</button>,
    )
    const anchor = screen.getByRole('button', { name: 'anchor' })
    anchor.focus()
    renderWithProviders(
      <ImpersonationEndedNotice
        ending="ended"
        subject={SUBJECT}
        onDismiss={() => {}}
      />,
    )
    const notice = screen.getByRole('note')
    expect(notice).not.toHaveAttribute('tabindex')
    expect(notice).not.toHaveFocus()
    expect(anchor).toHaveFocus()
  })

  it('passes axe with no violations', async () => {
    renderWithProviders(
      <div>
        <h1>Page</h1>
        <ImpersonationEndedNotice
          ending="ended"
          subject={SUBJECT}
          onDismiss={() => {}}
        />
      </div>,
    )
    await expectNoAxeViolations()
  })
})
