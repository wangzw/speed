import { beforeEach, describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { createBackend } from '../a11y/backends.js'
import demoEnUS from '../locales/en-US.json' with { type: 'json' }
import { emittedStyleText } from '../test-utils/emitted-css.js'
import { renderDemoApp } from '../test-utils/render.js'

const PATH = '/no-such-page/abc?x=1'

/** The declarations of the element's own top-level emotion rules, joined with `;`. */
function ownDeclarationsOf(element: Element): string {
  const css = emittedStyleText()
  return Array.from(element.classList)
    .filter((name) => name.startsWith('css-'))
    .map((name) => {
      const rule = new RegExp(`(?:^|[}\\s])\\.${name}\\{([^}]*)\\}`)
      return rule.exec(css)?.[1] ?? ''
    })
    .join(';')
}

beforeEach(() => {
  window.history.replaceState({}, '', PATH)
  bindRequestFn(createBackend('data'))
})

describe('the signed-out not-found page', () => {
  it('centres the requested address like the heading and explanation above it', async () => {
    renderDemoApp()

    await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.notFound.heading,
    })
    const address = screen.getByText(
      demoEnUS.notFound.path.replace('{{path}}', PATH),
    )
    expect(ownDeclarationsOf(address)).toContain('text-align:center')
  })
})
