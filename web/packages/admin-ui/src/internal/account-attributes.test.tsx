import { useState } from 'react'
import { describe, expect, it } from 'vitest'
import { fireEvent, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderWithProviders } from '../../test-utils/render.js'
import { AccountAttributesEditor } from './account-attributes.js'

function Harness({
  initial,
}: {
  readonly initial: Readonly<Record<string, string>>
}) {
  const [draft, setDraft] = useState<Readonly<Record<string, string>> | null>(
    initial,
  )
  return (
    <>
      <AccountAttributesEditor
        value={initial}
        onChange={setDraft}
        invalidId="attributes-error"
      />
      <output data-testid="draft">
        {draft === null ? 'invalid' : JSON.stringify(draft)}
      </output>
    </>
  )
}

function draftOf(): Readonly<Record<string, string>> | 'invalid' {
  const text = screen.getByTestId('draft').textContent ?? ''
  if (text === 'invalid') {
    return 'invalid'
  }
  return JSON.parse(text) as Record<string, string>
}

describe('AccountAttributesEditor', () => {
  it('lists the attributes as fields and reports edits, removals and additions', async () => {
    const user = userEvent.setup()
    renderWithProviders(
      <Harness initial={{ team: 'core', region: 'eu' }} />,
    )
    expect(screen.getByText('team')).toBeInTheDocument()
    expect(screen.getByText('region')).toBeInTheDocument()
    const team = screen.getByRole('textbox', { name: 'team' })
    expect(team).toHaveValue('core')

    await user.clear(team)
    await user.type(team, 'platform')
    expect(draftOf()).toEqual({ team: 'platform', region: 'eu' })

    await user.click(screen.getByRole('button', { name: '移除属性 region' }))
    expect(draftOf()).toEqual({ team: 'platform' })
    expect(screen.queryByText('region')).toBeNull()

    await user.type(screen.getByLabelText('属性名'), 'tier')
    await user.type(screen.getByLabelText('值'), 'gold')
    await user.click(screen.getByRole('button', { name: '添加属性' }))
    expect(draftOf()).toEqual({ team: 'platform', tier: 'gold' })
    expect(screen.getByText('tier')).toBeInTheDocument()
  })

  it('shows the empty message when there is no attribute', () => {
    renderWithProviders(<Harness initial={{}} />)
    expect(screen.getByText('没有属性。')).toBeInTheDocument()
  })

  it('reports an invalid draft for an empty or repeated attribute name', async () => {
    const user = userEvent.setup()
    const { unmount } = renderWithProviders(
      <Harness initial={{ team: 'core' }} />,
    )
    const blocked = screen.getByRole('button', { name: '以 JSON 编辑' })
    expect(blocked).not.toHaveAttribute('aria-disabled', 'true')
    expect(blocked).not.toHaveAttribute('aria-describedby')
    await user.type(screen.getByLabelText('属性名'), 'team')
    await user.type(screen.getByLabelText('值'), 'other')
    await user.click(screen.getByRole('button', { name: '添加属性' }))
    expect(draftOf()).toBe('invalid')
    expect(
      screen.getByText('属性名不能为空，也不能重复。'),
    ).toHaveAttribute('id', 'attributes-error')
    expect(blocked).toHaveAttribute('aria-disabled', 'true')
    expect(blocked).toHaveAccessibleDescription('属性名不能为空，也不能重复。')
    await user.click(blocked)
    expect(blocked).toHaveAttribute('aria-expanded', 'false')
    unmount()

    renderWithProviders(<Harness initial={{}} />)
    await user.click(screen.getByRole('button', { name: '添加属性' }))
    expect(draftOf()).toBe('invalid')
    expect(
      screen.getByText('属性名不能为空，也不能重复。'),
    ).toBeInTheDocument()
    const emptyKey = screen.getByRole('button', { name: '以 JSON 编辑' })
    expect(emptyKey).toHaveAttribute('aria-disabled', 'true')
    expect(emptyKey).toHaveAccessibleDescription('属性名不能为空，也不能重复。')
  })

  it('gives empty-key and repeated-key rows distinct non-empty control names', async () => {
    const user = userEvent.setup()
    const { unmount } = renderWithProviders(<Harness initial={{}} />)
    await user.type(screen.getByLabelText('值'), 'orphan')
    await user.click(screen.getByRole('button', { name: '添加属性' }))
    const emptyKeyValue = screen.getByRole('textbox', { name: '第 1 行的值' })
    expect(emptyKeyValue).toHaveValue('orphan')
    expect(emptyKeyValue).not.toBe(screen.getByLabelText('属性名'))
    expect(emptyKeyValue).not.toBe(screen.getByLabelText('值'))
    const emptyKeyRemove = screen.getByRole('button', {
      name: '移除第 1 行的属性',
    })
    expect(emptyKeyRemove).toBeInTheDocument()
    expect(emptyKeyRemove.getAttribute('aria-label')?.trim()).not.toBe('')
    unmount()

    renderWithProviders(<Harness initial={{ team: 'core' }} />)
    await user.type(screen.getByLabelText('属性名'), 'team')
    await user.type(screen.getByLabelText('值'), 'other')
    await user.click(screen.getByRole('button', { name: '添加属性' }))
    const first = screen.getByRole('textbox', { name: '第 1 行的值' })
    const second = screen.getByRole('textbox', { name: '第 2 行的值' })
    expect(first).toHaveValue('core')
    expect(second).toHaveValue('other')
    expect(first).not.toBe(second)
    expect(screen.queryByRole('textbox', { name: 'team' })).toBeNull()
    const firstRemove = screen.getByRole('button', {
      name: '移除第 1 行的属性',
    })
    const secondRemove = screen.getByRole('button', {
      name: '移除第 2 行的属性',
    })
    expect(firstRemove).not.toBe(secondRemove)
    expect(screen.queryByRole('button', { name: '移除属性 team' })).toBeNull()
    const names = [
      first.getAttribute('aria-label') ?? '',
      second.getAttribute('aria-label') ?? '',
      firstRemove.getAttribute('aria-label') ?? '',
      secondRemove.getAttribute('aria-label') ?? '',
    ]
    expect(names.every((name) => name.trim() !== '')).toBe(true)
    expect(new Set(names).size).toBe(names.length)
  })

  it('keeps the JSON view and the fields in sync and blocks collapsing invalid JSON', async () => {
    const user = userEvent.setup()
    renderWithProviders(
      <Harness initial={{ team: 'core', region: 'eu' }} />,
    )
    const disclosure = screen.getByRole('button', { name: '以 JSON 编辑' })
    expect(disclosure).toHaveAttribute('aria-expanded', 'false')
    expect(disclosure).not.toHaveAttribute('aria-disabled', 'true')
    expect(disclosure).not.toHaveAttribute('aria-describedby')
    await user.click(disclosure)
    expect(disclosure).toHaveAttribute('aria-expanded', 'true')
    const jsonField = screen.getByLabelText('属性（JSON）') as HTMLTextAreaElement
    expect(JSON.parse(jsonField.value)).toEqual({ team: 'core', region: 'eu' })

    fireEvent.change(jsonField, {
      target: { value: '{"team":"platform","tier":"gold"}' },
    })
    expect(draftOf()).toEqual({ team: 'platform', tier: 'gold' })
    expect(
      screen.queryByText('JSON 无效，改正后才能收起。'),
    ).toBeNull()

    await user.click(disclosure)
    expect(disclosure).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByLabelText('属性（JSON）')).toBeNull()
    expect(screen.getByText('tier')).toBeInTheDocument()
    expect(screen.getByRole('textbox', { name: 'team' })).toHaveValue('platform')

    await user.click(disclosure)
    const reopened = screen.getByLabelText('属性（JSON）')
    fireEvent.change(reopened, { target: { value: 'not json' } })
    expect(draftOf()).toBe('invalid')
    expect(
      screen.getByText('JSON 无效，改正后才能收起。'),
    ).toHaveAttribute('id', 'attributes-error')
    expect(disclosure).toHaveAttribute('aria-disabled', 'true')
    expect(disclosure).toHaveAccessibleDescription(
      'JSON 无效，改正后才能收起。',
    )
    await user.click(disclosure)
    expect(disclosure).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByLabelText('属性（JSON）')).toBeInTheDocument()

    fireEvent.change(reopened, { target: { value: '{"": "empty"}' } })
    expect(draftOf()).toBe('invalid')
    expect(
      screen.getByText('属性名不能为空，也不能重复。'),
    ).toBeInTheDocument()
    expect(disclosure).toHaveAttribute('aria-disabled', 'true')
    expect(disclosure).toHaveAccessibleDescription('属性名不能为空，也不能重复。')
    await user.click(disclosure)
    expect(disclosure).toHaveAttribute('aria-expanded', 'true')

    fireEvent.change(reopened, { target: { value: '{"team":"core"}' } })
    expect(draftOf()).toEqual({ team: 'core' })
    expect(disclosure).not.toHaveAttribute('aria-disabled', 'true')
    expect(disclosure).not.toHaveAttribute('aria-describedby')
    await user.click(disclosure)
    expect(disclosure).toHaveAttribute('aria-expanded', 'false')
    expect(screen.getByRole('textbox', { name: 'team' })).toHaveValue('core')
  })

  it('keeps a newline in a value through the JSON view and the fields', async () => {
    const user = userEvent.setup()
    renderWithProviders(<Harness initial={{}} />)
    const disclosure = screen.getByRole('button', { name: '以 JSON 编辑' })
    await user.click(disclosure)
    fireEvent.change(screen.getByLabelText('属性（JSON）'), {
      target: { value: '{"note":"line1\\nline2"}' },
    })
    await user.click(disclosure)
    const field = screen.getByRole('textbox', { name: 'note' })
    expect(field).toHaveValue('line1\nline2')
    fireEvent.change(field, { target: { value: 'line1\nline2!' } })
    expect(draftOf()).toEqual({ note: 'line1\nline2!' })
  })

  it('treats keys differing only in surrounding whitespace as duplicates with distinct row names', async () => {
    const user = userEvent.setup()
    const { unmount } = renderWithProviders(
      <Harness initial={{ team: 'core' }} />,
    )
    fireEvent.change(screen.getByLabelText('属性名'), {
      target: { value: 'team ' },
    })
    await user.type(screen.getByLabelText('值'), 'other')
    await user.click(screen.getByRole('button', { name: '添加属性' }))

    expect(draftOf()).toBe('invalid')
    expect(
      screen.getByText('属性名不能为空，也不能重复。'),
    ).toHaveAttribute('id', 'attributes-error')
    const disclosure = screen.getByRole('button', { name: '以 JSON 编辑' })
    expect(disclosure).toHaveAttribute('aria-disabled', 'true')
    expect(disclosure).toHaveAccessibleDescription(
      '属性名不能为空，也不能重复。',
    )

    const first = screen.getByRole('textbox', { name: '第 1 行的值' })
    const second = screen.getByRole('textbox', { name: '第 2 行的值' })
    expect(first).toHaveValue('core')
    expect(second).toHaveValue('other')
    expect(first).not.toBe(second)
    const firstRemove = screen.getByRole('button', {
      name: '移除第 1 行的属性',
    })
    const secondRemove = screen.getByRole('button', {
      name: '移除第 2 行的属性',
    })
    expect(firstRemove).not.toBe(secondRemove)
    expect(screen.queryByRole('button', { name: '移除属性 team' })).toBeNull()
    const names = [
      first.getAttribute('aria-label') ?? '',
      second.getAttribute('aria-label') ?? '',
      firstRemove.getAttribute('aria-label') ?? '',
      secondRemove.getAttribute('aria-label') ?? '',
    ]
    expect(names.every((name) => name.trim() !== '')).toBe(true)
    expect(new Set(names).size).toBe(names.length)
    unmount()

    renderWithProviders(<Harness initial={{}} />)
    await user.click(screen.getByRole('button', { name: '以 JSON 编辑' }))
    fireEvent.change(screen.getByLabelText('属性（JSON）'), {
      target: { value: '{"team":"core","team ":"other"}' },
    })
    expect(draftOf()).toBe('invalid')
    expect(
      screen.getByText('属性名不能为空，也不能重复。'),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: '以 JSON 编辑' }),
    ).toHaveAttribute('aria-disabled', 'true')
  })
})
