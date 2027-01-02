import { execFileSync } from 'node:child_process';
import { accessSync, appendFileSync, constants, existsSync, readFileSync, statSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { parseSync, Visitor } from 'vite';

const inventory = 'frontend/scripts/architecture-checks.json';
const frontend = path.resolve('frontend');
const guide = 'docs/workflows/architecture-checks.md';

// Like cmd/project/toolCommand, resolve a tool once before invoking it.
// Relative entries must not select a binary from the working directory.
export function resolveTool(name, search = process.env.PATH ?? '') {
  const binary = process.platform === 'win32' ? `${name}.exe` : name;
  for (const dir of search.split(path.delimiter).filter(path.isAbsolute)) {
    const candidate = path.join(dir, binary);
    try {
      accessSync(candidate, constants.X_OK);
      if (statSync(candidate).isFile()) {
        return candidate;
      }
    } catch {
      // Unavailable directory or no executable here. Try the next toolchain.
    }
  }
  throw new Error(`${name} not found in absolute PATH entries`);
}

function evidenceKey(id, entry) {
  if (
    !Array.isArray(entry) ||
    entry.length !== 2 ||
    !entry.every((value) => typeof value === 'string' && value.trim())
  ) {
    throw new Error(`Invalid architecture evidence for ${id}`);
  }
  // Two paths to the same suite would let one passing test prove two IDs.
  const [file] = entry;
  if (!/^[\w-]+(?:\/[\w.-]+)*$/.test(file) || path.posix.normalize(file) !== file) {
    throw new Error(`Use a canonical package or test path for ${id}`);
  }
  return JSON.stringify(entry);
}

// JSON.parse silently keeps the last value of a repeated key. Inspect the
// original declarations too, including IDs spelled with Unicode escapes.
function parseInventory(text) {
  const values = JSON.parse(text);
  const { program } = parseSync('inventory.js', `const checks = ${text}`);
  const entries = program.body[0].declarations[0].init.properties;
  const seen = new Set();
  for (const { key } of entries) {
    if (seen.has(key.value)) {
      throw new Error(`Duplicate architecture guarantee "${key.value}"`);
    }
    seen.add(key.value);
  }
  return values;
}

export function checkInventory(current, previous) {
  if (!Object.keys(current).length) {
    throw new Error('Architecture inventory is empty.');
  }
  for (const guarantee of Object.keys(previous)) {
    if (!Object.hasOwn(current, guarantee)) {
      throw new Error(
        `Removed protection "${guarantee}". Keep its ID and supply the replacement regression.`
      );
    }
  }
  const used = new Set();
  for (const [id, entry] of Object.entries(current)) {
    const key = evidenceKey(id, entry);
    if (used.has(key)) {
      throw new Error(`${id} uses the same test as another guarantee`);
    }
    used.add(key);
  }
}

function requirePass(id, entry, ok) {
  if (!ok) {
    throw new Error(
      `Architecture check "${id}" needs one passing test. Missing tests, skips, expected failures and passes after a retry do not count. Run ${entry.join(' → ')}. See ${guide}`
    );
  }
}

// Both test tools can exit successfully with a missing or skipped test.
export function verifyGoResults(required, events) {
  for (const [id, entry] of Object.entries(required)) {
    const [pkg, name] = entry;
    const matches = events.filter((e) => e.Package === `github.com/luxury-yacht/app/${pkg}`);
    const pass = matches.filter((e) => e.Test === name && e.Action === 'pass');
    const skipped = matches.some(
      (e) => e.Action === 'skip' && (e.Test === name || e.Test?.startsWith(`${name}/`))
    );
    requirePass(id, entry, pass.length === 1 && !skipped);
  }
}

export function verifyViewResults(required, results, directory) {
  // One registered example can sit alongside a whole matrix of cases. A
  // skipped row in that matrix would otherwise weaken the same guarantee.
  const suites = Object.groupBy(results, (result) => result.name);
  for (const [id, entry] of Object.entries(required)) {
    const [file, title] = entry;
    const cases =
      suites[path.resolve(directory, file)]?.flatMap((suite) => suite.assertionResults) ?? [];
    requirePass(id, entry, cases.filter((test) => test.title === title).length === 1);
    const invalid = cases.find(
      (test) => test.status !== 'passed' || test.expectedFailure || test.retried
    );
    if (invalid) {
      requirePass(id, [file, invalid.title], false);
    }
  }
}

// An isolated expect(value) increments Vitest's counter even if the
// comparison is missing. Chai property assertions such as .true are valid.
function checkAssertions(program, file) {
  const names = new Set(['expect']);
  for (const declaration of program.body.filter((node) => node.type === 'ImportDeclaration')) {
    for (const binding of declaration.specifiers) {
      if (declaration.source.value === 'vitest' && binding.imported?.name === 'expect') {
        names.add(binding.local.name);
      } else {
        names.delete(binding.local.name);
      }
    }
  }
  const check = (expression) => {
    const call = expression.type === 'MemberExpression' ? expression.object : expression;
    const base =
      call.type === 'MemberExpression' && call.property.name === 'not' ? call.object : call;
    if (base.type !== 'CallExpression' || !names.has(base.callee.name)) {
      return;
    }
    if (expression === base || /^to[A-Z]/.test(expression.property?.name)) {
      throw new Error(`Unfinished assertion in ${file}. Invoke the expected matcher.`);
    }
  };
  new Visitor({
    ExpressionStatement: ({ expression }) => check(expression),
    ArrowFunctionExpression: ({ body }) => check(body),
  }).visit(program);
}

function suppressesTypeCheck({ type, value }) {
  // TypeScript considers the final line of a block comment. A line
  // comment can also follow code on the previous line.
  const line = type === 'Line' ? value.replace(/^\//, '') : value.split(/\r?\n/).at(-1);
  return /^\s*\*?\s*@ts-(?:nocheck|ignore|expect-error)\b/i.test(line);
}

// Vitest transpiles type-only assertions even if tsc never saw the file.
export function checkTypeCoverage(required, { compilerOptions, files }, source) {
  const relaxed = [
    'noImplicitAny',
    'noImplicitThis',
    'strictNullChecks',
    'strictFunctionTypes',
    'strictBindCallApply',
    'strictPropertyInitialization',
    'useUnknownInCatchVariables',
    'strictBuiltinIteratorReturn',
    'alwaysStrict',
  ].some((key) => compilerOptions[key] === false);
  if (!compilerOptions.strict || compilerOptions.noCheck || relaxed) {
    throw new Error('Architecture tests require strict TypeScript checks.');
  }
  const roots = new Set(files.map((file) => path.resolve(frontend, file)));
  const checked = new Set();
  for (const [id, [file]] of Object.entries(required)) {
    if (checked.has(file)) {
      continue;
    }
    checked.add(file);
    const absolute = path.resolve(frontend, file);
    const typed = /\.[cm]?tsx?$/.test(file);
    if (typed && !roots.has(absolute)) {
      throw new Error(`TypeScript excludes ${id} from the checked project: ${file}`);
    }
    const { comments, program } = parseSync(absolute, source(absolute));
    if (typed && comments.some(suppressesTypeCheck)) {
      throw new Error(
        `TypeScript suppression in ${id}: ${file}. Use a negative type assertion instead.`
      );
    }
    checkAssertions(program, file);
  }
}

function runGo(required, [command, ...flags]) {
  if (!command) {
    throw new Error('Run wails3 task qc:architecture to supply the project Go test command.');
  }
  const entries = Object.values(required);
  const packages = new Set(entries.map(([pkg]) => `./${pkg}`));
  const pattern = `^(${entries.map(([, name]) => RegExp.escape(name)).join('|')})$`;
  const args = [...flags, '-run', pattern, ...packages];
  let output;
  try {
    output = execFileSync(resolveTool(command), args, {
      encoding: 'utf8',
      maxBuffer: 16 * 1024 * 1024,
    });
  } catch (error) {
    process.stderr.write(error.stdout ?? '');
    throw error;
  }
  verifyGoResults(
    required,
    output
      .trim()
      .split('\n')
      .map((line) => JSON.parse(line))
  );
}

async function runViews(required) {
  const config = execFileSync(
    process.execPath,
    ['node_modules/typescript/bin/tsc', '--showConfig'],
    {
      cwd: frontend,
      encoding: 'utf8',
    }
  );
  checkTypeCoverage(required, JSON.parse(config), (file) => readFileSync(file, 'utf8'));
  // The JSON reporter labels it.fails as passed. Only the test's own options
  // distinguish an expected failure from an actual successful assertion.
  const { startVitest } = await import('vitest/node');
  const files = new Set(Object.values(required).map(([file]) => file));
  const directory = process.cwd();
  try {
    process.chdir(frontend);
    const setup = fileURLToPath(new URL('./check-architecture-assertions.mjs', import.meta.url));
    const run = await startVitest(
      [],
      {
        include: [...files],
        run: true,
        watch: false,
        silent: 'passed-only',
        allowOnly: false,
      },
      { test: { setupFiles: [setup] } }
    );
    const results = run.state.getTestModules().map((module) => ({
      name: module.moduleId,
      assertionResults: Array.from(module.children.allTests(), (test) => ({
        title: test.name,
        status: test.result().state,
        expectedFailure: test.options.fails,
        retried: Boolean(test.diagnostic()?.retryCount),
      })),
    }));
    verifyViewResults(required, results, frontend);
    if (process.exitCode) {
      throw new Error('Frontend architecture suite failed.');
    }
  } finally {
    process.chdir(directory);
  }
}

// A passing test with a weaker assertion still has the same ID. Surface edits
// to its source and the rules that decide what gets checked.
export function protectionPaths(files, required, source) {
  const rules = [
    '**/AGENTS.md',
    '.agents/**',
    '.github/workflows/checks.yml',
    '.github/actions/setup-toolchain/**',
    '**/.gitignore',
    '**/.npmrc',
    'Taskfile.yml',
    'build/**/Taskfile.yml',
    'backend/testdata/ownership/**',
    'cmd/project/testdata/evidence/**',
    'docs/architecture/ownership.md',
    guide,
    'biome.jsonc',
    'frontend/**/biome.json*',
    'frontend/biome-plugins/**',
    'frontend/scripts/check-*',
    'frontend/package.json',
    'frontend/tsconfig*.json',
    'frontend/vite.config.*',
    'frontend/vitest.*',
    inventory,
    '**/*_contract_test.go',
  ];
  const entries = Object.values(required);
  return files.filter((file) => {
    if (rules.some((rule) => path.posix.matchesGlob(file, rule))) {
      return true;
    }
    if (!file.endsWith('_test.go')) {
      return entries.some(([name]) => file === `frontend/${name}`);
    }
    const tests = entries.filter(([pkg]) => pkg === path.posix.dirname(file));
    const text = tests.length && source(file);
    return tests.some(([, name]) => text.includes(`func ${name}(`));
  });
}

function reportChanges(git, base, current) {
  const diff = git('diff', '--name-only', '--no-renames', '-z', base, '--');
  const paths = protectionPaths(diff.split('\0').filter(Boolean), current, (file) =>
    existsSync(file) ? readFileSync(file, 'utf8') : ''
  );
  if (paths.length === 0) {
    return;
  }
  const message =
    'Review changes to architecture checks separately. Compare the previous guarantee and replacement evidence.';
  process.stdout.write(`${process.env.GITHUB_ACTIONS ? '::warning::' : ''}${message}\n`);
  if (process.env.GITHUB_STEP_SUMMARY) {
    const list = paths.map((file) => `- \`${file.replace(/[^a-zA-Z0-9_./-]/g, '?')}\``).join('\n');
    appendFileSync(
      process.env.GITHUB_STEP_SUMMARY,
      `### Architecture review\n\n${message}\n\n${list}\n`
    );
  }
}

// An explicit PR base may predate protections already committed on this branch.
export function priorGuarantees(read, base) {
  return { ...(base ? read(base) : {}), ...read('HEAD') };
}

function baseInventory(base, current) {
  if (!base && !existsSync('.git') && !process.env.GIT_DIR) {
    return {};
  }
  if (base && !/^[a-f0-9]{40}$/.test(base)) {
    throw new Error('ARCHITECTURE_BASE must be a full Git commit ID');
  }
  const executable = resolveTool('git');
  const git = (...args) => execFileSync(executable, args, { encoding: 'utf8' });
  reportChanges(git, base || 'HEAD', current);
  return priorGuarantees((revision) => {
    if (!git('ls-tree', '--name-only', revision, '--', inventory).trim()) {
      return {};
    }
    return JSON.parse(git('show', `${revision}:${inventory}`));
  }, base);
}

async function main() {
  const current = parseInventory(readFileSync(inventory, 'utf8'));
  const previous = baseInventory(process.env.ARCHITECTURE_BASE, current);
  checkInventory(current, previous);
  const { go, views } = Object.groupBy(Object.entries(current), ([, [file]]) =>
    file.includes('.test.') ? 'views' : 'go'
  );
  runGo(Object.fromEntries(go), process.argv.slice(2));
  await runViews(Object.fromEntries(views));
  process.stdout.write(`Verified ${Object.keys(current).length} architectural guarantees.\n`);
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  await main();
}
