/**
 * frontend/src/shared/components/tables/persistence/useGridTablePersistence.test.tsx
 *
 * A table's saved state through the backend's grid-table persistence: each
 * namespace's entry hydrates when the table moves to it (namespaced mode), a
 * column choice saves while a live table republishes inline filter options,
 * transient tables never read or write saved state, saved custom columns
 * hydrate, reset keeps their definitions, and filters another view requests
 * for the table are its filters from the first hydrated render. Runs inside the production shell
 * with the real preferences and persistence store over a faked backend
 * (test-utils/appState); saved state is what GetGridTablePersistence answers
 * at startup and what SetGridTablePersistence/DeleteGridTablePersistence write.
 */

import {
  type CustomMetadataColumnDefinition,
  createCustomMetadataColumnDefinition,
} from '@shared/components/tables/customMetadataColumns';
import type {
  GridColumnDefinition,
  GridTableFilterState,
} from '@shared/components/tables/GridTable.types';
import { DEFAULT_GRID_TABLE_FILTER_STATE } from '@shared/components/tables/gridTableFilterState';
import {
  requestGridTableFilters,
  setPendingGridTableFilterRequest,
} from '@shared/components/tables/hooks/gridTableFilterRequest';
import { act, useLayoutEffect, useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { panelwindow } from '@/core/backend-api/models';
import {
  installAppStateHarness,
  type MountedApp,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';
import {
  buildGridTableStorageKey,
  computeClusterHash,
  flushPendingGridTableSaves,
  type GridTableFilterPersistenceOptions,
  type GridTablePersistedState,
  getGridTablePersistenceSnapshot,
  restoreSavedClusterTableState,
} from './gridTablePersistence';
import { clearAllGridTableState } from './gridTablePersistenceReset';
import {
  type UseGridTablePersistenceParams,
  useGridTablePersistence,
} from './useGridTablePersistence';

type Row = { id: string };

const columns: GridColumnDefinition<Row>[] = [
  { key: 'name', header: 'Name', sortable: true, render: (row) => row.id },
  { key: 'age', header: 'Age', sortable: true, render: (row) => row.id },
];

const app = installAppStateHarness();
let dev: TestCluster;
let view: MountedApp;
let latest: ReturnType<typeof useGridTablePersistence<Row>> | undefined;
// The filters of every render after hydration, in order.
let hydratedFilters: GridTableFilterState[] = [];
const table = () => requireValue(latest, 'expected the table’s persisted state');

function Table(
  props: Readonly<
    Partial<UseGridTablePersistenceParams<Row>> & {
      rows?: Row[];
      namespace?: string;
      // Runs in the hydrated commit, before that commit's passive effects.
      onHydrated?: () => void;
    }
  >
) {
  const { rows, onHydrated, ...params } = props;
  const persistence = useGridTablePersistence<Row>({
    viewId: 'namespace-pods',
    clusterIdentity: dev.clusterId,
    isNamespaceScoped: true,
    columns,
    ...params,
  });
  latest = persistence;
  const { hydrated } = persistence;
  if (hydrated) {
    hydratedFilters.push(persistence.filters);
  }
  useLayoutEffect(() => {
    if (hydrated) {
      onHydrated?.();
    }
  }, [hydrated, onHydrated]);
  return <span>{rows?.[0]?.id}</span>;
}

// The backend's saved table state: what hydration returns and saves write.
let savedTables = new Map<string, unknown>();

const storageKey = async (viewId: string, namespace?: string) =>
  requireValue(
    buildGridTableStorageKey({
      clusterHash: await computeClusterHash(dev.clusterId),
      viewId,
      namespace,
    }),
    'expected a table storage key'
  );

const saveTable = async (
  viewId: string,
  namespace: string | undefined,
  state: Omit<GridTablePersistedState, 'version'>
) => {
  savedTables.set(await storageKey(viewId, namespace), { version: 3, ...state });
};

const restoreWindowSort = (key: string, tableRevision = 0) => {
  app.backend.answer('GetNativeWindowDescriptor', (windowName) => ({
    schemaVersion: 1,
    role: panelwindow.NativeRole.NativeRoleWorkspace,
    workspace: {
      windowName,
      state: {
        revision: 2,
        tableRevision,
        clusterIds: [dev.clusterId],
        panels: [],
        tables: [
          {
            clusterId: dev.clusterId,
            entries: JSON.stringify({
              [key]: { version: 3, sort: { key: 'age', direction: 'desc' } },
            }),
          },
        ],
      },
    },
  }));
};

/** Lets the debounced table save run. */
const letSavesRun = async () => {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1_000);
  });
};

const ownerColumn: CustomMetadataColumnDefinition = createCustomMetadataColumnDefinition({
  source: 'label',
  metadataKey: 'app.kubernetes.io/owner',
  header: 'Owner',
});

const requestedNamespaces: GridTableFilterState = {
  ...DEFAULT_GRID_TABLE_FILTER_STATE,
  namespaces: { mode: 'some', values: ['payments'] },
};

// Saved table state hydrates once, at startup: save it before starting.
const start = async () => {
  view = await app.render(null);
};

beforeEach(() => {
  latest = undefined;
  hydratedFilters = [];
  setPendingGridTableFilterRequest(null);
  savedTables = new Map();
  dev = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(dev, ['team-a', 'team-b']);
  app.backend.answer('GetGridTablePersistence', () => Object.fromEntries(savedTables));
  app.backend.answer('SetGridTablePersistence', (key, state) => {
    savedTables.set(key, state);
  });
  app.backend.answer('DeleteGridTablePersistence', (key) => {
    savedTables.delete(key);
  });
});

afterEach(() => {
  vi.useRealTimers();
});

describe('useGridTablePersistence', () => {
  it('hydrates the entry of the namespace the table moves to (namespaced mode)', async () => {
    app.preferences({ gridTablePersistenceMode: 'namespaced' });
    await saveTable('namespace-pods', 'team-a', {
      sort: { key: 'name', direction: 'desc' },
      columnOrder: ['age', 'name'],
    });
    await saveTable('namespace-pods', 'team-b', {
      sort: { key: 'age', direction: 'asc' },
      columnOrder: ['name', 'age'],
    });
    await start();

    await view.show(<Table namespace="team-a" />);
    expect(table().sortConfig).toEqual({ key: 'name', direction: 'desc' });
    expect(table().columnOrder).toEqual(['age', 'name']);

    await view.show(<Table namespace="team-b" />);
    expect(table().sortConfig).toEqual({ key: 'age', direction: 'asc' });
    expect(table().columnOrder).toEqual(['name', 'age']);
  });

  it.each([
    ['Browse', () => ({ kinds: [], namespaces: [], queryFacets: { apiGroups: [] } })],
    ['namespace summary', () => ({ clusters: ['cluster-a', 'cluster-b'] })],
  ] satisfies [string, () => GridTableFilterPersistenceOptions][])(
    'saves a column choice while %s refreshes with inline array options',
    async (_view, buildFilterOptions) => {
      await start();
      vi.useFakeTimers();
      // A live table republishes rows and inline filter options on every refresh.
      const LiveTable = ({ rows }: Readonly<{ rows: Row[] }>) => (
        <Table
          viewId="live-table"
          isNamespaceScoped={false}
          filterOptions={buildFilterOptions()}
          rows={rows}
        />
      );
      await view.show(<LiveTable rows={[{ id: 'a' }]} />);
      expect(table().hydrated).toBe(true);

      await act(async () => table().setColumnVisibility({ age: false }));
      for (let tick = 0; tick < 3; tick++) {
        await act(async () => vi.advanceTimersByTimeAsync(100));
        await view.show(<LiveTable rows={[{ id: `row-${tick}` }]} />);
      }

      expect(app.backend.calls('SetGridTablePersistence')).toContainEqual([
        await storageKey('live-table'),
        expect.objectContaining({ columnVisibility: { age: false } }),
        0,
      ]);
    }
  );

  it('keeps transient table state in memory: ready before saved state loads, from defaults, never saved', async () => {
    await saveTable('namespace-pods', '__shared__', { columnVisibility: { age: false } });
    const hydrate = app.backend.hold('GetGridTablePersistence');
    await start();
    vi.useFakeTimers();

    await view.show(<Table namespace="team-a" transient />);
    expect(table().hydrated).toBe(true);
    expect(table().columnVisibility).toBeNull();

    await act(async () => table().setSortConfig({ key: 'age', direction: 'desc' }));
    hydrate();
    await letSavesRun();

    expect(table().sortConfig).toEqual({ key: 'age', direction: 'desc' });
    expect(table().columnVisibility).toBeNull();
    expect(app.backend.calls('SetGridTablePersistence')).toEqual([]);
    expect(app.backend.calls('DeleteGridTablePersistence')).toEqual([]);
  });

  it('hydrates the saved custom column definitions of the table’s entry', async () => {
    await saveTable('namespace-pods', '__shared__', { customColumns: [ownerColumn] });
    await start();

    await view.show(<Table namespace="team-a" />);

    expect(table().customColumns).toEqual([ownerColumn]);
  });

  it('saves a choice made just before leaving the view', async () => {
    await start();
    vi.useFakeTimers();
    await view.show(<Table viewId="left-view" isNamespaceScoped={false} />);
    await letSavesRun();

    await act(async () => table().setSortConfig({ key: 'age', direction: 'desc' }));
    view.clear();

    expect(savedTables.get(await storageKey('left-view'))).toMatchObject({
      sort: { key: 'age', direction: 'desc' },
    });
  });

  it('saves a choice made just before another namespace to the entry it was made in', async () => {
    app.preferences({ gridTablePersistenceMode: 'namespaced' });
    await saveTable('namespace-pods', 'team-b', { sort: { key: 'name', direction: 'asc' } });
    await start();
    vi.useFakeTimers();
    await view.show(<Table namespace="team-a" />);
    await letSavesRun();

    await act(async () => table().setSortConfig({ key: 'age', direction: 'desc' }));
    await view.show(<Table namespace="team-b" />);
    await letSavesRun();

    expect(savedTables.get(await storageKey('namespace-pods', 'team-a'))).toMatchObject({
      sort: { key: 'age', direction: 'desc' },
    });
    expect(savedTables.get(await storageKey('namespace-pods', 'team-b'))).toMatchObject({
      sort: { key: 'name', direction: 'asc' },
    });
  });

  it.each([
    ['another namespace', 'team-c'],
    ['another view', null],
  ])('leaves an entry alone that is only passed on the way to %s', async (_name, destination) => {
    app.preferences({ gridTablePersistenceMode: 'namespaced' });
    await saveTable('namespace-pods', 'team-a', { sort: { key: 'age', direction: 'desc' } });
    await saveTable('namespace-pods', 'team-b', { sort: { key: 'name', direction: 'asc' } });
    await start();
    vi.useFakeTimers();
    let setShown: ((namespace: string | null) => void) | undefined;
    const goTo = (namespace: string | null) =>
      requireValue(setShown, 'expected the view')(namespace);
    const Namespace = () => {
      const [namespace, setNamespace] = useState<string | null>('team-a');
      setShown = setNamespace;
      return namespace ? <Table namespace={namespace} /> : null;
    };
    await view.show(<Namespace />);
    await letSavesRun();
    expect(table().sortConfig).toEqual({ key: 'age', direction: 'desc' });

    // Not awaited: team-b's saved state has no time to load.
    act(() => goTo('team-b'));
    act(() => goTo(destination));
    await letSavesRun();

    expect(savedTables.get(await storageKey('namespace-pods', 'team-b'))).toMatchObject({
      sort: { key: 'name', direction: 'asc' },
    });
    expect(savedTables.has(await storageKey('namespace-pods', 'team-c'))).toBe(false);
  });

  it('restores a reloaded window without replacing or deleting layouts saved by a peer', async () => {
    const changed = await storageKey('cluster-nodes');
    const cleared = await storageKey('cluster-rbac');
    const namespaces = await storageKey('shared-namespace-filter');
    const peerSort = { key: 'name', direction: 'asc' } as const;
    await saveTable('cluster-nodes', undefined, { sort: peerSort });
    await saveTable('cluster-rbac', undefined, { sort: peerSort });
    await saveTable('shared-namespace-filter', undefined, { filters: requestedNamespaces });
    const saved = new Map(savedTables);
    restoreWindowSort(changed, 2);
    await start();
    vi.useFakeTimers();
    await view.show(
      <Table viewId="cluster-nodes" isNamespaceScoped={false} shareNamespaceFilter />
    );
    await letSavesRun();
    expect(table().sortConfig).toMatchObject({ key: 'age', direction: 'desc' });
    // A delayed event from an earlier reset cannot erase this newer layout.
    await act(async () => app.events.emit('settings:views-reset', 1));
    expect(table().sortConfig).toMatchObject({ key: 'age', direction: 'desc' });
    await view.show(<Table key="cleared" viewId="cluster-rbac" isNamespaceScoped={false} />);
    await letSavesRun();
    expect(savedTables.get(cleared)).toEqual(saved.get(cleared));
    expect(savedTables.get(changed)).toEqual(saved.get(changed));
    expect(savedTables.get(namespaces)).toEqual(saved.get(namespaces));
    await act(async () => table().setSortConfig({ key: 'age', direction: 'asc' }));
    await letSavesRun();
    expect(savedTables.get(cleared)).toMatchObject({ sort: { key: 'age', direction: 'asc' } });
    expect(app.backend.calls('SetGridTablePersistence').find(([key]) => key === cleared)?.[2]).toBe(
      2
    );
  });

  it('saves the state a restored workspace gives a table, without another choice', async () => {
    const changed = await storageKey('cluster-nodes');
    const cleared = await storageKey('cluster-rbac');
    const namespaces = await storageKey('shared-namespace-filter');
    await saveTable('cluster-nodes', undefined, { sort: { key: 'name', direction: 'asc' } });
    await saveTable('cluster-rbac', undefined, { sort: { key: 'name', direction: 'asc' } });
    await start();
    vi.useFakeTimers();

    await restoreSavedClusterTableState(dev.clusterId, {
      [changed]: { version: 3, sort: { key: 'age', direction: 'desc' } },
      [namespaces]: { version: 3, filters: requestedNamespaces },
    });
    await view.show(
      <Table viewId="cluster-nodes" isNamespaceScoped={false} shareNamespaceFilter />
    );
    await letSavesRun();
    await view.show(<Table key="cleared" viewId="cluster-rbac" isNamespaceScoped={false} />);
    await letSavesRun();

    expect(savedTables.get(changed)).toMatchObject({ sort: { key: 'age', direction: 'desc' } });
    expect(savedTables.get(namespaces)).toMatchObject({ filters: requestedNamespaces });
    expect(savedTables.has(cleared)).toBe(false);
  });

  it('does not restore a pending filter when a window checkpoint races Reset All Views', async () => {
    await start();
    vi.useFakeTimers();
    app.backend.answer('ClearGridTablePersistence', () => {
      app.events.emit('settings:views-reset', 1);
      return { revision: 1, removed: 0 };
    });
    await view.show(<Table namespace="team-a" />);
    await act(async () =>
      table().setFilters({ ...DEFAULT_GRID_TABLE_FILTER_STATE, search: 'payments' })
    );

    await act(async () => {
      const reset = clearAllGridTableState();
      flushPendingGridTableSaves();
      await reset;
    });
    await letSavesRun();

    expect(table().filters.search).toBe('');
    expect(getGridTablePersistenceSnapshot()).toEqual({});
    expect(savedTables.size).toBe(0);
    expect(app.events.emitted('settings:views-reset')).toEqual([]);

    // Wails also delivers the broadcast back to the initiating renderer.
    await act(async () =>
      table().setFilters({ ...DEFAULT_GRID_TABLE_FILTER_STATE, search: 'new' })
    );
    await act(async () => app.events.emit('settings:views-reset', 1));
    expect(table().filters.search).toBe('new');
  });

  it('discards open and inactive layouts when a peer resets views during a pending edit', async () => {
    app.preferences({ gridTablePersistenceMode: 'namespaced' });
    await saveTable('namespace-pods', 'team-a', { columnVisibility: { age: false } });
    await saveTable('namespace-pods', 'team-b', { sort: { key: 'age', direction: 'desc' } });
    await start();
    vi.useFakeTimers();
    await view.show(<Table namespace="team-a" />);
    expect(table().columnVisibility).toEqual({ age: false });
    await act(async () =>
      table().setFilters({ ...DEFAULT_GRID_TABLE_FILTER_STATE, search: 'payments' })
    );

    savedTables.clear();
    await act(async () => {
      app.events.emit('settings:views-reset', 1);
      flushPendingGridTableSaves();
    });
    await letSavesRun();
    expect(table().filters.search).toBe('');
    expect(table().columnVisibility).toEqual({});
    await view.show(<Table namespace="team-b" />);
    expect(table().sortConfig).toBeNull();
    expect(savedTables.size).toBe(0);
    expect(app.events.emitted('settings:views-reset')).toEqual([]);
  });

  it('does not restore a stale first layout read when a peer resets views before it returns', async () => {
    await saveTable('cluster-nodes', undefined, { sort: { key: 'age', direction: 'desc' } });
    app.backend.answer('GetGridTablePersistence', () => {
      const oldLayouts = Object.fromEntries(savedTables);
      savedTables.clear();
      app.events.emit('settings:views-reset', 1);
      return oldLayouts;
    });
    await start();
    await view.show(<Table viewId="cluster-nodes" isNamespaceScoped={false} />);
    expect(table().hydrated).toBe(true);
    expect(table().sortConfig).toBeNull();
    expect(getGridTablePersistenceSnapshot()).toEqual({});
  });

  it('retires the previous checkpoint when a peer resets views during window restore', async () => {
    const key = await storageKey('cluster-nodes');
    restoreWindowSort(key);
    app.backend.answer('GetGridTablePersistence', () => {
      app.events.emit('settings:views-reset', 1);
      return {};
    });
    await start();
    await view.show(<Table viewId="cluster-nodes" isNamespaceScoped={false} />);
    expect(table().sortConfig).toBeNull();
    const checkpoints = app.backend
      .calls('ApplyWorkspaceCommand')
      .flatMap(([, edit]) => edit.tables ?? []);
    expect(checkpoints).toEqual([]);
  });

  it('resets custom column presentation and keeps their definitions saved', async () => {
    const ownerKey = ownerColumn.key;
    await saveTable('namespace-pods', '__shared__', {
      customColumns: [ownerColumn],
      columnOrder: [ownerKey, 'name', 'age'],
      columnVisibility: { [ownerKey]: false },
    });
    await start();
    vi.useFakeTimers();
    await view.show(<Table namespace="team-a" />);
    expect(table().columnOrder).toEqual([ownerKey, 'name', 'age']);

    app.backend.answer('ClearGridTablePersistence', () => {
      const count = savedTables.size;
      savedTables.clear();
      return { revision: 1, removed: count };
    });
    await act(async () => {
      await clearAllGridTableState();
    });
    await letSavesRun();

    expect(table().customColumns).toEqual([ownerColumn]);
    expect(table().columnOrder).toBeNull();
    expect(table().columnVisibility).toEqual({});
    expect(savedTables.get(await storageKey('namespace-pods', '__shared__'))).toEqual({
      version: 3,
      customColumns: [ownerColumn],
    });
  });

  describe('filters requested by another view', () => {
    const requested: GridTableFilterState = {
      ...DEFAULT_GRID_TABLE_FILTER_STATE,
      kinds: { mode: 'some', values: ['Pod'] },
      namespaces: { mode: 'some', values: ['payments'] },
      queryFacets: { findings: { mode: 'some', values: ['restarts'] } },
    };
    const AttentionTable = ({ onHydrated }: Readonly<{ onHydrated?: () => void }>) => (
      <Table
        viewId="cluster-attention"
        isNamespaceScoped={false}
        filterRequestClusterId={dev.clusterId}
        onHydrated={onHydrated}
      />
    );
    const request = (
      clusterId: string,
      destinationViewId = 'cluster-attention',
      filters = requested
    ) => requestGridTableFilters({ clusterId, destinationViewId, filters });

    it('are the filters of its first hydrated render, and are taken once', async () => {
      await start();
      request(dev.clusterId, 'cluster-workloads');
      await view.show(<AttentionTable />);
      expect(table().filters).toEqual(DEFAULT_GRID_TABLE_FILTER_STATE);

      await view.show(null);
      hydratedFilters = [];
      request('another-cluster');
      request(dev.clusterId);
      await view.show(<AttentionTable />);
      expect(hydratedFilters.length).toBeGreaterThan(0);
      expect(hydratedFilters).toEqual(hydratedFilters.map(() => requested));

      await act(async () => table().setFilters(DEFAULT_GRID_TABLE_FILTER_STATE));
      await view.show(null);
      await view.show(<AttentionTable />);
      expect(table().filters).toEqual(DEFAULT_GRID_TABLE_FILTER_STATE);
    });

    it('take a request that arrives while the table finishes hydrating', async () => {
      const later: GridTableFilterState = {
        ...requested,
        namespaces: { mode: 'some', values: ['orders'] },
      };
      let sent = false;
      const requestLater = () => {
        if (!sent) {
          sent = true;
          request(dev.clusterId, 'cluster-attention', later);
        }
      };
      await start();
      request(dev.clusterId);

      await view.show(<AttentionTable onHydrated={requestLater} />);

      expect(sent).toBe(true);
      expect(table().filters).toEqual(later);
    });

    it('replace the filters of a table that has already hydrated', async () => {
      await start();
      await view.show(<AttentionTable />);
      expect(table().hydrated).toBe(true);

      await act(async () => request('another-cluster'));
      expect(table().filters).toEqual(DEFAULT_GRID_TABLE_FILTER_STATE);
      await act(async () => request(dev.clusterId));
      expect(table().filters).toEqual(requested);
    });
  });
});
