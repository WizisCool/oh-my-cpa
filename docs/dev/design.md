# Interface design

OMC is a dense operator console: quiet structure, readable data and clear actions.
This guide explains design intent. Theme values and component APIs live in code.

## Sources of truth

| Need | Read |
| --- | --- |
| Palette definition, derivation and open Theme SDK | [`palette.ts`](../../apps/web/src/shared/theme/palette.ts), [`themeContract.ts`](../../apps/web/src/shared/theme/themeContract.ts) |
| Motion tokens and CSS variable projection | [`themeConfig.ts`](../../apps/web/src/shared/theme/themeConfig.ts) |
| Global CSS, Tailwind token bridge and initial render | [`index.css`](../../apps/web/src/index.css) |
| Corner scale for UI primitives, canvas painters and exports | [`radius.ts`](../../apps/web/src/shared/theme/radius.ts) |
| Type scale, typefaces and font roles | [`index.css`](../../apps/web/src/index.css), [`typography.ts`](../../apps/web/src/shared/theme/typography.ts), [`fonts.ts`](../../apps/web/src/shared/types/fonts.ts) |
| Headless Base UI / shadcn primitives | [`apps/web/src/shared/components/ui`](../../apps/web/src/shared/components/ui) |
| Shared console primitives | [`apps/web/src/shared/components/common`](../../apps/web/src/shared/components/common) |
| Event and state feedback | [`apps/web/src/shared/components/feedback`](../../apps/web/src/shared/components/feedback) |
| Copy and translation | [i18n README](../../apps/web/src/shared/i18n/README.md), [style](../../apps/web/src/shared/i18n/STYLE.md), [glossary](../../apps/web/src/shared/i18n/GLOSSARY.md) |

Change a token in its implementation, not in a second table of color values. Use
resolved tokens/CSS variables in components; derive relationships once in the theme.
The pre-hydration appearance must agree with the chosen theme after mounting.

Read only tokens the console declares. An undeclared `var(--name)` resolves to nothing without
an error - a focus ring that never draws, a hover with no fill - and a fallback such as
`var(--warning, #b26b00)` hides the misspelling in one palette while painting the wrong colour in
the others. A logic test rejects any custom property that is read but never declared.
A filled shape that carries text, such as a count badge or an active step number, uses the
solved pair `--primary` with `--primary-on`: `--accent` is tuned as link ink on the page and
is not guaranteed to hold a label.

## Visual language

The navigation sits on a canvas; the working page is one inset rounded panel, laid out on the
[page frame](#page-frame). Surfaces are edged by soft layered shadows rather than drawn borders (see
[Edges and elevation](#edges-and-elevation)). Group related content through enclosure rather
than a stack of headings and dividers.

Text follows the [type system](#typography). Publisher-owned plugin logos are optional assets,
as described below.

Text inks have roles with their own contrast floors (`CONTRAST_FLOORS` in `palette.ts`): body
text, the hint step (`--muted`) and the footnote step (`--meta`). The footnote step is for quiet
prose only - timestamps, counts, captions. Anything the reader presses or must notice, such as a
link, an icon button, a field's clear or reveal glyph, or a row's open arrow, starts at the hint
step and brightens under the pointer.

Contrast is read differently in the two modes. A dark page dilates the eye, and a bright stroke
blooms into the dark around it, so dark text has a ceiling as well as a floor: the default dark
foreground stops near 14:1, inside the -90 limit the perceptual contrast model sets for dark text.
A light page keeps conventional reading contrast (near 15.5:1), but on an off-white ground rather
than white, so shadows have something to fall on and the near-white raised layer - a menu, a
segment's thumb, a selected row - stands out from the page. The default palettes are neutral; a
tinted look belongs to the alternative palettes.

Keep chrome muted. Semantic status colors convey actual health/state; categorical
chart colors identify series and must remain distinguishable in both modes. Do not
encode success, failure or selection in color alone. An unavailable reading is not
zero, and an unpriced request is not free.

Request duration reads on one continuous green-to-orange scale, from an instant to a
minute. It uses its own `--timing-*` stops, mixed by the same helper the cache-rate badge
reads; the two ramps share the mixing rule, not their colours. Duration is a measurement,
never a verdict: red stays with failure, and a slow request is not a failed one. TTFT is
request detail and keeps the secondary ink. The duration ramp's stops are solved against
the blends they produce, on row, hover and selection fills, so every reading between them
keeps its contrast; the cache-rate ramp holds only its two stops and promises nothing
about the blends between them.

## Page frame

Every page stands on one frame inside the panel: a gutter (`--page-gutter`, which narrows when the
sidebar becomes a sheet and again on a phone) and a measure (`--page-max`) that the content fills
before it centres. The measure is the width a band of tiles, a table row or a row of figures can
run before the eye loses the line between its first column and its last: about 110 body steps. A
wider window adds even air on both sides of the frame, never longer rows: a frame as wide as a 2K
screen put a credential's name and its quota a screen apart and flattened the page into one long
scan.

The top bar is shell chrome anchored to the full width of the content panel rather than capped to a
page measure. Keeping `.app-header-frame` full-width keeps the sidebar toggle beside
the rail seam and pins the global tools to the trailing corner across every route — standard pages,
the wide request log (`is-wide`) and full-bleed workspaces (Agent,
Playground, plugin pages) — so shell controls never float into open space on 2K/4K screens or jump
horizontally when moving between routes. Its inline padding subtracts the ghost button's 8px inset
from `--page-gutter`, so on standard desktop screens where the frame fills the panel the toggle's
glyph still stands over the page title's first letter.

A page is named once. Its own heading names it (a plugin's page has its name in its own bar), so the
top bar prints no path above it; a page that shows no name (the Agent) declares `isTitledByShell` in
the route registry and the top bar names it instead. Under 900px the sidebar is a sheet and a heading scrolls away, so there the bar
always carries the name.

The sidebar opens with the wordmark on the top bar's own line, then the search field, which stays put
while the entries scroll under it. The search is a live sunk field because the current page is a lifted
tile: two marks of the same material would read as two selections. Typing in it searches every page,
model, credential, connection, setting and action right inside the sidebar column without opening a
modal or overhanging into the content panel; its trailing `⌘K` / `Ctrl K` button (or pressing `⌘K` /
`Ctrl K` anywhere, carrying any active sidebar query across) opens the centred global command palette
(`PaletteDialog`). Every group carries a caption that folds it, and entries keep their indent under the
captions.

A page reads the measure of its kind, all centred on the panel's axis:

| Page | Measure |
| --- | --- |
| A workspace of tiles, lists, tables or charts | The frame (`--page-max`); grids gain columns inside it through `auto-fill` tracks or container queries |
| A settings page (Gateway Configuration, Console Settings) | The frame, laid out as a [`Workbench`](../../apps/web/src/shared/components/common/Workbench.tsx): a section rail at its leading edge (`--config-rail`, scaling with the optical tier) and the settings column at the form measure (`--page-form-max`, about 70 body steps) centred beside it. Gateway Configuration stands its card outline in the trailing rail; Console Settings leaves that track empty, so the column holds its place between the two pages |
| A conversation (Agent, Playground) | One lane at the form measure (`.lane` in `Workspace.module.css`). The session bar, messages, run ledger, approvals, drawn answers and composer share its two edges and none breaks out of it; only a line of prose stops earlier, at about 60 body steps, from the same left edge |
| The request list, a dozen columns that each hold a whole value | The wide measure (`is-wide`, `--page-wide-max`, about 135 body steps), still centred; its spare room widens the gaps and the provider column (`requestSpareRoom`) |

A row with its label at one end and its control at the other never spans more than the form
measure, and a form never splits into side-by-side columns of groups, which turns one downward read
into a zigzag. Wide behaviour inside a page comes from container queries rather than new viewport
breakpoints; the shell's own widths stay 900px and 640px (see
[Small screens](#small-screens-keyboard-and-touch)). A page root never sets a width of its own: it
takes a measure modifier on `.terminal-page` (`is-wide`), which its loading frame takes
too, and a logic test holds every page root to that.

## Optical scale

A window 2200px or wider is a desktop screen of about 2K or more at 100% scaling. Its pixels are
smaller than a 1080p monitor's (about 109 against 92 per inch at the usual 27 and 24 inches) and it
is read from arm's length, so the console's reading size reads a step smaller there than on a
laptop or a 1080p screen. That window takes the large optical tier: `LARGE_TIER_QUERY` and
`TEXT_LARGE` in [`typography.ts`](../../apps/web/src/shared/theme/typography.ts), and the one block
under that query in [`index.css`](../../apps/web/src/index.css), which raises the six `--text-*` steps,
the three page measures and the configuration workbench rail (`--config-rail`).

Every step grows by about a thirteenth (the reading size by one pixel) and lands on a whole pixel,
so no glyph renders between two sizes, and each step keeps its rank against its neighbours. The page
measures grow in the body step's proportion, so a line keeps its length in characters and a 2K
screen shows the same page larger rather than a longer one. Controls keep their 32px and 28px
heights: one pixel more text in a 32px control is still the conventional desktop pairing, and every
row, toolbar and title line is built on the 32px line.
A 1920px window keeps the standard tier, because a 1080p monitor's larger pixels already draw the
reading size comfortably.

Everything that draws text follows the tier from the stylesheet. Tailwind's `text-*` steps and the
`--text-*` properties change with it; SVG chart text inherits the `text-caption` of its chart
container rather than naming a size; a canvas label or the code editor reads `textSize` (or
`useTextSize`) when it draws, and the request list, whose columns are counted in characters at the
standard scale, draws its tracks at the tier's ratio while it stores and folds them at the standard
one. Only an exported image keeps the standard `TEXT`, since it is read on another screen.

## Typography

The console ships no typeface. Each role defaults to the platform's own stack, chosen before the
first frame by platform family (`data-font-platform`): Apple's system faces on macOS and Linux,
Segoe UI with Microsoft YaHei on Windows, so a Windows face an office suite installs on a Mac
never draws that Mac's Chinese. An operator may choose a built-in, a family from the deployment's
font library, or a family installed on their own device; the first two are shared through the
`omc_fonts` preference, while a device family stays in that browser, because another device may not
have it (`types/fonts.ts`).

There are two font roles, and **semantic identity — not whether a string contains digits — decides the role**:

- **Interface (`--font-ui`)** for everything the operator reads as UI or human-facing quantities:
  labels, headings, prose, controls, status words, human names, **and** KPI/display figures,
  counts, badges, step numbers, prices, costs, token counts, percentages, latencies, chart ticks,
  dates, timestamps and durations. Whenever digits need vertical column alignment or jitter-free
  live updates, apply `font-variant-numeric: tabular-nums` on the interface face (`tnum`) rather
  than switching to monospace; `time` takes `tabular-nums` globally.
- **Mono (`--font-mono`)** strictly for **code and machine-parsed identifiers** where exact
  character shapes, syntax or copyable tokens matter: `code`, `pre`, `kbd`, `samp`, JSON/YAML/config
  payloads, CLI commands, raw service logs, API keys and masks, request/session/server ids, hashes,
  fingerprints, device codes, model ids, endpoints/URLs/hosts, file names and paths, config keys,
  header names, regex patterns and raw HTTP status codes. Put the role on the element that holds
  the identifier (`<code>`, `.terminal-mono` or `font-mono`), never on a whole `<dd>` container or
  a numeric KPI, counter or date.

The scale has six sizes named by role - `caption` 12, `body` 13, `title` 16, `heading` 20,
`figure` 24, `display` 32, each a little larger on the [large optical tier](#optical-scale) - three weights (400, 500 for a label that must hold beside a value,
600 for titles and figures), three leadings and three trackings; `index.css` documents each step
and `TEXT` in `theme/typography.ts` carries the sizes to canvas painters, the editor and exported
images. A stylesheet names a
step, never a length: the only literal sizes are icon glyphs drawn from a font, marked
`/* glyph */`. A logic test holds every stylesheet and Tailwind class to the scale and the two
roles.

A word that shares a control's line with a glyph - or sits centred inside a compact chip, button
or tab - centres by its cap band, not by its font's ascent and descent. On Windows, Segoe UI and
Segoe UI Variable reserve far more room above the cap line than below the baseline (776 vs 514 of
2048 units), whereas macOS SF Pro is nearly symmetric (507 vs 494); an untrimmed line box looks
centred on macOS yet drops visibly low on Windows. `.glyph-label` trims that half-leading
(`text-box: trim-both cap alphabetic`), landing the word's ink on the control's middle in every
face and script, and defaults to `display: inline-block` inside `@layer components` so it never
silently no-ops on an inline span while utility classes still win. Every shared single-line
primitive (`Button`, `Tag`, `ToggleTag`, `EffortTag`, `StatusLabel`, `GlyphBadge`, `HeaderAction`,
`TabsTrigger`, `ToggleGroupItem`, `AccordionTrigger`, menu and segmented rows, the sidebar rows,
`LineSlot`, `Select`, `Combobox`, `SummaryStrip`, `StatTiles`, `ChartLegend`, `Count`,
`ComposerPicker`) applies this automatically to bare text, fragments and direct label spans so
callers inherit cross-platform alignment without per-site classes; feature-local flex rows pairing
a glyph with text outside those primitives carry `.glyph-label` directly. Where an icon stays
pinned to the first line of text that may wrap (`align-items: flex-start`, or `PanelTitle`'s
`wrap` prop), wrap the icon in `.glyph-lead` (`height: 1lh` fallback, `height: 1cap` under
`@supports (text-box: trim-both cap alphabetic)`) and pair it with an unclipped `.glyph-label`
(no `is-clipped` padding): the icon centres on the first line's cap band across every typeface,
script, line count and optical tier without per-site pixel margins, and `PanelTitle` keeps its
`extra` control centred beside it. A label that clips its
own overflow adds `.is-clipped` (or Tailwind `truncate`), which returns symmetric block padding
(`0.35em`) under `@supports (text-box: trim-both cap alphabetic)` so descenders, CJK glyphs and
stacked accents are never sliced while browsers without `text-box` keep their untrimmed line box
without extra height. Never put `text-box` on a native `<input>`: Chromium clips the internal
editable box at the trimmed edges. Browser acceptance (`auditGlyphAlignment`) verifies these
invariants across every settled route.

## Corners

Every corner in the console takes one of five steps, chosen by the shape's role rather than its
size: `xs` for a mark (meters, chart bars, swatches, carets), `sm` for a shape nested in a
control (tags, badges, inline code, check boxes, a switch's knob or a segmented thumb), `md` for a
control (buttons, icon buttons, fields, selects, rows, tabs, menu entries, brand tiles), `lg` for a
block (menus, popovers and dropdowns, notices, callouts, code, a card inside a card) and `xl` for a
surface (the page panel, cards, tables, dialogs, drawers, toasts, the composer). The control step is
the anchor: everything else is read against the buttons. The values live in `index.css` and
`theme/radius.ts`; a logic test holds the two together and rejects any radius that is not a step.

Nested shapes are concentric: the inner radius is the outer radius less the gap between them. The
steps are spaced so the console's usual gaps land on them - a control 4px inside a block, a thumb
2px inside its track, a control or row 6px inside a surface - so a container that holds a control
near its edge sets its padding to fit the pair instead of inventing a radius. Once the gap is as
wide as the outer radius the two curves no longer read together, and each shape keeps its own
step. A ring drawn around a shape, such as a drop target, adds its offset to the shape's step with
`calc()`.

Only dots are round: status pips, radios, spinners, avatars and step numbers are circles, and a
switch is a dot travelling in its slot, so its knob is a circle and its track a pill (`9999px` is
the stylesheet's spelling of full, `rounded-full` Tailwind's). Nothing else is a pill - not a
badge, a tag, a progress bar or a scroll thumb.

## Edges and elevation

Edges are drawn by soft layered shadows rather than stroked borders, and every edge says how a
thing sits relative to the page. A raised thing (the panel, cards, tables, settings groups, code,
the composer) is a one-pixel ring of the foreground ink with blurred drops below it. A control
standing on its ground (a button, a segmented thumb) is the same material at a control's scale.
A field or a track (an input, a select, a segmented track, a field-shaped trigger) is set into its
ground: an ink wash with the ring drawn inside and its shade at the top edge. The composites in
`index.css` name the depth: `--shadow-edge` for what rests on the page, `--shadow-raised` for a
resting surface under the pointer or in the hand, `--shadow-float` for menus, popovers and toasts,
`--shadow-overlay` for dialogs and sheets, `--shadow-control` for a standing control and
`--shadow-well` for a field or a track. Dark drops carry an inset top highlight, because a dark
shadow on a dark ground cannot carry the edge alone.

An edge has to read at a glance in every palette, so its strength is solved rather than chosen:
`derivePalette` finds, per palette, the share of the foreground that moves the page by a fixed
OKLCH lightness step (`EDGE_STEPS`: edge, lift and the fine ring of controls and fields), and the
drops are cast in the palette's own `--shade`, its hue near black. A fixed share drew light and
low-contrast palettes at half the step of the dark ones; a solved share gives OMC Light, Fog,
Sandstone, Pewter and an operator's own palette the same visible edge. The steps stay
restrained: an edge must read as more than a single line, yet a resting card must not look
lifted off the page. Retune the steps or the drop parts, never one surface's own shadow.

Elevation is a ladder, and every surface stands on one rung of it. The page panel and the cards
on it rest at `--shadow-edge`; a card the reader can press rises to `--shadow-raised` under the
pointer (with the `--hover-inset` fill) and never moves; a group inside a card is a flat wash
(`--surface` or an ink wash) holding white raised items, never a second edge stacked on the first;
menus, popovers, tooltips and toasts float at `--shadow-float`; dialogs and sheets at
`--shadow-overlay`. A card inside a card that also casts a drop reads as a pile, not a hierarchy.
A drawer or dialog is a ground like the page: the sections standing on it are cards with their own
edge, and the rows, switches and readings in one sit on its ground without a frame of their own.

A chosen thing is picked up and lit, never outlined. An outline flattens a shadowed surface into
a drawing of one, and a bright ring reads the same in ink as in the accent. A selected filter
tile, theme card, icon tile or answer option takes `--shadow-selected` (the lift ring at half
again its share, over `--select-drop`) and the `--select-surface` fill: on a dark palette the face
steps one tone toward the light, on a light one the drop gains a firmer contact line. It stays one
rung above its neighbours, so a strip of cards keeps lying on the page; a float-height selection
made the whole strip look airborne. The navigation marks the current page the same way, as a
small tile of the panel's material lifted off the canvas. An open or focused field keeps its well
and takes `--shadow-field-focus`, the select ring inside with a soft neutral halo. The accent ring (`--shadow-focus`) is kept for keyboard focus alone, where it has to
be found at a glance. A semantic state colours the ring in its own tone and keeps the drop:
`0 0 0 1px var(--danger), var(--edge-drop)` for an invalid surface, the warning tone for a
warning. A shape whose rows stack into one card wraps them in a single element that carries the
shadow, since a drop drawn per row bleeds across the seams. Where a container clips its content
(the request list slides inside a clipping slot), the ring is drawn inside the clip instead. Never
put paint containment (`content-visibility: auto`, `contain: paint|strict|content`) on a wrapper
around shadowed cards, and give any scrollable container holding outset-shadowed cards or rows a
compensating bleed gutter (`margin` + matching `padding`) so its overflow clip never slices off the
1px edge ring; both `theme-boot.test.ts` and browser acceptance (`auditShadowClipping`) enforce
this across the console.

A long stream of records (the request list) separates its rows by tone instead of rules: the zebra
bands described under composition and shared controls. Hundreds of ruled rows read as a ledger of
hairlines. A short table of entities keeps its soft row rules.

Strokes remain where a line is the thing being drawn: dividers between rows and columns, the
dashed outline of an empty slot or drop target, a state-coloured button, the edge of a circular
glyph, a colour swatch or flag, and the grid lines of a markdown table. The logic test that guards
the corner scale also rejects a neutral enclosing border outside that list, and another holds the
stylesheet's first-frame edge values to the default palettes' solved ones.

## Brand marks

Connection branding, credential-provider identity and model manufacturer identity answer
separate questions. A connection renamed or assigned custom artwork must not relabel the
protocol it uses or the maker of a model it serves. Use the semantic provider/credential
entry points in [`LobeIcon.tsx`](../../apps/web/src/shared/components/LobeIcon.tsx) and `ModelMark`, not
page-local combinations of preferences, plugin logos and catalog guesses.

[`brandMark.ts`](../../apps/web/src/shared/types/brandMark.ts) owns the shared identity and ordered artwork
resolution; [`useProviderBranding`](../../apps/web/src/shared/hooks/useProviderBranding.ts) resolves
collection-level sources through shared queries and revalidates the sanitized provider
catalog on mount. The DOM renderer and request-image painter consume the same artwork
candidates. Plugin ownership remains authoritative even when its logo is
missing or a registry read fails. Render plugin SVGs only as isolated images, never as
host markup. Plugin-published HTTP(S) logos load in the browser and fall back to catalog
artwork or a neutral mark if unavailable; they do not require server-side network access.
A fetched mark holds its box with the console's first-load placeholder until its bytes
arrive, so a row never flashes an empty chip; artwork already in the browser's cache or
settled earlier in the session appears without one, while still falling back if a later
load fails.
Operations/status glyphs remain in the static icon module, separate from brand identity.

A mark that needs a tile stands on [`BrandTile`](../../apps/web/src/shared/components/common/BrandTile.tsx), whose ground is
`--brand-tile`: the palette's ink washed over whatever is behind the tile. One material covers the
page, a card, a provider's band and a drawer head in both modes — a fixed surface step cannot, since
`--surface` sits above the page in the dark palette and below it in the light one, which left the
tile invisible on light pages. The tile carries no ring: it is a picture, and a second edge inside a
card's own edge reads as clutter. A mark that is also a button is an `IconTileButton`.

A protocol family is not a provider identity. Only an OAuth channel's family names the
provider a connection belongs to, so only that family may resolve a plugin's artwork or
prove plugin ownership; an API-key family such as `codex` is a dialect several unrelated
connections speak, and lending it one plugin's mark would overwrite the operator's own
choice. A name resolved from the provider catalog is likewise provisional until that read
succeeds: a surface may show the withheld rows, but anything durable — an export above
all — has to say the name is unconfirmed instead of saving it.

## Buttons

A button's variant says how much the action weighs, never which page drew it. There are six
weights; a page does not restyle one into another with a class.

| Variant | Use it for | Never for |
| --- | --- | --- |
| `primary` | The one action that finishes the page's, dialog's or drawer's task: Save, Create, Sign in, Add API Connection. At most one per region. | A toggled state, a current page, a second action beside the first |
| `secondary` (default) | Every other labelled action, and the standing tools of a page header or toolbar (`ToolButton`) | Actions repeated on every row |
| `ghost` | Actions that live inside content: a row's actions (`.row-actions` with `row-action-btn` for a glyph), a card head's action, the shell header (`HeaderAction`), menu rows | The page's main action |
| `active` | The on state of a tool that toggles (`aria-pressed`) or a disclosure that is open: a filter panel, line wrap, an expanded restore | Anything that is not a toggle |
| `link` | Navigation or a text-like action inside prose: "Request events ›", "Show all", "Clear filters". A trailing chevron points where it goes. | An action that changes data |
| `dashed` | An empty slot that adds an entry to a list | Any other action |

`filled` is a field-shaped trigger (the time-range button) that sits among selects and must look
like one. `danger` turns any weight into its destructive form: a primary confirmation takes the
solid danger fill, while a resting secondary or row action stays quiet on its normal material
until the pointer, keyboard focus or confirmation popover reaches it. Sizes follow the place, not
the importance: `default` (32px) for page and dialog actions, `sm` (28px) inside rows, card heads
and dense toolbars, `lg` only on the sign-in form. An icon-only action is a `ToolButton`, which
carries the name the glyph cannot.

## Menus

Every menu in the console draws the same row (`.menu-row` in `index.css`), whether it is a
`DropdownMenu` of commands or an `ActionMenu` that folds a toolbar's buttons away on a phone. A
button listed in an `ActionMenu` becomes that row whatever variant it carries on the page: no fill
and no edge at rest, the `--hover` wash under the pointer or the keyboard, a muted 16px glyph
before its name. A row is a target in a list rather than a part of a line, so it stands taller
than a control - 36px, and 44px for a finger - and sits 4px inside the menu's `lg` corner with an
`md` corner of its own. A chosen option or a pressed toggle takes the `--selected-inset` fill at
weight 500; a destructive row takes the danger ink and its wash, and goes last after a separator.
A caption over a group of rows, or a status line closing the menu, is a `.menu-label`.

## Composition and shared controls

Use the shared page, panel, toolbar, field, empty-state, drawer, dialog and
confirmation primitives before creating another page-local version.

An on/off setting is a [`Switch`](../../apps/web/src/shared/components/common/Switch.tsx): on fills the track with
the healthy green, and the side the knob sits on states the value without the colour. A lone
switch stays beside its setting's name at every width; a phone does not drop it under the
description.

The language picker ([`LanguageSelect`](../../apps/web/src/shared/components/common/LanguageSelect.tsx)) is a globe and the language's own name (its endonym), never a flag: a flag
names a country, and the console's languages are not countries. Flags are kept for currencies,
where the issuer is the fact.

A [`Tag`](../../apps/web/src/shared/components/common/Tag.tsx) has one geometry everywhere: 22px high (20px
small), `--radius-sm`, weight 500, a tint of its tone with a rim of the same tone drawn inside.
Anything else shaped like a chip - a count, a prefix, a badge on a row - takes the small tag's
height, radius and rim rather than its own.

A state is a [`StatusLabel`](../../apps/web/src/shared/components/common/StatusLabel.tsx): a round pip in the
semantic tone before a word, on the chip's line height (22px, 20px small) so a row never moves
when a state changes form. It has two forms, chosen by what the state belongs to:

| The state of | Form | Reads as |
| --- | --- | --- |
| A thing that lives on: a component, credential, provider, plugin, key, configuration, quota or validation | Text (the default) | Pip and word on the surface's own ground; healthy and neutral in `--fg-2` with only the pip in colour, a warning, failure or pending action in the tone's ink (`STATUS_INK_SHARE`) |
| An event that happened once: a request, an audit event, a backup job, a warmup run | `variant="chip"`, only in that event list's result column and in the event's own drawer head | Pip and word on a soft semantic wash, weight 500, no rim (neutral takes a foreground wash and a `--muted` pip) |

The chip exists so a reader can scan a column of outcomes for the exceptions; anywhere else it is
one more box competing with the content. A state the page already says in a value or a sentence
(a newer version drawn in the accent beside an update button) needs no label at all. A dialog
(`AppModal`) holds one task that ends where the reader started; on a phone it is a
bottom sheet. A drawer shows or edits one record beside the page; on a desktop its
leading edge drags to resize it and a click restores the opening width. Its opening width
is one of three steps by role: `narrow` for a short form or filter, `medium` for a record's
detail, `wide` for an editor, a log or long text. `narrow` is also the floor a drag can reach. The width is a
browser-local preference (`localStorage`, adopting any legacy SQLite value once) per `widthKey`, so panels that show the same kind of thing share one within the browser.
A drawer opened from a list pages through it (`AppDrawer`'s `pager`, built by `recordPager`), in the
order on screen, keeps the tab in hand, asks about an unsaved draft first, and returns focus to the
record it ended on (`record`, the key its row carries). The drawer's head is the record itself: its mark, name, verdict and what tells it
apart, never the name of the drawer. Keep semantic HTML, labels,
focus management and accessible names when adapting a library component. Number fields
use [`NumberInput`](../../apps/web/src/shared/components/common/NumberInput.tsx): once it holds the
caret, the wheel steps the field by its own step and bounds. A value never changes for a
pointer that merely crosses the control, so a wheel scrolls the page it was meant for.

A setting is one row, [`SettingRow`](../../apps/web/src/shared/components/common/SettingRow.tsx): its
name at the leading edge, its control at the trailing one, both on one line. Every kind of value
takes the same row, and rows are read straight down; a settings page has no grid of stacked fields,
which turns one downward read into a zigzag. A control is as wide as its value needs
(`controlWidth`: `fit`, `short`, `medium`, `long`), so controls of one kind share both edges down the
page and a duration never sits in a box made for a URL. A unit stands inside its box. An editor with
entries of its own takes the row's full width once it holds one. In a narrow card `medium` and
`long` controls drop under their name, and a `fit` one does when the two no longer share a line.
What a setting stands at, where its control does not show it, is the row's `value`: quiet text beside
the control, on the row's own line, so a reading that comes or changes never moves the rows under it.
Validation errors and active warnings stand under the name.
Rows belong to a [`SettingsGroup`](../../apps/web/src/shared/components/common/SettingsGroup.tsx): a
caption on the page's ground and one enclosure that holds nothing but rows. The caption takes no
subtitle: what it and the rows cannot say is its `hint`, and a section with one group shows no caption
under the heading that already names it. A field that turns others on is the first row, and they
unfold beneath it; while it is off they stay folded unless one of them holds an unsaved edit or an
error. Payload rules are multi-field forms: each category opens independently, with a count when populated.
Each rule keeps its own model, parameters and actions together on a separate surface.

A section holds what one reader comes for. A provider with a page of settings is a section of its own
in the rail, under its own mark in the rail's ink, and the rest share one.

Settings that are saved together say what is waiting. An unsaved edit is marked on its own row beside
an undo that puts back that setting alone, and on the group and section it is in; the docked bar
counts the edits, lists each with what it replaces, leads to it and holds the only Save. Short forms
in dialogs and drawers keep stacked labels through `Field`.

Console Settings has no Save: what is chosen on the page applies at once. A setting that is more than one
value - a list, or a form stored as a whole - keeps its row, says there where it stands and is edited
in a dialog ([`DialogSettingRow`](../../apps/web/src/features/settings/components/DialogSettingRow.tsx)),
so no half-finished draft waits on a page of live controls. Two opposite options are a switch named
for what it turns on, not a picker with a sentence in each half.

Put the primary action where the task finishes. Destructive actions need an explicit
confirmation that names the affected resource. Preserve edits during background
refreshes; distinguish Apply/Save from Cancel and from viewing current server state.
A disabled or pending action should not move surrounding controls.

Nothing a state brings in moves what is already on screen. A reset or clear-filters control
arrives at the end of its row, and the search beside it has a small flex basis so it gives the
room back instead of wrapping the row. A selection docks as the floating
[`SelectionBar`](../../apps/web/src/shared/components/common/SelectionBar.tsx) over the foot of the list it acts
on; on a phone it is one line, with the actions as glyphs. A list carries no checkboxes until a
choice starts, from the toolbar's select tool or a row menu's Select; while it lasts a plain click
picks, and clearing the selection ends it. The checkbox column opens from no width on
`--select-reveal` while the columns after it glide over, and its checkboxes stay mounted and grow
in with it (`.select-reveal`), so starting or ending a choice never jumps the rows. A long, wide
list tells its rows apart by bands on every other row, never by rules. Bands run edge to edge and
are tone alone, with no edge or shadow. The first row is always the opposite of the column names:
on a dark ground the bands are a breath of ink from the second row; on a light ground the rows
alternate between a soft white and a breath of ink from the first, and neither is the page's own
ground, so the list reads as one material. The bands never change under the pointer: a row says
it opens through its own way in (the chevron brightens and leans toward the drawer), and while
choosing, through its checkbox's edge. The open record is a full-width face tinted with the
accent.

A record's name renames in place ([`InlineName`](../../apps/web/src/shared/components/common/InlineName.tsx)).
The rename glyph is the last thing on the name's line and shows while the row is hovered or the
glyph has focus; it keeps its width while hidden. The field takes the name's own place and type,
selects the whole name, saves on Enter or on leaving, and restores it on Escape. Where nothing can
hover, the row's menu carries the rename.

The shell header's Refresh all re-reads every open view. A page adds its own
[`RefreshButton`](../../apps/web/src/shared/components/common/RefreshButton.tsx) only for work that re-read
cannot do: pulling records from CPA, fetching quota, a model catalogue or exchange rates
upstream, or reloading a log tail. A page that only refetches its own queries does not get one.

A catalogue of hundreds or thousands of names ([Model Square](../../apps/web/src/features/modelSquare/ModelList.tsx))
is a list of single lines on one column grid, not a grid of cards: a figure is compared by running an
eye down its column. It has no frame, bands or rules; alignment holds a row together, a wash follows
the pointer, and headings part the groups. The column names stand once, over the docked heading, and
each group's heading arrives under them as the last one is pushed away. A column earns its place by
telling rows apart: a fact most rows share belongs in the filter and the details. What a row repeats
from the row above it - one model under a second name - steps back to the hint ink rather than being
hidden, so the eye reads each model once. The groups stand beside the list as a rail that keeps every
entry in place while a search empties it, and becomes a strip above the list where a container query
finds no room for a column. Only the rows near the viewport are mounted; since every row has one
height, a group's place is arithmetic and its heading sticks by CSS alone. Such a row carries no
handler, no hidden glyph and no clip it may not need, because each is paid for on every scrolled frame.

Where several things of one kind serve a row, such as the connections behind a model, they stand in
its column as their marks side by side: one alone also says its name, and past four the last place
counts the rest. The order is the same on every row, so two rows compare at a glance, and the
column's card names each mark. What a row leaves out because it would earn no column, like the
output limit and the reasoning efforts, is on its name's card. Only what answers a request is
listed: a connection that is switched off leaves the row at once, wherever it was switched.

A table is one dataset with one set of column semantics. On phones, use the shared
labelled-row representation, not a separately maintained mobile dataset. Preserve
ordering, values, action reachability and empty/loading states in either presentation.

A list the operator arranges by hand uses
[`RowReorder`](../../apps/web/src/shared/components/common/RowReorder.tsx); the dashboard grid and the
routing board use the same drag library for their own layouts. Only a handle starts a
drag. On a wide screen it stays hidden along the row's leading edge until the pointer
reaches that edge, so it takes no column. On a phone it sits inline with the row's
controls. Rows sort live, without dimming, and travel only along the list. The drop
keeps the order on screen until the stored preference arrives. A focused handle moves
its row with the arrow keys. A grid of [entity cards](#entity-cards) takes the same component
with `layout="grid"`: a card travels anywhere inside the grid, never past its edges, and its
focused handle steps it one place earlier or later with any arrow key. A display order is
presentation only: routing priority and weight belong to the routing board. A new list takes
[`useSortableList`](../../apps/web/src/shared/hooks/useSortableList.ts) rather than its own preference
wiring: a grouped order document when its keys are stable, such as credential file names, or a
rank document of its own when they carry a provider's positional id, which the server re-keys
with the other provider overlays when a delete or move shifts later entries.

## Entity cards

A grid of records of one kind (installed plugins, the plugin store, any catalogue the operator
browses) draws every record on one anatomy,
[`EntityCard`](../../apps/web/src/shared/components/common/EntityCard.tsx), whatever state the record is in.
An installed card and an available one differ in what their slots hold, never in where the slots
are, so the grid scans across as well as down.

| Part | Holds | Never |
| --- | --- | --- |
| Head | The mark tile, the name and one secondary line (`MetaLine`: version, author), cut to one line rather than folded. Its trailing corner holds at most one labelled action that moves the record forward (Install, Update); every other tool there is a glyph (`ToolButton`: settings, then the overflow menu) | A row of badges on the name line; a second labelled action, which squeezes the name |
| Body | The description, clamped to a few lines (a tooltip completes it), then a quiet line of facts and a row of small tags for origin, capabilities and categories, on the card's own ground | An inset panel, wash or second edge: a card inside a card |
| Foot | The record's state on the leading side (`StatusLabel`, or origin and state tags), and its switch, with a pending action on it such as an available update beside the switch, or its outbound links on the trailing side | A rule above it; spacing sets it apart |

Places are fixed so the reader learns them once: the switch is always bottom right, the menu
always top right, the state always bottom left. A card is not pressable as a whole, so it keeps
its resting edge under the pointer and lifts only while it is in the hand. The credential card is
the exception: pressing it opens the credential, as pressing its row does, so it answers the
pointer. A featured section may draw its cards larger, never with a different anatomy.

The card is a summary, and its drawer is the next layer: the drawer's head states the record's
identity once, and the sections below it hold only what the card does not. Managing a record
opens its drawer where the reader stands, whichever grid the card is in, rather than sending the
reader to another page to open it there.

## Record signals

A record that many subsystems report on, such as an OAuth credential, gathers conditions from all
of them: its account, the gateway, its quota, its renewal, its bindings, its schedules. They are
sorted by what they ask of the reader, not by where they came from, and each kind has one form and
one place on every view of the record:

| Kind | Answers | Form |
| --- | --- | --- |
| Verdict | Does it serve? | One `StatusLabel` with a few quiet words under it for why, or until when. There is exactly one, and a healthy record says so too. When something can be done about it, pressing it opens what explains it and the button that puts it right |
| Notice | What else needs a look? | A glyph and words. One that waits for the operator takes the warning ink and comes first; one that passes by itself (a scheduled retry, a cooldown running out) takes a clock and the quiet ink. The first speaks for the record, `+n` counts the rest, and pressing it lists them all, each with its explanation and its fix |
| Feature | What is set up on it? | A neutral glyph mark (`GlyphBadge`, `PriorityBadge`) in a fixed order; what is off, paused or not yet set up is fainter. A mark keeps its own glyph, and never takes a tone, appears or moves because something went wrong |
| Reading | How much is left? | The meters. Numbers that cannot be trusted right now (stale, failed, switched off) step back as a whole |

A condition is told once. What the verdict states is not a notice as well, and a feature in trouble
keeps its neutral mark while the notice says what is wrong in words. The account's own message and
its appeal link explain the verdict, whatever it is, so they are its cause and its way out rather
than a notice beside it — except on runtime-only credentials, whose verdict carries no state and
whose account message appears as an `account-message` notice. A spent model group leaves the record
serving, so it is a notice that passes when its window resets, not the verdict (unless peer-pool
capacity is unknown, in which case the verdict keeps the partial-exhaustion warning). A record that
is switched off stays quiet: it drops operational notices (readings, cooldowns, warmup, SIWC,
renewal retries) and keeps only its state, why it is off, and any structural file conflict; its
drawer still shows every subsystem in full.

The state is drawn on two edges, in the row and in every list of its conditions alike: each line's
mark (the verdict's pip, each notice's glyph) stands centred in one lane at the edge, and each
line's words, the cause's included, start after it. The marks read as one column under the pip,
and the words as another.

Notices do not move a record between the health verdicts, which count only whether records serve.
They are found by name instead: the workspace's filter lists the ones in scope with their counts.

For credentials this is decided in one pure module,
[`credentialFacts.ts`](../../apps/web/src/features/oauth/credentialFacts.ts), and drawn by
[`CredentialSignals.tsx`](../../apps/web/src/features/oauth/CredentialSignals.tsx) for the list, the
cards, the phone and the drawer alike. Something new to report about a credential is one more
entry among the notices, which also puts it in the filter, or one more mark; it never takes a new
place on the row or a form of its own.

## Interface copy

Copy is design, and less is more. Assume the interface is implicit: an operator should grasp what
a control does from its label, its options, its unit, its placeholder, and the group it sits in.
A self-explanatory control is always better than an explained one. Cut wordy, repetitive or
lecturing prose; keep what remains direct, concise and natural.

Three roles govern whether a control or section carries explanatory text and where it lives —
consistently across the whole console (every page, drawer, modal, form, and settings panel):

| Role | Where it belongs | Rule |
| --- | --- | --- |
| **Implicit (default)** | Ordinary controls whose label, options, placeholder or unit already name the behaviour | Carry no description or hint. |
| **On-demand hint (`InfoHint`)** | Any specific or complex field or subsection explanation: protocol mechanics, precedence, scope, trigger rules, env overrides, syntax or caveats | Keep the layout clean and attach the explanation to an [`InfoHint`](../../apps/web/src/shared/components/common/InfoHint.tsx) icon button beside the label or heading via the shared primitives (`SettingRow`'s `hint`, `Field`'s `hint`, or `SectionHeading`'s `hint`, backed by `Tooltip isTapReadable`). Mouse, keyboard focus and touch tap all reach it. On searchable configuration pages, a field whose hint matches the active search query (while its label does not) temporarily reveals that hint inline so the match explains itself. |
| **Inline visible** | Group summaries, live state and active hazards | Keep group-level one-line orientation on `SectionHeading`'s `description`, live values or interactive links on the row (`SettingRow`'s `description`, `Field`'s `extra`), and active warnings, validation errors or destructive consequences visibly inline (`Notice`, `.is-warn` caption, `Field`'s `error`, or confirmation copy) — never tucked inside a tooltip. |

Write every tier in one quiet, consistent voice: state what the setting changes, accepts or
affects directly, without filler openers ("Set…", "Control…"), label restatements, defensive
negations or empty-fallback enumerations. Give genuinely complex backend mechanics clear, explicit
explanations inside `InfoHint` rather than vague glosses. Per-locale casing, punctuation and
phrasing rules live in [`STYLE.md`](../../apps/web/src/shared/i18n/STYLE.md).

## Information expression

Facts about one thing are structured by layout, not by punctuation. The middle dot (`·`) is not a
separator in this console: a run of values strung on dots has no hierarchy, wraps mid-fact and
reads as one undifferentiated line. Pick the structure the content already has:

| Content | Use |
| --- | --- |
| Short facts side by side (size and line count, provider and priority, requests and failures) | [`MetaLine`](../../apps/web/src/shared/components/common/MetaLine.tsx): space between facts, each wraps whole; a figure that matters takes `<b>`, a failure its tone |
| A label with its value | [`FactList`](../../apps/web/src/shared/components/common/FactList.tsx) in a panel, label/value rows in a tooltip |
| A name and the thing it qualifies (an instant and its countdown, a channel, an id behind a name) | Parentheses through a catalog sentence: `09/30 01:05 (4h left)`, `Channel multiplier (relay)` |
| Clauses of one description | A sentence: `joinPhrases` in [`utils/format.ts`](../../apps/web/src/shared/utils/format.ts) uses the locale's comma |
| A machine error | `formatErrorCode`: `invalid_grant (HTTP 400): max_tokens` |
| An action on a target, as an accessible name | `common.action_on`: `Move earlier: Playground` |
| A title and its secondary line | Two elements with two inks, never one joined string |
| Several active filters | Separate chips (`FilterDisclosure` takes a list) |

A detail view says each fact once. A drawer or dialog does not repeat what its head already
states: a provenance fact the head lacks (a licence, a recorded homepage) joins the head's
`MetaLine`, and a section exists only for facts found nowhere else on it. A control's fallback is
said once, by its placeholder or by the control's own default state, never again in a line under
it.

A field's static explanation goes on `Field`'s `hint` (`InfoHint` beside the label); dynamic live
status or interactive links, when [Interface copy](#interface-copy) calls for them, go under the
control through `Field`'s `extra`. Catalog sentences follow the same rule:
write the relation in words or parentheses instead of `A · B`. Data that arrives joined from
upstream (Antigravity's stored group label) is parsed in one named helper and shown as its parts.
`pnpm check:feedback` refuses a middle dot in `.ts`, `.tsx` and `.css` files under `apps/web/src/`.

## Tooltips

A tooltip answers a reader who stopped on something and wants what the page cannot show in place —
or what would clutter the resting layout if printed under every control. It never replaces a clear
label or a visible warning.

A tooltip earns its place when it:

- names an icon-only control (the `aria-label` alone does not reach a sighted pointer user);
- holds an on-demand explanation on an [`InfoHint`](../../apps/web/src/shared/components/common/InfoHint.tsx) icon button beside a specific setting (`isTapReadable`), keeping the layout quiet while leaving non-obvious behaviour one hover, focus or tap away;
- says why a control is disabled;
- completes text the layout truncates (`data-tip-overflow`, shown only while it is cut off);
- gives the exact figure behind a rounded one, or the instant behind a relative time;
- reads a data mark that has no text of its own: a heatmap cell, a sparkline block, a chart point.

It does not repeat visible text, restate what the control's label already says ("click to
filter", "click to select"), carry content the reader needs to complete a task, or hold an action.
Two exceptions. A stacked-column readout pinned by a tap stays open for reading, and its rows
choose the series they name, because a finger cannot hit a segment a few pixels tall; on a plot too
narrow to hold it beside a column, the readout docks above the plot, or below it when the screen
has no room above, so it never covers the columns. And a reading that is longer than one hint may
become a browsing card: a provider with several credentials reads one at a time, turned with the
wheel, the arrow buttons or the keyboard, and one control fixes the credential the tag beside it
reports. A browsing card is a control surface (`Tooltip isInteractive`), so the pointer may rest on
it: the gap between trigger and card keeps the hint open long enough to cross, and it closes once
the pointer has left the card unless the keyboard is working in it. Because it holds controls, it is
a named non-modal dialog rather than a tooltip, and its ends join the trigger's place in the tab
order: Shift+Tab on its first control returns to the trigger, Tab on its last continues after it.
The delegated layers and `Tooltip` refuse to open a plain hint whose text equals the trigger's own
visible text, so an exact count beside a count already printed in full stays quiet on its own.

One phrase goes in `title` (or `data-tip`). More than one fact is a card: a heading, label/value
rows and quiet notes, drawn by `TooltipReadout` in
[`components/ui/tooltip.tsx`](../../apps/web/src/shared/components/ui/tooltip.tsx). Every route takes the same
card shape (`TipCard` in [`tipCard.ts`](../../apps/web/src/shared/components/common/tipCard.ts)):

- `Tooltip card={...}` for a React trigger;
- `{...tipCard(...)}` on any element for the document-level `data-tip` layer;
- `{...requestTipCard(...)}` inside the virtualised request list;
- `ChartTooltipContent` / `TooltipReadout` directly for charts and heatmaps.

A row may carry more than words where the page already draws the fact another way: `mark` puts a
connection's or a maker's artwork ahead of its name, and `efforts` draws reasoning efforts as the tags
they are elsewhere.

Every hint, a single phrase or a card, is hoverable, dismissible and persistent, as WCAG 2.1
SC 1.4.13 requires: it takes pointer events, so the reader can rest on it and select or copy what
it says; it keeps a `TOOLTIP_HOVER_GRACE_MS` fallback exit grace after the pointer has left both
the trigger and the hint, while `Tooltip`, `DelegatedTooltipLayer` and `RequestTooltipLayer` also
track a trigger-to-popup hover corridor that extends the grace while the pointer continues moving
toward the popup (up to the `MAX_CORRIDOR_TRANSIT_MS` limit). During that bounded transit, `Tooltip`
and `DelegatedTooltipLayer` coordinate through the shared tooltip group to defer competing sibling
triggers, whereas `RequestTooltipLayer` defers switches locally between its own request cells
without registering corridor protection in the shared group; Escape closes any open hint (and
cancels a pending deferred handoff) without the pointer moving; and a press outside both closes it. A press on the hint selects its text rather than dismissing it, and does
not count as the trigger losing focus. A readout that follows the pointer opts out of pointer
events, so it never blocks the marks beneath it; it answers Escape from wherever focus is, and a
finger pins the reading it wants to keep (`StackedColumns`).

In a card the labels sit in the secondary ink and the values right-aligned and tabular; a value may
take a tone (`up`/`down` for a change, `warn`/`danger` for a degraded or failing reading) and how a
figure was derived goes in `notes`, under a hairline. Never build a tooltip by joining strings with
separators or by stacking ad-hoc `<div>` lines.

## Feedback and loading

- Toasts describe events: a completed save, a failed operation, a copied value. They sit at the top
  centre (up to three visible), hug compact single-line confirmations, stay for a uniform 4s (6s
  with an action; persistent only for per-target reports, active work, or explicit diagnostics),
  and pause while hovered, keyboard-focused, swiped, or while the tab is hidden.
- Inline notices describe persistent state: unavailable data or required configuration.
- Field validation belongs beside the field. Do not repeat the same failure in a toast,
  banner and dialog.
- Initial absence can use a skeleton. Refreshing existing data should retain the data
  and its geometry, with a local activity indicator.
- A route declares its loading archetype via `loadingBody` in `ROUTE_DESCRIPTORS`
  (`routePreload.ts`), and `PAGE_SKELETON_REGISTRY` in `PageLoading.tsx` renders it
  consistently across shell boot (`ShellLoading.tsx`) and lazy route chunks (`AppLayout.tsx`).
  A page's first read keeps its real head and draws that same body, so the shell frame,
  download frame, first-read frame, and content land in one place.
- A progress estimate is not elapsed-time truth. Do not invent a time remaining or an
  exact accessibility percentage for work whose total cannot be measured. The global
  loading bar (`DataProgress`) runs along the shell's top edge, matching sign-in and shell
  boot without cutting through the borderless header or the inset panel's rounded corners.

Prefer concise, actionable copy. Secondary text explains what the user can do or what
a value means, not internal version history or defensive disclaimers. A record the server
names by a code - an audit action, a category - reads as a sentence in every locale; a raw
identifier among translated rows is a missing catalog entry, and a logic test compares the
server's audit actions with the catalog. Instants are shown in the console's time zone and
format, never as a raw ISO string.

## Motion and lifecycle

Motion explains a state transition; it must not delay the action it describes. Keep
transitions short and interruptible, preserving semantic values and focus while visual
readouts settle. Do not animate every item on a large mount or duplicate scroll ownership.
The console's motion is brisk: it answers the hand at once and is finished before anyone
waits for it, critically damped rather than bouncy.

Elements React renders animate with Motion through [`apps/web/src/shared/motion`](../../apps/web/src/shared/motion/index.tsx)
only: its named springs, its reduced-motion policy and its `MotionScope`, which keeps the
library in the consuming route's lazy chunk. Give `animate` a target whose identity is
stable across renders; a fresh object reads as a new target and fights a running exit.
A height fold animates a wrapper with no padding or border and the visible box sits inside it:
Motion measures `auto` in the state it is heading for, so padding folding alongside would stall
the motion short of its end and snap the rest.

Charts are the exception. A chart's marks are hundreds of SVG nodes, so a new dataset is rendered
once inside an element-scoped view transition
([`useChartMorph`](../../apps/web/src/shared/charts/useChartMorph.ts)) that cross-fades the chart on the
compositor, and the chart library's own tween stays off. Where motion is reduced the new data simply
lands, and so does a cross-fade where scoped transitions are missing.

Stacked columns over time are the console's own drawing
([`StackedColumns`](../../apps/web/src/shared/charts/StackedColumns.tsx)) rather than a library's, because they
are read by running along them. The column under the pointer, a finger or the arrow keys is picked
up onto the selected plate at once while the others step back - their colour mixed toward the
ground, never faded - and one readout glides beside it on the `answer` spring. A pointer on a segment
reads that series: the rest of its column steps back too, its row leads the readout and a click
chooses it; the arrow keys reach the same with up and down. Empty plot above the columns reads
nothing under a cursor. A finger reads the whole column band under it at any height and pins that
reading; the readout's rows then choose a series. A chosen series stays lit in every column while
another is read. A share too thin to
draw apart from its neighbours is left out of the drawing, never out of the readout. A new drawing eases each segment to
its new height a beat after its left neighbour, and the first one grows out of the baseline once it
is on screen, so a poll, a regrouping or a series picked out of the stack reads as the same columns
changing. A drawing with more segments than a frame can move lands at once.

The request list is the other exception. Its rows are virtualized and placed by transforms the list
owns, so a record arriving at the live edge is carried in by the list itself
([`RequestVirtualList`](../../apps/web/src/features/usage/components/RequestVirtualList.tsx)): the drawn rows glide
from where they stood on an additive Web Animations transform, the arrival fades in, and both run on
`MOTION_ARRIVAL` under the console's reduced-motion policy. Each record keeps its band as it moves, so
an arrival above the records on screen turns no tone over; only a record landing mid-list turns over
the ones below it, which keeps the stripes alternating.

A list that a search or a status filter narrows animates through the same layer
([`motion/filter.tsx`](../../apps/web/src/shared/motion/filter.tsx)): what remains glides to the place the shorter
list gives it, and what starts to match fades in where it now belongs, as one move. A row the filter
drops leaves at once - holding it for a fade before the rest close up reads as a pause, and the
operator is already typing again by the end of it. Only a change that keeps something is drawn as a
move; another page or another provider's rows replace the list and arrive as they are.

The list itself owns how much is on screen, because a filter that mounts hundreds of rows is slow
however it is drawn: pages that can grow paginate or draw only the rows near the viewport, and the plugin store keeps a shelf of each
registry with the rest one deliberate, interruptible click away. A list long enough that moving it
would cost more than a frame is drawn in its new shape at once, so a large catalogue answers with
the row it was searched for rather than with motion.
Library overlays (drawers, dialogs, menus) keep the CSS motion tokens in `index.css`.
So does an arrival with no state to interrupt: a page frame, a list's first paint and the docked
selection bar settle in once on mount through one keyframe each, switched off under reduced motion.

A spring belongs to the hand: a dragged card landing, a check mark the reader just set, a
gallery leaning under the pointer. Its overshoot is a nudge felt rather than watched. Anything
that arrives on its own - a finished step, an outcome, a status - settles in on `--ease-out`
without an overshoot. A card under the pointer rises in shadow and never travels.
A route settles in rather than swapping: every page change, including a return to a cached
observability page, fades the route's view in over a 6px rise (`route-enter` on `.route-transition`,
owned by the shell rather than by each page, so a lazy route's skeleton handing over to the page is
not a second entrance), a list or table arriving inside a page that is already standing only fades, and
a standalone loading placeholder waits 120ms before it shows so a fast answer never flashes a
skeleton, whereas active loading handovers skip the delay and synchronize their breathing phase
across phases. A card the
reader chooses presses in by `--press-scale` (0.99) under the pointer and settles into its
selected state on `--select-transition` (`--motion-base`, `--ease-out`): felt, not watched, with
no spring.

Honor reduced motion and visibility changes. Reduced motion is one console setting (OMC
Settings, defaulting to the system's), published as `data-reduced-motion` on the root; a
stylesheet keys on that attribute and never asks `prefers-reduced-motion` directly, which would
keep animating after the operator switched motion off in the console. A logic test enforces it. Timers, observers, animation frames,
subscriptions and native listeners belong to a disposable lifetime. Background or
unmounted views must not continue doing presentation work. Test behavior in the lowest
credible layer; browser timing is useful only where the browser engine is the subject.

## Small screens, keyboard and touch

Design for content first, including a 390px-wide phone, dynamic viewport height and
safe-area insets. Avoid page-level horizontal overflow.

A control keeps one height on every pointer: 32px, 28px at `sm`. A coarse pointer gets its larger
hit area from an inset `::before`, never from a taller control, so a select, a segmented control, a
field and a switch on one row stay aligned on a phone. Only items inside an open menu or sheet
grow for a finger.

The console has two breakpoints and they mean different things (`useIsNarrowViewport`,
`useIsPhoneViewport`). At 900px the shell changes shape: the sidebar becomes a sheet and the
header names the page. At 640px the device is a phone, and a list stops being a table. Between
them a page has no sidebar but still draws its desktop content, so a rule that follows the
shell's shape - a toolbar that must stack, a bar placed beside the sidebar - uses 900px, and only
a rule about the content itself uses 640px. Check that band at 768px. A wide table there scrolls
inside its own card; a frame that clips its content must not sit on the element that scrolls.

A segmented filter of four or more segments becomes two rows of two on a phone, so every segment
keeps its label on one line at one height instead of wrapping to a different number of lines.

A strip that scrolls sideways with its scrollbar hidden - filter segments, a rail folded into a
strip, section tabs - takes the shared `scroll-fade-x` class, which fades the edge that has more behind it. A
clipped label with no such cue reads as broken, not as more to see. Dialogs and drawers must keep
the current action and focused field reachable when the keyboard appears. Opening a
list must not raise the keyboard over it: a select the reader can type into uses
[`SearchSelect`](../../apps/web/src/shared/components/common/SearchSelect.tsx), which becomes a
bottom sheet on narrow screens.

Use visible labels, keyboard navigation, clear focus indicators and appropriate hit
areas. Do not make hover the only route to information or an action. A control inside a
field that holds state the reader cannot otherwise change, such as revealing a secret, is in the
tab order; one that repeats what the keyboard already does in the field, such as clearing it,
may stay out of it. Never nest one interactive role in another: a tile that toggles a checkbox
is that checkbox's `<label>`, not a `role="button"` around it. When a submission fails because
of what was typed, the field carries `aria-invalid` as well as the notice above the form. A field keeps the
console's reading size on a phone; iOS's zoom into a focused small field is stopped by
`maximum-scale=1`, which the console adds on iOS alone, where pinch zoom survives it. A phone layout must retain
the same information and capabilities as the desktop layout.

A field a hand types into with an input method composes before it commits: pinyin, kana or an
accented letter is drawn as a draft that may become different text. The field draws that draft and
commits only the finished text to the page, so a half-typed romanisation never filters a list or
redraws the field under the hand.

## Keyboard and commands

Keys are a faster way to what the page already offers, never the only way. They are bound through
[`shared/keyboard`](../../apps/web/src/shared/keyboard/shortcuts.ts), which decides once when a key
belongs to the console: a bare key acts only while nothing is being typed and no overlay is open, a
key with a modifier acts anywhere, and a key an input method is composing with never counts.
The palette opens over a page, never over a drawer or a dialog: a command would leave the page from
under a draft whose own way out asks first.

| Key | Does |
| --- | --- |
| `⌘K` / `Ctrl K` | Opens the command palette |
| `/` | Puts the caret in the page's search |
| `J`, `K` | Next and previous record, in a list and in the drawer it opens (`[`, `]` and `Alt` with the arrows page a drawer too) |
| `Enter` | Opens the record the keys are on |
| `C` | Copies the call name of the model the keys are on |
| `⌘S` / `Ctrl S` | Saves the configuration draft |

A shortcut is printed with [`Kbd`](../../apps/web/src/shared/components/common/Kbd.tsx) where its action
is named: in the tooltip of the button that does the same. The shell binds the record keys once; a list takes
them by spreading `recordProps` on its rows, and a `DataTable` row that opens something already has
them.

The sidebar's search field searches the full command index right inside the expanded rail — pages,
models, credentials, connections, settings and actions — with compact two-line rows for entities that
carry YAML paths or provider details. Pressing `⌘K` / `Ctrl K` anywhere or activating the results
footer's open-palette button opens the centred global command palette (`PaletteDialog`) with full
single-row width and carries over any query typed in the sidebar field. The trailing shortcut button
(shown while the field is empty), the collapsed-rail icon and the top-bar icon under 900px open the
palette without a query.

The [command palette](../../apps/web/src/features/command/CommandPalette.tsx) finds pages, CPA settings,
the console's own settings, credentials, connections, models and actions by name, in the console's language, in English and by YAML path.
It holds no destination of its own. Every result is an address: `/config?field=`, `/omc-settings#`,
`/oauth-management?credential=`, `/api-connections?provider=` and `/model-square?model=` open one record, and
the parameter is consumed as it is used. An address names a credential or a connection by its `auth_index`, never by an
account, a file name or a place in a list, which another record can take. A new kind of record joins the palette by gaining such an address first.

## Finishing a UI change

Inspect light and dark modes, a narrow viewport, keyboard flow, loading/error/empty
states and reduced motion where affected. Use [Testing](testing.md) to choose checks.
If a pictured user-facing page changed, [`.github/workflows/readme-screenshots.yml`](../../.github/workflows/readme-screenshots.yml)
refreshes README screenshots on a daily schedule or manual dispatch (or you can run
`pnpm build && pnpm readme:screenshots` locally when previewing changes before merge);
screenshots are presentation assets, not a test of exact pixels. Do not duplicate this
guide in component comments or feature documents.
