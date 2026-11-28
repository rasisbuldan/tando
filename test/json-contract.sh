#!/bin/bash
# test/json-contract.sh: every `--json` of the CLI against its schema, without a server. Run by
# test/ui-test.sh (and on its own); bash 3.2 compatible; needs python3 (test/json-check.py).
#
#   test/json-contract.sh [--samples]     (--samples rewrites test/fixtures/json/<verb>.sample.json)
#
# A stub ssh (test/fixtures/json/ssh-stub) answers the agent with canned rows (invented data). Each
# verb's output must hold test/fixtures/json/<verb>.schema (one <key.path>:<type> per line; see
# test/json-check.py): a removed or retyped key fails, an added key passes. The samples (what a
# dashboard's own tests load) must hold the same schemas. Then the behaviour of tando snapshot
# (one ssh exec per host, gap-filled metrics, restart deltas, state_reason, deployer, timeouts),
# env ls --json (names via env-names, never env-ls) and the series of errors, requests and health.
# One line per check (PASS/FAIL/SKIP); the last line is "json: <n> checks, <m> failed".
# shellcheck disable=SC2034  # out, el: read by the eval'd checks
set -u
here=$(cd "$(dirname "$0")/.." && pwd -P)
R=$here
FX=$here/test/fixtures/json
T=$(mktemp -d "${TMPDIR:-/tmp}/json-contract.XXXXXX") || exit 2
trap 'rm -rf "$T"' EXIT
n=0 nf=0
ok() { n=$((n + 1)); echo "PASS json $1"; }
bad() { n=$((n + 1)); nf=$((nf + 1)); echo "FAIL json $1"; }
check() { local t=$1; shift; if "$@"; then ok "$t"; else bad "$t"; fi; }
finish() { echo "json: $n checks, $nf failed"; exit 0; }
if ! command -v python3 > /dev/null 2>&1; then echo "SKIP json python3 not found"; finish; fi
py() { python3 -I "$@"; }
JC=$here/test/json-check.py

export HOME=$T/home TANDO_CONFIG_DIR=$T/cfg NO_COLOR=1 TANDO_NO_BROWSER=1 STUB_LOG=$T/log
mkdir -p "$HOME" "$TANDO_CONFIG_DIR/hosts" "$T/bin" "$T/out" "$T/work"
cp "$FX/ssh-stub" "$T/bin/ssh" && chmod +x "$T/bin/ssh"
host() { printf 'target=nobody@%s\nport=22\nkey=\ninsecure=1\nkind=admin\n' "$2" > "$TANDO_CONFIG_DIR/hosts/$1"; }
host web-1 192.0.2.10
tando() { (cd "$T/work" && PATH=$T/bin:$PATH "$R/bin/tando" "$@"); }

# ---- the checker itself: a removed or retyped key fails, an added one passes ----------------------
printf '{"a":1,"b":[{"c":"x","d":null}]}' > "$T/j1"
printf 'a:number\nb[].c:string\nb[].d:null-or-number\n' > "$T/s1"
check "J1 the checker passes a document that holds its schema" py "$JC" check "$T/s1" "$T/j1"
printf '{"a":1,"b":[{"c":"x","d":null,"e":true}],"f":2}' > "$T/j2"
check "J2 an added key passes" py "$JC" check "$T/s1" "$T/j2"
printf '{"a":1,"b":[{"d":null}]}' > "$T/j3"
check "J3 a removed key fails" eval '! py "$JC" check "$T/s1" "$T/j3" > /dev/null'
printf '{"a":"1","b":[{"c":"x","d":null}]}' > "$T/j4"
check "J4 a retyped key fails" eval '! py "$JC" check "$T/s1" "$T/j4" > /dev/null'
printf '{"a":1,"b":[]}' > "$T/j5"
check "J5 an empty array the rules walk into fails (no vacuous pass)" eval '! py "$JC" check "$T/s1" "$T/j5" > /dev/null'

# ---- every --json against its schema -------------------------------------------------------------
# verb | arguments (one line each; the verb names the schema and the sample)
VERBS='ls|ls --json
ls-all|ls --all --json
ls-all-down|ls --all --json
status|status shop --json
history|history --json
releases|releases shop --json
snapshot|snapshot --json -H web-1
snapshot-app|snapshot --json -H web-1 --app shop --range 24h
snapshot-host|snapshot --json -H web-1 --range 24h
snapshot-unreachable|snapshot --json -H web-2
env-ls|env ls shop --json
env-log|env log -a shop --json
jobs|jobs ls shop --json
backup-ls|backup ls shop --json
doctor|doctor --json
alerts|alerts --json
health|health --json
errors|errors shop --json
requests|requests -a shop --json
requests-errors|requests errors -a shop --json
host-status|host status web-1 --json'
while IFS='|' read -r v args; do
  # web-2 is down (connection refused); a schema has one shape per array, so ls-all-down is the
  # list with that host alone
  host web-1 192.0.2.10; rm -f "$TANDO_CONFIG_DIR/hosts/web-2"
  case $v in snapshot-unreachable) host web-2 192.0.2.99;;
    ls-all-down) host web-2 192.0.2.99; rm -f "$TANDO_CONFIG_DIR/hosts/web-1";; esac
  # (the stub's clock is this one's here: the samples show a server in sync, a few seconds ahead)
  # shellcheck disable=SC2086  # the arguments, one word each
  STUB_T=$(date +%s) tando $args > "$T/out/$v.json" 2> "$T/out/$v.err"
  if [ ! -f "$FX/$v.schema" ]; then bad "C-$v no schema $FX/$v.schema"; continue; fi
  if py "$JC" check "$FX/$v.schema" "$T/out/$v.json" > "$T/out/$v.chk" 2>&1; then
    ok "C-$v tando $args holds $v.schema"
  else
    bad "C-$v tando $args holds $v.schema"; sed 's/^/    /' "$T/out/$v.chk" | head -12; sed 's/^/    stderr: /' "$T/out/$v.err" | head -4
  fi
  if [ "${1:-}" = --samples ]; then   # (indented: a reader diffs them)
    py -c 'import json,sys; json.dump(json.load(open(sys.argv[1])), open(sys.argv[2], "w"), indent=1); open(sys.argv[2], "a").write("\n")' \
      "$T/out/$v.json" "$FX/$v.sample.json"
  fi
  if [ -f "$FX/$v.sample.json" ]; then
    check "S-$v the dashboard's sample $v.sample.json holds $v.schema" py "$JC" check "$FX/$v.schema" "$FX/$v.sample.json"
  else bad "S-$v no sample $FX/$v.sample.json (test/json-contract.sh --samples writes them)"; fi
done << EOF
$VERBS
EOF
host web-1 192.0.2.10; rm -f "$TANDO_CONFIG_DIR/hosts/web-2"

# ---- tando snapshot: behaviour -------------------------------------------------------------------
q() { py -c "import json,sys; d=json.load(open(sys.argv[1])); sys.exit(0 if ($2) else 1)" "$1"; }   # file, python test on d
SA=$T/out/snapshot-app.json SC=$T/out/snapshot.json
: > "$T/log"; tando snapshot --json -H web-1 --app shop --range 24h > "$SA" 2> /dev/null; cp "$T/log" "$T/log.sa"
check "N1 snapshot --app: one ssh exec for the host ($(grep -c . "$T/log") made)" test "$(grep -c . "$T/log")" = 1
: > "$T/log"; tando snapshot --json -H web-1 > "$SC" 2> /dev/null
check "N2 snapshot without --app: one exec, and it reads no releases, history, metrics, health or audit" \
  eval 'test "$(grep -c . "$T/log")" = 1 && ! grep -qE "@releases|tando-metrics|tando-watch|audit-read" "$T/log"'
check "N3 server_now is the server's clock (the clock row), clock_skew_s and the versions are there" \
  q "$SC" 'd["server_now"] == 1795000003 and isinstance(d["clock_skew_s"], int) and d["server_version"] == "0.2.2"'
check "N4 system: the three load averages, memory and disk used/total, cpus, uptime" \
  q "$SC" 'd["system"] == {"hostname": "web-1", "cpus": 2, "load_1": 0.42, "load_5": 0.37, "load_15": 0.30, "memory_used_bytes": 1024000000, "memory_total_bytes": 2048000000, "disk_used_bytes": 12000000000, "disk_total_bytes": 40000000000, "uptime_s": 864000}'
check "N5 state_reason: running, down (died, a down alert), static, stopped (tando stop), deploying" \
  q "$SC" '[(a["app"], a["state_reason"]) for a in d["apps"]] == [("shop","running"),("api","down"),("docs","static"),("jobs","stopped"),("fresh","deploying")]'
check "N6 alerts: firing and pending" q "$SC" '[(a["check"], a["state"]) for a in d["alerts"]] == [("down","firing"),("disk","pending")]'
check "N7 metrics 24h: 144 buckets of 600 s, every one present, the last one is now's" \
  q "$SA" 'len(d["app"]["metrics"]["series"]) == 144 and all(b["t"] - a["t"] == 600 for a, b in zip(d["app"]["metrics"]["series"], d["app"]["metrics"]["series"][1:])) and d["app"]["metrics"]["series"][-1]["t"] == 1795000003 // 600 * 600'
check "N8 metrics: null where no sample (the gap), never interpolated; data_since is the first sample" \
  q "$SA" '[p["memory_bytes"] for p in d["app"]["metrics"]["series"][-6:]] == [100000000, 101000000, None, 102000000, 103000000, 104857600] and d["app"]["metrics"]["data_since"] == (1795000003 // 600 - 5) * 600'
check "N9 restarts are per-bucket deltas clamped at 0 (a counter reset is 0, a gap null)" \
  q "$SA" '[p["restarts"] for p in d["app"]["metrics"]["series"][-6:]] == [0, 1, None, 0, 1, 0]'
check "N10 history has the deployer from the audit log's who (deploy, rollback; null when not found)" \
  q "$SA" '[h["deployer"] for h in d["app"]["history"]] == ["ci-bot", "alice", None]'
check "N10p releases and history --json: a deploy key's provenance has reported_by, and its branch is the branch alone" \
  eval 'q "$T/out/releases.json" "[(r[\"branch\"], r[\"reported_by\"]) for r in d[\"releases\"]] == [(\"main\", None), (\"pr-7\", \"ci-0123456789ab\")]" &&
        q "$T/out/history.json" "[(h[\"branch\"], h[\"reported_by\"]) for h in d[\"history\"]] == [(\"main\", None), (\"pr-7\", \"ci-0123456789ab\")]"'
check "N10b app.origin: where it was last deployed from (the releases verb's origin row)" \
  q "$SA" 'd["app"]["origin"] == "alice@laptop:/src/shop"'
: > "$T/log"; TANDO_FROM=dashboard tando releases shop -H web-1 > /dev/null 2>&1
check "N10c TANDO_FROM=dashboard (tando-dash's writes) goes in front of sudo in the ssh command" grep -q "TANDO_FROM=dashboard sudo -n /opt/tando/bin/tando-agent releases shop" "$T/log"
: > "$T/log"; TANDO_FROM=dashboard2 tando releases shop -H web-1 > /dev/null 2>&1; TANDO_FROM='' tando releases shop -H web-1 > /dev/null 2>&1
: > "$T/log"; TANDO_FROM=mcp tando releases shop -H web-1 > /dev/null 2>&1
check "N5a TANDO_FROM=mcp goes in front of sudo, like dashboard" grep -q "TANDO_FROM=mcp sudo -n /opt/tando/bin/tando-agent releases shop" "$T/log"
: > "$T/log"; DEPLOY_KEY=x TANDO_FROM=mcp tando releases shop -H web-1 > /dev/null 2>&1
check "N5b never with a deploy key" eval '! grep -q TANDO_FROM "$T/log"'
: > "$T/log"; TANDO_FROM=mcp2 tando releases shop -H web-1 > /dev/null 2>&1; TANDO_FROM='mcp;id' tando releases shop -H web-1 > /dev/null 2>&1
check "N5c a value outside the allow-list is dropped" eval '! grep -q TANDO_FROM "$T/log"'
check "N10d any other TANDO_FROM, or none: not in the ssh command" eval '! grep -q TANDO_FROM "$T/log" && test "$(grep -c "tando-agent releases" "$T/log")" = 2'
check "N11 health: uptime, p95, 24 hourly probe points (null where none), incidents, database" \
  q "$SA" 'd["app"]["health"]["p95_ms"] == 85 and len(d["app"]["health"]["series"]["points"]) == 24 and d["app"]["health"]["series"]["points"][2]["avg_ms"] is None and d["app"]["health"]["incidents"][0]["check"] == "down" and d["app"]["database"]["connection_limit"] == 20'
check "N11b database: 144 buckets like metrics, null where no sample, a reset bucket's rates null (never negative), counts and ages kept" \
  q "$SA" 'len(d["app"]["database"]["series"]) == 144 and [(p["commits_per_s"], p["deadlocks"], p["longest_transaction_s"]) for p in d["app"]["database"]["series"][-4:]] == [(10.5, 0, 2), (None, None, None), (None, None, 5), (9.0, 1, 1)] and d["app"]["database"]["series"][-1]["t"] == 1795000003 // 600 * 600 and d["app"]["database"]["bytes"] == 12582912'
check "N11c database.latest: the newest sample (version, sessions, wraparound %); top_queries: text as sent, quotes and backslashes escaped" \
  q "$SA" 'd["app"]["database"]["latest"]["server_version_num"] == 170002 and d["app"]["database"]["latest"]["wraparound_pct"] == 0.05 and [q["query"] for q in d["app"]["database"]["top_queries"]["queries"]] == ["SELECT * FROM \"orders\" WHERE id = $1 AND note LIKE $2", "UPDATE stock SET n = n - $1 WHERE path = $2 -- a\\b"] and d["app"]["database"]["top_queries"]["queries"][0]["mean_ms"] == 4.41'
check "N11d the snapshot asks tando-metrics read-db with the range's points and bucket" grep -q "tando-metrics read-db shop 144 600" "$T/log.sa"
for r in 1h:60:60 7d:168:3600; do
  tando snapshot --json -H web-1 --app shop --range "${r%%:*}" > "$T/r.json" 2> /dev/null
  b=${r##*:} p=${r#*:}; p=${p%%:*}
  check "N12 --range ${r%%:*}: $p points of $b s" q "$T/r.json" "d['app']['metrics']['points'] == $p and len(d['app']['metrics']['series']) == $p and d['app']['metrics']['bucket_s'] == $b"
done
host web-2 192.0.2.99; host web-3 192.0.2.98   # refused; hangs
: > "$T/log"; rm -f "$T/log.hung"; s0=$SECONDS
TANDO_SNAPSHOT_TIMEOUT=2 tando snapshot --json --all > "$T/all.json" 2> /dev/null
el=$((SECONDS - s0))
check "N13 --all: one JSON line per host, in parallel, one exec each ($(grep -c . "$T/log") for 3 hosts)" \
  eval 'test "$(grep -c . "$T/all.json")" = 3 && test "$(grep -c . "$T/log")" = 3'
check "N14 an unreachable host is reachable:false with the reason; one that hangs ends at the timeout (${el} s)" \
  eval 'test $el -le 5 && py -c "import json,sys
L=[json.loads(l) for l in open(sys.argv[1])]
assert [x[\"reachable\"] for x in L] == [True, False, False], L
assert L[1][\"error\"] == \"connection refused\" and L[2][\"error\"] == \"no answer\"" "$T/all.json"'
# (this run's hung ssh only, by the pid the stub wrote: other test runs' stubs may be sleeping)
gone() { local p; [ -s "$T/log.hung" ] || return 1; for p in $(cat "$T/log.hung"); do ! kill -0 "$p" 2> /dev/null || return 1; done; }
check "N15 a hung host's ssh is not left running" gone
rm -f "$TANDO_CONFIG_DIR/hosts/web-2" "$TANDO_CONFIG_DIR/hosts/web-3"
out=$(tando snapshot --json --all --app shop 2>&1); check "N16 --app goes with one host: --all --app is refused" eval 'printf "%s" "$out" | grep -q "goes with one host"'
check "N17 app metrics carry disk_bytes: the newest walk, null where none" \
  q "$SA" '[p["disk_bytes"] for p in d["app"]["metrics"]["series"][-6:]] == [52428800, None, None, 52428800, 53477376, 53477376]'
SH=$T/out/snapshot-host.json
: > "$T/log"; tando snapshot --json -H web-1 --range 1h > "$SH" 2> /dev/null
check "N18 snapshot --range without --app: one exec, the host's series (tando-metrics read host), no app reads" \
  eval 'test "$(grep -c . "$T/log")" = 1 && grep -q "tando-metrics read host 60 60" "$T/log" && ! grep -qE "@releases|tando-watch|audit-read" "$T/log"'
check "N19 host_metrics 1h: 60 buckets, gaps null; load, cpu %, memory and disk used/total; data_since" \
  q "$SH" '(m := d["host_metrics"]) and (s := m["series"]) and len(s) == 60 and [p["load"] for p in s[-4:]] == [0.42, None, 1.05, 0.5] and [p["cpu_percent"] for p in s[-4:]] == [None, None, 12.5, 3.0] and s[-1]["memory_used_bytes"] == 1024000000 and s[-1]["memory_total_bytes"] == 2048000000 and s[-1]["disk_used_bytes"] == 12000000000 and s[-1]["disk_total_bytes"] == 40000000000 and s[-4]["disk_used_bytes"] is None and m["data_since"] == s[-4]["t"] and "app" not in d'
check "N21 host_metrics.extended: one array per host.x column, a value per bucket (as series' t), scaled (per mille, x100), null in gaps; in the same exec" \
  eval 'grep -q "tando-metrics read host.x 60 60" "$T/log" && grep -q "tando-metrics read tandod.x 60 60" "$T/log" && q "$SH" "(x := d[\"host_metrics\"][\"extended\"]) and len(x[\"cpu_user_pct\"]) == 60 and x[\"cpu_user_pct\"][-3:] == [None, 12.5, None] and x[\"psi_memory_pct\"][-2] == 12.34 and x[\"inodes_pct\"][-2:] == [12.5, 12.5] and x[\"oom_kills\"][-2:] == [0, 1] and x[\"disk_latency_us\"][-2] == 850 and len(x) == 28"'
check "N22 host_metrics.monitoring: what the monitoring costs (cpu ms, memory, faults, programs, readers' requests), null where no sample" \
  q "$SH" '(m := d["host_metrics"]["monitoring"]) and m["cpu_ms"][-2:] == [None, 450] and m["requests"][-1] == 12 and m["children"][-1] == 3 and m["anon_bytes"][-1] == 9000000 and len(m["refaults"]) == 60'
check "N23 app metrics carry the slice's throttled %, OOM kills, tasks and their limit, memory pressure; null where not known" \
  q "$SA" '(s := d["app"]["metrics"]["series"][-3:]) and [p["throttled_pct"] for p in s] == [None, 12.5, 0] and [p["oom_kills"] for p in s] == [None, 2, 0] and [p["tasks"] for p in s] == [None, 17, 18] and [p["tasks_max"] for p in s] == [None, 512, 512] and [p["memory_pressure_pct"] for p in s] == [None, 2.5, 0.05] and d["app"]["metrics"]["series"][-6]["oom_kills"] is None'
out=$(tando snapshot --json --all --range 1h 2>&1); check "N20 --range goes with one host: --all --range is refused" eval 'printf "%s" "$out" | grep -q "goes with one host"'

# ---- names only, and the series ------------------------------------------------------------------
: > "$T/log"; tando env ls shop --json > "$T/env.json" 2> /dev/null
check "E1 env ls --json lists names through env-names, never env-ls (values never leave the server)" \
  eval 'grep -q "tando-agent env-names shop" "$T/log" && ! grep -q "env-ls" "$T/log" && q "$T/env.json" "d[\"names\"] == [\"DATABASE_URL\", \"SESSION_SECRET\", \"PUBLIC_BASE_URL\"]"'
: > "$T/log"; tando env ls shop --names > /dev/null 2>&1
check "E2 env ls --names: names only, through env-names" eval 'grep -q "env-names" "$T/log" && ! grep -q "env-ls" "$T/log"'
# env diff: names only. A file's lines go to the server (as env import's do); what comes back and
# what is printed holds names, never a value, a length or a hash.
printf 'SESSION_SECRET=hunter2-s3cret\nLOCAL_ONLY="quoted-v4lue"\n# c\n' > "$T/work/.env"
: > "$T/log"; tando env diff -a shop --json > "$T/envdiff.json" 2> "$T/envdiff.err"; tando env diff -a shop > "$T/envdiff.txt" 2>&1
check "D1 env diff --json: names in three lists and a count, through env-diff only (never env-ls or env-names)" \
  eval 'grep -q "tando-agent env-diff - shop" "$T/log" && ! grep -q "env-ls" "$T/log" && q "$T/envdiff.json" "d[\"differs\"] == [\"SESSION_SECRET\"] and d[\"only_left\"] == [\"LOCAL_ONLY\"] and d[\"only_right\"] == [\"PUBLIC_BASE_URL\"] and d[\"same\"] == 2 and d[\"left\"] == \".env\" and d[\"right\"] == \"shop\""'
check "D2 env diff prints no value (not hunter2-s3cret, not quoted-v4lue), in --json, the table or stderr" \
  eval '! grep -q "hunter2\|v4lue" "$T/envdiff.json" "$T/envdiff.txt" "$T/envdiff.err" && grep -q "SESSION_SECRET" "$T/envdiff.txt" && grep -q "differs" "$T/envdiff.txt"'
check "D3 the file is parsed like env import: quotes and comments gone, KEY=VALUE lines sent on stdin" \
  eval 'grep -qx "LOCAL_ONLY=quoted-v4lue" "$T/diff.stdin" && ! grep -q "^#" "$T/diff.stdin"'
: > "$T/log"; tando env diff -a shop --with shop-pr1 --json > "$T/envdiff2.json" 2>&1
check "D4 env diff --with: app against app, nothing sent on stdin" \
  eval 'grep -q "tando-agent env-diff shop shop-pr1" "$T/log" && q "$T/envdiff2.json" "d[\"left\"] == \"shop\" and d[\"right\"] == \"shop-pr1\""'
check "D5 env diff --show is refused (it never prints values)" eval '! tando env diff -a shop --show > /dev/null 2>&1'
now=$(date +%s)
STUB_T=$now tando errors shop --json > "$T/er.json" 2> /dev/null
check "E3 errors --json: a series per group, one point per hour of the window, its counts from the server" \
  q "$T/er.json" "len(d['errors'][0]['series']) in (24, 25) and sum(p['count'] for p in d['errors'][0]['series']) == 3 and sum(p['count'] for p in d['errors'][1]['series']) == 1 and all(b['t'] - a['t'] == 3600 for a, b in zip(d['errors'][0]['series'], d['errors'][0]['series'][1:]))"
check "E4 requests --json: a series point per bucket (requests, 5xx), the class totals" \
  q "$T/out/requests.json" 'len(d["series"]) == 15 and sum(p["c5xx"] for p in d["series"]) == 5 and d["series"][1]["t"] - d["series"][0]["t"] == 60 and d["status_classes"]["4xx"] == 10'
check "E3b errors --json: sample per group, 30 lines at most of 240 bytes, tab and quotes escaped, blank kept" \
  q "$T/er.json" "len(d['errors'][0]['sample']) == 30 and d['errors'][0]['sample'][0] == 'TypeError: x is null' and d['errors'][0]['sample'][1] == '    at handler (/app/server.js:12:5) \"quoted\" \\\\ back' and d['errors'][0]['sample'][2] == '' and d['errors'][0]['sample'][3] == 'x' * 240 and d['errors'][1]['sample'] == ['ERROR {db} timeout after 100 ms']"
: > "$T/log"; tando requests errors -a shop --json --since 1h -n 2 > "$T/re.json" 2> /dev/null
check "E4b requests errors --json: window, at most -n rows, fields only (no client, no size)" \
  eval 'grep -q "req-errors shop 3600 2" "$T/log" && q "$T/re.json" "d[\"window_s\"] == 3600 and len(d[\"errors\"]) == 2 and set(d[\"errors\"][0]) == {\"t\", \"status\", \"ms\", \"method\", \"path\"} and d[\"errors\"][0][\"status\"] == 502 and d[\"errors\"][1][\"path\"] == chr(47) + \"cart\" + chr(34) + \"x\"" && ! grep -q 198.51 "$T/re.json"'
tando requests errors -a shop --json > "$T/re2.json" 2> /dev/null
check "E4c requests errors --json: all rows by default, -n 100 is honoured" \
  eval 'q "$T/re2.json" "len(d[\"errors\"]) == 3 and d[\"errors\"][2][\"path\"] == \"/a b\" and d[\"window_s\"] == 900" && { : > "$T/log"; tando requests errors -a shop --json -n 100 > /dev/null 2>&1; grep -q "req-errors shop 900 100" "$T/log"; }'
check "E4d requests errors: -n 0 and -n 201 are refused" \
  eval '! tando requests errors -a shop --json -n 0 > /dev/null 2>&1 && ! tando requests errors -a shop --json -n 201 > /dev/null 2>&1'
check "E5 alerts --json: the recent history, newest first" \
  q "$T/out/alerts.json" '[h["event"] for h in d["history"]] == ["fire", "resolve", "fire"]'
check "E6 health --json: 24 hourly probe points per app" q "$T/out/health.json" 'len(d["apps"][0]["series"]) == 24 and d["apps"][0]["series"][2]["avg_ms"] is None'
e7() { tando doctor --json > /dev/null 2>&1; test $? = 1 && q "$T/out/doctor.json" "d['failed'] == 1 and d['warnings'] == 1"; }
check "E7 doctor --json: every check, the counts, exit 1 with a failure" e7
e8() {
  q "$T/out/ls.json" "d['apps'][1]['state_reason'] == 'down' and d['system']['cpus'] == 2" &&
    q "$T/out/status.json" "d['app']['state_reason'] == 'running'"
}
check "E8 ls and status --json carry state_reason and the system object" e8
# ---- the address, and tando host rename (the laptop side only: nothing on the server has the name)
check "A1 ls --all --json: each host's address and ssh user, as registered" \
  q "$T/out/ls-all.json" 'd["hosts"][0]["address"] == "192.0.2.10" and d["hosts"][0]["user"] == "nobody"'
check "A2 an unreachable host has its address too" \
  q "$T/out/snapshot-unreachable.json" 'd["address"] == "192.0.2.99" and d["user"] == "nobody"'
C=$T/rcfg P=$T/proj Q=$T/other
mkdir -p "$C/hosts" "$C/cache" "$C/go" "$P/.tando" "$Q"
rn() { (cd "$P" && TANDO_CONFIG_DIR=$C PATH=$T/bin:$PATH "$R/bin/tando" "$@"); }
rq() { (cd "$Q" && TANDO_CONFIG_DIR=$C PATH=$T/bin:$PATH "$R/bin/tando" "$@"); }
TANDO_CONFIG_DIR=$C host web-1 192.0.2.10; TANDO_CONFIG_DIR=$C host web-2 192.0.2.11
printf 'shop\n' > "$C/cache/apps.web-1"; printf 'web-1\n' > "$C/last-host"; printf '{}' > "$C/cache/ls-all.json"
printf 'host=web-1\nname=shop\n' > "$C/go/123"; printf 'host=web-2\n' > "$C/go/456"
printf 'app = shop\nhost = web-1\n' > "$P/tando.conf"; printf 'web-1 shop %s\n' "$(cd "$P" && pwd -P)" > "$P/.tando/target"
printf 'app = shop\nhost = web-1\n' > "$Q/tando.conf"
out=$(rn host rename web-1 web-9 2>&1); rc=$?
check "R1 host rename web-1 web-9: done, and says the old name keeps working ($rc: $out)" \
  eval 'test $rc = 0 && printf "%s" "$out" | grep -q "renamed host web-1 to web-9" && printf "%s" "$out" | grep -q -- "--drop-alias web-1"'
check "R2 the hosts file, the app cache and last-host follow; ls-all.json (the dashboard's copy) is dropped" \
  eval 'test -f "$C/hosts/web-9" && ! test -e "$C/hosts/web-1" && test "$(cat "$C/cache/apps.web-9")" = shop && ! test -e "$C/cache/apps.web-1" && test "$(cat "$C/last-host")" = web-9 && ! test -e "$C/cache/ls-all.json"'
check "R3 tando go's answers, tando.conf and .tando/target of this project say web-9; another host's answers are untouched" \
  eval 'grep -qx host=web-9 "$C/go/123" && grep -qx name=shop "$C/go/123" && grep -qx host=web-2 "$C/go/456" && grep -qx "host = web-9" "$P/tando.conf" && grep -q "^web-9 shop " "$P/.tando/target"'
check "R4 the old name is an alias (renamed/web-1), not a host: host ls and the completions do not list it" \
  eval 'test "$(cat "$C/renamed/web-1")" = alias=web-9 && ! test -e "$C/hosts/web-1"'
rq ls --json > "$T/rq.json" 2> "$T/rq.err"; rc=$?
check "R5 a project whose tando.conf still says host = web-1 works, on web-9, with one note ($rc)" \
  eval 'test $rc = 0 && q "$T/rq.json" "d[\"host\"] == \"web-9\" and d[\"address\"] == \"192.0.2.10\"" && test "$(grep -c "host web-1 was renamed to web-9" "$T/rq.err")" = 1 && grep -qx "host = web-1" "$Q/tando.conf"'
rn snapshot --json -H web-1 > "$T/rs.json" 2> "$T/rs.err"
check "R6 -H web-1 (a script) is followed the same way" \
  eval 'q "$T/rs.json" "d[\"host\"] == \"web-9\"" && grep -q "host web-1 was renamed to web-9" "$T/rs.err"'
out=$(rn host rename web-9 web-2 2>&1); rc=$?
check "R7 refused when the new name exists; nothing changed ($rc)" \
  eval 'test $rc != 0 && printf "%s" "$out" | grep -q "web-2 exists already" && test -f "$C/hosts/web-9" && grep -q 192.0.2.11 "$C/hosts/web-2"'
out=$(rn host rename web-9 "a/b" 2>&1); rc=$?
check "R8 refused: a bad new name, the host-name rule (exit 2)" eval 'test $rc = 2 && test -f "$C/hosts/web-9"'
out=$(rn host rename web-7 web-8 2>&1); rc=$?
check "R9 refused: no such host" eval 'test $rc != 0 && printf "%s" "$out" | grep -q "no host named web-7"'
# a write command for web-9 that runs (the stub holds tando-agent stop) marks the host busy
(cd "$Q" && STUB_HANG="tando-agent stop" TANDO_CONFIG_DIR=$C PATH=$T/bin:$PATH "$R/bin/tando" stop shop -H web-9 > /dev/null 2>&1) &
bg=$!
busy() { local f; for f in "$C"/run/web-9.*; do [ -f "$f" ] && return 0; done; return 1; }
i=0; while [ $i -lt 100 ] && ! busy; do sleep 0.1; i=$((i + 1)); done
out=$(rn host rename web-9 web-8 2>&1); rc=$?
check "R10 refused while a stop of web-9 runs, and says what runs ($rc: $out)" \
  eval 'test $rc != 0 && printf "%s" "$out" | grep -q "something runs on web-9" && printf "%s" "$out" | grep -q "stop" && test -f "$C/hosts/web-9"'
wait $bg
check "R11 the busy mark is gone when the command ends" eval '! busy'
out=$(rn host rename web-9 web-8 2>&1); rc=$?
check "R12 a second rename: every alias points at the newest name ($rc)" \
  eval 'test $rc = 0 && test "$(cat "$C/renamed/web-1")" = alias=web-8 && test "$(cat "$C/renamed/web-9")" = alias=web-8'
out=$(rn host rename web-8 web-1 2>&1); rc=$?
check "R13 back to an old name: it is a host again (its alias goes), the others point at it ($rc)" \
  eval 'test $rc = 0 && test -f "$C/hosts/web-1" && ! test -e "$C/renamed/web-1" && test "$(cat "$C/renamed/web-8")" = alias=web-1'
out=$(rn host rename --drop-alias web-9 2>&1); rc=$?
out2=$(rq ls --json -H web-9 2>&1); rc2=$?
check "R14 --drop-alias web-9: the alias is gone, -H web-9 is an unknown host again ($rc, $rc2)" \
  eval 'test $rc = 0 && ! test -e "$C/renamed/web-9" && test $rc2 != 0 && printf "%s" "$out2" | grep -q "unknown host: web-9"'
finish
