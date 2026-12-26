
import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import MenuItem from '@mui/material/MenuItem'
import TextField from '@mui/material/TextField'
import { useForm } from 'react-hook-form'
import { renderWithProviders } from '../../test-utils/render.js'
import { TextFieldSlot } from '../../test-utils/text-field-slot.js'
import { FormField } from './FormField.js'
import { FormLayout } from './FormLayout.js'

interface Values {
  first: string
  second: string
}

const EMPTY: Values = { first: '', second: '' }

function Form({ kind }: { readonly kind: 'text' | 'multiline' | 'select' }) {
  const form = useForm<Values>({ defaultValues: EMPTY })
  return (
    <FormLayout
      form={form}
      onSubmit={() => undefined}
      actions={<button type="submit">Submit</button>}
    >
      <FormField<Values, 'first'>
        name="first"
        required
        render={({ field, invalid, errorText }) => {
          if (kind === 'multiline') {
            return (
              <TextField
                {...field}
                label="First"
                multiline
                minRows={3}
                error={invalid}
                helperText={errorText ?? undefined}
              />
            )
          }
          if (kind === 'select') {
            return (
              <TextField
                {...field}
                label="First"
                select
                error={invalid}
                helperText={errorText ?? undefined}
              >
                <MenuItem value="a">A</MenuItem>
              </TextField>
            )
          }
          return (
            <TextFieldSlot
              state={{ field, invalid, errorText }}
              label="First"
            />
          )
        }}
      />
      <FormField<Values, 'second'>
        name="second"
        required
        render={(state) => <TextFieldSlot state={state} label="Second" />}
      />
    </FormLayout>
  )
}

describe('FormField focus in Chromium', () => {
  it('focuses the first invalid input after an empty submit', async () => {
    renderWithProviders(<Form kind="text" />)
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Submit' }))
    expect(screen.getByLabelText('First')).toHaveFocus()
  })

  it('focuses the visible textarea of a multiline field after an empty submit', async () => {
    renderWithProviders(<Form kind="multiline" />)
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Submit' }))
    const area = screen.getByLabelText('First')
    expect(area.tagName).toBe('TEXTAREA')
    expect(area).toHaveFocus()
  })

  it('focuses the combobox of a select field after an empty submit', async () => {
    renderWithProviders(<Form kind="select" />)
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Submit' }))
    expect(screen.getByRole('combobox', { name: 'First' })).toHaveFocus()
  })
})
