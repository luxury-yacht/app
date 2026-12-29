"""Minimal client for the app's Wails MCP server (streamable HTTP, JSON-RPC).

Reads the bearer token from $LY_CHECK_DIR/token. Run it directly to list the
server's tools.
"""

import json
import os
import pathlib
import urllib.request

URL = os.environ.get("LY_MCP_URL", "http://127.0.0.1:9099/mcp")


class Client:
    def __init__(self):
        check_dir = os.environ.get("LY_CHECK_DIR")
        if not check_dir:
            raise SystemExit("set LY_CHECK_DIR to the scratch folder that holds the token file")
        self.token = (pathlib.Path(check_dir) / "token").read_text().strip()
        self.session = None
        self.call(
            "initialize",
            {
                "protocolVersion": "2025-03-26",
                "capabilities": {},
                "clientInfo": {"name": "native-check", "version": "1"},
            },
        )
        self.call("notifications/initialized", notify=True)

    def call(self, method, params=None, notify=False):
        body = {"jsonrpc": "2.0", "method": method, "params": params or {}}
        if not notify:
            body["id"] = 1
        headers = {
            "Content-Type": "application/json",
            "Accept": "application/json, text/event-stream",
            "Authorization": f"Bearer {self.token}",
        }
        if self.session:
            headers["Mcp-Session-Id"] = self.session
        request = urllib.request.Request(URL, json.dumps(body).encode(), headers)
        with urllib.request.urlopen(request, timeout=90) as response:
            self.session = response.headers.get("Mcp-Session-Id") or self.session
            text = response.read().decode()
        if text.lstrip().startswith(("event", "data", ":")):
            text = [line[5:] for line in text.splitlines() if line.startswith("data:")][-1]
        return json.loads(text) if text.strip() else None

    def tool(self, name, arguments=None):
        return self.call("tools/call", {"name": name, "arguments": arguments or {}})


if __name__ == "__main__":
    for tool in Client().call("tools/list")["result"]["tools"]:
        print(tool["name"], json.dumps(tool["inputSchema"].get("properties", {}))[:260])
