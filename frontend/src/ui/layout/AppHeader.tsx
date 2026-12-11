import { SearchIcon } from '@shared/components/icons/SharedIcons';
import FavMenuDropdown from '@ui/favorites/FavMenuDropdown';
import ConnectivityStatus from '@ui/status/ConnectivityStatus';
import MetricsStatus from '@ui/status/MetricsStatus';
import SessionsStatus from '@ui/status/SessionsStatus';
import UpdateStatus from '@ui/status/UpdateStatus';
import React from 'react';
import { backend } from '@/core/backend-api/models';
import { eventBus } from '@/core/events';
import { formatShortcut } from '@/ui/shortcuts/utils';
import { isMacPlatform, usesCustomWindowFrame } from '@/utils/platform';
import AppMenuBar from './AppMenuBar';
import { applicationMenuAccelerators } from './applicationMenuCommands';
import WindowHeader from './WindowHeader';

// The tooltip shows the key the app menu uses for the palette.
const paletteTooltip = (): string => {
  const accelerator = applicationMenuAccelerators(false, isMacPlatform()).find(
    ({ command }) => command === backend.ApplicationMenuCommand.ApplicationMenuCommandCommandPalette
  );
  return accelerator
    ? `Command Palette (${formatShortcut(accelerator.key, accelerator.modifiers)})`
    : 'Command Palette';
};

const AppHeader: React.FC<{ title?: string }> = ({ title }) => (
  <WindowHeader title={title} leading={usesCustomWindowFrame() ? <AppMenuBar /> : null}>
    <div className="app-header-controls">
      <UpdateStatus />
      <div className="status-indicators">
        <ConnectivityStatus />
        <MetricsStatus />
        <SessionsStatus />
      </div>
      <FavMenuDropdown />
      <button
        type="button"
        className="settings-button"
        onClick={() => eventBus.emit('command-palette:open')}
        title={paletteTooltip()}
        aria-label="Command Palette"
      >
        <SearchIcon width={14} height={14} />
      </button>
    </div>
  </WindowHeader>
);

export default React.memo(AppHeader);
