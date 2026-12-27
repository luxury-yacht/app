import { describe, expect, it } from 'vitest';
import {
  buildConnectivityPresentation,
  type ConnectivityPresentationInput,
} from './connectivityPresentation';

type InputOverrides = Partial<Omit<ConnectivityPresentationInput, 'authState'>> & {
  authState?: Partial<ConnectivityPresentationInput['authState']>;
};

const createInput = (overrides: InputOverrides = {}): ConnectivityPresentationInput => ({
  clusterId: 'cluster-a',
  clusterName: 'alpha',
  lifecycleState: 'ready',
  namespaceReady: true,
  namespacesPermissionDenied: false,
  health: 'healthy',
  isPaused: false,
  isRefreshing: false,
  ...overrides,
  authState: {
    hasError: false,
    isRecovering: false,
    reason: '',
    clusterName: '',
    secondsUntilRetry: 0,
    errorClass: '',
    execCommand: '',
    diagnosticKind: '',
    diagnosticSummary: '',
    ...overrides.authState,
  },
});

describe('buildConnectivityPresentation', () => {
  it.each([
    {
      name: 'paused before authentication errors',
      overrides: {
        isPaused: true,
        lifecycleState: 'auth_failed' as const,
        authState: { hasError: true, reason: 'denied' },
      },
      status: 'inactive',
      summary: 'Auto-refresh paused',
    },
    {
      name: 'lifecycle authentication failure',
      overrides: { lifecycleState: 'auth_failed' as const },
      status: 'unhealthy',
      summary: 'Authentication failed',
    },
    {
      name: 'disconnected lifecycle',
      overrides: { lifecycleState: 'disconnected' as const },
      status: 'unhealthy',
      summary: 'Cluster disconnected',
    },
    {
      name: 'reconnecting lifecycle',
      overrides: { lifecycleState: 'reconnecting' as const },
      status: 'degraded',
      summary: 'Reconnecting',
    },
    {
      name: 'connecting lifecycle',
      overrides: { lifecycleState: 'connecting' as const },
      status: 'refreshing',
      summary: 'Connecting to cluster',
    },
    {
      name: 'connected lifecycle startup',
      overrides: { lifecycleState: 'connected' as const },
      status: 'refreshing',
      summary: 'Starting data services',
    },
    {
      name: 'loading lifecycle startup',
      overrides: { lifecycleState: 'loading' as const },
      status: 'refreshing',
      summary: 'Starting data services',
    },
    {
      name: 'slow lifecycle loading',
      overrides: { lifecycleState: 'loading_slow' as const },
      status: 'degraded',
      summary: 'Still loading cluster data',
    },
    {
      name: 'operational with incomplete data',
      overrides: { lifecycleState: 'degraded' as const },
      status: 'degraded',
      summary: 'Connected — data incomplete',
    },
    {
      name: 'namespace startup after lifecycle readiness',
      overrides: { namespaceReady: false },
      status: 'refreshing',
      summary: 'Loading namespaces',
    },
    {
      name: 'settled authentication error',
      overrides: { authState: { hasError: true, reason: 'token expired' } },
      status: 'unhealthy',
      summary: 'Authentication failed',
    },
    {
      name: 'degraded background health',
      overrides: { health: 'degraded' as const },
      status: 'degraded',
      summary: 'Connection degraded',
    },
    {
      name: 'settled healthy connection',
      overrides: {},
      status: 'healthy',
      summary: 'Ready',
    },
  ])('preserves precedence for $name', ({ overrides, status, summary }) => {
    expect(buildConnectivityPresentation(createInput(overrides))).toMatchObject({
      status,
      summary,
    });
  });

  // A failed health check outranks a claim that the cluster is connected. While data
  // is still loading it is one missed check, which does not make a cluster unreachable.
  it.each([
    { lifecycleState: 'reconnecting' as const, summary: 'Reconnecting' },
    { lifecycleState: 'connected' as const, summary: 'Starting data services' },
    { lifecycleState: 'loading' as const, summary: 'Starting data services' },
    { lifecycleState: 'loading_slow' as const, summary: 'Reconnecting' },
    { lifecycleState: 'degraded' as const, summary: 'Connection degraded' },
    { namespacesPermissionDenied: true, namespaceReady: false, summary: 'Connection degraded' },
  ])(
    'describes a cluster that fails its health checks: $summary (%j)',
    ({ summary, ...overrides }) => {
      expect(
        buildConnectivityPresentation(createInput({ ...overrides, health: 'degraded' })).summary
      ).toBe(summary);
    }
  );

  it('shows "No cluster selected" when there is no lifecycle state (untracked/none selected)', () => {
    const presentation = buildConnectivityPresentation({
      clusterId: undefined,
      clusterName: undefined,
      lifecycleState: undefined,
      namespaceReady: false,
      namespacesPermissionDenied: false,
      health: 'healthy',
      isPaused: false,
      isRefreshing: false,
      authState: {
        hasError: false,
        isRecovering: false,
        reason: '',
        clusterName: '',
        secondsUntilRetry: 0,
        errorClass: '',
        execCommand: '',
        diagnosticKind: '',
        diagnosticSummary: '',
      },
    });

    expect(presentation.status).toBe('inactive');
    expect(presentation.summary).toBe('No cluster selected');
  });

  it('shows restricted access — not perpetual loading — when namespace listing is permission-denied', () => {
    const presentation = buildConnectivityPresentation({
      clusterId: 'cluster-a',
      clusterName: 'alpha',
      lifecycleState: 'ready',
      namespaceReady: false,
      namespacesPermissionDenied: true,
      health: 'healthy',
      isPaused: false,
      isRefreshing: false,
      authState: {
        hasError: false,
        isRecovering: false,
        reason: '',
        clusterName: '',
        secondsUntilRetry: 0,
        errorClass: '',
        execCommand: '',
        diagnosticKind: '',
        diagnosticSummary: '',
      },
    });

    // Permission-denied is a SETTLED, by-design state: connectivity is fine
    // and nothing is loading. "Loading namespaces ... not ready to render
    // yet" (the old copy) misreports it as pending forever.
    expect(presentation.status).toBe('healthy');
    expect(presentation.summary).toBe('Connected — restricted access');
    expect(presentation.actionLabel).toBeUndefined();
  });
  it('preserves ready guidance and the refresh action during background refresh', () => {
    const presentation = buildConnectivityPresentation({
      clusterId: 'cluster-a',
      clusterName: 'alpha',
      lifecycleState: 'ready',
      namespaceReady: true,
      namespacesPermissionDenied: false,
      health: 'healthy',
      isPaused: false,
      isRefreshing: true,
      authState: {
        hasError: false,
        isRecovering: false,
        reason: '',
        clusterName: '',
        secondsUntilRetry: 0,
        errorClass: '',
        execCommand: '',
        diagnosticKind: '',
        diagnosticSummary: '',
      },
    });

    expect(presentation.status).toBe('refreshing');
    const idle = buildConnectivityPresentation(createInput());
    expect(presentation.summary).toBe(idle.summary);
    expect(presentation.detail).toBe(idle.detail);
    expect(presentation.actionLabel).toBeTruthy();
    expect(presentation.actionLabel).toBe(idle.actionLabel);
  });

  it('presents a recovering cluster with a connectivity verdict as reconnecting', () => {
    const presentation = buildConnectivityPresentation({
      clusterId: 'cluster-a',
      clusterName: 'alpha',
      lifecycleState: 'ready',
      namespaceReady: true,
      namespacesPermissionDenied: false,
      health: 'degraded',
      isPaused: false,
      isRefreshing: false,
      authState: {
        hasError: true,
        isRecovering: true,
        reason: '401 Unauthorized',
        clusterName: 'alpha',
        secondsUntilRetry: 15,
        errorClass: 'connectivity',
        execCommand: '',
        diagnosticKind: '',
        diagnosticSummary: '',
      },
    });

    expect(presentation.status).toBe('degraded');
    expect(presentation.summary).toBe('Reconnecting');
  });

  it('presents a recovering cluster with an auth verdict as retrying authentication', () => {
    const presentation = buildConnectivityPresentation({
      clusterId: 'cluster-a',
      clusterName: 'alpha',
      lifecycleState: 'ready',
      namespaceReady: true,
      namespacesPermissionDenied: false,
      health: 'degraded',
      isPaused: false,
      isRefreshing: false,
      authState: {
        hasError: true,
        isRecovering: true,
        reason: '401 Unauthorized',
        clusterName: 'alpha',
        secondsUntilRetry: 5,
        errorClass: 'auth',
        execCommand: '',
        diagnosticKind: '',
        diagnosticSummary: '',
      },
    });

    expect(presentation.status).toBe('degraded');
    expect(presentation.summary).toBe('Retrying authentication');
  });
});
