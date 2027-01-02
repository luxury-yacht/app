import { ErrorSurface } from '@shared/components/errors/ErrorSurface';
import LoadingSpinner from '@shared/components/LoadingSpinner';
import { errorHandler } from '@utils/errorHandler';
import {
  Component,
  type ComponentType,
  type ReactNode,
  Suspense,
  useSyncExternalStore,
} from 'react';

class ErrorBoundary extends Component<
  { children: ReactNode },
  { hasError: boolean; error: Error | null }
> {
  constructor(props: { children: ReactNode }) {
    super(props);
    this.state = { hasError: false, error: null };
  }

  static getDerivedStateFromError(error: Error) {
    return { hasError: true, error };
  }

  componentDidCatch(error: Error, errorInfo: React.ErrorInfo) {
    errorHandler.handle(error, { action: 'componentError', errorInfo });
  }

  render() {
    if (this.state.hasError) {
      return (
        <div className="error-boundary" data-testid="error-boundary">
          <h2>Something went wrong</h2>
          <details style={{ whiteSpace: 'pre-wrap' }}>
            <ErrorSurface kind="reported" message={this.state.error?.toString()} />
          </details>
        </div>
      );
    }
    return this.props.children;
  }
}

type LoadedView<P> = { default: ComponentType<P> } | { error: unknown };

// Mount each route as soon as its own chunk resolves. Using a Suspense retry
// for the import delays a second, unrelated route opened just after the first.
function viewSource<P>(load: () => Promise<{ default: ComponentType<P> }>) {
  let result: LoadedView<P> | undefined;
  let started = false;
  const listeners = new Set<() => void>();
  const resolve = (value: LoadedView<P>) => {
    result = value;
    for (const listener of listeners) {
      listener();
    }
  };
  return {
    snapshot: () => result,
    subscribe(listener: () => void) {
      listeners.add(listener);
      if (!started) {
        started = true;
        void Promise.resolve()
          .then(load)
          .then(resolve, (error: unknown) => resolve({ error }));
      }
      return () => listeners.delete(listener);
    },
  };
}

function View<P extends object>({
  source,
  viewProps,
  fallback,
}: Readonly<{
  source: ReturnType<typeof viewSource<P>>;
  viewProps: P;
  fallback: ReactNode;
}>) {
  const result = useSyncExternalStore(source.subscribe, source.snapshot);
  if (!result) {
    return fallback;
  }
  if ('error' in result) {
    throw result.error;
  }
  const Loaded = result.default;
  return <Loaded {...viewProps} />;
}

export function withLazyBoundary<P extends object>(
  importFn: () => Promise<{ default: ComponentType<P> }>,
  loadingMessage?: string | null
) {
  return wrapLazyBoundary<P>(View, viewSource(importFn), loadingMessage);
}

function wrapLazyBoundary<P extends object>(
  DeferredView: typeof View<P>,
  source: ReturnType<typeof viewSource<P>>,
  loadingMessage?: string | null
) {
  const fallback = loadingMessage === null ? null : <LoadingSpinner message={loadingMessage} />;
  const WrappedComponent = (props: Readonly<P>) => (
    <ErrorBoundary>
      <Suspense fallback={fallback}>
        <DeferredView source={source} viewProps={props} fallback={fallback} />
      </Suspense>
    </ErrorBoundary>
  );
  WrappedComponent.displayName = 'withLazyBoundary(LazyComponent)';
  return WrappedComponent;
}
