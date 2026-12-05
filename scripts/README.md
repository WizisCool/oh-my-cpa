# Repository Scripts & Verification Gates

Every script under `scripts/` lives in a purpose-scoped subdirectory. No loose scripts or root shims remain directly in `scripts/`.

| Directory | Purpose |
| --- | --- |
| `verify/` | Verification gates, CI lane routing, toolchain pins, smoke checks and Node self-tests |
| `build/` | Production SPA/demo/site staging, Vite build plugins, docs sync and code/asset generation |
| `release/` | Release tag planning, immutability checks, native archive packaging, manifest signing and README screenshots |
| `dev/` | Local development loop (`pnpm dev`), CPA launcher, Vite dev middleware and fake CPA server |
| `acceptance/` | Built-artifact browser acceptance modules and shared HTTP contract fixtures (`contracts/`) |
| `fixture/` | Go fixture generator binary (`seed-usage/main.go`) compiled for browser acceptance |

## Verification gates

| Gate | Entry | What it runs | Trigger |
| --- | --- | --- | --- |
| CI scope router | `node scripts/verify/ci-scope.mjs` | Maps changed files to `go`, `frontend`, `browser`, `docker`, `docs` and `full` lanes | CI `changes` job on every PR, `main` push, merge group, schedule and manual dispatch |
| Fast local check | `pnpm test:fast` (`scripts/verify/run-gates.mjs fast`) | Concurrent `gofmt`, `web` + tooling TypeScript type-check, Vitest `logic` suite and `go test -short ./...` | Local routine development |
| Workflow lint | `pnpm verify:workflow:lint` (`scripts/verify/lint-workflows.mjs`) | Runs `actionlint` plus SHA-pin and `persist-credentials: false` checks on `.github/workflows/` and `.github/actions/` | CI `static-repo`, Release `static-frontend`, local `pnpm verify:workflow:lint` |
| Toolchain pin | `pnpm verify:toolchain[:strict]` (`scripts/verify/verify-toolchain.mjs`) | Verifies Node.js, Go, pnpm and Playwright Chromium versions against `scripts/verify/tools-versions.json` | CI `static-repo`, Release `static-frontend` & `browser`, local `pnpm verify` |
| Documentation links | `pnpm check-docs` (`scripts/verify/check-docs.mjs`) | Offline `lychee` link and anchor check across `*.md`, `docs/**/*.md`, `scripts/README.md` and `apps/web/src/shared/i18n/*.md` | CI `static-repo`, Maintenance `native-runtime`, Release `static-frontend`, local `pnpm verify` & `pnpm verify:docs` |
| Secret scan | `pnpm verify:secrets[:worktree\|staged\|history]` (`scripts/verify/secret-scan.mjs`) | Runs pinned `gitleaks` against the worktree, staged diff or git history | CI `static-repo`, Release `static-frontend`, local `pnpm verify` |
| Go formatting | `pnpm check:gofmt` (`scripts/verify/run-gates.mjs gofmt`) | Ensures every tracked or untracked Go file matches `gofmt` | Local `pnpm test:fast` & `pnpm verify:static:go` |
| Go static suite | `pnpm verify:static:go` (`scripts/verify/run-gates.mjs static-go`) | Runs `gofmt`, `go test ./...` and `go vet ./...` (`ci.yml` also runs `golangci-lint`) | CI `static-go` (when `go=true`), Release `static-go`, local `pnpm verify` |
| Frontend static suite | `pnpm verify:static:frontend` | Runs `pnpm type-check` (`apps/web` + `packages/config/tsconfig.tooling.json`) and Vitest `logic` + `components` suites | CI `static-frontend` (when `frontend=true`), Release `static-frontend`, local `pnpm verify` |
| Repository contracts | `pnpm verify:static:repository` (`scripts/verify/run-gates.mjs static-repository`) | Runs `check:openui-prompt`, `check-i18n`, `check-brand`, `check-css-modules`, `check:feedback`, `check:openapi`, demo dataset generation, `test:self` and `check:demo` | CI `static-frontend` (when `frontend=true`), Release `static-frontend`, local `pnpm verify` |
| OpenUI prompt check | `pnpm check:openui-prompt` (`scripts/build/generate-openui-prompt.ts --check`) | Verifies `internal/agent/openui/openui.json` matches the OpenUI prompt generator | Part of `verify:static:repository` |
| i18n catalog gate | `pnpm check-i18n` (`scripts/verify/check-i18n.ts`) | Verifies locale registry parity, duplicate keys, ICU plurals, placeholders, unused keys and capability copy | Part of `verify:static:repository` |
| Brand artwork check | `pnpm check-brand` (`scripts/build/sync-brand.mjs --check`) | Verifies README SVGs and favicon match canonical console brand markup and palette tokens | Part of `verify:static:repository` |
| CSS Modules check | `pnpm check-css-modules` (`scripts/verify/check-css-modules.mjs`) | Verifies every `styles['...']` reference resolves to an exported kebab-case class in its `.module.css` file | Part of `verify:static:repository` |
| Feedback & UI boundary check | `pnpm check:feedback` (`scripts/verify/check-feedback.mjs`) | Enforces design-system boundaries (no retired packages, no middle-dot joins, shared modal/drawer/toast/tooltip primitives) | Part of `verify:static:repository` |
| OpenAPI freshness check | `pnpm check:openapi` (`scripts/build/generate-openapi.mjs --check`) | Verifies `docs/openapi/swagger.json` matches `internal/api` swaggo annotations without mutating the tree | Part of `verify:static:repository` |
| Demo contract check | `pnpm check:demo` (`scripts/verify/check-demo.ts`) | Verifies exported demo dataset covers every console read route and contains no private data | Part of `verify:static:repository`, Cloudflare Workers Builds |
| Node self-tests | `pnpm test:self` (`scripts/verify/run-gates.mjs self-tests`) | Discovers and runs every `*.test.mjs` across `scripts/{verify,build,release,dev}`, `deploy/cloudflare` and `apps/site` | Part of `verify:static:repository` |
| Docs site verification | `pnpm verify:docs` | Runs `check-docs`, Fumadocs `type-check:docs`, static export `build:docs` and `scripts/build/build-site.test.mjs` | CI `docs-site` (when `docs=true`), local `pnpm verify:docs` |
| Bundle budget & boundaries | `pnpm check:bundle` (`scripts/verify/check-bundle-budget.mjs`) | Checks Vite production bundle ceilings and eager/lazy loading boundaries against `scripts/verify/bundle-reference.json` | CI `browser-acceptance`, Release `browser`, local `pnpm verify:build` |
| Built-artifact browser acceptance | `pnpm verify:browser[:smoke]` (`scripts/verify/browser-acceptance.mjs`) | Runs Playwright Chromium against the compiled Go binary, embedded SPA, SQLite and fake CPA (`--smoke` on PRs, full on `main`/release) | CI `browser-acceptance` (when `browser=true`), Release `browser`, local `pnpm verify:browser[:smoke]` |
| Docker container smoke | `node scripts/verify/docker-smoke.mjs <image>` | Exercises non-root read-only container permissions, root and custom base paths, healthcheck, login and updater role | CI `docker-check` (when `docker=true`), Release `publish` |
| Host-native runtime smoke | `node scripts/verify/native-runtime-smoke.mjs <binary>` | Verifies compiled host-native binary boots, answers health/API checks and shuts down cleanly on macOS and Windows | Maintenance `native-runtime` workflow |
| Maintenance robustness | `pnpm verify:{race,fuzz,advisories}` (`scripts/verify/maintenance-checks.mjs`) | Runs Go `-race`, bounded Go fuzz targets, `pnpm audit` and `govulncheck` | Weekly/manual Maintenance workflow |
| Release plan & identity | `node scripts/release/release-plan.mjs`, `node scripts/release/release-identity.mjs` | Validates semver tag format, manifest version parity, latest-promotion ordering and tag-to-commit immutability | Release workflow |
| Native release packaging & smoke | `node scripts/release/native-release.mjs`, `node scripts/release/native-release-smoke.mjs` | Cross-compiles 8 native archives, verifies checksums and smoke-tests the extracted Linux archive | Release `native-web`, `native-build` and `native` jobs |
| Release manifest signing | `node scripts/release/sign-release-manifest.mjs` | Writes and signs Ed25519 `release-manifest.json` verified by the isolated updater | Release `release` job |

## Complete inventory

### `scripts/verify/`

- `base-path.test.mjs`: Tests `deploy/native/base-path.sh` normalization parity with server base-path rules.
- `browser-acceptance.mjs`: Built-artifact Playwright Chromium acceptance runner (`--smoke` and full modes).
- `bundle-baseline.mjs`: Loads the comparison bundle baseline from GitHub Actions artifacts or seed reference.
- `bundle-reference.json`: Seed bundle metrics reference used when no prior CI artifact baseline is available.
- `bundle-report.mjs`: Analyzes Vite production bundle metrics and static/dynamic loading-boundary rules.
- `bundle-report.test.mjs`: Unit tests for `bundle-report.mjs` static graph and loading-boundary checks.
- `check-bundle-budget.mjs`: CLI gate enforcing bundle ceilings and writing `tmp/bundle/{report.json,summary.md}`.
- `check-css-modules.mjs`: Verifies every `styles['...']` access matches a kebab-case class exported by its CSS module.
- `check-demo.ts`: Verifies demo dataset route coverage, redaction and privacy invariants.
- `check-docs.mjs`: Runs the pinned offline `lychee` checker across repository Markdown files.
- `check-feedback.mjs`: Enforces shared UI feedback, overlay, retired-package and no-middle-dot rules.
- `check-i18n.ts`: Verifies locale catalog registry alignment, ICU plural syntax, placeholders, key usage and capability translations.
- `ci-scope.mjs`: Computes required CI lanes (`go`, `frontend`, `browser`, `docker`, `docs`, `full`) from git diffs.
- `ci-scope.test.mjs`: Unit tests for `ci-scope.mjs` lane classification and fail-closed defaults.
- `deployment.test.mjs`: Validates Compose topology invariants, CPA bootstrap config and demo Go toolchain resolution.
- `docker-smoke.mjs`: Runs end-to-end container smoke assertions against a built Docker image.
- `install-chromium.mjs`: Installs Playwright Chromium and fetches OS shared libraries only when launch requires them.
- `lint-workflows.mjs`: Runs `actionlint` and checks workflow SHA pins and `persist-credentials: false`.
- `maintenance-checks.mjs`: Orchestrates scheduled `race`, `fuzz` and `advisories` checks.
- `native-runtime-smoke.mjs`: Runs host-native binary startup and health smoke checks on macOS/Windows CI.
- `pinned-tools.mjs`: Downloads, SHA-256 verifies and caches pinned helper tools (`lychee`, `gitleaks`).
- `plugin-host-contract.test.mjs`: Unit tests for native plugin-host response audit exceptions.
- `plugin-host-shim.test.mjs`: Unit tests for `internal/api/management_plugin_host_shim.js` path rewriting.
- `run-gates.mjs`: Unified parallel gate runner (`gofmt`, `self-tests`, `fast`, `static-go`, `static-repository`).
- `secret-scan.mjs`: Runs pinned `gitleaks` against `--worktree`, `--staged` or `--history`.
- `tools-versions.json`: Single version and SHA-256 manifest for Go, Node.js, pnpm, Playwright Chromium, `gitleaks`, `gotestsum` and `lychee`.
- `verify-toolchain.mjs`: Checks local/CI runtime and Playwright versions against `tools-versions.json`.

### `scripts/build/`

- `build-demo.mjs`: Stages the built console SPA with demo runtime config for the Cloudflare demo Worker.
- `build-site.mjs`: Stages `omc.junze.dev` static site (`/`, `/zh/`, `/docs/`, `/api-reference/`, `/demo/`, `/og/`, `sitemap.xml`, `robots.txt`).
- `build-site.test.mjs`: Tests landing font parity, docs sync, API reference staging, path ownership and release version resolution.
- `bundle-graph.mjs`: Vite build plugin emitting `tmp/bundle/graph.json` for `check-bundle-budget.mjs`.
- `compact-locales.mjs`: Vite build plugin compacting the English locale catalog in production builds.
- `generate-demo-data.mjs`: Exports synthetic demo dataset from Go `TestExportDemoDataset` into `deploy/cloudflare/data/responses.json`.
- `generate-lucide-icons.mjs`: Generates `apps/web/src/generated/lucideIcons.json` drawing data for Agent UI panels.
- `generate-openapi.mjs`: Runs pinned `go tool swag` to regenerate or `--check` `docs/openapi/swagger.json`.
- `generate-openui-prompt.ts`: Generates or `--check`s `internal/agent/openui/openui.json` from OpenUI prompt definitions and capability catalogue.
- `render-social-cards.mjs`: Renders Open Graph cards (`apps/site/og/`) and GitHub social preview (`docs/images/social-preview.png`).
- `sync-brand.mjs`: Generates or `--check`s README brand SVGs and `apps/web/public/favicon.svg` from `apps/web/src/shared/assets/brand/markup.ts`.
- `sync-docs-site.mjs`: Projects canonical EN/ZH Markdown guides into Fumadocs MDX, agent Markdown copies and `llms.txt`.
- `sync-lobe-icon-catalog.mjs`: Refreshes `apps/web/src/generated/lobeIconCatalog.json` from upstream `@lobehub/icons`.
- `sync-lobe-icons.mjs`: Copies active Lobe provider SVGs into `apps/web/public/lobe-icons/` without churning unchanged files.
- `sync-web-dist.mjs`: Atomically copies `apps/web/dist/` into `internal/web/dist/` for Go `embed`, preserving `.gitkeep`.
- `sync-web-dist.test.mjs`: Tests atomic sync ordering, `.gitkeep` preservation and Vite dev icon generation.

### `scripts/release/`

- `native-release-smoke.mjs`: Extracts and smoke-tests the packaged Linux native archive built during release.
- `native-release.mjs`: Cross-compiles and packages all 8 native release targets (`--web-only`, `--target`, `--finalize`, `--verify`).
- `native-release.test.mjs`: Unit tests for native release planning, archive staging, embedded console checks and checksum verification.
- `readme-screenshot-readiness.mjs`: Browser helper verifying Han glyph font coverage before capturing Chinese README screenshots.
- `readme-screenshots.mjs`: Captures bilingual README screenshots (`docs/images/readme/*.webp`) from a demo-mode OMC binary.
- `release-identity.mjs`: Verifies release tag-to-commit immutability against GitHub refs at each publication step.
- `release-identity.test.mjs`: Unit tests for lightweight and annotated tag resolution checks.
- `release-plan.mjs`: Validates semver release tags, package manifest versions and Docker/GitHub `latest` promotion eligibility.
- `release-plan.test.mjs`: Unit tests for semver comparison and backport `latest` protection.
- `sign-release-manifest.mjs`: Generates Ed25519 signing keys and signs `release-manifest.json` for console auto-updates.
- `sign-release-manifest.test.mjs`: Unit tests for manifest creation, Ed25519 signing and signature verification.

### `scripts/dev/`

- `api-target.mjs`: Resolves Vite dev base path and Go API listen address from `.env` and environment variables.
- `cpa-start.mjs`: Launches the optional local CLIProxyAPI binary from `./cpa`.
- `dev-base-redirect.mjs`: Vite dev middleware for configured base-path redirects, HMR resilience and runtime config injection.
- `dev.mjs`: One-command development loop orchestrating Air (Go API) and Vite (SPA HMR).
- `dev.test.mjs`: Signal-handling tests verifying `dev.mjs` cleans up Air on repeated `SIGINT`/`SIGTERM` and Ctrl+C through `pnpm`.
- `fake-cpa.mjs`: Deterministic in-process fake CLIProxyAPI v0/v8 server for browser acceptance and local debugging.

### `scripts/acceptance/`

- `api-connections.mjs`: Browser acceptance flow for API Connections management.
- `browser-guard.mjs`: Browser page/console/network error guard for acceptance runs.
- `contracts/preferences.json`: Shared preference wire contract read by Go and frontend tests.
- `contracts/system-updater.json`: Shared system-updater wire contract read by Go and frontend tests.
- `contracts/warmup.json`: Shared warmup wire contract read by Go and frontend tests.
- `environment.mjs`: Isolated temp directory, dotenv and port allocation helpers for acceptance binaries.
- `harness.mjs`: Assertion checker, polling (`until`) and layout-stability helpers.
- `lifecycle.mjs`: Playwright browser launch/teardown, subprocess stop and budget timeout helpers.
- `mcp.mjs`: Acceptance checks for MCP bridge capability execution.
- `plugin-host.mjs`: Acceptance checks and audit rules for same-origin hosted CPA plugin pages.
- `preferences-fixture.d.mts`: TypeScript types for `preferences-fixture.mjs`.
- `preferences-fixture.mjs`: Frontend fixture builder backed by `contracts/preferences.json`.
- `ranking.mjs`: Fake ranking service server and acceptance flow for the Usage Ranking view.
- `request-list.mjs`: Acceptance checks for Usage Events request list filtering and secret masking.
- `system-updater-fixture.d.mts`: TypeScript types for `system-updater-fixture.mjs`.
- `system-updater-fixture.mjs`: Frontend fixture builder backed by `contracts/system-updater.json`.
- `tooltip-hover.mjs`: Acceptance checks that a hint stays readable while a real pointer rests on it and that Escape dismisses it.
- `warmup-fixture.d.mts`: TypeScript types for `warmup-fixture.mjs`.
- `warmup-fixture.mjs`: Frontend fixture builder backed by `contracts/warmup.json`.

### `scripts/fixture/`

- `seed-usage/main.go`: Go CLI fixture seeder compiled into `tmp/seed-usage-browser` to populate realistic usage records for browser acceptance.
