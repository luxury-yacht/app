import ToggleSwitch from '@shared/components/ToggleSwitch';
import { useId } from 'react';
import { useCostDisplaySettings } from '../useCostDisplaySettings';
import { CostProviders } from './CostProviders';
import { SettingRow } from './SettingsControls';

export default function CostDataSection() {
  const elementIdPrefix = useId();
  const { separateIdle, exact, changeSeparateIdle, changeExact } = useCostDisplaySettings();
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
        title="Use exact precision"
        help="Show costs with up to six decimal places of precision instead of rounding."
      >
        <ToggleSwitch
          id={`${elementIdPrefix}-exact-cost-precision`}
          checked={exact}
          onChange={changeExact}
          ariaLabel="Use exact precision"
        />
      </SettingRow>

      <div className="settings-subgroup-label">Authentication</div>
      <hr className="settings-subgroup-divider" />

      <CostProviders />
    </div>
  );
}
