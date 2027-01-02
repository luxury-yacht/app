/**
 * frontend/src/components/errors/specialized/RouteErrorBoundary.tsx
 *
 * UI component for RouteErrorBoundary.
 * Handles rendering and interactions for the shared components.
 */

import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { ErrorBoundary } from '@shared/components/errors/ErrorBoundary';
import type React from 'react';
import type { ReactNode } from 'react';
import { workspaceViews } from '@/core/navigation/workspaceViews';

interface RouteErrorBoundaryProps {
  children: ReactNode;
  routeName: string;
}

export const RouteErrorBoundary: React.FC<RouteErrorBoundaryProps> = ({ children, routeName }) => {
  const { selectedClusterId } = useKubeconfig();
  // Global owns one view across selections. A cluster owns its whole
  // route subtree, including the error boundaries inside lazy views.
  const owner = routeName === 'global' ? undefined : selectedClusterId;
  return (
    <ErrorBoundary
      key={owner}
      scope={`route-${routeName}`}
      fallback={(_, reset) => (
        <div className="route-error-fallback">
          <h1>Page Error</h1>
          <p>The {routeName} page encountered an error and cannot be displayed.</p>
          <div className="route-error-actions">
            <button type="button" onClick={reset} className="btn-reset">
              Try Again
            </button>
            <button type="button" onClick={() => window.history.back()} className="btn-reload">
              Go Back
            </button>
            <a
              href="/"
              onClick={(event) => {
                event.preventDefault();
                workspaceViews.reset(selectedClusterId);
                reset();
              }}
            >
              Go to Home
            </a>
          </div>
        </div>
      )}
      resetKeys={[routeName]}
    >
      {children}
    </ErrorBoundary>
  );
};
