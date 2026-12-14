import { selectPayloadRows } from '@modules/resource-grid/typedResourceQueryScope';
import {
  buildRequiredCanonicalObjectRowKey,
  buildRequiredObjectReference,
} from '@shared/utils/objectIdentity';
import type { ResourceRef } from '@/core/refresh/types';

interface Finding {
  ref: ResourceRef;
}

// The query chooses a cluster. It cannot supply a missing identity or authorize
// actions on a reference from a different cluster.
export function selectClusterFindings<T extends Finding>(
  payload: { clusterId: string; rows: T[] | null },
  clusterId: string
): T[] {
  if (!clusterId || payload.clusterId !== clusterId) {
    return [];
  }
  return selectPayloadRows(payload).filter((row) => row.ref.clusterId === clusterId);
}

export const findingReference = (row: Finding) => buildRequiredObjectReference(row.ref);
export const findingKey = (row: Finding) => buildRequiredCanonicalObjectRowKey(row.ref);
