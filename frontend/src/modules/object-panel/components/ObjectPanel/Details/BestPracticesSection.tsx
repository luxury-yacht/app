/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/BestPracticesSection.tsx
 *
 * A pod or workload's Best Practices checks, as the backend joined them for the
 * Best Practices view (backend/refresh/snapshot/cluster_best_practices.go
 * JoinObjectBestPractices): the checks it fails at its namespace's level, then
 * what it would also need to meet Restricted. Those are not findings, so they
 * can't be ignored.
 */

import { withStableListKeys } from '@shared/utils/stableListKeys';
import type { BestPracticeCause, ObjectBestPractices } from '@/core/refresh/types.generated';
import { FamilyDetailsSection, OperatorSection } from './Overview/shared/OperatorOverview';

// Each check's label, with where it fails beneath when the check says.
function CheckList({ causes }: Readonly<{ causes: readonly BestPracticeCause[] }>) {
  return withStableListKeys([...causes], (cause) => cause.type).map(({ key, value: cause }) => (
    <div key={key} className="overview-stacked">
      <div className="operator-subtitle best-practice-check-label">{cause.label}</div>
      {cause.message ? <p className="operator-message">{cause.message}</p> : null}
    </div>
  ));
}

function FindingsSummary({ bestPractices }: Readonly<{ bestPractices: ObjectBestPractices }>) {
  if (bestPractices.delegated) {
    return (
      <p className="operator-message operator-secondary">
        Checked on the pod template of the workload that created it.
      </p>
    );
  }
  const findings = bestPractices.findings ?? [];
  if (findings.length === 0) {
    return <p className="operator-message operator-secondary">Passes every check.</p>;
  }
  return <CheckList causes={findings} />;
}

const BestPracticesSection = ({
  bestPractices,
}: Readonly<{ bestPractices: ObjectBestPractices }>) => {
  const restricted = bestPractices.restricted ?? [];
  return (
    <FamilyDetailsSection title="Best Practices">
      {(bestPractices.issues ?? []).map((issue) => (
        <p key={issue.kind} className="operator-message operator-secondary">
          {`${issue.kind}: ${issue.message}`}
        </p>
      ))}
      <FindingsSummary bestPractices={bestPractices} />
      {restricted.length > 0 && (
        <OperatorSection title="To meet Restricted">
          <CheckList causes={restricted} />
        </OperatorSection>
      )}
    </FamilyDetailsSection>
  );
};

export default BestPracticesSection;
