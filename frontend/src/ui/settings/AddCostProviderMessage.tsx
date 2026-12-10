import { SettingsSectionLink } from './SettingsSectionLink';

/** Shown where costs need a provider that does not exist yet. */
export function AddCostProviderMessage() {
  return (
    <>
      Add a provider for this cluster's cloud in{' '}
      <SettingsSectionLink section="cost-data">Settings → Cost Data</SettingsSectionLink>.
    </>
  );
}
