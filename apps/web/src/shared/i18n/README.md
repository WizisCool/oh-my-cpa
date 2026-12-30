# Translating the console

The console's copy lives in `apps/web/src/shared/i18n/locales/`, one file per product area per language.
Adding or changing a sentence is a text edit across every registered locale file for that area —
no TypeScript knowledge and no build step beyond the checks below.

```
locales/
  zh/<area>.ts        the source: its ids are the message ids
  <id>/<area>.ts      each registered translation, typed against zh/<area>.ts
```

## Changing a sentence

1. Find the id. `grep -rn "the sentence" apps/web/src/shared/i18n/locales/zh` names the file and the id, and
   `grep -rn "id.you.found" apps/web/src --include=*.tsx` shows where it is rendered.
2. Edit the value in every registered language file of that area (see `LANGUAGES` in
   `language.ts`), keeping the id.
3. Run `pnpm check-i18n`.

What the gate decides without a reader: every language defines every id, no id is defined twice,
placeholders match the source, braces and ICU plural forms are well formed, a Chinese catalog
contains no character from the other script, every id is referenced by some source file, every
registered Agent capability has copy, and the spellings `GLOSSARY.md` has settled are the ones in
use. What it cannot decide is whether a sentence reads well — that is `STYLE.md` and a reviewer.

## Adding a sentence

1. Add the id and the Simplified Chinese sentence to the area file that holds its siblings — a
   prefix can span files (`af.*` lives in `authFiles.ts`, `pg.*` in `agent.ts`), so place an id
   beside the ones it belongs with rather than guessing from its prefix.
2. Add the same id to the same area file under every other registered locale directory in
   `locales/`.
3. Run `pnpm check-i18n` and `pnpm type-check`. Every translation file is typed against the source
   file (`satisfies Translation<typeof source>`), so a missing id is a compile error at the file
   where it is missing.
4. Write it where it is rendered with `t('your.id')`. The key is a `MessageKey`, so a typo does not
   compile.

## Translating a language you are not a native reader of

Say so. A translation contributed without a native review is welcome and useful, but the pull
request must not claim the review happened: mark the sentences that need one in the description,
and if a term is uncertain add it to the "Under review" table in `GLOSSARY.md` rather than picking a
word silently. Copy that is machine-drafted and committed as reviewed is worse than copy that says
it is open: the next reader has no way to find it.

## Copy chosen at runtime

Not every id is a literal. A server reports a category, a permission class, a warmup reason, and
the console has a sentence for the ones it knows:

- `prefixedKey('audit.cat.', category)` and `messageKey(id)` answer a `MessageKey` or `undefined`;
- `translateOr(t, id, fallback)` renders the fallback when the console has no sentence.

A new value the server starts reporting therefore needs a new catalog entry under the same prefix,
and until then it reads as itself rather than as a lookup key. `AGENT_CAPABILITIES`-style
completeness — a reference list the server publishes — is checked by `pnpm check-i18n` for Agent
capabilities; other families are not, so adding the sentence is part of the server change.

## Adding a language

1. Add a row to `apps/web/src/shared/i18n/language.ts`, including its `dir: 'ltr' | 'rtl'`. The registry is the only place a language is listed;
   the compiler then names what else must learn about it, and Go tests in `internal/config` and
   `internal/agent` fail until `OMCPA_DEFAULT_LANGUAGE` (`ConsoleLanguages`) and Agent prompt
   language names (`LANGUAGES`) accept the new id. `matchBrowserLanguage` in the same file decides
   which `Accept-Language` tags read it, so a language whose script or region varies must be taught
   there too.
2. Add its catalog under `locales/<id>/`, one file per source area, each typed against `zh/`.
3. Register its direct or deferred loader in `resources.ts`; deferred catalogs under
   `locales/<id>/` are split into named chunks automatically by `apps/web/vite.config.ts`.
4. Add the language's `Intl` locale to `LANGUAGES`; dates, message counts and picker exonyms follow
   it. Counting numbers in tables and charts do not — `apps/web/src/shared/types/tokenDisplay.ts` groups them
   the same way in every language, for the reason `GLOSSARY.md` gives.

## Direction and bidirectional content

`LanguageOption.dir` is the default direction of each language; never infer it from a language id.
Console Settings offers a two-option Direction control below Language. An explicit choice overrides
the active language's default in this browser only, stored per language in `omc-directions` alongside
the browser-owned `omc-lang` choice. Missing, stale or malformed values use the registry default.
`I18nProvider` resolves the effective direction once and exposes `direction` and `setDirection`
through `useI18n`; `setDirection(undefined)` clears the current language's override. No server
preference or demo sandbox mutation is involved, and blocked storage leaves the live choice usable.
`I18nProvider` writes the rendered language's `lang` and `dir` together before paint.
While a deferred switch loads, the previous language and direction remain active; an initial
load failure renders the bundled fallback without replacing the reader's saved choice.
`ConsoleDirectionProvider` supplies the context's same effective direction to Base UI, including portals
and directional keyboard navigation. Keep new overlays under this provider.

Use logical spacing, alignment, borders and insets for reading-order layout. Keep physical
coordinates for SVG/canvas drawings, pointer geometry and selection-thumb offsets; charts that
mirror their horizontal axes in RTL (sparklines, stacked columns, Trends time-series charts and
Traffic Flow Sankey) adapt axis orientation, coordinates and keyboard navigation while preserving
the underlying chronological data order, whereas the 2D/3D token heatmap stage stays LTR. Sheets
accept `start`/`end`; panel resize handles resolve these logical edges before passing physical
coordinates to the drag engine. Mirror only opted-in directional icons and horizontal fill bars
with `rtl-mirror`, never brands or status marks.

Keep exact technical values LTR and isolated on the value element (`<bdi dir="ltr">`,
`<code>`, `.terminal-mono`, or `font-mono`), not on the surrounding translated row.
Code, Monaco, secret/URL fields and machine tokens retain their original values: never insert
Unicode directional controls into data to repair presentation. Free-form conversation prose uses
`dir="auto"`; numerical formatting is independent of layout direction.

Persian (`fa`, `fa-IR`) is registered with `dir: 'rtl'` and can be overridden to LTR per browser in
Console Settings. Prose ICU counts use Persian digits; supplied values retain their formatting and
technical readings use Latin digits. Dates use the Gregorian calendar and the configured time zone.
Currency units and billing periods do not change with the language. An installed Vazirmatn font is
preferred in the system UI stack when available.

The i18n component tests exercise registry defaults, browser overrides, document synchronization,
direction provider propagation, portals and keyboard interactions without a fake production locale
or a runtime test setting. Built-artifact acceptance changes the real Direction setting, verifies
switching and reload persistence, and visits representative routes in desktop/phone viewports and
both themes. Future RTL catalogs opt in by setting `dir: 'rtl'` on their registry row, then follow
the normal catalog-loading and locale-verification workflow above.

## Files

| File | What it holds |
| --- | --- |
| `catalog.ts` | `MessageKey`, `Catalog`, `Translation`, `TFunc`, and the helpers that answer a key or `undefined` |
| `format.ts` | Placeholder filling and ICU plural selection, in the reading language's rules |
| `language.ts` | The registry: id, endonym, trigger code, `Intl` locale, direction, exonym/search helpers, and the rule that picks the language a visit starts in |
| `resources.ts` | Which catalog each language loads, and whether it is deferred |
| `index.tsx` | The provider that resolves and stores a reading language, the translator, and the `hasMessage`/`messageKey`/`translateOr` helpers |
| `GLOSSARY.md` | The word for each concept, and the variants the gate refuses |
| `STYLE.md` | How a sentence reads |
