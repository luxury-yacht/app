import { closeWindow } from '@core/desktop-runtime';
import type { ViewType } from '@/types/navigation/views';

interface CloseActiveClusterOrWindowOptions {
  viewType: ViewType;
  selectedKubeconfig: string;
  selectedKubeconfigs: readonly string[];
  closeKubeconfig: (selectionOrClusterId: string) => Promise<void>;
}

/** Closes the active cluster's tab, or the window when no cluster is open. */
export async function closeActiveClusterOrWindow({
  viewType,
  selectedKubeconfig,
  selectedKubeconfigs,
  closeKubeconfig,
}: CloseActiveClusterOrWindowOptions): Promise<void> {
  // Global hides the active cluster, and its own tab cannot be closed.
  if (viewType === 'global') {
    return;
  }
  if (selectedKubeconfigs.length === 0) {
    await closeWindow();
    return;
  }
  if (!selectedKubeconfig || !selectedKubeconfigs.includes(selectedKubeconfig)) {
    return;
  }
  await closeKubeconfig(selectedKubeconfig);
}
