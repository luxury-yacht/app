/**
 * frontend/src/shared/components/errors/ErrorNotificationSystem.test.tsx
 *
 * Test suite for ErrorNotificationSystem.
 * Covers the "Copy error" button wiring on error notifications.
 */

import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import type { ErrorNotification } from '@contexts/ErrorContext';
import { getTabbableElements } from '@shared/components/modals/getTabbableElements';
import { ErrorCategory, ErrorSeverity, errorHandler } from '@utils/errorHandler';
import { Clipboard } from '@wailsio/runtime';
import { act } from 'react';
import * as ReactDOM from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { requireValue } from '@/test-utils/requireValue';

const errorsRef: { current: ErrorNotification[] } = { current: [] };

vi.mock('@contexts/ErrorContext', () => ({
  useErrorContext: () => ({
    errors: errorsRef.current,
    addError: vi.fn(),
    dismissError: vi.fn(),
    dismissAllErrors: vi.fn(),
    clearErrors: vi.fn(),
    retryError: vi.fn(),
  }),
}));

import { ErrorNotificationSystem } from './ErrorNotificationSystem';
import { formatErrorForClipboard } from './formatErrorForClipboard';

const notificationStyles = readFileSync(
  resolve(process.cwd(), 'src/shared/components/errors/ErrorNotificationSystem.css'),
  'utf8'
);

const makeError = (overrides: Partial<ErrorNotification> = {}): ErrorNotification => ({
  id: 'error-1',
  message: 'raw error',
  category: ErrorCategory.NETWORK,
  severity: ErrorSeverity.ERROR,
  timestamp: new Date('2024-01-01T00:00:00.000Z'),
  retryable: false,
  userMessage: 'Could not reach the cluster',
  technicalMessage: 'dial tcp: connection refused',
  suggestions: ['Check your network'],
  context: { action: 'listPods' },
  ...overrides,
});

describe('ErrorNotificationSystem copy button', () => {
  let container: HTMLDivElement;
  let root: ReactDOM.Root;
  const writeText = vi.mocked(Clipboard.SetText);

  beforeEach(() => {
    container = document.createElement('div');
    document.body.appendChild(container);
    root = ReactDOM.createRoot(container);
    writeText.mockReset().mockResolvedValue(undefined);
  });

  afterEach(() => {
    act(() => {
      root.unmount();
    });
    container.remove();
    vi.restoreAllMocks();
    errorsRef.current = [];
  });

  it('offers only the visible notification controls to keyboard navigation', async () => {
    errorsRef.current = [makeError({ id: 'older' }), makeError({ id: 'newer' })];
    await act(async () => {
      root.render(<ErrorNotificationSystem />);
    });
    const region = container.querySelector<HTMLElement>('[data-app-region="notifications"]');
    expect(region).not.toBeNull();
    expect(
      getTabbableElements(region).some((control) => control.closest('.error-notification--stacked'))
    ).toBe(false);
    expect(
      getTabbableElements(region).some((control) => control.closest('.error-notification--active'))
    ).toBe(true);
  });

  it('does not offer Retry without a way to repeat the failed operation', async () => {
    errorsRef.current = [makeError({ retryable: true })];
    await act(async () => root.render(<ErrorNotificationSystem />));
    expect(container.querySelector('.error-notification-retry')).toBeNull();
  });

  it('copies the formatted error text to the clipboard', async () => {
    const error = makeError();
    errorsRef.current = [error];

    await act(async () => {
      root.render(<ErrorNotificationSystem />);
      await Promise.resolve();
    });

    const copyButton = container.querySelector<HTMLButtonElement>('button[title="Copy error"]');
    expect(copyButton).toBeTruthy();

    await act(async () => {
      copyButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }));
      await Promise.resolve();
    });

    expect(writeText).toHaveBeenCalledTimes(1);
    expect(writeText).toHaveBeenCalledWith(formatErrorForClipboard(error));
  });

  it('routes clipboard failures through the global error handler', async () => {
    const clipboardError = new Error('clipboard blocked');
    writeText.mockRejectedValueOnce(clipboardError);
    const handleSpy = vi.spyOn(errorHandler, 'handle').mockReturnValue({
      message: 'clipboard blocked',
      category: ErrorCategory.UNKNOWN,
      severity: ErrorSeverity.ERROR,
      timestamp: new Date(),
      retryable: false,
      userMessage: 'clipboard blocked',
      technicalMessage: 'clipboard blocked',
      suggestions: [],
      context: {},
    });
    errorsRef.current = [makeError()];

    await act(async () => {
      root.render(<ErrorNotificationSystem />);
      await Promise.resolve();
    });

    const copyButton = container.querySelector<HTMLButtonElement>('button[title="Copy error"]');

    await act(async () => {
      copyButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }));
      await Promise.resolve();
    });

    expect(handleSpy).toHaveBeenCalledWith(
      clipboardError,
      { action: 'copyError' },
      'Failed to copy error to clipboard'
    );
  });
});

describe('ErrorNotificationSystem header label', () => {
  let container: HTMLDivElement;
  let root: ReactDOM.Root;
  let style: HTMLStyleElement;
  beforeEach(() => {
    container = document.createElement('div');
    document.body.appendChild(container);
    style = document.createElement('style');
    style.textContent = notificationStyles;
    document.head.appendChild(style);
    root = ReactDOM.createRoot(container);
  });
  afterEach(() => {
    act(() => root.unmount());
    container.remove();
    style.remove();
    errorsRef.current = [];
  });

  const headerLabel = () =>
    container.querySelector('.error-notification-category')?.textContent ?? null;

  it('shows the category when no title is set', () => {
    errorsRef.current = [makeError({ category: ErrorCategory.NETWORK })];
    act(() => root.render(<ErrorNotificationSystem />));
    expect(headerLabel()).toBe(ErrorCategory.NETWORK);
  });

  it('shows the title in place of the category when one is provided', () => {
    errorsRef.current = [makeError({ category: ErrorCategory.UNKNOWN, title: 'Export' })];
    act(() => root.render(<ErrorNotificationSystem />));
    expect(headerLabel()).toBe('Export');
  });

  it('shows the stack count on the active notification', () => {
    errorsRef.current = [makeError({ id: 'error-1' }), makeError({ id: 'error-2' })];
    act(() => root.render(<ErrorNotificationSystem />));

    const count = requireValue(
      container.querySelector('.error-notification--active .error-notification-count'),
      'active notification stack count'
    );
    expect(count.textContent).toBe('2');
    expect(window.getComputedStyle(count).display).not.toBe('none');
    expect(container.querySelectorAll('.error-notification-count')).toHaveLength(1);
  });
});
