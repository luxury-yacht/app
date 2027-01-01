/**
 * frontend/src/ui/layout/Sidebar.tsx
 *
 * Module source for Sidebar.
 * Implements Sidebar logic for the UI layer.
 */

import React, { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react';
import './Sidebar.css';
import { useViewState } from '@core/contexts/ViewStateContext';
import {
  useAvailableClusterViews,
  useAvailableNamespaceViews,
} from '@core/navigation/useAvailableResourceViews';
import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { ALL_NAMESPACES_SCOPE, canNavigateNamespace } from '@modules/namespace/constants';
import { useNamespace } from '@modules/namespace/contexts/NamespaceContext';
import ClusterDataPausedState from '@shared/components/ClusterDataPausedState';
import {
  CategoryIcon,
  ChevronRightIcon,
  CloseIcon,
  ClusterOverviewIcon,
  ClusterResourcesIcon,
  CollapseSidebarIcon,
  CostIcon,
  ExpandSidebarIcon,
  type IconProps,
  NamespaceIcon,
  NamespaceOpenIcon,
  SearchIcon,
  WarningIcon,
} from '@shared/components/icons/SharedIcons';
import LoadingSpinner from '@shared/components/LoadingSpinner';
import { StatusChip, type StatusChipVariant } from '@shared/components/StatusChip';
import { ClusterViewIcon, NamespaceViewIcon } from '@ui/navigation/viewIcons';
import { useRefreshDomainHandle } from '@/core/data-access';
import { eventBus } from '@/core/events';
import {
  CLUSTER_SIDEBAR_SECTIONS,
  CLUSTER_VIEW_DESCRIPTORS,
  GLOBAL_VIEW_DESCRIPTORS,
  type NamespaceViewDescriptor,
  SIDEBAR_VIEW_GROUPS,
  type SidebarViewGroupId,
} from '@/core/navigation/viewRegistry';
import { useAutoRefreshLoadingState } from '@/core/refresh/hooks/useAutoRefreshLoadingState';
import { buildClusterRefreshScope } from '@/core/refresh/scopeSelector';
import type { AttentionSeverity } from '@/core/refresh/types';
import {
  getSidebarGroupExpanded,
  setSidebarGroupExpanded,
  sidebarGroupPreferenceKey,
} from '@/core/settings/appPreferences';
import { usePreference } from '@/core/settings/usePreference';
import type { ClusterViewType, GlobalViewType, NamespaceViewType } from '@/types/navigation/views';
import { isMacPlatform } from '@/utils/platform';
import { NamespaceScopeAddRow, useNamespaceScope } from './NamespaceScopeEditor';
import { type SidebarCursorTarget, useSidebarKeyboardControls } from './SidebarKeys';
import { useRevealSelectedSidebarGroup } from './useRevealSelectedSidebarGroup';

// A namespace row's sidebar identity (expansion state, DOM ids), keyed by
// cluster; the namespace is a selection value, not a refresh scope.
const toNamespaceKey = (clusterId: string | undefined, namespace: string): string =>
  clusterId ? `${clusterId}|${namespace}` : namespace;

const escapeAttributeSelectorValue = (value: string): string =>
  value.replace(/\\/g, '\\\\').replace(/"/g, '\\"');

const attentionBadgeVariants = {
  info: 'info',
  warning: 'warning',
  error: 'unhealthy',
} satisfies Record<AttentionSeverity, StatusChipVariant>;

const expandSelectedNamespace = (
  previous: Set<string>,
  selectedNamespaceKey: string,
  exclusive: boolean
) => {
  if (exclusive) {
    return previous.size === 1 && previous.has(selectedNamespaceKey)
      ? previous
      : new Set([selectedNamespaceKey]);
  }
  if (previous.has(selectedNamespaceKey)) {
    return previous;
  }
  const next = new Set(previous);
  next.add(selectedNamespaceKey);
  return next;
};

const scrollExpandedNamespaceIntoView = (namespaceKey: string) => {
  const escapedKey = escapeAttributeSelectorValue(namespaceKey);
  const namespaceElement = document.querySelector(`.sidebar-item[data-namespace="${escapedKey}"]`);
  const scroller = namespaceElement?.closest('.sidebar-scroll');
  const namespaceGroup = namespaceElement?.closest('.sidebar-namespace-group');
  if (!namespaceElement || !scroller || !namespaceGroup) {
    return;
  }

  const scrollerRect = scroller.getBoundingClientRect();
  // The section heading pins to the top of the scroller and covers what is under it.
  const heading = namespaceGroup.closest('.sidebar-section')?.querySelector('h3');
  const visibleTop = Math.max(scrollerRect.top, heading?.getBoundingClientRect().bottom ?? 0);
  const namespaceGroupRect = namespaceGroup.getBoundingClientRect();
  const needsScroll =
    namespaceGroupRect.top < visibleTop || namespaceGroupRect.bottom > scrollerRect.bottom;
  if (needsScroll) {
    namespaceGroup.scrollIntoView({ block: 'nearest', behavior: 'smooth' });
  }
};

type NamespaceRow = ReturnType<typeof useNamespace>['namespaces'][number];
type NamespaceScopeState = ReturnType<typeof useNamespaceScope>;
type SidebarKeyboardControls = ReturnType<typeof useSidebarKeyboardControls>;

interface SidebarNamespaceRowProps {
  availableViews: ReturnType<typeof useAvailableNamespaceViews>;
  namespace: NamespaceRow;
  selectedClusterId?: string;
  selectedNamespaceKey: string | null;
  selectedNamespaceRef: React.RefObject<HTMLButtonElement | null>;
  expandedNamespaceKeys: Set<string>;
  dimInactiveNamespaces: boolean;
  namespaceScope: NamespaceScopeState;
  keyboardActivationRef: React.RefObject<boolean>;
  clearKeyboardPreview: () => void;
  buildSidebarItemClassName: SidebarKeyboardControls['buildSidebarItemClassName'];
  isTargetSelected: SidebarKeyboardControls['isTargetSelected'];
  onNamespaceSelect: (scope: string, clusterId?: string) => void;
  onNamespaceViewSelect: (scope: string, view: NamespaceViewType, clusterId?: string) => void;
}

const getNamespaceViews = (scope: string, views: ReturnType<typeof useAvailableNamespaceViews>) =>
  scope === ALL_NAMESPACES_SCOPE ? views.filter((view) => view.supportsAllNamespaces) : views;

type SidebarViewLayout<View, Group> = Array<
  | { readonly view: View; readonly group?: undefined }
  | { readonly group: Group; readonly views: View[] }
>;

// Lays views out in descriptor order, drawing each group where its first view falls.
const layoutSidebarViews = <
  View extends { readonly sidebarGroup: string },
  Group extends { readonly id: string },
>(
  views: readonly View[],
  groups: readonly Group[]
): SidebarViewLayout<View, Group> => {
  const layout: SidebarViewLayout<View, Group> = [];
  for (const view of views) {
    const group = groups.find((candidate) => candidate.id === view.sidebarGroup);
    if (!group) {
      layout.push({ view });
    } else if (!layout.some((entry) => entry.group === group)) {
      layout.push({ group, views: views.filter((item) => item.sidebarGroup === group.id) });
    }
  }
  return layout;
};

const sidebarViewLabel = (view: { readonly label: string; readonly sidebarLabel?: string }) =>
  view.sidebarLabel ?? view.label;

const getNamespaceStatusTitle = (status: NamespaceRow['scopeStatus']) =>
  status === 'not-found'
    ? 'Namespace not found on the cluster.'
    : 'Cannot read the Namespace object. You may still have access to resources inside it.';

const SidebarNamespaceStatus = ({ status }: { status: NamespaceRow['scopeStatus'] }) => {
  if (!status) {
    return null;
  }
  return (
    <span className="namespace-scope-flag" title={getNamespaceStatusTitle(status)}>
      <WarningIcon width={16} height={16} />
    </span>
  );
};

const SidebarNamespaceRemove = ({
  namespace,
  scope,
  namespaceScope,
}: {
  namespace: NamespaceRow;
  scope: string;
  namespaceScope: NamespaceScopeState;
}) => {
  if (!namespaceScope.scope.includes(namespace.name) || scope === ALL_NAMESPACES_SCOPE) {
    return null;
  }
  return (
    <button
      type="button"
      className="namespace-scope-remove"
      title={`Remove "${namespace.name}" from accessible namespaces`}
      disabled={namespaceScope.saving}
      onClick={(event) => {
        event.stopPropagation();
        event.currentTarget
          .closest('.namespaces-section')
          ?.querySelector<HTMLElement>('h3 .sidebar-header-action')
          ?.focus();
        namespaceScope.removeNamespace(namespace.name);
      }}
    >
      <CloseIcon width={12} height={12} />
    </button>
  );
};

interface SidebarNamespaceViewsProps {
  availableViews: ReturnType<typeof useAvailableNamespaceViews>;
  isExpanded: boolean;
  namespaceViewsId: string;
  namespaceKey: string;
  scope: string;
  selectedClusterId?: string;
  keyboardActivationRef: React.RefObject<boolean>;
  clearKeyboardPreview: () => void;
  buildSidebarItemClassName: SidebarKeyboardControls['buildSidebarItemClassName'];
  isTargetSelected: SidebarKeyboardControls['isTargetSelected'];
  onNamespaceViewSelect: (scope: string, view: NamespaceViewType, clusterId?: string) => void;
}

type NamespaceViewControls = Pick<
  SidebarNamespaceViewsProps,
  | 'namespaceKey'
  | 'scope'
  | 'selectedClusterId'
  | 'keyboardActivationRef'
  | 'clearKeyboardPreview'
  | 'buildSidebarItemClassName'
  | 'isTargetSelected'
  | 'onNamespaceViewSelect'
>;

const SidebarNamespaceView = ({
  view,
  ...controls
}: Readonly<
  NamespaceViewControls & {
    view: NamespaceViewDescriptor;
  }
>) => {
  const target = {
    kind: 'namespace-view',
    namespace: controls.namespaceKey,
    view: view.id,
  } as const;
  return (
    <button
      type="button"
      className={controls.buildSidebarItemClassName(
        view.sidebarGroup === 'primary'
          ? ['sidebar-item', 'indented']
          : ['sidebar-item', 'indented', 'nested'],
        target
      )}
      onClick={(event) => {
        event.stopPropagation();
        if (!controls.keyboardActivationRef.current) {
          controls.clearKeyboardPreview();
        }
        controls.onNamespaceViewSelect(controls.scope, view.id, controls.selectedClusterId);
      }}
      data-sidebar-focusable="true"
      data-sidebar-target-kind="namespace-view"
      data-sidebar-target-namespace={controls.namespaceKey}
      data-sidebar-target-view={view.id}
      tabIndex={-1}
      aria-current={controls.isTargetSelected(target) ? 'page' : undefined}
    >
      <NamespaceViewIcon view={view.id} size={14} />
      <span>{sidebarViewLabel(view)}</span>
    </button>
  );
};

const SidebarNamespaceViews = ({
  availableViews,
  isExpanded,
  namespaceViewsId,
  namespaceKey,
  scope,
  selectedClusterId,
  keyboardActivationRef,
  clearKeyboardPreview,
  buildSidebarItemClassName,
  isTargetSelected,
  onNamespaceViewSelect,
}: SidebarNamespaceViewsProps) => {
  const expandedViewsRef = useRef<HTMLDivElement>(null);
  const views = getNamespaceViews(scope, availableViews);
  const selectedView = views.find((view) =>
    isTargetSelected({ kind: 'namespace-view', namespace: namespaceKey, view: view.id })
  );
  useRevealSelectedSidebarGroup('namespace', selectedView);

  useEffect(() => {
    if (!isExpanded) {
      return;
    }
    const expandedViews = expandedViewsRef.current;
    if (!expandedViews) {
      return;
    }
    const handleAnimationEnd = (event: AnimationEvent) => {
      if (event.target instanceof HTMLElement && event.target.classList.contains('sidebar-views')) {
        scrollExpandedNamespaceIntoView(namespaceKey);
      }
    };
    expandedViews.addEventListener('animationend', handleAnimationEnd);
    return () => expandedViews.removeEventListener('animationend', handleAnimationEnd);
  }, [isExpanded, namespaceKey]);

  if (!isExpanded) {
    return null;
  }
  const controls = {
    namespaceKey,
    scope,
    selectedClusterId,
    keyboardActivationRef,
    clearKeyboardPreview,
    buildSidebarItemClassName,
    isTargetSelected,
    onNamespaceViewSelect,
  };
  return (
    <div ref={expandedViewsRef} className="sidebar-views" id={namespaceViewsId}>
      {layoutSidebarViews(views, SIDEBAR_VIEW_GROUPS.namespace).map((entry) =>
        entry.group ? (
          <SidebarViewGroup
            key={entry.group.id}
            label={entry.group.label}
            target={{ kind: 'namespace-group-toggle', namespace: namespaceKey, id: entry.group.id }}
            regionId={`${namespaceViewsId}-${entry.group.id}`}
            buildSidebarItemClassName={buildSidebarItemClassName}
          >
            {entry.views.map((view) => (
              <SidebarNamespaceView key={view.id} view={view} {...controls} />
            ))}
          </SidebarViewGroup>
        ) : (
          <SidebarNamespaceView key={entry.view.id} view={entry.view} {...controls} />
        )
      )}
    </div>
  );
};

const SidebarNamespaceRow = ({
  availableViews,
  namespace,
  selectedClusterId,
  selectedNamespaceKey,
  selectedNamespaceRef,
  expandedNamespaceKeys,
  dimInactiveNamespaces,
  namespaceScope,
  keyboardActivationRef,
  clearKeyboardPreview,
  buildSidebarItemClassName,
  isTargetSelected,
  onNamespaceSelect,
  onNamespaceViewSelect,
}: SidebarNamespaceRowProps) => {
  const scope = namespace.scope ?? namespace.name;
  const namespaceKey = toNamespaceKey(selectedClusterId, scope);
  const inaccessible = !canNavigateNamespace(namespace);
  const isExpanded = !inaccessible && expandedNamespaceKeys.has(namespaceKey);
  const namespaceViewsId = `sidebar-namespace-${encodeURIComponent(namespaceKey)}-views`;
  const isDimmed = dimInactiveNamespaces && !namespace.hasWorkloads && !namespace.workloadsUnknown;
  const handleToggle = () => {
    if (!keyboardActivationRef.current) {
      clearKeyboardPreview();
    }
    if (!inaccessible) {
      onNamespaceSelect(scope, selectedClusterId);
    }
  };

  return (
    <div className="sidebar-namespace-group">
      <div className="sidebar-item-row">
        <button
          type="button"
          ref={selectedNamespaceKey === namespaceKey ? selectedNamespaceRef : null}
          className={buildSidebarItemClassName(
            [
              'sidebar-item',
              inaccessible ? 'scope-inaccessible' : '',
              isDimmed ? 'dimmed' : '',
            ].filter(Boolean),
            { kind: 'namespace-toggle', namespace: namespaceKey }
          )}
          data-namespace={namespaceKey}
          onClick={handleToggle}
          data-sidebar-focusable={inaccessible ? undefined : 'true'}
          data-sidebar-target-kind="namespace-toggle"
          data-sidebar-target-namespace={namespaceKey}
          title={namespace.details || undefined}
          tabIndex={-1}
          disabled={inaccessible}
          aria-expanded={inaccessible ? undefined : isExpanded}
          aria-controls={inaccessible ? undefined : namespaceViewsId}
        >
          {isExpanded ? (
            <NamespaceOpenIcon width={14} height={14} />
          ) : (
            <NamespaceIcon width={14} height={14} />
          )}
          <span>{namespace.name}</span>
          <SidebarNamespaceStatus status={namespace.scopeStatus} />
        </button>
        <SidebarNamespaceRemove
          namespace={namespace}
          scope={scope}
          namespaceScope={namespaceScope}
        />
      </div>
      <SidebarNamespaceViews
        availableViews={availableViews}
        isExpanded={isExpanded}
        namespaceViewsId={namespaceViewsId}
        namespaceKey={namespaceKey}
        scope={scope}
        selectedClusterId={selectedClusterId}
        keyboardActivationRef={keyboardActivationRef}
        clearKeyboardPreview={clearKeyboardPreview}
        buildSidebarItemClassName={buildSidebarItemClassName}
        isTargetSelected={isTargetSelected}
        onNamespaceViewSelect={onNamespaceViewSelect}
      />
    </div>
  );
};

const SidebarToggle = ({
  isCollapsed,
  shortcut,
  onToggle,
}: {
  isCollapsed: boolean;
  shortcut: string;
  onToggle: () => void;
}) => (
  <button
    type="button"
    className="sidebar-toggle"
    onClick={onToggle}
    title={`${isCollapsed ? 'Show' : 'Hide'} Sidebar (${shortcut})`}
    aria-label={isCollapsed ? 'Show Sidebar' : 'Hide Sidebar'}
  >
    {isCollapsed ? (
      <ExpandSidebarIcon width={20} height={20} />
    ) : (
      <CollapseSidebarIcon width={20} height={20} />
    )}
  </button>
);

interface GlobalSidebarSectionProps {
  show: boolean;
  buildSidebarItemClassName: SidebarKeyboardControls['buildSidebarItemClassName'];
  isTargetSelected: SidebarKeyboardControls['isTargetSelected'];
  onSelect: (view: GlobalViewType) => void;
}

const GlobalSidebarSection = ({
  show,
  buildSidebarItemClassName,
  isTargetSelected,
  onSelect,
}: GlobalSidebarSectionProps) => {
  if (!show) {
    return null;
  }
  return (
    <div className="sidebar-section">
      <h3>Global</h3>
      <div className="cluster-items">
        {GLOBAL_VIEW_DESCRIPTORS.map((view) => (
          <button
            type="button"
            key={view.id}
            className={buildSidebarItemClassName(['sidebar-item'], {
              kind: 'global-view',
              view: view.id,
            })}
            onClick={() => onSelect(view.id)}
            data-sidebar-focusable="true"
            data-sidebar-scope="global"
            data-sidebar-target-kind="global-view"
            data-sidebar-target-view={view.id}
            tabIndex={-1}
            aria-current={
              isTargetSelected({ kind: 'global-view', view: view.id }) ? 'page' : undefined
            }
          >
            <CategoryIcon width={14} height={14} />
            <span>{view.label}</span>
          </button>
        ))}
      </div>
    </div>
  );
};

type ClusterViewDescriptor = (typeof CLUSTER_VIEW_DESCRIPTORS)[number];
type AttentionCounts = Record<AttentionSeverity, number>;

const SidebarAttentionBadges = ({ counts }: { counts?: AttentionCounts }) => {
  if (!counts) {
    return null;
  }
  return (
    <span className="sidebar-attention-badges">
      {(['info', 'warning', 'error'] as const).map((severity) => {
        const count = counts[severity];
        if (count === 0) {
          return null;
        }
        return (
          <span
            key={severity}
            className="sidebar-attention-badge-wrapper"
            aria-hidden="true"
            title={`${count} ${severity} finding${count === 1 ? '' : 's'}`}
          >
            <StatusChip
              variant={attentionBadgeVariants[severity]}
              className={`sidebar-attention-badge sidebar-attention-badge--${severity}`}
            >
              {count}
            </StatusChip>
          </span>
        );
      })}
    </span>
  );
};

interface ClusterViewControls {
  buildSidebarItemClassName: SidebarKeyboardControls['buildSidebarItemClassName'];
  isTargetSelected: SidebarKeyboardControls['isTargetSelected'];
  onSelect: (view: ClusterViewType) => void;
}

const ClusterSidebarView = ({
  view,
  indented = false,
  ...controls
}: ClusterViewControls & {
  view: ClusterViewDescriptor;
  indented?: boolean;
}) => (
  <button
    type="button"
    className={controls.buildSidebarItemClassName(
      indented ? ['sidebar-item', 'indented'] : ['sidebar-item'],
      { kind: 'cluster-view', view: view.id }
    )}
    onClick={() => controls.onSelect(view.id)}
    data-sidebar-focusable="true"
    data-sidebar-target-kind="cluster-view"
    data-sidebar-target-view={view.id}
    tabIndex={-1}
    aria-current={
      controls.isTargetSelected({ kind: 'cluster-view', view: view.id }) ? 'page' : undefined
    }
  >
    <ClusterViewIcon view={view.id} size={14} />
    <span>{sidebarViewLabel(view)}</span>
  </button>
);

type SidebarGroupTarget = Extract<
  SidebarCursorTarget,
  { kind: 'cluster-toggle' | 'namespace-group-toggle' }
>;

const sidebarGroupKey = (target: SidebarGroupTarget) =>
  target.kind === 'cluster-toggle'
    ? sidebarGroupPreferenceKey('cluster', target.id)
    : sidebarGroupPreferenceKey('namespace', target.id);

const toggleSidebarGroup = (target: SidebarGroupTarget) => {
  if (target.kind === 'cluster-toggle') {
    setSidebarGroupExpanded('cluster', target.id, !getSidebarGroupExpanded('cluster', target.id));
  } else {
    setSidebarGroupExpanded(
      'namespace',
      target.id,
      !getSidebarGroupExpanded('namespace', target.id)
    );
  }
};

// Groups without an entry share the resource-stack icon.
const SIDEBAR_GROUP_ICONS: Partial<Record<SidebarViewGroupId, React.FC<IconProps>>> = {
  cost: CostIcon,
};

const SidebarViewGroup = ({
  label,
  target,
  regionId,
  buildSidebarItemClassName,
  children,
}: Readonly<{
  label: string;
  target: SidebarGroupTarget;
  regionId: string;
  buildSidebarItemClassName: SidebarKeyboardControls['buildSidebarItemClassName'];
  children: React.ReactNode;
}>) => {
  const expanded = usePreference(sidebarGroupKey(target));
  const namespaced = target.kind === 'namespace-group-toggle';
  const GroupIcon = SIDEBAR_GROUP_ICONS[target.id] ?? ClusterResourcesIcon;
  return (
    <div className="sidebar-view-group">
      <button
        type="button"
        className={buildSidebarItemClassName(
          namespaced
            ? ['sidebar-item', 'header', 'clickable', 'indented']
            : ['sidebar-item', 'header', 'clickable'],
          target
        )}
        onClick={() => toggleSidebarGroup(target)}
        data-sidebar-focusable="true"
        data-sidebar-target-kind={target.kind}
        data-sidebar-target-id={target.id}
        data-sidebar-target-namespace={namespaced ? target.namespace : undefined}
        tabIndex={-1}
        aria-expanded={expanded}
        aria-controls={regionId}
      >
        <GroupIcon width={14} height={14} />
        <span>{label}</span>
        <ChevronRightIcon width={14} height={14} className="sidebar-group-caret" />
      </button>
      {expanded ? (
        <div className="sidebar-views" id={regionId}>
          {children}
        </div>
      ) : null}
    </div>
  );
};

interface ClusterSidebarSectionProps extends ClusterViewControls {
  hidden: boolean;
  elementIdPrefix: string;
  attentionView?: ClusterViewDescriptor;
  attentionCounts?: AttentionCounts;
  attentionAriaLabel?: string;
  views: ClusterViewDescriptor[];
  onOverviewSelect: () => void;
  onAttentionSelect: (view: ClusterViewType) => void;
}

type ClusterLeadEntriesProps = Pick<
  ClusterSidebarSectionProps,
  | 'buildSidebarItemClassName'
  | 'isTargetSelected'
  | 'attentionView'
  | 'attentionCounts'
  | 'attentionAriaLabel'
  | 'onOverviewSelect'
  | 'onAttentionSelect'
>;

// Overview and Attention lead the first cluster section.
const ClusterLeadEntries = (props: ClusterLeadEntriesProps) => (
  <>
    <button
      type="button"
      className={props.buildSidebarItemClassName(['sidebar-item'], { kind: 'overview' })}
      onClick={props.onOverviewSelect}
      data-sidebar-focusable="true"
      data-sidebar-target-kind="overview"
      tabIndex={-1}
      aria-current={props.isTargetSelected({ kind: 'overview' }) ? 'page' : undefined}
    >
      <ClusterOverviewIcon width={14} height={14} />
      <span>Overview</span>
    </button>
    {props.attentionView ? (
      <button
        type="button"
        className={props.buildSidebarItemClassName(['sidebar-item'], {
          kind: 'cluster-view',
          view: props.attentionView.id,
        })}
        onClick={() => props.onAttentionSelect(props.attentionView?.id ?? 'attention')}
        data-sidebar-focusable="true"
        data-sidebar-target-kind="cluster-view"
        data-sidebar-target-view={props.attentionView.id}
        tabIndex={-1}
        aria-label={props.attentionAriaLabel}
        aria-current={
          props.isTargetSelected({ kind: 'cluster-view', view: props.attentionView.id })
            ? 'page'
            : undefined
        }
      >
        <ClusterViewIcon view={props.attentionView.id} size={14} />
        <span className="sidebar-attention-label">{props.attentionView.label}</span>
        <SidebarAttentionBadges counts={props.attentionCounts} />
      </button>
    ) : null}
  </>
);

const ClusterSectionViews = ({ views, ...props }: ClusterSidebarSectionProps) => (
  <>
    {layoutSidebarViews(views, SIDEBAR_VIEW_GROUPS.cluster).map((entry) =>
      entry.group ? (
        <SidebarViewGroup
          key={entry.group.id}
          label={entry.group.label}
          target={{ kind: 'cluster-toggle', id: entry.group.id }}
          regionId={`${props.elementIdPrefix}-sidebar-cluster-${entry.group.id}-views`}
          buildSidebarItemClassName={props.buildSidebarItemClassName}
        >
          {entry.views.map((view) => (
            <ClusterSidebarView key={view.id} view={view} indented {...props} />
          ))}
        </SidebarViewGroup>
      ) : (
        <ClusterSidebarView
          key={entry.view.id}
          view={entry.view}
          buildSidebarItemClassName={props.buildSidebarItemClassName}
          isTargetSelected={props.isTargetSelected}
          onSelect={props.onSelect}
        />
      )
    )}
  </>
);

const ClusterSidebarSections = (props: ClusterSidebarSectionProps) => {
  const selectedView = props.views.find((view) =>
    props.isTargetSelected({ kind: 'cluster-view', view: view.id })
  );
  useRevealSelectedSidebarGroup('cluster', selectedView);
  return (
    <>
      {CLUSTER_SIDEBAR_SECTIONS.map((section, index) => (
        <div key={section.id} className="sidebar-section" hidden={props.hidden}>
          <h3>{section.label}</h3>
          <div className="cluster-items">
            {index === 0 ? <ClusterLeadEntries {...props} /> : null}
            <ClusterSectionViews
              {...props}
              views={props.views.filter((view) => view.sidebarSection === section.id)}
            />
          </div>
        </div>
      ))}
    </>
  );
};

interface NamespaceSidebarSectionProps {
  hidden: boolean;
  shortcut: string;
  permissionDenied: boolean;
  loading: boolean;
  paused: boolean;
  namespaces: NamespaceRow[];
  selectedClusterId?: string;
  selectedNamespaceKey: string | null;
  selectedNamespaceRef: React.RefObject<HTMLButtonElement | null>;
  expandedNamespaceKeys: Set<string>;
  dimInactiveNamespaces: boolean;
  namespaceScope: NamespaceScopeState;
  keyboardActivationRef: React.RefObject<boolean>;
  clearKeyboardPreview: () => void;
  buildSidebarItemClassName: SidebarKeyboardControls['buildSidebarItemClassName'];
  isTargetSelected: SidebarKeyboardControls['isTargetSelected'];
  onNamespaceSelect: (scope: string, clusterId?: string) => void;
  onNamespaceViewSelect: (scope: string, view: NamespaceViewType, clusterId?: string) => void;
}

type NamespaceSidebarContentProps = Omit<NamespaceSidebarSectionProps, 'hidden' | 'shortcut'>;

const NamespaceSidebarContent = (props: NamespaceSidebarContentProps) => {
  const availableViews = useAvailableNamespaceViews(props.selectedClusterId);
  if (props.permissionDenied) {
    return (
      <>
        <div className="sidebar-empty-message">
          Insufficient permission to list namespaces. You may manually add the namespaces you are
          allowed to access:
        </div>
        <NamespaceScopeAddRow state={props.namespaceScope} />
      </>
    );
  }
  if (props.loading) {
    return <LoadingSpinner message="Loading namespaces..." />;
  }
  if (props.paused) {
    return <ClusterDataPausedState className="sidebar-empty-message" />;
  }
  return (
    <>
      {props.namespaces.map((namespace) => (
        <SidebarNamespaceRow
          availableViews={availableViews}
          key={toNamespaceKey(props.selectedClusterId, namespace.scope ?? namespace.name)}
          namespace={namespace}
          selectedClusterId={props.selectedClusterId}
          selectedNamespaceKey={props.selectedNamespaceKey}
          selectedNamespaceRef={props.selectedNamespaceRef}
          expandedNamespaceKeys={props.expandedNamespaceKeys}
          dimInactiveNamespaces={props.dimInactiveNamespaces}
          namespaceScope={props.namespaceScope}
          keyboardActivationRef={props.keyboardActivationRef}
          clearKeyboardPreview={props.clearKeyboardPreview}
          buildSidebarItemClassName={props.buildSidebarItemClassName}
          isTargetSelected={props.isTargetSelected}
          onNamespaceSelect={props.onNamespaceSelect}
          onNamespaceViewSelect={props.onNamespaceViewSelect}
        />
      ))}
      {props.namespaceScope.scope.length > 0 ? (
        <NamespaceScopeAddRow state={props.namespaceScope} />
      ) : null}
    </>
  );
};

const NamespaceSidebarSection = (props: NamespaceSidebarSectionProps) => (
  <div className="sidebar-section namespaces-section" hidden={props.hidden}>
    <h3>
      Namespaces{' '}
      <button
        type="button"
        className="sidebar-header-action"
        title={`Select namespace (${props.shortcut})`}
        aria-label="Select namespace"
        onClick={() => eventBus.emit('command-palette:open-namespaces')}
      >
        <SearchIcon width={12} height={12} />
      </button>
    </h3>
    <NamespaceSidebarContent {...props} />
  </div>
);

interface SidebarExpandedContentProps {
  isCollapsed: boolean;
  globalSection: React.ReactNode;
  clusterSection: React.ReactNode;
  namespaceSection: React.ReactNode;
}

const SidebarExpandedContent = ({
  isCollapsed,
  globalSection,
  clusterSection,
  namespaceSection,
}: SidebarExpandedContentProps) => {
  if (isCollapsed) {
    return null;
  }
  return (
    <div className="sidebar-scroll">
      {globalSection}
      {clusterSection}
      {namespaceSection}
    </div>
  );
};

const buildAttentionAriaLabel = (
  attentionView: ClusterViewDescriptor | undefined,
  counts: AttentionCounts | undefined
) => {
  if (!attentionView || !counts) {
    return attentionView?.label;
  }
  const warningLabel = counts.warning === 1 ? 'warning' : 'warnings';
  const errorLabel = counts.error === 1 ? 'error' : 'errors';
  return `${attentionView.label}: ${counts.info} info, ${counts.warning} ${warningLabel}, ${counts.error} ${errorLabel}`;
};

const buildSidebarClassName = (isCollapsed: boolean, isKeyboardNavActive: boolean) =>
  ['sidebar', isCollapsed && 'collapsed', isKeyboardNavActive && 'keyboard-mode']
    .filter(Boolean)
    .join(' ');

const getNamespaceDisplayState = (
  namespaceLoading: boolean,
  permissionDenied: boolean,
  suppressPassiveLoading: boolean,
  hasNamespaceData: boolean
) => {
  const loading = namespaceLoading && !permissionDenied;
  return {
    loading,
    paused: suppressPassiveLoading && !loading && !hasNamespaceData && !permissionDenied,
  };
};

const getSidebarShortcuts = () =>
  isMacPlatform()
    ? { sidebar: '⌘B', namespace: '⇧⌘N' }
    : { sidebar: 'Ctrl+B', namespace: 'Ctrl+Shift+N' };

const optionalClusterId = (clusterId: string | undefined) => clusterId || undefined;

function Sidebar() {
  const elementIdPrefix = useId();
  const {
    namespaces,
    namespaceLoading,
    namespacesPermissionDenied,
    setSelectedNamespace,
    selectedNamespace,
    selectedNamespaceClusterId,
  } = useNamespace();
  const { suppressPassiveLoading } = useAutoRefreshLoadingState();
  const { selectedClusterId, selectedClusterIds } = useKubeconfig();
  // The active cluster's "accessible namespaces" scope
  // (docs/architecture/namespace-scope.md): the namespaces section doubles as its
  // inline editor when a scope is set or the cluster-wide list is denied.
  const namespaceScope = useNamespaceScope(optionalClusterId(selectedClusterId));
  const dimInactiveNamespaces = usePreference('dimInactiveNamespaces');
  const exclusiveNamespaces = usePreference('exclusiveNamespaces');
  // The namespaces domain is the ONLY membership source. It is
  // permission-gated backend-side: without list permission it fails fast and
  // the sidebar renders the permission message — no catalog inference (manual
  // namespace entry is managed by the inline scope editor).
  const viewState = useViewState();
  const showGlobalViews = selectedClusterIds.length > 1 && viewState.viewType === 'global';
  const [expandedNamespaceKeys, setExpandedNamespaceKeys] = useState<Set<string>>(() => new Set());
  const [lastExpandedNamespaceKey, setLastExpandedNamespaceKey] = useState<string | null>(null);

  const width = viewState.isSidebarVisible ? viewState.sidebarWidth : 50;
  const isCollapsed = !viewState.isSidebarVisible;
  const attentionScope = buildClusterRefreshScope('cluster-attention', selectedClusterId);
  const attentionBadgesEnabled = Boolean(attentionScope) && viewState.viewType !== 'global';
  const { data: attentionData } = useRefreshDomainHandle({
    domain: 'cluster-attention',
    scope: attentionScope,
    enabled: attentionBadgesEnabled,
    preserveState: true,
  });
  const sidebarSelection = viewState.sidebarSelection;
  const selectedNamespaceRef = useRef<HTMLButtonElement>(null);
  const sidebarRef = useRef<HTMLDivElement>(null);

  const hasNamespaceData = !namespaceLoading && namespaces.some((item) => !item.isSynthetic);

  const resolvedSelectionClusterId = selectedNamespaceClusterId ?? selectedClusterId;
  const selectedNamespaceKey = useMemo(() => {
    if (!selectedNamespace) {
      return null;
    }
    return toNamespaceKey(resolvedSelectionClusterId, selectedNamespace);
  }, [resolvedSelectionClusterId, selectedNamespace]);

  const getCurrentSelectionTarget = useCallback((): SidebarCursorTarget | null => {
    // Global keeps the cluster's own selection, so it is checked first.
    if (viewState.viewType === 'global') {
      return { kind: 'global-view', view: viewState.activeGlobalTab };
    }
    if (sidebarSelection?.type === 'overview') {
      return { kind: 'overview' };
    }
    if (viewState.viewType === 'cluster' && viewState.activeClusterTab) {
      return { kind: 'cluster-view', view: viewState.activeClusterTab };
    }
    if (
      sidebarSelection?.type === 'namespace' &&
      sidebarSelection.value &&
      viewState.activeNamespaceTab &&
      selectedNamespaceKey
    ) {
      return {
        kind: 'namespace-view',
        namespace: selectedNamespaceKey,
        view: viewState.activeNamespaceTab,
      };
    }
    return null;
  }, [
    sidebarSelection,
    viewState.activeClusterTab,
    viewState.activeGlobalTab,
    viewState.activeNamespaceTab,
    viewState.viewType,
    selectedNamespaceKey,
  ]);

  const {
    buildSidebarItemClassName,
    isTargetSelected,
    isKeyboardNavActive,
    setPendingSelection,
    keyboardActivationRef,
    clearKeyboardPreview,
  } = useSidebarKeyboardControls({ sidebarRef, isCollapsed, getCurrentSelectionTarget });

  // Cluster views include optional families discovered in the active cluster.
  const attentionView = CLUSTER_VIEW_DESCRIPTORS.find((view) => view.id === 'attention');
  const clusterViews = useAvailableClusterViews(selectedClusterId).filter(
    (view) => view.id !== 'attention'
  );

  // Scroll selected namespace into view when it changes
  useEffect(() => {
    if (selectedNamespaceRef.current && selectedNamespaceKey) {
      selectedNamespaceRef.current.scrollIntoView({
        block: 'nearest',
        behavior: 'smooth',
      });
    }
  }, [selectedNamespaceKey]);

  // Keep expanded namespace in sync with the current selection key.
  useEffect(() => {
    if (selectedNamespaceKey && sidebarSelection?.type === 'namespace') {
      setLastExpandedNamespaceKey(selectedNamespaceKey);
      setExpandedNamespaceKeys((previous) =>
        expandSelectedNamespace(previous, selectedNamespaceKey, exclusiveNamespaces)
      );
    }
  }, [exclusiveNamespaces, selectedNamespaceKey, sidebarSelection]);

  // When switching back to exclusive expansion, keep the active namespace open
  // when possible and collapse any other expanded namespace groups.
  useEffect(() => {
    if (!exclusiveNamespaces) {
      return;
    }
    if (expandedNamespaceKeys.size <= 1) {
      return;
    }
    const selectedExpanded =
      selectedNamespaceKey && expandedNamespaceKeys.has(selectedNamespaceKey);
    const namespaceToKeep = selectedExpanded
      ? selectedNamespaceKey
      : Array.from(expandedNamespaceKeys)[0];
    setLastExpandedNamespaceKey(namespaceToKeep);
    setExpandedNamespaceKeys(new Set([namespaceToKeep]));
  }, [exclusiveNamespaces, expandedNamespaceKeys, selectedNamespaceKey]);

  // Scroll to show expanded namespace whenever it changes
  useEffect(() => {
    if (!lastExpandedNamespaceKey) {
      return;
    }
    const scrollTimer = setTimeout(
      () => scrollExpandedNamespaceIntoView(lastExpandedNamespaceKey),
      200
    );
    return () => clearTimeout(scrollTimer);
  }, [lastExpandedNamespaceKey]);

  const handleClusterViewSelect = (view: ClusterViewType) => {
    setPendingSelection({ kind: 'cluster-view', view });
    viewState.setActiveClusterView(view);
    viewState.setViewType('cluster');
    viewState.setSidebarSelection({ type: 'cluster', value: 'cluster' });
  };

  const handleGlobalItemSelect = (view: GlobalViewType) => {
    if (!keyboardActivationRef.current) {
      clearKeyboardPreview();
    }
    setPendingSelection({ kind: 'global-view', view });
    viewState.navigateToGlobal(view);
  };

  const handleOverviewSelect = () => {
    if (!keyboardActivationRef.current) {
      clearKeyboardPreview();
    }
    setPendingSelection({ kind: 'overview' });
    viewState.setViewType('overview');
    viewState.setSidebarSelection({ type: 'overview', value: 'overview' });
  };

  const handleResourceViewSelect = (view: ClusterViewType) => {
    if (!keyboardActivationRef.current) {
      clearKeyboardPreview();
    }
    handleClusterViewSelect(view);
  };

  const handleNamespaceSelect = (selectedNamespaceScope: string, clusterId?: string) => {
    const namespaceKey = toNamespaceKey(clusterId, selectedNamespaceScope);
    // Toggle expansion only; namespace selection happens when a view is chosen.
    const isExpanded = expandedNamespaceKeys.has(namespaceKey);
    if (isExpanded) {
      if (lastExpandedNamespaceKey === namespaceKey) {
        setLastExpandedNamespaceKey(null);
      }
    } else {
      setLastExpandedNamespaceKey(namespaceKey);
    }

    setExpandedNamespaceKeys((previous) => {
      if (previous.has(namespaceKey)) {
        const next = new Set(previous);
        next.delete(namespaceKey);
        return next;
      }

      return expandSelectedNamespace(previous, namespaceKey, exclusiveNamespaces);
    });
  };

  const handleNamespaceViewSelect = (
    viewNamespaceScope: string,
    view: NamespaceViewType,
    clusterId?: string
  ) => {
    const namespaceKey = toNamespaceKey(clusterId, viewNamespaceScope);
    setPendingSelection({ kind: 'namespace-view', namespace: namespaceKey, view });
    setSelectedNamespace(viewNamespaceScope, clusterId);

    if (
      viewState.sidebarSelection?.type !== 'namespace' ||
      viewState.sidebarSelection?.value !== viewNamespaceScope
    ) {
      viewState.onNamespaceSelect(viewNamespaceScope);
    } else {
      viewState.setViewType('namespace');
      viewState.setSidebarSelection({ type: 'namespace', value: viewNamespaceScope });
    }

    viewState.setActiveNamespaceTab(view);
  };

  const namespaceDisplayState = getNamespaceDisplayState(
    namespaceLoading,
    namespacesPermissionDenied,
    suppressPassiveLoading,
    hasNamespaceData
  );
  const shortcuts = getSidebarShortcuts();
  const attentionCounts = attentionData?.severityCounts;
  const attentionAriaLabel = buildAttentionAriaLabel(attentionView, attentionCounts);

  return (
    <nav
      className={buildSidebarClassName(isCollapsed, isKeyboardNavActive)}
      style={{ width: `${width}px` }}
      ref={sidebarRef}
      tabIndex={isCollapsed ? -1 : 0}
      data-app-region="sidebar"
    >
      <div className="sidebar-content">
        <SidebarToggle
          isCollapsed={isCollapsed}
          shortcut={shortcuts.sidebar}
          onToggle={viewState.toggleSidebar}
        />
        <SidebarExpandedContent
          isCollapsed={isCollapsed}
          globalSection={
            <GlobalSidebarSection
              show={showGlobalViews}
              buildSidebarItemClassName={buildSidebarItemClassName}
              isTargetSelected={isTargetSelected}
              onSelect={handleGlobalItemSelect}
            />
          }
          clusterSection={
            <ClusterSidebarSections
              hidden={viewState.viewType === 'global'}
              elementIdPrefix={elementIdPrefix}
              attentionView={attentionView}
              attentionCounts={attentionCounts}
              attentionAriaLabel={attentionAriaLabel}
              views={clusterViews}
              buildSidebarItemClassName={buildSidebarItemClassName}
              isTargetSelected={isTargetSelected}
              onOverviewSelect={handleOverviewSelect}
              onAttentionSelect={handleClusterViewSelect}
              onSelect={handleResourceViewSelect}
            />
          }
          namespaceSection={
            <NamespaceSidebarSection
              hidden={viewState.viewType === 'global'}
              shortcut={shortcuts.namespace}
              permissionDenied={namespacesPermissionDenied}
              loading={namespaceDisplayState.loading}
              paused={namespaceDisplayState.paused}
              namespaces={namespaces}
              selectedClusterId={selectedClusterId}
              selectedNamespaceKey={selectedNamespaceKey}
              selectedNamespaceRef={selectedNamespaceRef}
              expandedNamespaceKeys={expandedNamespaceKeys}
              dimInactiveNamespaces={dimInactiveNamespaces}
              namespaceScope={namespaceScope}
              keyboardActivationRef={keyboardActivationRef}
              clearKeyboardPreview={clearKeyboardPreview}
              buildSidebarItemClassName={buildSidebarItemClassName}
              isTargetSelected={isTargetSelected}
              onNamespaceSelect={handleNamespaceSelect}
              onNamespaceViewSelect={handleNamespaceViewSelect}
            />
          }
        />
      </div>
    </nav>
  );
}

export default React.memo(Sidebar);
