import path from 'node:path';
import { describe, expect, it } from 'vitest';
import {
  checkInventory,
  checkTypeCoverage,
  priorGuarantees,
  protectionPaths,
  resolveTool,
  verifyGoResults,
  verifyViewResults,
} from './check-architecture.mjs';

const go = ['backend', 'TestOldGeneration'];
const view = ['src/page.test.ts', 'drops stale results'];

describe('architectural protections', () => {
  it('runs the installed tool only from an absolute tool directory', () => {
    const { dir, name } = path.parse(process.execPath);
    const relative = path.relative(process.cwd(), dir) || '.';
    expect(() => resolveTool(name, relative)).toThrow(/not found/);
    expect(resolveTool(name, [relative, dir].join(path.delimiter))).toBe(process.execPath);
  });

  it('flags changes to rules and registered proofs for review even when their IDs survive', () => {
    const files = [
      'frontend/biome.jsonc',
      'frontend/biome-plugins/guard.grit',
      'frontend/src/page.test.ts',
      'backend/auth_test.go',
      'build/linux/Taskfile.yml',
      'frontend/.npmrc',
      '.gitignore',
      'frontend/src/modules/.gitignore',
      '.github/actions/setup-toolchain/action.yml',
      'backend/testdata/ownership/feature.go',
      'backend/unrelated_test.go',
      'frontend/src/page.ts',
    ];
    const source = (file) =>
      file === 'backend/auth_test.go' ? 'func TestOldGeneration(t *testing.T) {}' : '';
    expect(protectionPaths(files, { isolation: go, replacement: view }, source)).toEqual(
      files.slice(0, -2)
    );
  });

  it('cannot remove a guarantee with its test or point both guarantees at the same proof', () => {
    const base = { isolation: go, replacement: view };
    expect(() => checkInventory({ isolation: go }, base)).toThrow(/replacement/);
    expect(() => checkInventory({ isolation: go, replacement: go }, base)).toThrow(/same test/);
    expect(() =>
      checkInventory({ ...base, second: ['src/../src/page.test.ts', view[1]] }, base)
    ).toThrow(/second/);
    expect(() =>
      checkInventory({ ...base, replacement: ['src/new.test.ts', 'new proof'] }, base)
    ).not.toThrow();
  });

  it('retains protections committed on the branch even when the PR base predates the inventory', () => {
    const revisions = { HEAD: { isolation: go } };
    const read = (revision) => revisions[revision] ?? {};
    expect(() => checkInventory({ page: view }, priorGuarantees(read, 'base'))).toThrow(
      /isolation/
    );
    revisions.base = { page: view };
    expect(() => checkInventory(revisions.HEAD, priorGuarantees(read, 'base'))).toThrow(/page/);
    expect(priorGuarantees(read)).toEqual(revisions.HEAD);
  });

  it('requires the compiler to check the registered TypeScript files', () => {
    const cases = { panel: view, lint: ['scripts/check-boundaries.test.mjs', 'checks a bypass'] };
    const options = { strict: true };
    const files = ['./src/page.test.ts'];
    const check = (compilerOptions, roots, content = '') =>
      checkTypeCoverage(cases, { compilerOptions, files: roots }, () => content);
    expect(() => check(options, files)).not.toThrow();
    expect(() => check(options, ['./src/another.test.ts'])).toThrow(/panel/);
    expect(() => check({ ...options, noCheck: true }, files)).toThrow(/strict/);
    expect(() => check({ ...options, strictNullChecks: false }, files)).toThrow(/strict/);
    expect(() => check({ ...options, noImplicitAny: false }, files)).toThrow(/strict/);
    expect(() => check(options, files, '// @ts-ignore\ncheck()')).toThrow(/panel/);
    expect(() => check(options, files, '/* @ts-expect-error */\ncheck()')).toThrow(/panel/);
    expect(() => check(options, files, 'const message = "@ts-ignore";')).not.toThrow();
    expect(() => check(options, files, 'const a = 1; // @ts-ignore\ncheck()')).toThrow(/panel/);
    expect(() => check(options, files, 'const source = `\n// @ts-ignore\n`;')).not.toThrow();
    expect(() => check(options, files, '/**\n * @ts-ignore disables checking.\n */')).not.toThrow();
  });

  it('checks unfinished matchers in concise tests without flagging a Chai property assertion', () => {
    const config = { compilerOptions: { strict: true }, files: [view[0]] };
    const check = (source) => checkTypeCoverage({ selection: view }, config, () => source);
    expect(() => check("it('checks',()=>expect(active).to.be.true)")).not.toThrow();
    expect(() => check("it('checks',()=>expect(active).toBeTruthy)")).toThrow(/assertion/);
    expect(() => check("import {expect as verify} from 'vitest'; verify(active).not.toBe")).toThrow(
      /assertion/
    );
    expect(() => check("import {expect} from 'some-parser'; expect(token);")).not.toThrow();
  });

  it('rejects an empty inventory even on the first run', () => {
    expect(() => checkInventory({}, {})).toThrow(/empty/);
  });

  it('requires the named Go test in the right package and refuses skipped cases', () => {
    const event = { Package: 'github.com/luxury-yacht/app/backend', Action: 'pass', Test: go[1] };
    const required = { isolation: go };
    expect(() => verifyGoResults(required, [event])).not.toThrow();
    for (const events of [
      [],
      [event, event],
      [{ ...event, Package: `${event.Package}/mock` }],
      [{ ...event, Action: 'skip' }],
      [event, { ...event, Test: `${go[1]}/reopened`, Action: 'skip' }],
    ]) {
      expect(() => verifyGoResults(required, events)).toThrow(/isolation/);
    }
  });

  it('rejects a missing or skipped Vitest case even when the file passed', () => {
    const required = { replacement: view };
    const suite = { name: path.resolve(view[0]), status: 'passed' };
    const result = { title: view[1], status: 'passed' };
    const check = (...assertionResults) =>
      verifyViewResults(required, [{ ...suite, assertionResults }], process.cwd());
    expect(() => check(result)).not.toThrow();
    expect(() => check({ ...result, title: 'unrelated' })).toThrow(/replacement/);
    expect(() => check({ ...result, status: 'pending' })).toThrow(/replacement/);
    expect(() => check({ ...result, expectedFailure: true })).toThrow(/replacement/);
    expect(() => check({ ...result, retried: true })).toThrow(/replacement/);
    expect(() => check(result, result)).toThrow(/replacement/);
  });
});
