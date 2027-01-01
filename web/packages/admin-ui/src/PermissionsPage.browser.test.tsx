import { afterEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { page } from 'vitest/browser'
import { PermissionsPage } from './PermissionsPage.js'
import { renderWithProviders } from '../test-utils/render.js'
import {
  createAdminOperations,
  makeAdminBackend,
  tenantFixture,
} from '../test-utils/operations.js'
import { expectNoHorizontalOverflow } from '../test-utils/browser-overflow.js'
import {
  expectActionAtRowEnd,
  expectActionCenteredOnInputs,
  expectInputsTopAlignedPerLine,
  expectLabelsOnOutline,
  expectStackedFilterRow,
} from '../test-utils/filter-row.js'
import { clearTenant, seedTenant } from '../test-utils/tenant-url.js'
import type {
  AdminBinding,
  AdminGrant,
  AdminPermission,
  AdminRole,
} from './operations.js'
import enUS from './locales/en-US.json' with { type: 'json' }
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const FLOOR_WIDTHS = [600, 900, 1200] as const

const TENANTS = [tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' })]

const ROLES: readonly AdminRole[] = [
  {
    tenant: 'acme',
    role: 'editor',
    builtin: false,
    can_manage: true,
    description: '',
    permission_count: 0,
    member_count: null,
    created_at: '2026-10-15T12:00:00Z',
  },
  {
    tenant: 'acme',
    role: 'viewer',
    builtin: false,
    can_manage: true,
    description: '',
    permission_count: 0,
    member_count: null,
    created_at: '2026-10-15T12:00:00Z',
  },
]

const PERMISSIONS: readonly AdminPermission[] = [
  { permission: 'deal.read', description: '', group: '', dangerous: false, grantable: true },
  { permission: 'deal.write', description: '', group: '', dangerous: false, grantable: true },
]

const GRANTS: readonly AdminGrant[] = [
  {
    tenant: 'acme',
    role: 'editor',
    permission: 'deal.read',
    resource: 'deal',
    action: 'read',
    created_at: '2026-10-15T12:00:00Z',
  },
]

const BINDINGS: readonly AdminBinding[] = [
  {
    tenant: 'acme',
    account: 'account-identifier-with-a-long-value-0001',
    role: 'editor',
    granted_at: '2026-10-15T12:00:00Z',
  },
]

afterEach(clearTenant)

describe('PermissionsPage horizontal overflow in Chromium', () => {
  for (const width of FLOOR_WIDTHS) {
    it(`keeps the authorization tables inside a ${width}px viewport`, async () => {
      await page.viewport(width, 900)
      seedTenant('acme')

      const operations = createAdminOperations(
        makeAdminBackend({
          listTenants: () => Promise.resolve(TENANTS),
          listPermissions: () => Promise.resolve(PERMISSIONS),
          listRoles: () => Promise.resolve(ROLES),
          listGrants: () => Promise.resolve(GRANTS),
          listBindings: () => Promise.resolve(BINDINGS),
        }),
      )
      renderWithProviders(<PermissionsPage />, { operations, language: 'en-US' })

      await screen.findAllByText('editor')
      await expectNoHorizontalOverflow()
    })
  }
})

// Identifiers have no length bound in the console's contract, so an unbounded one
// is what would push the row actions off the table.
const LONG_ROLE = 'tenant-operations-reviewer-with-a-long-unbroken-name-0001'
const LONG_DESCRIPTION =
  'A long free-text description that does not fit in the column on one line'
const LONG_RESOURCE = 'a-very-long-resource-name-that-keeps-going'
const LONG_ACTION = 'an-equally-long-action-name'
const LONG_PERMISSION = `${LONG_RESOURCE}.${LONG_ACTION}`

const LONG_ROLES: readonly AdminRole[] = [
  {
    tenant: 'acme',
    role: LONG_ROLE,
    builtin: false,
    can_manage: true,
    description: LONG_DESCRIPTION,
    permission_count: 0,
    member_count: null,
    created_at: '2026-10-15T12:00:00Z',
  },
]

const LONG_PERMISSIONS: readonly AdminPermission[] = [
  { permission: LONG_PERMISSION, description: '', group: '', dangerous: false, grantable: true },
]

const LONG_GRANTS: readonly AdminGrant[] = [
  {
    tenant: 'acme',
    role: LONG_ROLE,
    permission: LONG_PERMISSION,
    resource: LONG_RESOURCE,
    action: LONG_ACTION,
    created_at: '2026-10-15T12:00:00Z',
  },
]

describe('PermissionsPage unbounded identifiers in Chromium', () => {
  it('keeps every table inside each tier floor for a long role and permission', async () => {
    await page.viewport(1200, 900)
    seedTenant('acme')

    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.resolve(TENANTS),
        listPermissions: () => Promise.resolve(LONG_PERMISSIONS),
        listRoles: () => Promise.resolve(LONG_ROLES),
        listGrants: () => Promise.resolve(LONG_GRANTS),
        listBindings: () => Promise.resolve([]),
      }),
    )
    renderWithProviders(<PermissionsPage />, { operations, language: 'en-US' })

    await screen.findByText(LONG_ROLE)
    const user = userEvent.setup()
    await user.click(
      screen.getByRole('button', {
        name: enUS.permissions.roles.manageGrantsAria.replace(
          '{{role}}',
          LONG_ROLE,
        ),
      }),
    )
    await screen.findAllByText(LONG_PERMISSION)

    await expectNoHorizontalOverflow()
  })
})

const PLATFORM_VIEWPORT = { width: 1512, height: 982 } as const

// With the catalog collapsed below the bindings, this fixture (two roles,
// the grants prompt, one binding) puts the bindings heading at 722px in the
// 1512x982 viewport, inside the first screen. The limit leaves about ten
// percent above that measurement and stays far under the thousands of pixels
// an expanded catalog above the bindings would add.
const BINDINGS_TOP_LIMIT = 800

function platformOperations() {
  return createAdminOperations(
    makeAdminBackend({
      listTenants: () => Promise.resolve(TENANTS),
      listPermissions: () =>
        Promise.resolve([
          {
            permission: 'authz.role.read',
            description: 'Read roles',
            group: 'authorization',
            dangerous: false,
            grantable: true,
          },
          {
            permission: 'settings.tenant.write',
            description: 'Change settings',
            group: 'settings',
            dangerous: true,
            grantable: true,
          },
        ]),
      listRoles: () => Promise.resolve(ROLES),
      listGrants: () => Promise.resolve(GRANTS),
      listBindings: () => Promise.resolve(BINDINGS),
    }),
  )
}

describe('PermissionsPage catalog placement in Chromium', () => {
  it('keeps the collapsed catalog below the bindings so the bindings sit near the first screen', async () => {
    await page.viewport(PLATFORM_VIEWPORT.width, PLATFORM_VIEWPORT.height)
    seedTenant('acme')
    renderWithProviders(<PermissionsPage />, {
      operations: platformOperations(),
      language: 'en-US',
    })

    await screen.findAllByText('editor')
    const bindings = await screen.findByRole('heading', {
      name: enUS.permissions.bindings.title,
    })
    const catalog = screen.getByRole('heading', {
      name: enUS.permissions.catalog.title,
    })
    const top = bindings.getBoundingClientRect().top
    expect(top, `the bindings heading top was ${top}`).toBeLessThan(
      BINDINGS_TOP_LIMIT,
    )
    expect(catalog.getBoundingClientRect().top).toBeGreaterThan(top)
  })

  for (const mode of ['light', 'dark'] as const) {
    it(`aligns the first group heading with the search box in ${mode} mode`, async () => {
      await page.viewport(PLATFORM_VIEWPORT.width, PLATFORM_VIEWPORT.height)
      seedTenant('acme')
      renderWithProviders(<PermissionsPage />, {
        operations: platformOperations(),
        language: 'en-US',
        defaultMode: mode,
      })

      await screen.findAllByText('editor')
      const user = userEvent.setup()
      await user.click(
        await screen.findByRole('button', {
          name: enUS.permissions.catalog.expand,
        }),
      )
      const group = await screen.findByRole('heading', {
        name: enUS.permissions.catalog.group.authorization,
      })
      const search = screen.getByLabelText(enUS.permissions.catalog.search.label)
      const groupLeft = group.getBoundingClientRect().left
      const searchLeft = search.getBoundingClientRect().left
      expect(Math.abs(groupLeft - searchLeft)).toBeLessThanOrEqual(0.5)
    })
  }
})

describe('PermissionsPage row actions at the phone content width in Chromium', () => {
  // The shell's content column at a 390px viewport, inside 24px page margins.
  const PHONE_CONTENT_WIDTH = 342

  const BUILTIN_ROLE: AdminRole = {
    tenant: 'acme',
    role: 'tenant-admin',
    builtin: true,
    can_manage: true,
    description: 'Tenant administrator',
    permission_count: 10,
    member_count: 1,
    created_at: '2026-10-15T12:00:00Z',
  }

  function expectInsideTable(element: Element, what: string): void {
    const container = element.closest('.MuiTableContainer-root')
    if (container === null) {
      throw new Error(`${what} sits in no table container`)
    }
    const box = container.getBoundingClientRect()
    const rect = element.getBoundingClientRect()
    expect(rect.left, `${what} left edge`).toBeGreaterThanOrEqual(box.left - 1)
    expect(rect.right, `${what} right edge`).toBeLessThanOrEqual(box.right + 1)
  }

  for (const [language, copy] of [
    ['zh-CN', zhCN],
    ['en-US', enUS],
  ] as const) {
    it(`keeps the builtin note and the row actions inside their tables (${language})`, async () => {
      await page.viewport(390, 844)
      seedTenant('acme')
      const operations = createAdminOperations(
        makeAdminBackend({
          listTenants: () => Promise.resolve(TENANTS),
          listPermissions: () => Promise.resolve(PERMISSIONS),
          listRoles: () => Promise.resolve([BUILTIN_ROLE]),
          listGrants: () => Promise.resolve([]),
          listBindings: () =>
            Promise.resolve([{ ...BINDINGS[0]!, role: BUILTIN_ROLE.role }]),
        }),
      )
      renderWithProviders(
        <div style={{ width: PHONE_CONTENT_WIDTH }}>
          <PermissionsPage />
        </div>,
        { operations, language },
      )

      const view = await screen.findByRole('button', {
        name: copy.permissions.roles.viewGrantsAria.replace(
          '{{role}}',
          BUILTIN_ROLE.role,
        ),
      })
      const note = screen.getByText(copy.permissions.roles.builtinLocked)
      await waitFor(() =>
        expect(document.querySelector('[data-binding-unbind]')).not.toBeNull(),
      )
      await document.fonts.ready
      await waitFor(() => {
        expect(
          note.scrollWidth,
          'the builtin note overflows its own box',
        ).toBeLessThanOrEqual(note.clientWidth + 1)
        expectInsideTable(note, 'the builtin note')
        expectInsideTable(view, 'the view grants button')
        expectInsideTable(
          document.querySelector('[data-binding-unbind]')!,
          'the unbind button',
        )
      })
    })
  }
})

describe('PermissionsPage read-only grant table in Chromium', () => {
  // Narrow enough that the grant table scrolls on the capped permission code.
  const NARROW_CONTAINER_WIDTH = 160
  const READ_ONLY_ROLE: AdminRole = {
    ...ROLES[0]!,
    role: 'tenant-admin',
    builtin: true,
  }

  function nextFrame(): Promise<void> {
    return new Promise((resolve) => {
      requestAnimationFrame(() => resolve())
    })
  }

  it('leaves the permission column unpinned while a builtin role grant table scrolls', async () => {
    await page.viewport(390, 844)
    seedTenant('acme')
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.resolve(TENANTS),
        listPermissions: () => Promise.resolve(LONG_PERMISSIONS),
        listRoles: () => Promise.resolve([READ_ONLY_ROLE]),
        listGrants: () =>
          Promise.resolve([{ ...LONG_GRANTS[0]!, role: READ_ONLY_ROLE.role }]),
        listBindings: () => Promise.resolve([]),
      }),
    )
    renderWithProviders(
      <div style={{ width: NARROW_CONTAINER_WIDTH }}>
        <PermissionsPage />
      </div>,
      { operations, language: 'en-US' },
    )
    await userEvent.setup().click(
      await screen.findByRole('button', {
        name: enUS.permissions.roles.viewGrantsAria.replace(
          '{{role}}',
          READ_ONLY_ROLE.role,
        ),
      }),
    )
    await screen.findByText(enUS.permissions.grants.builtinReadOnly)
    const grants = screen.getByRole('region', {
      name: enUS.permissions.grants.title,
    })
    await within(grants).findByText(LONG_PERMISSION)
    await document.fonts.ready

    const permissionCell = () =>
      within(grants).getByText(LONG_PERMISSION).closest('td')!
    await waitFor(() => {
      const container = permissionCell().closest('.MuiTableContainer-root')!
      expect(
        container.scrollWidth,
        'the grant table scrolls at this width',
      ).toBeGreaterThan(container.clientWidth + 1)
    })
    await nextFrame()
    await nextFrame()
    expect(getComputedStyle(permissionCell()).position).not.toBe('sticky')
  })
})

describe('PermissionsPage inline forms in Chromium', () => {
  const FORMS = [
    {
      labels: [
        enUS.permissions.roles.create.roleLabel,
        enUS.permissions.roles.create.descriptionLabel,
      ],
      action: enUS.permissions.roles.create.submit,
    },
    {
      labels: [enUS.permissions.grants.permissionLabel],
      action: enUS.permissions.grants.add,
    },
    {
      labels: [
        enUS.permissions.bindings.accountLabel,
        enUS.permissions.bindings.roleLabel,
      ],
      action: enUS.permissions.bindings.bind,
    },
    {
      labels: [enUS.permissions.lookup.accountLabel],
      action: enUS.permissions.lookup.apply,
    },
  ]

  async function renderFormsAt(width: number, height: number) {
    await page.viewport(width, height)
    seedTenant('acme')
    renderWithProviders(<PermissionsPage />, {
      operations: platformOperations(),
      language: 'en-US',
    })
    await userEvent.setup().click(
      await screen.findByRole('button', {
        name: enUS.permissions.roles.manageGrantsAria.replace(
          '{{role}}',
          'editor',
        ),
      }),
    )
    await screen.findByLabelText(enUS.permissions.grants.permissionLabel)
    await document.fonts.ready
  }

  function actionOf(name: string): HTMLElement {
    return screen.getByRole('button', { name })
  }

  it('top-aligns the fields, centres the actions on them and keeps the labels on the outline at 1512×982', async () => {
    await renderFormsAt(1512, 982)
    for (const form of FORMS) {
      expectInputsTopAlignedPerLine(form.labels)
      expectActionCenteredOnInputs(form.labels, actionOf(form.action))
    }
    expectLabelsOnOutline([
      enUS.permissions.roles.create.roleLabel,
      enUS.permissions.roles.create.descriptionLabel,
      enUS.permissions.grants.permissionLabel,
      enUS.permissions.bindings.accountLabel,
      enUS.permissions.bindings.roleLabel,
      enUS.permissions.lookup.accountLabel,
    ])
  })

  it('gives each field a full line and puts each action below them at the right at 390×844', async () => {
    await renderFormsAt(390, 844)
    for (const form of FORMS) {
      expectStackedFilterRow(form.labels, actionOf(form.action))
      expectActionAtRowEnd(form.labels, actionOf(form.action))
    }
  })
})
