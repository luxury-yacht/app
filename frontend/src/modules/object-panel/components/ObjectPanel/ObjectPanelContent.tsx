/**
 * frontend/src/modules/object-panel/components/ObjectPanel/ObjectPanelContent.tsx
 *
 * Routes the active object-panel tab to its concrete tab component. Each tab
 * leases its own refresh scopes while the panel is the active dock tab; panel
 * removal evicts their retained state (ObjectPanelStateContext).
 */

import type { types } from '@core/backend-api/models';
import type { DetailsTabProps } from '@modules/object-panel/components/ObjectPanel/Details/DetailsTab';
import { definedKindOf } from '@modules/object-panel/components/ObjectPanel/Explain/definedKind';
import {
  familyTabLabel,
  panelFamilyTab,
} from '@modules/object-panel/components/ObjectPanel/familyTab';
import type { NodeLogSource } from '@modules/object-panel/components/ObjectPanel/NodeLogs/nodeLogsApi';
import { PanelTabBoundary } from '@modules/object-panel/components/ObjectPanel/PanelTabBoundary';
import type {
  CapabilityReasons,
  CapabilityState,
  ComputedCapabilities,
  PanelObjectData,
  ViewType,
} from '@modules/object-panel/components/ObjectPanel/types';
import { loadObjectPanelDetails } from '@modules/object-panel/objectPanelDetailsLazyModule';
import { ErrorSurface } from '@shared/components/errors/ErrorSurface';
import LoadingSpinner from '@shared/components/LoadingSpinner';
import { lookupKindFacets } from '@shared/kinds/kindFacets';
import React, { lazy, type ReactNode } from 'react';

const DetailsTab = lazy(loadObjectPanelDetails);
const EventsTab = lazy(
  () => import('@modules/object-panel/components/ObjectPanel/Events/EventsTab')
);
const FamilyTab = lazy(
  () => import('@modules/object-panel/components/ObjectPanel/Details/FamilyTab')
);
const ExplainTab = lazy(
  () => import('@modules/object-panel/components/ObjectPanel/Explain/ExplainTab')
);
const ManifestTab = lazy(
  () => import('@modules/object-panel/components/ObjectPanel/Helm/ManifestTab')
);
const ValuesTab = lazy(() => import('@modules/object-panel/components/ObjectPanel/Helm/ValuesTab'));
const JobsTab = lazy(() =>
  import('@modules/object-panel/components/ObjectPanel/Jobs/JobsTab').then((module) => ({
    default: module.JobsTab,
  }))
);
const LogViewer = lazy(() => import('@modules/object-panel/components/ObjectPanel/Logs/LogViewer'));
const MapTab = lazy(() => import('@modules/object-panel/components/ObjectPanel/Map/MapTab'));
const MetricsTab = lazy(
  () => import('@modules/object-panel/components/ObjectPanel/Metrics/MetricsTab')
);
const NodeLogsTab = lazy(
  () => import('@modules/object-panel/components/ObjectPanel/NodeLogs/NodeLogsTab')
);
const PodsTab = lazy(() =>
  import('@modules/object-panel/components/ObjectPanel/Pods/PodsTab').then((module) => ({
    default: module.PodsTab,
  }))
);
const ShellTab = lazy(() => import('@modules/object-panel/components/ObjectPanel/Shell/ShellTab'));
const YamlTab = lazy(() => import('@modules/object-panel/components/ObjectPanel/Yaml/YamlTab'));

// Retained tabs mount on first view and then stay mounted, hidden from input and assistive tech
// while another tab is shown, so their state survives tab switches.
const useShownOnce = (isVisible: boolean): boolean => {
  const shownRef = React.useRef(false);
  if (isVisible) {
    shownRef.current = true;
  }
  return shownRef.current;
};

const RetainedTabFrame = ({ isVisible, children }: { isVisible: boolean; children: ReactNode }) => (
  <div
    className={`object-panel-retained-tab${isVisible ? '' : ' object-panel-retained-tab--inactive'}`}
    aria-hidden={!isVisible}
    inert={!isVisible}
  >
    {children}
  </div>
);

const EMPTY_CONTAINERS: string[] = [];
const EMPTY_JOBS: types.JobSimpleInfo[] = [];

interface ObjectPanelContentProps {
  activeTab: ViewType;
  detailTabProps: DetailsTabProps | null;
  isPanelOpen: boolean;
  capabilities: ComputedCapabilities;
  capabilityReasons: CapabilityReasons;
  nodeLogsState: CapabilityState;
  nodeLogSources: NodeLogSource[];
  detailScope: string | null;
  // eventsScope is computed once in getObjectPanelScopes and threaded
  // here so this component (full-cleanup lifecycle) and EventsTab
  // (fetch + per-tab enable/disable) consume the same string. Used to
  // be computed independently in two places, which created a drift bug.
  eventsScope: string | null;
  // containerLogsScope follows the same pattern as eventsScope: one source of
  // truth in getObjectPanelScopes, consumed by this component (cleanup)
  // and LogViewer (actual streaming). They used to duplicate the
  // string builder and could drift apart on kind casing.
  containerLogsScope: string | null;
  // mapScope mirrors eventsScope/containerLogsScope: computed once in
  // getObjectPanelScopes and threaded into both this component (cleanup)
  // and MapTab (fetch + per-tab enable/disable) so they cannot drift.
  mapScope: string | null;
  helmScope: string | null;
  objectData: PanelObjectData | null;
  resourceDeleted: boolean;
  deletedResourceName: string;
  onClosePanel?: () => void;
  /**
   * Stable identifier for the owning ObjectPanel. Threaded down to
   * LogViewer so it can key its prefs cache by panel — see
   * logViewerPrefsCache.ts. Required for cluster-switch round-trips
   * to restore autoScroll/textFilter/parsed view/etc.
   */
  panelId: string;
}

interface RetainedLogsTabProps {
  isVisible: boolean;
  isAvailable: boolean;
  isPanelOpen: boolean;
  objectData: PanelObjectData | null;
  containerLogsScope: string | null;
  activePodNames: string[] | null;
  panelId: string;
  nodeLogsState: CapabilityState;
  nodeLogSources: NodeLogSource[];
}

const RetainedLogsTab = ({
  isVisible,
  isAvailable,
  isPanelOpen,
  objectData,
  containerLogsScope,
  activePodNames,
  panelId,
  nodeLogsState,
  nodeLogSources,
}: Readonly<RetainedLogsTabProps>) => {
  const shown = useShownOnce(isVisible);
  if (!shown || !isAvailable) {
    return null;
  }

  const isActive = isPanelOpen && isVisible;
  const name = objectData?.name ?? '';
  const namespace = objectData?.namespace ?? '';
  const clusterId = objectData?.clusterId ?? null;
  // The Logs tab exists only for a logs source (useObjectPanelTabs), so a kind
  // that does not read node logs reads its containers.
  const logsSource = lookupKindFacets(objectData)?.panel.logs;
  return (
    <RetainedTabFrame isVisible={isVisible}>
      {logsSource !== 'node' ? (
        <PanelTabBoundary
          scope="panel-logs"
          resetKeys={[name, namespace].filter(Boolean)}
          tabName="Logs"
          loadingName="logs"
        >
          <LogViewer
            isActive={isActive}
            target={logsSource === 'pod' ? 'pod' : 'owned-pods'}
            resourceKind={objectData?.kind ?? ''}
            containerLogsScope={containerLogsScope}
            activePodNames={activePodNames}
            clusterId={clusterId}
            panelId={panelId}
            objectName={name}
          />
        </PanelTabBoundary>
      ) : (
        <PanelTabBoundary
          scope="panel-node-logs"
          resetKeys={[name, clusterId ?? ''].filter(Boolean)}
          tabName="Logs"
          loadingName="logs"
        >
          <NodeLogsTab
            panelId={panelId}
            nodeName={name}
            clusterId={clusterId}
            isActive={isActive}
            availability={nodeLogsState}
            sources={nodeLogSources}
          />
        </PanelTabBoundary>
      )}
    </RetainedTabFrame>
  );
};

// Transient tabs unmount when their selection changes. Logs, Metrics, and YAML have separate
// retention owners below; they must never be routed through this table.
const transientTabs = new Map<ViewType, React.ComponentType<ObjectPanelContentProps>>([
  [
    'details',
    ({ detailTabProps, detailScope }) => {
      if (!detailTabProps) {
        return null;
      }
      return (
        <PanelTabBoundary
          scope="panel-details"
          resetKeys={detailScope ? [detailScope] : undefined}
          tabName="Details"
          loadingName="details"
        >
          <DetailsTab {...detailTabProps} />
        </PanelTabBoundary>
      );
    },
  ],
  [
    'family',
    ({ objectData, detailTabProps, detailScope }) => {
      const family = panelFamilyTab(objectData);
      if (!family) {
        return null;
      }
      const detail = detailTabProps?.detailModel.activeDetail;
      const pending = detail ? null : detailsPending(detailTabProps, 'Loading details...');
      if (pending) {
        return pending;
      }
      return (
        <PanelTabBoundary
          scope="panel-family"
          resetKeys={detailScope ? [detailScope] : undefined}
          tabName={familyTabLabel(family)}
          loadingName="details"
        >
          <FamilyTab
            family={family}
            details={detail?.detailType === 'customresource' ? detail.details : undefined}
          />
        </PanelTabBoundary>
      );
    },
  ],
  [
    'explain',
    ({ objectData, detailTabProps, isPanelOpen }) => {
      // The kind this object defines comes from its details; until they load
      // there is nothing to explain yet.
      const definedKind = definedKindOf(
        objectData?.clusterId ?? '',
        detailTabProps?.detailModel.activeDetail
      );
      if (!definedKind) {
        return <ExplainPrerequisite details={detailTabProps} />;
      }
      return (
        <PanelTabBoundary
          scope="panel-explain"
          resetKeys={[definedKind.group, definedKind.version, definedKind.resource]}
          tabName="Explain"
          loadingName="schema"
        >
          <ExplainTab kind={definedKind} isActive={isPanelOpen} />
        </PanelTabBoundary>
      );
    },
  ],
  [
    'shell',
    ({ capabilities, objectData, detailTabProps, isPanelOpen, capabilityReasons }) => {
      if (!capabilities.hasShell || !objectData) {
        return null;
      }
      const availableContainers =
        detailTabProps?.detailModel.availableContainers ?? EMPTY_CONTAINERS;
      return (
        <PanelTabBoundary
          scope="panel-shell"
          resetKeys={[objectData?.name ?? '', objectData?.namespace ?? ''].filter(Boolean)}
          tabName="Shell"
          loadingName="shell"
        >
          <ShellTab
            target={{
              clusterId: objectData.clusterId ?? '',
              group: objectData.group ?? '',
              version: objectData.version ?? '',
              kind: objectData.kind ?? '',
              namespace: objectData.namespace ?? undefined,
              name: objectData.name ?? '',
            }}
            clusterName={objectData.clusterName}
            isActive={isPanelOpen}
            disabledReason={capabilityReasons.shell}
            debugDisabledReason={capabilityReasons.debug}
            availableContainers={availableContainers}
          />
        </PanelTabBoundary>
      );
    },
  ],
  [
    'events',
    ({ objectData, isPanelOpen, eventsScope }) => {
      return (
        <PanelTabBoundary
          scope="panel-events"
          resetKeys={[objectData?.name ?? '', objectData?.namespace ?? ''].filter(Boolean)}
          tabName="Events"
          loadingName="events"
        >
          <EventsTab objectData={objectData} isActive={isPanelOpen} eventsScope={eventsScope} />
        </PanelTabBoundary>
      );
    },
  ],
  [
    'pods',
    ({ objectData, isPanelOpen }) => {
      return (
        <PanelTabBoundary
          scope="panel-pods"
          resetKeys={[objectData?.name ?? '', objectData?.namespace ?? ''].filter(Boolean)}
          tabName="Pods"
          loadingName="pods"
        >
          <PodsTab isActive={isPanelOpen} />
        </PanelTabBoundary>
      );
    },
  ],
  [
    'jobs',
    ({ objectData, isPanelOpen, detailTabProps }) => {
      const ownedJobs = detailTabProps?.detailModel.ownedJobs ?? null;
      return (
        <PanelTabBoundary
          scope="panel-jobs"
          resetKeys={[objectData?.name ?? '', objectData?.namespace ?? ''].filter(Boolean)}
          tabName="Jobs"
          loadingName="jobs"
        >
          <JobsTab
            jobs={ownedJobs ?? EMPTY_JOBS}
            loading={!ownedJobs && !!detailTabProps?.detailsLoading}
            isActive={isPanelOpen}
            clusterId={objectData?.clusterId}
            clusterName={objectData?.clusterName}
          />
        </PanelTabBoundary>
      );
    },
  ],
  [
    'map',
    ({ mapScope, objectData, isPanelOpen }) => {
      return (
        <PanelTabBoundary
          scope="panel-map"
          resetKeys={mapScope ? [mapScope] : undefined}
          tabName="Map"
          loadingName="map"
        >
          <MapTab objectData={objectData} isActive={isPanelOpen} mapScope={mapScope} />
        </PanelTabBoundary>
      );
    },
  ],
  [
    'manifest',
    ({ helmScope, isPanelOpen }) => {
      return (
        <PanelTabBoundary
          scope="panel-manifest"
          resetKeys={helmScope ? [helmScope] : undefined}
          tabName="Manifest"
          loadingName="manifest"
        >
          <ManifestTab scope={helmScope} isActive={isPanelOpen} />
        </PanelTabBoundary>
      );
    },
  ],
  [
    'values',
    ({ helmScope, isPanelOpen, panelId }) => {
      return (
        <PanelTabBoundary
          scope="panel-values"
          resetKeys={helmScope ? [helmScope] : undefined}
          tabName="Values"
          loadingName="values"
        >
          <ValuesTab scope={helmScope} isActive={isPanelOpen} panelId={panelId} />
        </PanelTabBoundary>
      );
    },
  ],
]);

// What a tab built from the object's details shows while they load or after they fail.
function detailsPending(
  details: ObjectPanelContentProps['detailTabProps'],
  loadingMessage: string
): ReactNode {
  if (details?.detailsLoading) {
    return <LoadingSpinner message={loadingMessage} />;
  }
  if (details?.detailsError) {
    return (
      <div className="object-panel-tab-content">
        <div className="error-message" role="alert">
          <ErrorSurface kind="reported" message={details.detailsError} />
        </div>
      </div>
    );
  }
  return null;
}

function ExplainPrerequisite({
  details,
}: Readonly<{ details: ObjectPanelContentProps['detailTabProps'] }>) {
  const pending = detailsPending(details, 'Loading schema...');
  if (pending) {
    return pending;
  }
  const message = details?.detailModel.activeDetail
    ? 'This definition has no served API version to explain.'
    : 'Custom resource definition details are unavailable.';
  return (
    <div className="object-panel-tab-content explain-notice">
      <p>{message}</p>
    </div>
  );
}

export function ObjectPanelContent(props: Readonly<ObjectPanelContentProps>) {
  const {
    activeTab,
    detailTabProps,
    isPanelOpen,
    capabilities,
    capabilityReasons,
    nodeLogsState,
    nodeLogSources,
    detailScope,
    containerLogsScope,
    objectData,
    resourceDeleted,
    deletedResourceName,
    onClosePanel,
    panelId,
  } = props;
  const logsAvailable = capabilities.hasObjPanelLogs && objectData !== null;
  const showYaml = activeTab === 'yaml';
  const yamlShown = useShownOnce(showYaml);
  const showMetrics = activeTab === 'metrics';
  const metricsShown = useShownOnce(showMetrics);
  if (resourceDeleted) {
    return <DeletedObjectContent name={deletedResourceName} onClose={onClosePanel} />;
  }
  const ActiveTab = transientTabs.get(activeTab);
  return (
    <div className="object-panel-content">
      {!!ActiveTab && <ActiveTab key={activeTab} {...props} />}
      <RetainedLogsTab
        isVisible={activeTab === 'logs' && logsAvailable}
        isAvailable={logsAvailable}
        isPanelOpen={isPanelOpen}
        objectData={objectData}
        containerLogsScope={containerLogsScope}
        activePodNames={detailTabProps?.detailModel.activePodNames ?? null}
        panelId={panelId}
        nodeLogsState={nodeLogsState}
        nodeLogSources={nodeLogSources}
      />
      {metricsShown && (
        <RetainedTabFrame isVisible={showMetrics}>
          <PanelTabBoundary
            scope="panel-metrics"
            resetKeys={[panelId]}
            tabName="Metrics"
            loadingName="metrics"
          >
            <MetricsTab
              objectData={detailTabProps?.objectData ?? null}
              detail={detailTabProps?.detailModel.activeDetail}
              isPanelOpen={isPanelOpen}
              panelId={panelId}
            />
          </PanelTabBoundary>
        </RetainedTabFrame>
      )}
      {yamlShown && (
        <RetainedTabFrame isVisible={showYaml}>
          <PanelTabBoundary
            scope="panel-yaml"
            resetKeys={detailScope ? [detailScope] : undefined}
            tabName="YAML"
            loadingName="YAML"
          >
            <YamlTab
              scope={detailScope}
              isActive={isPanelOpen && showYaml}
              canEdit={capabilities.canEditYaml}
              editDisabledReason={capabilityReasons.editYaml}
              clusterId={objectData?.clusterId ?? null}
            />
          </PanelTabBoundary>
        </RetainedTabFrame>
      )}
    </div>
  );
}

const DeletedObjectContent = ({ name, onClose }: { name: string; onClose?: () => void }) => (
  <div className="object-panel-content">
    <div className="object-panel-empty-state">
      <h3>Object not found</h3>
      <p>{name || 'Resource'} is no longer available.</p>
      {!!onClose && (
        <div>
          <button type="button" className="button generic" onClick={onClose}>
            Close
          </button>
        </div>
      )}
    </div>
  </div>
);
