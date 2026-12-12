/**
 * frontend/src/shared/bestPractices/BestPracticeFindingCards.tsx
 *
 * One object's Best Practices checks as cards, shared by its Details section
 * and its open row in the Best Practices table. Each card names the check, its
 * severity and category, and its cause (where it fails; both places already
 * name the object); it opens to say its risk and how to fix it. The guidance
 * and severity come from the backend check registry through the generated
 * table, keyed by check ID.
 * Restricted policy requirements are not findings, so they carry no severity.
 */

import { OperatorFields } from '@modules/object-panel/components/ObjectPanel/Details/Overview/shared/OperatorOverview';
import { ChevronRightIcon } from '@shared/components/icons/SharedIcons';
import { StatusChip, type StatusChipVariant } from '@shared/components/StatusChip';
import Tooltip from '@shared/components/Tooltip';
import { withStableListKeys } from '@shared/utils/stableListKeys';
import { useId, useState } from 'react';
import type { BestPracticeCause } from '@/core/refresh/types';
import {
  BEST_PRACTICE_CATEGORY_LABELS,
  BEST_PRACTICE_CHECKS,
  type BestPracticeCheckDefinition,
  type BestPracticeSeverity,
} from './bestPracticeChecks.generated';
// The Details tab loads lazily, so the table's row detail brings its label/value styles itself.
import '@modules/object-panel/components/ObjectPanel/Details/DetailsTab.css';
import '@modules/object-panel/components/ObjectPanel/Details/Overview/shared/OverviewBlocks.css';
import '@modules/object-panel/components/ObjectPanel/Details/Overview/shared/OperatorOverview.css';
import './BestPracticeFindingCards.css';

const SEVERITY_CHIPS: Record<BestPracticeSeverity, { variant: StatusChipVariant; label: string }> =
  {
    high: { variant: 'unhealthy', label: 'High' },
    medium: { variant: 'warning', label: 'Medium' },
    low: { variant: 'info', label: 'Low' },
  };

// What the Restricted list is, as bestpractices.Standard.RestrictedGap builds it.
const RESTRICTED_HELP =
  'Restricted is the strictest Pod Security level. This namespace doesn’t require it, so these ' +
  'aren’t findings. They show what else this object would need to change to meet it.';

function FixSteps({ steps }: Readonly<{ steps: readonly string[] }>) {
  if (steps.length === 1) {
    return <span>{steps[0]}</span>;
  }
  return (
    <ol className="best-practice-card__steps">
      {steps.map((step) => (
        <li key={step}>{step}</li>
      ))}
    </ol>
  );
}

function Fix({ check }: Readonly<{ check: BestPracticeCheckDefinition }>) {
  return (
    <>
      <FixSteps steps={check.fix} />
      {check.example ? <pre className="best-practice-card__example">{check.example}</pre> : null}
    </>
  );
}

// The card's border style: its severity's colour, or dashed for a Restricted gap.
function cardModifier(check: BestPracticeCheckDefinition | undefined, restricted: boolean) {
  if (restricted) {
    return 'best-practice-card--restricted';
  }
  return check ? `best-practice-card--${check.severity}` : '';
}

// A finding's severity, or for a Restricted gap, which is not a finding, that.
function CardChip({
  check,
  restricted,
}: Readonly<{ check: BestPracticeCheckDefinition | undefined; restricted: boolean }>) {
  if (restricted) {
    return <StatusChip variant="info">Restricted</StatusChip>;
  }
  if (!check) {
    return null;
  }
  const severity = SEVERITY_CHIPS[check.severity];
  return <StatusChip variant={severity.variant}>{severity.label}</StatusChip>;
}

// Field values are built outside the fields list, as the Details sections'
// operatorLink and operatorDate values are.
const causeValue = (message: string) =>
  message ? <span className="best-practice-card__cause">{message}</span> : null;

const fixValue = (guidance: BestPracticeCheckDefinition | undefined) =>
  guidance ? <Fix check={guidance} /> : null;

// Where the check fails, shown open or closed, then, once opened, its risk
// and how to fix it: labels in one column, their text in the other, as the
// Details tab's fields are.
function CardBody({
  id,
  message,
  guidance,
}: Readonly<{ id: string; message: string; guidance: BestPracticeCheckDefinition | undefined }>) {
  return (
    <div id={id} className="best-practice-card__body">
      <OperatorFields
        fields={[
          ['Cause:', causeValue(message)],
          ['Risk:', guidance?.why],
          ['Fix:', fixValue(guidance)],
        ]}
      />
    </div>
  );
}

function FindingCard({
  cause,
  restricted,
}: Readonly<{ cause: BestPracticeCause; restricted: boolean }>) {
  const [open, setOpen] = useState(false);
  const bodyId = useId();
  const check = BEST_PRACTICE_CHECKS[cause.type];
  const guidance = open ? check : undefined;
  const showBody = Boolean(cause.message) || guidance !== undefined;
  return (
    <div className={`overview-card best-practice-card ${cardModifier(check, restricted)}`.trim()}>
      <button
        type="button"
        className="overview-card-header best-practice-card__heading"
        aria-expanded={open}
        aria-controls={showBody ? bodyId : undefined}
        onClick={() => setOpen((current) => !current)}
      >
        <ChevronRightIcon width={14} height={14} className="best-practice-card__chevron" />
        <span className="overview-card-title">{cause.label}</span>
        <span className="best-practice-card__chips">
          <CardChip check={check} restricted={restricted} />
          <StatusChip variant="neutral">
            {BEST_PRACTICE_CATEGORY_LABELS[cause.category] ?? cause.category}
          </StatusChip>
        </span>
      </button>
      {showBody ? <CardBody id={bodyId} message={cause.message} guidance={guidance} /> : null}
    </div>
  );
}

function CardList({
  causes,
  restricted = false,
}: Readonly<{ causes: readonly BestPracticeCause[]; restricted?: boolean }>) {
  return withStableListKeys([...causes], (cause) => cause.type).map(({ key, value: cause }) => (
    <FindingCard key={key} cause={cause} restricted={restricted} />
  ));
}

export default function BestPracticeFindingCards({
  findings,
  restricted = [],
}: Readonly<{
  findings: readonly BestPracticeCause[];
  /** Checks it would also need to pass to meet Restricted. */
  restricted?: readonly BestPracticeCause[];
}>) {
  return (
    <div className="overview-card-list best-practice-cards">
      <CardList causes={findings} />
      {restricted.length > 0 && (
        <section className="overview-card-list" aria-label="Restricted policy requirements">
          <h3 className="metadata-label best-practice-cards__subhead">
            <span>Restricted policy requirements</span>
            <Tooltip
              content={RESTRICTED_HELP}
              triggerLabel="Restricted policy requirements information"
              maxWidth={320}
            />
          </h3>
          <CardList causes={restricted} restricted />
        </section>
      )}
    </div>
  );
}
