import assert from 'node:assert/strict';
import test from 'node:test';
import { findLoadingViolations, walkStaticGraph } from './bundle-report.mjs';

function makeChunk(file, modules, { imports = [], dynamicImports = [] } = {}) {
  return { file, modules, imports, dynamicImports, css: [] };
}

const SEARCHABLE_LANGUAGE_MODULES = [
  'apps/web/src/shared/components/common/LanguageSelect.tsx',
  'apps/web/src/shared/components/common/SearchSelect.tsx',
  'apps/web/src/shared/components/ui/combobox.tsx',
];

function validGraph() {
  return [
    makeChunk('assets/index.js', ['apps/web/src/main.tsx', 'apps/web/src/App.tsx'], {
      dynamicImports: ['assets/AppLayout.js', 'assets/ConfigPage.js', 'assets/DashboardPage.js', 'assets/sandbox.js'],
    }),
    makeChunk('assets/AppLayout.js', ['apps/web/src/shared/components/common/AppLayout.tsx', 'apps/web/src/shared/components/common/HeaderNav.tsx'], {
      imports: ['assets/index.js', 'assets/language-picker.js'],
      dynamicImports: ['assets/sandbox.js'],
    }),
    makeChunk('assets/ConfigPage.js', ['apps/web/src/features/config/ConfigPage.tsx'], {
      imports: ['assets/index.js'],
      dynamicImports: ['assets/YamlSourceEditor.js'],
    }),
    makeChunk('assets/YamlSourceEditor.js', [
      'apps/web/src/features/config/components/YamlSourceEditor.tsx',
      'node_modules/monaco-editor/esm/vs/editor/editor.api.js',
    ]),
    makeChunk('assets/DashboardPage.js', [
      'apps/web/src/features/dashboard/DashboardPage.tsx',
      'apps/web/src/features/dashboard/components/TokenHeatmap.tsx',
    ], {
      imports: ['assets/index.js'],
      dynamicImports: ['assets/TokenHeatmap3D.js'],
    }),
    makeChunk('assets/TokenHeatmap3D.js', [
      'apps/web/src/features/dashboard/components/TokenHeatmap3D.tsx',
      'apps/web/src/shared/types/tokenHeatmap3d.ts',
    ]),
    makeChunk('assets/sandbox.js', ['apps/web/src/features/demo/sandbox.ts']),
    makeChunk('assets/language-picker.js', SEARCHABLE_LANGUAGE_MODULES),
  ];
}

test('allows deferred demo sandbox, YAML editor, and searchable language picker outside startup', () => {
  const chunks = validGraph();
  const initialFiles = walkStaticGraph(chunks, ['assets/index.js']);
  assert.deepEqual(findLoadingViolations(chunks, initialFiles), []);
});

test('rejects the searchable language picker in the initial startup graph', () => {
  const chunks = validGraph();
  chunks[0].imports.push('assets/language-picker.js');
  const initialFiles = walkStaticGraph(chunks, ['assets/index.js']);
  assert.deepEqual(findLoadingViolations(chunks, initialFiles), SEARCHABLE_LANGUAGE_MODULES.map(
    (moduleId) => `${moduleId} is eager through assets/language-picker.js`,
  ));
});

test('rejects apps/web/src/features/demo/sandbox.ts in the initial startup graph', () => {
  const chunks = validGraph();
  chunks[0] = makeChunk('assets/index.js', ['apps/web/src/main.tsx', 'apps/web/src/App.tsx'], {
    imports: ['assets/sandbox.js'],
    dynamicImports: ['assets/AppLayout.js', 'assets/ConfigPage.js'],
  });
  const initialFiles = walkStaticGraph(chunks, ['assets/index.js']);
  const violations = findLoadingViolations(chunks, initialFiles);
  assert.ok(
    violations.some((entry) => entry.includes('apps/web/src/features/demo/sandbox.ts is eager through assets/sandbox.js')),
    `expected eager sandbox violation, got: ${JSON.stringify(violations)}`,
  );
});

test('rejects AppLayout statically reaching apps/web/src/features/demo/sandbox.ts directly or transitively', () => {
  const directChunks = validGraph();
  directChunks[1] = makeChunk('assets/AppLayout.js', ['apps/web/src/shared/components/common/AppLayout.tsx', 'apps/web/src/shared/components/common/HeaderNav.tsx'], {
    imports: ['assets/index.js', 'assets/sandbox.js'],
  });
  const directViolations = findLoadingViolations(directChunks, ['assets/index.js']);
  assert.deepEqual(directViolations, [
    'apps/web/src/features/demo/sandbox.ts loads with AppLayout instead of the on-demand demo sandbox through assets/sandbox.js',
  ]);

  const transitiveChunks = [
    ...validGraph().filter((chunk) => chunk.file !== 'assets/AppLayout.js'),
    makeChunk('assets/AppLayout.js', ['apps/web/src/shared/components/common/AppLayout.tsx'], {
      imports: ['assets/index.js', 'assets/HeaderNav.js'],
    }),
    makeChunk('assets/HeaderNav.js', ['apps/web/src/shared/components/common/HeaderNav.tsx'], {
      imports: ['assets/sandbox.js'],
    }),
  ];
  const transitiveViolations = findLoadingViolations(transitiveChunks, ['assets/index.js']);
  assert.deepEqual(transitiveViolations, [
    'apps/web/src/features/demo/sandbox.ts loads with AppLayout instead of the on-demand demo sandbox through assets/sandbox.js',
  ]);
});

test('fails closed when AppLayout or ConfigPage module ownership is missing', () => {
  const chunksWithoutAppLayout = validGraph().filter((chunk) => chunk.file !== 'assets/AppLayout.js');
  const violations = findLoadingViolations(chunksWithoutAppLayout, ['assets/index.js']);
  assert.ok(
    violations.some((entry) => entry.includes('Missing AppLayout module ownership')),
    `expected missing AppLayout ownership violation, got: ${JSON.stringify(violations)}`,
  );
});

test('rejects ConfigPage statically importing the YAML editor or monaco-editor', () => {
  const chunks = validGraph();
  chunks[2] = makeChunk('assets/ConfigPage.js', ['apps/web/src/features/config/ConfigPage.tsx'], {
    imports: ['assets/index.js', 'assets/YamlSourceEditor.js'],
  });
  const violations = findLoadingViolations(chunks, ['assets/index.js']);
  assert.equal(violations.length, 2);
  assert.ok(violations.some((entry) => entry.includes('apps/web/src/features/config/components/YamlSourceEditor.tsx loads with ConfigPage')));
  assert.ok(violations.some((entry) => entry.includes('node_modules/monaco-editor/esm/vs/editor/editor.api.js loads with ConfigPage')));
});

test('rejects DashboardPage statically reaching TokenHeatmap3D or its 3D geometry module', () => {
  const chunks = validGraph();
  const dashboardIndex = chunks.findIndex((chunk) => chunk.file === 'assets/DashboardPage.js');
  chunks[dashboardIndex] = makeChunk('assets/DashboardPage.js', [
    'apps/web/src/features/dashboard/DashboardPage.tsx',
    'apps/web/src/features/dashboard/components/TokenHeatmap.tsx',
  ], {
    imports: ['assets/index.js', 'assets/TokenHeatmap3D.js'],
  });
  const violations = findLoadingViolations(chunks, ['assets/index.js']);
  assert.equal(violations.length, 2);
  assert.ok(violations.some((entry) => entry.includes('apps/web/src/features/dashboard/components/TokenHeatmap3D.tsx loads with DashboardPage')));
  assert.ok(violations.some((entry) => entry.includes('apps/web/src/shared/types/tokenHeatmap3d.ts loads with DashboardPage')));
});
