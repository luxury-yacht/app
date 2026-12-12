/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/ManagedBySection.tsx
 *
 * Names what deploys and reconciles the object (an Argo CD Application), as the
 * backend read it from the object (backend/object_managed_by.go). A manager
 * object the cluster's catalog could not confirm stays plain text.
 */

import type { ObjectManagerLink } from '@/core/refresh/types.generated';
import { OperatorFields, operatorLink } from './Overview/shared/OperatorOverview';

const ManagedBySection = ({ managedBy }: Readonly<{ managedBy: readonly ObjectManagerLink[] }>) => (
  <div className="object-panel-section">
    <div className="object-panel-section-title">Managed By</div>
    <OperatorFields
      fields={managedBy.map(({ manager, object }) => [manager, operatorLink(object)] as const)}
    />
  </div>
);

export default ManagedBySection;
