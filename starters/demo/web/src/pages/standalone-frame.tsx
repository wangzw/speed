import type { ReactElement, ReactNode, Ref } from 'react'
import Box from '@mui/material/Box'

/**
 * The full-viewport main landmark a page rendered outside both shells
 * centres its content in. It paints no background of its own, so the
 * theme's canvas on `body` shows behind the content. `ref` and `tabIndex`
 * go to the landmark itself.
 */
export function StandaloneFrame({
  ref,
  tabIndex,
  children,
}: {
  readonly ref?: Ref<HTMLElement>
  readonly tabIndex?: number
  readonly children: ReactNode
}): ReactElement {
  return (
    <Box
      ref={ref}
      component="main"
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
