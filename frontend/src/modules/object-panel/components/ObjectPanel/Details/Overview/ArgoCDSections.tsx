import { FAMILY_WEB_LINK_DEFINITIONS } from '@shared/actions/objectActionContract';
import { ExternalLink } from '@shared/components/ExternalLink';
import { ExternalLinkIcon } from '@shared/components/icons/SharedIcons';
import { ObjectPanelLink } from '@shared/components/ObjectPanelLink';
import { StatusChip } from '@shared/components/StatusChip';
import Tooltip from '@shared/components/Tooltip';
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
  FamilyWebLink,
  ResourceLink,
} from '@/core/refresh/types';
import { formatFullDate } from '@/utils/ageFormatter';
import { ConditionChips } from './shared/ConditionChips';
// Every titled section here belongs to the Argo CD tab; the Overview keeps rows only.
import {
  OperatorCard as Card,
  OperatorFields as Fields,
  OperatorList as List,
  OperatorMessage as Message,
  operatorListValue,
  FamilyTabSection as Section,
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

// The Application's page in Argo CD's web UI, where a sync can be started. The
// backend offers it only when Argo's settings give an address.
const OPEN_IN_ARGO_CD = 'argocd-open';

function ArgoCDPageLink({
  links,
  source,
}: Readonly<{ links?: readonly FamilyWebLink[]; source: string }>) {
  const url = links?.find((link) => link.id === OPEN_IN_ARGO_CD)?.url;
  const definition = FAMILY_WEB_LINK_DEFINITIONS[OPEN_IN_ARGO_CD];
  if (!url || !definition) {
    return null;
  }
  return (
    <Tooltip content={definition.label}>
      <ExternalLink
        href={url}
        source={source}
        className="object-panel-link operator-external-link"
        ariaLabel={definition.label}
      >
        <ExternalLinkIcon width={14} height={14} />
      </ExternalLink>
    </Tooltip>
  );
}

export function ArgoCDStatus({
  facts,
  status,
  presentation,
  webLinks,
}: Readonly<{
  facts: ArgoCDFacts;
  status?: string;
  presentation?: string;
  webLinks?: readonly FamilyWebLink[];
}>) {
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
            <div key="sync" className="operator-status-line">
              <Badge value={application.sync} presentation={application.syncPresentation} />
              <ArgoCDPageLink links={webLinks} source="ArgoCDStatus" />
            </div>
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

// A repository address as a name (its path) and host: web, ssh:// and oci:// URLs, and scp-style
// git@host:path. Splitting on slashes avoids regex backtracking on long slash runs.
const repositoryParts = (repoURL: string): { name: string; host: string } => {
  let host = '';
  let path = repoURL;
  const scpStyle = /^[^@/:]+@([^/:]+):(.*)$/.exec(repoURL);
  if (scpStyle) {
    [, host, path] = scpStyle;
  } else {
    try {
      const url = new URL(repoURL);
      host = url.host;
      path = url.pathname;
    } catch {
      // Not a URL: the whole address is its name.
    }
  }
  const name = path
    .split('/')
    .filter(Boolean)
    .join('/')
    .replace(/\.git$/, '');
  return name ? { name, host } : { name: host || repoURL, host: '' };
};

const sourceType = (source: ArgoCDSource): string => {
  if (source.chart) {
    return 'Helm';
  }
  return source.repoURL?.startsWith('oci://') ? 'OCI' : 'Git';
};

// Only web addresses open in the browser; SSH (git@host:path) and OCI addresses stay text, so
// cluster data never hands the system another URL scheme.
const webAddress = (value: string): boolean => {
  try {
    const { protocol } = new URL(value);
    return protocol === 'https:' || protocol === 'http:';
  } catch {
    return false;
  }
};

// The repository's name, opening in the browser when it is a web address; the full address shows
// on hover because the name leaves out the scheme and `.git`.
function RepositoryTitle({ repoURL, name }: Readonly<{ repoURL: string; name: string }>) {
  const label = webAddress(repoURL) ? (
    <ExternalLink href={repoURL} source="ArgoCDSources" className="object-panel-link">
      {name}
    </ExternalLink>
  ) : (
    name
  );
  return name === repoURL ? label : <Tooltip content={repoURL}>{label}</Tooltip>;
}

const COMMIT_ID = /^[0-9a-f]{40}$/;

// A commit id shortens to 8 characters as git does; the full id is the tooltip.
function ResolvedRevision({ revision }: Readonly<{ revision: string }>) {
  return COMMIT_ID.test(revision) ? (
    <Tooltip content={revision} triggerLabel={revision}>
      <span>{revision.slice(0, 8)}</span>
    </Tooltip>
  ) : (
    revision
  );
}

// What the source asks for, and what Argo CD resolved it to when that differs.
function revisionValue(target?: string, resolved?: string): ReactNode | undefined {
  if (!target && !resolved) {
    return undefined;
  }
  const shown = resolved && resolved !== target ? resolved : undefined;
  return (
    <span key="revision" className="overview-value-mono">
      {target}
      {!!target && !!shown && ' → '}
      {!!shown && <ResolvedRevision revision={shown} />}
    </span>
  );
}

function SourceCard({
  source,
  index,
  resolved,
}: Readonly<{ source: ArgoCDSource; index: number; resolved?: string }>) {
  const repository = repositoryParts(source.repoURL ?? '');
  return (
    <Card
      lead={<StatusChip variant="info">{sourceType(source)}</StatusChip>}
      title={
        source.repoURL ? (
          <RepositoryTitle repoURL={source.repoURL} name={repository.name} />
        ) : (
          `Source ${index + 1}`
        )
      }
      meta={repository.host || undefined}
    >
      <Fields
        fields={[
          ['Name', source.name],
          [
            'Path',
            source.path ? (
              <span key="path" className="overview-value-mono">
                {source.path}
              </span>
            ) : undefined,
          ],
          ['Chart', source.chart],
          ['Revision', revisionValue(source.targetRevision, resolved)],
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
      <Section title="Resolved Revisions">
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
          // Argo CD records one resolved revision per source, in the sources' order.
          <SourceCard key={key} source={value} index={index} resolved={revisions?.[index]} />
        ))}
      </div>
    </Section>
  );
}

// Automated sync options, worded from Argo CD's SyncPolicyAutomated field docs.
const AUTOMATION_OPTIONS: ReadonlyArray<
  [keyof Pick<ArgoCDAutomatedSync, 'prune' | 'selfHeal' | 'allowEmpty'>, string, string]
> = [
  ['prune', 'Prune', 'Deletes resources that are no longer in the sources.'],
  [
    'selfHeal',
    'Self Heal',
    'Reverts resources changed in the cluster back to their desired state.',
  ],
  ['allowEmpty', 'Allow Empty', 'Lets the Application sync to zero live resources.'],
];

// On or off, then each active option. Manual sync is a deliberate choice, not a fault, so
// Disabled is a neutral chip rather than a red one.
function AutomatedSync({ automated }: Readonly<{ automated?: ArgoCDAutomatedSync }>) {
  if (!automated || automated.enabled === false) {
    return (
      <StatusChip variant="info" tooltip="Syncs start only when someone triggers them.">
        Disabled
      </StatusChip>
    );
  }
  return (
    <div className="overview-condition-list">
      <StatusChip variant="healthy" tooltip="Argo CD syncs automatically when the sources change.">
        Enabled
      </StatusChip>
      {AUTOMATION_OPTIONS.filter(([field]) => automated[field]).map(([field, label, tooltip]) => (
        <StatusChip key={field} variant="info" tooltip={tooltip}>
          {label}
        </StatusChip>
      ))}
    </div>
  );
}

// The Argo CD panel tab: each kind's in-depth sections, under the Overview's status and rows.
export function ArgoCDTab({
  facts,
  webLinks,
}: Readonly<{ facts: ArgoCDFacts; webLinks?: readonly FamilyWebLink[] }>) {
  return (
    <>
      {!!facts.application && (
        <ArgoCDApplicationTab facts={facts.application} webLinks={webLinks} />
      )}
      {!!facts.applicationSet && <ArgoCDApplicationSetTab facts={facts.applicationSet} />}
      {!!facts.project && <ArgoCDProjectTab facts={facts.project} />}
    </>
  );
}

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
          ['Automated Sync', <AutomatedSync key="automated" automated={policy?.automated} />],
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

function ManagedResources({
  facts,
  webLinks,
}: Readonly<{ facts: ArgoCDApplicationFacts; webLinks?: readonly FamilyWebLink[] }>) {
  if (!facts.resources?.length) {
    return null;
  }
  const groups = groupManagedResources(facts.resources);
  return (
    <Section
      title="Managed Resources"
      titleAction={<ArgoCDPageLink links={webLinks} source="ArgoCDManagedResources" />}
    >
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

// The count with how many are out of sync, at a glance; the Argo CD tab lists them.
const managedResourceSummary = (facts: ArgoCDApplicationFacts): string | undefined => {
  if (facts.resourceCount === undefined) {
    return undefined;
  }
  const outOfSync = facts.resources?.filter((resource) => resource.sync === 'OutOfSync').length;
  return outOfSync
    ? `${facts.resourceCount} · ${outOfSync} out of sync`
    : String(facts.resourceCount);
};

// The Overview's single-value rows; ArgoCDApplicationTab holds the in-depth sections.
export function ArgoCDApplication({ facts }: Readonly<{ facts: ArgoCDApplicationFacts }>) {
  const owner = resourceLinkToObjectReference(facts.applicationSet);
  return (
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
        ['Managed Resources', managedResourceSummary(facts)],
      ]}
    />
  );
}

function ArgoCDApplicationTab({
  facts,
  webLinks,
}: Readonly<{ facts: ArgoCDApplicationFacts; webLinks?: readonly FamilyWebLink[] }>) {
  return (
    <>
      <SyncPolicy policy={facts.spec.syncPolicy} always />
      <Sources spec={facts.spec} revisions={facts.revisions} />
      <ManagedResources facts={facts} webLinks={webLinks} />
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

// The Overview's single-value rows; ArgoCDApplicationSetTab holds the in-depth sections.
export function ArgoCDApplicationSet({ facts }: Readonly<{ facts: ArgoCDApplicationSetFacts }>) {
  return (
    <Fields
      fields={[
        ['Template', facts.templateName],
        ['Project', facts.template.project],
        ['Destination', destinationValue(facts.template.destination)],
        ['Namespace', facts.template.destination.namespace],
        ['Go Template', facts.goTemplate === undefined ? undefined : yesNo(facts.goTemplate)],
      ]}
    />
  );
}

function ArgoCDApplicationSetTab({ facts }: Readonly<{ facts: ArgoCDApplicationSetFacts }>) {
  return (
    <>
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

// The Overview keeps the description; ArgoCDProjectTab holds the project's rules.
export function ArgoCDProject({ facts }: Readonly<{ facts: ArgoCDProjectFacts }>) {
  return <Message label="Description" text={facts.description} />;
}

const projectRuleLists = (facts: ArgoCDProjectFacts) => [
  facts.sourceRepos,
  facts.sourceNamespaces,
  facts.destinations,
  facts.clusterResourceWhitelist,
  facts.clusterResourceBlacklist,
  facts.namespaceResourceWhitelist,
  facts.namespaceResourceBlacklist,
  facts.roles,
  facts.syncWindows,
];

function ArgoCDProjectTab({ facts }: Readonly<{ facts: ArgoCDProjectFacts }>) {
  if (!projectRuleLists(facts).some((list) => list?.length)) {
    return (
      <div className="object-panel-empty-state">
        <p>This project lists no sources, destinations, resource rules, roles or sync windows.</p>
      </div>
    );
  }
  return (
    <>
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
