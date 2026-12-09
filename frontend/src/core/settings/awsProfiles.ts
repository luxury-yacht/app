import {
  AddAWSAccessKeyProfile,
  AddAWSProfile,
  RemoveAWSProfile,
  SetClusterAWSProfile,
  UnassignAWSProfile,
} from '@core/backend-api';
import type { backend } from '@core/backend-api/models';
import { emitBroadcastEvent, onBroadcastEvent } from '@core/desktop-runtime';
import { reportOperationalError } from '@/utils/errorHandler';

async function broadcastAWSProvidersChanged(clusterId = ''): Promise<void> {
  try {
    await emitBroadcastEvent('settings:aws-providers-changed', clusterId);
  } catch (error) {
    reportOperationalError(error, { source: 'Cost Data', action: 'broadcast-aws-provider-change' });
  }
}

export const onAWSProvidersChanged = (
  clusterId: string,
  reload: (affectedClusterId: string) => void
): (() => void) =>
  onBroadcastEvent('settings:aws-providers-changed', (affectedClusterId) => {
    if (!clusterId || !affectedClusterId || clusterId === affectedClusterId) {
      reload(affectedClusterId);
    }
  });

export async function addAWSProfile(name: string): Promise<void> {
  await AddAWSProfile(name);
  await broadcastAWSProvidersChanged();
}

export async function addAWSAccessKeyProfile(key: backend.AWSAccessKey): Promise<void> {
  await AddAWSAccessKeyProfile(key);
  await broadcastAWSProvidersChanged();
}

export async function removeAWSProfile(name: string): Promise<void> {
  await RemoveAWSProfile(name);
  await broadcastAWSProvidersChanged();
}

export async function setClusterAWSProfile(clusterId: string, name: string): Promise<void> {
  await SetClusterAWSProfile(clusterId, name);
  await broadcastAWSProvidersChanged(clusterId);
}

/** Returns every cluster assigned to the provider to Automatic. */
export async function unassignAWSProfile(name: string): Promise<void> {
  await UnassignAWSProfile(name);
  await broadcastAWSProvidersChanged();
}
