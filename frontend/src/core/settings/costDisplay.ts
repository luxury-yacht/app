import { backend } from '@core/backend-api/models';
import { assertNever } from '@shared/utils/assertNever';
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

/** Says what the operator can fix when AWS pricing failed; the log keeps AWS's detail. */
export function describePricingIssue(issue: backend.CostPricingIssue | undefined): string {
  const Issue = backend.CostPricingIssue;
  switch (issue) {
    case Issue.CostPricingIssueCredentials:
      return "AWS could not use the provider's credentials. Check the provider in Settings → Cost Data.";
    case Issue.CostPricingIssueAccessDenied:
      return 'The AWS provider is not allowed to call pricing:GetProducts.';
    case Issue.CostPricingIssueRateMissing:
      return 'AWS returned no usable on-demand rate for some capacity.';
    case Issue.CostPricingIssueRequestFailed:
    case Issue.$zero:
    case undefined:
      return 'The AWS pricing request failed. Details are in the application logs.';
    default:
      return assertNever(issue, 'pricing issue');
  }
}
