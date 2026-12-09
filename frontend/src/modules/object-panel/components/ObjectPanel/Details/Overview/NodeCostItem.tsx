import { backend } from '@core/backend-api/models';
import { readNodeCostEstimate, requestData } from '@core/data-access';
import type { CostDisplayPrecision } from '@core/settings/appPreferences';
import { onAWSProvidersChanged } from '@core/settings/awsProfiles';
import { describePricingIssue, formatCostUSD } from '@core/settings/costDisplay';
import { usePreference } from '@core/settings/usePreference';
import type { ObjectPanelRef } from '@modules/object-panel/objectPanelRef';
import { assertNever } from '@shared/utils/assertNever';
import { useEffect, useState } from 'react';
import { OverviewItem } from './shared/OverviewItem';

// The panel's view of a price read: before it settles, paused, or the backend's estimate.
type EstimateState =
  | { status: 'idle' | 'loading' | 'paused' | 'failed' }
  | { status: 'read'; estimate: backend.NodeCostEstimate };

const EstimateStatus = backend.NodeCostEstimateStatus;

function estimateLabel(
  estimate: backend.NodeCostEstimate,
  precision: CostDisplayPrecision
): string | null {
  switch (estimate.status) {
    case EstimateStatus.NodeCostEstimateStatusEstimated:
      return typeof estimate.hourlyUSD === 'number'
        ? `${formatCostUSD(estimate.hourlyUSD, precision)} USD/hour`
        : 'Unavailable';
    case EstimateStatus.NodeCostEstimateStatusUnconfigured:
      return 'Add an AWS provider in Settings → Cost Data.';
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

function stateLabel(state: EstimateState, precision: CostDisplayPrecision): string | null {
  switch (state.status) {
    case 'loading':
      return 'Loading…';
    case 'failed':
      return 'Unavailable';
    case 'read':
      return estimateLabel(state.estimate, precision);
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

export function NodeCostItem({ target }: { target: ObjectPanelRef }) {
  const { clusterId, group, version, kind, namespace, name } = target;
  const precision = usePreference('costDisplayPrecision');
  const [estimate, setEstimate] = useState<EstimateState>({ status: 'idle' });
  const [request, setRequest] = useState<{ reason: 'startup' | 'user' }>({ reason: 'startup' });

  useEffect(
    () => onAWSProvidersChanged(clusterId, () => setRequest({ reason: 'startup' })),
    [clusterId]
  );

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

  const label = stateLabel(estimate, precision);
  const canRetry = canRetryEstimate(estimate);
  if (!label && !canRetry) {
    return null;
  }
  return (
    <OverviewItem
      label="EC2 on-demand estimate"
      value={
        <span className="node-overview-price">
          {label && <span role="status">{label}</span>}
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
