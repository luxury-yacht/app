import { readClusterFindingIgnores, requestAppState } from '@/core/app-state-access';
import {
  IgnoreClusterAttentionFindingType,
  IgnoreClusterAttentionObjectFinding,
  IgnoreGlobalAttentionFindingType,
  RestoreClusterAttentionFindingType,
  RestoreClusterAttentionObjectFinding,
  RestoreGlobalAttentionFindingType,
} from '@/core/backend-api';
import { clusterReadScope } from '@/core/refresh/clusterScope';
import type { AttentionIgnoreRules, ResourceRef } from '@/core/refresh/types';

const requireClusterId = (clusterId: string) => {
  if (!clusterId) {
    throw new Error('clusterId is required');
  }
};

const normalizeRules = (rules: AttentionIgnoreRules | null): AttentionIgnoreRules => ({
  objectFindings: rules?.objectFindings ?? [],
  clusterFindingTypes: rules?.clusterFindingTypes ?? [],
  globalFindingTypes: rules?.globalFindingTypes ?? [],
});

export async function loadClusterFindingIgnores(
  clusterId: string,
  domain: 'cluster-attention' | 'cluster-best-practices'
) {
  requireClusterId(clusterId);
  const result = await requestAppState({
    resource: 'cluster-finding-ignores',
    adapter: 'persistence-read',
    scope: clusterReadScope(clusterId, domain),
    read: () => readClusterFindingIgnores(clusterId, domain),
  });
  if (result?.clusterId !== clusterId) {
    throw new Error('Could not load ignored findings for the selected cluster.');
  }
  return { rules: normalizeRules(result.ignoreRules), findingTypes: result.findingTypes ?? [] };
}

export async function ignoreClusterAttentionObjectFinding(
  clusterId: string,
  ref: ResourceRef,
  findingType: string
): Promise<AttentionIgnoreRules> {
  requireClusterId(clusterId);
  return normalizeRules(await IgnoreClusterAttentionObjectFinding(clusterId, ref, findingType));
}

export async function restoreClusterAttentionObjectFinding(
  clusterId: string,
  ref: ResourceRef,
  findingType: string
): Promise<AttentionIgnoreRules> {
  requireClusterId(clusterId);
  return normalizeRules(await RestoreClusterAttentionObjectFinding(clusterId, ref, findingType));
}

export async function ignoreClusterAttentionFindingType(
  clusterId: string,
  findingType: string
): Promise<AttentionIgnoreRules> {
  requireClusterId(clusterId);
  return normalizeRules(await IgnoreClusterAttentionFindingType(clusterId, findingType));
}

export async function restoreClusterAttentionFindingType(
  clusterId: string,
  findingType: string
): Promise<AttentionIgnoreRules> {
  requireClusterId(clusterId);
  return normalizeRules(await RestoreClusterAttentionFindingType(clusterId, findingType));
}

export async function ignoreGlobalAttentionFindingType(
  clusterId: string,
  findingType: string
): Promise<AttentionIgnoreRules> {
  requireClusterId(clusterId);
  return normalizeRules(await IgnoreGlobalAttentionFindingType(clusterId, findingType));
}

export async function restoreGlobalAttentionFindingType(
  clusterId: string,
  findingType: string
): Promise<AttentionIgnoreRules> {
  requireClusterId(clusterId);
  return normalizeRules(await RestoreGlobalAttentionFindingType(clusterId, findingType));
}
