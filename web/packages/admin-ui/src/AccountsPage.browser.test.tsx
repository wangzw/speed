import { describe, expect, it } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import type { AuthSession } from '@speed/auth-core'
import Box from '@mui/material/Box'
import { page, userEvent } from 'vitest/browser'
import { AccountsPage } from './AccountsPage.js'
import type {
  AdminAccount,
  AdminAccountPage,
} from './operations.js'
import { createStepUpSession } from '../test-utils/session.js'
import {
  accountUsername,
  identityLabel,
} from './internal/account-identity.js'
import { renderWithProviders } from '../test-utils/render.js'
import {
  accountFixture,
  createAdminOperations,
  makeAdminBackend,
} from '../test-utils/operations.js'
import {
  expectNoHorizontalOverflow,
  expectPagerInside,
} from '../test-utils/browser-overflow.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import {
  expectInputsOnOneLine,
  expectLabelsOnOutline,
  expectStackedFilterRow,
} from '../test-utils/filter-row.js'
import {
  ACKNOWLEDGE_LABEL,
  DELETE_CONFIRM_LABEL,
  NEXT_PAGE_LABEL,
  PREVIOUS_PAGE_LABEL,
} from '../test-utils/accounts-page.js'
import enUS from './locales/en-US.json' with { type: 'json' }
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const FLOOR_WIDTHS = [600, 900, 1200] as const

const ACCOUNTS = [
  accountFixture({
    id: 'account-identifier-with-a-long-value-0001',
    display_name: 'Ada Lovelace',
  }),
  accountFixture({
    id: 'account-identifier-with-a-long-value-0002',
    display_name: 'Grace Hopper',
    status: 'disabled',
  }),
]

const NARROW_ACCOUNT = accountFixture({
  id: 'account-identifier-with-a-long-value-0003',
  display_name: 'Ada Lovelace the first programmer of recorded history',
  identifiers: [
    { id: 'id-ada-lovelace', kind: 'username', value: 'ada.lovelace@example.com', proven: false, sign_in: true, contact: false, default_contact: false },
  ],
})

const NARROW_LABEL = identityLabel(
  NARROW_ACCOUNT.display_name,
  accountUsername(NARROW_ACCOUNT.identifiers),
) as string

const MAX_IDENTITY_ACCOUNT = accountFixture({
  id: 'account-identifier-with-a-long-value-0004',
  display_name: 'A'.repeat(100),
  identifiers: [
    {
      id: 'id-max-identity',
      kind: 'username',
      value: 'a'.repeat(64),
      proven: false,
      sign_in: true,
      contact: false,
      default_contact: false,
    },
  ],
})

const WIDE_FILTER_ACCOUNT = accountFixture({
  id: 'acc-wide',
  display_name: 'Demo Operator',
  identifiers: [
    {
      id: 'id-operator',
      kind: 'username',
      value: 'operator',
      proven: false,
      sign_in: true,
      contact: false,
      default_contact: false,
    },
  ],
})

const SHORT_FILTER_ACCOUNT = accountFixture({
  id: 'acc-short',
  display_name: '丁访客',
  identifiers: [
    {
      id: 'id-g4visitor',
      kind: 'username',
      value: 'g4visitor',
      proven: false,
      sign_in: true,
      contact: false,
      default_contact: false,
    },
  ],
})

const PIN_TOLERANCE = 0.5

const STEP_UP_REFUSAL = {
  status: 401,
  code: 'client.http.401',
  message: 'refused',
  auth: true,
}

function deferred<T>(): {
  readonly promise: Promise<T>
  readonly resolve: (value: T) => void
  readonly reject: (reason: unknown) => void
} {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((settle, fail) => {
    resolve = settle
    reject = fail
  })
  return { promise, resolve, reject }
}

function nextFrame(): Promise<void> {
  return new Promise((resolve) => {
    requestAnimationFrame(() => resolve())
  })
}

function parkedFlow(): Promise<never> {
  return new Promise<never>(() => {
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

const WALK_CONTROL_SELECTOR =
  'a[href], button, input, select, textarea, [tabindex]'

/** Presses `keys` through one full cycle of `root`'s controls, failing at
 * the first step that lands focus outside `root`. */
async function walkFocusTrap(root: HTMLElement, keys: string): Promise<void> {
  const controls = [
    ...root.querySelectorAll<HTMLElement>(WALK_CONTROL_SELECTOR),
  ].filter(
    (control) =>
      control.tabIndex >= 0 &&
      !control.hasAttribute('disabled') &&
      control.getClientRects().length > 0,
  )
  expect(controls.length).toBeGreaterThan(0)
  expect(
    document.activeElement instanceof HTMLElement
      && root.contains(document.activeElement),
    `focus should start inside the panel; document.activeElement is ${describeActiveElement()}`,
  ).toBe(true)
  for (let step = 0; step <= controls.length; step += 1) {
    await userEvent.keyboard(keys)
    const active = document.activeElement
    expect(
      active instanceof HTMLElement && root.contains(active),
      `step ${step} of the ${keys} walk left the panel; document.activeElement is ${describeActiveElement()}`,
    ).toBe(true)
  }
}

describe('AccountsPage detail tables in Chromium', () => {
  it('shows the factor kind and the kind name for an unlabeled factor at panel width', async () => {
    await page.viewport(1512, 982)
    const accountRow = accountFixture({
      id: 'acc-1',
      display_name: 'Ada Lovelace',
    })
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({ accounts: [accountRow], next_cursor: '' }),
        getAccount: () => Promise.resolve(accountRow),
        listAccountFactors: () =>
          Promise.resolve([{ kind: 'totp', label: '', status: 'active' }]),
      }),
    )
    renderWithProviders(<AccountsPage />, { operations, language: 'en-US' })
    await screen.findByText('Ada Lovelace')
    await userEvent.click(
      screen.getByRole('button', {
        name: enUS.accounts.manageAria.replace('{{name}}', 'Ada Lovelace'),
      }),
    )
    const panel = await screen.findByRole('dialog')
    const kindHeader = await within(panel).findByRole('columnheader', {
      name: enUS.accounts.factors.column.kind,
    })
    expect(kindHeader).toBeVisible()
    const table = kindHeader.closest('table') as HTMLElement
    const cells = within(table).getAllByRole('row')[1]!.querySelectorAll('td')
    expect(cells[0]).toHaveTextContent(enUS.accounts.factors.kind.totp)
    expect(cells[1]).toHaveTextContent(enUS.accounts.factors.kind.totp)
  })
})

describe('AccountsPage create panel layout in Chromium', () => {
  it('gives the multi-line attributes field a whole row of the two-column form at 1512×982', async () => {
    await page.viewport(1512, 982)
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({ accounts: ACCOUNTS, next_cursor: '' }),
      }),
    )
    renderWithProviders(<AccountsPage />, { operations, language: 'en-US' })
    await screen.findByText('Ada Lovelace')
    await userEvent.click(
      screen.getByRole('button', { name: enUS.accounts.create.title }),
    )
    const panel = await screen.findByRole('dialog', {
      name: enUS.accounts.create.title,
    })
    const attributes = within(panel).getByLabelText(
      enUS.accounts.create.attributesLabel,
    )
    const field = attributes.closest('.MuiFormControl-root') as HTMLElement
    const form = attributes.closest('form') as HTMLElement
    const fieldBox = field.getBoundingClientRect()
    const formBox = form.getBoundingClientRect()
    expect(
      Math.abs(fieldBox.left - formBox.left),
      'the attributes field should start at the form left edge',
    ).toBeLessThanOrEqual(1)
    expect(
      Math.abs(fieldBox.width - formBox.width),
      `the attributes field is ${fieldBox.width}px wide in a ${formBox.width}px form`,
    ).toBeLessThanOrEqual(1)
  })
})

describe('AccountsPage detail panel layout in Chromium', () => {
  it('keeps the MFA requirement label a spacing unit below the row above it at 1512×982', async () => {
    await page.viewport(1512, 982)
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({ accounts: ACCOUNTS, next_cursor: '' }),
      }),
    )
    renderWithProviders(
      <>
        <AccountsPage />
        <Box
          data-testid="spacing-probe"
          sx={(theme) => ({
            height: theme.spacing(1),
            position: 'absolute',
            visibility: 'hidden',
          })}
        />
      </>,
      { operations, language: 'en-US' },
    )
    await screen.findByText('Ada Lovelace')
    await userEvent.click(
      screen.getByRole('button', {
        name: enUS.accounts.manageAria.replace('{{name}}', 'Ada Lovelace'),
      }),
    )
    const panel = await screen.findByRole('dialog')
    await within(panel).findByRole('button', { name: enUS.accounts.mfa.submit })
    const labels = Array.from(
      panel.querySelectorAll<HTMLElement>('.MuiInputLabel-root'),
    )
    expect(labels.map((element) => element.textContent)).toContain(
      enUS.accounts.mfa.label,
    )
    const label = labels.find(
      (element) => element.textContent === enUS.accounts.mfa.label,
    ) as HTMLElement
    const control = label.closest('.MuiFormControl-root') as HTMLElement
    const group = control.parentElement?.parentElement as HTMLElement
    const above = group.previousElementSibling as HTMLElement
    const unit = screen.getByTestId('spacing-probe').getBoundingClientRect()
      .height
    const gap =
      label.getBoundingClientRect().top - above.getBoundingClientRect().bottom
    expect(unit).toBeGreaterThan(0)
    expect(
      gap,
      `the MFA requirement label sits ${gap}px below the row above it`,
    ).toBeGreaterThanOrEqual(unit)
  })
})

describe('AccountsPage horizontal overflow in Chromium', () => {
  for (const width of FLOOR_WIDTHS) {
    it(`keeps the account table inside a ${width}px viewport`, async () => {
      await page.viewport(width, 900)
      const operations = createAdminOperations(
        makeAdminBackend({
          listAccounts: () =>
            Promise.resolve({ accounts: ACCOUNTS, next_cursor: '' }),
        }),
      )
      renderWithProviders(<AccountsPage />, { operations, language: 'en-US' })

      await screen.findByText('Ada Lovelace')
      await expectNoHorizontalOverflow()
    })
  }

  it('keeps the account table inside a 900px container with names at their caps', async () => {
    await page.viewport(900, 900)
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({
            accounts: [MAX_IDENTITY_ACCOUNT],
            next_cursor: '',
          }),
      }),
    )
    renderWithProviders(<AccountsPage />, { operations, language: 'en-US' })

    await screen.findByText(MAX_IDENTITY_ACCOUNT.display_name)
    await document.fonts.ready
    await expectNoHorizontalOverflow()
  })
})

describe('AccountsPage list columns in Chromium', () => {
  it('shows the organization and MFA columns at 1512×982', async () => {
    await page.viewport(1512, 982)
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({ accounts: ACCOUNTS, next_cursor: '' }),
      }),
    )
    renderWithProviders(<AccountsPage />, { operations, language: 'en-US' })

    await screen.findByText('Ada Lovelace')
    expect(
      screen.getByRole('columnheader', {
        name: enUS.accounts.column.organization,
      }),
    ).toBeVisible()
    expect(
      screen.getByRole('columnheader', { name: enUS.accounts.column.mfa }),
    ).toBeVisible()
  })

  it('keeps the status column in place across a filter', async () => {
    await page.viewport(1512, 982)
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) =>
          Promise.resolve({
            accounts:
              params?.identifier_prefix === 'g4v'
                ? [SHORT_FILTER_ACCOUNT]
                : [WIDE_FILTER_ACCOUNT, ...ACCOUNTS],
            next_cursor: '',
          }),
      }),
    )
    renderWithProviders(<AccountsPage />, { operations, language: 'en-US' })

    await screen.findByText(WIDE_FILTER_ACCOUNT.display_name)
    await document.fonts.ready
    const statusLeft = (): number =>
      screen
        .getByRole('columnheader', { name: enUS.accounts.column.status })
        .getBoundingClientRect().left
    const before = statusLeft()

    await userEvent.type(
      screen.getByLabelText(enUS.accounts.identifierLabel),
      'g4v',
    )
    await userEvent.click(
      screen.getByRole('button', { name: enUS.accounts.search }),
    )
    await screen.findByText(SHORT_FILTER_ACCOUNT.display_name)
    await waitFor(() =>
      expect(screen.queryByText(WIDE_FILTER_ACCOUNT.display_name)).toBeNull(),
    )
    await document.fonts.ready
    expect(Math.abs(statusLeft() - before)).toBeLessThanOrEqual(
      PIN_TOLERANCE,
    )
  })
})

const FILTER_LABELS = [
  enUS.accounts.identifierKindLabel,
  enUS.accounts.identifierLabel,
  enUS.accounts.displayNamePrefixLabel,
  enUS.accounts.filter.status,
  enUS.accounts.filter.kind,
] as const

async function renderAccountsAt(width: number, height: number) {
  await page.viewport(width, height)
  const operations = createAdminOperations(
    makeAdminBackend({
      listAccounts: () =>
        Promise.resolve({ accounts: ACCOUNTS, next_cursor: '' }),
    }),
  )
  renderWithProviders(<AccountsPage />, { operations, language: 'en-US' })
  await screen.findByText('Ada Lovelace')
  await document.fonts.ready
}

describe('AccountsPage filter bar layout in Chromium', () => {
  it('lines the five filter inputs up with their labels on the outline at 1512×982', async () => {
    await renderAccountsAt(1512, 982)
    expectInputsOnOneLine(FILTER_LABELS)
    expectLabelsOnOutline(FILTER_LABELS)
  })

  it('gives each filter a full line and puts Search below them at 390×844', async () => {
    await renderAccountsAt(390, 844)
    expectStackedFilterRow(
      FILTER_LABELS,
      screen.getByRole('button', { name: enUS.accounts.search }),
    )
  })
})

const LONG_ORG_SERVICE_ACCOUNT = accountFixture({
  id: 'account-identifier-with-a-long-value-service-0001',
  kind: 'service',
  tenant: 'the-western-hemisphere-observatory-and-research-consortium',
  display_name: 'Build agent for the long organization',
  identifiers: [],
})

describe('AccountsPage service-account organization column in Chromium', () => {
  for (const width of FLOOR_WIDTHS) {
    it(`keeps the accounts table with a long organization name inside a ${width}px viewport`, async () => {
      await page.viewport(width, 900)
      const operations = createAdminOperations(
        makeAdminBackend({
          listAccounts: () =>
            Promise.resolve({
              accounts: [...ACCOUNTS, LONG_ORG_SERVICE_ACCOUNT],
              next_cursor: '',
            }),
        }),
      )
      renderWithProviders(<AccountsPage />, { operations, language: 'en-US' })
      await screen.findByText('Build agent for the long organization')
      await document.fonts.ready
      expect(
        screen.getByText(LONG_ORG_SERVICE_ACCOUNT.tenant),
      ).toBeInTheDocument()
      await expectNoHorizontalOverflow()
    })
  }
})

describe('AccountsPage row actions at 320 in Chromium', () => {
  it('pins the account row actions to the table edge while the main columns scroll', async () => {
    await page.viewport(320, 900)
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({
            accounts: [NARROW_ACCOUNT],
            next_cursor: '',
          }),
      }),
    )
    renderWithProviders(
      <Box sx={{ p: 3 }}>
        <AccountsPage />
      </Box>,
      { operations, language: 'en-US' },
    )

    await screen.findByText(NARROW_ACCOUNT.display_name)
    await screen.findByText('ada.lovelace@example.com')
    await document.fonts.ready

    const manage = screen.getByRole('button', {
      name: enUS.accounts.manageAria.replace('{{name}}', NARROW_LABEL),
    })
    const escapedRowName = NARROW_LABEL.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
    expect(
      screen.queryAllByRole('button', {
        name: new RegExp(`^${enUS.accounts.deleteTitle} ${escapedRowName}$`),
      }),
    ).toHaveLength(0)
    const container = manage.closest<HTMLElement>('.MuiTableContainer-root')
    expect(container).not.toBeNull()
    expect(container?.scrollWidth).toBeGreaterThan(container?.clientWidth ?? 0)

    const box = container?.getBoundingClientRect() as DOMRect
    const rect = manage.getBoundingClientRect()
    expect(rect.left).toBeGreaterThanOrEqual(box.left - PIN_TOLERANCE)
    expect(rect.right).toBeLessThanOrEqual(box.right + PIN_TOLERANCE)

    const before = manage.getBoundingClientRect().left
    if (container !== null) {
      container.scrollLeft = 30
    }
    await waitFor(() => {
      expect(container?.scrollLeft ?? 0).toBeGreaterThan(0)
    })

    await waitFor(() => {
      expect(
        Math.abs(manage.getBoundingClientRect().left - before),
      ).toBeLessThanOrEqual(PIN_TOLERANCE)
    })
    const after = manage.getBoundingClientRect()
    expect(after.left).toBeGreaterThanOrEqual(box.left - PIN_TOLERANCE)
    expect(after.right).toBeLessThanOrEqual(box.right + PIN_TOLERANCE)
  })
})

const FIRST_PAGE = [
  accountFixture({ id: 'acc-1', display_name: 'Ada Lovelace' }),
]
const SECOND_PAGE = [
  accountFixture({ id: 'acc-2', display_name: 'Grace Hopper' }),
]

describe('AccountsPage pager focus in Chromium', () => {
  it('keeps focus on the next-page direction while the page it started is read', async () => {
    await page.viewport(900, 700)
    const secondPage = deferred<AdminAccountPage>()
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) =>
          params?.after === undefined
            ? Promise.resolve({ accounts: FIRST_PAGE, next_cursor: 'cursor-1' })
            : secondPage.promise,
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')

    const previous = screen.getByRole('button', { name: PREVIOUS_PAGE_LABEL })
    const next = screen.getByRole('button', { name: NEXT_PAGE_LABEL })
    await userEvent.click(next)

    await waitFor(() =>
      expect(
        next,
        `the activated direction while its page read runs; document.activeElement is ${describeActiveElement()}`,
      ).toHaveAttribute('aria-busy', 'true'),
    )
    expect(next).toHaveAttribute('aria-disabled', 'true')
    expect(previous).toHaveAttribute('aria-disabled', 'true')
    expect(next).not.toBeDisabled()
    expect(previous).not.toBeDisabled()
    expect(document.activeElement).toBe(next)

    secondPage.resolve({ accounts: SECOND_PAGE, next_cursor: '' })
    await screen.findByText('Grace Hopper')
    await waitFor(() => expect(next).not.toHaveAttribute('aria-busy'))
    expect(document.activeElement).toBe(next)
  })

  it('keeps focus on the previous-page direction when the page it returns to is read', async () => {
    await page.viewport(900, 700)
    const returning = deferred<AdminAccountPage>()
    let firstPageReads = 0
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) => {
          if (params?.after === 'cursor-1') {
            return Promise.resolve({
              accounts: SECOND_PAGE,
              next_cursor: 'cursor-2',
            })
          }
          firstPageReads += 1
          return firstPageReads === 1
            ? Promise.resolve({ accounts: FIRST_PAGE, next_cursor: 'cursor-1' })
            : returning.promise
        },
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')
    await userEvent.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    await screen.findByText('Grace Hopper')

    const previous = screen.getByRole('button', { name: PREVIOUS_PAGE_LABEL })
    await userEvent.click(previous)

    await waitFor(() =>
      expect(
        previous,
        `the activated direction while its page read runs; document.activeElement is ${describeActiveElement()}`,
      ).toHaveAttribute('aria-busy', 'true'),
    )
    expect(previous).toHaveAttribute('aria-disabled', 'true')
    expect(previous).not.toBeDisabled()
    expect(document.activeElement).toBe(previous)

    returning.resolve({ accounts: FIRST_PAGE, next_cursor: 'cursor-1' })
  })

  it('keeps focus on the last page direction and starts no read there', async () => {
    await page.viewport(900, 700)
    let reads = 0
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) => {
          reads += 1
          return params?.after === undefined
            ? Promise.resolve({ accounts: FIRST_PAGE, next_cursor: 'cursor-1' })
            : Promise.resolve({ accounts: SECOND_PAGE, next_cursor: '' })
        },
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')

    const next = screen.getByRole('button', { name: NEXT_PAGE_LABEL })
    await userEvent.click(next)
    await screen.findByText('Grace Hopper')

    await waitFor(() =>
      expect(
        next,
        `the last page direction; document.activeElement is ${describeActiveElement()}`,
      ).toHaveAttribute('aria-disabled', 'true'),
    )
    expect(next).not.toBeDisabled()
    expect(document.activeElement).toBe(next)

    const before = reads
    await userEvent.keyboard('{Enter}')
    await nextFrame()
    expect(reads).toBe(before)
    expect(document.activeElement).toBe(next)
  })

  it('marks both pager directions unavailable and starts no read while a panel delete runs', async () => {
    await page.viewport(900, 700)
    const pendingDelete = deferred<void>()
    let reads = 0
    const ada = FIRST_PAGE[0]!
    const grace = SECOND_PAGE[0]!
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) => {
          reads += 1
          return Promise.resolve(
            params?.after === undefined
              ? { accounts: FIRST_PAGE, next_cursor: 'cursor-1' }
              : { accounts: SECOND_PAGE, next_cursor: 'cursor-2' },
          )
        },
        getAccount: ({ id }) => Promise.resolve(id === 'acc-2' ? grace : ada),
        deleteAccount: () => pendingDelete.promise,
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')
    await userEvent.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    await screen.findByText('Grace Hopper')

    await userEvent.click(
      screen.getByRole('button', {
        name: zhCN.accounts.manageAria.replace('{{name}}', 'Grace Hopper'),
      }),
    )
    const panel = await screen.findByRole('dialog', { name: 'Grace Hopper' })
    await userEvent.click(
      await within(panel).findByRole('button', {
        name: zhCN.accounts.deleteTitle,
      }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    await userEvent.click(
      within(dialog).getByRole('checkbox', { name: ACKNOWLEDGE_LABEL }),
    )
    await userEvent.click(
      within(dialog).getByRole('button', { name: DELETE_CONFIRM_LABEL }),
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: zhCN.accounts.deleteTitle }),
      ).toBeNull(),
    )
    await nextFrame()

    const previous = screen.getByRole('button', {
      name: PREVIOUS_PAGE_LABEL,
      hidden: true,
    })
    const next = screen.getByRole('button', {
      name: NEXT_PAGE_LABEL,
      hidden: true,
    })
    await waitFor(() => expect(next).toHaveAttribute('aria-disabled', 'true'))
    expect(previous).toHaveAttribute('aria-disabled', 'true')
    expect(next).not.toBeDisabled()
    expect(previous).not.toBeDisabled()

    const before = reads
    fireEvent.click(next)
    await nextFrame()
    expect(reads).toBe(before)

    pendingDelete.resolve()
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Grace Hopper' }),
      ).toBeNull(),
    )
    await waitFor(() => expect(next).not.toHaveAttribute('aria-disabled'))
    expect(previous).not.toHaveAttribute('aria-disabled')
  })
})

describe('AccountsPage focus traps in Chromium', () => {
  async function openDetail(
    overrides: Partial<Parameters<typeof makeAdminBackend>[0]> = {},
    session?: AuthSession,
  ): Promise<HTMLElement> {
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({ accounts: ACCOUNTS, next_cursor: '' }),
        ...overrides,
      }),
    )
    renderWithProviders(<AccountsPage />, {
      operations,
      language: 'en-US',
      session,
    })
    await screen.findByText('Ada Lovelace')
    await userEvent.click(
      screen.getByRole('button', {
        name: enUS.accounts.manageAria.replace('{{name}}', 'Ada Lovelace'),
      }),
    )
    return screen.findByRole('dialog')
  }

  const TARGET_ACCOUNT = accountFixture({
    id: 'account-identifier-with-a-long-value-0001',
    display_name: 'Ada Lovelace',
  })

  async function chooseDisabled(panel: HTMLElement): Promise<HTMLElement> {
    await userEvent.click(
      within(panel).getByLabelText(enUS.accounts.status.label),
    )
    await userEvent.click(
      await screen.findByRole('option', {
        name: enUS.accounts.status.disabled,
      }),
    )
    return within(panel).getByRole('button', {
      name: enUS.accounts.status.submit,
    })
  }

  async function saveAndHold(save: HTMLElement): Promise<void> {
    await userEvent.click(save)
    await userEvent.click(
      await screen.findByRole('button', {
        name: enUS.accounts.disableConfirm.confirmLabel,
      }),
    )
    await waitFor(() => {
      expect(within(save).getByRole('progressbar')).toBeInTheDocument()
    })
    await nextFrame()
  }

  it('keeps focus on the status save button while the write is in flight and after it settles', async () => {
    const written = deferred<AdminAccount>()
    const panel = await openDetail({
      getAccount: () => Promise.resolve(TARGET_ACCOUNT),
      setAccountStatus: () => written.promise,
    })
    const save = await chooseDisabled(panel)
    await saveAndHold(save)

    written.resolve(TARGET_ACCOUNT)
    await waitFor(() => {
      expect(within(save).queryByRole('progressbar')).not.toBeInTheDocument()
    })

    await waitFor(() => {
      expect(
        save,
        `focus after the write settled; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
  })

  it('keeps focus on the service account status control after a disable settles', async () => {
    const written = deferred<AdminAccount>()
    let current = accountFixture({
      id: TARGET_ACCOUNT.id,
      kind: 'service',
      tenant: 'system',
      display_name: 'Ada Lovelace',
      identifiers: [],
    })
    const panel = await openDetail({
      listAccounts: () =>
        Promise.resolve({ accounts: [current], next_cursor: '' }),
      getAccount: () => Promise.resolve(current),
      setAccountStatus: async (input) => {
        await written.promise
        current = { ...current, status: input.status }
        return current
      },
    })
    const disable = await within(panel).findByRole('button', {
      name: enUS.accounts.status.disableAction,
    })
    await userEvent.click(disable)
    await userEvent.click(
      await screen.findByRole('button', {
        name: enUS.accounts.disableServiceAccountConfirm.confirmLabel,
      }),
    )
    await waitFor(() =>
      expect(within(disable).getByRole('progressbar')).toBeInTheDocument(),
    )
    written.resolve(current)
    const enable = await within(panel).findByRole('button', {
      name: enUS.accounts.status.enableAction,
    })
    await waitFor(() => {
      expect(
        enable,
        `focus after the service account disable settled; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
    expect(enable).toHaveAttribute('aria-disabled', 'true')
  })

  it('returns focus to the status save button when the step-up challenge is cancelled', async () => {
    const refused = deferred<AdminAccount>()
    const session: AuthSession = {
      ...createStepUpSession(),
      startAuthenticatedFlow: () => parkedFlow(),
    }
    const panel = await openDetail(
      {
        getAccount: () => Promise.resolve(TARGET_ACCOUNT),
        setAccountStatus: () => refused.promise,
      },
      session,
    )
    const save = await chooseDisabled(panel)
    await saveAndHold(save)

    refused.reject(STEP_UP_REFUSAL)
    const challenge = await screen.findByRole('dialog', {
      name: enUS.stepUp.title,
    })
    await waitFor(() =>
      expect(save).not.toHaveAttribute('aria-disabled', 'true'),
    )

    await userEvent.click(
      within(challenge).getByRole('button', { name: enUS.common.cancel }),
    )
    await waitFor(() => {
      expect(
        save,
        `focus after the step-up challenge closed; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
  })

  it('returns focus to a detail row control after its confirmation closes while the write runs', async () => {
    const revoked = deferred<void>()
    const panel = await openDetail({
      getAccount: () => Promise.resolve(TARGET_ACCOUNT),
      listAccountSessions: () =>
        Promise.resolve([
          {
            id: 'sess-1',
            kind: 'refresh',
            client_ip: '203.0.113.7',
            user_agent:
              'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36',
            assurance: 1,
            auth_time: '2026-10-15T12:00:00Z',
            created_at: '2026-10-15T12:00:00Z',
            last_seen_at: '2026-10-15T12:00:00Z',
            expires_at: '2026-10-16T12:00:00Z',
            revoked: false,
            current: false,
          },
        ]),
      revokeSession: () => revoked.promise,
    })
    const revoke = await within(panel).findByRole('button', {
      name: enUS.accounts.sessions.revokeAria.replace('{{id}}', 'sess-1'),
    })
    await userEvent.click(revoke)
    const confirm = await screen.findByRole('dialog', {
      name: enUS.accounts.sessions.revokeTitle,
    })
    await userEvent.click(
      within(confirm).getByRole('button', {
        name: enUS.accounts.sessions.revokeConfirm,
      }),
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: enUS.accounts.sessions.revokeTitle }),
      ).not.toBeInTheDocument(),
    )
    await waitFor(() => expect(revoke).toHaveAttribute('aria-busy', 'true'))
    await waitFor(() => {
      expect(
        revoke,
        `focus after the confirmation closed; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })

    revoked.resolve()
  })

  function sessionRow(id: string) {
    return {
      id,
      kind: 'refresh',
      client_ip: '203.0.113.7',
      user_agent:
        'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36',
      assurance: 1,
      auth_time: '2026-10-15T12:00:00Z',
      created_at: '2026-10-15T12:00:00Z',
      last_seen_at: '2026-10-15T12:00:00Z',
      expires_at: '2026-10-16T12:00:00Z',
      revoked: false,
      current: false,
    }
  }

  it("moves focus to the next session's revoke control when a middle session leaves", async () => {
    const revoked: string[] = []
    const rows = [sessionRow('sess-a'), sessionRow('sess-b'), sessionRow('sess-c')]
    const panel = await openDetail({
      getAccount: () => Promise.resolve(TARGET_ACCOUNT),
      listAccountSessions: () =>
        Promise.resolve(rows.filter((row) => !revoked.includes(row.id))),
      revokeSession: (input) => {
        revoked.push(input.sessionId)
        return Promise.resolve()
      },
    })
    const next = await within(panel).findByRole('button', {
      name: enUS.accounts.sessions.revokeAria.replace('{{id}}', 'sess-c'),
    })
    await userEvent.click(
      within(panel).getByRole('button', {
        name: enUS.accounts.sessions.revokeAria.replace('{{id}}', 'sess-b'),
      }),
    )
    const confirm = await screen.findByRole('dialog', {
      name: enUS.accounts.sessions.revokeTitle,
    })
    await userEvent.click(
      within(confirm).getByRole('button', {
        name: enUS.accounts.sessions.revokeConfirm,
      }),
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', {
          name: enUS.accounts.sessions.revokeTitle,
        }),
      ).not.toBeInTheDocument(),
    )

    await waitFor(() => {
      expect(
        next,
        `focus after the revoked row left; document.activeElement is ${describeActiveElement()}`,
      ).toHaveFocus()
    })
  })

  it('keeps the detail panel focus trap holding over a hidden page', async () => {
    const panel = await openDetail()
    expect(panel).toBeInTheDocument()
    expect(
      screen.getByRole('table', { hidden: true }).closest('[inert]'),
    ).not.toBeNull()
    await walkFocusTrap(panel, '{Tab}')
    await walkFocusTrap(panel, '{Shift>}{Tab}{/Shift}')
    await expectNoAxeViolations()
  })


})

describe('AccountsPage pager containment in Chromium', () => {
  for (const language of ['en-US', 'zh-CN'] as const) {
    it(`keeps the pager inside its column at 390×844 in ${language}`, async () => {
      await page.viewport(390, 844)
      const operations = createAdminOperations(
        makeAdminBackend({
          listAccounts: () =>
            Promise.resolve({ accounts: ACCOUNTS, next_cursor: '' }),
        }),
      )
      const { container } = renderWithProviders(<AccountsPage />, {
        operations,
        language,
      })

      await screen.findByText('Ada Lovelace')
      await expectPagerInside((pager) => [
        pager.parentElement,
        container.firstElementChild as HTMLElement | null,
      ])
    })
  }

  it('keeps both pager directions inside the table card at 1512×982', async () => {
    await page.viewport(1512, 982)
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({ accounts: ACCOUNTS, next_cursor: '' }),
      }),
    )
    renderWithProviders(<AccountsPage />, { operations, language: 'zh-CN' })

    await screen.findByText('Ada Lovelace')
    const card = screen.getByRole('table').closest('.MuiCard-root')
    expect(card).not.toBeNull()
    const cardBox = (card as HTMLElement).getBoundingClientRect()
    for (const name of [PREVIOUS_PAGE_LABEL, NEXT_PAGE_LABEL]) {
      const direction = screen.getByRole('button', { name })
      expect(direction.closest('.MuiCard-root'), name).toBe(card)
      expect(direction.getBoundingClientRect().bottom, name).toBeLessThanOrEqual(
        cardBox.bottom,
      )
    }
  })
})
