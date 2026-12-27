/**
 * frontend/src/core/refresh/clusterScope.ts
 *
 * Decodes the cluster prefix of refresh scopes ("<clusterId>|<tail>"). The
 * prefix is one opaque cluster id (assigned by the backend; it may contain
 * commas), never a list. Build scopes, and decode their tails, with the scope
 * codec (scopeSelector.ts).
 */

import type { AppLogsClusterMeta } from '@/core/logging/appLogsClient';

const CLUSTER_SCOPE_DELIMITER = '|';

// Splits at the first delimiter; a scope without a cluster prefix has an empty clusterId.
export const parseClusterScope = (value?: string | null): { clusterId: string; scope: string } => {
  const trimmed = (value ?? '').trim();
  const delimiterIndex = trimmed.indexOf(CLUSTER_SCOPE_DELIMITER);
  if (delimiterIndex <= 0) {
    return { clusterId: '', scope: trimmed };
  }
  return {
    clusterId: trimmed.slice(0, delimiterIndex).trim(),
    scope: trimmed.slice(delimiterIndex + 1).trim(),
  };
};

/** Labels a read outside the refresh domains, so Diagnostics can name its cluster. */
export const clusterReadScope = (clusterId: string, detail = ''): string =>
  `${clusterId}${CLUSTER_SCOPE_DELIMITER}${detail}`;

/** A scope for a log message: its text without the opaque ID, and the cluster the log names. */
export const describeScopeForLog = (
  scope?: string | null
): { text: string; cluster: AppLogsClusterMeta } => {
  const { clusterId, scope: tail } = parseClusterScope(scope);
  return { text: tail || 'cluster', cluster: { clusterId } };
};
