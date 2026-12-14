/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/detailsTabTypes.ts
 *
 * Type definitions for detailsTabTypes.
 * Defines shared interfaces and payload shapes for the object panel feature.
 */

import type { CapabilityState } from '@modules/object-panel/components/ObjectPanel/types';
import type { ObjectPanelRef } from '@modules/object-panel/objectPanelRef';
import type {
  ObjectBestPractices,
  ObjectDeletionMetadata,
  ObjectManagerLink,
  ObjectPermissions,
} from '@/core/refresh/types.generated';
import type { ObjectDetailModel } from './objectDetailModel';

export interface DetailsTabProps {
  objectData?: ObjectPanelRef | null;
  detailModel: ObjectDetailModel;
  isActive?: boolean;
  detailsLoading: boolean;
  detailsError: string | null;
  deletion?: ObjectDeletionMetadata | null;
  /** What deploys and reconciles the object (an Argo CD Application). */
  managedBy?: readonly ObjectManagerLink[];
  /** The Best Practices section; null for kinds the Best Practices view does not check. */
  bestPractices?: ObjectBestPractices | null;
  /** A service account's Permissions section; null for every other kind. */
  permissions?: ObjectPermissions | null;
  finalizerRemovalCapabilities: {
    metadata: CapabilityState;
    namespaceSpec: CapabilityState;
  };
  resourceDeleted?: boolean;
  deletedResourceName?: string;
  /** Called after a successful delete so the panel can close. */
  onAfterDelete: () => void;
  /** Called after a successful restart/scale/trigger/suspend so the panel can refetch. */
  onAfterAction: () => void;
}
