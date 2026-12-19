import path from 'node:path';

/**
 * Route page module paths -> canonical console route keys used by Go's `spa_bootstrap.go`
 * to emit `<link rel="modulepreload">` and `<link rel="stylesheet">` headers at byte 0.
 */
const ROUTE_MODULE_MAP = {
  'apps/web/src/features/dashboard/DashboardPage.tsx': '/dashboard',
  'apps/web/src/features/usage/UsageEventsPage.tsx': '/usage/events',
  'apps/web/src/features/insights/InsightsPage.tsx': '/insights',
  'apps/web/src/features/trends/TrendsPage.tsx': '/trends',
  'apps/web/src/features/ranking/RankingPage.tsx': '/ranking',
  'apps/web/src/features/playground/PlaygroundPage.tsx': '/playground',
  'apps/web/src/features/agent/AgentPage.tsx': '/agent',
  'apps/web/src/features/modelSquare/ModelSquarePage.tsx': '/model-square',
  'apps/web/src/features/apiConnections/ApiConnectionsPage.tsx': '/api-connections',
  'apps/web/src/features/keys/ApiKeysPage.tsx': '/api-keys',
  'apps/web/src/features/routing/RoutingPage.tsx': '/routing',
  'apps/web/src/features/oauth/OAuthManagementPage.tsx': '/oauth-management',
  'apps/web/src/features/logs/LogsPage.tsx': '/logs',
  'apps/web/src/features/audit/AuditPage.tsx': '/audit',
  'apps/web/src/features/pricing/PricingPage.tsx': '/pricing',
  'apps/web/src/features/config/ConfigPage.tsx': '/config',
  'apps/web/src/features/settings/OmcSettingsPage.tsx': '/omc-settings',
  'apps/web/src/features/plugins/PluginsPage.tsx': '/plugins',
  'apps/web/src/features/system/SystemPage.tsx': '/system',
};

const APP_LAYOUT_MODULE = 'apps/web/src/shared/components/common/AppLayout.tsx';

function toPosixRelative(repoRoot, id) {
  return path.relative(repoRoot, id.split('?')[0]).replaceAll('\\', '/');
}

/**
 * Emits `assets/boot-manifest.json` alongside the production bundle so Go's SPA handler can
 * inject exact `<link rel="modulepreload">` and `<link rel="stylesheet">` tags for `AppLayout`
 * and the requested route without modifying static `dist/index.html` entry boundaries.
 */
export function bootManifestPlugin(repoRoot) {
  return {
    name: 'omc-boot-manifest',
    apply: 'build',
    generateBundle(_options, bundle) {
      const chunksByFile = new Map();
      const entryFiles = new Set();
      let appLayoutChunk = null;
      const routeChunks = new Map();

      for (const output of Object.values(bundle)) {
        if (output.type !== 'chunk') continue;
        chunksByFile.set(output.fileName, output);
        if (output.isEntry) entryFiles.add(output.fileName);
        for (const moduleId of Object.keys(output.modules)) {
          const rel = toPosixRelative(repoRoot, moduleId);
          if (rel === APP_LAYOUT_MODULE) appLayoutChunk = output.fileName;
          const routePath = ROUTE_MODULE_MAP[rel];
          if (routePath) routeChunks.set(routePath, output.fileName);
        }
      }

      const collectGraph = (rootFile, excludedFiles) => {
        const visited = new Set();
        const css = new Set();
        const js = [];
        const visit = (file) => {
          if (!file || visited.has(file) || excludedFiles.has(file)) return;
          const chunk = chunksByFile.get(file);
          if (!chunk) return;
          visited.add(file);
          js.push(file);
          for (const sheet of chunk.viteMetadata?.importedCss ?? []) css.add(sheet);
          for (const imp of chunk.imports ?? []) visit(imp);
        };
        visit(rootFile);
        return [...css, ...js];
      };

      // Exclude chunks already static-imported by entry (index.html already modulepreloads them).
      const entryClosure = new Set();
      const markEntry = (file) => {
        if (!file || entryClosure.has(file)) return;
        entryClosure.add(file);
        const chunk = chunksByFile.get(file);
        for (const imp of chunk?.imports ?? []) markEntry(imp);
      };
      for (const entry of entryFiles) markEntry(entry);

      const appLayout = appLayoutChunk ? collectGraph(appLayoutChunk, entryClosure) : [];
      const routes = {};
      const appLayoutSet = new Set([...entryClosure, ...appLayout]);
      for (const [routePath, chunkFile] of routeChunks.entries()) {
        // Cap per-route preload hints to keep `<head>` compact even for complex pages.
        routes[routePath] = collectGraph(chunkFile, appLayoutSet).slice(0, 24);
      }

      this.emitFile({
        type: 'asset',
        fileName: 'assets/boot-manifest.json',
        source: `${JSON.stringify({ appLayout: appLayout.slice(0, 24), routes })}\n`,
      });
    },
  };
}
