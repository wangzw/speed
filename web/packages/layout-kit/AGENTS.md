# AGENTS.md — @speed/layout-kit

## What this package is

Shared app chrome at the same architectural tier as `@speed/ui-kit`:
`AppShell` (a responsive nav drawer and content region arranged as
either a fixed top bar or a sidebar whose drawer paper carries the
app-bar content, plus an opt-in host-controlled desktop sidebar collapse
and host slots immediately before and after the drawer's nav landmark),
`RouteGuard` (a
route/content gate driven entirely by a host-injected status), `Avatar`
(a presentational identity chip -- image or initials, off the accessibility
tree on request, plus `avatarInitials`, the same initials derivation, so a
wrapping control can put the visible glyph inside its own accessible name)
and `isPlainPrimaryClick` (the shared judgement in-app
navigation links use before intercepting a click). All are fully controlled
and props-driven, carry no
business or tenant semantics, and — the property that matters most for
this package — carry no opinion about *how* a host authenticates or
authorizes a user. `product-shell` (the tenant-facing shell) and the
platform-staff admin `@speed/admin-ui` are the shipped consumers,
both building their frame on this package's `AppShell` while `RouteGuard`
is composed host-side; that only stays true if nothing here ever imports
a concrete one. `AppShell` names its navigation landmark from the
package's own `appShell.navLabel` by default, overridable through the
additive `navLabel` prop a host uses to keep two shells' landmarks
distinguishable. Built-in user-facing strings live in the
bilingual `layout-kit` namespace; the repo's text discipline (both
languages, identical key sets, nothing inline) is enforced over this
package's `src` by the workspace's own `speed/no-literal-text` ESLint
rule. The public surface is `src/index.ts`; everything under
`src/internal/` is plumbing and deliberately not exported.

## Non-negotiable rules

- **`RouteGuard` must not import any concrete authentication or
  routing package.** Its authorization decision arrives as the
  `status: RouteGuardStatus` prop — a plain value the host computes and
  re-renders with, never a callback (`() => boolean` or similar) that
  this package invokes. This is the single most important rule in the
  package: an `auth-core` or router import here, however small, would
  force every consumer shell onto one authorization mechanism
  and defeat the reason this package exists as a separate layer from
  `product-shell`/`admin-ui`. If a change looks like it needs one,
  stop and push the decision back onto the host's `status` computation
  instead.
- **No dependency on `auth-core`, `api-client`, `api-sdk`, or any
  package that assumes a specific authentication mechanism.** Same
  rule as above, stated as a dependency-graph constraint: check
  `package.json` before adding anything, not just import statements in
  `RouteGuard.tsx`.
- **AppShell never does path-matching or routing logic.** `navItems`
  (including each item's `selected` state) is entirely host-computed;
  different hosts use different routers, and this package must work
  with all of them identically.
- **The drawer's `navHeader`/`navFooter` slots stay outside the nav
  landmark.** Each renders inside the drawer paper immediately before or
  after the `nav` element, in both drawer variants, as the landmark's
  sibling -- never its child. The landmark and its accessible name must
  not change when either slot is used, and an absent slot must render
  nothing and add no height. A render-function slot's `narrow` reflects
  only the mounted drawer (true just for the collapsed rail; the
  temporary drawer is always false), and its `closeDrawer` closes an
  uncontrolled temporary drawer, reports through `onMobileOpenChange`
  when the drawer is controlled, and is a no-op for the permanent drawer.
- **A navigation item's count badge is drawn outside its label and hidden
  from assistive technology.** `AppShellNavItem.badge` carries the drawn
  count (`text`) and the item's accessible name (`label`). The badge
  element is `aria-hidden` with pointer events disabled, the item's
  accessible name is `badge.label` (which contains the visible label), and
  only the label truncates when the row is tight. In the expanded sidebar
  and the narrow-viewport drawer the badge sits at the row's end; in the
  collapsed rail it sits at the icon's top-right inside the rail width and
  `RailTooltip` carries `badge.label`. Child items support badges, group
  headings do not, and the colours come from `primary.main` and
  `primary.contrastText`.
- **`shellLayout` is an enum over built-in forms, not a free slot.**
  `AppShellShellLayout` (`'topbar' | 'sidebar'`) is the registry of
  chrome arrangements; a host selects one and nothing else. The landmark
  structure, focus order, fixed-head measurement and the drawer's two
  variants are this component's accessibility guarantees and must not be
  reassembled by a host. Adding a form is a platform change in one
  commit: the union member, its region mapping in `AppShell`, jsdom
  cases, Chromium geometry cases, the design document and this package's
  docs. Content-only variation (brand, actions, account menu) uses the
  existing slots and leaves `shellLayout` alone. Do not accept a host
  element in place of a form, and do not branch on a string this package
  does not enumerate.
- **Every drawer paper is a fixed column; only the chrome rows are
  layout-specific.** In both layouts the paper never scrolls
  (`overflow: hidden`), the `nav` takes `flex: 1 1 auto; minHeight: 0;
  overflowY: auto` as its one scrolling region, and `navFooter` follows
  it at the bottom of the column. This is not optional in the `topbar`
  layout: the fixed app bar already carries the header, the actions and
  the user menu, so the paper's bottom edge is the account entry's only
  home. The `sidebar` form adds its own chrome rows around that column
  -- the brand and collapse toggle at the top, `headerActions` and
  `userMenu` pinned at the bottom -- and drops the app bar and fixed
  head at `md` and up. Those rows, not the scrolling behavior, are what
  `shellLayout === 'sidebar'` conditions.
- **`isPlainPrimaryClick` is shared by convention, not by dependency.**
  `@speed/admin-ui` consumes it; `@speed/route-kit` keeps a
  private variant because that package is independent of
  every sibling package and must not import this one. The variant is
  deliberately stricter: `button` must be exactly `0` (this function
  treats an absent value as the primary button), and every `target` other
  than absent, empty or `_self` is rejected (this function rejects only
  `_blank`), so `_top`, `_parent` and named windows are left to the
  browser. Both copies reject an anchor carrying `download` and an event
  already default-prevented. A change to either copy's criteria --
  primary button, no ctrl/meta/shift/alt, the anchor criteria, not already
  default-prevented -- belongs in both copies in the same change. Do not
  widen it here into routing behavior:
  the function only judges the event; the caller intercepts and routes.
- **Narrow-viewport protection is never a new host-facing
  behavior.** The mobile drawer's paper width cap (a CSS `min()`) and
  the AppBar Toolbar/`headerActions` `flexWrap: 'wrap'` are purely
  additive styling with no prop added or changed. The one non-CSS
  piece is a ResizeObserver on the one fixed head container (the app bar
  or minimal top bar, where one renders, plus the banner slot below it at
  `md` and up; below `md` the banner sits in a fixed layer of its own
  under the temporary drawer, which the same observer measures),
  whose measurement feeds the offset placeholders that keep content
  clear of the fixed (wrap-capable) head -- internal-only, no prop and no
  host-visible behavior. A `sidebar` shell renders that container only
  when it has a banner or the viewport is below `md`; without one it
  renders no placeholder at all, because jsdom's unmeasured fallback
  would otherwise leave the theme toolbar height as a permanent gap. The
  measurement resets on a layout switch or a breakpoint crossing. Do not "fix" a narrow-viewport complaint by inventing an
  auto-collapsing overflow menu or similar new behavior here —
  AppShell renders only what the host gives it, and a genuine need
  for host-computed overflow behavior belongs to the host composing
  this package, not to AppShell itself. The desktop sidebar collapse is
  not that: it is an explicit, host-controlled prop pair
  (`sidebarCollapsed` / `onSidebarCollapsedChange`) a host opts into,
  never an implicit responsive behavior — omitting it keeps the
  always-open permanent drawer. Collapsing narrows that drawer to the
  icon-only rail of `max(theme.spacing(7), 44)` px: the spacing base
  derives the width, and the 44px floor keeps the rail at the touch-target
  minimum under a theme preset that shrinks that base (no shipped
  preset changes the spacing base; a custom preset still can). The drawer stays mounted, each entry keeps its
  icon with the label shown as a tooltip, and an icon-less entry keeps
  its label rather than going blank.
- **This package makes zero HTTP calls.** There is no scope in which
  it legitimately needs to — if a change wants to fetch anything, that
  is a sign scope has drifted; stop and re-read the package README's
  Deferrals section before adding a request anywhere. The workspace's
  `speed/no-direct-http` ESLint rule enforces this (this package is
  simply absent from its one whitelist, `packages/api-client`).
- **Text renders from the `layout-kit` namespace, from `@speed/ui-kit`'s
  own namespace (via `RouteGuard`'s default denied fallback), or from
  host props — never inline in code.** The `speed/no-literal-text` rule
  (workspace config at `web/eslint.config.mjs`, implementation and rule
  tests in `web/eslint-rules/`) enforces this over `src/`; package
  tests and `test-utils/` are exempt by config because fixture strings
  are data. Route new text through `useLayoutKitTranslation` instead of
  weakening the config.
- **The two locale files stay a bilingual pair.** A new built-in string
  adds one key to both `src/locales/zh-CN.json` and `en-US.json` in
  the same commit, with identical nested structure. Registration
  rejects drift at runtime (`registerNamespace`'s leaf-parity and
  plural-coverage validation, `web/packages/i18n/src/register.ts`, called
  in the host and in `renderWithProviders`). The package has no
  `resources.test.ts`, so nothing asserts the pair at file level; a
  package-level test would be the natural home if one is wanted.
- **The namespace registers once, at host bootstrap — never inside the
  package.** Components only consume the registered namespace; the
  package never imports `@speed/i18n`'s `registerNamespace` outside
  `test-utils`.
- **Components are fully controlled.** No fetch, no data mutation, no
  business state, no implicit routing decisions. `AppShell`'s mobile
  drawer open state is the one allowed interaction-local exception
  (uncontrolled by default, promotable to controlled), the same
  carve-out the contract allows for an interaction-local open state.
  Two transitions hang off that carve-out and only off it: the
  uncontrolled temporary drawer closes itself when a nav item is
  activated (the host's own `onClick` still runs first, and controlled
  hosts keep the pre-existing contract -- the shell reports nothing and
  closing stays the host's next render), and the skip link focuses the
  `main` landmark programmatically rather than navigating to a fragment
  (fragment navigation rewrites `location.hash`, losing a hash-routed
  host's route; this is focus movement, never a routing decision).
- **No direct `@speed/tokens` dependency.** `AppShell` reads
  `breakpoints.values` / `zIndex.values` through the ambient MUI theme
  a host's `AppThemeProvider` already builds (`useTheme()`), exactly as
  `ui-kit`'s own components do — not through a direct package import.
  Reintroducing one needs a concrete gap in the ambient theme, recorded
  the same way this decision is (README's Dependencies section).
- **`RouteGuard`'s one concrete coupling is `@speed/ui-kit`, and it
  stops at chrome.** Its default `deniedFallback` reuses `ui-kit`'s
  `EmptyState variant="noPermission"` rather than inventing a second
  "access denied" text block. Do not let this widen into any other
  `ui-kit` import that carries authorization semantics — `ui-kit`
  itself has none to offer, and none should be added to it on this
  package's behalf.
- **`RouteGuard`'s default denied composition renders at a page-level
  `h1`, host-adjustable through `headingLevel`.** The denied gate
  replaces the page content it guards, so the composed EmptyState's
  title is the page's own heading by default (`h1`); `headingLevel`
  (ui-kit's own `EmptyStateHeadingLevel` union, forwarded to the
  EmptyState the default composes — the same shape auth-ui's
  `SessionEndedScreen` gives its own whole-page placeholder) lets a
  host whose page heading precedes the gate continue its order without
  a skip. Only the default composition is affected: a host-supplied
  `deniedFallback` owns its own heading structure entirely. Never drop
  the heading forward back to ui-kit's stock `h6` default for the
  gate's own fallback — that renders a heading level no page can start
  at, and the package's denied-state axe scans pin the `h1` default
  and the host-forwarded continuation.
- **Accessibility is asserted, with recorded exceptions.** `AppShell`
  is page-level chrome (fixed header, nav drawer, main region), so its
  tests run axe with the `region` rule left **enabled** and its
  landmarks (`nav`, `header`, `main`) explicitly asserted;
  `RouteGuard` gates per-widget host content, so its tests use the same
  `region`-disabled carve-out `ui-kit`'s own component tests use.
  `color-contrast` is disabled everywhere in this package's tests for
  the same reason `ui-kit` disables it: jsdom computes no layout or
  color, so a contrast result there is neither trustworthy nor
  actionable. Do not disable further rules without the same kind of
  recorded rationale.
- **Framework peers stay peers.** `react`, `react-dom`, `@mui/material`
  and `@emotion/*` are peer (required) dependencies — single copies in
  the host tree are what make theme/context identity work; this
  package never depends on them directly. `@speed/i18n` and
  `@speed/ui-kit` are regular dependencies.
- **The public API is frozen by convention.** Lockstep versioning makes
  an exported-signature change a breaking release; extend the surface
  only intentionally. A public change ships, in one commit: the code,
  its tests, this AGENTS.md, the README (contract prose and the
  resource table when keys change), and the compiled usage example when
  the documented composition changes.

## Testing

Unit tests are vitest + jsdom, one file per source file under `src/`,
shared helpers only in `test-utils/` (`renderWithProviders` mounts the
unit under the real host tree — `I18nextProvider` around `ui-kit`'s own
`AppThemeProvider`, both namespaces registered, fresh i18n instance per
call so the double-registration guard never fires across tests;
`expectNoAxeViolations` runs axe, always `await`ed; `mockMatchMedia`
stubs jsdom's missing `window.matchMedia` for `AppShell`'s
desktop/mobile split -- its returned handle's `changeMatches` flips a
mounted shell across the breakpoint, and `resize-observer.ts`'s
`stubResizeObserver` stubs the header-height measurement that the
spacer tests drive). Bilingual assertions import the shipped bundles
(`../locales/zh-CN.json`, `en-US.json`, and — where a test asserts
`RouteGuard`'s denied fallback — `ui-kit`'s own shipped bundles) —
never inline a language literal. `src/usage-example.test.tsx` compiles
and executes the README's Quick start composition, so the documented
usage cannot drift from the API; when that composition changes, this
file changes with it.

The Chromium tier lives beside the component in
`src/components/AppShell.browser.test.tsx` and is run by the workspace's
`make web-browser`, not by this package's `test` leg. It owns the
invariants jsdom cannot evaluate -- the fixed head's real height, the
offset placeholders in both layouts, the pinned sidebar bottom row and
the collapsed rail -- so a new `shellLayout` form adds its geometry
cases there (and its structural cases to the jsdom suite) in the same
change.

**Responsive sx assertions**: a plain, non-breakpoint-gated sx value
(`flexWrap: 'wrap'` on the
Toolbar and `headerActions` group) computes fine through jsdom's
`getComputedStyle`, so those stay ordinary `toHaveStyle` assertions.
The mobile drawer's `width: min(sidebarWidth, 85vw)` is not
breakpoint-gated either, but a CSS math function jsdom's simplified
style engine may not evaluate reliably, so that one instead asserts
against `@speed/test-utils/emitted-css`'s `emittedStyleText()` — the actual
generated CSS text, read across every `<style>` tag in the document.
Both forms are property/snapshot proofs that the intended declaration
was wired into the render; neither proves the layout looks correct at
a real narrow viewport, which this package's jsdom suite cannot render
at all (see the Storybook deferral below).

## Deferrals (recorded, do not re-open silently)

- **`auth-core` wiring**: no auth package is imported here by design
  (see the non-negotiable rules); the Quick start's `status` stub is
  deliberate, and the host-injected `status` value is the only wire.
- **`admin-shell`**: the platform-staff admin ships as
  `@speed/admin-ui`, which builds its frame on `AppShell` (the frame
  `product-shell` uses) and leaves `RouteGuard` to hosts.
  `product-shell` composes `AppShell` as its authenticated
  frame while leaving `RouteGuard` to hosts -- its gated-journey suite
  composes the gate inside the shell's children, fed a status the
  fixture host computes from the role lists it attached, the exact
  host-injected shape this package's non-negotiable rules require.
- **Browser-driving leg against a server**: no host ships in the tree.
  The layout's geometry, focus order and focusability are measured in
  real Chromium by `src/components/AppShell.browser.test.tsx` (the
  workspace's `make web-browser` tier), and
  `src/usage-example.test.tsx` is the in-form leg; nothing drives the
  composed frame against a real server.
- **Storybook**: no preview harness exists; components are covered by
  jsdom tests + axe, and color-contrast verification is not
  implemented, same as `ui-kit`.
- **The `no-literal-text` rule** catches the direct literal routes but
  not indirect ones (ternary branches, literals crossing component
  boundaries) — documented partial enforcement; hosts own their
  literals.
