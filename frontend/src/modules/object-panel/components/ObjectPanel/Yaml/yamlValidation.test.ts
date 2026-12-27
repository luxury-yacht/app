/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Yaml/yamlValidation.test.ts
 */

import { describe, expect, it } from 'vitest';
import { type ObjectIdentity, parseObjectIdentity, validateYamlDraft } from './yamlValidation';

const baseIdentity: ObjectIdentity = {
  apiVersion: 'apps/v1',
  kind: 'Deployment',
  name: 'demo',
  namespace: 'default',
  uid: null,
  resourceVersion: '42',
};

const baseYaml = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: demo
  namespace: default
  resourceVersion: "42"
spec:
  replicas: 1
`;

describe('validateYamlDraft', () => {
  it('rejects empty and non-object YAML', () => {
    expect(validateYamlDraft('   ', baseIdentity)).toEqual({
      isValid: false,
      message: 'YAML content is required.',
    });
    expect(validateYamlDraft('- one\n- two\n', baseIdentity)).toEqual({
      isValid: false,
      message: 'YAML must evaluate to a Kubernetes object (mapping).',
    });
  });

  it('reports malformed YAML with its parse location', () => {
    const result = validateYamlDraft('apiVersion: [broken', baseIdentity);
    expect(result.isValid).toBe(false);
    if (!result.isValid) {
      expect(result.message).toMatch(/Invalid YAML at line/i);
    }
  });

  it.each([
    ['apiVersion', baseYaml.replace('apiVersion: apps/v1\n', ''), /Missing apiVersion/i],
    ['kind', baseYaml.replace('kind: Deployment\n', ''), /Missing kind/i],
    ['name', baseYaml.replace('  name: demo\n', ''), /Missing metadata.name/i],
  ])('rejects a draft missing %s', (_field, yaml, message) => {
    const result = validateYamlDraft(yaml, baseIdentity);
    expect(result.isValid).toBe(false);
    if (!result.isValid) {
      expect(result.message).toMatch(message);
    }
  });

  it.each([
    ['a nested map', 'spec:\n  replicas: 1\n  paused: true\n  replicas: 2\n', 8, 3],
    ['an inline map', 'spec: { replicas: 1, replicas: 2 }\n', 5, 22],
    ['a list item', 'spec:\n  items:\n    - name: a\n      name: b\n', 8, 7],
    ['numbers written two ways', 'spec:\n  0x10: a\n  16: b\n', 7, 3],
  ])('rejects a key repeated in %s, naming where', (_where, spec, line, column) => {
    const result = validateYamlDraft(
      `apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: demo\n${spec}`,
      baseIdentity
    );

    expect(result).toMatchObject({
      isValid: false,
      message: expect.stringContaining(
        `Invalid YAML at line ${line}, column ${column}: Map keys must be unique`
      ),
    });
  });

  it.each([
    ['at the end of a list', 'spec:\n  ports:\n    - port: 53\n    -\n', 8],
    ['between two others', 'spec:\n  ports:\n    - port: 53\n    - \n    - port: 80\n', 8],
    ['as the only one', 'spec:\n  ingress:\n    -\n', 7],
    ['with only a comment', 'spec:\n  args: # two\n    - a\n    - # todo\n', 8],
    ['inside another entry', 'spec:\n  containers:\n    - name: a\n      ports:\n        -\n', 9],
  ])('refuses an empty list entry %s, naming its line', (_where, spec, line) => {
    const result = validateYamlDraft(
      `apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: demo\n${spec}`,
      baseIdentity
    );

    expect(result).toMatchObject({
      isValid: false,
      message: expect.stringMatching(new RegExp(`\\bline ${line}\\b`, 'i')),
    });
  });

  // The library reads these without an error and throws when asked for the values.
  it.each([
    ['an unquoted wildcard', 'spec:\n  rules:\n    - host: *.example.com\n', 7, 13],
    ['an alias used before its anchor', 'spec:\n  a: *x\n  b: &x 1\n', 6, 6],
    ['a merge of text', 'spec:\n  a: 1\n  <<: text\n', 7, 3],
    ['a merge of a list of text', 'spec:\n  <<: [text]\n', 6, 3],
    ['a merge of an alias to text', 'spec:\n  a: &x text\n  b:\n    <<: *x\n', 8, 5],
    ['a map that contains itself', 'spec:\n  a: &x\n    b: *x\n', 7, 8],
    ['a list that contains itself', 'spec:\n  a: &x [1, [*x]]\n', 6, 14],
    ['a map merged into itself', 'spec:\n  a: &x\n    <<: *x\n', 7, 9],
  ])('refuses %s, naming where', (_what, spec, line, column) => {
    const result = validateYamlDraft(
      `apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: demo\n${spec}`,
      baseIdentity
    );

    expect(result).toMatchObject({
      isValid: false,
      message: expect.stringContaining(`Invalid YAML at line ${line}, column ${column}: `),
    });
  });

  it('refuses text that repeats an alias too often to read', () => {
    const yaml = `${baseYaml}  a: &x [1]\n  b: [${'*x, '.repeat(200)}]\n`;
    expect(validateYamlDraft(yaml, baseIdentity).isValid).toBe(false);
  });

  // A custom resource may allow null in a list, and shows it written out.
  it('accepts a null written out in a list, and other empty values', () => {
    const yaml = `${baseYaml}  allowed: [a, null, ~, ""]\n  empty: []\n  unset:\n`;
    expect(validateYamlDraft(yaml, baseIdentity).isValid).toBe(true);
  });

  it('accepts an anchor defined again inside the block that had it', () => {
    const yaml = `${baseYaml}  a: &x\n    b: &x 1\n    c: *x\n`;
    expect(validateYamlDraft(yaml, baseIdentity)).toMatchObject({ isValid: true });
  });

  it('accepts the same key in different maps, and repeated merge keys', () => {
    const yaml = `${baseYaml}  a: &a { name: x }
  b: &b { name: y }
  both:
    <<: *a
    <<: *b
`;

    expect(validateYamlDraft(yaml, baseIdentity)).toMatchObject({ isValid: true });
  });

  it('rejects Kubernetes List objects', () => {
    const yaml = baseYaml.replace('kind: Deployment', 'kind: List');
    const result = validateYamlDraft(yaml, null);
    expect(result.isValid).toBe(false);
    if (!result.isValid) {
      expect(result.message).toMatch(/List objects are not editable/i);
    }
  });

  it('accepts valid YAML matching identity', () => {
    const result = validateYamlDraft(baseYaml, baseIdentity);
    expect(result.isValid).toBe(true);
    if (result.isValid) {
      expect(result.resourceVersion).toBe('42');
    }
  });

  it('rejects multi-document payloads', () => {
    const result = validateYamlDraft(`${baseYaml}---\nkind: ConfigMap\n`, baseIdentity);
    expect(result.isValid).toBe(false);
    if (!result.isValid) {
      expect(result.message).toMatch(/Multiple YAML documents/i);
    }
  });

  it('rejects mismatched kind', () => {
    const yaml = baseYaml.replace('Deployment', 'StatefulSet');
    const result = validateYamlDraft(yaml, baseIdentity);
    expect(result.isValid).toBe(false);
    if (!result.isValid) {
      expect(result.message).toMatch(/kind mismatch/i);
    }
  });

  it('rejects apiVersion and name drift', () => {
    const apiVersionResult = validateYamlDraft(
      baseYaml.replace('apps/v1', 'apps/v2'),
      baseIdentity
    );
    expect(apiVersionResult.isValid).toBe(false);
    if (!apiVersionResult.isValid) {
      expect(apiVersionResult.message).toMatch(/apiVersion mismatch/i);
    }

    const nameResult = validateYamlDraft(
      baseYaml.replace('name: demo', 'name: renamed'),
      baseIdentity
    );
    expect(nameResult.isValid).toBe(false);
    if (!nameResult.isValid) {
      expect(nameResult.message).toMatch(/metadata.name mismatch/i);
    }
  });

  it('rejects namespace drift', () => {
    const yaml = baseYaml.replace('namespace: default', 'namespace: other');
    const result = validateYamlDraft(yaml, baseIdentity);
    expect(result.isValid).toBe(false);
    if (!result.isValid) {
      expect(result.message).toMatch(/namespace mismatch/i);
    }
  });

  it('allows drafts without metadata.resourceVersion like kubectl edit', () => {
    const yaml = baseYaml.replace('resourceVersion: "42"', '');
    const result = validateYamlDraft(yaml, baseIdentity);
    expect(result.isValid).toBe(true);
    if (result.isValid) {
      expect(result.resourceVersion).toBeNull();
    }
  });

  it('allows edited metadata.resourceVersion and leaves validation to the server', () => {
    const yaml = baseYaml.replace('"42"', '"43"');
    const result = validateYamlDraft(yaml, baseIdentity);
    expect(result.isValid).toBe(true);
    if (result.isValid) {
      expect(result.resourceVersion).toBe('43');
    }
  });

  it('rejects uid drift when the baseline identity includes a uid', () => {
    const identityWithUID: ObjectIdentity = {
      ...baseIdentity,
      uid: 'tracked-uid',
    };
    const yaml = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: demo
  namespace: default
  uid: other-uid
  resourceVersion: "42"
spec:
  replicas: 1
`;
    const result = validateYamlDraft(yaml, identityWithUID);
    expect(result.isValid).toBe(false);
    if (!result.isValid) {
      expect(result.message).toMatch(/uid mismatch/i);
    }
  });
});

describe('parseObjectIdentity', () => {
  it('extracts identity fields from YAML', () => {
    const identity = parseObjectIdentity(baseYaml);
    expect(identity).toEqual(baseIdentity);
  });

  it('returns null for invalid YAML', () => {
    expect(parseObjectIdentity('not: [valid')).toBeNull();
  });

  it('returns null for empty, scalar, and incomplete YAML', () => {
    expect(parseObjectIdentity('')).toBeNull();
    expect(parseObjectIdentity('- one\n- two\n')).toBeNull();
    expect(parseObjectIdentity('apiVersion: v1\nmetadata:\n  name: demo\n')).toBeNull();
  });
});
