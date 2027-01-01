import { buildCanonicalObjectRowKey } from '@shared/utils/objectIdentity';
import type { ObjectActionId, ObjectActionName } from './objectActionContract';
import type { ObjectActionData } from './objectActionPolicy';

// Opposite commands write the same scheduling flag. A stale menu may still
// offer the other direction while a panel or batch has a write pending.
const schedulingWrites: Partial<Record<ObjectActionId | ObjectActionName, ObjectActionName>> = {
  uncordon: 'cordon',
  resume: 'suspend',
};

export const runningActionKey = (
  action: ObjectActionId | ObjectActionName,
  object: ObjectActionData
): string => {
  const operation = schedulingWrites[action] ?? action;
  return `${operation}:${buildCanonicalObjectRowKey(object)}`;
};
