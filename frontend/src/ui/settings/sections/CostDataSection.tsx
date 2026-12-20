import ToggleSwitch from '@shared/components/ToggleSwitch';
import { useId } from 'react';
import { useCostDisplaySettings } from '../useCostDisplaySettings';
import { CostProviders } from './CostProviders';
import { SettingRow } from './SettingsControls';

export default function CostDataSection() {
  const elementIdPrefix = useId();
  const { separateIdle, roundToTwoDecimals, changeSeparateIdle, changeRoundToTwoDecimals } =
    useCostDisplaySettings();
  return (
    <div className="settings-panel">
      <h2 className="settings-panel-title">Cost Data</h2>
      <div className="settings-panel-notice">
        ⚠️ Cost Data currently supports these cloud providers:
        <ul>
          <li>AWS (EKS)</li>
          <li>Azure (AKS)</li>
          <li>GCP (GKE standard only, Autopilot is not supported)</li>
        </ul>
      </div>

      <div className="settings-subgroup-label">Defaults</div>
      <hr className="settings-subgroup-divider" />

      <SettingRow
        title="Separate idle costs"
        help={
          <>
            When disabled, the total cost of a node is divided among its pods based on their
            resource allocation, and idle (unallocated) cost is included in this split. Enabling
            this option separates idle costs from pod costs.
          </>
        }
      >
        <ToggleSwitch
          id={`${elementIdPrefix}-separate-idle-cost`}
          checked={separateIdle}
          onChange={changeSeparateIdle}
          ariaLabel="Separate idle costs"
        />
      </SettingRow>
      <SettingRow
        title="Round to two decimal places"
        help="When disabled, costs are shown with up to six decimal places of precision."
      >
        <ToggleSwitch
          id={`${elementIdPrefix}-round-cost-two-decimals`}
          checked={roundToTwoDecimals}
          onChange={changeRoundToTwoDecimals}
          ariaLabel="Round to two decimal places"
        />
      </SettingRow>

      <div className="settings-subgroup-label">Authentication</div>
      <hr className="settings-subgroup-divider" />

      <CostProviders />
    </div>
  );
}
