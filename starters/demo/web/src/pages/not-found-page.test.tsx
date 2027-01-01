import { screen } from '@testing-library/react'
import { beforeEach, describe, expect, it } from 'vitest'
import demoEnUS from '../locales/en-US.json' with { type: 'json' }
import { renderDemoApp } from '../test-utils/render.js'
import {
  authenticatedSnapshot,
  createTestSession,
} from '../test-utils/session.js'

const OUTLINED_CARD = '.MuiCard-root.MuiPaper-outlined'

beforeEach(() => {
  window.history.replaceState({}, '', '/')
})

describe('NotFoundPage', () => {
  it('sets the one page heading, the explanation and the way home inside an outlined card', async () => {
    window.history.replaceState({}, '', '/no-such-page')
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    const heading = await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.notFound.heading,
    })
    expect(screen.getAllByRole('heading', { level: 1 })).toHaveLength(1)
    const card = heading.closest(OUTLINED_CARD)
    expect(card, 'outlined card around the page heading').not.toBeNull()

    const link = screen.getByRole('link', { name: demoEnUS.notFound.home })
    expect(link).toHaveAttribute('href', '/')
    expect(link.closest(OUTLINED_CARD)).toBe(card)
    expect(screen.getByText(demoEnUS.notFound.body).closest(OUTLINED_CARD)).toBe(
      card,
    )
    expect(
      screen
        .getByText(demoEnUS.notFound.path.replace('{{path}}', '/no-such-page'))
        .closest(OUTLINED_CARD),
    ).toBe(card)
  })
})
