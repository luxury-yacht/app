import type { Meta, StoryObj } from '@storybook/react';
import type { ObjectBestPractices } from '@/core/refresh/types';
import { SidebarProvidersDecorator } from '../../../../../../.storybook/decorators/SidebarProvidersDecorator';
import BestPracticesSection from './BestPracticesSection';
import './DetailsTab.css';
import '../shared.css';
import '@/App.css';

function BestPracticesSectionPreview(
  props: Readonly<{ bestPractices: ObjectBestPractices; kind: string; name: string }>
) {
  return (
    <div className="app" style={{ height: 'auto', maxWidth: 640, padding: 12 }}>
      <BestPracticesSection {...props} />
    </div>
  );
}

const meta: Meta<typeof BestPracticesSectionPreview> = {
  title: 'Object Panel/Best Practices',
  component: BestPracticesSectionPreview,
  decorators: [SidebarProvidersDecorator],
  parameters: { layout: 'fullscreen' },
};
export default meta;
type Story = StoryObj<typeof BestPracticesSectionPreview>;

// Shaped as backend/refresh/snapshot/cluster_best_practices.go JoinObjectBestPractices builds them.
export const SecurityFindings: Story = {
  args: {
    kind: 'DaemonSet',
    name: 'node-agent',
    bestPractices: {
      findings: [
        {
          type: 'best-practice-privileged',
          category: 'security',
          label: 'Privileged containers',
          message: 'container "agent" must not set securityContext.privileged=true',
        },
        {
          type: 'best-practice-host-namespaces',
          category: 'security',
          label: 'Host namespaces',
          message: 'hostNetwork=true, hostPID=true',
        },
        {
          type: 'best-practice-no-memory-limit',
          category: 'resources',
          label: 'No memory limit',
          message: 'container "agent"',
        },
      ],
      restricted: [
        {
          type: 'best-practice-run-as-non-root',
          category: 'security',
          label: 'Can run as root',
          message: 'pod or container "agent" must set securityContext.runAsNonRoot=true',
        },
        {
          type: 'best-practice-seccomp-restricted',
          category: 'security',
          label: 'No seccomp profile',
          message: 'pod or container "agent" must set securityContext.seccompProfile.type',
        },
      ],
    },
  },
};

export const ReliabilityFindings: Story = {
  args: {
    kind: 'Deployment',
    name: 'checkout',
    bestPractices: {
      findings: [
        {
          type: 'best-practice-no-readiness-probe',
          category: 'reliability',
          label: 'No readiness probe behind a Service',
          message: 'container "app"',
        },
        {
          type: 'best-practice-no-disruption-budget',
          category: 'reliability',
          label: 'Several replicas, no PodDisruptionBudget',
          message: '',
        },
        {
          type: 'best-practice-image-tag',
          category: 'reliability',
          label: 'Image tag latest or none',
          message: 'container "app" uses checkout:latest',
        },
      ],
      restricted: null,
    },
  },
};

export const PassesEveryCheck: Story = {
  args: {
    kind: 'Deployment',
    name: 'cart',
    bestPractices: { findings: null, restricted: null },
  },
};

export const CheckedOnTheWorkload: Story = {
  args: {
    kind: 'Pod',
    name: 'checkout-7d9f8-abcde',
    bestPractices: { delegated: true, findings: null, restricted: null },
  },
};
