import { describe, expect, it } from 'vitest';
import { partialDataFromIssues } from './partialData';

const issue = (kind: string, summary: string, message: string) => ({ kind, summary, message });

describe('partialDataFromIssues', () => {
  it('reports nothing for a complete table', () => {
    expect(partialDataFromIssues(undefined)).toBeUndefined();
    expect(partialDataFromIssues([])).toBeUndefined();
  });

  // One namespace missing from every kind in a table is one gap to the reader.
  it('counts a gap shared by several kinds once and keeps every reason', () => {
    expect(
      partialDataFromIssues([
        issue('Pod', '1 of 3 namespaces not shown', 'Pods denied'),
        issue('Job', '1 of 3 namespaces not shown', 'Jobs denied'),
      ])
    ).toEqual({ summary: '1 of 3 namespaces not shown', reasons: ['Pods denied', 'Jobs denied'] });
  });

  it('says how many further gaps the short text leaves out', () => {
    expect(
      partialDataFromIssues([
        issue('CronJob', 'CronJobs not shown', 'CronJobs denied'),
        issue('Job', 'Jobs still loading', 'Jobs pending'),
        issue('Pod', 'Pods still loading', 'Pods pending'),
      ])
    ).toEqual({
      summary: 'CronJobs not shown +2 more',
      reasons: ['CronJobs denied', 'Jobs pending', 'Pods pending'],
    });
  });
});
