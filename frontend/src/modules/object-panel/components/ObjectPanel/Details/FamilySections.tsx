/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/FamilySections.tsx
 *
 * An add-on family's in-depth sections in the Details tab, after the Overview, which keeps the
 * family's status and single-value rows. Each section is its own titled box like the tab's
 * other sections.
 */

import type { ReactNode } from 'react';
import type { CustomResourceDetails } from '@/core/refresh/types';
import { ArgoCDDetailSections } from './Overview/ArgoCDSections';
import { FluxDetailSections } from './Overview/FluxSections';

const FAMILY_SECTIONS: Partial<Record<string, (details: CustomResourceDetails) => ReactNode>> = {
  argocd: (details) =>
    details.argoCD ? (
      <ArgoCDDetailSections facts={details.argoCD} webLinks={details.familyWebLinks} />
    ) : null,
  flux: (details) =>
    details.flux ? (
      <FluxDetailSections facts={details.flux} namespace={details.ref.namespace} />
    ) : null,
};

export default function FamilySections({ details }: Readonly<{ details: CustomResourceDetails }>) {
  const sections = details.resourceFamily
    ? FAMILY_SECTIONS[details.resourceFamily]?.(details)
    : null;
  return sections ? <div className="family-sections">{sections}</div> : null;
}
