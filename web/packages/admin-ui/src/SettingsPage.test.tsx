
import { afterEach, describe, expect, it, vi } from 'vitest'
import { waitForCondition } from '@speed/test-utils/wait'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { zhCN as muiZhCN } from '@mui/material/locale'
import { useTheme } from '@mui/material/styles'
import { useQuery } from '@tanstack/react-query'
import { SettingsPage } from './SettingsPage.js'
import { useAdminUiTranslation } from './internal/translation.js'
import type { AdminSetting } from './operations.js'
import { escapeRegExp } from '../test-utils/escape-regexp.js'
import { buttonClasses } from '@mui/material/Button'
import { renderWithProviders } from '../test-utils/render.js'
import { uiKitResources } from '@speed/ui-kit'
import {
  containerMaxWidthOf,
  emittedStyleText,
  hasCoarsePointerTouchTarget,
} from '@speed/test-utils/emitted-css'
import { mockMatchMedia } from '@speed/test-utils/matchMedia'
import { enableThemeExitDuration } from '../test-utils/motion.js'
import {
  createAdminOperations,
  makeAdminBackend,
  tenantFixture,
} from '../test-utils/operations.js'
import type { AdminBackend } from '../test-utils/operations.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import { settingKeyText } from '../test-utils/settings.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const NEXT_PAGE_LABEL =
  muiZhCN.components?.MuiTablePagination?.defaultProps.getItemAriaLabel?.(
    'next',
  ) ?? ''
const PREVIOUS_PAGE_LABEL =
  muiZhCN.components?.MuiTablePagination?.defaultProps.getItemAriaLabel?.(
    'previous',
  ) ?? ''

function text(
  template: string,
  values: Record<string, string>,
): string {
  return template.replace(/\{\{(\w+)\}\}/g, (match, key: string) =>
    values[key] ?? match,
  )
}

function MonoFontProbe() {
  const theme = useTheme()
  return (
    <span
      data-testid="mono-font-probe"
      style={{ fontFamily: theme.typography.fontFamilyMono }}
    />
  )
}

const COPY_VALUE_TEMPLATE = (
  uiKitResources['zh-CN'] as unknown as {
    readonly dataTable: { readonly copyValue: string }
  }
).dataTable.copyValue

function copyLabel(value: string): string {
  return text(COPY_VALUE_TEMPLATE, { value })
}

const item: AdminSetting = {
  key: 'mail.retry',
  namespace: 'mail',
  type: 'int',
  title: '',
  description: 'Retry count',
  control: '',
  options: [],
  domain: '',
  sensitive: false,
  default: '3',
  written: '5',
  has_row: true,
  value: '5',
}

const defaultItem: AdminSetting = {
  ...item,
  key: 'mail.limit',
  written: '',
  has_row: false,
  value: '3',
}

const sessionItem: AdminSetting = {
  ...item,
  key: 'authn.session.absolute-lifetime',
  namespace: 'authn',
  type: 'duration',
  description: 'Absolute session lifetime',
  default: '24h',
  written: '',
  has_row: false,
  value: '24h',
}

// jsdom implements no layout, so elements have no scrollIntoView; the tests that
// observe the region's scroll install this spy.
function stubScrollIntoView(): ReturnType<typeof vi.fn> {
  const spy = vi.fn()
  Object.defineProperty(Element.prototype, 'scrollIntoView', {
    configurable: true,
    writable: true,
    value: spy,
  })
  return spy
}

afterEach(() => {
  delete (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView
})

// A value-class failure is written under the failed row's key; this answers
// that element, or null when the row carries none.
function errorHintOf(input: HTMLElement): HTMLElement | null {
  const ids = (input.getAttribute('aria-describedby') ?? '').split(' ')
  const id = ids.find((candidate) => candidate.startsWith('settings-error-'))
  return id === undefined ? null : document.getElementById(id)
}

function savedOne(key: string): string {
  return text(zhCN.settings.savedOne, { key })
}

function invalidValuePointer(key: string): string {
  return text(zhCN.settings.saveBar.invalidValue, { key })
}

function saveBarOf(): HTMLElement {
  const bar = screen
    .getByRole('button', { name: zhCN.settings.saveBar.save })
    .parentElement
  if (bar === null) {
    throw new Error('the save button has no parent')
  }
  return bar
}

// jsdom renders no layout and evaluates no media query, so a viewport-keyed sx
// value is only observable in the generated stylesheet.
function alignItemsAt(
  css: string,
  element: Element,
  minWidth: number,
): string | undefined {
  const emotionClass = Array.from(element.classList).find((name) =>
    name.startsWith('css-'),
  )
  if (emotionClass === undefined) {
    return undefined
  }
  const rule = new RegExp(
    `@media \\(min-width:${minWidth}px\\)\\{\\.${escapeRegExp(emotionClass)}\\{([^}]*)\\}\\}`,
  ).exec(css)?.[1]
  return rule === undefined
    ? undefined
    : /(?:^|;)align-items:([^;]+)/.exec(rule)?.[1]
}

describe('SettingsPage', () => {
  it('renders the settled empty state when no item is declared', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(<SettingsPage />, { operations })
    expect(await screen.findByText(zhCN.settings.empty.title)).toBeInTheDocument()
  })

  it('raises its secondary navigation and compact actions to the floor', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve([item]) }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const all = await screen.findByRole('button', { name: zhCN.settings.nav.all })
    const namespace = await screen.findByRole('button', { name: 'mail' })
    const remove = screen.getByRole('button', {
      name: text(zhCN.settings.restoreAria, { key: 'mail.retry' }),
    })
    const refresh = screen.getByRole('button', { name: zhCN.common.refresh })
    for (const control of [all, namespace, remove, refresh]) {
      expect(hasCoarsePointerTouchTarget(control)).toBe(true)
    }
  })

  it('renders a declared item with its resolved value', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve([item]) }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    expect(await screen.findByDisplayValue('5')).toBeInTheDocument()
    expect(screen.getByRole('textbox', { name: 'mail.retry' })).toBeInTheDocument()
  })

  it('marks the declared default apart from an override and offers removal only on the override', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([defaultItem, item]),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })

    expect(await screen.findByDisplayValue('3')).toBeInTheDocument()
    expect(screen.getByText(zhCN.settings.state.default)).toBeInTheDocument()
    expect(screen.getByText(zhCN.settings.state.overridden)).toBeInTheDocument()

    expect(
      screen.getByRole('button', { name: text(zhCN.settings.restoreAria, { key: 'mail.retry' }) }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: text(zhCN.settings.restoreAria, { key: 'mail.limit' }) }),
    ).toBeNull()

    expect(screen.getByRole('textbox', { name: 'mail.limit' })).toBeEnabled()
  })

  it('shows each row its own description and declared default', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([item, sessionItem]),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByText(settingKeyText('mail.retry'))

    const rowOf = (key: string): HTMLElement => {
      const row = document
        .querySelector(`[data-setting-key="${key}"]`)
        ?.closest('tr')
      expect(row).not.toBeNull()
      return row as HTMLElement
    }

    expect(within(rowOf('mail.retry')).getByText('Retry count')).toBeInTheDocument()
    expect(
      within(rowOf('mail.retry')).getByText(
        text(zhCN.settings.field.defaultValue, { value: '3' }),
      ),
    ).toBeInTheDocument()

    expect(
      within(rowOf('authn.session.absolute-lifetime')).getByText(
        'Absolute session lifetime',
      ),
    ).toBeInTheDocument()
    expect(
      within(rowOf('authn.session.absolute-lifetime')).getByText(
        text(zhCN.settings.field.defaultValue, { value: '24h' }),
      ),
    ).toBeInTheDocument()
  })

  it('shows the declared default on an overridden row, not its current value', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve([item]) }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByText(settingKeyText('mail.retry'))

    const row = screen.getByText(settingKeyText('mail.retry')).closest('tr') as HTMLElement
    expect(within(row).getByText(zhCN.settings.state.overridden)).toBeInTheDocument()
    expect(
      within(row).getByText(text(zhCN.settings.field.defaultValue, { value: '3' })),
    ).toBeInTheDocument()
    expect(
      within(row).queryByText(
        text(zhCN.settings.field.defaultValue, { value: '5' }),
      ),
    ).toBeNull()
  })

  it('leaves the default line out when the setting declares no default', async () => {
    const masked: AdminSetting = {
      ...item,
      key: 'mail.password',
      sensitive: true,
      description: 'SMTP password',
      default: '',
      written: '********',
      has_row: true,
      value: '********',
    }
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve([masked]) }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByText(settingKeyText('mail.password'))

    const row = screen.getByText(settingKeyText('mail.password')).closest('tr') as HTMLElement
    expect(within(row).getByText('SMTP password')).toBeInTheDocument()
    const labelPrefix = zhCN.settings.field.defaultValue.replace('{{value}}', '')
    expect(
      within(row).queryByText(new RegExp(`^${escapeRegExp(labelPrefix)}`)),
    ).toBeNull()
  })

  it('keeps the state column on one line', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([defaultItem, item]),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByText(zhCN.settings.state.default)

    for (const label of [
      zhCN.settings.state.default,
      zhCN.settings.state.overridden,
    ]) {
      const cell = screen.getByText(label).closest('td')
      expect(cell).not.toBeNull()
      expect(cell).toHaveStyle({ whiteSpace: 'nowrap' })
    }
  })

  it('stretches the content column across the cross axis below md', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve([item]) }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const nav = await screen.findByRole('navigation', {
      name: zhCN.settings.nav.label,
    })
    const container = nav.parentElement
    expect(container).not.toBeNull()

    const css = emittedStyleText()
    expect(alignItemsAt(css, container as Element, 0)).toBe('stretch')
    expect(alignItemsAt(css, container as Element, 900)).toBe('flex-start')
  })

  it('caps the key line, wraps it after the dots and leaves the declaration uncapped', async () => {
    const longDescription =
      'Whether the mail carrier retries a refused message, measured against the delivery attempts recorded for that message and the configured retry window for this deployment.'
    const described: AdminSetting = {
      ...item,
      key: 'mail.delivery.retry',
      description: longDescription,
    }
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve([described]) }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const key = await screen.findByText(settingKeyText('mail.delivery.retry'))
    const cell = key.closest('td')
    expect(cell).not.toBeNull()

    expect(containerMaxWidthOf(key)).toEqual(
      new Map([
        [0, 160],
        [900, 200],
      ]),
    )
    expect(key).not.toHaveStyle({ whiteSpace: 'nowrap' })
    expect(key).not.toHaveStyle({ textOverflow: 'ellipsis' })
    expect(key).not.toHaveStyle({ overflow: 'hidden' })
    expect(key.textContent).toBe('mail.delivery.retry')
    const breaks = Array.from(key.querySelectorAll('wbr'))
    expect(breaks).toHaveLength(2)
    for (const mark of breaks) {
      expect(mark.previousSibling?.textContent?.endsWith('.')).toBe(true)
    }

    const wrapper = cell?.firstElementChild
    expect(wrapper).not.toBeNull()
    expect(containerMaxWidthOf(wrapper as Element)).toEqual(new Map())
    expect(
      containerMaxWidthOf(
        within(cell as HTMLElement).getByText(longDescription),
      ),
    ).toEqual(new Map())
  })

  it('places the copy control right after the key and copies the whole key', async () => {
    const user = userEvent.setup()
    const written: string[] = []
    const writeText = vi.fn((value: string) => {
      written.push(value)
      return Promise.resolve()
    })
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
    const long: AdminSetting = { ...item, key: 'mail.delivery.retry' }
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve([long]) }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const key = await screen.findByText(settingKeyText('mail.delivery.retry'))
    const cell = key.closest('td') as HTMLElement
    const copy = within(cell).getByRole('button', {
      name: copyLabel('mail.delivery.retry'),
    })
    const label = cell.querySelector('label') as HTMLElement
    expect(label).not.toBeNull()
    expect(label.textContent).toBe('retry')
    expect(label.querySelector('button')).toBeNull()
    const glue = copy.parentElement as HTMLElement
    expect(glue).not.toBe(key)
    expect(key).toContainElement(glue)
    expect(copy.previousSibling).toBe(label)
    expect(glue).toHaveStyle({ whiteSpace: 'nowrap' })
    expect(glue.textContent).toBe('retry')
    expect(cell).not.toHaveAttribute('title')

    await user.click(copy)
    expect(written).toEqual(['mail.delivery.retry'])
  })

  it('leads a titled row with its title and sets the key below in the secondary monospace style', async () => {
    const user = userEvent.setup()
    const written: string[] = []
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: (value: string) => {
          written.push(value)
          return Promise.resolve()
        },
      },
    })
    const titled: AdminSetting = { ...item, title: 'Retry attempts' }
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve([titled]) }),
    )
    renderWithProviders(
      <>
        <MonoFontProbe />
        <SettingsPage />
      </>,
      { operations },
    )
    const key = await screen.findByText(settingKeyText('mail.retry'))
    const title = screen.getByText('Retry attempts')
    const box = key.closest('[data-setting-key]') as HTMLElement
    expect(box.firstElementChild).toBe(title)
    expect(
      title.compareDocumentPosition(key) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    expect(key.className).toContain('MuiTypography-caption')
    expect(getComputedStyle(key).fontFamily).toBe(
      getComputedStyle(screen.getByTestId('mono-font-probe')).fontFamily,
    )
    expect(box.querySelectorAll('[data-setting-key-text]')).toHaveLength(1)

    await user.click(
      within(box).getByRole('button', { name: copyLabel('mail.retry') }),
    )
    expect(written).toEqual(['mail.retry'])
  })

  it('leads an untitled row with its key and writes the key line once', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve([item]) }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const key = await screen.findByText(settingKeyText('mail.retry'))
    const box = key.closest('[data-setting-key]') as HTMLElement
    expect(box.querySelector('[data-setting-key-text]')).toBe(key)
    expect(box.firstElementChild).toBe(key)
    expect(key.className).toContain('MuiTypography-body2')
    expect(document.querySelectorAll('[data-setting-key-text]')).toHaveLength(1)
  })

  it('names the first column from the language resources, on the header and the stacked label', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve([item]) }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const key = await screen.findByText(settingKeyText('mail.retry'))
    expect(
      screen.getByRole('columnheader', { name: zhCN.settings.column.key }),
    ).toBeInTheDocument()
    expect(
      key.closest('[data-setting-key]')?.getAttribute('data-label'),
    ).toBe(zhCN.settings.column.key)
  })

  it('has no type column and writes the type and the allowed values under the value box', async () => {
    const choice: AdminSetting = {
      ...item,
      key: 'mail.mode',
      type: 'string',
      domain: 'closed or open',
      value: 'open',
    }
    const named: AdminSetting = {
      ...item,
      key: 'mail.channel',
      type: 'account.listingChannel',
      domain: '',
    }
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([item, choice, named]),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByText(settingKeyText('mail.retry'))

    expect(
      screen.queryByRole('columnheader', { name: '类型' }),
    ).toBeNull()

    const hintOf = (key: string): HTMLElement => {
      const box = screen.getByRole('textbox', { name: key })
      const id = box.getAttribute('aria-describedby')
      expect(id).not.toBeNull()
      const hint = document.getElementById(id as string)
      expect(hint).not.toBeNull()
      return hint as HTMLElement
    }

    const integer = hintOf('mail.retry')
    expect(integer).toHaveTextContent(zhCN.settings.type.integer)
    expect(integer.textContent).not.toContain(
      zhCN.settings.field.allowedValues.replace('{{rule}}', ''),
    )

    const closed = hintOf('mail.mode')
    expect(closed).toHaveTextContent(zhCN.settings.type.text)
    expect(closed).toHaveTextContent(
      text(zhCN.settings.field.allowedValues, { rule: 'closed or open' }),
    )

    expect(hintOf('mail.channel')).toHaveTextContent('account.listingChannel')
  })

  it('marks a changed row as unsaved with text and drops the mark once the value is restored', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([item, defaultItem]),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const input = await screen.findByRole('textbox', { name: 'mail.retry' })
    const row = input.closest('tr') as HTMLElement
    const other = screen.getByRole('textbox', { name: 'mail.limit' })
      .closest('tr') as HTMLElement
    expect(within(row).queryByText(zhCN.settings.state.unsaved)).toBeNull()

    await user.clear(input)
    await user.type(input, '9')
    expect(within(row).getByText(zhCN.settings.state.unsaved)).toBeInTheDocument()
    expect(row.querySelector('[data-unsaved="true"]')).not.toBeNull()
    expect(within(other).queryByText(zhCN.settings.state.unsaved)).toBeNull()
    expect(
      screen.getByText(text(zhCN.settings.saveBar.pending, { count: '1' })),
    ).toBeInTheDocument()

    await user.clear(input)
    await user.type(input, '5')
    expect(within(row).queryByText(zhCN.settings.state.unsaved)).toBeNull()
    expect(row.querySelector('[data-unsaved="true"]')).toBeNull()
  })

  it('top-aligns the row so the value and copy control sit on the key line', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve([item]) }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const key = await screen.findByText(settingKeyText('mail.retry'))
    const row = key.closest('tr')
    expect(row).not.toBeNull()

    expect(row).toHaveStyle({ verticalAlign: 'top' })

    const copy = within(row as HTMLElement).getByRole('button', {
      name: copyLabel('mail.retry'),
    })
    expect(key).toContainElement(copy)
  })

  it('marks a row written as the empty string as an override', async () => {
    const emptyText: AdminSetting = {
      ...item,
      key: 'authn.sms.allowed-prefixes',
      type: 'string',
      default: '[]',
      written: '',
      has_row: true,
      value: '',
    }
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([emptyText]),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })

    expect(await screen.findByText(zhCN.settings.state.overridden)).toBeInTheDocument()
    expect(
      screen.getByRole('button', {
        name: text(zhCN.settings.restoreAria, { key: 'authn.sms.allowed-prefixes' }),
      }),
    ).toBeInTheDocument()
  })

  it('renders the items in a table and pages a large declared set', async () => {
    const many: AdminSetting[] = Array.from({ length: 12 }, (_, index) => ({
      ...item,
      key: `mail.key-${index}`,
      value: `${index}`,
      written: `${index}`,
    }))
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve(many) }),
    )
    const { container } = renderWithProviders(<SettingsPage />, { operations })
    await screen.findByDisplayValue('0')

    expect(container.querySelector('table')).not.toBeNull()
    expect(screen.getAllByRole('textbox')).toHaveLength(10)
    expect(screen.queryByDisplayValue('11')).toBeNull()
  })

  it("renders a sensitive item's masked value as the server sent it", async () => {
    const user = userEvent.setup()
    const masked: AdminSetting = {
      ...item,
      key: 'mail.password',
      sensitive: true,
      default: '',
      written: '********',
      has_row: true,
      value: '********',
    }
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve([masked]) }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    expect(await screen.findByDisplayValue('********')).toBeInTheDocument()

    expect(screen.getByText(zhCN.settings.state.overridden)).toBeInTheDocument()
    await user.click(
      screen.getByRole('button', { name: text(zhCN.settings.restoreAria, { key: 'mail.password' }) }),
    )
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByRole('button', { name: zhCN.settings.restoreConfirm }))

    expect(
      await screen.findByText(text(zhCN.settings.restoredNoDefault, { key: 'mail.password' })),
    ).toBeInTheDocument()
  })

  it('marks a sensitive item with no row as the default and offers no removal', async () => {
    const masked: AdminSetting = {
      ...item,
      key: 'mail.password',
      sensitive: true,
      default: '',
      written: '********',
      has_row: false,
      value: '********',
    }
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve([masked]) }),
    )
    renderWithProviders(<SettingsPage />, { operations })

    expect(await screen.findByDisplayValue('********')).toBeInTheDocument()
    expect(screen.getByText(zhCN.settings.state.default)).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: text(zhCN.settings.restoreAria, { key: 'mail.password' }) }),
    ).toBeNull()
  })

  it('lists the namespaces in the secondary navigation and narrows the read on selection', async () => {
    const user = userEvent.setup()
    const seen: (string | undefined)[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: (namespace) => {
          seen.push(namespace)
          return Promise.resolve(namespace === 'mail' ? [item] : [item])
        },
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByDisplayValue('5')

    const nav = screen.getByRole('navigation', { name: zhCN.settings.nav.label })
    expect(within(nav).getByText(zhCN.settings.nav.all)).toBeInTheDocument()
    await user.click(within(nav).getByText('mail'))

    await waitFor(() => expect(seen).toContain('mail'))
  })

  it('offers the namespaces as a labelled select below md and narrows the read on a choice', async () => {
    mockMatchMedia(false)
    const user = userEvent.setup()
    const seen: (string | undefined)[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: (namespace) => {
          seen.push(namespace)
          return Promise.resolve([item, sessionItem])
        },
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByDisplayValue('5')

    const nav = screen.getByRole('navigation', { name: zhCN.settings.nav.label })
    expect(within(nav).queryByRole('list')).toBeNull()
    const select = within(nav).getByRole('combobox', { name: zhCN.settings.nav.select })
    expect(select).toHaveTextContent(zhCN.settings.nav.all)
    await user.click(select)
    const listbox = await screen.findByRole('listbox')
    expect(
      within(listbox).getAllByRole('option').map((option) => option.textContent),
    ).toEqual([zhCN.settings.nav.all, 'authn', 'mail'])
    await user.click(within(listbox).getByRole('option', { name: 'mail' }))

    await waitFor(() => expect(seen).toContain('mail'))
    expect(select).toHaveTextContent('mail')
    await expectNoAxeViolations()
  })

  it('keeps the chosen namespace in the narrow select while a language switch re-reads its options', async () => {
    mockMatchMedia(false)
    const user = userEvent.setup()
    let read = (): Promise<AdminSetting[]> => Promise.resolve([item, sessionItem])
    const operations = {
      ...createAdminOperations(makeAdminBackend()),
      // The production read keys by language, so a switch re-reads with no cached answer.
      useSettings(namespace: string | undefined) {
        const { i18n } = useAdminUiTranslation()
        return useQuery({ queryKey: ['settings', namespace, i18n.language], queryFn: () => read() })
      },
    }
    const warn = vi.spyOn(console, 'warn')
    try {
      const { i18n } = renderWithProviders(<SettingsPage />, { operations })
      const select = await screen.findByRole('combobox', { name: zhCN.settings.nav.select })
      await user.click(select)
      await user.click(await screen.findByRole('option', { name: 'mail' }))
      await waitFor(() => expect(select).toHaveTextContent('mail'))
      read = () => new Promise(() => {})
      await act(async () => {
        await i18n.changeLanguage('en-US')
      })
      expect(select).toHaveTextContent('mail')
      expect(warn.mock.calls.flat().join(' ')).not.toContain('out-of-range')
    } finally {
      warn.mockRestore()
    }
  })

  it('disables the narrow namespace select while a batch save is in flight', async () => {
    mockMatchMedia(false)
    const user = userEvent.setup()
    let release: (() => void) | undefined
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([item]),
        setSetting: () =>
          new Promise<void>((resolve) => {
            release = resolve
          }),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const input = await screen.findByDisplayValue('5')
    await user.clear(input)
    await user.type(input, '9')
    await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))

    const select = screen.getByRole('combobox', { name: zhCN.settings.nav.select })
    await waitFor(() => expect(select).toHaveAttribute('aria-disabled', 'true'))

    await act(async () => {
      release?.()
    })
  })

  it('writes every changed item from the sticky save bar', async () => {
    const user = userEvent.setup()
    const writes: string[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([item]),
        setSetting: (input) => {
          writes.push(`set:${input.namespace}.${input.key}=${input.value}`)
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const input = await screen.findByDisplayValue('5')

    const save = screen.getByRole('button', { name: zhCN.settings.saveBar.save })
    expect(save).toHaveAttribute('aria-disabled', 'true')
    expect(save).toHaveAccessibleDescription(zhCN.settings.saveBar.unchanged)

    await user.clear(input)
    await user.type(input, '9')
    await user.click(save)
    expect(writes).toContain('set:mail.retry=9')
    expect(await screen.findByText(savedOne('mail.retry'))).toBeInTheDocument()
  })

  it('keeps the save action focusable and explained while nothing changed', async () => {
    const user = userEvent.setup()
    const writes: string[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([item]),
        setSetting: (input) => {
          writes.push(`${input.key}=${input.value}`)
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByDisplayValue('5')
    const save = screen.getByRole('button', { name: zhCN.settings.saveBar.save })

    save.focus()
    expect(save).toHaveFocus()
    expect(save).toHaveAttribute('aria-disabled', 'true')
    expect(save).toHaveAccessibleDescription(zhCN.settings.saveBar.unchanged)

    await user.click(save)
    expect(fireEvent.click(save)).toBe(false)
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(writes).toHaveLength(0)
    expect(screen.queryByText(/^已保存/)).toBeNull()
  })

  it('keeps the save bar out of the progress state while a row removal runs', async () => {
    const user = userEvent.setup()
    let release: (() => void) | undefined
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([item]),
        removeSetting: () =>
          new Promise<void>((resolve) => {
            release = resolve
          }),
      }),
    )
    enableThemeExitDuration()
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByDisplayValue('5')

    const remove = screen.getByRole('button', {
      name: text(zhCN.settings.restoreAria, { key: 'mail.retry' }),
    })
    await user.click(remove)
    const dialog = await screen.findByRole('dialog')
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.settings.restoreConfirm }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    const save = screen.getByRole('button', {
      name: zhCN.settings.saveBar.save,
    })
    expect(remove).toHaveAttribute('aria-busy', 'true')
    expect(save).not.toHaveAttribute('aria-busy', 'true')
    expect(save).toHaveAttribute('aria-disabled', 'true')
    expect(save).not.toHaveAccessibleDescription()

    await act(async () => {
      release?.()
    })
  })

  it('saves a whole batch and confirms once that the settings landed', async () => {
    const user = userEvent.setup()
    const writes: string[] = []
    const second: AdminSetting = {
      ...item,
      key: 'mail.limit',
      value: '3',
      written: '3',
    }
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([item, second]),
        setSetting: (input) => {
          writes.push(`${input.key}=${input.value}`)
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const retry = await screen.findByRole('textbox', { name: 'mail.retry' })
    const limit = screen.getByRole('textbox', { name: 'mail.limit' })
    await user.clear(retry)
    await user.type(retry, '9')
    await user.clear(limit)
    await user.type(limit, '7')
    await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))

    await waitForCondition(() => {
      expect(writes).toEqual(['retry=9', 'limit=7'])
    })
    const message = text(zhCN.settings.savedFew, {
      count: '2',
      keys: ['mail.retry', 'mail.limit'].join(zhCN.settings.listSeparator),
    })
    expect(await screen.findByText(message)).toBeInTheDocument()
    expect(screen.getAllByText(/^已保存/)).toHaveLength(1)
    expect(within(saveBarOf()).getByText(message)).toBeInTheDocument()
  })

  it('names one setting, two or three settings, or the count with the first three keys', async () => {
    const user = userEvent.setup()
    const items: AdminSetting[] = Array.from({ length: 4 }, (_, index) => ({
      ...item,
      key: `mail.k${index}`,
      value: `${index}`,
      written: `${index}`,
    }))
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve(items),
        setSetting: () => Promise.resolve(),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByRole('textbox', { name: 'mail.k0' })
    const edit = async (index: number) => {
      const box = screen.getByRole('textbox', { name: `mail.k${index}` })
      await user.clear(box)
      await user.type(box, 'z')
    }
    const save = () =>
      user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))
    const keys = (count: number) =>
      Array.from({ length: count }, (_, index) => `mail.k${index}`).join(
        zhCN.settings.listSeparator,
      )

    await edit(0)
    await save()
    expect(await screen.findByText(savedOne('mail.k0'))).toBeInTheDocument()

    await edit(0)
    await edit(1)
    await edit(2)
    await save()
    expect(
      await screen.findByText(
        text(zhCN.settings.savedFew, { count: '3', keys: keys(3) }),
      ),
    ).toBeInTheDocument()

    await edit(0)
    await edit(1)
    await edit(2)
    await edit(3)
    await save()
    expect(
      await screen.findByText(
        text(zhCN.settings.savedMany, { count: '4', keys: keys(3) }),
      ),
    ).toBeInTheDocument()
  })

  it('keeps the unavailable reason as visible text in the save bar', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve([item]) }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByDisplayValue('5')

    const reason = within(saveBarOf()).getByText(zhCN.settings.saveBar.unchanged)
    const save = screen.getByRole('button', { name: zhCN.settings.saveBar.save })
    expect(reason).toBeVisible()
    expect(save.getAttribute('aria-describedby')).toContain(reason.id)
  })

  it('reports only the first batch failure, keeps its drafts and pages to it', async () => {
    const user = userEvent.setup()
    const items: AdminSetting[] = Array.from({ length: 13 }, (_, index) => ({
      ...item,
      key: `mail.key-${index}`,
      value: `${index}`,
      written: `${index}`,
    }))
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve(items),
        setSetting: (input) => {
          if (input.key === 'key-11') {
            return Promise.reject({ code: 'settings.invalid_value' })
          }
          if (input.key === 'key-12') {
            return Promise.reject({ code: 'settings.bad_request' })
          }
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })

    await user.click(await screen.findByRole('button', { name: NEXT_PAGE_LABEL }))
    const eleventh = await screen.findByRole('textbox', { name: 'mail.key-11' })
    await user.clear(eleventh)
    await user.type(eleventh, 'x11')
    const twelfth = screen.getByRole('textbox', { name: 'mail.key-12' })
    await user.clear(twelfth)
    await user.type(twelfth, 'x12')
    await user.click(screen.getByRole('button', { name: PREVIOUS_PAGE_LABEL }))
    const first = await screen.findByRole('textbox', { name: 'mail.key-0' })
    await user.clear(first)
    await user.type(first, 'x0')
    await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))

    expect(await screen.findByRole('alert')).toHaveTextContent(
      invalidValuePointer('mail.key-11'),
    )
    expect(
      screen.queryByText(zhCN.errors.settings.bad_request),
    ).toBeNull()
    expect(screen.queryByText(/^已保存/)).toBeNull()

    expect(
      screen.getByRole('textbox', { name: 'mail.key-11' }),
    ).toHaveValue('x11')
    expect(
      screen.getByRole('textbox', { name: 'mail.key-12' }),
    ).toHaveValue('x12')
    expect(screen.queryByRole('textbox', { name: 'mail.key-0' })).toBeNull()
    expect(screen.getByText(text(zhCN.settings.saveBar.pending, { count: '2' }))).toBeInTheDocument()

    const firstFailed = screen.getByRole('textbox', { name: 'mail.key-11' })
    expect(firstFailed).toHaveAttribute('aria-invalid', 'true')
    const hint = errorHintOf(firstFailed)
    expect(hint).toHaveTextContent(zhCN.errors.settings.invalid_value)
    expect(
      screen.getByRole('textbox', { name: 'mail.key-12' }),
    ).toHaveAttribute('aria-invalid', 'false')
  })

  it('marks the first failed row inline and brings the region into view', async () => {
    mockMatchMedia(false)
    const scrollIntoView = stubScrollIntoView()
    const user = userEvent.setup()
    const items: AdminSetting[] = Array.from({ length: 30 }, (_, index) => ({
      ...item,
      key: `mail.key-${index}`,
      value: `${index}`,
      written: `${index}`,
    }))
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve(items),
        setSetting: (input) =>
          input.key === 'key-24'
            ? Promise.reject({ code: 'settings.invalid_value' })
            : Promise.resolve(),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })

    await user.click(await screen.findByRole('button', { name: NEXT_PAGE_LABEL }))
    await user.click(await screen.findByRole('button', { name: NEXT_PAGE_LABEL }))
    const failed = await screen.findByRole('textbox', { name: 'mail.key-24' })
    const valid = screen.getByRole('textbox', { name: 'mail.key-25' })
    await user.clear(failed)
    await user.type(failed, 'bad')
    await user.clear(valid)
    await user.type(valid, 'ok')
    await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))

    await waitFor(() => expect(failed).toHaveAttribute('aria-invalid', 'true'))
    const hint = errorHintOf(failed)
    expect(hint).not.toBeNull()
    expect(hint).toHaveTextContent(zhCN.errors.settings.invalid_value)

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(invalidValuePointer('mail.key-24'))
    expect(alert).not.toHaveTextContent(zhCN.errors.settings.invalid_value)

    expect(valid).toHaveAttribute('aria-invalid', 'false')
    expect(screen.queryByText(/^已保存/)).toBeNull()

    expect(scrollIntoView).toHaveBeenCalledWith({
      behavior: 'smooth',
      block: 'center',
    })
    const scrolled = scrollIntoView.mock.contexts[0] as HTMLElement
    expect(scrolled.closest('tr')).toBe(failed.closest('tr'))

    expect(screen.getByRole('textbox', { name: 'mail.key-24' })).toHaveValue(
      'bad',
    )

    await expectNoAxeViolations()
  })

  it('jumps to the failed row instead of animating under reduced motion', async () => {
    mockMatchMedia(true)
    const scrollIntoView = stubScrollIntoView()
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([item]),
        setSetting: () => Promise.reject({ code: 'settings.invalid_value' }),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const input = await screen.findByDisplayValue('5')
    await user.clear(input)
    await user.type(input, 'x')
    await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))

    await screen.findByRole('alert')
    expect(scrollIntoView).toHaveBeenCalledWith({
      behavior: 'auto',
      block: 'center',
    })
  })

  it('does not move the page when the batch lands', async () => {
    const scrollIntoView = stubScrollIntoView()
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([item]),
        setSetting: () => Promise.resolve(),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const input = await screen.findByDisplayValue('5')
    await user.clear(input)
    await user.type(input, '9')
    await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))

    expect(await screen.findByText(savedOne('mail.retry'))).toBeInTheDocument()
    expect(scrollIntoView).not.toHaveBeenCalled()
  })

  it('clears the failed marker when the corrected batch lands', async () => {
    const user = userEvent.setup()
    let attempts = 0
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([item]),
        setSetting: () => {
          attempts += 1
          return attempts === 1
            ? Promise.reject({ code: 'settings.invalid_value' })
            : Promise.resolve()
        },
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const input = await screen.findByDisplayValue('5')
    await user.clear(input)
    await user.type(input, 'x')
    await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))
    await screen.findByRole('alert')
    expect(input).toHaveAttribute('aria-invalid', 'true')

    await user.clear(input)
    await user.type(input, '6')
    await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))
    expect(await screen.findByText(savedOne('mail.retry'))).toBeInTheDocument()
    expect(input).toHaveAttribute('aria-invalid', 'false')
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('keeps paging, the page size and the header refresh inert while a batch save is in flight', async () => {
    const user = userEvent.setup()
    const items: AdminSetting[] = Array.from({ length: 30 }, (_, index) => ({
      ...item,
      key: `mail.key-${index}`,
      value: `${index}`,
      written: `${index}`,
    }))
    let release: (() => void) | undefined
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve(items),
        setSetting: () =>
          new Promise<void>((resolve) => {
            release = resolve
          }),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })

    // A middle page: after the save settles, neither direction is at a
    // boundary, so each one's recovery is the save's alone.
    await screen.findByRole('textbox', { name: 'mail.key-0' })
    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    const first = await screen.findByRole('textbox', { name: 'mail.key-10' })
    await user.clear(first)
    await user.type(first, 'x')
    await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: zhCN.common.refresh }),
      ).toHaveAttribute('aria-disabled', 'true'),
    )

    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    expect(
      screen.getByRole('textbox', { name: 'mail.key-10' }),
    ).toBeInTheDocument()
    expect(screen.queryByRole('textbox', { name: 'mail.key-20' })).toBeNull()

    // Nor can the page-size selector change the slice under the save: the
    // write disables it outright.
    const sizeSelect = within(
      screen.getByRole('group', { name: zhCN.settings.tableLabel }),
    ).getByRole('combobox')
    expect(sizeSelect).toHaveAttribute('aria-disabled', 'true')
    expect(sizeSelect).toHaveClass('Mui-disabled')
    expect(screen.getAllByRole('textbox')).toHaveLength(10)
    expect(screen.queryByRole('textbox', { name: 'mail.key-20' })).toBeNull()

    await act(async () => {
      release?.()
    })

    // The save no longer owns the pager: both directions and the size
    // selector are usable again.
    const previous = screen.getByRole('button', { name: PREVIOUS_PAGE_LABEL })
    const next = screen.getByRole('button', { name: NEXT_PAGE_LABEL })
    await waitFor(() => {
      expect(previous).not.toHaveAttribute('aria-disabled')
      expect(next).not.toHaveAttribute('aria-disabled')
    })
    expect(sizeSelect).not.toHaveAttribute('aria-disabled')
    expect(sizeSelect).not.toHaveClass('Mui-disabled')
    await user.click(sizeSelect)
    expect(await screen.findByRole('listbox')).toBeInTheDocument()
  })

  it('marks the pager directions unavailable and keeps them focusable while a batch save is in flight', async () => {
    const user = userEvent.setup()
    const items: AdminSetting[] = Array.from({ length: 30 }, (_, index) => ({
      ...item,
      key: `mail.key-${index}`,
      value: `${index}`,
      written: `${index}`,
    }))
    let release: (() => void) | undefined
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve(items),
        setSetting: () =>
          new Promise<void>((resolve) => {
            release = resolve
          }),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })

    await screen.findByRole('textbox', { name: 'mail.key-0' })
    // A middle page: the save alone, not a boundary, makes both unavailable.
    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    const current = await screen.findByRole('textbox', { name: 'mail.key-10' })

    await user.clear(current)
    await user.type(current, 'x')

    const previous = screen.getByRole('button', { name: PREVIOUS_PAGE_LABEL })
    const next = screen.getByRole('button', { name: NEXT_PAGE_LABEL })
    // A pointer click would move focus to the save action, so activate it
    // without one and keep the direction focused.
    next.focus()
    fireEvent.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))
    await waitFor(() =>
      expect(next).toHaveAttribute('aria-disabled', 'true'),
    )
    expect(previous).toHaveAttribute('aria-disabled', 'true')
    expect(next).toHaveFocus()
    // Both stay in the tab order: the attribute, not a native disable.
    expect(next).not.toBeDisabled()
    expect(previous).not.toBeDisabled()
    const sizeSelect = within(
      screen.getByRole('group', { name: zhCN.settings.tableLabel }),
    ).getByRole('combobox')
    expect(sizeSelect).toHaveAttribute('aria-disabled', 'true')
    expect(sizeSelect).toHaveClass('Mui-disabled')
    await user.click(sizeSelect)
    expect(screen.queryByRole('listbox')).toBeNull()

    await user.click(next)
    expect(screen.getByRole('textbox', { name: 'mail.key-10' })).toBeInTheDocument()
    expect(screen.queryByRole('textbox', { name: 'mail.key-20' })).toBeNull()

    await act(async () => {
      release?.()
    })

    // The write no longer owns the pager: both directions are usable again
    // and the size selector opens.
    await waitFor(() => {
      expect(previous).not.toHaveAttribute('aria-disabled')
      expect(next).not.toHaveAttribute('aria-disabled')
    })
    expect(sizeSelect).not.toHaveAttribute('aria-disabled')
    expect(sizeSelect).not.toHaveClass('Mui-disabled')
    await user.click(sizeSelect)
    expect(await screen.findByRole('listbox')).toBeInTheDocument()
  })

  it('keeps the namespace navigation focusable and inert while a batch save is in flight', async () => {
    const user = userEvent.setup()
    const seen: (string | undefined)[] = []
    let release: (() => void) | undefined
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: (namespace) => {
          seen.push(namespace)
          return Promise.resolve([item])
        },
        setSetting: () =>
          new Promise<void>((resolve) => {
            release = resolve
          }),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const input = await screen.findByDisplayValue('5')
    await user.clear(input)
    await user.type(input, '9')
    await user.click(
      screen.getByRole('button', { name: zhCN.settings.saveBar.save }),
    )

    const nav = screen.getByRole('navigation', { name: zhCN.settings.nav.label })
    const mailButton = within(nav).getByRole('button', { name: 'mail' })
    await waitFor(() =>
      expect(mailButton).toHaveAttribute('aria-disabled', 'true'),
    )
    expect(mailButton).not.toBeDisabled()
    mailButton.focus()
    expect(mailButton).toHaveFocus()
    await user.click(mailButton)
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(seen).toEqual([undefined])

    await act(async () => {
      release?.()
    })
  })

  it('clears the batch marker when the row it names is left behind by a later write', async () => {
    const user = userEvent.setup()
    const items: AdminSetting[] = [
      { ...item, key: 'mail.a', value: '1', written: '1' },
      { ...item, key: 'mail.b', value: '2', written: '2' },
    ]
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve(items),
        setSetting: (input) =>
          input.key === 'a'
            ? Promise.reject({ code: 'settings.invalid_value' })
            : Promise.resolve(),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })

    const failed = await screen.findByRole('textbox', { name: 'mail.a' })
    const other = screen.getByRole('textbox', { name: 'mail.b' })
    await user.clear(failed)
    await user.type(failed, 'bad')
    await user.clear(other)
    await user.type(other, 'ok')
    await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))
    await waitFor(() =>
      expect(screen.getByRole('textbox', { name: 'mail.a' })).toHaveAttribute(
        'aria-invalid',
        'true',
      ),
    )

    await user.click(
      screen.getByRole('button', { name: text(zhCN.settings.restoreAria, { key: 'mail.b' }) }),
    )
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByRole('button', { name: zhCN.settings.restoreConfirm }))
    expect(
      await screen.findByText(text(zhCN.settings.restored, { key: 'mail.b', default: '3' })),
    ).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(
      screen.getByRole('textbox', { name: 'mail.a' }),
    ).toHaveAttribute('aria-invalid', 'false')
  })

  it('removes a setting through the row control after confirmation', async () => {
    const user = userEvent.setup()
    const writes: string[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([item]),
        removeSetting: (input) => {
          writes.push(`remove:${input.namespace}.${input.key}`)
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByDisplayValue('5')

    await user.click(screen.getByRole('button', { name: text(zhCN.settings.restoreAria, { key: 'mail.retry' }) }))
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByRole('button', { name: zhCN.settings.restoreConfirm }))
    expect(writes).toContain('remove:mail.retry')
    expect(
      await screen.findByText(text(zhCN.settings.restored, { key: 'mail.retry', default: '3' })),
    ).toBeInTheDocument()
  })

  it('confirms a restore in the default tone and names the default value', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([item]),
        removeSetting: () => Promise.resolve(),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByDisplayValue('5')

    await user.click(
      screen.getByRole('button', { name: text(zhCN.settings.restoreAria, { key: 'mail.retry' }) }),
    )
    const dialog = await screen.findByRole('dialog')
    expect(
      within(dialog).getByText(zhCN.settings.restoreTitle),
    ).toBeInTheDocument()
    expect(
      within(dialog).getByText(
        text(zhCN.settings.restoreMessage, { key: 'mail.retry', default: '3' }),
      ),
    ).toBeInTheDocument()
    const confirmButton = within(dialog).getByRole('button', {
      name: zhCN.settings.restoreConfirm,
    })
    expect(confirmButton).toHaveClass(buttonClasses.colorPrimary)
    expect(confirmButton).not.toHaveClass(buttonClasses.colorError)
  })

  it('states the restore without a value when the setting declares no default', async () => {
    const user = userEvent.setup()
    const noDefault: AdminSetting = { ...item, key: 'mail.relay', default: '' }
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([noDefault]),
        removeSetting: () => Promise.resolve(),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByDisplayValue('5')

    await user.click(
      screen.getByRole('button', { name: text(zhCN.settings.restoreAria, { key: 'mail.relay' }) }),
    )
    const dialog = await screen.findByRole('dialog')
    expect(
      within(dialog).getByText(
        text(zhCN.settings.restoreMessageNoDefault, { key: 'mail.relay' }),
      ),
    ).toBeInTheDocument()
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.settings.restoreConfirm }),
    )
    expect(
      await screen.findByText(text(zhCN.settings.restoredNoDefault, { key: 'mail.relay' })),
    ).toBeInTheDocument()
  })

  it('renders the restore control with its visible text leading the accessible name', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve([item]) }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByDisplayValue('5')
    const control = screen.getByRole('button', {
      name: text(zhCN.settings.restoreAria, { key: 'mail.retry' }),
    })
    expect(control).toHaveTextContent(zhCN.settings.restore)
    expect(control.getAttribute('aria-label')?.startsWith(zhCN.settings.restore)).toBe(true)
    expect(control.getAttribute('aria-label')).toContain('mail.retry')
  })

  it('renders the invalid-value text when a write is refused', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([item]),
        setSetting: () => Promise.reject({ code: 'settings.invalid_value' }),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const input = await screen.findByDisplayValue('5')

    await user.clear(input)
    await user.type(input, 'x')
    await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))

    expect(await screen.findByRole('alert')).toHaveTextContent(
      invalidValuePointer('mail.retry'),
    )
    expect(errorHintOf(input)).toHaveTextContent(
      zhCN.errors.settings.invalid_value,
    )
    expect(input).toHaveValue('x')
  })

  it('writes the invalid-value error under the key and its description, with the allowed values', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () =>
          Promise.resolve([{ ...item, domain: 'closed or open' }]),
        setSetting: () => Promise.reject({ code: 'settings.invalid_value' }),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const input = await screen.findByDisplayValue('5')
    await user.clear(input)
    await user.type(input, 'paused')
    await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))
    await screen.findByRole('alert')

    const error = errorHintOf(input)
    expect(error).not.toBeNull()
    expect(error?.closest('td')).toBe(screen.getByText('Retry count').closest('td'))
    expect(
      within(error as HTMLElement).getByText(zhCN.errors.settings.invalid_value),
    ).toBeInTheDocument()
    expect(error).toHaveTextContent(
      text(zhCN.settings.field.allowedValues, { rule: 'closed or open' }),
    )
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(screen.getAllByText(zhCN.errors.settings.invalid_value)).toHaveLength(1)
  })

  it('clears the inline error, the failed mark and the save bar failure once the failed value is restored', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([item]),
        setSetting: () => Promise.reject({ code: 'settings.invalid_value' }),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const input = await screen.findByDisplayValue('5')
    await user.clear(input)
    await user.type(input, 'x')
    await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))
    await screen.findByRole('alert')
    expect(input).toHaveAttribute('aria-invalid', 'true')

    await user.clear(input)
    await user.type(input, '5')

    expect(input).toHaveAttribute('aria-invalid', 'false')
    expect(errorHintOf(input)).toBeNull()
    expect(screen.queryByText(zhCN.errors.settings.invalid_value)).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
    const save = screen.getByRole('button', { name: zhCN.settings.saveBar.save })
    expect(save).toHaveAttribute('aria-disabled', 'true')
    expect(save).toHaveAccessibleDescription(zhCN.settings.saveBar.unchanged)
  })

  it('keeps the failed row error when another row is edited', async () => {
    const user = userEvent.setup()
    const items: AdminSetting[] = [
      { ...item, key: 'mail.a', value: '1', written: '1' },
      { ...item, key: 'mail.b', value: '2', written: '2' },
    ]
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve(items),
        setSetting: () => Promise.reject({ code: 'settings.invalid_value' }),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const failed = await screen.findByRole('textbox', { name: 'mail.a' })
    await user.clear(failed)
    await user.type(failed, 'bad')
    await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))
    await screen.findByRole('alert')

    const other = screen.getByRole('textbox', { name: 'mail.b' })
    await user.clear(other)
    await user.type(other, '9')

    expect(failed).toHaveAttribute('aria-invalid', 'true')
    expect(errorHintOf(failed)).toHaveTextContent(
      zhCN.errors.settings.invalid_value,
    )
    expect(screen.getByRole('alert')).toHaveTextContent(
      invalidValuePointer('mail.a'),
    )
  })

  it('tells a failure unrelated to the value only in the save bar and points the value box at it', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([item]),
        setSetting: () => Promise.reject({ code: 'authn.contact_required' }),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    const input = await screen.findByDisplayValue('5')
    await user.clear(input)
    await user.type(input, '9')
    await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(zhCN.errors.authn.contact_required)
    expect(within(saveBarOf()).getByRole('alert')).toBe(alert)
    expect(screen.getAllByText(zhCN.errors.authn.contact_required)).toHaveLength(1)
    expect(errorHintOf(input)).toBeNull()
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(input).toHaveAccessibleDescription(zhCN.errors.authn.contact_required)
  })

  it('renders the retryable error placeholder when the read fails', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.reject(new Error('boom')),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    expect(await screen.findByText(zhCN.settings.error.title)).toBeInTheDocument()
    expect(screen.getByText(zhCN.settings.error.description)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: zhCN.settings.retry })).toBeInTheDocument()
  })

  it('renders the permission placeholder with no retry when the read is refused with 403', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.reject({ status: 403, code: 'client.http.403' }),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    expect(await screen.findByText(zhCN.forbidden.title)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: zhCN.settings.retry })).toBeNull()
  })

  it('re-reads the two namespace reads once when both name all namespaces', async () => {
    const user = userEvent.setup()
    const seen: (string | undefined)[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: (namespace) => {
          seen.push(namespace)
          return Promise.resolve([item])
        },
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByDisplayValue('5')

    expect(seen).toEqual([undefined])

    await user.click(
      screen.getByRole('button', { name: zhCN.common.refresh }),
    )
    await waitFor(() => expect(seen).toHaveLength(2))
    expect(seen).toEqual([undefined, undefined])
  })

  it('re-reads the selected namespace and the navigation read on refresh', async () => {
    const user = userEvent.setup()
    const seen: (string | undefined)[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: (namespace) => {
          seen.push(namespace)
          return Promise.resolve([item])
        },
      }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByDisplayValue('5')
    const nav = screen.getByRole('navigation', {
      name: zhCN.settings.nav.label,
    })
    await user.click(within(nav).getByText('mail'))
    await waitFor(() => expect(seen).toContain('mail'))

    const before = seen.length
    await user.click(
      screen.getByRole('button', { name: zhCN.common.refresh }),
    )
    await waitFor(() => expect(seen.length).toBe(before + 2))
    expect(seen.slice(before)).toEqual(['mail', undefined])
  })

  it('keeps unsaved drafts and the current page across a refresh', async () => {
    const user = userEvent.setup()
    const many: AdminSetting[] = Array.from({ length: 12 }, (_, index) => ({
      ...item,
      key: `mail.key-${index}`,
      value: `${index}`,
      written: `${index}`,
    }))
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve(many) }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByDisplayValue('0')

    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    const field = await screen.findByRole('textbox', { name: 'mail.key-10' })
    await user.clear(field)
    await user.type(field, '99')

    await user.click(
      screen.getByRole('button', { name: zhCN.common.refresh }),
    )

    await waitFor(() => {
      expect(screen.getByRole('textbox', { name: 'mail.key-10' })).toHaveValue(
        '99',
      )
    })
    expect(screen.queryByDisplayValue('0')).toBeNull()
  })

  describe('declared value controls', () => {
    const SIGNUP_KEY = 'authn.account.password-signup'
    const SSO_KEY = 'tenant.admission.require-sso'

    const selectItem: AdminSetting = {
      ...item,
      key: SIGNUP_KEY,
      namespace: 'authn.account',
      type: 'string',
      title: 'Self-service sign-up',
      description: 'Who may register.',
      control: 'select',
      options: [
        { value: 'closed', label: 'Closed to everyone' },
        { value: 'open', label: 'Open to everyone' },
      ],
      domain: 'closed or open',
      default: 'open',
      written: '',
      has_row: false,
      value: 'open',
    }
    const switchItem: AdminSetting = {
      ...item,
      key: SSO_KEY,
      namespace: 'tenant.admission',
      type: 'bool',
      title: '',
      description: 'Require SSO.',
      control: 'switch',
      options: [],
      domain: '',
      default: 'false',
      written: '',
      has_row: false,
      value: 'false',
    }

    function setup(
      items: readonly AdminSetting[],
      overrides: Parameters<typeof makeAdminBackend>[0] = {},
    ) {
      const writes: string[] = []
      const operations = createAdminOperations(
        makeAdminBackend({
          listSettings: () => Promise.resolve(items),
          setSetting: (input) => {
            writes.push(`${input.namespace}.${input.key}=${input.value}`)
            return Promise.resolve()
          },
          removeSetting: () => Promise.resolve(),
          ...overrides,
        }),
      )
      renderWithProviders(<SettingsPage />, { operations })
      return writes
    }

    const keyPattern = (key: string) => new RegExp(escapeRegExp(key))

    it('renders a declared select as a combobox that lists the option labels and writes the chosen value', async () => {
      const user = userEvent.setup()
      const writes = setup([selectItem])
      const combobox = await screen.findByRole('combobox', {
        name: keyPattern(SIGNUP_KEY),
      })
      expect(
        screen.getAllByRole('combobox', { name: keyPattern(SIGNUP_KEY) }),
      ).toHaveLength(1)
      expect(screen.queryByRole('textbox', { name: keyPattern(SIGNUP_KEY) })).toBeNull()
      expect(combobox).toHaveTextContent('Open to everyone')

      await user.click(combobox)
      const listbox = await screen.findByRole('listbox')
      expect(
        within(listbox)
          .getAllByRole('option')
          .map((option) => option.textContent),
      ).toEqual(['Closed to everyone', 'Open to everyone'])
      await user.click(within(listbox).getByRole('option', { name: 'Closed to everyone' }))

      const row = combobox.closest('tr') as HTMLElement
      expect(within(row).getByText(zhCN.settings.state.unsaved)).toBeInTheDocument()
      expect(row.querySelector('[data-setting-key][data-unsaved="true"]')).not.toBeNull()
      await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))
      await waitFor(() => expect(writes).toEqual([`${SIGNUP_KEY}=closed`]))
    })

    it('lists a current value outside the options first, shows it as is and lets it be chosen back', async () => {
      const user = userEvent.setup()
      const writes = setup([{ ...selectItem, value: 'paused' }])
      const combobox = await screen.findByRole('combobox', {
        name: keyPattern(SIGNUP_KEY),
      })
      expect(combobox).toHaveTextContent('paused')
      await user.click(combobox)
      const listbox = await screen.findByRole('listbox')
      expect(
        within(listbox)
          .getAllByRole('option')
          .map((option) => option.textContent),
      ).toEqual(['paused', 'Closed to everyone', 'Open to everyone'])
      await user.click(within(listbox).getByRole('option', { name: 'Open to everyone' }))
      await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))
      await waitFor(() => expect(writes).toEqual([`${SIGNUP_KEY}=open`]))
    })

    it('renders a declared switch whose state text follows it, marks it unsaved and writes true then false', async () => {
      const user = userEvent.setup()
      const writes = setup([switchItem])
      const toggle = await screen.findByRole('switch', { name: keyPattern(SSO_KEY) })
      expect(screen.getAllByRole('switch')).toHaveLength(1)
      expect(toggle.closest('.MuiSwitch-root')).toHaveClass('MuiSwitch-edgeStart')
      expect(toggle).not.toBeChecked()
      expect(screen.getByText(zhCN.settings.switch.off)).toBeInTheDocument()

      await user.click(toggle)
      expect(toggle).toBeChecked()
      expect(screen.getByText(zhCN.settings.switch.on)).toBeInTheDocument()
      expect(screen.queryByText(zhCN.settings.switch.off)).toBeNull()
      const row = toggle.closest('tr') as HTMLElement
      expect(within(row).getByText(zhCN.settings.state.unsaved)).toBeInTheDocument()

      await user.click(toggle)
      expect(toggle).not.toBeChecked()
      expect(within(row).queryByText(zhCN.settings.state.unsaved)).toBeNull()

      await user.click(toggle)
      await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))
      await waitFor(() => expect(writes).toEqual([`${SSO_KEY}=true`]))
    })

    it('falls back to a text box for a sensitive item, a non-boolean switch and a select without options', async () => {
      setup([
        { ...selectItem, key: 'a.sensitive', sensitive: true, value: '******' },
        { ...switchItem, key: 'a.maybe', value: 'maybe' },
        { ...selectItem, key: 'a.empty', options: [] },
      ])
      for (const key of ['a.sensitive', 'a.maybe', 'a.empty']) {
        expect(
          await screen.findByRole('textbox', { name: keyPattern(key) }),
        ).toBeInTheDocument()
      }
      expect(screen.queryByRole('combobox', { name: /^a\./ })).toBeNull()
      expect(screen.queryByRole('switch')).toBeNull()
    })

    it('writes no type and rule line under a select or a switch and leaves no dangling description', async () => {
      setup([selectItem, switchItem, item])
      const combobox = await screen.findByRole('combobox', { name: keyPattern(SIGNUP_KEY) })
      const toggle = screen.getByRole('switch', { name: keyPattern(SSO_KEY) })
      const input = screen.getByRole('textbox', { name: keyPattern('mail.retry') })
      expect(screen.queryByText(text(zhCN.settings.field.allowedValues, { rule: 'closed or open' }))).toBeNull()
      expect(screen.queryByText(zhCN.settings.type.switch)).toBeNull()
      expect(combobox).not.toHaveAttribute('aria-describedby')
      expect(toggle).not.toHaveAttribute('aria-describedby')
      expect(input.getAttribute('aria-describedby')).toMatch(/^settings-hint-/)
      expect(
        document.getElementById(input.getAttribute('aria-describedby') as string),
      ).not.toBeNull()
    })

    it('names a titled row control by its title and key and an untitled row control by its key alone', async () => {
      setup([selectItem, switchItem, item])
      const combobox = await screen.findByRole('combobox', { name: keyPattern(SIGNUP_KEY) })
      expect(combobox).toHaveAccessibleName(`Self-service sign-up ${SIGNUP_KEY}`)
      expect(screen.getByRole('switch', { name: keyPattern(SSO_KEY) })).toHaveAccessibleName(SSO_KEY)
      expect(screen.getByRole('textbox', { name: keyPattern('mail.retry') })).toHaveAccessibleName(
        'mail.retry',
      )
    })

    it('takes the control name from the title and a hidden key element, without a label attribute', async () => {
      setup([selectItem, switchItem, item])
      const controls = [
        {
          control: await screen.findByRole('combobox', { name: keyPattern(SIGNUP_KEY) }),
          key: SIGNUP_KEY,
          name: `Self-service sign-up ${SIGNUP_KEY}`,
        },
        {
          control: screen.getByRole('switch', { name: keyPattern(SSO_KEY) }),
          key: SSO_KEY,
          name: SSO_KEY,
        },
        {
          control: screen.getByRole('textbox', { name: keyPattern('mail.retry') }),
          key: 'mail.retry',
          name: 'mail.retry',
        },
      ]
      for (const { control, key, name } of controls) {
        expect(control).not.toHaveAttribute('aria-label')
        expect(control).toHaveAccessibleName(name)
        const refs = (control.getAttribute('aria-labelledby') ?? '').split(' ')
        const keyRef = document.getElementById(refs[refs.length - 1] ?? '')
        expect(keyRef?.textContent).toBe(key)
        expect(keyRef).toHaveAttribute('hidden')
        expect(keyRef?.querySelector('button')).toBeNull()
        expect(keyRef?.closest('[data-setting-key-text]')).toBeNull()
        expect(document.querySelectorAll(`[id="${keyRef?.id ?? ''}"]`)).toHaveLength(1)
        expect(screen.getAllByText(settingKeyText(key))).toHaveLength(1)
        const label = control.closest('tr')?.querySelector('label') ?? null
        if (key === 'mail.retry') {
          expect(label).not.toBeNull()
          expect(label?.querySelector('button')).toBeNull()
        } else {
          expect(label).toBeNull()
        }
      }
    })

    it('writes only the invalid-value error under a rejected select, without a type and rule line', async () => {
      const user = userEvent.setup()
      setup([selectItem], {
        setSetting: () => Promise.reject({ code: 'settings.invalid_value' }),
      })
      const combobox = await screen.findByRole('combobox', { name: keyPattern(SIGNUP_KEY) })
      await user.click(combobox)
      await user.click(await screen.findByRole('option', { name: 'Closed to everyone' }))
      await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))
      await screen.findByRole('alert')

      expect(combobox).toHaveAttribute('aria-invalid', 'true')
      expect(combobox).toHaveAttribute('aria-describedby', `settings-error-${SIGNUP_KEY}`)
      const error = document.getElementById(`settings-error-${SIGNUP_KEY}`)
      expect(error).not.toBeNull()
      expect(error?.textContent).toBe(zhCN.errors.settings.invalid_value)
      expect(
        screen.queryByText(text(zhCN.settings.field.allowedValues, { rule: 'closed or open' })),
      ).toBeNull()
    })

    it('writes only the invalid-value error under a rejected switch, without a type and rule line', async () => {
      const user = userEvent.setup()
      setup([switchItem], {
        setSetting: () => Promise.reject({ code: 'settings.invalid_value' }),
      })
      const toggle = await screen.findByRole('switch', { name: keyPattern(SSO_KEY) })
      await user.click(toggle)
      await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))
      await waitFor(() => expect(toggle).toHaveAttribute('aria-invalid', 'true'))

      expect(toggle).toHaveAttribute('aria-describedby', `settings-error-${SSO_KEY}`)
      const error = document.getElementById(`settings-error-${SSO_KEY}`)
      expect(error).not.toBeNull()
      expect(error?.textContent).toBe(zhCN.errors.settings.invalid_value)
      expect(screen.queryByText(zhCN.settings.type.switch)).toBeNull()
    })

    it('marks a rejected select and switch invalid, points them at the save bar and clears on a change', async () => {
      const user = userEvent.setup()
      setup([selectItem, switchItem], {
        setSetting: () => Promise.reject({ code: 'authn.contact_required' }),
      })
      const combobox = await screen.findByRole('combobox', { name: keyPattern(SIGNUP_KEY) })
      await user.click(combobox)
      await user.click(await screen.findByRole('option', { name: 'Closed to everyone' }))
      await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))
      await screen.findByRole('alert')
      expect(combobox).toHaveAttribute('aria-invalid', 'true')
      expect(combobox).toHaveAccessibleDescription(zhCN.errors.authn.contact_required)
      await user.click(combobox)
      await user.click(await screen.findByRole('option', { name: 'Open to everyone' }))
      expect(screen.queryByRole('alert')).toBeNull()
      expect(combobox).not.toHaveAttribute('aria-invalid', 'true')

      const toggle = screen.getByRole('switch', { name: keyPattern(SSO_KEY) })
      await user.click(toggle)
      await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))
      await screen.findByRole('alert')
      expect(toggle).toHaveAttribute('aria-invalid', 'true')
      expect(toggle).toHaveAccessibleDescription(zhCN.errors.authn.contact_required)
      await user.click(toggle)
      expect(screen.queryByRole('alert')).toBeNull()
      expect(toggle).not.toHaveAttribute('aria-invalid', 'true')
    })

    it('writes the option label and the state text for the declared default, the restore dialog and the result', async () => {
      const user = userEvent.setup()
      setup([
        { ...selectItem, has_row: true, written: 'closed', value: 'closed' },
        { ...switchItem, has_row: true, written: 'true', value: 'true' },
      ])
      await screen.findByRole('combobox', { name: keyPattern(SIGNUP_KEY) })
      expect(
        screen.getByText(text(zhCN.settings.field.defaultValue, { value: 'Open to everyone' })),
      ).toBeInTheDocument()
      expect(
        screen.getByText(text(zhCN.settings.field.defaultValue, { value: zhCN.settings.switch.off })),
      ).toBeInTheDocument()

      await user.click(
        screen.getByRole('button', { name: text(zhCN.settings.restoreAria, { key: SIGNUP_KEY }) }),
      )
      const dialog = await screen.findByRole('dialog')
      expect(
        within(dialog).getByText(
          text(zhCN.settings.restoreMessage, { key: SIGNUP_KEY, default: 'Open to everyone' }),
        ),
      ).toBeInTheDocument()
      await user.click(within(dialog).getByRole('button', { name: zhCN.settings.restoreConfirm }))
      expect(
        await screen.findByText(
          text(zhCN.settings.restored, { key: SIGNUP_KEY, default: 'Open to everyone' }),
        ),
      ).toBeInTheDocument()
    })

    it('holds the text box and the select read-only and the switch aria-disabled while a batch save is in flight', async () => {
      const user = userEvent.setup()
      let release: (() => void) | undefined
      setup([selectItem, switchItem, item], {
        setSetting: () =>
          new Promise<void>((resolve) => {
            release = resolve
          }),
      })
      const combobox = await screen.findByRole('combobox', { name: keyPattern(SIGNUP_KEY) })
      const toggle = screen.getByRole('switch', { name: keyPattern(SSO_KEY) })
      const input = screen.getByRole('textbox', { name: keyPattern('mail.retry') })
      await user.clear(input)
      await user.type(input, '9')
      await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))
      await waitFor(() => expect(input).toHaveAttribute('readonly'))

      await user.click(combobox)
      expect(screen.queryByRole('listbox')).toBeNull()
      expect(toggle).toHaveAttribute('aria-disabled', 'true')
      await user.click(toggle)
      expect(toggle).not.toBeChecked()
      expect(screen.getByText(zhCN.settings.switch.off)).toBeInTheDocument()

      await act(async () => {
        release?.()
        await Promise.resolve()
      })
      await waitFor(() => expect(input).not.toHaveAttribute('readonly'))
      expect(toggle).not.toHaveAttribute('aria-disabled', 'true')
      await user.click(toggle)
      expect(toggle).toBeChecked()
    })

    it('has no axe violations with a select row, a switch row and a titled text row', async () => {
      setup([selectItem, switchItem, { ...item, title: 'Retry attempts' }])
      await screen.findByRole('combobox', { name: keyPattern(SIGNUP_KEY) })
      await expectNoAxeViolations()
    })
  })

  it('has no axe violations', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve([item]) }),
    )
    renderWithProviders(<SettingsPage />, { operations })
    await screen.findByDisplayValue('5')
    await expectNoAxeViolations()
  })
})

describe('SettingsPage organization layer', () => {
  const GLOBAL = ''

  const declared: readonly AdminSetting[] = [
    { ...item, key: 'mail.retry', default: '3', written: '', has_row: false, value: '3' },
    { ...item, key: 'mail.limit', default: '10', written: '', has_row: false, value: '10' },
  ]

  const roster = [
    tenantFixture({ name: 'acme', display_name: 'Acme' }),
    tenantFixture({ name: 'globex', display_name: 'Globex' }),
  ]

  // The server's fallback: a layer's value is its own row, then the global
  // row, then the declared default. Rows are keyed by layer, '' for global.
  function layered(
    seed: Record<string, Record<string, string>>,
    items: readonly AdminSetting[] = declared,
  ) {
    const rows = new Map<string, Map<string, string>>()
    const rowsOf = (layer: string): Map<string, string> => {
      const held = rows.get(layer) ?? new Map(Object.entries(seed[layer] ?? {}))
      rows.set(layer, held)
      return held
    }
    const reads: string[] = []
    const writes: string[] = []
    const backend: Pick<
      AdminBackend,
      'listTenants' | 'listSettings' | 'setSetting' | 'removeSetting'
    > = {
      listTenants: () => Promise.resolve(roster),
      listSettings: (namespace, tenant) => {
        reads.push(`${tenant ?? 'global'}:${namespace ?? '*'}`)
        return Promise.resolve(
          items
            .filter((setting) => namespace === undefined || setting.namespace === namespace)
            .map((setting) => {
              const own = rowsOf(tenant ?? GLOBAL).get(setting.key)
              return {
                ...setting,
                written: own ?? '',
                has_row: own !== undefined,
                value: own ?? rowsOf(GLOBAL).get(setting.key) ?? setting.default,
              }
            }),
        )
      },
      setSetting: (input) => {
        const key = `${input.namespace}.${input.key}`
        writes.push(`set:${input.tenant ?? 'global'}:${key}=${input.value}`)
        rowsOf(input.tenant ?? GLOBAL).set(key, input.value)
        return Promise.resolve()
      },
      removeSetting: (input) => {
        const key = `${input.namespace}.${input.key}`
        writes.push(`remove:${input.tenant ?? 'global'}:${key}`)
        rowsOf(input.tenant ?? GLOBAL).delete(key)
        return Promise.resolve()
      },
    }
    return { backend, rows: rowsOf, reads, writes }
  }

  type User = ReturnType<typeof userEvent.setup>

  function renderLayered(backend: Partial<AdminBackend>): void {
    renderWithProviders(<SettingsPage />, {
      operations: createAdminOperations(makeAdminBackend(backend)),
    })
  }

  const valueBox = (key: string): HTMLElement => screen.getByRole('textbox', { name: key })
  const layerSelect = (): HTMLElement =>
    screen.getByRole('combobox', { name: zhCN.settings.layer.label })
  const tenantSelect = (): HTMLElement =>
    screen.getByRole('combobox', { name: zhCN.common.tenant })
  const removeButton = (key: string): HTMLElement | null =>
    screen.queryByRole('button', { name: text(zhCN.settings.tenantLayer.removeAria, { key }) })
  const removedText = (key: string): string =>
    text(zhCN.settings.tenantLayer.removed, { key, tenant: 'acme' })

  function expectRow(key: string, value: string, state: 'default' | 'overridden'): void {
    expect(valueBox(key)).toHaveValue(value)
    const row = valueBox(key).closest('tr') as HTMLElement
    expect(within(row).getByText(zhCN.settings.state[state])).toBeInTheDocument()
  }

  async function choose(user: User, select: HTMLElement, option: string): Promise<void> {
    await user.click(select)
    await user.click(await screen.findByRole('option', { name: option }))
  }

  async function openTenantLayer(user: User, tenant?: string): Promise<void> {
    await screen.findByRole('combobox', { name: zhCN.settings.layer.label })
    await choose(user, layerSelect(), zhCN.settings.layer.tenant)
    if (tenant !== undefined) await choose(user, tenantSelect(), tenant)
  }

  async function removeOverride(user: User, key: string): Promise<void> {
    await user.click(removeButton(key) as HTMLElement)
    const dialog = await screen.findByRole('dialog')
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.settings.tenantLayer.removeConfirm }),
    )
  }

  it('sets the organization prompt inside an outlined card that the refresh still points at', async () => {
    const user = userEvent.setup()
    const store = layered({ [GLOBAL]: { 'mail.retry': '5' } })
    renderLayered(store.backend)
    await waitFor(() => expect(valueBox('mail.retry')).toHaveValue('5'))

    await openTenantLayer(user)
    const prompt = await screen.findByText(zhCN.settings.tenantLayer.needTenant.description)
    expect(
      screen
        .getByText(zhCN.settings.tenantLayer.needTenant.title)
        .closest('.MuiCard-root.MuiPaper-outlined'),
      'outlined card around the organization prompt',
    ).not.toBeNull()
    expect(
      screen.getByRole('button', { name: zhCN.common.refresh }).getAttribute('aria-describedby'),
    ).toBe(prompt.id)
  })

  it("reads the global layer first and the chosen organization's layer once one is chosen", async () => {
    const user = userEvent.setup()
    const store = layered({ [GLOBAL]: { 'mail.retry': '5' }, acme: { 'mail.retry': '7' } })
    renderLayered(store.backend)
    await waitFor(() => expect(valueBox('mail.retry')).toHaveValue('5'))
    expect(layerSelect()).toHaveTextContent(zhCN.settings.layer.global)
    expect(screen.queryByLabelText(zhCN.common.tenant)).toBeNull()

    await openTenantLayer(user)
    const prompt = await screen.findByText(zhCN.settings.tenantLayer.needTenant.description)
    expect(screen.getByText(zhCN.settings.tenantLayer.needTenant.title)).toBeInTheDocument()
    expect(screen.queryByRole('textbox', { name: 'mail.retry' })).toBeNull()
    expect(store.reads.every((read) => read.startsWith('global:'))).toBe(true)
    const refresh = screen.getByRole('button', { name: zhCN.common.refresh })
    expect(refresh).toHaveAttribute('aria-disabled', 'true')
    expect(refresh.getAttribute('aria-describedby')).toBe(prompt.id)

    await choose(user, tenantSelect(), 'Acme')
    await waitFor(() => expect(valueBox('mail.retry')).toHaveValue('7'))
    expect(tenantSelect()).toHaveFocus()
    expect(tenantSelect()).toHaveAccessibleDescription(zhCN.settings.tenantLayer.hint)
    expect(store.reads).toContain('acme:*')
    expect(refresh).not.toHaveAttribute('aria-disabled')

    await choose(user, layerSelect(), zhCN.settings.layer.global)
    await waitFor(() => expect(valueBox('mail.retry')).toHaveValue('5'))
    expect(screen.queryByLabelText(zhCN.common.tenant)).toBeNull()
    expect(screen.queryByText(zhCN.settings.tenantLayer.hint)).toBeNull()
  })

  it("re-reads the newly chosen organization's layer from its first page and drops the previous one's drafts", async () => {
    const user = userEvent.setup()
    const many = Array.from({ length: 12 }, (_, index) => ({
      ...defaultItem,
      key: `mail.key-${index}`,
    }))
    const store = layered({ acme: { 'mail.key-10': '7' }, globex: { 'mail.key-10': '9' } }, many)
    renderLayered(store.backend)
    await openTenantLayer(user, 'Acme')
    await screen.findByRole('textbox', { name: 'mail.key-0' })
    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    await waitFor(() => expect(valueBox('mail.key-10')).toHaveValue('7'))
    await user.clear(valueBox('mail.key-10'))
    await user.type(valueBox('mail.key-10'), '70')

    await choose(user, tenantSelect(), 'Globex')
    await waitFor(() => expect(valueBox('mail.key-0')).toHaveValue('3'))
    expect(screen.queryByRole('textbox', { name: 'mail.key-10' })).toBeNull()
    expect(store.reads).toContain('globex:*')
    expect(screen.getByText(zhCN.settings.saveBar.unchanged)).toBeInTheDocument()
  })

  it("writes the chosen organization's layer, shows the item overridden and leaves other layers alone", async () => {
    const user = userEvent.setup()
    const store = layered({ [GLOBAL]: { 'mail.retry': '5' } })
    renderLayered(store.backend)
    await openTenantLayer(user, 'Acme')
    await waitFor(() => expectRow('mail.retry', '5', 'default'))

    await user.clear(valueBox('mail.retry'))
    await user.type(valueBox('mail.retry'), '8')
    await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))
    expect(await screen.findByText(savedOne('mail.retry'))).toBeInTheDocument()
    expect(store.writes).toEqual(['set:acme:mail.retry=8'])
    await waitFor(() => expectRow('mail.retry', '8', 'overridden'))

    await choose(user, tenantSelect(), 'Globex')
    await waitFor(() => expectRow('mail.retry', '5', 'default'))
    await choose(user, layerSelect(), zhCN.settings.layer.global)
    await waitFor(() => expectRow('mail.retry', '5', 'overridden'))
    await choose(user, layerSelect(), zhCN.settings.layer.tenant)
    await choose(user, tenantSelect(), 'Acme')
    await waitFor(() => expectRow('mail.retry', '8', 'overridden'))
  })

  it('removes an organization override, falling back to the global value or else the declared default', async () => {
    const user = userEvent.setup()
    const store = layered({
      [GLOBAL]: { 'mail.retry': '5' },
      acme: { 'mail.retry': '7', 'mail.limit': '12' },
    })
    renderLayered(store.backend)
    await openTenantLayer(user, 'Acme')
    await waitFor(() => expectRow('mail.retry', '7', 'overridden'))
    expect(
      screen.queryByRole('button', { name: text(zhCN.settings.restoreAria, { key: 'mail.retry' }) }),
    ).toBeNull()
    expect(removeButton('mail.retry')).toHaveTextContent(zhCN.settings.tenantLayer.remove)

    await user.click(removeButton('mail.retry') as HTMLElement)
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(zhCN.settings.tenantLayer.removeTitle)).toBeInTheDocument()
    expect(
      within(dialog).getByText(
        text(zhCN.settings.tenantLayer.removeMessage, { key: 'mail.retry', tenant: 'acme' }),
      ),
    ).toBeInTheDocument()
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.settings.tenantLayer.removeConfirm }),
    )
    expect(await screen.findByText(removedText('mail.retry'))).toBeInTheDocument()
    await waitFor(() => expectRow('mail.retry', '5', 'default'))
    expect(removeButton('mail.retry')).toBeNull()

    await removeOverride(user, 'mail.limit')
    await waitFor(() => expectRow('mail.limit', '10', 'default'))
    expect(store.writes).toEqual(['remove:acme:mail.retry', 'remove:acme:mail.limit'])
    expect(store.rows(GLOBAL).get('mail.retry')).toBe('5')
  })

  it('reports the removal of an override already gone as done and changes no value', async () => {
    const user = userEvent.setup()
    const store = layered({ [GLOBAL]: { 'mail.retry': '5' }, acme: { 'mail.retry': '7' } })
    renderLayered(store.backend)
    await openTenantLayer(user, 'Acme')
    await waitFor(() => expectRow('mail.retry', '7', 'overridden'))

    // Another operator removes the override after this page read it.
    store.rows('acme').delete('mail.retry')
    await removeOverride(user, 'mail.retry')
    expect(await screen.findByText(removedText('mail.retry'))).toBeInTheDocument()
    expect(screen.queryByRole('alert')).toBeNull()
    await waitFor(() => expectRow('mail.retry', '5', 'default'))
    expect(store.rows(GLOBAL).get('mail.retry')).toBe('5')
    expect(store.rows('acme').size).toBe(0)
  })

  // The store's read, answering 403 for the layers `refused` picks.
  function refusing(
    store: ReturnType<typeof layered>,
    refused: (tenant: string | undefined) => boolean,
  ): Partial<AdminBackend> {
    return {
      ...store.backend,
      listSettings: (namespace, tenant) =>
        refused(tenant)
          ? Promise.reject({ status: 403, code: 'client.http.403' })
          : store.backend.listSettings(namespace, tenant),
    }
  }

  async function expectRefused(): Promise<void> {
    expect(await screen.findByText(zhCN.forbidden.title)).toBeInTheDocument()
    expect(screen.queryByRole('textbox', { name: 'mail.retry' })).toBeNull()
    expect(screen.queryByRole('button', { name: zhCN.settings.saveBar.save })).toBeNull()
    expect(screen.queryByRole('button', { name: zhCN.settings.retry })).toBeNull()
  }

  it('renders the permission placeholder when the organization layer is refused to a global-only caller', async () => {
    const user = userEvent.setup()
    const store = layered({ [GLOBAL]: { 'mail.retry': '5' } })
    renderLayered(refusing(store, (tenant) => tenant !== undefined))
    await waitFor(() => expect(valueBox('mail.retry')).toHaveValue('5'))

    await openTenantLayer(user, 'Acme')
    await expectRefused()
    await choose(user, layerSelect(), zhCN.settings.layer.global)
    await waitFor(() => expect(valueBox('mail.retry')).toHaveValue('5'))
  })

  it("renders the permission placeholder for another organization's layer to a caller who holds only one", async () => {
    const user = userEvent.setup()
    const store = layered({ acme: { 'mail.retry': '7' } })
    renderLayered(refusing(store, (tenant) => tenant === 'globex'))
    await openTenantLayer(user, 'Acme')
    await waitFor(() => expect(valueBox('mail.retry')).toHaveValue('7'))

    await choose(user, tenantSelect(), 'Globex')
    await expectRefused()
    expect(screen.queryByDisplayValue('7')).toBeNull()
  })

  it('explains an empty roster beside the organization selector', async () => {
    const user = userEvent.setup()
    renderLayered({ ...layered({}).backend, listTenants: () => Promise.resolve([]) })
    await openTenantLayer(user)
    expect(await screen.findByText(zhCN.common.tenantEmpty)).toBeInTheDocument()
    expect(screen.getByText(zhCN.settings.tenantLayer.needTenant.title)).toBeInTheDocument()
  })

  it('offers no layer choice and reads no roster when the roster feature is absent', async () => {
    const store = layered({ [GLOBAL]: { 'mail.retry': '5' } })
    let rosterReads = 0
    renderWithProviders(<SettingsPage />, {
      operations: createAdminOperations(
        makeAdminBackend({
          ...store.backend,
          listTenants: () => {
            rosterReads += 1
            return Promise.resolve(roster)
          },
        }),
      ),
      hasFeature: (name) => name !== 'tenant.admin',
    })
    await waitFor(() => expect(valueBox('mail.retry')).toHaveValue('5'))
    expect(screen.queryByRole('combobox', { name: zhCN.settings.layer.label })).toBeNull()
    expect(rosterReads).toBe(0)
  })

  it('disables the layer and organization selectors while a batch save is in flight', async () => {
    const user = userEvent.setup()
    let release: (() => void) | undefined
    const store = layered({ acme: { 'mail.retry': '7' } })
    renderLayered({
      ...store.backend,
      setSetting: () =>
        new Promise<void>((resolve) => {
          release = resolve
        }),
    })
    await openTenantLayer(user, 'Acme')
    await waitFor(() => expect(valueBox('mail.retry')).toHaveValue('7'))
    await user.clear(valueBox('mail.retry'))
    await user.type(valueBox('mail.retry'), '8')
    await user.click(screen.getByRole('button', { name: zhCN.settings.saveBar.save }))

    await waitFor(() => expect(layerSelect()).toHaveAttribute('aria-disabled', 'true'))
    expect(tenantSelect()).toHaveAttribute('aria-disabled', 'true')
    await act(async () => {
      release?.()
    })
  })

  it('has no axe violations in the organization layer', async () => {
    const user = userEvent.setup()
    renderLayered(layered({ acme: { 'mail.retry': '7' } }).backend)
    await openTenantLayer(user)
    await expectNoAxeViolations()
    await choose(user, tenantSelect(), 'Acme')
    await waitFor(() => expect(valueBox('mail.retry')).toHaveValue('7'))
    await expectNoAxeViolations()
  })
})
