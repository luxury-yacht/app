/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/BestPracticesSection.tsx
 *
 * A pod or workload's Best Practices checks, as the backend joined them for the
 * Best Practices view (backend/refresh/snapshot/cluster_best_practices.go
 * JoinObjectBestPractices): the checks it fails at its namespace's level, then
 * what it would also need to meet Restricted, as the cards its table row shows.
 * The Restricted gaps are not findings, so they can't be ignored.
 */

import BestPracticeFindingCards from '@shared/bestPractices/BestPracticeFindingCards';
import type { ObjectBestPractices } from '@/core/refresh/types.generated';

import { FamilyDetailsSection } from './Overview/shared/OperatorOverview';

interface SectionProps {
  bestPractices: ObjectBestPractices;
  /** The object's kind and name, which each card names. */
  kind: string;
  name: string;
}

function SectionBody({ bestPractices, kind, name }: Readonly<SectionProps>) {
  if (bestPractices.delegated) {
    return (
      <p className="operator-message operator-secondary">
        Checked on the pod template of the workload that created it.
      </p>
    );
  }
  const findings = bestPractices.findings ?? [];
  const restricted = bestPractices.restricted ?? [];
  return (
    <>
      {findings.length === 0 && (
        <p className="operator-message operator-secondary">Passes every check.</p>
      )}
      {(findings.length > 0 || restricted.length > 0) && (
        <BestPracticeFindingCards
          subject={{ kind, name }}
          findings={findings}
          restricted={restricted}
        />
      )}
    </>
  );
}

const BestPracticesSection = (props: Readonly<SectionProps>) => (
  <FamilyDetailsSection title="Best Practices">
    {(props.bestPractices.issues ?? []).map((issue) => (
      <p key={issue.kind} className="operator-message operator-secondary">
        {`${issue.kind}: ${issue.message}`}
      </p>
    ))}
    <SectionBody {...props} />
  </FamilyDetailsSection>
);

export default BestPracticesSection;
