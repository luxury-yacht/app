import {
  ApiResourcesIcon,
  AttentionIcon,
  CategoryIcon,
  type IconProps,
  IdentitiesIcon,
} from '@shared/components/icons/SharedIcons';
import type React from 'react';
import type { ClusterViewType } from './types';

// Views without an entry use the generic category icon. The sidebar and the
// command palette both read this map, so a view looks the same in each.
const CLUSTER_VIEW_ICONS: Partial<Record<ClusterViewType, React.FC<IconProps>>> = {
  attention: AttentionIcon,
  'api-resources': ApiResourcesIcon,
  identities: IdentitiesIcon,
};

export const ClusterViewIcon = ({ view, size }: { view: ClusterViewType; size: number }) => {
  const Icon = CLUSTER_VIEW_ICONS[view] ?? CategoryIcon;
  return <Icon width={size} height={size} />;
};
