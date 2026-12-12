import type { CustomResourceDetails } from '@/core/refresh/types';
import { FluxHelmRelease, FluxKustomization, FluxSource, FluxStatus } from '../FluxSections';
import type { OverviewDescriptor } from '../schema';

export const fluxDescriptor: OverviewDescriptor<CustomResourceDetails> = {
  displayKind: 'Flux',
  dtoName: 'CustomResourceDetails',
  coveredElsewhere: [
    'ref',
    'resourceFamily',
    'karpenter',
    'argoCD',
    'certManager',
    'externalSecrets',
    'prometheus',
    // Flux reports its Ready condition as the status; its other conditions repeat it.
    'conditions',
    // The panel's Actions menu offers them.
    'familyActions',
    'familyWebLinks',
  ],
  schema: {
    items: [
      {
        kind: 'widget',
        consumes: ['flux', 'status', 'statusState', 'statusPresentation'],
        render: (data) => {
          const facts = data.flux;
          if (!facts) {
            return null;
          }
          return (
            <div className="operator-overview">
              <FluxStatus
                facts={facts}
                status={data.status}
                presentation={data.statusPresentation}
              />
              {!!facts.kustomization && (
                <FluxKustomization facts={facts.kustomization} revision={facts.revision} />
              )}
              {!!facts.helmRelease && (
                <FluxHelmRelease facts={facts.helmRelease} revision={facts.revision} />
              )}
              {!!facts.source && <FluxSource facts={facts.source} revision={facts.revision} />}
            </div>
          );
        },
      },
    ],
  },
};

export function getFluxOverviewDescriptor(
  details: CustomResourceDetails
): OverviewDescriptor<CustomResourceDetails> | undefined {
  if (details.resourceFamily !== 'flux' || !details.flux) {
    return undefined;
  }
  return { ...fluxDescriptor, displayKind: details.kind };
}
