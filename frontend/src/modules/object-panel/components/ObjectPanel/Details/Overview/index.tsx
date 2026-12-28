/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/Overview/index.tsx
 *
 * Chooses and renders the correct object overview component for the active
 * Kubernetes resource, including workload-specific HPA management detection.
 */

import { useObjectPanel } from '@modules/object-panel/hooks/useObjectPanel';
import { type ObjectFamilyActions, objectFamilyActions } from '@shared/actions/objectActionPolicy';
import { ActionsMenu } from '@shared/components/kubernetes/ActionsMenu';
import { clampReplicas } from '@shared/components/modals/scaleModalModel';
import { useNodeMaintenanceActions } from '@shared/hooks/useNodeMaintenanceActions';
import type { ObjectActionData } from '@shared/hooks/useObjectActions';
import { lookupKindFacets } from '@shared/kinds/kindFacets';
import type React from 'react';
import { useEffect, useMemo, useState } from 'react';
import { readWorkloadHPAManagedForRef, requestData } from '@/core/data-access';
import type { ObjectDetail, ObjectDetailType, ObjectPermissions } from '@/core/refresh/types';
import { resolveOverviewDescriptor } from './descriptorRegistry';
import {
  type GenericOverviewProps as FallbackOverviewProps,
  GenericOverview,
} from './GenericOverview';
import { OverviewRenderer } from './OverviewRenderer';
import type { OverviewContext } from './schema';
import '../../shared.css';

// Generic props for resources - simplified without external type dependencies
interface GenericOverviewProps {
  kind: string;
  name: string;
  namespace?: string;
  /** The object the actions are held to. */
  uid?: string;
  labels?: Record<string, string>;
  annotations?: Record<string, string>;
  /** Called after a successful delete so the panel can close. */
  onAfterDelete?: () => void;
  /** Called after a successful restart/scale/trigger/suspend so the panel can refetch. */
  onAfterAction?: () => void;
  portForwardAvailable?: boolean;
  /** Replicas the scale action starts from: the detail's desired count, 0 for unscalable kinds. */
  desiredReplicas: number;
  /** The active detail tagged with its type; a registered type renders through its descriptor. */
  activeDetail?: ObjectDetail | null;
  /** A service account's resolved permissions; its Overview binding rows read them. */
  permissions?: ObjectPermissions | null;
  [key: string]: unknown; // Allow any additional fields for generic resources
}

// Renders a detail through its descriptor, typed against that detail's DTO; null → generic overview.
function renderDescriptorOverview<K extends ObjectDetailType>(
  detail: ObjectDetail<K>,
  context: OverviewContext
): React.ReactElement | null {
  const descriptor = resolveOverviewDescriptor(detail);
  return descriptor ? (
    <OverviewRenderer descriptor={descriptor} data={detail.details} context={context} />
  ) : null;
}

// The add-on (family) actions a custom resource's details offer, held to the
// UID those details describe.
const familyActionsOf = (
  detail: ObjectDetail | null | undefined
): ObjectFamilyActions | undefined => {
  if (detail?.detailType !== 'customresource') {
    return undefined;
  }
  const { familyActions, ref } = (detail as ObjectDetail<'customresource'>).details;
  return objectFamilyActions(ref?.uid, familyActions);
};

// The pages of the add-on's own web UI a custom resource's details offer.
const familyWebLinksOf = (detail: ObjectDetail | null | undefined) =>
  detail?.detailType === 'customresource'
    ? (detail as ObjectDetail<'customresource'>).details.familyWebLinks
    : undefined;

// Union type using generic props for all resources
type OverviewProps = GenericOverviewProps;

const Overview: React.FC<OverviewProps> = (props) => {
  const { objectData, panelId } = useObjectPanel();

  // Get cluster info from objectData (the source of truth for the current object)
  const clusterId = objectData?.clusterId || '';
  const clusterName = objectData?.clusterName || '';
  const objectGroup = objectData?.group ?? '';
  const objectVersion = objectData?.version ?? '';

  // The kind's facets, by the panel object's complete identity.
  const facets = lookupKindFacets({ group: objectGroup, version: objectVersion, kind: props.kind });

  // Check whether a HPA manages this workload (only for scalable kinds).
  const [hpaManaged, setHpaManaged] = useState<boolean | null>(null);
  const isScalable = facets?.actions.scale ?? false;
  useEffect(() => {
    const namespace = props.namespace;
    if (!isScalable) {
      setHpaManaged(false);
      return;
    }
    if (!clusterId || !namespace || !props.name || !objectVersion) {
      setHpaManaged(null);
      return;
    }
    let cancelled = false;
    requestData({
      resource: 'workload-hpa-managed',
      reason: 'startup',
      read: () =>
        readWorkloadHPAManagedForRef({
          clusterId,
          namespace,
          group: objectGroup,
          version: objectVersion,
          kind: props.kind,
          name: props.name,
        }),
    })
      .then((result) => {
        if (!cancelled) {
          setHpaManaged(result.status === 'executed' ? Boolean(result.data) : null);
        }
      })
      .catch(() => {
        if (!cancelled) {
          setHpaManaged(null);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [clusterId, props.namespace, props.kind, props.name, objectGroup, objectVersion, isScalable]);

  // Kinds with node maintenance actions get the drain status and openers.
  const isNode = Boolean(facets?.actions.cordon || facets?.actions.drain);
  const watchClusterIds = useMemo(
    () => (isNode && clusterId ? [clusterId] : undefined),
    [isNode, clusterId]
  );
  const nodeMaintenance = useNodeMaintenanceActions({ watchClusterIds, panelId });
  const activeDrainJob = isNode ? nodeMaintenance.activeDrainFor(clusterId, props.name) : null;
  const onOpenDrain =
    isNode && clusterId && props.name
      ? () =>
          nodeMaintenance.openDrainFor({
            clusterId,
            clusterName,
            name: props.name,
            uid: props.uid,
            unschedulable: Boolean(props.unschedulable),
          })
      : undefined;

  // Render the descriptor or generic fallback for this object.
  // Thread `hpaManaged` through so workload overviews can surface that
  // scaling is autonomous (e.g. in the Pods caption). Node overviews also
  // get the drain-in-progress signal so they can render the inline icon.
  const renderOverviewContent = () => {
    // Registered detail types render from their typed DTO; other kinds use generic metadata.
    const descriptorOverview = props.activeDetail
      ? renderDescriptorOverview(props.activeDetail, {
          hpaManaged: hpaManaged === true,
          drainInProgress: Boolean(activeDrainJob),
          onOpenDrain,
          clusterId,
          clusterName,
          objectRef: objectData ?? undefined,
          permissions: props.permissions,
        })
      : null;
    if (descriptorOverview) {
      return descriptorOverview;
    }
    // Custom/unregistered kinds use the generic overview, fed the object's generic metadata from
    // the panel's objectData (the source of truth) since there is no per-kind detail to read.
    const od = objectData as Record<string, unknown> | null;
    const meta = (od?.metadata as Record<string, unknown> | undefined) ?? undefined;
    const genericProps = {
      ...props,
      group: od?.group,
      status: props.status ?? od?.status,
      labels: props.labels ?? od?.labels ?? meta?.labels,
      annotations: props.annotations ?? od?.annotations ?? meta?.annotations,
      hpaManaged: hpaManaged === true,
      drainInProgress: Boolean(activeDrainJob),
      onOpenDrain,
    } as FallbackOverviewProps;
    return <GenericOverview {...genericProps} />;
  };

  const handleCordon = isNode
    ? () =>
        nodeMaintenance.openCordonFor({
          clusterId,
          clusterName,
          name: props.name,
          uid: props.uid,
          unschedulable: Boolean(props.unschedulable),
        })
    : undefined;

  const currentScaleReplicas = clampReplicas(props.desiredReplicas);

  // Build object data for ActionsMenu. Group/version come from the panel's
  // objectData (the source of truth) so CRD permission lookups in
  // the shared action controller key off the same GVK as the spec-emit side;
  // without them the Delete action silently disappears for CRDs.
  const actionObject: ObjectActionData | null = useMemo(() => {
    if (!objectData) {
      return null;
    }
    let status: string | undefined;
    if (props.suspend === true) {
      status = 'Suspended';
    } else if (typeof props.status === 'string') {
      status = props.status;
    }
    return {
      kind: objectData.kind,
      name: objectData.name,
      namespace: objectData.namespace,
      clusterId: objectData.clusterId,
      clusterName: objectData.clusterName,
      group: objectData.group,
      version: objectData.version,
      uid: props.uid,
      status,
      ready: props.ready !== undefined && props.ready !== null ? String(props.ready) : undefined,
      desiredReplicas: currentScaleReplicas,
      hpaManaged,
      unschedulable: typeof props.unschedulable === 'boolean' ? props.unschedulable : undefined,
      portForwardAvailable: props.portForwardAvailable,
      familyActions: familyActionsOf(props.activeDetail),
      familyWebLinks: familyWebLinksOf(props.activeDetail),
    };
  }, [
    props.activeDetail,
    props.portForwardAvailable,
    props.ready,
    props.suspend,
    props.status,
    props.uid,
    props.unschedulable,
    objectData,
    currentScaleReplicas,
    hpaManaged,
  ]);

  return (
    <div className="object-panel-section">
      <div className="object-panel-section-header">
        <div className="object-panel-section-title">Overview</div>
        <div className="object-panel-section-actions">
          <ActionsMenu
            object={actionObject}
            currentReplicas={currentScaleReplicas}
            hpaManaged={hpaManaged}
            onAfterDelete={props.onAfterDelete}
            onAfterAction={props.onAfterAction}
            onCordon={handleCordon}
            onDrain={onOpenDrain}
          />
        </div>
      </div>

      <div className="object-panel-section-grid">{renderOverviewContent()}</div>
      {isNode && nodeMaintenance.modals}
    </div>
  );
};

export default Overview;
