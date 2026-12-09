import { readAWSProfileSettings, requestAppState } from '@core/app-state-access';
import type { backend } from '@core/backend-api/models';
import { setUseExactCostPrecision } from '@core/settings/appPreferences';
import {
  onAWSProvidersChanged,
  removeAWSProfile,
  setClusterAWSProfile,
  unassignAWSProfile,
} from '@core/settings/awsProfiles';
import { usePreference } from '@core/settings/usePreference';
import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { Dropdown } from '@shared/components/dropdowns/Dropdown';
import { ErrorSurface } from '@shared/components/errors/ErrorSurface';
import { useCallback, useEffect, useId, useState } from 'react';
import { AddAWSProvider } from './AddAWSProvider';
import ToggleSwitch from '@/shared/components/ToggleSwitch';
import { SettingRow, usePreferenceToggle } from './SettingsControls';

const assignedClusters = (profile: backend.AWSProfileEntry): string[] =>
  profile.assignedClusterIds ?? [];

// Names every assigned cluster, including ones whose context no longer exists.
const describeAWSProfile = (profile: backend.AWSProfileEntry): string =>
  [
    profile.accessKey ? 'Access key' : 'AWS profile',
    assignedClusters(profile).length ? `Assigned to ${assignedClusters(profile).join(', ')}` : '',
  ]
    .filter(Boolean)
    .join(' · ');

function useAWSProfiles(clusterId: string) {
  const [generation, setGeneration] = useState(0);
  const [loaded, setLoaded] = useState<{
    generation: number;
    settings: backend.AWSProfileSettings;
  } | null>(null);
  const [readFailure, setReadFailure] = useState<{ error: unknown } | null>(null);
  const reload = useCallback(() => setGeneration((value) => value + 1), []);

  useEffect(() => onAWSProvidersChanged('', reload), [reload]);
  useEffect(() => {
    let current = true;
    setReadFailure(null);
    requestAppState({
      resource: 'aws-profile-settings',
      scope: clusterId,
      read: () => readAWSProfileSettings(clusterId),
    })
      .then((settings) => {
        if (current) {
          setLoaded({ generation, settings });
        }
      })
      .catch((error: unknown) => {
        if (current) {
          setReadFailure({ error });
        }
      });
    return () => {
      current = false;
    };
  }, [clusterId, generation]);

  return {
    settings: loaded?.settings,
    current: loaded?.generation === generation,
    readFailure,
    reload,
  };
}

function AWSProfiles({ clusterId, clusterName }: { clusterId: string; clusterName: string }) {
  const { settings, current, readFailure, reload } = useAWSProfiles(clusterId);
  const [saving, setSaving] = useState(false);
  const [saveFailure, setSaveFailure] = useState<{ error: unknown } | null>(null);
  const disabled = !current || saving;
  const profiles = settings?.profiles ?? [];

  const save = async (change: () => Promise<void>) => {
    setSaving(true);
    setSaveFailure(null);
    try {
      await change();
      reload();
    } catch (error) {
      setSaveFailure({ error });
    } finally {
      setSaving(false);
    }
  };

  const firstName = profiles[0]?.name;
  const options = [
    { value: '', label: firstName ? `Automatic · ${firstName}` : 'Automatic' },
    ...profiles.map(({ name }) => ({ value: name, label: name })),
  ];

  return (
    <>
      <AddAWSProvider disabled={disabled} profiles={profiles} save={save} />
      {profiles.map((profile) => (
        <SettingRow key={profile.name} title={profile.name} help={describeAWSProfile(profile)}>
          {assignedClusters(profile).length ? (
            <button
              type="button"
              className="button generic"
              aria-label={`Unassign AWS provider ${profile.name}`}
              disabled={disabled}
              onClick={() => void save(() => unassignAWSProfile(profile.name))}
            >
              Unassign
            </button>
          ) : null}
          <button
            type="button"
            className="button generic"
            aria-label={`Remove AWS provider ${profile.name}`}
            disabled={disabled || assignedClusters(profile).length > 0}
            onClick={() => void save(() => removeAWSProfile(profile.name))}
          >
            Remove
          </button>
        </SettingRow>
      ))}
      {clusterId ? (
        <SettingRow
          title="Cluster AWS provider"
          help={`Choose a provider for ${clusterName}. Automatic uses the first saved provider.`}
        >
          <Dropdown
            ariaLabel="Cluster AWS provider"
            options={options}
            value={settings?.assignedProfile ?? ''}
            disabled={disabled || profiles.length === 0}
            onChange={(value) => {
              if (typeof value === 'string' && value !== settings?.assignedProfile) {
                void save(() => setClusterAWSProfile(clusterId, value));
              }
            }}
          />
        </SettingRow>
      ) : (
        <p>Open a cluster to assign its AWS provider.</p>
      )}
      {readFailure ? (
        <div role="alert">
          <ErrorSurface
            kind="operational"
            error={readFailure.error}
            customMessage="Could not load AWS providers."
          />
          <button className="button generic" type="button" onClick={reload}>
            Retry
          </button>
        </div>
      ) : null}
      {saveFailure ? (
        <p role="alert">
          <ErrorSurface
            kind="operational"
            error={saveFailure.error}
            customMessage="Could not update AWS providers."
          />
        </p>
      ) : null}
    </>
  );
}

export default function CostDataSection() {
  const { selectedClusterId, selectedClusterName } = useKubeconfig();
  const elementIdPrefix = useId();
  const useExactPrecision = usePreference('useExactCostPrecision');
  const handleExactPrecisionToggle = usePreferenceToggle({
    action: 'setUseExactCostPrecision',
    valueKey: 'exact',
    persist: setUseExactCostPrecision,
  });
  return (
    <div className="settings-panel">
      <h2 className="settings-panel-title">Cost Data</h2>
      <SettingRow
        title="Use exact precision"
        help="Show costs to six decimal places instead of rounding to cents."
      >
        <ToggleSwitch
          id={`${elementIdPrefix}-exact-cost-precision`}
          checked={useExactPrecision}
          onChange={handleExactPrecisionToggle}
          ariaLabel="Use exact precision"
        />
      </SettingRow>
      <AWSProfiles
        key={selectedClusterId}
        clusterId={selectedClusterId}
        clusterName={selectedClusterName || selectedClusterId}
      />
    </div>
  );
}
