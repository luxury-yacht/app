import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { useNamespaceColumnLink } from '@modules/namespace/components/useNamespaceColumnLink';
import { useObjectPanel } from '@modules/object-panel/hooks/useObjectPanel';
import ResourceInventoryTable from '@modules/resource-grid/ResourceInventoryTable';
import { selectPayloadRows } from '@modules/resource-grid/typedResourceQueryScope';
import { useClearHiddenRowSelection } from '@modules/resource-grid/useClearHiddenRowSelection';
import { useOpenRowDetails } from '@modules/resource-grid/useOpenRowDetails';
import { useQueryBackedClusterResourceGridTable } from '@modules/resource-grid/useQueryBackedResourceGridTable';
import BestPracticeFindingCards from '@shared/bestPractices/BestPracticeFindingCards';
import type { ContextMenuItem } from '@shared/components/ContextMenu';
import type { IconBarItem } from '@shared/components/IconBar/IconBar';
import { SettingsIcon } from '@shared/components/icons/SharedIcons';
import * as cf from '@shared/components/tables/columnFactories';
import type { GridColumnDefinition, GridTableRowDetail } from '@shared/components/tables/GridTable';
import { withRowDetailToggle } from '@shared/components/tables/rowDetailToggle';
import { useNavigateToView } from '@shared/hooks/useNavigateToView';
import { kindDisplayName } from '@shared/kinds/kindDisplay';
import { getKindColorClass } from '@shared/utils/kindBadgeColors';
import {
  buildRequiredCanonicalObjectRowKey,
  buildRequiredObjectReference,
  type ClusterObjectReference,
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

const VIEW_ID = 'cluster-best-practices';

const getFindingNamespace = (row: BestPracticeFinding) => row.ref.namespace;

// Each failing check's label, in the worst-first order the backend sends.
const failingLabels = (row: BestPracticeFinding) =>
  (row.causes ?? []).map((cause) => cause.label).join(' · ') || '-';

const checkCount = (row: BestPracticeFinding) => String((row.causes ?? []).length);

// An open row shows the object's checks as the cards its Details section uses.
const renderFindingCards = (row: BestPracticeFinding) => (
  <BestPracticeFindingCards
    subject={{ kind: row.ref.kind, name: row.ref.name }}
    findings={row.causes ?? []}
  />
);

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
  const keyExtractor = useCallback(
    (row: BestPracticeFinding) =>
      buildRequiredCanonicalObjectRowKey(row.ref, { fallbackClusterId: selectedClusterId }),
    [selectedClusterId]
  );
  const rowKeyOf = useCallback(
    (ref: ClusterObjectReference) =>
      buildRequiredCanonicalObjectRowKey(ref, { fallbackClusterId: selectedClusterId }),
    [selectedClusterId]
  );
  // A row's checks open under it, and stay open per cluster until it closes.
  const {
    openKeys: openRowKeys,
    toggle: toggleOpenRow,
    closeKeys: closeOpenRows,
  } = useOpenRowDetails({
    clusterId: selectedClusterId ?? '',
    viewId: VIEW_ID,
    keyOf: rowKeyOf,
  });
  const toggleFindingCards = useCallback(
    (row: BestPracticeFinding) => toggleOpenRow(objectReference(row)),
    [objectReference, toggleOpenRow]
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
      withRowDetailToggle<BestPracticeFinding>(
        { key: 'checkCount', header: 'Checks', render: checkCount },
        {
          getRowKey: keyExtractor,
          isOpen: (row) => openRowKeys.includes(keyExtractor(row)),
          onToggle: toggleFindingCards,
          getLabel: (row, open) =>
            `${open ? 'Hide' : 'Show'} ${checkCount(row)} checks for ${row.ref.name}`,
          getText: checkCount,
        }
      ),
      cf.createTextColumn('check', 'Failing', failingLabels),
      cf.createAgeColumn<BestPracticeFinding>('age', 'Age', (row) => row.age),
    ];
    return cf.withColumnSizing(result, {
      kind: { autoWidth: true },
      name: { width: 220 },
      namespace: { width: 180 },
      checkCount: { autoWidth: true },
      check: { width: 420 },
      age: { autoWidth: true },
    });
  }, [
    keyExtractor,
    namespaceColumnLink,
    navigateObject,
    openObject,
    openRowKeys,
    toggleFindingCards,
    useShortResourceNames,
  ]);

  const rowDetail = useMemo<GridTableRowDetail<BestPracticeFinding>>(
    () => ({
      openRowKeys,
      render: renderFindingCards,
      getLabel: (row) => `Best practice checks for ${row.ref.name}`,
      getGroupClassName: (row) => getKindColorClass(row.ref.kind),
    }),
    [openRowKeys]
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
    viewId: VIEW_ID,
    columns,
    keyExtractor,
    showKindDropdown: true,
    showNamespaceFilters: true,
    defaultSortKey: 'check',
    defaultSortDirection: 'asc',
    diagnosticsLabel: 'Best Practices',
    viewActions,
  });

  // A fixed or ignored object's row leaves the table; its checks close with it.
  useClearHiddenRowSelection({
    selectedKeys: openRowKeys,
    source,
    keyExtractor,
    onClear: closeOpenRows,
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
        rowDetail={rowDetail}
        onRowExpandToggle={toggleFindingCards}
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
