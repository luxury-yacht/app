import { execFileSync } from 'node:child_process';
import { appendFileSync, existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const inventory = 'frontend/scripts/architecture-checks.json';
const frontend = path.resolve('frontend');
const guide = 'docs/workflows/architecture-checks.md';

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
    if (
      !Array.isArray(entry) ||
      entry.length !== 2 ||
      !entry.every((value) => typeof value === 'string' && value.trim())
    ) {
      throw new Error(`Invalid architecture evidence for ${id}`);
    }
    const key = JSON.stringify(entry);
    if (used.has(key)) {
      throw new Error(`${id} uses the same test as another guarantee`);
    }
    used.add(key);
  }
}

function requirePass(id, entry, ok) {
  if (!ok) {
    throw new Error(
      `Architecture check "${id}" did not pass or was skipped. Run ${entry.join(' → ')}. See ${guide}`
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
    requirePass(id, entry, cases?.length === 1 && cases[0].status === 'passed');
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
    output = execFileSync(command, args, { encoding: 'utf8', maxBuffer: 16 * 1024 * 1024 });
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

function runViews(required) {
  const directory = mkdtempSync(path.join(tmpdir(), 'ly-architecture-'));
  try {
    const report = path.join(directory, 'report.json');
    const files = new Set(Object.values(required).map(([file]) => file));
    execFileSync(
      process.execPath,
      [
        'node_modules/vitest/vitest.mjs',
        'run',
        ...files,
        '--silent=passed-only',
        '--reporter=default',
        '--reporter=json',
        `--outputFile.json=${report}`,
      ],
      { cwd: frontend, stdio: 'inherit' }
    );
    verifyViewResults(required, JSON.parse(readFileSync(report, 'utf8')).testResults, frontend);
  } finally {
    rmSync(directory, { recursive: true, force: true });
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

function reportChanges(base, current) {
  const diff = execFileSync('git', ['diff', '--name-only', '--no-renames', '-z', base, '--'], {
    encoding: 'utf8',
  });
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
  if (!base) {
    return {};
  }
  if (!/^[a-f0-9]{40}$/.test(base)) {
    throw new Error('ARCHITECTURE_BASE must be a full Git commit ID');
  }
  // Check the tree first. A missing checkout of the base must fail, even for
  // the first PR that introduces these checks.
  const git = (...args) => execFileSync('git', args, { encoding: 'utf8' }).trim();
  reportChanges(base, current);
  if (!git('ls-tree', '--name-only', base, '--', inventory)) {
    return {};
  }
  return JSON.parse(git('show', `${base}:${inventory}`));
}

function main() {
  const current = JSON.parse(readFileSync(inventory, 'utf8'));
  const previous = baseInventory(process.env.ARCHITECTURE_BASE, current);
  checkInventory(current, previous);
  const { go, views } = Object.groupBy(Object.entries(current), ([, [file]]) =>
    file.includes('.test.') ? 'views' : 'go'
  );
  runGo(Object.fromEntries(go), process.argv.slice(2));
  runViews(Object.fromEntries(views));
  process.stdout.write(`Verified ${Object.keys(current).length} architectural guarantees.\n`);
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main();
}
