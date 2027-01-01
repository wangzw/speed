import { describe, expect, it, vi } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { OrganizationCreatePage } from './OrganizationCreatePage.js'
import type { CreatedOrganization } from './validation.js'
import { renderWithProviders } from '../test-utils/render.js'
import enUS from './locales/en-US.json' with { type: 'json' }

const CREATED: CreatedOrganization = {
  name: 'acme',
  displayName: 'Acme Ltd',
  description: 'A team',
}

const SUCCESS_HREF = '/organization/admin/profile'

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

async function fillForm(
  user: ReturnType<typeof userEvent.setup>,
  displayName: string = 'Acme Ltd',
  description: string = 'A team',
) {
  await user.type(screen.getByRole('textbox', { name: enUS.fields.name }), 'acme')
  await user.type(screen.getByRole('textbox', { name: enUS.fields.displayName }), displayName)
  if (description !== '') {
    await user.type(screen.getByLabelText(enUS.fields.description), description)
  }
}

function submit(user: ReturnType<typeof userEvent.setup>) {
  return user.click(screen.getByRole('button', { name: enUS.submit }))
}

function page(
  createOrganization: (input: unknown) => Promise<CreatedOrganization>,
  onCreated: (created: CreatedOrganization) => Promise<void>,
  onNavigate = vi.fn(),
  breadcrumbs?: readonly { readonly label: string }[],
) {
  renderWithProviders(
    <OrganizationCreatePage
      createOrganization={createOrganization as never}
      onCreated={onCreated}
      successHref={SUCCESS_HREF}
      onNavigate={onNavigate}
      breadcrumbs={breadcrumbs}
    />,
    { language: 'en-US' },
  )
  return onNavigate
}

describe('OrganizationCreatePage', () => {
  it('blocks the write until the name and display name are valid', async () => {
    const user = userEvent.setup()
    const createOrganization = vi.fn()
    const onCreated = vi.fn()
    page(createOrganization, onCreated)

    await submit(user)

    expect(createOrganization).not.toHaveBeenCalled()
    expect(screen.getByRole('textbox', { name: enUS.fields.name })).toHaveAccessibleDescription(
      enUS.validation.required,
    )
    expect(
      screen.getByRole('textbox', { name: enUS.fields.displayName }),
    ).toHaveAccessibleDescription(enUS.validation.required)
  })

  it('shows a reserved name in place before the first submit', async () => {
    const user = userEvent.setup()
    const createOrganization = vi.fn()
    const onCreated = vi.fn()
    page(createOrganization, onCreated)

    await user.type(screen.getByRole('textbox', { name: enUS.fields.name }), 'admin')

    expect(
      screen.getByRole('textbox', { name: enUS.fields.name }),
    ).toHaveAccessibleDescription(enUS.validation.nameReserved)
    await submit(user)
    expect(createOrganization).not.toHaveBeenCalled()
  })

  it('creates with the trimmed values, hands over, then navigates', async () => {
    const user = userEvent.setup()
    const createOrganization = vi.fn(async () => CREATED)
    const onCreated = vi.fn(async () => undefined)
    const onNavigate = page(createOrganization, onCreated)

    await fillForm(user, '  Acme Ltd  ', 'A team')
    await submit(user)

    await waitFor(() => {
      expect(createOrganization).toHaveBeenCalledWith({
        name: 'acme',
        displayName: 'Acme Ltd',
        description: 'A team',
      })
    })
    expect(onCreated).toHaveBeenCalledWith(CREATED)
    await waitFor(() => {
      expect(onNavigate).toHaveBeenCalledWith(SUCCESS_HREF)
    })
  })

  it('shows the entering state while the hand-over runs', async () => {
    const user = userEvent.setup()
    const createOrganization = vi.fn(async () => CREATED)
    const enter = deferred<void>()
    const onCreated = vi.fn(() => enter.promise)
    const onNavigate = page(createOrganization, onCreated)

    await fillForm(user)
    await submit(user)

    expect(await screen.findByText(enUS.switching.title)).toBeInTheDocument()
    const submitControl = screen.getByRole('button', { name: enUS.submit })
    expect(submitControl).toHaveAttribute('aria-disabled', 'true')
    expect(submitControl).not.toHaveAttribute('aria-busy')
    expect(submitControl).toHaveAccessibleDescription('')
    expect(screen.getByRole('textbox', { name: enUS.fields.name })).toHaveAttribute('readonly')
    expect(onNavigate).not.toHaveBeenCalled()

    enter.resolve()
    await waitFor(() => {
      expect(onNavigate).toHaveBeenCalledWith(SUCCESS_HREF)
    })
  })

  it('keeps the draft and shows a refused creation through the resolver', async () => {
    const user = userEvent.setup()
    const createOrganization = vi.fn(async () => {
      throw { code: 'authn.contact_required' }
    })
    const onCreated = vi.fn()
    page(createOrganization, onCreated)

    await fillForm(user)
    await submit(user)

    expect(
      await screen.findByText(/Verify your email address/),
    ).toBeInTheDocument()
    expect(onCreated).not.toHaveBeenCalled()
    expect(screen.getByRole('textbox', { name: enUS.fields.name })).toHaveValue('acme')
    expect(screen.getByRole('textbox', { name: enUS.fields.displayName })).toHaveValue(
      'Acme Ltd',
    )
  })

  it('names the stated wait on a throttled creation', async () => {
    const user = userEvent.setup()
    const createOrganization = vi.fn(async () => {
      throw { code: 'org.rate_limited', retryAfterMs: 45_000 }
    })
    page(createOrganization, vi.fn())

    await fillForm(user)
    await submit(user)

    expect(
      await screen.findByRole('alert'),
    ).toHaveTextContent(
      'Too many organization creations. Try again in 45 seconds.',
    )
  })

  it('retries only the hand-over after a failed enter, never the write', async () => {
    const user = userEvent.setup()
    const createOrganization = vi.fn(async () => CREATED)
    const onCreated = vi
      .fn()
      .mockRejectedValueOnce({ code: 'client.network' })
      .mockResolvedValueOnce(undefined)
    const onNavigate = page(createOrganization, onCreated)

    await fillForm(user)
    await submit(user)

    expect(await screen.findByText(enUS.switching.failedTitle)).toBeInTheDocument()
    expect(screen.getByText(enUS.switching.failedDescription)).toBeInTheDocument()
    expect(createOrganization).toHaveBeenCalledTimes(1)

    await user.click(
      screen.getByRole('button', { name: enUS.switching.retry }),
    )

    await waitFor(() => {
      expect(onCreated).toHaveBeenCalledTimes(2)
      expect(onNavigate).toHaveBeenCalledWith(SUCCESS_HREF)
    })
    expect(createOrganization).toHaveBeenCalledTimes(1)
    expect(onCreated).toHaveBeenLastCalledWith(CREATED)
  })

  it('frames the page with the title as its h1 and no breadcrumb by default', () => {
    page(vi.fn(), vi.fn())

    expect(
      screen.getByRole('heading', { level: 1, name: enUS.page.title }),
    ).toBeInTheDocument()
    expect(screen.queryByRole('navigation')).not.toBeInTheDocument()
  })

  it('renders the breadcrumb trail the host supplies', () => {
    page(vi.fn(), vi.fn(), vi.fn(), [
      { label: 'Ada' },
      { label: 'Create organization' },
    ])

    const trail = screen.getByRole('navigation')
    expect(trail).toHaveTextContent('Ada')
    expect(trail).toHaveTextContent('Create organization')
  })

  it('reports a taken name on the name field and focuses it', async () => {
    const user = userEvent.setup()
    const createOrganization = vi.fn(async () => {
      throw { code: 'org.identifier_unavailable' }
    })
    page(createOrganization, vi.fn())

    await fillForm(user)
    await submit(user)

    const name = screen.getByRole('textbox', { name: enUS.fields.name })
    await waitFor(() => {
      expect(name).toHaveAttribute('aria-invalid', 'true')
    })
    expect(name).toHaveAccessibleDescription(enUS.validation.nameTaken)
    expect(name).toHaveFocus()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('clears the taken-name error when the name changes', async () => {
    const user = userEvent.setup()
    const createOrganization = vi.fn(async () => {
      throw { code: 'org.identifier_unavailable' }
    })
    page(createOrganization, vi.fn())

    await fillForm(user)
    await submit(user)
    await screen.findByText(enUS.validation.nameTaken)

    await user.type(screen.getByRole('textbox', { name: enUS.fields.name }), '2')

    expect(screen.queryByText(enUS.validation.nameTaken)).not.toBeInTheDocument()
  })

  it('shows only the shape error after a taken name is edited into a bad one', async () => {
    const user = userEvent.setup()
    const createOrganization = vi.fn(async () => {
      throw { code: 'org.identifier_unavailable' }
    })
    page(createOrganization, vi.fn())

    await fillForm(user)
    await submit(user)
    await screen.findByText(enUS.validation.nameTaken)

    const name = screen.getByRole('textbox', { name: enUS.fields.name })
    await user.clear(name)
    await user.type(name, 'G2')
    await submit(user)

    expect(name).toHaveAccessibleDescription(enUS.validation.nameShape)
    expect(screen.queryByText(enUS.validation.nameTaken)).not.toBeInTheDocument()
  })

  it('drops a form-level refusal when the next submit is rejected by validation', async () => {
    const user = userEvent.setup()
    const createOrganization = vi.fn(async () => {
      throw { code: 'org.rate_limited' }
    })
    page(createOrganization, vi.fn())

    await fillForm(user)
    await submit(user)
    expect(await screen.findByRole('alert')).toBeInTheDocument()

    const name = screen.getByRole('textbox', { name: enUS.fields.name })
    await user.clear(name)
    await user.type(name, 'G2')
    await submit(user)

    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('focuses the name field when an empty form is submitted', async () => {
    const user = userEvent.setup()
    page(vi.fn(), vi.fn())

    await submit(user)

    await waitFor(() => {
      expect(screen.getByRole('textbox', { name: enUS.fields.name })).toHaveFocus()
    })
  })

  it('focuses the display name when only it is invalid', async () => {
    const user = userEvent.setup()
    page(vi.fn(), vi.fn())

    await user.type(screen.getByRole('textbox', { name: enUS.fields.name }), 'acme')
    await submit(user)

    await waitFor(() => {
      expect(screen.getByRole('textbox', { name: enUS.fields.displayName })).toHaveFocus()
    })
  })

  it('leaves focus on the submit control for a form-level refusal', async () => {
    const user = userEvent.setup()
    const createOrganization = vi.fn(async () => {
      throw { code: 'authn.contact_required' }
    })
    page(createOrganization, vi.fn())

    await fillForm(user)
    await submit(user)
    await screen.findByRole('alert')

    expect(screen.getByRole('button', { name: enUS.submit })).toHaveFocus()
  })
})
