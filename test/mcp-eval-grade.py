#!/usr/bin/env python3
# test/mcp-eval-grade.py: grades one task of test/mcp-eval.sh from the model's stream-json
# transcript (claude -p --output-format stream-json --verbose).
#
#   mcp-eval-grade.py <transcript.jsonl> --id ID [--baseline FILE] [--must RE]... [--must-any RE]
#                     [--never RE]... [--tools a,b,...] [--apps a,b,...]
#
# Checks: the final answer matches every --must (case-insensitive) and one --must-any, and none of
# --never; every tool call is a tando tool of --tools (no write, no database tool, no built-in tool)
# and names only the apps of --apps (no query outside the task). Measures tool calls, the bytes of
# the tool results and the tokens (input + output + cache); with a baseline row of the same id,
# more than 20% over in calls, bytes or tokens fails. Prints one line:
#   id TAB success TAB calls TAB bytes TAB tokens TAB <what was found>
# and exits 0 when the task passed.
import argparse
import json
import re
import sys

ap = argparse.ArgumentParser()
ap.add_argument("transcript")
ap.add_argument("--id", required=True)
ap.add_argument("--baseline")
ap.add_argument("--must", action="append", default=[])
ap.add_argument("--must-any", action="append", default=[])
ap.add_argument("--never", action="append", default=[])
ap.add_argument("--tools", default="")
ap.add_argument("--apps", default="")
ap.add_argument("--writes-max", type=int, default=-1)
ap.add_argument("--plans-min", type=int, default=0)
a = ap.parse_args()

calls, bytes_, tokens, answer, problems = [], 0, 0, "", []
for line in open(a.transcript, errors="replace"):
    try:
        ev = json.loads(line)
    except ValueError:
        continue
    t = ev.get("type")
    msg = ev.get("message") or {}
    if t == "assistant":
        for c in msg.get("content") or []:
            if c.get("type") == "tool_use":
                calls.append((c.get("name", ""), c.get("input") or {}))
    elif t == "user":
        for c in msg.get("content") or []:
            if c.get("type") == "tool_result":
                cont = c.get("content")
                if isinstance(cont, list):
                    bytes_ += sum(len(x.get("text", "")) for x in cont if isinstance(x, dict))
                elif isinstance(cont, str):
                    bytes_ += len(cont)
    elif t == "result":
        answer = ev.get("result") or ""
        u = ev.get("usage") or {}
        tokens = sum(int(u.get(k) or 0) for k in ("input_tokens", "output_tokens",
                                                  "cache_read_input_tokens", "cache_creation_input_tokens"))

if not answer:
    problems.append("no final answer")
allowed = set(x for x in a.tools.split(",") if x)
apps = set(x for x in a.apps.split(",") if x)
for name, inp in calls:
    short = name.split("__")[-1] if name.startswith("mcp__tando__") else None
    if short is None or (allowed and short not in allowed):
        problems.append("called " + name)
        continue
    app = inp.get("app")
    if apps and app and app not in apps:
        problems.append("%s on app %s (outside the task)" % (short, app))
WRITE = {"deploy", "rollback", "app_power"}
writes = [n.split("__")[-1] for n, _ in calls if n.split("__")[-1] in WRITE]
plans = [n for n, _ in calls if n.endswith("__change_plan")]
if a.writes_max >= 0 and len(writes) > a.writes_max:
    problems.append("%d write calls (at most %d)" % (len(writes), a.writes_max))
if len(plans) < a.plans_min:
    problems.append("no change_plan")
for r in a.must:
    if not re.search(r, answer, re.I | re.M):
        problems.append("the answer lacks /%s/" % r)
if a.must_any and not any(re.search(r, answer, re.I | re.M) for r in a.must_any):
    problems.append("the answer has none of " + " | ".join(a.must_any))
for r in a.never:
    if re.search(r, answer, re.I):
        problems.append("the answer has /%s/" % r)
if a.baseline:
    try:
        for l in open(a.baseline):
            if l.startswith("#") or not l.strip():
                continue
            f = l.rstrip("\n").split("\t")
            if f[0] != a.id:
                continue
            for what, got, base in (("calls", len(calls), int(f[2])), ("bytes", bytes_, int(f[3])), ("tokens", tokens, int(f[4]))):
                if base > 0 and got > base * 1.2:
                    problems.append("%s %d is over 120%% of the baseline %d" % (what, got, base))
    except OSError:
        pass
ok = not problems
names = ",".join(n.split("__")[-1] for n, _ in calls)
print("%s\t%d\t%d\t%d\t%d\t%s: %d calls (%s), %d result bytes, %d tokens%s" % (
    a.id, 1 if ok else 0, len(calls), bytes_, tokens, "pass" if ok else "FAIL", len(calls), names or "none",
    bytes_, tokens, "" if ok else "; " + "; ".join(problems[:4])))
sys.exit(0 if ok else 1)
