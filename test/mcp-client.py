#!/usr/bin/env python3
# test/mcp-client.py: a scripted MCP stdio client for test/e2e-mcp.sh. Starts the server command,
# initializes (protocol 2025-11-25), runs each call of the calls file in order and prints one JSON
# line per call: {"n": k, "result": ...} or {"n": k, "error": ...}. A call line is one of
#   {"list": true}                          tools/list (prints the sorted tool names too)
#   {"tool": "fleet_status", "args": {...}}  tools/call (prints the structuredContent as "env")
#   {"raw": "<a JSON-RPC line>"}             sent as is; the next message is printed
# Usage: mcp-client.py <calls.jsonl> <command> [args...]. Exit 0 when the server answered every call.
import json
import subprocess
import sys
import threading

def main():
    calls = [json.loads(l) for l in open(sys.argv[1]) if l.strip()]
    p = subprocess.Popen(sys.argv[2:], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True, bufsize=1)
    timer = threading.Timer(300, p.kill)
    timer.start()
    nid = [0]

    def rpc(method, params):
        nid[0] += 1
        p.stdin.write(json.dumps({"jsonrpc": "2.0", "id": nid[0], "method": method, "params": params}) + "\n")
        p.stdin.flush()
        return read()

    def read():
        line = p.stdout.readline()
        if not line:
            raise SystemExit("mcp-client: the server closed its output")
        return json.loads(line)

    init = rpc("initialize", {"protocolVersion": "2025-11-25", "capabilities": {},
                              "clientInfo": {"name": "e2e-mcp", "version": "1"}})
    print(json.dumps({"n": 0, "result": init.get("result"), "error": init.get("error")}))
    p.stdin.write(json.dumps({"jsonrpc": "2.0", "method": "notifications/initialized"}) + "\n")
    for k, c in enumerate(calls, 1):
        if c.get("list"):
            r = rpc("tools/list", {})
            names = sorted(t["name"] for t in r.get("result", {}).get("tools", []))
            print(json.dumps({"n": k, "names": names, "result": r.get("result")}))
        elif "tool" in c:
            r = rpc("tools/call", {"name": c["tool"], "arguments": c.get("args", {})})
            res = r.get("result") or {}
            env = res.get("structuredContent")
            text = (res.get("content") or [{}])[0].get("text")
            same = text is not None and json.loads(text) == env
            print(json.dumps({"n": k, "tool": c["tool"], "env": env, "isError": res.get("isError"),
                              "text_is_json": same, "bytes": len(text or ""), "error": r.get("error")}))
        elif "raw" in c:
            p.stdin.write(c["raw"] + "\n")
            p.stdin.flush()
            print(json.dumps({"n": k, "reply": read()}))
        sys.stdout.flush()
    p.stdin.close()
    p.wait()
    timer.cancel()

main()
