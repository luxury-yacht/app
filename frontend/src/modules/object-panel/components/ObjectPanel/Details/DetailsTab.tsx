/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/DetailsTab.tsx
 */

import Containers from '@modules/object-panel/components/ObjectPanel/Details/DetailsTabContainers';
import DataSection from '@modules/object-panel/components/ObjectPanel/Details/DetailsTabData';
import RBACRules from '@modules/object-panel/components/ObjectPanel/Details/DetailsTabRBACRules';
import Overview from '@modules/object-panel/components/ObjectPanel/Details/Overview';
import { ErrorSurface } from '@shared/components/errors/ErrorSurface';
import { WarningIcon } from '@shared/components/icons/SharedIcons';
import type React from 'react';
import BestPracticesSection from './BestPracticesSection';
import FamilySections from './FamilySections';
import FinalizersSection from './FinalizersSection';
import ManagedBySection from './ManagedBySection';
import ServiceAccountPermissionsSection from './ServiceAccountPermissionsSection';
import './DetailsTab.css';
import './DetailsTabData.css';

// Import from extracted modules
import type { DetailsTabProps } from './detailsTabTypes';

export type { DetailsTabProps } from './detailsTabTypes';

const DetailOverview = ({
  objectData,
  detailModel: model,
  permissions,
  onAfterDelete,
  onAfterAction,
}: Pick<
  DetailsTabProps,
  'objectData' | 'detailModel' | 'permissions' | 'onAfterDelete' | 'onAfterAction'
>) => {
  if (!objectData) {
    return null;
  }
  const { actionState } = model;
  return (
    <Overview
      kind={objectData.kind ?? ''}
      name={objectData.name ?? ''}
      namespace={objectData.namespace ?? undefined}
      activeDetail={model.activeDetail}
      uid={actionState.uid}
      status={actionState.status}
      ready={actionState.ready}
      unschedulable={actionState.unschedulable}
      suspend={model.cronJobSuspended}
      desiredReplicas={model.desiredScaleReplicas}
      objectKind={objectData.kind}
      portForwardAvailable={model.portForwardAvailable}
      permissions={permissions}
      onAfterDelete={onAfterDelete}
      onAfterAction={onAfterAction}
    />
  );
};

const DetailsTab: React.FC<DetailsTabProps> = ({
  objectData,
  detailModel,
  detailsLoading,
  detailsError,
  deletion = null,
  managedBy = [],
  bestPractices = null,
  permissions = null,
  finalizerRemovalCapabilities,
  resourceDeleted = false,
  deletedResourceName = '',
  onAfterDelete,
  onAfterAction,
}) => {
  const model = detailModel;
  const dataInfo = model.dataSection;

  return (
    <div className="object-panel-tab-content">
      {/* Deleted Resource Warning */}
      {!!resourceDeleted && (
        <div className="resource-deleted-warning">
          <WarningIcon />
          <span>
            {deletedResourceName || 'Resource'} no longer exists. Please select another resource.
          </span>
        </div>
      )}

      {/* Details Content */}
      <div className="details-content">
        {/* Loading Overlay - only show on initial load */}
        {!!detailsLoading && (
          <div className="loading-overlay">
            <div className="loading-spinner-wrapper">
              <div className="spinner"></div>
              <div className="loading-message">
                Loading {objectData?.kind?.toLowerCase()} details...
              </div>
            </div>
          </div>
        )}

        {!!detailsError && (
          <div className="error-message">
            Error loading details: <ErrorSurface kind="reported" message={detailsError} />
          </div>
        )}

        {/* A terminating object leads the tab: what blocks its deletion outranks
            the object's own summary until the deletion completes. */}
        {!!deletion && !!objectData && (
          <div className="details-section-lead">
            <FinalizersSection
              deletion={deletion}
              namespaceFinalization={model.namespaceFinalization}
              objectData={objectData}
              removalCapabilities={finalizerRemovalCapabilities}
              onAfterAction={onAfterAction}
            />
          </div>
        )}

        <DetailOverview
          objectData={objectData}
          detailModel={model}
          permissions={permissions}
          onAfterDelete={onAfterDelete}
          onAfterAction={onAfterAction}
        />

        {managedBy.length > 0 && (
          <div className="details-section-spaced">
            <ManagedBySection managedBy={managedBy} />
          </div>
        )}

        {model.activeDetail?.detailType === 'customresource' && (
          <FamilySections details={model.activeDetail.details} />
        )}

        {/* Containers Section - Only for Pods and core Workloads (not Jobs/CronJobs) */}
        {!!model.containerSection && (
          <div className="details-section-spaced">
            <Containers
              containers={model.containerSection.containers}
              initContainers={model.containerSection.initContainers}
            />
          </div>
        )}

        {!!bestPractices && (
          <div className="details-section-spaced">
            <BestPracticesSection bestPractices={bestPractices} />
          </div>
        )}

        {!!permissions && (
          <div className="details-section-spaced">
            <ServiceAccountPermissionsSection permissions={permissions} />
          </div>
        )}

        {/* Rules are the primary content for Roles and ClusterRoles. */}
        {!!model.roleRules?.length && (
          <div className="details-section-spaced">
            <RBACRules policyRules={model.roleRules} />
          </div>
        )}

        {!!dataInfo && (
          <div className="details-section-spaced">
            <DataSection
              data={dataInfo.data}
              binaryData={dataInfo.binaryData}
              isSecret={dataInfo.isSecret}
            />
          </div>
        )}
      </div>
    </div>
  );
};

export default DetailsTab;
