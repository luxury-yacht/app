import {
  ApiResourcesIcon,
  AttentionIcon,
  BestPracticesIcon,
  BrowseIcon,
  CategoryIcon,
  EventsIcon,
  type IconProps,
  IdentitiesIcon,
  MapIcon,
} from '@shared/components/icons/SharedIcons';
import type React from 'react';
import type { ClusterViewType, NamespaceViewType } from './types';

// Views without an entry use the generic category icon. The sidebar and the
// command palette both read these maps, so a view looks the same in each.
// Browse and Events look the same in both scopes.
const SHARED_VIEW_ICONS = {
  browse: BrowseIcon,
  events: EventsIcon,
} as const satisfies Partial<Record<ClusterViewType & NamespaceViewType, React.FC<IconProps>>>;

const CLUSTER_VIEW_ICONS: Partial<Record<ClusterViewType, React.FC<IconProps>>> = {
  ...SHARED_VIEW_ICONS,
  attention: AttentionIcon,
  'best-practices': BestPracticesIcon,
  'api-resources': ApiResourcesIcon,
  identities: IdentitiesIcon,
};

const NAMESPACE_VIEW_ICONS: Partial<Record<NamespaceViewType, React.FC<IconProps>>> = {
  ...SHARED_VIEW_ICONS,
  map: MapIcon,
};

export const ClusterViewIcon = ({ view, size }: { view: ClusterViewType; size: number }) => {
  const Icon = CLUSTER_VIEW_ICONS[view] ?? CategoryIcon;
  return <Icon width={size} height={size} />;
};

export const NamespaceViewIcon = ({ view, size }: { view: NamespaceViewType; size: number }) => {
  const Icon = NAMESPACE_VIEW_ICONS[view] ?? CategoryIcon;
  return <Icon width={size} height={size} />;
};
