import type { backend } from '@core/backend-api/models';
import { readNodeCostEstimate, requestData } from '@core/data-access';
import type { CostDisplayPrecision } from '@core/settings/appPreferences';
import { onAWSProvidersChanged } from '@core/settings/awsProfiles';
import { formatCostUSD } from '@core/settings/costDisplay';
import { usePreference } from '@core/settings/usePreference';
import type { ObjectPanelRef } from '@modules/object-panel/objectPanelRef';
import { useEffect, useState } from 'react';
import { OverviewItem } from './shared/OverviewItem';

function estimateLabel(
  estimate: backend.NodeCostEstimate,
  precision: CostDisplayPrecision
): string | null {
  switch (estimate.status) {
    case 'estimated':
      return typeof estimate.hourlyUSD === 'number'
        ? `${formatCostUSD(estimate.hourlyUSD, precision)} USD/hour`
        : 'Unavailable';
    case 'unconfigured':
      return 'Add an AWS profile in Settings → Cost Data.';
    case 'loading':
      return 'Loading…';
    case 'unavailable':
      return 'Unavailable';
    default:
      return null;
  }
}

export function NodeCostItem({ target }: { target: ObjectPanelRef }) {
  const { clusterId, group, version, kind, namespace, name } = target;
  const precision = usePreference('costDisplayPrecision');
  const [estimate, setEstimate] = useState<backend.NodeCostEstimate>({ status: 'idle' });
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
          setEstimate(result.data ?? { status: 'paused' });
        }
      })
      .catch(() => {
        if (current) {
          setEstimate({ status: 'unavailable' });
        }
      });
    return () => {
      current = false;
    };
  }, [clusterId, group, version, kind, namespace, name, request]);

  const label = estimateLabel(estimate, precision);
  const canRetry = estimate.status === 'paused' || estimate.status === 'unavailable';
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
