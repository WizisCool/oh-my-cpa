import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { execFileSync } from 'node:child_process';
import { buildNativeRelease, buildNativeTarget, buildNativeWeb, createNativePlan, finalizeNativeRelease, packageNativeArchive, parseNativeArgs, runRequiredTool, validateEmbeddedConsole, writeReleaseChecksums, verifyReleaseAssets } from './native-release.mjs';

const ARCHIVE_DOCUMENTS = ['LICENSE', 'README.md', 'README.zh-CN.md', 'docs/install.md',
  'docs/install-for-agents.md', 'docs/install/native.md', 'docs/install/standalone.md',
  'docs/install/upgrade.md', 'docs/install/troubleshooting.md', 'docs/operations.md',
  'docs/operate/keys.md', 'docs/operate/ports-storage.md', 'docs/operate/time-zone.md', 'docs/operate/updates.md',
  'docs/reference/environment.md', 'docs/ops/sqlite-operations.md'];
const PLAN = createNativePlan('v0.1.2', '0.1.2', '0.1.2');
const FIXTURE_COMMIT = 'a'.repeat(40);
const FIXTURE_BUILT_AT = new Date(1720000000 * 1000).toISOString().replace(/\.\d{3}Z$/, 'Z');
const PLAN_WITH_METADATA = createNativePlan('v0.1.2', '0.1.2', '0.1.2', { commit: FIXTURE_COMMIT, builtAt: FIXTURE_BUILT_AT });
function runWithDirectory(run) {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'omc-release-test-'));
  try { run(directory); } finally { fs.rmSync(directory, { recursive: true, force: true }); }
}

test('native matrix is exactly CPA OS/architecture coverage with stable names and injected versions', () => {
  assert.deepEqual(PLAN.map(target => `${target.goos}/${target.goarch}`), [
    'darwin/amd64', 'darwin/arm64', 'windows/amd64', 'windows/arm64',
    'linux/amd64', 'linux/arm64', 'freebsd/amd64', 'freebsd/arm64',
  ]);
  for (const target of PLAN) {
    assert.equal(target.binary, target.goos === 'windows' ? 'oh-my-cpa.exe' : 'oh-my-cpa');
    assert.equal(target.archive, `oh-my-cpa_0.1.2_${target.goos}_${target.goarch}.${target.goos === 'windows' ? 'zip' : 'tar.gz'}`);
    assert.ok(target.buildArgs.includes('timetzdata'));
    assert.ok(target.buildArgs.includes('-s -w -X github.com/oh-my-cpa/oh-my-cpa/internal/config.BuildVersion=v0.1.2'));
  }
  for (const target of PLAN_WITH_METADATA) {
    assert.ok(target.buildArgs.includes(
      `-s -w -X github.com/oh-my-cpa/oh-my-cpa/internal/config.BuildVersion=v0.1.2 -X github.com/oh-my-cpa/oh-my-cpa/internal/config.BuildCommit=${FIXTURE_COMMIT} -X github.com/oh-my-cpa/oh-my-cpa/internal/config.BuiltAt=${FIXTURE_BUILT_AT}`,
    ));
  }
  for (const tag of ['v0.1.2-rc.1', 'v01.1.2', '0.1.2', 'v0.1.2\nbad']) {
    assert.throws(() => createNativePlan(tag, '0.1.2', '0.1.2'));
  }
  assert.throws(() => createNativePlan('v0.1.2', '0.1.1', '0.1.2'));
  assert.throws(() => createNativePlan('v0.1.2', '0.1.2', '0.1.1'));
});

test('native packaging refuses a placeholder, missing entry or external script', () => runWithDirectory(directory => {
  for (const html of ['<html>backend placeholder</html>', '<script src="https://cdn.example/entry.js"></script>',
    '<script src="./assets/missing.js"></script>']) {
    fs.writeFileSync(path.join(directory, 'index.html'), html);
    assert.throws(() => validateEmbeddedConsole(directory));
  }
  fs.mkdirSync(path.join(directory, 'assets'));
  fs.writeFileSync(path.join(directory, 'assets/entry-hash.js'), 'console.log("built")');
  fs.writeFileSync(path.join(directory, 'index.html'), '<script type="module" src="./assets/entry-hash.js"></script>');
  validateEmbeddedConsole(directory);
}));

test('release integrity rejects missing, unexpected, empty, symlinked or corrupt assets', () => runWithDirectory(directory => {
  const names = [...PLAN.map(target => target.archive), 'compose.full.yml', 'compose.omc.yml', 'cpa.config.example.yaml'];
  for (const name of names) fs.writeFileSync(path.join(directory, name), name);
  writeReleaseChecksums(directory, PLAN);
  verifyReleaseAssets(directory, PLAN);
  const victim = path.join(directory, names[0]);
  for (const content of ['changed', '']) {
    fs.writeFileSync(victim, content);
    assert.throws(() => verifyReleaseAssets(directory, PLAN));
  }
  fs.unlinkSync(victim);
  assert.throws(() => verifyReleaseAssets(directory, PLAN));
  fs.symlinkSync(path.join(directory, names[1]), victim);
  assert.throws(() => verifyReleaseAssets(directory, PLAN));
  fs.unlinkSync(victim);
  fs.writeFileSync(victim, names[0]);
  fs.writeFileSync(path.join(directory, 'extra.tar.gz'), 'unexpected');
  assert.throws(() => verifyReleaseAssets(directory, PLAN));
  fs.unlinkSync(path.join(directory, 'extra.tar.gz'));
  fs.appendFileSync(path.join(directory, 'checksums.txt'), '../unsafe\n');
  assert.throws(() => verifyReleaseAssets(directory, PLAN));
}));

test('GNU tar treats drive-letter archive paths as local files', () => {
  const target = PLAN.find(target => target.goos === 'linux');
  const staging = 'C:\\OMC release\\staging';
  const output = 'C:\\OMC release\\output';
  const commands = [];
  packageNativeArchive(target, staging, output, 1720000000, (command, args, options) => {
    commands.push({ command, args, options });
  });
  assert.equal(commands.length, 1);
  const command = commands[0];
  assert.equal(command.command, 'tar');
  assert.ok(command.args.includes('--force-local'), 'A colon in an archive path must not enable a remote shell');
  assert.equal(command.args[command.args.indexOf('-czf') + 1], path.join(output, target.archive));
  assert.equal(command.args[command.args.indexOf('-C') + 1], staging);
  for (const argument of ['--sort=name', '--mtime=@1720000000', '--owner=0', '--group=0', '--numeric-owner']) {
    assert.ok(command.args.includes(argument), `Deterministic archive setting is missing: ${argument}`);
  }
});

test('tar and zip archives extract the exact payload with executable permission on Unix', () => runWithDirectory(directory => {
  for (const goos of ['linux', 'windows']) {
    const target = { ...PLAN.find(target => target.goos === goos) };
    // A relative colon-bearing name exercises GNU tar's remote-host parsing on Unix too.
    const hasDriveLetterFixture = goos === 'linux' && process.platform !== 'win32';
    if (hasDriveLetterFixture) target.archive = `C:${target.archive}`;
    const staging = path.join(directory, goos);
    fs.mkdirSync(staging);
    for (const name of [target.binary, ...ARCHIVE_DOCUMENTS, '.env.example']) {
      fs.mkdirSync(path.dirname(path.join(staging, name)), { recursive: true });
      fs.writeFileSync(path.join(staging, name), name, { mode: name === target.binary ? 0o755 : 0o644 });
    }
    packageNativeArchive(target, staging, hasDriveLetterFixture ? '.' : directory, 1720000000,
      (command, args, options) => execFileSync(command, args, { ...options, cwd: options.cwd ?? directory }));
    const extracted = path.join(directory, `${goos}-extracted`);
    fs.mkdirSync(extracted);
    if (goos === 'windows') runRequiredTool('unzip', () => execFileSync('unzip', ['-q', path.join(directory, target.archive), '-d', extracted]));
    else execFileSync('tar', ['--force-local', '-xzf', hasDriveLetterFixture ? target.archive : path.join(directory, target.archive),
      '-C', extracted], { cwd: directory });
    assert.deepEqual(fs.readdirSync(extracted, { recursive: true }).sort(), fs.readdirSync(staging, { recursive: true }).sort());
    for (const name of [...ARCHIVE_DOCUMENTS, '.env.example']) assert.equal(fs.readFileSync(path.join(extracted, name), 'utf8'), name);
    assert.equal(fs.readFileSync(path.join(extracted, target.binary), 'utf8'), target.binary);
    if (process.platform !== 'win32' && goos !== 'windows') assert.equal(fs.statSync(path.join(extracted, target.binary)).mode & 0o777, 0o755);
  }
}));

test('native environment template preserves embedded identity and requires operator-owned secrets', () => {
  const source = fs.readFileSync(new URL('../../deploy/native/native.env.example', import.meta.url), 'utf8');
  assert.ok(!source.includes('OMCPA_VERSION='));
  assert.ok(source.includes('OMCPA_LISTEN_ADDR=127.0.0.1:8080'));
  assert.ok(source.includes('OMCPA_DATA_DIR=./data'));
  assert.ok(source.includes('OMCPA_MASTER_KEY=replace-me'));
  const placeholder = /^OMCPA_MASTER_KEY=(.+)$/m.exec(source)[1];
  assert.ok(placeholder.length < 32, 'Template must fail key validation until the operator supplies a key');
  assert.ok(source.includes('OMCPA_CPA_MANAGEMENT_KEY=replace-with-'));
});


test('native builder embeds once before all Go targets, cleans stale files and pins target environments', () => runWithDirectory(root => {
  fs.mkdirSync(path.join(root, 'apps', 'web'), { recursive: true });
  fs.mkdirSync(path.join(root, 'deploy', 'compose'), { recursive: true });
  fs.mkdirSync(path.join(root, 'deploy', 'native'), { recursive: true });
  fs.mkdirSync(path.join(root, 'tmp/native-release'), { recursive: true });
  fs.writeFileSync(path.join(root, 'tmp/native-release', 'stale.tar.gz'), 'stale');
  for (const directory of [root, path.join(root, 'apps', 'web')]) {
    fs.writeFileSync(path.join(directory, 'package.json'), JSON.stringify({ version: '0.1.2' }));
  }
  for (const name of ARCHIVE_DOCUMENTS) {
    fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
    fs.writeFileSync(path.join(root, name), name);
  }
  fs.writeFileSync(path.join(root, 'deploy', 'native', 'native.env.example'), 'native.env.example');
  for (const name of ['compose.full.yml', 'compose.omc.yml', 'cpa.config.example.yaml']) {
    fs.writeFileSync(path.join(root, 'deploy', 'compose', name), name);
  }
  const commands = [];
  const execute = (command, args, options) => {
    commands.push({ command, args, options });
    if (command === 'git') return `1720000000 ${FIXTURE_COMMIT}\n`;
    if (command === 'pnpm') {
      const consoleDirectory = path.join(root, 'internal/web/dist');
      fs.mkdirSync(path.join(consoleDirectory, 'assets'), { recursive: true });
      fs.writeFileSync(path.join(consoleDirectory, 'index.html'), '<script src="./assets/index-hash.js"></script>');
      fs.writeFileSync(path.join(consoleDirectory, 'assets/index-hash.js'), 'built console');
      return;
    }
    if (command === 'go' && args[0] === 'build') {
      assert.ok(fs.existsSync(path.join(root, 'internal/web/dist/index.html')));
      assert.equal(options.env.CGO_ENABLED, '0');
      const target = PLAN_WITH_METADATA.find(target => target.goos === options.env.GOOS && target.goarch === options.env.GOARCH);
      assert.ok(target);
      assert.ok(args.includes('timetzdata'));
      assert.deepEqual(args.slice(0, target.buildArgs.length), target.buildArgs);
      fs.writeFileSync(args[args.indexOf('-o') + 1], 'executable', { mode: 0o755 });
      return;
    }
    if (command === 'go' && args[0] === 'version') {
      const build = commands.findLast(entry => entry.command === 'go' && entry.args[0] === 'build');
      return `\tbuild\tCGO_ENABLED=0\n\tbuild\tGOOS=${build.options.env.GOOS}\n\tbuild\tGOARCH=${build.options.env.GOARCH}\n`;
    }
    return execFileSync(command, args, options);
  };
  buildNativeRelease('v0.1.2', { root, execute });
  assert.equal(commands.filter(entry => entry.command === 'pnpm').length, 1);
  const buildCommands = commands.filter(entry => entry.command === 'go' && entry.args[0] === 'build');
  assert.deepEqual(buildCommands.map(entry => `${entry.options.env.GOOS}/${entry.options.env.GOARCH}`),
    PLAN.map(target => `${target.goos}/${target.goarch}`));
  assert.ok(commands.findIndex(entry => entry.command === 'pnpm') < commands.findIndex(entry => entry.command === 'go'));
  verifyReleaseAssets(path.join(root, 'tmp/native-release'), PLAN);
  let hasExecuted = false;
  assert.throws(() => buildNativeRelease('v0.1.3', { root, execute: () => { hasExecuted = true; } }));
  assert.equal(hasExecuted, false, 'Invalid identity must fail before frontend or Go execution');
  assert.throws(() => buildNativeRelease('v0.1.2', { root, execute: (command, args, options) => {
    if (command === 'go' && args[0] === 'build') throw new Error('Unsupported dependency target');
    return execute(command, args, options);
  } }), /Unsupported dependency target/);
  assert.equal(fs.existsSync(path.join(root, 'tmp/native-release/checksums.txt')), false,
    'A failed target must remove the prior output and cannot leave a publishable manifest');
}));

test('split native web, per-target, and finalize steps produce the same verified assets and fail closed on missing archives', () => runWithDirectory(root => {
  fs.mkdirSync(path.join(root, 'apps', 'web'), { recursive: true });
  fs.mkdirSync(path.join(root, 'deploy', 'compose'), { recursive: true });
  fs.mkdirSync(path.join(root, 'deploy', 'native'), { recursive: true });
  for (const directory of [root, path.join(root, 'apps', 'web')]) {
    fs.writeFileSync(path.join(directory, 'package.json'), JSON.stringify({ version: '0.1.2' }));
  }
  for (const name of ARCHIVE_DOCUMENTS) {
    fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
    fs.writeFileSync(path.join(root, name), name);
  }
  fs.writeFileSync(path.join(root, 'deploy', 'native', 'native.env.example'), 'native.env.example');
  for (const name of ['compose.full.yml', 'compose.omc.yml', 'cpa.config.example.yaml']) {
    fs.writeFileSync(path.join(root, 'deploy', 'compose', name), name);
  }
  const commands = [];
  const execute = (command, args, options) => {
    commands.push({ command, args, options });
    if (command === 'git') return `1720000000 ${FIXTURE_COMMIT}\n`;
    if (command === 'pnpm') {
      const consoleDirectory = path.join(root, 'internal/web/dist');
      fs.mkdirSync(path.join(consoleDirectory, 'assets'), { recursive: true });
      fs.writeFileSync(path.join(consoleDirectory, 'index.html'), '<script src="./assets/index-hash.js"></script>');
      fs.writeFileSync(path.join(consoleDirectory, 'assets/index-hash.js'), 'built console');
      return;
    }
    if (command === 'go' && args[0] === 'build') {
      fs.writeFileSync(args[args.indexOf('-o') + 1], 'executable', { mode: 0o755 });
      return;
    }
    if (command === 'go' && args[0] === 'version') {
      const build = commands.findLast(entry => entry.command === 'go' && entry.args[0] === 'build');
      return `\tbuild\tCGO_ENABLED=0\n\tbuild\tGOOS=${build.options.env.GOOS}\n\tbuild\tGOARCH=${build.options.env.GOARCH}\n`;
    }
    return execFileSync(command, args, options);
  };

  buildNativeWeb('v0.1.2', { root, execute });
  assert.equal(commands.filter(entry => entry.command === 'pnpm').length, 1);

  const collected = path.join(root, 'collected');
  fs.mkdirSync(collected, { recursive: true });
  for (const target of PLAN) {
    buildNativeTarget('v0.1.2', `${target.goos}/${target.goarch}`, { root, execute, skipWebBuild: true });
    const archive = path.join(root, 'tmp/native-release', target.archive);
    assert.deepEqual(fs.readdirSync(path.join(root, 'tmp/native-release')), [target.archive]);
    fs.copyFileSync(archive, path.join(collected, target.archive));
  }
  assert.equal(commands.filter(entry => entry.command === 'pnpm').length, 1, 'skipWebBuild must reuse the built SPA');

  // Finalize fails if any archive is missing before touching checksums.
  fs.rmSync(path.join(root, 'tmp/native-release'), { recursive: true, force: true });
  fs.mkdirSync(path.join(root, 'tmp/native-release'), { recursive: true });
  assert.throws(() => finalizeNativeRelease('v0.1.2', { root }), /Missing native archive/);

  for (const target of PLAN) {
    fs.copyFileSync(path.join(collected, target.archive), path.join(root, 'tmp/native-release', target.archive));
  }
  finalizeNativeRelease('v0.1.2', { root });
  verifyReleaseAssets(path.join(root, 'tmp/native-release'), PLAN);

  assert.throws(() => buildNativeTarget('v0.1.2', 'plan9/amd64', { root, execute, skipWebBuild: true }), /Unsupported native release target/);
  assert.deepEqual(parseNativeArgs([]), { mode: 'all', target: undefined, skipWebBuild: false });
  assert.deepEqual(parseNativeArgs(['--web-only']), { mode: 'web-only', target: undefined, skipWebBuild: false });
  assert.deepEqual(parseNativeArgs(['--target', 'linux/amd64', '--skip-web-build']), { mode: 'target', target: 'linux/amd64', skipWebBuild: true });
  assert.deepEqual(parseNativeArgs(['--finalize']), { mode: 'finalize', target: undefined, skipWebBuild: false });
  assert.throws(() => parseNativeArgs(['--skip-web-build']), /--skip-web-build requires --target/);
  assert.throws(() => parseNativeArgs(['--verify', '--finalize']), /Only one mode flag/);
}));
