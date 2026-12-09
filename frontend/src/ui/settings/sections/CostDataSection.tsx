import { setSeparateIdleCost, setUseExactCostPrecision } from '@core/settings/appPreferences';
import { usePreference } from '@core/settings/usePreference';
import ToggleSwitch from '@shared/components/ToggleSwitch';
import { useId } from 'react';
import { CostProviders } from './CostProviders';
import { SettingRow, usePreferenceToggle } from './SettingsControls';

export default function CostDataSection() {
  const elementIdPrefix = useId();
  const useExactPrecision = usePreference('useExactCostPrecision');
  const separateIdle = usePreference('separateIdleCost');
  const handleExactPrecisionToggle = usePreferenceToggle({
    action: 'setUseExactCostPrecision',
    valueKey: 'exact',
    persist: setUseExactCostPrecision,
  });
  const handleSeparateIdleToggle = usePreferenceToggle({
    action: 'setSeparateIdleCost',
    valueKey: 'separate',
    persist: setSeparateIdleCost,
  });
  return (
    <div className="settings-panel">
      <h2 className="settings-panel-title">Cost Data</h2>
      <SettingRow
        title="Separate idle costs"
        help={
          <>
            How the node price is divided among its pods. Idle cost is the part of a node that no
            pod requested.
            <ul className="settings-help-list">
              <li>
                Off (the default) splits the entire node price by the CPU and memory its pods
                request, so each node&apos;s idle cost is shared among its pods. This is useful for
                determining chargeback for pods based on the total cost to provision the node.
              </li>
              <li>
                On charges pods only for the part of the node they request, and shows the rest as
                idle. This is useful for finding waste or overhead.
              </li>
            </ul>
          </>
        }
      >
        <ToggleSwitch
          id={`${elementIdPrefix}-separate-idle-cost`}
          checked={separateIdle}
          onChange={handleSeparateIdleToggle}
          ariaLabel="Separate idle costs"
        />
      </SettingRow>
      <SettingRow
        title="Use exact precision"
        help="Show costs with up to six decimal places of precision instead of rounding."
      >
        <ToggleSwitch
          id={`${elementIdPrefix}-exact-cost-precision`}
          checked={useExactPrecision}
          onChange={handleExactPrecisionToggle}
          ariaLabel="Use exact precision"
        />
      </SettingRow>
      <CostProviders />
    </div>
  );
}
