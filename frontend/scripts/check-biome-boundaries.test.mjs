import { spawnSync } from 'node:child_process';
import {
  cpSync,
  globSync,
  mkdirSync,
  mkdtempSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { afterEach, beforeAll, describe, expect, it } from 'vitest';

const temporaryDirectories = [];

afterEach(() => {
  for (const directory of temporaryDirectories.splice(0)) {
    rmSync(directory, { recursive: true, force: true });
  }
});

const lintWithPlugin = (pluginName, source) => {
  const directory = mkdtempSync(path.join(tmpdir(), 'luxury-yacht-biome-plugin-'));
  temporaryDirectories.push(directory);
  cpSync(
    path.join(process.cwd(), 'biome-plugins', `${pluginName}.grit`),
    path.join(directory, `${pluginName}.grit`)
  );
  writeFileSync(
    path.join(directory, 'biome.json'),
    JSON.stringify({
      linter: { enabled: true, rules: { preset: 'none' } },
      plugins: [{ path: `./${pluginName}.grit` }],
    })
  );
  const sourcePath = path.join(directory, 'adversarial.tsx');
  writeFileSync(sourcePath, source);

  return spawnSync(
    path.join(process.cwd(), 'node_modules', '.bin', 'biome'),
    ['lint', '--config-path', path.join(directory, 'biome.json'), sourcePath],
    { encoding: 'utf8' }
  );
};

// A concurrent lint or typecheck must never see the intentional violations.
// Mirror the project paths and configs, including the root extended by Biome.
const copyProject = (root) => {
  const directory = path.join(root, 'frontend');
  for (const file of [
    '../biome.jsonc',
    '../.gitignore',
    ...globSync(['.gitignore', 'biome.json', 'src/**/{.gitignore,biome.json,biome.jsonc}']),
    'biome.jsonc',
    'tsconfig.json',
    'biome-plugins',
    // Resolve real feature imports so a missing module cannot stand in for
    // the diagnostic under test. Copy owners that later cases may overwrite.
    'src/core/backend-api/index.ts',
    'src/core/desktop-runtime/index.ts',
    'src/core/data-access/index.ts',
    'src/core/refresh/client.ts',
    'src/core/refresh/store.ts',
  ]) {
    cpSync(file, path.join(directory, file), { recursive: true });
  }
  symlinkSync(path.resolve('bindings'), path.join(directory, 'bindings'), 'junction');
  return directory;
};

let project;
beforeAll(() => {
  const root = mkdtempSync(path.join(tmpdir(), 'luxury-yacht-biome-project-'));
  project = copyProject(root);
  return () => rmSync(root, { recursive: true, force: true });
});

const lintWithProjectConfig = (source, file = 'src/feature/adversarial.ts') => {
  const sourcePath = path.join(project, file);
  mkdirSync(path.dirname(sourcePath), { recursive: true });
  writeFileSync(sourcePath, source);
  return spawnSync(path.resolve('node_modules', '.bin', 'biome'), ['lint', file], {
    cwd: project,
    encoding: 'utf8',
  });
};

// Probe real paths in a disposable mirror. A rule scoped to only the sample
// feature, or excluding a single view, would otherwise pass every example.
const reads = [
  ['runtime.GetPodContainers(target);', 'Route resource and permission reads'],
  ['GetKubeconfigs();', 'Route app state reads'],
  ['readQueryPermissions(queries);', 'useCapabilities'],
  ['GetClusterWorkspaceStateForWindow(id);', 'clusterWorkspaceStore'],
  ['fetch(url);', 'direct fetch calls'],
  ['setInterval(refreshPods, 5000);', 'useRefreshDomainHandle'],
  ['orchestrator.readQuery(domain, scope);', 'Route reads, refreshes'],
  ['fetchSnapshot(domain, scope);', 'requestRefreshDomainState'],
  [
    "export { RunObjectAction } from '@bindings/github.com/luxury-yacht/app/backend/desktopservice';",
    'Import generated backend bindings',
  ],
];

const probeScopes = (directory, files) => {
  for (const file of files) {
    const destination = path.join(directory, file);
    mkdirSync(path.dirname(destination), { recursive: true });
    writeFileSync(destination, reads.map(([source]) => source).join('\n'));
  }
  const result = spawnSync(
    path.resolve('node_modules', '.bin', 'biome'),
    ['lint', 'src/modules', 'src/ui', 'src/shared', '--reporter=json', '--max-diagnostics=none'],
    { cwd: directory, encoding: 'utf8', maxBuffer: 8 * 1024 * 1024 }
  );
  if (result.status !== 1) {
    throw result.error ?? new Error(result.stderr || 'Expected Biome to reject feature probes.');
  }
  const { diagnostics } = JSON.parse(result.stdout);
  // A plugin can emit an error instead of checking a file. Other rules may
  // still report the expected diagnostic, so require a healthy plugin run.
  const broken = diagnostics.find((issue) => issue.message.includes(' errored:'));
  if (broken) {
    throw new Error(broken.message);
  }
  return Object.groupBy(
    diagnostics.filter(({ severity }) => severity === 'error'),
    ({ location }) => location.path.replaceAll('\\', '/')
  );
};

it('enforces the broker rules at every feature source path', () => {
  const root = mkdtempSync(path.join(tmpdir(), 'luxury-yacht-biome-scopes-'));
  temporaryDirectories.push(root);
  const files = globSync('src/{modules,ui,shared}/**/*.{js,jsx,ts,tsx,mjs,cjs,mts,cts}', {
    // Mirror the named Go outputs excluded from lint. A suffix alone
    // must not let a feature disappear from the scope check.
    exclude: [
      '**/*.test.*',
      'src/shared/actions/objectActions.generated.ts',
      'src/shared/bestPractices/bestPracticeChecks.generated.ts',
      'src/shared/kinds/kindFacets.generated.ts',
    ],
  }).map((file) => file.replaceAll('\\', '/'));
  expect(files.length).toBeGreaterThan(0);
  const errors = probeScopes(copyProject(root), files);
  const missing = [];
  for (const file of files) {
    for (const [index, [source, message]] of reads.entries()) {
      // The palette owns the single abortable search snapshot.
      if (
        file === 'src/ui/command-palette/usePaletteCatalogSearch.ts' &&
        source.startsWith('fetchSnapshot(')
      ) {
        continue;
      }
      if (
        !errors[file]?.some(
          (issue) => issue.location.start.line === index + 1 && issue.message.includes(message)
        )
      ) {
        missing.push(`${file} allowed ${source}`);
      }
    }
  }
  expect(missing).toEqual([]);
});

describe('Biome architectural boundary plugins', () => {
  // Exercise the feature paths with the project configuration, including the
  // plugin includes and exclusions. A plugin-only run cannot prove those.
  const lintFeature = (source) => lintWithProjectConfig(source, 'src/modules/feature/View.tsx');

  it.each(['runtime.QueryPermissions([]);', 'orchestrator.fetchScopedDomain("pods", scope);'])(
    'keeps feature tests behind data access for %s',
    (source) => {
      const result = lintWithProjectConfig(source, 'src/modules/feature/View.test.tsx');
      expect(result.status).toBe(1);
      expect(`${result.stdout}\n${result.stderr}`).toContain('dataAccess');
    }
  );

  it('allows a test to prime and inspect its external RPC spy', () => {
    const result = lintWithProjectConfig(
      "it('loads the requested pod', () => { backend.GetPodContainers.mockResolvedValue([]); expect(backend.GetPodContainers).toHaveBeenCalledWith(target); });",
      'src/modules/feature/View.test.tsx'
    );
    expect(result.status, result.stderr).toBe(0);
  });

  it('keeps a JavaScript helper imported by a feature behind the same broker', () => {
    const result = lintWithProjectConfig(
      'setInterval(() => void refreshPods(), 1000);',
      'src/modules/feature/poll.js'
    );
    expect(result.status, result.stderr).toBe(1);
    expect(result.stderr).toContain('useRefreshDomainHandle');
  });

  it('allows a parameterized test to inspect its RPC spies', () => {
    const result = lintWithProjectConfig(
      "it.each([[api.GetPodContainers]] as const)('loads a pod', (spy) => { expect(spy).toHaveBeenCalledWith(target); });",
      'src/core/data-access/readers.test.ts'
    );
    expect(result.status, result.stderr).toBe(0);
  });

  it.each(['mts', 'cts'])(
    'keeps TypeScript module helpers in .%s behind the broker',
    (extension) => {
      const result = lintWithProjectConfig(
        'runtime.GetPodContainers(target);',
        `src/shared/reader.${extension}`
      );
      expect(result.status).toBe(1);
      expect(result.stderr).toContain('dataAccess');
    }
  );

  it.each([
    'export * from "@core/backend-api";',
    'export * as raw from "@core/backend-api";',
    'import * as api from "@core/backend-api"; promise.then(api.GetKubeconfigs);',
    'export const get = async () => (await import("@core/backend-api")).GetPodContainers;',
  ])('keeps raw RPC callbacks behind the facade for %s', (source) => {
    const result = lintFeature(source);
    expect(result.status, result.stderr).toBe(1);
    expect(result.stderr).toContain('dataAccess');
    expect(result.stderr).toContain('appStateAccess');
  });

  it.each([
    ['src/core/persistence/favorites.ts', 'GetFavorites'],
    ['src/core/persistence/clusterTabOrder.ts', 'GetClusterTabOrder'],
    ['src/core/settings/clusterAllowedNamespaces.ts', 'GetClusterAllowedNamespaces'],
    ['src/core/settings/appPreferences.ts', 'MatchThemeForCluster'],
    ['src/core/panel-windows/index.ts', 'GetNativeWindowDescriptor'],
    ['src/shared/components/tables/persistence/gridTablePersistence.ts', 'GetGridTablePersistence'],
    ['src/core/refresh/client.ts', 'GetSelectionDiagnostics'],
  ])('keeps %s in charge of %s', (file, method) => {
    const source = `import { ${method} as load } from '@core/backend-api'; void load();`;
    const feature = lintFeature(source);
    expect(feature.status, feature.stderr).toBe(1);
    expect(feature.stderr).toContain('appStateAccess');
    const owner = lintWithProjectConfig(source, file);
    expect(owner.status, owner.stderr).toBe(0);
  });

  it.each([
    ['void (fetch as typeof window.fetch)(url);', 'direct fetch calls'],
    ['register(url, window.fetch);', 'direct fetch calls'],
    ['export const client = {fetch};', 'direct fetch calls'],
    ['export const client = { read: fetch, id: "api" };', 'direct fetch calls'],
    ['export const get = () => window.fetch;', 'direct fetch calls'],
    ['export const transports = [window.fetch];', 'direct fetch calls'],
    ['const request: typeof fetch = window.fetch; void request;', 'direct fetch calls'],
    ['promise.then(runtime.GetKubeconfigs);', 'appStateAccess'],
    ['const remote = runtime.GetAppLogs; promise.then(remote);', 'appStateAccess'],
    ['const cache = { fetch: () => fetch(url) }; cache.fetch();', 'direct fetch calls'],
    [
      'const refreshClock = () => setNow(Date.now()); window.setInterval(() => {refreshClock(); refreshPods();}, 1000);',
      'useRefreshDomainHandle',
    ],
    [
      'const readQuery = () => refreshOrchestrator.readQuery(domain, scope); void readQuery();',
      'dataAccess',
    ],
    ['export const readers = { load: runtime.GetAppLogs };', 'appStateAccess'],
    ['const { On } = Events; On("cluster:lifecycle", handler);', 'clusterWorkspaceStore'],
    ['Events["On"]("cluster:lifecycle", handler);', 'clusterWorkspaceStore'],
    [
      'const event: string = "cluster:lifecycle"; runtime.onEvent(event, handler);',
      'clusterWorkspaceStore',
    ],
    [
      'const { onEvent: listen, isAvailable } = runtime; listen("cluster:lifecycle", handler); void isAvailable;',
      'clusterWorkspaceStore',
    ],
    ['window["setInterval"](refreshPods, 3000);', 'useRefreshDomainHandle'],
    [
      'const every = window.setInterval.bind(window); every(refreshPods, 1000);',
      'useRefreshDomainHandle',
    ],
    [
      'const { setInterval: every, setTimeout: delay } = window; every(refreshPods, 1000); void delay;',
      'useRefreshDomainHandle',
    ],
    [
      'const tick = () => { void requestData(req); setTimeout(() => void tick(), 2000); }; tick();',
      'useRefreshDomainHandle',
    ],
    [
      'const tick = () => { void requestData(req); setTimeout(() => { tick(); }, 2000); }; tick();',
      'useRefreshDomainHandle',
    ],
    ['setInterval(readPodContainers, 1000, target);', 'useRefreshDomainHandle'],
    ['promise.then(window.fetch);', 'direct fetch calls'],
    ['export default globalThis.fetch;', 'direct fetch calls'],
    ['export const client = { read: fetch };', 'direct fetch calls'],
    [
      'setInterval(async () => { await readPodContainers(target); }, 5000);',
      'useRefreshDomainHandle',
    ],
    [
      'setInterval(() => void dataAccess.readPodContainers(target), 5000);',
      'useRefreshDomainHandle',
    ],
    [
      'const next = () => { void refreshPods(); setTimeout(() => next(), 5000); }; next();',
      'useRefreshDomainHandle',
    ],
    [
      'const topic = "cluster:lifecycle" as const; onEvent(topic, handler);',
      'clusterWorkspaceStore',
    ],
    [
      'const topic = "cluster:lifecycle"; const listen = runtime.onEvent; listen(topic, handler);',
      'clusterWorkspaceStore',
    ],
    [
      'const { On: listen } = Events; listen("cluster:lifecycle", handler);',
      'clusterWorkspaceStore',
    ],
    ['setInterval(() => refresh(), 5000);', 'useRefreshDomainHandle'],
    ['window.setInterval(refreshPods, 5000);', 'useRefreshDomainHandle'],
    [
      'globalThis.setInterval(async () => { await requestRefreshDomainState(request); }, 5000);',
      'useRefreshDomainHandle',
    ],
    ['setInterval(() => void dataAccess.requestData(request), 5000);', 'useRefreshDomainHandle'],
    ['setInterval(() => readPodContainers(target), 5000);', 'useRefreshDomainHandle'],
    ['setInterval(() => queryNamespacePermissions(target), 5000);', 'useRefreshDomainHandle'],
    ['setInterval(() => loadPods(), 5000);', 'useRefreshDomainHandle'],
    [
      "import { requestData as inspect } from '@core/data-access'; setInterval(() => inspect(request), 1000);",
      'useRefreshDomainHandle',
    ],
    [
      'const tick = () => void requestRefreshDomain(request); window.setInterval(tick, 5000);',
      'useRefreshDomainHandle',
    ],
    [
      'const tick = () => { void requestRefreshDomain(request); window.setTimeout(tick, 5000); }; tick();',
      'useRefreshDomainHandle',
    ],
    [
      'async function tick() { await requestData(request); setTimeout(tick, 1000); } void tick();',
      'useRefreshDomainHandle',
    ],
    [
      'const { setInterval: every } = window; every(() => void requestData(request), 1000);',
      'useRefreshDomainHandle',
    ],
    ['QueryPermissions([]);', 'dataAccess'],
    ["import { QueryPermissions as query } from '@/core/backend-api'; query([]);", 'dataAccess'],
    ["export { QueryPermissions as query } from '@/core/backend-api';", 'dataAccess'],
    [
      "import * as api from '@core/backend-api'; const { QueryPermissions: query } = api; void query(payload);",
      'dataAccess',
    ],
    [
      "const { QueryPermissions: query } = await import('@core/backend-api'); void query(payload);",
      'dataAccess',
    ],
    ['runtime.QueryPermissions?.(payload);', 'dataAccess'],
    ['(api.QueryPermissions as Query)(payload);', 'dataAccess'],
    ["runtime['QueryPermissions'](payload);", 'dataAccess'],
    [
      "import * as api from '@core/backend-api'; const query = api.QueryPermissions; void other(query);",
      'dataAccess',
    ],
    [
      "import { readQueryPermissions as read } from '@core/data-access'; void read(payload);",
      'useCapabilities',
    ],
    ['readQueryPermissions<PermissionReply>(payload);', 'useCapabilities'],
    ['GetPodContainers(target);', 'dataAccess'],
    ['const read = api.GetPodContainers; void read(target);', 'dataAccess'],
    ['runtime.GetKubeconfigs();', 'appStateAccess'],
    ['(api.GetKubeconfigs)();', 'appStateAccess'],
    ['const { GetKubeconfigs: load } = api; load();', 'appStateAccess'],
    [
      "import { GetKubeconfigs as load } from '@core/backend-api/index.js'; load();",
      'appStateAccess',
    ],
    ['GetClusterWorkspaceStateForWindow(windowName);', 'clusterWorkspaceStore'],
    [
      "import { GetClusterWorkspaceStateForWindow as load } from '@core/backend-api'; load(id);",
      'clusterWorkspaceStore',
    ],
    ["onEvent('cluster:pause:changed', handler);", 'clusterWorkspaceStore'],
    ["runtime.onEvent('cluster:permissions:changed', handler);", 'clusterWorkspaceStore'],
    ["onBroadcastEvent('cluster:permissions:changed', handler);", 'clusterWorkspaceStore'],
    ["Events.On('cluster:auth:failed', handler);", 'clusterWorkspaceStore'],
    ["onEvent<'cluster:lifecycle'>('cluster:lifecycle', handler);", 'clusterWorkspaceStore'],
    ["runtime.onEvent?.('cluster:lifecycle', handler);", 'clusterWorkspaceStore'],
    ["const event = 'cluster:lifecycle'; onEvent(event, handler);", 'clusterWorkspaceStore'],
    [
      "const { onEvent: subscribe } = runtime; subscribe('cluster:lifecycle', handler);",
      'clusterWorkspaceStore',
    ],
    [
      "const listen = runtime.onEvent; listen('cluster:lifecycle', handler);",
      'clusterWorkspaceStore',
    ],
    [
      "import { onEvent as subscribe } from '@core/desktop-runtime'; subscribe('cluster:lifecycle', handler);",
      'clusterWorkspaceStore',
    ],
    ['export const duplicate = new ClusterWorkspaceStore(options);', 'clusterWorkspaceStore'],
    [
      'const Store = workspace.ClusterWorkspaceStore; export const duplicate = new Store(options);',
      'clusterWorkspaceStore',
    ],
    ["refreshOrchestrator.readQuery('catalog', scope);", 'dataAccess'],
    ["void refreshOrchestrator.readQuery<'catalog'>('catalog', scope);", 'dataAccess'],
    [
      "const read = refreshOrchestrator.readQuery.bind(refreshOrchestrator); void read('catalog', scope);",
      'dataAccess',
    ],
    ["fetchSnapshot('pods', { scope });", 'dataAccess'],
    ["void client.fetchSnapshot<Payload>('pods', { scope });", 'dataAccess'],
    ["const request = fetch; void request('/api/v2/catalog');", 'direct fetch calls'],
    ["const { fetch: read } = window; void read('/api/v2/catalog');", 'direct fetch calls'],
    ["void globalThis.fetch?.('/api/v2/catalog');", 'direct fetch calls'],
    ['window?.fetch(input);', 'direct fetch calls'],
    ['void fetch.bind(window)(url);', 'direct fetch calls'],
    ['void globalThis.fetch.call(window, url);', 'direct fetch calls'],
    [
      "import { fetchSnapshot as load } from '@core/refresh/client'; load(domain, options);",
      'dataAccess',
    ],
    ['export const duplicate = new ResourceStreamManager();', 'dataAccess'],
    ['export const duplicate = new ContainerLogsStreamManager();', 'dataAccess'],
    ["refreshOrchestrator.acquireScopedDomainLease('pods', scope);", 'dataAccess'],
    ["setScopedDomainState('pods', scope, rows);", 'dataAccess'],
    [
      "const { setScopedDomainState: publish } = store; publish('pods', scope, rows);",
      'dataAccess',
    ],
  ])('rejects feature bypass %s', (source, owner) => {
    const result = lintFeature(source);
    expect(result.status, result.stderr).toBe(1);
    expect(result.stderr).not.toContain('noUnresolvedImports');
    expect(`${result.stdout}\n${result.stderr}`).toContain(owner);
  });

  it.each([
    ['src/core/data-access/readers.ts', 'void QueryPermissions(queries);'],
    [
      'src/core/capabilities/permissionRead.ts',
      "import { readQueryPermissions } from '@/core/data-access'; void readQueryPermissions<Reply>(queries);",
    ],
    ['src/core/app-state-access/readers.ts', 'void GetKubeconfigs();'],
    ['src/core/data-access/dataAccess.ts', 'void refreshOrchestrator.readQuery(domain, scope);'],
    [
      'src/core/cluster-workspace/clusterWorkspaceStore.ts',
      'export const clusterWorkspaceStore = new ClusterWorkspaceStore(options);',
    ],
    [
      'src/ui/command-palette/usePaletteCatalogSearch.ts',
      "void fetchSnapshot('catalog', { scope, signal });",
    ],
  ])('allows the owning implementation in %s', (file, source) => {
    const result = lintWithProjectConfig(source, file);
    expect(result.status, result.stderr).toBe(0);
  });

  it.each([
    'const cache = { fetch: () => 3 }; void cache.fetch();',
    'const cache = { fetch: () => 3 }; const { fetch: get } = cache; void get();',
    'const refreshClock = () => setNow(Date.now()); window.setInterval(refreshClock, 1000);',
    'const refreshClock = () => setNow(Date.now()); window.setInterval(() => refreshClock(), 1000);',
    'const refresh = Date.now; window.setInterval(() => setNow(refresh()), 1000);',
    'const readQuery = (q: string) => q.trim(); void readQuery(input);',
    'const readQuery = new URLSearchParams(location.search); void readQuery.get("view");',
    'const fields = { refreshCluster: false }; void fields.refreshCluster;',
    'const view = { readQuery: () => "a" }; void view.readQuery();',
    'const events = { onEvent: log }; events.onEvent("cluster:pause:changed", record);',
  ])('allows a local UI operation without a backend read in %s', (source) => {
    const result = lintFeature(source);
    expect(result.status, result.stderr).toBe(0);
  });

  it.each([
    "import { vi as mocker } from 'vitest'; mocker.mock('@core/data-access', () => ({}));",
    "const { mock } = vi; mock('@core/data-access', () => ({}));",
    'vi.mock(`@core/refresh`, () => ({}));',
    "vi.mock('@core/data-access/', () => ({}));",
  ])('detects owner mocks through %s', (source) => {
    const result = lintWithProjectConfig(source, 'src/modules/feature/View.test.ts');
    expect(result.status, result.stderr).toBe(1);
    expect(result.stderr).toContain('installAppStateHarness');
  });

  it('allows restoring an RPC override while still rejecting calls to it', () => {
    const save =
      'const overrides = window.__storybookBackendOverrides; const previous = overrides.GetZoomLevel;';
    const file = 'src/modules/feature/Dialog.stories.tsx';
    const restore = lintWithProjectConfig(`${save} overrides.GetZoomLevel = previous;`, file);
    expect(restore.status, restore.stderr).toBe(0);
    const invoke = lintWithProjectConfig(`${save} void previous();`, file);
    expect(invoke.stderr).toContain('appStateAccess');
  });

  it('allows UI clocks, user refreshes, shared selectors and application events', () => {
    const result = lintFeature(`
      import { RunObjectAction } from '@/core/backend-api';
      import { onEvent as subscribe } from '@core/desktop-runtime';
      import { getScopedDomainState } from '@core/refresh/store';
      const tickClock = () => setNow(Date.now());
      window.setInterval(() => setNow(Date.now()), 1000);
      setInterval(() => setNow(readClock(Date.now())), 1000);
      setInterval(tickClock, 1000);
      setTimeout(() => void requestRefreshDomain(request), 200);
      void requestRefreshDomain(request);
      void RunObjectAction(action);
      getScopedDomainState('pods', scope);
      clusterWorkspaceStore.getCluster(clusterId);
      eventBus.on('cluster:lifecycle', handler);
      onEvent('menu:close', handler);
      subscribe('menu:close', handler);
      onBroadcastEvent('menu:close', handler);
    `);
    expect(result.status, result.stderr).toBe(0);
  });

  it.each([
    ['no-direct-fetch', 'fetch("/api/resources");', 'direct fetch calls'],
    ['no-direct-resource-read', 'runtime.QueryPermissions([]);', 'dataAccess'],
    [
      'no-direct-cluster-workspace',
      'runtime.GetClusterWorkspaceStateForWindow(windowName);',
      'clusterWorkspaceStore',
    ],
    [
      'no-direct-cluster-workspace',
      'GetClusterWorkspaceStateForWindow(windowName);',
      'clusterWorkspaceStore',
    ],
    [
      'no-direct-cluster-workspace',
      'runtime.onEvent("cluster:lifecycle", handler);',
      'clusterWorkspaceStore',
    ],
    [
      'no-direct-cluster-workspace',
      'onEvent("cluster:lifecycle", handler);',
      'clusterWorkspaceStore',
    ],
    [
      'no-direct-refresh-orchestrator',
      'orchestrator.fetchScopedDomain("cluster", {});',
      'dataAccess',
    ],
    ['no-direct-refresh-orchestrator', 'orchestrator.refreshCluster(clusterId);', 'dataAccess'],
    ['no-direct-console-error', 'console.error("load failed", error);', 'errorHandler'],
    ['no-direct-clipboard-write', 'navigator.clipboard.writeText(text);', 'writeClipboardText'],
    ['no-direct-clipboard-write', 'clipboard.writeText(text);', 'writeClipboardText'],
    ['no-direct-clipboard-write', 'navigator.clipboard.write([item]);', 'writeClipboardText'],
    ['no-direct-clipboard-write', 'navigator.clipboard?.writeText(text);', 'writeClipboardText'],
    ['no-direct-clipboard-write', 'navigator?.clipboard?.writeText(text);', 'writeClipboardText'],
    ['no-direct-clipboard-write', 'navigator.clipboard?.write([item]);', 'writeClipboardText'],
    ['no-direct-clipboard-read', 'void navigator.clipboard.readText();', 'readClipboardText'],
    ['no-direct-clipboard-read', 'void clipboard.readText();', 'readClipboardText'],
    ['no-direct-clipboard-read', 'void navigator.clipboard.read();', 'readClipboardText'],
    ['no-direct-clipboard-read', 'void navigator.clipboard?.readText();', 'readClipboardText'],
    ['no-direct-clipboard-read', 'void navigator?.clipboard?.readText();', 'readClipboardText'],
    ['no-direct-clipboard-read', 'void navigator.clipboard?.read();', 'readClipboardText'],
    [
      'no-inline-error-text',
      'const loadError = "failed"; const View = () => <div>{loadError}</div>;',
      'ErrorSurface',
    ],
    [
      'no-inline-error-text',
      'const error = new Error("failed"); const View = () => <div>{error}</div>;',
      'ErrorSurface',
    ],
    [
      'no-inline-error-text',
      'const result = { error: "failed" }; const View = () => <div>{result.error}</div>;',
      'ErrorSurface',
    ],
    [
      'no-inline-error-text',
      'const error = new Error("failed"); const View = () => <div>{error.message}</div>;',
      'ErrorSurface',
    ],
    [
      'no-inline-error-text',
      'const error = new Error("failed"); const View = () => <div>{String(error)}</div>;',
      'ErrorSurface',
    ],
    [
      'no-inline-error-text',
      'const error = new Error("failed"); const View = () => <div>{error.toString()}</div>;',
      'ErrorSurface',
    ],
    [
      'no-inline-error-text',
      'const message = "failed"; const View = () => <div className="inline-error">{message}</div>;',
      'ErrorSurface',
    ],
    [
      'no-inline-error-text',
      'const message = "failed"; const View = () => <div role="alert">{message}</div>;',
      'ErrorSurface',
    ],
  ])('rejects forbidden calls enforced by %s: %s', (pluginName, source, diagnostic) => {
    const result = lintWithPlugin(pluginName, source);

    expect(result.status).not.toBe(0);
    expect(`${result.stdout}\n${result.stderr}`).toContain(diagnostic);
  });

  it.each([
    ['no-direct-fetch', 'dataAccess.readResources();'],
    ['no-direct-resource-read', 'dataAccess.readPermissions();'],
    ['no-direct-refresh-orchestrator', 'dataAccess.refreshContext();'],
    ['no-direct-clipboard-write', 'void writeClipboardText(text);'],
    ['no-direct-clipboard-read', 'void readClipboardText();'],
  ])('accepts boundary calls outside %s', (pluginName, source) => {
    const result = lintWithPlugin(pluginName, source);

    expect(result.status).toBe(0);
  });

  it('allows error text passed as data to the shared presentation boundary', () => {
    const result = lintWithPlugin(
      'no-inline-error-text',
      'const validationError = "invalid"; const View = () => <ErrorSurface kind="validation" message={validationError} />;'
    );

    expect(result.status).toBe(0);
  });

  it.each([
    ['fetch("/api/resources");', 'direct fetch calls'],
    ['runtime.QueryPermissions([]);', 'dataAccess'],
    ['runtime.GetClusterWorkspaceStateForWindow(windowName);', 'clusterWorkspaceStore'],
    ['GetClusterWorkspaceStateForWindow(windowName);', 'clusterWorkspaceStore'],
    ['runtime.onEvent("cluster:auth:failed", handler);', 'clusterWorkspaceStore'],
    ['onEvent("cluster:auth:failed", handler);', 'clusterWorkspaceStore'],
    ['orchestrator.fetchScopedDomain("cluster", {});', 'dataAccess'],
    ['orchestrator.refreshCluster(clusterId);', 'dataAccess'],
    ['console.error("load failed", error);', 'errorHandler'],
    ['void navigator.clipboard.writeText("copied");', 'writeClipboardText'],
    ['void navigator.clipboard.readText();', 'readClipboardText'],
  ])('rejects forbidden calls through the real project config', (source, diagnostic) => {
    const result = lintWithProjectConfig(source);

    expect(result.status).not.toBe(0);
    expect(`${result.stdout}\n${result.stderr}`).toContain(diagnostic);
  });

  it('rejects inline error text through the real project TSX configuration', () => {
    const result = lintWithProjectConfig(
      'const loadError = "failed"; const View = () => <div>{loadError}</div>;',
      'src/feature/adversarial.tsx'
    );

    expect(result.status).not.toBe(0);
    expect(`${result.stdout}\n${result.stderr}`).toContain('ErrorSurface');
  });

  it('rejects relative imports of the generated backend DesktopService binding', () => {
    const result = lintWithProjectConfig(
      'import { GetAppInfo } from "../../bindings/github.com/luxury-yacht/app/backend/desktopservice"; void GetAppInfo;'
    );

    expect(result.status).not.toBe(0);
    expect(`${result.stdout}\n${result.stderr}`).toContain(
      'Import generated backend bindings only through @/core/backend-api.'
    );
  });

  it('rejects aliased imports of the generated backend DesktopService binding outside the facade', () => {
    const result = lintWithProjectConfig(
      'import { GetAppInfo } from "@bindings/github.com/luxury-yacht/app/backend/desktopservice"; void GetAppInfo;'
    );

    expect(result.status).not.toBe(0);
    expect(`${result.stdout}\n${result.stderr}`).toContain(
      'Import generated backend bindings only through @/core/backend-api.'
    );
  });

  it.each([
    "import { RunObjectAction } from '@bindings/github.com/luxury-yacht/app/backend/desktopservice.ts'; void RunObjectAction;",
    "import { DesktopService } from '@bindings/github.com/luxury-yacht/app/backend'; void DesktopService.RunObjectAction;",
    "import { DesktopService as api } from '@bindings/github.com/luxury-yacht/app/backend/index.js'; void api.RunObjectAction;",
    "import * as bindings from '@bindings/github.com/luxury-yacht/app/backend'; void bindings.DesktopService.RunObjectAction;",
    "export * from '@bindings/github.com/luxury-yacht/app/backend';",
    "import { DesktopService as api } from '@bindings/github.com/luxury-yacht/app/backend/'; void api.RunObjectAction;",
  ])('rejects alternate generated binding imports outside the facade: %s', (source) => {
    const result = lintFeature(source);
    expect(result.status, result.stderr).toBe(1);
    expect(result.stderr).toContain(
      'Import generated backend bindings only through @/core/backend-api.'
    );
  });

  it.each(['src/core/backend-api/adapters.ts', 'src/core/telemetry/sentry.ts'])(
    'keeps %s from re-exporting the service outside the explicit facade',
    (file) => {
      const result = lintWithProjectConfig(
        "export { RunObjectAction } from '@bindings/github.com/luxury-yacht/app/backend/desktopservice';",
        file
      );
      expect(result.status, result.stderr).toBe(1);
      expect(result.stderr).toContain('Import generated backend bindings');
    }
  );

  it('allows model imports from the generated backend without the service', () => {
    const result = lintFeature(
      "import { ClusterLifecycleState } from '@bindings/github.com/luxury-yacht/app/backend'; void ClusterLifecycleState;"
    );
    expect(result.status, result.stderr).toBe(0);
  });

  it('allows the generated backend DesktopService binding inside the approved facade', () => {
    const result = lintWithProjectConfig(
      'import { GetAppInfo } from "@bindings/github.com/luxury-yacht/app/backend/desktopservice"; void GetAppInfo;',
      'src/core/backend-api/index.ts'
    );

    expect(result.status).toBe(0);
  });
});

describe('owned-state mock guard', () => {
  const HARNESS_MESSAGE = 'installAppStateHarness';
  const lintTest = (source) => {
    const result = lintWithProjectConfig(source, 'src/feature/adversarial.test.tsx');
    return { status: result.status, output: `${result.stdout}\n${result.stderr}` };
  };

  // Through the real project config, so an unanchored or mis-scoped include
  // (which Biome silently ignores) fails here instead of disabling the guard.
  it.each([
    ['a typed Vitest module', "vi.mock(import('@core/data-access'), () => ({}));"],
    ['a deferred typed module', "vi.doMock(import('@core/refresh/store'), () => ({}));"],
    ['the workspace store', "vi.mock('@core/cluster-workspace/clusterWorkspaceStore');"],
    ['raw readers', "vi.mock('@core/data-access/readers');"],
    ['the JavaScript barrel alias', "vi.mock('@core/data-access/index.js');"],
    ['an owner with the vitest alias', "vitest.mock('@core/data-access');"],
    ['an aliased owner', "vi.mock('@modules/kubernetes/config/KubeconfigContext', () => ({}));"],
    [
      'a relative owner on several lines',
      "vi.mock(\n  '../config/KubeconfigContext',\n  () => ({})\n);",
    ],
    ['an automocked owner', "vi.mock('@/core/capabilities');"],
    ['an owner replaced later', "vi.doMock('@/core/data-access', () => ({}));"],
  ])('rejects mocking %s in a test file', (_case, source) => {
    const result = lintTest(source);

    expect(result.status).not.toBe(0);
    expect(result.output).toContain(HARNESS_MESSAGE);
  });

  it.each([
    ['a typed external API mock', "vi.mock(import('@core/backend-api'), () => ({}));"],
    ['the backend API boundary', "vi.mock('@/core/backend-api', () => ({}));"],
    [
      'a module whose name only starts like an owner',
      "vi.mock('@modules/kubernetes/config/KubeconfigContextLabel', () => ({}));",
    ],
  ])('allows mocking %s', (_case, source) => {
    expect(lintTest(source).output).not.toContain(HARNESS_MESSAGE);
  });

  // A benchmark times one component's own work; real owners and StrictMode
  // would add their cost to the measurement (John, 2026-10-22).
  it.each(['test.js', 'spec.ts', 'spec.mts'])('guards owner mocks in %s', (suffix) => {
    const result = lintWithProjectConfig(
      "vi.mock('@core/data-access');",
      `src/ui/feature.${suffix}`
    );
    expect(result.status).toBe(1);
    expect(result.stderr).toContain(HARNESS_MESSAGE);
  });

  it('allows owner mocks in a benchmark file', () => {
    const result = lintWithProjectConfig(
      "vi.mock('@/core/refresh/orchestrator', () => ({}));",
      'src/feature/adversarial.benchmark.test.tsx'
    );

    expect(`${result.stdout}\n${result.stderr}`).not.toContain(HARNESS_MESSAGE);
  });

  it('rejects an owned-state mock with the plugin alone', () => {
    const result = lintWithPlugin('no-owned-state-mocks', "vi.mock('@/core/refresh', () => ({}));");

    expect(result.status).not.toBe(0);
    expect(`${result.stdout}\n${result.stderr}`).toContain(HARNESS_MESSAGE);
  });
});
