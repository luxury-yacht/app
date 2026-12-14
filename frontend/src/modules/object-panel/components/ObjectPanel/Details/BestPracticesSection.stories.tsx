import type { Meta, StoryObj } from '@storybook/react';
import type { ObjectBestPractices } from '@/core/refresh/types';
import { SidebarProvidersDecorator } from '../../../../../../.storybook/decorators/SidebarProvidersDecorator';
import BestPracticesSection from './BestPracticesSection';
import './DetailsTab.css';
import '../shared.css';
import '@/App.css';

function BestPracticesSectionPreview(props: Readonly<{ bestPractices: ObjectBestPractices }>) {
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
    bestPractices: {
      findings: [
        {
          type: 'best-practice-privileged',
          category: 'security',
          label: 'Runs privileged',
          message: 'container "agent" must not set securityContext.privileged=true',
        },
        {
          type: 'best-practice-host-namespaces',
          category: 'security',
          label: "Shares the node's namespaces",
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
          label: 'Image tag not pinned',
          message: 'container "app" uses checkout:latest',
        },
      ],
      restricted: null,
    },
  },
};

export const PassesEveryCheck: Story = {
  args: {
    bestPractices: { findings: null, restricted: null },
  },
};

export const CheckedOnTheWorkload: Story = {
  args: {
    bestPractices: { delegated: true, findings: null, restricted: null },
  },
};
