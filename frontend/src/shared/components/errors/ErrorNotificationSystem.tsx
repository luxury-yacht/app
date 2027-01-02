/**
 * frontend/src/shared/components/errors/ErrorNotificationSystem.tsx
 *
 * UI component for ErrorNotificationSystem.
 * Handles rendering and interactions for the shared components.
 */

import { type ErrorNotification, useErrorContext } from '@contexts/ErrorContext';
import { nameClustersInText } from '@core/cluster-workspace/clusterDisplayName';
import { writeClipboardText } from '@core/desktop-runtime';
import { parseClusterScope } from '@core/refresh/clusterScope';
import { CopyIcon } from '@shared/components/icons/LogIcons';
import { withStableListKeys } from '@shared/utils/stableListKeys';
import { type ErrorSeverity, errorHandler } from '@utils/errorHandler';
import { errorStatusOf } from '@utils/errorStatus';
import type React from 'react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { formatErrorForClipboard } from './formatErrorForClipboard';
import './ErrorNotificationSystem.css';

// Matches the copy-feedback reset delay used elsewhere (e.g. AppLogsPanel).
const COPY_FEEDBACK_RESET_MS = 1200;

interface ErrorNotificationItemProps {
  error: ErrorNotification;
  onDismiss: (id: string) => void;
  onRetry: (id: string, retryFn: () => Promise<void>) => void;
  stackPosition: number;
  stackSize: number;
}

const getAutoDismissClass = (error: ErrorNotification) => {
  if (!error.autoDismiss) {
    return '';
  }
  return error.autoDismissTimeout && error.autoDismissTimeout >= 10000
    ? 'error-notification--auto-dismiss-long'
    : 'error-notification--auto-dismiss-short';
};

// Notifications outlive the selected tab. Reads carry their origin in
// the refresh scope, and writes carry the target of the action.
const notificationMessage = (error: ErrorNotification) => {
  const status = errorStatusOf(error.originalError);
  const { scope, domain, clusterId: target } = error.context ?? {};
  const origin = domain && typeof scope === 'string' ? parseClusterScope(scope).clusterId : '';
  const clusterId = status?.userAction ? (target ?? status.ref?.clusterId) : origin;
  return typeof clusterId === 'string' && clusterId
    ? `Cluster ${nameClustersInText(clusterId)} · ${error.userMessage}`
    : error.userMessage;
};

const ErrorNotificationItem: React.FC<ErrorNotificationItemProps> = ({
  error,
  onDismiss,
  onRetry,
  stackPosition,
  stackSize,
}) => {
  const getSeverityClass = (severity: ErrorSeverity) => `error-notification-${severity}`;
  const [copyFeedback, setCopyFeedback] = useState<'idle' | 'copied' | 'error'>('idle');
  const copyFeedbackTimerRef = useRef<number | null>(null);

  // Clear any pending feedback-reset timer when this notification unmounts.
  useEffect(
    () => () => {
      if (copyFeedbackTimerRef.current !== null) {
        window.clearTimeout(copyFeedbackTimerRef.current);
      }
    },
    []
  );

  const handleCopyError = useCallback(async () => {
    try {
      await writeClipboardText(formatErrorForClipboard(error));
      setCopyFeedback('copied');
    } catch (err) {
      setCopyFeedback('error');
      errorHandler.handle(err, { action: 'copyError' }, 'Failed to copy error to clipboard');
    }
    if (copyFeedbackTimerRef.current !== null) {
      window.clearTimeout(copyFeedbackTimerRef.current);
    }
    copyFeedbackTimerRef.current = window.setTimeout(() => {
      copyFeedbackTimerRef.current = null;
      setCopyFeedback('idle');
    }, COPY_FEEDBACK_RESET_MS);
  }, [error]);

  const isTop = stackPosition === 0;
  const autoDismissClass = getAutoDismissClass(error);
  const retry = error.retryable ? error.context?.retryFn : undefined;

  const stackStyle = {
    '--notification-stack-index': `${stackPosition}`,
    '--notification-stack-count': `${stackSize}`,
  } as React.CSSProperties;
  const copyButtonTitle = { idle: 'Copy error', copied: 'Copied', error: 'Copy failed' }[
    copyFeedback
  ];

  return (
    <div
      className={`error-notification ${getSeverityClass(error.severity)} ${
        isTop ? 'error-notification--active' : 'error-notification--stacked'
      } ${autoDismissClass}`}
      data-stack-size={stackSize}
      inert={!isTop}
      style={stackStyle}
    >
      <div className="error-notification-header">
        {isTop && stackSize > 1 && <span className="error-notification-count">{stackSize}</span>}
        <span className="error-notification-category">{error.title ?? error.category}</span>
        {!!error.autoDismiss && (
          <span className="error-notification-auto-dismiss" title="Will auto-dismiss">
            ⏱️
          </span>
        )}
        <button
          type="button"
          className={`error-notification-copy${
            copyFeedback === 'copied' ? ' error-notification-copy--copied' : ''
          }${copyFeedback === 'error' ? ' error-notification-copy--error' : ''}`}
          onClick={handleCopyError}
          title={copyButtonTitle}
          aria-label="Copy error"
        >
          <CopyIcon width={16} height={16} />
        </button>
        <button
          type="button"
          className="error-notification-dismiss"
          onClick={() => onDismiss(error.id)}
          title="Dismiss"
        >
          ✕
        </button>
      </div>

      <div className="error-notification-body">
        <p className="error-notification-message">{notificationMessage(error)}</p>

        {error.suggestions && error.suggestions.length > 0 && (
          <div className="error-notification-suggestions">
            <p className="suggestions-label">Suggestions:</p>
            <ul>
              {withStableListKeys(error.suggestions, (suggestion) => suggestion).map(
                ({ key, value: suggestion }) => (
                  <li key={key}>{suggestion}</li>
                )
              )}
            </ul>
          </div>
        )}

        {error.context && Object.keys(error.context).length > 0 && (
          <details className="error-notification-details">
            <summary>Technical Details</summary>
            <div className="technical-details">
              <p className="technical-message">
                {nameClustersInText(error.technicalMessage ?? '')}
              </p>
              <pre className="error-context">
                {nameClustersInText(JSON.stringify(error.context, null, 2))}
              </pre>
            </div>
          </details>
        )}
      </div>

      {typeof retry === 'function' && (
        <div className="error-notification-actions">
          <button
            type="button"
            className="error-notification-retry"
            onClick={() => onRetry(error.id, retry as () => Promise<void>)}
          >
            Retry
          </button>
        </div>
      )}
      {!!error.autoDismiss && (
        <div className="error-notification-progress" aria-hidden="true">
          <span className="error-notification-progress-bar" />
        </div>
      )}
    </div>
  );
};

export const ErrorNotificationSystem: React.FC = () => {
  const { errors, dismissError, dismissAllErrors, retryError } = useErrorContext();

  if (errors.length === 0) {
    return null;
  }

  return (
    <div className="error-notification-container" data-app-region="notifications">
      <div className="error-notification-list">
        {errors.map((error, index) => (
          <ErrorNotificationItem
            key={error.id}
            error={error}
            onDismiss={dismissError}
            onRetry={retryError}
            stackPosition={errors.length - 1 - index}
            stackSize={errors.length}
          />
        ))}
      </div>

      <div className="error-notification-header-actions">
        <button type="button" className="dismiss-all-btn" onClick={dismissAllErrors}>
          {errors.length > 1 ? `Dismiss All (${errors.length})` : 'Dismiss'}
        </button>
      </div>
    </div>
  );
};
