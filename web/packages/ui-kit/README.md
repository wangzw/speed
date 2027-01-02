# @speed/ui-kit

The platform's first DOM-rendering package: the theme factory that turns
`@speed/tokens` into an MUI v9 theme (`createAppTheme`,
`AppThemeProvider`; the theme also carries the coarse-pointer 44x44
floor for MUI's base controls), and the controlled components (`PageLayout`,
`PageHeader`, `EmptyState`, `ConfirmDialog`, `SidePanel`, `FileUploader`, `FormField`,
`FormLayout`, `DataTable`, `InlineError`, `InlineSuccess`,
`WriteFeedbackRegion`, `ListSkeleton`, `AsyncSection`,
`HumanVerification`) that render only
the state hosts give them --
FileUploader renders the upload queue the host owns as `rows` props
while the transfers themselves run in the host's own code. The
cross-surface state primitives ship beside the components: the
whole-attempt failure banner and its classifier
(`InlineError` / `errorCodeOf`), its success twin (`InlineSuccess`, the
mount-empty-then-fill `role="status"` notice), the write-feedback scope
(`useWriteFeedback`, the exported hook that holds host-facing state,
paired with `WriteFeedbackRegion`, which renders that slot, and the optional
`WriteFeedbackPageProvider` that coordinates a page's scopes into one
visible result), the
pending/error/empty/content branches of an async read (`ListSkeleton`,
`AsyncSection`) and the
shared style recipes (`visuallyHiddenSx` for hidden elements,
`touchTargetSx` for the coarse-pointer floor of elements the theme does
not reach) and `focusPageLanding`, the landing rule a shell or host
applies when a page is replaced as a whole. Beside them ship the refresh pair (`RefreshButton` +
`usePageRefresh`), the clipboard and one-time-value pair (`CopyButton`,
`OneTimeValuePanel`), the TOTP enrolment pair (`TotpQrCode`,
`TotpEnrollmentPanel`), the display-preference contexts
(`DisplayTimeZoneProvider`, `PhoneCountryDefaultProvider`) and the one
time-formatting entry (`useFormatInstant` / `useResolvedTimeZone`). Every
built-in user-facing
string lives in the bilingual `ui-kit` namespace registered through
`@speed/i18n` -- components never ship text in code, and the workspace's
`no-literal-text` ESLint rule refuses it there. The TOTP enrolment pair
takes every sentence and accessible name from props instead: the
enrolling surface owns the otpauth parse and the wording, so the pair
reads no bundle of its own.

## What ships

| Module | Exports |
|---|---|
| `theme/createAppTheme.ts` | `createAppTheme`, `AppTheme`, `AppThemeMode`, `AppThemeModePreference` |
| `theme/AppThemeProvider.tsx` | `AppThemeProvider`, `AppThemeProviderProps`, `useAppThemeMode`, `AppThemeModeControl` |
| `theme/system-color-mode.ts` | (internal) `useSystemColorMode` |
| `components/PageLayout.tsx` | `PageLayout`, `PageLayoutProps` |
| `components/PageHeader.tsx` | `PageHeader`, `PageHeaderProps`, `PageHeaderBreadcrumb` |
| `components/ActionRow.tsx` | `ActionRow`, `ActionRowProps`, `ActionRowSize`, `ActionButton`, `ActionButtonProps`, `ActionButtonUnavailableExplanation`, `ActionEmphasis`, `ActionTone` |
| `activation-guard.ts` | `useActivationGuard`, `ActivationGuardState` |
| `inert-background.ts` | `useInertBackground`, `useInertSelectMenu`, `InertSelectMenuProps` |
| `components/EmptyState.tsx` | `EmptyState`, `EmptyStateProps`, `EmptyStateVariant`, `EmptyStateHeadingLevel`, `EmptyStateNoHeading` |
| `components/ConfirmDialog.tsx` | `ConfirmDialog`, `ConfirmDialogProps`, `ConfirmDialogVariant` |
| `components/SidePanel.tsx` | `SidePanel`, `SidePanelProps`, `SidePanelSize` |
| `components/FileUploader.tsx` | `FileUploader`, `FileUploaderProps`, `FileUploaderRow`, `FileUploaderRowStatus` |
| `components/FormField.tsx` | `FormField`, `FormFieldProps`, `FormFieldRenderState`, `REQUIRED_ERROR_KEY` |
| `components/FormLayout.tsx` | `FormLayout`, `FormLayoutProps`, `FormLayoutColumns` |
| `components/PhoneNumberField.tsx` | `PhoneNumberField`, `PhoneNumberFieldProps` |
| `phone-number.ts` | `toE164`, `validatePhoneNumber`, `formatNationalPhoneNumber`, `parseInternationalPhoneNumber`, `nationalNumberDigits`, `defaultPhoneCountry`, `phoneCountries`, `phoneCountryCallingCode`, `phoneCountryName`, `isPhoneCountry`, `PhoneNumberParts`, `PhoneNumberValidation` |
| `email-address.ts` | `parseEmailAddress`, `EMAIL_ADDRESS_MAX_BYTES` |
| `user-agent.ts` | `summarizeUserAgent` |
| `zod-form-resolver.ts` | `zodFormResolver`, `INVALID_ERROR_KEY` |
| `components/DataTable.tsx` | `DataTable`, `DataTableColumn`, `DataTableColumnCellWrap`, `DataTableColumnContentMaxWidth`, `DataTableColumnPriority`, `DataTableSort`, `DataTableSortDirection`, `DataTableFilter`, `DataTablePagination`, `DataTableProps`, `PRIMARY_COLUMN_MAX_WIDTH`, `LONG_TEXT_COLUMN_MAX_WIDTH`, `primaryColumnMaxWidthSx` |
| `components/TablePager.tsx` | `TablePager`, `TablePagerProps` |
| `components/InlineError.tsx` | `InlineError`, `InlineErrorProps`, `errorCodeOf`, `httpStatusOf` |
| `components/AnnouncementRegion.tsx` | `AnnouncementRegion`, `AnnouncementRegionProps` |
| `components/InlineSuccess.tsx` | `InlineSuccess`, `InlineSuccessProps` |
| `components/RefreshButton.tsx` | `RefreshButton`, `RefreshButtonProps` |
| `use-page-refresh.ts` | `usePageRefresh`, `pageRefreshRead`, `PageRefresh`, `PageRefreshRead`, `PageRefreshReadHandle`, `PageRefreshSettled` |
| `components/CopyButton.tsx` | `CopyButton`, `CopyButtonProps` |
| `components/OneTimeValuePanel.tsx` | `OneTimeValuePanel`, `OneTimeValuePanelProps`, `OneTimeValuePanelDetail` |
| `components/TotpQrCode.tsx` | `TotpQrCode`, `TotpQrCodeProps` |
| `components/TotpEnrollmentPanel.tsx` | `TotpEnrollmentPanel`, `TotpEnrollmentPanelProps`, `TotpEnrollmentParameter`, `TotpEnrollmentSecret` |
| `display-time-zone.tsx` | `DisplayTimeZoneProvider`, `DisplayTimeZoneProviderProps`, `useDisplayTimeZone` |
| `use-format-instant.ts` | `useFormatInstant`, `useFormatInstantSegments`, `useResolvedTimeZone`, `UseFormatInstantOptions` |
| `phone-country-default.tsx` | `PhoneCountryDefaultProvider`, `PhoneCountryDefaultProviderProps`, `usePhoneCountryDefault` |
| `components/WriteFeedbackRegion.tsx` | `WriteFeedbackRegion`, `WriteFeedbackRegionProps` |
| `write-feedback.ts` | `useWriteFeedback`, `WriteFeedback`, `WriteOutcome` |
| `components/ListSkeleton.tsx` | `ListSkeleton`, `ListSkeletonProps` |
| `components/AsyncSection.tsx` | `AsyncSection`, `AsyncSectionProps`, `AsyncSectionErrorState`, `AsyncSectionEmptyState`, `AsyncSectionStaleState` |
| `components/HumanVerification.tsx` | `HumanVerification`, `HumanVerificationProps`, `HumanVerificationScope`, `HumanVerificationGate`, `HumanVerificationGateSet`, `HumanVerificationStatus`, `HumanCaptchaChallenge`, `HumanCaptchaForm` |
| `visually-hidden.ts` | `visuallyHiddenSx` |
| `touch-target.ts` | `touchTargetSx` |
| `page-landing.ts` | `focusPageLanding` |
| `resources.ts` | `UI_KIT_NAMESPACE`, `uiKitResources` |

Everything else (`src/internal/`) is shared component plumbing and is
deliberately not exported. Each component family's contract is
documented below; the type-level contract is the source of truth.

## Quick start

A host bootstraps its i18n instance once, registers the ui-kit
namespace once, and wraps the app in the two providers:

```tsx
import { createI18n, I18nextProvider, registerNamespace } from '@speed/i18n'
import {
  AppThemeProvider,
  UI_KIT_NAMESPACE,
  uiKitResources,
} from '@speed/ui-kit'

const i18n = createI18n() // negotiates the start language
registerNamespace(i18n, UI_KIT_NAMESPACE, uiKitResources)

export function App() {
  return (
    <I18nextProvider i18n={i18n}>
      <AppThemeProvider i18n={i18n}>
        {/* screens compose PageHeader, DataTable, ConfirmDialog, ... */}
      </AppThemeProvider>
    </I18nextProvider>
  )
}
```

`registerNamespace` validates before it mutates: both languages must be
covered by bundles with identical leaf key sets, so a missing
translation is a boot-time error, never a silent gap. It must run
exactly once per instance -- never inside a component or provider, or
the double-registration guard throws. This exact composition is
compiled and executed by the package suite (`src/usage-example.test.tsx`),
so the documented usage cannot drift from the API.

An upload panel can share the same host screen under the same
contract. `FileUploader` is fully controlled like every component in
the family: the queue is host-owned `rows` state and every interaction
reports up through a callback (`onSelectFiles` for a pick or drop,
`onCancel` / `onRetry` / `onRemove` keyed by row id). The host below
owns the Files it picked (a retry hands the same bytes back), owns one
`AbortController` per transfer -- so cancelling a row or leaving the
screen aborts the round trip -- and runs its own transport code: one
logical POST per file to the host's storage endpoint, reporting
progress slices and translating an unsuccessful answer into the row's
error text. `FileUploader` never fetches, never holds a File past the
event handler that reported it, and renders exactly the rows it is
given:

```tsx
import { useEffect, useRef, useState } from 'react'
import { FileUploader } from '@speed/ui-kit'
import type { FileUploaderRow } from '@speed/ui-kit'

/**
 * The upload endpoint the host's transport sends its one round trip
 * per file to. A real host's upload code calls a generated api-sdk
 * storage operation here -- the merged API document ships no storage
 * fragment, so no such operation exists -- and this is an explicitly
 * labelled fixture placeholder: ui-kit ships no endpoint, and the
 * suite pins the transport shape without pretending to know a wire
 * protocol.
 */
const STORAGE_UPLOAD_URL = 'https://uploads.example.test/objects'

/** True when the given rejection is an abort signal's AbortError. */
function isAbortError(error: unknown): boolean {
  if (error instanceof DOMException) {
    return error.name === 'AbortError'
  }
  return error instanceof Error && error.name === 'AbortError'
}

/**
 * The host's upload transport: one logical POST of the picked bytes per
 * file to the host's storage endpoint, reporting progress slices around
 * the round trip and translating an unsuccessful answer into the row's
 * error text. The fetch is the host's own call -- FileUploader never
 * sees a URL, a signal or a body.
 */
async function uploadToStorage(
  file: File,
  signal: AbortSignal,
  onProgress: (fraction: number) => void,
): Promise<void> {
  onProgress(0.25)
  const body = await file.arrayBuffer()
  const response = await fetch(STORAGE_UPLOAD_URL, {
    method: 'POST',
    headers: { 'content-type': file.type },
    body,
    signal,
  })
  if (!response.ok) {
    throw new Error(`The upload answered ${response.status}.`)
  }
  onProgress(0.75)
}

/**
 * The example upload panel: the host that owns the queue. `rows` is host
 * state -- FileUploader renders exactly what this component writes --
 * and each picked File stays in a host map, because a retry hands the
 * same bytes back to the transport. One AbortController per transfer
 * gives the host both cancellations (abort + drop the row) and the
 * unmount abort; FileUploader itself contributes no state, no fetch and
 * no transfer.
 */
function UploadPanel() {
  const [rows, setRows] = useState<readonly FileUploaderRow[]>([])
  const filesRef = useRef(new Map<string, File>())
  const controllersRef = useRef(new Map<string, AbortController>())
  const nextIdRef = useRef(1)

  // Leaving the screen aborts every transfer this panel owns.
  useEffect(() => {
    const controllers = controllersRef.current
    return () => {
      for (const controller of controllers.values()) {
        controller.abort()
      }
    }
  }, [])

  const patchRow = (id: string, patch: Partial<FileUploaderRow>): void => {
    setRows((current) =>
      current.map((row) => (row.id === id ? { ...row, ...patch } : row)),
    )
  }

  const dropRow = (id: string): void => {
    setRows((current) => current.filter((row) => row.id !== id))
  }

  const transfer = (
    id: string,
    file: File,
    controller: AbortController,
  ): void => {
    uploadToStorage(file, controller.signal, (progress) =>
      patchRow(id, { progress }),
    )
      .then(() => {
        controllersRef.current.delete(id)
        filesRef.current.delete(id)
        patchRow(id, { status: 'succeeded' })
      })
      .catch((error: unknown) => {
        controllersRef.current.delete(id)
        if (isAbortError(error)) {
          // Cancelled (its row was already dropped) or the panel
          // unmounted: there is nothing left to render.
          return
        }
        patchRow(id, {
          status: 'failed',
          error: error instanceof Error ? error.message : String(error),
        })
      })
  }

  const handleSelectFiles = (files: readonly File[]): void => {
    for (const file of files) {
      const id = `upload-${nextIdRef.current}`
      nextIdRef.current += 1
      filesRef.current.set(id, file)
      const controller = new AbortController()
      controllersRef.current.set(id, controller)
      setRows((current) => [
        ...current,
        { id, name: file.name, status: 'uploading' },
      ])
      transfer(id, file, controller)
    }
  }

  const handleCancel = (id: string): void => {
    controllersRef.current.get(id)?.abort()
    filesRef.current.delete(id)
    dropRow(id)
  }

  const handleRetry = (id: string): void => {
    const file = filesRef.current.get(id)
    if (file === undefined) {
      return
    }
    const controller = new AbortController()
    controllersRef.current.set(id, controller)
    patchRow(id, {
      status: 'uploading',
      progress: undefined,
      error: undefined,
    })
    transfer(id, file, controller)
  }

  const handleRemove = (id: string): void => {
    filesRef.current.delete(id)
    dropRow(id)
  }

  return (
    <FileUploader
      multiple
      rows={rows}
      onSelectFiles={handleSelectFiles}
      onCancel={handleCancel}
      onRetry={handleRetry}
      onRemove={handleRemove}
    />
  )
}
```

A transport that rejects before touching the network -- pre-flight
validation (size, type, count) is the host's job -- puts the row into
the failed state showing the rejection's message (host-written and
host-translated, the same contract as the form family's error text);
the row's retry affordance reports up and the host hands the same
`File` back to its transport with a fresh context. Settles announce
once each in a single polite live region -- a row the host appends
already failed (no uploading phase was ever rendered) announces like a
settle that passed through uploading -- and a retry clears the region
first, so an identical later failure re-announces instead of sitting
silent; a second same-name row reaching the same outcome as a standing
announcement re-announces through a clear-then-refill on the next tick.
This exact composition -- the `UploadPanel` above rendered beside the
`MembersPage` of `src/usage-example.test.tsx` (a `DataTable` screen
whose sorting, selection, filtering and pagination are all controlled
from host state), the panel's transport a scripted fetch stub answering
one genuine `Response` per round trip in the order the files were
picked -- is compiled and executed by the package suite, so the
documented usage cannot drift from the API.

## The theme factory

Token layers are diffs, applied over the built-in defaults in order:

```ts
const appTheme = createAppTheme(projectTokens, tenantOverrides, mode)
// appTheme.tokens -- the merged token tree
// appTheme.theme  -- the locale-free MUI theme built from it
```

The third argument is the color mode (`'light' | 'dark'`, default
`'light'`), which sets `palette.mode`. The token tree's text, background
and divider colors serve light mode; dark mode reads background / text
from the dark end of the dark ramp (`color.neutralDark`, else
`color.neutral`) rather than carrying a second palette. The dark
`palette.divider` is the preset's optional `color.dividerDark`, falling
back to the dark ramp's 700; the divider and table-row rules fall back to
`alpha(text.primary, 0.16)` instead when `dividerDark` is absent. The
semantic roles follow the same direction: each role's `main` tone is
chosen for light surfaces and its `lightDark` tone (else `light`) for
dark ones, so in dark mode `main` and `light` map to that tone and
`contrastText` to the dark ramp's 900 -- a filled control keeps a
readable label. MUI paints the hover background of its contained controls
(Button, filled Chip, Fab) from the role's `dark` slot, where the token's
deepest tone would drop that label below 4.5:1; dark mode therefore maps
`dark` to the dark-mode tone mixed 20% toward white, a visible hover step
that keeps the label readable. A brand recolor names `main` (light
surfaces) and `lightDark` (dark surfaces): the default tree gives
`lightDark`, so overriding only `main` or `light` leaves dark mode on the
default tone.
`createAppTheme` accepts only a resolved mode. The preference is a
separate type, `AppThemeModePreference` (`'light' | 'dark' | 'system'`).
`AppThemeProvider` holds that preference in its own state (starting at its
`defaultMode` prop, `'light'`) and resolves `'system'` against
`prefers-color-scheme: dark`, subscribing to the media query while the
preference is `'system'`. A missing `matchMedia`, one that throws, and the
server snapshot all resolve to `'light'`. `useAppThemeMode` exposes the
resolved `mode`, the `preference`, and `setPreference` -- a host renders
its own control against that hook and the whole subtree re-renders with
the new palette:

```tsx
import { useAppThemeMode } from '@speed/ui-kit'

function ModeChoice() {
  const { preference, setPreference } = useAppThemeMode()
  return (
    <select
      value={preference}
      onChange={(event) =>
        setPreference(event.target.value as 'light' | 'dark' | 'system')
      }
    >
      <option value="light">Light</option>
      <option value="dark">Dark</option>
      <option value="system">Follow device</option>
    </select>
  )
}
```

Each layer is optional and merges copy-on-write through the tokens
package's `deepMerge` (no input mutation; untouched branches stay shared
by identity). The default tree those branches stay shared with is
deep-frozen at assembly in `@speed/tokens`, so a write through a shared
branch of the merged result throws in strict mode rather than polluting
the defaults; only branches an override rebuilt are writable, and a write
there is local to that result. The factory then maps the merged tree onto
MUI's theme surface:

| Token section | MUI theme slot | Adapter decision |
|---|---|---|
| `color.semantic.<role>` | `palette.<role>` (main/light/dark/contrastText) | light mode: key-for-key; dark mode: `main` and `light` map to the role's `lightDark` tone (else `light`), `contrastText` to the dark ramp's 900, and `dark` to that tone mixed 20% toward white (MUI's hover fill under that label) |
| `color.neutral` / `color.neutralDark` | `palette.grey` | light mode reads `neutral`, dark mode `neutralDark` (else `neutral`); steps 50-900 by number; A100/A200/A400/A700 alias the same-number steps (MUI's own grey aliasing); tone 950 has no MUI slot and stays token-only |
| `color.text/background/divider/dividerDark` | `palette.text/background/divider` | light mode maps `text` and `background` directly, dark mode reads the dark ramp (text 50/300/500, background 900/800); MUI has no `dividerDark` slot, so light `palette.divider` is `divider` and dark `palette.divider` is `dividerDark`, or the dark ramp's 700 when absent; the divider and table-row rule colour is described with the divider |
| `color.action` | `palette.action.disabled` / `disabledBackground` | the active mode's pair: `disabled` colors an unavailable control's text, icon and outline, `disabledBackground` a contained one's fill; MUI's `disabledOpacity` stays, and a tree without `action` keeps MUI's disabled colors |
| `typography.fontFamily.sans` | `typography.fontFamily` | direct; the stack ends in CJK-capable fallbacks |
| `typography.fontFamily.mono` | `typography.fontFamilyMono` | module augmentation on MUI's typography surface (MUI has no monospace slot); read it like `fontFamily`, including from `sx` callbacks |
| `typography` sizes/weights | `typography` variant roles | h1-h6 from 5xl..lg (tight line height, semibold); subtitle1/2 from md/sm (normal, medium); body1/2 from md/sm (normal, regular); button from sm (medium); caption from xs; overline from xs (semibold, wide spacing). Converted to rem on MUI's 16px default base; `fontWeight.light` has no token and keeps MUI's 300 |
| `spacing.unit` | the theme spacing unit | the token unit IS the MUI unit (probe-verified against MUI 9.5.0: a numeric spacing option sets the base, so `theme.spacing(n) === n x unit`) |
| `shape.borderRadius` | `shape.borderRadius` | direct |
| `shape.controlRadius` | `shape.controlRadius`, and the `MuiOutlinedInput` root radius | module augmentation on MUI's shape (MUI has no such slot); the factory always fills it, with `shape.borderRadius` when the token is absent. Every outlined input (text field, multiline, select, autocomplete, `PhoneNumberField`) takes it through the one root override, so a preset can keep large surface corners without capsule-shaped fields; buttons, chips, cards and menus stay on `shape.borderRadius`. Page code does not set the input radius in `sx`, which would outrank the theme |
| `shape.nestedRadius` | `shape.nestedRadius`, and the radius of an outlined card nested in another raised surface | module augmentation on MUI's shape; the factory always fills it, with `shape.borderRadius` when the token is absent. The outlined-card variant rounds a card inside an outlined card, a dialog, a drawer or a popover paper at it, and only where it differs from `shape.borderRadius`, so a theme without it renders unchanged |
| `breakpoints.values` | `breakpoints.values` | direct (slot names are MUI's own) |
| `zIndex.values` | `zIndex` | direct (slot names are MUI's own) |
| `shadows` (6 elevation slots) | `theme.shadows` (25-entry ramp) | each elevation i uses the nearest token slot at or below i, floored, never exceeding the design scale; `none` at 0 |
| touch-target floor | `components.*.styleOverrides` | each MUI base control gets a 44x44 minimum width and height under `@media (pointer: coarse)`; a precise pointer gets no declaration |

**The theme carries the touch-target floor.** On a coarse pointer every
MUI base control reaches 44x44 through the theme alone: `Button`,
`IconButton`, `Checkbox`, `Radio`, `Switch`, `ListItemButton`, the
remaining controls rooted in `ButtonBase` (`Tab`, `MenuItem`,
`ToggleButton`, `CardActionArea`, `TableSortLabel`), `InputBase`'s root
and input slot, `Link`, and a clickable `Chip` (a status chip keeps its
compact size). The `Link` rule also makes the inline anchor an
`inline-flex` box, because a minimum height has no effect on a
non-replaced inline box. A precise pointer emits none of these
declarations, so desktop rendering is unchanged. The rules live in
`src/theme/touch-floor.ts`; `touchTargetSx` remains the fallback for
interactive elements outside MUI's controls.

The returned theme is locale-free on purpose: MUI's built-in texts
(table pagination, tooltips) are language-bearing, so the locale merge
happens at render time. `AppThemeProvider` does it for you -- it merges
the MUI locale of `i18n.language` over the base theme, subscribes to
`languageChanged` so MUI texts follow every switch, and renders the
theme-aware `CssBaseline` once, which also sets the document root's
`color-scheme` to the active mode. A language outside the MUI locale table
never throws mid-render: the i18n supported set is host-chosen and may
include languages the two MUI mappings do not cover, and MUI's built-in
texts then fall back to the en-US MUI locale while the app's own
translations keep rendering in the active language. Its props are the
i18n instance, the optional two token layers, the initial color-mode
preference (`defaultMode`, default `'light'`, may be `'system'`), and
children. Hosts composing their
own theme tree do the same merge explicitly:

```ts
import { createTheme } from '@mui/material/styles'
import { muiLocaleFor } from '@speed/i18n/mui-locale'
const theme = createTheme(appTheme.theme, muiLocaleFor(i18n.language))
```

The provider deliberately renders no `I18nextProvider` and registers no
namespace: both belong to the host bootstrap.

## Components

All components share one contract: **fully controlled**. Every piece of
state is owned by the host and flows through props; a component echoes
state back and fires change callbacks. Components never fetch on their
own transport, never mutate data, never keep business state -- so the
same component works in a form, a modal and a server-rendered screen
without surprises. The one read seam is `usePageRefresh`: it calls the
`refetch` of the query handles the host passes, reads those handles
structurally, and imports no query client or transport (see its section).
`FileUploader` follows the same contract: its queue renders from
host-owned `rows` props, and every pick, cancel, retry and remove
reports up through a callback -- an upload in flight is host state,
running in the host's own transport code, and the component never holds
a File past the event handler that received it. The one
interaction-local details anywhere in the family are ConfirmDialog's
acknowledgement tick (interaction state that resets whenever the
dialog closes) and `useInertSelectMenu`'s open state, which a `Select`
must be controlled by for the background hook to follow its menu;
nothing else is local, and no component fetches or keeps business
state.

### Modal overlay backgrounds (useInertBackground + useInertSelectMenu)

MUI hides the page behind an open `Dialog`, `Drawer`, `Menu` or `Select`
from assistive technology with `aria-hidden`, but leaves it in the tab
order. `useInertBackground(open, overlayRef)` closes that gap: in the
layout phase of the commit that opens the overlay it marks every
background sibling of the overlay's path to `body` `inert`, and in the
layout cleanup of the closing commit it lifts the attribute -- before
MUI's focus trap restores focus, so the opener is reachable again when it
does. Holds are counted per element: stacked overlays release only their
own share, and a host-set `inert` is neither recorded nor removed. Nodes
inserted into `body` while the overlay is open are not marked, matching
MUI's `aria-hidden` behaviour; a host that adds a portal mid-overlay owns
its own hiding.

**Handing focus back is the hook's contract, not only MUI's.** At the
opening commit it records the focused element as the restore target -- the
element the host will want focused again when the overlay closes -- unless
that element is inside an overlay that is itself closing, in which case it
is about to leave the document. On close it focuses the record if the
element is still connected; with no record, or a record that has left the
document, it does nothing and focus follows MUI's trap or the host. This is
what makes a non-`keepMounted` `Dialog` or `Drawer` return focus under
StrictMode, whose simulated unmount discards MUI's own record. A select
wired through `useInertSelectMenu` also gets a clean close here: when its
menu root leaves the document without `onClose` (the select unmounted while
open), the hook clears its open state and releases the background.

`overlayRef` points at the overlay's modal root -- the `ref` a `Dialog`,
`Drawer` or `Menu` forwards -- so the overlay's own subtree and its
ancestors are never marked. A non-`keepMounted` portal mounts a commit
after it opens. When nothing else is closing in that commit, the hook
decides the background at once (with no root yet, every child of `body`
counts); when another overlay is still exiting, it waits for this portal
in bounded timer steps and scopes the background to that root, so the
exiting overlay can finish restoring focus into the page. A `keepMounted`
overlay's portal is already in the document, so it never takes that wait
path and its background is decided in the opening commit. The wait path
runs on zero-delay timers, so a jsdom test that installs fake timers must
advance them before the background appears. `ConfirmDialog` and `SidePanel` call the hook
themselves; any other component that renders a MUI modal directly calls it
too. The hook never reads or writes `aria-hidden`; MUI keeps managing that
attribute on its own schedule.

A `Select` keeps its menu open state internally, so it needs
`useInertSelectMenu()`, which owns that state and returns the four props
the select needs; `MenuProps.ref` reaches the menu's modal root:

```tsx
function ChoiceSelect() {
  const menu = useInertSelectMenu()
  return (
    <TextField
      select
      label="Choice"
      value={value}
      onChange={onChange}
      slotProps={{ select: menu }}
    >
      <MenuItem value="a">Alpha</MenuItem>
      <MenuItem value="b">Beta</MenuItem>
    </TextField>
  )
}
```

A hook cannot run inside a loop, so a row of selects is one small
component per select. `MenuProps.ref` is a callback ref that stores the
menu's modal root in the hook's own `RefObject`; a caller that already
passes `MenuProps` composes that callback with its own.

### PageLayout

The page frame a routed page renders its content in: a `PageHeader` (title,
description, breadcrumbs, actions) followed by the page content at one theme
spacing step, inside an inline-size containment context so the page's own
responsive rules resolve against the width it actually gets -- the shell's
navigation open or collapsed, a narrow panel -- rather than the viewport.

The frame owns the page's vertical rhythm and its containment, and nothing
else. It takes the width the host's shell gives it and never caps its own
width: the shell owns the outer padding and any measure, so two pages of one
product sit on the same rails and widen together when the navigation
collapses. A page with nothing but a header passes no children. Props:
`title` (ReactNode, required), `description?`, `breadcrumbs?`, `actions?`,
`children?`, `sx?` (a page-specific exception, not the place to restate the
frame's own rules).

### PageHeader

The page-level heading block: title as a semantic `h1` (one per page),
an optional breadcrumb trail above it, an optional description in
secondary body text, an optional trailing action area.

The breadcrumb trail is a `breadcrumbs?: PageHeaderBreadcrumb[]` of
`{ label, href?, onClick? }` steps rendered inside MUI's `Breadcrumbs`
within a `nav` landmark. The link contract: a crumb with `href`
renders as a link (attach navigation-interception handlers through
`onClick`); a crumb without `href` renders as plain text and is never
interactive. The last crumb stands for the current page and is marked
`aria-current="page"` whether it links or not. Labels are caller
content -- render them already translated, matching the rest of this
component's props. The nav's accessible name (`pageHeader.breadcrumbNav`)
and the label of MUI's collapse-expand button, shown once a trail
exceeds eight crumbs (`pageHeader.showFullPath`), are the component's
only built-in strings, taken from the ui-kit namespace like every other
component's text -- MUI's stock expand label is an English literal and
never ships unreplaced. Props: `title` (ReactNode, required),
`breadcrumbs?`, `description?`, `actions?`, `sx?`.

### EmptyState

The three stock placeholders, chosen by `variant`: `'empty'` (no data
yet), `'noPermission'` (viewer not allowed) and `'error'` (load
failed). Each variant ships built-in bilingual title and description
from the namespace; `title`, `description`, `action` and `icon` props
override or extend them, for when the stock wording does not fit (an
error with its own retry story). The icon is decorative by contract
(`aria-hidden`) -- text carries the meaning, and a custom `icon` should
stay decorative or come with its own label.

The title renders as a real heading element, and `headingLevel`
(`'h1'`-`'h6'`, default `'h6'`) picks WHICH one: `EmptyState` is
routinely the sole content of a section whose own heading it stands in
for (an empty list, a failed load), so it has no page-structure
knowledge of its own -- only the host knows what heading, if any,
precedes it on the real page. Pass the level that continues that page's
own order without a skip; the `'h6'` default only preserves the
behavior every caller had before this prop existed, it is not usually
the right level. The visual size stays fixed regardless of
`headingLevel` -- MUI's `component` override changes the semantic tag,
never the `variant="h6"` look, the same style/semantics split
`PageHeader`'s `h1` and every section's own `h2` already rely on. The
same obligation extends to an empty `DataTable`'s stock placeholder:
`DataTable` forwards the level through its own `emptyHeadingLevel`
prop (default `'h6'`, unchanged for hosts that do not pass it).

A placeholder that must NOT enter the heading outline -- an empty state
sitting under a page heading that already names the space ("No
notifications" under a "Notifications" h1) -- passes
`headingLevel="none"`: the title then renders as a non-heading block (a
`<div>`, never a `<p>` -- a styled `<p>` would itself trip axe's
p-as-heading rule) and the whole placeholder becomes one `role="status"`
region, announced politely without claiming a heading level.

### ActionRow and ActionButton (the action row)

The one action row for page, dialog and row actions. `ActionRow` is a
layout container and nothing more: it lays its children out as a single group
against the right edge, keeps adjacent controls exactly one spacing unit
apart (`theme.spacing(1)`), and wraps rather than overflowing when the
width runs out. The primary action is the last child, so it closes the
group at the right end. Callers order their actions that way; they do not
push one button to the far side with `marginLeft: 'auto'` -- an action row
is one group, never two ends.

`ActionButton` is the row's button. Its weight and colour come from two
independent slots, and `variant` / `color` are deliberately not accepted
so a call site cannot introduce a button face of its own:

- `emphasis="secondary"` (the default) with `tone="default"`: a `text`
  button, for the row's secondary actions (cancel, back, change).
- `emphasis="primary"` with `tone="default"`: a `contained` button. A
  row carries at most one, and it is the rightmost action.
- `emphasis="moderate"` with `tone="default"`: an `outlined` button in
  the primary role, for an ordinary action that needs a visible boundary
  without being the primary one (request an ownership transfer, add a
  second factor). With `tone="danger"` it is the danger secondary face.
- `tone="danger"`: the error palette role. It is filled (`contained`)
  when the action carries the primary emphasis and outlined when it is
  secondary, for irreversible actions (delete, revoke, deactivate).
  While unavailable it keeps the error role rather than the neutral
  disabled face: its label and outline take `error.main` at 0.76 alpha
  and its fill `error.main` at 0.16, the label at 3:1 on that fill.

`size` is the surface's decision, not the button's: page forms and
dialogs pass `'medium'` (the default), table rows and menus pass
`'small'`. `ActionRow` hands its size to every `ActionButton` below it;
an `ActionButton` used outside a row takes the same prop directly.
Some control groups are not action rows and keep their own layout:
`EmptyState.action` (a centred retry), and inline control clusters beside
text in a data or title row that carry one class of secondary action
(the console's SSO domain verify/remove pair, the demo account page's
single add control on a settings title row, the SMS sign-in code step's
resend/edit pair). Neither kind uses an automatic
margin -- the text before the cluster takes the free width, so the
cluster lands at the row end. Every page form, dialog, step and row
actions block uses `ActionRow`.

`ActionButton` never renders a natively disabled control: a control that
leaves the focus order takes a keyboard user's place with it. Two props
replace native disabling, and both keep the button focusable, carry
`aria-disabled="true"` and swallow activation -- `onClick` is not called,
the activation's `preventDefault()` keeps a submit button from submitting,
and the event still propagates:

- `busy`: the action this button started is in flight. It adds
  `aria-busy="true"` and a centred progress indicator; the label stays in
  the layout and the accessibility tree (painted transparent), so the
  width and the accessible name do not change, and the indicator is a
  progressbar named by the button.
- `unavailable`: the action cannot run now -- its precondition is unmet,
  or a write is in flight in a scope whose context this button changes.

An unavailable button explains itself one of two ways.
`unavailableReason` takes translated text: the button renders it visually
hidden, links it through `aria-describedby` and shows it in a tooltip on
hover and focus. `unavailableDescribedBy` takes the id of text already on
the page; the button adds it to `aria-describedby` and renders nothing
itself. A caller-supplied `aria-describedby` stays first either way. With
neither, the button carries `aria-disabled` alone -- the shape a write in
flight leaves on a contextual control. A busy button gives no reason.

```tsx
import { ActionButton, ActionRow } from '@speed/ui-kit'

<ActionRow>
  <ActionButton onClick={close}>Cancel</ActionButton>
  <ActionButton type="submit" emphasis="primary" busy={saving}>
    Save
  </ActionButton>
</ActionRow>
```

### useActivationGuard (a focusable control's activation guard)

`useActivationGuard(handler, { busy, unavailable })` returns a handler
with one identity for the component's lifetime. While `busy` or
`unavailable` holds, a call never reaches `handler`; when the call's
first argument is a submit event (a React `FormEvent` or a native
`SubmitEvent`), the guard calls `preventDefault()`, so the browser does
not submit the form. Any other argument is left untouched: a change event
is not cancelled, because a controlled value does not change when its
handler is swallowed. Otherwise the original arguments reach `handler`; a
promise it returns is neither awaited nor has its rejection taken over,
so react-hook-form's `handleSubmit(...)` result can be passed as it is.

The guard holds no write state, reads no feedback scope and never touches
focus. It is the stop for a control that cannot be natively disabled
without dropping a keyboard user's focus, and it judges by the latest
committed render, so a state change applies to the next activation:

```tsx
const pending = feedback.pending
const submit = useActivationGuard(handleSubmit(onValid), { busy: pending })
const toggle = useActivationGuard(onSettingChange, { busy: pending })

<form onSubmit={submit}>...</form>

<Switch
  checked={enabled}
  onChange={toggle}
  slotProps={{ input: { 'aria-disabled': pending || undefined } }}
/>
```

Use it for a form's `onSubmit` (an `ActionButton` submit button guards the
same way, so the two layers agree), a change-saves-immediately switch or
checkbox, and any button-shaped control that cannot become an
`ActionButton`. The control carries `aria-disabled="true"` itself and
stops passing `disabled`.

### ConfirmDialog

The controlled confirmation modal. `open` shows it, `onConfirm` /
`onCancel` report the two exits; Escape and backdrop clicks call
`onCancel`, never `onConfirm`. `confirmLoading` renders the confirm
button busy and freezes both exits. Variants: `'default'`, and
`'danger'` for confirmations that take away access or data, which paints
the confirm button in the error palette role and leads the title with a
decorative error-coloured warning icon. One click on the confirm
button fires `onConfirm`; the dialog never re-labels itself and waits for
a second click. A heavier action is weighted by a precondition instead:
either the host's own field in `children` gated through
`confirmDisabled`, or `acknowledgement`, which renders a required
checkbox after the message and keeps the confirm button unavailable
(focusable, with the `confirmDialog.acknowledgeRequired` reason) until it
is ticked; every opening starts unticked, and confirming leaves it
ticked while the host keeps the dialog open busy. A danger dialog puts
initial focus on Cancel; `initialFocus="host"` leaves it to an
`autoFocus` field in `children`. Hosts should pass the real business
content as
`title`/`message` (any ReactNode, so their own translations flow
naturally); buttons fall back to namespace defaults.

The two exits render as one action row: Cancel is the secondary action on
the left and the confirm closes the group on the right. The row pads three
spacing steps horizontally and two vertically, so the confirm button sits as
far from the paper edge as the message does.

`children` renders host content inside the dialog below the message (a
host field, a detail list); it is deliberately **not** part of
`aria-describedby`, so the message stays the dialog's
description. `confirmDisabled` makes the confirm button unavailable on
its own -- a host-owned precondition independent of the busy state;
combined with `acknowledgement`, both must be satisfied. `confirmDisabledReason`
supplies the translated text the button carries as its description while
the flag holds and takes priority over the acknowledgement reason; without
it the button explains nothing. Each defaults to absent and changes
nothing for existing callers.

### SidePanel

The controlled modal side panel for a secondary task that needs more
room than a dialog but still lets the operator refer to the page behind
it -- a list row's detail, a create form wider than a confirmation.
`open` shows it; the close button, Escape and a backdrop click all report
`onClose` and nothing closes itself, so the host may refuse a close (an
unsaved-content guard, a confirmation first). `busy` makes all three
close paths inert: the close button is unavailable (focusable,
`aria-disabled`) and Escape and backdrop clicks do not report. `onExited`
fires once when the exit transition
ends: by then the page behind is reachable again and the panel is still
in the document, and the content unmounts in the render commit
immediately after. During the exit the panel renders whatever children
the host gave it, so a host that clears its content in the same state
batch as the close gets a blank slide-out, and one that needs the
content until the end clears it in `onExited`.

The panel is anchored to the right edge and fills the viewport height.
Its header (title, optional description, close control) is fixed and the
content area is the only scroll layer. An optional `actions` footer sits
below that layer, fixed in turn, and renders as one right-aligned action
row -- the task's submit and cancel stay reachable while the body
scrolls. `size` picks the width tier from
the viewport's `sm` up -- `'medium'` (the default) is 36rem, `'wide'` is
52rem -- and below `sm` the panel fills the viewport width. The panel
stacks at `theme.zIndex.modal`, above the AppShell AppBar (which sits at
`theme.zIndex.drawer + 1`); dialogs use the same tier and sit above an
open panel by mounting later.

The title renders as an `h2` (the page heading is `PageHeader`'s `h1`,
so the panel's own sections continue at `h3`) and names the dialog;
`description`, when given, becomes its accessible description. `title`
and `description` are host content -- pass them already translated. The
close control's accessible name comes from `closeLabel`, defaulting to
the namespace's `sidePanel.closeLabel`. Focus follows MUI's modal
behaviour: opening moves focus into the panel, Tab loops inside it, and
closing restores focus to the opener; if the opener has left the
document, focus falls back to `body` and the host places it in
`onExited`.

```tsx
<SidePanel
  open={selectedId !== null}
  title="Account details"
  description="Review the account and its sessions."
  size="wide"
  busy={saving}
  onClose={() => setSelectedId(null)}
  onExited={() => setSavedNotice(null)}
>
  <AccountDetail id={selectedId} />
</SidePanel>
```

Props: `open`, `title` (required), `description?`, `size?`, `busy?`,
`closeLabel?`, `actions?`, `children`; callbacks `onClose` (required),
`onExited` (required).

### The form family (FormField + FormLayout)

The form family's shape: screens own a react-hook-form `useForm`
instance, `FormLayout` supplies the skeleton and context, `FormField`
adapts one field. Validation runs through a zod schema wired in as the
form's resolver by `zodFormResolver` (below); a screen with no zod
schema can still pass RHF `rules` to `FormField` directly. Automatic
derivation of a schema from the generated types is not implemented (see
Deferrals).

**FormLayout** -- the skeleton: installs the `FormProvider` context (so
`FormField` children need no `control` prop), renders the `<form>` with
RHF's `handleSubmit` wired when `onSubmit` is given (native browser
validation off -- `noValidate` -- required markers come from RHF rules,
which speak the ui-kit error contract), the field flow with uniform
`spacing` (default 2 theme units) and the right-aligned `actions` row.
`maxWidth` (px, default 600; `false` widens to the parent) constrains
the flow; the form element itself carries no styling beyond layout.
Pass no `onSubmit` to render a bare field flow (a section inside a
larger form, a filters panel). Props: `form` (the host's
`UseFormReturn`, required), `children`, `onSubmit?`, `actions?`,
`spacing?`, `maxWidth?`, `columns?`.

`columns?: 1 | 2` (default `1`) is the opt-in responsive addition:
omitting it (or passing `1` explicitly) renders the exact single-column
flex flow -- zero behavior change for every existing consumer. Passing
`columns={2}` switches the flow to a CSS Grid with two responsive
column tracks: one track (a single column) below the form's container
`sm` (600px), two equal tracks from it up. Each direct child (typically
one `FormField` per cell) becomes one grid cell in source order; the
`actions` row spans every column track in grid mode
(`gridColumn: '1 / -1'`) so it always reads as one full-width row,
matching its single-column appearance.

The trigger is the form's container, not the viewport: FormLayout wraps
its flow in a box that declares `container-type: inline-size`, and the
two-track rule is a container query against that box -- a form filling
the content region and the same form in a narrow side panel collapse at
their own widths, independent of the viewport. `sm` is the deliberate
container width, not `md`: a two-field row (name and email side by
side, say) still has legible field widths as soon as the form clears
the phone/tablet-portrait boundary, and a form whose fields genuinely
need the full row width can still pass `columns={1}` regardless of
container -- there is no per-field override to a wider span.

```tsx
<FormLayout
  form={form}
  onSubmit={onSubmit}
  columns={2}
  actions={<Button type="submit">Save</Button>}
>
  <FormField name="firstName" render={(s) => <TextFieldSlot state={s} label="First name" />} />
  <FormField name="lastName" render={(s) => <TextFieldSlot state={s} label="Last name" />} />
</FormLayout>
```

**FormField** -- one field's RHF plumbing collapsed: a `Controller`
bound to `name` under `control` (or the context FormLayout installs),
with the validation-error text contract applied at render time. It
renders no chrome of its own: the host's control renders through the
`render` prop and receives the bound field state plus the resolved
error text -- the common wiring being MUI TextField's `error`/`helperText`:

```tsx
<FormField
  name="email"
  control={control}
  label="Email"
  required
  render={({ field, invalid, errorText, required }) => (
    <TextField
      {...field}
      label="Email"
      required={required}
      error={invalid}
      helperText={errorText ?? undefined}
    />
  )}
/>
```

`required` is a convenience switch: it injects the `form.required`
rule (unless `rules` already define one) and surfaces itself on the
render state for host asterisks. The render state
(`FormFieldRenderState`) carries `field`, `invalid`, `isTouched`,
`required`, `errorMessage` (raw) and `errorText` (resolved display
text). Error messages follow the validation-error contract: a message
that is a ui-kit-namespace key (`form.required`, `form.invalid`, or any
other ui-kit key) renders as its translation in the current language;
anything else -- already-localized host text, a host-specific code --
renders verbatim. ui-kit resolves keys in its own namespace only and
never guesses another namespace's codes. `REQUIRED_ERROR_KEY` exports
the built-in key for hosts that build rules of their own.
The bound field's `ref` resolves to the first focusable element
inside whatever element it is attached to, and to the element itself
when it holds none. So spreading `{...field}` onto a control whose
root is a wrapper (MUI `TextField`) still lets react-hook-form focus
the input on a failed submit and through `setFocus`.

MUI's own controls already render label + helper text with the aria
wiring, so the family deliberately ships no second label/error
renderer: the "uniform error display" is this state contract plus
FormLayout's spacing skeleton.

**zodFormResolver** -- the zod bridge: `zodFormResolver(schema)` returns
the react-hook-form resolver for a zod schema, so the whole form
validates through one schema instead of per-field rules:

```tsx
import { useForm } from 'react-hook-form'
import { z } from 'zod'
import { zodFormResolver } from '@speed/ui-kit'

const schema = z.object({ email: z.string().email() })
const form = useForm<z.infer<typeof schema>>({
  resolver: zodFormResolver(schema),
})
```

The bridge emits ui-kit-namespace keys, never zod's own English text: a
value that is missing (zod reports `invalid_type` with no input) becomes
`form.required`; any other failure becomes `form.invalid`. Both render
through `FormField` in the active language, like any other namespace
key. Issues fold into react-hook-form's nested error object by their
zod path, so a nested field (`address.city`) surfaces on that field.
`INVALID_ERROR_KEY` exports the non-required key. zod is a peer (see
Dependencies): the host builds the schema, so the schema instance and
the package's `ZodType` are one class.

### PhoneNumberField

The two-part mobile-number (SMS) control every phone surface shares: a
searchable country/region selector and a local number, joined into E.164
for submission. Its metadata is libphonenumber-js's `mobile` build, so
`validatePhoneNumber` and `toE164` apply **mobile** number-plan
validation: a number of a legal length but no possible mobile plan is
refused rather than handed to an SMS channel.

```tsx
import { useState } from 'react'
import {
  PhoneNumberField,
  defaultPhoneCountry,
  toE164,
} from '@speed/ui-kit'

const [country, setCountry] = useState(() => defaultPhoneCountry())
const [nationalNumber, setNationalNumber] = useState('')
const [attempted, setAttempted] = useState(false)

<PhoneNumberField
  country={country}
  nationalNumber={nationalNumber}
  onCountryChange={setCountry}
  onNationalNumberChange={setNationalNumber}
  countryLabel={t('phone.countryLabel')}
  numberLabel={t('phone.label')}
  numberHelperText={t('phone.helper')}
  showValidationError={attempted}
/>

// On submit:
const phone = toE164(country, nationalNumber) // null while invalid
```

- **`preferredCountries?: readonly string[]`** moves the caller's
  country codes to the top of the selector in the given order -- a host
  serving one market puts its own countries first. A code the metadata
  does not cover is skipped, and the remaining countries keep their usual
  order; omitting it keeps that order exactly.
- **The selector** lists every country the phone metadata covers. Each
  option shows its flag, its name in the active language (from
  `Intl.DisplayNames`, not a translation key per region) and its calling
  code. Typing searches by name, ISO code or calling code; the field
  selects its current label on focus, so the next keystroke starts a
  search instead of appending to that label. The closed field stays
  narrow (flag and calling code); the popup widens to the option
  text.
- **The local field** is `type=tel` and `inputMode=tel`, grouped with
  spaces while the viewer types. A value that starts with `+` is parsed:
  once it names a country the selector switches and the local part is
  filled, so a pasted E.164 number needs no country pick first. Until it
  is long enough to name one, the raw text stays on screen, so a
  `+`-number typed by hand does not lose its leading sign. While such a
  draft is on screen the host's number is emptied with it, so a submit
  cannot send the number the draft replaced.
- **`readOnly?: boolean`** keeps both parts focusable but unchangeable:
  the state a host uses while a write that includes this number is in
  flight. The selector does not open and the local field is natively
  `readonly`, still selectable and copyable; neither `onCountryChange`
  nor `onNationalNumberChange` is called. `disabled` wins when both are
  true.
- **Validation** is per country and names the calling code:
  `phoneNumber.incomplete` ("The number is incomplete under +86.") for a
  number shorter than the country allows, `phoneNumber.invalid` for an
  implausible one, `phoneNumber.incompleteInternational` while the draft
  names no country yet (so no code is named), and `form.required` when a
  submit arrived empty. `showValidationError` gates the message so a
  viewer is not scolded mid-typing; leaving the field also reveals it.
- **`toE164(country, nationalNumber)`** is the one place the parts are
  joined: the E.164 string, or `null` while they do not make a valid
  number. `validatePhoneNumber`, `formatNationalPhoneNumber`,
  `parseInternationalPhoneNumber`, `nationalNumberDigits`,
  `defaultPhoneCountry`, `phoneCountries`, `phoneCountryCallingCode`,
  `phoneCountryName` and `isPhoneCountry` ship beside it for hosts that
  need the parts themselves.
- The component never sends anything: the host owns the two parts and
  decides when to submit.

The country data is **`libphonenumber-js`'s** (`mobile` metadata build),
not a table maintained here -- see Dependencies for the bundle cost and
why the `mobile` build.

### parseEmailAddress

The email-address rule the sign-in and registration surfaces share,
stated from the server's own normalization rule: trim the value, require
printable ASCII (0x21 to 0x7e), exactly one `@` with a non-empty part on
each side, and at most `EMAIL_ADDRESS_MAX_BYTES` (254) bytes.

```ts
import { parseEmailAddress } from '@speed/ui-kit'

const address = parseEmailAddress(typed) // the trimmed address, or null
```

It returns the trimmed address so the caller submits what it validated,
and it does not change case: the server folds it, and folding a value the
viewer is still editing would change what they typed.

### summarizeUserAgent

The device summary the session lists share. `summarizeUserAgent(ua)` reads a
raw `User-Agent` string and returns the recognised browser and operating
system names, each taken from a marker table ordered from the specific
browser or platform to the broad fallback and joined with ` · `.

```ts
import { summarizeUserAgent } from '@speed/ui-kit'

const device = summarizeUserAgent(session.user_agent) // 'Chrome · Linux', or null
```

Its input is the recorded raw string; it returns `null` when neither table
matches, including an empty string, so the caller renders its own
namespace's neutral wording. No fragment of the raw string is ever returned.
The browser table covers Edge, Samsung Internet, Opera, Firefox, Chrome,
curl and Safari, and the system table covers Windows, ChromeOS, iPhone,
iPad, macOS, Android and Linux; the first matching entry in each table wins.

### DataTable

The fully controlled table view. `rows` is by contract the set of rows
the host wants shown right now -- the component never re-sorts or
re-slices, because an implicit second sort would corrupt the
server-side page a host just fetched and slicing would hide rows the
pagination labels still count. Sorting and filtering therefore appear
as state echo plus callbacks:

- `sort: DataTableSort | null` + `onSortChange` -- renders the
  `aria-sort` state on the header cell and makes each sortable header
  the click target (click cycle: a new column ascends, the active
  column flips); the host applies the sort to the data it passes in.
- `filter: DataTableFilter { value, onValueChange }` -- renders the
  labeled filter input; the field-to-field filtering logic stays with
  the host. Optional `label` gives the field a visible label (also its
  accessible name) instead of the namespace default, and optional
  `placeholder` rewrites the placeholder.

Selection is enabled by passing `onSelectionChange`; `selectedRowKeys`
then holds `rowKey` results (index-keyed by default -- pass an id-based
`rowKey` once a table can reorder). The header checkbox toggles exactly
the currently rendered rows and leaves other pages' keys untouched.
`pagination: DataTablePagination` renders the table footer through
`TablePager` with namespace labels; `count: -1` (unknown total, infinite
scroll) switches the counter to the no-total wording, whose range ends at
the last row the page shows: `DataTable` passes the rows it renders, a host
that renders `TablePager` itself passes `rowsOnPage`, and an empty page or
an absent `rowsOnPage` states no range. The toolbar wraps within its own
width when its container cannot hold one row (a 340 px section card at
390×844, for example) and stays a single row when there is room, with the
two directions wrapped together in previous-then-next order and every
control inside the pager and its container's horizontal edges. Below the
`sm` viewport the toolbar ends one gutter in from its right edge, as it
starts from its left, so a wrapped first line's range text stays off a
narrow card's edge. The pager's two
directions are never natively disabled: they stay in the Tab order and
carry `aria-disabled` when they cannot be used. `unavailable` owns the
list's context while a write runs, making both directions unavailable and
natively disabling the rows-per-page selector; `reading` names a page read
in flight, making the direction that started it busy and the other
unavailable, and both unavailable when the read started elsewhere. A list
boundary makes that direction unavailable. A `loading` table
shows a status row only while `rows` is empty (never blanks content
mid-read); an empty table renders the stock EmptyState placeholder,
overridable via `emptyTitle`/`emptyDescription`/`emptyAction`, whose
title level the host continues the page's heading order through
`emptyHeadingLevel?` (default `'h6'` -- see the EmptyState section for
why the stock default cannot be right for every page). The loading
announcement is a live region mounted empty for the whole empty phase
and filled on refresh (same rule as FileUploader's region: a live
region announces content changes that follow its own existence, never
text that mounts with it), so the empty-list-then-refresh path is
audible. The table's accessible name is the namespace default; pass
`ariaLabel` to name the table for its surface, or `ariaLabelledBy` with
the id of the page's own heading (an id reference replaces the inline
name). Extra props: `rowKey?`, `size?` ('small' | 'medium'), `sx?`.

`currentRowKey` marks the row whose details the page shows elsewhere (a
role whose grants are listed below the table). That row takes the theme's
selected background and carries `aria-current="true"`; the highlight stays
distinguishable under the pointer and on a pinned last column. It is
independent of checkbox selection, and leaving it out renders exactly as
before.

**Horizontal-scroll container is a stated, tested contract, not an
accident of implementation**: the table always renders inside MUI's
`TableContainer`, whose default styling gives the wrapper
`overflow-x: auto`. More or wider columns than the host's container
scroll horizontally inside that wrapper rather than overflowing the
page or squeezing column widths -- true regardless of column count or
width, and needs no prop. `DataTable.test.tsx`'s
"horizontal-scroll container" test pins this by rendering a
deliberately over-wide column set and asserting the wrapper is a real
`TableContainer` with `overflow-x: auto`, so a refactor that drops
`TableContainer` would fail a test instead of silently regressing.

**Cell wrapping is per-column and opt-in, and it is what keeps the
scroll fallback reachable.** Under normal text flow a cell breaks
mid-token, so the table shrinks back to its container and the wrapper
never overflows. A column's `cellWrap?: 'wrap' | 'nowrap'` therefore
lets each column state its own line policy: `'nowrap'` renders the
header and every body cell on one line, so a short value (`'Enabled'`,
an action label) cannot split across two rows and an identifier cannot
break in the middle; the column then contributes its full unbroken
width to the table, which the `TableContainer` above scrolls when the
host's container is narrower. Omitting the field -- or passing
`'wrap'` -- keeps normal text flow, which is what prose-like cells
need, so the policy is a per-column choice rather than a table-wide
switch and a host that sets it nowhere is byte-for-byte unaffected.
`DataTable.test.tsx`'s "cell wrap policy" cases pin the declared
`white-space: nowrap` on an opted-in column's header and body cells,
its absence on a column that does not opt in, and that an explicit
`'wrap'` emits no declaration; jsdom does no layout, so this proves
the declarations, not a rendered width.

**An unbroken cell is not by itself a reachable value.** When a nowrap
column is wider than the table's container, the complete text lives
past the scroll edge. A column's `cellFullValue?: (row) => string |
undefined` is the second channel: it returns a row's complete value,
which the table renders as the body cell's `title` (hover) and beside
the cell content as a focusable copy control (keyboard and touch, its
copy announced in the active language). Both channels are per-column
opt-ins like the line policy -- a column that omits the accessor renders
exactly the cell its renderer returns, and a row it answers `undefined`
for gets neither. Identifier columns are where a host sets both
`cellWrap: 'nowrap'` and `cellFullValue`. `DataTable.test.tsx`'s
"cell full-value affordance" cases pin the title and the copy control's
clipboard write and announcement; the clipboard stub is the test's own,
since jsdom ships no `navigator.clipboard`.

**A copy control widens the cell it sits in, so cap the whole cell.** A
column's `contentMaxWidth?: number | { belowMd: number; fromMd: number }`
bounds the rendered content and the `cellFullValue` copy control
together: the text truncates inside the cap while the control keeps its
own width and is never clipped. A plain number applies at every width;
the named pair is converted inside the component into a container query
against the table container's width, like `priority` (`belowMd` below
the container's `md`, 900px; `fromMd` from 900px up), so pages never
write container-query syntax. Only capping the text would leave every
such column one control wider than declared. The cap is the width the
column asks for when the table sizes its columns: a tight table stops the
content at the cap, and when the table hands the column more, the content
fills it and truncates at the column's width, leaving no blank space after
the cut. Omitting the field leaves
the column's rendering byte-identical to the one it had before the field
existed; a row whose `cellFullValue` answers `undefined` is still capped
but gains no control. The shared caps are exported as the primary
identity's `PRIMARY_COLUMN_MAX_WIDTH` (`{ belowMd: 160, fromMd: 200 }`)
and the other long-text columns' `LONG_TEXT_COLUMN_MAX_WIDTH` (160, a
number that does not grow with the tier); pages pass them as
`contentMaxWidth` values. `DataTable.test.tsx`'s "whole-cell content
cap" cases pin both forms' generated declarations, the truncating
sub-box, and the control outside it; the README's Deferrals record why a
jsdom suite cannot prove a rendered width.

**Column priority is the opt-in reflow alternative to that scroll
fallback, and it is container-triggered.** The table's root box declares
`container-type: inline-size`, so every responsive rule inside the table
answers to the table's own width -- how wide the host placed it -- not
the viewport: the same table filling the content region and squeezed
into a narrow side panel sheds its columns at their own widths. A
column's `priority?: 'high' | 'medium' | 'low'` hides it below that
tier's container width. `high` and `medium` take the shared breakpoint
scale every other responsive surface in this repo reads from
(`@speed/tokens`' `breakpoints.values`: xs:0/sm:600/md:900/lg:1200/xl:1536),
while `low` takes the table's own 1152px container threshold, not a
breakpoint:

| Priority | Visible from | Hidden below |
|---|---|---|
| `low` | the container's 1152px threshold | 1152px -- the first column dropped as the container narrows |
| `medium` | `md` (900px) | `md` |
| `high` | `sm` (600px) | `sm` -- the last column dropped, only below the narrowest panel widths |
| unset (default) | always | never -- the exact behavior |

A narrowing container therefore sheds the least important columns
first and keeps shedding until only the always-visible columns (no
`priority` set) remain, even at the container's narrow end. Omitting
`priority` on every column renders with no visibility override at all --
a host that sets no column's priority sees byte-identical rendering at
every container width, and the `TableContainer` scroll fallback above
still applies to it. The filter/toolbar row degrades by the same
container: the filter input is 20rem wide from the container's `sm` up
and fills the row below it.

The hiding is pure CSS -- a container-query-keyed `display` value
(`none` at the container's narrow end, `table-cell` -- a table cell's
own default display, restored explicitly -- at and above the tier's
width) on the header and body cell, never a JS layout decision. Unlike
`AppShell`'s drawer-variant switch (`@speed/layout-kit`, a
`useMediaQuery` boolean), a hidden table cell has no interactive state
to preserve across the switch, so an `sx` container query does
everything a JS re-render would, at no extra cost. `DataTable.test.tsx`'s
"column priority" tests pin the container declaration, the three tiers'
generated CSS (the same generated-CSS-text technique `FormLayout`'s
`columns={2}` test uses, documented under Testing below) and that a
prioritized column stays a real DOM column rather than being
conditionally rendered away -- jsdom evaluates neither real layout nor
container queries, so this proves the right declarations, and the
container that makes them live, were wired in, not that a real container
hides or shows the column correctly.

**Pointer capability is CSS-only and additive.** The row highlight is a
hover affordance, so it is enabled only under
`@media (hover: hover) and (pointer: fine)` -- a coarse pointer, even at
a wide viewport, gets no highlight that would stick after a tap. The
selection controls raise their hit area to the 44x44 touch-target floor
under `@media (pointer: coarse)`. Both media features are spelled once in
`src/internal/pointer.ts`.

```tsx
const columns: DataTableColumn<Member>[] = [
  { id: 'name', header: 'Name', sortable: true, cell: (row) => row.name },
  // Visible everywhere -- same as every column before this feature.
  {
    id: 'email',
    header: 'Email',
    // An identifier-like value: never break it mid-token; let the
    // container scroll instead, and keep the complete value reachable
    // by hover, keyboard and touch.
    cellWrap: 'nowrap',
    cellFullValue: (row) => row.email,
    // Bound the text and the copy control together. 160px below the
    // table container's `md`, 200px from it up.
    contentMaxWidth: PRIMARY_COLUMN_MAX_WIDTH,
    cell: (row) => row.email,
  },
  // Dropped first as the container narrows (hidden below the container's 1152px threshold).
  {
    id: 'joinedAt',
    header: 'Joined',
    priority: 'low',
    cell: (row) => row.joinedAt,
  },
  // Dropped last, only below the narrowest panel widths (the container `sm`).
  {
    id: 'plan',
    header: 'Plan',
    priority: 'high',
    cell: (row) => row.plan,
  },
]
```

### FileUploader

The file picker and transfer-queue view, fully controlled like every
component in the family. `rows: readonly FileUploaderRow[]` is the
queue the host wants shown right now -- one row per transfer, with the
row's `status` ('uploading' | 'succeeded' | 'failed'), an optional
`progress` fraction within [0, 1] (absent means an indeterminate bar;
an out-of-range or non-finite fraction folds into [0, 1] at render
time) and an optional `error` string rendered verbatim on failed rows.
The component never fetches, never holds a File past the event handler
that reported it and keeps no record of rows that are not in the
current `rows` prop: an upload in flight is host state, executed by
host code.

Every interaction reports up through a callback: `onSelectFiles` (a
pick's or drop's files, in order, the presence of which also renders
the picker trigger), `onCancel(rowId)` on uploading rows,
`onRetry(rowId)` on failed rows and `onRemove(rowId)` on settled rows
-- aborting is the host's own controller to perform, and a retry
re-launches the host's transport with the same `File`. Without
`onSelectFiles` the component is a pure queue view. Failed rows' error
text is host-written and host-translated (the same contract as the form
family's validation-error text); pre-flight validation (size, type,
count) is the host's job, done before its transport starts. A real
host's transport typically calls a generated api-sdk storage operation
(the merged API document carries no storage fragment, so no generated
storage operation exists); ui-kit ships no endpoint, and the usage
example's scripted fetch stub stands in for that call.

Other props: `multiple` (several files per selection; false by
default), `accept` (forwarded to the picker; advisory only -- real
validation is the host's upload code), `allowDrop` (makes the same
selection zone accept a drop, reported through the same
`onSelectFiles`; the keyboard path never depends on it), `disabled`
(renders the affordance inert and ignores picks and drops),
`chooseFilesLabel` (zone label; the built-in bilingual text by default,
naming dragging too when `allowDrop` is on). The selection affordance is
one zone: a label wrapping a visually hidden but focusable file input --
one click target and one drop target for the whole control, one tab
stop, focus shown through the label's `:focus-within` rule. Each row's
action-button group
(Cancel while uploading; Retry/Remove once settled) is a responsive
`flexWrap: 'wrap'` flex row, so a long file name plus several buttons
wraps onto a second line instead of overflowing a narrow queue card --
purely additive CSS, no prop or behavior change. Settles announce in a single polite
live region (`role="status"`, rendered only while the queue has
content), stored structurally and rendered in the language active at
render time: a row leaving `uploading` announces, and so does a row the
host appends already settled (its transfer ran entirely in host code,
with no uploading commit in between); rows the host seeds on mount,
rows appended as `uploading` and progress-only changes stay quiet. A
retry clears the region first so an identical later failure
re-announces, and a settle whose announcement text would repeat the
standing one (a second same-name row reaching the same outcome) empties
the region and re-announces a tick later -- a live region only speaks
when its text changes.
Props: `rows` (required), `onSelectFiles?`, `onCancel?`, `onRetry?`,
`onRemove?`, `multiple?`, `accept?`, `allowDrop?`, `disabled?`,
`chooseFilesLabel?`, `sx?`.

### InlineError (the failure banner)

The one rendering of a whole-attempt failure: a `role="alert"` error
Alert for a non-null code, nothing for `null`. The banner is
namespace-agnostic -- text comes from the `resolve` prop, which a
surface family binds to its own namespace's error-text resolver -- so
no API message and no cross-language fallback can reach a user.
`errorCodeOf` is the companion classifier: an ApiError-shaped failure
keeps its code, anything else collapses to a code no resolver lists
(rendered as the family's unknown fallback).

A refusal that states a wait (a throttled answer's Retry-After) passes
it as `retryAfterSeconds`; `resolve` receives it as its second argument
and renders the sentence that names it. A stated wait renders as two
sentences: the one resolved with the stated wait stays in the
accessibility tree but is clipped from view, so a screen reader
announces the failure once; the painted one is `aria-hidden` and follows
`liveRetryAfterSeconds`, the remaining seconds the host counts down. At
zero the visible sentence resolves the code without a wait -- only the
number is dropped, the result stays. Omitting the live value keeps the
painted sentence on the stated wait.
Props: `code` (required, `string | null`), `resolve` (required),
`retryAfterSeconds?`, `liveRetryAfterSeconds?`, `detail?`.

### InlineSuccess (the success banner)

The positive twin of `InlineError`: the confirmation a landed write
shows where a failure would show a banner. It is one `role="status"`
region, mounted for the whole settled phase whether or not there is
anything to confirm -- visually silent and clipped (never `display:none`,
which would not be live) while the message is `null`, and filled when a
write lands, so a screen reader announces a change to a region it already
knows rather than one born together with its text. The text comes from
the `message` prop (the surface family's own namespace); nothing renders
for `null`. The banner takes no styling props: `WriteFeedbackRegion`
renders it inside the region's root and owns the spacing, and call sites
render the region, never this banner on its own.
Props: `message` (required, `string | null`).

### AnnouncementRegion (the delayed live region)

One live region for a single announcement. `politeness` selects what it
is: `'status'` (the default) renders `role="status"` with
`aria-live="polite"`; `'alert'` renders `role="alert"` alone, without an
`aria-live` attribute, because the role already supplies the assertive
setting and stating both makes some screen readers announce the region
twice. Both carry `aria-atomic="true"`, so the whole region is read
rather than the changed node.

A live region announces changes that follow its existence, never text
that mounts with it. The component inserts every change empty and writes
the text after two animation frames: the first frame paints the empty
region, so the change reaches an accessibility tree that already holds
it. A message change remounts the text node through a generation key and
cancels the frames the previous node armed; unmounting the component
cancels them as well. A `null` or empty message leaves the region empty.

The root marks itself with `data-announcement-written` while it holds the
written text, so a host whose visible skin (an alert, a banner) stands
around the region can keep that skin clipped through `:has()` until the
text is actually there. Styling is the caller's: pass the `sx` the
former region used.

### Write feedback (useWriteFeedback + WriteFeedbackRegion)

One feedback scope per control group: the `useWriteFeedback` instance
holds the group's single result slot, and `WriteFeedbackRegion` renders
it directly under the controls. The slot holds at most one outcome, so a
success and a failure never stand beside each other, and the attempt
that settles last occupies it.

`run(attempt)` is one operator-initiated action: it clears the slot,
counts the attempt in flight (`pending` stays true until every attempt
settles), awaits `attempt` and settles the slot from it -- a returned
string (including an empty one) becomes the success message (an empty
string is stored verbatim and renders a banner with no text, so callers
must pass non-empty copy), `null` does not touch the slot (a write
refused for step-up is handed to the elevation gate and its replay is a
new `run`; the slot is empty from the attempt's own reset, and a result
filled later by an overlapping attempt or by `succeed` / `fail` stays),
and a throw becomes a failure classified through `errorCodeOf`. `run`
never rejects. `succeed`, `fail` and `reset` serve
flows that are not one promise; `reset` clears the slot without
cancelling attempts in flight. Callbacks keep their identity for the
component's lifetime.

The success message is the string the host translated when it called
`succeed` -- the slot stores it, so a later language switch does not
rewrite it. Failure codes are stored as codes and resolved by the
region's `resolve`, so they follow the active language.

A failure whose answer stated a wait carries `retryAfterSeconds` and the
`waitUntil` deadline recorded when the outcome settles, so the region
counts the remaining seconds down itself and no caller holds clock
state. The accessible sentence stays fixed at the stated wait while the
visible sentence decrements; at expiry only the number is dropped and
the result stays. `resolve` receives the wait as its second argument,
so the sentence can name how long to retry.

```tsx
import { useState } from 'react'
import TextField from '@mui/material/TextField'
import {
  CLIENT_TRANSPORT_ERROR_CODES,
  createErrorTextResolver,
  useTranslation,
} from '@speed/i18n'
import {
  ActionButton,
  useWriteFeedback,
  WriteFeedbackRegion,
} from '@speed/ui-kit'

// The codes the tenant namespace carries text for: its own refusal codes
// plus the transport codes every write can reach. Anything else resolves
// to errors.unknown, so a raw key never reaches the alert.
const ERROR_TEXT_CODES: ReadonlySet<string> = new Set([
  ...CLIENT_TRANSPORT_ERROR_CODES,
  'tenant.name_required',
])

function TenantNameSection() {
  const feedback = useWriteFeedback()
  const { t } = useTranslation('tenant')
  const [name, setName] = useState('Acme')

  return (
    <section>
      <TextField
        label={t('nameLabel')}
        value={name}
        onChange={(event) => setName(event.target.value)}
      />
      <ActionButton
        busy={feedback.pending}
        onClick={() => {
          void feedback.run(async () => {
            if (name.trim() === '') {
              throw { code: 'tenant.name_required' }
            }
            await renameTenant(name)
            return t('renamed')
          })
        }}
      >
        {t('save')}
      </ActionButton>
      <WriteFeedbackRegion
        outcome={feedback.outcome}
        resolve={createErrorTextResolver(t, ERROR_TEXT_CODES)}
        sx={{ marginTop: 2 }}
      />
    </section>
  )
}
```

`renameTenant` is the host's own API call, and the `tenant` namespace is
registered by the host at bootstrap; ui-kit ships no endpoint and no
copy for this scope. The namespace must carry `errors.unknown` beside
the codes in its whitelist. The region's `sx` applies to its root
container after the root's default top margin, and the success and
failure banners share that one margin.

### ListSkeleton (the pending-state placeholder)

The loading announcement of a list read: a `role="status"` region with
the passed accessible name and `aria-busy`, one envelope row per entry
with the list's spacing and the divider between rows. The caller passes
what each row looks like (`rows` entries mirror the content rows); the
announcement contract and the row envelope are the component's.
Props: `label` (required), `rows` (required).

### AsyncSection (the four-state branch)

The fixed rendering of the four states of an async read: `pending`
renders the `loading` announcement, an absent `payload` renders the
retryable error placeholder (`errorState`), an `empty` payload renders
the empty placeholder (`emptyState`, optional for surfaces whose
payload cannot be empty), otherwise the content callback renders with
the narrowed payload. The placeholders are `EmptyState` at
`headingLevel` (default `'h2'`, the section-title level they stand in
for); `emptyHeadingLevel` (default `headingLevel`) overrides the EMPTY
placeholder's own level, so a host whose empty placeholder must not
enter the heading outline passes it `'none'` while the error placeholder
keeps `headingLevel`.

`staleState` marks a refresh that failed while earlier data is still on
screen. The caller supplies `{ description, retryLabel, onRetry }`
exactly while that is the state -- the latest refresh failed, the data
is still on screen and no read is in flight -- and withdraws it when the
retry starts. The settled rendering -- the content, or the empty
placeholder when the payload is empty -- keeps rendering and a
`role="alert"` notice with the retry action renders above it;
withdrawing `staleState` unmounts the notice, and a retry that fails
again re-supplies it, so the alert mounts anew and announces again. Both
settled branches keep the same fragment shape, so the notice appearing
or withdrawing never unmounts the settled node or loses the local state
it holds (a draft input, an open row). `description` and `retryLabel`
are the caller's translated copy and should say the shown content may be
out of date. A refusal such as HTTP 403 does not use `staleState` -- the
old data no longer means anything, so the caller renders the
no-permission placeholder in place of the content. The console package's
`AsyncSection` wrapper does this on any 403; the object-store wrapper
does it only when the read has no payload yet, and otherwise leaves the
content on screen. Omitting `staleState` renders exactly the previous
behaviour.

`refusedState` is the caller's refusal decision as a prop:
`{ title, description }` (the no-permission `EmptyState` copy). While the
section is not pending it replaces the content, the empty placeholder and
the error branch alike and offers no retry -- a refusal can only be
refused again. ui-kit inspects no status and knows no permission
semantics: the caller decides, and omitting the prop keeps every previous
branch unchanged.

Props: `pending`, `payload`, `empty`, `loading`, `errorState`,
`emptyState?`, `headingLevel?`, `emptyHeadingLevel?`, `staleState?`,
`refusedState?`, `children` (all required except the marked ones).

### RefreshButton and usePageRefresh (the refresh action)

The shared pair behind a surface's reconciliation control. `usePageRefresh`
takes the reads that describe the surface's body and a `reset` callback:

```ts
const refresh = usePageRefresh(
  [
    pageRefreshRead('members', membersQuery),
    pageRefreshRead('roles', rolesQuery, { onSettled: recordRoleAnswer }),
  ],
  resetPageScopes,
)
```

- `pageRefreshRead(key, handle, options?)` pairs a query handle with a
  dedupe key. The handle is read **structurally** -- `isEnabled`,
  `isFetching`, `status`, `dataUpdatedAt`, `isPlaceholderData`,
  `refetch` -- so this package imports no query client and no transport.
  `enabled` overrides the read's own enablement; `keyDriven` marks a read
  the host re-reads by moving its key (no `refetch` is issued);
  `onSettled` receives this refresh's own re-read result.
- `refresh()` runs `reset`, then re-reads every enabled read once per
  query key. A disabled read is skipped (re-reading it would issue a
  request missing its arguments); two reads resolving to one key issue
  one request and notify every settlement callback that key carries.
- `busy` is true while an included read is in flight -- the refresh's
  own re-read or an automatic one. The refresh control renders that as
  `aria-busy`, never a native disable, and the mechanism drops a second
  activation that lands before the busy state renders.
- `updatedAt` is the oldest successful settle time among the enabled
  reads (a placeholder read keeps its pre-change time);
  `announcements` increments once when every re-read read settles
  successfully at or after the click, and is reset to 0 at every click so
  an identical text refills and re-announces.

`RefreshButton` is the matching control: outlined, small, with
`aria-busy` and a spinner in place of its icon while busy (focusable and
a second activation dropped). `disabled` carries the "choose a scope
first" description (`describedBy` + `disabledReason` tooltip);
`writePending` makes the button unavailable (focusable,
`aria-disabled`) with neither; `ariaLabel` names
what is re-read. `label` is the visible text -- callers pass their own
package's existing translation, and the ui-kit namespace's
`refreshButton.label` is the default.

> The console package consumes these exports (`RefreshButton`,
> `usePageRefresh`); it keeps no copy of its own.

### CopyButton and OneTimeValuePanel (a value handed out once)

`CopyButton` writes `value` to the clipboard and announces the copy
through a polite live region. Without `visibleLabel` it is the icon-sized
control the DataTable renders beside a `cellFullValue`; with it, a small
outlined text button. After a successful copy the
icon control shows a check and the text button reads `copyButton.copied`
("Copied") for two seconds, at an unchanged width, before returning to its
label. `label` names the control and `copiedLabel` is the
announcement (both default to the `copyButton.*` strings); `pinned`
refuses to shrink inside a `contentMaxWidth`-capped cell. An insecure
context without `navigator.clipboard`, or a refused write, leaves the
control silent rather than failing the surface.

`OneTimeValuePanel` is the presentation of a value handed out once -- an
invitation's acceptance link, a token. The caller owns the value and its
lifetime; the panel holds no state and takes `title`, `message`, `value`,
`copyLabel`, `details`, `closeLabel`, `closeAriaLabel` and `onClose`. It
is one polite live region (`role="status"`), renders the value in the
theme's monospace stack (`theme.typography.fontFamilyMono`), breaks
unbroken values anywhere, and announces its own copy. `details` carries
further labelled values the same hand-off needs -- a DNS record's name
and the value to publish, say -- each with its own label, monospace value
and copy control named by that detail's `copyLabel`. `title` sets the
panel's bold first line above `message`; it is rendered only while the
panel holds a value or details to copy, and defaults to the
`oneTimeValuePanel.title` string ("Shown only once ...").

### TotpQrCode and TotpEnrollmentPanel (authenticator enrolment)

`TotpQrCode` draws a scannable QR symbol for an `otpauth://` URI and
nothing else: it takes the URI, the image's accessible name and an
optional rendered `size` (default 192 CSS pixels), and renders one
`role="img"` SVG with a four-module quiet zone and crisp module edges.
An empty URI, or one the encoder cannot represent, renders nothing -- the
caller keeps its manual-entry path -- and no failure reaches the render
tree. It reads no language bundle and performs no network or storage
work.

`TotpEnrollmentPanel` is the whole enrolment block over values the
caller already parsed: `otpauthUri` and `qrLabel` draw the symbol,
`guidance` adds the copy above it, `secret` (`{value, display?}`) opens a
manual-entry disclosure with `manualToggleLabel`, `secretLabel` and a
`CopyButton` named by `copyLabel` / `copiedLabel` / `copyVisibleLabel`.
`parameters` is the labelled list the caller wants beside the secret
(algorithm, digit count and period in the account surface's own
wording). The secret is laid out as the whitespace-separated groups of
`display` (falling back to `value`), each group kept on one line with
wrapping allowed only between groups; copying always hands over `value`
verbatim. The code field carries `codeLabel` as its floating label and
fills the width of the column it sits in. It is controlled by `code` /
`onCodeChange`, asks for a numeric one-time code and holds six
characters; `busy` makes it
read-only, so it stays focusable, and `codeError` marks the field invalid
and renders the caller's translated error as its description below the
field (the caller clears it when the code changes). `secondaryAction`
and `primaryAction` are the caller's controls --
the panel renders the secondary first and the primary last, pushed to
the far right when both are present. Omit `secret` and `parameters` and
the panel keeps the code field and actions without a manual block; omit
`otpauthUri` and it draws no symbol. The open state of the manual
disclosure is interaction-local and resets when the panel unmounts; no
other state is held.

Both components take every user-facing string through props. The
enrolling surface owns the parse (`@speed/auth-core/otpauth` in the
account package) and its own translations, so ui-kit carries neither the
authenticator vocabulary nor a default wording for it.

### Display preferences (contexts)

Two optional provider/reader pairs carry a host preference without
validating it:

- `DisplayTimeZoneProvider({ timeZone })` / `useDisplayTimeZone()` carry
  an IANA time zone name or `undefined`. The pure validators live in
  `@speed/i18n`; the context value reaches a timestamp through
  `useFormatInstant` / `useResolvedTimeZone` below. The default is
  `undefined`, so a tree without the provider renders in the browser's
  zone.
- `PhoneCountryDefaultProvider({ country })` / `usePhoneCountryDefault()`
  carry a preferred ISO alpha-2 starting country; the hook returns it
  when present and the existing `defaultPhoneCountry()` answer otherwise.

Neither provider holds state: the host owns the value and re-renders.

### Time formatting (useFormatInstant)

`useFormatInstant()` returns the formatter a surface renders timestamps
with: the resolved display zone and the active UI language.

```tsx
const formatInstant = useFormatInstant()
formatInstant(session.last_seen_at) // medium date, short time
formatInstant(session.expires_at, { style: 'long' })

const formatSegments = useFormatInstantSegments()
formatSegments(session.expires_at) // { date, separator, time }; joined, it equals formatInstant's answer
```

The resolved zone is `resolveTimeZone(useDisplayTimeZone())` -- the
provider value when `Intl` accepts it, else the browser's zone, else
`UTC` -- so an unusable or absent value still renders in a defined zone.
The returned function answers the empty string for a value that carries
no instant, and never throws for a bad language or zone.
`useResolvedTimeZone()` exposes that zone on its own, for a surface that
interprets a wall clock (a date-time input) instead of formatting an
instant.

### visuallyHiddenSx (the hidden-element recipe)

The one style object for elements that must stay in the accessibility
tree while painting nothing -- the clip technique, never
`display: none`, so live regions stay live and a hidden input stays
focusable. Usable wherever MUI takes styles (`sx={visuallyHiddenSx}`,
`styled('input')(visuallyHiddenSx)`). It serves the kit's own hidden
elements and the consuming packages' hidden live regions.

### touchTargetSx (the coarse-pointer touch-target floor)

The one style object that raises an interactive control to a
finger-sized hit area. It keys on the `pointer: coarse` media feature --
not a breakpoint, so a touchscreen laptop or a keyboarded tablet at a
wide viewport is gated too -- and contributes a 44x44 minimum width and
height on a coarse pointer, nothing on a precise one. Applied as
`sx={touchTargetSx}` on a control, or inside an sx array beside the
control's own styles.

The theme already carries this floor for MUI's base controls
(`src/theme/touch-floor.ts`, spread into the theme by `createAppTheme`),
so a surface built from those controls inherits it without adding the
recipe. The recipe is the fallback for an interactive element the theme
cannot reach -- a bare `<a>`, a host-drawn clickable element, a widget
outside MUI's classes -- and no shipped package surface applies it
today.

### focusPageLanding (the page-change landing rule)

The landing rule for a page replaced as a whole: an in-app navigation or
an authentication flip unmounts the old page and the browser leaves
focus on the document body. `focusPageLanding(scope)` hands focus to the
first level-one heading inside the scope's main landmark, else to that
landmark, else to the first level-one heading in the scope, skipping
headings inside `[hidden]`, `[aria-hidden="true"]` and `[inert]`
subtrees. The suppression walk stops at the scope, so a hidden ancestor
above it does not suppress its content. A heading is not focusable on
its own, so an otherwise unfocusable target gets `tabindex="-1"` for as
long as it holds focus; the rule removes the attribute it set on the
target's first blur, and leaves an attribute the target already carried
alone. The call does not pass `preventScroll`, so the heading scrolls
into view and the reader starts at the top of the new page.

The function returns the element that received focus, or `null` when
nothing in the scope qualifies or the focus call does not land (an
element in a `display: none` subtree, for example). On a failed landing
it removes the temporary `tabindex` again, so the caller can fall back;
`ProductShell` uses that to focus its own container.

`@speed/route-kit` keeps a private copy of the same rule, clause for
clause, in `src/navigation-focus.tsx` for in-app navigation, because
that package imports no sibling package; the two copies change together.
A shell or host calls this function when an authentication flip replaces
the page.

The theme's page baseline draws no outline on such programmatic landings;
the focus ring of controls is unaffected.

## Text and i18n

Every string a component renders by itself comes from the `ui-kit`
namespace (components take their text through a hook bound to
`UI_KIT_NAMESPACE`, so wording follows the active language and switches
live). `TotpQrCode` and `TotpEnrollmentPanel` are the deliberate
exception: they have no built-in copy and take every sentence and
accessible name through props, because the enrolling surface owns the
authenticator vocabulary. The full key set:

| Key | Purpose | Notes |
|---|---|---|
| `refreshButton.label` | RefreshButton default visible text | the caller's `label` overrides |
| `copyButton.copyLabel` | CopyButton default accessible name | interpolates `{{value}}` |
| `copyButton.copiedLabel` | CopyButton copy announcement | interpolates `{{value}}` |
| `oneTimeValuePanel.copied` | OneTimeValuePanel copy announcement | |
| `dataTable.ariaLabel` | table aria-label | `ariaLabel` / `ariaLabelledBy` override |
| `dataTable.loading` | status-row text while loading | |
| `dataTable.rowsPerPage` | pagination footer label | |
| `dataTable.displayedRows` | "from-to of count" counter | interpolates `{{from}}`, `{{to}}`, `{{count}}` |
| `dataTable.displayedRowsUnknown` | counter for unknown totals | interpolates `{{from}}`, `{{to}}` |
| `dataTable.selectAllRows` | header checkbox label | |
| `dataTable.selectRow` | row checkbox label | interpolates `{{row}}` |
| `dataTable.filterLabel` | filter input label and placeholder | |
| `dataTable.copyValue` | full-value copy control label | interpolates `{{value}}` |
| `dataTable.copiedValue` | copy announcement | interpolates `{{value}}` |
| `emptyState.empty.title` / `.description` | stock "no data yet" | |
| `emptyState.noPermission.title` / `.description` | stock "no access" | |
| `emptyState.error.title` / `.description` | stock "load failed" | |
| `confirmDialog.title` | generic confirm heading | host `title` overrides |
| `confirmDialog.message` | generic caution text | host `message` overrides |
| `confirmDialog.confirmLabel` / `cancelLabel` | button defaults | host labels override |
| `confirmDialog.acknowledgeRequired` | reason on the confirm button until the acknowledgement is ticked | |
| `sidePanel.closeLabel` | close control's accessible name | `closeLabel` overrides |
| `form.required` | required-rule message | `REQUIRED_ERROR_KEY` |
| `form.invalid` | generic invalid-value message | |
| `pageHeader.breadcrumbNav` | breadcrumb nav landmark accessible name | |
| `pageHeader.showFullPath` | breadcrumb collapse-expand button label | replaces MUI's stock English "Show path" |
| `fileUploader.chooseFiles` | selection-zone label without `allowDrop` | `chooseFilesLabel` overrides |
| `fileUploader.dropOrChoose` | selection-zone label with `allowDrop` | `chooseFilesLabel` overrides |
| `fileUploader.statusUploading` | uploading row status text and progress bar aria-label | |
| `fileUploader.statusSucceeded` | succeeded row status text | |
| `fileUploader.statusFailed` | failed row status text | |
| `fileUploader.actionRetry` | failed row retry button label | |
| `fileUploader.actionRemove` | settled row remove button label | |
| `fileUploader.actionCancel` | uploading row cancel button label | |
| `fileUploader.announceUploaded` | live-region announcement when a file uploads | interpolates `{{name}}` |
| `fileUploader.announceFailed` | live-region announcement when a file fails | interpolates `{{name}}` |

The two files (`src/locales/zh-CN.json` and `en-US.json`) carry
identical leaf key sets. That parity is a runtime guarantee:
`registerNamespace` (`web/packages/i18n/src/register.ts`) validates leaf
parity and plural coverage at registration, and `src/resources.test.ts`
exercises that validation over the shipped pair. No CI leg reads the raw
files; drift surfaces when the namespace registers. The write-feedback
scope adds no key:
the success message is host copy passed to `succeed`, and a failure code
resolves through the region's `resolve` prop in the calling package's
namespace. `AsyncSection`'s `staleState` and `refusedState` likewise take
the caller's copy. Host content (a PageHeader title, a
ConfirmDialog message, a column header) is the host's own translation
surface, and hosts reword the kit by registering their own bilingual
bundle pair -- identical key structure, their wording -- under
`UI_KIT_NAMESPACE` at bootstrap; `uiKitResources` is simply the shipped
default.

## Recipes

### Component-level customisation

Layer a functional `ThemeProvider` inside `AppThemeProvider`. The
function form receives the outer theme -- the kit's merged tokens,
palette and active mode -- and returns a theme built on top of it, so a
host changes defaults without forking any component:

```tsx
import { createTheme, ThemeProvider } from '@mui/material/styles'
import { AppThemeProvider } from '@speed/ui-kit'
import { RouterLink } from './router-link'

const componentOverrides = {
  components: {
    // Density: one default for every button-sized control.
    MuiButton: {
      defaultProps: { disableElevation: true, size: 'small' },
      styleOverrides: { root: { textTransform: 'none' } },
    },
    MuiTextField: { defaultProps: { size: 'small' } },
    // Routing: the host's own link component replaces plain anchors.
    MuiButtonBase: { defaultProps: { LinkComponent: RouterLink } },
    MuiLink: { defaultProps: { component: RouterLink } },
  },
}

export function Providers({ i18n, children }: { i18n: I18nInstance; children: ReactNode }) {
  return (
    <AppThemeProvider i18n={i18n}>
      <ThemeProvider theme={(outer) => createTheme(outer, componentOverrides)}>
        {children}
      </ThemeProvider>
    </AppThemeProvider>
  )
}
```

`createTheme(outer, options)` applies `options` as a diff over `outer`:
an option the host does not name keeps the kit's value. The second
argument must therefore be a diff options object, never a theme built by
`createTheme()` -- a complete theme carries MUI's default palette,
typography and shape, and would replace those token-mapped values.
`defaultProps` and `styleOverrides` reach every instance of the control,
including the ones the kit's components render internally (a ConfirmDialog
button, a DataTable pagination footer); `LinkComponent` is how a host
router intercepts link activation without per-surface props.

### Per-mode palette override

The factory's dark mode reads the dark ramp from its dark end and maps
each semantic role's `main` to that role's `lightDark` tone with a label
from the dark ramp's 900, deriving the hover fill from that same tone. A
brand whose dark-surface primary is not the token's dark tone overrides
that role for that mode only. A palette
override supplied here replaces the factory's derived `dark` slot as well,
so name it whenever the hover fill needs its own tone:

```tsx
import type { Theme } from '@mui/material/styles'

function withBrandDarkSurface(outer: Theme): Theme {
  return createTheme(outer, {
    palette:
      outer.palette.mode === 'dark'
        ? {
            primary: {
              main: '#93C5FD',
              dark: '#BFDBFE',
              contrastText: '#0B1220',
            },
          }
        : {},
  })
}

<ThemeProvider theme={withBrandDarkSurface}>{children}</ThemeProvider>
```

The function re-runs on every mode change because the active mode is part
of the outer theme, so light and dark can carry different brand colors
without a second token tree.

### Third-language MUI Localization

`AppThemeProvider` merges the MUI locale for the active language and falls
back to en-US when MUI has no mapping for it. A host adding a third
language supplies MUI's own `Localization` object by nesting one more
`ThemeProvider` inside `AppThemeProvider` (the inner merge lands after the
kit's locale merge):

```tsx
import { frFR } from '@mui/material/locale'
import { createTheme, ThemeProvider } from '@mui/material/styles'

<AppThemeProvider i18n={i18n}>
  <ThemeProvider theme={(outer) => createTheme(outer, frFR)}>
    {children}
  </ThemeProvider>
</AppThemeProvider>
```

MUI built-in texts (table pagination, tooltips) then use the host's
localization while the app's own translations keep coming from the i18n
instance.

## Accessibility

Every component test runs axe over the rendered unit
(`test-utils/axe.ts`), with two deliberate exceptions: `color-contrast`
is disabled because jsdom does no layout or color computation -- a
contrast result there is neither trustworthy nor actionable, and
contrast lives in the theme (palette roles over surfaces), which the
tokens package pins and the factory maps; and `region` is disabled
because the units under test are components, not full pages. Structure
choices worth knowing: PageHeader renders a real `h1` and wraps its
breadcrumb trail in a labeled `nav` landmark with the current page
marked `aria-current`; EmptyState icons
are `aria-hidden` (text carries meaning); ConfirmDialog wires
`aria-labelledby`/`aria-describedby` ids; DataTable uses real table
semantics with `columnheader` sort buttons and `aria-sort`, selection
checkboxes labeled from the namespace (the partial-page header is
`aria-checked="mixed"`), and a filter input whose accessible name
equals its visible text. Do not disable further axe rules without the
same rationale documented here.

## Dependencies

| Package | Kind | Why |
|---|---|---|
| `react`, `react-dom` | peer (required, ^18 or ^19) | the host owns the React tree; one copy makes `useTranslation` and hooks inside shipped components safe. devDependencies pin the tested React 19 |
| `@mui/material` | peer (required, ^9.5) | theme and components; two MUI copies would split the theme context. devDependency 9.5.0 is the tested point |
| `@emotion/react`, `@emotion/styled` | peer (required, ^11) | MUI's own runtime requirements -- the emotion context must be shared with the host |
| `react-hook-form` | peer (required, ^7) | the form family's `FormProvider`/`Controller` identity needs one RHF in the tree, and `FormLayout`'s `UseFormReturn` must be the host's own type. The pinned devDependency is the tested point (the peer range is the ^7 API family) |
| `zod` | peer (required, ^4) | the host builds the schema `zodFormResolver` consumes, so the schema instance and this package's `ZodType` must be one class -- one zod in the tree, exactly like `react-hook-form`. devDependency 4.6.7 is the tested point |
| `@speed/tokens`, `@speed/i18n` | dependencies | the token tree this package maps, and the i18n instance/bindings every component renders through |
| `qrcode-generator` | dependency | encodes an enrolment URI into the module matrix `TotpQrCode` draws; the package has no runtime side effects and tree-shakes with the component |
| `libphonenumber-js` | dependency | the per-country phone data behind `PhoneNumberField` and its helpers: calling codes, as-you-type grouping and number-plan validation. Imported from its `mobile` metadata build, about 100 KB raw / 25 KB gzipped of metadata plus the parser/formatter code. That build carries the mobile number-plan patterns, so a number of a legal length but an impossible plan is refused instead of being sent. The package sets `sideEffects: false`, so a bundle that does not use the phone control tree-shakes it away |

## Deferrals and recorded decisions

- **DataTable column-hiding / priority-reflow for narrow containers**:
  shipped (see the DataTable section's Column priority subsection) --
  an opt-in `priority` field on `DataTableColumn` hides lower-priority
  columns first as the table's container narrows through the shared
  breakpoint scale, alongside the unaffected horizontal-scroll fallback
  for columns that don't opt in.
- **Validation from generated types**: a zod resolver ships
  (`zodFormResolver`), and the validation-error contract is the seam it
  plugs into -- the resolver emits ui-kit keys, the family renders them.
  Automatic *derivation* of a zod schema from the API-generated types is
  still not implemented; hosts author the schema.
- **Error-code mapping**: backend error codes render verbatim unless
  they happen to be ui-kit keys. A code-to-text resolver (which
  namespace owns which codes) is not implemented; the form family
  resolves keys in the ui-kit namespace only.
- **Shadows adapter**: the floored 25-entry ramp (nearest token slot at
  or below each elevation) is a deliberate decision over interpolation,
  recorded in `createAppTheme.ts` and pinned by its tests.
- **no-literal-text scope**: the workspace rule catches the direct
  routes (bare JSX text, text-bearing attribute literals, plain-literal
  children) over package `src`. Indirect routes (a ternary whose
  branches are literals, a literal passed into a component across a
  boundary) are not flagged -- hosts own their literals; the rule is
  the floor, not the ceiling.
- **Storybook**: no preview harness exists; components are covered by
  jsdom unit tests plus axe scans, and color-contrast verification is
  not implemented (see Accessibility for what axe can and cannot
  determine under jsdom).
- **Tone 950**: the neutral ramp's 950 step has no MUI grey slot and is
  deliberately not mapped (see the factory table).

## Development

From `web/packages/ui-kit`: `pnpm lint`, `pnpm typecheck`, `pnpm test`,
`pnpm build`. The unit suite runs in jsdom (`vitest.config.ts`); the
`*.browser.test.tsx` cases run in real Chromium through the workspace's
browser config (`web/vitest.browser.config.ts`, `make web-browser`), so
rendered geometry and focus behavior are measured against real layout.
Shared helpers live in `test-utils/`
(`renderWithProviders` builds the host tree -- fresh i18n instance per
call, namespace registered -- `expectNoAxeViolations` runs axe -- and
`@speed/test-utils/emitted-css`'s `emittedStyleText()` reads the CSS text emotion has
injected into the document, used by the container- and media-keyed sx
assertions the responsive tests need: jsdom evaluates neither real
layout nor container queries nor `@media` conditions, so those tests are property/snapshot
proofs
that the intended declaration was wired into the render, not proofs
that either side of a breakpoint looks correct at a real viewport or
container width). Bilingual fixtures are the shipped locale files under `src/locales/`,
imported by sources and tests; `src/usage-example.test.tsx` compiles and
executes both the Quick start composition and the "Write feedback"
section above, so the documented usage cannot drift from the API. The workspace `no-literal-text` rule and its
rule tests live at `web/eslint-rules/` (rule tests run from the web
workspace root: `pnpm exec vitest run eslint-rules/no-literal-text.test.mjs`);
the rule applies to this package's `src` but not its test files --
fixture strings are data, not rendered product text.
