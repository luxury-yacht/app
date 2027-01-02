import { execFileSync } from 'node:child_process';
import { accessSync, appendFileSync, constants, existsSync, readFileSync, statSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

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
      `Architecture check "${id}" needs one passing test. Missing, skipped or expected failures do not count. Run ${entry.join(' → ')}. See ${guide}`
    );
  }
}

// Both test tools can exit successfully with a missing or skipped test.
export function verifyGoResults(required, events) {
  for (const [id, entry] of Object.entries(required)) {
    const [pkg, name] = entry;
    const matches = events.filter((e) => e.Package === `github.com/luxury-yacht/app/${pkg}`);
    const pass = matches.some((e) => e.Test === name && e.Action === 'pass');
    const skipped = matches.some(
      (e) => e.Action === 'skip' && (e.Test === name || e.Test?.startsWith(`${name}/`))
    );
    requirePass(id, entry, pass && !skipped);
  }
}

export function verifyViewResults(required, results, directory) {
  for (const [id, entry] of Object.entries(required)) {
    const [file, title] = entry;
    const suite = results.find((result) => result.name === path.resolve(directory, file));
    const cases = suite?.assertionResults.filter((test) => test.title === title);
    requirePass(
      id,
      entry,
      cases?.length === 1 && cases[0].status === 'passed' && !cases[0].expectedFailure
    );
  }
}

// Vitest transpiles type-only assertions even if tsc never saw the file.
export function checkTypeCoverage(required, { compilerOptions, files }) {
  if (
    !compilerOptions.strict ||
    compilerOptions.noCheck ||
    compilerOptions.strictNullChecks === false
  ) {
    throw new Error('Architecture tests require strict TypeScript checks.');
  }
  const roots = new Set(files.map((file) => path.resolve(frontend, file)));
  for (const [id, [file]] of Object.entries(required)) {
    if (/\.tsx?$/.test(file) && !roots.has(path.resolve(frontend, file))) {
      throw new Error(`TypeScript excludes ${id} from the checked project: ${file}`);
    }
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
  checkTypeCoverage(required, JSON.parse(config));
  // The JSON reporter labels it.fails as passed. Only the test's own options
  // distinguish an expected failure from an actual successful assertion.
  const { startVitest } = await import('vitest/node');
  const files = new Set(Object.values(required).map(([file]) => file));
  const directory = process.cwd();
  try {
    process.chdir(frontend);
    const run = await startVitest([...files], {
      run: true,
      watch: false,
      silent: 'passed-only',
      allowOnly: false,
    });
    const results = run.state.getTestModules().map((module) => ({
      name: module.moduleId,
      assertionResults: Array.from(module.children.allTests(), (test) => ({
        title: test.name,
        status: test.result().state,
        expectedFailure: test.options.fails,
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
    'Taskfile.yml',
    'docs/architecture/ownership.md',
    guide,
    'biome.jsonc',
    'frontend/biome.jsonc',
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

function baseInventory(base, current) {
  if (!base && !existsSync('.git') && !process.env.GIT_DIR) {
    return {};
  }
  if (base && !/^[a-f0-9]{40}$/.test(base)) {
    throw new Error('ARCHITECTURE_BASE must be a full Git commit ID');
  }
  // Local edits can delete a guarantee along with its test. Compare against
  // the committed inventory even when no pull request base was supplied.
  const revision = base || 'HEAD';
  const executable = resolveTool('git');
  const git = (...args) => execFileSync(executable, args, { encoding: 'utf8' });
  reportChanges(git, revision, current);
  if (!git('ls-tree', '--name-only', revision, '--', inventory).trim()) {
    return {};
  }
  return JSON.parse(git('show', `${revision}:${inventory}`));
}

async function main() {
  const current = JSON.parse(readFileSync(inventory, 'utf8'));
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
