# Contributing to Oh My CPA

Report bugs and feature requests through the [issue forms](.github/ISSUE_TEMPLATE/).
Report vulnerabilities privately as described in [SECURITY.md](SECURITY.md).
Do not upload production data, credentials, auth files or unredacted logs.

## Start locally

Use the toolchains pinned by [package.json](package.json), [go.mod](go.mod) and the
repository's tool-version files rather than version numbers copied into a guide.
Install Air if you want the Go watcher used by `pnpm dev`.

```bash
git clone https://github.com/<your-username>/oh-my-cpa.git
cd oh-my-cpa
pnpm install --frozen-lockfile
cp .env.example .env
pnpm dev
```

Before starting, fill the private `.env` with a new 32-byte hex `OMCPA_MASTER_KEY`
and your local CPA management key. Generate a master key with `openssl rand -hex 32`;
never replace the key for an existing data directory. CPA must already be available,
or be started separately with `pnpm cpa:start` after its local configuration is ready.
The default development console is `http://127.0.0.1:5173/`.

## Find the relevant context

- [AGENTS.md](AGENTS.md): boundaries and a task-oriented guide map for all contributors.
- [Domain language](docs/dev/domain-language.md): project vocabulary.
- [Architecture](docs/dev/architecture.md): ownership and trust boundaries.
- [Design](docs/dev/design.md): UI composition and interaction principles.
- [Testing](docs/dev/testing.md): test ownership, local checks and CI expectations.
- [Docs index](docs/README.md): repository documentation layout and bilingual public docs sync.

Executable declarations own field lists, defaults and design-token values. Update the
one guide your change makes wrong; a feature does not require a new architecture
record, mirrored catalog or synchronized specification.

## Verify a change

Start with `pnpm test:fast` (`pnpm type-check && pnpm test:logic && go test -short ./...`).
`pnpm test:frontend` runs all frontend logic and component suites, `pnpm verify` adds the
production build and bundle check, and `pnpm verify:browser:smoke` exercises the embedded
SPA and Go binary in a browser. Additional checks depend on the risk: see [Testing](docs/dev/testing.md),
including shipped-build and release verification. Do not substitute a dev-server
pass for testing the embedded application.

Prefer a small regression in the lowest layer that can fail for the right reason.
Reuse existing cases and prove a bug test fails without the fix. Avoid duplicate
claims, assertion-free smoke tests and checks of prose or implementation details.
Fix timing and shared-state problems rather than adding sleeps, retries or skips.

## Submit

External contributors create a feature branch from `main` and open a pull request.
Maintainers may land tested work directly on `main`; agents commit or push only when
asked. Use focused commits, explain the behavior changed, and include verification
results and any limitations. Keep unrelated edits separate.

Use concise, end-user-readable Conventional Commits PR titles (`feat:`, `perf:`,
`fix:`, `chore:`, `docs:`, `test:`, `ci:`, `refactor:`) within 72 characters.
Apply the matching type label when opening a pull request (and `ignore-for-release`
for internal-only or unreleased follow-up changes); `.github/workflows/pr-labeler.yml`
syncs type labels from PR titles and `.github/release.yml` groups generated GitHub
Release notes from those labels (see [AGENTS.md](AGENTS.md) for the full PR contract).
A draft PR is useful for large work in progress. Automated review supplements the
repository checks and maintainer review; it does not replace either.

User-facing copy belongs in every registered [locale catalog](apps/web/src/shared/i18n/locales/) rather
than hardcoded in components. Follow the [copy guide](apps/web/src/shared/i18n/STYLE.md).
Technical prose and intent-focused code comments are English. Contributions are
licensed under the project's [MIT license](LICENSE).
