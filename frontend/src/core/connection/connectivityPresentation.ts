import type { StatusState } from '@shared/components/status/StatusIndicator';
import type { ClusterAuthState } from '@/core/contexts/AuthErrorContext';
import type { ClusterLifecycleState } from '@/core/contexts/clusterLifecycleState';
import type { ClusterHealthStatus } from '@/hooks/useWailsRuntimeEvents';

export interface ConnectivityPresentation {
  status: StatusState;
  summary: string;
  detail: string;
  actionLabel?: string;
}

export interface ConnectivityPresentationInput {
  clusterId?: string;
  clusterName?: string;
  /** Current lifecycle state; undefined when no cluster is selected/tracked. */
  lifecycleState: ClusterLifecycleState | undefined;
  namespaceReady: boolean;
  // The backend refused the namespace list for lack of RBAC permission — a
  // settled, by-design state (checked once per session), NOT a loading state.
  namespacesPermissionDenied: boolean;
  health: ClusterHealthStatus;
  isPaused: boolean;
  isRefreshing: boolean;
  authState: ClusterAuthState;
}

const formatClusterLabel = (clusterName?: string, clusterId?: string): string => {
  const name = clusterName?.trim();
  if (name) {
    return name;
  }
  const id = clusterId?.trim();
  return id || 'the selected cluster';
};

type ConnectivityPresentationStage = (
  input: ConnectivityPresentationInput,
  clusterLabel: string
) => ConnectivityPresentation | null;

const buildInactivePresentation: ConnectivityPresentationStage = (
  { isPaused, lifecycleState },
  clusterLabel
) => {
  if (isPaused && lifecycleState !== 'disconnected') {
    return {
      status: 'inactive',
      summary: 'Auto-refresh paused',
      detail: `Background updates for ${clusterLabel} are paused until auto-refresh is re-enabled.`,
    };
  }

  if (!lifecycleState) {
    return {
      status: 'inactive',
      summary: 'No cluster selected',
      detail: 'Select a cluster to connect and load Kubernetes data.',
    };
  }
  return null;
};

const unreachablePresentation = (clusterLabel: string): ConnectivityPresentation => ({
  status: 'degraded',
  summary: 'Reconnecting',
  detail: `${clusterLabel} is unreachable. The app will reconnect automatically when the cluster responds.`,
});

const buildAuthenticationRecoveryPresentation: ConnectivityPresentationStage = (
  { lifecycleState, authState },
  clusterLabel
) => {
  if (lifecycleState === 'auth_failed') {
    return {
      status: 'unhealthy',
      summary: 'Authentication failed',
      detail: authState.reason
        ? `${clusterLabel} could not authenticate: ${authState.reason}`
        : `${clusterLabel} could not authenticate. Retry authentication to continue.`,
      actionLabel: 'Retry Auth',
    };
  }
  if (authState.hasError && authState.isRecovering && authState.errorClass !== 'auth') {
    // Recovery is waiting on reachability, not on credentials: the latest
    // probe verdict is connectivity (or no verdict exists yet). The backend
    // keeps probing and reconnects on its own once the cluster responds.
    return unreachablePresentation(clusterLabel);
  }
  if (authState.hasError && authState.isRecovering) {
    const retryLabel =
      authState.secondsUntilRetry > 0
        ? ` Next retry in ${authState.secondsUntilRetry}s.`
        : ' Rechecking now.';
    return {
      status: 'degraded',
      summary: 'Retrying authentication',
      detail: `${clusterLabel} is recovering from an authentication failure.${retryLabel}`,
    };
  }
  return null;
};

/**
 * A failing health check outranks what the app last learned from the cluster:
 * overdue data is not still loading, and refused access is not a connection. While
 * data is loading on time, one failed check does not make the cluster unreachable.
 */
const buildFailedHealthPresentation: ConnectivityPresentationStage = (
  { lifecycleState, health, authState },
  clusterLabel
) => {
  if (health !== 'degraded' || authState.hasError) {
    return null;
  }
  if (lifecycleState === 'reconnecting' || lifecycleState === 'loading_slow') {
    return unreachablePresentation(clusterLabel);
  }
  if (lifecycleState === 'ready' || lifecycleState === 'degraded') {
    return {
      status: 'degraded',
      summary: 'Reconnecting',
      detail: `${clusterLabel} is failing its health checks. Tables may be out of date until it recovers.`,
      actionLabel: 'Refresh Now',
    };
  }
  return null;
};

const buildLifecyclePresentation: ConnectivityPresentationStage = (
  { lifecycleState },
  clusterLabel
) => {
  switch (lifecycleState) {
    case 'disconnected':
      return {
        status: 'unhealthy',
        summary: 'Cluster disconnected',
        detail: `The app is disconnected from ${clusterLabel}. Close and reopen the cluster tab to reconnect.`,
      };
    case 'reconnecting':
      return {
        status: 'degraded',
        summary: 'Reconnecting',
        detail: `The app is trying to restore its connection to ${clusterLabel}.`,
      };
    case 'connecting':
      return {
        status: 'refreshing',
        summary: 'Connecting to cluster',
        detail: `Building Kubernetes clients for ${clusterLabel}.`,
      };
    case 'connected':
    case 'loading':
      return {
        status: 'refreshing',
        summary: 'Starting data services',
        detail: `The app is loading initial data for ${clusterLabel}.`,
      };
    case 'loading_slow':
      return {
        status: 'degraded',
        summary: 'Still loading cluster data',
        detail: `Initial data for ${clusterLabel} is taking longer than expected to become usable.`,
        actionLabel: 'Refresh Now',
      };
    case 'degraded':
      return {
        status: 'degraded',
        summary: 'Connected — data incomplete',
        detail: `Some initial data for ${clusterLabel} did not finish loading. Available views remain usable while retries continue in the background.`,
        actionLabel: 'Refresh Now',
      };
    default:
      return null;
  }
};

const buildNamespacePresentation: ConnectivityPresentationStage = (
  { lifecycleState, namespacesPermissionDenied, namespaceReady },
  clusterLabel
) => {
  if (lifecycleState === 'ready' && namespacesPermissionDenied) {
    return {
      status: 'healthy',
      summary: 'Connected — restricted access',
      detail: `${clusterLabel} is connected, but you do not have permission to list namespaces. Namespace views are unavailable.`,
    };
  }

  if (lifecycleState === 'ready' && !namespaceReady) {
    return {
      status: 'refreshing',
      summary: 'Loading namespaces',
      detail: `${clusterLabel} is connected, but the namespace list is not ready to render yet.`,
    };
  }
  return null;
};

const buildSettledPresentation = (
  { authState, isRefreshing }: ConnectivityPresentationInput,
  clusterLabel: string
): ConnectivityPresentation => {
  if (authState.hasError) {
    return {
      status: 'unhealthy',
      summary: 'Authentication failed',
      detail: authState.reason
        ? `${clusterLabel} reported an authentication error: ${authState.reason}`
        : `${clusterLabel} is not authenticated.`,
      actionLabel: 'Retry Auth',
    };
  }

  return {
    status: isRefreshing ? 'refreshing' : 'healthy',
    summary: 'Ready',
    detail: `${clusterLabel} is connected and ready to use.`,
    actionLabel: 'Refresh Now',
  };
};

const CONNECTIVITY_PRESENTATION_STAGES: ConnectivityPresentationStage[] = [
  buildInactivePresentation,
  buildAuthenticationRecoveryPresentation,
  buildFailedHealthPresentation,
  buildLifecyclePresentation,
  buildNamespacePresentation,
];

export const buildConnectivityPresentation = (
  input: ConnectivityPresentationInput
): ConnectivityPresentation => {
  const clusterLabel = formatClusterLabel(
    input.clusterName || input.authState.clusterName,
    input.clusterId
  );

  for (const buildStage of CONNECTIVITY_PRESENTATION_STAGES) {
    const presentation = buildStage(input, clusterLabel);
    if (presentation) {
      return presentation;
    }
  }
  return buildSettledPresentation(input, clusterLabel);
};
