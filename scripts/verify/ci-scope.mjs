/**
 * Decides which CI lanes a run needs from the changed files.
 *
 * A pull request runs only the lanes its paths reach; main pushes, merge queues,
 * scheduled runs, manual dispatches, and `full-ci` PRs run full verification.
 * Anything unrecognized widens to every lane so an unfamiliar path never skips a check.
 *
 * Prints `go=`, `frontend=`, `browser=`, `docker=`, `docs=`, and `full=` lines for `$GITHUB_OUTPUT`.
 */
import { execFileSync } from 'node:child_process';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

export const SHARED_INPUTS = /^(?:package\.json|pnpm-lock\.yaml|pnpm-workspace\.yaml|\.node-version|packages\/config\/.*|scripts\/verify\/tools-versions\.json|\.github\/workflows\/ci\.yml|\.github\/actions\/.*|scripts\/verify\/ci-scope\.(?:mjs|test\.mjs)|scripts\/verify\/run-gates\.mjs)$/;

const DOCKER_INPUTS = /^(?:Dockerfile|\.dockerignore|deploy\/native\/(?:base-path|healthcheck)\.sh)$/;
const GO_TEST_ONLY = /_test\.go$/;
const GO_DEMO_EXPORT_TEST = /^internal\/api\/demo_export_test\.go$/;
const GO_ONLY = /(?:\.go$|^go\.(?:mod|sum)$|^\.golangci\.yml$|^\.swaggo$|^(?:cmd|internal|migrations)\/|^scripts\/fixture\/)/;
const GO_CROSS_FRONTEND = /^(?:internal\/(?:agent|api|capability|demo|domain|operations|web)\/|migrations\/|^\.swaggo$|go\.(?:mod|sum)$)/;
const OPENAPI_SPEC = /^docs\/openapi\/swagger\.json$/;
const GO_READS_WEB = /^(?:scripts\/acceptance\/contracts\/|apps\/web\/public\/|apps\/web\/index\.html$)/;
const WEB_TEST_ONLY = /^apps\/web\/tests\//;
const WEB = /^(?:apps\/web\/|vitest\.config\.[cm]?[jt]s$|deploy\/cloudflare\/|scripts\/acceptance\/|scripts\/dev\/(?:api-target|dev-base-redirect|fake-cpa)\.mjs$|scripts\/verify\/(?:browser-acceptance|install-chromium|check-bundle-budget|bundle-[^/]+)\.(?:mjs|json)$|scripts\/build\/(?:build-demo|compact-locales|generate-demo-data|sync-web-dist|sync-lobe-icons|bundle-graph|generate-lucide-icons|sync-lobe-icon-catalog|sync-brand)\.(?:mjs|ts)$)/;
const SITE_WORKER_OR_BUNDLER = /^(?:apps\/site\/(?:worker(?:\.test)?\.mjs$|wrangler\.jsonc$)|scripts\/build\/build-site\.mjs$)/;
const SITE_DOCS_SCRIPTS = /^scripts\/build\/(?:sync-docs-site\.mjs|build-site\.test\.mjs|render-social-cards\.mjs)$/;
const SITE_STATIC_DOCS = /^apps\/site\/(?:docs\/|landing\/|api-reference\/|og\/|site-meta\.mjs$|_headers$)/;
// The landing page mirrors the console's font stacks and platform selection.
const DOCS_SHARED_WEB = /^(?:apps\/web\/src\/(?:shared\/assets\/brand\/|index\.css$|shared\/types\/fonts\.ts$)|apps\/web\/public\/favicon\.svg$)/;
const DOCS_INPUTS = /^(?:README(?:\.zh-CN)?\.md|CONTRIBUTING\.md|docs\/(?:quickstart|how-it-works|install(?:-for-agents)?|operations|pricing|agent-capabilities|cpa-v8-compat)\.md|docs\/(?:install|operate|features|reference|ops)\/.*\.md|docs\/zh\/.*\.md|docs\/dev\/(?:architecture|domain-language)\.md|docs\/images\/readme\/.*\.webp)$/;
const DEPLOY_CONFIG = /^(?:deploy\/compose\/[^/]+\.ya?ml$|deploy\/native\/(?:native\.env\.example|nginx\.conf)$|\.env\.example$)/;
const NON_CI_WORKFLOW = /^\.github\/workflows\/(?!ci\.yml$).+\.ya?ml$/;
const SCRIPTS_OTHER = /^scripts\/(?!README\.md$).+/;
// Always verified by the unconditional `static-repo` lane (workflow lint, docs links, secret scan).
const REPO_HYGIENE = /(?:^[^/]+\.md$|^docs\/|^scripts\/README\.md$|^\.coderabbit\.yaml$|^lychee\.toml$|^gitleaks\.toml$|^LICENSE$|^\.(?:editorconfig|gitignore|gitattributes)$|^\.github\/(?:CODEOWNERS|ISSUE_TEMPLATE\/.*|PULL_REQUEST_TEMPLATE(?:\.md|\/.*))$)/;

export function scopeOf(files) {
  let go = false;
  let frontend = false;
  let browser = false;
  let docker = false;
  let docs = false;

  for (const file of files) {
    if (SHARED_INPUTS.test(file)) {
      return { go: true, frontend: true, browser: true, docker: true, docs: true };
    }
    let matched = false;
    if (DOCKER_INPUTS.test(file)) {
      docker = true;
      matched = true;
    }
    if (GO_ONLY.test(file)) {
      go = true;
      const isPureGoTest = GO_TEST_ONLY.test(file) && !GO_DEMO_EXPORT_TEST.test(file);
      if (!isPureGoTest) {
        browser = true;
        if (GO_CROSS_FRONTEND.test(file)) frontend = true;
      }
      matched = true;
    }
    if (GO_READS_WEB.test(file)) {
      go = true;
      frontend = true;
      browser = true;
      matched = true;
    }
    if (WEB.test(file)) {
      frontend = true;
      if (!WEB_TEST_ONLY.test(file)) {
        browser = true;
      }
      if (DOCS_SHARED_WEB.test(file)) docs = true;
      matched = true;
    }
    if (SITE_WORKER_OR_BUNDLER.test(file)) {
      frontend = true;
      browser = true;
      docs = true;
      matched = true;
    }
    if (SITE_DOCS_SCRIPTS.test(file)) {
      docs = true;
      matched = true;
    }
    if (SITE_STATIC_DOCS.test(file)) {
      docs = true;
      matched = true;
    }
    if (DOCS_INPUTS.test(file)) {
      docs = true;
      matched = true;
    }
    if (DEPLOY_CONFIG.test(file)) {
      frontend = true;
      matched = true;
    }
    if (NON_CI_WORKFLOW.test(file)) {
      // Verified unconditionally by static-repo (actionlint + commit-SHA pin checks).
      matched = true;
    }
    if (SCRIPTS_OTHER.test(file) && !SITE_WORKER_OR_BUNDLER.test(file) && !SITE_DOCS_SCRIPTS.test(file)) {
      frontend = true;
      if (file === 'scripts/verify/docker-smoke.mjs') docker = true;
      matched = true;
    }
    if (OPENAPI_SPEC.test(file)) {
      go = true;
      frontend = true;
      docs = true;
      matched = true;
    }
    if (!matched && REPO_HYGIENE.test(file)) {
      matched = true;
    }
    if (!matched) {
      return { go: true, frontend: true, browser: true, docker: true, docs: true };
    }
  }

  return { go, frontend, browser, docker, docs };
}

function changedFiles(base, execute = execFileSync) {
  if (!base || /^0+$/.test(base)) return undefined;
  try {
    return execute('git', ['diff', '--name-only', '--no-renames', '-z', `${base}...HEAD`], { encoding: 'utf8' })
      .split('\0').filter(Boolean);
  } catch {
    return undefined;
  }
}

const PR_NUMBER_PATTERN = /^\d+$/;
const REPOSITORY_PATTERN = /^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/;

function parseLabels(raw) {
  try {
    const parsed = JSON.parse(raw || '[]');
    return Array.isArray(parsed) ? parsed.filter((value) => typeof value === 'string') : [];
  } catch {
    return [];
  }
}

function readLivePullRequestLabels(env, execute) {
  if (!env.GH_TOKEN || !PR_NUMBER_PATTERN.test(env.PR_NUMBER || '') || !REPOSITORY_PATTERN.test(env.GITHUB_REPOSITORY || '')) {
    return [];
  }
  try {
    const output = execute(
      'gh',
      ['api', `repos/${env.GITHUB_REPOSITORY}/pulls/${env.PR_NUMBER}`, '--jq', '[.labels[].name]'],
      { encoding: 'utf8', timeout: 10_000 },
    );
    return parseLabels(output);
  } catch (error) {
    console.error(`[ci-scope] live PR label lookup failed; using event labels: ${error?.message || error}`);
    return [];
  }
}

export function decideRunScope(env, execute = execFileSync) {
  const isMainPush = env.EVENT === 'push' && env.REF === 'refs/heads/main';
  const isPullRequest = env.EVENT === 'pull_request';
  const eventLabels = parseLabels(env.LABELS);
  const labels = isPullRequest && !eventLabels.includes('full-ci')
    ? [...new Set([...eventLabels, ...readLivePullRequestLabels(env, execute)])]
    : eventLabels;

  const hasFullLabel = isPullRequest && labels.includes('full-ci');
  const isFull = !isPullRequest || hasFullLabel;

  if (hasFullLabel || env.EVENT === 'schedule' || env.EVENT === 'workflow_dispatch') {
    return { go: true, frontend: true, browser: true, docker: true, docs: true, full: true, fileCount: null };
  }

  const files = changedFiles(env.BASE, execute);
  if (!files) {
    return { go: true, frontend: true, browser: true, docker: true, docs: true, full: true, fileCount: null };
  }

  const scope = scopeOf(files);
  if (isMainPush || isFull) {
    return { go: true, frontend: true, browser: true, docker: scope.docker, docs: true, full: true, fileCount: files.length };
  }
  return { ...scope, full: false, fileCount: files.length };
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const result = decideRunScope(process.env);
  for (const key of ['go', 'frontend', 'browser', 'docker', 'docs', 'full']) {
    console.log(`${key}=${result[key]}`);
  }
  const origin = result.fileCount === null ? 'full run' : `${result.fileCount} changed files`;
  console.error(`[ci-scope] ${origin}: go=${result.go} frontend=${result.frontend} browser=${result.browser} docker=${result.docker} docs=${result.docs} full=${result.full}`);
}
