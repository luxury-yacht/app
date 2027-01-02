import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { describe, expect, it } from 'vitest';
import { collectSuppressionErrors, readSourceFiles } from './check-biome-suppressions.mjs';

describe('Biome inline suppression policy', () => {
  it.each(['biome-ignore-all', 'biome-ignore-start', 'biome-ignore-end'])(
    'rejects broad %s directives',
    (directive) => {
      const errors = collectSuppressionErrors([
        {
          file: 'src/widget.tsx',
          content: `// ${directive} lint/a11y/noAutofocus: broad suppression`,
        },
      ]);

      expect(errors).toEqual([
        `src/widget.tsx:1 Biome suppression form ${directive} is prohibited; use an exact inline biome-ignore directive`,
      ]);
    }
  );

  it('requires an exact rule instead of a rule category', () => {
    const errors = collectSuppressionErrors([
      {
        file: 'src/widget.tsx',
        content: '// biome-ignore lint/a11y: custom interaction contract',
      },
    ]);

    expect(errors).toEqual([
      'src/widget.tsx:1 Biome suppression must name an exact rule: lint/a11y',
    ]);
  });

  it('requires a rationale after the suppression rule', () => {
    const errors = collectSuppressionErrors([
      {
        file: 'src/widget.tsx',
        content: '// biome-ignore lint/a11y/noAutofocus',
      },
    ]);

    expect(errors).toEqual([
      'src/widget.tsx:1 Biome suppression requires a rationale: lint/a11y/noAutofocus',
    ]);
  });

  it('keeps the Wails boundary mandatory even for an exact suppression with a rationale', () => {
    const errors = collectSuppressionErrors([
      {
        file: 'src/feature.mts',
        content: '// biome-ignore lint/style/noRestrictedImports: local adapter',
      },
    ]);
    expect(errors).toHaveLength(1);
    expect(errors[0]).toContain('noRestrictedImports');
  });

  it('checks comment directives independently of strings, examples and preceding comments', () => {
    const file = 'src/help.tsx';
    const example = 'const help = "biome-ignore-all lint: an example";';
    expect(collectSuppressionErrors([{ file, content: example }])).toEqual([]);
    const content = `${example}\n/* biome-ignore lint/a11y/noAutofocus: input */ // biome-ignore lint/style/noRestrictedImports: bypass`;
    const errors = collectSuppressionErrors([{ file, content }]);
    expect(errors).toHaveLength(1);
    expect(errors[0]).toContain('noRestrictedImports');
  });

  it('accepts exact rules with a rationale', () => {
    const errors = collectSuppressionErrors([
      {
        file: 'src/widget.tsx',
        content:
          '// biome-ignore lint/a11y/noStaticElementInteractions lint/a11y/useKeyWithClickEvents: composite widget owns keyboard activation',
      },
    ]);

    expect(errors).toEqual([]);
  });
});

describe('Biome source inventory', () => {
  it('checks all TypeScript variants, including hand-written helpers called bindings', () => {
    const root = mkdtempSync(path.join(tmpdir(), 'ly-suppression-'));
    try {
      mkdirSync(path.join(root, 'src/bindings'), { recursive: true });
      for (const name of ['read.mts', 'read.cts', 'bindings/helper.ts']) {
        writeFileSync(path.join(root, 'src', name), '');
      }
      expect(
        readSourceFiles(root)
          .map(({ file }) => file)
          .sort()
      ).toEqual(['src/bindings/helper.ts', 'src/read.cts', 'src/read.mts']);
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });

  it('covers root and JSON files while excluding generated and dependency trees', () => {
    const files = readSourceFiles(process.cwd()).map(({ file }) => file);

    expect(files).toEqual(
      expect.arrayContaining(['index.html', 'vite.config.ts', 'vitest.setup.ts', 'biome.jsonc'])
    );
    expect(files).toContain('scripts/check-biome-suppressions.mjs');
    expect(files).toContain('scripts/check-biome-suppressions.test.mjs');
    expect(files).not.toContain('package-lock.json');
    expect(files).not.toContain('src/core/refresh/types.generated.ts');
    expect(files.some((file) => file.startsWith('node_modules/'))).toBe(false);
  });
});
