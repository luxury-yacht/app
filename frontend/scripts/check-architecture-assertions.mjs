// Only loaded by the architecture runner. Vitest counts expect(value) before
// a matcher runs, and its built-in counter misses Vitest's assert interface.
import { AsyncLocalStorage } from 'node:async_hooks';
import { aroundEach, chai, expect as globalExpect } from 'vitest';

const assertions = new AsyncLocalStorage();

chai.use(({ Assertion }) => {
  Assertion.overwriteMethod(
    'assert',
    (check) =>
      function observe(...args) {
        const scope = assertions.getStore();
        if (scope) {
          scope.checked = true;
        }
        return check.apply(this, args);
      }
  );
});

aroundEach(async (run, context) => {
  const scope = { checked: false };
  await assertions.run(scope, run);
  // Some Vitest matchers (e.g. spy arguments) compare values without Chai.
  if (
    !scope.checked &&
    !globalExpect.getState().assertionCalls &&
    !context.expect.getState().assertionCalls
  ) {
    throw new Error('Architecture proof finished without an assertion.');
  }
});
