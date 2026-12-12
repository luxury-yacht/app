/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/Overview/FluxSections.tsx
 *
 * The Overview rows of Flux's deployers (Kustomization, HelmRelease) and sources: whether Flux
 * reconciles the object, what it applied or fetched, and the objects it reads from. References
 * open their objects; a commit or digest in a revision shortens as git does, the full revision
 * on hover.
 */

import { StatusChip } from '@shared/components/StatusChip';
import Tooltip from '@shared/components/Tooltip';
import { backendStatusChipVariant } from '@shared/utils/backendStatusPresentation';
import { shortRevision } from '@shared/utils/shortRevision';
import { withStableListKeys } from '@shared/utils/stableListKeys';
import type { ReactNode } from 'react';
import type {
  FluxFacts,
  FluxHelmReleaseFacts,
  FluxKustomizationFacts,
  FluxReconcileState,
  FluxRelease,
  FluxSourceFacts,
  FluxSourceRef,
  ResourceLink,
} from '@/core/refresh/types';
import { ManagedResourceGroups, ManagedResourceName } from './shared/ManagedResourceGroups';
import {
  FamilyDetailsSection,
  OperatorFields as Fields,
  operatorDate,
  operatorLink,
  operatorYesNo,
} from './shared/OperatorOverview';

function Revision({ revision }: Readonly<{ revision?: string }>) {
  if (!revision) {
    return null;
  }
  const short = shortRevision(revision);
  return short === revision ? (
    <span className="overview-value-mono">{revision}</span>
  ) : (
    <Tooltip content={revision} triggerLabel={revision}>
      <span className="overview-value-mono">{short}</span>
    </Tooltip>
  );
}

const revisionValue = (revision?: string) =>
  revision ? <Revision key="revision" revision={revision} /> : undefined;

const linksValue = (links?: ResourceLink[]): ReactNode | undefined =>
  links?.length ? (
    <span key="links" className="operator-link-list">
      {withStableListKeys(links, (link) => link.ref?.name ?? link.display?.name ?? '').map(
        ({ key, value }, index) => (
          <span key={key}>
            {index > 0 && ', '}
            {operatorLink(value)}
          </span>
        )
      )}
    </span>
  ) : undefined;

const count = (value?: number) => (value ? String(value) : undefined);

// Whether Flux reconciles the object: green while active, informational while suspended, as in
// the Flux table's Reconcile column; nothing for an object Flux keeps no reconciler for.
const reconcileValue = (reconcile?: FluxReconcileState) =>
  reconcile ? (
    <StatusChip
      key="reconcile"
      variant={reconcile === 'Suspended' ? 'info' : backendStatusChipVariant('ready')}
    >
      {reconcile}
    </StatusChip>
  ) : undefined;

export function FluxStatus({
  facts,
  status,
  presentation,
}: Readonly<{ facts: FluxFacts; status?: string; presentation?: string }>) {
  return (
    <Fields
      fields={[
        [
          'Status',
          status ? (
            <StatusChip key="status" variant={backendStatusChipVariant(presentation)}>
              {status}
            </StatusChip>
          ) : undefined,
        ],
        ['Reconcile', reconcileValue(facts.reconcile)],
        ['Interval', facts.interval],
      ]}
    />
  );
}

export function FluxKustomization({
  facts,
  revision,
}: Readonly<{ facts: FluxKustomizationFacts; revision?: string }>) {
  const attempted =
    facts.lastAttemptedRevision && facts.lastAttemptedRevision !== revision
      ? facts.lastAttemptedRevision
      : undefined;
  return (
    <Fields
      fields={[
        ['Source', operatorLink(facts.source)],
        ['Path', facts.path],
        ['Target Namespace', facts.targetNamespace],
        ['Target Cluster', facts.remote ? 'Remote (kubeConfig)' : undefined],
        ['Prune', operatorYesNo(facts.prune)],
        ['Service Account', facts.serviceAccountName],
        ['Depends On', linksValue(facts.dependsOn)],
        ['Applied Revision', revisionValue(revision)],
        ['Attempted Revision', revisionValue(attempted)],
      ]}
    />
  );
}

// The newest Helm release: its status chip, revision number and chart version on one line.
const releaseValue = (release?: FluxRelease) =>
  release ? (
    <span key="release" className="operator-status-line">
      {!!release.status && (
        <StatusChip variant={backendStatusChipVariant(release.statusPresentation)}>
          {release.status}
        </StatusChip>
      )}
      {[
        release.version ? `Revision ${release.version}` : undefined,
        release.chartVersion ? `chart ${release.chartVersion}` : undefined,
      ]
        .filter(Boolean)
        .join(' · ')}
    </span>
  ) : undefined;

export function FluxHelmRelease({
  facts,
  revision,
}: Readonly<{ facts: FluxHelmReleaseFacts; revision?: string }>) {
  return (
    <Fields
      fields={[
        ['Chart', facts.chart],
        ['Version', facts.version],
        ['Source', operatorLink(facts.source)],
        ['Release Name', facts.releaseName],
        ['Target Namespace', facts.targetNamespace],
        ['Storage Namespace', facts.storageNamespace],
        ['Target Cluster', facts.remote ? 'Remote (kubeConfig)' : undefined],
        ['Depends On', linksValue(facts.dependsOn)],
        ['Attempted Revision', revisionValue(revision)],
        ['Install Failures', count(facts.installFailures)],
        ['Upgrade Failures', count(facts.upgradeFailures)],
        ['Last Release', releaseValue(facts.lastRelease)],
        ['Last Deployed', operatorDate(facts.lastRelease?.lastDeployed)],
      ]}
    />
  );
}

// The Git or OCI reference a source follows, one row per field it sets.
const REF_FIELDS: ReadonlyArray<readonly [string, keyof FluxSourceRef]> = [
  ['Branch', 'branch'],
  ['Tag', 'tag'],
  ['SemVer', 'semver'],
  ['Ref Name', 'name'],
  ['Commit', 'commit'],
  ['Digest', 'digest'],
];

export function FluxSource({
  facts,
  revision,
}: Readonly<{ facts: FluxSourceFacts; revision?: string }>) {
  return (
    <Fields
      fields={[
        ['URL', facts.url],
        ['Bucket', facts.bucketName],
        ['Type', facts.type],
        ['Provider', facts.provider],
        ['Chart', facts.chart],
        ['Version', facts.chartVersion],
        ['Source', operatorLink(facts.chartSource)],
        ...REF_FIELDS.map(([label, field]) => [label, facts.ref?.[field]] as const),
        ['Revision', revisionValue(revision)],
        ['Fetched', operatorDate(facts.artifactUpdated)],
      ]}
    />
  );
}

// A deployer's inventory, in the Details tab after the Overview. Objects in the deployer's target
// namespace (else its own) are named alone.
export function FluxDetailSections({
  facts,
  namespace,
}: Readonly<{ facts: FluxFacts; namespace?: string }>) {
  if (!facts.managedResources?.length) {
    return null;
  }
  const defaultNamespace =
    facts.kustomization?.targetNamespace || facts.helmRelease?.targetNamespace || namespace;
  return (
    <FamilyDetailsSection title="Managed Resources">
      <ManagedResourceGroups
        items={facts.managedResources}
        linkOf={(link) => link}
        renderGroup={(links) => (
          <div className="overview-ref-list">
            {withStableListKeys([...links], (link) => JSON.stringify(link)).map(
              ({ key, value }) => (
                <span key={key} className="overview-ref-item">
                  <ManagedResourceName link={value} defaultNamespace={defaultNamespace} />
                </span>
              )
            )}
          </div>
        )}
      />
    </FamilyDetailsSection>
  );
}
