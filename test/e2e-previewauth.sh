#!/bin/bash
# End-to-end test of preview link protection (preview_auth, docs/PREVIEWS.md "Link protection"): a
# preview asks for HTTP basic auth unless the parent says preview_auth = off; production never does.
#   (1) the preview answers 401 without credentials and with a wrong password, 200 with the
#       password `tando preview up` printed; a fingerprinted asset path (skew protection) is behind
#       it too and answers 200 with it; production answers 200 without any
#   (2) tando's own health probe is not blocked (the preview deployed, which verifies through
#       Caddy), and the site uses the directive spelling of the Caddy the server runs
#   (3) only a bcrypt hash is stored; the plaintext is in no file of the server
#   (4) `tando preview password` makes a new password: the old one stops, the new one works
#   (5) preview_auth = off: the preview is open after its next `up`; password is refused; back on,
#       the same preview is protected again; 
#
#   test/e2e-previewauth.sh [--reset]     --reset: recreate the server first (only one this suite owns)
#
# (A bcrypt check costs about a second of CPU, more on a slow test VM: the curls here wait up to 60 s.)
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
check "A6 production is unaffected: 200 with no credentials, its own page, no basic auth in its site" \
  eval '[ "$(code pa /)" = 200 ] && curl -s -m 10 "$(t_url pa /)" | grep -q "pa production" && ! "$SSH" "sudo grep -qE \"basic_?auth\" /etc/caddy/tando/pa.caddy"'
CV=$("$SSH" "caddy version" 2> /dev/null | grep -o '[0-9]*\.[0-9]*\.[0-9]*' | head -1)
case $CV in 2.[0-7].*) WANT=basicauth;; *) WANT=basic_auth;; esac
check "A7 the site uses the directive spelling of this server's Caddy ($CV: $WANT)" \
  eval '"$SSH" "sudo grep -qE \"^[[:space:]]+$WANT @tandoauth \" /etc/caddy/tando/$PV.caddy"'

# ---- (3) only a bcrypt hash is stored ------------------------------------------------------------
check "A8 app.conf holds a bcrypt hash" \
  eval '"$SSH" "sudo grep -qE \"^preview_auth_hash=.2[aby].[0-9]{2}.[./A-Za-z0-9]{53}\\$\" /opt/tando/apps/$PV/app.conf"'
leaks() { # the plaintext goes in on stdin: in no command line, so sudo's own log does not hold it either
  printf '%s\n' "$1" | "$SSH" "sudo grep -rIl -F -f - /opt/tando /etc/caddy /var/log /var/lib/tando 2> /dev/null | head -3"
  printf '%s\n' "$1" | "$SSH" "sudo journalctl --no-pager 2> /dev/null | grep -c -F -f - | grep -vx 0"
}
check "A9 the plaintext is in no file under /opt/tando, /etc/caddy, /var/log, /var/lib/tando, and not in the journal" \
  eval '[ -z "$(leaks "$P1")" ]'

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
  eval '[ $rc = 0 ] && [ "$(code $PV /)" = 200 ] && [ -z "$(password_of "$E/pa.pv2")" ] && ! "$SSH" "sudo grep -qE \"basic_?auth\" /etc/caddy/tando/$PV.caddy"'
(cd "$PA" && "$R" preview up --branch feat-b > "$E/pa.pvb" 2>&1)
check "A16 ... a new preview is open from its first request" eval '[ "$(code pa-feat-b /)" = 200 ] && [ -z "$(password_of "$E/pa.pvb")" ]'
check "A17 preview password is refused while preview_auth = off" \
  eval '(cd "$PA" && "$R" preview password --branch feat-a 2>&1) | grep -q "preview_auth = off"'
printf 'app = pa\nrecipe = static\n' > "$PA/tando.conf"
(cd "$PA" && "$R" deploy --force > "$E/pa.d3" 2>&1)
(cd "$PA" && "$R" preview up --branch feat-a > "$E/pa.pv3" 2>&1); rc=$?
check "A18 back to the default (on): the preview is protected again with its kept password (rc=$rc)" \
  eval '[ $rc = 0 ] && [ "$(code $PV /)" = 401 ] && [ "$(codeu $PV / preview:$P2)" = 200 ]'
check "A19 production stayed open through all of it" eval '[ "$(code pa /)" = 200 ]'

# ---- the agent refuses a hash that is not a bcrypt hash, and a client cannot set one --------------
check "A20 configure refuses preview_auth_hash as input (a client cannot set it)" \
  eval '! printf "preview_auth_hash=x\n" | "$SSH" "sudo $AG configure $PV" > /dev/null 2>&1'
check "A21 configure refuses preview_auth = maybe" \
  eval 'printf "preview_auth=maybe\n" | "$SSH" "sudo $AG configure pa" 2>&1 | grep -q "bad preview_auth"'

for a in pa pa-feat-a pa-feat-b; do "$R" destroy "$a" --purge --yes > /dev/null 2>&1; done
t_done
