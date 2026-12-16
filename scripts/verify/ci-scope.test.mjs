import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import YAML from 'yaml';
import { decideRunScope, scopeOf } from './ci-scope.mjs';
import { pinningProblems } from './lint-workflows.mjs';

test('docs-only and review config changes skip heavy Go, frontend, browser, docker, and docs-site lanes', () => {
  assert.deepEqual(scopeOf(['docs/dev/testing.md', 'scripts/README.md', '.coderabbit.yaml', 'lychee.toml']), {
    go: false,
    frontend: false,
    browser: false,
    docker: false,
    docs: false,
  });
});

test('public docs, landing page, and Fumadocs app changes trigger docs-site only without Go, SPA tests, or browser acceptance', () => {
  for (const file of [
    'README.md',
    'README.zh-CN.md',
    'docs/quickstart.md',
    'docs/how-it-works.md',
    'docs/install/compose.md',
    'docs/features/agent.md',
    'docs/zh/operations.md',
    'docs/dev/domain-language.md',
    'apps/site/landing/render.mjs',
    'apps/site/api-reference/index.html',
    'apps/site/og/home-en.png',
    'apps/site/_headers',
    'apps/site/docs/src/lib/source.ts',
    'scripts/build/render-social-cards.mjs',
  ]) {
    assert.deepEqual(scopeOf([file]), {
      go: false,
      frontend: false,
      browser: false,
      docker: false,
      docs: true,
    }, file);
  }
  for (const file of ['apps/web/src/shared/assets/brand/markup.ts', 'apps/web/src/index.css', 'apps/web/src/shared/types/fonts.ts']) {
    assert.deepEqual(scopeOf([file]), {
      go: false,
      frontend: true,
      browser: true,
      docker: false,
      docs: true,
    }, file);
  }
});

test('Go backend changes trigger go + browser, and API/migration changes also verify demo parity in frontend', () => {
  assert.deepEqual(scopeOf(['internal/quota/forecast.go']), {
    go: true,
    frontend: false,
    browser: true,
    docker: false,
    docs: false,
  });
  assert.deepEqual(scopeOf(['internal/api/dashboard.go']), {
    go: true,
    frontend: true,
    browser: true,
    docker: false,
    docs: false,
  });
  for (const agentOrCapabilityFile of [
    'internal/agent/openui/registered_capabilities.json',
    'internal/capability/registry.go',
    'internal/operations/config.go',
  ]) {
    assert.deepEqual(scopeOf([agentOrCapabilityFile]), {
      go: true,
      frontend: true,
      browser: true,
      docker: false,
      docs: false,
    }, agentOrCapabilityFile);
  }
  assert.deepEqual(scopeOf(['migrations/020_example.sql']), {
    go: true,
    frontend: true,
    browser: true,
    docker: false,
    docs: false,
  });
  assert.deepEqual(scopeOf(['docs/openapi/swagger.json']), {
    go: true,
    frontend: true,
    browser: false,
    docker: false,
    docs: true,
  });
  // Pure Go unit tests (other than demo_export_test.go) never alter binaries or browser behavior.
  assert.deepEqual(scopeOf(['internal/api/dashboard_test.go', 'internal/pricing/quote_test.go']), {
    go: true,
    frontend: false,
    browser: false,
    docker: false,
    docs: false,
  });
  assert.deepEqual(scopeOf(['internal/api/demo_export_test.go']), {
    go: true,
    frontend: true,
    browser: true,
    docker: false,
    docs: false,
  });
});

test('frontend-only changes skip Go unit tests while keeping browser and frontend gates', () => {
  assert.deepEqual(scopeOf(['apps/web/tests/logic/pricing.test.ts']), {
    go: false,
    frontend: true,
    browser: false,
    docker: false,
    docs: false,
  });
  assert.deepEqual(scopeOf(['apps/web/src/features/dashboard/DashboardPage.tsx']), {
    go: false,
    frontend: true,
    browser: true,
    docker: false,
    docs: false,
  });
  // Combined web + site edits trigger frontend, browser, and docs lanes together.
  assert.deepEqual(scopeOf(['apps/web/src/features/dashboard/DashboardPage.tsx', 'apps/site/landing/render.mjs']), {
    go: false,
    frontend: true,
    browser: true,
    docker: false,
    docs: true,
  });
  // Shared API contracts and apps/web/public assets are also read by Go tests.
  assert.deepEqual(scopeOf(['scripts/acceptance/contracts/warmup.json']), {
    go: true,
    frontend: true,
    browser: true,
    docker: false,
    docs: false,
  });
  assert.deepEqual(scopeOf(['apps/web/index.html']), {
    go: true,
    frontend: true,
    browser: true,
    docker: false,
    docs: false,
  });
  // Vite build plugins and demo/site-worker scripts run frontend + browser checks.
  for (const script of [
    'scripts/build/compact-locales.mjs',
    'scripts/build/sync-lobe-icons.mjs',
    'scripts/dev/api-target.mjs',
    'scripts/dev/dev-base-redirect.mjs',
    'scripts/build/build-demo.mjs',
    'scripts/build/generate-demo-data.mjs',
    'scripts/verify/bundle-reference.json',
  ]) {
    assert.deepEqual(scopeOf([script]), {
      go: false,
      frontend: true,
      browser: true,
      docker: false,
      docs: false,
    }, script);
  }
  for (const siteRuntime of [
    'scripts/build/build-site.mjs',
    'apps/site/worker.mjs',
    'apps/site/wrangler.jsonc',
  ]) {
    assert.deepEqual(scopeOf([siteRuntime]), {
      go: false,
      frontend: true,
      browser: true,
      docker: false,
      docs: true,
    }, siteRuntime);
  }
  for (const docsSyncScript of ['scripts/build/sync-docs-site.mjs', 'scripts/build/build-site.test.mjs']) {
    assert.deepEqual(scopeOf([docsSyncScript]), {
      go: false,
      frontend: false,
      browser: false,
      docker: false,
      docs: true,
    }, docsSyncScript);
  }
});

test('container, lockfile, CI, and unrecognized changes trigger docker or full verification conservatively', () => {
  for (const file of ['Dockerfile', 'deploy/native/base-path.sh', 'deploy/native/healthcheck.sh']) {
    assert.deepEqual(scopeOf([file]), {
      go: false,
      frontend: false,
      browser: false,
      docker: true,
      docs: false,
    }, file);
  }
  for (const file of ['deploy/compose/compose.full.yml', 'deploy/native/native.env.example', 'deploy/native/nginx.conf']) {
    assert.deepEqual(scopeOf([file]), {
      go: false,
      frontend: true,
      browser: false,
      docker: false,
      docs: false,
    }, file);
  }
  for (const file of ['.github/workflows/release.yml', '.github/workflows/maintenance.yml']) {
    assert.deepEqual(scopeOf([file]), {
      go: false,
      frontend: false,
      browser: false,
      docker: false,
      docs: false,
    }, file);
  }
  assert.deepEqual(scopeOf(['pnpm-lock.yaml']), {
    go: true,
    frontend: true,
    browser: true,
    docker: true,
    docs: true,
  });
  assert.deepEqual(scopeOf(['.github/workflows/ci.yml']), {
    go: true,
    frontend: true,
    browser: true,
    docker: true,
    docs: true,
  });
  assert.deepEqual(scopeOf(['packages/config/tsconfig.base.json']), {
    go: true,
    frontend: true,
    browser: true,
    docker: true,
    docs: true,
  });
  assert.deepEqual(scopeOf(['scripts/verify/run-gates.mjs']), {
    go: true,
    frontend: true,
    browser: true,
    docker: true,
    docs: true,
  });
  assert.deepEqual(scopeOf(['unexpected/new-top-level.txt']), {
    go: true,
    frontend: true,
    browser: true,
    docker: true,
    docs: true,
  });
});

test('decideRunScope handles main pushes, full-ci labels, and base-diff failures safely', () => {
  const diffReturning = (files) => () => `${files.join('\0')}\0`;

  // Ordinary main push runs full verification without paying docker cost unless container inputs changed.
  assert.deepEqual(
    decideRunScope({ EVENT: 'push', REF: 'refs/heads/main', BASE: 'abc123' }, diffReturning(['internal/quota/a.go'])),
    { go: true, frontend: true, browser: true, docker: false, docs: true, full: true, fileCount: 1 },
  );
  assert.deepEqual(
    decideRunScope({ EVENT: 'push', REF: 'refs/heads/main', BASE: 'abc123' }, diffReturning(['Dockerfile'])),
    { go: true, frontend: true, browser: true, docker: true, docs: true, full: true, fileCount: 1 },
  );

  // Full-ci label forces every lane including docker and full browser acceptance.
  assert.deepEqual(
    decideRunScope({ EVENT: 'pull_request', BASE: 'abc123', LABELS: '["full-ci"]' }, diffReturning(['README.md'])),
    { go: true, frontend: true, browser: true, docker: true, docs: true, full: true, fileCount: null },
  );

  // Missing or zero base SHA, or failing git diff, fails closed to full verification.
  assert.deepEqual(
    decideRunScope({ EVENT: 'pull_request', BASE: '0000000000000000000000000000000000000000' }),
    { go: true, frontend: true, browser: true, docker: true, docs: true, full: true, fileCount: null },
  );
  assert.deepEqual(
    decideRunScope({ EVENT: 'pull_request', BASE: 'abc123' }, () => { throw new Error('git diff failed'); }),
    { go: true, frontend: true, browser: true, docker: true, docs: true, full: true, fileCount: null },
  );
});

test('decideRunScope reads live PR labels so gh pr create --label full-ci and reruns pick up full-ci without a labeled trigger', () => {
  const calls = [];
  const execStub = (bin, args) => {
    calls.push([bin, args]);
    if (bin === 'gh') return '["feat","full-ci"]\n';
    return 'README.md\0';
  };

  assert.deepEqual(
    decideRunScope({
      EVENT: 'pull_request',
      BASE: 'abc123',
      LABELS: '[]',
      PR_NUMBER: '1001',
      GITHUB_REPOSITORY: 'WizisCool/oh-my-cpa',
      GH_TOKEN: 'test-token',
    }, execStub),
    { go: true, frontend: true, browser: true, docker: true, docs: true, full: true, fileCount: null },
  );
  assert.deepEqual(calls, [
    ['gh', ['api', 'repos/WizisCool/oh-my-cpa/pulls/1001', '--jq', '[.labels[].name]']],
  ]);

  // If event labels already include full-ci, avoid an extra API call.
  calls.length = 0;
  assert.deepEqual(
    decideRunScope({
      EVENT: 'pull_request',
      BASE: 'abc123',
      LABELS: '["full-ci"]',
      PR_NUMBER: '1001',
      GITHUB_REPOSITORY: 'WizisCool/oh-my-cpa',
      GH_TOKEN: 'test-token',
    }, execStub),
    { go: true, frontend: true, browser: true, docker: true, docs: true, full: true, fileCount: null },
  );
  assert.deepEqual(calls, []);

  // A transient gh API failure falls back to event labels and normal path scope rather than failing CI.
  const failingGhStub = (bin) => {
    if (bin === 'gh') throw new Error('502 Bad Gateway');
    return 'internal/quota/forecast.go\0';
  };
  assert.deepEqual(
    decideRunScope({
      EVENT: 'pull_request',
      BASE: 'abc123',
      LABELS: '["fix"]',
      PR_NUMBER: '1001',
      GITHUB_REPOSITORY: 'WizisCool/oh-my-cpa',
      GH_TOKEN: 'test-token',
    }, failingGhStub),
    { go: true, frontend: false, browser: true, docker: false, docs: false, full: false, fileCount: 1 },
  );
});

test('workflow policy rejects ci.yml labeled triggers and bare always() gate jobs while passing checked-in workflows', () => {
  const brokenCi = {
    on: { pull_request: { branches: ['main'], types: ['opened', 'synchronize', 'labeled'] } },
    jobs: {
      changes: { steps: [] },
      static: { needs: ['changes'], if: 'always()', steps: [] },
    },
  };
  const problems = pinningProblems('ci.yml', brokenCi);
  assert.ok(problems.some((line) => line.includes('pull_request.types must not include "labeled"')), problems.join('\n'));
  assert.ok(problems.some((line) => line.includes('must guard against cancellation with !cancelled()')), problems.join('\n'));

  for (const name of ['ci.yml', 'release.yml', 'pr-labeler.yml']) {
    const parsed = YAML.parse(fs.readFileSync(new URL(`../../.github/workflows/${name}`, import.meta.url), 'utf8'));
    assert.deepEqual(pinningProblems(name, parsed), [], name);
  }
});
