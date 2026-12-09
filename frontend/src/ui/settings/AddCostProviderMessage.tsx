import { SettingsSectionLink } from './SettingsSectionLink';

/** Shown where costs need a provider that does not exist yet. */
export function AddCostProviderMessage() {
  return (
    <>
      Add an AWS provider in{' '}
      <SettingsSectionLink section="cost-data">Settings → Cost Data</SettingsSectionLink>.
    </>
  );
}
