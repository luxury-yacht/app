/**
 * Links from a message to one section of Settings.
 */

import { useModalState } from '@core/contexts/ModalStateContext';
import { type ReactNode, useCallback } from 'react';
import { usePanelWindowRole } from '@/core/panel-windows/PanelWindowRoleContext';
import { type SettingsTabId, setLastSettingsTab } from './settingsTabPreference';

/** Opens Settings at one section. Only the workspace window has Settings. */
export function useOpenSettingsSection() {
  const { setIsSettingsOpen } = useModalState();
  return useCallback(
    (section: SettingsTabId) => {
      // Settings opens on the last section used.
      setLastSettingsTab(section);
      setIsSettingsOpen(true);
    },
    [setIsSettingsOpen]
  );
}

type SettingsSectionLinkProps = Readonly<{ section: SettingsTabId; children: ReactNode }>;

function WorkspaceSettingsSectionLink({ section, children }: SettingsSectionLinkProps) {
  const openSettingsSection = useOpenSettingsSection();
  return (
    <button
      type="button"
      className="settings-section-link"
      onClick={() => openSettingsSection(section)}
    >
      {children}
    </button>
  );
}

/**
 * A Settings section named in a message, as a link that opens it. Settings
 * lives in the workspace window, so a detached panel window shows the name as
 * text.
 */
export function SettingsSectionLink({ section, children }: SettingsSectionLinkProps) {
  const panelWindowRole = usePanelWindowRole();
  if (panelWindowRole) {
    return <>{children}</>;
  }
  return <WorkspaceSettingsSectionLink section={section}>{children}</WorkspaceSettingsSectionLink>;
}
