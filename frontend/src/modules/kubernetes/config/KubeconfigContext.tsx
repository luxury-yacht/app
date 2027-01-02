/**
 * frontend/src/modules/kubernetes/config/KubeconfigContext.tsx
 *
 * Context and provider for KubeconfigContext.
 * Defines shared state and accessors for the kubernetes feature.
 */

import { type BackendEnumValue, backendEnumGuard } from '@core/backend-api/enumValues';
import { backend, type types } from '@core/backend-api/models';
import { onEvent } from '@core/desktop-runtime';
import {
  computeClusterHashes,
  runGridTableGC,
} from '@shared/components/tables/persistence/gridTablePersistenceGC';
import { errorHandler } from '@utils/errorHandler';
import type React from 'react';
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from 'react';
import { readKubeconfigs, requestAppState } from '@/core/app-state-access';
import { ApplyClusterWorkspace } from '@/core/backend-api';
import { clusterWorkspaceStore } from '@/core/cluster-workspace/clusterWorkspaceStore';
import { eventBus } from '@/core/events';
import { workspaceViews } from '@/core/navigation/workspaceViews';
import { rendererPage } from '@/core/panel-windows/useRendererReadiness';
import {
  confirmWorkspaceMembership,
  openedWindowClusterId,
  trackWorkspaceAdmission,
} from '@/core/panel-windows/workspaceCheckpoint';
import { refreshOrchestrator } from '@/core/refresh';
import { clusterReadiness } from '@/core/refresh/clusterReadiness';
import { getWindowIdentity } from '@/core/window-identity';
import { GLOBAL_TABLE_OWNERS } from '@/modules/global/globalTableOwner';
import { statusError } from '@/utils/errorStatus';
import {
  buildSelectionTransitionPlan,
  clusterFileLabel,
  type KnownKubeconfig,
  normalizeSelections,
  openKubeconfigs,
  rememberKubeconfigs,
  resolveClusterMeta,
  resolveNextActiveSelection,
  retainedActiveSelection,
  type SelectionTransitionPlan,
  selectedClusterIdsFor,
} from './kubeconfigSelection';

export type KubeconfigDiscoveryState = BackendEnumValue<backend.KubeconfigDiscoveryState>;

const isKubeconfigDiscoveryState = backendEnumGuard(backend.KubeconfigDiscoveryState);

export interface ClusterClosePreparation {
  /** The cluster committed by native close, or null for a guard-only participant. */
  committedClusterId: string | null;
  release: () => void;
}
export type ClusterClosePreflight = (
  clusterId: string,
  admitted: Promise<void>
) => Promise<ClusterClosePreparation | null>;

async function prepareClusterClose(
  preflights: readonly ClusterClosePreflight[],
  clusterId: string,
  admitted: Promise<void>
): Promise<ClusterClosePreparation | null> {
  const preparations: ClusterClosePreparation[] = [];
  const release = () =>
    preparations.forEach((preparation) => {
      preparation.release();
    });
  try {
    for (const preflight of preflights) {
      const preparation = await preflight(clusterId, admitted);
      if (!preparation) {
        release();
        return null;
      }
      preparations.push(preparation);
    }
    if (!preparations.some((preparation) => preparation.committedClusterId === clusterId)) {
      throw new Error('Native cluster close was not committed');
    }
    return { committedClusterId: clusterId, release };
  } catch (error) {
    release();
    throw error;
  }
}

const resolveKubeconfigDiscoveryState = (
  state: string,
  kubeconfigs: types.KubeconfigInfo[]
): KubeconfigDiscoveryState => {
  if (isKubeconfigDiscoveryState(state)) {
    return state;
  }
  return kubeconfigs.length > 0 ? 'available' : 'no_kubeconfigs';
};

async function readWindowKubeconfigs(refreshWorkspace: boolean) {
  const [discovery, membership] = await Promise.allSettled([
    requestAppState({ resource: 'kubeconfigs', read: readKubeconfigs }),
    refreshWorkspace ? clusterWorkspaceStore.refresh() : clusterWorkspaceStore.hydrate(),
  ]);
  if (membership.status === 'rejected') {
    throw membership.reason;
  }
  // Initial admission, including a named workspace restore, requires discovery.
  // Later transfers and search path edits can retire tabs even if it fails.
  if (!refreshWorkspace && discovery.status === 'rejected') {
    throw discovery.reason;
  }
  return { discovery, membership: membership.value };
}

interface KubeconfigContextType {
  /** The contexts that can be opened: the latest discovery. */
  kubeconfigs: types.KubeconfigInfo[];
  /** Every context seen since launch, including open ones discovery cannot list. */
  knownKubeconfigs: readonly KnownKubeconfig[];
  kubeconfigDiscoveryState: KubeconfigDiscoveryState;
  kubeconfigSearchPaths: string[];
  selectedKubeconfigs: string[];
  managedKubeconfigs: string[];
  selectedKubeconfig: string;
  selectedClusterId: string;
  selectedClusterName: string;
  /** Restoring the window is passive. Opening or switching tabs is foreground. */
  initialClusterSelection: boolean;
  selectedClusterIds: string[];
  /** Includes closing tabs until native close accepts their removal. */
  managedClusterIds: string[];
  kubeconfigsLoading: boolean;
  setSelectedKubeconfigs: (configs: string[]) => Promise<void>;
  openKubeconfig: (selection: string) => Promise<void>;
  closeKubeconfig: (selectionOrClusterId: string) => Promise<void>;
  setActiveKubeconfig: (config: string) => void;
  /** The window shows nothing of the active cluster, so the cluster is not in view. */
  setActiveClusterHidden: (hidden: boolean) => void;
  /** The clusters an open comparison reads. They are in view as well. */
  setComparedClusters: (clusterIds: string[]) => void;
  getClusterMeta: (config: string) => { id: string; name: string };
  loadKubeconfigs: (refreshWorkspace?: boolean) => Promise<void>;
  registerClusterClosePreflight: (preflight: ClusterClosePreflight) => () => void;
}

const KubeconfigContext = createContext<KubeconfigContextType | undefined>(undefined);

export const useKubeconfig = () => {
  const context = useContext(KubeconfigContext);
  if (!context) {
    throw new Error('useKubeconfig must be used within KubeconfigProvider');
  }
  return context;
};

interface KubeconfigProviderProps {
  children: ReactNode;
}

/** Each kubeconfig context seen since launch by its cluster ID, for naming clusters. */
export const useKubeconfigsByClusterId = (): ReadonlyMap<string, KnownKubeconfig> => {
  const { knownKubeconfigs } = useKubeconfig();
  return useMemo(
    () => new Map(knownKubeconfigs.map((config) => [config.clusterId, config])),
    [knownKubeconfigs]
  );
};

interface FixedClusterProviderProps {
  children: ReactNode;
  clusterId: string;
  clusterName?: string;
}

/**
 * Read-only cluster identity for a native panel webview. It deliberately omits
 * KubeconfigProvider's workspace acquisition and selection transitions: a panel
 * window belongs to one open cluster and never selects another.
 */
export const FixedClusterProvider: React.FC<FixedClusterProviderProps> = ({
  children,
  clusterId,
  clusterName = clusterId,
}) => {
  const value = useMemo<KubeconfigContextType>(
    () => ({
      kubeconfigs: [],
      knownKubeconfigs: [],
      kubeconfigDiscoveryState: 'available',
      kubeconfigSearchPaths: [],
      selectedKubeconfigs: [clusterId],
      managedKubeconfigs: [clusterId],
      selectedKubeconfig: clusterId,
      selectedClusterId: clusterId,
      selectedClusterName: clusterName,
      initialClusterSelection: true,
      selectedClusterIds: [clusterId],
      managedClusterIds: [clusterId],
      kubeconfigsLoading: false,
      setSelectedKubeconfigs: () => Promise.resolve(),
      openKubeconfig: () => Promise.resolve(),
      closeKubeconfig: () => Promise.resolve(),
      setActiveKubeconfig: () => undefined,
      setActiveClusterHidden: () => undefined,
      setComparedClusters: () => undefined,
      getClusterMeta: () => ({ id: clusterId, name: clusterName }),
      loadKubeconfigs: () => Promise.resolve(),
      registerClusterClosePreflight: () => () => undefined,
    }),
    [clusterId, clusterName]
  );
  return <KubeconfigContext.Provider value={value}>{children}</KubeconfigContext.Provider>;
};

type SelectionTransitionOptions = {
  configs: string[];
  requestId: number;
  activeSelection?: string;
  context: string;
  errorMessage: string;
};

export const KubeconfigProvider: React.FC<KubeconfigProviderProps> = ({ children }) => {
  const [kubeconfigs, setKubeconfigs] = useState<types.KubeconfigInfo[]>([]);
  const [kubeconfigDiscoveryState, setKubeconfigDiscoveryState] =
    useState<KubeconfigDiscoveryState>('available');
  const [kubeconfigSearchPaths, setKubeconfigSearchPaths] = useState<string[]>([]);
  const [selectedKubeconfigs, setSelectedKubeconfigsState] = useState<string[]>([]);
  const [selectedKubeconfig, setSelectedKubeconfigState] = useState<string>('');
  const [committedSelectedKubeconfigs, setCommittedSelectedKubeconfigs] = useState<string[]>([]);
  const [kubeconfigsLoading, setKubeconfigsLoading] = useState(true);
  const [discoveryRefreshPending, setDiscoveryRefreshPending] = useState(false);
  // Every context seen since launch. An open cluster keeps its ID, and with it
  // its panels and data, when its file is missing from a later discovery.
  const [knownKubeconfigs, setKnownKubeconfigs] = useState<KnownKubeconfig[]>([]);
  const knownKubeconfigsRef = useRef<KnownKubeconfig[]>([]);
  const selectedKubeconfigsRef = useRef<string[]>([]);
  const selectedKubeconfigRef = useRef<string>('');
  const committedSelectionsRef = useRef<string[]>([]);
  const committedActiveRef = useRef<string>('');
  const latestSelectionRequestIdRef = useRef(0);
  const latestActiveIntentRef = useRef(0);
  // These queues are this window's ordering guarantee, not a copy of the
  // backend's: each ApplyClusterWorkspace is its own request and carries no
  // sequence, so two sent together can reach the backend in either order. The
  // backend applies a window's selection commands in lock order without
  // dropping older ones, and applies visibility commands without that lock.
  // Sending the next command only after the previous one settles keeps the
  // user's last tab change last.
  const selectionQueueRef = useRef<Promise<void> | null>(null);
  const visibilityQueueRef = useRef<Promise<void> | null>(null);
  const latestVisibilityRequestIdRef = useRef(0);
  const activeClusterHiddenRef = useRef(false);
  const comparedClustersRef = useRef<string[]>([]);
  // The list that the last command carried.
  const reportedComparedClustersRef = useRef(comparedClustersRef.current);
  const clusterClosePreflightsRef = useRef(new Set<ClusterClosePreflight>());
  const closingClustersRef = useRef(new Map<string, Promise<void>>());
  const waitingSelectionsRef = useRef<Array<(remaining: readonly string[]) => void>>([]);
  const closingSelectionsRef = useRef(new Set<string>());
  const [closingSelections, setClosingSelections] = useState<ReadonlySet<string>>(new Set());
  const pendingOpenIntentsRef = useRef(new Map<string, symbol>());
  // Hold the open-cluster set until the backend confirms selection updates.
  const selectionPendingRef = useRef(false);

  useEffect(() => clusterWorkspaceStore.acquire(), []);

  // Public selection follows the active tab immediately so cluster-scoped UI
  // cannot keep rendering the previous cluster while activation is pending.
  const selectedClusterMeta = useMemo(
    () => resolveClusterMeta(selectedKubeconfig, knownKubeconfigs),
    [selectedKubeconfig, knownKubeconfigs]
  );

  // Global keeps the selected tab, but the next visit is foreground even
  // when navigation returns to it without selecting a kubeconfig again.
  const workspace = useSyncExternalStore(
    workspaceViews.subscribe,
    () => workspaceViews.getSnapshot().workspace
  );

  // The first tab is passive only during restoration. A native window
  // explicitly opened for this cluster already has a foreground visit.
  const [restoredSelection, setRestoredSelection] = useState<string | null>(null);
  if (restoredSelection === null && !kubeconfigsLoading) {
    setRestoredSelection(
      openedWindowClusterId() === selectedClusterMeta.id ? '' : selectedKubeconfig
    );
  } else if (
    restoredSelection &&
    (workspace === 'global' || restoredSelection !== selectedKubeconfig)
  ) {
    setRestoredSelection('');
  }
  const initialClusterSelection =
    restoredSelection === null || restoredSelection === selectedKubeconfig;

  useEffect(() => {
    selectedKubeconfigsRef.current = selectedKubeconfigs;
  }, [selectedKubeconfigs]);

  useEffect(() => {
    selectedKubeconfigRef.current = selectedKubeconfig;
  }, [selectedKubeconfig]);

  const getClusterMeta = useCallback(
    (selection: string) => resolveClusterMeta(selection, knownKubeconfigs),
    [knownKubeconfigs]
  );

  const managedClusterIds = useMemo(
    () => selectedClusterIdsFor(selectedKubeconfigs, knownKubeconfigs),
    [knownKubeconfigs, selectedKubeconfigs]
  );
  const visibleSelections = useMemo(
    () => selectedKubeconfigs.filter((selection) => !closingSelections.has(selection)),
    [selectedKubeconfigs, closingSelections]
  );
  const selectedClusterIds = useMemo(
    () => selectedClusterIdsFor(visibleSelections, knownKubeconfigs),
    [knownKubeconfigs, visibleSelections]
  );
  const visibleSelectionsFor = useCallback(
    (selections: string[]) =>
      selections.filter((value) => !closingSelectionsRef.current.has(value)),
    []
  );
  const markSelectionClosing = useCallback((selection: string, closing: boolean) => {
    if (closing) {
      closingSelectionsRef.current.add(selection);
    } else {
      closingSelectionsRef.current.delete(selection);
    }
    setClosingSelections(new Set(closingSelectionsRef.current));
  }, []);

  const committedSelectedClusterIds = useMemo(
    () => selectedClusterIdsFor(committedSelectedKubeconfigs, knownKubeconfigs),
    [committedSelectedKubeconfigs, knownKubeconfigs]
  );

  // The open cluster set: a cluster that leaves it loses its refresh runtime.
  useEffect(() => {
    if (selectionPendingRef.current) {
      return;
    }
    refreshOrchestrator.setConnectedClusters(committedSelectedClusterIds);
  }, [committedSelectedClusterIds]);

  // Every command names the cluster in view, or none while the active one is hidden.
  const clusterInView = useCallback(
    (clusterId: string) => (activeClusterHiddenRef.current ? '' : clusterId),
    []
  );

  const inViewFields = useCallback((visibleClusterId: string) => {
    const comparedClusterIds = comparedClustersRef.current;
    reportedComparedClustersRef.current = comparedClusterIds;
    return { visibleClusterId, comparedClusterIds };
  }, []);

  const activateVisibleCluster = useCallback(
    (clusterId: string, { reportFailure = false, holdRequests = true } = {}) => {
      const requestId = ++latestVisibilityRequestIdRef.current;
      const selectionRequestId = latestSelectionRequestIdRef.current;
      if (holdRequests) {
        clusterReadiness.beginForegroundActivation(clusterId);
      }
      const activate = () => {
        if (
          requestId !== latestVisibilityRequestIdRef.current ||
          selectionRequestId !== latestSelectionRequestIdRef.current
        ) {
          return Promise.resolve(null);
        }
        return clusterWorkspaceStore.reconcileCommand(
          () =>
            ApplyClusterWorkspace({
              page: rendererPage,
              windowId: getWindowIdentity(),
              selectedKubeconfigs: [],
              updateSelectedKubeconfigs: false,
              ...inViewFields(clusterId),
            }),
          () =>
            requestId === latestVisibilityRequestIdRef.current &&
            selectionRequestId === latestSelectionRequestIdRef.current &&
            !selectionPendingRef.current,
          'visibility'
        );
      };
      const pending = (visibilityQueueRef.current?.then(activate) ?? activate())
        .then((result) => {
          if (result?.error) {
            throw statusError(result.error);
          }
        })
        .catch((error) => {
          if (reportFailure) {
            errorHandler.handle(
              error,
              { action: 'activateInitialCluster' },
              'Failed to activate the initial cluster'
            );
          }
        })
        .finally(() => {
          if (holdRequests) {
            clusterReadiness.endForegroundActivation(clusterId);
          }
          if (visibilityQueueRef.current === pending) {
            visibilityQueueRef.current = null;
          }
        });
      visibilityQueueRef.current = pending;
    },
    [inViewFields]
  );

  /** Reports the active cluster unless the backend already has it, as `reported`, in view. */
  const reportClusterInView = useCallback(
    (activeSelection: string, reported: string) => {
      const inView = clusterInView(
        resolveClusterMeta(activeSelection, knownKubeconfigsRef.current).id
      );
      if (visibilityQueueRef.current || inView !== reported) {
        activateVisibleCluster(inView);
      } else if (reportedComparedClustersRef.current !== comparedClustersRef.current) {
        // The cluster in view stays the same, so its requests need not wait for this.
        activateVisibleCluster(inView, { holdRequests: false });
      }
    },
    [activateVisibleCluster, clusterInView]
  );

  const setComparedClusters = useCallback(
    (clusterIds: string[]) => {
      if (clusterIds.join('\n') === comparedClustersRef.current.join('\n')) {
        return;
      }
      comparedClustersRef.current = clusterIds;
      // A tab that is still opening reports them when that change ends.
      if (!selectionPendingRef.current) {
        reportClusterInView(
          selectedKubeconfigRef.current,
          clusterWorkspaceStore.getSnapshot().visibleClusterId
        );
      }
    },
    [reportClusterInView]
  );

  const setActiveClusterHidden = useCallback(
    (hidden: boolean) => {
      if (hidden === activeClusterHiddenRef.current) {
        return;
      }
      activeClusterHiddenRef.current = hidden;
      // A tab that is still opening is reported when that change ends.
      const active = selectedKubeconfigRef.current;
      if (!active || committedSelectionsRef.current.includes(active)) {
        reportClusterInView(active, clusterWorkspaceStore.getSnapshot().visibleClusterId);
      }
    },
    [reportClusterInView]
  );

  const applyVisibleSelection = useCallback((selections: string[], activeSelection: string) => {
    selectedKubeconfigsRef.current = selections;
    selectedKubeconfigRef.current = activeSelection;
    setSelectedKubeconfigsState(selections);
    setSelectedKubeconfigState(activeSelection);
  }, []);

  const applyCommittedSelection = useCallback((selections: string[], activeSelection: string) => {
    committedSelectionsRef.current = selections;
    committedActiveRef.current = activeSelection;
    setCommittedSelectedKubeconfigs(selections);
    // Only confirmed membership can retire a route. A discovery failure and a
    // tab hidden for a pending close leave the recovered navigation intact.
    confirmWorkspaceMembership(
      new Map(
        selections.map((selection) => [
          selection,
          resolveClusterMeta(selection, knownKubeconfigsRef.current).id,
        ])
      )
    );
    workspaceViews.reconcileSelection(
      selectedClusterIdsFor(selections, knownKubeconfigsRef.current),
      resolveClusterMeta(activeSelection, knownKubeconfigsRef.current).id
    );
  }, []);

  const activateSelection = useCallback(
    (config: string) => {
      if (config === selectedKubeconfigRef.current) {
        return;
      }
      selectedKubeconfigRef.current = config;
      setSelectedKubeconfigState(config);
      if (!config || committedSelectionsRef.current.includes(config)) {
        committedActiveRef.current = config;
        workspaceViews.selectCluster(resolveClusterMeta(config, knownKubeconfigsRef.current).id);
        reportClusterInView(config, clusterWorkspaceStore.getSnapshot().visibleClusterId);
      }
    },
    [reportClusterInView]
  );

  const hydrateSelection = useCallback(
    (selections: string[]) => {
      const normalized = normalizeSelections(selections);
      // The last active tab can be hidden behind Global, where the native
      // visible cluster is intentionally empty. Match only a confirmed ID.
      const { activeClusterId } = workspaceViews.getSnapshot();
      const preferred =
        selectedKubeconfigRef.current ||
        (activeClusterId &&
          normalized.find(
            (selection) =>
              resolveClusterMeta(selection, knownKubeconfigsRef.current).id === activeClusterId
          ));
      const active = retainedActiveSelection(normalized, preferred ?? '');
      applyVisibleSelection(normalized, active);
      applyCommittedSelection(normalized, active);
      const meta = resolveClusterMeta(active, knownKubeconfigsRef.current);
      if (meta.id) {
        activateVisibleCluster(clusterInView(meta.id), { reportFailure: true });
      } else {
        // No replacement activation will supersede an in-flight report or
        // a queued switch when Settings has removed the last tab.
        latestVisibilityRequestIdRef.current++;
      }
    },
    [activateVisibleCluster, applyVisibleSelection, applyCommittedSelection, clusterInView]
  );

  const applyDiscovery = useCallback(
    (
      discovery: Awaited<ReturnType<typeof readKubeconfigs>> | null,
      currentSelection: Awaited<ReturnType<typeof clusterWorkspaceStore.refresh>>,
      requestId: number
    ) => {
      const configs = discovery?.kubeconfigs || [];
      knownKubeconfigsRef.current = rememberKubeconfigs(knownKubeconfigsRef.current, [
        ...configs,
        ...openKubeconfigs(currentSelection?.clusters),
      ]);
      setKnownKubeconfigs(knownKubeconfigsRef.current);
      setKubeconfigs(configs);
      if (discovery) {
        setKubeconfigDiscoveryState(resolveKubeconfigDiscoveryState(discovery.state, configs));
        setKubeconfigSearchPaths(discovery.searchPaths || []);
      }
      if (
        requestId !== latestSelectionRequestIdRef.current ||
        selectionPendingRef.current ||
        closingClustersRef.current.size > 0
      ) {
        setDiscoveryRefreshPending(true);
        return;
      }
      hydrateSelection(currentSelection?.selectedKubeconfigs || []);
    },
    [hydrateSelection]
  );

  const discoverySequence = useRef(0);
  const loadKubeconfigs = useCallback(
    async (refreshWorkspace = true) => {
      const sequence = ++discoverySequence.current;
      const requestId = latestSelectionRequestIdRef.current;
      setKubeconfigsLoading(true);
      try {
        const { discovery, membership } = await readWindowKubeconfigs(refreshWorkspace);
        // Settings and another window's discovery notification can overlap.
        if (sequence !== discoverySequence.current) {
          return;
        }
        if (discovery.status === 'rejected') {
          applyDiscovery(null, membership, requestId);
          throw discovery.reason;
        }
        applyDiscovery(discovery.value, membership, requestId);
      } catch (error) {
        if (sequence !== discoverySequence.current) {
          return;
        }
        errorHandler.handle(
          error,
          {
            context: 'loadKubeconfigs',
          },
          'Failed to load kubeconfigs'
        );
        setKubeconfigs([]);
      } finally {
        if (sequence === discoverySequence.current) {
          setKubeconfigsLoading(false);
        }
      }
    },
    [applyDiscovery]
  );

  const selectionWorkPending = selectionPendingRef.current || closingSelections.size > 0;
  useEffect(() => {
    if (!discoveryRefreshPending || kubeconfigsLoading || selectionWorkPending) {
      return;
    }
    setDiscoveryRefreshPending(false);
    void loadKubeconfigs(true);
  }, [discoveryRefreshPending, kubeconfigsLoading, selectionWorkPending, loadKubeconfigs]);

  const beginSelectionTransition = useCallback(
    (plan: SelectionTransitionPlan) => {
      selectionPendingRef.current = true;
      applyVisibleSelection(plan.normalizedSelections, plan.nextActive);
      if (plan.shouldEmitChanging) {
        eventBus.emit('kubeconfig:changing', '');
      }
    },
    [applyVisibleSelection]
  );

  const completeSelectionTransition = useCallback(
    (plan: SelectionTransitionPlan, selections: string[], visibleClusterId: string) => {
      const confirmedSelections = normalizeSelections(selections);
      const confirmedActive = retainedActiveSelection(
        visibleSelectionsFor(confirmedSelections),
        selectedKubeconfigRef.current
      );
      applyVisibleSelection(confirmedSelections, confirmedActive);
      if (plan.shouldEmitSelectionChanged) {
        eventBus.emit('kubeconfig:selection-changed');
      }
      selectionPendingRef.current = false;
      applyCommittedSelection(confirmedSelections, confirmedActive);
      reportClusterInView(confirmedActive, visibleClusterId);
      if (plan.shouldEmitChanged) {
        eventBus.emit('kubeconfig:changed', '');
      }
    },
    [applyCommittedSelection, applyVisibleSelection, reportClusterInView, visibleSelectionsFor]
  );

  const rollbackSelectionTransition = useCallback(() => {
    selectionPendingRef.current = false;
    // Rejected commands also return the current membership, including an
    // empty window. Transport failures leave the last snapshot intact.
    const rollbackSelections = normalizeSelections([
      ...clusterWorkspaceStore.getSnapshot().selectedKubeconfigs,
    ]);
    const rollbackActive = retainedActiveSelection(
      visibleSelectionsFor(rollbackSelections),
      committedActiveRef.current
    );
    applyCommittedSelection(rollbackSelections, rollbackActive);
    applyVisibleSelection(rollbackSelections, rollbackActive);
    reportClusterInView(rollbackActive, clusterWorkspaceStore.getSnapshot().visibleClusterId);
  }, [applyCommittedSelection, applyVisibleSelection, reportClusterInView, visibleSelectionsFor]);

  const applySelectionTransition = useCallback(
    async ({
      configs,
      requestId,
      activeSelection,
      context,
      errorMessage,
    }: SelectionTransitionOptions) => {
      const previousSelections = selectedKubeconfigsRef.current;
      const previousActive = selectedKubeconfigRef.current;
      const normalizedSelections = normalizeSelections(configs);
      const plan = buildSelectionTransitionPlan(
        previousSelections,
        previousActive,
        normalizedSelections,
        activeSelection,
        knownKubeconfigsRef.current
      );

      try {
        beginSelectionTransition(plan);
        const apply = () =>
          clusterWorkspaceStore.reconcileCommand(
            () =>
              ApplyClusterWorkspace({
                page: rendererPage,
                windowId: getWindowIdentity(),
                selectedKubeconfigs: plan.normalizedSelections,
                updateSelectedKubeconfigs: true,
                ...inViewFields(clusterInView(plan.nextClusterId)),
              }),
            () => requestId === latestSelectionRequestIdRef.current
          );
        const pending = selectionQueueRef.current?.then(apply) ?? apply();
        const settled = pending.then(
          () => undefined,
          () => undefined
        );
        selectionQueueRef.current = settled;
        trackWorkspaceAdmission(settled);
        void settled.then(() => {
          if (selectionQueueRef.current === settled) {
            selectionQueueRef.current = null;
          }
        });
        const result = await pending;

        if (requestId !== latestSelectionRequestIdRef.current) {
          return;
        }
        if (result.error) {
          throw statusError(result.error);
        }
        completeSelectionTransition(
          plan,
          result.state.selectedKubeconfigs || [],
          result.state.visibleClusterId
        );
      } catch (error) {
        if (requestId !== latestSelectionRequestIdRef.current) {
          return;
        }
        rollbackSelectionTransition();
        errorHandler.handle(
          error,
          {
            context,
            configs: normalizedSelections,
          },
          errorMessage
        );
        throw error;
      }
    },
    [
      beginSelectionTransition,
      clusterInView,
      completeSelectionTransition,
      inViewFields,
      rollbackSelectionTransition,
    ]
  );

  // A second close can start while a selection waits on the first. All
  // waiting selections resume in request order after the final close.
  const waitForCloses = useCallback(
    () => new Promise<readonly string[]>((resolve) => waitingSelectionsRef.current.push(resolve)),
    []
  );

  const finishClusterClose = useCallback(
    (clusterId: string, selection: string) => {
      closingClustersRef.current.delete(clusterId);
      markSelectionClosing(selection, false);
      if (closingClustersRef.current.size === 0) {
        for (const resume of waitingSelectionsRef.current.splice(0)) {
          resume(selectedKubeconfigsRef.current);
        }
      }
    },
    [markSelectionClosing]
  );

  const setSelectedKubeconfigs = useCallback(
    async (configs: string[]) => {
      const activeIntent = ++latestActiveIntentRef.current;
      pendingOpenIntentsRef.current.clear();
      let selections = configs;
      if (closingClustersRef.current.size > 0) {
        const visible = visibleSelectionsFor(selectedKubeconfigsRef.current);
        const remaining = await waitForCloses();
        // Keep deliberate reopens, but omit tabs closed after this request.
        selections = configs.filter(
          (config) => !visible.includes(config) || remaining.includes(config)
        );
      }
      const requestId = latestSelectionRequestIdRef.current + 1;
      latestSelectionRequestIdRef.current = requestId;
      return applySelectionTransition({
        configs: selections,
        requestId,
        activeSelection:
          activeIntent === latestActiveIntentRef.current
            ? undefined
            : selectedKubeconfigRef.current,
        context: 'setSelectedKubeconfigs',
        errorMessage: 'Failed to set kubeconfigs',
      });
    },
    [applySelectionTransition, visibleSelectionsFor, waitForCloses]
  );

  const openKubeconfig = useCallback(
    async (target: string) => {
      if (!target.trim()) {
        return;
      }
      const activeIntent = ++latestActiveIntentRef.current;
      if (closingClustersRef.current.size > 0) {
        const openIntent = Symbol();
        pendingOpenIntentsRef.current.set(target, openIntent);
        await waitForCloses();
        if (pendingOpenIntentsRef.current.get(target) !== openIntent) {
          return;
        }
        pendingOpenIntentsRef.current.delete(target);
      }

      const requestId = latestSelectionRequestIdRef.current + 1;
      latestSelectionRequestIdRef.current = requestId;

      const previousSelections = selectedKubeconfigsRef.current;
      const nextSelections = previousSelections.includes(target)
        ? previousSelections
        : [...previousSelections, target];
      await applySelectionTransition({
        configs: nextSelections,
        requestId,
        activeSelection:
          activeIntent === latestActiveIntentRef.current ? target : selectedKubeconfigRef.current,
        context: 'openKubeconfig',
        errorMessage: 'Failed to open cluster',
      });
    },
    [applySelectionTransition, waitForCloses]
  );

  const adoptClosedSelection = useCallback(
    (selection: string, clusterId: string) => {
      const previous = selectedKubeconfigsRef.current;
      const remaining = previous.filter((value) => value !== selection);
      const plan = buildSelectionTransitionPlan(
        previous,
        selectedKubeconfigRef.current,
        remaining,
        selectedKubeconfigRef.current,
        knownKubeconfigsRef.current
      );
      ++latestSelectionRequestIdRef.current;
      // Native close already committed this removal. Replacing membership here
      // could reopen a sibling whose native response is still in flight.
      clusterWorkspaceStore.confirmClosedSelection(selection, clusterId);
      beginSelectionTransition(plan);
      completeSelectionTransition(
        plan,
        remaining,
        clusterWorkspaceStore.getSnapshot().visibleClusterId
      );
      refreshOrchestrator.setConnectedClusters(
        selectedClusterIdsFor(remaining, knownKubeconfigsRef.current)
      );
    },
    [beginSelectionTransition, completeSelectionTransition]
  );

  const closeKubeconfig = useCallback(
    (target: string): Promise<void> => {
      if (!target.trim()) {
        return Promise.resolve();
      }

      const targetSelection = selectedKubeconfigsRef.current.find((selection) => {
        if (selection === target) {
          return true;
        }
        return resolveClusterMeta(selection, knownKubeconfigsRef.current).id === target;
      });
      if (!targetSelection) {
        return Promise.resolve();
      }
      // A second close can supersede a reopen still waiting for the first close.
      pendingOpenIntentsRef.current.delete(targetSelection);
      const targetClusterId = resolveClusterMeta(targetSelection, knownKubeconfigsRef.current).id;
      const existing = closingClustersRef.current.get(targetClusterId);
      if (existing) {
        return existing;
      }
      const previousActive = selectedKubeconfigRef.current;
      const activeIntent = ++latestActiveIntentRef.current;
      const previousVisible = visibleSelectionsFor(selectedKubeconfigsRef.current);
      const admitted = selectionQueueRef.current ?? Promise.resolve();
      const resumeRequests = clusterWorkspaceStore.holdClusterRequests(targetClusterId);
      const close = async () => {
        let preparation: ClusterClosePreparation | null = null;
        let accepted = false;
        try {
          // Foreground changes can replace registrations while a close is pending.
          // Snapshot this transaction's participants before awaiting any of them.
          preparation = await prepareClusterClose(
            [...clusterClosePreflightsRef.current],
            targetClusterId,
            admitted
          );
          if (!preparation) {
            return;
          }
          await admitted;
          accepted = true;
          adoptClosedSelection(targetSelection, targetClusterId);
        } finally {
          preparation?.release();
          resumeRequests();
          finishClusterClose(targetClusterId, targetSelection);
          // A later close can leave this refused tab as the only survivor.
          // Keep a newer selection, including the tab hidden behind Global.
          const restorePrevious =
            previousActive === targetSelection && activeIntent === latestActiveIntentRef.current;
          if (
            !accepted &&
            (!selectedKubeconfigRef.current || restorePrevious) &&
            selectedKubeconfigsRef.current.includes(targetSelection)
          ) {
            activateSelection(targetSelection);
          }
        }
      };
      // Capture panel guards before switching away can unmount their controls.
      const pending = close().catch((error) => {
        // Report once for all callers awaiting this close, after cleanup settles.
        errorHandler.handle(
          error,
          { context: 'closeKubeconfig', clusterId: targetClusterId },
          `Failed to close cluster "${clusterFileLabel(targetSelection, selectedKubeconfigsRef.current)}".`
        );
        throw error;
      });
      closingClustersRef.current.set(targetClusterId, pending);
      markSelectionClosing(targetSelection, true);
      activateSelection(
        resolveNextActiveSelection(
          previousVisible,
          previousActive,
          visibleSelectionsFor(selectedKubeconfigsRef.current)
        )
      );
      return pending;
    },
    [
      adoptClosedSelection,
      activateSelection,
      finishClusterClose,
      markSelectionClosing,
      visibleSelectionsFor,
    ]
  );

  const registerClusterClosePreflight = useCallback((preflight: ClusterClosePreflight) => {
    const preflights = clusterClosePreflightsRef.current;
    preflights.add(preflight);
    return () => preflights.delete(preflight);
  }, []);

  const setActiveKubeconfig = useCallback(
    (config: string) => {
      if (!config) {
        return;
      }
      if (!visibleSelectionsFor(selectedKubeconfigsRef.current).includes(config)) {
        return;
      }
      latestActiveIntentRef.current++;
      // Global can hide the restored tab without changing its selection.
      setRestoredSelection('');
      activateSelection(config);
    },
    [activateSelection, visibleSelectionsFor]
  );

  // Load kubeconfigs on mount
  useEffect(() => {
    void loadKubeconfigs(false);
  }, [loadKubeconfigs]);

  // Listen for backend kubeconfig watcher refresh events.
  useEffect(() => {
    const cancel = onEvent('kubeconfig:available-changed', () => {
      void loadKubeconfigs(true);
    });

    return () => {
      if (typeof cancel === 'function') {
        cancel();
      }
    };
  }, [loadKubeconfigs]);

  // Run GridTable persistence GC when kubeconfigs change or selection changes
  useEffect(() => {
    const runGC = async () => {
      const identities = new Set<string>();
      knownKubeconfigs.forEach((config) => {
        identities.add(config.clusterId);
      });
      selectedClusterIds.forEach((id) => {
        identities.add(id);
      });
      // No kubeconfig lists the owners of the Global tables. With no identities at
      // all, before the kubeconfigs are read, the clean-up keeps every cluster.
      if (identities.size > 0) {
        Object.values(GLOBAL_TABLE_OWNERS).forEach(({ identity }) => {
          identities.add(identity);
        });
      }
      const hashes = await computeClusterHashes(Array.from(identities));
      await runGridTableGC({ activeClusterHashes: hashes });
    };

    void runGC();
  }, [knownKubeconfigs, selectedClusterIds]);

  // Memoize context value
  const contextValue = useMemo(
    () => ({
      kubeconfigs,
      knownKubeconfigs,
      kubeconfigDiscoveryState,
      kubeconfigSearchPaths,
      selectedKubeconfigs: visibleSelections,
      managedKubeconfigs: selectedKubeconfigs,
      selectedKubeconfig,
      // Cluster-scoped UI follows the selected tab immediately.
      selectedClusterId: selectedClusterMeta.id,
      selectedClusterName: selectedClusterMeta.name,
      initialClusterSelection,
      selectedClusterIds,
      managedClusterIds,
      kubeconfigsLoading,
      setSelectedKubeconfigs,
      openKubeconfig,
      closeKubeconfig,
      setActiveKubeconfig,
      setActiveClusterHidden,
      setComparedClusters,
      getClusterMeta,
      loadKubeconfigs,
      registerClusterClosePreflight,
    }),
    [
      kubeconfigs,
      knownKubeconfigs,
      kubeconfigDiscoveryState,
      kubeconfigSearchPaths,
      visibleSelections,
      selectedKubeconfigs,
      selectedKubeconfig,
      selectedClusterMeta.id,
      selectedClusterMeta.name,
      initialClusterSelection,
      selectedClusterIds,
      managedClusterIds,
      kubeconfigsLoading,
      setSelectedKubeconfigs,
      openKubeconfig,
      closeKubeconfig,
      setActiveKubeconfig,
      setActiveClusterHidden,
      setComparedClusters,
      getClusterMeta,
      loadKubeconfigs,
      registerClusterClosePreflight,
    ]
  );

  return <KubeconfigContext.Provider value={contextValue}>{children}</KubeconfigContext.Provider>;
};
