import type { CostDisplayPrecision } from './appPreferences';

const usd = {
  rounded: new Intl.NumberFormat('en-US', {
    style: 'currency',
    currency: 'USD',
    maximumFractionDigits: 2,
  }),
  exact: new Intl.NumberFormat('en-US', {
    style: 'currency',
    currency: 'USD',
    maximumFractionDigits: 6,
  }),
};

export const formatCostUSD = (amount: number, precision: CostDisplayPrecision): string =>
  usd[precision].format(amount);
