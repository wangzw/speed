# AGENTS.md — @speed/theme-presets

## What this package is

A shelf of named theme styles as pure data. Each `ThemePreset` is a
`TokensOverride`-shaped diff against `@speed/tokens`' default tree, and the
assembly layer merges it as `defaultTokens -> preset -> projectTokens ->
tenantOverrides`. This package owns the data; `ui-kit` owns the adapter and
the provider wiring.

## Non-negotiable rules

- **Pure data, forever.** No React, no MUI, no i18n, and no runtime
  dependency. The only import allowed is `import type { TokensOverride }
  from '@speed/tokens'` (and type-only imports from this package's own
  files). If a preset needs a new value, add it to the token tree and to
  the adapter, not a helper here.
- **Never override `breakpoints` or `zIndex`.** They are functional
  contracts (layout breakpoints, overlay stacking), not style. The
  `ThemePresetTokens` type excludes them, and the tests assert the shipped
  shelf leaves both branches shared with `defaultTokens`. A type-level
  `@ts-expect-error` in the suite pins that the exclusion is real; never
  loosen it to let a preset through.
- **No display names, no locale registration.** Labels are host product
  copy (the demo host's `locales/*.json`). The package registers no i18n
  namespace and must never gain a `locales/` directory.
- **No component overrides.** A preset writes design values only.
  Turning values into MUI `components` overrides is the `ui-kit` theme
  adapter's job; a preset that named a `Mui*` slot would couple the data
  layer to one toolkit.
- **Presets are frozen.** `createPreset` deep-freezes its result. Presets
  are shared across a process; a mutable one would leak a host's edit into
  every other consumer. Never return a preset without the freeze.
- **Order is a contract.** `themePresets` keeps `default` first because
  the provider's `defaultPreset` fallback reads `presets[0]` when a
  deployment names an unknown id.

## Adding or changing a preset

1. Write the `tokens` diff and wrap it in `createPreset(id, tokens)`; add
   the value to `themePresets`.
2. Keep ids unique and lowercase, hyphenated for multi-word names, as the
   shipped ones are.
3. Make sure the shipped value still meets the contrast contract: body text
   on every surface, in both color modes, at least 4.5:1. A translucent
   fill is composited, component by component, over every base it lands
   on (both stops of that mode's canvas, each canvas spot's center color
   and the page slot, a container beneath a menu, a nested card beneath a
   menu or over a container or dialog, the modal backdrop beneath a dialog
   or temporary drawer, and a gloss at its top edge) and the worst
   composite is the one that counts. A role whose backdrop filter carries
   `saturate()` saturates each base before its fill goes over it, once on
   sRGB-encoded and once on linear values, and both results count. MUI's
   dark elevation tint counts wherever the theme keeps it, on a role
   without `fillDark` and an overlay without a gloss. A preset of the
   default family (default, compact, classic, modern) also keeps its light
   page at least 1.08:1 from the paper and its divider at least 1.35:1 on
   the paper.
4. Add the display name to every host locale resource that offers the
   preset list (the package itself stays text-free).
5. Run `pnpm lint`, `pnpm typecheck`, `pnpm test`, `pnpm build` — all
   clean.

## Testing

`src/index.test.ts` is the package's only suite, and it exercises the
shipped data through the one sanctioned path,
`deepMerge(defaultTokens, preset.tokens)`. It pins the shelf's order
(`default` first, the fallback the provider reads), unique ids,
deep-frozen presets, the exclusion of `breakpoints`/`zIndex` (a pair of
`@ts-expect-error` assignments, so the typecheck leg fails if the
exclusion ever loosens, plus the merged tree's identity sharing those
two branches with `defaultTokens`), every preset merging into a complete
token tree, the visible distinction among classic/modern/compact, the
default family's light page at least 1.08:1 from the paper with its
divider at least 1.35:1 on the paper, glass's translucent and blurred
roles with a two-mode canvas, its light canvas spots no darker than the
stops and its dark ones brighter and more saturated than them, its canvas
stops, light spots, primary role and light backdrop held in one teal hue
band (dark spots out to indigo), its info and secondary tones at least
20 degrees of hue apart in both modes, its dark fills above the canvas,
its light overlay more opaque than the container, its lower dark saturation
boost, its tinted and blurred light backdrop beside an unblurred dark
one, its lit rims and shades with a light-mode gloss only, its dark edge
light (a rim over a fainter border and a faint inner glow), its edge
refraction on the blurred raised roles alone, its nested card brighter
in light mode and darker in dark mode than the card it sits in, its teal
shadows widening with the elevation and its inset highlight on the 8, 16
and 24 shadows, ascii's monospace-with-CJK stack, zero radius, near-black
ruled surfaces, legal text shadow and all-`none` shadows, and the contrast
contract: body text and semantic text roles at least 4.5:1 on every
surface in both modes, MUI's dark elevation tint included where the theme
keeps it, glass's light and dark divider inks at least 1.5:1 on every
glass surface, glass's light-mode text and filled-control labels at 5:1
with its secondary and semantic text at least 1.5:1 from body text, plus
the 3:1 focus-ring floor, with each component's fill composited over
every base it lands on, saturated first where the component's backdrop
filter saturates, the worst result counted.

The package cannot import the ui-kit adapter (that would pull React and
MUI into pure data), so the suite restates the adapter's resolution rules
-- which field a mode picks, which fill a role inherits, which ramp and
tone dark mode reads, which bases each component lands on, and where MUI's dark
elevation tint stays. When the adapter's rules change,
this suite changes with them; otherwise the contrast promise is measured
against a stale model.

## Checking this package

The package config is modelled on `@speed/tokens`: `tsconfig.json` maps
`@speed/tokens` onto the sibling's live source for typecheck,
`tsconfig.build.json` emits ESM declarations, and `vitest.config.ts` takes
its timeout and coverage from the workspace preset and its aliases from the
workspace package map (`web/scripts/speed-aliases.mjs`). Register a new
specifier in that one map; never hand-copy aliases into this package.
