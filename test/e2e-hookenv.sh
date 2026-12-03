#!/bin/bash
# test/e2e-hookenv.sh: the app's environment never reaches a root command of the app's units.
#   HE1  env set, env import and a staged env refuse the names of the shell and the loader
#   HE2  every root command (systemd's "+") of an app's units goes through tando-hook, a static binary
#   HE3  an env file that already holds such names (written before this check existed): the wake,
#        stop, job and shell hooks run, and nothing of the app's runs as root
#   HE4  host setup names the app and the variables (never a value)
# Usage: test/e2e-hookenv.sh   (server: TANDO_TEST_NAME, TANDO_TEST_SSH_PORT, TANDO_TEST_HTTP_PORT)
# bash 3.2 compatible. Takes about 2 minutes.
set -u
. "$(cd "$(dirname "$0")" && pwd -P)/lib.sh"
t_init e2e-hookenv
srv() { "$SSH" "$@" < /dev/null; }
t_server_up --reset || exit 1
t_host_add test
"$R" host setup test public_port="$T_HTTP_PORT" > "$E/setup.out" 2>&1 || { tail -5 "$E/setup.out" >&2; echo "FAIL HE0 host setup"; exit 1; }
AD=/opt/tando/apps/hk
W=$E/w; mkdir -p "$W"; cp -R "$ROOT/examples/hello" "$W/hk"
cd "$W/hk" || exit 1
printf 'app = hk\nidle_stop = 15s\njob.tick = 0 3 1 1 * | true\n' >> tando.conf
"$R" up --yes > "$E/up.out" 2>&1 || { tail -20 "$E/up.out" >&2; echo "FAIL HE0 tando up"; t_done; }

# the app's own file, which its env would have a root process read (it writes only as root)
P=$AD/shared/p.sh
# shellcheck disable=SC2016 # expanded on the server
srv "printf '%s\n' '[ \"\$(id -u)\" = 0 ] && echo \"\$0 \$*\" >> /run/hke-root.log' | sudo -u tando-hk tee $P > /dev/null"
srv 'sudo rm -f /run/hke-root.log /run/hke-ld.*'

# ---- HE1. refused where the env is written ------------------------------------------------------
for kv in "BASH_ENV=$P" "SHELLOPTS=xtrace" "PS4=x" "BASHOPTS=extglob" "GLOBIGNORE=*" \
          "IFS=x" "SERVICE_RESULT=success" "EXIT_STATUS=0"; do
  "$R" env set "$kv" < /dev/null > "$E/he1.out" 2>&1; rc=$?
  check "HE1a env set ${kv%%=*} is refused, with why (rc=$rc)" \
    eval '[ $rc != 0 ] && grep -q "${kv%%=*}.*not allowed in an app.s env" "$E/he1.out"'
done
printf 'FOO=1\nexport BASH_ENV=%s\n' "$P" > "$E/x.env"
"$R" env import "$E/x.env" < /dev/null > "$E/he1b.out" 2>&1; rc=$?
check "HE1b env import with BASH_ENV in the file is refused, nothing set (rc=$rc)" \
  eval '[ $rc != 0 ] && grep -q "BASH_ENV" "$E/he1b.out" && ! srv "sudo grep -q ^FOO= $AD/env"'
# straight to the agent (the server checks, not only the client)
o=$(printf 'SHELLOPTS=xtrace\n' | "$SSH" 'sudo /opt/tando/bin/tando-agent env-set hk' 2>&1)
check "HE1c the agent itself refuses it ($o)" eval 'echo "$o" | grep -q "SHELLOPTS.*not allowed"'
o=$(printf 'BASH_ENV=/tmp/x\n' | "$SSH" 'sudo /opt/tando/bin/tando-agent env-set hk-not-yet' 2>&1)
check "HE1d a staged env (an app not created yet) refuses it ($o)" \
  eval 'echo "$o" | grep -q "BASH_ENV.*not allowed" && ! srv "sudo test -e /opt/tando/staged/hk-not-yet/env"'
"$R" env set NODE_OPTIONS=--no-warnings PYTHONPATH=/x MALLOC_ARENA_MAX=4 ENV=production LD_LIBRARY_PATH=/usr/lib < /dev/null > "$E/he1e.out" 2>&1; rc=$?
check "HE1e NODE_OPTIONS, PYTHONPATH, MALLOC_ARENA_MAX, ENV and LD_LIBRARY_PATH are still an app's to set (rc=$rc)" eval '[ $rc = 0 ]'

# ---- HE2. the units ------------------------------------------------------------------------------
# every line of a unit of hk with "+" or "!" (root, with the unit's env) among its prefixes
plus=$(srv "grep -hE '^Exec[A-Za-z]+=[-@:|+!]*[+!]' /etc/systemd/system/tando-hk.service /etc/systemd/system/tando-hk_job-*.service")
echo "$plus" | sed 's/^/  /' >&2
check "HE2a the app's units have root commands (wake, stop, job)" eval '[ "$(echo "$plus" | grep -c .)" -ge 6 ]'
check "HE2b each of them is /opt/tando/bin/tando-hook" \
  eval '! echo "$plus" | grep -vqE "^Exec[A-Za-z]+=[-@:|+!]*[+!]/opt/tando/bin/tando-hook "'
check "HE2c tando-hook is a static binary (the loader never runs in it)" \
  eval 'srv "ldd /opt/tando/bin/tando-hook 2>&1" | grep -q "not a dynamic executable"'

# ---- HE3. an env file from before: the hooks run, nothing of the app's as root -------------------
# (written as an older agent would have: the names in the file, the app restarted on it)
# lint: allow RL03 text for the app's env file, never sourced here
printf '%s\n' "BASH_ENV=\"$P\"" 'SHELLOPTS="xtrace"' "PS4=\"\\\$(. $P)\"" 'LD_DEBUG="files"' 'LD_DEBUG_OUTPUT="/run/hke-ld"' > "$E/old.env"
"$SSH" "sudo tee -a $AD/env > /dev/null" < "$E/old.env"
srv 'sudo systemctl restart tando-hk' > /dev/null 2>&1
code() { curl -s -o /dev/null -w '%{http_code}' --max-time 30 "$(t_url hk)"; }
c0=$(code)
# shellcheck disable=SC2016 # expanded on the server
penv() { srv 'sudo cat /proc/$(systemctl show -P MainPID tando-hk)/environ' | tr '\0' '\n'; }
check "HE3p the app runs with them: its process has BASH_ENV and LD_DEBUG_OUTPUT ($c0)" \
  eval '[ "$c0" = 200 ] && penv | grep -qx "BASH_ENV=$P" && penv | grep -q "^LD_DEBUG_OUTPUT="'
# wake: stopped, then a request starts it (wake-admit, the mark), a stop (the mark, idle-stopped)
srv 'sudo systemctl stop tando-hk'
c1=$(code)
up_mark() { srv 'test -e /run/tando-wake/hk.up'; }
t_until 20 up_mark
srv 'sudo systemctl stop tando-hk'
gone_mark() { ! srv 'test -e /run/tando-wake/hk.up'; }
t_until 20 gone_mark
check "HE3a the app woke on a request with that env ($c1), its mark came and went" eval '[ "$c1" = 200 ] && gone_mark'
# a job run (job-due, job-begin, job-end)
# (the job itself may fail: the loader's output is in its own; job-begin and job-end record it)
"$R" jobs run tick < /dev/null > "$E/job.out" 2>&1
check "HE3b a job ran with that env: its run is in the history" eval 'grep -q "^job tick: " "$E/job.out" && srv "sudo test -s $AD/jobhist/tick"'
# tando ssh (its credential file removed as root when it ends)
"$R" ssh hk -- true < /dev/null > "$E/ssh.out" 2>&1; rc=$?
shell_gone() { ! srv 'sudo ls /run/tando/shell/ 2> /dev/null' | grep -q '^hk\.'; }
check "HE3c tando ssh -- true ran with that env (rc=$rc), its stored command removed (shell-done)" \
  eval '[ $rc = 0 ] && t_until 10 shell_gone'
srv 'sudo cat /run/hke-root.log 2> /dev/null; sudo ls -l /run/ | grep hke-' | sed 's/^/  root: /' >&2
check "HE3d nothing ran the app's file as root (BASH_ENV, SHELLOPTS and PS4)" eval '! srv "sudo test -e /run/hke-root.log"'
check "HE3e no root process of the app's units took the loader's settings (LD_DEBUG_OUTPUT)" \
  eval '! srv "ls /run/hke-ld.* > /dev/null 2>&1"'

# ---- HE4. host setup names them --------------------------------------------------------------------
"$R" host setup test public_port="$T_HTTP_PORT" > "$E/setup2.out" 2>&1; rc=$?
grep -i 'hk' "$E/setup2.out" | sed 's/^/  /' >&2
check "HE4a host setup warns: app hk, the names (rc=$rc)" \
  eval '[ $rc = 0 ] && grep -q "hk.*BASH_ENV" "$E/setup2.out" && grep -q "SHELLOPTS" "$E/setup2.out" &&
        ! grep -q "LD_DEBUG\|LD_LIBRARY_PATH" "$E/setup2.out"'
check "HE4b never a value" eval '! grep -q "$P\|xtrace\|/run/hke-ld" "$E/setup2.out"'

# ---- HE5. a unit written by an agent from before (or an older one since) ---------------------------
"$R" doctor test > "$E/doc1.out" 2>&1
check "HE5a tando doctor: every root command of the app's units starts tando-hook" grep -q "root hooks.*root commands all start tando-hook" "$E/doc1.out"
srv "sudo sed -i 's#^ExecCondition=+/opt/tando/bin/tando-hook wake-admit hk#ExecCondition=+/opt/tando/bin/tando-agent wake-admit hk#' /etc/systemd/system/tando-hk.service"
"$R" doctor test > "$E/doc2.out" 2>&1
grep 'root hooks' "$E/doc2.out" | sed 's/^/  /' >&2
check "HE5b tando doctor fails on a unit with an old root command, names it and says what fixes it" \
  eval 'tr -d "│\n" < "$E/doc2.out" | tr -s " " | grep -q "root hooks: 1 unit(s) run a root command with the app.s env (tando-hk.service): tando host setup test rewrites them"'
"$R" host setup test public_port="$T_HTTP_PORT" > "$E/setup3.out" 2>&1; rc=$?
check "HE5c host setup rewrites it (rc=$rc): the unit starts tando-hook again, no warning left" \
  eval '[ $rc = 0 ] && srv "grep -q ^ExecCondition=+/opt/tando/bin/tando-hook /etc/systemd/system/tando-hk.service" &&
        ! grep -q "units still run" "$E/setup3.out"'

srv "sudo sed -i '/^BASH_ENV=\|^SHELLOPTS=\|^PS4=\|^LD_DEBUG/d' $AD/env; sudo rm -f /run/hke-root.log /run/hke-ld.*"
t_done
