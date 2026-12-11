/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/Overview/shared/ManagedResourceGroups.tsx
 *
 * The objects a GitOps deployer manages (an Argo CD Application's resources, a Flux deployer's
 * inventory), grouped by kind under a heading with their count. Each family renders its own rows;
 * only objects the backend resolved in this cluster carry a ref and open, the rest stay text.
 */

import type { ResourceLink } from '@core/refresh/types';
import { ObjectPanelLink } from '@shared/components/ObjectPanelLink';
import {
  resourceLinkDisplayKind,
  resourceLinkToObjectReference,
} from '@shared/utils/resourceLinkIdentity';
import type { ReactNode } from 'react';

// Most managed objects live in one namespace (the deployer's destination or target), so only
// other namespaces are named.
const managedResourceLabel = (link: ResourceLink, defaultNamespace?: string): string => {
  const identity = link.ref ?? link.display;
  const namespace = identity?.namespace;
  return namespace && namespace !== defaultNamespace
    ? `${namespace}/${identity?.name}`
    : (identity?.name ?? '');
};

export function ManagedResourceName({
  link,
  defaultNamespace,
}: Readonly<{ link: ResourceLink; defaultNamespace?: string }>) {
  const reference = resourceLinkToObjectReference(link);
  const label = managedResourceLabel(link, defaultNamespace);
  return reference ? (
    <ObjectPanelLink objectRef={reference}>{label}</ObjectPanelLink>
  ) : (
    <span>{label}</span>
  );
}

type ManagedResourceGroup<T> = { key: string; group: string; kind: string; items: T[] };

// Groups by API group and kind in first-appearance order, which keeps the backend's order both
// between groups and within each one.
const groupManagedResources = <T,>(
  items: readonly T[],
  linkOf: (item: T) => ResourceLink
): ManagedResourceGroup<T>[] => {
  const groups = new Map<string, ManagedResourceGroup<T>>();
  for (const item of items) {
    const link = linkOf(item);
    const group = (link.ref ?? link.display)?.group ?? '';
    const kind = resourceLinkDisplayKind(link) ?? '';
    const key = `${group}/${kind}`;
    const existing = groups.get(key);
    if (existing) {
      existing.items.push(item);
    } else {
      groups.set(key, { key, group, kind, items: [item] });
    }
  }
  return [...groups.values()];
};

// A heading names the API group only when another group uses the same kind name.
const groupHeading = <T,>(group: ManagedResourceGroup<T>, groups: ManagedResourceGroup<T>[]) =>
  group.group && groups.some((other) => other !== group && other.kind === group.kind)
    ? `${group.kind} (${group.group})`
    : group.kind;

export function ManagedResourceGroups<T>({
  items,
  linkOf,
  renderGroup,
}: Readonly<{
  items: readonly T[];
  linkOf: (item: T) => ResourceLink;
  /** Renders one group's rows. */
  renderGroup: (items: readonly T[]) => ReactNode;
}>) {
  const groups = groupManagedResources(items, linkOf);
  return groups.map((group) => {
    const heading = groupHeading(group, groups);
    return (
      <fieldset key={group.key} className="operator-group" aria-label={heading}>
        <legend className="operator-subtitle">
          {heading} ({group.items.length})
        </legend>
        {renderGroup(group.items)}
      </fieldset>
    );
  });
}
