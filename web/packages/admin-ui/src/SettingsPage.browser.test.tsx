import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import axe from 'axe-core'
import { useTheme } from '@mui/material/styles'
import { page, userEvent } from 'vitest/browser'
import { SettingsPage } from './SettingsPage.js'
import { renderWithProviders } from '../test-utils/render.js'
import { createAdminOperations, makeAdminBackend } from '../test-utils/operations.js'
import {
  expectNoHorizontalOverflow,
  expectPagerInside,
} from '../test-utils/browser-overflow.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import { settingKeyText } from '../test-utils/settings.js'
import { uiKitResources } from '@speed/ui-kit'
import { themePresets } from '@speed/theme-presets'
import type { AdminSetting } from './operations.js'
import enUS from './locales/en-US.json' with { type: 'json' }

const FLOOR_WIDTHS = [600, 900, 1200] as const

const FIRST_SETTING_KEY = 'mail.retry'

const SETTINGS: readonly AdminSetting[] = [
  {
    key: FIRST_SETTING_KEY,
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
  },
  {
    key: 'authn.session.absolute-lifetime',
    namespace: 'authn',
    type: 'duration',
    title: '',
    description: 'Absolute session lifetime',
    control: '',
    options: [],
    domain: '',
    sensitive: false,
    default: '24h',
    written: '',
    has_row: false,
    value: '24h',
  },
]

describe('SettingsPage horizontal overflow in Chromium', () => {
  for (const [language, width] of FLOOR_WIDTHS.flatMap((floor) =>
    (['en-US', 'zh-CN'] as const).map((tag) => [tag, floor] as const),
  )) {
    it(`keeps the settings table inside a ${width}px viewport in ${language}`, async () => {
      await page.viewport(width, 900)
      const operations = createAdminOperations(
        makeAdminBackend({
          listSettings: () => Promise.resolve(SETTINGS),
        }),
      )
      renderWithProviders(<SettingsPage />, { operations, language })

      await screen.findByText(settingKeyText('mail.retry'))
      await expectNoHorizontalOverflow()
    })
  }
})

// The settings schema's longest descriptions run past 300 characters.
const LONG_DESCRIPTION =
  'Whether the mail carrier retries a message it refused, measured against the delivery attempts already recorded for that message and against the retry window this deployment configures, so a message is not retried forever and a transient refusal is still retried.'

const LONG_DESCRIPTION_ITEM: AdminSetting = {
  key: 'mail.retry',
  namespace: 'mail',
  type: 'bool',
  title: '',
  description: LONG_DESCRIPTION,
  control: '',
  options: [],
  domain: '',
  sensitive: false,
  default: 'true',
  written: '',
  has_row: false,
  value: 'true',
}

function copyLabelOf(key: string): string {
  return (
    uiKitResources['en-US'] as unknown as {
      readonly dataTable: { readonly copyValue: string }
    }
  ).dataTable.copyValue.replace('{{value}}', key)
}

function copyLabelIn(language: 'en-US' | 'zh-CN', key: string): string {
  return (
    uiKitResources[language] as unknown as {
      readonly dataTable: { readonly copyValue: string }
    }
  ).dataTable.copyValue.replace('{{value}}', key)
}

const COPY_LABEL = copyLabelOf(LONG_DESCRIPTION_ITEM.key)

// A row is stacked when the table's container is narrower than its `md` tier.
function isStacked(row: HTMLElement): boolean {
  return getComputedStyle(row).display === 'grid'
}

function centreY(element: Element): number {
  const rect = element.getBoundingClientRect()
  return (rect.top + rect.bottom) / 2
}

describe('SettingsPage declaration layout in Chromium', () => {
  for (const width of FLOOR_WIDTHS) {
    it(`wraps the declaration across the cell in a ${width}px viewport`, async () => {
      await page.viewport(width, 900)
      const operations = createAdminOperations(
        makeAdminBackend({
          listSettings: () => Promise.resolve([LONG_DESCRIPTION_ITEM]),
        }),
      )
      renderWithProviders(<SettingsPage />, {
        operations,
        language: 'en-US',
      })

      const description = await screen.findByText(LONG_DESCRIPTION)
      const row = description.closest('tr')
      expect(row).not.toBeNull()
      await waitFor(() =>
        expect(
          description.getBoundingClientRect().width,
        ).toBeGreaterThan(0),
      )

      expect(description.getBoundingClientRect().width).toBeGreaterThan(200)

      expect(row?.getBoundingClientRect().height ?? Infinity).toBeLessThan(
        300,
      )

      const keyLine = screen.getByText(settingKeyText(LONG_DESCRIPTION_ITEM.key))
      const copy = screen.getByRole('button', { name: COPY_LABEL })
      expect(Math.abs(centreY(copy) - centreY(keyLine))).toBeLessThan(12)

      const input = screen.getByRole('textbox', {
        name: LONG_DESCRIPTION_ITEM.key,
      })
      const inputTop =
        input.getBoundingClientRect().top - keyLine.getBoundingClientRect().top
      if (isStacked(row as HTMLElement)) {
        expect(inputTop, 'the value box sits below the key').toBeGreaterThan(0)
      } else {
        expect(Math.abs(inputTop)).toBeLessThan(24)
      }
    })
  }
})

const LONG_KEY = 'authn.account.password-argon2-memory-kib'

function valued(
  key: string,
  type: string,
  value: string,
  description: string,
): AdminSetting {
  return {
    key,
    namespace: key.slice(0, key.indexOf('.')),
    type,
    title: '',
    description,
    control: '',
    options: [],
    domain: '',
    sensitive: false,
    default: value,
    written: '',
    has_row: false,
    value,
  }
}

const KEY_AND_VALUE_SETTINGS: readonly AdminSetting[] = [
  valued(LONG_KEY, 'uint32', '600000', 'Memory cost'),
  valued('authn.account.password-hash', 'string', 'argon2id', 'Hash'),
  valued('authn.account.password-pbkdf2', 'string', 'pbkdf2-sha256', 'Prf'),
  valued('authn.session.absolute-lifetime', 'time.Duration', '720h0m0s', 'Life'),
]

// The phone width stacks each row; the tier floors keep the table.
const PHONE_WIDTH = 390

describe('SettingsPage key and value cells in Chromium', () => {
  for (const width of [PHONE_WIDTH, ...FLOOR_WIDTHS]) {
    it(`wraps long keys inside the container and shows values whole in a ${width}px viewport`, async () => {
      await page.viewport(width, 900)
      const operations = createAdminOperations(
        makeAdminBackend({
          listSettings: () => Promise.resolve(KEY_AND_VALUE_SETTINGS),
        }),
      )
      renderWithProviders(<SettingsPage />, { operations, language: 'en-US' })

      await screen.findByRole('textbox', { name: LONG_KEY })
      await expectNoHorizontalOverflow()

      for (const [name, value] of [
        [LONG_KEY, '600000'],
        ['authn.account.password-hash', 'argon2id'],
        ['authn.account.password-pbkdf2', 'pbkdf2-sha256'],
        ['authn.session.absolute-lifetime', '720h0m0s'],
      ] as const) {
        const input = screen.getByRole<HTMLInputElement>('textbox', { name })
        expect(input.value).toBe(value)
        expect(
          input.scrollWidth,
          `${value} is cut off in its box`,
        ).toBeLessThanOrEqual(input.clientWidth)
      }

      const key = keyBox(LONG_KEY).querySelector<HTMLElement>('[data-setting-key-text]') as HTMLElement

      const rect = key.getBoundingClientRect()
      const lineHeight = parseFloat(getComputedStyle(key).lineHeight)
      if (!isStacked(key.closest('tr') as HTMLElement)) {
        expect(rect.height, 'the long key wraps onto several lines').toBeGreaterThan(
          lineHeight * 1.5,
        )
      }
      const lines = keyLines(key)
      expect(
        lines.nonLastRight,
        'the key text before the last line stays inside its box',
      ).toBeLessThanOrEqual(rect.right + 1)
      expect(lines.right).toBeLessThanOrEqual(rect.right + 33)
      const cell = key.closest('td') as HTMLElement
      expect(rect.right).toBeLessThanOrEqual(cell.getBoundingClientRect().right + 1)
      const copy = within(cell).getByRole('button', {
        name: copyLabelOf(LONG_KEY),
      })
      expect(
        copy.getBoundingClientRect().right,
        'the copy control stays inside the key cell',
      ).toBeLessThanOrEqual(cell.getBoundingClientRect().right + 1)
    })
  }
})

function keyBox(key: string): HTMLElement {
  const box = document.querySelector<HTMLElement>(`[data-setting-key="${key}"]`)
  expect(box, `no key cell for ${key}`).not.toBeNull()
  return box as HTMLElement
}

// A hyphenated segment must stay on one line box while it fits, however many
// text nodes it spans.
function hyphenatedRuns(box: HTMLElement): {
  count: number
  broken: readonly string[]
} {
  const broken: string[] = []
  const runs = Array.from(box.querySelectorAll<HTMLElement>('span')).filter(
    (span) =>
      getComputedStyle(span).display === 'inline-block' &&
      (span.textContent ?? '').includes('-'),
  )
  for (const run of runs) {
    const tops = new Set<number>()
    const walker = document.createTreeWalker(run, NodeFilter.SHOW_TEXT)
    for (let node = walker.nextNode(); node !== null; node = walker.nextNode()) {
      if ((node.parentElement?.closest('button, [role="status"]') ?? null) !== null) {
        continue
      }
      const range = document.createRange()
      range.selectNodeContents(node)
      for (const rect of range.getClientRects()) tops.add(Math.round(rect.top))
    }
    if (tops.size > 1) broken.push(run.textContent ?? '')
  }
  return { count: runs.length, broken }
}

// The character before each line break of a key's visible text.
function lineBreakCharacters(keyText: HTMLElement, key: string): readonly string[] {
  let text = ''
  const tops: number[] = []
  const walker = document.createTreeWalker(keyText, NodeFilter.SHOW_TEXT)
  for (let node = walker.nextNode(); node !== null; node = walker.nextNode()) {
    if ((node.parentElement?.closest('button, [role="status"]') ?? null) !== null) {
      continue
    }
    const content = node.textContent ?? ''
    for (let index = 0; index < content.length; index += 1) {
      const range = document.createRange()
      range.setStart(node, index)
      range.setEnd(node, index + 1)
      text += content[index]
      tops.push(Math.round(range.getBoundingClientRect().top))
    }
  }
  expect(text).toBe(key)
  const breaks: string[] = []
  for (let index = 1; index < tops.length; index += 1) {
    if (tops[index] !== tops[index - 1]) {
      breaks.push(text[index - 1] ?? '')
    }
  }
  return breaks
}

// Each wraps in this shell at both widths: a plain last segment, and a
// hyphenated last segment wider than a line.
const WRAPPING_KEYS = [
  'notify.webhook.delivery.retry.backoff.ceiling.per.destination.seconds',
  'authn.account.password-argon2-memory-kib-per-tenant-ceiling',
] as const

describe('SettingsPage key line breaks in Chromium', () => {
  for (const width of [PHONE_WIDTH, ...FLOOR_WIDTHS]) {
    it(`breaks the key after its dots, not at a hyphen, in a ${width}px viewport`, async () => {
      await page.viewport(width, 900)
      const operations = createAdminOperations(
        makeAdminBackend({
          listSettings: () => Promise.resolve(KEY_AND_VALUE_SETTINGS),
        }),
      )
      renderWithProviders(<SettingsPage />, { operations, language: 'en-US' })
      await screen.findByRole('textbox', { name: LONG_KEY })

      const runs = hyphenatedRuns(keyBox(LONG_KEY))
      expect(runs.count, 'no hyphenated segment renders as an inline block').toBeGreaterThan(0)
      expect(runs.broken).toEqual([])
      expect(keyBox(LONG_KEY).textContent).toContain(LONG_KEY)
    })
  }

  it('breaks the long hyphenated key only after a dot or a hyphen in a 390px viewport', async () => {
    await page.viewport(PHONE_WIDTH, 844)
    const key = WRAPPING_KEYS[1]
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([valued(key, 'string', 'open', 'Ceiling')]),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations, language: 'en-US' })
    await screen.findByRole('textbox', { name: key })
    const keyText = keyBox(key).querySelector<HTMLElement>(
      '[data-setting-key-text]',
    ) as HTMLElement
    const breaks = lineBreakCharacters(keyText, key)
    expect(breaks.length, 'the long key wraps in this viewport').toBeGreaterThan(0)
    for (const before of breaks) {
      expect(['.', '-']).toContain(before)
    }
  })
})

const COPY_PLACEMENT_KEYS = [LONG_KEY, ...WRAPPING_KEYS] as const

const COPY_PLACEMENT_PRESETS = themePresets.filter((preset) =>
  ['classic', 'glass', 'ascii'].includes(preset.id),
)

function SpacingProbe() {
  const theme = useTheme()
  return <div data-testid="spacing-probe" data-gap={theme.spacing(0.5)} />
}

// The key text's line count, its last line box (the last client rect of the
// last text node) and its rightmost edge, leaving out the copy control.
function keyLines(keyText: HTMLElement): {
  lines: number
  last: DOMRect
  right: number
  nonLastRight: number
} {
  const walker = document.createTreeWalker(keyText, NodeFilter.SHOW_TEXT, {
    acceptNode: (node) =>
      (node.parentElement?.closest('button, [role="status"]') ?? null) === null &&
      (node.textContent ?? '') !== ''
        ? NodeFilter.FILTER_ACCEPT
        : NodeFilter.FILTER_REJECT,
  })
  const rightByLine = new Map<number, number>()
  let last: DOMRect | undefined
  for (let node = walker.nextNode(); node !== null; node = walker.nextNode()) {
    const range = document.createRange()
    range.selectNodeContents(node)
    const rects = Array.from(range.getClientRects())
    for (const rect of rects) {
      const top = Math.round(rect.top)
      rightByLine.set(top, Math.max(rightByLine.get(top) ?? -Infinity, rect.right))
    }
    last = rects.at(-1) ?? last
  }
  expect(last, 'the key text has no line box').toBeDefined()
  const lastTop = Math.max(...rightByLine.keys())
  let nonLastRight = -Infinity
  for (const [top, right] of rightByLine) {
    if (top !== lastTop) nonLastRight = Math.max(nonLastRight, right)
  }
  return {
    lines: rightByLine.size,
    last: last as DOMRect,
    right: Math.max(...rightByLine.values()),
    nonLastRight,
  }
}

describe('SettingsPage copy control placement in Chromium', () => {
  for (const preset of COPY_PLACEMENT_PRESETS) {
    for (const width of [PHONE_WIDTH, 1512]) {
      it(`keeps the copy control on the last line of a wrapped key under the ${preset.id} preset in a ${width}px viewport`, async () => {
        await page.viewport(width, 900)
        const operations = createAdminOperations(
          makeAdminBackend({
            listSettings: () =>
              Promise.resolve(
                COPY_PLACEMENT_KEYS.map((key) => ({
                  ...valued(key, 'int', '3', 'Count'),
                  ...(key === WRAPPING_KEYS[1]
                    ? { title: 'Password hashing work ceiling' }
                    : {}),
                })),
              ),
          }),
        )
        renderWithProviders(
          <>
            <SpacingProbe />
            <SettingsPage />
          </>,
          {
            operations,
            language: 'en-US',
            presets: themePresets,
            defaultPreset: preset.id,
          },
        )
        await screen.findByRole('textbox', { name: LONG_KEY })
        await document.fonts.ready
        const gap = parseFloat(
          screen.getByTestId('spacing-probe').dataset.gap ?? '',
        )
        expect(gap).toBeGreaterThan(0)

        for (const key of COPY_PLACEMENT_KEYS) {
          const keyText = keyBox(key).querySelector<HTMLElement>(
            '[data-setting-key-text]',
          ) as HTMLElement
          const { lines, last } = keyLines(keyText)
          if ((WRAPPING_KEYS as readonly string[]).includes(key)) {
            expect(lines, `${key} does not wrap in this shell`).toBeGreaterThan(1)
          }
          const copy = within(keyText.closest('td') as HTMLElement)
            .getByRole('button', { name: copyLabelOf(key) })
            .getBoundingClientRect()
          const offset = copy.left - last.right
          expect(
            offset,
            `${key}: the copy control's left edge against the last line's right edge`,
          ).toBeGreaterThanOrEqual(-1)
          expect(
            offset,
            `${key}: the copy control's left edge against the last line's right edge`,
          ).toBeLessThanOrEqual(gap + 1)
          expect(
            copy.top < last.bottom && copy.bottom > last.top,
            `${key}: the copy control leaves the last line (${copy.top}-${copy.bottom} against ${last.top}-${last.bottom})`,
          ).toBe(true)
        }
      })
    }
  }
})

const COLUMN_HEADERS = [
  enUS.settings.column.key,
  enUS.settings.column.value,
  enUS.settings.column.state,
  enUS.settings.column.actions,
] as const

function bodyCells(row: HTMLElement): HTMLElement[] {
  return Array.from(row.querySelectorAll<HTMLElement>(':scope > td'))
}

describe('SettingsPage stacked row labels in Chromium', () => {
  it('labels every stacked cell for sight only and keeps the column headers in the accessibility tree in a 390px viewport', async () => {
    await page.viewport(PHONE_WIDTH, 844)
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([overridden('mail.retry')]),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations, language: 'en-US' })
    const input = await screen.findByRole('textbox', { name: 'mail.retry' })
    const row = input.closest('tr') as HTMLElement
    expect(isStacked(row), 'the row is not stacked').toBe(true)

    expect(
      screen.getAllByRole('columnheader').map((header) => header.textContent),
    ).toEqual([...COLUMN_HEADERS])
    const head = row.closest('table')?.querySelector('thead') as HTMLElement
    const headBox = head.getBoundingClientRect()
    expect(
      headBox.width <= 1 && headBox.height <= 1,
      `the header row is painted (${headBox.width}x${headBox.height})`,
    ).toBe(true)

    const cells = bodyCells(row)
    expect(cells).toHaveLength(COLUMN_HEADERS.length)
    cells.forEach((cell, index) => {
      const header = COLUMN_HEADERS[index]
      const labelled = cell.querySelector<HTMLElement>('[data-label]')
      expect(labelled, `the ${header} cell carries no label`).not.toBeNull()
      expect(labelled?.dataset.label).toBe(header)
      const label = getComputedStyle(labelled as HTMLElement, '::before')
      expect(label.display, `the ${header} label is not shown`).toBe('block')
      expect(
        label.content,
        `the ${header} label is not hidden from assistive technology`,
      ).toBe(`"${header}" / ""`)
    })

    await expectNoAxeViolations()
  })

  it('shows the header row and no cell labels in a 1512px viewport', async () => {
    await page.viewport(1512, 982)
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([overridden('mail.retry')]),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations, language: 'en-US' })
    const input = await screen.findByRole('textbox', { name: 'mail.retry' })
    const row = input.closest('tr') as HTMLElement
    expect(isStacked(row), 'the row is stacked').toBe(false)

    const head = row.closest('table')?.querySelector('thead') as HTMLElement
    expect(head.getBoundingClientRect().height).toBeGreaterThan(1)
    for (const labelled of row.querySelectorAll<HTMLElement>('[data-label]')) {
      expect(getComputedStyle(labelled, '::before').content).toBe('none')
    }
  })
})

describe('SettingsPage value column stays put after a save in Chromium', () => {
  for (const width of [PHONE_WIDTH, 900, 1512]) {
    it(`keeps the value column's left edge when the restore control appears in a ${width}px viewport`, async () => {
      await page.viewport(width, 900)
      let saved = false
      const operations = createAdminOperations(
        makeAdminBackend({
          listSettings: () =>
            Promise.resolve([
              {
                ...valued('mail.retry', 'int', '3', 'Retry count'),
                ...(saved ? { has_row: true, written: '9', value: '9' } : {}),
              },
            ]),
          setSetting: () => {
            saved = true
            return Promise.resolve()
          },
        }),
      )
      renderWithProviders(<SettingsPage />, { operations, language: 'en-US' })

      const input = await screen.findByRole('textbox', { name: 'mail.retry' })
      await document.fonts.ready
      const before = input.getBoundingClientRect().left
      await userEvent.clear(input)
      await userEvent.type(input, '9')
      await userEvent.click(
        screen.getByRole('button', { name: enUS.settings.saveBar.save }),
      )
      await screen.findByRole('button', { name: removeLabel('mail.retry') })
      const after = screen
        .getByRole('textbox', { name: 'mail.retry' })
        .getBoundingClientRect().left
      expect(Math.abs(after - before)).toBeLessThanOrEqual(1)
    })
  }
})

const REMOVE_KEY = 'mail.retry'
const REMOVE_LABEL = enUS.settings.restoreAria.replace('{{key}}', REMOVE_KEY)

function ContainerSurfaceProbe() {
  const theme = useTheme()
  const role = theme.surface.container
  return (
    <div
      data-testid="container-surface-probe"
      style={{
        backgroundColor: role.fill,
        borderColor: role.borderColor,
        borderStyle: 'solid',
        borderWidth: role.borderWidth,
        borderRadius: theme.shape.borderRadius,
      }}
    />
  )
}

// Both blocks render through SectionCard as a section painted with the container
// role; the register is flush, so its table reaches the rim.
describe('SettingsPage content surfaces in Chromium', () => {
  it('renders both blocks on the container surface, the register flush', async () => {
    await page.viewport(1200, 900)
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve(SETTINGS) }),
    )
    renderWithProviders(
      <>
        <ContainerSurfaceProbe />
        <SettingsPage />
      </>,
      { operations, language: 'en-US' },
    )

    const key = await screen.findByText(settingKeyText(FIRST_SETTING_KEY))
    const table = key.closest('table')
    expect(table).not.toBeNull()
    const register = table?.closest('section')
    expect(register, 'the settings register is a SectionCard section').not.toBeNull()

    const navigation = screen.getByRole('navigation', {
      name: enUS.settings.nav.label,
    })
    const navigationSection = navigation.querySelector('section')
    expect(
      navigationSection,
      'the namespace navigation is a SectionCard section',
    ).not.toBeNull()

    const expected = getComputedStyle(
      screen.getByTestId('container-surface-probe'),
    )
    for (const block of [navigationSection, register] as Element[]) {
      const paint = getComputedStyle(block)
      expect(paint.backgroundColor).toBe(expected.backgroundColor)
      expect(paint.borderTopWidth).toBe(expected.borderTopWidth)
      expect(paint.borderTopStyle).toBe(expected.borderTopStyle)
      expect(paint.borderTopColor).toBe(expected.borderTopColor)
      expect(paint.borderTopLeftRadius).toBe(expected.borderTopLeftRadius)
    }

    const tableRect = table!.getBoundingClientRect()
    const registerRect = register!.getBoundingClientRect()
    expect(Math.abs(tableRect.left - registerRect.left)).toBeLessThanOrEqual(1.5)
    expect(Math.abs(tableRect.right - registerRect.right)).toBeLessThanOrEqual(1.5)
    expect(Math.abs(tableRect.top - registerRect.top)).toBeLessThanOrEqual(1.5)
  })
})

function overridden(key: string): AdminSetting {
  const namespace = key.slice(0, key.indexOf('.'))
  return {
    key,
    namespace,
    type: 'int',
    title: '',
    description: `Description of ${key}`,
    control: '',
    options: [],
    domain: '',
    sensitive: false,
    default: '3',
    written: '5',
    has_row: true,
    value: '5',
  }
}

function removeLabel(key: string): string {
  return enUS.settings.restoreAria.replace('{{key}}', key)
}

function deferred<T>(): {
  readonly promise: Promise<T>
  readonly resolve: (value: T) => void
} {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((settle) => {
    resolve = settle
  })
  return { promise, resolve }
}

function nextFrame(): Promise<void> {
  return new Promise((resolve) => {
    requestAnimationFrame(() => resolve())
  })
}

function describeActiveElement(): string {
  const active = document.activeElement
  if (active === null) {
    return 'null'
  }
  const parts = [active.tagName.toLowerCase()]
  const role = active.getAttribute('role')
  const label = active.getAttribute('aria-label')
  const text = (active.textContent ?? '').replace(/\s+/g, ' ').trim().slice(0, 80)
  if (role !== null) {
    parts.push(`role="${role}"`)
  }
  if (label !== null) {
    parts.push(`aria-label="${label}"`)
  }
  if (text !== '') {
    parts.push(`text="${text}"`)
  }
  return parts.join(' ')
}

async function confirmRemove(key: string): Promise<HTMLElement> {
  const remove = await screen.findByRole('button', { name: removeLabel(key) })
  await userEvent.click(remove)
  const dialog = await screen.findByRole('dialog')
  await userEvent.click(
    within(dialog).getByRole('button', { name: enUS.settings.restoreConfirm }),
  )
  return remove
}

describe('SettingsPage write focus in Chromium', () => {
  it('keeps focus on the save action while the batch is in flight and after it settles', async () => {
    await page.viewport(1200, 900)
    const written = deferred<void>()
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () => Promise.resolve([overridden('mail.retry')]),
        setSetting: () => written.promise,
      }),
    )
    renderWithProviders(<SettingsPage />, { operations, language: 'en-US' })
    const input = await screen.findByDisplayValue('5')
    await userEvent.clear(input)
    await userEvent.type(input, '9')
    const save = screen.getByRole('button', {
      name: enUS.settings.saveBar.save,
    })
    await userEvent.click(save)
    await waitFor(() =>
      expect(within(save).getByRole('progressbar')).toBeInTheDocument(),
    )
    await nextFrame()

    expect(
      save,
      `focus while the batch is in flight; document.activeElement is ${describeActiveElement()}`,
    ).toHaveFocus()

    written.resolve()
    await waitFor(() =>
      expect(within(save).queryByRole('progressbar')).not.toBeInTheDocument(),
    )

    await waitFor(() => {
      expect(
        save,
        `focus after the batch settled; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
    expect(save).toHaveAttribute('aria-disabled', 'true')
    expect(save).toHaveAccessibleDescription(enUS.settings.saveBar.unchanged)
  })

  it('moves focus to the next removable row when a removal takes its row away', async () => {
    await page.viewport(1200, 900)
    const written = deferred<void>()
    let removedKey = ''
    const rows = [
      overridden('mail.a'),
      overridden('mail.b'),
      overridden('mail.c'),
    ]
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () =>
          Promise.resolve(
            rows.map((row) =>
              row.key === removedKey
                ? { ...row, written: '', has_row: false, value: row.default }
                : row,
            ),
          ),
        removeSetting: (input) =>
          written.promise.then(() => {
            removedKey = `${input.namespace}.${input.key}`
          }),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations, language: 'en-US' })

    const removeB = await confirmRemove('mail.b')
    await waitFor(() => {
      expect(
        removeB,
        `focus after the confirmation closed; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
    expect(removeB).toHaveAttribute('aria-busy', 'true')
    expect(removeB).toHaveAttribute('aria-disabled', 'true')
    // While the dialog stands the page behind it is hidden from role queries.
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    written.resolve()
    await waitFor(() =>
      expect(
        screen.queryByRole('button', { name: removeLabel('mail.b') }),
      ).toBeNull(),
    )
    const removeC = screen.getByRole('button', { name: removeLabel('mail.c') })
    await waitFor(() => {
      expect(
        removeC,
        `focus after the row was removed; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
  })

  it('moves focus to the previous removable row when the last row is removed', async () => {
    await page.viewport(1200, 900)
    const written = deferred<void>()
    let removedKey = ''
    const rows = [overridden('mail.a'), overridden('mail.b')]
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () =>
          Promise.resolve(
            rows.map((row) =>
              row.key === removedKey
                ? { ...row, written: '', has_row: false, value: row.default }
                : row,
            ),
          ),
        removeSetting: (input) =>
          written.promise.then(() => {
            removedKey = `${input.namespace}.${input.key}`
          }),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations, language: 'en-US' })

    const removeB = await confirmRemove('mail.b')
    await waitFor(() => {
      expect(
        removeB,
        `focus after the confirmation closed; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
    expect(removeB).toHaveAttribute('aria-busy', 'true')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    written.resolve()
    await waitFor(() =>
      expect(
        screen.queryByRole('button', { name: removeLabel('mail.b') }),
      ).toBeNull(),
    )
    const removeA = screen.getByRole('button', { name: removeLabel('mail.a') })
    await waitFor(() => {
      expect(
        removeA,
        `focus after the last row was removed; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
  })

  it('moves focus to the table container when the only row is removed', async () => {
    await page.viewport(1200, 900)
    const written = deferred<void>()
    let removedKey = ''
    const rows = [overridden('mail.retry')]
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () =>
          Promise.resolve(
            rows.map((row) =>
              row.key === removedKey
                ? { ...row, written: '', has_row: false, value: row.default }
                : row,
            ),
          ),
        removeSetting: (input) =>
          written.promise.then(() => {
            removedKey = `${input.namespace}.${input.key}`
          }),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations, language: 'en-US' })

    const remove = await confirmRemove('mail.retry')
    await waitFor(() => {
      expect(
        remove,
        `focus after the confirmation closed; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
    expect(remove).toHaveAttribute('aria-busy', 'true')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    written.resolve()
    await waitFor(() =>
      expect(
        screen.queryByRole('button', { name: removeLabel('mail.retry') }),
      ).toBeNull(),
    )

    await waitFor(() => {
      const active = document.activeElement as HTMLElement | null
      expect(
        active,
        `focus after the only row was removed; document.activeElement is ${describeActiveElement()}`,
      ).not.toBe(document.body)
      expect(active).toHaveAttribute('role', 'group')
      expect(active).toHaveAccessibleName(enUS.settings.tableLabel)
      expect(active?.querySelector('table')).not.toBeNull()
    })
  })

  it('keeps focus where the operator moved it while a removal is in flight', async () => {
    await page.viewport(1200, 900)
    const written = deferred<void>()
    let removedKey = ''
    const rows = [
      overridden('mail.a'),
      overridden('mail.b'),
      overridden('mail.c'),
    ]
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () =>
          Promise.resolve(
            rows.map((row) =>
              row.key === removedKey
                ? { ...row, written: '', has_row: false, value: row.default }
                : row,
            ),
          ),
        removeSetting: (input) =>
          written.promise.then(() => {
            removedKey = `${input.namespace}.${input.key}`
          }),
      }),
    )
    renderWithProviders(<SettingsPage />, { operations, language: 'en-US' })

    const removeB = await confirmRemove('mail.b')
    await waitFor(() => {
      expect(
        removeB,
        `focus after the confirmation closed; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    const elsewhere = screen.getByRole('textbox', { name: 'mail.a' })
    elsewhere.focus()
    await nextFrame()
    expect(elsewhere).toHaveFocus()

    written.resolve()
    await waitFor(() =>
      expect(
        screen.queryByRole('button', { name: removeLabel('mail.b') }),
      ).toBeNull(),
    )
    await nextFrame()

    expect(
      elsewhere,
      `focus after the row was removed; document.activeElement is ${describeActiveElement()}`,
    ).toHaveFocus()
  })
})

describe('SettingsPage row Remove Label in Name in Chromium', () => {
  it('keeps the visible Remove text inside the accessible name', async () => {
    await page.viewport(1200, 900)
    const operations = createAdminOperations(
      makeAdminBackend({ listSettings: () => Promise.resolve(SETTINGS) }),
    )
    renderWithProviders(<SettingsPage />, { operations, language: 'en-US' })

    const remove = await screen.findByRole('button', { name: REMOVE_LABEL })
    const result = await axe.run(remove, {
      runOnly: { type: 'rule', values: ['label-content-name-mismatch'] },
    })
    expect(result.incomplete).toEqual([])
    expect(result.violations).toEqual([])
  })
})

describe('SettingsPage save bar result in Chromium', () => {
  for (const [width, height] of [
    [390, 844],
    [1512, 982],
  ] as const) {
    it(`shows the saved settings inside the ${width}px viewport, the region above the save action when narrow`, async () => {
      await page.viewport(width, height)
      const operations = createAdminOperations(
        makeAdminBackend({
          listSettings: () => Promise.resolve([overridden('mail.retry')]),
          setSetting: () => Promise.resolve(),
        }),
      )
      renderWithProviders(<SettingsPage />, { operations, language: 'en-US' })
      const input = await screen.findByDisplayValue('5')
      await userEvent.clear(input)
      await userEvent.type(input, '9')
      const save = screen.getByRole('button', {
        name: enUS.settings.saveBar.save,
      })
      await userEvent.click(save)

      const message = await screen.findByText('Saved mail.retry')
      const box = message.getBoundingClientRect()
      expect(box.top).toBeGreaterThanOrEqual(0)
      expect(box.bottom).toBeLessThanOrEqual(window.innerHeight)
      expect(box.right).toBeLessThanOrEqual(window.innerWidth)
      if (width < 600) {
        expect(box.bottom).toBeLessThanOrEqual(
          save.getBoundingClientRect().top,
        )
      }
      await expectNoHorizontalOverflow()
    })
  }
})

function BarGapProbe() {
  const theme = useTheme()
  return (
    <div
      data-testid="bar-gap-probe"
      style={{ height: theme.spacing(2), position: 'absolute', visibility: 'hidden' }}
    />
  )
}

function stickyAncestor(element: Element): HTMLElement {
  let node: Element | null = element
  while (node !== null && getComputedStyle(node).position !== 'sticky') {
    node = node.parentElement
  }
  expect(node, 'the save action sits in no sticky bar').not.toBeNull()
  return node as HTMLElement
}

describe('SettingsPage save bar surface in Chromium', () => {
  it('rounds the save bar, keeps it apart from the register and keeps it stuck to the viewport bottom at 390x844', async () => {
    await page.viewport(PHONE_WIDTH, 844)
    const operations = createAdminOperations(
      makeAdminBackend({
        listSettings: () =>
          Promise.resolve(
            Array.from({ length: 10 }, (_, i) => overridden(`mail.retry-${i}`)),
          ),
      }),
    )
    renderWithProviders(
      <>
        <BarGapProbe />
        <SettingsPage />
      </>,
      { operations, language: 'en-US' },
    )
    const key = await screen.findByText(settingKeyText('mail.retry-9'))
    const register = key.closest('table')!.closest('section')!
    const bar = stickyAncestor(
      screen.getByRole('button', { name: enUS.settings.saveBar.save }),
    )
    expect(
      document.documentElement.scrollHeight,
      'the page must scroll for the bar to stick',
    ).toBeGreaterThan(window.innerHeight)

    window.scrollTo({ top: 0, behavior: 'instant' })
    await nextFrame()
    expect(
      Math.abs(bar.getBoundingClientRect().bottom - window.innerHeight),
    ).toBeLessThanOrEqual(1)

    window.scrollTo({ top: document.documentElement.scrollHeight, behavior: 'instant' })
    await nextFrame()
    const step = parseFloat(
      getComputedStyle(screen.getByTestId('bar-gap-probe')).height,
    )
    expect(step).toBeGreaterThan(0)
    expect(
      bar.getBoundingClientRect().top - register.getBoundingClientRect().bottom,
      'the save bar touches the register above it',
    ).toBeGreaterThanOrEqual(step - 0.5)
    expect(getComputedStyle(bar).borderTopLeftRadius).not.toBe('0px')
  })
})

const TITLED_SETTINGS: readonly AdminSetting[] = [
  {
    ...LONG_DESCRIPTION_ITEM,
    key: 'authn.account.password-signup',
    namespace: 'authn.account',
    type: 'text',
    title: 'Allow people to register with a password and a verified email address',
    description: 'Who may register.',
    default: 'open',
    value: 'open',
  },
  ...SETTINGS,
]

describe('SettingsPage titled key cells in Chromium', () => {
  for (const [language, width] of [PHONE_WIDTH, ...FLOOR_WIDTHS].flatMap(
    (viewport) =>
      (['en-US', 'zh-CN'] as const).map((tag) => [tag, viewport] as const),
  )) {
    it(`keeps a titled row inside a ${width}px viewport in ${language}`, async () => {
      await page.viewport(width, 900)
      const operations = createAdminOperations(
        makeAdminBackend({
          listSettings: () => Promise.resolve(TITLED_SETTINGS),
        }),
      )
      renderWithProviders(<SettingsPage />, { operations, language })

      const key = await screen.findByText(
        settingKeyText('authn.account.password-signup'),
      )
      await expectNoHorizontalOverflow()

      const box = key.closest('[data-setting-key]') as HTMLElement
      const title = box.firstElementChild as HTMLElement
      expect(title.textContent).toBe(TITLED_SETTINGS[0]?.title)
      expect(
        title.scrollWidth,
        'the title is cut off',
      ).toBeLessThanOrEqual(title.clientWidth)
      expect(getComputedStyle(title).textOverflow).not.toBe('ellipsis')
      const cell = key.closest('td') as HTMLElement
      const copy = within(cell).getByRole('button', {
        name: copyLabelIn(language, 'authn.account.password-signup'),
      })
      expect(copy.getBoundingClientRect().right).toBeLessThanOrEqual(
        cell.getBoundingClientRect().right + 1,
      )
    })
  }
})

const SIGNUP_LABELS = {
  'en-US': { closed: 'Closed to everyone, including invited people', open: 'Open to everyone' },
  'zh-CN': { closed: '关闭', open: '开放' },
} as const

function controlSettings(language: 'en-US' | 'zh-CN'): readonly AdminSetting[] {
  return [
    {
      ...valued('authn.account.password-algorithm', 'string', 'pbkdf2-sha256', 'Hash'),
      namespace: 'authn.account',
      title: 'Password hashing algorithm',
      control: 'select',
      options: [
        { value: 'argon2id', label: 'argon2id' },
        { value: 'pbkdf2-sha256', label: 'pbkdf2-sha256' },
      ],
    },
    {
      ...valued('authn.account.password-signup', 'string', 'open', 'Who may register.'),
      namespace: 'authn.account',
      title: 'Password sign-up',
      control: 'select',
      options: [
        { value: 'closed', label: SIGNUP_LABELS[language].closed },
        { value: 'open', label: SIGNUP_LABELS[language].open },
      ],
    },
    {
      ...valued('tenant.admission.require-sso', 'bool', 'false', 'Require SSO.'),
      namespace: 'tenant.admission',
      title: 'Require single sign-on',
      control: 'switch',
    },
    ...SETTINGS,
  ]
}

describe('SettingsPage value controls in Chromium', () => {
  for (const [language, width] of [PHONE_WIDTH, ...FLOOR_WIDTHS].flatMap(
    (viewport) =>
      (['en-US', 'zh-CN'] as const).map((tag) => [tag, viewport] as const),
  )) {
    it(`keeps select and switch rows inside a ${width}px viewport in ${language}`, async () => {
      await page.viewport(width, 900)
      const operations = createAdminOperations(
        makeAdminBackend({
          listSettings: () => Promise.resolve(controlSettings(language)),
        }),
      )
      renderWithProviders(<SettingsPage />, { operations, language })

      const algorithm = await screen.findByRole('combobox', {
        name: /authn\.account\.password-algorithm/,
      })
      await expectNoHorizontalOverflow()
      expect(algorithm.textContent).toBe('pbkdf2-sha256')
      expect(
        algorithm.scrollWidth,
        'the selected option is cut off',
      ).toBeLessThanOrEqual(algorithm.clientWidth)

      const signup = screen.getByRole('combobox', {
        name: /authn\.account\.password-signup/,
      })
      expect(signup.textContent).toBe(SIGNUP_LABELS[language].open)
      if (language === 'zh-CN') {
        expect(
          signup.scrollWidth,
          'the selected Chinese option label is cut off',
        ).toBeLessThanOrEqual(signup.clientWidth)
      }
      const cell = signup.closest('td') as HTMLElement
      const cellStyle = getComputedStyle(cell)
      const inner =
        cell.getBoundingClientRect().width -
        parseFloat(cellStyle.paddingLeft) -
        parseFloat(cellStyle.paddingRight)
      const field = signup.closest('.MuiInputBase-root') as HTMLElement
      if (isStacked(cell.closest('tr') as HTMLElement)) {
        expect(
          Math.abs(field.getBoundingClientRect().width - inner),
          'the select fills the value cell when stacked',
        ).toBeLessThanOrEqual(1)
      }

      const toggle = screen.getByRole('switch', {
        name: /tenant\.admission\.require-sso/,
      })
      const toggleCell = toggle.closest('td') as HTMLElement
      const switchBox = toggle.closest('.MuiSwitch-root') as HTMLElement
      expect(
        switchBox.getBoundingClientRect().right,
        'the switch stays inside its cell',
      ).toBeLessThanOrEqual(toggleCell.getBoundingClientRect().right + 1)
      const toggleCellStyle = getComputedStyle(toggleCell)
      const cellContentLeft =
        toggleCell.getBoundingClientRect().left +
        parseFloat(toggleCellStyle.paddingLeft)
      const track = switchBox.querySelector('.MuiSwitch-track') as HTMLElement
      expect(
        Math.abs(track.getBoundingClientRect().left - cellContentLeft),
        'the switch track lines up with the value cell content',
      ).toBeLessThanOrEqual(4)
    })
  }

  for (const width of [PHONE_WIDTH, 900, 1512]) {
    it(`keeps the value column's left edge when the restore control appears after a select change in a ${width}px viewport`, async () => {
      await page.viewport(width, 900)
      let saved = false
      const operations = createAdminOperations(
        makeAdminBackend({
          listSettings: () =>
            Promise.resolve(
              controlSettings('en-US').map((setting) =>
                saved && setting.key === 'authn.account.password-signup'
                  ? { ...setting, has_row: true, written: 'closed', value: 'closed' }
                  : setting,
              ),
            ),
          setSetting: () => {
            saved = true
            return Promise.resolve()
          },
        }),
      )
      renderWithProviders(<SettingsPage />, { operations, language: 'en-US' })

      const name = /authn\.account\.password-signup/
      const combobox = await screen.findByRole('combobox', { name })
      await document.fonts.ready
      const before = combobox.getBoundingClientRect().left
      await userEvent.click(combobox)
      await userEvent.click(
        await screen.findByRole('option', {
          name: 'Closed to everyone, including invited people',
        }),
      )
      await userEvent.click(
        screen.getByRole('button', { name: enUS.settings.saveBar.save }),
      )
      await screen.findByRole('button', {
        name: removeLabel('authn.account.password-signup'),
      })
      const after = screen
        .getByRole('combobox', { name })
        .getBoundingClientRect().left
      expect(Math.abs(after - before)).toBeLessThanOrEqual(1)
    })
  }
})

describe('SettingsPage pager containment in Chromium', () => {
  for (const language of ['en-US', 'zh-CN'] as const) {
    it(`keeps the pager inside its section card at 390×844 in ${language}`, async () => {
      await page.viewport(390, 844)
      const operations = createAdminOperations(
        makeAdminBackend({
          listSettings: () => Promise.resolve(SETTINGS),
        }),
      )
      renderWithProviders(<SettingsPage />, { operations, language })

      await screen.findByText(settingKeyText('mail.retry'))
      await expectPagerInside((pager) => [
        pager.closest<HTMLElement>('.MuiCard-root'),
      ])
    })
  }
})
