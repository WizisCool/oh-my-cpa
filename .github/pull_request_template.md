<!--
Title: <type>(<scope>): <concise user-facing summary> (<= 72 characters total).
Types: feat | perf | fix | chore | docs | test | ci | refactor | revert
Labels: pass --label <type> when opening the PR (build/style -> chore); add
ignore-for-release for follow-up fixes to unreleased changes or internal-only work.
See AGENTS.md ("Pull request & release notes contract").
-->

## Summary

<!-- What changes for users or maintainers, and why? Link issues with "Closes #123". -->

## Validation

<!-- List checks actually run and their results, plus any unverified risk.
Choose checks from docs/dev/testing.md. For a bug fix, name the regression and show
that it fails without the fix. Explain any test claim removed or moved. -->

## Documentation

<!-- Update the single guide this change makes inaccurate. If none, omit this section. -->

## Safety

- [ ] PR title follows Conventional Commits (<= 72 chars, end-user readable) and carries the matching type label (plus `ignore-for-release` if not user-facing).
- [ ] No keys, tokens, auth files or production data in the diff, description or screenshots.
- [ ] User-facing copy is translated in every supported locale.
- [ ] Persistence changes preserve forward migrations and immutable history.
- [ ] Response changes preserve the documented DTO and credential boundaries.
