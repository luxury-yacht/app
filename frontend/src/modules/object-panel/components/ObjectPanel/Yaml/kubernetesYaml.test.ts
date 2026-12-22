/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Yaml/kubernetesYaml.test.ts
 *
 * The API server reads YAML 1.1: an unquoted yes is true and 0644 is octal. A
 * manifest the app shows, edits, compares or copies a field into must still mean
 * the same to the server.
 */

import { describe, expect, it } from 'vitest';
import { sanitizeYamlForDiff } from '@/ui/modals/objectDiffUtils';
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
