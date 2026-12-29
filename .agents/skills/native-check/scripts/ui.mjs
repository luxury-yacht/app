// Runs JavaScript from stdin in an app window, with the helpers in helpers.js.
//
//   LY_CHECK_DIR=<dir> node ui.mjs workspace-1 <<'EOF'
//   return views();
//   EOF
//
// The argument is the window name. Without it the call goes to whichever window has
// focus, which can be a panel window. Prints what the script returns, as JSON.
import fs from 'node:fs';
import vm from 'node:vm';

import { callTool, runMain } from './mcp.mjs';

const MAX_OUTPUT = 9000;

// A script that does not parse never answers, and the call then times out as if the
// window had hung. Compile it here first, without running it.
const assertParses = (body) => {
  try {
    new vm.Script(`async () => {\n${body}\n}`, { filename: 'stdin', lineOffset: -1 });
  } catch (error) {
    const [location] = error.stack.split('\n');
    throw new Error(`${location} ${error.message}`);
  }
};

const compact = (text) => {
  try {
    return JSON.stringify(JSON.parse(text));
  } catch {
    return text;
  }
};

await runMain(async () => {
  const body = fs.readFileSync(0, 'utf8');
  assertParses(body);

  const helpers = fs.readFileSync(new URL('./helpers.js', import.meta.url), 'utf8');
  const js = `${helpers}
const main = async () => {
${body}
};
try {
  return await main();
} catch (error) {
  return { error: String(error), stack: String(error.stack).slice(0, 300) };
}`;
  const [window] = process.argv.slice(2);
  const text = await callTool('js_eval', { js, timeout_ms: 80_000, ...(window && { window }) });
  console.log(compact(text).slice(0, MAX_OUTPUT));
});
