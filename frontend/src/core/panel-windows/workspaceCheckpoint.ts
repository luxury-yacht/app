import { ApplyWorkspaceCommand } from '@/core/backend-api';
import type { panelwindow } from '@/core/backend-api/models';
import { desktopRuntimeAvailable } from '@/core/desktop-runtime';
import { routeMap, type WorkspaceSnapshot, workspaceViews } from '@/core/navigation/workspaceViews';
import {
  getClusterTabOrder,
  mergeClusterTabOrder,
  restoreWindowClusterTabOrder,
  subscribeClusterTabOrder,
} from '@/core/persistence/clusterTabOrder';
import { GLOBAL_TABLE_OWNERS } from '@/modules/global/globalTableOwner';
import { panelTargetFromSnapshot } from '@/modules/object-panel/panelTarget';
import {
  flushPendingGridTableSaves,
  restoreSavedClusterTableState,
  restoreWorkspaceTableState,
  subscribeTableLayouts,
  tableLayoutsForPrefix,
  tableOwnerPrefix,
} from '@/shared/components/tables/persistence/gridTablePersistence';
import { parseGlobalViewType } from '@/types/navigation/views';
import { reportOperationalError } from '@/utils/errorHandler';
import { readSavedClusterViewState } from './clusterViewState';
import { untilSettled } from './publicationQueue';

function hydrate(views: panelwindow.WorkspaceViews): WorkspaceSnapshot {
  if (views.schemaVersion !== 1 || !Number.isSafeInteger(views.revision) || views.revision < 1) {
    throw new Error('Unsupported workspace checkpoint');
  }
  return {
    revision: views.revision,
    activeClusterId: views.activeClusterId ?? '',
    workspace: views.workspace === 'global' ? 'global' : 'cluster',
    activeGlobalView: parseGlobalViewType(views.activeGlobalView) ?? 'fleet',
    clusters: routeMap(
      (views.clusters ?? []).map((view) => readSavedClusterViewState(view, view.clusterId))
    ),
  };
}

const globals: string[] = Object.values(GLOBAL_TABLE_OWNERS).map(({ identity }) => identity);

function currentRoutes(): panelwindow.WorkspaceViews {
  const { workspace, revision, activeGlobalView, activeClusterId, clusters } =
    workspaceViews.getSnapshot();
  return {
    schemaVersion: 1,
    revision,
    workspace,
    activeGlobalView,
    activeClusterId,
    clusters: Array.from(clusters, ([clusterId, view]) => ({ clusterId, ...view })),
  };
}

type Change = Omit<panelwindow.WorkspaceEdit, 'page' | 'sequence'>;
type Metadata = { views?: true; order?: true };

// One writer per native page, independent of the React root. Commands are
// serialized, so an arrangement cannot overtake a route or table edit.
// Replaced pages retire their pending work even if transport calls are slow.
class WorkspaceClient {
  private members = new Map<string, string>();
  private order?: string[];
  private readonly panels = new Map<string, panelwindow.WorkspaceSnapshot>();
  private readonly prefixes = new Map<string, Promise<string>>();
  private sequence = 0;
  private tail = Promise.resolve();
  private pending?: Metadata;
  private readonly dirty = new Set<string>();
  private resetOnConfirmation = false;
  private failed?: { change: Metadata; keys: string[] };
  admission = Promise.resolve();
  private disposed = false;
  private readonly unsubscribe: Array<() => void> = [];

  readonly name: string;
  readonly openedClusterId?: string;
  private readonly page: number;
  constructor(name: string, page: number, state?: panelwindow.WorkspaceRevision | null) {
    this.name = name;
    this.openedClusterId = state?.openedClusterId;
    this.page = page;
    if (state?.views || state?.tables || state?.globalTables) {
      this.order = state.clusterIds ?? undefined;
    }
    for (const id of state?.clusterIds ?? []) {
      this.panels.set(id, { revision: state?.revision ?? 0, panels: [] });
    }
    for (const panel of state?.panels ?? []) {
      this.panels.get(panelTargetFromSnapshot(panel.tab).clusterId)?.panels?.push(panel);
    }
    this.unsubscribe.push(workspaceViews.subscribe(() => this.stage({ views: true })));
    this.unsubscribe.push(subscribeClusterTabOrder(() => this.stage({ order: true })));
    this.unsubscribe.push(
      subscribeTableLayouts((key) => {
        // During recovery the writer cannot address per-cluster layouts
        // until the selection transaction confirms their owners.
        if (!key && this.order) {
          this.resetOnConfirmation = true;
          return;
        }
        this.dirty.add(key);
        this.stage({});
      })
    );
  }

  dispose() {
    this.disposed = true;
    for (const release of this.unsubscribe) {
      release();
    }
  }

  confirm(members: Map<string, string>) {
    const previous = this.members;
    this.members = members;
    if (!this.order) {
      // The saved order can arrive before discovery can translate its selections.
      if ([...members.keys()].some((selection) => !previous.has(selection))) {
        this.stage({ order: true });
      }
      return;
    }
    const byID = new Map([...members].map(([selection, id]) => [id, selection]));
    const ordered = this.order.flatMap((id) => byID.get(id) ?? []);
    this.order = undefined;
    if (this.resetOnConfirmation) {
      this.resetOnConfirmation = false;
      this.dirty.add('');
      this.stage({});
    }
    if (ordered.length) {
      restoreWindowClusterTabOrder(ordered);
    }
  }

  private orderedClusterIds() {
    const order = mergeClusterTabOrder([...this.members.keys()], getClusterTabOrder());
    return order.flatMap((selection) => this.members.get(selection) ?? []);
  }

  capture() {
    return {
      clusterIds: this.orderedClusterIds(),
      cursor: { page: this.page, sequence: this.sequence },
      snapshot: workspaceViews.getSnapshot(),
    };
  }

  takePanels(id: string) {
    const state = this.panels.get(id);
    this.panels.delete(id);
    return state;
  }

  private stage(change: Metadata) {
    if (!this.pending) {
      queueMicrotask(() => this.publish());
    }
    this.pending = { ...this.pending, ...change };
  }

  private async changedTables(keys: string[]): Promise<Change> {
    if (!keys.length) {
      return {};
    }
    const owners = [...this.members.values(), ...globals];
    const scoped = await Promise.all(
      owners.map(async (id) => {
        const prefix = this.prefixes.get(id) ?? tableOwnerPrefix(id);
        this.prefixes.set(id, prefix);
        return { id, prefix: await prefix };
      })
    );
    const changed = ({ prefix }: { prefix: string }) =>
      keys.some((key) => !key || key.startsWith(prefix));
    const result: Change = {};
    const tables = scoped.filter((item) => changed(item) && !globals.includes(item.id));
    if (tables.length) {
      result.tables = tables.map(({ id, prefix }) => ({
        clusterId: id,
        entries: JSON.stringify(tableLayoutsForPrefix(prefix)),
      }));
    }
    const global = scoped.filter((item) => globals.includes(item.id));
    if (global.some(changed)) {
      result.globalTables = JSON.stringify(
        Object.assign({}, ...global.map(({ prefix }) => tableLayoutsForPrefix(prefix)))
      );
    }
    return result;
  }

  private enqueue(action: () => Promise<void>) {
    const next = this.tail.then(async () => {
      if (!this.disposed && desktopRuntimeAvailable()) {
        await action();
      }
    });
    // The caller observes failures. Keep later edits from inheriting a rejection.
    this.tail = next.catch(() => undefined);
    return next;
  }

  private async send(edit: Change) {
    if (this.disposed || !Object.keys(edit).length) {
      return;
    }
    await ApplyWorkspaceCommand(this.name, { ...edit, page: this.page, sequence: ++this.sequence });
  }

  // A failed metadata edit is retried from current state, never from the
  // stale table contents or membership the first attempt tried to publish.
  private async metadata(change: Metadata, keys: string[]) {
    // The shell can edit an opening tab before its selection command lands.
    // Resolve routes, order and table owners only after admission or rollback.
    await untilSettled(() => this.admission);
    const next = { ...this.failed?.change, ...change };
    const changed = [...new Set([...(this.failed?.keys ?? []), ...keys])];
    const edit: Change = {};
    if (next.views) {
      edit.views = currentRoutes();
    }
    if (next.order && this.members.size) {
      edit.order = this.orderedClusterIds();
    }
    this.failed = { change: next, keys: changed };
    await this.send({ ...edit, ...(await this.changedTables(changed)) });
    this.failed = undefined;
  }

  private publish() {
    if (!this.pending) {
      return;
    }
    const change = this.pending;
    this.pending = undefined;
    const keys = [...this.dirty];
    this.dirty.clear();
    void this.enqueue(() => this.metadata(change, keys)).catch((error: unknown) => {
      if (!this.disposed) {
        reportOperationalError(error, { source: 'WorkspaceViews', action: 'commit' });
      }
    });
  }

  async flush(purpose: WorkspaceFlush) {
    // A tab can open or a table can schedule another save while a previous
    // edit is in flight. Drain both before capturing the cursor.
    await untilSettled(() => this.admission);
    const publishPending = () => {
      flushPendingGridTableSaves();
      this.publish();
      return this.tail;
    };
    await untilSettled(publishPending);
    // A close discards this window's checkpoint. A failed metadata edit
    // has already been reported and must not veto closing a tab or quitting.
    if (this.failed && purpose === 'checkpoint') {
      await this.enqueue(() => this.metadata({}, []));
      await untilSettled(publishPending);
    }
  }

  async arrange(groups: panelwindow.WorkspaceGroup[]) {
    this.publish();
    await this.enqueue(() => this.send({ docked: groups }));
  }
}

let client: WorkspaceClient | undefined;

export async function attachWorkspaceCheckpoint(
  window: panelwindow.WorkspaceDescriptor,
  page: number
) {
  const state = window.state;
  const source = window.namedRestore ? 'named' : 'window';
  if (state?.globalTables) {
    await restoreWorkspaceTableState(globals, JSON.parse(state.globalTables), source);
  }
  for (const item of state?.tables ?? []) {
    await restoreSavedClusterTableState(item.clusterId, JSON.parse(item.entries), source);
  }
  workspaceViews.initialize(state?.views ? hydrate(state.views) : undefined);
  const attached = new WorkspaceClient(window.windowName, page, state);
  client = attached;
  return () => {
    attached.dispose();
    if (client === attached) {
      client = undefined;
      workspaceViews.initialize();
    }
  };
}

export const confirmWorkspaceMembership = (members: Map<string, string>) =>
  client?.confirm(members);
export const openedWindowClusterId = () => client?.openedClusterId;
export function trackWorkspaceAdmission(settled: Promise<void>) {
  if (client) {
    client.admission = settled;
  }
}
export function captureWorkspaceCheckpoint() {
  if (!client) {
    throw new Error('Missing workspace writer');
  }
  return client.capture();
}
export const takeRestoredPanels = (clusterId: string) => client?.takePanels(clusterId);
export type WorkspaceFlush = 'checkpoint' | 'close';

export async function flushWorkspace(purpose: WorkspaceFlush = 'checkpoint') {
  await client?.flush(purpose);
}
export function dockedPublication(windowName: string, groups: panelwindow.WorkspaceGroup[]) {
  const writer = client;
  return async () => {
    if (!writer || writer.name !== windowName) {
      throw new Error('Missing workspace writer');
    }
    await writer.arrange(groups);
  };
}
