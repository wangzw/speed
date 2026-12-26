
import { createRef, useState } from 'react'
import type { Ref } from 'react'
import { act, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import MenuItem from '@mui/material/MenuItem'
import TextField, { textFieldClasses } from '@mui/material/TextField'
import type { SxProps, Theme } from '@mui/material/styles'
import { useForm } from 'react-hook-form'
import type { RegisterOptions, SubmitHandler, UseFormReturn } from 'react-hook-form'
import { describe, expect, it, vi } from 'vitest'
import { switchLanguage } from '@speed/i18n'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }
import enUS from '../locales/en-US.json' with { type: 'json' }
import { renderWithProviders } from '../../test-utils/render.js'
import { TextFieldSlot } from '../../test-utils/text-field-slot.js'
import { FormField } from './FormField.js'
import type { FormFieldRenderState } from './FormField.js'
import { FormLayout } from './FormLayout.js'

interface FormValues {
  name: string
}

function renderFieldForm(options: {
  defaultValues?: FormValues
  rules?: RegisterOptions<FormValues, 'name'>
  required?: boolean
  withDefaultValueProp?: boolean
} = {}) {
  const onSubmit = vi.fn<SubmitHandler<FormValues>>()
  const states: FormFieldRenderState<FormValues, 'name'>[] = []
  function Harness() {
    const { control, handleSubmit } = useForm<FormValues>({
      defaultValues:
        options.defaultValues ??
        (options.withDefaultValueProp ? undefined : { name: '' }),
      mode: 'onSubmit',
    })
    return (
      <form noValidate onSubmit={handleSubmit(onSubmit)}>
        <FormField<FormValues, 'name'>
          name="name"
          control={control}
          rules={options.rules}
          required={options.required}
          defaultValue={options.withDefaultValueProp ? 'Ada' : undefined}
          render={(state) => {
            states.push(state)
            return <TextFieldSlot state={state} label="Name" />
          }}
        />
        <button type="submit">Submit</button>
      </form>
    )
  }
  const utils = renderWithProviders(<Harness />)
  return { onSubmit, states, ...utils }
}

function nameInput(utils: ReturnType<typeof renderFieldForm>): HTMLInputElement {
  return utils.getByLabelText('Name') as HTMLInputElement
}

function FieldHarness({
  sx,
  className,
  nodeRef,
}: {
  readonly sx?: SxProps<Theme>
  readonly className?: string
  readonly nodeRef?: Ref<HTMLDivElement>
}) {
  const { control } = useForm<FormValues>({ defaultValues: { name: '' } })
  return (
    <FormField<FormValues, 'name'>
      name="name"
      control={control}
      sx={sx}
      className={className}
      ref={nodeRef}
      render={(state) => <TextFieldSlot state={state} label="Name" />}
    />
  )
}

describe('FormField', () => {
  it('binds the field to the form default value', () => {
    const utils = renderFieldForm({ defaultValues: { name: 'Ada' } })
    expect(nameInput(utils).value).toBe('Ada')
  })

  it('honors the defaultValue prop when the form carries none', () => {
    const utils = renderFieldForm({ withDefaultValueProp: true })
    expect(nameInput(utils).value).toBe('Ada')
  })

  it('reports required: submit without a value fails with the translated error', async () => {
    const utils = renderFieldForm({ required: true })
    const user = userEvent.setup()
    await user.click(utils.getByRole('button', { name: 'Submit' }))

    expect(utils.onSubmit).not.toHaveBeenCalled()
    expect(utils.getByText(zhCN.form.required)).toBeInTheDocument()
    const input = nameInput(utils)
    expect(input).toHaveAttribute('aria-invalid', 'true')

    const state = utils.states.at(-1)
    expect(state?.invalid).toBe(true)
    expect(state?.errorMessage).toBe('form.required')
    expect(state?.errorText).toBe(zhCN.form.required)
    expect(state?.required).toBe(true)
  })

  it('resolves the error text into the current language on switch', async () => {
    const utils = renderFieldForm({ required: true })
    const user = userEvent.setup()
    await user.click(utils.getByRole('button', { name: 'Submit' }))
    expect(utils.getByText(zhCN.form.required)).toBeInTheDocument()

    await act(async () => {
      await switchLanguage(utils.i18n, 'en-US')
    })
    expect(utils.getByText(enUS.form.required)).toBeInTheDocument()
    expect(utils.queryByText(zhCN.form.required)).not.toBeInTheDocument()
    expect(utils.states.at(-1)?.errorText).toBe(enUS.form.required)
  })

  it('passes a validation error through verbatim when it is not a namespace key', async () => {
    const utils = renderFieldForm({
      required: true,
      rules: { required: 'Give it a name' },
    })
    const user = userEvent.setup()
    await user.click(utils.getByRole('button', { name: 'Submit' }))

    expect(utils.getByText('Give it a name')).toBeInTheDocument()
    expect(utils.queryByText(zhCN.form.required)).not.toBeInTheDocument()
    expect(utils.states.at(-1)?.errorMessage).toBe('Give it a name')
    expect(utils.states.at(-1)?.errorText).toBe('Give it a name')
  })

  it('resolves any ui-kit-namespace key a custom rule returns', async () => {
    const utils = renderFieldForm({
      defaultValues: { name: 'bad' },
      rules: { validate: (value: string) => (value === 'bad' ? 'form.invalid' : true) },
    })
    const user = userEvent.setup()
    await user.click(utils.getByRole('button', { name: 'Submit' }))

    expect(utils.getByText(zhCN.form.invalid)).toBeInTheDocument()
    expect(utils.states.at(-1)?.errorMessage).toBe('form.invalid')
    expect(utils.states.at(-1)?.errorText).toBe(zhCN.form.invalid)
  })

  it('does not inject the required rule when rules already define one', async () => {
    const utils = renderFieldForm({
      required: true,
      rules: { required: 'Give it a name' },
    })
    const user = userEvent.setup()
    await user.click(utils.getByRole('button', { name: 'Submit' }))
    expect(utils.getByText('Give it a name')).toBeInTheDocument()
    expect(utils.queryByText(zhCN.form.required)).not.toBeInTheDocument()
  })

  it('clears the error and submits the values once the field is valid', async () => {
    const utils = renderFieldForm({ required: true })
    const user = userEvent.setup()
    await user.click(utils.getByRole('button', { name: 'Submit' }))
    expect(utils.onSubmit).not.toHaveBeenCalled()

    await user.type(nameInput(utils), 'Ada')
    await user.click(utils.getByRole('button', { name: 'Submit' }))
    expect(utils.onSubmit).toHaveBeenCalledWith(
      { name: 'Ada' },
      expect.anything(),
    )
    expect(utils.queryByText(zhCN.form.required)).not.toBeInTheDocument()
    expect(utils.states.at(-1)?.invalid).toBe(false)
  })

  it('submits freely when required is off and no rules apply', async () => {
    const utils = renderFieldForm()
    const user = userEvent.setup()
    await user.click(utils.getByRole('button', { name: 'Submit' }))
    expect(utils.onSubmit).toHaveBeenCalledTimes(1)
    expect(utils.states.at(-1)?.required).toBe(false)
    expect(utils.states.at(-1)?.invalid).toBe(false)
    expect(utils.states.at(-1)?.errorText).toBeNull()
  })

  it('marks the field touched once it has been blurred', async () => {
    const utils = renderFieldForm({ required: true })
    const user = userEvent.setup()
    const input = nameInput(utils)
    await user.click(input)
    await user.tab()
    expect(utils.states.at(-1)?.isTouched).toBe(true)
  })

  it('renders the host control with no wrapper when no root prop is given', () => {
    const { container } = renderWithProviders(<FieldHarness />)
    expect(container.firstChild).toHaveClass(textFieldClasses.root)
  })

  it('forwards sx, className and ref to a root box around the host control', () => {
    const ref = createRef<HTMLDivElement>()
    const { container, getByLabelText } = renderWithProviders(
      <FieldHarness sx={{ mt: 4 }} className="host-field" nodeRef={ref} />,
    )
    const root = container.firstChild as HTMLElement
    expect(root).toHaveClass('host-field')
    expect(root).toBe(ref.current)
    expect(root).toHaveStyle({ marginTop: '32px' })
    expect(root).toContainElement(getByLabelText('Name'))
  })

  it('fails loudly without a control or FormProvider context', () => {
    expect(() =>
      renderWithProviders(
        <FormField name="name" render={(state) => <TextFieldSlot state={state} label="Name" />} />,
      ),
    ).toThrow(/no control available/i)
  })

  describe('focus', () => {
    interface FocusValues {
      first: string
      second: string
    }

    let formApi: UseFormReturn<FocusValues> | undefined

    function LayoutForm({
      defaults = { first: '', second: '' },
    }: {
      readonly defaults?: FocusValues
    }) {
      const form = useForm<FocusValues>({ defaultValues: defaults })
      formApi = form
      return (
        <FormLayout
          form={form}
          onSubmit={() => undefined}
          actions={<button type="submit">Submit</button>}
        >
          <FormField<FocusValues, 'first'>
            name="first"
            required
            render={(state) => <TextFieldSlot state={state} label="First" />}
          />
          <FormField<FocusValues, 'second'>
            name="second"
            required
            render={(state) => <TextFieldSlot state={state} label="Second" />}
          />
        </FormLayout>
      )
    }

    it('focuses the first invalid input when a FormLayout submit fails validation', async () => {
      const utils = renderWithProviders(<LayoutForm />)
      const user = userEvent.setup()
      await user.click(utils.getByRole('button', { name: 'Submit' }))
      expect(utils.getByLabelText('First')).toHaveFocus()
    })

    it('focuses the second input when only the second is invalid and Enter submits', async () => {
      const utils = renderWithProviders(
        <LayoutForm defaults={{ first: 'Ada', second: '' }} />,
      )
      const user = userEvent.setup()
      await user.click(utils.getByLabelText('First'))
      await user.keyboard('{Enter}')
      expect(utils.getByLabelText('Second')).toHaveFocus()
    })

    it('focuses the first invalid input when the host calls handleSubmit itself', async () => {
      function SelfSubmit() {
        const { control, handleSubmit } = useForm<FocusValues>({
          defaultValues: { first: '', second: '' },
        })
        return (
          <form noValidate onSubmit={handleSubmit(() => undefined)}>
            <FormField<FocusValues, 'first'>
              name="first"
              control={control}
              required
              render={(state) => <TextFieldSlot state={state} label="First" />}
            />
            <FormField<FocusValues, 'second'>
              name="second"
              control={control}
              required
              render={(state) => <TextFieldSlot state={state} label="Second" />}
            />
            <button type="submit">Submit</button>
          </form>
        )
      }
      const utils = renderWithProviders(<SelfSubmit />)
      const user = userEvent.setup()
      await user.click(utils.getByRole('button', { name: 'Submit' }))
      expect(utils.getByLabelText('First')).toHaveFocus()
    })

    it('focuses the input of the named field through setFocus', async () => {
      const utils = renderWithProviders(<LayoutForm />)
      act(() => {
        formApi?.setFocus('second')
      })
      await waitFor(() => expect(utils.getByLabelText('Second')).toHaveFocus())
    })

    it('focuses the visible textarea of a multiline field', async () => {
      function Multiline() {
        const form = useForm<FocusValues>({ defaultValues: { first: '', second: '' } })
        return (
          <FormLayout
            form={form}
            onSubmit={() => undefined}
            actions={<button type="submit">Submit</button>}
          >
            <FormField<FocusValues, 'first'>
              name="first"
              required
              render={({ field }) => <TextField {...field} label="First" multiline minRows={2} />}
            />
          </FormLayout>
        )
      }
      const utils = renderWithProviders(<Multiline />)
      const user = userEvent.setup()
      await user.click(utils.getByRole('button', { name: 'Submit' }))
      const area = utils.getByLabelText('First')
      expect(area.tagName).toBe('TEXTAREA')
      expect(area).toHaveFocus()
    })

    it('focuses the combobox of a select field', async () => {
      function Select() {
        const form = useForm<FocusValues>({ defaultValues: { first: '', second: '' } })
        return (
          <FormLayout
            form={form}
            onSubmit={() => undefined}
            actions={<button type="submit">Submit</button>}
          >
            <FormField<FocusValues, 'first'>
              name="first"
              required
              render={({ field }) => (
                <TextField {...field} label="First" select>
                  <MenuItem value="a">A</MenuItem>
                </TextField>
              )}
            />
          </FormLayout>
        )
      }
      const utils = renderWithProviders(<Select />)
      const user = userEvent.setup()
      await user.click(utils.getByRole('button', { name: 'Submit' }))
      expect(utils.getByRole('combobox', { name: 'First' })).toHaveFocus()
    })

    it('focuses the ref element itself when it holds nothing focusable', async () => {
      function Bare() {
        const form = useForm<FocusValues>({ defaultValues: { first: '', second: '' } })
        return (
          <FormLayout
            form={form}
            onSubmit={() => undefined}
            actions={<button type="submit">Submit</button>}
          >
            <FormField<FocusValues, 'first'>
              name="first"
              required
              render={({ field }) => (
                <div ref={field.ref} tabIndex={-1} data-testid="bare">
                  nothing to focus inside
                </div>
              )}
            />
          </FormLayout>
        )
      }
      const utils = renderWithProviders(<Bare />)
      const user = userEvent.setup()
      await user.click(utils.getByRole('button', { name: 'Submit' }))
      expect(utils.getByTestId('bare')).toHaveFocus()
    })

    it('focuses the textarea that replaced the input after multiline was switched on', async () => {
      function Switching() {
        const [multiline, setMultiline] = useState(false)
        const form = useForm<FocusValues>({ defaultValues: { first: '', second: '' } })
        return (
          <FormLayout
            form={form}
            onSubmit={() => undefined}
            actions={<button type="submit">Submit</button>}
          >
            <button type="button" onClick={() => setMultiline(true)}>
              Multiline
            </button>
            <FormField<FocusValues, 'first'>
              name="first"
              required
              render={({ field }) => (
                <TextField {...field} label="First" multiline={multiline} />
              )}
            />
          </FormLayout>
        )
      }
      const utils = renderWithProviders(<Switching />)
      const user = userEvent.setup()
      expect(utils.getByLabelText('First').tagName).toBe('INPUT')
      await user.click(utils.getByRole('button', { name: 'Multiline' }))
      await user.click(utils.getByRole('button', { name: 'Submit' }))
      const area = utils.getByLabelText('First')
      expect(area.tagName).toBe('TEXTAREA')
      expect(area).toHaveFocus()
    })

    it('still focuses the input when the host attaches field.ref to inputRef', async () => {
      function InputRefForm() {
        const form = useForm<FocusValues>({ defaultValues: { first: '', second: '' } })
        return (
          <FormLayout
            form={form}
            onSubmit={() => undefined}
            actions={<button type="submit">Submit</button>}
          >
            <FormField<FocusValues, 'first'>
              name="first"
              required
              render={({ field }) => {
                const { ref, ...rest } = field
                return <TextField {...rest} inputRef={ref} label="First" />
              }}
            />
          </FormLayout>
        )
      }
      const utils = renderWithProviders(<InputRefForm />)
      const user = userEvent.setup()
      await user.click(utils.getByRole('button', { name: 'Submit' }))
      expect(utils.getByLabelText('First')).toHaveFocus()
    })
  })
})
