import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { useNamespaceColumnLink } from '@modules/namespace/components/useNamespaceColumnLink';
import { useObjectPanel } from '@modules/object-panel/hooks/useObjectPanel';
import ResourceInventoryTable from '@modules/resource-grid/ResourceInventoryTable';
import { selectPayloadRows } from '@modules/resource-grid/typedResourceQueryScope';
import { useQueryBackedClusterResourceGridTable } from '@modules/resource-grid/useQueryBackedResourceGridTable';
import type { ContextMenuItem } from '@shared/components/ContextMenu';
import type { IconBarItem } from '@shared/components/IconBar/IconBar';
import { SettingsIcon } from '@shared/components/icons/SharedIcons';
import * as cf from '@shared/components/tables/columnFactories';
import type { GridColumnDefinition } from '@shared/components/tables/GridTable';
import { useNavigateToView } from '@shared/hooks/useNavigateToView';
import { kindDisplayName } from '@shared/kinds/kindDisplay';
import {
  buildRequiredCanonicalObjectRowKey,
  buildRequiredObjectReference,
} from '@shared/utils/objectIdentity';
import { useCallback, useMemo, useState } from 'react';
import type { BestPracticeFinding, ClusterBestPracticesSnapshot } from '@/core/refresh/types';
import {
  ignoreClusterAttentionFindingType,
  ignoreClusterAttentionObjectFinding,
  ignoreGlobalAttentionFindingType,
  restoreClusterAttentionFindingType,
  restoreClusterAttentionObjectFinding,
  restoreGlobalAttentionFindingType,
} from '@/core/settings/clusterAttentionIgnores';
import { usePreference } from '@/core/settings/usePreference';
import { errorHandler } from '@/utils/errorHandler';
import AttentionIgnoredModal from './AttentionIgnoredModal';
// The Checks cell uses Attention's finding cell styles.
import './ClusterViewAttention.css';

const getFindingNamespace = (row: BestPracticeFinding) => row.ref.namespace;

// Each failing check's label, and below it where the check fails, in the
// registry's worst-first order the backend sends.
const renderChecks = (row: BestPracticeFinding) => {
  const causes = row.causes ?? [];
  return (
    <div className="attention-finding-cell">
      <span className="attention-finding-labels">
        {causes.map((cause) => cause.label).join(' · ') || '-'}
      </span>
      {causes.length > 0 && (
        <span className="attention-finding-details">
          {causes.map((cause) => cause.message).join(' · ')}
        </span>
      )}
    </div>
  );
};

export default function ClusterViewBestPractices() {
  const { selectedClusterId } = useKubeconfig();
  const { openWithObject } = useObjectPanel();
  const { navigateToView } = useNavigateToView();
  const useShortResourceNames = usePreference('useShortResourceNames');
  const [ignoredModalOpen, setIgnoredModalOpen] = useState(false);
  const namespaceColumnLink = useNamespaceColumnLink<BestPracticeFinding>(
    'workloads',
    getFindingNamespace
  );

  const reportIgnoreError = useCallback((error: unknown, action: string) => {
    errorHandler.handle(error instanceof Error ? error : new Error(String(error)), { action });
  }, []);

  const objectReference = useCallback(
    (row: BestPracticeFinding) =>
      buildRequiredObjectReference(row.ref, { fallbackClusterId: selectedClusterId }),
    [selectedClusterId]
  );
  const openObject = useCallback(
    (row: BestPracticeFinding) => openWithObject(objectReference(row)),
    [objectReference, openWithObject]
  );
  const navigateObject = useCallback(
    (row: BestPracticeFinding) => navigateToView(objectReference(row)),
    [navigateToView, objectReference]
  );

  const columns = useMemo<GridColumnDefinition<BestPracticeFinding>[]>(() => {
    const result: GridColumnDefinition<BestPracticeFinding>[] = [
      cf.createKindColumn<BestPracticeFinding>({
        getKind: (row) => row.ref.kind,
        getDisplayText: (row) => kindDisplayName(row.ref, useShortResourceNames),
        onClick: openObject,
        onAltClick: navigateObject,
      }),
      cf.createResourceNameColumn((row) => row.ref.name, {
        onClick: openObject,
        onAltClick: navigateObject,
        getClassName: () => 'object-panel-link',
      }),
      cf.createTextColumn(
        'namespace',
        'Namespace',
        (row) => row.ref.namespace || '-',
        namespaceColumnLink
      ),
      {
        key: 'check',
        header: 'Checks',
        sortable: true,
        render: renderChecks,
      },
      cf.createAgeColumn<BestPracticeFinding>('age', 'Age', (row) => row.age),
    ];
    return cf.withColumnSizing(result, {
      kind: { autoWidth: true },
      name: { width: 220 },
      namespace: { width: 180 },
      check: { width: 420 },
      age: { autoWidth: true },
    });
  }, [namespaceColumnLink, navigateObject, openObject, useShortResourceNames]);

  const keyExtractor = useCallback(
    (row: BestPracticeFinding) =>
      buildRequiredCanonicalObjectRowKey(row.ref, { fallbackClusterId: selectedClusterId }),
    [selectedClusterId]
  );

  const getCustomContextMenuItems = useCallback(
    (row: BestPracticeFinding): ContextMenuItem[] =>
      (row.causes ?? []).flatMap((cause) => [
        {
          actionId: `best-practices-ignore-object-finding:${cause.type}`,
          label: `Ignore "${cause.label}" for this object only`,
          disabled: !row.ref.uid,
          disabledReason: !row.ref.uid ? 'The object has no UID' : undefined,
          onClick: () => {
            void ignoreClusterAttentionObjectFinding(selectedClusterId, row.ref, cause.type).catch(
              (error) => reportIgnoreError(error, 'ignoreBestPracticeObjectFinding')
            );
          },
        },
        {
          actionId: `best-practices-ignore-cluster-type:${cause.type}`,
          label: `Ignore "${cause.label}" in this cluster`,
          onClick: () => {
            void ignoreClusterAttentionFindingType(selectedClusterId, cause.type).catch((error) =>
              reportIgnoreError(error, 'ignoreBestPracticeFindingType')
            );
          },
        },
        {
          actionId: `best-practices-ignore-global-type:${cause.type}`,
          label: `Ignore "${cause.label}" in all clusters`,
          onClick: () => {
            void ignoreGlobalAttentionFindingType(selectedClusterId, cause.type).catch((error) =>
              reportIgnoreError(error, 'ignoreGlobalBestPracticeFindingType')
            );
          },
        },
      ]),
    [reportIgnoreError, selectedClusterId]
  );

  const viewActions = useMemo<IconBarItem[]>(
    () => [
      {
        type: 'action',
        id: 'best-practices-ignored-findings',
        icon: <SettingsIcon width={18} height={18} />,
        title: 'Manage ignored findings',
        onClick: () => setIgnoredModalOpen(true),
      },
    ],
    []
  );

  const filteredEmptyState = useMemo(
    () => ({
      description: 'Items could be hidden due to filters or ignored findings',
      clearFiltersLabel: 'Clear filters',
      secondaryAction: {
        label: 'Manage ignored findings',
        onClick: () => setIgnoredModalOpen(true),
      },
    }),
    []
  );

  const { gridTableProps, favModal, source, queryPayload } = useQueryBackedClusterResourceGridTable<
    ClusterBestPracticesSnapshot,
    BestPracticeFinding
  >({
    queryTableMode: 'Query Backed Static',
    supportsCustomMetadataColumns: true,
    clusterId: selectedClusterId,
    domain: 'cluster-best-practices',
    label: 'Best Practices',
    selectRows: selectPayloadRows,
    viewId: 'cluster-best-practices',
    columns,
    keyExtractor,
    showKindDropdown: true,
    showNamespaceFilters: true,
    defaultSortKey: 'check',
    defaultSortDirection: 'asc',
    diagnosticsLabel: 'Best Practices',
    viewActions,
  });

  const ignoreRules = queryPayload?.ignoreRules ?? {
    objectFindings: [],
    clusterFindingTypes: [],
    globalFindingTypes: [],
  };
  const findingTypes = queryPayload?.findingTypes ?? [];

  return (
    <>
      <ResourceInventoryTable
        source={source}
        gridTableProps={gridTableProps}
        spinnerMessage="Loading best practices..."
        favModal={favModal}
        columns={columns}
        diagnosticsLabel="Best Practices"
        emptyMessage="No objects fail a best-practice check"
        filteredEmptyState={filteredEmptyState}
        enableContextMenu
        getCustomContextMenuItems={getCustomContextMenuItems}
      />
      <AttentionIgnoredModal
        isOpen={ignoredModalOpen}
        rules={ignoreRules}
        findingTypes={findingTypes}
        onRestoreObjectFinding={async (ignore) => {
          try {
            return await restoreClusterAttentionObjectFinding(
              selectedClusterId,
              ignore.ref,
              ignore.findingType
            );
          } catch (error) {
            reportIgnoreError(error, 'restoreBestPracticeObjectFinding');
            return ignoreRules;
          }
        }}
        onRestoreClusterType={async (findingType) => {
          try {
            return await restoreClusterAttentionFindingType(selectedClusterId, findingType);
          } catch (error) {
            reportIgnoreError(error, 'restoreBestPracticeFindingType');
            return ignoreRules;
          }
        }}
        onRestoreGlobalType={async (findingType) => {
          try {
            return await restoreGlobalAttentionFindingType(selectedClusterId, findingType);
          } catch (error) {
            reportIgnoreError(error, 'restoreGlobalBestPracticeFindingType');
            return ignoreRules;
          }
        }}
        onClose={() => setIgnoredModalOpen(false)}
      />
    </>
  );
}
