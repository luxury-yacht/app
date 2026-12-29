# Biome policy

Biome owns frontend formatting, linting, import organization, and the repository's Grit
rules. The commented `frontend/biome.jsonc` is the authoritative configuration.

## Strictness

- New code passes the global rules without broad overrides. Change the code before
  considering an exception. Tests and production share the same type-safety and
  hook-dependency rules.
- Generated code and protocol boundaries may keep narrow exceptions when a rule conflicts
  with what the boundary must do.
- The baseline is the `recommended` preset plus rules promoted one at a time. Audit new
  releases the same way. Rejected: the `all` preset, which has framework and domain rules
  that do not describe this app.
- `useMaxParams` allows seven parameters. Five to seven is allowed on purpose for callbacks,
  coordinates, and compact transformations; above that, group inputs into a typed object.

## Project rules and blocked candidates

Last evaluated 2026-12-27 on Biome 2.6.11.

- **Known gap: two enabled rules do not run.** `noImportCycles` and `noUnresolvedImports` are
  on in `frontend/biome.jsonc`, but that file is `"root": false` and extends the root config,
  and in that layout a plain `biome lint` skips rules that need the whole project. `--only`
  runs them and reports 16 errors: 7 import cycles in `src/ui/dockable`, and 9 false
  positives that say `react` has no export named `Fragment`, `StrictMode`, or `Suspense`.
- The same rules, and the `types` domain, do run when the **root** `biome.jsonc` enables them.
  A rule set only in `frontend/biome.jsonc` may be silent, so a clean run is no evidence.
- Do not fix this with `"root": true` in `frontend/biome.jsonc`. The gate still passes, but
  Biome run from the repository root, and editors opened there, fail with "Found a nested
  root configuration".
- `noUnnecessaryConditions` and `useArraySortCompare` stay out of the gate because of their
  findings, 208 and 22 (all of the second in tests).
  - `noUnnecessaryConditions` has false positives on mutable class fields
    (`ResourceStreamConnection.closed`). Acting on them deletes live logic. Many `??` and
    `?.` findings guard wire or saved data whose types promise more than the runtime does.
  - Keep the explicit UTF-16 comparators that satisfy `useArraySortCompare`.

After each Biome upgrade, or before enabling a project or type rule, test with a positive
control: a scratch copy of both configs, `frontend/src`, and `frontend/biome-plugins`, with
`node_modules` symlinked. Enable the rule there and lint this probe, and a pair of files that
import each other, without `--only`. A rule that stays silent adds a gate that does nothing.

```ts
export function head<T>(items: T[]) {
  if (items) {
    return items[0];
  }
}
export const sorted = (values: number[]) => values.sort();
```

## Import resolution

Prefer namespace imports for CommonJS packages, so every tool agrees on the module shape.
Rejected until Biome reads the project's TypeScript paths and bundler resolution:

- `noUndeclaredDependencies` treats TS and Vite aliases (`@shared/components`) as npm
  packages. Declaring them would be fake dependencies.
- `useImportExtensions` would tie imports to filenames without improving resolution.

## Rules deliberately not adopted

Rejected as blanket gates in the 2026-07-11 audit. Revisit when a rule or the architecture
changes.

| Rule | Why not |
| --- | --- |
| `performance.useTopLevelRegex` | Hoisting every expression can slow startup. Hoist hot ones when profiling supports it. |
| `performance.noJsxPropsBind` | Most findings are DOM handlers, which cannot invalidate a memoized child. Stabilize callbacks only when profiling or API identity requires it. |
| `style.useComponentExportOnlyModules` | Context hooks share their provider's module on purpose. Accept a full reload. |
| `suspicious.useAwait` | Hits are promise-returning brokers and adapters. Removing `async` changes synchronous throws and settlement. |
| `style.useDefaultSwitchClause` | Switches exhaust typed unions, where a default would hide new members, or read `KeyboardEvent.key`, where it does nothing. |
| `complexity.noForEach` | It matches every method named `forEach`, and loop form is a convention. |
| `complexity.noVoid` | `void promise` marks detached work, and `void token` is the hook contract below. Detached promises still handle rejection where they are owned. |
| `style.noDefaultExport` | Storybook, Vite config, and asset declarations require default exports. |
| `style.useGlobalThis` | `window` and `document` name the browser owner on purpose. |
| `performance.noReExportAll` | The re-exports are complete owned contracts. Listing each would drift. |
| `performance.noBarrelFile` | Findings are maintained entry points that keep dependency direction. |
| `performance.noNamespaceImport` | Findings are cohesive APIs that Vite can tree-shake. |

## React hook dependencies

- Dependency arrays hold only what the callback reads (`reportUnnecessaryDependencies`).
  Setters, dispatchers, refs, and module constants do not belong.
- When a revision, identity, or measurement should rerun a callback that does not read it,
  write `void token;` inside and list `token`. That keeps the analysis working there.
- For mount-only work that needs current logic, call a `useEffectEvent` callback from a
  `useEffect` with an empty array.
- When the lifecycle is not obvious, prove rerun, cleanup, and stable lifetime with a
  caller-level test.
- Dependency suppressions and custom lifetime-hook allowlists are not approved. No check
  catches one, and `ShellTab.tsx` has one.

## Suppressions and overrides

- An inline suppression names each exact rule, gives the real reason after `:`, and sits
  directly on the statement. `npm run check:biome-suppressions --prefix frontend` checks the
  form, the rule names, and that a reason is given.
- Config exceptions stay in `frontend/biome.jsonc`, not in a separate manifest.
- `frontend/scripts/check-biome-boundaries.test.mjs` tests the Grit plugins, both alone and
  through the real config, so an inert glob fails.
- **Permanent:** `style.noRestrictedImports` allows the generated binding under
  `src/core/backend-api/**`, the facade that isolates it, and still bans Sentry there. It is
  off only in `src/core/telemetry/sentry.ts`, the Sentry boundary. Remove these when Biome
  can express an allowed entry point.
- **Temporary:** `correctness.noComponentHookFactories` is off for tests, because probes are
  still defined inside test bodies. Remove it when the cleanup in the [to-do list](../todo.md) lands.
- `--only` runs a rule even where an override turns it off. Check an override with a plain
  `biome lint`.

Before adding or widening an override: record the rule's exact findings, confirm no native
element, typed helper, or refactor satisfies it, limit it to exact files and rules, and test
the behavior the rule would have protected.

`npm run check --prefix frontend` runs the Biome, error-reporting, and suppression checks. The
plugin and glob tests run with the frontend tests.
