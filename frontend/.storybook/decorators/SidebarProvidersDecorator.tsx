/**
 * Storybook decorator that wraps stories in all providers needed by layout
 * components (Sidebar, AppHeader, etc.). Mirrors the provider tree from App.tsx.
 *
 * Go backend overrides are installed once in preview.ts — not here.
 *
 * Uses a unique key on the provider tree root to force a full remount (and
 * fresh React state) each time Storybook renders a new story. This works
 * around the refreshOrchestrator singleton accumulating dirty state across
 * story navigations within the shared iframe.
 */

import { AuthErrorProvider } from '@core/contexts/AuthErrorContext';
import { ClusterLifecycleProvider } from '@core/contexts/ClusterLifecycleContext';
import { ErrorProvider } from '@core/contexts/ErrorContext';
import { FavoritesProvider } from '@core/contexts/FavoritesContext';
import { KubernetesProvider } from '@core/contexts/KubernetesProvider';
import { ZoomProvider } from '@core/contexts/ZoomContext';
import { PanelLifecycleGuardProvider } from '@core/panel-windows/panelLifecycleGuards';
import type { Decorator } from '@storybook/react';
import { DockablePanelProvider } from '@ui/dockable';
import { KeyboardProvider } from '@ui/shortcuts';

let mountCounter = 0;

export const SidebarProvidersDecorator: Decorator = (Story) => {
  // Increment on each decorator call (i.e. each story navigation).
  // Using this as the React key forces the entire provider tree to
  // unmount and remount, giving singletons a clean starting state.
  const key = ++mountCounter;

  return (
    <ErrorProvider key={key}>
      <ZoomProvider>
        <KeyboardProvider>
          <AuthErrorProvider>
            <KubernetesProvider>
              <ClusterLifecycleProvider>
                <FavoritesProvider>
                  <PanelLifecycleGuardProvider>
                    <DockablePanelProvider>
                      <div style={{ height: '100vh', display: 'flex', flexDirection: 'column' }}>
                        <Story />
                      </div>
                    </DockablePanelProvider>
                  </PanelLifecycleGuardProvider>
                </FavoritesProvider>
              </ClusterLifecycleProvider>
            </KubernetesProvider>
          </AuthErrorProvider>
        </KeyboardProvider>
      </ZoomProvider>
    </ErrorProvider>
  );
};
