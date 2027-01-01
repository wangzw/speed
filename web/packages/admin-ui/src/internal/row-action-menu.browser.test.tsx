/**
 * RowActionMenu in a real browser: the page behind the menu is inert while it
 * is open, and closing the menu hands focus back to the row's trigger -- with
 * Escape and after an item is chosen. The trigger is what held focus before
 * the menu opened, so it is the element MUI's focus trap restores to. A
 * danger-toned item's error-coloured label and icon stay readable on the
 * menu surface in every preset and mode, at rest and under keyboard focus.
 */

import { useState } from 'react'
import { describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { page } from 'vitest/browser'
import { menuClasses } from '@mui/material/Menu'
import { menuItemClasses } from '@mui/material/MenuItem'
import { useTheme } from '@mui/material/styles'
import { ConfirmDialog } from '@speed/ui-kit'
import { themePresets } from '@speed/theme-presets'
import { RowActionMenu } from './row-action-menu.js'
import { renderWithProviders } from '../../test-utils/render.js'
import {
  contrastRatio,
  opaqueColor,
  sampleColors,
} from '../../test-utils/color.js'
import type { Rgb } from '../../test-utils/color.js'

const TRIGGER = 'Actions for Ada'

/** A PNG of one element, for `sampleColors`. */
const screenshot = (element: HTMLElement): Promise<string> =>
  page.screenshot({ element, save: false })

function MenuThenDialog() {
  const [confirming, setConfirming] = useState(false)
  return (
    <>
      <RowActionMenu
        label={TRIGGER}
        actions={[
          {
            key: 'revoke',
            label: 'Revoke',
            onSelect: () => setConfirming(true),
          },
        ]}
      />
      <ConfirmDialog
        open={confirming}
        onConfirm={() => setConfirming(false)}
        onCancel={() => setConfirming(false)}
      />
    </>
  )
}

describe('RowActionMenu focus in Chromium', () => {
  it('makes the page inert while open and returns focus on Escape', async () => {
    const user = userEvent.setup()
    const { container } = renderWithProviders(
      <RowActionMenu
        label={TRIGGER}
        actions={[
          { key: 'revoke', label: 'Revoke', onSelect: () => undefined },
        ]}
      />,
    )
    const trigger = screen.getByRole('button', { name: TRIGGER })
    trigger.focus()

    await user.keyboard('{Enter}')
    await screen.findByRole('menuitem', { name: 'Revoke' })
    expect(container).toHaveAttribute('inert')

    await user.keyboard('{Escape}')
    await waitFor(() => expect(trigger).toHaveFocus())
    expect(container).not.toHaveAttribute('inert')
  })

  it('returns focus to the trigger after an item is chosen', async () => {
    const user = userEvent.setup()
    const chosen: string[] = []
    renderWithProviders(
      <RowActionMenu
        label={TRIGGER}
        actions={[
          {
            key: 'revoke',
            label: 'Revoke',
            onSelect: () => chosen.push('revoke'),
          },
        ]}
      />,
    )
    const trigger = screen.getByRole('button', { name: TRIGGER })
    trigger.focus()

    await user.keyboard('{Enter}')
    await user.keyboard('{Enter}')

    await waitFor(() => expect(chosen).toEqual(['revoke']))
    await waitFor(() => expect(trigger).toHaveFocus())
  })

  it('closes on Tab, returns focus to the trigger and lifts the background inert', async () => {
    const user = userEvent.setup()
    const { container } = renderWithProviders(
      <RowActionMenu
        label={TRIGGER}
        actions={[
          { key: 'revoke', label: 'Revoke', onSelect: () => undefined },
        ]}
      />,
    )
    const trigger = screen.getByRole('button', { name: TRIGGER })
    trigger.focus()

    await user.keyboard('{Enter}')
    await screen.findByRole('menuitem', { name: 'Revoke' })
    expect(container).toHaveAttribute('inert')

    await user.keyboard('{Tab}')

    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
    await waitFor(() => expect(trigger).toHaveFocus())
    await waitFor(() => expect(container).not.toHaveAttribute('inert'))
  })

  it('returns focus to the trigger when an action opens a dialog and the dialog is cancelled', async () => {
    const user = userEvent.setup()
    renderWithProviders(<MenuThenDialog />)
    const trigger = screen.getByRole('button', { name: TRIGGER })
    trigger.focus()

    await user.keyboard('{Enter}')
    await user.keyboard('{Enter}')
    await screen.findByRole('dialog')

    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    await waitFor(() => expect(trigger).toHaveFocus())
  })
})

function ErrorPaletteProbe() {
  const { main, light, dark } = useTheme().palette.error
  return (
    <>
      {[main, light, dark].map((color, index) => (
        <span key={index} data-testid="error-palette" style={{ color }} />
      ))}
    </>
  )
}

interface ItemContrast {
  readonly surface: Rgb
  readonly label: number
  readonly icon: number
}

/** The item's label and icon contrast against its background, read from its right padding at mid-height. */
async function itemContrast(item: HTMLElement): Promise<ItemContrast> {
  const icon = item.querySelector('svg')
  if (icon === null) {
    throw new Error('the danger item rendered no icon')
  }
  const box = item.getBoundingClientRect()
  const [surface] = await sampleColors(
    item,
    [[box.width - 4, box.height / 2]],
    screenshot,
  )
  if (surface === undefined) {
    throw new Error('the screenshot yielded no sample')
  }
  return {
    surface,
    label: contrastRatio(opaqueColor(getComputedStyle(item).color, surface), surface),
    icon: contrastRatio(opaqueColor(getComputedStyle(icon).color, surface), surface),
  }
}

function expectReadable(measured: ItemContrast, context: string): void {
  const where = `${context} on rgb(${measured.surface.join(', ')})`
  expect(measured.label, `${where}: label`).toBeGreaterThanOrEqual(
    MINIMUM_TEXT_CONTRAST,
  )
  expect(measured.icon, `${where}: icon`).toBeGreaterThanOrEqual(
    MINIMUM_ICON_CONTRAST,
  )
}

const MINIMUM_TEXT_CONTRAST = 4.5
const MINIMUM_ICON_CONTRAST = 3

describe('RowActionMenu danger tone in Chromium', () => {
  for (const preset of themePresets) {
    for (const mode of ['light', 'dark'] as const) {
      it(`keeps a danger item and its icon readable on the ${preset.id} menu surface in ${mode} mode, at rest and focused`, async () => {
        const user = userEvent.setup()
        renderWithProviders(
          <>
            <ErrorPaletteProbe />
            <RowActionMenu
              label={TRIGGER}
              actions={[
                { key: 'edit', label: 'Edit', onSelect: () => undefined },
                {
                  key: 'delete',
                  label: 'Delete',
                  tone: 'danger',
                  onSelect: () => undefined,
                },
              ]}
            />
          </>,
          {
            language: 'en-US',
            presets: themePresets,
            defaultPreset: preset.id,
            defaultMode: mode,
          },
        )
        const trigger = screen.getByRole('button', { name: TRIGGER })
        trigger.focus()
        await user.keyboard('{Enter}')
        const danger = await screen.findByRole('menuitem', { name: 'Delete' })
        const ordinary = screen.getByRole('menuitem', { name: 'Edit' })
        // The menu grows in; sample only once its surface is fully opaque.
        const menuSurface = danger.closest<HTMLElement>(`.${menuClasses.paper}`)
        if (menuSurface === null) {
          throw new Error('the menu rendered no paper surface')
        }
        await waitFor(() => {
          expect(getComputedStyle(menuSurface).opacity).toBe('1')
        })

        const labelColor = getComputedStyle(danger).color
        expect(labelColor).not.toBe(getComputedStyle(ordinary).color)
        const palette = screen
          .getAllByTestId('error-palette')
          .map((probe) => getComputedStyle(probe).color)
        expect(palette).toContain(labelColor)
        const icon = danger.querySelector('svg')
        expect(icon === null ? '' : getComputedStyle(icon).color).toBe(
          labelColor,
        )

        expect(danger).not.toHaveClass(menuItemClasses.focusVisible)
        expectReadable(await itemContrast(danger), `${preset.id} ${mode} at rest`)

        await user.keyboard('{ArrowDown}')
        await waitFor(() => {
          expect(danger).toHaveClass(menuItemClasses.focusVisible)
        })
        await Promise.all(danger.getAnimations().map((motion) => motion.finished))
        expectReadable(await itemContrast(danger), `${preset.id} ${mode} focused`)
      })
    }
  }
})
