/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/FamilyTab.tsx
 *
 * An add-on family's own panel tab (familyTab.ts decides which families get one): the family's
 * in-depth sections from the object's details, framed like the Details tab. The Overview keeps
 * the family's status and single-value rows.
 */

import {
  familyTabLabel,
  type TabbedFamily,
} from '@modules/object-panel/components/ObjectPanel/familyTab';
import type { ReactNode } from 'react';
import type { CustomResourceDetails } from '@/core/refresh/types';
import { ArgoCDTab } from './Overview/ArgoCDSections';
import './DetailsTab.css';

const FAMILY_TAB_CONTENT: Record<TabbedFamily, (details: CustomResourceDetails) => ReactNode> = {
  argocd: (details) =>
    details.argoCD ? <ArgoCDTab facts={details.argoCD} webLinks={details.familyWebLinks} /> : null,
};

export default function FamilyTab({
  family,
  details,
}: Readonly<{ family: TabbedFamily; details?: CustomResourceDetails }>) {
  const content = details ? FAMILY_TAB_CONTENT[family](details) : null;
  if (!content) {
    return (
      <div className="object-panel-empty-state">
        <p>{familyTabLabel(family)} details are unavailable.</p>
      </div>
    );
  }
  return (
    <div className="object-panel-tab-content">
      <div className="details-content family-tab-sections">{content}</div>
    </div>
  );
}
