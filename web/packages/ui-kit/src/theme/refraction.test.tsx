import { afterEach, describe, expect, it } from 'vitest'
import { waitFor } from '@testing-library/react'
import type { TokensOverride } from '@speed/tokens'
import { renderWithProviders } from '../../test-utils/render.js'

const REFRACTING: TokensOverride = {
  surface: {
    container: { backdropFilter: 'blur(8px)', refraction: 6 },
    overlay: { backdropFilter: 'blur(12px)', refraction: 6 },
    header: { backdropFilter: 'blur(4px)', refraction: 3 },
  },
}

function reportBrands(brands: readonly string[]): void {
  Object.defineProperty(navigator, 'userAgentData', {
    configurable: true,
    value: { brands: brands.map((brand) => ({ brand, version: '1' })) },
  })
}

afterEach(() => {
  Reflect.deleteProperty(navigator, 'userAgentData')
})

describe('edge refraction filters', () => {
  it('renders one displacement filter per strength where the browser reports Chromium', async () => {
    reportBrands(['Chromium', 'Google Chrome'])
    renderWithProviders(<p>page</p>, { projectTokens: REFRACTING })
    await waitFor(() => expect(document.querySelectorAll('filter')).toHaveLength(2))
    const six = document.getElementById('speed-refraction-6')
    expect(six?.getAttribute('color-interpolation-filters')).toBe('sRGB')
    expect(six?.getElementsByTagName('feDisplacementMap')[0]?.getAttribute('scale')).toBe('12')
    expect(six?.getElementsByTagName('feImage')).toHaveLength(2)
    expect(document.getElementById('speed-refraction-3')).not.toBeNull()
    expect(six?.closest('svg')).toHaveAttribute('aria-hidden', 'true')
  })

  it('renders none where the browser reports no Chromium brand, so the surfaces keep the plain blur', () => {
    renderWithProviders(<p>page</p>, { projectTokens: REFRACTING })
    reportBrands(['Firefox'])
    renderWithProviders(<p>page</p>, { projectTokens: REFRACTING })
    expect(document.querySelector('filter')).toBeNull()
  })

  it('renders none for a theme without refraction', () => {
    reportBrands(['Chromium'])
    renderWithProviders(<p>page</p>)
    expect(document.querySelector('filter')).toBeNull()
  })
})
