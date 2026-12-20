import { setSeparateIdleCost, setUseExactCostPrecision } from '@core/settings/appPreferences';
import { usePreference } from '@core/settings/usePreference';
import { usePreferenceToggle } from './sections/SettingsControls';

/**
 * The Cost Data settings that change how costs are shown. Settings → Cost Data
 * and the Cost views' toolbars both change them here.
 */
export function useCostDisplaySettings() {
  const separateIdle = usePreference('separateIdleCost');
  const exact = usePreference('useExactCostPrecision');
  const changeSeparateIdle = usePreferenceToggle({
    action: 'setSeparateIdleCost',
    valueKey: 'separate',
    persist: setSeparateIdleCost,
  });
  const changeExact = usePreferenceToggle({
    action: 'setUseExactCostPrecision',
    valueKey: 'exact',
    persist: setUseExactCostPrecision,
  });
  return { separateIdle, exact, changeSeparateIdle, changeExact };
}
