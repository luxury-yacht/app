# Meaningful tests

Before adding a test, state the user-visible failure or nontrivial data contract
it protects. If its only justification is that a function exists, a line is
uncovered, or the implementation currently renders something, do not add it.

## What to test

- Actions and results: navigation targets, filtering and sorting, edits,
  persistence and rollback, command payloads, clipboard/export contents.
- State and lifecycle: loading versus empty versus error, readiness gates,
  recovery, cancellation, stale results, subscriptions, and cleanup.
- Correctness boundaries: cluster isolation, complete object identity,
  permissions, redaction, parsing, unit conversion, and serialization.
- Accessibility and interaction: semantic roles, accessible names, focus
  movement, keyboard activation, disabled actions, and reachable controls.

Prefer the smallest real boundary that reproduces the failure. Mock external
dependencies as needed, but assert what the app does with their results. A
test of a mock's own output or a duplicate of the implementation is not evidence
of app behavior. Add parameterized cases only for distinct failure modes or
boundary values, not every spelling of equivalent copy.

Resource collection, table-source, watch, cache, and signal changes must meet the
[freshness acceptance
checks](../architecture/data-freshness.md#required-evidence-for-resource-source-changes).
Treat production wiring as a data contract; isolated producer and consumer tests do not
prove that the application connects them.

Test a shared component or hook's contract once, not in every consumer suite. Keep
consumer tests for distinct wiring, identity, permissions, or outcomes. A mock setter
that rewrites captured props does not test persistence or resizing. Do not test barrel
exports, type-only imports, trivial getters, or a fixture created inside the test.

For lookup tables, test representative entries and each fallback or alias path. Copy the
whole table only when exact membership is the contract, such as an API allowlist.

To show that a new test fails without the fix, put the bug back by hand: copy the fixed file to
a scratch folder, edit it, run the test, and copy it back (or use `go test -overlay`). Never use
`git stash` or `git checkout` for this.

Traps that make a test pass or fail for the wrong reason:

- **client-go's fake clientset never sets `metadata.resourceVersion`.** The app treats an
  unchanged version as a repeat (`ResourceVersionUnchanged`) and an empty one as a change, so a
  test of repeats must set a version on each object, and change it on each update. A handler's
  resync is never shorter than 1 s, so use at least that and about 2.5 s of quiet. The fake does
  replay changes made between list and watch, so a lost one never explains a flake.
- **`vi.resetModules()` keeps mocked modules.** A factory that throws for one test needs
  `vi.doMock` in that test, with the normal one registered again in `beforeEach`.
- **A mocked capability store hides a control that never appears.** Prove a gate with the real
  one and fake only its query, as in
  [nodeShellCapability.test.tsx](../../frontend/src/modules/object-panel/components/ObjectPanel/hooks/nodeShellCapability.test.tsx).
- **A test that fails only under load is often a race in the app.** Reproduce it with the CPU
  busy and many shuffled runs before changing the harness.

## What to leave to review

Do not create tests solely to freeze wording, date decoration, CSS class names, theme
tokens, icon sizes, DOM wrappers, or static render smoke checks, and do not scan source
text for them. Review copy and appearance in the rendered UI.

Strings are not worthless. Finding a button by its accessible name is fine when the test
then uses it and checks the result. A fixture name that proves the right resource was
selected, CSV escaping, URLs, units, time zones, and missing data versus zero are
contracts. When recovery guidance is the only sign of a decision, assert the minimum that
tells the paths apart. Otherwise prefer typed state, enabled or disabled controls, and
callback payloads over a whole message.

A CSS test needs an interaction or accessibility contract, such as a surface that must not
intercept input. A jsdom style assertion proves neither native layout nor hit testing.

## Maintaining the suite

- From a mixed test, remove the copy and style assertions and keep the behavioral ones.
  Delete a whole test only after checking its assertions and nearby coverage, never by name
  or matcher. Moving the same assertions into a loop is not pruning.
- When pruning, check that the app still reaches the code under test. Before removing an
  orphaned module and its tests, search imports, re-exports, lazy
  loaders, and runtime entry points. A dependency audit lists candidates; it proves nothing.
- For a shared pass-through path, keep one consumer test. Vary the kind only when the
  behavior branches on it.
- Pruning changes no production behavior and no test or coverage configuration.
  Investigate lost coverage of meaningful branches; a drop from presentation tests is fine.

## Frontend state

Frontend suites run the app's state owners for real, never as mocks, through
`installAppStateHarness()`. Its boundary, mount modes, seeding, and isolation rules are in
[test-harness.md](../frontend/test-harness.md). Its Settling section covers
`vitest.setup.ts`, so it applies to every frontend test.

## Test speed

Go runs packages in parallel but most tests in a package serially, so one slow
test sets the backend wall time. Spend a test's time on its own work:

- Assert that something happened by waiting for it, not by sleeping through a
  fixed window. Only "must not happen" checks need a window; run independent
  cases that wait on one with `t.Parallel()`.
- A test client built from a `rest.Config` sets `QPS: -1`. Client-go's default
  5 QPS limiter otherwise throttles startup's dozens of access reviews.
- Exhaustive oracle products sample with `testsupport.SampleCaseUnderRace`
  ([race_sample.go](../../backend/testsupport/race_sample.go)): race builds run
  every unfiltered case plus a covering subset of the filtered ones, and plain
  builds the whole product. Put each filter's match-all value at index 0, because
  a narrow filter can leave rows that tie on the sort key. Never skip them under
  race; `qc:prerelease` runs only `test:race`.

Find slow tests from per-test `Elapsed` in `go test -json -count=1 ./...` and per
file in Vitest's JSON reporter, and compare before and after a change.

## Test environment

Isolate the backend test process's config and cache directories before fixtures
run, as in [TestMain](../../backend/main_test.go). Per-test overrides must restore
to those disposable roots so late background work cannot write real app settings.
Validate isolation through the real state resolver in a child process. Pin Go's
build cache, `GOPATH`, and `GOENV` to their real locations first, because Go
derives them from `HOME` and a `go` subprocess would otherwise rebuild from an
empty cache. Resolve them without running `go`, which writes telemetry under the
inherited `HOME`.

Run `vitest` itself only from `frontend/`; path aliases resolve through its Vite config. For a
scratch test outside the repository, give its folder a `package.json` with `"type": "module"`, a
`node_modules` link to `frontend/node_modules`, and a config that merges `createViteConfig` with
`root` set to `frontend/`, `test.dir` and `cacheDir` in the scratch folder, and `server.fs.allow`.
The setup mutes `console.log`, so write results to a file.

Finish binding generation before source-inventory tests enumerate frontend files;
generation can create and remove temporary trees. If generated coverage HTML enters
frontend lint scope, preserve the reports outside the frontend tree and rerun the
unchanged gate. Keep coverage summaries for evidence; do not weaken source lint.
