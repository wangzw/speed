
import { createRef } from 'react'
import { describe, expect, it } from 'vitest'
import { within } from '@testing-library/react'
import { cardClasses } from '@mui/material/Card'
import { emittedStyleText } from '@speed/test-utils/emitted-css'
import { renderWithProviders } from '../../test-utils/render.js'
import { expectNoAxeViolations } from '../../test-utils/axe.js'
import { createAppTheme } from '../theme/createAppTheme.js'
import { SectionCard, SectionSurfaceProvider } from './SectionCard.js'

const { breakpoints } = createAppTheme().theme
const FROM_XS = breakpoints.up('xs')
const FROM_SM = breakpoints.up('sm')

/** The declarations of the element's own emotion rule, or of its rule under `media`. */
function ruleOf(element: Element, media?: string): string {
  const css = emittedStyleText()
  return Array.from(element.classList)
    .filter((name) => name.startsWith('css-'))
    .map((name) => {
      const selector = `\\.${name}\\{([^}]*)\\}`
      const pattern =
        media === undefined
          ? new RegExp(selector)
          : new RegExp(`${media.replace(/[()]/g, '\\$&')}\\{${selector}`)
      return pattern.exec(css)?.[1] ?? ''
    })
    .join(';')
}

describe('SectionCard', () => {
  it('renders the title as an h2 heading and names the section with it', () => {
    const { getByRole } = renderWithProviders(
      <SectionCard title="Billing">Content</SectionCard>,
    )
    const heading = getByRole('heading', { level: 2 })
    expect(heading).toHaveTextContent('Billing')
    const section = getByRole('region', { name: 'Billing' })
    expect(section).toHaveAttribute('aria-labelledby', heading.id)
  })

  it('renders the title at the requested heading level', () => {
    const { getByRole } = renderWithProviders(
      <SectionCard title="Billing" headingLevel="h4">
        Content
      </SectionCard>,
    )
    expect(getByRole('heading', { level: 4 })).toHaveTextContent('Billing')
  })

  it('renders no heading block and no aria-labelledby without a title', () => {
    const { container, queryByRole } = renderWithProviders(
      <SectionCard>Content</SectionCard>,
    )
    expect(queryByRole('heading')).not.toBeInTheDocument()
    const section = container.querySelector('section')
    expect(section).not.toBeNull()
    expect(section).not.toHaveAttribute('aria-labelledby')
  })

  it('renders the description and actions inside the heading block', () => {
    const { getByRole, getByText } = renderWithProviders(
      <SectionCard
        title="Members"
        description="Everyone with access to this workspace."
        actions={<button type="button">Invite</button>}
      >
        Content
      </SectionCard>,
    )
    expect(getByText('Everyone with access to this workspace.')).toBeInTheDocument()
    expect(getByRole('button', { name: 'Invite' })).toBeInTheDocument()
  })

  it('pads the content area by default', () => {
    const { getByText } = renderWithProviders(
      <SectionCard title="Billing">Body</SectionCard>,
    )
    expect(getByText('Body')).toHaveStyle({ padding: '24px' })
  })

  it('removes the content padding for a flush child and keeps the surface', () => {
    const { container, getByText } = renderWithProviders(
      <SectionCard title="Billing" flushContent>
        Body
      </SectionCard>,
    )
    expect(getByText('Body')).not.toHaveStyle({ padding: '24px' })
    expect(container.querySelector('section')).toHaveClass(cardClasses.root)
  })

  it('keeps the icon on the title line below sm and gives the description, actions and content the full width', () => {
    const { getByRole, getByText } = renderWithProviders(
      <SectionCard
        title="Billing"
        icon={<span>i</span>}
        description="Plans and invoices."
        actions={<button type="button">Edit</button>}
      >
        Body
      </SectionCard>,
    )
    const heading = getByRole('heading', { name: 'Billing' })
    const block = heading.parentElement
    if (block === null) throw new Error('the heading block is missing')
    expect(/grid-template-areas:([^;]*)/.exec(ruleOf(block, FROM_XS))?.[1]).toBe(
      '"icon title" "description description" "actions actions"',
    )
    expect(/grid-template-areas:([^;]*)/.exec(ruleOf(block, FROM_SM))?.[1]).toBe(
      '"icon title actions" "icon description actions"',
    )
    expect(ruleOf(heading)).toContain('grid-area:title')
    expect(ruleOf(getByText('Plans and invoices.'))).toContain(
      'grid-area:description',
    )
    // jsdom matches media queries against its 1024px window, so the rules are read as text.
    const body = getByText('Body')
    expect(ruleOf(body)).toContain('padding:24px')
    expect(ruleOf(body)).not.toContain('padding-left')
    expect(ruleOf(body, FROM_XS)).not.toContain('padding-left')
  })

  it('aligns the content with the icon rail from sm unless contentAligned is false', () => {
    const aligned = renderWithProviders(
      <SectionCard title="Billing" icon={<span>i</span>}>
        Body
      </SectionCard>,
    )
    expect(
      ruleOf(within(aligned.container).getByText('Body'), FROM_SM),
    ).toMatch(/padding-left:calc\(2rem \+ /)

    const fullWidth = renderWithProviders(
      <SectionCard title="Billing" icon={<span>i</span>} contentAligned={false}>
        Body
      </SectionCard>,
    )
    const fullBody = within(fullWidth.container).getByText('Body')
    expect(fullBody).toHaveStyle({ paddingLeft: '24px' })
    expect(ruleOf(fullBody, FROM_SM)).not.toContain('padding-left')
  })

  it('forwards sx to the card root', () => {
    const { container } = renderWithProviders(
      <SectionCard title="Billing" sx={{ mt: 4 }}>
        Body
      </SectionCard>,
    )
    expect(container.querySelector('section')).toHaveStyle({ marginTop: '32px' })
  })

  it('renders the surface as a section carrying the card root class', () => {
    const { container } = renderWithProviders(
      <SectionCard title="Billing">Body</SectionCard>,
    )
    const section = container.querySelector('section')
    expect(section).toHaveClass(cardClasses.root)
  })

  it('forwards className and ref to the card root alongside sx', () => {
    const ref = createRef<HTMLElement>()
    const { container } = renderWithProviders(
      <SectionCard
        ref={ref}
        title="Billing"
        className="host-card"
        sx={{ mt: 4 }}
      >
        Body
      </SectionCard>,
    )
    const section = container.querySelector('section')
    expect(section).toBe(ref.current)
    expect(section).toHaveClass('host-card')
    expect(section).toHaveStyle({ marginTop: '32px' })
  })

  it('keeps the card surface, the heading and the region without a provider', () => {
    const { container, getByRole } = renderWithProviders(
      <SectionCard title="Billing">Content</SectionCard>,
    )
    const section = container.querySelector('section')
    expect(section).toHaveClass(cardClasses.root)
    const heading = getByRole('heading', { level: 2 })
    expect(heading).toHaveTextContent('Billing')
    expect(getByRole('region', { name: 'Billing' })).toBe(section)
  })

  it('renders the actions and the children but drops the description and the heading on a plain surface', () => {
    const { container, getByText, getByRole, queryByRole, queryByText } = renderWithProviders(
      <SectionSurfaceProvider value="plain">
        <SectionCard
          title="Billing"
          description="How this workspace pays."
          actions={<button type="button">Invite</button>}
        >
          Content
        </SectionCard>
      </SectionSurfaceProvider>,
    )
    const section = container.querySelector('section')
    expect(section).not.toBeNull()
    expect(section).not.toHaveClass(cardClasses.root)
    expect(section).not.toHaveAttribute('aria-labelledby')
    expect(queryByRole('heading')).not.toBeInTheDocument()
    expect(getByRole('region', { name: 'Billing' })).toBe(section)
    expect(getByRole('button', { name: 'Invite' })).toBeInTheDocument()
    expect(queryByText('How this workspace pays.')).not.toBeInTheDocument()
    expect(getByText('Content')).toBeInTheDocument()
    expect(section).toContainElement(getByText('Content'))
  })

  it('leaves a card outside a nested plain provider with its own surface', () => {
    const { container, getByRole, getByText, queryByRole } = renderWithProviders(
      <SectionSurfaceProvider value="card">
        <SectionCard title="Outer">
          <SectionSurfaceProvider value="plain">
            <SectionCard title="Inner">Inner content</SectionCard>
          </SectionSurfaceProvider>
        </SectionCard>
      </SectionSurfaceProvider>,
    )
    expect(container.querySelectorAll(`.${cardClasses.root}`)).toHaveLength(1)
    expect(getByRole('region', { name: 'Outer' })).toBeInTheDocument()
    expect(queryByRole('heading', { name: 'Inner' })).not.toBeInTheDocument()
    expect(getByText('Inner content')).toBeInTheDocument()
  })

  it('passes axe over a titled card', async () => {
    renderWithProviders(
      <div>
        <h1>Page title</h1>
        <SectionCard
          title="Members"
          description="Everyone with access to this workspace."
          actions={<button type="button">Invite</button>}
        >
          Content
        </SectionCard>
      </div>,
    )
    await expectNoAxeViolations()
  })
})
