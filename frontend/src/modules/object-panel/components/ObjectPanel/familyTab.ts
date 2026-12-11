/**
 * frontend/src/modules/object-panel/components/ObjectPanel/familyTab.ts
 *
 * Which add-on families get their own object-panel tab. The family comes from the object's
 * identity, so the tab is offered before details load; Details/FamilyTab renders it.
 */

import { RESOURCE_FAMILY_LABELS, resourceFamilyForObject } from '@core/navigation/resourceFamilies';
import type { PanelObjectData } from '@modules/object-panel/components/ObjectPanel/types';

// Families whose in-depth details are too long for the Overview. The rest keep everything there.
const FAMILIES_WITH_TAB = ['argocd'] as const;

export type TabbedFamily = (typeof FAMILIES_WITH_TAB)[number];

export function panelFamilyTab(objectData: PanelObjectData | null): TabbedFamily | undefined {
  const group = objectData?.group;
  const kind = objectData?.kind;
  if (!group || !kind || !objectData?.version) {
    return undefined;
  }
  const family = resourceFamilyForObject(group, kind, !!objectData.namespace);
  return FAMILIES_WITH_TAB.find((tabbed) => tabbed === family);
}

export const familyTabLabel = (family: TabbedFamily): string => RESOURCE_FAMILY_LABELS[family];
