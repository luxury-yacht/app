import { clusterLabels } from '@modules/kubernetes/config/kubeconfigSelection';
import { clusterWorkspaceStore } from './clusterWorkspaceStore';

type NamedClusters = ReadonlyMap<string, { clusterName: string; kubeconfig: string }>;

/** Each cluster's name, or its kubeconfig file and context when another shares the name. */
export const clusterDisplayNames = (clusters: NamedClusters): ReadonlyMap<string, string> => {
  const labels = clusterLabels(
    [...clusters.values()].flatMap(({ kubeconfig }) => kubeconfig || [])
  );
  return new Map(
    [...clusters].map(([clusterId, { clusterName, kubeconfig }]) => [
      clusterId,
      labels.get(kubeconfig) ?? clusterName,
    ])
  );
};

/** Names the known clusters in text built from IDs and refresh scopes, such as error details. */
export const nameClustersInText = (
  text: string,
  clusters: NamedClusters = clusterWorkspaceStore.getSnapshot().clusters
): string => {
  let named = text;
  for (const [clusterId, name] of clusterDisplayNames(clusters)) {
    named = named.split(clusterId).join(name || clusterId);
  }
  return named;
};
