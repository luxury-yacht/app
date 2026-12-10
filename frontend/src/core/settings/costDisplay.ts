import { backend } from '@core/backend-api/models';
import { assertNever } from '@shared/utils/assertNever';

const roundedUSD = new Intl.NumberFormat('en-US', {
  style: 'currency',
  currency: 'USD',
  maximumFractionDigits: 2,
});
const exactUSD = new Intl.NumberFormat('en-US', {
  style: 'currency',
  currency: 'USD',
  maximumFractionDigits: 6,
});

/** Formats in cents, or to six decimal places when exact precision is on. */
export const formatCostUSD = (amount: number, exact: boolean): string =>
  (exact ? exactUSD : roundedUSD).format(amount);

/**
 * Says what the operator can fix when pricing failed; the log keeps the cloud's
 * detail. Reports do not say which cloud failed, so the text covers both clouds
 * whose providers sign in: AWS and GCP.
 */
export function describePricingIssue(issue: backend.CostPricingIssue | undefined): string {
  const Issue = backend.CostPricingIssue;
  switch (issue) {
    case Issue.CostPricingIssueCredentials:
      return "The provider's credentials could not be used. Check the provider in Settings → Cost Data.";
    case Issue.CostPricingIssueAccessDenied:
      return 'The provider is not allowed to read prices. AWS needs pricing:GetProducts, and ec2:DescribeSpotPriceHistory for Spot nodes; a GCP API key needs the Cloud Billing API enabled in its project.';
    case Issue.CostPricingIssueRateMissing:
      return 'The price list had no usable rate for some capacity.';
    case Issue.CostPricingIssueRequestFailed:
    case Issue.$zero:
    case undefined:
      return 'The pricing request failed. Details are in the application logs.';
    default:
      return assertNever(issue, 'pricing issue');
  }
}
