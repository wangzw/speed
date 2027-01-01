import { describe, expect, it, vi } from 'vitest'
import { act, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { orgCreateUiResources } from '@speed/org-create-ui'
import type { AdminCreateTenantInput } from './operations.js'
import { AdminProvider } from './AdminProvider.js'
import { takeLandingNotice } from './internal/landing-notice.js'
import { TenantCreatePage } from './TenantCreatePage.js'
import { renderWithProviders } from '../test-utils/render.js'
import {
  createAdminOperations,
  makeAdminBackend,
  tenantFixture,
} from '../test-utils/operations.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const orgZh = orgCreateUiResources['zh-CN'] as unknown as {
  readonly fields: {
    readonly id: string
    readonly name: string
    readonly displayName: string
    readonly description: string
    readonly contactEmail: string
    readonly website: string
  }
  readonly helpers: { readonly name: string }
  readonly validation: {
    readonly required: string
    readonly nameReserved: string
    readonly nameTaken: string
    readonly nameRetired: string
  }
  readonly submit: string
}

function text(
  template: string,
  values: Record<string, string>,
): string {
  return template.replace(/\{\{(\w+)\}\}/g, (match, key: string) =>
    values[key] ?? match,
  )
}

async function fill(
  user: ReturnType<typeof userEvent.setup>,
  overrides: Partial<Record<'name' | 'displayName' | 'description' | 'contactEmail' | 'website', string>> = {},
) {
  const values = {
    name: 'acme',
    displayName: 'Acme Ltd',
    description: 'A team',
    contactEmail: 'team@example.com',
    website: 'https://example.com',
    ...overrides,
  }
  for (const [field, value] of Object.entries(values)) {
    const label = orgZh.fields[field as keyof typeof orgZh.fields]
    const input = screen.getByRole('textbox', { name: label })
    await user.clear(input)
    if (value !== '') {
      await user.type(input, value)
    }
  }
}

describe('TenantCreatePage', () => {
  it('requires the display name before the write', async () => {
    const user = userEvent.setup()
    const createTenant = vi.fn()
    const operations = createAdminOperations(
      makeAdminBackend({ createTenant }),
    )
    renderWithProviders(<TenantCreatePage onCreated={vi.fn()} />, {
      operations,
    })

    await user.click(screen.getByRole('button', { name: zhCN.tenants.create.submit }))

    expect(createTenant).not.toHaveBeenCalled()
    expect(
      screen.getByRole('textbox', { name: orgZh.fields.displayName }),
    ).toHaveAccessibleDescription(orgZh.validation.required)
  })

  it('shows a reserved name in place before the first submit', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(<TenantCreatePage onCreated={vi.fn()} />, {
      operations,
    })

    await user.type(screen.getByRole('textbox', { name: orgZh.fields.name }), 'admin')

    expect(
      screen.getByRole('textbox', { name: orgZh.fields.name }),
    ).toHaveAccessibleDescription(orgZh.validation.nameReserved)
  })

  it('registers with every profile field and hands the tenant to the host', async () => {
    const user = userEvent.setup()
    let received: AdminCreateTenantInput | undefined
    const operations = createAdminOperations(
      makeAdminBackend({
        createTenant: (input) => {
          received = input
          return Promise.resolve(
            tenantFixture({
              name: input.name,
              display_name: input.displayName,
              description: input.description,
              contact_email: input.contactEmail,
              website: input.website,
              status: 'active',
            }),
          )
        },
      }),
    )
    const onCreated = vi.fn()
    renderWithProviders(<TenantCreatePage onCreated={onCreated} />, {
      operations,
    })

    await fill(user, {
      name: '  acme  ',
      displayName: '  Acme Ltd  ',
      description: '  A team  ',
    })
    await user.click(screen.getByRole('button', { name: zhCN.tenants.create.submit }))

    await waitFor(() => {
      expect(onCreated).toHaveBeenCalledTimes(1)
    })
    expect(received).toEqual({
      name: 'acme',
      displayName: 'Acme Ltd',
      description: 'A team',
      contactEmail: 'team@example.com',
      website: 'https://example.com',
    })
    expect(onCreated.mock.calls[0]?.[0]).toMatchObject({
      name: 'acme',
      display_name: 'Acme Ltd',
    })
    expect(takeLandingNotice('acme')).toBeNull()
  })

  it('shows the registration title only in the page header', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(<TenantCreatePage onCreated={vi.fn()} />, {
      operations,
    })
    expect(
      screen.getAllByRole('heading', { name: zhCN.tenants.create.title }),
    ).toHaveLength(1)
  })

  it('keeps the draft and renders the refusal at the bottom for other failures', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        createTenant: () =>
          Promise.reject({ status: 429, code: 'org.organization_limit' }),
      }),
    )
    renderWithProviders(<TenantCreatePage onCreated={vi.fn()} />, {
      operations,
    })

    await fill(user)
    await user.click(screen.getByRole('button', { name: zhCN.tenants.create.submit }))

    expect(
      await screen.findByText(zhCN.errors.org.organization_limit),
    ).toBeInTheDocument()
    expect(screen.getByRole('textbox', { name: orgZh.fields.name })).toHaveValue('acme')
    expect(screen.getByRole('textbox', { name: orgZh.fields.displayName })).toHaveValue(
      'Acme Ltd',
    )
  })

  it('puts a conflict with a deleted name on the name field and focuses it', async () => {
    const user = userEvent.setup()
    const getTenant = vi.fn(() =>
      Promise.resolve(
        tenantFixture({
          name: 'g4demo',
          display_name: '演示组织',
          status: 'deleted',
          deleted_at: '2026-12-01T00:00:00Z',
        }),
      ),
    )
    const operations = createAdminOperations(
      makeAdminBackend({
        createTenant: () =>
          Promise.reject({ status: 409, code: 'tenant.conflict' }),
        getTenant,
      }),
    )
    renderWithProviders(<TenantCreatePage onCreated={vi.fn()} />, {
      operations,
    })

    await fill(user, { name: 'g4demo', displayName: '演示组织' })
    await user.click(screen.getByRole('button', { name: zhCN.tenants.create.submit }))

    const name = screen.getByRole('textbox', { name: orgZh.fields.name })
    await waitFor(() => {
      expect(name).toHaveAttribute('aria-invalid', 'true')
    })
    expect(name).toHaveAccessibleDescription(orgZh.validation.nameRetired)
    await waitFor(() => expect(name).toHaveFocus())
    expect(getTenant).toHaveBeenCalledWith({ name: 'g4demo' })
    expect(screen.queryByText(zhCN.errors.tenant.conflict)).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('puts a conflict with a live name on the name field as taken', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        createTenant: () =>
          Promise.reject({ status: 409, code: 'tenant.conflict' }),
      }),
    )
    renderWithProviders(<TenantCreatePage onCreated={vi.fn()} />, {
      operations,
    })

    await fill(user)
    await user.click(screen.getByRole('button', { name: zhCN.tenants.create.submit }))

    const name = screen.getByRole('textbox', { name: orgZh.fields.name })
    await waitFor(() => {
      expect(name).toHaveAttribute('aria-invalid', 'true')
    })
    expect(name).toHaveAccessibleDescription(orgZh.validation.nameTaken)
    await waitFor(() => expect(name).toHaveFocus())
    expect(screen.queryByText(zhCN.errors.tenant.conflict)).toBeNull()
  })

  it('treats a forbidden roster read as a taken name', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        createTenant: () =>
          Promise.reject({ status: 409, code: 'tenant.conflict' }),
        getTenant: () =>
          Promise.reject({ status: 403, code: 'client.http.403' }),
      }),
    )
    renderWithProviders(<TenantCreatePage onCreated={vi.fn()} />, {
      operations,
    })

    await fill(user)
    await user.click(screen.getByRole('button', { name: zhCN.tenants.create.submit }))

    const name = screen.getByRole('textbox', { name: orgZh.fields.name })
    await waitFor(() => {
      expect(name).toHaveAttribute('aria-invalid', 'true')
    })
    expect(name).toHaveAccessibleDescription(orgZh.validation.nameTaken)
  })

  it('clears the name conflict when the name is edited', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        createTenant: () =>
          Promise.reject({ status: 409, code: 'tenant.conflict' }),
      }),
    )
    renderWithProviders(<TenantCreatePage onCreated={vi.fn()} />, {
      operations,
    })

    await fill(user)
    await user.click(screen.getByRole('button', { name: zhCN.tenants.create.submit }))
    const name = screen.getByRole('textbox', { name: orgZh.fields.name })
    await waitFor(() => {
      expect(name).toHaveAttribute('aria-invalid', 'true')
    })

    await user.type(name, 'x')
    await waitFor(() => {
      expect(name).not.toHaveAttribute('aria-invalid', 'true')
    })
    expect(name).toHaveAccessibleDescription(orgZh.helpers.name)
  })

  it('writes the landing notice and navigates to the new tenant', async () => {
    const user = userEvent.setup()
    const onNavigate = vi.fn()
    const operations = createAdminOperations(
      makeAdminBackend({
        createTenant: (input) =>
          Promise.resolve(
            tenantFixture({
              name: input.name,
              display_name: input.displayName,
              status: 'active',
            }),
          ),
      }),
    )
    renderWithProviders(
      <AdminProvider hasFeature={() => true} onNavigate={onNavigate}>
        <TenantCreatePage basePath="/admin/tenants" />
      </AdminProvider>,
      { operations },
    )

    await fill(user, { name: 'newco', displayName: 'New Co' })
    await user.click(screen.getByRole('button', { name: zhCN.tenants.create.submit }))

    await waitFor(() => {
      expect(onNavigate).toHaveBeenCalledWith('/admin/tenants/newco')
    })
    expect(takeLandingNotice('newco')).toBe(
      text(zhCN.tenants.registered, { name: 'New Co' }),
    )
    expect(takeLandingNotice('newco')).toBeNull()
  })

  it('passes blank optional profile fields through to the operation', async () => {
    const user = userEvent.setup()
    let received: AdminCreateTenantInput | undefined
    const operations = createAdminOperations(
      makeAdminBackend({
        createTenant: (input) => {
          received = input
          return Promise.resolve(
            tenantFixture({
              name: input.name,
              display_name: input.displayName,
            }),
          )
        },
      }),
    )
    renderWithProviders(<TenantCreatePage onCreated={vi.fn()} />, {
      operations,
    })

    await fill(user, { description: '', contactEmail: '', website: '' })
    await user.click(screen.getByRole('button', { name: zhCN.tenants.create.submit }))

    await waitFor(() => {
      expect(received).toBeDefined()
    })
    expect(received?.description).toBe('')
    expect(received?.contactEmail).toBe('')
    expect(received?.website).toBe('')
  })

  it.each([
    { initiator: 'Enter in the name field', route: 'enter' as const },
    { initiator: 'the submit control', route: 'click' as const },
  ])(
    'keeps focus on the initiating control when $initiator starts the registration, in flight and after refusal',
    async ({ route }) => {
      const user = userEvent.setup()
      let rejectWrite: (error: unknown) => void = () => undefined
      const createTenant = vi.fn(
        () =>
          new Promise<never>((_resolve, reject) => {
            rejectWrite = reject
          }),
      )
      const operations = createAdminOperations(
        makeAdminBackend({ createTenant }),
      )
      renderWithProviders(<TenantCreatePage onCreated={vi.fn()} />, {
        operations,
      })

      await fill(user)
      const name = screen.getByRole('textbox', { name: orgZh.fields.name })
      const submit = screen.getByRole('button', {
        name: zhCN.tenants.create.submit,
      })

      let initiating: HTMLElement
      if (route === 'enter') {
        await user.click(name)
        await user.keyboard('{Enter}')
        initiating = name
      } else {
        await user.click(submit)
        initiating = submit
      }
      await waitFor(() => expect(createTenant).toHaveBeenCalledTimes(1))

      await waitFor(() =>
        expect(submit).toHaveAttribute('aria-busy', 'true'),
      )
      expect(name).toHaveAttribute('readonly')
      expect(initiating).toHaveFocus()

      await act(async () => {
        rejectWrite({ status: 429, code: 'org.organization_limit' })
      })
      expect(
        await screen.findByText(zhCN.errors.org.organization_limit),
      ).toBeInTheDocument()
      expect(submit).not.toHaveAttribute('aria-busy')
      expect(name).not.toHaveAttribute('readonly')
      expect(initiating).toHaveFocus()
    },
  )
})
