# Working on Oh My CPA

OMC adds user-owned identity, organization, management and usage observability to
CLIProxyAPI (CPA). CPA executes credentials and proxies model requests. OMC is a
single-replica Go application, embedded React SPA and SQLite WAL database.

`CLAUDE.md` is a symlink to this file; always edit `AGENTS.md`.

## Progressive context loading

Start with this file and the task's source files. Read only the guide relevant to your task:

| Task | Read |
| --- | --- |
| Domain terminology | [Domain language](docs/dev/domain-language.md) |
| Architecture or security boundaries | [Architecture](docs/dev/architecture.md) |
| Local setup and contribution | [Contributing](CONTRIBUTING.md) |
| Testing pyramid, commands or CI | [Testing](docs/dev/testing.md) |
| UI, layout or interaction primitives | [Design](docs/dev/design.md) |
| CPA integration or configuration writes | [CPA contract](docs/cpa-v8-compat.md) |
| Pricing or request cost | [Pricing](docs/pricing.md) |
| Agent tools or MCP | [Capabilities](docs/agent-capabilities.md) |
| Installation, updates or operations | [Install](docs/install.md), [Operations](docs/operations.md) |
| Database backup, recovery or encryption keys | [SQLite runbook](docs/ops/sqlite-operations.md) |
| Release packaging and signing | [Releasing](docs/dev/releasing.md) |
| Public Cloudflare demo | [Demo operations](docs/ops/cloudflare-demo.md) |
| Documentation site and organization | [Docs index](docs/README.md) |

Do not read every guide before editing. Executable code owns field lists, defaults,
schemas and design-token values; documentation explains system boundaries, rationale
and operator procedures.

---

## Judgment and autonomy

- Before adding complexity for a speculative or highly improbable race condition or security edge case, explain the specific failure mode, its likelihood, and the complexity cost to the user and obtain their approval. Never silently expand scope for theoretical robustness.
- Act immediately when you have sufficient information. Ask questions only when the answer would change your actions and cannot be resolved from the request, the codebase, or a reasonable reversible default. When making an assumption, state it explicitly.
- When facing distinct approaches with a significant trade-off, recommend one with a brief rationale. Mention alternatives only when the trade-offs are genuinely close.
- Drive work through to a verified final result. Do not stop at a plan, and do not hand back steps you can complete yourself.
- When a step does not require user input, keep going. Combine progress updates with your next action in the same message; never end a turn with a status-only update.
- Watch for XY problems: when a request specifies a particular solution, check whether it truly serves the underlying goal. If it looks like a workaround for a different issue, point out the likely root goal and a more direct path before building the requested workaround. When the specified solution is sound, build it directly.
- For complex plans, mentally trace the entire plan to its final state before executing, then re-examine the initial premises with that hindsight (Pólya's "looking back"). Viewing the whole trajectory often reveals a much simpler or better path that was not obvious at the start — such as a refactoring that makes most of the plan unnecessary, or a problem that does not need to exist at all. Surface such findings before executing the original plan.
- Solve the requested problem completely. Mention related edge issues, but do not fix them unprompted. If a proper fix goes substantially beyond the expected scope of the request or requires hard-to-reverse changes (such as data migrations or breaking API changes), explain before implementing.
- When an approach fails to converge (makes no progress), change how you gather evidence (narrow to a minimal reproduction, add instrumentation, verify untested assumptions) instead of blindly trying variations. If blocked on something only the user can resolve, state what you tried and what you need.

## Engineering standards

- Treat the project's existing architecture, conventions, and toolchain as the default baseline, not an absolute constraint. Match local naming and idioms in modified code. When project documentation (`AGENTS.md`, architecture guides) disagrees with legacy implementation details, follow the direction in the documentation.
- Do not extend patterns you recommend deprecating. When an existing design becomes an obstacle (redundant layers, useless abstractions, duplicated mechanisms), point it out and propose a simpler model — after first understanding why it existed.
- Simplification within the scope of your change is part of the job: prefer deletion over addition. Broader structural refactorings follow the scope rules above.
- Change conventions thoroughly as a single deliberate migration; never quietly introduce a second way of doing things beside the existing one. A half-finished migration is worse than either convention alone.
- Build only for clear, immediate needs (YAGNI). Do not introduce abstraction layers, configuration knobs, extension points, or premature generality without a current requirement.
- Duplication is cheaper than the wrong abstraction: extract an abstraction on the third occurrence, not the first (Rule of Three). When in doubt, choose the simplest design that passes the tests and expresses intent (Beck's rules of simple design).
- Prefer readable, explicit code over clever abstractions. Comments explain non-obvious intent, constraints, or trade-offs — never restate what the code does.
- When fixing a bug, add a regression test when the cost is low and confirm that the test fails without the fix. For new features, write targeted tests for the change; use test-first when it helps clarify the design.
- Before declaring coding work complete, run relevant tests as well as all available builds, linters, and type checks. If any check could not be run, explicitly state which one and why.
- Prefer code, type definitions, test cases, and adjacent comments over standalone documentation. Add or expand documentation files only when information cannot live next to the code or when explicitly requested.

---

## Architecture & non-negotiable boundaries

- **Backend layered structure**:
  - `cmd/oh-my-cpa/`: CLI entrypoints (`serve`, `updater`, `mcp`, `database`).
  - `internal/api/`: HTTP transport, auth/CSRF middleware, handwritten DTO projections, SSE streaming, and `swaggo` Swagger 2.0 annotations.
  - `internal/operations/`: Shared business mutations (validation, revision checks, write gates, backups, readback) consumed by both HTTP handlers and Agent/MCP capabilities.
  - `internal/capability/`, `internal/agent/`, `internal/mcpbridge/`: Capability registry, Agent loop/persistence, and MCP transport adapters.
  - `internal/cpa/`: Gateway v8 management client, lossless YAML patching (`configyaml`), credential discovery.
  - `internal/repository/`: Single-writer SQLite WAL persistence, forward-only migrations (`internal/repository/migrations/`), encrypted fields and backups.
  - `internal/ingest/`, `internal/usage/`, `internal/pricing/`, `internal/quota/`: Usage ingestion, token accounting, versioned price book, and quota observation/warmup.
- **JavaScript workspaces (`apps/` + `packages/`)**:
  - `apps/web/`: The React console (Vite, Vitest) whose build syncs into `internal/web/dist`.
  - `apps/site/`: The Cloudflare Workers Assets public site; its Fumadocs app lives in `apps/site/docs/`.
  - `packages/config/`: Shared `tsconfig` presets and the Vitest pool preset, consumed by path rather than by package name.
- **Frontend structure (`apps/web/src/`)**:
  - `features/`: One directory per product domain (`dashboard`, `usage`, `oauth`, `quota`, `insights`, `trends`, `ranking`, `agent`, `config`, `plugins`, `system`, …). Each holds its route page, the components only it uses, and its logic.
  - `shared/`: Everything more than one feature consumes — `components/ui/` (headless `shadcn/ui` primitives backed by `@base-ui/react`), `components/common/` & `components/feedback/` (shared console primitives: `AppModal`, `ConfirmAction`, `NumberInput`, `SearchSelect`, `RowReorder`, `RefreshButton`, `Notice`, `useToast`, …), `api/`, `hooks/`, `keyboard/`, `types/`, `theme/`, `i18n/`, `charts/`, `motion/`, `assets/` and `utils/`.
  - `generated/`: Machine-generated catalogs; regenerate them, never hand-edit.
  - Always reuse a shared primitive before building a page-local control, and put a new domain helper in the feature that owns it rather than in `shared/`.
  - The typed HTTP client is `shared/api/client.ts`; domain models and pure derivations live in `shared/types/` when shared, in the feature otherwise. Multi-locale catalogs are registered in `shared/i18n/language.ts`.
- **Security & data invariants**:
  - Never expose raw keys, OAuth tokens or auth files in ordinary DTOs, logs, preferences or browser storage. Caller keys use masks and keyed-HMAC identities, never masks as join keys. CPA's management key is the one deliberate exception: the console mirrors it into the CPAMC-compatible browser storage that plugin pages written for CPAMC read, and puts it nowhere else.
  - Sensitive operations fail closed when their required audit record cannot be written.
  - CPA configuration writes serialize, check revisions, name changed paths, and save a restorable encrypted pre-write backup before mutating upstream state.
  - Availability probes authenticate without popping usage records.
  - One replica per SQLite data directory. Migrations are strictly forward-only; never edit applied migration files. Price versions and audit logs are append-only.
  - Only the updater container holds the Docker socket; the console stays socket-free, read-only and unprivileged. OMC updates verify Ed25519-signed manifests and pull by digest.
  - The production SPA is embedded into the Go binary (`internal/web`). Both root (`/`) and configured `OMCPA_BASE_PATH` must work.
- **Public site (`omc.junze.dev`)**:
  - `apps/site/`: Cloudflare Workers Assets configuration (`oh-my-cpa-site`) assembling `/` and `/zh/` (`landing/render.mjs`, static bilingual HTML), `/docs/` (bilingual EN/ZH Fumadocs static export synced from canonical `docs/`, with per-page Markdown and `llms.txt`), `/api-reference/` (standalone Scalar UI + `swagger.json`), `/demo/` (`stageDemo({ basePath: '/demo' })`), `/og/` social cards (`pnpm site:social-cards`), `sitemap.xml` and `robots.txt`.
  - `scripts/build/sync-docs-site.mjs` & `scripts/build/build-site.mjs`: Single-source docs sync (`DOCS_SECTIONS` owns the docs navigation, simple to advanced) and static site bundler (`pnpm build:docs`, `pnpm build:api-reference`, `pnpm build:site`).
- **OpenAPI / Swagger contract (`docs/openapi/swagger.json`)**:
  - Every `/api` route registered in `internal/api/handler.go` MUST carry `swaggo` annotations (`@Summary`, `@Description`, `@Tags`, `@Param`, `@Success`, `@Failure`, `@Security`, `@Router` relative to `@BasePath /api`) referencing explicit, safe DTO structs (never unprojected domain/repository/secret-bearing models or inline `map[string]any` payloads for documented responses).
  - After adding, modifying, or removing any `/api` handler, route, or DTO, regenerate `docs/openapi/swagger.json` with `pnpm openapi:generate` and commit the updated spec.
  - `TestOpenAPIRouteCoverage` and `TestOpenAPISpecFreshness` (`internal/api/openapi_test.go`) plus `pnpm check:openapi` enforce 100% bidirectional route parity and spec freshness in Go tests and CI (`verify:static:repository`).

## Testing governance & anti-bloat rules

To keep local feedback and CI fast, follow the 3-tier testing pyramid in [Testing](docs/dev/testing.md):

1. **Tier 1 — Pure Logic & Go Unit Tests (default layer)**:
   - Backend logic, SQLite persistence, and API handlers live in `*_test.go` beside the package. Fresh SQLite test databases automatically use the cached post-migration bootstrap snapshot; avoid re-seeding multi-thousand-row demo fixtures outside `internal/demo` and `demo_export_test.go`.
   - Frontend pure derivations, reducers, and HTTP contract fixtures live in `apps/web/tests/logic/*.test.ts` and `apps/web/tests/*.contract.test.ts` (Vitest `logic` project, Node environment, `isolate: false`).
   - **Rule**: Extend existing domain test files instead of creating a new micro-test file for a single helper function. Do not write tests for speculative edge cases or trivial getters/formatters.
2. **Tier 2 — Component Wiring Tests (`apps/web/tests/*.component.test.tsx`)**:
   - Exercised in Vitest `components` (jsdom, `isolate: false`, via `renderWithOmc`).
   - Use only for non-trivial stateful React/UI primitive workflows (form drafts, optimistic rollback, multi-step dialogs, keyboard focus).
   - **Rule**: Never mount full pages in jsdom just to test static rendering, copy strings, CSS class names, or pure view-model derivations that belong in Tier 1.
3. **Tier 3 — Built-Artifact Browser Acceptance (`scripts/verify/browser-acceptance.mjs`)**:
   - Runs Playwright Chromium against the real compiled Go binary, embedded SPA, SQLite, and fake CPA (`pnpm verify:browser:smoke` for PRs, `pnpm verify:browser` for full acceptance).
   - **Rule**: Do not maintain a mocked dev-server Playwright probe suite. Do not reintroduce per-feature browser probe scripts or use Playwright to test CSS geometry, static copy, or isolated component states already covered by Tier 1/2.

## Verification workflow

- `pnpm test:fast`: Fast local verification (`pnpm type-check && pnpm test:logic && go test -short ./...`). Runs in seconds without building the binary or launching a browser.
- `pnpm verify:docs`: Verifies repository links (`pnpm check-docs`), Fumadocs TypeScript types (`pnpm type-check:docs`), bilingual static export (`pnpm build:docs`), and docs sync/staging tests (`scripts/build/build-site.test.mjs`).
- `pnpm openapi:generate` / `pnpm check:openapi`: Regenerates `docs/openapi/swagger.json` via the pinned `swag` Go tool (`go tool swag`) or verifies it is up to date without mutating the worktree.
- `pnpm test:frontend`: Runs all Vitest `logic` and `components` suites (`~20s`). For targeted iteration, run `pnpm exec vitest run --config apps/web/vitest.config.ts <file>`.
- `pnpm verify:browser:smoke`: Builds the embedded SPA + Go binary and runs the fast end-to-end Chromium smoke check.
- `pnpm verify`: Runs `test:fast`, `test:components`, and `verify:build` (`type-check`, `build`, `check:bundle`).
- Agents commit or push only when explicitly asked by the user.

## Pull request & release notes contract

GitHub Releases append native generated notes (`gh release create --generate-notes`) below the Docker and native delivery header using `.github/release.yml`. Every PR authored by an agent or contributor must obey this contract so release notes stay high-signal and accurately categorized:

- **PR title format & length**:
  - Must follow Conventional Commits: `<type>(<scope>): <summary>` (or `<type>: <summary>` for repository-wide changes; optional `!` before `:` for breaking changes).
  - **Hard limit: ≤ 72 characters** for the entire PR title (including type and scope).
  - **End-user readable**: Write the summary in concise, imperative English describing the user-visible capability, performance gain, or bug fixed. Never include internal debugging chatter, trial-and-error notes, temporary probe names, or bare issue numbers as the summary.
  - Use established scopes (`web`, `quota`, `config`, `usage`, `dashboard`, `oauth`, `pricing`, `api-connections`, `providers`, `trends`, `ranking`, `insights`, `agent`, `api`, `sqlite`, `site`, `demo`, `docs`, `release`, `ci`, `repo`).
  - `refactor:` PRs are included in release notes under **Other Changes**; if a refactor is purely internal with no user-visible or operational impact, attach `ignore-for-release` (and if it delivers a new feature or measurable runtime speedup, prefer `feat:` or `perf:`). Conversely, if a `perf` or `fix` change only affects CI, tests, or non-shipping tooling, use `ci:` / `test:` or attach `ignore-for-release`.
- **Label mapping & release-notes routing** (mirrors `.github/release.yml` and `.github/workflows/pr-labeler.yml`):

| PR title prefix | GitHub label | Release notes section |
| --- | --- | --- |
| `feat:` | `feat` | Highlights & New Features (also accepts `enhancement`) |
| `perf:` | `perf` | Highlights & New Features |
| `fix:` | `fix` | Bug Fixes (also accepts `bug`) |
| `refactor:` | `refactor` | Other Changes (`*`) |
| `revert:` / `Revert "..."` | *(none)* | Other Changes (`*`) |
| `chore:`, `build:`, `style:` | `chore` | Excluded |
| `docs:` | `docs` | Excluded (also excludes `documentation`) |
| `test:` | `test` | Excluded |
| `ci:` | `ci` | Excluded |
| *(any prefix)* + `ignore-for-release` | `ignore-for-release` | Excluded (overrides all categories) |

- **When to add `ignore-for-release`**:
  - Purely internal `refactor:` PRs with no user-visible or operational impact.
  - Follow-up fixes for an unreleased feature introduced since the previous release tag.
  - Internal CI, test-harness, or developer-tooling changes titled `perf:` or `fix:` that do not affect the shipped binary, container image, or console.
  - Reverts of internal or unreleased changes.
  - Routine `chore(release): prepare vX.Y.Z` and automated `chore(docs): refresh README screenshots` PRs are already excluded by the `chore` label.
- **Explicit labeling on PR creation (do not rely solely on CI)**:
  - Always pass `--label <type>` explicitly when running `gh pr create` (plus `--label ignore-for-release` when excluding, and `--label full-ci` when full CI is required):
    ```bash
    gh pr create --title "feat(quota): update OAuth quota from response headers" --label feat --body "..."
    ```
  - Setting labels at creation time categorizes the PR immediately rather than relying solely on CI fallback. `ci.yml` does not trigger on `labeled` events (avoiding duplicate runs and concurrency races), and its `changes` job reads live PR labels so `gh pr create --label full-ci` and workflow re-runs pick up `full-ci` directly.
  - `.github/workflows/pr-labeler.yml` acts as the automated guardrail on `pull_request_target` (`opened`, `edited`, `reopened`, and merged `closed`) for both same-repo and external fork PRs without checking out PR code or interpolating untrusted PR fields into shell/script strings (requiring the repository Actions event policy scoped to `.github/workflows/pr-labeler.yml`): it ensures the matching type label is present, removes stale managed type labels when a PR title prefix changes, warns on unrecognized prefixes or titles over 72 characters, and leaves orthogonal labels (`ignore-for-release`, `full-ci`, `bug`, `enhancement`, etc.) untouched. If you change a PR title's type, update its label immediately as well.

## Code style & documentation hygiene

- Write all technical documentation (`AGENTS.md`, `CONTRIBUTING.md`, English guides under `docs/`) and code comments in English. Only `README.zh-CN.md`, `docs/zh/**`, and `apps/web/src/shared/i18n/locales/zh*` use Chinese.
- Corners use the five-step scale (`--radius-xs|sm|md|lg|xl`, `RADIUS` in TypeScript) by role, never a literal length, and nested shapes stay concentric (inner = outer − gap); see [Design](docs/dev/design.md#corners).
- Text sits on the six-step type scale by role (`--text-caption|body|title|heading|figure|display`, `TEXT` in TypeScript) at weight 400, 500 or 600, and takes one of two roles: `--font-ui` (with `font-variant-numeric: tabular-nums` whenever digits must align) for all labels, prose, controls, KPI figures, counts, prices, metrics, chart ticks, dates and durations; `--font-mono` strictly for code and machine-parsed identifiers (model ids, keys/masks, request/session ids, hashes, paths, URLs, config keys, headers, raw logs); see [Design](docs/dev/design.md#typography).
- Edges are shadows, not borders: a surface takes `--shadow-edge|raised|float|overlay`, a control `--shadow-control`, a field or track `--shadow-well`, and a state recolours the ring. Ring strength is solved per palette (`EDGE_STEPS`), so never hand-tune one surface's shadow; see [Design](docs/dev/design.md#edges-and-elevation).
- A selected thing is picked up and lit (`--shadow-selected` + `--select-surface`, `--select-transition`), never outlined; the accent ring is for keyboard focus alone. Buttons follow the variant table (primary once per view, `active` for a pressed toggle, `ghost` for row and inline actions, icon-only tools as `ToolButton`); see [Design](docs/dev/design.md#buttons).
- A control is one height on every pointer (32px, `sm` 28px; touch widens the hit area, never the control), tags share one geometry, and a state never moves what is already on screen (docked `SelectionBar`, shrinking search, tooltip over notice); see [Design](docs/dev/design.md#composition-and-shared-controls).
- A state is a `StatusLabel` pip and word on the surface's own ground; the tinted chip (`variant="chip"`) is kept for an event's outcome (request, audit event, backup job, warmup run) in its list column and drawer head. Healthy states stay quiet and only exceptions take their tone's ink; see [Design](docs/dev/design.md#composition-and-shared-controls).
- A grid of records uses the three-part `EntityCard` (head, body, foot; never a panel nested in the card) with fixed places: menu top right, state bottom left, switch bottom right. A drawer says each fact once and never repeats its head; see [Design](docs/dev/design.md#entity-cards).
- A setting is one `SettingRow` (name leading, control trailing and sized by `controlWidth`) inside a `SettingsGroup`, never a grid of stacked fields; where edits are saved together an unsaved one is marked and undone on its own row and the docked bar holds the only Save, and on OMC Settings everything applies at once, with a list or a form behind its row's dialog; see [Design](docs/dev/design.md#composition-and-shared-controls).
- Bind keys only through `shared/keyboard` (`useShortcut`, `useRecordKeys`) and print them with `Kbd`; a drawer opened from a list takes `AppDrawer`'s `pager`; a new kind of record gets a one-shot address before it joins the command palette; see [Design](docs/dev/design.md#keyboard-and-commands).
- What a credential reports is one of four kinds, each with one form everywhere: a verdict (one `StatusLabel` and its cause, which the account's own message supplies on file-backed credentials; runtime-only credentials surface their account message as an `account-message` notice), notices (words, each with its fix: what waits for the operator first in the warning ink, what passes by itself after it in the quiet ink), features (neutral marks that never take a tone) and readings. Decide it in `credentialFacts.ts` and draw it with `CredentialSignals.tsx`; a new condition is one more notice (which the workspace's filter then lists) or mark, never a new place on the row; see [Design](docs/dev/design.md#record-signals).
- Never string facts together with a middle dot (`·`) in code, styles or catalogs: side-by-side facts use `MetaLine`, label/value pairs use rows, related parts use a sentence or parentheses (`pnpm check:feedback` enforces it); see [Design](docs/dev/design.md#information-expression).
- Copy is design, and less is more: assume an implicit UI where labels, options, units, placeholders and context explain themselves. Across the whole console (pages, drawers, modals, forms, OMC Settings, CPA Configuration, plugin settings), omit subtitles on self-explanatory controls and place field- or subsection-level explanations (scope, protocol mechanics, precedence, syntax, caveats) inside an `InfoHint` icon button beside the label (`SettingRow` `hint`, `Field` `hint`, or `SectionHeading` `hint`) rather than printing inline prose; on searchable configuration pages, reveal a hint inline only while a search query matches it instead of the label. Keep inline text strictly for one-line group orientation (`SectionHeading` `description`), dynamic live state or interactive links (`SettingRow` `description`, `Field` `extra`), and active warnings/validation/destructive confirmations — written in one direct, natural voice without label restatements, defensive negations or obvious fallback enumerations; see [Design](docs/dev/design.md#interface-copy) and `apps/web/src/shared/i18n/STYLE.md`.
- A tooltip names an icon-only control, holds an on-demand `InfoHint` beside a specific setting, explains a disabled control, completes truncated text, or reads an exact value or a data mark. It never repeats visible text, explains how to click, or hides a mandatory warning. More than one fact is a `TipCard` (heading, label/value rows, notes) rendered by `TooltipReadout`, never a joined string; see [Design](docs/dev/design.md#tooltips).
- Read only declared tokens (no `var(--x, fallback)` for a token that does not exist), keep `--meta` for quiet prose rather than anything pressable, key motion on `data-reduced-motion` rather than `prefers-reduced-motion`, and use 900px for shell-shaped rules and 640px only for phone content; see [Design](docs/dev/design.md#small-screens-keyboard-and-touch).
- Pages stand on the shared page frame (`--page-gutter`, `--page-max`): content runs to the measure and then centres, so a wide screen adds air around the page, never longer rows. The top bar is shell chrome spanning the full width of the content panel so the sidebar toggle, breadcrumb and global tools stay anchored across every route measure (`--page-max`, `is-wide` and workspaces) with zero jump. Never cap a page with its own `max-width`: a settings page stands on the shared `Workbench` (section rail beside one settings column at the form measure), only the request list takes the wide one (`is-wide`), and room inside the frame goes to more columns (container queries, `auto-fill` tracks). From 2200px the large optical tier raises every type step, the measures and `--config-rail` together; live drawings read `textSize`/`useTextSize`, never a literal size; see [Design](docs/dev/design.md#page-frame) and [Optical scale](docs/dev/design.md#optical-scale).
- Keep external contract spellings (`JSON`, `SQL`, CPA YAML fields) exact. Use `is`/`has`/`can`/`should` prefixes for booleans and kebab-case CSS module classes via `styles['class-name']`.
- User-visible copy belongs in every registered locale catalog under `apps/web/src/shared/i18n/locales/` (see `apps/web/src/shared/i18n/language.ts`). Follow the casing, punctuation, and voice contract in `apps/web/src/shared/i18n/STYLE.md` and `GLOSSARY.md`: `en` and `ms` use Title Case for navigation entries (`nav.*`), page titles, and references to named console pages, and sentence case for ordinary labels, buttons, section headings, and prose; `vi` and `ru` use sentence case throughout (`ru` with typographic `«...»` quotes); `fa` uses Persian `ی`/`ک`, ZWNJ, `«...»` quotes, Gregorian dates, and Latin digits for technical readings; `zh` uses full-width punctuation with `“...”` quotes and `zh-Hant` uses full-width punctuation with `「...」` quotes (`pnpm check-i18n` enforces glossary spellings, script hygiene, CJK quotes, parentheses and full-width punctuation, cross-locale sentence-period parity, `en`/`ms` nav/page-title Title Case, and equality for selected nav/page-title pairs across locales).
- Prefer self-documenting code, types, tests, and adjacent comments over standalone prose. Update `docs/` only when an architectural boundary, operator procedure, or public contract actually changes. Never append migration numbers, internal function names, or historical change logs to operational docs.
