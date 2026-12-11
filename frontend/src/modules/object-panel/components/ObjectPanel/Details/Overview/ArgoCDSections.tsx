import { ObjectPanelLink } from '@shared/components/ObjectPanelLink';
import { StatusChip } from '@shared/components/StatusChip';
import { backendStatusChipVariant } from '@shared/utils/backendStatusPresentation';
import {
  resourceLinkDisplayKind,
  resourceLinkToObjectReference,
} from '@shared/utils/resourceLinkIdentity';
import { withStableListKeys } from '@shared/utils/stableListKeys';
import type { ReactNode } from 'react';
import type {
  ArgoCDApplicationFacts,
  ArgoCDApplicationSetFacts,
  ArgoCDApplicationSpec,
  ArgoCDAutomatedSync,
  ArgoCDDestination,
  ArgoCDFacts,
  ArgoCDGenerator,
  ArgoCDManagedResource,
  ArgoCDOperation,
  ArgoCDProjectFacts,
  ArgoCDProjectRole,
  ArgoCDResourceRestriction,
  ArgoCDSource,
  ArgoCDSyncHistoryEntry,
  ArgoCDSyncPolicy,
  ArgoCDSyncWindow,
  ResourceLink,
} from '@/core/refresh/types';
import { formatFullDate } from '@/utils/ageFormatter';
import { ConditionChips } from './shared/ConditionChips';
import {
  OperatorCard as Card,
  OperatorFields as Fields,
  OperatorList as List,
  OperatorMessage as Message,
  operatorListValue,
  OperatorSection as Section,
} from './shared/OperatorOverview';

function Badge({
  value,
  presentation,
  tooltip,
}: Readonly<{ value?: string; presentation?: string; tooltip?: string }>) {
  return value ? (
    <StatusChip variant={backendStatusChipVariant(presentation)} tooltip={tooltip}>
      {value}
    </StatusChip>
  ) : null;
}

// A status chip with its explanation in place, so a degraded health or a failed sync reads
// without hovering: chip and short detail on one line, the controller's message beneath.
function StatusNote({
  value,
  presentation,
  detail,
  note,
}: Readonly<{ value: string; presentation?: string; detail?: string; note?: string }>) {
  return (
    <div className="operator-status">
      <div className="operator-status-line">
        <Badge value={value} presentation={presentation} />
        {!!detail && <span className="operator-status-detail">{detail}</span>}
      </div>
      {!!note && <p className="operator-note">{note}</p>}
    </div>
  );
}

const yesNo = (value: boolean) => (value ? 'Yes' : 'No');

const operationDetail = (operation: ArgoCDOperation): string =>
  [
    operation.startedAt ? `started ${formatFullDate(operation.startedAt)}` : '',
    operation.finishedAt ? `finished ${formatFullDate(operation.finishedAt)}` : '',
  ]
    .filter(Boolean)
    .join(' · ');

function lastSync(operation?: ArgoCDOperation) {
  return operation?.phase ? (
    <StatusNote
      value={operation.phase}
      presentation={operation.phasePresentation}
      detail={operationDetail(operation)}
      note={operation.message}
    />
  ) : undefined;
}

export function ArgoCDStatus({
  facts,
  status,
  presentation,
}: Readonly<{ facts: ArgoCDFacts; status?: string; presentation?: string }>) {
  const application = facts.application;
  return (
    <Fields
      fields={[
        [
          'Status',
          facts.applicationSet || presentation === 'terminating' ? (
            <Badge key="status" value={status} presentation={presentation} />
          ) : undefined,
        ],
        [
          'Health',
          application?.health ? (
            <StatusNote
              key="health"
              value={application.health}
              presentation={application.healthPresentation}
              note={application.healthMessage}
            />
          ) : undefined,
        ],
        [
          'Sync',
          application?.sync ? (
            <Badge
              key="sync"
              value={application.sync}
              presentation={application.syncPresentation}
            />
          ) : undefined,
        ],
        ['Last Sync', lastSync(application?.operation)],
        [
          'Conditions',
          facts.conditions?.length ? (
            <ConditionChips
              key="conditions"
              conditions={facts.conditions}
              variant={(condition) => backendStatusChipVariant(condition.presentation)}
            />
          ) : undefined,
        ],
      ]}
    />
  );
}

// Destination names and servers are Argo CD targets, not Luxury Yacht clusters: plain text, with
// the server kept beside a resolved name so the target stays unambiguous.
function destinationValue(destination: ArgoCDDestination): ReactNode | undefined {
  const name = destination.name || destination.resolvedName;
  if (!name) {
    return destination.server ? (
      <span className="overview-value-mono">{destination.server}</span>
    ) : undefined;
  }
  return (
    <span className="operator-inline">
      <span>{name}</span>
      {!!destination.server && (
        <span className="overview-value-mono operator-secondary">{destination.server}</span>
      )}
    </span>
  );
}

const repoLeaf = (repoURL = ''): string => {
  let end = repoURL.length;
  // Scan from the end to avoid regex backtracking on long slash runs.
  while (end > 0 && repoURL[end - 1] === '/') {
    end--;
  }
  const trimmed = repoURL.slice(0, end).replace(/\.git$/, '');
  return trimmed.slice(trimmed.lastIndexOf('/') + 1);
};

// A source is known by its name, else its chart, else the repository's last path segment.
const sourceTitle = (source: ArgoCDSource, index: number): string =>
  source.name || source.chart || repoLeaf(source.repoURL) || `Source ${index + 1}`;

function SourceCard({ source, index }: Readonly<{ source: ArgoCDSource; index: number }>) {
  return (
    <Card
      title={sourceTitle(source, index)}
      meta={source.path || undefined}
      tag={source.targetRevision || undefined}
    >
      <Fields
        fields={[
          [
            'Repository',
            source.repoURL ? (
              <span key="repository" className="overview-value-mono">
                {source.repoURL}
              </span>
            ) : undefined,
          ],
          ['Chart', source.name ? source.chart : undefined],
          ['Ref', source.ref],
        ]}
      />
    </Card>
  );
}

function Sources({
  spec,
  revisions,
  title = 'Sources',
}: Readonly<{ spec: ArgoCDApplicationSpec; revisions?: string[]; title?: string }>) {
  const singleSource = spec.source ? [spec.source] : [];
  const sources = spec.sources?.length ? spec.sources : singleSource;
  if (!sources.length) {
    return revisions?.length ? (
      <Section title="Deployed Revisions">
        <List values={revisions} />
      </Section>
    ) : null;
  }
  return (
    <Section title={title}>
      <div className="overview-card-list">
        {withStableListKeys(
          sources,
          (source) => `${source.repoURL}:${source.path}:${source.chart}:${source.ref}`
        ).map(({ key, value }, index) => (
          <SourceCard key={key} source={value} index={index} />
        ))}
      </div>
      {/* Revisions stay a separate list: the facts do not say which source each one belongs to. */}
      <Fields fields={[['Deployed Revisions', operatorListValue(revisions)]]} />
    </Section>
  );
}

const automationSummary = (automated?: ArgoCDAutomatedSync): string => {
  if (!automated || automated.enabled === false) {
    return 'Disabled';
  }
  const flags = [
    automated.prune ? 'prune' : '',
    automated.selfHeal ? 'self heal' : '',
    automated.allowEmpty ? 'allow empty' : '',
  ].filter(Boolean);
  return ['Enabled', ...flags].join(' · ');
};

function SyncPolicy({
  policy,
  title = 'Sync Policy',
  always = false,
}: Readonly<{ policy?: ArgoCDSyncPolicy; title?: string; always?: boolean }>) {
  if (!policy && !always) {
    return null;
  }
  return (
    <Section title={title}>
      <Fields
        fields={[
          ['Automated Sync', automationSummary(policy?.automated)],
          ['Sync Options', operatorListValue(policy?.syncOptions)],
        ]}
      />
    </Section>
  );
}

// Most managed objects live in the destination namespace, so only other namespaces are named.
const managedResourceLabel = (link: ResourceLink, destinationNamespace?: string): string => {
  const identity = link.ref ?? link.display;
  const namespace = identity?.namespace;
  return namespace && namespace !== destinationNamespace
    ? `${namespace}/${identity?.name}`
    : (identity?.name ?? '');
};

// Argo CD's markers: a hook runs during a sync; pruning deletes an object no longer in the source.
const managedResourceMarkers = (resource: ArgoCDManagedResource): string =>
  [resource.hook ? 'hook' : '', resource.requiresPruning ? 'requires pruning' : '']
    .filter(Boolean)
    .join(' · ');

type ManagedResourceGroup = {
  key: string;
  group: string;
  kind: string;
  resources: ArgoCDManagedResource[];
};

// Groups by API group and kind in first-appearance order, which keeps the backend's
// problems-first order both between groups and within each one.
const groupManagedResources = (resources: ArgoCDManagedResource[]): ManagedResourceGroup[] => {
  const groups = new Map<string, ManagedResourceGroup>();
  for (const resource of resources) {
    const group = (resource.resource.ref ?? resource.resource.display)?.group ?? '';
    const kind = resourceLinkDisplayKind(resource.resource) ?? '';
    const key = `${group}/${kind}`;
    const existing = groups.get(key);
    if (existing) {
      existing.resources.push(resource);
    } else {
      groups.set(key, { key, group, kind, resources: [resource] });
    }
  }
  return [...groups.values()];
};

// A heading names the API group only when another group uses the same kind name.
const managedResourceGroupHeading = (
  group: ManagedResourceGroup,
  groups: ManagedResourceGroup[]
): string =>
  group.group && groups.some((other) => other !== group && other.kind === group.kind)
    ? `${group.kind} (${group.group})`
    : group.kind;

// Only resources the backend resolved in this cluster carry a ref; the rest stay plain text.
function ManagedResourceRow({
  resource,
  destinationNamespace,
}: Readonly<{ resource: ArgoCDManagedResource; destinationNamespace?: string }>) {
  const reference = resourceLinkToObjectReference(resource.resource);
  const label = managedResourceLabel(resource.resource, destinationNamespace);
  const markers = managedResourceMarkers(resource);
  return (
    <div className="operator-status-row">
      <div className="operator-status-line">
        <Badge value={resource.sync} presentation={resource.syncPresentation} />
        <Badge value={resource.health} presentation={resource.healthPresentation} />
      </div>
      <div className="operator-status">
        <div className="operator-status-line">
          {reference ? (
            <ObjectPanelLink objectRef={reference}>{label}</ObjectPanelLink>
          ) : (
            <span>{label}</span>
          )}
          {!!markers && <span className="operator-status-detail">{markers}</span>}
        </div>
        {!!resource.healthMessage && <p className="operator-note">{resource.healthMessage}</p>}
      </div>
    </div>
  );
}

function ManagedResources({ facts }: Readonly<{ facts: ArgoCDApplicationFacts }>) {
  if (!facts.resources?.length) {
    return null;
  }
  const groups = groupManagedResources(facts.resources);
  return (
    <Section title="Managed Resources">
      {!!facts.resourceHealthUnreported && (
        <p className="operator-note">
          Argo CD stores per-resource health outside the Application, so it is not shown here.
        </p>
      )}
      {groups.map((group) => {
        const heading = managedResourceGroupHeading(group, groups);
        return (
          <fieldset key={group.key} className="operator-group" aria-label={heading}>
            <legend className="operator-subtitle">
              {heading} ({group.resources.length})
            </legend>
            <div className="operator-status-rows">
              {withStableListKeys(group.resources, (resource) =>
                JSON.stringify(resource.resource)
              ).map(({ key, value }) => (
                <ManagedResourceRow
                  key={key}
                  resource={value}
                  destinationNamespace={facts.spec.destination.namespace}
                />
              ))}
            </div>
          </fieldset>
        );
      })}
    </Section>
  );
}

const syncInitiator = (entry: ArgoCDSyncHistoryEntry): string | undefined =>
  entry.automated ? 'Automated' : entry.initiatedBy;

// Past syncs, newest first as the backend orders them. Argo CD keeps only the
// most recent ones (10 unless the Application raises revisionHistoryLimit).
function SyncHistory({ history }: Readonly<{ history?: ArgoCDSyncHistoryEntry[] }>) {
  return history?.length ? (
    <Section title="Sync History">
      <div className="overview-card-list">
        {history.map((entry) => (
          <Card
            key={entry.id}
            title={formatFullDate(entry.deployedAt)}
            meta={syncInitiator(entry)}
            tag={`#${entry.id}`}
          >
            <Fields fields={[['Revisions', operatorListValue(entry.revisions)]]} />
          </Card>
        ))}
      </div>
    </Section>
  ) : null;
}

export function ArgoCDApplication({ facts }: Readonly<{ facts: ArgoCDApplicationFacts }>) {
  const owner = resourceLinkToObjectReference(facts.applicationSet);
  return (
    <>
      <Fields
        fields={[
          ['Project', facts.spec.project],
          ['Destination', destinationValue(facts.spec.destination)],
          ['Namespace', facts.spec.destination.namespace],
          [
            'ApplicationSet',
            owner ? (
              <ObjectPanelLink key="applicationSet" objectRef={owner}>
                {owner.name}
              </ObjectPanelLink>
            ) : undefined,
          ],
          ['Managed Resources', facts.resourceCount],
        ]}
      />
      <Sources spec={facts.spec} revisions={facts.revisions} />
      <SyncPolicy policy={facts.spec.syncPolicy} always />
      <ManagedResources facts={facts} />
      <SyncHistory history={facts.history} />
    </>
  );
}

function Generators({ generators }: Readonly<{ generators?: ArgoCDGenerator[] }>) {
  return generators?.length ? (
    <Section title="Generators">
      <div className="overview-card-list">
        {withStableListKeys(
          generators,
          (generator) => `${generator.type}:${generator.repoURL}`
        ).map(({ key, value }) => (
          <Card
            key={key}
            title={value.type}
            meta={value.repoURL || undefined}
            tag={value.revision || undefined}
          />
        ))}
      </div>
    </Section>
  ) : null;
}

export function ArgoCDApplicationSet({ facts }: Readonly<{ facts: ArgoCDApplicationSetFacts }>) {
  return (
    <>
      <Fields
        fields={[
          ['Template', facts.templateName],
          ['Project', facts.template.project],
          ['Destination', destinationValue(facts.template.destination)],
          ['Namespace', facts.template.destination.namespace],
          ['Go Template', facts.goTemplate === undefined ? undefined : yesNo(facts.goTemplate)],
        ]}
      />
      <Generators generators={facts.generators} />
      <Sources spec={facts.template} title="Template Sources" />
      <SyncPolicy policy={facts.template.syncPolicy} title="Template Sync Policy" />
      <Section title="Application Management">
        <Fields
          fields={[
            ['Applications Sync', facts.applicationsSync],
            [
              'Preserve on Delete',
              typeof facts.preserveResourcesOnDeletion !== 'boolean'
                ? undefined
                : yesNo(facts.preserveResourcesOnDeletion),
            ],
            ['Strategy', facts.strategy],
          ]}
        />
      </Section>
    </>
  );
}

const restrictionValues = (resources?: ArgoCDResourceRestriction[]) =>
  resources?.map((resource) => {
    const name = resource.name ? ` (${resource.name})` : '';
    return `${resource.group || 'core'}/${resource.kind}${name}`;
  });

function ResourcePolicy({
  title,
  allowed,
  denied,
}: Readonly<{
  title: string;
  allowed?: ArgoCDResourceRestriction[];
  denied?: ArgoCDResourceRestriction[];
}>) {
  if (!allowed?.length && !denied?.length) {
    return null;
  }
  return (
    <Card title={title}>
      <Fields
        fields={[
          ['Allowed', operatorListValue(restrictionValues(allowed))],
          ['Denied', operatorListValue(restrictionValues(denied))],
        ]}
      />
    </Card>
  );
}

function ProjectResourcePolicy({ facts }: Readonly<{ facts: ArgoCDProjectFacts }>) {
  const lists = [
    facts.clusterResourceWhitelist,
    facts.clusterResourceBlacklist,
    facts.namespaceResourceWhitelist,
    facts.namespaceResourceBlacklist,
  ];
  if (!lists.some((resources) => resources?.length)) {
    return null;
  }
  return (
    <Section title="Resource Permissions">
      <div className="overview-card-list">
        <ResourcePolicy
          title="Cluster Resources"
          allowed={facts.clusterResourceWhitelist}
          denied={facts.clusterResourceBlacklist}
        />
        <ResourcePolicy
          title="Namespaced Resources"
          allowed={facts.namespaceResourceWhitelist}
          denied={facts.namespaceResourceBlacklist}
        />
      </div>
    </Section>
  );
}

function ProjectDestinations({ destinations }: Readonly<{ destinations?: ArgoCDDestination[] }>) {
  return destinations?.length ? (
    <Section title="Destinations">
      <div className="overview-card-list">
        {withStableListKeys(
          destinations,
          (destination) => `${destination.name}:${destination.server}:${destination.namespace}`
        ).map(({ key, value }) => (
          <Card
            key={key}
            title={value.name || value.resolvedName || value.server || 'Destination'}
            meta={value.namespace || undefined}
            tag={value.name || value.resolvedName ? value.server || undefined : undefined}
          />
        ))}
      </div>
    </Section>
  ) : null;
}

function ProjectRoles({ roles }: Readonly<{ roles?: ArgoCDProjectRole[] }>) {
  return roles?.length ? (
    <Section title="Roles">
      <div className="overview-card-list">
        {withStableListKeys(roles, (role) => role.name).map(({ key, value }) => (
          <Card key={key} title={value.name}>
            {!!value.description && <p className="operator-message">{value.description}</p>}
            <Fields
              fields={[
                ['Groups', operatorListValue(value.groups)],
                ['Policies', operatorListValue(value.policies)],
              ]}
            />
          </Card>
        ))}
      </div>
    </Section>
  ) : null;
}

function ProjectSyncWindows({ windows }: Readonly<{ windows?: ArgoCDSyncWindow[] }>) {
  return windows?.length ? (
    <Section title="Sync Windows">
      <div className="overview-card-list">
        {withStableListKeys(
          windows,
          (window) => `${window.kind}:${window.schedule}:${window.duration}`
        ).map(({ key, value }) => (
          <Card
            key={key}
            title={value.kind || 'Sync Window'}
            meta={[value.schedule, value.duration].filter(Boolean).join(' · ') || undefined}
            tag={value.timeZone || undefined}
          >
            <Fields
              fields={[
                ['Manual Sync', yesNo(value.manualSync)],
                ['Selector Match', value.andOperator ? 'All' : 'Any'],
                ['Applications', operatorListValue(value.applications)],
                ['Namespaces', operatorListValue(value.namespaces)],
                ['Clusters', operatorListValue(value.clusters)],
              ]}
            />
          </Card>
        ))}
      </div>
    </Section>
  ) : null;
}

export function ArgoCDProject({ facts }: Readonly<{ facts: ArgoCDProjectFacts }>) {
  return (
    <>
      <Message label="Description" text={facts.description} />
      {!!(facts.sourceRepos?.length || facts.sourceNamespaces?.length) && (
        <Section title="Source Access">
          <Fields
            fields={[
              ['Repositories', operatorListValue(facts.sourceRepos)],
              ['Source Namespaces', operatorListValue(facts.sourceNamespaces)],
            ]}
          />
        </Section>
      )}
      <ProjectDestinations destinations={facts.destinations} />
      <ProjectResourcePolicy facts={facts} />
      <ProjectRoles roles={facts.roles} />
      <ProjectSyncWindows windows={facts.syncWindows} />
    </>
  );
}
