/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Yaml/kubernetesYaml.ts
 *
 * Reads and prints YAML with the same meaning the API server gives it: YAML 1.1,
 * where an unquoted yes is true and 0644 is octal, but dates and times such as
 * 10:30 are strings. A string the server would read as something else is quoted
 * when printed. Whole numbers are BigInt, so ones too large for a JavaScript
 * number keep every digit.
 */

import * as YAML from 'yaml';
import { YAML_STRINGIFY_OPTIONS } from './yamlTabConfig';

type ReadOptions = Pick<YAML.ParseOptions, 'keepSourceTokens'>;

// The server also reads YAML 1.2's 0o644 as octal.
const prefixedOctal: YAML.ScalarTag = {
  tag: 'tag:yaml.org,2002:int',
  default: true,
  format: '0o',
  identify: () => false,
  test: /^[-+]?0o[0-7]+$/,
  resolve: (text) =>
    text.startsWith('-') ? -BigInt(text.slice(1)) : BigInt(text.replace('+', '')),
  stringify: ({ value }) => {
    const number = BigInt(value as bigint);
    return number < 0n ? `-0o${(-number).toString(8)}` : `0o${number.toString(8)}`;
  },
};

type SchemaTag = YAML.CollectionTag | YAML.ScalarTag;

// The library also takes e2 and a lone dot for floats, and reads a number too
// large to hold, such as the commit 123e456, as infinity. To the server all
// three are strings.
const SERVER_FLOATS = [
  { example: '1e1', test: /^[-+]?(?:\.[0-9]+|[0-9][0-9_]*(?:\.[0-9_]*)?)[eE][-+]?[0-9]+$/ },
  { example: '1.0', test: /^[-+]?(?:\.[0-9]+|[0-9][0-9_]*\.[0-9_]*)$/ },
];

const readFloatsAsTheServer = (tag: SchemaTag): SchemaTag => {
  const { test: libraryTest } = tag;
  if (!libraryTest || tag.tag !== 'tag:yaml.org,2002:float') {
    return tag;
  }
  const float = SERVER_FLOATS.find(({ example }) => libraryTest.test(example));
  return float
    ? {
        ...tag,
        test: float.test,
        resolve: (text, onError, options) =>
          Number.isFinite(Number(text.replace(/_/g, '')))
            ? tag.resolve(text, onError, options)
            : text,
      }
    : tag;
};

const isDateOrTime = (tag: SchemaTag): boolean =>
  tag.tag === 'tag:yaml.org,2002:timestamp' || ('format' in tag && tag.format === 'TIME');

const SERVER_YAML = {
  version: '1.1',
  intAsBigInt: true,
  customTags: (tags) => [
    prefixedOctal,
    ...tags
      .filter((tag) => typeof tag === 'string' || !isDateOrTime(tag))
      .map((tag) => (typeof tag === 'string' ? tag : readFloatsAsTheServer(tag))),
  ],
} satisfies YAML.ParseOptions & YAML.DocumentOptions & YAML.SchemaOptions;

export const parseKubernetesYaml = (text: string, options?: ReadOptions) =>
  YAML.parseDocument(text, { ...SERVER_YAML, ...options });

export const parseKubernetesYamlDocuments = (text: string) =>
  YAML.parseAllDocuments(text, SERVER_YAML);

export const printKubernetesYaml = (document: YAML.Document): string =>
  document.toString(YAML_STRINGIFY_OPTIONS);
