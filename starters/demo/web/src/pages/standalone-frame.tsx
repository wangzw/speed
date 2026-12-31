import type { ReactElement, ReactNode, Ref } from 'react'
import Box from '@mui/material/Box'

/**
 * The full-viewport main landmark a page rendered outside both shells
 * centres its content in. It paints no background of its own, so the
 * theme's canvas on `body` shows behind the content. `ref` and `tabIndex`
 * go to the landmark itself. With `landmark` false it renders the same
 * frame as a plain container, for a page placed inside an element that is
 * already the main landmark.
 */
export function StandaloneFrame({
  ref,
  tabIndex,
  landmark = true,
  children,
}: {
  readonly ref?: Ref<HTMLElement>
  readonly tabIndex?: number
  readonly landmark?: boolean
  readonly children: ReactNode
}): ReactElement {
  return (
    <Box
      ref={ref}
      component={landmark ? 'main' : 'div'}
      tabIndex={tabIndex}
      sx={{
        minHeight: '100vh',
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
        p: 2,
      }}
    >
      {children}
    </Box>
  )
}
