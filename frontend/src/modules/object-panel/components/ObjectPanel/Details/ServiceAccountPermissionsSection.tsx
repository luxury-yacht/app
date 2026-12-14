/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/ServiceAccountPermissionsSection.tsx
 *
 * What a service account can do and why, as the backend resolved it from the
 * cluster's bindings and roles (backend/refresh/snapshot/object_permissions.go):
 * its grants grouped by where they apply, each scope (cluster-wide, then each
 * namespace) in its own box with a count of what it holds, and each grant under
 * labelled rows naming the binding, the role and the subject the account was
 * bound through. A grant limited to named objects lists each name beside
 * its resource. The default discovery grants every signed-in identity gets sit
 * below under a "Show default permissions" toggle. Everything the section could not show, such as a binding source still
 * loading or a role that does not exist, gets a notice, so a gap never reads as
 * "no permissions".
 */

import { ChevronRightIcon } from '@shared/components/icons/SharedIcons';
import { ObjectPanelLink } from '@shared/components/ObjectPanelLink';
import { StatusChip, type StatusChipVariant } from '@shared/components/StatusChip';
import * as cf from '@shared/components/tables/columnFactories';
import GridTable, { type GridColumnDefinition } from '@shared/components/tables/GridTable';
import { buildClusterScopedKey } from '@shared/components/tables/GridTable.utils';
import { buildRequiredObjectReference } from '@shared/utils/objectIdentity';
import type React from 'react';
import { useId, useMemo, useState } from 'react';
import type {
  ObjectPermissions,
  ObjectPermissionsSource,
  RBACGrant,
  RBACRoleProblem,
  RBACRule,
  RBACSubject,
  ResourceRef,
} from '@/core/refresh/types.generated';
import { useTableSort } from '@/hooks/useTableSort';
import { FamilyDetailsSection, OperatorCard } from './Overview/shared/OperatorOverview';
import { FlowTerm } from './Overview/shared/TrafficFlow';
import { renderNamesMarker, renderVerbChips, renderWildcard } from './rbacPermissionCells';
import { buildPermissionRows, type PermissionRow } from './rbacPermissionRows';
import './ServiceAccountPermissionsSection.css';

/** The rules one binding grants through one role, in one place. */
interface GrantGroup {
  key: string;
  namespace: string;
  binding: ResourceRef;
  role: ResourceRef;
  via?: RBACSubject;
  isDefault: boolean;
  rules: RBACRule[];
}

const groupGrants = (grants: readonly RBACGrant[]): GrantGroup[] => {
  const groups = new Map<string, GrantGroup>();
  for (const grant of grants) {
    const namespace = grant.namespace ?? '';
    const key = JSON.stringify([namespace, grant.binding, grant.role, grant.via ?? null]);
    const group = groups.get(key) ?? {
      key,
      namespace,
      binding: grant.binding,
      role: grant.role,
      via: grant.via,
      isDefault: Boolean(grant.default),
      rules: [],
    };
    group.rules.push(grant.rule);
    groups.set(key, group);
  }
  return [...groups.values()];
};

// Cluster-wide first, then each namespace in name order.
const byWhere = (groups: readonly GrantGroup[]): [string, GrantGroup[]][] => {
  const wheres = new Map<string, GrantGroup[]>();
  for (const group of groups) {
    wheres.set(group.namespace, [...(wheres.get(group.namespace) ?? []), group]);
  }
  return [...wheres.entries()].sort(([a], [b]) => a.localeCompare(b));
};

const qualifiedName = (ref: ResourceRef) =>
  ref.namespace ? `${ref.namespace}/${ref.name}` : (ref.name ?? '');

function RefLink({ refValue, label }: Readonly<{ refValue: ResourceRef; label?: string }>) {
  const full = `${refValue.kind} ${qualifiedName(refValue)}`;
  return (
    <ObjectPanelLink objectRef={buildRequiredObjectReference(refValue)} title={full}>
      {label ?? full}
    </ObjectPanelLink>
  );
}

const SERVICE_ACCOUNTS_IN = 'system:serviceaccounts:';

/** Who the binding names: the account itself (by name or username), or a group it is in. */
const boundTo = (via?: RBACSubject): React.ReactNode => {
  if (!via) {
    return 'This service account, named in the binding';
  }
  if (via.kind === 'User') {
    return (
      <>
        This service account, by its username <FlowTerm>{via.name}</FlowTerm>
      </>
    );
  }
  let members = 'Members of group';
  if (via.name === 'system:authenticated') {
    members = 'Every signed-in identity, group';
  } else if (via.name === 'system:serviceaccounts') {
    members = 'Every service account, group';
  } else if (via.name.startsWith(SERVICE_ACCOUNTS_IN)) {
    members = `Every service account in ${via.name.slice(SERVICE_ACCOUNTS_IN.length)}, group`;
  }
  return (
    <>
      {members} <FlowTerm>{via.name}</FlowTerm>
    </>
  );
};

// A pod named "log" and the logs subresource would both read as pods/log.
const objectSuffix = (row: PermissionRow) =>
  row.resourceNames.length ? ` [name: ${row.resourceNames[0]}]` : '';

const qualifiedResource = (row: PermissionRow) => {
  const resource = row.apiGroup ? `${row.resource}.${row.apiGroup}` : row.resource;
  return resource + objectSuffix(row);
};

const resourceColumn: GridColumnDefinition<PermissionRow> = {
  ...cf.createTextColumn<PermissionRow>('resource', 'Resource', qualifiedResource),
  render: (row) => (
    <span>
      {renderWildcard(row.resource)}
      {!!row.apiGroup && <>.{renderWildcard(row.apiGroup)}</>}
      {renderNamesMarker(row, objectSuffix(row))}
    </span>
  ),
};

const verbsColumn: GridColumnDefinition<PermissionRow> = {
  ...cf.createTextColumn<PermissionRow>('verbs', 'Verbs', (row) => row.verbs.join(', ')),
  render: (row) => renderVerbChips(row.verbs),
};

const columns = cf.withColumnSizing([resourceColumn, verbsColumn], {
  resource: { autoWidth: true },
  verbs: { autoWidth: true },
});

// Expand names before merging verbs so overlapping rules share one row per object.
const grantRows = (rules: RBACRule[]): PermissionRow[] =>
  buildPermissionRows(
    rules.flatMap((rule) =>
      rule.resourceNames?.length
        ? rule.resourceNames.map((name) => ({ ...rule, resourceNames: [name] }))
        : [rule]
    )
  );

function GrantRules({ group }: Readonly<{ group: GrantGroup }>) {
  const rows = useMemo(() => grantRows(group.rules), [group.rules]);
  const { sortedData, sortConfig, handleSort } = useTableSort(rows, undefined, 'asc', {
    columns,
  });
  return (
    <GridTable<PermissionRow>
      embedded
      data={sortedData}
      columns={columns}
      keyExtractor={(row) => buildClusterScopedKey(group.binding, row.key)}
      sortConfig={sortConfig}
      onSort={handleSort}
    />
  );
}

function GrantBlock({ group }: Readonly<{ group: GrantGroup }>) {
  return (
    <div className="sa-permissions-grant">
      <dl className="sa-permissions-facts">
        <dt>Binding</dt>
        <dd>
          <RefLink refValue={group.binding} />
        </dd>
        <dt>Role</dt>
        <dd>
          <RefLink refValue={group.role} />
        </dd>
        <dt>Bound to</dt>
        <dd>{boundTo(group.via)}</dd>
      </dl>
      <GrantRules group={group} />
    </div>
  );
}

const scopeOf = (namespace: string) =>
  namespace
    ? {
        chip: 'Namespace',
        title: namespace,
        label: `Namespace ${namespace}`,
        detail: `These grants are limited to the ${namespace} namespace and its resources.`,
      }
    : {
        // The chip alone names the cluster scope.
        chip: 'Cluster',
        title: undefined,
        label: 'Cluster-wide',
        detail: 'Applies in every namespace, and to cluster-scoped resources such as nodes.',
      };

const plural = (count: number, noun: string) => `${count} ${noun}${count === 1 ? '' : 's'}`;

/** How many bindings grant the groups, and how many permission rows they show. */
const countOf = (groups: readonly GrantGroup[]) => ({
  bindings: new Set(groups.map((group) => JSON.stringify(group.binding))).size,
  permissions: groups.reduce((total, group) => total + grantRows(group.rules).length, 0),
});

function ScopeCard({ namespace, groups }: Readonly<{ namespace: string; groups: GrantGroup[] }>) {
  const scope = scopeOf(namespace);
  const { bindings, permissions } = countOf(groups);
  return (
    <section aria-label={scope.label}>
      <OperatorCard
        lead={<StatusChip variant="info">{scope.chip}</StatusChip>}
        title={scope.title}
        tag={`${plural(bindings, 'binding')} · ${plural(permissions, 'permission')}`}
      >
        <p className="sa-permissions-where">{scope.detail}</p>
        {groups.map((group) => (
          <GrantBlock key={group.key} group={group} />
        ))}
      </OperatorCard>
    </section>
  );
}

interface Notice {
  key: string;
  chip: string;
  variant: StatusChipVariant;
  text: React.ReactNode;
}

const sourceName = (kind: string) => `${kind}s`;

const scopedSourceNotices = (source: ObjectPermissionsSource): Notice[] => {
  const name = sourceName(source.kind);
  const notices: Notice[] = [
    {
      key: `${source.kind}-scope`,
      chip: 'Partial',
      variant: 'warning',
      text: `${name} are loaded only in the scoped namespaces: ${(source.scope ?? []).join(', ')}.`,
    },
  ];
  if (source.unreadable?.length) {
    notices.push({
      key: `${source.kind}-unreadable`,
      chip: 'Partial',
      variant: 'warning',
      text: `${name} in ${source.unreadable.join(', ')} can't be read with your access.`,
    });
  }
  if (source.syncing?.length) {
    notices.push({
      key: `${source.kind}-syncing`,
      chip: 'Loading',
      variant: 'info',
      text: `${name} in ${source.syncing.join(', ')} are still loading.`,
    });
  }
  return notices;
};

const sourceNotices = (source: ObjectPermissionsSource): Notice[] => {
  if (source.scope?.length) {
    return scopedSourceNotices(source);
  }
  const name = sourceName(source.kind);
  if (source.state === 'syncing') {
    return [
      {
        key: `${source.kind}-syncing`,
        chip: 'Loading',
        variant: 'info',
        text: `${name} are still loading, so the grants they give aren't shown yet.`,
      },
    ];
  }
  if (source.state === 'unreadable') {
    return [
      {
        key: `${source.kind}-unreadable`,
        chip: 'Partial',
        variant: 'warning',
        text: `${name} can't be read with your access, so the grants they give aren't shown.`,
      },
    ];
  }
  return [];
};

const PROBLEMS: Record<
  Exclude<RBACRoleProblem['state'], 'found'>,
  { chip: string; variant: StatusChipVariant; reason: string; outcome: string }
> = {
  missing: {
    chip: 'Role missing',
    variant: 'unhealthy',
    reason: "doesn't exist",
    outcome: 'grants nothing',
  },
  unreadable: {
    chip: "Can't read role",
    variant: 'warning',
    reason: "can't be read with your access",
    outcome: 'grants are unknown',
  },
  notLoaded: {
    chip: 'Not loaded',
    variant: 'info',
    reason: "couldn't be loaded",
    outcome: 'grants are unknown until the next refresh',
  },
};

const problemNotice = (problem: RBACRoleProblem): Notice | null => {
  if (problem.state === 'found') {
    return null;
  }
  const { chip, variant, reason, outcome } = PROBLEMS[problem.state];
  return {
    key: `problem-${JSON.stringify(problem.role)}`,
    chip,
    variant,
    text: (
      <>
        <RefLink refValue={problem.role} /> {reason}, so{' '}
        {(problem.bindings ?? []).map((binding, index) => (
          <span key={JSON.stringify(binding)}>
            {index > 0 && ', '}
            <RefLink refValue={binding} />
          </span>
        ))}{' '}
        {outcome}.
      </>
    ),
  };
};

function Notices({ permissions }: Readonly<{ permissions: ObjectPermissions }>) {
  const notices = [
    ...(permissions.sources ?? []).flatMap(sourceNotices),
    ...(permissions.problems ?? []).flatMap((problem) => problemNotice(problem) ?? []),
  ];
  if (notices.length === 0) {
    return null;
  }
  return (
    <ul className="operator-status-rows sa-permissions-notices" aria-label="Not shown">
      {notices.map((notice) => (
        <li key={notice.key} className="operator-status-row">
          <span>
            <StatusChip variant={notice.variant}>{notice.chip}</StatusChip>
          </span>
          <span className="operator-message">{notice.text}</span>
        </li>
      ))}
    </ul>
  );
}

// The sidebar's group disclosure: the label, then a caret that turns down when open.
function DefaultGrants({ groups }: Readonly<{ groups: GrantGroup[] }>) {
  const [open, setOpen] = useState(false);
  const regionId = useId();
  if (groups.length === 0) {
    return null;
  }
  const { bindings, permissions } = countOf(groups);
  return (
    <div className="sa-permissions-defaults">
      <button
        type="button"
        className="sa-permissions-defaults-toggle"
        aria-expanded={open}
        aria-controls={regionId}
        onClick={() => setOpen((current) => !current)}
      >
        <span>{open ? 'Hide default permissions' : 'Show default permissions'}</span>
        <ChevronRightIcon width={14} height={14} className="sa-permissions-defaults-caret" />
      </button>
      {open ? (
        // The same box as a scope card; the toggle above names it.
        <div id={regionId} className="overview-card">
          <p className="sa-permissions-where">
            {plural(permissions, 'permission')} from {plural(bindings, 'built-in binding')}
          </p>
          {groups.map((group) => (
            <GrantBlock key={group.key} group={group} />
          ))}
        </div>
      ) : null}
    </div>
  );
}

// "Nothing found" is true only when every binding source was read in full and
// every role it names was read (a missing role grants nothing, so it counts);
// otherwise the notices say what is unknown.
const readInFull = (permissions: ObjectPermissions) =>
  (permissions.sources ?? []).every(
    (source) => source.state === 'ready' && !source.scope?.length
  ) && (permissions.problems ?? []).every((problem) => problem.state === 'missing');

function EmptyMessage({
  permissions,
  own,
  defaults,
}: Readonly<{ permissions: ObjectPermissions; own: number; defaults: number }>) {
  if (own > 0 || !readInFull(permissions)) {
    return null;
  }
  return (
    <p className="operator-message operator-secondary">
      {defaults > 0 ? 'No grants beyond the default permissions.' : 'No grants found.'}
    </p>
  );
}

const ServiceAccountPermissionsSection = ({
  permissions,
}: Readonly<{ permissions: ObjectPermissions }>) => {
  const groups = groupGrants(permissions.grants ?? []);
  const own = groups.filter((group) => !group.isDefault);
  const defaults = groups.filter((group) => group.isDefault);
  return (
    <FamilyDetailsSection title="Permissions">
      <Notices permissions={permissions} />
      <EmptyMessage permissions={permissions} own={own.length} defaults={defaults.length} />
      {own.length > 0 && (
        <div className="overview-card-list sa-permissions-scopes">
          {byWhere(own).map(([namespace, scopeGroups]) => (
            <ScopeCard key={namespace} namespace={namespace} groups={scopeGroups} />
          ))}
        </div>
      )}
      <DefaultGrants groups={defaults} />
    </FamilyDetailsSection>
  );
};

export default ServiceAccountPermissionsSection;
