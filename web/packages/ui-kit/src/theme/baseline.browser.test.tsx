import { useRef } from 'react'
import { describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import { userEvent } from 'vitest/browser'
import Button from '@mui/material/Button'
import MenuList from '@mui/material/MenuList'
import MenuItem from '@mui/material/MenuItem'
import IconButton from '@mui/material/IconButton'
import Switch from '@mui/material/Switch'
import { createAppTheme } from './createAppTheme.js'
import { focusPageLanding } from '../page-landing.js'
import { renderWithProviders } from '../../test-utils/render.js'

const PRIMARY_MAIN = createAppTheme().theme.palette.primary.main

function LandingPage() {
  const rootRef = useRef<HTMLDivElement>(null)
  return (
    <div ref={rootRef}>
      <Button
        onClick={() => {
          if (rootRef.current !== null) focusPageLanding(rootRef.current)
        }}
      >
        navigate
      </Button>
      <main>
        <h1>landing heading</h1>
      </main>
    </div>
  )
}

function RovingEntries() {
  return (
    <>
      <Button>anchor</Button>
      <MenuList>
        <MenuItem tabIndex={-1}>roaming entry</MenuItem>
      </MenuList>
    </>
  )
}

function GroupLanding() {
  const groupRef = useRef<HTMLDivElement>(null)
  return (
    <>
      <Button onClick={() => groupRef.current?.focus()}>verify</Button>
      <div ref={groupRef} role="group" aria-label="verified" tabIndex={-1}>
        verified notice
      </div>
    </>
  )
}

const PULSATE = '.MuiTouchRipple-ripplePulsate'

function KeyboardControls() {
  return (
    <>
      <Button disableFocusRipple={false}>ripple control</Button>
      <Button>text button</Button>
      <IconButton aria-label="icon button">x</IconButton>
      <Switch slotProps={{ input: { 'aria-label': 'toggle' } }} />
    </>
  )
}

describe('page baseline focus rules', () => {
  it('draws no outline on a programmatic landing reached after a key press', async () => {
    renderWithProviders(<LandingPage />)
    screen.getByRole('button', { name: 'navigate' }).focus()
    await userEvent.keyboard('{Enter}')

    const heading = screen.getByRole('heading', { level: 1 })
    await waitFor(() => expect(document.activeElement).toBe(heading))
    expect(getComputedStyle(heading).outlineStyle).toBe('none')
  })

  it('draws no outline on a role=group container focused by the program after a key press', async () => {
    renderWithProviders(<GroupLanding />)
    screen.getByRole('button', { name: 'verify' }).focus()
    await userEvent.keyboard('{Enter}')

    const group = screen.getByRole('group', { name: 'verified' })
    await waitFor(() => expect(document.activeElement).toBe(group))
    expect(getComputedStyle(group).outlineStyle).toBe('none')
  })

  it('shows only the unified focus ring, with no focus ripple, on keyboard-focused button controls', async () => {
    renderWithProviders(<KeyboardControls />)
    const control = screen.getByRole('button', { name: 'ripple control' })
    await userEvent.tab()
    expect(document.activeElement).toBe(control)
    await waitFor(() => expect(control.querySelector(PULSATE)).not.toBeNull())

    const switchRoot = screen.getByRole('switch', { name: 'toggle' }).closest('.MuiSwitch-root')
    expect(switchRoot).not.toBeNull()
    const targets = [
      { name: 'text button', root: screen.getByRole('button', { name: 'text button' }), ring: '' },
      { name: 'icon button', root: screen.getByRole('button', { name: 'icon button' }), ring: '' },
      { name: 'switch', root: switchRoot as HTMLElement, ring: '.MuiSwitch-track' },
    ]
    for (const { name, root, ring } of targets) {
      await userEvent.tab()
      await waitFor(() =>
        expect(root.matches('.Mui-focusVisible') || root.querySelector('.Mui-focusVisible') !== null, name).toBe(true),
      )
      const ringed = ring === '' ? root : root.querySelector(ring)
      expect(ringed, name).not.toBeNull()
      const style = getComputedStyle(ringed as Element)
      expect(style.outlineStyle, name).toBe('solid')
      expect(style.outlineWidth, name).toBe('2px')
      expect(style.outlineColor, name).toBe(toRgb(PRIMARY_MAIN))
      expect(root.querySelector(PULSATE), name).toBeNull()
    }
  })

  it('keeps the focus ring on a button-based control that roams focus with tabindex -1', async () => {
    renderWithProviders(<RovingEntries />)
    screen.getByRole('button', { name: 'anchor' }).focus()
    await userEvent.keyboard('{Shift}')
    const entry = screen.getByRole('menuitem', { name: 'roaming entry' })
    entry.focus()

    expect(entry).toHaveAttribute('tabindex', '-1')
    await waitFor(() => expect(entry).toHaveClass('Mui-focusVisible'))
    const style = getComputedStyle(entry)
    expect(style.outlineStyle).toBe('solid')
    expect(style.outlineWidth).toBe('2px')
    expect(style.outlineColor).toBe(toRgb(PRIMARY_MAIN))
  })
})

function toRgb(hex: string): string {
  const value = hex.replace('#', '')
  const [r, g, b] = [0, 2, 4].map((i) => parseInt(value.slice(i, i + 2), 16))
  return `rgb(${r}, ${g}, ${b})`
}
