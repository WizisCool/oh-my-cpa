# Style

How a sentence in a catalog reads. These rules describe the copy that is already there, so a
reviewer can tell a mistake from a choice — and so a new sentence looks like the ones beside it.

## Voice

Second person, addressed to the operator who runs the deployment. The console says what a screen
does and what a control changes; it does not congratulate, apologise, or explain itself.

- `en`: consistent US English spelling (`color`, `itemized`, `summarized`, `containerized`,
  `authorize`, `behavior`, `customize`), Title Case for navigation entries (`nav.*`), page titles,
  and references to named console pages; sentence case for labels, section headings, tooltips,
  buttons, and prose, with no trailing period except in a full sentence that explains a consequence.
  Avoid courtesy filler: prompts read `Enter an API key first`, not `Please enter…`, and completion
  toasts read `Logs cleared`, not `Logs cleared successfully`.
- `zh`: full-width punctuation (`，。：；（）`, including `：` in compact filter chips and key-value
  labels) and Chinese curly double quotes (`“...”`, never straight `"` or corner brackets `「...」`),
  with a single ASCII space between CJK characters and inline Latin words or numbers (no extra space
  adjacent to full-width punctuation). Address the operator as `你` (never `您`), write `Token`
  (singular, capitalized; never `Tokens`, keeping lowercase `tokens` only as a rate unit such as
  `$ / 1M tokens`), write console concepts in Chinese (`管理密钥`, `认证文件`, `请求 ID`, `掩码`),
  prefer active voice over translationese passives (`插件不会加载`, not `插件不会被加载`), use
  typographic ellipsis `…` instead of `...`, omit redundant parenthetical English glosses (`轮询`,
  not `轮询 (Round Robin)`), and use full-width `（...）` whenever a config key or parenthetical
  note accompanies Chinese text.
- `zh-Hant`: Hong Kong Traditional Chinese (`軟件`, `網絡`, `帳戶`, `金鑰`, `供應商`, `憑證`,
  `控制台`, `客戶端`, `會話`, `參數`, `協議`, `請求標頭`, `串流`, `稽核`, `智能體`, `資料`,
  `前綴`, `綁定`, `回呼`, `套用`, `自訂`, `進階`, `點擊`, `調試`, `伺服器端`) with full-width
  punctuation (`，。：；（）`) and corner brackets (`「...」`, never curly double quotes `“...”`).
  Use `窗口` for time, quota, and context windows (`配額窗口`, `統計窗口`) and reserve `視窗` for
  on-screen GUI popups (`授權視窗`). Watch for Taiwan/Mainland conversion artifacts (`通過` not
  `透過` for "passed", `並入庫` not `併入庫`, `分區` not `分割槽`, `客戶端` not `用戶端`, `會話`
  not `工作階段`, `參數` not `引數`). See `GLOSSARY.md` for settled terms.
- `ms`: Title Case for navigation entries (`nav.*`), page titles, and references to named console
  pages; sentence case for labels, section headings, tooltips, buttons, and prose, with Latin
  punctuation and standard Malaysian spelling (`tetapan`, not `setelan`; `kelayakan`, `gerbang`,
  `klien`, `pelayar`, `huluan`, `pemberat`, `pemasangan`, `penyejukan`). Keep literal config,
  header, query parameter, and JSON/YAML keys untranslated (`from-protocol`, `headers`, `tools`,
  `temperature`, `state`, `code`, `usage-statistics-enabled`).
- `vi`: sentence case throughout (following standard Vietnamese orthography with modern tone
  placement: `khóa`, `ủy quyền`), Latin punctuation, and full diacritics. Product, protocol and
  contract names stay in English (`API key`, `token`, `model`, `plugin`, `upstream`, `cache`,
  `endpoint`, `request`, `Runtime`); `GLOSSARY.md` lists the settled terms.
- `ru`: sentence case throughout with the first word of a `nav.*` entry or page title capitalized,
  Russian typographic quotes (`«...»`), and the ё/e distinction left to convention (the catalog
  writes `ещё` and `она` as they read). Keep literal YAML values (`5m`, `1h`, `proactive`, `lazy`),
  product names, and protocol acronyms untranslated (`OAuth`, `SSE`, `MCP`, `WAL`); `GLOSSARY.md`
  lists the settled terms.
- `fa`: Write concise, professional Persian addressed to the operator. Use Persian `ی` and `ک`,
  standard punctuation and zero-width non-joiners where required (`مدل‌ها`, `می‌شود`). Keep
  product names, identifiers, configuration literals and protocol acronyms unchanged. Use Persian
  digits for quantities in natural prose where the formatter owns the number; keep technical
  metrics, identifiers and machine-readable values in their existing Latin-digit format. Dates
  retain the Gregorian calendar and the configured time zone. See `GLOSSARY.md` for terminology.
  Translations require review by a native Persian reader.

  Translate the feature and action, not an isolated word. Write natural Persian familiar to Iranian
  developers and operators; prefer clarity over literal equivalence and retain established technical
  terms when helpful. Navigation names stay short and descriptive, and buttons name their actual
  action. Preserve distinctions between technical concepts, review occurrences in context rather
  than replacing globally, and use the glossary consistently across pages. Preserve placeholders,
  ICU expressions and formatting contracts. Technical metrics retain Latin digits and K/M/B/T;
  prose counts may use Persian digits. Keep TPM/RPM terminology, Gregorian dates, the configured
  time zone, currency units and formatting, model names and API identifiers unchanged.

  | Avoid | Prefer |
  | --- | --- |
  | بینش‌ها | تحلیل مصرف |
  | روندها (the Trends page name) | پایش عملکرد |
  | تصویر شطرنجی | تصویر پیکسلی |
  | نرخ اصابت کش | نرخ استفاده از کش |
  | پنجره زمینه | ظرفیت کانتکست |
  | دفتر قیمت | فهرست قیمت |
  | ارسال بازگشت | ارسال |

  The alternative «نرخ هیت کش» is understandable, but the approved interface term is
  «نرخ استفاده از کش»; do not mix them for the same metric.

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
top bar, the empty state, and every cross-reference (`操练场正在处理…`, `open Request Records`).
Name what the operator sees rather than how the code stores it (`统计窗口：{n} 分钟` for the
dashboard's whole range, `SIWC 绑定` rather than `SIWC 分区`, `协议类型` / `Protocol` rather than
`协议驱动` / `Driver / protocol`). `GLOSSARY.md` is where the name for a concept is decided; this
file is only about how a sentence around it is written.

### Capitalization contract (`en` & `ms`)

- **Navigation entries & page titles use Title Case.** Every sidebar group/item (`nav.*`, excluding
  non-navigation status strings like `nav.update_available`) and every route's `PageHeader` title
  uses Title Case in both `en` and `ms` (e.g. `Key Management` / `Pengurusan Kunci`, `OAuth Management`
  / `Pengurusan OAuth`, `Audit Trail` / `Jejak Audit`, `Plugin Store` / `Kedai Pemalam`). Minor
  connectors (`and`, `of`, `in`, `for`, `dan`, `di`, `ke`, `yang`) stay lowercase unless first;
  acronyms and brand names (`API`, `OAuth`, `OMC`, `CPA`, `GitHub`) keep their canonical casing.
- **Sidebar, top bar, and page heading must agree.** Never write Title Case in the sidebar and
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
  keys in `en` and `ms`, as well as nav-to-page-title parity across every locale (including
  `nav.usage_events` and `events.title`: `Request Records` / `请求记录`).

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
   - `pnpm check-i18n` enforces glossary spellings, `zh`/`zh-Hant` quote style, CJK full-width
     parentheses and full-width `，；：？！` in Chinese prose, cross-locale sentence-ending
     punctuation parity, and `nav.*`/page-title casing.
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

### Anti-patterns to avoid

1. **Leaked internal storage or implementation terms.** Name what the operator configures or reads,
   not internal data structures (`统计窗口` for the full dashboard span and `interval` for chart
   time buckets, never `桶宽` / `bucket`; `SIWC 绑定` / `SIWC binding`, not `SIWC 分区` /
   `SIWC partition`; `协议类型` / `Protocol`, not `协议驱动` / `Driver / protocol`; `掩码` / `Mask`,
   not `遮罩` / `打码`).
2. **Translating literal contract tokens.** Never translate YAML/JSON keys, enum values, or OAuth
   query parameter names (`usage-statistics-enabled`, `state`, `code`, `5m`, `1h`, `proactive`,
   `lazy`) into target-language prose or localized units.
3. **Conflating distinct domain concepts.** Keep separate terms where the code models separate
   entities: Community Ranking's reporting management panel (`管理端` / `Panel`, e.g. Oh-My-CPA,
   Keeper) vs API caller clients (`客户端` / `Client`); OpenRouter's unpinned `~vendor/...-latest`
   `floating alias` (`浮动别名`) vs user-configured CPA model aliases; the noun `reset credit`
   (`重置积分`) vs the verb action `Reset quota` (`重置额度`); Markdown release-note images
   (`图片链接` / `Ссылка на изображение` / `Liên kết hình ảnh`) vs Docker container images
   (`镜像` / `образ` / `image`).
4. **Word-order, part-of-speech, and false-friend calques.** Verify how each key renders before
   translating: action buttons take imperatives (`Set` → `Đặt` / `Задать`, not `Đã đặt` / `Задано`);
   Malay noun phrases stay head-initial (`Parameter permintaan`, `Cari tetapan`, `Menyemak sesi`,
   never `Minta parameter`, `Tetapan carian`, `Sesi menyemak`), use non-human demonstratives instead
   of `mereka` for requests/filters, and avoid false friends (`berharga` = valuable, `pemandu` =
   driver, `baldi` = water bucket, `negeri` = state/province, `kiri` = left direction, `pengundian`
   = voting, `diduakan` = polygamy, `diputuskan` = decided instead of circuit-broken
   `diputus litar`, `panik` = emotional fear instead of software crash `ranap`); Vietnamese keeps
   `Runtime` rather than `Thời gian chạy` (execution duration); Russian avoids false friends
   (`обхват` = girth, `Здорово` = cool, `Редуцированный` = chemically reduced) and keeps gender
   agreement across `{action}` interpolations.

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

