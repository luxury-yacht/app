import {
  type CostAllocation,
  setCostAllocation,
  setUseExactCostPrecision,
} from '@core/settings/appPreferences';
import { usePreference } from '@core/settings/usePreference';
import ToggleSwitch from '@shared/components/ToggleSwitch';
import { useId } from 'react';
import { CostProviders } from './CostProviders';
import { SettingRow, SettingsChoiceButtons, usePreferenceToggle } from './SettingsControls';

const COST_ALLOCATIONS = [
  { value: 'requests', label: 'Requests' },
  { value: 'capacity', label: 'Capacity' },
] as const satisfies ReadonlyArray<{ value: CostAllocation; label: string }>;

export default function CostDataSection() {
  const elementIdPrefix = useId();
  const useExactPrecision = usePreference('useExactCostPrecision');
  const allocation = usePreference('costAllocation');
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
        help="Show costs with up to six decimal places of precision instead of rounding."
      >
        <ToggleSwitch
          id={`${elementIdPrefix}-exact-cost-precision`}
          checked={useExactPrecision}
          onChange={handleExactPrecisionToggle}
          ariaLabel="Use exact precision"
        />
      </SettingRow>
      <SettingRow
        title="Allocation Algorithm"
        help={
          <>
            How the node price is divided among its pods.
            <ul className="settings-help-list">
              <li>
                Requests splits each node's whole price by the CPU and memory its pods request.
              </li>
              <li>
                Capacity charges pods for the share of the node they request and shows the rest as
                unallocated.
              </li>
            </ul>
          </>
        }
      >
        <SettingsChoiceButtons
          ariaLabel="Cost allocation"
          value={allocation}
          options={COST_ALLOCATIONS}
          onChange={setCostAllocation}
        />
      </SettingRow>
      <CostProviders />
    </div>
  );
}
