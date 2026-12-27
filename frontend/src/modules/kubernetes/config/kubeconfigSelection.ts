import type { types } from '@core/backend-api/models';
import {
  getClusterTabOrder,
  getNextClusterTabSelectionAfterClose,
} from '@core/persistence/clusterTabOrder';
import type { ClusterWorkspaceWireState } from '@/core/cluster-workspace/clusterWorkspaceStore';

const hasWindowsDrivePrefix = (value: string): boolean => {
  if (!value || value.length < 2) {
    return false;
  }
  const first = value[0];
  const isAlpha = (first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z');
  if (!isAlpha || value[1] !== ':') {
    return false;
  }
  if (value.length === 2) {
    return true;
  }
  return value[2] !== ':';
};

const colonIndex = (value: string): number =>
  value.indexOf(':', hasWindowsDrivePrefix(value) ? 2 : 0);

// Ends a path that has a colon of its own (colonPathDelimiter in
// backend/kubeconfig_selection_contract.go).
const COLON_PATH_DELIMITER = '\0';

/**
 * The text that stands for a kubeconfig context here, in the backend and in saved
 * data. People read clusterLabels or clusterFileLabel.
 */
export const kubeconfigSelectionText = ({ path, context }: { path: string; context: string }) =>
  `${path}${colonIndex(path) >= 0 ? COLON_PATH_DELIMITER : ':'}${context}`;

const splitSelectionComponents = (selection: string): { path: string; context: string } => {
  const ownDelimiterIndex = selection.indexOf(COLON_PATH_DELIMITER);
  const delimiterIndex = ownDelimiterIndex >= 0 ? ownDelimiterIndex : colonIndex(selection);
  if (delimiterIndex === -1) {
    return { path: selection, context: '' };
  }
  return {
    path: selection.slice(0, delimiterIndex),
    context: selection.slice(delimiterIndex + 1),
  };
};

export const selectionContext = (selection: string): string =>
  splitSelectionComponents(selection).context;

/** A kubeconfig context and the cluster ID the backend assigned it (clusterIDFor). */
export type KnownKubeconfig = Pick<types.KubeconfigInfo, 'path' | 'context' | 'clusterId'>;

// A context the backend has not reported has no ID, so nothing can act on it.
export const resolveClusterMeta = (selection: string, configs: readonly KnownKubeconfig[]) => {
  const { path, context } = splitSelectionComponents(selection);
  const match = configs.find((config) => config.path === path && config.context === context);
  return { id: match?.clusterId ?? '', name: context };
};

/** The contexts the backend's open clusters use, whether discovery lists them or not. */
export const openKubeconfigs = (
  clusters: ClusterWorkspaceWireState['clusters'] | undefined
): KnownKubeconfig[] =>
  Object.entries(clusters ?? {}).flatMap(([clusterId, cluster]) =>
    cluster?.kubeconfig ? [{ ...splitSelectionComponents(cluster.kubeconfig), clusterId }] : []
  );

/** Adds newly reported contexts to the ones already seen. */
export const rememberKubeconfigs = (
  known: readonly KnownKubeconfig[],
  reported: readonly KnownKubeconfig[]
): KnownKubeconfig[] => {
  const byClusterId = new Map<string, KnownKubeconfig>();
  for (const config of [...reported, ...known]) {
    if (!byClusterId.has(config.clusterId)) {
      byClusterId.set(config.clusterId, config);
    }
  }
  return [...byClusterId.values()];
};

/**
 * A selection's file name, or its full path when another of `selections` has
 * the same file name and context.
 */
export const kubeconfigFileName = (selection: string, selections: Iterable<string>): string => {
  const parse = (value: string) => {
    const { path, context } = splitSelectionComponents(value);
    return { path, context, file: path.split(/[/\\]/).pop() ?? path };
  };
  const own = parse(selection);
  const isShared = [...selections].some((other) => {
    const { context, file } = parse(other);
    return other !== selection && file === own.file && context === own.context;
  });
  return isShared ? own.path : own.file;
};

/** `file:context` for a selection, with the file named by kubeconfigFileName. */
export const clusterFileLabel = (selection: string, selections: Iterable<string>): string =>
  `${kubeconfigFileName(selection, selections)}:${selectionContext(selection)}`;

/** Each selection's cluster name: its context, or clusterFileLabel when the context repeats. */
export const clusterLabels = (selections: readonly string[]): ReadonlyMap<string, string> => {
  const counts = new Map<string, number>();
  for (const context of selections.map(selectionContext)) {
    counts.set(context, (counts.get(context) ?? 0) + 1);
  }
  return new Map(
    selections.map((selection) => {
      const context = selectionContext(selection);
      const isUnique = context && counts.get(context) === 1;
      return [selection, isUnique ? context : clusterFileLabel(selection, selections)];
    })
  );
};

// Selection identity includes the full path and context; equal context names
// from different kubeconfig files remain separate selections. A context name can
// end in a space.
export const normalizeSelections = (selections: string[]): string[] => [
  ...new Set(selections.filter((selection) => selection.trim())),
];

export const selectedClusterIdsFor = (
  selections: string[],
  configs: readonly KnownKubeconfig[]
): string[] => {
  const ids = selections.map((selection) => resolveClusterMeta(selection, configs).id);
  return [...new Set(ids.filter(Boolean))];
};

export function retainedActiveSelection(selections: string[], current: string): string {
  return selections.includes(current) ? current : selections[0] || '';
}

const resolveActiveAfterClose = (
  previousSelections: string[],
  previousActive: string,
  normalizedSelections: string[]
): string => {
  const removedSelections = previousSelections.filter(
    (selection) => !normalizedSelections.includes(selection)
  );
  if (removedSelections.length !== 1) {
    return normalizedSelections[0] || '';
  }
  const nextAfterClose = getNextClusterTabSelectionAfterClose(
    previousSelections,
    removedSelections[0],
    previousActive,
    getClusterTabOrder()
  );
  return nextAfterClose && normalizedSelections.includes(nextAfterClose)
    ? nextAfterClose
    : normalizedSelections[0] || '';
};

export const resolveNextActiveSelection = (
  previousSelections: string[],
  previousActive: string,
  normalizedSelections: string[],
  activeSelection?: string
): string => {
  if (activeSelection !== undefined) {
    return normalizedSelections.includes(activeSelection) ? activeSelection : '';
  }
  const addedSelections = normalizedSelections.filter(
    (selection) => !previousSelections.includes(selection)
  );
  if (addedSelections.length > 0) {
    return addedSelections[addedSelections.length - 1];
  }
  if (previousActive && !normalizedSelections.includes(previousActive)) {
    return resolveActiveAfterClose(previousSelections, previousActive, normalizedSelections);
  }
  return previousActive && normalizedSelections.includes(previousActive)
    ? previousActive
    : normalizedSelections[0] || '';
};

export interface SelectionTransitionPlan {
  normalizedSelections: string[];
  nextActive: string;
  nextClusterId: string;
  shouldEmitChanging: boolean;
  shouldEmitChanged: boolean;
  shouldEmitSelectionChanged: boolean;
}

const selectionsAreEqual = (left: string[], right: string[]): boolean =>
  left.length === right.length && left.every((selection, index) => selection === right[index]);

export const buildSelectionTransitionPlan = (
  previousSelections: string[],
  previousActive: string,
  normalizedSelections: string[],
  activeSelection: string | undefined,
  configs: readonly KnownKubeconfig[]
): SelectionTransitionPlan => {
  const nextActive = resolveNextActiveSelection(
    previousSelections,
    previousActive,
    normalizedSelections,
    activeSelection
  );
  const wasEmpty = previousSelections.length === 0;
  const willBeEmpty = normalizedSelections.length === 0;
  const selectionChanged = !selectionsAreEqual(previousSelections, normalizedSelections);
  return {
    normalizedSelections,
    nextActive,
    nextClusterId: resolveClusterMeta(nextActive, configs).id,
    shouldEmitChanging: selectionChanged && willBeEmpty,
    shouldEmitChanged: !willBeEmpty && wasEmpty,
    shouldEmitSelectionChanged: selectionChanged && !willBeEmpty,
  };
};
