#!/bin/bash
# test/e2e-retire.sh: a server set up by tando 0.3.0 with control plane mode on and an app held
# with suspend (both removed in 0.4.0), then `tando host setup` with this tree.
#   R1  0.3.0 sets up the host with a control plane CA, deploys two apps, suspends one
#   R2  host setup with this tree: the sshd drop-in, sudo rule and CA are gone, sshd still
#       answers, tando-ctl is locked; the request store, the ledger and the evidence stay
#   R3  doctor: the control plane row is ok and names the kept data; a second setup changes nothing
#   R4  the suspended app stays held until release; hold takes pause only; the other app serves
#   R5  host setup refuses the removed settings (ctl_ca=, role=data) with a message
# The old client is `git archive` of TANDO_RETIRE_FROM (default v0.3.0) from this checkout.
# Usage: test/e2e-retire.sh   (server: TANDO_TEST_NAME, TANDO_TEST_SSH_PORT, TANDO_TEST_HTTP_PORT)
# Needs ssh-keygen. bash 3.2 compatible.
set -u
# lint: allow RL03 the suite's own test/lib.sh, as docs/TESTING.md shows
. "$(cd "$(dirname "$0")" && pwd -P)/lib.sh"
t_init e2e-retire
srv() { "$SSH" "$@" < /dev/null; }
FROM=${TANDO_RETIRE_FROM:-v0.3.0}
O=$E/old; mkdir -p "$O"
git -C "$ROOT" archive "$FROM" | tar -x -C "$O" || { echo "FAIL R0 cannot extract $FROM from git"; exit 1; }
RO=$O/bin/tando
t_server_up --reset || exit 1
t_host_add test
W=$E/w K=$E/keys; mkdir -p "$W" "$K"
HP=$T_HTTP_PORT AP=/opt/tando/apps
export TANDO_WAIT=1
app() {
  mkdir -p "$W/$1"; cp "$ROOT/examples/hello/server.js" "$W/$1/"; echo 1 > "$W/$1/VERSION"
  printf 'app = %s\nrecipe = node\nstart = node server.js\nhealth = /health\nmemory = 128M\n' "$1" > "$W/$1/tando.conf"
}
old() { local a=$1 o=$2; shift 2; (cd "$W/$a" && "$RO" "$@" < /dev/null > "$E/$o" 2>&1); RC=$?; cat "$E/$o" >&2; }
code() { curl -s -m 10 -o /dev/null -w '%{http_code}' "$(t_url "$1")"; }
body() { curl -s -m 10 "$(t_url "$1")" | head -c 200 | tr -d '\r\n'; }
st() { srv "sudo sed -n 's/^$2=//p' $AP/$1/state" | head -1; }
# shellcheck disable=SC2034 # (read in the checks' eval)
DROP=/etc/ssh/sshd_config.d/50-tando-ctl.conf
# flat <file>: its text without the box drawing, wrapped lines joined
flat() { sed 's/[│╭╰╮╯─]//g' "$1" | tr -s ' \n' '  '; }

# ---- R1. 0.3.0: control plane mode on, two apps, one suspended -----------------------------------
ssh-keygen -q -t ed25519 -N '' -C test-ca -f "$K/ca" || exit 1
"$RO" host setup test public_port="$HP" ctl_ca="$K/ca.pub" > "$E/setup-old.out" 2>&1; rc=$?; cat "$E/setup-old.out" >&2
check "R1a 0.3.0 host setup with ctl_ca (rc=$rc)" eval \
  '[ "$rc" = 0 ] && srv "test -f $DROP && sudo test -f /etc/sudoers.d/tando-ctl && test -f /opt/tando/ctl/ca.pub"'
app ra; old ra ra.out up; r1=$RC
app rb; old rb rb.out up
check "R1b 0.3.0 deploys two apps (rc=$r1/$RC)" eval '[ "$(code ra)" = 200 ] && [ "$(code rb)" = 200 ]'
srv "sudo /opt/tando/bin/tando-agent hold ra suspend 'Under review'" > "$E/suspend.out" 2>&1; cat "$E/suspend.out" >&2
# shellcheck disable=SC2034 # (read in the checks' eval)
ev=$(sed -n 's/^evidence=//p' "$E/suspend.out")
check "R1c 0.3.0 suspends ra: 503, evidence frozen" eval \
  '[ "$(code ra)" = 503 ] && [ -n "$ev" ] && [ "$ev" != 0 ] && srv "sudo test -f $ev/SHA256SUMS"'
srv "sudo mkdir -p /var/lib/tando/usage" > /dev/null 2>&1   # (written by 0.3.0's tandod; made here if it was not yet)

# ---- R2. host setup with this tree --------------------------------------------------------------
"$R" host setup test public_port="$HP" > "$E/setup-new.out" 2>&1; rc=$?; cat "$E/setup-new.out" >&2
check "R2a host setup with this tree (rc=$rc) says control plane mode is now off and where its data is" eval \
  '[ "$rc" = 0 ] && flat "$E/setup-new.out" | grep -q "control plane mode (removed in 0.4.0) is now off: sshd drop-in, sudo rule, CA, tando-ctl locked" &&
   flat "$E/setup-new.out" | grep -q "its data is kept in /opt/tando/ctl /var/lib/tando/ctl /var/lib/tando/usage"'
check "R2b the drop-in, the sudo rule and the CA are gone; sshd -t passes and the admin still logs in" eval \
  'srv "! test -e $DROP && ! sudo test -e /etc/sudoers.d/tando-ctl && ! test -e /opt/tando/ctl/ca.pub && sudo sshd -t && echo in" | grep -qx in'
check "R2c tando-ctl is locked, expired and has no shell" eval \
  'srv "getent passwd tando-ctl | cut -d: -f7; sudo passwd -S tando-ctl | cut -d\" \" -f2" | tr "\n" " " | grep -qx "/usr/sbin/nologin L "'
check "R2d the request store, the ledger directory and the evidence stay" eval \
  'srv "sudo test -d /opt/tando/ctl && sudo test -d /var/lib/tando/usage && sudo test -f $ev/SHA256SUMS && echo kept" | grep -qx kept'

# ---- R3. doctor, and a second setup -------------------------------------------------------------
# (the agent's own rows: the client's table shortens long details)
srv "sudo /opt/tando/bin/tando-agent doctor" > "$E/doctor.out" 2>&1; cat "$E/doctor.out" >&2
check "R3a doctor: control plane off, its data and the evidence named; no warning about it" eval \
  'grep "control plane" "$E/doctor.out" | grep -q "off (removed in 0.4.0)" && grep "control plane" "$E/doctor.out" | grep -q "/var/lib/tando/ctl/evidence" &&
   ! grep "control plane" "$E/doctor.out" | grep -qi "still set up"'
"$R" host setup test public_port="$HP" > "$E/setup-again.out" 2>&1; rc=$?
check "R3b a second host setup (rc=$rc) has nothing to turn off" eval '[ "$rc" = 0 ] && ! grep -q "is now off" "$E/setup-again.out"'

# ---- R4. the suspended app ----------------------------------------------------------------------
check "R4a ra is still held (suspend) and answers 503 with its message" eval \
  '[ "$(st ra hold)" = suspend ] && [ "$(code ra)" = 503 ] && body ra | grep -q "ra is suspended. Under review"'
srv "sudo /opt/tando/bin/tando-agent hold rb suspend" > "$E/suspend-new.out" 2>&1; rc=$?; cat "$E/suspend-new.out" >&2
check "R4b hold suspend is refused now (rc=$rc); rb still serves" eval \
  '[ "$rc" != 0 ] && grep -q "suspend was removed in tando 0.4.0" "$E/suspend-new.out" && [ "$(code rb)" = 200 ]'
srv "sudo /opt/tando/bin/tando-agent hold ra pause" > "$E/pause.out" 2>&1; rc=$?; cat "$E/pause.out" >&2
check "R4c a pause does not soften the suspend (rc=$rc)" eval '[ "$rc" != 0 ] && [ "$(st ra hold)" = suspend ]'
srv "sudo /opt/tando/bin/tando-agent release ra" > "$E/release.out" 2>&1; rc=$?; cat "$E/release.out" >&2
ra_up() { [ "$(code ra)" = 200 ]; }
check "R4d release lifts it (rc=$rc): ra serves again" eval '[ "$rc" = 0 ] && t_until 30 ra_up'

# ---- R5. the removed settings -------------------------------------------------------------------
"$R" host setup test ctl_ca="$K/ca.pub" > "$E/ctl-ca.out" 2>&1; r1=$?
"$R" host setup test role=data > "$E/role.out" 2>&1; r2=$?
check "R5a ctl_ca= and role=data are refused with a message (rc=$r1/$r2)" eval \
  '[ "$r1" != 0 ] && grep -q "control plane mode was removed in tando 0.4.0" "$E/ctl-ca.out" &&
   [ "$r2" != 0 ] && grep -q "data nodes were removed in tando 0.4.0" "$E/role.out"'

t_done
