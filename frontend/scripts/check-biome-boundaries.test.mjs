import { spawnSync } from 'node:child_process';
import { cpSync, mkdirSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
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
let project;
beforeAll(() => {
  const root = mkdtempSync(path.join(tmpdir(), 'luxury-yacht-biome-project-'));
  project = path.join(root, 'frontend');
  cpSync('../biome.jsonc', path.join(root, 'biome.jsonc'));
  for (const file of [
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
    cpSync(file, path.join(project, file), { recursive: true });
  }
  symlinkSync(path.resolve('bindings'), path.join(project, 'bindings'), 'junction');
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

  it.each([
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
  ])('rejects alternate generated binding imports outside the facade: %s', (source) => {
    const result = lintFeature(source);
    expect(result.status, result.stderr).toBe(1);
    expect(result.stderr).toContain(
      'Import generated backend bindings only through @/core/backend-api.'
    );
  });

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
