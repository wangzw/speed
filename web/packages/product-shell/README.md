# @speed/product-shell

The tenant-facing assembly shell. This package composes the shared app
chrome (`@speed/layout-kit`'s `AppShell`), the sign-in family
(`@speed/auth-ui`) and the headless session hooks (`@speed/auth-core`) into
one ready-to-copy front door for a tenant-facing business application. The
platform-staff shell of the same tier is not built.

The package exports `ProductShell` (and its props type, together with the
`sessionEnded` slot types those props name) plus the
`PRODUCT_SHELL_NAMESPACE` / `productShellResources` pair every sibling
ships for its own namespace, and it ships the app-entry assembly as a
second entry — `@speed/product-shell/bootstrap`'s `bootstrapSpeedApp`,
which takes one declarative definition and wires the whole page
composition, with `createSpeedI18n` and `SpeedAppProviders` exported so a
test bench builds the same instance and provider stack (see "The
app-entry assembly" below). The shell itself renders one of three
branches from the authenticated snapshot:

| Snapshot | Branch |
| --- | --- |
| authenticated | The `AppShell` frame around your app `children`, in either chrome form (`banner` + nav `drawer` + `main`, or the sidebar arrangement selected by `shellLayout`) |
| anonymous, app never reached | The host's `signIn` slot (pair it with `@speed/auth-ui`'s `SignInScreen`) |
| anonymous, app was reached | The `sessionEnded` slot, or the default `SessionEndedScreen` if none |
| anonymous after a `logout({ signInAgain: true })` | The `signIn` slot (the default ended screen when no slot is given) |

That third branch is the reason the shell exists as a component rather than
as two lines of hooks in every app: a signed-out user who was inside the app
must not fall back to a fresh-visitor sign-in. The shell remembers that the
app was reached, per session, in component state; the session itself stays
in `@speed/auth-core`, unattached to any view.

Because the shell is a whole-page switch it also owns the page-swap
accessibility duties, in the sibling family's shape: every branch flip
hands focus to the new page — the first level-one heading inside the
branch's main landmark, else that main landmark, else the branch's first
level-one heading when it has no main, else its own focusable,
non-tab-stop wrapper (ui-kit's `focusPageLanding`) — unless
the new branch has already put focus somewhere inside itself in the same
commit; and every flip into the session-ended
view — the destination the shell cannot tell apart by cause, a server-side
session death and an explicit sign-out being the same snapshot flip —
announces itself through a `role="status"` region. That announcement is
the shell's one string of its own, read from the `product-shell` namespace
(below); every other string on the frame and the default ended screen
comes from the layout-kit and auth-ui namespaces, which the host registers
anyway. The announcement renders only when the `product-shell` namespace
is registered; an unregistered host keeps the focus transfer and gets no
raw key text.

## Quick start

```tsx
import { createI18n, I18nextProvider, registerNamespace } from '@speed/i18n'
import { AppThemeProvider, UI_KIT_NAMESPACE, uiKitResources } from '@speed/ui-kit'
import { LAYOUT_KIT_NAMESPACE, layoutKitResources } from '@speed/layout-kit'
import { AUTH_UI_NAMESPACE, authUiResources, SignInScreen, SignOutButton } from '@speed/auth-ui'
import { TENANCY_UI_NAMESPACE, tenancyUiResources, TenantSwitcher } from '@speed/tenancy-ui'
import { attachSession, useCurrentTenant } from '@speed/auth-core'
import type { AuthSession } from '@speed/auth-core'
import { PRODUCT_SHELL_NAMESPACE, productShellResources, ProductShell } from '@speed/product-shell'

// Boot once, before render:
const i18n = createI18n({
  supportedLanguages: ['zh-CN', 'en-US'],
  defaultLanguage: 'zh-CN',
  // ...your storage / URL / navigator sources
})
registerNamespace(i18n, UI_KIT_NAMESPACE, uiKitResources)
registerNamespace(i18n, LAYOUT_KIT_NAMESPACE, layoutKitResources)
registerNamespace(i18n, AUTH_UI_NAMESPACE, authUiResources)
registerNamespace(i18n, PRODUCT_SHELL_NAMESPACE, productShellResources)
registerNamespace(i18n, TENANCY_UI_NAMESPACE, tenancyUiResources)
attachSession(session) // your @speed/auth-core session, already wired to api-client

// The tenants the signed-in user may switch between -- host data (your
// membership source), in host order. The names render as host content.
const tenants = [
  { id: 'tenant-1', name: 'Sunshine Dental' },
  { id: 'tenant-2', name: 'Bright Smile Clinic' },
  { id: 'tenant-3', name: 'Harbor View Orthodontics' },
]

// The multi-tenant userMenu (see the section below): the current tenant,
// read through auth-core's useCurrentTenant, feeds tenancy-ui's switcher
// beside auth-ui's sign-out button.
function UserMenu({
  session,
  onSwitched,
}: {
  session: AuthSession
  onSwitched: (tenantId: string) => void
}) {
  const current = useCurrentTenant()
  return (
    <Box sx={{ display: 'flex', alignItems: 'center', gap: 1 }}>
      <TenantSwitcher
        session={session}
        tenants={tenants}
        currentTenantId={current?.tenantId ?? null}
        onSwitched={onSwitched}
      />
      <SignOutButton session={session} />
    </Box>
  )
}

export function App() {
  return (
    <I18nextProvider i18n={i18n}>
      <AppThemeProvider i18n={i18n}>
        <ProductShell
          navItems={[
            { id: 'home', label: 'Home', href: '/', selected: true },
            // ...every item carries its own selected state (host-computed)
          ]}
          header="My App"
          signIn={<SignInScreen session={session} />}
          userMenu={
            <UserMenu
              session={session}
              onSwitched={(tenantId) => {
                // The switch committed: auth-core's survival rules
                // already dropped the previous tenant's permission
                // lists, so re-attach /me-derived lists for the new
                // tenant and drop the previous tenant's query caches
                // here (see the gated-journey suite for this duty
                // played for real).
              }}
            />
          }
        >
          {/* The authenticated application: routes, pages, content */}
          <MyRoutes />
        </ProductShell>
      </AppThemeProvider>
    </I18nextProvider>
  )
}
```

`src/usage-example.test.tsx` compiles and runs this composition — sign in,
frame, tenant switch through the userMenu, sign out, the default
session-ended screen, and a return to the sign-in view — over a real
`@speed/api-client`, pinning every request in order, bodies included, so
the quick start cannot drift from the API.

## The app-entry assembly

`@speed/product-shell/bootstrap`'s `bootstrapSpeedApp(container,
definition)` is the one call a delivered app's main module makes: the
app declares everything that varies in one table, and the assembly
wires the whole entry composition a host used to hand-derive.

```tsx
import { bootstrapSpeedApp } from '@speed/product-shell/bootstrap'
import { TENANCY_UI_NAMESPACE, tenancyUiResources } from '@speed/tenancy-ui'
import { MY_APP_NAMESPACE, myAppResources } from './resources.js'
import { MyServicesProvider } from './app-services.js'
import { MyView } from './app.js'
import { clearMyDraft } from './views/my-draft.js'

bootstrapSpeedApp(document.getElementById('root')!, {
  // The app's own namespaces. The family four the assembly composes —
  // ui-kit, layout-kit, auth-ui and product-shell's own — register
  // automatically; listing one of them here replaces that namespace's
  // shipped bundle (see "Replacing platform copy").
  namespaces: [
    { namespace: TENANCY_UI_NAMESPACE, resources: tenancyUiResources },
    { namespace: MY_APP_NAMESPACE, resources: myAppResources },
  ],
  // Producers of app-level providers, outermost first, between the
  // standard stack and the view; each receives the assembled session,
  // client (as the RequestFn it is) and query client.
  providers: [
    ({ session, api }, children) => (
      <MyServicesProvider session={session} api={api}>
        {children}
      </MyServicesProvider>
    ),
  ],
  // The app's view root: your ProductShell composition (the quick
  // start above) or any view.
  view: <MyView />,
  // Optional: replaces the shipped session-end default. The context
  // hands over evictAllQueries() so an override can compose it.
  sessionEnded: (context) => {
    context.evictAllQueries()
    clearMyDraft()
  },
  // Optional: the tenant every request announces as the tenant header
  // (X-Tenant unless client.tenantHeader renames it) — the tenant NAME
  // the backend's resolution layer looks up by name, read per attempt.
  // Omit it when the app makes no tenant-scoped calls.
  tenantProvider: () => currentTenantName,
})
```

What the assembly wires in that one call: a fresh bilingual i18n
instance (`?lang=` parameter, stored choice, navigator languages, en-US
last) with the family four registered and the platform error-copy
bundle (`@speed/i18n/platform-errors`) named as the fallback namespace,
so a backend error code no package namespace covers resolves to the
module catalog's own words instead of the raw key; the cookie-delivered
auth-core session over the generated authn operations, attached before
render and restored from `GET /api/v1/auth/session` once at boot so a reload
stays logged in — the view renders only after that one restore settles, so
a signed-in reload never flashes the sign-in surface first; one
`@speed/api-client` client
over the environment's fetch with `credentials: 'same-origin'` (the
session cookie on every request) and the session's `restore()` as its
401-refresh leg, and the definition's `tenantProvider` as its tenant
header source, bound into the api-sdk runtime seam; the no-retry
query client and the session-end strategy; then the provider stack —
StrictMode around I18nextProvider around `AppThemeProvider` around
`QueryClientProvider`, then your providers around your view. It also
declares the page language: `<html lang>` follows the instance at boot
and on every language change, and the subscription is released when the
page unmounts. It returns `{ root, i18n, queryClient, session }` for
hosts and harnesses that act on the composition.

### Definition options

Every field below except `view` is optional; a definition that sets none
of them behaves exactly as the shipped defaults describe.

| Field | What it configures |
| --- | --- |
| `namespaces` | The app's own i18n namespaces (each registered exactly once). Listing one of the four framework namespaces — `ui-kit`, `layout-kit`, `auth-ui`, `product-shell`'s own — replaces that namespace's shipped bundle instead of registering it twice; that is the documented way to replace platform copy wholesale. |
| `resourceOverrides` | Host resources merged into a namespace's base bundle before its one registration, keyed by namespace then language. Applies to the four framework namespaces, the platform-errors namespace and every `namespaces` entry; a namespace key outside that set throws rather than being silently unread. Every leaf the overlay names must exist in the base (an unknown leaf throws); a language the base does not carry is taken whole, and is registered when it belongs to the instance's supported set. After the merge each namespace's language set is reduced to the instance's supported languages. |
| `providers` / `view` | App-level providers (outermost first) between the standard stack and the view, and the view root itself. |
| `sessionEnded` | Replaces the shipped session-end action; the context hands over `evictAllQueries()` so an override can compose it. |
| `baseUrl` | The client's base URL; defaults to `window.location.origin`. |
| `client` | Options merged into `createClient`: `credentials` (`'same-origin'` — the default — or `'include'`), `reporter`, `retryPolicy`, `timeoutMs`, `fetch`, `tenantHeader`. |
| `theme` | `projectTokens`, `defaultMode` and the preset pair `presets` / `defaultPreset`, forwarded to the `AppThemeProvider` inside the stack. `presets` is the shelf of named token diffs the provider may switch between (a host supplies the shipped `@speed/theme-presets` or its own); `defaultPreset` is the id to start at, and an id absent from the list falls back to its first entry rather than throwing. `projectTokens` follows the token role tones: a role's `main` is its light-surface tone and `lightDark` its dark-surface tone, so a brand recolor names both; the default tree gives `lightDark`, so overriding only `main` or `light` leaves dark mode on the default tone. `defaultMode` is the initial color-mode preference and accepts `'system'`, which follows the device. |
| `i18n` | Options merged into `createI18n`: `supportedLanguages`, `defaultLanguage`, `storageKey`, `urlParameterName`, `onMissingKey`, `profileLanguage`. |
| `tenantProvider` | The tenant name announced per request as the tenant header. See below for how it differs from the tenant id. |
| `documentLanguage` | `false` disables the `<html lang>` binding. |

**`client.credentials` and deployment topology.** The session cookie is
the credential, so the definition offers only the two cookie-carrying
modes. `'same-origin'` (the default) covers the single-origin
deployment. A cross-origin **same-site** deployment (the API on
`api.example.com`, the page on `app.example.com`) passes `'include'` and
the backend must accept credentials from that origin. A cross-**site**
deployment is not supported: the session cookie refuses `SameSite=None`.

**`tenantProvider` is the name, not the tenant id.** The value is
transported as the tenant header (`x-tenant` unless `client.tenantHeader`
renames it) and is the name the backend's tenant resolution layer looks a
tenant up by; the roster turns it into an identifier. It is a different
fact from the tenant id `@speed/auth-core`'s `TenantProvider` carries,
which is what host query keys are scoped by. A host whose names differ
from its ids answers with the name here and keeps the id in
`TenantProvider`.

**Tenant white-labelling is runtime composition, not a definition
field.** The definition's `theme` carries project-level tokens only. To
apply tenant tokens at runtime, nest an `AppThemeProvider` with
`tenantOverrides` inside the application's own tenant provider, around
the views whose tenant is resolved:

```tsx
function TenantTheme({ tenant, children }: { tenant: Tenant; children: ReactNode }) {
  return (
    <AppThemeProvider i18n={i18n} projectTokens={projectTokens} tenantOverrides={tenant.tokens}>
      {children}
    </AppThemeProvider>
  )
}
```

### Replacing platform copy

Two routes exist, and they compose:

- **One leaf or a few** — `resourceOverrides` names the namespace and
  language and the leaves to replace. An unknown leaf throws, so an
  upgrade that renames a key surfaces immediately instead of silently
  leaving the overlay pointing at nothing. A namespace key the assembly
  never registers throws as well — a misnamed namespace, or an override
  written for a package never listed in `namespaces`, would otherwise
  never be read.
- **A namespace wholesale** — list it in `namespaces` with a complete
  bundle pair. For one of the four framework namespaces that replaces the
  shipped bundle (registering it a second time is what throws).

### `createSpeedI18n` and `SpeedAppProviders`

`createSpeedI18n(options?)` builds the instance `bootstrapSpeedApp`
renders with: `createI18n`'s options (the definition's `i18n` field is a
subset), the app's `namespaces` and `resourceOverrides`, the four
framework registrations, the platform-error registration and the
per-namespace language reduction. `SpeedAppProviders({ i18n,
queryClient, theme?, children })` renders the standard stack — StrictMode
around `I18nextProvider` around `AppThemeProvider` around
`QueryClientProvider` — so a host's view-level test bench and production
share one construction. Both are exported beside `createQueryClient` and
`watchSessionEnd` for hosts assembling by hand.

**The shipped session-end default**: the moment the session ends — a
sign-out or a cookie that no longer holds (a refused credentialed
request, the same flip) — the whole
query cache is evicted. Every row was fetched under the departing
principal and the identity-domain rows live under bare
spec-path keys no tenant-scoped removal reaches, so nothing may
outlive the session. A declared `sessionEnded` replaces that action
(the context's `evictAllQueries()` is the default to compose it
with). Four pieces are exported for hosts assembling by hand:
`watchSessionEnd(session, queryClient, handler?)` wires the strategy
onto your own session and query client, `createQueryClient()` builds the
same no-retry client outside a full bootstrap, `createSpeedI18n()` builds
the same registered instance, and `SpeedAppProviders` renders the same
provider stack.

`src/bootstrap.test.tsx` compiles and runs this composition — jsdom
mounts of `bootstrapSpeedApp` (automatic and declared registration,
framework-namespace replacement, resource overlays including a whole
added language, provider order, the client and theme options, the
document-language binding, a declared baseUrl, the default's eviction,
an override replacing it) plus the `watchSessionEnd` transition matrix
(sign-out evicts, a refused refresh evicts, a never-authenticated
session and a tenant switch evict nothing) over a real session and a
real QueryClient, so the assembly cannot drift from this section.

## Multi-tenant userMenu

ProductShell has no tenant-switching code of its own; switching tenants is a
host route change, not a session operation, and the shell's `userMenu` slot is
where the composed control belongs. The composition shown above is the packaged
evidence of it:

- `useCurrentTenant` (auth-core) reads the current tenant from the
  `TenantProvider` the host mounts — the tenant its route resolves. Its value
  feeds the switcher's `currentTenantId`. Until the host supplies one the hook
  returns null, the switcher shows the `noCurrentTenant` text and is disabled —
  there is nothing to switch from.
- Picking a row that is not the current tenant calls the switcher's
  `onSelect(id)` once, and the switcher stops there: it knows no session, sends
  no request and navigates nowhere. The host switches its own route, hands the
  new id back as `currentTenantId`, updates the tenant context it mounts on
  `TenantProvider`, and evicts the departing tenant's query cache
  (`evictTenantQueries`, called with the id read before the switch). A tenant
  is a request's routing fact, so `AuthSession` carries none and auth-core
  exposes no switch operation.
- Route-level authorization over the tenant-scoped permission lists is
  likewise host composition — layout-kit ships the `RouteGuard` to hang in
  `children`, fed a status the host derives from `usePermission` — and the
  fixture host of the gated-journey suite plays that whole duty over this
  shell's frame; see Development.

Composing the switcher requires registering tenancy-ui's namespace on the
host's one i18n instance (the fifth registration above), like every other
package whose strings render in the frame.

## Host checklist

- Register the namespaces once each on your one i18n instance — the shell
  quartet `ui-kit`, `layout-kit`, `auth-ui` and `product-shell` (the last
  carries the machine's own session-ended announcement; absent it, the
  shell still transfers focus and renders no raw key text), plus
  tenancy-ui's own whenever the `userMenu` composes the tenant switcher
  (see above) — double registration throws when assembling by hand. A host
  composing through `bootstrapSpeedApp` skips the quartet: the assembly
  registers them, and the definition's `namespaces` list carries the app's
  own extras plus any framework namespace whose shipped bundle the app
  replaces wholesale (see "Replacing platform copy").
- Attach your session once with `attachSession` before render. Before any
  attach, and after logout, the hooks ProductShell reads fail closed to the
  anonymous snapshot, so the shell can only show the sign-in branch.
- Supply the `signIn` slot. With no slot, the anonymous-before-the-app
  branch renders nothing (a blank page); the shell deliberately does not
  ship a default sign-in surface — pairing it with the `@speed/auth-ui`
  family is the host's call, because the channel mix (password, SMS,
  social, registration) is a product decision. The default ended screen's
  action returns the viewer to the `signIn` view, so a host without a
  `signIn` slot whose session ends mid-use stays on the ended screen when
  the action is activated — the machine never resets into a branch that
  would render nothing. Such a host's way back into the app is its own:
  supply `signIn`, or supply a `sessionEnded` node that owns its own way
  out.
- Any `AppShell` chrome prop (`shellLayout`, `navItems`, `header`, `headerActions`,
  `userMenu`, `banner`, `navLabel`, `navHeader`, `navFooter`, the drawer
  controls, `sx`) is passed straight through; see `@speed/layout-kit`'s
  `AppShell` for the full surface. `shellLayout` selects the frame's form
  (`'topbar'`, the default, or `'sidebar'`) and changes no other prop's
  meaning. `navItems` must arrive host-computed,
  `selected` included — nothing here path-matches.
- The `sessionEnded` slot is optional: with no slot, the default
  `@speed/auth-ui` `SessionEndedScreen` renders, whose action returns the
  viewer to the sign-in view. A custom node renders as-is and owns its own
  way back (signing in again flips the snapshot and the frame returns). A
  render function receives `{ returnToSignIn }` — the same reset the
  default screen's action runs, a no-op when no `signIn` view exists — so
  a custom ended view can offer that way back without re-deriving the
  machine's rule.
- Don't fight the focus contract: every branch flip hands focus to the
  new page's first level-one heading, falling back to its main landmark,
  then to the branch's first level-one heading when it has no main, and
  then to the branch's own focusable, non-tab-stop wrapper, and the
  session-ended flip announces itself through the sr-only `role="status"`
  region. A host that manages focus itself can still pass content in —
  and a child that focuses a control in the same commit wins: the flip
  leaves focus alone when the new branch already placed it inside itself.

## Text and i18n

The shell's own strings are exactly one sentence: the bilingual
`announcements.sessionEnded` polite announcement of the session-ended flip,
in the `product-shell` namespace. The frame's built-in strings come from
the layout-kit namespace; the default session-ended screen's from the
auth-ui namespace; both are bilingual and host-registered. There is no
error whitelist and no other copy: what you pass as host content
(`navItems` labels, `header`, `children`) is your i18n responsibility, as in
any package.

## Dependencies

| Package | Role |
| --- | --- |
| `@speed/layout-kit` | The authenticated frame: `AppShell` chrome and landmarks |
| `@speed/auth-ui` | The default session-ended screen (`SessionEndedScreen`) |
| `@speed/auth-core` | The hooks that read the attached session's snapshot; the session the `./bootstrap` entry creates and attaches |
| `@speed/i18n` | The translation hook that reads the shell's own namespace |
| `@speed/api-client` | The `./bootstrap` entry's credential store and HTTP client |
| `@speed/api-sdk` | The `./bootstrap` entry binds the runtime seam (`./runtime`) every generated call travels through |
| `@speed/ui-kit` | The branch flip's landing rule (`focusPageLanding`), the session-ended announcement region (`AnnouncementRegion`) and the clip recipe (`visuallyHiddenSx`); the `./bootstrap` entry's theme provider (`AppThemeProvider`) |

`@speed/tenancy-ui` is deliberately absent: the switcher composition in the
quick start is host work in the `userMenu` slot, so tenancy-ui is a dev-only
companion of the suites (a `devDependency`, aliased to its sources by the
test config), never something this package imports, bundles or depends on.

Peers: `react`, `react-dom`, `@mui/material`, `@emotion/*` plus
`react-hook-form` — the ambient MUI/React tree, never duplicated, and the
form library the paired auth-ui sign-in family renders with (re-declared
here, as every package whose surface pulls it in re-declares it, so a host
sees the requirement at every level of the chain) — plus
`@tanstack/react-query`, the library the assembly's query client comes
from, a peer for the same reason `@speed/api-sdk` declares it: the host
supplies the instance. The `./bootstrap` entry's own imports —
`api-client`, `api-sdk` and `ui-kit` — are already regular dependencies
of the main entry (auth-core pulls the first two; `ui-kit` is one of the
main entry's five), so no consumer installs anything new for them; the
main entry itself adds nothing beyond its five. Routing and client-state
libraries stay out — your `children` bring their own.

## What this shell does not do

- **No permission gating of its own.** The shell never consumes layout-kit's
  `RouteGuard`, never calls `usePermission`, never attaches permission lists
  (`setPermissionSet`) — route-level authorization is host composition in
  your `children`, fed a status you derive from the lists you attach (from
  /me) and re-attach on tenant switch. Until those lists are attached the
  hooks fail closed, so gate nothing client-side and rely on the server
  regardless; the composition itself is packaged evidence of the
  gated-journey suite (see Development), whose fixture host plays the whole
  host duty over this shell's frame.
- **No tenant switcher of its own.** The switcher never appears in this
  package's code; hosts compose tenancy-ui's `TenantSwitcher` into the
  `userMenu` slot (see the multi-tenant section above) and move their own
  tenant-scoped state in `onSwitched`. The quick start's journey and the
  gated-journey suite are the packaged evidence of that composition.
- **No route matching of its own.** Navigation selection is host-computed
  in `navItems`; product-shell never inspects the URL. Routing is
  `@speed/route-kit`'s layer — a separate package the shell neither
  imports nor is imported by — which a host composes *around* the shell:
  `RouteProvider` installs the page table, `useNavItems()` feeds it into
  the `navItems` slot (its `NavItem` is structurally the frame's
  `AppShellNavItem`, so no shared type is needed) and `RouteView` renders
  the matched page as the `children`. The routed-journey suite is that
  composition's packaged evidence (see Development).
- **No network of its own, and no session operations in the machine.**
  Every request the composed views make is a session operation through
  your bound api-client; the `./bootstrap` entry creates and attaches
  the session and builds that client exactly as your main module did,
  but issues no request and drives no login/logout/switch itself.

## Development

From `web/` (the workspace root): `pnpm --filter @speed/product-shell lint`,
`pnpm --filter @speed/product-shell typecheck`, `pnpm --filter
@speed/product-shell test`, `pnpm --filter @speed/product-shell build`, or
the workspace-wide `pnpm -r <cmd>` mirrors. The suite runs in jsdom with
the real-client rig (`test-utils/`), which mirrors the one `@speed/auth-ui`
uses and stays in lockstep with it by hand.

The view machine's unit suite lives in `src/components/ProductShell.test.tsx`;
the compiled quick start above lives in `src/usage-example.test.tsx`, which
renders the five-namespace composition — the shell quartet (`ui-kit`,
`layout-kit`, `auth-ui` and `product-shell`'s own) plus `tenancy-ui`'s,
whose switcher sits in the userMenu — and drives the signed-in journey
through a tenant switch and out again. The app-entry assembly's suite is
`src/bootstrap.test.tsx` — jsdom mounts of `bootstrapSpeedApp` and the
`watchSessionEnd` transition matrix, both over the real-client rig's
scripted responder. The
permission-gating composition over the same frame is `src/gated-journey.test.tsx`:
its fixture host — a view-id mini-router in `children` whose gates are
layout-kit `RouteGuard`s fed from auth-core's `usePermission` over lists the
host attaches and re-attaches on switch (the README's documented host duty,
played for real) — journeys a switch that drops and reloads the tenant
lists, a denial spell whose refresh keeps the guard settled so `onDenied`
fires exactly once, a refused switch answered by tenancy-ui's error text,
and a server-side session death converging to the session-ended screen.
The routing composition over the same frame is `src/routed-journey.test.tsx`:
its fixture host declares its pages in one `RouteTable`, composes
`@speed/route-kit` over the shell (`RouteProvider` installing the table,
`useNavItems()` feeding `navItems`, `RouteView` rendering the matched page
as the `children`), and pins that the frame renders the registry's nav and
the deep-linked view while the shell leaves the URL to the router.
