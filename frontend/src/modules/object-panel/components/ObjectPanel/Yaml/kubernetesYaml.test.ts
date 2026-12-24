/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Yaml/kubernetesYaml.test.ts
 *
 * The API server reads YAML 1.1: an unquoted yes is true and 0644 is octal. A
 * manifest the app shows, edits, compares or copies a field into must still mean
 * the same to the server.
 */

import { describe, expect, it } from 'vitest';
import { sanitizeYamlForDiff } from '@/ui/modals/objectDiffUtils';
import { printYamlValues } from './kubernetesYaml';
import { compareDriftFields, copyDriftField } from './yamlDriftFields';
import { prepareDraftYaml, sanitizeYamlForSemanticCompare } from './yamlTabUtils';

// As the server prints strings that would otherwise read as something else.
const configMap = `apiVersion: v1
kind: ConfigMap
metadata:
  name: flags
data:
  enabled: "yes"
  mode: "0644"
  answer: "on"
`;

describe('YAML the API server reads', () => {
  it.each([
    ['shown or edited', (yaml: string) => prepareDraftYaml(yaml, false)],
    ['compared for changes', sanitizeYamlForSemanticCompare],
    ['compared with another object', sanitizeYamlForDiff],
  ])('keeps quoted strings, octal modes, and large integers when %s', (_use, print) => {
    const yaml = `${configMap}spec:
  defaultMode: 0644
  readOnly: yes
  id: 9007199254740993
  window: 10:30
  since: 2026-01-01
`;

    expect(print(yaml)).toBe(yaml);
  });

  // The server takes a float only if it starts with a digit, or a dot and a digit.
  it('leaves strings that only resemble numbers alone, and keeps real ones', () => {
    const yaml = `spec:
  machineFamily: e2
  args:
    - .
    - -e5
    - ._1
  commit: e1234567
  ratio: 0.5
  short: .5
`;

    expect(prepareDraftYaml(yaml, false)).toBe(yaml.replace('short: .5', 'short: 0.5'));
  });

  // The time to check for duplicate keys must not grow with the square of their number.
  it('shows a ConfigMap with tens of thousands of keys without a long wait', () => {
    const keys = Array.from({ length: 40_000 }, (_, index) => `  key-${index}: v\n`).join('');
    const yaml = `kind: ConfigMap\ndata:\n${keys}`;
    const started = performance.now();

    expect(prepareDraftYaml(yaml, false) === yaml).toBe(true);
    expect(performance.now() - started).toBeLessThan(3000);
  });

  it.each([
    ['quotes', 'a: "x"', "a: 'x'"],
    ['key order and comments', 'a: 1\nb: 2 # two', 'b: 2\na: 1'],
    ['flow and block lists', 'a: [x, y]', 'a:\n  - x\n  - y'],
    ['number formats', 'a: 0644\nb: 1.0', 'a: 420\nb: 1'],
    [
      'anchors and merged maps',
      'a: &x {k: v}\nb: *x\nc:\n  <<: *x',
      'a: {k: v}\nb: {k: v}\nc: {k: v}',
    ],
    ['multi-line strings', 'a: |\n  one\n  two\n', 'a: "one\\ntwo\\n"'],
  ])('reads text that differs only in %s as the same values', (_difference, left, right) => {
    expect(printYamlValues(left)).toBe(printYamlValues(right));
  });

  it.each(['labels:', 'labels: {}', 'annotations:', 'annotations: {}'])(
    'reads a leftover %s as absent, as the server stores it',
    (leftover) => {
      const stored = 'kind: Pod\nmetadata:\n  name: demo\n';

      expect(printYamlValues(`${stored}  ${leftover}\n`)).toBe(printYamlValues(stored));
    }
  );

  // The library reads these without an error and throws when asked for the values.
  it.each([
    ['a merge of something that is not a map', 'a: 1\n<<: text\n'],
    ['more aliases than the library allows', `a: &x [1]\nb: [${'*x, '.repeat(200)}]\n`],
  ])('returns text with %s as it is', (_problem, text) => {
    expect(printYamlValues(text)).toBe(text);
  });

  it.each([
    ['a string and a boolean', 'a: "on"', 'a: on'],
    ['a string and a number', 'a: "0644"', 'a: 0644'],
    ['a string and nothing', 'a: "null"', 'a: null'],
    ['nothing and a missing key', 'a: 1\nb:', 'a: 1'],
    ['the order of a list', 'a: [x, y]', 'a: [y, x]'],
    ['the last digit of a large integer', 'a: 9007199254740993', 'a: 9007199254740992'],
    ['a trailing line break', 'a: |\n  x\n', 'a: |-\n  x\n'],
  ])('tells apart %s', (_difference, left, right) => {
    expect(printYamlValues(left)).not.toBe(printYamlValues(right));
  });

  it('keeps a commit that reads as a number too large to hold', () => {
    expect(prepareDraftYaml('commit: 123e456\n', false)).toBe('commit: "123e456"\n');
  });

  it('notices a string that resembles a number changing', () => {
    const spec = (family: string) => `spec:\n  family: ${family}\n`;

    expect(
      compareDriftFields({
        baselineYaml: spec('e2'),
        liveYaml: spec('e3'),
        draftYaml: spec('e2'),
      })
    ).toEqual([expect.objectContaining({ started: 'e2', now: 'e3' })]);
  });

  it('quotes a copied string that the server would read as true', () => {
    const live = configMap.replace('enabled: "yes"', 'enabled: "no"');
    const draft = configMap.replace('enabled: "yes"', 'enabled: maybe');

    expect(copyDriftField(draft, live, ['data', 'enabled'])).toBe(live);
  });

  it('copies a large integer exactly', () => {
    const spec = (id: string) => `spec:\n  id: ${id}\n`;

    expect(copyDriftField(spec('1'), spec('9007199254740993'), ['spec', 'id'])).toBe(
      spec('9007199254740993')
    );
  });

  it('notices large integers that differ only in their last digit', () => {
    const spec = (id: string) => `spec:\n  id: ${id}\n`;

    expect(
      compareDriftFields({
        baselineYaml: spec('9007199254740992'),
        liveYaml: spec('9007199254740993'),
        draftYaml: spec('9007199254740992'),
      })
    ).toEqual([expect.objectContaining({ started: '9007199254740992', now: '9007199254740993' })]);
  });
});
