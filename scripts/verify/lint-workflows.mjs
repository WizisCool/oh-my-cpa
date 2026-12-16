import fs from 'node:fs';
import path from 'node:path';
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { parseDocument } from 'yaml';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
const workflowDirectory = path.join(root, '.github', 'workflows');
const actionDirectory = path.join(root, '.github', 'actions');
const version = '1.7.12';

/**
 * The supply-chain rules actionlint does not check: an action is pinned to a commit,
 * because a tag can be moved under a release, and a checkout does not leave its token
 * in the working tree for later steps to read.
 */
function extractWorkflowExpressions(text) {
  const expressions = [];
  let cursor = 0;
  while (cursor < text.length) {
    const start = text.indexOf('${{', cursor);
    if (start === -1) break;
    let index = start + 3;
    let inString = false;
    while (index < text.length) {
      const ch = text[index];
      if (inString) {
        if (ch === '\'') {
          if (text[index + 1] === '\'') {
            index += 2;
            continue;
          }
          inString = false;
        }
        index += 1;
        continue;
      }
      if (ch === '\'') {
        inString = true;
        index += 1;
        continue;
      }
      if (ch === '}' && text[index + 1] === '}') {
        expressions.push(text.slice(start + 3, index));
        index += 2;
        break;
      }
      index += 1;
    }
    if (index >= text.length && text.slice(index - 2, index) !== '}}') {
      expressions.push(text.slice(start + 3));
    }
    cursor = index;
  }
  return expressions;
}

export function pinningProblems(file, workflow) {
  const problems = [];
  const jobs = workflow.runs?.using === 'composite' ? { composite: workflow.runs } : workflow.jobs ?? {};
  for (const [jobName, job] of Object.entries(jobs)) {
    for (const step of [job, ...(job.steps ?? [])]) {
      if (!step.uses || step.uses.startsWith('./')) continue;
      if (!/@[a-f0-9]{40}$/.test(step.uses)) problems.push(`${file} ${jobName}: ${step.uses} is not pinned to a commit`);
      if (step.uses.startsWith('actions/checkout@') && step.with?.['persist-credentials'] !== false) {
        problems.push(`${file} ${jobName}: checkout must set persist-credentials: false`);
      }
    }
  }
  // The release signing key signs what every installation trusts, so no job but the one
  // that signs the manifest may see it.
  for (const [jobName, job] of Object.entries(jobs)) {
    const isSigningJob = file === 'release.yml' && jobName === 'release';
    if (!isSigningJob && JSON.stringify(job).includes('secrets.RELEASE_SIGNING_KEY')) {
      problems.push(`${file} ${jobName}: only the release job may read RELEASE_SIGNING_KEY`);
    }
  }
  // PR label mutations happen via separate API calls right after `opened` (for example
  // `gh pr create --label`). Triggering `ci.yml` on `labeled` starts colliding runs in the
  // same concurrency group; gate jobs using bare `always()` then still run on the cancelled
  // run and emit false `failure` check-runs that block merge.
  if (file === 'ci.yml') {
    const prTypes = workflow.on?.pull_request?.types;
    if (Array.isArray(prTypes) && prTypes.includes('labeled')) {
      problems.push(`${file}: pull_request.types must not include "labeled" (reads live PR labels in changes instead)`);
    }
  }
  if (file === 'ci.yml' || file === 'release.yml') {
    for (const [jobName, job] of Object.entries(jobs)) {
      if (!job.needs || typeof job.if !== 'string') continue;
      if (/\balways\s*\(\s*\)/.test(job.if) && !/!\s*cancelled\s*\(\s*\)/.test(job.if)) {
        problems.push(`${file} ${jobName}: dependent job must guard against cancellation with !cancelled() instead of bare always()`);
      }
    }
  }
  // pull_request_target runs with base-repo write credentials on fork PRs, so it must never
  // check out PR code, hold contents: write, or interpolate untrusted PR metadata into steps.
  const usesPullRequestTarget = workflow.on === 'pull_request_target'
    || (Array.isArray(workflow.on) && workflow.on.includes('pull_request_target'))
    || Boolean(workflow.on && typeof workflow.on === 'object' && Object.prototype.hasOwnProperty.call(workflow.on, 'pull_request_target'));
  if (usesPullRequestTarget) {
    const hasContentsWrite = (perms) => perms === 'write-all' || perms?.contents === 'write';
    if (hasContentsWrite(workflow.permissions)) {
      problems.push(`${file}: pull_request_target workflow must not grant contents: write`);
    }
    const untrustedPrRef = /\bgithub(?:\.event|\[\s*['"]event['"]\s*\])(?:\.pull_request|\[\s*['"]pull_request['"]\s*\])(?:\.(?:title|body|head\b)|\[\s*['"](?:title|body|head)['"]\s*\])/i;
    const hasUntrustedPrInterpolation = (value) => typeof value === 'string'
      && extractWorkflowExpressions(value).some((expr) => untrustedPrRef.test(expr));
    for (const [jobName, job] of Object.entries(jobs)) {
      if (hasContentsWrite(job.permissions)) {
        problems.push(`${file} ${jobName}: pull_request_target job must not grant contents: write`);
      }
      for (const step of [job, ...(job.steps ?? [])]) {
        if (typeof step.uses === 'string' && step.uses.startsWith('actions/checkout@')) {
          problems.push(`${file} ${jobName}: pull_request_target workflow must not check out code`);
        }
        if (hasUntrustedPrInterpolation(step.run)) {
          problems.push(`${file} ${jobName}: pull_request_target step must not interpolate untrusted PR metadata into run`);
        }
        if (step.with && typeof step.with === 'object') {
          for (const [inputName, value] of Object.entries(step.with)) {
            if (hasUntrustedPrInterpolation(value)) {
              problems.push(`${file} ${jobName}: pull_request_target step must not interpolate untrusted PR metadata into with.${inputName}`);
            }
          }
        }
      }
    }
  }
  return problems;
}

export function runWorkflowLint(execute = execFileSync) {
  const binary = process.env.ACTIONLINT_BIN
    || path.join(execute('go', ['env', 'GOPATH'], { encoding: 'utf8', cwd: root }).trim(), 'bin', process.platform === 'win32' ? 'actionlint.exe' : 'actionlint');
  const reported = execute(binary, ['-version'], { encoding: 'utf8' });
  if (!reported.startsWith('v' + version + '\n')) throw new Error(`actionlint must be ${version}; install github.com/rhysd/actionlint/cmd/actionlint@v${version}`);
  const files = fs.readdirSync(workflowDirectory).filter(file => /\.ya?ml$/.test(file));
  const documents = files.map(file => {
    const document = parseDocument(fs.readFileSync(path.join(workflowDirectory, file), 'utf8'), { uniqueKeys: true });
    if (document.errors.length) throw new Error(document.errors.map(error => error.message).join('\n'));
    return { file, document };
  });
  const problems = documents.flatMap(({ file, document }) => pinningProblems(file, document.toJS()));
  // Moving setup into local composites must not create a gap in action pinning.
  for (const directory of fs.readdirSync(actionDirectory)) {
    for (const name of ['action.yml', 'action.yaml']) {
      const file = path.join(actionDirectory, directory, name);
      if (!fs.existsSync(file)) continue;
      const document = parseDocument(fs.readFileSync(file, 'utf8'), { uniqueKeys: true });
      if (document.errors.length) throw new Error(document.errors.map(error => error.message).join('\n'));
      problems.push(...pinningProblems(file, document.toJS()));
    }
  }
  if (problems.length) throw new Error(problems.join('\n'));
  for (const { file, document } of documents) {
    // Only the newer GitHub queue key is normalized for the pinned actionlint schema.
    // Preserve the actual filename so actionlint can resolve local action inputs.
    document.deleteIn(['concurrency', 'queue']);
    execute(binary, ['-shellcheck=', '-stdin-filename', path.join(workflowDirectory, file), '-'], {
      cwd: root, input: document.toString({ lineWidth: 0 }), stdio: ['pipe', 'inherit', 'inherit'],
    });
  }
  console.log(`actionlint ${version}: ${files.length} workflows and composite action pins passed`);
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) runWorkflowLint();
