import { useMemo } from 'react';
import { backend } from '@/core/backend-api/models';
import type { ShortcutDefinition } from '@/types/shortcuts';
import {
  type ApplicationMenuCommandExecutor,
  useApplicationMenuCommandExecutor,
} from '@/ui/layout/ApplicationMenuCommandContext';
import {
  applicationMenuAccelerators,
  applicationMenuBackupAccelerators,
  type ResolvedApplicationMenuAccelerator,
} from '@/ui/layout/applicationMenuCommands';
import { isMacPlatform, usesCustomWindowFrame } from '@/utils/platform';
import { useShortcuts } from '../hooks';

const command = backend.ApplicationMenuCommand;
const COMMAND_HELP: Partial<
  Record<backend.ApplicationMenuCommand, Pick<ShortcutDefinition, 'category' | 'helpOrder'>>
> = {
  [command.ApplicationMenuCommandNewWindow]: { category: 'Windows & Panels', helpOrder: 10 },
  [command.ApplicationMenuCommandOpenCluster]: { category: 'Windows & Panels', helpOrder: 20 },
  [command.ApplicationMenuCommandOpenWorkspace]: { category: 'Windows & Panels', helpOrder: 25 },
  [command.ApplicationMenuCommandClose]: { category: 'Windows & Panels', helpOrder: 30 },
  [command.ApplicationMenuCommandMinimise]: { category: 'Windows & Panels', helpOrder: 50 },
  [command.ApplicationMenuCommandToggleSidebar]: { category: 'Windows & Panels', helpOrder: 60 },
  [command.ApplicationMenuCommandQuit]: { category: 'Windows & Panels', helpOrder: 70 },
  [command.ApplicationMenuCommandCommandPalette]: { category: 'Search', helpOrder: 10 },
  [command.ApplicationMenuCommandZoomIn]: { category: 'Zoom', helpOrder: 10 },
  [command.ApplicationMenuCommandZoomOut]: { category: 'Zoom', helpOrder: 20 },
  [command.ApplicationMenuCommandZoomReset]: { category: 'Zoom', helpOrder: 30 },
  [command.ApplicationMenuCommandToggleObjectDiff]: { category: 'Resource Data', helpOrder: 20 },
  [command.ApplicationMenuCommandSettings]: { category: 'Settings & Tools', helpOrder: 10 },
  [command.ApplicationMenuCommandToggleAppLogs]: { category: 'Settings & Tools', helpOrder: 30 },
  [command.ApplicationMenuCommandToggleDiagnostics]: {
    category: 'Settings & Tools',
    helpOrder: 40,
  },
  [command.ApplicationMenuCommandOpenInspector]: { category: 'Settings & Tools', helpOrder: 50 },
};

const toShortcuts = (
  accelerators: ResolvedApplicationMenuAccelerator[],
  executeCommand: ApplicationMenuCommandExecutor
) =>
  accelerators.map((accelerator) => ({
    key: accelerator.key,
    modifiers: accelerator.modifiers,
    description: accelerator.label,
    ...COMMAND_HELP[accelerator.command],
    applicationMenuCommand: accelerator.command,
    handler: (event?: KeyboardEvent) => {
      if (!event?.repeat) {
        executeCommand(accelerator.command);
      }
      return true;
    },
  }));

export function ApplicationMenuShortcuts({
  enabled = true,
  execute,
}: Readonly<{ enabled?: boolean; execute?: ApplicationMenuCommandExecutor }>) {
  const contextExecutor = useApplicationMenuCommandExecutor();
  const executeCommand = execute ?? contextExecutor;
  const macPlatform = isMacPlatform();

  const shortcuts = useMemo(
    () =>
      toShortcuts(applicationMenuAccelerators(import.meta.env.DEV, macPlatform), executeCommand),
    [executeCommand, macPlatform]
  );
  const backupShortcuts = useMemo(
    () =>
      toShortcuts(
        applicationMenuBackupAccelerators(import.meta.env.DEV, macPlatform),
        executeCommand
      ),
    [executeCommand, macPlatform]
  );

  useShortcuts(shortcuts, {
    enabled: enabled && usesCustomWindowFrame(),
    discoverable: enabled && macPlatform,
    priority: 1000,
    scope: 'application-menu',
  });
  // No native menu item owns a backup key, so it dispatches here on macOS too.
  useShortcuts(backupShortcuts, {
    enabled,
    priority: 1000,
    scope: 'application-menu',
  });

  return null;
}
