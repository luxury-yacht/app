/**
 * frontend/src/modules/kubernetes/config/KubeconfigContextLabel.tsx
 *
 * One kubeconfig context as a single row: the context name, a favorite-cluster
 * marker, an invalid marker, and the source file (muted) when it differs from
 * the context name. Shared by the Command Palette and the Save Favorite
 * cluster picker.
 */

import type { types } from '@core/backend-api/models';
import { FavoriteFilledIcon } from '@shared/components/icons/FavoriteIcons';
import './KubeconfigContextLabel.css';

type KubeconfigContextLabelProps = {
  config: Pick<types.KubeconfigInfo, 'context' | 'invalid' | 'invalidReason'>;
  /** The source file, as kubeconfigFileName gives it among the listed contexts. */
  file: string;
  favorite?: boolean;
};

export const KubeconfigContextLabel = ({
  config,
  file,
  favorite = false,
}: Readonly<KubeconfigContextLabelProps>) => (
  <span className="kubeconfig-label">
    <span className="kubeconfig-label__context">{config.context}</span>
    {favorite ? (
      <span className="kubeconfig-label__favorite" role="img" aria-label="Favorite">
        <FavoriteFilledIcon width={12} height={12} />
      </span>
    ) : null}
    {config.invalid ? (
      <span className="kubeconfig-label__invalid" title={config.invalidReason}>
        ⚠ invalid
      </span>
    ) : null}
    {file !== config.context ? (
      <span className="kubeconfig-label__file" title={file}>
        {file}
      </span>
    ) : null}
  </span>
);
