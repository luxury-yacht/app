import { spawnSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { afterAll, beforeAll, expect, it } from 'vitest';

// Run the actual entry point independently in the frontend suite. A passing
// unit test of a validator cannot prove that the gate still invokes it.
let root;
const entry = path.resolve('scripts/check-architecture.mjs');
const suite = 'src/selection.test.ts';
const title = 'isolates the selected cluster';
const inventory = {
  ownership: ['backend', 'TestSelection'],
  selection: [suite, title],
};
const proof = `import { expect, it } from 'vitest';
it('${title}', () => { expect(['west']).not.toContain('east') });`;

beforeAll(() => {
  root = mkdtempSync(path.join(tmpdir(), 'ly-architecture-'));
  const frontend = path.join(root, 'frontend');
  mkdirSync(path.join(frontend, 'src'), { recursive: true });
  mkdirSync(path.join(frontend, 'scripts'));
  symlinkSync(path.resolve('node_modules'), path.join(frontend, 'node_modules'), 'junction');
  writeFileSync(
    path.join(frontend, 'tsconfig.json'),
    JSON.stringify({ compilerOptions: { strict: true }, include: ['src'] })
  );
  // Replay only the Go test protocol. The compiler configuration, Vitest
  // collection and pass/fail results all come from the installed tools.
  writeFileSync(
    path.join(root, 'events.cjs'),
    `console.log(JSON.stringify({
    Action: 'pass', Package: 'github.com/luxury-yacht/app/backend', Test: process.argv[2]
  }))`
  );
});

afterAll(() => {
  if (root) {
    rmSync(root, { recursive: true, force: true });
  }
});

function check(source, goTest = inventory.ownership[1], entries = inventory) {
  writeFileSync(
    path.join(root, 'frontend/scripts/architecture-checks.json'),
    typeof entries === 'string' ? entries : JSON.stringify(entries)
  );
  writeFileSync(path.join(root, 'frontend', suite), source);
  const env = { ...process.env, ARCHITECTURE_BASE: '', GIT_DIR: '' };
  const result = spawnSync(process.execPath, [entry, 'node', 'events.cjs', goTest], {
    cwd: root,
    encoding: 'utf8',
    env,
  });
  if (result.error) {
    throw result.error;
  }
  return { status: result.status, output: result.stdout + result.stderr };
}

it('accepts actual passing evidence from both tools', () => {
  const { status, output } = check(proof);
  expect(status, output).toBe(0);
  expect(output).toContain('Verified 2');
}, 30000);

it('fails when Go exits successfully without the registered test', () => {
  const { status, output } = check(proof, 'TestOther');
  expect(status, output).toBe(1);
  expect(output).toContain('ownership');
}, 30000);

it('fails when the inventory gives two guarantees the same proof', () => {
  const { status, output } = check(proof, inventory.ownership[1], {
    ...inventory,
    other: inventory.selection,
  });
  expect(status, output).toBe(1);
  expect(output).toContain('other');
}, 30000);

it('fails when a passing proof hides a skipped branch in its suite', () => {
  const { status, output } = check(`${proof}\nit.skip('retired renderer', () => {});`);
  expect(status, output).toBe(1);
  expect(output).toContain('retired renderer');
}, 30000);

it('fails when the right test file passes only an unrelated case', () => {
  const { status, output } = check(proof.replace(title, 'another case'));
  expect(status, output).toBe(1);
  expect(output).toContain('selection');
}, 30000);

it('fails when a proof returns without checking its result', () => {
  const { status, output } = check(proof.replace('expect([', 'return; expect(['));
  expect(status, output).toBe(1);
  expect(output).toMatch(/assertion/i);
}, 30000);

it('fails when a registered test passes only after a retry', () => {
  const { status, output } = check(`import { expect, it } from 'vitest';
let attempt = 0;
it('${title}', { retry: 1 }, () => { expect(++attempt).toBe(2) });`);
  expect(status, output).toBe(1);
  expect(output).toContain('selection');
}, 30000);

it('fails when a registered proof disables type checking inside the file', () => {
  const { status, output } = check(`// @ts-nocheck\n${proof}`);
  expect(status, output).toBe(1);
  expect(output).toContain('selection');
}, 30000);

it('does not let a second declaration replace an existing guarantee', () => {
  const duplicate = `{"selection":["src/recovery.test.ts","restores the old page"],${JSON.stringify(inventory).slice(1)}`;
  const { status, output } = check(proof, inventory.ownership[1], duplicate);
  expect(status, output).toBe(1);
  expect(output).toContain('selection');
}, 30000);

it('does not run a different suite with the same path suffix', () => {
  const sibling = path.join(root, 'frontend', 'src', 'other', suite);
  mkdirSync(path.dirname(sibling), { recursive: true });
  writeFileSync(sibling, "import { it } from 'vitest'; it('unrelated', () => {});");
  try {
    const { status, output } = check(proof);
    expect(status, output).toBe(0);
  } finally {
    rmSync(sibling);
  }
}, 30000);

it('counts executed Vitest assert checks as well as expect matchers', () => {
  const { status, output } = check(`import { assert, it } from 'vitest';
it('${title}', () => assert.notEqual('west','east'));`);
  expect(status, output).toBe(0);
}, 30000);

it.each(['expect(value)', 'expect(value).not.toEqual'])(
  'rejects an unfinished assertion %s',
  (fragment) => {
    const { status, output } = check(
      proof.replace("expect(['west']).not.toContain('east')", fragment.replace('value', "'west'"))
    );
    expect(status, output).toBe(1);
    expect(output).toMatch(/assertion/i);
  },
  30000
);
