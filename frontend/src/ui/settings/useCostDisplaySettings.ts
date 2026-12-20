import { setSeparateIdleCost, setUseExactCostPrecision } from '@core/settings/appPreferences';
import { usePreference } from '@core/settings/usePreference';
import { useCallback } from 'react';
import { usePreferenceToggle } from './sections/SettingsControls';

/**
 * The Cost Data settings that change how costs are shown. Settings → Cost Data
 * and the Cost views' toolbars both change them here.
 *
 * Both controls show precision as "Round to two decimal places", on while the
 * stored useExactCostPrecision preference is off, so they always agree.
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
  const changeRoundToTwoDecimals = useCallback(
    (round: boolean) => changeExact(!round),
    [changeExact]
  );
  return {
    separateIdle,
    exact,
    roundToTwoDecimals: !exact,
    changeSeparateIdle,
    changeRoundToTwoDecimals,
  };
}
