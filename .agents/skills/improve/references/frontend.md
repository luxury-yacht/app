# Frontend Checklist

Without an area, sample files across `core/`, `modules/`, `shared/`, and `ui/`.
Example areas: `refresh`, `object-panel`, `browse`, `tables`, `streaming`. Open
backend contracts only when a candidate crosses into a backend producer.

| Tier | Category | Look for |
| --- | --- | --- |
| Security | XSS vectors | `dangerouslySetInnerHTML`, unescaped DOM-attribute interpolation, untrusted HTML from K8s annotations, labels, or events |
| Security | Sensitive data | Kubeconfig contents, tokens, or secrets in console logs, unencrypted `localStorage`, or React DevTools-visible state |
| Security | Bypassed network boundary | `fetch`/`XMLHttpRequest` outside `core/refresh/**` and `core/data-access/**` (Biome `no-direct-fetch` catches only `fetch`) |
| Security | Injection via K8s data | User-controlled names, labels, or annotations used unsanitized in URLs, DOM IDs, or code-building template literals |
| Security | Prototype pollution | Deep merges, spreads of unvalidated external objects, `Object.assign` from API responses without key allowlists |
| Security | Dependency risk | `package.json` versions with known CVEs |
| Stability | Memory leaks | Subscriptions, listeners, timers, or stream handlers not cleaned up in the `useEffect` return; streams left open on unmount |
| Stability | Error boundaries | Trees (especially detail panels and streaming components) where one bad K8s response crashes the app |
| Stability | Race conditions | Stale closures in `useEffect`/`useCallback`; async work that updates state after unmount |
| Stability | Null safety | Missing optional chaining on nullable K8s fields; array methods on possibly undefined values |
| Stability | Multi-cluster | Components or hooks that assume one cluster, ignore `clusterId`, or keep state across a cluster switch |
| Stability | State consistency | Stale cache after cluster/namespace switch, contexts not cleared on disconnect, derived state that can desync |
| Performance | Re-renders | Missing `memo`, inline object/array/function props, unstable context values |
| Performance | Bundle size | Heavy imports that could be lazy-loaded; barrel re-exports pulling whole modules |
| Performance | Computation | Missing `useMemo`/`useCallback` for nontrivial work, or wrong dependency arrays |
| Performance | Redundant fetching | Components requesting the same data independently instead of sharing via the refresh orchestrator |
| Performance | Tables | GridTable lists without row virtualization; column factories recreated each render |
| Performance | CSS waste | Unused classes, broad selectors causing layout thrash, missing `will-change` on animated elements |
| Simplicity | Dead code | Exported components/hooks/utils with no imports, unreachable branches, commented-out JSX |
| Simplicity | Duplication | Copy-pasted component logic, repeated fetch-and-transform code, similar components that could share a base |
| Simplicity | Over-abstraction | Pass-through wrapper components, hooks wrapping a single `useState`, unnecessary HOCs |
| Simplicity | Consolidation | Near-identical utilities or type definitions that could be unified |
| Simplicity | Stale patterns | Class components, legacy context API, patterns the codebase has moved away from |

Cross-boundary effects to note: the backend sends data the frontend processes
unsafely, the fix needs a backend response-shape change, or a frontend
performance issue is really backend over-fetching.

Biome owns formatting and import order.
