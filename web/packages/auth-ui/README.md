# @speed/auth-ui

The sign-in component family of a frontend built on speed: the
deployment's login methods, read from the discovery document and grouped
by kind -- the password and SMS-code forms behind a tab strip, the social
sign-in section and the callback handler that resumes its flow, the
enterprise email-first entry, the passkey ceremony -- plus the sign-out
action and the session-ended placeholder, assembled in `SignInScreen`,
plus the anonymous reset surface `PasswordResetScreen`.
Every piece is a controlled component over an `@speed/auth-core` session
passed in as a prop, at the same tier as `ui-kit` and `layout-kit`:
components never consume the auth-core hooks, never read session state,
never attach or persist a session, never navigate, and never touch the
network directly -- a successful sign-in fires the host's `onSignedIn`
callback once, and everything that happens next is the host's. The
outcome callbacks -- `onSignedIn` and `onAuthorizeUrl` -- run only
after the operation's verdict settled, and a throwing callback is
contained: it is not a failure of the operation it follows -- no error
banner, no re-classified outcome, no unhandled rejection -- because the
commit already happened. Three callbacks report a control event
instead: `onSignIn` fires when the viewer asks to sign in again (the
host navigates; no operation precedes it), the mode switch's
`onModeChange` only reports the selection, and `SignOutMenuItem`'s
`onActivate` runs just before the logout (a throw does not stop it). Every built-in string renders from
the bilingual `auth-ui` namespace registered through `@speed/i18n`, and
the form fields render through `ui-kit`'s `FormField`/`FormLayout`, the
same discipline the other packages established.

Registration has two channels. An account can be opened inside a login
flow's account-resolution step (under the deployment's signup setting), by
an invitation, or by an administrator -- and where the deployment enables
password registration, `PasswordRegisterForm` opens one with a single
`session.register` request and then signs in with the same credentials
through the ordinary password flow. The account always opens
server-side; the form never establishes a session itself, reads no
storage and navigates nowhere.

## What ships

| Module | Exports |
|---|---|
| `SignInScreen.tsx` | `SignInScreen`, `SignInScreenProps`, `SignInContext`, `SignInChannel`, `SignInMode`, `SignInGroup`, `SignInScreenSlots`, `SignInBeforeStart`, `SignInStartContext`, `SocialSignInOptions` |
| `PasswordSignInForm.tsx` | `PasswordSignInForm`, `PasswordSignInFormProps` |
| `PasswordRegisterForm.tsx` | `PasswordRegisterForm`, `PasswordRegisterFormProps` |
| `SMSSignInForm.tsx` | `SMSSignInForm`, `SMSSignInFormProps` |
| `SocialSignInSection.tsx` | `SocialSignInSection`, `SocialSignInSectionProps`, `SocialProvider`, `SocialProviderConfig` |
| `SocialCallbackHandler.tsx` | `SocialCallbackHandler`, `SocialCallbackHandlerProps` |
| `SignOutButton.tsx` | `SignOutButton`, `SignOutButtonProps` |
| `SignOutMenuItem.tsx` | `SignOutMenuItem`, `SignOutMenuItemProps` |
| `SessionEndedScreen.tsx` | `SessionEndedScreen`, `SessionEndedScreenProps` |
| `AcceptInvitationScreen.tsx` | `AcceptInvitationScreen`, `AcceptInvitationScreenProps`, `InvitationOperations`, `InvitationSummary`, `InvitationEligibility`, `InvitationAccount` |
| `PasswordResetScreen.tsx` | `PasswordResetScreen`, `PasswordResetScreenProps`, `PasswordResetOperations`, `PasswordResetRequest`, `PasswordResetSent`, `PasswordResetVerified`, `PasswordResetChannel` (re-exported from `@speed/auth-core`) |
| `AuthorizeConsentScreen.tsx` | `AuthorizeConsentScreen`, `AuthorizeConsentScreenProps`, `AuthorizeOperations`, `AuthorizeRequestSummary`, `AuthorizeDecision` |
| `ImpersonationBanner.tsx` | `ImpersonationBanner`, `ImpersonationBannerProps`, `ImpersonationBannerState` |
| `ImpersonationEndedNotice.tsx` | `ImpersonationEndedNotice`, `ImpersonationEndedNoticeProps`, `ImpersonationEnding` |
| `ImpersonationNotice.tsx` | `ImpersonationNoticeProvider`, `ImpersonationNoticeProviderProps`, `ImpersonationIndicator`, `ImpersonationIndicatorProps`, `ImpersonationEndMenuItem`, `ImpersonationEndMenuItemProps`, `ImpersonationNoticeBanner`, `ImpersonationNoticeBannerProps`, `ImpersonationNoticeIndicator`, `useImpersonationNotice`, `ImpersonationNotice` |
| `resources.ts` | `AUTH_UI_NAMESPACE`, `authUiResources` |

Everything else (`src/internal/`) is shared plumbing -- the flow-stepping
driver, the step renderer, the code-to-text error resolver, the
whole-attempt failure banner, the translation hook -- and is deliberately
not exported.

## Quick start

A host composes the family over the session-and-client wiring
`@speed/auth-core`'s README documents. The bootstrap has four parts: the
bilingual i18n instance with both namespaces a rendered form can read, the
client and session over one memory access-token store, the session
attached to the hooks, and the host gate that switches between the sign-in
surface, the app and the session-ended placeholder on the `useAuthState`
snapshot.

```tsx
import { useEffect, useState } from 'react'
import {
  createClient,
  createMemoryAccessTokenStore,
} from '@speed/api-client'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { authnProfileGet } from '@speed/api-sdk'
import {
  createAuthSession,
  attachSession,
  useAuthState,
} from '@speed/auth-core'
import { createI18n, I18nextProvider, registerNamespace } from '@speed/i18n'
import {
  AppThemeProvider,
  UI_KIT_NAMESPACE,
  uiKitResources,
} from '@speed/ui-kit'
import {
  AUTH_UI_NAMESPACE,
  authUiResources,
  SessionEndedScreen,
  SignInScreen,
} from '@speed/auth-ui'

// 1. The session and the client share one memory access-token store.
//    refreshAccessToken is the session's silent refresh: an expired-token
//    401 on any request runs it once and retries with the fresh token.
const store = createMemoryAccessTokenStore()
const session = createAuthSession(store)
bindRequestFn(
  createClient({
    baseUrl: 'https://api.example.com',
    fetch: fetchImpl, // the host's fetch implementation
    accessTokenStore: store,
    refreshAccessToken: () => session.refresh(),
  }),
)

// 2. The hooks read the attached session (last bind wins).
attachSession(session)

// 3. The bilingual instance, both namespaces registered exactly once:
//    the auth-ui namespace for this package's strings, and the ui-kit
//    namespace because FormField's validation text lives there.
const i18n = createI18n({
  supportedLanguages: ['zh-CN', 'en-US'],
  defaultLanguage: 'zh-CN',
  storage: null,
  urlParameterName: null,
  navigatorLanguages: [],
})
registerNamespace(i18n, AUTH_UI_NAMESPACE, authUiResources)
registerNamespace(i18n, UI_KIT_NAMESPACE, uiKitResources)

// 4. The host's router in miniature: while the snapshot is authenticated
//    the app renders; an anonymous snapshot at a view that held an
//    authenticated one is the session-ended state; before the first
//    authentication it is the sign-in surface. The gate observes -- no
//    component in this family signals into the host's router.
function AppGate() {
  const snapshot = useAuthState()
  const [reachedApp, setReachedApp] = useState(false)
  useEffect(() => {
    if (snapshot.state === 'authenticated') {
      setReachedApp(true)
    }
  }, [snapshot.state])

  if (snapshot.state === 'authenticated') {
    return <ProtectedArea />
  }
  if (reachedApp) {
    return <SessionEndedScreen onSignIn={() => setReachedApp(false)} />
  }
  return <SignInScreen session={session} />
}

// The host's app view: protected content that reads the caller's own
// profile through the generated /me operation, routed through the bound
// client.
function ProtectedArea() {
  const [reachable, setReachable] = useState<boolean | null>(null)
  return (
    <div>
      <p>Signed in</p>
      <button
        type="button"
        onClick={() => void authnProfileGet().then(() => setReachable(true))}
      >
        Check session
      </button>
      {reachable === true ? <p>Session ok</p> : null}
    </div>
  )
}

export function App() {
  return (
    <I18nextProvider i18n={i18n}>
      <AppThemeProvider i18n={i18n}>
        <AppGate />
      </AppThemeProvider>
    </I18nextProvider>
  )
}
```

`registerNamespace` validates before it mutates (identical leaf key
sets across both languages) and must run exactly once per instance, same
as every other speed namespace. This exact composition is compiled and
executed by the package suite (`src/usage-example.test.tsx`) over a real
`@speed/api-client`: its fetch stand-in answers with genuine `Response`
objects, and the journey drives a password sign-in (a login flow started
and taken to its ready step's result, the store then holding the issued
access token), a protected request the gateway refuses with a 401 that
names no module code, which the client silently refreshes, and a later
refusal that converges the snapshot to anonymous -- the gate's anonymous
snapshot at the app view is the session-ended screen. Signing in again
returns to the form, and a `switchLanguage` leg re-renders the same
surface in the other supported language. The documented usage cannot
drift from the API.

## How a sign-in is driven

A login is a server-side flow, not one request. Every channel form begins
one with `session.startFlow` and advances it with `session.answerFlow`
until it settles; only auth-core commits the session (a token-issuing
completion), so no component here holds login state.

A step that does not complete immediately -- a forced password change, a
required second factor, a factor to register, a passkey ceremony -- is
rendered by the shared step renderer (`src/internal/flow-step.tsx`): a
`challenge` step renders one input per field the server asks for, a
`factor` step renders one button per offered second factor, an `enroll`
step one button per registerable kind, and a `webauthn` step renders
whichever factor its options name. The sign-in card wraps each step with a
step frame (`src/internal/sign-in-step-frame.tsx`) that gives it a level-two
heading and a sentence above the content -- "set up two-step verification"
for the enrollment choice, whose sentence says this site requires it when
the step carries `required_by_platform` and otherwise names the
organizations the step carries, one titled step for each enrollment, a
confirmation line and "confirm your password" for the re-proof step, and
"two-step verification" for the factor choice and code steps. Where the step
itself asked for a value and the server refused it (the re-proof password,
an enrollment or second-factor code), the sentence lands on that field with
`aria-invalid` and `aria-describedby`, takes focus, and clears when the value
changes; other failures stay in the banner. A sole offered factor is chosen
for the viewer once per step and leads straight to its code field or
ceremony without an option list or the "choose a method" sentence; if that
automatic answer is refused or its held proof is cancelled, the step falls
back to a one-item factor list with the cancel action so the viewer can
answer it again. A list with more than one factor offers "Use another
method" beside the code or ceremony step to return to the list and answer
the same step number with the other factor; choosing the factor already in
progress returns to its code field or ceremony without another request.
After the list closes, focus lands on the code field (or the passkey
ceremony's first control) of the factor shown: the current factor when it is
chosen again, and the newly chosen factor once its challenge step arrives.
After a flow that went through the re-proof step the lost-method hint is
omitted. While an answer is in flight, cancel sign-in stays focusable but
refuses activation, so the answer can still settle. A passkey assertion
shows the passkey prompt on its first step too, with no heading there. TOTP's `otpauth_uri` is parsed by
`@speed/auth-core/otpauth` and rendered through ui-kit's
`TotpEnrollmentPanel` as a scannable QR symbol with a manual-entry
disclosure for the base32 secret and its parameters, beside a six-digit
code field; the URI itself is never shown as text. A passkey's
public-key options are driven by the browser's WebAuthn ceremony
(`@speed/auth-core/webauthn`) and the credential it returns is reported
upward (an assertion step starts its ceremony as it arrives -- the
passkey entry was the click -- and starts it again when the flow re-sends
the same challenge in its next step, while a registration step waits for
a click). A ceremony that fails reports its own reason as the channel's
failure banner: a device that already holds the excluded credential names
that remedy, and the generic sentence names the ceremony, so a failed
registration does not read as a failed sign-in. A
`ready` step (whose `next.kind` is `complete`) is
taken automatically with `step: 'complete'`. A `redirect` step reaching the
renderer (a callback route opened before the provider answered) renders an
unavailable notice; the host owns navigation. The answer
step name is a function of the record's live state (`answer` in `first`,
`factor` in `second`, `enroll` in `enroll`, `complete` in `ready`), never
of the rendered kind, so a factor's own challenge is still answered with
`factor` -- the driver carries the chosen factor id (and an enroll's
`kind`) into that answer.

A submit whose own completion lost a concurrent race is not a failure:
auth-core rejects it with `OperationSupersededError` and the session is
authenticated under the *winner's* identity, so the driver stays silent --
no error banner, no `onSignedIn`, no retry of a one-shot side effect for
an identity the session is not running under. The host observes the
winner's session through its own auth-core hooks.

A step the server answers `authn.flow_invalid` (the flow expired, was
consumed by a concurrent submit, or is bound to another browser) cannot be
answered any more: the form returns to its channel's first step to start a
fresh flow. When the refusal answers a parked step, the banner explains that
the sign-in expired rather than naming the code: the password channel keeps its identifier
and password filled in and asks the viewer to select "Sign in" to continue;
the other channels ask the viewer to start again. A start or read-back
refusal keeps the code's own text.

## SignInScreen

The assembled sign-in surface. On mount it reads the deployment's login
methods from the discovery document (`session.listMethods`; pass a
`discovery` document to inject a pre-fetched one and skip the read) and
groups the descriptors by `kind`:

- `form` methods gather behind a tab strip (a single one renders without a
  strip -- a tablist with nothing to switch between is not a choice);
  password and SMS code keep their own forms, and any other form method is
  driven by its descriptor's `fields`. Switching tabs unmounts the previous
  form, so its half-typed state, parked step and whole-attempt error are
  gone with it -- a deliberate reset, including between two
  descriptor-driven forms: channel errors must not leak across surfaces.
- `redirect` methods render as buttons in the social block.
- `enterprise` methods render an email-first entry that discovers the
  viewer's identity providers (`session.discoverSso`).
- `webauthn` methods render a passkey button and its ceremony step.

An unknown `kind` is ignored; a method name the family does not know still
renders through its descriptor. A successful sign-in on a channel the screen
drives itself -- a form or the passkey ceremony -- fires `onSignedIn` once
with the mode and that channel's method name (`SignInContext`). Redirect and
enterprise methods complete through the callback route instead: the screen
hands their authorization URLs to the host and fires no `onSignedIn`. The
page above (branding, the heading) is host content; the screen adds no
heading of its own in sign-in mode, and in register mode it renders the
mode's own title ("Create an account"). `mode` is a presentational switch
over the sign-in surface: a "register" entry appears where the deployment
lets an account open (`signup.enabled` with either `signup.password.enabled`
or a rendered method that carries `opens_account`). Register mode narrows
every channel on the screen -- the form strip, the social buttons, the
enterprise entry and the passkey entry -- to the methods that carry
`opens_account`; where `signup.password.enabled` is true it also inserts a
synthetic password-registration channel ahead of them and selects it by
default, which renders `PasswordRegisterForm` and reports `channel:
'password'` (the password descriptor still carries no `opens_account`).
Without that channel the form strip selects the first narrowed method; the
screen states its title, offers the way back
as "Already have an account? Sign in", and its hint names the listed
methods without conditioning on whether each one can create an account.
No two buttons on the surface share an accessible name in either mode. In
sign-in mode, where that entry is offered and an SMS channel that opens an
account is on screen, one sentence below the channels says an
unregistered phone number creates an account -- the same sentence for
every number, so it cannot reveal whether a number is registered; the
sentence names a phone number, so a deployment where only social methods
open accounts shows none. The register entry itself counts only the
methods the screen renders: a method with an unknown `kind`, or a form
channel narrowed away by the deprecated `channels` prop, cannot make it
appear.

While the read is in flight a `role="status"` notice shows; a failed read
renders its error code in a banner with a retry button. The tab strip is
wired to the mounted channel panel the ARIA tabs way: each `Tab` carries an
id and `aria-controls` naming its own panel, and the mounted channel
renders as the `role="tabpanel"` with that id and the tab as its
`aria-labelledby` -- only the active panel exists in the DOM, since
switching unmounts the previous form.

Past its first step, a channel's flow takes over the surface: the screen
renders only that channel, without the tab strip or `tabpanel`, the other
channel classes (redirect, enterprise, passkey), the register / sign-in
switch and its headings, or the host's `initialError`; the host's `slots`
still render. A channel reports "my flow is in progress" through a package-
internal React context, not through an exported prop, so a channel form
mounted on its own renders its steps unchanged. Every parked step offers a
secondary "Cancel sign-in" control beside its submit action (on its own row
when the step has none); it calls `session.abandonFlow`, drops the parked
step and returns to that channel's first step -- the password channel keeps
its identifier and clears its password, the SMS channel returns to its phone
step. A failed abandon request still returns to the first step, because the
server's record expires.

The surface is assembleable without changing its defaults:

- `order` lists the channel classes (`'form' | 'redirect' | 'enterprise' |
  'webauthn'`) in the host's order; a class left out keeps its default
  position after the listed ones, so a partial order reorders rather than
  silently dropping a channel set. The first class actually rendered heads
  the surface, so the redirect and passkey dividers use the "or"-less
  wording (`social.titleFirst`, `passkey.titleFirst`) instead of referring
  to nothing above them.
- `slots.aboveChannels` and `slots.belowForms` are the two open places a
  host commonly fills (a notice, a "forgot password" link); they render
  above the channel classes and below the form class respectively.
- `providerIcon` supplies each redirect method's mark, rendered before its
  label; `social.providers[].icon` (the deprecated override) wins per
  channel.
- `headingLevel` is the heading element the register-mode title renders
  as; it defaults to `'h2'`, the level under the host's page heading.
- `beforeStart` decides whether a channel's first flow may begin. It
  receives `{ method, mode }`, may return a boolean or a promise of one,
  and a `false` answer starts nothing and renders no error (nothing left
  the page, so there is no server answer to show). A throwing gate is a
  contained refusal too. Only the start is gated: a parked step's answers
  are the flow's own later steps.
- `onModeChange` turns `mode` into a controlled prop: the switch reports
  `'register'` / `'sign-in'` and the host re-renders with the new mode,
  instead of the screen keeping its own copy.

| Prop | Type | Notes |
|---|---|---|
| `session` | `AuthSession` (required) | the session every channel on the screen drives |
| `discovery` | `AuthnMethodList` | a pre-fetched discovery document to render instead of reading one; when given the screen fires no read |
| `mode` | `'sign-in' \| 'register'` | the presentational mode; defaults to `'sign-in'`; controlled when `onModeChange` is given |
| `onModeChange` | `(mode: SignInMode) => void` | reports the register / sign-in switch; giving it makes `mode` the only source |
| `beforeStart` | `(context: SignInStartContext) => boolean \| Promise<boolean>` | gates each channel's first flow; `{ method, mode }`; a false answer starts nothing and shows no error |
| `slots` | `SignInScreenSlots` | `{ aboveChannels?, belowForms? }` host content |
| `order` | `readonly SignInGroup[]` | the channel classes' order; unlisted classes keep their default position after the listed ones |
| `headingLevel` | `'h1'…'h6'` | the register title's heading element; defaults to `'h2'` |
| `providerIcon` | `(provider: SocialProvider) => ReactNode` | each redirect method's mark |
| `social` | `SocialSignInOptions` | the redirect / enterprise block host config; omitted to run without one |
| `onSignedIn` | `(context: SignInContext) => void` | fired once after a sign-in commits on a channel the screen drives (a form or the passkey ceremony), with the mode and the channel's method name; redirect and enterprise methods complete through the callback route and fire none |
| `onForgotPassword` | `() => void` | reports the password channel's forgot-password click; rendered only where the discovery document publishes `password_reset.enabled` and only in sign-in mode, beneath the password form; the host navigates |
| `defaultUsername` | `string` | initial value of the password channel's username box, given by the host when the person comes back from a re-login exit; read at mount only, so a later change does not overwrite typed input; a username prefilled after a refused post-registration sign-in takes precedence; other channels ignore it |
| `channels` | `readonly ('password' \| 'sms')[]` | **deprecated**: still narrows the form strip for one major |
| `defaultChannel` | `'password' \| 'sms'` | **deprecated**: the channel selected in sign-in mode on first render (register mode starts on the first account-opening channel) |
| `initialError` | `string` | an error code the host brought in from outside the screen, rendered as the inline whole-attempt error above the channels; the screen neither reads the URL nor decides where the code came from. A mode or channel switch, and any attempt, drop it from the surface |
| `initialErrorEmail` | `string` | the masked address a `link-required` refusal named, rendered as one plain line under that inline error; read only when `initialError` is `authn.link_required`, and absent for every other code. The server masks it; the screen places it unchanged |
| `onInitialErrorDismiss` | `() => void` | reports that the screen dropped `initialError`; the host discards the landing it supplied, so a re-render does not hand the same message back |

`SocialSignInOptions` carries the host callback route (sent as a redirect or
enterprise flow's `return_to`) and the same `onAuthorizeUrl` seam
`SocialSignInSection` takes. Its deprecated `providers` still overrides the
redirect method set:

```ts
export interface SocialSignInOptions {
  readonly providers?: readonly SocialProviderConfig[] // deprecated: the set comes from discovery
  readonly returnTo?: string
  readonly onAuthorizeUrl?: (provider: string, authorizeUrl: string) => void
}
```

## The channel forms

Each form is a controlled react-hook-form flow over one method of the
login surface, rendered through `ui-kit`'s `FormLayout`/`FormField` (the
skeleton owns the `<form>`, validation-error rendering and the actions
row; the component owns the submission, the busy state and the
whole-attempt failure banner). Fields carry channel-appropriate
`autoComplete` values. A failed submit renders one `role="alert"` banner
resolving the answer's error code to current-language text (see Text and
i18n below), except the password channel's collapsed credential refusal,
which is the password field's own message (see PasswordSignInForm); a
successful submit fires `onSignedIn` once and the host navigates. None of
them reads the session snapshot or renders a title.

### PasswordSignInForm

One identifier field -- email or username, the two identifiers the account
contract accepts as a password login name; a phone number is not one, and
the SMS channel is where it belongs -- and a password field, sent as a
`method: 'password'` flow's first step. A forced password change or a
second factor the flow then parks on is rendered by the shared step
renderer in place of these fields.

A refused credential submit (`authn.login_failed`) is rendered as the
password field's own message (`passwordSignIn.loginFailed`): the server
collapses an unknown identifier and a wrong password into that one code, so
the text names the password without saying which half did not match, and
this surface never mentions a code field it does not have. The message is
the field's helper text -- `aria-invalid` on the input, `aria-describedby`
pointing at the message -- and focus moves to the password field when the
refusal lands. Every other code renders through the whole-attempt banner.

| Prop | Type | Notes |
|---|---|---|
| `session` | `AuthSession` (required) | the session the password login drives |
| `onSignedIn` | `() => void` | fired once after a password login commits |
| `beforeStart` | `(context) => boolean \| Promise<boolean>` | gates the flow's start; a false answer starts nothing and shows no error |
| `defaultUsername` | `string` | the identifier the form starts with, e.g. the username a registration used before its auto-login was refused |

### PasswordRegisterForm

Username, email, password and confirmation fields. A submit calls
`session.register` once, then starts the ordinary `method: 'password'`
flow with the same credentials; only a settled auto-login fires
`onSignedIn({mode: 'register', channel: 'password'})`. A settled
auto-login -- the first one or the retry -- puts the signed-in line in
place of the registration fields and the account-created / sign-in
notices, so a host that does not navigate never leaves a "please sign
in" prompt over an authenticated session. The confirmation is compared
in the form and never travels. The email address is checked against the
server's rule (`parseEmailAddress` from `@speed/ui-kit`: trimmed, printable
ASCII, exactly one `@` with a part on each side, at most 254 bytes) before
anything is sent; a malformed address renders `register.invalidEmail` in
that field. A taken username
(`authn.username_taken`) is the username field's message and focus, and a
taken email address (`authn.email_taken`) is the email field's;
closed signup, a throttle and an unavailable dependency render their
`register.*` text in one banner, and every other code -- a 400 with a
malformed body included -- resolves through the shared banner's
`errors.*` text instead of being recast as a password-policy refusal.
A 429 carrying `Retry-After` makes the submit unavailable for the stated
wait: it stays focusable, carries `aria-disabled`, and its description is
the countdown the banner shows; the wait ending restores it on its own. A
429 without the header keeps the submit available at once. A refused
auto-login is not a registration failure: the account exists, so the form
shows the account-created notice, keeps the username and retries only the
login -- or reports the username through `onSignInRequired` for a host
that shows its own sign-in surface. The heading above the form is host
content.

| Prop | Type | Notes |
|---|---|---|
| `session` | `AuthSession` (required) | the session that opens the account and signs in |
| `onSignedIn` | `(context: SignInContext) => void` | fired once after the auto-login commits, with `{mode: 'register', channel: 'password'}` |
| `onSignInRequired` | `(username: string) => void` | fired when the account opened but the auto-login was refused; the host moves the viewer to its own sign-in surface |
| `beforeStart` | `(context) => boolean \| Promise<boolean>` | gates the registration's start (`{method: 'password', mode: 'register'}`); a false answer opens nothing and shows no error. The auto-login that follows is not gated again |

### SMSSignInForm

A two-step flow over `method: 'sms'`: the phone step begins it (the
method sends the code and answers with a challenge asking for it), then
the code step answers that challenge. The `challenge` step is what tells
the form a code was issued, so the two steps are this form's own UI and
the sent notice announces the receiving number (`role="status"`); resend
begins the flow again against the same number; changing the phone returns
to the first step. A fresh code starts the code field empty: a successful
send (the first, a resend, or a request for a changed phone) resets any
code typed against the one it invalidates, so a stale code can never ride
along to a new code session. A wrong or expired code is refused as
`authn.login_failed` (a spent login code reads exactly like a wrong one,
deliberately). On this form's code step that refusal renders the step's
own copy (`smsSignIn.loginFailed`: the code is wrong or expired, enter it
again or request a new one) rather than the family's generic sentence
naming a password this surface has no field for; a further step the flow
parks after the code keeps the generic banner.

The phone step uses the shared two-part control
(`PhoneNumberField` from `@speed/ui-kit`): a country/region selector and
a local number, assembled into the E.164 string the flow takes. The
selector starts on the host's preferred country when the tree provides
one (`ui-kit`'s phone-country default context), else the country the
browser locale names (zh-CN -> +86, en-US -> +1), and searches by country
name, ISO code or calling code; a
pasted international number switches it and fills the local part itself.
The number is validated per country before a request: a number too short
for its country is refused locally with the calling code named, and never
reaches the server. That refusal focuses the number field and mirrors the
control's own message into the form's persistent status region, so a
viewer who submitted from the button lands on the field and hears why. The
server's refusal copy still renders for the failures only it can judge (an
unsupported region, a send-policy refusal).

A code answer whose login lost a concurrent race answers
`OperationSupersededError`; the code it verified is single-use
server-side, so the losing submit spent it. The form renders the used-code
notice (`smsSignIn.codeUsed`), clears the code field, and refuses a
re-submission of that exact code locally -- the server would only answer
the spent code with the same collapsed refusal, and the form knows better.
Only a fresh code (a resend, or a request for a changed phone) can sign in.

When the deployment requires a human-verification proof, the form renders
the `@speed/ui-kit` block above the step's send control and presents the
proof on every send (the first code, a resend, and an SMS second-factor
answer). The proof is single-use, so the block obtains a fresh one after
each attempt. `SMSSignInForm` reads the gate from the methods document
unless the host passes one it already read.

| Prop | Type | Notes |
|---|---|---|
| `session` | `AuthSession` (required) | the session the SMS sign-in drives |
| `onSignedIn` | `() => void` | fired once after an SMS-code login commits |
| `beforeStart` | `(context) => boolean \| Promise<boolean>` | gates each flow start (the first send, a resend); a false answer starts nothing and shows no error |
| `humanGate` | `AuthnHumanGate` | the deployment's gate the host already read; omitted, the form reads the methods document |

## Social sign-in

### SocialSignInSection

One outlined button per configured provider, each answering the method's
brand label where the discovery document gives one (a provider's own name,
not translated), otherwise the bundle's name for it
(`social.provider.<provider>`). A brand whose deployment reaches it through
several sign-in modes carries the same label on each descriptor; the
bundle's name-keyed wording then wins over the label, so those buttons stay
distinguishable and each one's text is its accessible name. The provider
set is the deployment's;
`SignInScreen` derives it from the discovery document's redirect methods,
and a host may still drive this section directly with any method names.
Clicking a provider begins
that method's login flow (`session.startFlow`, the provider as the flow's
`method`); the flow's first step for a social method is a `redirect` step
carrying the provider's authorization URL, reported upward through
`onAuthorizeUrl` and the host decides what it is for (a redirect in the
host's router, a popup, a new tab). Each flight is tracked per provider:
while one request is in flight its own button stays focusable, reports
`aria-disabled` and `aria-busy`, and refuses a second activation, while
the other providers' buttons stay live; an earlier attempt's return can
never clear a later provider's busy state mid-flight. A refused start (an
unknown or disabled method, an account-unavailable answer) renders
through the one banner -- but the banner belongs to the newest attempt
only (attempts are numbered at start; a failure writes its code only while
it is still the newest attempt, and each new attempt clears the banner),
so an earlier attempt's failure can never paint over a newer attempt's
success or linger past it.

The provider's own redirect address is the server's: the method builds
`redirect_uri` from the deployment's public URL, so the client sends no
redirect_uri. What the config's `redirectUri` names is the host's own
callback route, and it is sent as the flow's `return_to` so the provider's
round trip lands the browser back on it; an empty `redirectUri` sends no
`return_to` and lets the server use its configured default.

Each provider's mark is the host's: a config may carry its own `icon`, and
the section's `providerIcon` lookup covers providers the host does not
enumerate (the discovery-derived set). The optional `beforeStart` gate
decides whether a channel's flow may begin; a false answer starts nothing
and renders no error.

```ts
export type SocialProvider = string // a method name; the set is the deployment's

export interface SocialProviderConfig {
  readonly provider: SocialProvider
  readonly label?: string   // the method's brand name, from the discovery document
  readonly redirectUri: string
  readonly icon?: ReactNode // the provider's own mark; beats the section lookup
}
```

| Prop | Type | Notes |
|---|---|---|
| `session` | `AuthSession` (required) | the session that begins each channel's flow |
| `providers` | `readonly SocialProviderConfig[]` (required) | the channels to render, in the order the host wants |
| `onAuthorizeUrl` | `(provider, authorizeUrl) => void` | receives the channel's authorization URL once the flow hands it over; the host navigates |
| `providerIcon` | `(provider: SocialProvider) => ReactNode` | the mark for a provider the config does not carry one for |
| `beforeStart` | `(context) => boolean \| Promise<boolean>` | gates each channel's flow start; a false answer starts nothing and shows no error |

### SocialCallbackHandler

Resumes a social sign-in at the host's callback route. The server handed
the provider's redirect and answered it, so the browser lands back on the
flow's `return_to`; on mount the handler reads the flow back
(`session.readFlow`). A flow that is ready (`next.kind = complete`) is
taken with `step: 'complete'`, the login lands, and the handler fires
`onSignedIn` once; a flow still parked on a step (a required second
factor) is rendered by the shared step renderer and advanced in place. A
mount that finds no flow -- the binding is gone, the flow is done or
expired -- renders the failure banner with a retry button that reads once
more. A mount that finds the session already authenticated is a re-entry
to the callback route after a completed login: no read is started and the
handler fires `onSignedIn` again so the host bounces the viewer onward.
While the read is in flight the handler shows the pending notice
(`role="status"`). The callback route is the host's own; nothing here
navigates.

A first social login parks the flow at the account-opening step, and the
shared step renderer gives it the whole face: a title and a sentence, the
provider's verified address read-only when the step carries one (it is
display-only and never submitted), the username with its rule help, the
password and its confirmation, and the submit row. The confirmation is
compared locally; the three username refusals and a password-policy
refusal (`authn.bad_request`) render under the field they name, and every
other code keeps the whole-attempt banner. SMS and enterprise first
logins park at the username-only face instead.

`frame` lets the host render this handler's own content inside the
sign-in surface's card, brand and page heading included, so the
account-opening step appears in the same card as the sign-in page. The
`absent` view is returned unwrapped: it is the host's own page.

| Prop | Type | Notes |
|---|---|---|
| `session` | `AuthSession` (required) | the session that resumes the flow |
| `onSignedIn` | `() => void` | fired once after the login lands -- and again on a later mount that finds the session already authenticated |
| `absent` | `ReactNode` | rendered when no flow is found and the deployment offers no redirect or enterprise method (the host's 404) |
| `frame` | `(content: ReactNode) => ReactNode` | wraps the handler's own content in the host's card; the `absent` view is not wrapped |
| `onSignIn` | `() => void` | the host's exit when the account-opening step's flow is gone; the step becomes a terminal notice whose one action calls it |

## SignOutButton

The sign-out action over `session.logout()`. A click drives the logout;
while the request is in flight the button stays focusable, reports
`aria-disabled` and `aria-busy`, refuses a second activation and shows the
busy label; a refused logout renders the answer's code text in one banner.
Logout is terminal either way: auth-core clears the local session and
flips the snapshot to anonymous whether or not the server's revocation
answered (a session it could not revoke is no longer trustworthy
locally), so the host's own auth-core hooks observe the same flip on both
paths -- the component never navigates and fires no completion callback.
It renders whether or not the snapshot is authenticated; the host mounts
it where a sign-out action belongs (typically app chrome). The button
renders with `color="inherit"`: mounted inside a coloured AppBar (whose
background is the primary colour and whose own text is its contrastText),
an inherited colour stays legible where a primary-coloured default would
read primary-on-primary on the very surface the control usually sits on.

| Prop | Type | Notes |
|---|---|---|
| `session` | `AuthSession` (required) | the session the sign-out drives |

### SignOutMenuItem

The same sign-out action as an account-menu item, for hosts whose sign-out
lives in a menu. Activating it first calls `onActivate` (typically closing
the menu, while the item is still mounted), then drives `session.logout()`.
Unlike the button it renders no failure surface: logout is terminal -- the
local session clears and the snapshot flips anonymous whether or not the
server's revocation answered -- so the menu is gone with the session and a
refusal has nowhere to render. The refusal is swallowed by design, and the
item's label is the shared `signOut.label` text.

| Prop | Type | Notes |
|---|---|---|
| `session` | `AuthSession` (required) | the session the sign-out drives |
| `onActivate` | `() => void` | called before the logout, typically to close the menu |

## SessionEndedScreen

The pure placeholder a host renders once protected content is gone -- the
view's authenticated snapshot just turned anonymous. The session lifecycle
is observable, not imperative: there is no recovery and no refresh cookie,
so a page reload starts anonymous, and a server-side session death
converges through the api-client refresh leg -- `refresh()` resolving
`false` flips the snapshot to anonymous. The host watches its own
auth-core hooks and, at any view that just lost its authenticated
snapshot, mounts this screen; its action hands the host back to its
sign-in surface.

The screen is pure presentation: no session prop, no hooks, no network.
It renders `ui-kit`'s `EmptyState` in the `noPermission` variant -- the
lock icon, because the content is gated again until the user signs in --
with every text slot overridden from the auth-ui namespace, so nothing of
`ui-kit`'s built-in texts can leak through.

The screen replaces the whole authenticated page (product-shell's ended
branch mounts it with no frame and no ancestor heading), so its title is
the page's own heading: `ui-kit`'s `EmptyState` heading level is forwarded
through `headingLevel`, defaulting to `h1` -- the level that continues
nothing, which is what a whole-page placeholder needs -- and a host
embedding the screen under a heading of its own passes the level that
continues the page's order.

| Prop | Type | Notes |
|---|---|---|
| `onSignIn` | `() => void` (required) | fired when the viewer asks to sign in again; the host navigates |
| `headingLevel` | `EmptyStateProps['headingLevel']` | the real heading element the title renders as; defaults to `'h1'` |
| `signedOut` | `boolean` | `true` only when the host itself started the sign-out and knows the viewer chose to leave: the description then says only that the viewer signed out; defaults to `false`, whose description holds for a sign-out and a dead session alike |

## AcceptInvitationScreen

The recipient's side of an invitation: it reads the invitation a token
points to and accepts it through host-bound operations
(`InvitationOperations`), so the package ships no invitation HTTP and its
public surface references no generated contract type. The read is public --
the token is the whole credential for what the link points to -- so an
anonymous viewer gets the invitation itself: the inviter's display name and
the organization first, the organization on a line of its own in a heavier
type, then the attached role when there is one and the masked invited address,
and the deadline last in secondary text, beside the host's sign-in and
create-account actions (`onSignIn`, `onRegister`). The screen does not render a gate of its own; it reads no
session state, and the host reports `signedIn` so the screen can tell which
surface to show. The token does not prove the invited address, because the
inviter holds it too, and acceptance therefore needs a signed-in account
whose identifiers hold the invited address as a proven email; the address need
not be one the account signs in with, and acceptance never creates an account
or makes the address a sign-in identifier.

Terminal links get their own words: an expired invitation asks the viewer to
contact the inviter for a new one, a revoked invitation says it was revoked,
an invitation whose organization is disabled says the organization is paused
and names it, one whose organization was deleted says the organization no
longer exists, and an accepted link either says the session is already a
member of the organization -- offering the way in through `onOpenTenant` when
`isMemberOf` answers true, saying it was used when the answer is false, and
waiting while the host has not settled the fact (the answer is `undefined`),
so a loading tenant list cannot make a member's own link read as used. The
states are the server's answer; the screen renders the state it is given and
never derives "expired" from the deadline on the local clock. A bare 404
renders the invalid-link text with the "if you received more than one
invitation link, use the most recent one" hint, and a 409 read renders the
no-longer-valid text. Every link that can no longer be accepted -- not found,
no longer valid, expired, revoked, used, disabled, deleted -- ends with a
way on: `onHome` ("go to the home page") when the host reports `signedIn`,
`onSignIn` otherwise; an action whose callback the host did not supply is not
rendered. A used link also says that whoever accepted it signs in with the
account they accepted it with, and for a signed-in viewer it names the current
account and offers `onSwitchAccount` after the way home. The member's own
accepted link keeps its single "open organization" action. A read failure that
is not a terminal answer renders the code's banner and a retry; the retry
stays in the document and reports busy while it reads again, and focus moves
to the screen's heading when that read succeeds, since the retry held it as
it left the document.

When `signedIn` is true the screen also reads the caller's eligibility
(`readEligibility`, the guarded eligibility endpoint), so an account that has
not proved the invited address meets the proof step on arrival instead of
after a refused acceptance. A 401 from that read is treated as an anonymous
visitor; any other eligibility failure leaves the decision to the acceptance.
The proof step names the masked address; its primary action is "verify this
email", which opens the host's account surface through `onProveEmail` when
supplied, followed by the lighter "accept again after verifying". When one of
the account's proved addresses has the masked address's domain, and its first
character when the mask keeps one (case-insensitively), the step adds that the
invitation was sent to a different address than that verified one. The
invitation stays pending throughout.

With `signedIn` and an `account`, the screen names the signed-in account above
the accept action and above the proof step: the display name with the username
in parentheses, or the one that is set when they are equal or only one is.
`onSwitchAccount` ends that line with a small "use another account" action,
which wraps below the text on a narrow card; the host ends the session and
offers its sign-in. An anonymous viewer sees no account line.

A refused acceptance renders its code in the whole-attempt banner and leaves
the accept action ready for another try; the proof step renders the same
banner and disabled-organization explanation. A disabled organization
(`invitation-tenant-inactive`) leaves the invitation pending and explains that
the organization is disabled and the viewer should contact the inviter; a
disabled membership (`membership-inactive`) renders its own explanation and
does not re-read; an `invitation-terminal` refusal re-reads the invitation and
renders its terminal state instead of the refusal's own sentence. Any other
refusal keeps its banner. The unproved-email refusal opens
the proof step. The expiry renders through `ui-kit`'s `useFormatInstant`: the
host's display time zone when the provider supplies a usable value, the
browser's zone when it does not, then UTC. The line always renders; an
unusable host zone is resolved, not hidden.
`headingLevel` is the element the screen's titles render as (`'h1'` by
default, the screen normally being the page); the confirmation, terminal and
proof blocks take the level one below.

| Prop | Type | Notes |
|---|---|---|
| `token` | `string` (required) | the token from the host's route |
| `invitations` | `InvitationOperations` (required) | the host-bound read / eligibility / accept operations; accept takes the token alone, eligibility is guarded and optional |
| `signedIn` | `boolean` | whether the host's session is authenticated; defaults to false and enables the eligibility pre-flight |
| `account` | `InvitationAccount` | the signed-in account (`displayName`, `username`, each empty when absent, and the unmasked `provedEmails`); with `signedIn`, named above the accept action, the proof step and on a used link, and compared with the masked address in the proof step |
| `onAccepted` | `() => void` | fired once after the acceptance lands; the host navigates |
| `onSignIn` | `() => void` | the anonymous viewer's sign-in action, on the landing and on a link that can no longer be accepted; the host opens its own surface |
| `onRegister` | `() => void` | the anonymous viewer's create-account action |
| `onHome` | `() => void` | the signed-in viewer's way on from a link that can no longer be accepted; the host navigates to its home page |
| `onSwitchAccount` | `() => void` | ends the current session so another account can sign in; rendered at the end of the account line, and after the way home on a used link |
| `onOpenTenant` | `(tenant: string) => void` | switches to the accepted link's organization; rendered when `isMemberOf` says the session already belongs to it |
| `isMemberOf` | `(tenant: string) => boolean \| undefined` | whether the session is a member of the organization, which the public read cannot answer; `undefined` while the host has not settled it, and the screen waits |
| `onProveEmail` | `() => void` | navigates to the host's account surface where an email is added and verified; the proof step renders its action when supplied |
| `headingLevel` | `'h1'…'h6'` | the title's heading element; defaults to `'h1'` |

## PasswordResetScreen

The anonymous password reset surface. It drives the host-bound
`PasswordResetOperations` rather than the session; `session` is used only
for the deployment's human-verification proof, which a send may present.
`channels` is the deployment's published `password_reset.methods`, mapped
by the host, so the screen never reads the discovery document and never
judges whether an account can be reset.

The surface moves through four states: `request` (channel, identifier,
send), `sent` (code, new password and confirmation in one action),
`verified` (a resumed proved ticket, or a retry after a password-policy
refusal, so only the password write runs) and `done`. The sent notice
names no account and no address. The code field carries the collapsed
wrong-code refusal; the new-password field carries the password policy;
the whole-attempt banner carries a closed deployment, an unavailable
dependency and an invalidated flow, and the last offers a start-over exit.
A stated `Retry-After` wait makes the send unavailable until it elapses --
focusable, `aria-disabled`, with the wait as its description -- and the
resend control's own label states its remaining interval. A host that binds
`currentReset` resumes the bound record on mount; a sent record names no
channel or identifier, so a resumed surface offers no resend.
`onBackToSignIn` abandons an in-flight record first (best-effort).

When the password write lands `done` and the host binds no `onDone`, the
form leaves with the focused submit: the surface hands focus to the done
heading -- a programmatic target outside the tab order -- and the way back
is the next tab stop after it. A host that binds `onDone` navigates and the
new page takes focus; a viewer who moved focus to another mounted control
during the write keeps that resting place.

A send that leaves `request` for `sent` replaces the request fields, and
the sent surface's first control (the code field) takes focus -- but only
when focus was still at the submit origin, or had fallen to the document
body with the field, when the code landed. The back entry and the submit
key stay mounted across both states, so a viewer who moves focus to one of
them while the send runs keeps it; the switch does not take it back.

| Prop | Type | Notes |
|---|---|---|
| `session` | `AuthSession` (required) | used only for the human-verification gate and proof |
| `channels` | `readonly PasswordResetChannel[]` (required) | the published channels, in order; an empty list renders the unavailable notice |
| `operations` | `PasswordResetOperations` (required) | host-bound `requestReset`, `verifyReset`, `completeReset`, and optionally `currentReset` / `abandonReset` |
| `humanGate` | `AuthnHumanGate` | a gate the host already read; omitted, the screen reads it |
| `headingLevel` | `'h1'…'h6'` | the titles' heading element; defaults to `'h1'` |
| `onDone` | `() => void` | fired once after the password write lands; the host navigates |
| `onBackToSignIn` | `() => void` | reports the return-to-sign-in request after abandoning the record |

## AuthorizeConsentScreen

The consent surface a client program's authorization request lands on.
The screen holds no session: the host binds `readRequest` and `decide`
(`AuthorizeOperations`), passes the request identifier and a landing error
it normalized from the consent fragment, and receives the server's
redirect URL through `onRedirect`. On mount the screen reads the request
once and shows the client's name with whether it is registered or
self-described, the redirect host, and the viewer's organizations as the
access scope. One organization preselects it; several start unchosen, so
approval is unavailable until the viewer chooses and deny stays available;
none omits the scope group and approves unrestricted. The decision belongs
to its request: a new `operations` object with the same request neither
reads again nor reopens a pending or settled decision, and a decision that
lands after the request changed is discarded. Approve carries the chosen
tenant name only, and deny never carries one. Both actions stay
focusable and report busy while the decision is in flight; when it lands
the server's URL goes to `onRedirect`, and a throwing callback is
contained because the decision already happened. A terminal refusal -- an
unknown client, a redirect mismatch, an invalid or handled request, or a
sign-in state that cannot approve -- renders its explanation without the
decision and moves focus to its title. When the host supplies `onHome`, the
explanation is followed by a single full-width "go to the home page" button;
a throwing callback is contained and the terminal stays on screen. Without
`onHome` the terminal has no action. A failure that leaves the request
readable renders the code's banner, and a failed read adds a retry that
reads again. The retry stays in the document and reports busy while it
reads; on success, when it held focus as it left the document, focus moves
to the title. The scope radios stay focusable and report `aria-disabled`
while the decision is in flight, and stay unavailable once it lands.

| Prop | Type | Notes |
|---|---|---|
| `request` | `string` | the pending request's identifier; may be omitted when `initialError` already ends the screen |
| `operations` | `AuthorizeOperations` (required) | the host-bound `readRequest` and `decide`; a refusal's `status` and `code` are read off the error the host's API client throws |
| `initialError` | `string` | a landing error normalized to an `authn.<code>` key such as `authn.client_unknown` or `authn.redirect_uri_mismatch`; the screen reads no request and offers no decision |
| `onRedirect` | `(url: string) => void` (required) | receives the server's redirect URL once the decision lands; the host navigates |
| `onHome` | `() => void` | every terminal state's one way on; the host navigates to its home page |
| `headingLevel` | `'h1'…'h6'` | the title's heading element; defaults to `'h1'` |

## Impersonation notice

Six pieces over one host-owned state: the visible banner, the provider
that holds its collapse state, the header chip that toggles it, the
account-menu item that ends the impersonation, and the two
provider-reading bindings -- `ImpersonationNoticeBanner` and
`ImpersonationNoticeIndicator` -- that wire the banner and the chip to the
provider's own state and region id. All of them are pure presentation: no
session, no hook, no request. The host says whether an impersonation is
current (`impersonation`, or `null`), starts its one end write attempt
(`onEnd`), and reports that attempt's state (`pending`, `failureCode`,
`endedMessage`). The banner, the chip and the menu item are the same
attempt's entry points: while `pending`, the banner's control stays
focusable, reports `aria-disabled` and `aria-busy`, refuses a second
activation and is labelled busy, while the menu item is disabled and
labelled busy.

One polite live region is mounted for the banner's whole life, never
conditionally, and always visually hidden: empty while idle, filled with
the "acting as" announcement when the impersonation appears, with the
expiring-soon announcement once when the remaining time enters the last two
minutes, and with the end statement once the impersonation disappears --
`endedMessage` when the host supplied one, otherwise the generic ended
sentence. The region never becomes a keyboard stop or a visible bar. A
visible impersonation renders a named `region` landmark whose text uses the
body text variant: expanded, it states who the operator is acting as, the
tenant and the time left when the host read them, and that management
features are unavailable; collapsed, it is one line naming who the operator
is acting as, the time left and the end and expand controls, with no tenant
or management notice. The banner cannot be hidden entirely.

When the host supplies `expiresAt`, the banner writes the remaining
minutes, rounded up, or "less than a minute left" in the final minute, and
refreshes the value at each minute boundary. The value is a `<time>`
element carrying the ISO instant in `dateTime` and the exact formatted
instant in `title`, visible on hover. Within the last two minutes the item
is a bold expiring-soon warning (the final minute states that less than a
minute is left), in both forms without expanding a collapsed banner, and
the live region announces the expiry once for that grant (or that expiry
instant when no `grantId` is supplied). The component does not act at
expiry and offers no extension; the host owns expiry and the re-read.

`collapsed` renders the one-line form (default false). Giving
`onToggleCollapsed` renders the one collapse/expand icon button shared by
both forms: its `aria-expanded` states whether the banner is expanded, its
accessible name changes between "collapse" and "expand", and activating it
keeps focus on the same element. `ImpersonationIndicator` is the compact
chip the host mounts in the header's user-menu slot: it renders for the
whole impersonation, exposes `aria-expanded` and `aria-controls`, and
toggles the banner between expanded and collapsed while focus stays on it.
`ImpersonationEndMenuItem` is the account menu's end entry, reading the
same provider state.

The visible notice does not depend on `tenant` or `expiresAt`: those are
optional, the expiry item is omitted when the host did not read a usable
instant, and the end control renders and works without them. A bare 404
meaning "there is no impersonation to end" is the host's concern -- its
attempt treats that as settled -- and these components inspect no HTTP
status.

| Prop | Type | Notes |
|---|---|---|
| `impersonation` | `ImpersonationBannerState \| null` (required) | `{ subject, tenant?, expiresAt?, grantId? }`; `subject` is the impersonated account's display name, the rest come from the host's status read. A new `grantId` is a new impersonation, which resets the collapse state to expanded |
| `onEnd` | `() => void` (required) | starts the host's one end-impersonation write attempt; its result arrives through the three props below |
| `pending` | `boolean` | whether the shared attempt is in flight; the end control stays focusable, reports `aria-disabled` and `aria-busy`, refuses activation and is labelled busy |
| `failureCode` | `string \| null` | the attempt's failure code, rendered inside the banner |
| `endedMessage` | `string \| null` | the end statement announced in the permanent live region when the impersonation disappears; omitted falls back to the generic ended sentence |
| `collapsed` | `boolean` | renders the one-line collapsed form; defaults to false |
| `onToggleCollapsed` | `() => void` | renders the collapse/expand control and toggles the form; omitted removes the control |
| `regionId` | `string` | the visible region's id, named by the indicator's `aria-controls` |

| Provider / consumer | Props | Notes |
|---|---|---|
| `ImpersonationNoticeProvider` | `impersonation`, `identityKey?`, `onEnd`, `pending?`, `failureCode?`, `endedMessage?`, `children` | holds the collapse state and the region id; a new grant id between two known values, an identity change, an end or a failed attempt resets the collapse to expanded |
| `ImpersonationIndicator` | `impersonation`, `expanded`, `controls?`, `onToggle`, `ref?`, `compact?` | the header chip; its visible "Impersonating" text is its accessible name (the tooltip is a description) and toggles between expanded and collapsed with focus staying on the chip. `compact` renders it icon-only for narrow chrome and moves the label onto `aria-label` |
| `ImpersonationEndMenuItem` | `onActivate?`, `divider?`, `sx?` | the account menu's end entry, led by an icon slot; `sx` lets the host align its padding and icon slot with its own items; renders nothing outside an impersonation or the provider |
| `ImpersonationNoticeBanner` | `collapsible?` | the banner bound to the provider: its impersonation, shared attempt, collapse state, ended message and region id. `collapsible` defaults to true and renders the collapse/expand control; false removes that control only, while the indicator can still toggle the collapse state; renders nothing outside the provider |
| `ImpersonationNoticeIndicator` | — | the header chip bound to the provider's collapse state and region id; renders nothing outside the provider |

`useImpersonationNotice()` exposes the same shared state -- `impersonation`,
`collapsed`, `regionId`, `pending`, `failureCode`, `endedMessage` -- and the
`end`, `expand`, `collapse` and `toggle` actions.

### ImpersonationEndedNotice

The dismissible notice a host renders at the top of the landing page after
an impersonation ends. `ending` selects the sentence naming how it ended --
`ended` by the operator, `expired` at expiry, or `elsewhere` when it ended
or was invalidated elsewhere -- and interpolates `subject`; `ended` renders
with the success severity and the other two with the info severity. The
notice announces nothing: the banner's permanent live region has already
announced the same ending, so this component renders no live region of its
own. `focusOnMount` makes the notice a programmatic focus target after mount
(`tabIndex={-1}`, outside the tab order), for an ending that did not
navigate; after a navigation the route's own landing takes focus. The
component holds no state: the host decides when the notice shows and clears
it, and the close control's accessible name is the bundle's dismiss text.

| Prop | Type | Notes |
|---|---|---|
| `ending` | `ImpersonationEnding` (required) | `'ended' \| 'expired' \| 'elsewhere'`: ended by the operator, at expiry, or ended or invalidated elsewhere |
| `subject` | `string` (required) | the impersonated account's display text, the same source as the banner's `subject` |
| `onDismiss` | `() => void` (required) | fired by the close control; the host drops the notice |
| `focusOnMount` | `boolean` | takes focus after mount as a programmatic target; defaults to false |

## Text and i18n

All built-in strings live in the bilingual `auth-ui` namespace
(`src/locales/zh-CN.json` and `en-US.json`, identical leaf key sets,
enforced by registration):

| Section | Purpose |
|---|---|
| `passwordSignIn.*` | the password channel: title, field labels (identifier, password, new password), submit, the credential refusal |
| `register.*` | the password registration form: title (also the synthetic channel's label), description, username/email/password/confirmation labels, submit, the email format message, the account-created and account-created-sign-in notices, the signed-in line, the sign-in retry, the taken username and taken email address, the closed/throttled/unavailable refusals, and the throttle wait |
| `smsSignIn.*` | the SMS channel: title, country/phone labels, the phone hint, send/resubmit/change-phone actions, the sent notice (the assembled E.164 number), the code step's own refusal, the used-code notice. The per-country validation messages live in the `ui-kit` namespace (`phoneNumber.*`) |
| `signInFlow.*` | the step renderer: the continue action, the factor/enroll titles, the factor-kind names (a guarded closed set plus an "other" label), the authenticator-app enrolment copy (the symbol's accessible name, the manual-entry toggle, the secret and its copy controls, the algorithm/digits/period labels and the code label), the passkey prompt for a login and for a registration, the waiting/cancel/retry controls, its unsupported/cancelled/already-registered/failed ceremony messages with the generic sentence naming the ceremony, the channel's own wording for a refused passkey answer, the unavailable-step notice |
| `discovery.*` | the sign-in surface: the loading notice and the retry action |
| `mode.*` | the sign-in surface: the register mode's title and hint, the register / sign-in entries, and the sign-in mode's account-opening sentence |
| `enterprise.*` | the enterprise entry: the email label, the continue action, the provider-picker title and the no-match notice |
| `passkey.*` | the passkey entry: the divider title, with an "or"-less variant for when the class heads the surface |
| `social.*` | the social section: the divider title (and its "or"-less variant for the first class), the masked conflicting-address line under a `link-required` refusal (`social.linkRequiredEmail`, taking the address as `{{email}}`), and one name per provider (`social.provider.<provider>`), including the per-mode names for a brand with several sign-in modes |
| `socialCallback.*` | the callback handler: the pending notice, the retry action |
| `signOut.*` | the sign-out button: label and busy state |
| `sessionEnded.*` | the session-ended screen: title, description, sign-in-again action |
| `acceptInvitation.*` | the invitation landing: title, loading notice, the inviter / role / organization sentence and its inviter-only and role-only variants, the organization and masked email and expiry facts, the accept and anonymous sign-in / create-account actions, the retry action, the proof step for an unproved invited address, the accepted confirmation, the member state with its open-organization action, the disabled-organization notice, and the expired, revoked, used, not-found (with its most-recent-email hint), and no-longer-valid states |
| `authorize.*` | the consent screen: title, loading notice, the client name and registration marker, the redirect host, the organization scope legend, hint, the choose prompt and unrestricted option, approve / deny / retry, the submitted and redirecting notices, and the terminal texts (unrecognized client, redirect mismatch, invalid request, cannot approve, generic read failure) |
| `impersonation.*` | the impersonation notice: the region name, the expanded and short acting-as statements, the tenant statement, the remaining-time and expiring-soon statements and announcement, the absolute-expiry title, the management-unavailable notice, the end action with its ending and ended messages, the collapse and expand control names, the header chip's visible text, and the ended notice's three ending sentences and dismiss control name |
| `errors.*` | code-to-text answers (see below) |

Hosts reword the kit at bootstrap -- never by editing component text. Two
routes exist, both on the app-entry assembly (`@speed/product-shell`'s
`bootstrapSpeedApp`): the `resourceOverrides` option replaces individual
leaves of `AUTH_UI_NAMESPACE` (an unknown leaf throws, so a renamed key
surfaces immediately), and listing `AUTH_UI_NAMESPACE` in the definition's
`namespaces` with a complete bundle pair replaces the namespace's shipped
bundle wholesale. A host assembling by hand registers its bundle once on
its own instance with the identical key set. `MUI` components themselves
carry no speed text.

### Error text: the reachable-code whitelist

Every submit path of the family resolves its failure to one error code and
renders it through the same whole-attempt `role="alert"` banner
(`InlineError`), never per-field error prose. The resolver maps exactly
these codes to their `errors.*` keys -- the login-flow problem set the
login-flow endpoints answer with, plus the transport codes of the
`@speed/api-client` contract:

| Area | Codes with dedicated text |
|---|---|
| Login flow (a refused credential, an expired or consumed flow, a disabled method, an unavailable account, a conflict, a throttle, an unavailable dependency, an unsupported phone region, a malformed body) | `authn.login_failed`, `authn.flow_invalid`, `authn.link_required`, `authn.method_disabled`, `authn.account_unavailable`, `authn.conflict`, `authn.throttled`, `authn.unavailable`, `authn.unsupported_region`, `authn.bad_request` |
| Authorization (the consent screen's request read and decision) | `authn.client_unknown`, `authn.redirect_uri_mismatch`, `authn.authorize_request_invalid`, `authn.browser_session_required`, `authn.authorize_tenant_invalid` |
| Transport (the api-client contract) | `client.network`, `client.timeout`, `client.protocol` |

A `client.http.<status>` answer (the bare non-2xx the api-client
synthesizes when there is no readable envelope) resolves through the
parameterized `errors.client.http` leaf, carrying the status, so a 405,
401 and 500 stay distinguishable. Anything else outside the whitelist -- a
future authn code, a non-`ApiError` throw -- renders the
`errors.unknown` fallback, so the bundle can never show a raw key, and a
missing translation never leaks another language's text or an English
fallback. The family's classifier (`errorCodeOf`) collapses non-`ApiError`
shaped throws to `client.unknown`, a code deliberately not whitelisted, so
the fallback is where they land: a submit that throws at all always has a
code to show. The SMS channel's used-code notice is a bundle key of its
own, never a server code: the server cannot tell a spent login code apart
from a wrong one without becoming an oracle, so the honest "used" verdict
lives only in the form's own memory.

## Accessibility

Component tests run axe over the rendered document and fail on any
violation, with two recorded exceptions shared with `ui-kit`:
`color-contrast` is disabled because jsdom computes no layout or color (a
contrast result there is neither trustworthy nor actionable -- the theme
owns contrast and is verified browser-side), and `region` is disabled
because the units under test are components, not full app pages.
Interaction semantics are asserted by the tests rather than left to axe:
sent notices and the social-callback and passkey-waiting states announce
through `AnnouncementRegion`, whose `role="status"` region mounts empty and
writes its text after two animation frames (the pending spinners are
`aria-hidden`, so the notice is not read twice; entering the passkey
waiting state moves focus to its cancel control),
the authenticator-app symbol is a `role="img"` carrying the bundle's
accessible name and its manual-entry disclosure is a button with
`aria-expanded`/`aria-controls`,
every failure renders in one `role="alert"`,
buttons stay focusable and carry `aria-disabled` while their request is
in flight, refusing activation instead of dropping focus, the channel
strip is MUI `Tabs` (arrow-key navigation, labelled by the channel
titles) whose tabs each carry an `id` and the `aria-controls` of their own
panel -- the
mounted channel renders as the `role="tabpanel"` with that id and the tab
as its `aria-labelledby`, so the tabs never point at nothing -- and each
field carries the `autoComplete` value matching its channel (`username`,
`current-password`, `tel`, `one-time-code`) plus `inputMode="numeric"`
for the SMS code.

## Testing

Unit tests are vitest + jsdom, one file per source file under `src/`,
shared helpers only in `test-utils/`. The vitest config aliases the
`@speed/*` specifiers onto the sibling packages' `src` entries, so tests
run against live sources -- no test file imports another package's
`dist/`. Three layers of helpers, mirroring `@speed/auth-core`'s:

- `render.tsx` -- `renderWithProviders` mounts a unit under the tree a
  real host builds (`I18nextProvider` around `AppThemeProvider`), with a
  fresh bilingual instance per call (the double-registration guard never
  fires across tests) and both namespaces a rendered form can read
  registered; `createAuthUiI18n` is the shared instance factory. Bilingual
  assertions import the shipped bundles (`../locales/zh-CN.json`,
  `en-US.json`), never inline a language literal.
- `@speed/test-utils/session-harness` -- `makeHarness` drives component
  tests' sessions: a scripted fake `RequestFn` bound through the same
  `bindRequestFn` seam a host's real client binds, a real session over a
  fresh memory store, and assertions on observable state only (store
  tokens, request bodies, raw `ApiError`s). Its endpoint constants and
  reply builders (`openFlow`, `completeFlow`, `authenticatedCompletion`,
  `principal`, ...) are the flow model's own.
- `real-client.ts` + `session-gate.tsx` -- the journey rig:
  `makeRealClientRig` builds a real `@speed/api-client` `createClient`
  whose fetch stand-in answers from a script with genuine `Response`
  objects, recording every request's method, path, authorization header
  and raw body; because the transport is real api-client machinery, the
  401-refresh leg is exercised by the client itself rather than scripted
  around. `SessionGate` is the host's router in miniature, reading the
  snapshot of the attached session and switching between host-provided app
  content, the sign-in surface and the session-ended screen.

`src/usage-example.test.tsx` compiles and executes the Quick start
composition above end to end over the real-client rig (the requests
pinned in order: the password flow's start, its ready step's result, the
profile read, a refused and refreshed protected call, a refused refresh
converging to the session-ended screen, and the sign-in-again turn), and
`src/session-journey.test.tsx` drives the journeys beyond the example --
the SMS channel, an explicit sign-out and the social callback route --
over the same rig and gate. Every component test asserts axe and the
bilingual text of its states.

## Dependencies

| Package | Kind | Why |
|---|---|---|
| `react`, `react-dom` | peer (required, ^18 or ^19) | the host owns the React tree |
| `@mui/material` | peer (required, ^9.5) | the `TextField`/`Button`/`Tabs`/`Alert` primitives and the ambient theme |
| `@emotion/react`, `@emotion/styled` | peer (required, ^11) | MUI's own runtime requirements |
| `react-hook-form` | peer (required, ^7) | every form is a controlled react-hook-form flow; RHF is the host's single instance |
| `@speed/auth-core` | dependency | the session every component drives, its flow operations, the flow response models it re-exports from the generated surface, the `./otpauth` parser and secret formatting, and the `./webauthn` passkey driver |
| `@speed/i18n` | dependency | the namespace registration and translation hook every component renders through |
| `@speed/ui-kit` | dependency | the `FormLayout`/`FormField` form skeleton, `EmptyState` (the session-ended screen), `TotpEnrollmentPanel` (the authenticator-app enrolment step) and `useFormatInstant` (the one display-time entry the expiry lines render through) |

`@speed/api-sdk` and `@speed/api-client` are devDependencies: no public
type of this package references them, and only the README's quick start
(executed by `src/usage-example.test.tsx`) binds a real client through the
api-sdk runtime seam. No direct HTTP exists anywhere in `src/` -- every
request goes through the session's generated operations over the shared
seam, and the workspace's `speed/no-direct-http` rule enforces that (this
package is simply absent from the rule's one whitelist,
`packages/api-client`); the `speed/no-literal-text` rule enforces the
namespace discipline over `src/` the same way it does in every package.

## Known limitations

- **The registration form opens an account but does not open a session.**
  `PasswordRegisterForm` drives `session.register` and then the ordinary
  password login; if that auto-login is refused the account still exists,
  so the form never re-submits the registration. It shows the
  account-created notice, keeps the username and offers a retry of the
  login alone, or hands the username to a host that supplies
  `onSignInRequired`. The form carries no password policy of its own: the
  deployment's rule and its refusal text are the server's.
- **Registration by a login flow and by invitation is host-side
  elsewhere.** The form is one channel; the account-resolution outcome of
  a login flow, the invitation surface and administrator-created accounts
  are the other paths this package presents pieces of.
- **Account binding, step-up and factor enrollment are not this
  package's.** This family drives the login purpose; the authenticated
  purposes (`link`, `step-up`, `enroll`) and their screens live in
  `@speed/account-ui` (`SocialBindingsSection` + `BindingCallbackHandler`,
  `MfaSection`). A `webauthn` step a login flow parks on renders here --
  TOTP enrolment through `@speed/auth-core/otpauth` and
  `TotpEnrollmentPanel`, a passkey ceremony through
  `@speed/auth-core/webauthn` -- while the authenticated passes render them
  in `@speed/account-ui`.
- **The channels are the deployment's, not the host's.** `SignInScreen`
  reads the discovery document (`session.listMethods`) and renders the
  methods it names, so a host no longer declares a channel set; the
  enterprise provider list is read per email (`session.discoverSso`) and
  does not appear in the discovery document. Sign-up copy above a real
  sign-in page is host content, not a package export.
- **Session state does not survive a page load, and the refresh token is
  JavaScript-visible in memory** -- auth-core's own known limitations,
  inherited by any host of this family: reloading starts anonymous and the
  user signs in again. See `@speed/auth-core`'s README for the full
  account.

## Deferrals and recorded decisions

- **Consumer**: `starters/demo/web` renders this family through
  product-shell: the app passes the family's sign-in view into the shell's
  `signIn` slot and its sign-out action into the `userMenu` slot, over the
  session the shell's bootstrap binds to one real `@speed/api-client`. The
  package-level proof is the in-form leg --
  `src/usage-example.test.tsx` drives the composed family over a real
  `@speed/api-client` bound through the same seam a host binds, with a
  scripted fetch answering genuine `Response` objects.
- **Auth-core hooks stay host-side by design.** Components in this family
  take the session as a prop and fire callbacks; the host observes session
  transitions with `useAuthState` and friends. A component that needed the
  hooks would have to be mounted under the host's `attachSession` anyway --
  this family is the reason the host gate exists, not a consumer of it.
- **Storybook / browser-side visual verification**: no preview harness
  exists (the same deferral `ui-kit` and `layout-kit` carry);
  `color-contrast` stays axe-disabled for the same jsdom reason, and
  contrast is asserted at the theme-value level in this package's
  component suites (see `SignOutButton`'s suite).

## Development

From `web/packages/auth-ui`: `pnpm lint`, `pnpm typecheck`, `pnpm test`,
`pnpm build`. The build compiles `@speed/auth-core` and `@speed/ui-kit`
first (their sources are what the aliases and the published `.d.ts` files
reference) and then emits this package's `dist/`; `pnpm build` from the
`web/` root does the same for every package. Shared test helpers live in
`test-utils/`, bilingual fixtures are the shipped locale files under
`src/locales/`, and `src/usage-example.test.tsx` compiles and executes the
Quick start composition above, so the documented usage cannot drift from
the API.
