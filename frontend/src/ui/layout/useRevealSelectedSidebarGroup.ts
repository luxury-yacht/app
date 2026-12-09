import { useViewState } from '@core/contexts/ViewStateContext';
import { useEffect, useRef } from 'react';
import type { SidebarGroupScope, SidebarViewGroupId } from '@/core/navigation/viewRegistry';
import { getSidebarGroupExpanded, setSidebarGroupExpanded } from '@/core/settings/appPreferences';

/** Opens the sidebar group that holds the selected view after each navigation. */
export const useRevealSelectedSidebarGroup = <Scope extends SidebarGroupScope>(
  scope: Scope,
  selectedView: { readonly sidebarGroup: 'primary' | SidebarViewGroupId<Scope> } | undefined
): void => {
  const { sidebarSelection } = useViewState();
  const previousSelection = useRef(sidebarSelection);

  // Explicit navigation reveals its destination again after a manual collapse.
  // Preference updates and unrelated renders must preserve the user's disclosure.
  useEffect(() => {
    if (previousSelection.current === sidebarSelection) {
      return;
    }
    // Discovery may arrive after navigation; consume the request only once
    // its destination is available in this scope.
    if (!selectedView) {
      return;
    }
    previousSelection.current = sidebarSelection;
    const group = selectedView.sidebarGroup;
    if (sidebarSelection && group !== 'primary' && !getSidebarGroupExpanded(scope, group)) {
      setSidebarGroupExpanded(scope, group, true);
    }
  }, [scope, selectedView, sidebarSelection]);
};
