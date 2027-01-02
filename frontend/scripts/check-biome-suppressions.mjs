import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { parseSync } from 'vite';

// A help string or example is not an instruction to Biome. Inspect each
// actual comment, including several directives sharing one source line.
function suppressionComments(file, content) {
  if (!content.includes('biome-ignore')) {
    return [];
  }
  if (/\.[cm]?[jt]sx?$/.test(file)) {
    return parseSync(file, content).comments;
  }
  return [{ value: content, start: 0 }];
}

const validateDirective = (errors, location, directive) => {
  const [ruleText, ...reason] = directive.split(':');
  const rationale = reason.join(':').trim();
  for (const rule of ruleText.split(/\s+/).filter(Boolean)) {
    if (rule === 'lint/style/noRestrictedImports') {
      errors.push(`${location} Suppressing ${rule} is prohibited. Use the approved facade.`);
    }
    if (rule.split('/').length < 3) {
      errors.push(`${location} Biome suppression must name an exact rule: ${rule}`);
    }
    if (!rationale) {
      errors.push(`${location} Biome suppression requires a rationale: ${rule}`);
    }
  }
};

export const collectSuppressionErrors = (sources) => {
  const errors = [];
  for (const { file, content } of sources) {
    for (const { value, start } of suppressionComments(file, content)) {
      const firstLine = content.slice(0, start).split('\n').length;
      value.split('\n').forEach((line, index) => {
        const markerMatch = line.match(/biome-ignore(?:-all|-start|-end)?\s/);
        if (markerMatch?.index === undefined) {
          return;
        }
        const location = `${file}:${firstLine + index}`;
        const suppressionForm = markerMatch[0].trim();
        if (suppressionForm !== 'biome-ignore') {
          errors.push(
            `${location} Biome suppression form ${suppressionForm} is prohibited; use an exact inline biome-ignore directive`
          );
          return;
        }
        validateDirective(errors, location, line.slice(markerMatch.index + markerMatch[0].length));
      });
    }
  }
  return errors;
};

const sourceExtensions = new Set([
  '.js',
  '.jsx',
  '.ts',
  '.tsx',
  '.mjs',
  '.cjs',
  '.mts',
  '.cts',
  '.css',
  '.html',
  '.json',
  '.jsonc',
]);
const generatedDirectories = new Set(['dist', 'bindings', 'coverage']);
const excludedFiles = new Set([
  'package-lock.json',
  'src/core/refresh/types.generated.ts',
  'src/shared/actions/objectActions.generated.ts',
  'src/shared/kinds/kindFacets.generated.ts',
  'src/core/settings/appPreferences.generated.ts',
  'src/core/settings/appPreferences.parity.generated.json',
]);

export const readSourceFiles = (projectRoot) => {
  const sources = [];
  const visit = (entryPath) => {
    if (!fs.existsSync(entryPath)) {
      return;
    }
    const stat = fs.statSync(entryPath);
    if (stat.isDirectory()) {
      fs.readdirSync(entryPath)
        .filter(
          (entry) =>
            entry !== 'node_modules' &&
            (entryPath !== projectRoot || !generatedDirectories.has(entry))
        )
        .forEach((entry) => {
          visit(path.join(entryPath, entry));
        });
      return;
    }
    if (!sourceExtensions.has(path.extname(entryPath))) {
      return;
    }
    const file = path.relative(projectRoot, entryPath).split(path.sep).join('/');
    if (!excludedFiles.has(file)) {
      sources.push({ file, content: fs.readFileSync(entryPath, 'utf8') });
    }
  };
  visit(projectRoot);
  return sources;
};

const modulePath = fileURLToPath(import.meta.url);
if (process.argv[1] && path.resolve(process.argv[1]) === modulePath) {
  const projectRoot = path.resolve(path.dirname(modulePath), '..');
  const errors = collectSuppressionErrors(readSourceFiles(projectRoot));
  if (errors.length > 0) {
    errors.forEach((error) => {
      console.error(error);
    });
    process.exitCode = 1;
  } else {
    console.info('Biome suppressions follow repository policy.');
  }
}
