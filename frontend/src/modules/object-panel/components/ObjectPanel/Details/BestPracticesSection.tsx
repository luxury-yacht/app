/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/BestPracticesSection.tsx
 *
 * A pod or workload's Best Practices checks, as the backend joined them for the
 * Best Practices view (backend/refresh/snapshot/cluster_best_practices.go
 * JoinObjectBestPractices): the checks it fails at its namespace's level, then
 * what it would also need to meet Restricted, as the cards its table row shows.
 * The Restricted gaps are not findings, so they can't be ignored. It says the
 * object passes only when every check ran and no ignore rule hid a finding.
 */

import BestPracticeFindingCards from '@shared/bestPractices/BestPracticeFindingCards';
import type { ObjectBestPractices } from '@/core/refresh/types.generated';
import { FamilyDetailsSection } from './Overview/shared/OperatorOverview';

interface SectionProps {
  bestPractices: ObjectBestPractices;
}

// noFindingsMessage says what an object with no findings left means: a pass
// only when every check ran on it and no ignore rule hid one.
function noFindingsMessage({ ignored = 0, issues }: ObjectBestPractices): string {
  if (ignored > 0) {
    return `No active findings. ${ignored} ignored.`;
  }
  return (issues ?? []).length > 0 ? 'No active findings.' : 'Passes every check.';
}

function SectionBody({ bestPractices }: Readonly<SectionProps>) {
  if (bestPractices.delegated) {
    return (
      <p className="operator-message operator-secondary">
        A controller manages this object, so it is skipped. Best Practices checks Pod templates on
        supported workloads.
      </p>
    );
  }
  const findings = bestPractices.findings ?? [];
  const restricted = bestPractices.restricted ?? [];
  return (
    <>
      {findings.length === 0 && (
        <p className="operator-message operator-secondary">{noFindingsMessage(bestPractices)}</p>
      )}
      {(findings.length > 0 || restricted.length > 0) && (
        <BestPracticeFindingCards findings={findings} restricted={restricted} />
      )}
    </>
  );
}

const BestPracticesSection = ({ bestPractices }: Readonly<SectionProps>) => (
  <FamilyDetailsSection title="Best Practices">
    {(bestPractices.issues ?? []).map((issue) => (
      <p key={issue.kind} className="operator-message operator-secondary">
        {`${issue.kind}: ${issue.message}`}
      </p>
    ))}
    <SectionBody bestPractices={bestPractices} />
  </FamilyDetailsSection>
);

export default BestPracticesSection;
