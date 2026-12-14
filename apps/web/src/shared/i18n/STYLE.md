# Style

How a sentence in a catalog reads. These rules describe the copy that is already there, so a
reviewer can tell a mistake from a choice — and so a new sentence looks like the ones beside it.

## Voice

Second person, addressed to the operator who runs the deployment. The console says what a screen
does and what a control changes; it does not congratulate, apologise, or explain itself.

- `en`: Title Case for navigation entries (`nav.*`), page titles, and references to named console
  pages; sentence case for labels, section headings, tooltips, buttons, and prose, with no trailing
  period except in a full sentence that explains a consequence.
- `zh`: full-width punctuation (`，。：；（）`) and Chinese curly double quotes (`“...”`, never
  corner brackets `「...」`), with a single ASCII space between CJK characters and inline Latin
  words or numbers (no extra space adjacent to full-width punctuation). Omit redundant parenthetical
  English glosses (`轮询`, not `轮询 (Round Robin)`), and use full-width `（...）` whenever a
  config key or parenthetical note accompanies Chinese text.
- `zh-Hant`: Hong Kong Traditional Chinese (軟件, 網絡, 帳戶, 金鑰) with full-width punctuation
  (`，。：；（）`) and corner brackets (`「...」`, never curly double quotes `“...”`). See
  `GLOSSARY.md` for settled terms.
- `ms`: Title Case for navigation entries (`nav.*`), page titles, and references to named console
  pages; sentence case for labels, section headings, tooltips, buttons, and prose, with Latin
  punctuation and standard Malaysian spelling (the catalog writes `tetapan`, not `setelan`). Keep
  literal config, header, and JSON/YAML keys untranslated (`from-protocol`, `headers`, `tools`,
  `temperature`).
- `vi`: sentence case throughout (following standard Vietnamese orthography), Latin punctuation,
  and full diacritics. Product, protocol and contract names stay in English (API key, token, model,
  plugin, upstream); `GLOSSARY.md` lists the settled terms.
- `ru`: sentence case throughout with the first word of a `nav.*` entry or page title capitalised,
  Russian typographic quotes (`«...»`), and the ё/e distinction left to convention (the catalog
  writes `ещё` and `она` as they read). Product, protocol and contract names stay as the operator
  reads them (API key, OAuth, SSE, MCP); `GLOSSARY.md` lists the settled terms.

## What a sentence may contain

- **A placeholder, a unit, or a proper noun.** Nothing else that is not words: an id, a JSON field
  name, or a raw HTTP status in the middle of a sentence belongs in a code span beside it, not in
  the sentence.
- **The same placeholders as the source sentence, exactly once each.** `pnpm check-i18n` compares
  the sets; a translation that drops `{n}` silently loses the number.
- **An ICU plural only where the language inflects.** English and Malay take `one`/`other`; Chinese
  and Vietnamese take `other` alone, because they have no plural form. Russian takes
  `one`/`few`/`many` (`1 ключ`, `2 ключа`, `5 ключей`) and `Intl.PluralRules` picks the branch.
  Every plural keeps `other`.
- **No leading or trailing whitespace**, and no double space. The layout owns spacing.
- **No middle dot (`\u00b7`) between parts.** A catalog sentence relates its parts in words, a
  comma or parentheses: `第 {page} 页，共 {n} 条记录`, `Auto ({model})`, `缓存写入（5 分钟）`. Two facts
  that are not one phrase are two catalog entries the layout sets apart (`MetaLine`, a tooltip
  card). `pnpm check:feedback` refuses the dot in catalogs too.

## Names of things

A surface is named once and keeps that name: the same word for the page title, the menu entry, the
breadcrumb and the empty state. `GLOSSARY.md` is where the name for a concept is decided; this file
is only about how a sentence around it is written.

### Capitalization contract (`en` & `ms`)

- **Navigation entries & page titles use Title Case.** Every sidebar group/item (`nav.*`, excluding
  non-navigation status strings like `nav.update_available`) and every route's `PageHeader` title
  uses Title Case in both `en` and `ms` (e.g. `Key Management` / `Pengurusan Kunci`, `OAuth Management`
  / `Pengurusan OAuth`, `Audit Trail` / `Jejak Audit`, `Plugin Store` / `Kedai Pemalam`). Minor
  connectors (`and`, `of`, `in`, `for`, `dan`, `di`, `ke`, `yang`) stay lowercase unless first;
  acronyms and brand names (`API`, `OAuth`, `OMC`, `CPA`, `GitHub`) keep their canonical casing.
- **Sidebar, breadcrumb, and page heading must agree.** Never write Title Case in the sidebar and
  sentence case in the page heading (or vice versa). When a page has its own `*.title` key instead
  of reusing `nav.*`, it must match the corresponding `nav.*` casing and wording.
- **Cross-references keep the page's canonical name.** Buttons, hints, and empty states that refer
  to a console page by name preserve its Title Case name inside an otherwise sentence-case phrase
  (e.g. `Open Key Management`, `Go to OAuth Management`, `Buka Pengurusan Kunci`,
  `Semak Pengurusan Kunci.`).
- **Ordinary UI chrome stays in sentence case.** Form labels, tooltips, buttons, empty states,
  status text, and sibling section headings on a page use sentence case (never mix Title Case and
  sentence case across sibling sections on the same screen).
- **Automated gate.** `pnpm check-i18n` enforces Title Case on `nav.*` and registered page-title
  keys in `en` and `ms`, as well as nav-to-page-title parity across every locale.

## Errors

An error sentence says what happened and, where the operator can act, what to do. It never shows a
stack, an exception type, or an upstream's English body as the sentence — those are quoted
underneath, in a code frame. A refused action names the rule it broke:

> 该备份来自更早的版本，无法直接恢复。

rather than "操作失败".

## Length

Copy is design, and less is more. Assume an implicit UI: an operator should understand a control
from its label, options, placeholder, unit, and surrounding group without a sentence beneath it.

A label has one line. When a sentence does not fit in a control, the answer is a shorter sentence,
not a wider control: the mobile console renders the same catalog. When a specific console setting
needs an explanation, attach it to an `InfoHint` icon button beside the label instead of printing
inline prose underneath; a tooltip never repeats the control's own label or explains how to press
it ("点击以筛选"). See `docs/dev/design.md`, Interface copy and Tooltips.

## Subtitles, hints, and secondary copy (Captions)

Secondary copy (on-demand `InfoHint` tooltips, backend field subtitles, group descriptions, table
footers) exists to help the operator act with clarity and confidence. It is a quiet support to the
interface, not a legal disclaimer, an architecture manual, or an agent safety cushion.

### Where secondary copy belongs

- **Field- and section-level explanations (every surface across the console — OMC Settings, CPA Configuration, plugin settings, drawers, modals, and forms):** Default to **no description**. When a control or subsection has non-obvious scope, protocol mechanics, precedence, trigger rules, syntax constraints, or caveats, move the explanation onto an `InfoHint` icon button beside the label or heading via the shared primitives (`SettingRow`'s `hint`, `Field`'s `hint`, or `SectionHeading`'s `hint`) rather than printing inline prose underneath. On searchable configuration pages, reveal a matched hint inline only while the active search query hits that hint rather than the label.
- **Inline visible copy:** Reserve inline text strictly for (1) one-line group orientation on `SectionHeading`'s `description`, (2) dynamic live values/state (`SettingRow`'s `description`, `Field`'s `extra` for live state or interactive links), and (3) active warnings, validation errors, or destructive consequences (`Notice`, active `.is-warn` text, `Field`'s `error`, or confirmation copy) — never hide hazards inside tooltips.

### Unified style invariants

1. **Direct, natural phrasing.** Lead with what the setting changes, accepts, or affects. Avoid
   mechanical filler openers ("设置…", "控制…", "配置…", "Sets…", "Controls…", "Configure…") when
   a direct phrase reads more cleanly, and write naturally in each language rather than translating
   word for word.
2. **Consistent punctuation and casing.**
   - Ordinary labels, group headings, and single-clause captions/subtitles carry **no trailing
     period** across all locales (`en`, `ms`, `vi`, `ru`, `zh`, `zh-Hant`).
   - Full multi-clause sentences explaining a consequence, warning, notice, or confirmation keep
     standard sentence-ending punctuation (`。` in Chinese, `.` in Latin and Cyrillic scripts), consistently
     across all locales for the same catalog key.
   - `en` and `ms` use sentence case for all field labels, buttons, dialog/drawer headings, table
     headers, and group headings (Title Case is reserved for `nav.*`, page titles, and explicit
     references to named console pages).
   - `pnpm check-i18n` enforces glossary spellings, `zh`/`zh-Hant` quote style and CJK full-width
     parentheses, cross-locale sentence-ending punctuation parity, and `nav.*`/page-title casing.
3. **User necessity over agent defense.** State what the field does, what format it accepts, or
   what its immediate effect is. Never write defensive disclaimers ("并非解除所有限制",
   "请谨慎操作以免造成不可挽回的损失"), passive-aggressive warnings, or historical gateway version
   lectures. Enforce version incompatibilities via API/feature detection or graceful validation.
4. **Concise precision on complex rules.** When a real hazard or intricate backend rule exists
   (data deletion, override precedence, crash durability, restart required, non-obvious sentinel
   values), explain it clearly and explicitly in 1–2 calm, tight sentences — never sacrifice
   clarity on complex settings just to shave a word.
5. **Typographic budget & visual rhythm.**
   - A short caption or `InfoHint` should typically be 1 concise clause or sentence (maximum 2
     short sentences for genuinely complex backend mechanics).
   - Secondary copy must never dominate vertical height or outweigh the control itself.
6. **No negative preemption or fallback enumeration.**
   - Do not write what something is *not* ("不是xxx") unless users regularly and dangerously mistake
     it for something destructive. State positive ownership directly ("CPA 运行时文件路径" rather
     than "不是 Oh My CPA 的路径").
   - Do not enumerate obvious empty/default fallback states ("为空时xxx，为xx时xxx", "0 为默认").
     Let placeholders, control defaults, and unit labels carry ordinary fallbacks. When a sentinel
     value carries non-obvious semantics (e.g. `0` meaning "keep for the life of the session"
     rather than "zero days"), state that specific meaning concisely.
7. **Omission beats redundancy.** If the label, placeholder, unit, or options already explain the
   setting (e.g. "端口", "TLS 证书路径", "调试模式", "启用连接池", "TPS 计算方式" beside
   "包含首字延迟 / 排除首字延迟"), omit both subtitle and hint entirely.

### Bad vs Good Examples

- **Bad (Defensive & bloated):**
  > 以逗号或换行分隔模型 ID。非空列表会替代提供商禁用规则（包括 *）。清空列表将恢复继承当前提供商规则，并非解除所有限制。此优先级要求 CPA v8.0.33 或更高版本；依赖凭据覆盖前请先升级旧网关。
- **Good (Direct & actionable):**
  > 以逗号或换行分隔模型 ID；非空列表会替代提供商禁用规则（包括 *），清空列表将恢复继承当前提供商规则。

- **Bad (Defensive "不是xxx" & internal filesystem trivia):**
  > CPA运行环境中的文件路径，不是Oh My CPA的路径；留空使用<auth-dir>/kv.db。
- **Good (State positive identity; placeholder shows default):**
  > CPA 运行时文件路径 *(Placeholder: `<auth-dir>/kv.db`)*

- **Bad (Verbose "为空时xxx，为xx时xxx" & redundant command):**
  > 允许提供转发客户端 IP 请求头的代理 IP 或 CIDR；为空时不信任转发头。修改后需重启
- **Good (Calm statement of capability with required action):**
  > 允许提供客户端真实 IP 请求头的代理 IP 或 CIDR（重启网关生效）

- **Bad (Redundant caption restating label):**
  > 端口 — 服务监听的 TCP 端口号
- **Good (Self-explanatory label, omit subtitle):**
  > 端口 *(No subtitle needed)*

- **Bad (Anxious disclaimers):**
  > 注意：此操作具有较高风险，可能导致已有的鉴权配置失效并影响线上业务，请确保已做好配置备份后再行修改。
- **Good (Calm statement of consequence):**
  > 修改后立即生效，现有连接将使用新配置重新鉴权。

