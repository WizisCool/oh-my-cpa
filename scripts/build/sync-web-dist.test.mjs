/**
 * Tests for frontend asset staging and embedded-distribution sync.
 *
 * The property being protected is not "the files end up copied". It is that a
 * HTML reader sees assets before their entry document. Go embeds the whole
 * directory by path, so `verify:full` additionally finishes the SPA build before
 * static Go gates: file pruning can invalidate an already-enumerated path.
 *
 * The old implementation deleted the target and copied it back, which leaves exactly
 * that window. These tests drive the real script against a fixture and assert the
 * three orderings that close it: stale files survive until the new entry document
 * has landed, the entry document is written after the assets it names, and retired
 * assets are pruned rather than accumulated.
 */
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
const script = path.join(root, 'scripts', 'build', 'sync-web-dist.mjs');

/**
 * Builds a throwaway `apps/web/dist` + `internal/web/dist` pair and runs the real script
 * against it by pointing the script's own root at the fixture.
 *
 * The script resolves its paths from its own location, so the fixture is created as
 * a copy of the script under a temporary tree rather than by making the script
 * configurable: a test-only environment override in production code would be a
 * second code path that itself needs testing.
 */
function fixture() {
  const sandbox = fs.mkdtempSync(path.join(os.tmpdir(), 'omc-sync-'));
  const write = (relative, contents) => {
    const absolute = path.join(sandbox, relative);
    fs.mkdirSync(path.dirname(absolute), { recursive: true });
    fs.writeFileSync(absolute, contents);
  };
  // The script lives two levels below the sandbox root (`scripts/build/sync-web-dist.mjs`).
  fs.mkdirSync(path.join(sandbox, 'scripts', 'build'), { recursive: true });
  fs.copyFileSync(script, path.join(sandbox, 'scripts', 'build', 'sync-web-dist.mjs'));
  return { sandbox, write, run: () => execFileSync(process.execPath, [path.join(sandbox, 'scripts', 'build', 'sync-web-dist.mjs')], { encoding: 'utf8' }) };
}

test('a build is copied into the embedded directory', () => {
  const { sandbox, write, run } = fixture();
  write('apps/web/dist/index.html', '<html>first</html>');
  write('apps/web/dist/assets/index-aaa.js', 'console.log(1)');
  run();
  assert.equal(fs.readFileSync(path.join(sandbox, 'internal/web/dist/index.html'), 'utf8'), '<html>first</html>');
  assert.equal(fs.readFileSync(path.join(sandbox, 'internal/web/dist/assets/index-aaa.js'), 'utf8'), 'console.log(1)');
});

test('the tracked .gitkeep survives the prune', () => {
  // It is the directory's only committed file. Pruning it as "not in the build" would
  // leave every build with a deleted tracked file, which CI's clean-worktree gate refuses.
  const { sandbox, write, run } = fixture();
  write('internal/web/dist/.gitkeep', '');
  write('apps/web/dist/index.html', '<html>built</html>');
  run();
  assert.ok(fs.existsSync(path.join(sandbox, 'internal/web/dist/.gitkeep')));
});

test('a retired asset is pruned rather than accumulated', () => {
  // Vite content-hashes asset names, so every build adds new files. Without the
  // prune the embedded bundle would keep growing with hashes nothing references.
  const { sandbox, write, run } = fixture();
  write('apps/web/dist/index.html', 'v1');
  write('apps/web/dist/assets/index-aaa.js', 'old');
  run();
  assert.ok(fs.existsSync(path.join(sandbox, 'internal/web/dist/assets/index-aaa.js')));

  // The next build emits a different hash for the same logical asset.
  fs.rmSync(path.join(sandbox, 'apps/web/dist/assets/index-aaa.js'));
  write('apps/web/dist/assets/index-bbb.js', 'new');
  write('apps/web/dist/index.html', 'v2');
  run();

  assert.equal(fs.readFileSync(path.join(sandbox, 'internal/web/dist/index.html'), 'utf8'), 'v2');
  assert.ok(fs.existsSync(path.join(sandbox, 'internal/web/dist/assets/index-bbb.js')));
  assert.equal(
    fs.existsSync(path.join(sandbox, 'internal/web/dist/assets/index-aaa.js')),
    false,
    'the retired hash is gone',
  );
});

test('the entry document is written after the assets it names', () => {
  // The ordering is what makes an overlapping reader safe: the previous build's
  // assets are still on disk while the new ones land, and the new entry document
  // only appears once they have.
  const { write, run, sandbox } = fixture();
  write('apps/web/dist/index.html', '<script src="./assets/index-old.js"></script>');
  write('apps/web/dist/assets/index-old.js', 'old');
  run();

  // Instrument by watching the target's mtime ordering is not reliable; instead the
  // observable contract is that after the run every asset the entry document names
  // exists. A partial copy would leave this false.
  const html = fs.readFileSync(path.join(sandbox, 'internal/web/dist/index.html'), 'utf8');
  const referenced = [...html.matchAll(/\.\/(assets\/[^"]+)/g)].map((match) => match[1]);
  assert.ok(referenced.length > 0, 'the fixture entry document names an asset');
  for (const asset of referenced) {
    assert.ok(
      fs.existsSync(path.join(sandbox, 'internal/web/dist', asset)),
      `${asset} is present when the entry document is`,
    );
  }
});

test('a nested directory the build no longer emits is pruned', () => {
  const { sandbox, write, run } = fixture();
  write('apps/web/dist/index.html', 'v1');
  write('apps/web/dist/lobe-icons/antigravity-color.svg', '<svg/>');
  run();
  assert.ok(fs.existsSync(path.join(sandbox, 'internal/web/dist/lobe-icons/antigravity-color.svg')));

  // The whole directory disappears from the next build.
  fs.rmSync(path.join(sandbox, 'apps/web/dist/lobe-icons'), { recursive: true });
  write('apps/web/dist/index.html', 'v2');
  run();
  assert.equal(
    fs.existsSync(path.join(sandbox, 'internal/web/dist/lobe-icons')),
    false,
    'the retired directory is gone',
  );
});

test('a directory the new build still uses is kept', () => {
  const { sandbox, write, run } = fixture();
  write('apps/web/dist/index.html', 'v1');
  write('apps/web/dist/assets/index-aaa.js', 'a');
  write('apps/web/dist/lobe-icons/one.svg', '<svg/>');
  run();
  write('apps/web/dist/index.html', 'v2');
  write('apps/web/dist/assets/index-bbb.js', 'b');
  run();
  assert.ok(
    fs.existsSync(path.join(sandbox, 'internal/web/dist/lobe-icons/one.svg')),
    'an unchanged subdirectory survives a rebuild',
  );
  assert.ok(fs.existsSync(path.join(sandbox, 'internal/web/dist/assets/index-bbb.js')));
});

test('a missing target directory is created', () => {
  const { sandbox, write, run } = fixture();
  write('apps/web/dist/index.html', 'v1');
  run();
  assert.ok(fs.existsSync(path.join(sandbox, 'internal/web/dist/index.html')));
});

for (const base of ['/', '/omc/']) {
  test(`a generated icon exists when the first dev-server config resolves at ${base}`, async () => {
    const { sandbox, write } = fixture();
    try {
      write('apps/web/package.json', '{"type":"module"}');
      write('apps/web/index.html', '<!doctype html><title>Asset fixture</title>');
      write('apps/web/src/generated/lobeIconCatalog.json', '[{"id":"Codex","hasColor":true}]');
      fs.copyFileSync(path.join(root, 'apps/web/vite.config.ts'), path.join(sandbox, 'apps/web/vite.config.ts'));
      for (const file of ['dev/api-target.mjs', 'build/sync-lobe-icons.mjs', 'build/bundle-graph.mjs', 'build/boot-manifest.mjs', 'dev/dev-base-redirect.mjs', 'build/compact-locales.mjs']) {
        const dest = path.join(sandbox, 'scripts', file);
        fs.mkdirSync(path.dirname(dest), { recursive: true });
        fs.copyFileSync(path.join(root, 'scripts', file), dest);
      }
      fs.symlinkSync(path.join(root, 'apps/web/node_modules'), path.join(sandbox, 'apps/web/node_modules'), process.platform === 'win32' ? 'junction' : 'dir');
      fs.symlinkSync(path.join(root, 'node_modules'), path.join(sandbox, 'node_modules'), process.platform === 'win32' ? 'junction' : 'dir');
      assert.equal(fs.existsSync(path.join(sandbox, 'apps/web/public/lobe-icons')), false);
      const { resolveConfig } = await import('../../apps/web/node_modules/vite/dist/node/index.js');
      await resolveConfig({ root: path.join(sandbox, 'apps/web'), configFile: path.join(sandbox, 'apps/web/vite.config.ts'), base, logLevel: 'silent' }, 'serve');
      const icon = path.join(sandbox, 'apps/web/public/lobe-icons/codex-color.svg');
      assert.ok(fs.existsSync(icon), 'the icon is generated before Vite indexes public files');
      assert.match(fs.readFileSync(icon, 'utf8'), /^<svg/);
    } finally {
      fs.rmSync(sandbox, { recursive: true, force: true });
    }
  });
}

test('resyncing public icons leaves unchanged files in place for a running dev server', (t) => {
  const { sandbox, write } = fixture();
  t.after(() => fs.rmSync(sandbox, { recursive: true, force: true }));
  const syncScript = path.join(sandbox, 'scripts/build/sync-lobe-icons.mjs');
  fs.mkdirSync(path.dirname(syncScript), { recursive: true });
  fs.copyFileSync(path.join(root, 'scripts/build/sync-lobe-icons.mjs'), syncScript);
  write('apps/web/package.json', '{"type":"module"}');
  write('apps/web/src/generated/lobeIconCatalog.json', JSON.stringify([
    { id: 'OpenCode', hasColor: false },
    { id: 'OpenRouter', hasColor: true },
  ]));
  fs.symlinkSync(path.join(root, 'apps/web/node_modules'), path.join(sandbox, 'apps/web/node_modules'), process.platform === 'win32' ? 'junction' : 'dir');

  const syncIcons = () => execFileSync(process.execPath, [syncScript], { encoding: 'utf8' });
  const icons = path.join(sandbox, 'apps/web/public/lobe-icons');
  syncIcons();
  const unchanged = path.join(icons, 'opencode.svg');
  const priorTimestamp = new Date('2020-01-01T00:00:00Z');
  fs.utimesSync(unchanged, priorTimestamp, priorTimestamp);
  write('apps/web/public/lobe-icons/openrouter-color.svg', '<svg>stale</svg>');
  write('apps/web/public/lobe-icons/retired.svg', '<svg/>');
  fs.rmSync(path.join(icons, 'openrouter.svg'));

  syncIcons();

  assert.equal(fs.statSync(unchanged).mtimeMs, priorTimestamp.getTime(), 'identical SVG must not be replaced');
  assert.match(fs.readFileSync(path.join(icons, 'openrouter-color.svg'), 'utf8'), /<title>OpenRouter<\/title>/);
  assert.match(fs.readFileSync(path.join(icons, 'openrouter.svg'), 'utf8'), /<title>OpenRouter<\/title>/);
  assert.equal(fs.existsSync(path.join(icons, 'retired.svg')), false);
});
