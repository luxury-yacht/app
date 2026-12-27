/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/Overview/WebhookSection.tsx
 *
 * Overview section for Mutating and ValidatingWebhookConfigurations: one card per webhook saying
 * which requests it checks, where it applies, what it calls, and what happens when that fails.
 */

import type { admission } from '@core/backend-api/models';
import { ObjectPanelLink } from '@shared/components/ObjectPanelLink';
import { buildRequiredObjectReference } from '@shared/utils/objectIdentity';
import { withStableListKeys } from '@shared/utils/stableListKeys';
import type { ReactNode } from 'react';
import type { OverviewContext } from './schema';
import { labelSelectorTerms } from './shared/labelSelector';
import {
  OperatorCard,
  OperatorFields,
  OperatorSection,
  operatorListValue,
} from './shared/OperatorOverview';
import { OverviewItem } from './shared/OverviewItem';
import { webhookChecks, webhookNamespaces } from './webhookRules';

type Webhook = admission.WebhookDetails;
type ClusterContext = Pick<OverviewContext, 'clusterId' | 'clusterName'>;

const checkedResources = (webhook: Webhook): (readonly [string, ReactNode])[] => {
  const checks = webhookChecks(webhook);
  return checks.length
    ? checks.map(([label, resources]) => [label, operatorListValue(resources)])
    : [['Checks', 'Nothing (no rules)']];
};

const serviceTarget = (service: admission.WebhookService, context: ClusterContext): ReactNode => (
  <>
    {context.clusterId ? (
      <ObjectPanelLink
        objectRef={buildRequiredObjectReference({
          group: '',
          version: 'v1',
          kind: 'Service',
          namespace: service.namespace,
          name: service.name,
          clusterId: context.clusterId,
          clusterName: context.clusterName,
        })}
      >
        {service.name}
      </ObjectPanelLink>
    ) : (
      service.name
    )}{' '}
    in {service.namespace}
  </>
);

const failureOutcome = (failurePolicy?: string): string | undefined => {
  if (!failurePolicy) {
    return undefined;
  }
  return failurePolicy === 'Ignore' ? 'Request is allowed' : 'Request is rejected';
};

function WebhookCard({
  webhook,
  context,
}: Readonly<{ webhook: Webhook; context: ClusterContext }>) {
  const { service, url } = webhook.clientConfig;
  const conditions = webhook.matchConditions?.map(
    ({ name, expression }) => `${name}: ${expression}`
  );
  return (
    <OperatorCard title={webhook.name}>
      <OperatorFields
        fields={[
          ...checkedResources(webhook),
          ['Namespaces', operatorListValue(webhookNamespaces(webhook))],
          ['Objects', operatorListValue(labelSelectorTerms(webhook.objectSelector))],
          ['Match Conditions', operatorListValue(conditions)],
          ['Calls', service ? serviceTarget(service, context) : url],
          ['If It Fails', failureOutcome(webhook.failurePolicy)],
          ['Timeout', webhook.timeoutSeconds ? `${webhook.timeoutSeconds}s` : undefined],
        ]}
      />
    </OperatorCard>
  );
}

export function WebhookSection({
  webhooks,
  context,
}: Readonly<{ webhooks?: Webhook[] | null; context: ClusterContext }>) {
  if (!webhooks?.length) {
    return <OverviewItem label="Webhooks" value="None" />;
  }
  return (
    <div className="operator-overview">
      <OperatorSection title="Webhooks">
        <div className="overview-card-list">
          {withStableListKeys(webhooks, (webhook) => webhook.name).map(({ key, value }) => (
            <WebhookCard key={key} webhook={value} context={context} />
          ))}
        </div>
      </OperatorSection>
    </div>
  );
}
