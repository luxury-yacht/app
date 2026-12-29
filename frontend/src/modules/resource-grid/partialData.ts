import type { GridTablePartialData } from '@shared/components/tables/GridTable.types';
import type { ResourceQueryIssue } from '@/core/refresh/types';

/**
 * What a table is missing, from the issues its backend query reported. Issues
 * that amount to the same gap share a summary, so it is shown once; every
 * message is kept as a reason.
 */
export function partialDataFromIssues(
  issues: ResourceQueryIssue[] | null | undefined
): GridTablePartialData | undefined {
  const [summary, ...others] = new Set(issues?.map((issue) => issue.summary));
  if (!issues || summary === undefined) {
    return undefined;
  }
  return {
    summary: others.length > 0 ? `${summary} +${others.length} more` : summary,
    reasons: [...new Set(issues.map((issue) => issue.message))],
  };
}
