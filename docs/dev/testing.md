# Testing a change

Use the lowest layer that detects the real failure. Prefer extending an existing
test file over creating a new suite; a higher layer requires a distinct integration
claim, not another spelling of the same assertion. Keep security, data integrity
and shipped-artifact checks strict.

## Choose an entry point

| Work | Command |
| --- | --- |
| Routine edit, fast feedback | `pnpm test:fast` (concurrent `gofmt`, TypeScript across `apps/web/` + `scripts/`, Vitest `logic`, and `go test -short ./...`) |
| Frontend behavior while editing | `pnpm test:frontend`, or `pnpm exec vitest run --config apps/web/vitest.config.ts <file>` |
| Full local static + build check | `pnpm verify && pnpm verify:build` |
| Embedded SPA + Go binary browser smoke | `pnpm verify:browser:smoke` (or `pnpm verify:browser` for the full suite) |
| Complete pre-release / CI gate | `pnpm verify:full` |
| A failing CI lane | Run that lane first; do not repeat passing, unchanged checks |

`pnpm test:fast` never builds the product or launches a browser. It runs `gofmt` verification, incremental TypeScript type checking across `apps/web/` (including `apps/web/tests/`) and `scripts/`, the Node-based Vitest `logic` suite, and `go test -short ./...` concurrently through `scripts/verify/run-gates.mjs`.

## Test pyramid & ownership

| Layer | Owner | Location | Scope & Rules |
| --- | --- | --- | --- |
| **1a. Backend unit & integration** | Go (`go test`) | `internal/**_test.go` | Server behavior, auth, safe DTOs, SQLite migrations/persistence, CPA writes and backups. Fresh SQLite databases use the cached post-migration bootstrap snapshot in `internal/repository` so `Open()` takes ~1.5 ms. |
| **1b. Golden output contracts** | Go (`internal/testkit`) | `internal/<pkg>/testdata/golden/` | Complete parser or projection output. Update with `UPDATE_GOLDEN=1 go test ./<pkg>` and review the diff. |
| **1c. Frontend logic & HTTP contracts** | Vitest `logic` (Node, `isolate: false`) | `apps/web/tests/logic/*.test.ts`, `apps/web/tests/*.contract.test.ts` | Pure frontend derivations, state machines, formatting, validation, and shared HTTP contract fixtures (`scripts/acceptance/contracts/`). Runs in ~1–2s total. |
| **2. Interactive component tests** | Vitest `components` (jsdom, `isolate: false`) | `apps/web/tests/*.component.test.tsx` | Stateful React + Base UI primitive workflows (draft protection, optimistic rollback, multi-step dialogs, keyboard focus) mounted through `renderWithOmc`. |
| **3a. Built-artifact browser acceptance** | Node + Playwright | `scripts/verify/browser-acceptance.mjs` | Exercises the real compiled Go binary, embedded SPA, SQLite, and fake CPA (`pnpm verify:browser:smoke` on PRs; `pnpm verify:browser` on `main`/release). |
| **3b. Public demo & packaging** | Node test runner | `deploy/cloudflare/*.test.mjs`, `scripts/*/*.test.mjs` | Cloudflare Worker routes/filters, demo privacy/readiness (`pnpm check:demo`), release archive packaging, manifest signing, and Compose topology. |

### Anti-bloat rules

1. **No mocked dev-server browser probes**: Do not create Playwright tests against a mocked Vite dev server to test component states, CSS geometry, or static UI copy. Browser runs (`verify:browser:smoke` / `verify:browser`) exist strictly to verify that the compiled Go binary, embedded production SPA, SQLite database, and CPA integration work together.
2. **Consolidate pure logic tests**: Add cases to the existing domain test file under `apps/web/tests/logic/*.test.ts` or `apps/web/tests/*.contract.test.ts` instead of creating a new test file for a single helper function.
3. **Keep jsdom tests focused on stateful interaction**: Do not mount full pages in jsdom just to assert static badge labels, prop forwarding, or translation strings. Test pure view-model derivations in `logic` (Node).
4. **Shared environment discipline (`isolate: false`)**: Both Vitest projects run with `isolate: false` so modules and the jsdom window are reused across files in each worker. `apps/web/tests/setup.ts` cleans up React trees, query clients, timers, storage, and mocked API handlers in `afterEach`. Do not mutate module-level singletons without restoring them in `afterEach`.
5. **Deterministic assertions**: For a bug fix, verify the regression test fails without the fix before restoring the fix. Never paper over timing or state leaks with retries, fixed sleeps, or longer timeouts.

## Golden data, OpenAPI spec, and demo dataset

- **Go golden files**: Regenerate only the owning package with `UPDATE_GOLDEN=1 go test ./<package>`. `internal/agent/openui/registered_capabilities.json` is pinned by `TestOpenUICapabilityCatalogue` (`internal/api/agent_http_test.go`) so `pnpm check-i18n` verifies capability locale coverage directly without generating the demo dataset.
- **OpenAPI / Swagger 2.0 spec**: Regenerate `docs/openapi/swagger.json` with `pnpm openapi:generate` whenever `/api` routes, annotations, or DTOs change. `pnpm check:openapi` (in `verify:static:repository`), `TestOpenAPIRouteCoverage`, and `TestOpenAPISpecFreshness` (`internal/api/openapi_test.go`) enforce 100% route parity and freshness.
- **Cloudflare demo & public site**: Generated on demand (and in CI / Workers Builds) from real Go handlers over the deterministic demo fixture rather than committed to Git. Run `pnpm check:demo` to verify route coverage and privacy, `TestExportDemoDataset` (`internal/api/demo_export_test.go`) to validate in-memory export invariants and dashboard health parity, and `pnpm build:site` to sync and build `/docs/`, `/api-reference/`, `/demo/`, and the landing root into `tmp/site/dist/`.

## Browser acceptance diagnostics

`pnpm verify:browser:smoke` and `pnpm verify:browser` compile the production SPA and Go
binary, start the server against a fake CPA instance, and run Chromium checks (`OMCPA_BROWSER_BINARY` can be set to reuse an already-compiled Go binary). Failures
retain diagnostics under `tmp/browser-acceptance-failure/`.

## CI and releases

The GitHub Actions workflows (`.github/workflows/ci.yml`, `.github/workflows/release.yml`,
`.github/workflows/maintenance.yml`, `.github/workflows/readme-screenshots.yml`, and
`.github/workflows/pr-labeler.yml`) are the executable source of truth:

- **Pull requests**: Repository hygiene (`static-repo`: workflow lint, toolchain pin, doc links, worktree/history secret scans) runs on every change; `changes` selects `static-go`, `static-frontend`, `docs-site` (for public docs, landing page, or Fumadocs edits), `docker-check`, and `browser` smoke (`pnpm verify:browser:smoke`) only when relevant paths change.
- **Main, merge queue, nightly, manual, or `full-ci` label**: Full static and unit suites plus full built-artifact browser acceptance (`pnpm verify:browser`), Cloudflare demo staging dry-run, and `docker-check` when container inputs change. Adding `full-ci` after PR creation takes effect on the next push or when re-running the `ci` workflow (`changes` reads live PR labels rather than triggering on `labeled` events).
- **Weekly/manual maintenance**: Go race detector, bounded fuzzing, dependency advisories, and host-native runtime checks.
- **PR labeling**: Syncs Conventional Commits type labels from PR titles for both same-repo and fork PRs via `pull_request_target` without checking out PR code (`.github/workflows/pr-labeler.yml`, enabled by the repository Actions event policy scoped to that workflow) so generated GitHub Release notes stay categorized via `.github/release.yml`.
- **README screenshots**: Refreshed automatically in CI (`.github/workflows/readme-screenshots.yml`) on a daily schedule or manual dispatch, enabling squash auto-merge on the rolling pull request without local generation.
- **Release**: Static gates, full browser acceptance, and isolated candidate native packaging/smoke run in parallel before publication gates (`verify`), followed by immutable tag/commit verification, same-builder container smoke and attested multi-platform Docker push, Ed25519-signed manifests, GitHub Release publication, and `latest` promotion. See [Releasing](releasing.md).

## Tooling

`package.json`, `go.mod` and `scripts/verify/tools-versions.json` hold tool and dependency pins:

- **Dependencies**: `pnpm install --frozen-lockfile`
- **Chromium**: `node scripts/verify/install-chromium.mjs`
- **Docs link & fragment checker**: `pnpm check-docs` (automatically fetches and caches the pinned `lychee` binary under `.tools/` and runs offline against `*.md`, `docs/**/*.md`, `scripts/README.md`, and `apps/web/src/shared/i18n/*.md`)
- **Workflow lint**: `pnpm verify:workflow:lint` (`actionlint` + supply-chain policy)
- **Go lint**: `pnpm lint:go` (`golangci-lint`)
