/**
 * frontend/src/core/refresh/client.ts
 *
 * Client helpers for client.
 * Handles API calls and response shaping for the core layer.
 */

import type { backend } from '@core/backend-api/models';
import { isBrowserFetchFailure, isErrorStatus } from '@utils/errorStatus';
import { GetKubernetesAPIClientDiagnostics, GetSelectionDiagnostics } from '@/core/backend-api';
import { formatPermissionDeniedStatus } from './permissionErrors';
import {
  assertRefreshSnapshotEnvelope,
  assertTelemetrySummary,
  type ErrorStatus,
  type RefreshDomain,
  type RefreshManualJob,
  type RefreshSnapshot,
  type TelemetrySummary,
} from './types';

export type Snapshot<TPayload> = RefreshSnapshot<TPayload>;
export type { SnapshotStats } from './types';
export type NormalizedTelemetrySummary = Omit<
  TelemetrySummary,
  'snapshots' | 'clusterMetrics' | 'streams'
> & {
  snapshots: NonNullable<TelemetrySummary['snapshots']>;
  clusterMetrics: NonNullable<TelemetrySummary['clusterMetrics']>;
  streams: NonNullable<TelemetrySummary['streams']>;
};

export type SelectionDiagnostics = backend.SelectionDiagnostics;
export type KubernetesAPIClientDiagnostics = backend.KubernetesAPIClientDiagnostics;

interface FetchSnapshotOptions {
  scope?: string;
  signal?: AbortSignal;
  ifNoneMatch?: string;
  manual?: boolean;
  fresh?: boolean;
  correlationId?: string;
  retryStartupError?: (error: unknown) => boolean;
}

type ManualRefreshJob = Pick<RefreshManualJob, 'jobId' | 'state' | 'error'>;

const MANUAL_REFRESH_TIMEOUT_MS = 60_000;
const INITIAL_MANUAL_JOB_POLL_MS = 50;
const MAX_MANUAL_JOB_POLL_MS = 1_000;

const abortableDelay = (ms: number, signal?: AbortSignal): Promise<void> =>
  new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(new DOMException('Refresh aborted', 'AbortError'));
      return;
    }
    const onAbort = () => {
      clearTimeout(timeoutId);
      reject(new DOMException('Refresh aborted', 'AbortError'));
    };
    const timeoutId = setTimeout(() => {
      signal?.removeEventListener('abort', onAbort);
      resolve();
    }, ms);
    signal?.addEventListener('abort', onAbort, { once: true });
  });

const parseManualRefreshJob = async (response: Response): Promise<ManualRefreshJob> => {
  if (!response.ok) {
    throw await requestErrorFrom(response);
  }
  const job = (await response.json()) as Partial<ManualRefreshJob>;
  if (!job.jobId || !job.state) {
    throw new Error('Manual refresh returned an invalid job');
  }
  return job as ManualRefreshJob;
};

const isManualRefreshJobPending = (job: ManualRefreshJob): boolean =>
  job.state === 'queued' || job.state === 'running';

// Polls until the job settles, doubling the wait between polls up to the cap.
const pollManualRefreshJob = async (
  job: ManualRefreshJob,
  signal: AbortSignal,
  correlationId?: string,
  pollDelayMs = INITIAL_MANUAL_JOB_POLL_MS
): Promise<ManualRefreshJob> => {
  if (!isManualRefreshJobPending(job)) {
    return job;
  }
  const next = await parseManualRefreshJob(
    await fetch(`/api/v2/jobs/${job.jobId}`, {
      signal,
      ...(correlationId ? { headers: { 'X-Correlation-ID': correlationId } } : {}),
    })
  );
  if (!isManualRefreshJobPending(next)) {
    return next;
  }
  await abortableDelay(pollDelayMs, signal);
  return pollManualRefreshJob(
    next,
    signal,
    correlationId,
    Math.min(MAX_MANUAL_JOB_POLL_MS, pollDelayMs * 2)
  );
};

export const waitForManualRefresh = async (
  domain: RefreshDomain,
  scope: string,
  signal?: AbortSignal,
  correlationId?: string
): Promise<void> => {
  const controller = new AbortController();
  let timedOut = false;
  const onAbort = () => controller.abort();
  if (signal?.aborted) {
    controller.abort();
  } else {
    signal?.addEventListener('abort', onAbort, { once: true });
  }
  const timeoutId = setTimeout(() => {
    timedOut = true;
    controller.abort();
  }, MANUAL_REFRESH_TIMEOUT_MS);

  try {
    const startedJob = await parseManualRefreshJob(
      await fetch(`/api/v2/refresh/${domain}`, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          ...(correlationId ? { 'X-Correlation-ID': correlationId } : {}),
        },
        body: JSON.stringify({ scope, reason: 'user' }),
        signal: controller.signal,
      })
    );
    const job = await pollManualRefreshJob(startedJob, controller.signal, correlationId);
    if (job.state === 'failed' || job.state === 'cancelled') {
      const status = isErrorStatus(job.error) ? job.error : null;
      throw new RefreshRequestError(
        status?.message || `Manual refresh failed for ${domain}`,
        status
      );
    }
  } catch (error) {
    if (timedOut) {
      throw new Error(
        `Manual refresh timed out after ${MANUAL_REFRESH_TIMEOUT_MS / 1_000} seconds for ${domain}`
      );
    }
    throw error;
  } finally {
    clearTimeout(timeoutId);
    signal?.removeEventListener('abort', onAbort);
  }
};

export function parseRefreshSnapshotValue<TPayload>(
  value: unknown,
  domain: RefreshDomain,
  scope?: string
): Snapshot<TPayload> {
  assertRefreshSnapshotEnvelope<TPayload>(value, domain);
  if (scope !== undefined && value.scope !== scope) {
    throw new Error('Query received a different scope');
  }
  return value;
}

const requestSnapshot = async (
  domain: RefreshDomain,
  options: FetchSnapshotOptions
): Promise<Response> => {
  const params = new URLSearchParams();
  if (options.scope) {
    params.set('scope', options.scope);
  }
  if (options.fresh) {
    params.set('fresh', 'true');
  }

  const headers: Record<string, string> = {};
  if (options.correlationId) {
    headers['X-Correlation-ID'] = options.correlationId;
  }
  if (options.ifNoneMatch && !options.manual && !options.fresh) {
    headers['If-None-Match'] = options.ifNoneMatch;
  }

  const query = params.size > 0 ? `?${params.toString()}` : '';
  return fetch(`/api/v2/snapshots/${domain}${query}`, {
    signal: options.signal,
    headers: Object.keys(headers).length > 0 ? headers : undefined,
  });
};

const SNAPSHOT_REQUEST_MAX_ATTEMPTS = 3;

// Network and startup failures share one retry budget. Only retry the GET,
// never the manual refresh job that may have preceded it.
const requestSnapshotWithRetry = async (
  domain: RefreshDomain,
  options: FetchSnapshotOptions,
  attempt = 0
): Promise<Response> => {
  try {
    const response = await requestSnapshot(domain, options);
    if (!response.ok && response.status !== 304) {
      throw await requestErrorFrom(response);
    }
    return response;
  } catch (error) {
    if (
      options.signal?.aborted ||
      attempt + 1 >= SNAPSHOT_REQUEST_MAX_ATTEMPTS ||
      !(isBrowserFetchFailure(error) || options.retryStartupError?.(error))
    ) {
      throw error;
    }
    await abortableDelay(Math.min(1000, 200 * 2 ** attempt), options.signal);
    return requestSnapshotWithRetry(domain, options, attempt + 1);
  }
};

export async function fetchSnapshot<TPayload>(
  domain: RefreshDomain,
  options: FetchSnapshotOptions = {}
): Promise<{ snapshot?: Snapshot<TPayload>; etag?: string; notModified: boolean }> {
  if (options.manual) {
    if (!options.scope) {
      throw new Error(`Manual refresh for ${domain} requires a cluster scope`);
    }
    await waitForManualRefresh(domain, options.scope, options.signal, options.correlationId);
  }
  const response = await requestSnapshotWithRetry(domain, options);

  if (response.status === 304) {
    return { notModified: true };
  }

  const snapshot = parseRefreshSnapshotValue<TPayload>(
    await response.json(),
    domain,
    options.scope
  );
  return {
    snapshot,
    etag: response.headers.get('ETag') ?? undefined,
    notModified: false,
  };
}

/**
 * A refresh request the backend answered with a failure. `status` is the
 * backend's typed status, which callers act on (a denial settles the scope, a
 * cluster still starting is held); it is null only when the response carried
 * no status.
 */
class RefreshRequestError extends Error {
  readonly status: ErrorStatus | null;

  constructor(message: string, status: ErrorStatus | null) {
    super(message);
    this.name = 'RefreshRequestError';
    this.status = status;
  }
}

async function requestErrorFrom(response: Response): Promise<RefreshRequestError> {
  const data: unknown = await response.json().catch(() => null);
  if (!isErrorStatus(data)) {
    return new RefreshRequestError(
      `Snapshot request failed: ${response.status} ${response.statusText}`,
      null
    );
  }
  const message = data.reason === 'Forbidden' ? formatPermissionDeniedStatus(data) : data.message;
  return new RefreshRequestError(message, data);
}

export async function fetchTelemetrySummary(): Promise<NormalizedTelemetrySummary> {
  const response = await fetch('/api/v2/telemetry/summary');
  if (!response.ok) {
    throw new Error(`Telemetry request failed: ${response.status} ${response.statusText}`);
  }

  const summary: unknown = await response.json();
  assertTelemetrySummary(summary);
  return {
    ...summary,
    snapshots: summary.snapshots ?? [],
    clusterMetrics: summary.clusterMetrics ?? [],
    streams: summary.streams ?? [],
  };
}

export async function setMetricsActive(clusterIds: readonly string[]): Promise<void> {
  const response = await fetch('/api/v2/metrics/active', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ clusterIds }),
  });
  if (!response.ok) {
    throw new Error(`Metrics activity request failed: ${response.status} ${response.statusText}`);
  }
}

export async function fetchSelectionDiagnostics(): Promise<SelectionDiagnostics> {
  const diagnostics = await GetSelectionDiagnostics();
  if (!diagnostics) {
    throw new Error('Selection diagnostics were unavailable');
  }
  return diagnostics;
}

export async function fetchKubernetesAPIClientDiagnostics(): Promise<
  KubernetesAPIClientDiagnostics[]
> {
  return (await GetKubernetesAPIClientDiagnostics()) ?? [];
}
