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

const hasRepeatedKey = (document: YAML.Document.Parsed): boolean => {
  let repeated = false;
  YAML.visit(document, {
    Map: (_key, { items }) => {
      const keys = items.map(({ key }) => (YAML.isScalar(key) ? key.value : key));
      repeated = new Set(keys).size < keys.length;
      return repeated ? YAML.visit.BREAK : undefined;
    },
  });
  return repeated;
};

// The library looks for a repeated key by comparing each key with every one
// before it, which takes seconds on a ConfigMap with thousands of keys. So it
// reads without that check, and only again with it, for its error message,
// when a key is repeated.
const FAST_READ = { ...SERVER_YAML, uniqueKeys: false } satisfies YAML.ParseOptions &
  YAML.DocumentOptions &
  YAML.SchemaOptions;

const valueErrorAt = (node: YAML.Node, text: string, message: string): YAML.YAMLParseError => {
  const [start, end] = node.range ?? [0, 0];
  const lines = text.slice(0, start).split('\n');
  const error = new YAML.YAMLParseError([start, end], 'BAD_ALIAS', message);
  error.linePos = [{ line: lines.length, col: lines[lines.length - 1].length + 1 }];
  return error;
};

// Where the text uses an anchor that nothing before it defines, or merges
// something that is not a map, and what to do about it.
const findValueError = (
  document: YAML.Document.Parsed,
  text: string
): YAML.YAMLParseError | undefined => {
  let found: YAML.YAMLParseError | undefined;
  const anchored = new Map<string, YAML.Node>();
  const follow = (node: unknown) =>
    YAML.isAlias(node) ? (anchored.get(node.source) ?? node) : node;
  // An alias still standing here has no anchor, which is reported on its own.
  const isMap = (node: unknown) => YAML.isMap(node) || YAML.isAlias(node);
  const canMerge = (value: unknown) => {
    const source = follow(value);
    return YAML.isSeq(source) ? source.items.every((item) => isMap(follow(item))) : isMap(source);
  };
  YAML.visit(document, {
    Alias: (_key, node) => {
      if (anchored.has(node.source)) {
        return undefined;
      }
      const alias = `*${node.source}`;
      found = valueErrorAt(
        node,
        text,
        `Nothing before ${alias} defines the anchor it refers to. To use it as text, put it in quotes.`
      );
      return YAML.visit.BREAK;
    },
    Pair: (_key, { key, value }) => {
      if (YAML.isScalar(key) && typeof key.value === 'symbol' && !canMerge(value)) {
        found = valueErrorAt(key, text, '<< can only merge a map or a list of maps.');
        return YAML.visit.BREAK;
      }
      return undefined;
    },
    Value: (_key, node) => {
      if (node.anchor) {
        anchored.set(node.anchor, node);
      }
    },
  });
  return found;
};

// Where a map or list refers to itself, which gives values without an end.
const findEndlessValue = (
  document: YAML.Document.Parsed,
  text: string
): YAML.YAMLParseError | undefined => {
  let found: YAML.YAMLParseError | undefined;
  const anchored = new Map<string, YAML.Node>();
  YAML.visit(document, {
    Alias: (_key, node, path) => {
      const source = anchored.get(node.source);
      if (!source || !path.includes(source)) {
        return undefined;
      }
      found = valueErrorAt(node, text, `*${node.source} refers to the block it is in.`);
      return YAML.visit.BREAK;
    },
    Value: (_key, node) => {
      if (node.anchor) {
        anchored.set(node.anchor, node);
      }
    },
  });
  return found;
};

// The library reads some text without an error and throws only when asked for its
// values, which every reader does, or gives values without an end. So that counts
// as an error of the document.
const withValueErrors = <T extends YAML.Document.Parsed>(document: T, text: string): T => {
  if (document.errors.length > 0) {
    return document;
  }
  // Only text with an anchor can have one, and most has none.
  const endless = text.includes('&') ? findEndlessValue(document, text) : undefined;
  if (endless) {
    document.errors.push(endless);
    return document;
  }
  try {
    document.toJS();
  } catch (error) {
    document.errors.push(
      findValueError(document, text) ??
        new YAML.YAMLParseError([-1, -1], 'BAD_ALIAS', (error as Error).message)
    );
  }
  return document;
};

export const parseKubernetesYaml = (text: string, options?: ReadOptions) => {
  const document = YAML.parseDocument(text, { ...FAST_READ, ...options });
  return withValueErrors(
    hasRepeatedKey(document) ? YAML.parseDocument(text, { ...SERVER_YAML, ...options }) : document,
    text
  );
};

export const parseKubernetesYamlDocuments = (text: string) => {
  const documents = YAML.parseAllDocuments(text, FAST_READ);
  const checked = documents.some(hasRepeatedKey)
    ? YAML.parseAllDocuments(text, SERVER_YAML)
    : documents;
  return checked.map((document) => withValueErrors(document, text));
};

// Where the text has a list entry with nothing in it: a "- " still to be
// finished. A null written out is a value, and is not reported.
export const findEmptyListEntry = (document: YAML.Document.Parsed): number | undefined => {
  let offset: number | undefined;
  YAML.visit(document, {
    Seq: (_key, { items }) => {
      const empty = items.find(
        (item) => YAML.isScalar(item) && item.value === null && item.source === ''
      ) as YAML.Scalar.Parsed | undefined;
      offset = empty?.range[0];
      return empty ? YAML.visit.BREAK : undefined;
    },
  });
  return offset;
};

export const printKubernetesYaml = (document: YAML.Document): string =>
  document.toString(YAML_STRINGIFY_OPTIONS);

export const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

/**
 * An object's values as the server stores them: it keeps no empty labels or
 * annotations, such as the `labels:` line left after its last entry is deleted.
 */
export const storedValues = (object: unknown): unknown => {
  if (!isRecord(object) || !isRecord(object.metadata)) {
    return object;
  }
  const metadata = Object.entries(object.metadata).filter(
    ([field, value]) =>
      !['labels', 'annotations'].includes(field) ||
      (value !== null && !(isRecord(value) && Object.keys(value).length === 0))
  );
  return { ...object, metadata: Object.fromEntries(metadata) };
};

/**
 * The same values always print as the same text, however they were written: the
 * server keeps values, not quotes, comments, key order, or number formats.
 * Text whose values cannot be read is returned as it is.
 */
export const printYamlValues = (text: string): string => {
  try {
    const document = parseKubernetesYaml(text);
    if (document.errors.length > 0) {
      return text;
    }
    return printKubernetesYaml(
      new YAML.Document(storedValues(document.toJS()), {
        ...FAST_READ,
        aliasDuplicateObjects: false,
        sortMapEntries: true,
      })
    );
  } catch {
    return text;
  }
};
