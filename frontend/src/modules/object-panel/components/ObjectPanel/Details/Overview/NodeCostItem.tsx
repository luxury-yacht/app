import { backend, nodes } from '@core/backend-api/models';
import { readNodeCostEstimate, requestData } from '@core/data-access';
import { eventBus } from '@core/events';
import { clusterReadScope } from '@core/refresh/clusterScope';
import { describePricingIssue, formatCostUSD } from '@core/settings/costDisplay';
import { onCostProvidersChanged } from '@core/settings/costProviders';
import { usePreference } from '@core/settings/usePreference';
import type { ObjectPanelRef } from '@modules/object-panel/objectPanelRef';
import { assertNever } from '@shared/utils/assertNever';
import { AddCostProviderMessage } from '@ui/settings/AddCostProviderMessage';
import { type ReactNode, useCallback, useEffect, useRef, useState } from 'react';
import { OverviewItem } from './shared/OverviewItem';

// The panel's view of a price read: before it settles, paused, or the backend's estimate.
type EstimateState =
  | { status: 'idle' | 'loading' | 'paused' | 'failed' }
  | { status: 'read'; estimate: backend.NodeCostEstimate };

const EstimateStatus = backend.NodeCostEstimateStatus;

// How a list-priced node's VM is bought; a node no list price covers has no price item.
type PricedCapacity = Exclude<nodes.ListPriceCapacity, nodes.ListPriceCapacity.$zero>;

// The capacity a price is for, named after it.
const CAPACITY_LABELS: Record<PricedCapacity, string> = {
  [nodes.ListPriceCapacity.ListPriceOnDemand]: 'On-Demand',
  [nodes.ListPriceCapacity.ListPriceSpot]: 'Spot',
};

function estimateLabel(
  estimate: backend.NodeCostEstimate,
  exact: boolean,
  capacity: PricedCapacity
): ReactNode {
  switch (estimate.status) {
    case EstimateStatus.NodeCostEstimateStatusEstimated:
      return typeof estimate.hourlyUSD === 'number'
        ? `${formatCostUSD(estimate.hourlyUSD, exact)} USD/hour (${CAPACITY_LABELS[capacity]})`
        : 'Unavailable';
    case EstimateStatus.NodeCostEstimateStatusPending:
      return 'Loading…';
    case EstimateStatus.NodeCostEstimateStatusUnconfigured:
      return <AddCostProviderMessage />;
    case EstimateStatus.NodeCostEstimateStatusUnavailable:
      return estimate.issue
        ? `Unavailable. ${describePricingIssue(estimate.issue)}`
        : 'Unavailable';
    case EstimateStatus.NodeCostEstimateStatusUnsupported:
    case EstimateStatus.$zero:
      return null;
    default:
      return assertNever(estimate.status, 'node cost estimate status');
  }
}

function stateLabel(state: EstimateState, exact: boolean, capacity: PricedCapacity): ReactNode {
  switch (state.status) {
    case 'loading':
      return 'Loading…';
    case 'failed':
      return 'Unavailable';
    case 'read':
      return estimateLabel(state.estimate, exact, capacity);
    case 'idle':
    case 'paused':
      return null;
    default:
      return assertNever(state, 'node cost estimate state');
  }
}

const PENDING_RETRY_MAX_MS = 60_000;

const isPendingEstimate = (state: EstimateState) =>
  state.status === 'read' && state.estimate.status === EstimateStatus.NodeCostEstimateStatusPending;

type EstimateReason = 'startup' | 'user';

// The backend is still reading the cloud's price list: read the estimate
// again on a backoff, 1 s doubling to a minute. Each read waits on that price
// list read, so the price lands when it does. A hidden window holds an
// automatic read until it shows again; a user read retries regardless.
function useRetryWhilePending(state: EstimateState, reason: EstimateReason, retry: () => void) {
  const attempts = useRef(0);
  useEffect(() => {
    if (!isPendingEstimate(state)) {
      if (state.status !== 'idle' && state.status !== 'loading') {
        attempts.current = 0;
      }
      return undefined;
    }
    const delay = Math.min(1_000 * 2 ** attempts.current, PENDING_RETRY_MAX_MS);
    attempts.current += 1;
    let stopWaiting: (() => void) | undefined;
    const timer = setTimeout(() => {
      if (reason === 'user' || !document.hidden) {
        retry();
        return;
      }
      stopWaiting = eventBus.on('app:visibility-visible', () => {
        stopWaiting?.();
        retry();
      });
    }, delay);
    return () => {
      clearTimeout(timer);
      stopWaiting?.();
    };
  }, [state, reason, retry]);
}

const canRetryEstimate = (state: EstimateState) =>
  state.status === 'paused' ||
  state.status === 'failed' ||
  (state.status === 'read' &&
    state.estimate.status === EstimateStatus.NodeCostEstimateStatusUnavailable);

export function NodeCostItem({
  target,
  capacity,
}: Readonly<{
  target: ObjectPanelRef;
  /** How the node's VM is bought, which decides the rate it is estimated at. */
  capacity: PricedCapacity;
}>) {
  const { clusterId, group, version, kind, namespace, name } = target;
  const exact = usePreference('useExactCostPrecision');
  const [estimate, setEstimate] = useState<EstimateState>({ status: 'idle' });
  const [request, setRequest] = useState<{ reason: EstimateReason }>({ reason: 'startup' });

  useEffect(() => onCostProvidersChanged(() => setRequest({ reason: 'startup' })), []);
  const readAgain = useCallback(() => setRequest(({ reason }) => ({ reason })), []);
  useRetryWhilePending(estimate, request.reason, readAgain);

  useEffect(() => {
    let current = true;
    requestData({
      resource: 'node-cost-estimate',
      reason: request.reason,
      scope: clusterReadScope(clusterId, `node:${name}`),
      read: () => {
        setEstimate({ status: 'loading' });
        return readNodeCostEstimate({ clusterId, group, version, kind, namespace, name });
      },
    })
      .then((result) => {
        if (current) {
          setEstimate(
            result.data ? { status: 'read', estimate: result.data } : { status: 'paused' }
          );
        }
      })
      .catch(() => {
        if (current) {
          setEstimate({ status: 'failed' });
        }
      });
    return () => {
      current = false;
    };
  }, [clusterId, group, version, kind, namespace, name, request]);

  const label = stateLabel(estimate, exact, capacity);
  const canRetry = canRetryEstimate(estimate);
  if (!label && !canRetry) {
    return null;
  }
  return (
    <OverviewItem
      label="Cost"
      value={
        <span className="node-overview-price">
          {label && <output>{label}</output>}
          {canRetry ? (
            <button
              type="button"
              className="button generic"
              onClick={() => setRequest({ reason: 'user' })}
            >
              {estimate.status === 'paused' ? 'Load price' : 'Retry price'}
            </button>
          ) : null}
        </span>
      }
    />
  );
}
