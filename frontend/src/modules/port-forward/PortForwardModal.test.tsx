/**
 * frontend/src/modules/port-forward/PortForwardModal.test.tsx
 *
 * Tests for PortForwardModal component.
 * Covers modal rendering, port selection, form validation, and submission.
 */

import { KeyboardProvider } from '@ui/shortcuts';
import { act } from 'react';
import * as ReactDOM from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { PortForwardTarget } from './PortForwardModal';
import PortForwardModal from './PortForwardModal';

// Mock the Wails backend
const runObjectActionMock = vi.hoisted(() => vi.fn());
const getTargetPortsMock = vi.hoisted(() => vi.fn());
const handleInlineMock = vi.hoisted(() => vi.fn());
const runUserActionMock = vi.hoisted(() => vi.fn());

vi.mock('@core/backend-api', () => ({
  RunObjectAction: (...args: unknown[]) => runObjectActionMock(...args),
  GetTargetPorts: (...args: unknown[]) => getTargetPortsMock(...args),
}));

vi.mock('@utils/errorHandler', () => ({
  errorHandler: {
    handleInline: (...args: unknown[]) => handleInlineMock(...args),
  },
}));

vi.mock('@/core/telemetry/sentry', async (importOriginal) => {
  const original = await importOriginal<typeof import('@/core/telemetry/sentry')>();
  return {
    ...original,
    runUserAction: (...args: unknown[]) => runUserActionMock(...args),
  };
});

describe('PortForwardModal', () => {
  let container: HTMLDivElement;
  let root: ReactDOM.Root;

  const mockTarget: PortForwardTarget = {
    kind: 'Deployment',
    group: 'apps',
    version: 'v1',
    name: 'nginx',
    namespace: 'default',
    clusterId: 'cluster-1',
    clusterName: 'production',
    ports: [
      { port: 80, name: 'http' },
      { port: 443, name: 'https' },
    ],
  };

  const mockOnClose = vi.fn();
  const mockOnStarted = vi.fn();

  beforeEach(() => {
    container = document.createElement('div');
    document.body.appendChild(container);
    root = ReactDOM.createRoot(container);
    vi.clearAllMocks();
    runObjectActionMock.mockResolvedValue({ sessionId: 'session-123' });
    getTargetPortsMock.mockResolvedValue([]);
    handleInlineMock.mockImplementation((error: unknown) => ({
      message: error instanceof Error ? error.message : String(error),
    }));
    runUserActionMock.mockImplementation((_action: string, work: () => Promise<unknown>) => work());
  });

  afterEach(() => {
    act(() => {
      root.unmount();
    });
    container.remove();
    // Clear body by removing all children instead of using innerHTML
    while (document.body.firstChild) {
      document.body.removeChild(document.body.firstChild);
    }
  });

  /**
   * Helper to render the modal with provided props
   */
  const renderModal = async (
    props: Partial<React.ComponentProps<typeof PortForwardModal>> = {}
  ) => {
    const finalProps: React.ComponentProps<typeof PortForwardModal> = {
      target: mockTarget,
      onClose: mockOnClose,
      onStarted: mockOnStarted,
      ...props,
    };

    await act(async () => {
      root.render(
        <KeyboardProvider>
          <PortForwardModal {...finalProps} />
        </KeyboardProvider>
      );
      await Promise.resolve();
    });
  };

  it('renders nothing when target is null', async () => {
    await renderModal({ target: null });
    expect(document.querySelector('.port-forward-modal')).toBeNull();
  });

  it('renders modal with target info', async () => {
    await renderModal();

    expect(document.querySelector('.modal-header h2')?.textContent).toContain('Port Forward');

    // Check resource info
    const resourceInfoRows = document.querySelectorAll('.port-forward-resource-info-row');
    expect(resourceInfoRows.length).toBe(3);

    // Cluster row
    expect(resourceInfoRows[0].textContent).toContain('production');
    // Namespace row
    expect(resourceInfoRows[1].textContent).toContain('default');
    // Resource row
    expect(resourceInfoRows[2].textContent).toContain('Deployment/nginx');
  });

  it('renders port options when ports are provided', async () => {
    await renderModal();

    // Check port radio options
    const portOptions = document.querySelectorAll('.port-forward-port-option');
    expect(portOptions.length).toBe(2);

    // Check port numbers and names
    expect(portOptions[0].textContent).toContain('80');
    expect(portOptions[0].textContent).toContain('(http)');
    expect(portOptions[1].textContent).toContain('443');
    expect(portOptions[1].textContent).toContain('(https)');
  });

  it('selects first port by default', async () => {
    await renderModal();

    const radios = document.querySelectorAll<HTMLInputElement>(
      '.port-forward-port-option input[type="radio"]'
    );
    expect(radios.length).toBe(2);
    expect(radios[0].checked).toBe(true);
    expect(radios[1].checked).toBe(false);
  });

  it('sets default local port based on container port (privileged port gets +8000)', async () => {
    await renderModal();

    // Port 80 is < 1024, so default local port should be 80 + 8000 = 8080
    const localPortInput = document.querySelector<HTMLInputElement>(
      '[id$="-port-forward-local-port"]'
    );
    expect(localPortInput).toBeTruthy();
    expect(localPortInput?.value).toBe('8080');
  });

  it('updates local port when selecting different container port', async () => {
    await renderModal();

    // Initially port 80 is selected, local port should be 8080
    let localPortInput = document.querySelector<HTMLInputElement>(
      '[id$="-port-forward-local-port"]'
    );
    expect(localPortInput?.value).toBe('8080');

    // Select port 443
    const radios = document.querySelectorAll<HTMLInputElement>(
      '.port-forward-port-option input[type="radio"]'
    );
    await act(async () => {
      radios[1].click();
      await Promise.resolve();
    });

    // Port 443 is < 1024, so local port should be 443 + 8000 = 8443
    localPortInput = document.querySelector<HTMLInputElement>('[id$="-port-forward-local-port"]');
    expect(localPortInput?.value).toBe('8443');
  });

  it('calls onClose when cancel clicked', async () => {
    await renderModal();

    const cancelButton = document.querySelector('.button.cancel') as HTMLButtonElement;
    expect(cancelButton).toBeTruthy();

    await act(async () => {
      cancelButton.click();
      await Promise.resolve();
    });

    expect(mockOnClose).toHaveBeenCalled();
  });

  it('does not close when overlay clicked', async () => {
    await renderModal();

    const overlay = document.querySelector('.modal-overlay') as HTMLDivElement;
    expect(overlay).toBeTruthy();

    await act(async () => {
      overlay.dispatchEvent(new MouseEvent('click', { bubbles: true }));
      await Promise.resolve();
    });

    expect(mockOnClose).not.toHaveBeenCalled();
  });

  it('does not close when modal content is clicked', async () => {
    await renderModal();

    const modalContent = document.querySelector('.port-forward-modal') as HTMLDivElement;
    expect(modalContent).toBeTruthy();

    await act(async () => {
      modalContent.dispatchEvent(new MouseEvent('click', { bubbles: true }));
      await Promise.resolve();
    });

    expect(mockOnClose).not.toHaveBeenCalled();
  });

  it('closes on Escape through the keyboard surface manager', async () => {
    await renderModal();

    const localPortInput = document.querySelector<HTMLInputElement>(
      '[id$="-port-forward-local-port"]'
    );
    expect(localPortInput).toBeTruthy();
    localPortInput?.focus();

    await act(async () => {
      localPortInput?.dispatchEvent(
        new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
      );
      await Promise.resolve();
    });

    expect(mockOnClose).toHaveBeenCalledTimes(1);
  });

  it('consumes Escape without closing while start is loading', async () => {
    let resolveStart!: (value: { sessionId: string }) => void;
    runObjectActionMock.mockReturnValue(
      new Promise((resolve) => {
        resolveStart = resolve;
      })
    );

    await renderModal();

    const startButton = document.querySelector('.button.save') as HTMLButtonElement;
    expect(startButton).toBeTruthy();

    await act(async () => {
      startButton.click();
      await Promise.resolve();
    });

    const localPortInput = document.querySelector<HTMLInputElement>(
      '[id$="-port-forward-local-port"]'
    );
    expect(localPortInput).toBeTruthy();
    localPortInput?.focus();

    const event = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true });
    act(() => {
      localPortInput?.dispatchEvent(event);
    });

    expect(mockOnClose).not.toHaveBeenCalled();
    expect(event.defaultPrevented).toBe(true);

    await act(async () => {
      resolveStart({ sessionId: 'session-123' });
      await Promise.resolve();
    });
  });

  it('shows manual input when no ports provided', async () => {
    vi.useFakeTimers();

    const targetWithoutPorts: PortForwardTarget = {
      ...mockTarget,
      ports: [],
    };

    await renderModal({ target: targetWithoutPorts });

    // Wait for async port fetch to complete
    await act(async () => {
      await vi.advanceTimersByTimeAsync(100);
    });

    // Should show manual input field since no ports and mock returns empty
    const containerPortInput = document.querySelector(
      '.port-forward-input[placeholder*="Enter port"]'
    );
    expect(containerPortInput).toBeTruthy();

    // No radio buttons should be present
    const radios = document.querySelectorAll('.port-forward-port-option');
    expect(radios.length).toBe(0);

    vi.useRealTimers();
  });

  it('disables start button when port is invalid', async () => {
    vi.useFakeTimers();

    const targetWithoutPorts: PortForwardTarget = {
      ...mockTarget,
      ports: [],
    };

    await renderModal({ target: targetWithoutPorts });

    // Wait for async port fetch to complete
    await act(async () => {
      await vi.advanceTimersByTimeAsync(100);
    });

    // Start button should be disabled when ports are 0
    const startButton = document.querySelector('.button.save') as HTMLButtonElement;
    expect(startButton).toBeTruthy();
    expect(startButton.disabled).toBe(true);

    vi.useRealTimers();
  });

  it('starts port forward successfully and calls callbacks', async () => {
    await renderModal();

    const startButton = document.querySelector('.button.save') as HTMLButtonElement;
    expect(startButton).toBeTruthy();
    expect(startButton.disabled).toBe(false);

    await act(async () => {
      startButton.click();
      await Promise.resolve();
    });

    expect(runObjectActionMock).toHaveBeenCalledWith({
      action: 'startPortForward',
      target: {
        clusterId: 'cluster-1',
        group: 'apps',
        version: 'v1',
        kind: 'Deployment',
        namespace: 'default',
        name: 'nginx',
      },
      portForward: {
        containerPort: 80,
        localPort: 8080,
      },
    });
    expect(mockOnStarted).toHaveBeenCalledWith('session-123');
    expect(mockOnClose).toHaveBeenCalled();
  });

  it('releases its panel guard and shows the error when port forwarding fails', async () => {
    const error = new Error('Port already in use');
    runObjectActionMock.mockRejectedValue(error);

    const release = vi.fn();
    await renderModal({ beginMutation: () => release });

    const startButton = document.querySelector('.button.save') as HTMLButtonElement;

    await act(async () => {
      startButton.click();
      await Promise.resolve();
    });

    expect(release).toHaveBeenCalledOnce();
    const errorMessage = document.querySelector('.port-forward-error');
    expect(errorMessage).toBeTruthy();
    expect(errorMessage?.textContent).toBe('Port already in use');
    expect(handleInlineMock).toHaveBeenCalledWith(error, {
      action: 'startPortForward',
      source: 'PortForwardModal',
      clusterId: 'cluster-1',
    });
    expect(runUserActionMock).toHaveBeenCalledWith('startPortForward', expect.any(Function));
  });

  it('shows loading state while starting', async () => {
    // Make the start call hang
    runObjectActionMock.mockImplementation(
      () =>
        new Promise((resolve) => {
          setTimeout(() => resolve({ sessionId: 'session-123' }), 5000);
        })
    );

    vi.useFakeTimers();

    await renderModal();

    const startButton = document.querySelector('.button.save') as HTMLButtonElement;

    await act(async () => {
      startButton.click();
      await Promise.resolve();
    });

    // Button should show loading text
    expect(startButton.textContent).toBe('Starting...');
    expect(startButton.disabled).toBe(true);

    // Cancel button should be disabled during loading
    const cancelButton = document.querySelector('.button.cancel') as HTMLButtonElement;
    expect(cancelButton.disabled).toBe(true);

    vi.useRealTimers();
  });

  it('uses non-privileged port directly for local port', async () => {
    const targetWithHighPort: PortForwardTarget = {
      ...mockTarget,
      ports: [{ port: 8080, name: 'http' }],
    };

    await renderModal({ target: targetWithHighPort });

    // Port 8080 is >= 1024, so local port should be the same: 8080
    const localPortInput = document.querySelector<HTMLInputElement>(
      '[id$="-port-forward-local-port"]'
    );
    expect(localPortInput?.value).toBe('8080');
  });

  it('allows manual local port input', async () => {
    await renderModal();

    const localPortInput = document.querySelector<HTMLInputElement>(
      '[id$="-port-forward-local-port"]'
    );
    expect(localPortInput).toBeTruthy();

    // Change local port to custom value
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set;
      setter?.call(localPortInput, '9999');
      localPortInput?.dispatchEvent(new Event('input', { bubbles: true }));
      localPortInput?.dispatchEvent(new Event('change', { bubbles: true }));
      await Promise.resolve();
    });

    expect(localPortInput?.value).toBe('9999');
  });

  it('fetches ports from backend when not provided', async () => {
    vi.useFakeTimers();

    getTargetPortsMock.mockResolvedValue([{ port: 3000, name: 'api', protocol: 'TCP' }]);

    const targetWithoutPorts: PortForwardTarget = {
      ...mockTarget,
      ports: [],
    };

    await renderModal({ target: targetWithoutPorts });

    // Wait for async port fetch
    await act(async () => {
      await vi.advanceTimersByTimeAsync(100);
    });

    expect(getTargetPortsMock).toHaveBeenCalledWith({
      clusterId: 'cluster-1',
      group: 'apps',
      version: 'v1',
      kind: 'Deployment',
      namespace: 'default',
      name: 'nginx',
    });

    vi.useRealTimers();
  });

  it('does not re-fetch or reset when re-rendered with a new target object for the same resource', async () => {
    vi.useFakeTimers();

    getTargetPortsMock.mockResolvedValue([{ port: 3000, name: 'api', protocol: 'TCP' }]);

    const targetWithoutPorts: PortForwardTarget = {
      ...mockTarget,
      ports: [],
    };

    await renderModal({ target: targetWithoutPorts });

    await act(async () => {
      await vi.advanceTimersByTimeAsync(100);
    });

    expect(getTargetPortsMock).toHaveBeenCalledTimes(1);
    expect(document.body.textContent).toContain('3000');
    expect(document.body.textContent).toContain('(api)');

    await act(async () => {
      root.render(
        <KeyboardProvider>
          <PortForwardModal
            target={{ ...targetWithoutPorts }}
            onClose={mockOnClose}
            onStarted={mockOnStarted}
          />
        </KeyboardProvider>
      );
      await Promise.resolve();
    });

    expect(getTargetPortsMock).toHaveBeenCalledTimes(1);
    expect(document.body.textContent).toContain('3000');
    expect(document.body.textContent).toContain('(api)');

    vi.useRealTimers();
  });
  it('preserves the edited port draft across source updates and resets it after reopening', async () => {
    await renderModal();
    const localPort = document.querySelector<HTMLInputElement>('[id$="-port-forward-local-port"]');
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(
        localPort,
        '9999'
      );
      localPort?.dispatchEvent(new Event('input', { bubbles: true }));
    });
    const updated = { ...mockTarget, ports: [{ port: 8080, name: 'new' }] };
    await renderModal({ target: updated });
    expect(
      document.querySelector<HTMLInputElement>('[id$="-port-forward-local-port"]')?.value
    ).toBe('9999');
    await renderModal({ target: null });
    await renderModal({ target: updated });
    expect(
      document.querySelector<HTMLInputElement>('[id$="-port-forward-local-port"]')?.value
    ).toBe('8080');
  });

  it('shows provided ports on a new target while the previous target lookup is pending', async () => {
    let finishOld!: (ports: { port: number }[]) => void;
    getTargetPortsMock.mockReturnValueOnce(
      new Promise((resolve) => {
        finishOld = resolve;
      })
    );
    await renderModal({ target: { ...mockTarget, ports: [] } });
    await renderModal({
      target: { ...mockTarget, clusterId: 'cluster-2', ports: [{ port: 8080 }] },
    });
    expect(document.querySelector('.port-forward-loading')).toBeNull();
    expect(document.querySelector<HTMLInputElement>('input[type="radio"]')?.value).toBe('8080');
    await act(async () => {
      finishOld([{ port: 1234 }]);
    });
    expect(document.querySelector<HTMLInputElement>('input[type="radio"]')?.value).toBe('8080');
  });
});
