// Minimal client for the app's Wails MCP server (streamable HTTP, JSON-RPC).
//
//   node mcp.mjs                          list the server's tools
//   node mcp.mjs <tool> ['<json args>']   call one and print its answer
//
// Reads the bearer token from $LY_CHECK_DIR/token.
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const SERVER_URL = process.env.LY_MCP_URL ?? 'http://127.0.0.1:9099/mcp';

const readToken = () => {
  const checkDir = process.env.LY_CHECK_DIR;
  if (!checkDir) {
    throw new Error('set LY_CHECK_DIR to the scratch folder that holds the token file');
  }
  return fs.readFileSync(path.join(checkDir, 'token'), 'utf8').trim();
};

// The server answers with plain JSON or with one event-stream message.
const parseAnswer = (body) => {
  const data = body
    .split('\n')
    .filter((line) => line.startsWith('data:'))
    .at(-1);
  const json = data ? data.slice('data:'.length) : body;
  return json.trim() ? JSON.parse(json) : null;
};

/** Opens a session and returns a function that sends one request. */
export const connect = async () => {
  const headers = {
    'Content-Type': 'application/json',
    Accept: 'application/json, text/event-stream',
    Authorization: `Bearer ${readToken()}`,
  };
  const send = async (message) => {
    const response = await fetch(SERVER_URL, {
      method: 'POST',
      headers,
      body: JSON.stringify({ jsonrpc: '2.0', params: {}, ...message }),
      signal: AbortSignal.timeout(90_000),
    });
    const body = await response.text();
    if (!response.ok) {
      throw new Error(`MCP server answered ${response.status}: ${body.slice(0, 300)}`);
    }
    const session = response.headers.get('Mcp-Session-Id');
    if (session) {
      headers['Mcp-Session-Id'] = session;
    }
    return parseAnswer(body);
  };
  const request = async (method, params) => {
    const answer = await send({ id: 1, method, params });
    if (answer?.error) {
      throw new Error(`${method}: ${answer.error.message}`);
    }
    return answer?.result;
  };

  await request('initialize', {
    protocolVersion: '2025-03-26',
    capabilities: {},
    clientInfo: { name: 'native-check', version: '1' },
  });
  await send({ method: 'notifications/initialized' });
  return request;
};

/** Calls one tool and returns the text of its answer. */
export const callTool = async (name, args = {}) => {
  const request = await connect();
  const result = await request('tools/call', { name, arguments: args });
  const text = result?.content?.[0]?.text ?? '';
  if (result?.isError) {
    throw new Error(`${name}: ${text}`);
  }
  return text;
};

/** Runs a command-line script, printing a failure as one line instead of a stack. */
export const runMain = async (main) => {
  try {
    await main();
  } catch (error) {
    console.error(error.cause ? `${error.message}: ${error.cause.message}` : error.message);
    process.exitCode = 1;
  }
};

const main = async () => {
  const [name, args] = process.argv.slice(2);
  if (name) {
    console.log(await callTool(name, args ? JSON.parse(args) : {}));
    return;
  }
  const request = await connect();
  const { tools } = await request('tools/list');
  for (const tool of tools) {
    console.log(tool.name, JSON.stringify(tool.inputSchema.properties ?? {}).slice(0, 260));
  }
};

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  await runMain(main);
}
