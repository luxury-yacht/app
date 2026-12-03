/**
 * frontend/src/modules/file-copy/FileCopyModal.stories.tsx
 *
 * Storybook stories for the Copy Files browser. The real dialog renders; only
 * the backend's folder listings and copy commands are answered here.
 */

import type { backend, filetransfer } from '@core/backend-api/models';
import type { Decorator, Meta, StoryObj } from '@storybook/react';
import { KeyboardProviderDecorator } from '../../../.storybook/decorators/KeyboardProviderDecorator';
import { ZoomProviderDecorator } from '../../../.storybook/decorators/ZoomProviderDecorator';
import FileCopyModal from './FileCopyModal';

type Kind = 'directory' | 'file' | 'symlink';

const entry = (name: string, kind: Kind, size = 0, modifiedUnix = 1_796_150_000) =>
  ({
    name,
    kind,
    size,
    modifiedUnix,
    hasDetails: true,
    hidden: name.startsWith('.'),
  }) as filetransfer.Entry;

const LOCAL: backend.LocalDirectoryListing = {
  path: '/Users/me/Downloads',
  parent: '/Users/me',
  home: '/Users/me',
  entries: [
    entry('.config', 'directory'),
    entry('.zsh_history', 'file', 48_211),
    entry('incident-2026-12-01', 'directory'),
    entry('Screenshots', 'directory'),
    entry('checkout-values.yaml', 'file', 8_602),
    entry('feature-flags.json', 'file', 2_150),
    entry('kubeconfig-staging.yaml', 'file', 5_734),
    entry('notes.md', 'file', 1_228),
  ],
};

const REMOTE: Record<string, filetransfer.Entry[]> = {
  '/': [
    entry('.dockerenv', 'file', 0),
    // A link the backend followed to a folder, as `/bin -> usr/bin` is.
    { ...entry('bin', 'symlink'), linkTo: 'directory' } as filetransfer.Entry,
    entry('etc', 'directory'),
    entry('var', 'directory'),
    entry('heap-2026-12-01.hprof', 'file', 222_717_542),
    entry('customer-ledger-reconciliation-full-export-2026-12-01.tar.gz', 'file', 2_254_857_830),
  ],
  '/var': [entry('log', 'directory')],
  '/var/log': [entry('app.log', 'file', 50_646_220), entry('startup.log', 'file', 12_288)],
  '/etc': [entry('feature-flags.json', 'file', 1_900), entry('logback.xml', 'file', 1_843)],
};

interface BackendScenario {
  /** The pod's containers; one by default, which opens by itself. */
  containers?: string[];
  /** The program the container lacks, when it cannot be browsed. */
  missingTool?: string;
  /** Fails every container listing with this message. */
  listingError?: string;
  /** How long the container takes to list a folder. */
  listingDelayMs?: number;
  /** Container folders that refuse to be listed. */
  deniedFolders?: string[];
}

// The answer at once, or after a delay for a container that is slow to list.
const after = <T,>(delayMs: number, value: T): Promise<T> =>
  delayMs > 0
    ? new Promise((resolve) => {
        setTimeout(() => resolve(value), delayMs);
      })
    : Promise.resolve(value);

// Answers the dialog's backend calls for one story.
const withBackend =
  (scenario: BackendScenario = {}): Decorator =>
  (Story) => {
    window.__storybookBackendOverrides ||= {};
    Object.assign(window.__storybookBackendOverrides, {
      GetPodContainers: () =>
        Promise.resolve(
          (scenario.containers ?? ['checkout-api']).map((name) => ({
            name,
            isInit: false,
            isEphemeral: false,
          }))
        ),
      ListLocalDirectory: () => Promise.resolve(LOCAL),
      ListContainerDirectory: (request: backend.ContainerDirectoryRequest) => {
        if (scenario.listingError) {
          return Promise.reject(new Error(scenario.listingError));
        }
        // No path asks for the working directory; this container's is the root.
        const path = request.path || '/';
        if (scenario.deniedFolders?.includes(path)) {
          return Promise.reject(
            new Error(`ls: cannot open directory '${path}': Permission denied`)
          );
        }
        return after(scenario.listingDelayMs ?? 0, {
          path,
          parent: path === '/' ? '' : path.replace(/\/[^/]+$/, '') || '/',
          entries: scenario.missingTool ? [] : (REMOTE[path] ?? []),
          truncated: false,
          detailsAvailable: true,
          missingTool: scenario.missingTool,
        });
      },
      // A copy that never ends, so the progress strip stays on screen.
      StartFileTransfer: (request: backend.FileTransferRequest) =>
        Promise.resolve({
          transfer: {
            id: 'story-transfer',
            clusterId: request.target.clusterId,
            direction: request.direction,
            totalBytes: 0,
          },
          existing: [],
        }),
      CancelFileTransfer: () => Promise.resolve(),
      GetClusterWorkspaceStateForWindow: () =>
        Promise.resolve({ selectedKubeconfigs: [], visibleClusterId: '', clusters: {} }),
    });
    return <Story />;
  };

const meta: Meta<typeof FileCopyModal> = {
  title: 'Modals/FileCopyModal',
  component: FileCopyModal,
  decorators: [KeyboardProviderDecorator, ZoomProviderDecorator],
  args: {
    target: {
      clusterId: 'config:prod-us-east-1',
      clusterName: 'prod-us-east-1',
      group: '',
      version: 'v1',
      kind: 'Pod',
      namespace: 'payments',
      name: 'checkout-api-7d9f8b6c4-x2kqp',
    },
    onClose: () => undefined,
  },
};

export default meta;
type Story = StoryObj<typeof FileCopyModal>;

/** Both folders listed; select a row on either side to offer the copy. */
export const Browsing: Story = { decorators: [withBackend()] };

/** A container that takes a moment to list: open a folder to see the pane say it is loading. */
export const SlowContainer: Story = { decorators: [withBackend({ listingDelayMs: 1500 })] };

/** A pod with several containers: nothing is listed until one is picked. */
export const SeveralContainers: Story = {
  decorators: [withBackend({ containers: ['checkout-api', 'istio-proxy', 'log-shipper'] })],
};

/** A minimal image without `ls`: the container side says so, the local side still works. */
export const ContainerWithoutLs: Story = { decorators: [withBackend({ missingTool: 'ls' })] };

/** The container folder could not be listed. */
export const ListingFailed: Story = {
  decorators: [
    withBackend({ listingError: "ls: cannot open directory '/root': Permission denied" }),
  ],
};

/** A folder that refuses to open: open `var` and the pane stays where it is and says why. */
export const FolderDenied: Story = { decorators: [withBackend({ deniedFolders: ['/var'] })] };

/** A long pod name, namespace and cluster name stay on one line. */
export const LongNames: Story = {
  decorators: [withBackend()],
  args: {
    target: {
      clusterId: 'config:long',
      clusterName: 'arn:aws:eks:us-east-1:123456789012:cluster/prod-payments-blue',
      group: '',
      version: 'v1',
      kind: 'Pod',
      namespace: 'payments-reconciliation-batch',
      name: 'checkout-api-canary-with-a-very-long-deployment-name-7d9f8b6c4-x2kqp',
    },
  },
};
