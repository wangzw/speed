import { beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { orgCreateUiResources } from '@speed/org-create-ui'
import {
  getCurrentTenant,
  setCurrentTenant,
  setTenantNames,
} from '../chrome.js'
import demoEnUS from '../locales/en-US.json' with { type: 'json' }
import { clearSelfTenants } from '../tenant-self.js'
import { renderDemoApp } from '../test-utils/render.js'
import {
  authenticatedSnapshot,
  createTestSession,
  readyFeatures,
} from '../test-utils/session.js'

const orgEn = orgCreateUiResources['en-US'] as unknown as {
  readonly page: { readonly title: string }
  readonly fields: {
    readonly name: string
    readonly displayName: string
  }
  readonly submit: string
}

const CREATED_NAME = 'E2E Team'

beforeEach(() => {
  window.history.replaceState({}, '', '/organizations/new')
  clearSelfTenants()
  setCurrentTenant(null)
  setTenantNames(new Map())
})

function bindBackend(options: { readonly username?: string } = {}): void {
  let tenants: { name: string; display_name: string; kind: string }[] = [
    { name: 'tester', display_name: '', kind: 'personal' },
  ]
  bindRequestFn(<T,>(path: string, requestOptions?: { method?: string }) => {
    const method = requestOptions?.method ?? 'GET'
    if (path === '/api/v1/auth/me/tenants') {
      return Promise.resolve({ tenants } as T)
    }
    if (path === '/api/v1/auth/me') {
      return Promise.resolve({
        identifiers:
          options.username === undefined
            ? []
            : [{ kind: 'username', value: options.username }],
      } as T)
    }
    if (path === '/api/v1/orgs' && method === 'POST') {
      tenants = [
        ...tenants,
        { name: 'team', display_name: CREATED_NAME, kind: 'business' },
      ]
      return Promise.resolve({
        tenant: {
          name: 'team',
          display_name: CREATED_NAME,
          description: '',
          status: 'active',
        },
      } as T)
    }
    if (path === '/api/v1/authz/me/permissions') {
      return Promise.resolve({
        platform: [],
        tenant: ['tenant.profile.read'],
      } as T)
    }
    return Promise.reject(new Error(`unexpected request: ${path}`))
  })
}

function sessionFor(displayName: string) {
  const snapshot = authenticatedSnapshot({
    features: readyFeatures('org.create', 'tenant.profile'),
  })
  if (snapshot.state !== 'authenticated' || snapshot.principal === null) {
    throw new Error('the test snapshot is authenticated')
  }
  return createTestSession({
    ...snapshot,
    principal: { ...snapshot.principal, display_name: displayName },
  })
}

async function createOrganization(
  user: ReturnType<typeof userEvent.setup>,
): Promise<void> {
  await user.type(await screen.findByRole('textbox', { name: orgEn.fields.name }), 'team')
  await user.type(
    screen.getByRole('textbox', { name: orgEn.fields.displayName }),
    CREATED_NAME,
  )
  await user.click(screen.getByRole('button', { name: orgEn.submit }))
  await waitFor(() => {
    expect(window.location.pathname).toBe('/organization/admin/profile')
  })
}

const confirmationText = demoEnUS.organization.created.replace(
  '{{name}}',
  CREATED_NAME,
)

describe('the self-service creation page breadcrumbs', () => {
  it('shows the account display name, then the creation label, as plain text', async () => {
    bindBackend()
    renderDemoApp({ session: sessionFor('Ada Lovelace') })

    const trail = await screen.findByRole('navigation', {
      name: 'Breadcrumb',
    })
    expect(within(trail).getByText('Ada Lovelace')).toBeInTheDocument()
    expect(
      within(trail).getByText(demoEnUS.organization.create),
    ).toBeInTheDocument()
    expect(within(trail).queryByRole('link')).not.toBeInTheDocument()
  })

  it('falls back to the username when the account has no display name', async () => {
    bindBackend({ username: 'ada' })
    renderDemoApp({ session: sessionFor('') })

    const trail = await screen.findByRole('navigation', {
      name: 'Breadcrumb',
    })
    expect(await within(trail).findByText('ada')).toBeInTheDocument()
    expect(
      within(trail).getByText(demoEnUS.organization.create),
    ).toBeInTheDocument()
  })
})

describe('the creation confirmation on the organization profile', () => {
  it('names the new organization, takes focus, and goes away once dismissed or left', async () => {
    const user = userEvent.setup()
    bindBackend()
    renderDemoApp({ session: sessionFor('Ada Lovelace') })

    await createOrganization(user)
    expect(getCurrentTenant()).toBe('team')

    const confirmation = await within(screen.getByRole('main')).findByText(
      confirmationText,
    )
    expect(confirmation).toBeInTheDocument()
    await waitFor(() =>
      expect(document.activeElement).toHaveTextContent(confirmationText),
    )

    await user.click(
      screen.getByRole('button', { name: demoEnUS.home.notice.dismiss }),
    )
    expect(screen.queryByText(confirmationText)).not.toBeInTheDocument()
  })

  it('does not come back on returning to the profile page', async () => {
    const user = userEvent.setup()
    bindBackend()
    renderDemoApp({ session: sessionFor('Ada Lovelace') })

    await createOrganization(user)
    await within(screen.getByRole('main')).findByText(confirmationText)

    await user.click(screen.getByRole('link', { name: demoEnUS.admin.backToApp }))
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.home.heading,
      }),
    ).toBeInTheDocument()
    expect(screen.queryByText(confirmationText)).not.toBeInTheDocument()

    window.history.back()
    await waitFor(() => {
      expect(window.location.pathname).toBe('/organization/admin/profile')
    })
    await screen.findByRole('main')
    expect(screen.queryByText(confirmationText)).not.toBeInTheDocument()
  })
})
