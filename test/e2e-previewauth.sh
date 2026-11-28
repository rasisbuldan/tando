#!/bin/bash
# End-to-end test of preview link protection (preview_auth, docs/PREVIEWS.md "Link protection"): a
# preview asks for a password (Authorization: Basic, user preview) unless the parent says preview_auth = off; production never does.
#   (1) the preview answers 401 without credentials and with a wrong password, 200 with the
#       password `tando preview up` printed; a fingerprinted asset path (skew protection) is behind
#       it too and answers 200 with it; production answers 200 without any
#   (2) tando's own health probe is not blocked (the preview deployed, which verifies through
#       Caddy); the probe secret opens nothing from outside the server (not loopback); a flood of
#       wrong credentials costs microseconds each (no bcrypt)
#   (3) the credential is in a root-only file, never in app.conf; the plaintext is in no file
#   (4) `tando preview password` makes a new password: the old one stops, the new one works
#   (5) preview_auth = off: the preview is open after its next `up`; password is refused; back on,
#       the same preview is protected again, also after the parent changed with no `up` in between
#   (6) a preview with no credential (made before this feature) answers 401 to everything, assets
#       too, after host setup rewrote the sites; `tando preview password` gives it one
#   (7) an app never receives the probe header, nor the password's Authorization header
#
#   test/e2e-previewauth.sh [--reset]     --reset: recreate the server first (only one this suite owns)
#
# Server: TANDO_TEST_NAME / TANDO_TEST_SSH_PORT / TANDO_TEST_HTTP_PORT. About 3 minutes.
# Output: PASS/FAIL lines (docs/TESTING.md), summary, exit status.
set -u
# lint: allow RL03 the suite's own test/lib.sh, as docs/TESTING.md shows
. "$(cd "$(dirname "$0")" && pwd -P)/lib.sh"
t_init previewauth
# shellcheck disable=SC2034  # AG, PV, P1, P2 are read inside the evals of checks
W=$E/w AG=/opt/tando/bin/tando-agent

if [ "${1:-}" = --reset ]; then t_server_up --reset || exit 1; else t_server_up || exit 1; fi
t_host_add test
"$R" host setup test public_port="$T_HTTP_PORT" >&2 || exit 1

code() { curl -s -o /dev/null -w '%{http_code}' -m 60 "$(t_url "$1" "$2")"; }
# lint: allow RL07 a random throwaway password of a test server, on loopback
codeu() { curl -s -o /dev/null -w '%{http_code}' -m 60 -u "$3" "$(t_url "$1" "$2")"; }
# lint: allow RL07 as codeu
body() { curl -s -m 60 -u "$3" "$(t_url "$1" "$2")"; }
# password_of file: the password a command printed (32 hex characters)
password_of() { sed -n 's/.*password \([0-9a-f]\{32\}\).*/\1/p' "$1" | head -1; }

PA=$W/pa
mkdir -p "$PA/assets"
printf 'app = pa\nrecipe = static\n' > "$PA/tando.conf"
echo "console.log('pa');" > "$PA/assets/index-Abc123de.js"
echo '<!doctype html><script src=/assets/index-Abc123de.js></script><h1>pa production</h1>' > "$PA/index.html"
(cd "$PA" && "$R" up --yes > "$E/pa.up" 2>&1); rc=$?
check "A0 production deploys (rc=$rc)" eval '[ $rc = 0 ] && [ "$(code pa /)" = 200 ]'

# ---- (1)(2) a preview is protected ---------------------------------------------------------------
echo '<!doctype html><script src=/assets/index-Abc123de.js></script><h1>pa preview</h1>' > "$PA/index.html"
(cd "$PA" && "$R" preview up --branch feat-a > "$E/pa.pv1" 2>&1); rc=$?
# shellcheck disable=SC2034
PV=pa-feat-a
# shellcheck disable=SC2034
P1=$(password_of "$E/pa.pv1")
check "A1 preview up deploys (the health probe passes the password: rc=$rc) and prints user and a 32 character password once" \
  eval '[ $rc = 0 ] && [ -n "$P1" ] && grep -q "user preview" "$E/pa.pv1"'
check "A2 the preview answers 401 without credentials, with WWW-Authenticate" \
  eval '[ "$(code $PV /)" = 401 ] && curl -s -m 10 -D - -o /dev/null "$(t_url $PV /)" | grep -qi "^www-authenticate: basic"'
check "A3 ... and 401 with a wrong password or a wrong user" \
  eval '[ "$(codeu $PV / preview:wrong)" = 401 ] && [ "$(codeu $PV / nobody:$P1)" = 401 ]'
check "A4 ... and 200 with the password, serving the preview's page" \
  eval '[ "$(codeu $PV / preview:$P1)" = 200 ] && body $PV / preview:$P1 | grep -q "pa preview"'
check "A5 a fingerprinted asset path (skew protection) is behind it: 401 without, 200 with the password" \
  eval '[ "$(code $PV /assets/index-Abc123de.js)" = 401 ] && [ "$(codeu $PV /assets/index-Abc123de.js preview:$P1)" = 200 ]'
check "A6 production is unaffected: 200 with no credentials, its own page, no password lines in its site" \
  eval '[ "$(code pa /)" = 200 ] && curl -s -m 10 "$(t_url pa /)" | grep -q "pa production" && ! "$SSH" "sudo grep -q tandoneed /etc/caddy/tando/pa.caddy"'
check "A7 the site has the password handle first, no basic auth module and no hash (nothing slow per request)" \
  eval '"$SSH" "sudo grep -q \"handle @tandoneed\" /etc/caddy/tando/$PV.caddy" && ! "$SSH" "sudo grep -qiE \"basic_?auth|bcrypt\" /etc/caddy/tando/$PV.caddy"'

# ---- (3) the credential is root-only, never in app.conf --------------------------------------------
check "A8 the credential is in the preview-auth file of the app (root 600), not in app.conf; the site file is root:caddy 640" \
  eval '[ "$("$SSH" "sudo stat -c %a:%U /opt/tando/apps/$PV/preview-auth")" = 600:root ] && ! "$SSH" "sudo grep -q \"^preview_auth\" /opt/tando/apps/$PV/app.conf" &&
        [ "$("$SSH" "sudo stat -c %a:%U:%G /etc/caddy/tando/$PV.caddy")" = 640:root:caddy ]'
leaks() { # the plaintext goes in on stdin: in no command line, so sudo's own log does not hold it either
  printf '%s\n' "$1" | "$SSH" "sudo grep -rIl -F -f - /opt/tando /etc/caddy /var/log /var/lib/tando 2> /dev/null | head -3"
  printf '%s\n' "$1" | "$SSH" "sudo journalctl --no-pager 2> /dev/null | grep -c -F -f - | grep -vx 0"
}
check "A9 the plaintext is in no file under /opt/tando, /etc/caddy, /var/log, /var/lib/tando, and not in the journal" \
  eval '[ -z "$(leaks "$P1")" ]'

# the probe secret opens nothing from outside the server: it is honoured from a loopback address only
# (the request from this machine reaches the server through Docker's address, not 127.0.0.1)
# shellcheck disable=SC2034  # (read in the check's eval)
SECRET=$("$SSH" "sudo sed -n 's/^X-Tando-Probe: //p' /opt/tando/probe.header")
# lint: allow RL07 the probe secret of a test server, sent from outside on purpose
check "A9b the probe secret from outside the server is 401, from the server's loopback it is 200" \
  eval '[ "$(curl -s -o /dev/null -w %{http_code} -m 60 -H "X-Tando-Probe: $SECRET" "$(t_url $PV /)")" = 401 ] &&
        [ "$("$SSH" "sudo curl -s -o /dev/null -w %{http_code} -m 20 -H @/opt/tando/probe.header -H \"Host: $PV.localhost:$T_HTTP_PORT\" http://127.0.0.1/")" = 200 ]'
# no bcrypt: 60 requests with random credentials, 6 at a time, finish in seconds, and all are 401
t0=$SECONDS
# lint: allow RL07 random throwaway credentials against a test server
flood=$(for i in $(seq 1 60); do echo "$i"; done | xargs -P 6 -I{} sh -c 'curl -s -o /dev/null -w "%{http_code}\n" -m 30 -u "preview:$(od -An -N8 -tx1 /dev/urandom | tr -d " \n")" "$1"' _ "$(t_url $PV /)" | sort | uniq -c | tr -s ' ' | tr '\n' ' ')
check "A9c 60 wrong credentials are all 401 and cost no CPU ($((SECONDS - t0)) s: $flood)" \
  eval '[ "$flood" = " 60 401 " ] && [ $((SECONDS - t0)) -le 20 ]'

# ---- (4) rotation --------------------------------------------------------------------------------
(cd "$PA" && "$R" preview password --branch feat-a > "$E/pa.pw" 2>&1); rc=$?
# shellcheck disable=SC2034
P2=$(password_of "$E/pa.pw")
check "A10 preview password prints a new password (rc=$rc), different from the first" eval '[ $rc = 0 ] && [ -n "$P2" ] && [ "$P2" != "$P1" ]'
check "A11 the old password stops working at once, the new one works" \
  eval 't_until 20 eval "[ \"\$(codeu \$PV / preview:\$P2)\" = 200 ]" && [ "$(codeu $PV / preview:$P1)" = 401 ] && [ "$(code $PV /)" = 401 ]'
check "A12 the new plaintext is in no file either" eval '[ -z "$(leaks "$P2")" ]'
(cd "$PA" && "$R" preview up --branch feat-a > "$E/pa.pv1b" 2>&1); rc=$?
check "A13 preview up again keeps the password (nothing printed, rc=$rc, the rotated one still works)" \
  eval '[ $rc = 0 ] && [ -z "$(password_of "$E/pa.pv1b")" ] && [ "$(codeu $PV / preview:$P2)" = 200 ]'
check "A14 a bad name is refused before anything runs" \
  eval '! "$SSH" "sudo $AG preview-password pa pa-X" > /dev/null 2>&1 && ! "$SSH" "sudo $AG preview-password pa pb-x" > /dev/null 2>&1'

# ---- (5) preview_auth = off ----------------------------------------------------------------------
printf 'app = pa\nrecipe = static\npreview_auth = off\n' > "$PA/tando.conf"
(cd "$PA" && "$R" deploy --force > "$E/pa.d2" 2>&1)
(cd "$PA" && "$R" preview up --branch feat-a > "$E/pa.pv2" 2>&1); rc=$?
check "A15 preview_auth = off: after the next up the same preview answers 200 without credentials (rc=$rc), prints no password" \
  eval '[ $rc = 0 ] && [ "$(code $PV /)" = 200 ] && [ -z "$(password_of "$E/pa.pv2")" ] && ! "$SSH" "sudo grep -q tandoneed /etc/caddy/tando/$PV.caddy"'
(cd "$PA" && "$R" preview up --branch feat-b > "$E/pa.pvb" 2>&1)
check "A16 ... a new preview is open from its first request" eval '[ "$(code pa-feat-b /)" = 200 ] && [ -z "$(password_of "$E/pa.pvb")" ]'
check "A17 preview password is refused while preview_auth = off" \
  eval '(cd "$PA" && "$R" preview password --branch feat-a 2>&1) | grep -q "preview_auth = off"'
printf 'app = pa\nrecipe = static\n' > "$PA/tando.conf"
(cd "$PA" && "$R" deploy --force > "$E/pa.d3" 2>&1)
# the parent is on again, and no `up` ran: a new password still writes a protected site (the preview
# reads its parent's setting, it keeps no stale copy)
(cd "$PA" && "$R" preview password --branch feat-a > "$E/pa.pw2" 2>&1); rc=$?
# shellcheck disable=SC2034
P3=$(password_of "$E/pa.pw2")
check "A18 parent on again, no up in between: preview password (rc=$rc) gives a protected site (401 without, 200 with the new one)" \
  eval '[ $rc = 0 ] && [ -n "$P3" ] && [ "$(code $PV /)" = 401 ] && [ "$(codeu $PV / preview:$P3)" = 200 ]'
(cd "$PA" && "$R" preview up --branch feat-a > "$E/pa.pv3" 2>&1); rc=$?
check "A18b preview up keeps that password (rc=$rc)" eval '[ $rc = 0 ] && [ "$(codeu $PV / preview:$P3)" = 200 ]'
check "A19 production stayed open through all of it" eval '[ "$(code pa /)" = 200 ]'

# ---- (6) a preview with no credential: 401 for everything, assets too -----------------------------
"$SSH" "sudo rm -f /opt/tando/apps/$PV/preview-auth"
"$R" host setup test public_port="$T_HTTP_PORT" > "$E/pa.hs" 2>&1; rc=$?
check "A19 after host setup (rc=$rc) a preview with no credential answers 401 for the page and the fingerprinted assets, even with the old password" \
  eval '[ $rc = 0 ] && [ "$(code $PV /)" = 401 ] && [ "$(code $PV /assets/index-Abc123de.js)" = 401 ] && [ "$(codeu $PV /assets/index-Abc123de.js preview:$P3)" = 401 ]'
(cd "$PA" && "$R" preview password --branch feat-a > "$E/pa.pw3" 2>&1)
# shellcheck disable=SC2034  # (read in the check's eval)
P4=$(password_of "$E/pa.pw3")
check "A20 tando preview password gives it one: the assets open with it" eval '[ -n "$P4" ] && [ "$(codeu $PV /assets/index-Abc123de.js preview:$P4)" = 200 ]'
check "A21 production stayed open through all of it" eval '[ "$(code pa /)" = 200 ]'

# ---- the agent refuses what a client must not set -------------------------------------------------
check "A22 configure refuses a credential, preview_of and preview_expires as input, and preview_auth = maybe" \
  eval '! printf "preview_auth_cred=x\n" | "$SSH" "sudo $AG configure $PV" > /dev/null 2>&1 &&
        printf "preview_of=pa\n" | "$SSH" "sudo $AG configure pb" 2>&1 | grep -q "bad preview_of" &&
        printf "preview_auth=maybe\n" | "$SSH" "sudo $AG configure pa" 2>&1 | grep -q "bad preview_auth"'

# ---- (7) an app never receives the probe header or the password's Authorization header --------------
HX=$W/hx
mkdir -p "$HX"
cp "$ROOT/examples/hello/VERSION" "$HX/"
printf 'app = hx\nrecipe = node\nstart = node server.js\nhealth = /health\ndata = data\nidle_stop = 15s\n' > "$HX/tando.conf"
cat > "$HX/server.js" <<'JS'
const http = require('http'), fs = require('fs');
http.createServer((q, r) => {
  fs.appendFileSync(process.env.TANDO_DATA_DIR + '/hdrs.log', JSON.stringify(q.headers) + '\n');
  r.end('ok');
}).listen(Number(process.env.PORT || 3000));
JS
(cd "$HX" && "$R" up --yes > "$E/hx.up" 2>&1) 
(cd "$HX" && "$R" preview up --branch hdr > "$E/hx.pv" 2>&1); rc=$?
HP=$(password_of "$E/hx.pv")
HV=hx-hdr
codeu "$HV" / "preview:$HP" > /dev/null
code "$HV" / > /dev/null
check "A23 the preview of a node app deploys and answers with the password (rc=$rc)" eval '[ $rc = 0 ] && [ -n "$HP" ] && [ "$(codeu $HV / preview:$HP)" = 200 ]'
check "A24 the app saw requests (the deploy's probes and the visit) and none carried X-Tando-Probe or Authorization" \
  eval 'f=$("$SSH" "sudo find /opt/tando/apps/$HV -name hdrs.log | head -1"); [ -n "$f" ] && n=$("$SSH" "sudo cat $f" | wc -l | tr -d " ") && [ "${n:-0}" -ge 2 ] &&
        ! "$SSH" "sudo grep -qiE \"x-tando-probe|authorization\" $f"'

for a in pa pa-feat-a pa-feat-b hx hx-hdr; do "$R" destroy "$a" --purge --yes > /dev/null 2>&1; done
t_done
