#!/bin/bash
# test/e2e-mcp.sh: tando mcp (the MCP add-on, addons/dashboard/server/cmd/tando-mcp) against a test
# server, through a scripted stdio client (test/mcp-client.py). The add-on is built and installed
# here with `tando addon install mcp --from` into the suite's own HOME (its policy lives in
# ~/.config/tando, never TANDO_CONFIG_DIR). Apps: shop (node), docs (static).
#
#   M0  the add-on installs; `tando mcp init` writes mcp.conf (0600; servers with status, apps with
#       logs, never db or a write); `tando mcp check` passes, and fails on an inactive write grant
#   M1  tools/list per grant set: no mcp.conf (R0, each answers not_configured), host only (R0),
#       host and app logs (R0 and R1), --read-only, --hosts naming another server (nothing), an
#       mcp.conf under TANDO_CONFIG_DIR grants nothing
#   M2  every R0 tool answers on the real server, valid JSON in the text block, within its budget
#   M3  addressing: a second name for the server gives ambiguous_target with candidates; an
#       unknown host gives valid[]; a server that does not answer is host_unreachable (fleet_status
#       lists it); --apps narrows
#   M4  a CLI of another version: every call answers version_skew, tools/list still lists them
#   M5  the audit log: the grant digest at start, a line per call; `tando mcp audit`
#
# Server: TANDO_TEST_NAME / TANDO_TEST_SSH_PORT / TANDO_TEST_HTTP_PORT. Output: PASS/FAIL lines.
# shellcheck disable=SC2034 # (values set here are read inside the eval strings of checks)
set -u
. "$(cd "$(dirname "$0")" && pwd -P)/lib.sh"
t_init e2e-mcp
command -v go > /dev/null 2>&1 || { skip "M0 Go is not installed: tando-mcp cannot be built"; t_done; }
command -v python3 > /dev/null 2>&1 || { skip "M0 python3 is needed for the scripted client"; t_done; }
t_server_up || exit 1
W=$E/w MH=$E/home
mkdir -p "$W" "$MH"
unset TANDO_DEPLOY_KEY TANDO_HOST TANDO_PORT
CLIENT=$ROOT/test/mcp-client.py
V=$(tr -d ' \n' < "$ROOT/VERSION")
case $(uname -s) in
  Darwin) PLAT=darwin-universal;;
  *) case $(uname -m) in aarch64|arm64) PLAT=linux-arm64;; *) PLAT=linux-amd64;; esac;;
esac

# mcp <calls file> [tando mcp args...]: the scripted client against `tando mcp` -> $E/out (JSON lines)
mcp() {
  local f=$1; shift
  HOME=$MH python3 -I "$CLIENT" "$f" "$R" mcp "$@" > "$E/out" 2> "$E/out.err"
}
# calls <line>...: a calls file from its lines
calls() { printf '%s\n' "$@" > "$E/calls"; }
# jq_ <n> <python expression on r (the line of call n)>: prints the value
jq_() { python3 -I -c 'import json,sys
n=int(sys.argv[1]); r=[json.loads(l) for l in open(sys.argv[2]) if l.strip()][n]
v=eval(sys.argv[3]); print(v if not isinstance(v,(dict,list)) else json.dumps(v,sort_keys=True))' "$1" "$E/out" "$2" 2> /dev/null; }
code_of() { jq_ "$1" '(r["env"] or {}).get("error",{}).get("code","")'; }
names() { jq_ "$1" '",".join(r["names"])'; }
conf() { mkdir -p "$MH/.config/tando"; printf '%s\n' "$@" > "$MH/.config/tando/mcp.conf"; chmod 600 "$MH/.config/tando/mcp.conf"; }

R0="alerts,app_status,backups,db_info,deployments,doctor,env_names,fleet_status,health,jobs,metrics,operation_status,previews"
R1=""   # (phase 1: the R1 tools)
ALL=$(printf '%s,%s\n' "$R0" "$R1" | tr ',' '\n' | grep . | sort | paste -sd, -)

# ---- the server and its apps ---------------------------------------------------------------
t_host_add test
"$R" host setup test public_port="$T_HTTP_PORT" > "$E/setup.out" 2>&1 || { cat "$E/setup.out" >&2; fail "0 host setup"; t_done; }
mk_app() {
  rm -rf "${W:?}/$1"; cp -R "$ROOT/examples/hello" "$W/$1"
  sed "s/^app = .*/app = $1/" "$ROOT/examples/hello/tando.conf" > "$W/$1/tando.conf"
  (cd "$W/$1" && "$R" up > "$E/up.$1.out" 2>&1) || cat "$E/up.$1.out" >&2
}
mk_app shop
"$R" env set -a shop MCP_E2E_SECRET=not-for-the-agent > "$E/env.out" 2>&1 || cat "$E/env.out" >&2
rm -rf "${W:?}/docs"; cp -R "$ROOT/examples/site" "$W/docs"; sed -i.bak "s/^app = .*/app = docs/" "$W/docs/tando.conf"
(cd "$W/docs" && "$R" up > "$E/up.docs.out" 2>&1) || cat "$E/up.docs.out" >&2
check "0 two apps up (shop, docs)" eval '"$R" ls -H test 2> /dev/null | grep -q shop && "$R" ls -H test 2> /dev/null | grep -q docs'

# ---- M0 the add-on, init, check ----------------------------------------------------------------
log "M0 install, init, check"
"$ROOT/scripts/release-dashboard.sh" --addon mcp --only "$PLAT" --out "$E/dist" > "$E/rel.out" 2>&1 || cat "$E/rel.out" >&2
HOME=$MH "$R" addon install mcp --from "$E/dist/tando-mcp-$V-$PLAT.tar.gz" > "$E/inst.out" 2>&1; rc=$?
check "M0a tando addon install mcp (rc=$rc)" eval 'test $rc = 0 && test -x "$MH/.local/bin/tando-mcp"'
calls '{"list": true}' '{"tool": "fleet_status"}'
mcp "$E/calls"
check "M1a no mcp.conf: the R0 tools are listed ($(names 1))" t_eq "$(names 1)" "$R0"
check "M1a' and a call answers not_configured" t_eq "$(code_of 2)" not_configured
HOME=$MH "$R" mcp init > "$E/init.out" 2>&1; rc=$?
P=$MH/.config/tando/mcp.conf
mode=$(perl -e 'printf "%o", (stat $ARGV[0])[2] & 07777' "$P")
check "M0b tando mcp init (rc=$rc): mcp.conf 0600 with host.test = status and app.test/shop = logs, no db or write ($mode)" \
  eval 'test $rc = 0 && test "$mode" = 600 && grep -qx "host.test = status" "$P" && grep -qx "app.test/shop = logs" "$P" && grep -qx "app.test/docs = logs" "$P" && ! grep -Eq "= .*(db|deploy|rollback|power)" "$P"'
HOME=$MH "$R" mcp check > "$E/check.out" 2>&1; rc=$?
check "M0c tando mcp check passes on it (rc=$rc)" eval 'test $rc = 0 && grep -q "ok (grant digest" "$E/check.out"'
cp "$P" "$E/init.conf"
printf 'app.test/shop.db_deny = public.sessions\n' >> "$P"
sed -i.bak 's/^app.test\/shop = logs$/app.test\/shop = logs, rollback, db/' "$P"; rm -f "$P.bak"
HOME=$MH "$R" mcp check > "$E/check2.out" 2>&1; rc=$?
check "M0d check exits 1 on a write grant without its confirm line, and prints what the db grant means (rc=$rc)" \
  eval 'test $rc = 1 && grep -q "app.test/shop.confirm" "$E/check2.out" && grep -q "every row of that database can reach the model provider" "$E/check2.out"'

# ---- M1 tools/list per grant set ----------------------------------------------------------------
log "M1 tools/list per grant set"
calls '{"list": true}'
conf "host.test = status"; mcp "$E/calls"
check "M1b host only: the R0 tools" t_eq "$(names 1)" "$R0"
cp "$E/init.conf" "$P"; mcp "$E/calls"
check "M1c host and app logs: R0 and R1" t_eq "$(names 1)" "$ALL"
mcp "$E/calls" --read-only
check "M1d --read-only (no write grant here): the same" t_eq "$(names 1)" "$ALL"
mcp "$E/calls" --hosts other
nm1e=$(names 1)
check "M1e --hosts naming a server mcp.conf does not grant: nothing (${nm1e:-no tools})" eval 'test -s "$E/out" && test -z "$nm1e" && grep -q "\"names\": \[\]" "$E/out"'
rm -f "$P"
printf 'host.test = status\napp.test/shop = logs\n' > "$TANDO_CONFIG_DIR/mcp.conf"; chmod 600 "$TANDO_CONFIG_DIR/mcp.conf"
calls '{"list": true}' '{"tool": "alerts"}'
mcp "$E/calls"
check "M1f an mcp.conf under TANDO_CONFIG_DIR grants nothing (still not_configured)" eval 'test "$(names 1)" = "$R0" && test "$(code_of 2)" = not_configured'
rm -f "$TANDO_CONFIG_DIR/mcp.conf"
cp "$E/init.conf" "$P"

# ---- M2 every R0 tool ------------------------------------------------------------------------
log "M2 every R0 tool"
calls '{"tool": "fleet_status"}' '{"tool": "app_status", "args": {"app": "shop"}}' \
  '{"tool": "deployments", "args": {"app": "shop", "n": 3}}' '{"tool": "metrics", "args": {"app": "shop", "range": "1h"}}' \
  '{"tool": "metrics", "args": {"range": "1h", "detail": "series"}}' '{"tool": "alerts"}' \
  '{"tool": "health", "args": {"app": "shop"}}' '{"tool": "doctor"}' '{"tool": "env_names", "args": {"app": "shop"}}' \
  '{"tool": "jobs", "args": {"app": "shop"}}' '{"tool": "backups", "args": {"app": "shop"}}' \
  '{"tool": "previews", "args": {"app": "shop"}}' '{"tool": "db_info", "args": {"app": "shop"}}' \
  '{"tool": "operation_status", "args": {"operation_id": "00ff"}}' '{"tool": "app_status", "args": {"app": "docs"}}'
mcp "$E/calls"
budget() { case $1 in fleet_status) echo 8000;; deployments) echo 5000;; doctor) echo 4000;; alerts|metrics) echo 3000;; env_names|previews) echo 1500;; *) echo 2500;; esac; }
for n in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
  tool=$(jq_ "$n" 'r["tool"]'); c=$(code_of "$n"); b=$(jq_ "$n" 'r["bytes"]')
  okj=$(jq_ "$n" 'r["text_is_json"]')
  case $tool:$c in
    health:not_found|db_info:no_database|operation_status:not_found) want=$c;;   # (no health record yet; no database; no operation)
    *) want="";;
  esac
  check "M2.$n $tool answers ($([ -n "$c" ] && echo "$c" || echo ok), $b bytes of $(budget "$tool"), the text block is the JSON)" \
    eval 'test "$c" = "$want" && test "$okj" = True && test "$b" -le "$(budget "$tool")"'
done
apps=$(jq_ 1 '",".join(sorted(a["app"] for h in r["env"]["data"]["hosts"] for a in h["apps"]))')
check "M2a fleet_status lists the apps of test ($apps)" t_eq "$apps" "docs,shop"
sr=$(jq_ 2 'r["env"]["data"]["state_reason"]'); rel=$(jq_ 2 'r["env"]["data"]["current"]["release"]')
check "M2b app_status: shop is $sr, release $rel" eval 'test "$sr" = running && printf "%s" "$rel" | grep -Eq "^[0-9]{8}-[0-9]{6}"'
res=$(jq_ 3 'r["env"]["data"]["items"][0]["result"]')
check "M2c deployments: the deploy of shop ($res)" eval 'printf "%s" "$res" | grep -Eq "verified|ok"'
un=$(jq_ 9 'r["env"]["untrusted"]'); nm=$(jq_ 9 'r["env"]["data"]["untrusted_names"]')
check "M2d env_names gives names only, untrusted ($un): $nm" eval 'test "$un" = True && printf "%s" "$nm" | grep -q MCP_E2E_SECRET && ! grep -q not-for-the-agent "$E/out"'

# ---- M3 addressing -----------------------------------------------------------------------------
log "M3 addressing"
cp "$TANDO_CONFIG_DIR/hosts/test" "$TANDO_CONFIG_DIR/hosts/test2"
dead=1   # (nothing listens on port 1: the connection is refused at once)
sed "s/^port=.*/port=$dead/" "$TANDO_CONFIG_DIR/hosts/test" > "$TANDO_CONFIG_DIR/hosts/dead"
conf "host.test = status" "host.test2 = status" "host.dead = status" "app.test/shop = logs"
calls '{"tool": "fleet_status"}' '{"tool": "app_status", "args": {"app": "shop"}}' '{"tool": "app_status", "args": {"app": "docs"}}' \
  '{"tool": "app_status", "args": {"app": "shop", "host": "nope"}}' '{"tool": "app_status", "args": {"app": "shop", "host": "dead"}}'
mcp "$E/calls"
reach=$(jq_ 1 '",".join(h["host"]+"="+str(h["reachable"]) for h in r["env"]["data"]["hosts"])')
check "M3a fleet_status: test and test2 reachable, dead listed as unreachable ($reach)" t_eq "$reach" "dead=False,test=True,test2=True"
c2=$(code_of 2); cand2=$(jq_ 2 '",".join(r["env"]["error"]["candidates"])')
check "M3b app_status of shop without host: $c2 with the app grant's candidates ($cand2)" eval 'test "$c2" = ambiguous_target && test "$cand2" = test/shop'
c3=$(code_of 3); cand3=$(jq_ 3 '",".join(r["env"]["error"]["candidates"])')
check "M3c docs (host grants only): $c3 with the servers whose fleet_status listed it ($cand3)" eval 'test "$c3" = ambiguous_target && test "$cand3" = test/docs,test2/docs'
c4=$(code_of 4); val4=$(jq_ 4 '",".join(r["env"]["error"]["valid"])')
check "M3d an unknown host: $c4 with valid[] ($val4)" eval 'test "$c4" = unknown_host && test "$val4" = dead,test,test2'
c5=$(code_of 5); rt5=$(jq_ 5 'r["env"]["error"]["retryable"]')
check "M3e a server that does not answer: $c5, retryable $rt5" eval 'test "$c5" = host_unreachable && test "$rt5" = True'
calls '{"tool": "app_status", "args": {"app": "shop", "host": "test"}}' '{"tool": "app_status", "args": {"app": "docs", "host": "test"}}'
mcp "$E/calls" --apps test/docs
check "M3f --apps test/docs: shop is refused, docs answers" eval 'test "$(code_of 1)" = unknown_app && test -z "$(code_of 2)"'
rm -f "$TANDO_CONFIG_DIR/hosts/test2" "$TANDO_CONFIG_DIR/hosts/dead"
cp "$E/init.conf" "$P"

# ---- M4 version skew ---------------------------------------------------------------------------
log "M4 version skew"
mkdir -p "$E/old"
printf '#!/bin/sh\n[ "$1" = --version ] && { echo "tando 0.0.1"; exit 0; }\nexec "%s" "$@"\n' "$R" > "$E/old/tando"; chmod +x "$E/old/tando"
calls '{"list": true}' '{"tool": "fleet_status"}' '{"tool": "app_status", "args": {"app": "shop"}}' '{"tool": "doctor"}'
HOME=$MH python3 -I "$CLIENT" "$E/calls" "$MH/.local/bin/tando-mcp" --tando "$E/old/tando" > "$E/out" 2> "$E/out.err"
check "M4 a CLI of another version: tools/list lists the tools, every call answers version_skew" \
  eval 'test "$(names 1)" = "$ALL" && test "$(code_of 2)" = version_skew && test "$(code_of 3)" = version_skew && test "$(code_of 4)" = version_skew'

# ---- M5 the audit log --------------------------------------------------------------------------
AL=$MH/.config/tando/mcp-audit.log
amode=$(perl -e 'printf "%o", (stat $ARGV[0])[2] & 07777' "$AL")
check "M5a mcp-audit.log (0600): the grant digest at each start and a line per call ($amode)" \
  eval 'test "$amode" = 600 && grep -q "\"event\":\"start\".*\"digest\"" "$AL" && grep -q "\"event\":\"call\".*\"tool\":\"app_status\"" "$AL"'
HOME=$MH "$R" mcp audit -n 5 > "$E/audit.out" 2>&1; rc=$?
check "M5b tando mcp audit -n 5 prints the last 5 (rc=$rc)" eval 'test $rc = 0 && test "$(wc -l < "$E/audit.out" | tr -d " ")" -ge 5'
check "M5c no argument text in the audit log (only a digest of the arguments)" eval '! grep -q "operation_id" "$AL"'

t_done
