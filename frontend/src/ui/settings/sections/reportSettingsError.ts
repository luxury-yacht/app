import { errorHandler } from '@utils/errorHandler';
import { errorStatusOf } from '@/utils/errorStatus';

// Settings conflicts describe a window blocking the change. The default
// conflict message is for writes to Kubernetes objects.
export function reportSettingsError(error: unknown, action: string) {
  const status = errorStatusOf(error);
  errorHandler.handle(
    error,
    { action },
    status?.reason === 'Conflict' ? status.message : undefined
  );
}
