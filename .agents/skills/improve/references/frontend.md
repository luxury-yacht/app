# Frontend Checklist

Without an area, sample files across `core/`, `modules/`, `shared/`, and `ui/`. Example areas:
`refresh`, `object-panel`, `browse`, `tables`, `streaming`. Open backend contracts only when a
candidate crosses into a backend producer.

- **Security**
  - Kubernetes names, labels, annotations, or events reaching `dangerouslySetInnerHTML`, DOM
    attributes, URLs, or built code without escaping.
  - Kubeconfig contents, tokens, or secrets in console logs or `localStorage`.
  - Network requests outside `core/refresh/**` and `core/data-access/**`. Biome's
    `no-direct-fetch` catches only `fetch`, not `XMLHttpRequest`.
  - Deep merges or `Object.assign` from API data without a key allowlist.
  - `package.json` versions with known CVEs.
- **Stability**
  - Subscriptions, listeners, timers, or streams not cleaned up on unmount.
  - Trees without an error boundary where one bad response crashes the app.
  - Stale closures, and async work that updates state after unmount.
  - Nullable Kubernetes fields used without a check.
  - Components that assume one cluster, ignore `clusterId`, or keep state across a cluster or
    namespace switch.
  - Derived state that can drift from its source.
- **Performance**
  - Unstable props or context values that re-render large trees, and wrong dependency arrays.
  - Heavy imports that could load lazily, and barrel files that pull in whole modules.
  - Components fetching the same data separately instead of through the refresh orchestrator.
  - GridTable lists without row virtualization, or column factories recreated each render.
  - Unused CSS classes and broad selectors that cause layout thrash.
- **Simplicity**
  - Exports with no imports, unreachable branches, and commented-out JSX.
  - Copied component logic, or near-identical utilities and types.
  - Pass-through components and hooks that wrap a single `useState`.
  - Patterns the rest of the codebase has moved away from.

Note when the backend sends data the frontend handles unsafely, when a fix needs a different
response shape, or when a slow view is really backend over-fetching.
