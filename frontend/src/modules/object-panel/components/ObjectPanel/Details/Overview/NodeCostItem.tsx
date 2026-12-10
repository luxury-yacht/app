import { backend } from '@core/backend-api/models';
import { readNodeCostEstimate, requestData } from '@core/data-access';
import { describePricingIssue, formatCostUSD } from '@core/settings/costDisplay';
import { onCostProvidersChanged } from '@core/settings/costProviders';
import { usePreference } from '@core/settings/usePreference';
import type { ObjectPanelRef } from '@modules/object-panel/objectPanelRef';
import { assertNever } from '@shared/utils/assertNever';
import { AddCostProviderMessage } from '@ui/settings/AddCostProviderMessage';
import { type ReactNode, useEffect, useState } from 'react';
import { OverviewItem } from './shared/OverviewItem';

// The panel's view of a price read: before it settles, paused, or the backend's estimate.
type EstimateState =
  | { status: 'idle' | 'loading' | 'paused' | 'failed' }
  | { status: 'read'; estimate: backend.NodeCostEstimate };

const EstimateStatus = backend.NodeCostEstimateStatus;

function estimateLabel(estimate: backend.NodeCostEstimate, exact: boolean): ReactNode {
  switch (estimate.status) {
    case EstimateStatus.NodeCostEstimateStatusEstimated:
      return typeof estimate.hourlyUSD === 'number'
        ? `${formatCostUSD(estimate.hourlyUSD, exact)} USD/hour`
        : 'Unavailable';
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

function stateLabel(state: EstimateState, exact: boolean): ReactNode {
  switch (state.status) {
    case 'loading':
      return 'Loading…';
    case 'failed':
      return 'Unavailable';
    case 'read':
      return estimateLabel(state.estimate, exact);
    case 'idle':
    case 'paused':
      return null;
    default:
      return assertNever(state, 'node cost estimate state');
  }
}

const canRetryEstimate = (state: EstimateState) =>
  state.status === 'paused' ||
  state.status === 'failed' ||
  (state.status === 'read' &&
    state.estimate.status === EstimateStatus.NodeCostEstimateStatusUnavailable);

export function NodeCostItem({ target }: Readonly<{ target: ObjectPanelRef }>) {
  const { clusterId, group, version, kind, namespace, name } = target;
  const exact = usePreference('useExactCostPrecision');
  const [estimate, setEstimate] = useState<EstimateState>({ status: 'idle' });
  const [request, setRequest] = useState<{ reason: 'startup' | 'user' }>({ reason: 'startup' });

  useEffect(() => onCostProvidersChanged(() => setRequest({ reason: 'startup' })), []);

  useEffect(() => {
    let current = true;
    requestData({
      resource: 'node-cost-estimate',
      reason: request.reason,
      scope: clusterId,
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

  const label = stateLabel(estimate, exact);
  const canRetry = canRetryEstimate(estimate);
  if (!label && !canRetry) {
    return null;
  }
  return (
    <OverviewItem
      label="EC2 on-demand estimate"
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
