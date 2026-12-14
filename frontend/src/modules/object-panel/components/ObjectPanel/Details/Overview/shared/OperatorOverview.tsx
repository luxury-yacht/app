import type { OperatorCondition, OperatorLabelSelector, ResourceLink } from '@core/refresh/types';
import { ObjectPanelLink } from '@shared/components/ObjectPanelLink';
import { StatusChip } from '@shared/components/StatusChip';
import { backendStatusChipVariant } from '@shared/utils/backendStatusPresentation';
import { resourceLinkToObjectReference } from '@shared/utils/resourceLinkIdentity';
import { withStableListKeys } from '@shared/utils/stableListKeys';
import type { ReactNode } from 'react';
import { formatFullDate } from '@/utils/ageFormatter';
import { ConditionChips } from './ConditionChips';
import { type LabelSelectorTermsSource, labelSelectorTerms } from './labelSelector';
import { OverviewItem } from './OverviewItem';
import './OverviewBlocks.css';
import './OperatorOverview.css';

export function OperatorSection({
  title,
  children,
}: Readonly<{ title: string; children: ReactNode }>) {
  return (
    <section className="operator-section" aria-label={title}>
      <h3 className="metadata-label">{title}</h3>
      {children}
    </section>
  );
}

// One of an add-on family's own sections in the Details tab (Details/FamilySections): its own
// box and title, like the tab's other sections. OperatorSection divides one Overview instead.
export function FamilyDetailsSection({
  title,
  titleAction,
  children,
}: Readonly<{ title: string; titleAction?: ReactNode; children: ReactNode }>) {
  return (
    <section className="object-panel-section" aria-label={title}>
      <div className="object-panel-section-title family-section-title">
        {title}
        {titleAction}
      </div>
      <div className="operator-overview">{children}</div>
    </section>
  );
}

export function OperatorFields({
  fields,
}: Readonly<{ fields: readonly (readonly [string, ReactNode])[] }>) {
  const visible = fields.filter(
    ([, value]) => value !== '' && value !== undefined && value !== null
  );
  return visible.length ? (
    <div className="operator-fields">
      {visible.map(([label, value]) => (
        <OverviewItem key={label} label={label} value={value} />
      ))}
    </div>
  ) : null;
}

export function OperatorCard({
  title,
  lead,
  meta,
  tag,
  children,
}: Readonly<{
  /** Optional when the lead alone names the card. */
  title?: ReactNode;
  /** Shown before the title, such as a chip naming what the card is. */
  lead?: ReactNode;
  meta?: string;
  tag?: string;
  children?: ReactNode;
}>) {
  return (
    <div className="overview-card">
      <div className="overview-card-header">
        {lead}
        {title !== undefined && <h4 className="overview-card-title">{title}</h4>}
        {!!meta && <span className="overview-card-meta">{meta}</span>}
        {!!tag && <span className="overview-card-tag">{tag}</span>}
      </div>
      {children}
    </div>
  );
}

export function OperatorList({ values }: Readonly<{ values: readonly string[] }>) {
  return (
    <div className="overview-ref-list">
      {withStableListKeys([...values], (value) => value).map(({ key, value }) => (
        <span key={key} className="overview-ref-item">
          {value}
        </span>
      ))}
    </div>
  );
}

export const operatorListValue = (values?: readonly string[]) =>
  values?.length ? <OperatorList values={values} /> : undefined;

export function OperatorValues({
  label,
  values,
}: Readonly<{ label: string; values?: readonly string[] }>) {
  return values?.length ? (
    <div className="overview-stacked">
      <div className="operator-subtitle">{label}</div>
      <OperatorList values={values} />
    </div>
  ) : null;
}

export function OperatorMessage({ label, text }: Readonly<{ label: string; text?: string }>) {
  return text ? (
    <div className="overview-stacked">
      <div className="operator-subtitle">{label}</div>
      <p className="operator-message">{text}</p>
    </div>
  ) : null;
}

export function operatorLink(link?: ResourceLink) {
  if (!link) {
    return undefined;
  }
  const reference = resourceLinkToObjectReference(link);
  const name = link.ref?.name ?? link.display?.name;
  return reference ? <ObjectPanelLink objectRef={reference}>{name}</ObjectPanelLink> : name;
}

export function OperatorStatus({
  status,
  presentation,
  conditions,
}: Readonly<{ status?: string; presentation?: string; conditions?: OperatorCondition[] }>) {
  return (
    <OperatorFields
      fields={[
        [
          'Status',
          status ? (
            <StatusChip key="status" variant={backendStatusChipVariant(presentation)}>
              {status}
            </StatusChip>
          ) : undefined,
        ],
        [
          'Conditions',
          conditions?.length ? (
            <ConditionChips
              key="conditions"
              conditions={conditions}
              variant={(condition) => backendStatusChipVariant(condition.presentation)}
            />
          ) : undefined,
        ],
      ]}
    />
  );
}

// A missing selector and an explicitly empty one mean different things in operator APIs, so
// each gets its own fallback wording.
export const operatorSelectorValues = (
  selector: LabelSelectorTermsSource | null | undefined,
  { absent = 'None', empty = 'All' }: { absent?: string; empty?: string } = {}
): string[] => {
  const values = labelSelectorTerms(selector);
  return values.length ? values : [selector ? empty : absent];
};

export function OperatorSelector({
  label,
  selector,
  absent,
  empty,
}: Readonly<{
  label: string;
  selector?: OperatorLabelSelector | null;
  absent?: string;
  empty?: string;
}>) {
  return (
    <OperatorValues label={label} values={operatorSelectorValues(selector, { absent, empty })} />
  );
}

export const operatorDate = (value?: string) => (value ? formatFullDate(value) : undefined);
export const operatorYesNo = (value: boolean) => (value ? 'Yes' : 'No');
export const operatorBoolean = (value?: boolean) =>
  value === undefined ? undefined : String(value);
export const operatorEntries = (values?: Record<string, string>) =>
  Object.entries(values ?? {}).map(([key, value]) => `${key}=${value}`);
