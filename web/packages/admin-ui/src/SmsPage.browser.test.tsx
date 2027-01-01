import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { page } from 'vitest/browser'
import { SmsPage } from './SmsPage.js'
import { renderWithProviders } from '../test-utils/render.js'
import { createAdminOperations, makeAdminBackend } from '../test-utils/operations.js'
import { expectNoHorizontalOverflow } from '../test-utils/browser-overflow.js'
import {
  expectActionAtRowEnd,
  expectActionCenteredOnInputs,
  expectInputsTopAlignedPerLine,
  expectLabelsOnOutline,
  expectStackedFilterRow,
} from '../test-utils/filter-row.js'
import type { AdminSmsTemplate } from './operations.js'
import enUS from './locales/en-US.json' with { type: 'json' }

const FLOOR_WIDTHS = [600, 900, 1200] as const

function smsTemplate(name: string): AdminSmsTemplate {
  return {
    name,
    carrier: 'log',
    kind: 'notification',
    source: 'runtime',
    params: ['code'],
    locales: ['zh-CN', 'en-US'],
    bodies: {},
    attributes: {},
    approvals: {
      'zh-CN': { state: 'approved' },
      'en-US': { state: 'approved' },
    },
    enabled: true,
    version: 1,
    created_at: '2026-10-15T12:00:00Z',
    updated_at: '2026-10-15T12:00:00Z',
  }
}

const TEMPLATES: readonly AdminSmsTemplate[] = [smsTemplate('authn-login-code')]

function removeName(name: string): string {
  return enUS.sms.removeAria.replace('{{name}}', name)
}

async function removeRow(
  names: readonly string[],
  target: string,
): Promise<void> {
  let rows = names.map(smsTemplate)
  const operations = createAdminOperations(
    makeAdminBackend({
      listSmsTemplates: () =>
        Promise.resolve({ templates: rows, next_cursor: '' }),
      removeSmsTemplate: (name) => {
        rows = rows.filter((row) => row.name !== name)
        return Promise.resolve()
      },
    }),
  )
  renderWithProviders(<SmsPage />, { operations, language: 'en-US' })
  await screen.findByText(target)
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: removeName(target) }))
  const dialog = await screen.findByRole('dialog')
  await user.click(
    within(dialog).getByRole('button', { name: enUS.sms.removeConfirm }),
  )
}

describe('SmsPage horizontal overflow in Chromium', () => {
  for (const width of FLOOR_WIDTHS) {
    it(`keeps the SMS template table inside a ${width}px viewport`, async () => {
      await page.viewport(width, 900)

      const operations = createAdminOperations(
        makeAdminBackend({
          listSmsTemplates: () =>
            Promise.resolve({ templates: [...TEMPLATES], next_cursor: '' }),
        }),
      )
      renderWithProviders(<SmsPage />, { operations, language: 'en-US' })

      await screen.findByText('authn-login-code')
      await expectNoHorizontalOverflow()
    })
  }
})

describe('SmsPage inline forms in Chromium', () => {
  const FORMS = [
    {
      title: enUS.sms.register.title,
      labels: [
        enUS.sms.register.nameLabel,
        enUS.sms.register.paramsLabel,
        enUS.sms.register.codesLabel,
      ],
      action: enUS.sms.register.submit,
    },
    {
      title: enUS.sms.offer.title,
      labels: [
        enUS.sms.offer.nameLabel,
        enUS.sms.offer.kindLabel,
        enUS.sms.offer.localeLabel,
        enUS.sms.offer.paramsLabel,
        enUS.sms.offer.remarkLabel,
        enUS.sms.offer.contentLabel,
      ],
      action: enUS.sms.offer.submit,
    },
  ]

  async function renderFormsAt(width: number, height: number) {
    await page.viewport(width, height)
    const operations = createAdminOperations(
      makeAdminBackend({
        listSmsTemplates: () =>
          Promise.resolve({ templates: [...TEMPLATES], next_cursor: '' }),
      }),
    )
    renderWithProviders(<SmsPage />, { operations, language: 'en-US' })
    await screen.findByText('authn-login-code')
    await document.fonts.ready
  }

  it('top-aligns the fields and centres each action on them at 1512×982', async () => {
    await renderFormsAt(1512, 982)
    for (const form of FORMS) {
      const scope = screen.getByRole('region', { name: form.title })
      const action = within(scope).getByRole('button', { name: form.action })
      expectInputsTopAlignedPerLine(form.labels, scope)
      expectActionCenteredOnInputs(form.labels, action, scope)
    }
  })

  it('keeps every field label on the outline of its empty box at 1512×982', async () => {
    await renderFormsAt(1512, 982)
    for (const form of FORMS) {
      const scope = screen.getByRole('region', { name: form.title })
      expectLabelsOnOutline(form.labels, scope)
    }
  })

  it('gives each field a full line and puts each action below them at the right at 390×844', async () => {
    await renderFormsAt(390, 844)
    for (const form of FORMS) {
      const scope = screen.getByRole('region', { name: form.title })
      const action = within(scope).getByRole('button', { name: form.action })
      expectStackedFilterRow(form.labels, action, scope)
      expectActionAtRowEnd(form.labels, action, scope)
    }
  })
})

describe('SmsPage row actions at the phone content width in Chromium', () => {
  // The shell's content column at a 390px viewport, inside 24px page margins.
  const PHONE_CONTENT_WIDTH = 342
  const LONG_NAME = 'notification-delivery-reminder-template'

  it('pins the actions column to the right edge while the template table scrolls', async () => {
    await page.viewport(390, 844)
    const operations = createAdminOperations(
      makeAdminBackend({
        listSmsTemplates: () =>
          Promise.resolve({ templates: [smsTemplate(LONG_NAME)], next_cursor: '' }),
      }),
    )
    renderWithProviders(
      <div style={{ width: PHONE_CONTENT_WIDTH }}>
        <SmsPage />
      </div>,
      { operations, language: 'en-US' },
    )
    await screen.findByRole('button', { name: removeName(LONG_NAME) })
    await document.fonts.ready

    // Queried on every attempt: the table may re-render between attempts.
    await waitFor(() => {
      const remove = screen.getByRole('button', { name: removeName(LONG_NAME) })
      const cell = remove.closest('td')!
      const container = remove.closest('.MuiTableContainer-root')!
      expect(
        container.scrollWidth,
        'the template table scrolls at this width',
      ).toBeGreaterThan(container.clientWidth + 1)
      expect(
        cell.getBoundingClientRect().right,
        'the actions cell right edge',
      ).toBeLessThanOrEqual(container.getBoundingClientRect().right + 1)
    })
  })
})

describe('SmsPage removal focus in Chromium', () => {
  it('moves focus to the next row after a middle row is removed', async () => {
    await page.viewport(1200, 900)
    await removeRow(['alpha', 'bravo', 'charlie'], 'bravo')

    await waitFor(() => expect(screen.queryByText('bravo')).toBeNull())
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: removeName('charlie') }),
      ).toHaveFocus(),
    )
    expect(document.activeElement).not.toBe(document.body)
  })

  it('moves focus to the previous row after the last row is removed', async () => {
    await page.viewport(1200, 900)
    await removeRow(['alpha', 'bravo', 'charlie'], 'charlie')

    await waitFor(() => expect(screen.queryByText('charlie')).toBeNull())
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: removeName('bravo') }),
      ).toHaveFocus(),
    )
    expect(document.activeElement).not.toBe(document.body)
  })

  it('moves focus to the template table container when the only row is removed', async () => {
    await page.viewport(1200, 900)
    await removeRow(['alpha'], 'alpha')

    await waitFor(() => expect(screen.queryByText('alpha')).toBeNull())
    await waitFor(() =>
      expect(
        screen.getByRole('group', { name: enUS.sms.tableLabel }),
      ).toHaveFocus(),
    )
    expect(document.activeElement).not.toBe(document.body)
  })
})
