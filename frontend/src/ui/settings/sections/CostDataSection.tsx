import { setUseExactCostPrecision } from '@core/settings/appPreferences';
import { usePreference } from '@core/settings/usePreference';
import ToggleSwitch from '@shared/components/ToggleSwitch';
import { useId } from 'react';
import { CostProviders } from './CostProviders';
import { SettingRow, usePreferenceToggle } from './SettingsControls';

export default function CostDataSection() {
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
      <CostProviders />
    </div>
  );
}
