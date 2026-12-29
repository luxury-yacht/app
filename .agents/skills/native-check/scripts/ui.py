"""Run JavaScript from stdin in an app window, with the helpers in helpers.js.

  LY_CHECK_DIR=<dir> python3 ui.py workspace-1 <<'EOF'
  return views()
  EOF

The first argument is the window name. Without it the call goes to whichever
window has focus, which can be a panel window. The script's return value is
printed as JSON.
"""

import json
import pathlib
import sys

from mcp import Client

HELPERS = pathlib.Path(__file__).with_name("helpers.js").read_text()

script = (
    HELPERS
    + "\nconst main = async () => {\n"
    + sys.stdin.read()
    + "\n};\ntry { return await main(); } catch (e) {"
    + " return { error: String(e), stack: String(e.stack).slice(0, 300) }; }"
)
arguments = {"js": script, "timeout_ms": 80000}
if len(sys.argv) > 1:
    arguments["window"] = sys.argv[1]

answer = Client().tool("js_eval", arguments)
result = answer.get("result", answer)
content = result.get("content") if isinstance(result, dict) else None
text = content[0].get("text", "") if content else json.dumps(result)
try:
    text = json.dumps(json.loads(text), ensure_ascii=False)
except ValueError:
    pass
print(text[:9000])
