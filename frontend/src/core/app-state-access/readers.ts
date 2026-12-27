import {
  GetAppInfo,
  GetAppLogs,
  GetAppLogsSince,
  GetAppSettings,
  GetClusterFindingIgnores,
  GetCostProviders,
  GetKubeconfigSearchPaths,
  GetKubeconfigs,
  GetPanelWorkspace,
  GetShellSessionBacklog,
  GetThemes,
  GetZoomLevel,
  ListNamedWorkspaces,
  ListNodeDrains,
  ListPortForwards,
  ListRuntimeOperations,
  ListShellSessions,
} from '@/core/backend-api';
import type { NodeMaintenanceDrainJob } from '@/core/refresh/types';

export const readKubeconfigs = () => GetKubeconfigs();
export const readPanelWorkspace = (windowName: string, clusterId: string) =>
  GetPanelWorkspace(windowName, clusterId);
export const readAppSettings = () => GetAppSettings();
export const readClusterFindingIgnores = (
  clusterId: string,
  domain: 'cluster-attention' | 'cluster-best-practices'
) => GetClusterFindingIgnores(clusterId, domain);
export const readCostProviders = () => GetCostProviders();
export const readThemes = async () => (await GetThemes()) ?? [];
export const readZoomLevel = () => GetZoomLevel();
export const readKubeconfigSearchPaths = async () => (await GetKubeconfigSearchPaths()) ?? [];
export const readAppInfo = () => GetAppInfo();
export const readAppLogs = async () => (await GetAppLogs()) ?? [];
export const readAppLogsSince = async (sequence: number) => (await GetAppLogsSince(sequence)) ?? [];
export const readNamedWorkspaces = async () => (await ListNamedWorkspaces()) ?? [];
export const readNodeDrains = async (clusterId: string, nodeName: string) => {
  const { version, drains } = await ListNodeDrains(clusterId, nodeName);
  // The same records as in the maintenance snapshot, whose types are generated apart.
  return { version, drains: (drains ?? []) as NodeMaintenanceDrainJob[] };
};
export const readPortForwardSessions = async () => (await ListPortForwards()) ?? [];
export const readRuntimeOperations = async () => (await ListRuntimeOperations()) ?? [];
export const readShellSessions = async () =>
  ((await ListShellSessions()) ?? []).map((session) => ({
    ...session,
    command: session.command ?? [],
  }));
export const readShellSessionBacklog = (sessionId: string) => GetShellSessionBacklog(sessionId);
