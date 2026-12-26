import { useState } from 'react'
import { describe, expect, it } from 'vitest'
import { act, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AuditTermFilter } from './audit-term-filter.js'
import type { AuditTermFilterOption } from './audit-term-filter.js'
import { renderWithProviders } from '../../test-utils/render.js'
import { expectNoAxeViolations } from '../../test-utils/axe.js'
import { SPEED_MONO, chipTexts } from '../../test-utils/audit.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }
import enUS from '../locales/en-US.json' with { type: 'json' }

const LABEL = zhCN.audit.filters.action
const PLACEHOLDER = zhCN.audit.filters.termPlaceholder

const OPTIONS: readonly AuditTermFilterOption[] = [
  { name: 'success', title: '成功', aliases: ['ok'] },
  { name: 'failed', title: '失败', aliases: ['failure'] },
  { name: 'settings.set', title: '修改设置', aliases: ['update'] },
  { name: 'authn.login', title: '', aliases: [] },
]

function normalizeTerm(value: string): string {
  const option = OPTIONS.find(
    (candidate) =>
      candidate.name === value || candidate.aliases.includes(value),
  )
  return option === undefined ? value : option.name
}

function displayTerm(value: string): string {
  const option = OPTIONS.find((candidate) => candidate.name === value)
  return option !== undefined && option.title !== '' ? option.title : value
}

function Harness({
  initialValue = [],
  onValueChange,
  onInputChange,
}: {
  readonly initialValue?: readonly string[]
  readonly onValueChange?: (value: readonly string[]) => void
  readonly onInputChange?: (value: string) => void
}) {
  const [value, setValue] = useState<readonly string[]>(initialValue)
  const [input, setInput] = useState('')
  return (
    <AuditTermFilter
      label={LABEL}
      options={OPTIONS}
      value={value}
      onChange={(next) => {
        setValue(next)
        onValueChange?.(next)
      }}
      inputValue={input}
      onInputChange={(next) => {
        setInput(next)
        onInputChange?.(next)
      }}
      displayText={displayTerm}
      normalize={normalizeTerm}
      placeholder={PLACEHOLDER}
    />
  )
}

describe('AuditTermFilter', () => {
  it('shows each option as its title over its monospace name, or just the name without a title', async () => {
    const user = userEvent.setup()
    renderWithProviders(<Harness />)
    const input = screen.getByLabelText(LABEL)
    expect(input).toHaveAttribute('placeholder', PLACEHOLDER)

    await user.click(input)
    expect(await screen.findAllByRole('option')).toHaveLength(OPTIONS.length)

    const settingsOption = screen.getByRole('option', {
      name: '修改设置 settings.set',
    })
    expect(within(settingsOption).getByText('修改设置')).toBeInTheDocument()
    const settingsName = within(settingsOption).getByText('settings.set')
    expect(
      getComputedStyle(settingsName).fontFamily.replace(/['"]/g, ''),
    ).toBe(SPEED_MONO)

    const loginOption = screen.getByRole('option', { name: 'authn.login' })
    expect(loginOption).toHaveTextContent('authn.login')
    expect(within(loginOption).queryByText('修改设置')).toBeNull()
    const loginName = within(loginOption).getByText('authn.login')
    expect(
      getComputedStyle(loginName).fontFamily.replace(/['"]/g, ''),
    ).toBe(SPEED_MONO)
  })

  it('filters options by title, name and alias without regard to case', async () => {
    const user = userEvent.setup()
    renderWithProviders(<Harness />)
    const input = screen.getByLabelText(LABEL)

    await user.type(input, '修改')
    expect(
      await screen.findByRole('option', { name: '修改设置 settings.set' }),
    ).toBeInTheDocument()
    expect(screen.getAllByRole('option')).toHaveLength(1)

    await user.clear(input)
    await user.type(input, 'SETTINGS.SET')
    expect(
      await screen.findByRole('option', { name: '修改设置 settings.set' }),
    ).toBeInTheDocument()
    expect(screen.getAllByRole('option')).toHaveLength(1)

    await user.clear(input)
    await user.type(input, 'OK')
    expect(
      await screen.findByRole('option', { name: '成功 success' }),
    ).toBeInTheDocument()
    expect(screen.getAllByRole('option')).toHaveLength(1)

    await user.clear(input)
    await user.type(input, 'FAILURE')
    expect(
      await screen.findByRole('option', { name: '失败 failed' }),
    ).toBeInTheDocument()
    expect(screen.getAllByRole('option')).toHaveLength(1)
  })

  it('hands a chosen option name to onChange and shows its title as a chip', async () => {
    const user = userEvent.setup()
    const changes: (readonly string[])[] = []
    renderWithProviders(<Harness onValueChange={(next) => changes.push(next)} />)
    const input = screen.getByLabelText(LABEL)

    await user.click(input)
    await user.click(
      await screen.findByRole('option', { name: '修改设置 settings.set' }),
    )
    expect(changes.at(-1)).toEqual(['settings.set'])
    expect(chipTexts()).toEqual(['修改设置'])
    expect(input).toHaveValue('')
  })

  it('selects the highlighted option with Enter after keyboard navigation', async () => {
    const user = userEvent.setup()
    const changes: (readonly string[])[] = []
    renderWithProviders(<Harness onValueChange={(next) => changes.push(next)} />)
    const input = screen.getByLabelText(LABEL)

    await user.click(input)
    await screen.findByRole('option', { name: '成功 success' })
    await user.keyboard('{ArrowDown}{Enter}')
    expect(changes.at(-1)).toEqual(['success'])
    expect(chipTexts()).toEqual(['成功'])
  })

  it('drops the placeholder once a value is selected', async () => {
    const user = userEvent.setup()
    renderWithProviders(<Harness />)
    const input = screen.getByLabelText(LABEL)
    expect(input).toHaveAttribute('placeholder', PLACEHOLDER)

    await user.click(input)
    await user.click(
      await screen.findByRole('option', { name: '修改设置 settings.set' }),
    )
    expect(input).not.toHaveAttribute('placeholder')
  })

  it('labels selected chips with displayText for names and raw values', () => {
    renderWithProviders(
      <Harness initialValue={['settings.set', 'http.get']} />,
    )
    expect(chipTexts()).toEqual(['修改设置', 'http.get'])
  })

  it('splits and normalizes typed text on Enter, merging and deduplicating existing values', async () => {
    const user = userEvent.setup()
    const changes: (readonly string[])[] = []
    renderWithProviders(
      <Harness
        initialValue={['success']}
        onValueChange={(next) => changes.push(next)}
      />,
    )
    const input = screen.getByLabelText(LABEL)

    await user.type(input, 'ok, update  http.get ok{Enter}')
    expect(changes.at(-1)).toEqual(['success', 'settings.set', 'http.get'])
    expect(input).toHaveValue('')
    expect(chipTexts()).toEqual(['成功', '修改设置', 'http.get'])
  })

  it('confirms typed text when the input loses focus', async () => {
    const user = userEvent.setup()
    const changes: (readonly string[])[] = []
    renderWithProviders(
      <>
        <Harness onValueChange={(next) => changes.push(next)} />
        <button type="button">Next</button>
      </>,
    )
    const input = screen.getByLabelText(LABEL)

    await user.type(input, 'ok, authn.login')
    await user.tab()
    expect(changes.at(-1)).toEqual(['success', 'authn.login'])
    expect(input).toHaveValue('')
    expect(chipTexts()).toEqual(['成功', 'authn.login'])
  })

  it('reports typed input text to the caller', async () => {
    const user = userEvent.setup()
    const inputs: string[] = []
    renderWithProviders(
      <Harness onInputChange={(next) => inputs.push(next)} />,
    )
    const input = screen.getByLabelText(LABEL)

    await user.type(input, 'se')
    expect(inputs.at(-1)).toBe('se')
    expect(input).toHaveValue('se')
  })

  it('removes the last selected value with Backspace in an empty input', async () => {
    const user = userEvent.setup()
    const changes: (readonly string[])[] = []
    renderWithProviders(
      <Harness
        initialValue={['success', 'settings.set']}
        onValueChange={(next) => changes.push(next)}
      />,
    )
    const input = screen.getByLabelText(LABEL)

    await user.click(input)
    await user.keyboard('{Backspace}')
    expect(changes.at(-1)).toEqual(['success'])
    expect(chipTexts()).toEqual(['成功'])
  })

  it('names the clear and popup controls from the language resources', async () => {
    const user = userEvent.setup()
    const { i18n } = renderWithProviders(
      <Harness initialValue={['success']} />,
    )
    const input = screen.getByLabelText(LABEL)
    act(() => {
      input.focus()
    })

    expect(
      screen.getByRole('button', { name: zhCN.audit.filters.clear }),
    ).toBeInTheDocument()
    const openButton = screen.getByRole('button', {
      name: zhCN.audit.filters.open,
    })
    await user.click(openButton)
    expect(
      screen.getByRole('button', { name: zhCN.audit.filters.close }),
    ).toBeInTheDocument()

    await act(async () => {
      await i18n.changeLanguage('en-US')
    })
    expect(
      screen.getByRole('button', { name: enUS.audit.filters.clear }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: enUS.audit.filters.close }),
    ).toBeInTheDocument()
  })

  it('scans clean under axe with and without the dropdown open', async () => {
    const user = userEvent.setup()
    renderWithProviders(
      <>
        <h1>Audit filters</h1>
        <Harness initialValue={['success']} />
      </>,
    )
    await expectNoAxeViolations()

    await user.click(screen.getByLabelText(LABEL))
    await screen.findByRole('option', { name: '修改设置 settings.set' })
    await expectNoAxeViolations()
  })
})
