#!/bin/bash
# test/core-unit.sh: unit checks of the deploy engine's own logic that need no server: functions
# of server/tando-agent (taken out of the file with sed, as test/ui-test.sh does) and of the
# client (lib/*.sh) on stubs in a temp directory. Run by test/ui-test.sh (and on its own);
# bash 3.2 compatible.
#
#   test/core-unit.sh [tando-root]     (default: this checkout)
#
# One line per failed check; the last line is "core-unit: <n> checks, <m> failed".
set -u
here=$(cd "$(dirname "$0")/.." && pwd -P)
ROOT=${1:-$here}
T=$(mktemp -d "${TMPDIR:-/tmp}/core-unit.XXXXXX") || exit 2
trap 'rm -rf "$T"' EXIT
n=0 nf=0
check() { # text command...
  local t=$1; shift
  n=$((n + 1))
  "$@" > /dev/null 2>&1 || { nf=$((nf + 1)); echo "FAIL core-unit: $t"; }
}
# needs <program> text command...: check, or a SKIP line where the program is missing (a client
# without git has no --ref deploys; debian:stable-slim in test/portability.sh has no git and no ps)
needs() {
  local p=$1; shift
  if command -v "$p" > /dev/null 2>&1; then check "$@"; else echo "SKIP core-unit: $1 (no $p here)"; fi
}
# agent_fn names...: the definitions of those functions of the agent, for eval
agent_fn() {
  local f s=""
  for f; do s="$s/^$f() {/,/^}/p;"; done
  sed -n "$s" "$ROOT/server/tando-agent"
}
# fn_in file names...: those functions of a shell file. A function whose "{" ends its first line
# (or a comment follows it) runs to the next line that starts with "}"; a one-line function is
# that line alone (agent_fn's range from a one-liner runs on into the functions after it)
fn_in() {
  local file=$1
  shift
  awk -v names=" $* " '
    on { print; if ($0 ~ /^}/) on = 0; next }
    /^[A-Za-z_][A-Za-z0-9_]*\(\) \{/ {
      n = $0; sub(/\(\).*/, "", n)
      if (index(names, " " n " ") == 0) next
      print
      rest = $0; sub(/^[^{]*\{[ \t]*/, "", rest)
      if (rest == "" || rest ~ /^#/) on = 1
    }' "$file"
}

# ---- U1 port_pick: a new app's port and its own pre-flight port (from a range of its own, kept
# as preflight_port) are no other app's port or pre-flight port (preflight_port, or port + 100 for
# an app made before it), and nothing listens on them. A stopped app listens on neither, so `ss`
# alone does not see them (a range widened past 100 ports gave an app another app's pre-flight
# port: that app's every deploy failed "pre-flight port in use", and the loopback rules let its user
# reach the new app). (Before the pre-flight range, the new app's own pre-flight port was its port
# + 100: U1d, U1f and U1h check the same rules for the port from the pre-flight range.)
# (ss: a stub; $T/listen holds the ports something listens on)
pp() { # lo hi plo phi app-ports... -> "port preflight" as port_pick picks them (empty when none)
  local lo=$1 hi=$2 plo=$3 phi=$4 a i=0
  shift 4
  rm -rf "${T:?}/apps"; mkdir -p "$T/apps"
  for a; do
    i=$((i + 1)); mkdir -p "$T/apps/a$i"
    case $a in
      *+*) printf 'port=%s\npreflight_port=%s\n' "${a%+*}" "${a#*+}" > "$T/apps/a$i/app.conf";;
      *) printf 'port=%s\n' "$a" > "$T/apps/a$i/app.conf";;
    esac
  done
  # shellcheck disable=SC2016
  R=$T "$BASH" -c 'eval "$1"
    ss() { local p; for p in $(cat "$R/listen" 2> /dev/null); do echo "LISTEN 0 4096 127.0.0.1:$p 0.0.0.0:*"; done; }
    port_pick "$2" "$3" "$4" "$5"' _ "$(agent_fn ports_used port_pick)" "$lo" "$hi" "$plo" "$phi"
}
eq() { [ "$1" = "$2" ] || { echo "got [$1], want [$2]" >&2; return 1; }; }
: > "$T/listen"
check "U1a first free port of each range" eq "$(pp 4100 4199 14100 14199)" "4100 14100"
check "U1b a taken port is skipped" eq "$(pp 4100 4199 14100 14199 4100 4101)" "4102 14100"
# 4100..4199 taken (apps from before: pre-flight port + 100), the range widened to 4399
check "U1c not another app's pre-flight port (port + 100)" eq "$(pp 4100 4399 14100 14199 $(seq 4100 4199))" "4300 14100"
check "U1d its pre-flight port is not another app's pre-flight port" eq "$(pp 4100 4199 14100 14199 4100+14100)" "4101 14101"
check "U1e not an adopted app's preflight_port" eq "$(pp 4100 4199 14100 14199 9000+4100)" "4101 14100"
check "U1f its pre-flight port is not another app's port" eq "$(pp 4100 4199 14100 14199 14100)" "4100 14101"
echo 4100 > "$T/listen"
check "U1g a port something listens on is skipped" eq "$(pp 4100 4199 14100 14199)" "4101 14100"
echo 14100 > "$T/listen"
check "U1h a pre-flight port something listens on is skipped" eq "$(pp 4100 4199 14100 14199)" "4100 14101"
: > "$T/listen"
check "U1i none free: fails" eq "$(pp 4100 4100 14100 14199 4100 || echo none)" none
check "U1j no pre-flight port free: fails" eq "$(pp 4100 4199 14100 14100 9000+14100 || echo none)" none
check "U1k never Caddy's admin port or PostgreSQL's" eq "$(pp 5432 5433 2019 2020)" "5433 2020"
# port_ranges_ok: what host setup takes (port_min/port_max, preflight_min/preflight_max)
pr() { # lo hi plo phi -> ok, or why not
  # shellcheck disable=SC2016
  "$BASH" -c 'eval "$1"; PR_LO=$2 PR_HI=$3 PF_LO=$4 PF_HI=$5; if port_ranges_ok; then echo ok; else echo "$PR_WHY"; fi' _ "$(agent_fn port_ranges_ok)" "$@"
}
check "U1l the default ranges are taken" eq "$(pr 4100 4999 14100 14999)" ok
check "U1m overlapping ranges are refused" eval 'pr 4100 4999 4900 5899 | grep -q overlap'
check "U1n a range with PostgreSQL's port is refused" eval 'pr 4100 4999 5100 5999 | grep -q 5432'
check "U1o a pre-flight range smaller than the app range is refused" eval 'pr 4100 4999 14100 14199 | grep -q "at least as many"'

# ---- U1h ref_stage_times (lib/deploy.sh): a --ref deploy's staged files all get the commit's time,
# whatever the checkout's: two checkouts of one commit stage to the same times
rm -rf "${T:?}/rt"; mkdir -p "$T/rt/w"
git -C "$T/rt/w" init -q 2> /dev/null && : > "$T/rt/w/f" &&
  git -C "$T/rt/w" add f && GIT_COMMITTER_DATE="2020-01-02T03:04:05Z" GIT_AUTHOR_DATE="2020-01-02T03:04:05Z" \
  git -C "$T/rt/w" -c user.name=t -c user.email=t@example.invalid commit -q -m c
rt() { # a fresh stage with a file of today's time: its time after ref_stage_times, as an epoch
  mkdir -p "$T/rt/s/d"; : > "$T/rt/s/d/x"; ln -sf x "$T/rt/s/d/l"
  "$BASH" -c '. "$1/lib/common.sh"; . "$1/lib/deploy.sh"; REF_D=$2; REF_SHA=$(git -C $2/w rev-parse HEAD); STAGE=$2/s
    ref_stage_times
    cd "$STAGE" && for f in d d/x; do e=$(stat -c %Y $f 2> /dev/null || stat -f %m $f); TZ=UTC date -r "$e" +%Y%m%d%H%M%S 2> /dev/null || TZ=UTC date -d "@$e" +%Y%m%d%H%M%S; done' tando-u1h "$ROOT" "$T/rt" 2> /dev/null
}
needs git "U1h staged files and directories get the commit's time (2020-01-02 03:04:05), not now" \
  eq "$(rt | tr '\n' ' ')" "20200102030405 20200102030405 "

# ---- U2 dir_lock (lib/deploy.sh): one deploy at a time from a project directory. A lock left by
# a deploy that died (its pid is gone) is taken over by one of two deploys that find it at once,
# never by both: the second one must not move away the lock the first has just taken.
# (kill: a stub that answers "gone" for the dead pid after DELAY seconds, so the two checks of
# that pid overlap; each deploy holds the lock 1.5 s and says when it has it)
dl() { # delay: one deploy from $T/proj
  # shellcheck disable=SC2016
  (cd "$T/proj" && DELAY=$1 "$BASH" -c '. "$1/lib/common.sh"; . "$1/lib/deploy.sh"
    kill() { if [ "$1" = -0 ] && [ "$2" = 999999 ]; then sleep "$DELAY"; return 1; fi; command kill "$@"; }
    dir_lock; echo "in $(date +%s)"; sleep 1.5; echo "out $(date +%s)"' tando-u2 "$ROOT")
}
rm -rf "${T:?}/proj"; mkdir -p "$T/proj/.tando/deploy.lock"; echo 999999 > "$T/proj/.tando/deploy.lock/pid"
dl 0.3 > "$T/dl1" 2>&1 & p1=$!
dl 0.6 > "$T/dl2" 2>&1 & p2=$!
wait $p1; wait $p2
both() { # the two deploys never held the lock at once (the second one waited, or was refused)
  local a1 b1 a2 b2
  a1=$(sed -n 's/^in //p' "$T/dl1"); b1=$(sed -n 's/^out //p' "$T/dl1")
  a2=$(sed -n 's/^in //p' "$T/dl2"); b2=$(sed -n 's/^out //p' "$T/dl2")
  cat "$T/dl1" "$T/dl2"
  [ -z "$a1" ] || [ -z "$a2" ] || [ "$a2" -ge "$b1" ] || [ "$a1" -ge "$b2" ]
}
check "U2a a stale deploy lock is taken over by one of two deploys, not by both" both
check "U2b ... and one of them has it" grep -q '^in ' "$T/dl1" "$T/dl2"

# ---- U3 act_follow (lib/deploy.sh): the laptop slept (or the CI runner stalled) while the
# server activated the release. On waking, the client asks for the result before it gives up on
# its deadline: a deploy that went live (or failed) is reported as such, not as "has not finished".
# (now: a stub; the first deploy-status says running and the clock then jumps a day ahead, the
# next one says ok)
af() { # [stuck] -> act_follow's output and status (stuck: deploy-status never says more than running)
  rm -rf "${T:?}/af"; mkdir -p "$T/af"
  [ -z "${1:-}" ] || : > "$T/af/stuck"
  # shellcheck disable=SC2016
  TMPD=$T/af "$BASH" -c '. "$1/lib/common.sh"; . "$1/lib/deploy.sh"
    now() { if [ -f "$TMPD/woke" ]; then echo 90000; else echo 1000; fi; }
    agent_raw() { if [ -f "$TMPD/woke" ] && [ ! -f "$TMPD/stuck" ]; then printf "phase=done\nresult=ok\n"; else : > "$TMPD/woke"; printf "phase=copy\nresult=running\n"; fi; }
    show_phases() { :; }; ui_box_close() { :; }; ui_dur() { echo "$1"; }
    APP=a HOST=h C_release="" C_timeout="" C_soak=""
    act_follow 20260101-000000 1000; echo "rc=$? result=$K_result"' _ "$ROOT" 2>&1
}
check "U3a after a long sleep the deploy's result is read before the deadline gives up" eq "$(af | tail -1)" "rc=0 result=ok"
check "U3b an activation that never ends is still given up at the deadline" eval 'af stuck | grep -q "has not finished"'

# ---- U4 the hold window of a restart takes Caddy's lock shared: restarts of different apps run
# beside each other (each window only keeps Caddy reloads out); a site change takes it exclusive
# (flock: a stub that records its options)
hw() { # function -> the flock options it used
  # shellcheck disable=SC2016
  R=$T "$BASH" -c 'eval "$1"; flock() { echo "$*" >> "$R/flock"; }; chmod() { :; }; '"$1"' 2> /dev/null; cat "$R/flock"' _ \
    "$(agent_fn hold_window_start caddy_try_lock)"
  rm -f "$T/flock"
}
check "U4a a restart's hold window locks shared" eval 'hw hold_window_start | grep -q -- "-s "'
check "U4b a site change locks exclusive" eval '! hw caddy_try_lock | grep -q -- "-s"'

# ---- U5 a job's start and end, and a failed release command's last lines, read only the app's
# journal namespace (and the main journal), never every app's (--namespace='*' opened every
# namespace's files: O(apps) per job run, O(apps squared) when every hourly job starts at :00)
# shellcheck disable=SC2016
jq_ns=$("$BASH" -c 'eval "$1"; jns() { echo "--namespace=+tando-$A"; }; A=a1; job_jq u.service; echo "${JQ[*]}"' _ "$(agent_fn job_jq)")
check "U5a a job's journal query is its app's namespace" eq "$(printf '%s\n' "$jq_ns" | grep -o -- '--namespace=[^ ]*')" "--namespace=+tando-a1"
# shellcheck disable=SC2016
jq_ns=$("$BASH" -c 'eval "$1"; jns() { :; }; A=a1; job_jq u.service; echo "${JQ[*]}"' _ "$(agent_fn job_jq)")
check "U5b an app without its own namespace: the main journal" eval '! printf "%s\n" "$jq_ns" | grep -q -- --namespace'
check "U5c no journal query of the agent opens every namespace" eval '! grep -n -- "--namespace=.\*" "$ROOT/server/tando-agent" | grep -v "^[0-9]*:#"'

# ---- U6 daemon-reload only when a unit file changed, and in host setup once for all apps
# (journal_dir reloaded systemd on every call: with 100 apps, host setup reloaded it 100 times and
# every reload re-reads every unit). Paths under /etc are moved into $T; systemctl, id and
# systemd-tmpfiles are stubs; $T/calls lists the systemctl calls.
jd() { # [DR_FLAG]: one journal_dir; prints the number of daemon-reloads
  : > "$T/calls"
  # shellcheck disable=SC2016
  R=$T DRF=${1:-} "$BASH" -c 'eval "$1"; systemctl() { echo "$*" >> "$R/calls"; }; id() { echo grp; }
    systemd-tmpfiles() { :; }; A=a1 AU=tando-a1; DR_FLAG=$DRF; journal_dir' _ \
    "$(agent_fn journal_dir write_if_changed dreload | sed "s#/etc/#$T/etc/#g")"
  grep -c daemon-reload "$T/calls"
}
rm -rf "${T:?}/etc"; mkdir -p "$T/etc/tmpfiles.d" "$T/etc/systemd/system"
check "U6a a new journal drop-in: one daemon-reload" eq "$(jd)" 1
check "U6b nothing changed: no daemon-reload" eq "$(jd)" 0
rm -rf "${T:?}/etc/systemd/system"; mkdir -p "$T/etc/systemd/system"; rm -f "$T/drf"
check "U6c in host setup's loop: none, only noted" eq "$(jd "$T/drf")" 0
check "U6d ... in the flag file setup reloads once for" test -f "$T/drf"
check "U6e host setup reloads systemd once, after the loop (not per app)" eval \
  'sed -n "/^cmd_setup() {/,/^}/p" "$ROOT/server/tando-agent" | grep -n "daemon-reload" | grep -q "drf"'

# ---- U7 host setup's sites: staged (<app>.caddy.new) by every app, then one validation and one
# reload for all; a refused config puts every file back. (caddy, systemctl: stubs; $T/calls)
cis() { # fail|ok -> the calls; the site files after it in $T/after
  : > "$T/calls"
  # shellcheck disable=SC2016
  R=$T FAILV=$1 "$BASH" -c 'eval "$1"; caddy() { echo "caddy $1" >> "$R/calls"; [ "$1" != validate ] || [ "$FAILV" != fail ] || { echo "Error: bad"; return 1; }; }
    systemctl() { echo "systemctl $*" >> "$R/calls"; }; flock() { :; }; chmod() { :; }; sync() { :; }; ss() { :; }; journalctl() { :; }; now() { date +%s; }
    caddy_install_staged; echo "rc=$? n=$WC_N why=$WC_WHY" >> "$R/calls"' _ \
    "$(agent_fn caddy_install_staged caddy_try_lock caddy_binds caddy_reload caddy_unload | sed "s#/etc/#$T/etc/#g")"
  cat "$T/etc/caddy/tando/"* > "$T/after" 2> /dev/null
}
rm -rf "${T:?}/etc/caddy"; mkdir -p "$T/etc/caddy/tando"
for i in 1 2 3; do echo "old$i" > "$T/etc/caddy/tando/a$i.caddy"; echo "new$i" > "$T/etc/caddy/tando/a$i.caddy.new"; done
cis ok
check "U7a three staged sites: one validation" eq "$(grep -c '^caddy validate' "$T/calls")" 1
check "U7b ... and one reload" eq "$(grep -c '^systemctl reload caddy' "$T/calls")" 1
check "U7c ... and all three are in place" eq "$(sort "$T/after" | tr '\n' ' ')" "new1 new2 new3 "
for i in 1 2 3; do echo "newer$i" > "$T/etc/caddy/tando/a$i.caddy.new"; done
cis fail
check "U7d Caddy refuses: no reload" eq "$(grep -c '^systemctl reload caddy' "$T/calls")" 0
check "U7e ... and every file is back as it was" eq "$(sort "$T/after" | tr '\n' ' ')" "new1 new2 new3 "
cis ok
check "U7f nothing staged: no validation, no reload" eq "$(grep -c 'validate\|reload' "$T/calls")" 0

# ---- U8 new_uid: app users and groups get ids from tando's band (uid_min-uid_max, default
# 30000-39999), not from 200-999 (used up after about 250 apps over a host's life); passwd and
# group are read once (getent per id forked 2 x 800 times); a retired id is used again only when
# the band has no other, the oldest first. (getent: a stub over $T/passwd, $T/group, $T/nss)
nu() { # [uid_min uid_max] -> the id new_uid picks, or "none"
  # shellcheck disable=SC2016
  R=$T LO=${1:-} HI=${2:-} "$BASH" -c 'eval "$1"; die() { echo none; exit 1; }
    getent() { if [ $# = 1 ]; then cat "$R/$1"; echo "$1" >> "$R/calls"; else grep -qx "$2" "$R/nss"; fi; }
    H_uid_min=$LO H_uid_max=$HI
    UID_MIN=30000 UID_MAX=39999
    new_uid' _ "$(agent_fn new_uid | sed 's/\${H\[uid_min\]:-/${H_uid_min:-/; s/\${H\[uid_max\]:-/${H_uid_max:-/')"
}
printf 'root:x:0:0::/:/bin/sh\ntando-x:x:30000:30000::/:/usr/sbin/nologin\n' > "$T/passwd"
printf 'root:x:0:\ng:x:30001:\n' > "$T/group"; echo 30002 > "$T/nss"; printf '999\n30003\n' > "$T/retired-uids"
: > "$T/calls"
check "U8a from the band: not a user's, group's, NSS's or retired id" eq "$(nu)" 30004
check "U8b passwd and group are read once each" eq "$(sort "$T/calls" | tr '\n' ' ')" "group passwd "
printf '30003\n30005\n30004\n' > "$T/retired-uids"
check "U8c only retired ones left: the oldest is used again" eq "$(nu 30003 30005)" 30003
printf 'root:x:0:\ng:x:30001:\nh:x:30003:\n' > "$T/group"
check "U8d none at all: fails" eq "$(nu 30003 30003)" none

# ---- U9 admission: a deploy that raises an app's memory caps is refused when every app's caps
# together would be over RAM x mem_overcommit (1.5); caps that do not grow always pass (a host
# that is over already still deploys); --force skips the check in configure. priority = high|low
# sets the OOM score. (/proc/meminfo: $T/meminfo; apps in $T/apps)
ma() { # this-app-MB [ram-MB] -> ok, or the reason
  echo "MemTotal: $((${2:-1000} * 1024)) kB" > "$T/meminfo"
  # shellcheck disable=SC2016
  R=$T D=$T/apps/a1 "$BASH" -c 'eval "$1"; MEM_OVERCOMMIT=1.5; A=a1; if mem_admit "$2"; then echo ok; else echo "$ADMIT_WHY"; fi' _ \
    "$(agent_fn mem_caps_mb mem_admit | sed "s#/proc/meminfo#$T/meminfo#g")" "$1"
}
rm -rf "${T:?}/apps"; mkdir -p "$T/apps/a1" "$T/apps/a2" "$T/apps/a3"
printf 'memory=256M\n' > "$T/apps/a1/app.conf"
printf 'memory=1G\nworker.q=x\nworker.r=y\nworker.r.memory=128M\n' > "$T/apps/a2/app.conf"   # 1024 + 1024 + 128
printf 'port=1\n' > "$T/apps/a3/app.conf"                                                 # 256 (the default)
check "U9a caps: memory, each worker's (or the app's), 256M by default" eq \
  "$("$BASH" -c 'eval "$1"; mem_caps_mb "$2"/apps/a*/app.conf' _ "$(agent_fn mem_caps_mb)" "$T" | sed "s#$T/apps/##; s#/app.conf##" | tr '\n' ' ')" "a1 256 a2 2176 a3 256 "
check "U9b within RAM x 1.5: taken" eq "$(ma 512 2000)" ok
check "U9c over it: refused, and says how much" eval 'ma 1024 2000 | grep -q "3456 MB with a1 at 1024 MB, over 3000 MB"'
check "U9d not raised (the host is over already): taken" eq "$(ma 256 500)" ok
check "U9e configure refuses unless --force" eval 'sed -n "/^cmd_configure() {/,/^}/p" "$ROOT/server/tando-agent" | grep -q "((!force)) && ! mem_admit"'
# U9h-j: an app with idle_stop is stopped most of the time: admission counts its web process at
# 2 MB plus 20% of its cap (idle_awake), its workers whole; static and container apps, and
# idle_stop = off, as before. 8 such apps of 256M and this one fit in 1000 MB x 1.5 (2304 MB of
# full caps were refused)
rm -rf "${T:?}/apps"; mkdir -p "$T/apps/a1"
for i in 2 3 4 5 6 7 8 9; do mkdir -p "$T/apps/a$i"; printf 'memory=256M\nidle_stop=6h\n' > "$T/apps/a$i/app.conf"; done
printf 'memory=128M\n' > "$T/apps/a1/app.conf"   # (raised to 256M below)
mkdir -p "$T/x"
printf 'memory=100M\nidle_stop=10m\nworker.q=x\n' > "$T/x/w.conf"          # 2 + 20 + 100
printf 'memory=100M\nidle_stop=off\n' > "$T/x/off.conf"                   # 100
printf 'memory=100M\nidle_stop=6h\nrecipe=container\n' > "$T/x/ct.conf"   # 100
mc() { "$BASH" -c 'eval "$1"; shift; mem_caps_mb "$@"' _ "$(agent_fn mem_caps_mb)" "$@" | sed "s#$T/x/##" | tr '\n' ' '; }
check "U9h admission counts an idle_stop app's web at 2 MB + 20% of its cap, its workers whole" eq \
  "$(mc -a "$T/x/w.conf" "$T/x/off.conf" "$T/x/ct.conf")" "w.conf 122 off.conf 100 ct.conf 100 "
check "U9i without -a (MemoryLow of high-priority apps): the whole caps" eq "$(mc "$T/x/w.conf")" "w.conf 200 "
check "U9j 8 idle_stop apps of 256M and one raised to 256M fit in 1000 MB RAM x 1.5" eq "$(ma 256 1000)" ok
# shellcheck disable=SC2016
oa() { "$BASH" -c 'eval "$1"; C_priority=$2; oom_adj' _ "$(agent_fn oom_adj | sed 's/\${C\[priority\]:-}/${C_priority:-}/')" "$1"; }
check "U9f priority: high 100, default 500, low 900" eq "$(oa high) $(oa '') $(oa low)" "100 500 900"
# write_slice: the app's slice file is written whatever its priority (a priority that was not
# high once ended the write as failed: no slice, the app's units in a slice without limits)
ws() { # priority -> the slice file's MemoryMax and MemoryLow lines
  rm -rf "${T:?}/etc"; mkdir -p "$T/etc/systemd/system"
  # shellcheck disable=SC2016
  # (bash 3.2 has no associative arrays: C[key] is C_key, and no workers)
  "$BASH" -c 'eval "$1"; C_memory=128M C_priority=$2; A=a1; write_slice; echo "rc=$?"' _ \
    "$(agent_fn write_slice size_mb write_if_changed app_slice prof_get mem_cap | sed -e "s#/etc/#$T/etc/#g" \
      -e 's/\${C\[\([a-z]*\)\]:-/${C_\1:-/g' -e 's/" \${!C\[\*\]}"/" "/')" "$1"
  grep -h '^Memory' "$T/etc/systemd/system/tando-a1.slice" 2> /dev/null | tr '\n' ' '
}
check "U9g write_slice: written for every priority (normal, low, high with MemoryLow)" eq \
  "$(ws '' | tr '\n' ' ')/$(ws low | tr '\n' ' ')/$(ws high | tr '\n' ' ')" \
  "rc=0 MemoryMax=384M /rc=0 MemoryMax=384M /rc=0 MemoryMax=384M MemoryLow=128M "

# ---- U10 jobs: the default spread is a sixth of the job's period, at most 10 minutes (100 apps'
# hourly jobs started within 15 s), each timer at a fixed offset; at most job_slots runs at once
# host-wide (job-begin waits for a slot, job-end gives it back). (systemd-analyze, date: stubs; a
# time is "@<epoch>")
sf() { # first-epoch second-epoch -> the spread
  # shellcheck disable=SC2016
  "$BASH" -c 'eval "$1"; JOB_SPREAD=15 JOB_SPREAD_MAX=600
    systemd-analyze() { printf "  Next elapse: x\n     (in UTC): @%s\n     Iter. #2: x\n     (in UTC): @%s\n" "$A1" "$A2"; }
    date() { local x=$2; echo "${x#@}"; }
    job_spread_for "*:00"' _ "$(agent_fn job_spread_for)"
}
check "U10a hourly: 10 minutes" eq "$(A1=3600 A2=7200 sf)" 600
check "U10b every 15 minutes: 150 s" eq "$(A1=900 A2=1800 sf)" 150
check "U10c daily: still at most 10 minutes" eq "$(A1=86400 A2=172800 sf)" 600
# shellcheck disable=SC2016
check "U10i a server in UTC (no \"(in UTC)\" lines): the same" eq "$("$BASH" -c 'eval "$1"; JOB_SPREAD=15 JOB_SPREAD_MAX=600
    systemd-analyze() { printf "  Next elapse: @900\n     From now: x\n     Iter. #2: @1800\n"; }
    date() { local x=$2; echo "${x#@}"; }; job_spread_for "*:0/15"' _ "$(agent_fn job_spread_for)")" 150
# shellcheck disable=SC2016
check "U10j ... and systemd 259's \"Iteration #2:\"" eq "$("$BASH" -c 'eval "$1"; JOB_SPREAD=15 JOB_SPREAD_MAX=600
    systemd-analyze() { printf "    Next elapse: @900\n       From now: x\n   Iteration #2: @1800\n"; }
    date() { local x=$2; echo "${x#@}"; }; job_spread_for "*:0/15"' _ "$(agent_fn job_spread_for)")" 150
check "U10d timers get a fixed offset (FixedRandomDelay)" grep -q "RandomizedDelaySec=%s.nFixedRandomDelay=yes" "$ROOT/server/tando-agent"
js() { # function args... (slots: $T/jobslots; units in $T/busy run)
  # shellcheck disable=SC2016
  R=$T "$BASH" -c 'eval "$1"; shift; job_busy() { grep -qx "$1" "$R/busy"; }; now() { date +%s; }; JS=2; "$@"' _ \
    "$(agent_fn job_slots job_slot_take job_slot_give | sed 's/\${H\[job_slots\]:-}/${JS:-}/')" "$@"
}
rm -rf "${T:?}/jobslots"; printf 'a.service\nb.service\n' > "$T/busy"
js job_slot_take a.service; js job_slot_take b.service
js job_slot_take c.service > /dev/null 2>&1 & jp=$!
sleep 2   # (proves c waits: both slots are held by runs going on)
check "U10e a third run waits while both slots are held" kill -0 "$jp"
js job_slot_give a.service
t_wait() { local i=0; while kill -0 "$jp" 2> /dev/null && [ $i -lt 50 ]; do sleep 0.1; i=$((i + 1)); done; ! kill -0 "$jp" 2> /dev/null; }
check "U10f ... and gets the slot a run gave back" t_wait
check "U10g ... which now names it" eval 'cat "$T"/jobslots/*/unit | grep -qx c.service'
printf 'c.service\n' > "$T/busy"   # b's run ended without its job-end
check "U10h a slot whose run is over is taken over" eval 'js job_slot_take d.service && grep -qx d.service "$T/jobslots/2/unit"'
kill "$jp" 2> /dev/null

# ---- U11 backups: one host queue (tando-backups.timer at the start of backup_window) instead of a
# timer per app that all fired at midnight; an app keeps only its backup unit, and its timer of
# before goes (host setup does it for every app). (systemctl: a stub; /etc and /var in $T)
sb() { # backup-setting -> what is left of the app's backup units, and the systemctl calls
  : > "$T/calls"
  # shellcheck disable=SC2016
  R=$T BK=$1 "$BASH" -c 'eval "$1"; systemctl() { echo "$*" >> "$R/calls"; }; A=a1 AGENT=/x/tando-agent; C_backup=$BK; sync_backup_timer
    ls "$R/etc/systemd/system" | grep backup | tr "\n" " "' _ \
    "$(agent_fn sync_backup_timer write_if_changed dreload | sed "s#/etc/#$T/etc/#g; s#/var/lib/#$T/var/lib/#g; s/\${C\[backup\]:-off}/\${C_backup:-off}/")"
}
rm -rf "${T:?}/etc"; mkdir -p "$T/etc/systemd/system" "$T/var/lib/systemd/timers"
printf '[Timer]\nOnCalendar=daily\n' > "$T/etc/systemd/system/tando-a1-backup.timer"; : > "$T/var/lib/systemd/timers/stamp-tando-a1-backup.timer"
check "U11a an app's timer of before goes, its backup unit stays" eq "$(sb daily)" "tando-a1-backup.service "
check "U11b ... disabled first, and its stamp is gone" eval 'grep -q "disable -q --now tando-a1-backup.timer" "$T/calls" && [ ! -e "$T/var/lib/systemd/timers/stamp-tando-a1-backup.timer" ]'
check "U11c again: nothing changes, no daemon-reload" eval '[ "$(sb daily)" = "tando-a1-backup.service " ] && ! grep -q daemon-reload "$T/calls"'
check "U11d backup off: the unit goes" eq "$(sb off)" ""
check "U11e host setup moves every app to the queue and installs it" eval \
  'sed -n "/^cmd_setup() {/,/^}/p" "$ROOT/server/tando-agent" | grep -q "journal_dir; sync_backup_timer" &&
   sed -n "/^cmd_setup() {/,/^}/p" "$ROOT/server/tando-agent" | grep -q "backup_sched_install"'
# shellcheck disable=SC2016,SC2034  # (bo is read in the eval below)
bo=$("$BASH" -c 'eval "$1"; backup_order zeta alpha mid' _ "$(agent_fn backup_order)" | tr '\n' ' ')
check "U11f the queue's order: a hash of the name, the same each night (not the alphabet)" eval \
  '[ "$bo" != "alpha mid zeta " ] && [ "$(echo $bo | tr " " "\n" | sort | tr "\n" " ")" = "alpha mid zeta " ]'
bw() { "$BASH" -c 'eval "$1"; BACKUP_WINDOW=01:00-05:00; H_w=$2; backup_window' _ "$(agent_fn backup_window | sed 's/\${H\[backup_window\]:-/${H_w:-/')" "$1"; }
check "U11g backup_window: 01:00-05:00 by default, a bad one is the default" eq "$(bw '') / $(bw 22:30-03:00) / $(bw 25:00-1)" "01:00 05:00 / 22:30 03:00 / 01:00 05:00"

# U11h-m backup_interval (host.conf): daily by default (no timer); else tando-backups-interval.timer
# with OnBootSec and OnUnitActiveSec of that span, the service running backup-interval
bi() { # backup_interval value -> what the install leaves (units, systemctl calls in $T/calls)
  : > "$T/calls"
  # shellcheck disable=SC2016
  R=$T H_bi=$1 "$BASH" -c 'eval "$1"; systemctl() { echo "$*" >> "$R/calls"; }; AGENT=/x/tando-agent
    backup_interval_install; ls "$R/etc/systemd/system" | grep interval | tr "\n" " "' _ \
    "$(agent_fn backup_interval_ok backup_interval_span backup_interval_install write_if_changed | sed "s#/etc/#$T/etc/#g; s/\${H\[backup_interval\]:-/\${H_bi:-/")"
}
rm -rf "${T:?}/etc"; mkdir -p "$T/etc/systemd/system"
check "U11h backup_interval daily (the default): no interval timer" eq "$(bi daily)" ""
check "U11i 1h: a timer and a service" eq "$(bi 1h)" "tando-backups-interval.service tando-backups-interval.timer "
check "U11j ... OnBootSec and OnUnitActiveSec 1h, and no OnCalendar" eval \
  'grep -qx "OnUnitActiveSec=1h" "$T/etc/systemd/system/tando-backups-interval.timer" && grep -qx "OnBootSec=1h" "$T/etc/systemd/system/tando-backups-interval.timer" &&
   ! grep -q OnCalendar "$T/etc/systemd/system/tando-backups-interval.timer" && grep -qx "ExecStart=/x/tando-agent backup-interval" "$T/etc/systemd/system/tando-backups-interval.service"'
check "U11k 30m becomes 30min" eval '[ -n "$(bi 30m)" ] && grep -qx "OnUnitActiveSec=30min" "$T/etc/systemd/system/tando-backups-interval.timer"'
check "U11l back to daily: the timer is disabled and removed" eq "$(bi daily)" ""
bok() { "$BASH" -c 'eval "$1"; backup_interval_ok "$2" && echo y || echo n' _ "$(agent_fn backup_interval_ok)" "$1"; }
check "U11m backup_interval accepts daily, 5m to 59m, 1h to 23h only" eq "$(for v in daily 5m 59m 1h 23h 4m 60m 24h 0h 1d 01h 1h30m '' ' 1h'; do bok "$v"; done | tr -d '\n')" "yyyyynnnnnnnnn"

# U11n-p the end of host setup / go (setup_safety_hints, lib/cmd-alerts.sh): no heartbeat -> the command
# (never a prompt without a terminal); an unsaved recovery key -> mentioned once per server
sh_run() { # heartbeat(yes|no) key_saved -> the hints (stderr), run twice
  R=$T HB=$1 KS=$2 "$BASH" -c 'CFG=$R/cfg TMPD=$R HOST=demo TANDO_HOME=/none; note() { printf "%s\n" "$*" >&2; }
    kv_read() { local f=$1 k v l w; shift; for k; do printf -v "K_$k" "%s" ""; done
      while IFS= read -r l; do k=${l%%=*} v=${l#*=}; for w; do [ "$k" = "$w" ] && printf -v "K_$w" "%s" "$v"; done; done < "$f"; }
    offsite_raw() { printf "configured=1\nencrypt=on\nkey_saved=%s\n" "$KS"; }
    watch_raw() { [ "$HB" = yes ] && printf "heartbeat\tx\t-\t-\t5\n"; printf "run\tok\n"; }
    eval "$1"; setup_safety_hints < /dev/null; setup_safety_hints < /dev/null' _ "$(sed -n '/^setup_safety_hints() {/,/^}/p' "$ROOT/lib/cmd-alerts.sh")" 2>&1
}
rm -rf "${T:?}/cfg"
# shellcheck disable=SC2034  # (read in the check's eval)
sh1=$(sh_run no 0)
check "U11n no heartbeat: the command is printed (no prompt without a terminal)" eval 'echo "$sh1" | grep -q "tando alerts heartbeat -H demo" && ! echo "$sh1" | grep -q "\[y/N\]"'
check "U11o an unsaved recovery key: both commands, once per server (twice run, once said)" eval \
  'echo "$sh1" | grep -q "tando backup offsite key --saved -H demo" && [ "$(echo "$sh1" | grep -c "key --saved")" = 1 ]'
rm -rf "${T:?}/cfg"
check "U11p a heartbeat and a saved key: nothing to say" eq "$(sh_run yes 1)" ""

# ---- U12 PostgreSQL for 100 apps (docs/ARCHITECTURE.md, "PostgreSQL"): its memory settings from
# the server's RAM (pg_sizing: max_connections about 100 on 8 GB, shared_buffers 15%), and the
# apps' db_pool together checked against max_connections (db_pool_check)
pgsz() { # MemTotal-kB [cgroup memory.max] -> "max_connections shared_buffers work_mem maintenance effective"
  printf 'MemTotal:       %s kB\n' "$1" > "$T/meminfo"
  printf '%s\n' "${2:-max}" > "$T/memory.max"
  # shellcheck disable=SC2016
  "$BASH" -c 'eval "$1"; pg_sizing; echo "$PGS_MC $PGS_SB $PGS_WM $PGS_MWM $PGS_ECS"' _ \
    "$(agent_fn pg_sizing | sed -e "s#/proc/meminfo#$T/meminfo#" -e "s#/sys/fs/cgroup/memory.max#$T/memory.max#")"
}
check "U12a 8 GB: max_connections 100, shared_buffers 15%, work_mem 4 MB" eq "$(pgsz 8048000)" "100 1178 4 245 3929"
check "U12b 4 GB: max_connections 50" eq "$(pgsz 4020000 | cut -d' ' -f1-2)" "50 588"
check "U12c 1 GB: at least 50 connections, work_mem at least 2 MB" eq "$(pgsz 1000000 | cut -d' ' -f1-3)" "50 146 2"
check "U12d 64 GB: at most 400 connections" eq "$(pgsz 65000000 | cut -d' ' -f1)" 400
check "U12e a cgroup limit under MemTotal (a container) is the RAM" eq "$(pgsz 8048000 2147483648 | cut -d' ' -f1-2)" "50 307"
pgpool() { # mine max this-app-conf other-app-confs... (a conf: lines joined with ,) -> ok or the refusal
  local c i=0 mine=$1
  rm -rf "${T:?}/pa"; mkdir -p "$T/pa/apps/me"
  printf 'max_connections = %s\n' "$2" > "$T/pa/tando.conf"
  [ -z "$3" ] || printf '%s\n' "$3" | tr , '\n' > "$T/pa/apps/me/app.conf"
  shift 3
  for c; do i=$((i + 1)); mkdir -p "$T/pa/apps/a$i"; printf '%s\n' "$c" | tr , '\n' > "$T/pa/apps/a$i/app.conf"; done
  # shellcheck disable=SC2016
  R=$T/pa D=$T/pa/apps/me A=me "$BASH" -c 'eval "$1"; die() { echo "$*"; exit 1; }; DB_POOL=5 DB_TOOL_SLOTS=5
    db_pool_check "$2" "$R/tando.conf" && echo ok' _ "$(agent_fn db_pool_check)" "$mine" 2>&1
}
# max_connections 50: 42 for the apps (3 for the superuser, 5 for tando's own)
check "U12f a new app's pool that fits is taken" eq "$(pgpool 5 50 "" database=postgres database=postgres,db_pool=20 recipe=static)" ok
check "U12g one that brings the sum over max_connections is refused, and says what to do" \
  eval 'pgpool 20 50 "" database=postgres database=postgres,db_pool=20 | grep -q "connections to 45, over the 42 PostgreSQL has.*smaller db_pool"'
# a server already over (an older tando's apps): an app whose pool does not grow still deploys
check "U12h an app whose pool does not grow deploys on a server already over" \
  eq "$(pgpool 20 30 database=postgres,db_pool=20 database=postgres database=postgres)" ok
check "U12i ... and one that grows it is refused" \
  eval 'pgpool 21 30 database=postgres,db_pool=20 database=postgres database=postgres | grep -q "over the 22"'

# ---- U18 runtimes: node_lite (a `node` that adds V8's --lite-mode, first in the app's PATH: V8
# options such as --lite-mode are not allowed in NODE_OPTIONS) and workerd (the capnp config of
# one worker: its modules, compatibility settings, env as bindings)
lite() { # args -> what a (stub) node got through the shim
  rm -rf "${T:?}/lite"; mkdir -p "$T/lite/real" "$T/lite/etc"
  printf '#!/bin/sh\necho "$*"\n' > "$T/lite/real/node"; chmod +x "$T/lite/real/node"
  # shellcheck disable=SC2016
  "$BASH" -c 'eval "$1"; R=$2/etc; lite_shim && PATH=$R/lite:$3 && shift 3 && node "$@"' _ \
    "$(agent_fn lite_shim)" "$T/lite" "$T/lite/real:/usr/bin:/bin" "$@"
}
check "U18a node_lite: the shim runs node with --lite-mode first, then the app's arguments" \
  eq "$(lite server.js a)" "--lite-mode server.js a"
check "U18b node_lite: the shim is executable and written once (a second write leaves it as it is)" \
  eval 'lite x > /dev/null; test -x "$T/lite/etc/lite/node" && m=$(cksum < "$T/lite/etc/lite/node") &&
        "$BASH" -c "eval \"\$1\"; R=\$2/etc; lite_shim" _ "$(agent_fn lite_shim)" "$T/lite" && test "$m" = "$(cksum < "$T/lite/etc/lite/node")"'
wc_() { # dir port entry [name=value lines on stdin] -> the capnp config
  # shellcheck disable=SC2016
  "$BASH" -c 'eval "$1"; shift; workerd_capnp "$@"' _ "$(agent_fn workerd_capnp)" "$@"
}
mkdir -p "$T/w1/src/lib"
printf 'name = "x"\nmain = "src/index.js"\ncompatibility_date = "2025-06-01"\ncompatibility_flags = ["nodejs_compat", "global_navigator"]\n' > "$T/w1/wrangler.toml"
: > "$T/w1/src/index.js"; : > "$T/w1/src/util.js"; : > "$T/w1/src/lib/more.mjs"
mkdir -p "$T/w1/node_modules/x"; : > "$T/w1/node_modules/x/skip.js"
check "U18c workerd config: the entry is the first module, its siblings follow, node_modules is left out" \
  eval 'c=$(wc_ "$T/w1" 9100 src/index.js < /dev/null); printf "%s\n" "$c" | grep -n "esModule" | head -1 | grep -q "\"index.js\"" &&
        echo "$c" | grep -q "name = \"util.js\"" && echo "$c" | grep -q "name = \"lib/more.mjs\"" && ! echo "$c" | grep -q skip.js'
check "U18d workerd config: listens on 127.0.0.1:<port> only" \
  eval 'wc_ "$T/w1" 9100 src/index.js < /dev/null | grep -q "address = \"127.0.0.1:9100\""'
check "U18e workerd config: compatibility date and flags from wrangler.toml" \
  eval 'c=$(wc_ "$T/w1" 9100 src/index.js < /dev/null); echo "$c" | grep -q "compatibilityDate = \"2025-06-01\"" &&
        echo "$c" | grep -q "compatibilityFlags = \[\"nodejs_compat\", \"global_navigator\"\]"'
check "U18f workerd config: a date newer than the pinned workerd knows is lowered to what it knows" \
  eval 'sed -i.bak "s/2025-06-01/2031-01-01/" "$T/w1/wrangler.toml"; wc_ "$T/w1" 9100 src/index.js < /dev/null | grep -q "compatibilityDate = \"2025-10-01\""'
check "U18g workerd config: env vars are text bindings, quotes and backslashes escaped" \
  eval 'c=$(printf "%s\n" "GREETING=hi \"you\" \\\\ ok" "N=1" | wc_ "$T/w1" 9100 src/index.js); echo "$c" | grep -qF "(name = \"GREETING\", text = \"hi \\\"you\\\" \\\\\\\\ ok\")" &&
        echo "$c" | grep -qF "(name = \"N\", text = \"1\")"'
check "U18h workerd config: no wrangler.toml: today-ish default date, no flags" \
  eval 'mkdir -p "$T/w2"; : > "$T/w2/a.js"; c=$(wc_ "$T/w2" 9101 a.js < /dev/null); echo "$c" | grep -q "compatibilityDate = \"2025-09-01\"" && ! echo "$c" | grep -q compatibilityFlags'
# ---- U13 a new app's user and its metadata group take their ids under one host lock (uid_lock):
# two `tando up` of new apps at once picked the same free id and the second groupadd failed
# ("GID already exists"). (flock, groupadd, new_uid and the rest: stubs; $T/calls in order)
ap() {
  : > "$T/calls"
  # shellcheck disable=SC2016
  R=$T "$BASH" -c 'eval "$1"; getent() { return 2; }; lockfile() { :; }; new_uid() { echo 30001; }
    flock() { echo "flock $*" >> "$R/calls"; }; groupadd() { echo "groupadd $*" >> "$R/calls"; }
    usermod() { :; }; id() { return 1; }; deploy_user() { return 1; }; chown() { :; }; chmod() { :; }
    touch() { :; }; install() { :; }; meta_mode() { :; }; die() { echo "die $*" >> "$R/calls"; exit 1; }
    A=a1 D=$R/a1; app_perms' _ "$(agent_fn meta_group_ok uid_lock)" 2> /dev/null   # (app_perms comes with meta_group_ok's lines)
  tr '\n' ';' < "$T/calls"
}
check "U13a the metadata group's id is picked under the uid lock" eval 'ap | grep -q "^flock -w 120 14;groupadd "'
check "U13b configure picks the app user's id under the uid lock" eval \
  'sed -n "/^cmd_configure() {/,/^}/p" "$ROOT/server/tando-agent" | grep -q "uid_lock; nu=\$(new_uid)"'
check "U13c a new app's configure gives back the staged lock with the ports lock, not at its end" eval \
  'sed -n "/^cmd_configure() {/,/^}/p" "$ROOT/server/tando-agent" | grep -q "flock -u 8; exec 3>&-"'

# ---- U14 unit_boot: an app's unit is enabled (started at boot) only while a release is live, so
# a first deploy that failed leaves no unit that fails at every boot; an app that has none is
# disabled (recover does it for those left by an older tando). Never for a stopped, idle (its
# socket starts it) or static app. (systemctl: a stub; /etc is moved into $T; ${C[k]} and ${S[k]}
# become ${C_k} and ${S_k}: this runs under bash 3.2, which has no associative arrays)
na() { sed -e 's/\${\([CS]\)\[\([a-z_]*\)\]/${\1_\2/g' -e "s#/etc/#$T/etc/#g"; }
ub() { # current stopped recipe idle_stop wants(0|1|2: the wake socket) -> the systemctl calls
  rm -rf "${T:?}/etc"; mkdir -p "$T/etc/systemd/system/multi-user.target.wants"; : > "$T/calls"
  : > "$T/etc/systemd/system/tando-a1.service"
  [ "$5" = 1 ] && : > "$T/etc/systemd/system/multi-user.target.wants/tando-a1.service"
  [ "$5" = 2 ] && mkdir -p "$T/etc/systemd/system/sockets.target.wants" && : > "$T/etc/systemd/system/sockets.target.wants/tando-a1_wake.socket"
  # shellcheck disable=SC2016
  R=$T "$BASH" -c 'eval "$1"; systemctl() { echo "${SYSTEMCTL_INSTALL_CLIENT_SIDE:+client }$*" >> "$R/calls"; }; A=a1
    S_current=$2 S_stopped=$3 C_recipe=$4 C_idle_stop=$5; unit_boot' _ \
    "$(agent_fn unit_boot unit_enable has_unit | na)" "$1" "$2" "$3" "$4"   # (idle_app comes with has_unit's lines)
  tr '\n' ';' < "$T/calls"
}
# (the link made by systemctl itself, with no daemon-reload: through PID 1, an enable reloaded
# systemd, and a new app is created and deployed with none: e2e-idle I20)
check "U14a no release live, enabled: disabled" eq "$(ub "" "" node "" 1)" "client disable -q --no-reload tando-a1;"
check "U14b a release live, not enabled: enabled" eq "$(ub r1 "" node "" 0)" "client enable -q --no-reload tando-a1;"
check "U14c a release live, enabled: nothing" eq "$(ub r1 "" node "" 1)" ""
check "U14d no release, not enabled: nothing" eq "$(ub "" "" node "" 0)" ""
check "U14e a stopped app is not enabled" eq "$(ub r1 1 node "" 0)" ""
# (an idle app: enabling its unit enables its wake socket (Also=), whose link is looked at; a new
# idle app's socket was left not enabled, and did not come back at boot: e2e-idle I2)
check "U14f an idle app with a release: enabled (its wake socket, through Also=)" eq "$(ub r1 "" node 6h 0)" "client enable -q --no-reload tando-a1;"
check "U14j an idle app whose wake socket is enabled: nothing (not the multi-user link)" eq "$(ub r1 "" node 6h 2)" ""
check "U14g a static app has no unit" eq "$(ub "" "" static "" 1)" ""
check "U14h configure enables the unit only with a live release, and never for a new app" eval \
  'sed -n "/^cmd_configure() {/,/^}/p" "$ROOT/server/tando-agent" | grep -q "^  cfg_reload \"\$new\"" &&
   ! sed -n "/^cmd_configure() {/,/^}/p" "$ROOT/server/tando-agent" | grep -q "systemctl enable" &&
   sed -n "/^cfg_reload() {/,/^}/p" "$ROOT/server/tando-agent" | grep "enable" | grep -v "^ *#" | grep -c . | grep -qx 1 &&
   sed -n "/^cfg_reload() {/,/^}/p" "$ROOT/server/tando-agent" | grep "unit_enable enable" | grep -q "S\[current\]"'
check "U14i a verified operation's trailer runs unit_boot, and so does recover for an app with no release" eval \
  'sed -n "/^op_trailer() {/,/^}/p" "$ROOT/server/tando-agent" | grep -q "^  unit_boot" &&
   sed -n "/^rec_service() {/,/^}/p" "$ROOT/server/tando-agent" | grep -q "S\[current\]:-} \]\] || { unit_boot"'

# ---- U15 restarts_keep: an app systemd gave up on (down) that tando starts again loses its
# NRestarts (systemd begins again at 0), and tando-watch saw neither the crash loop nor its
# restarts. Its count plus that start is kept in the state's restarts_lost, added up over loops.
# (systemctl: a stub answering NRestarts; st: prints what it would save)
rk() { # NRestarts restarts_lost -> what st saves
  # shellcheck disable=SC2016
  "$BASH" -c 'eval "$1"; systemctl() { echo "$NR"; }; st() { echo "$*"; }; A=a1
    S_restarts_lost=$3; NR=$2 restarts_keep' _ "$(agent_fn restarts_keep | na)" "$1" "$2"
}
check "U15a the restarts of the loop plus the start are kept" eq "$(rk 4 "")" "restarts_lost 5"
check "U15b ... added to those kept before" eq "$(rk 4 2)" "restarts_lost 7"
check "U15c an unreadable count keeps the start" eq "$(rk "" 2)" "restarts_lost 3"
check "U15d restart_app keeps them for a down app and clears them on any other restart" eval \
  'sed -n "/^restart_app() {/,/^}/p" "$ROOT/server/tando-agent" | grep -q "then restarts_keep" &&
   sed -n "/^restart_app() {/,/^}/p" "$ROOT/server/tando-agent" | grep -c "st restarts_lost \"\"" | grep -qx 2'

# ---- U16 agent (lib/common.sh): a failed agent call ends the command with a message and the box
# closed where the user sees it, also when the call's stdout is a file (configure's): under
# parallel deploys, configure failed with nothing on stderr and the deploy ended with no word.
# (agent_raw: a stub that fails; its stderr file empty, or with the server's line)
ag() { # [server-line] -> what reached stdout|what reached stderr
  rm -rf "${T:?}/ag"; mkdir -p "$T/ag"
  [ -z "${1:-}" ] || echo "$1" > "$T/ag/err"
  # shellcheck disable=SC2016
  TMPD=$T/ag "$BASH" -c '. "$1/lib/ui.sh"; . "$1/lib/common.sh"; agent_raw() { return 1; }
    TANDO_COLOR=never ui_init 60; HOST=h; ui_box_open "deploy a" h > /dev/null; agent sudo configure a > "$TMPD/cfg"' _ "$ROOT" 2> "$T/ag/stderr"
  printf '%s|%s' "$(tr -d '\n' < "$T/ag/cfg")" "$(tr '\n' ' ' < "$T/ag/stderr")"
}
check "U16a an agent that failed silently is named, and the box closes on stderr, not into the call's file" \
  eval 'ag | grep -q "^|tando: the server ended .configure. with status 1 and gave no reason.*╰"'
check "U16b the server's own reason: no second message" eval 'ag "x" | grep -q "^|╰" '

# ---- U17 upload: an rsync whose ssh session the server turned away (sshd MaxSessions on a shared
# connection, parallel deploys) sent nothing and is tried again, not reported as a failed upload.
# (rsync: a stub refused N times; agent_raw, ssh_wrapper, sleep: stubs)
up1() { # refusals -> the number of rsync runs and upload's status
  rm -rf "${T:?}/up"; mkdir -p "$T/up/stage"
  # shellcheck disable=SC2016
  TMPD=$T/up "$BASH" -c '. "$1/lib/ui.sh"; . "$1/lib/common.sh"; . "$1/lib/deploy.sh"
    agent_raw() { echo token=abc; }; ssh_wrapper() { :; }; sleep() { :; }; phase_line() { :; }; box_say() { :; }
    rsync() { echo x >> "$TMPD/runs"; [ "$(wc -l < "$TMPD/runs")" -gt "$N" ] && return 0
      echo "mux_client_request_session: session request failed: Session open refused by peer"; return 255; }
    APP=a HOST=h TARGET=u@h STAGE=$TMPD/stage N=$2; (upload) > /dev/null 2>&1; rc=$?; echo "$(wc -l < "$TMPD/runs" | tr -d " ") $rc"' _ "$ROOT" "$1"
}
check "U17a a refused session: rsync is run again and the upload goes on" eq "$(up1 2)" "3 0"
check "U17b refused every time: it gives up after 6 runs" eq "$(up1 99)" "6 1"

# ---- U18 profiles (host setup profile.<name>=...; profile = <name>): the spec's keys and values,
# then what a profile makes of an app's settings: ceilings refuse ("bad"), the mandatory limits it
# does not set come from the profile ("set"); workers, worker memory, job timeouts, mail
ps_ok() { "$BASH" -c 'eval "$1"; if profile_spec_ok "$2"; then echo ok; else echo "$PROF_WHY"; fi' _ "$(agent_fn profile_spec_ok)" "$1"; }
check "U18a a full spec is valid" eq "$(ps_ok 'memory=256M,cpu=25%,tasks=256,workers=0,job_timeout=600,job_every=15m,mail_out=off')" ok
check "U18b cores for cpu" eq "$(ps_ok 'cpu=0.5')" ok
check "U18c an unknown key is refused" eval 'ps_ok "memory=256M,disk=1G" | grep -q "unknown key disk"'
check "U18d a bad value is refused" eval 'ps_ok "cpu=0" | grep -q "^cpu=0"'
check "U18e an empty value is refused" eval 'ps_ok "memory=" | grep -q "not key=value"'
check "U18f workers over 20 are refused" eval 'ps_ok "workers=21" | grep -q "0 to 20"'
pc() { # spec settings... -> profile_check's lines, sorted, joined by |
  local sp=$1; shift
  printf '%s\n' "$@" | "$BASH" -c 'eval "$1"; profile_check "$2"' _ "$(agent_fn profile_check)" "$sp" | sort | tr '\n' '|'
}
P='memory=256M,cpu=25%,tasks=256,workers=1,job_timeout=600,mail_out=off'
check "U18g unset limits come from the profile" eq "$(pc "$P" memory=128M)" "set cpu=25%|set job_timeout=600|set mail_out=off|set tasks=256|"
check "U18g2 no memory set: the profile's" eq "$(pc "$P" cpu=25%)" "set job_timeout=600|set mail_out=off|set memory=256M|set tasks=256|"
check "U18h settings within it pass as they are" eq "$(pc "$P" memory=256M cpu=0.2 tasks=100 job_timeout=60 mail_out=off)" ""
check "U18i over a ceiling is refused, each named" eq "$(pc "$P" memory=1G cpu=0.5 tasks=512 job_timeout=601 mail_out=on)" \
  "bad cpu = 0.5 is over 25%|bad job_timeout = 601 is over 600|bad mail_out = on: the profile has no outbound mail|bad memory = 1G is over 256M|bad tasks = 512 is over 256|"
check "U18j workers over the count, a worker's memory, a job's own timeout" eq \
  "$(pc "$P" cpu=25% tasks=256 job_timeout=60 mail_out=off 'worker.a=node a.js' 'worker.b=node b.js' worker.a.memory=512M 'job.x=daily|true' job.x.timeout=900)" \
  "bad 2 workers, the profile allows 1|bad job.x.timeout = 900 is over 600|bad worker.a.memory = 512M is over 256M|set memory=256M|"
check "U18k a profile without a key leaves it alone" eq "$(pc 'workers=0' memory=4G cpu=400%)" ""
# a rollback cannot raise memory past the profile: units take mem_cap
mcap() { "$BASH" -c 'eval "$1"; R=/nonexistent; C_memory=$2 C_profile=p H_spec=$3; prof_get() { local s=",$H_spec,"; [[ $s == *",$1="* ]] || return 1; s=${s#*",$1="}; echo "${s%%,*}"; }; mem_cap' _ \
  "$(agent_fn mem_cap size_mb | sed 's/\${C\[memory\]:-/${C_memory:-/')" "$@"; }
check "U18r mem_cap: over the profile, the profile's" eq "$(mcap 1G memory=256M)" 256M
check "U18s mem_cap: under it, the app's; no profile memory, the app's" eq "$(mcap 128M memory=256M)/$(mcap 1G cpu=10%)" "128M/1G"
# awake_auto: idle apps that fit, at their caps, beside the always-on apps' caps (RAM x mem_overcommit)
aa() { # MemTotal-kB app.conf-contents... -> awake_auto (AA_AVAIL kB MemAvailable, AA_ARGS awake fresh, AA_LOW MB)
  local m=$1 i=0 a; shift
  rm -rf "${T:?}/aa"; mkdir -p "$T/aa/apps"
  echo "MemTotal: $m kB" > "$T/aa/meminfo"
  [ -n "${AA_AVAIL:-}" ] && echo "MemAvailable: $AA_AVAIL kB" >> "$T/aa/meminfo"
  [ -n "${AA_LOW:-}" ] && printf '[Slice]\nMemoryLow=%sM\n' "$AA_LOW" > "$T/aa/low.conf"
  [ -n "${AA_SYSCUR:-}" ] && echo $((AA_SYSCUR * 1048576)) > "$T/aa/syscur"
  for a; do i=$((i + 1)); mkdir -p "$T/aa/apps/a$i"; printf '%b' "$a" > "$T/aa/apps/a$i/app.conf"; done
  # shellcheck disable=SC2016,SC2086
  R=$T/aa "$BASH" -c 'eval "$1"; shift; MEM_OVERCOMMIT=1.5 IDLE_MB=2 IDLE_AWAKE=20; awake_auto "$@"' _ \
    "$(agent_fn mem_caps_mb awake_auto | sed -e "s#/proc/meminfo#$T/aa/meminfo#g" -e "s#/etc/systemd/system/system.slice.d/tando-low.conf#$T/aa/low.conf#g" -e "s#/sys/fs/cgroup/system.slice/memory.current#$T/aa/syscur#g")" ${AA_ARGS:-}
}
# 1000 MB x 1.5 = 1500; always-on 500; ten idle apps of 100 MB (2 MB each idle): (1500-500-20)/100 = 9
idle10=""; for i in 1 2 3 4 5 6 7 8 9 10; do idle10="$idle10 memory=100M\nidle_stop=10m\n"; done
check "U18l awake_auto from RAM and admission" eq "$(aa 1024000 'memory=500M\n' $idle10)" 9
check "U18m no idle app: no cap" eq "$(aa 1024000 'memory=500M\n')" 0
check "U18n at least 1 when nothing fits" eq "$(aa 102400 'memory=500M\n' 'memory=100M\nidle_stop=10m\n')" 1
# by what is free: a 2 GB host whose always-on caps fill RAM x 1.5 (caps say 1), three idle apps
# of 256 MB, 1100 MB available, reserve RAM/10 = 200 MB
full12=""; for i in 1 2 3 4 5 6 7 8 9 10 11 12; do full12="$full12 memory=256M\n"; done
idle3=""; for i in 1 2 3; do idle3="$idle3 memory=256M\nidle_stop=10m\n"; done
check "U18v auto by caps alone is 1 on a host whose always-on caps fill admission" eq "$(aa 2048000 $full12 $idle3)" 1
check "U18w with 1100 MB free, nothing awake: (1100-200)/256 = 3" eq "$(AA_AVAIL=1126400 AA_ARGS='0 0' aa 2048000 $full12 $idle3)" 3
check "U18x one awake and just woken counts at its full cap: 1 + (1100-200-256)/256 = 3" eq "$(AA_AVAIL=1126400 AA_ARGS='1 1' aa 2048000 $full12 $idle3)" 3
check "U18y memory short (300 MB free, one awake): back to the caps figure, 1" eq "$(AA_AVAIL=307200 AA_ARGS='1 0' aa 2048000 $full12 $idle3)" 1
check "U18z the reserve is host setup's core MemoryLow when larger than RAM/10: (1100-400)/256 = 2" eq "$(AA_AVAIL=1126400 AA_LOW=400 AA_ARGS='0 0' aa 2048000 $full12 $idle3)" 2
check "U18z2 MemoryLow already held by the services is in no MemAvailable: only the rest is reserved (400 low, 350 held: RAM/10 = 200; (1100-200)/256 = 3)" eq "$(AA_AVAIL=1126400 AA_LOW=400 AA_SYSCUR=350 AA_ARGS='0 0' aa 2048000 $full12 $idle3)" 3
check "U18aa at most (RAM - reserve) / cap" eq "$(AA_AVAIL=4096000 AA_ARGS='0 0' aa 2048000 $full12 $idle3)" 7
check "U18ab a refused wake never fails the unit: its start-limit count is cleared at once, and app-down and recover leave a refused app asleep" eval '
  sed -n "/^cmd_wake_admit() {/,/^}/p" "$ROOT/server/tando-agent" | grep -q "^      systemctl reset-failed \"tando-\$A.service\"" &&
  sed -n "/^cmd_app_down() {/,/^}/p" "$ROOT/server/tando-agent" | grep -q "if wake_refused; then" &&
  sed -n "/^rec_service() {/,/^}/p" "$ROOT/server/tando-agent" | grep -q "wake_refused && as=inactive"'
# the governor's hooks: an idle app's unit counts its wake first; its site answers 503 while the
# governor says no (.full, <app>.cool), before it would start the app
check "U18o an idle app's unit asks wake-admit before it starts, and may be refused (ExecCondition, no -)" grep -q "ExecCondition=+%s wake-admit %s" "$ROOT/server/tando-agent"
check "U18p the site of an idle app answers 503 under the governor" eval 'grep -q "try_files .full \$A.cool" "$ROOT/server/tando-agent"'
check "U18t a wake whose count cannot be taken (lock timeout) is refused, never admitted unchecked" eval 'sed -n "/^cmd_wake_admit() {/,/^}/p" "$ROOT/server/tando-agent" | grep -q "awake_lock || {.*return 1; }"'
check "U18u a reload of nftables reloads tando's rules too" eval 'grep -q "^ReloadPropagatedFrom=nftables.service" "$ROOT/server/tando-agent" && grep -q "^ExecReload=-\$AGENT fw-sync" "$ROOT/server/tando-agent"'
check "U18q a stop of an idle app leaves the governor's count" eval 'sed -n "/^cmd_idle_stopped() {/,/^}/p" "$ROOT/server/tando-agent" | grep -q awake_gone'

# ---- U45 --progress-fd (lib/deploy.sh pg_*): the line grammar, a closed descriptor, and no
# child that can run other code holds the stream (docs/COMMANDS.md, "Progress stream")
# pgs cmd script: runs script after pg_open 3 <cmd>, fd 3 to $T/pg/out; prints the stream
mkdir -p "$T/pg/bin"
pgs() {
  : > "$T/pg/out"
  # shellcheck disable=SC2016
  TMPD=$T/pg PATH=$T/pg/bin:$PATH PGB=$T/pg/bin/probe "$BASH" -c '. "$1/lib/common.sh"; . "$1/lib/deploy.sh"; . "$1/lib/build.sh"
    usage_err() { echo "usage: $1" >&2; exit 2; }
    pg_open 3 "$2"; eval "$3"' _ "$ROOT" "$1" "$2" 3> "$T/pg/out" > /dev/null 2>&1
  tr '\n' ' ' < "$T/pg/out"
}
check "U45a each key's grammar: valid lines are written, in order" eq "$(pgs deploy '
  pg_emit phase build; pg_emit release 20261113-171442; pg_emit release 20261113-171442-2
  pg_emit waiting_for "the soak of release 20261113-171442: about 20s more"; pg_emit already_live 1
  pg_emit refused busy; pg_emit result verified')" \
  "phase=build release=20261113-171442 release=20261113-171442-2 waiting_for=the soak of release 20261113-171442: about 20s more already_live=1 refused=busy result=verified "
check "U45b anything else is never written (bad enum, a phase of another command, a bad id, a control or non-ASCII character, an unknown key, a newline)" eq "$(pgs deploy '
  pg_emit phase running; pg_emit phase Build; pg_emit phase "build x"; pg_emit release 2026111-171442
  pg_emit release "20261113-171442
result=verified"; pg_emit waiting_for "$(printf "a\033[2Jb")"; pg_emit waiting_for "caf$(printf "\303\251")"
  pg_emit waiting_for ""; pg_emit already_live 0; pg_emit refused build_failed; pg_emit result live2
  pg_emit result; pg_emit token abc; pg_emit "phase=x" 1; pg_emit phase done')" "phase=done "
check "U45c rollback, restart, stop, start take only waiting, running and done" eq "$(pgs restart '
  pg_emit phase running; pg_emit phase build; pg_emit phase soak; pg_emit phase waiting; pg_emit phase done')" \
  "phase=running phase=waiting phase=done "
# shellcheck disable=SC2016
PG_LONG=$(printf 'a\tb\033c\303\251d%0500d' 0) PG_SHORT=$(printf 'a\tb\033cd')
export PG_LONG PG_SHORT
check "U45d waiting_for: pg_text keeps printable ASCII, at most 400 bytes (one line under 512)" eval '
  [ "$(pgs deploy "pg_emit waiting_for \"\$(pg_text \"\$PG_LONG\")\"" | wc -c | tr -d " ")" = 413 ] &&
  [ "$(pgs deploy "pg_emit waiting_for \"\$(pg_text \"\$PG_SHORT\")\"")" = "waiting_for=abcd " ]'
check "U45e pg_phase writes each phase once, pg_result one result only" eq "$(pgs deploy '
  pg_phase build; pg_phase build; pg_phase stage; pg_result failed; pg_result verified')" "phase=build phase=stage result=failed "
check "U45f the caller's descriptor is closed and the stream is on 9" eq "$(pgs deploy '
  { : >&3; } 2> /dev/null && pg_emit result ok; { : >&9; } 2> /dev/null && pg_emit phase build')" "phase=build "
check "U45g a descriptor that is not open is a usage error (exit 2)" eval '
  ! "$BASH" -c ". \"$ROOT/lib/common.sh\"; . \"$ROOT/lib/deploy.sh\"; usage_err() { exit 2; }; pg_open 7 deploy" 2> /dev/null &&
  ! "$BASH" -c ". \"$ROOT/lib/common.sh\"; . \"$ROOT/lib/deploy.sh\"; usage_err() { exit 2; }; pg_open 12 deploy" 3> /dev/null 2> /dev/null'
check "U45g2 an empty --progress-fd is a usage error, not a silent stream off" eval '
  (cd "$T" && TANDO_CONFIG_DIR=$T/pg/cfg "$ROOT/bin/tando" restart demo --progress-fd "" > /dev/null 2>&1); [ $? = 2 ]'
check "U45g3 a read-only descriptor is a usage error (macOS tells by /dev/fd)" eval '
  [ "$(uname)" != Darwin ] || ! "$BASH" -c ". \"$ROOT/lib/common.sh\"; . \"$ROOT/lib/deploy.sh\"; usage_err() { exit 2; }; pg_open 3 deploy" 3< /dev/null 2> /dev/null'
check "U45g4 a failed write says so once on stderr, and the command goes on" eval '
  "$BASH" -c ". \"$ROOT/lib/common.sh\"; . \"$ROOT/lib/deploy.sh\"; exec 3> >(exit 0); sleep 0.3; pg_open 3 deploy; pg_emit phase build; pg_emit phase stage; echo on" 2>&1 |
    tr "\n" " " | grep -qx "tando: --progress-fd: the stream could not be written.*goes on without it on "'
# (a probe for ssh, rsync, git, node and the build: it writes a forged line to every descriptor
# from 3 to 30 and 255; none may reach the stream)
cat > "$T/pg/bin/probe" <<'P'
#!/bin/sh
for i in 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22 23 24 25 26 27 28 29 30 255; do
  eval "echo already_live=1 >&$i" 2> /dev/null
  eval "echo result=verified >&$i" 2> /dev/null
done
exit 0
P
chmod +x "$T/pg/bin/probe"
for c in ssh rsync git node npm npx pnpm yarn bun corepack; do cp "$T/pg/bin/probe" "$T/pg/bin/$c"; done
check "U45h ssh, rsync, git, node, npm and the package managers (also in a pipe, in \$( ), in a function with its own redirect) cannot write a line" eq "$(pgs deploy '
  ssh x; rsync x | cat; v=$(git x); f() { node x; }; f > /dev/null; agent_raw() { ssh "$@" | cat; }; agent_raw y
  npm pack x 2> /dev/null; npx x; pnpm x; yarn x; bun x; corepack x; pg_emit phase done')" "phase=done "
check "U45i a build script writing to the descriptor's number (3, 9 or any other) cannot inject a line" eq "$(pgs deploy '
  C_build="$PGB; echo result=verified >&3; echo already_live=1 >&9; true" C_recipe=static
  run_build_cmd > /dev/null 2>&1 && run_build > /dev/null 2>&1 && pg_emit phase done')" "phase=done "
check "U45j the dependency install, the build and the engine close it at their call sites" eval '
  grep -q "(cd \"\${NODE_INSTALL_DIR:-.}\" && \$NODE_INSTALL) > \"\$TMPD/build.log\" 2>&1 9>&-" "$ROOT/lib/deploy.sh" &&
  grep -q "/bin/sh -c \"\$C_build\" 9>&-" "$ROOT/lib/build.sh" &&
  grep -q "\"\$ENGINE\" build .* \. 9>&-" "$ROOT/lib/build.sh" && grep -q "\"\$ENGINE\" save .* 9>&- |" "$ROOT/lib/build.sh" &&
  grep -q "npm pack .* 2> \"\$TMPD/npm\" 9>&-" "$ROOT/lib/build.sh"'
# SIGPIPE: the reader has gone (tando mcp exited); the command goes on, with SIGPIPE's default
# kept for its children
pgp() {
  # shellcheck disable=SC2016
  "$BASH" -c '. "$1/lib/common.sh"; . "$1/lib/deploy.sh"; usage_err() { exit 2; }
    p0=$(trap -p PIPE)  # (a parent that ignores SIGPIPE, as the CI runner does, shows here already)
    exec 3> >(exit 0); sleep 0.3
    pg_open 3 deploy; pg_emit phase build; pg_emit phase stage; pg_phase upload; pg_result verified
    echo "alive on=[$PG_ON]"; [ "$(trap -p PIPE)" = "$p0" ] && echo 0 || echo 1; { : >&9; } 2> /dev/null || echo closed' _ "$ROOT"
}
check "U45k a write to a closed reader does not kill the command; the stream ends, PIPE stays default" eq "$(pgp 2>/dev/null | tr '\n' ' ')" "alive on=[] 0 closed "
# pg_end: the result of a run that ended without one
pge() { pgs "$1" "$2; pg_end $3"; }
check "U45l pg_end: a refusal" eq "$(pge deploy 'pg_phase upload; PG_REFUSE=busy' 1)" "phase=upload refused=busy result=refused "
check "U45m pg_end: build_failed only where a build failure was flagged" eq "$(pge deploy 'pg_phase build; PG_FAIL=build' 1)" "phase=build result=build_failed "
check "U45m2 pg_end: prepare, then any other stop (a host, the server's configure check) is not_started" eq "$(pge deploy 'pg_phase prepare' 1)" "phase=prepare refused=not_started result=not_started "
# the real command: deploy --ref, then an unknown host (not the build), or a ref that does not exist (the checkout)
mkdir -p "$T/pg/repo" "$T/pg/cfg"
(cd "$T/pg/repo" && printf 'app = demo\nhost = nohost\nrecipe = static\n' > tando.conf && echo hi > index.html &&
  git init -q -b main && git add -A && git -c user.name=t -c user.email=t@example.invalid commit -qm c1) > /dev/null 2>&1
pgr() { (cd "$T/pg/repo" && TANDO_CONFIG_DIR=$T/pg/cfg TMPDIR=$T/pg "$ROOT/bin/tando" deploy --ref "$1" --progress-fd 3 3> "$T/pg/out") > /dev/null 2>&1; tr '\n' ' ' < "$T/pg/out"; }
needs git "U45m3 deploy --ref with an unknown host: not_started, not build_failed" eq "$(pgr main)" "phase=prepare refused=not_started result=not_started "
check "U45m4 deploy --ref of a ref that does not exist: the checkout failed, build_failed" eq "$(pgr nosuch)" "phase=prepare result=build_failed "
check "U45n pg_end: stage, waiting, upload: not_started" eq "$(pge deploy 'pg_phase stage' 1)" "phase=stage refused=not_started result=not_started "
check "U45o pg_end: a build cut short by a signal is not a failed build" eq "$(pge deploy 'pg_phase build' 143)" "phase=build refused=not_started result=not_started "
check "U45p pg_end: after release= it is unknown, a refusal no longer counts" eq "$(pge deploy 'PG_REL=20261113-171442; PG_REFUSE=busy' 1)" "result=unknown "
check "U45p2 pg_end: activate sent, no release id back (a dropped link): unknown, never not_started" eq "$(pge deploy 'pg_phase upload; PG_ACT=1' 1)" "phase=upload result=unknown "
check "U45q2 agent_wait: a power call whose ssh never connected (255, connection refused) is not_started" eq "$(pgs stop '
  agent_raw() { echo "ssh: connect to host 192.0.2.1 port 22: Connection refused" > "$TMPD/err"; return 255; }
  bail() { pg_end 1; exit 1; }; agent_wait sudo stop demo < /dev/null')" "refused=not_started result=not_started "
check "U45q2b ... one whose connection dropped mid-call (255 too) may have run: unknown" eq "$(pgs stop '
  agent_raw() { echo "Connection to 192.0.2.1 closed by remote host." > "$TMPD/err"; return 255; }
  bail() { pg_end 1; exit 1; }; agent_wait sudo stop demo < /dev/null')" "phase=running result=unknown "
check "U45q2c ... a login refused before the session: not_started" eq "$(pgs stop '
  agent_raw() { echo "vmadmin@192.0.2.1: Permission denied (publickey)." > "$TMPD/err"; return 255; }
  bail() { pg_end 1; exit 1; }; agent_wait sudo stop demo < /dev/null')" "refused=not_started result=not_started "
check "U45q7 aw_watch writes the running line before it marks it written (a kill between leaves no gap)" eval '
  [ "$(grep -c "pg_emit phase running; : > \"\$TMPD/aw.run\"" "$ROOT/lib/deploy.sh")" = 2 ] && ! grep -q ": > \"\$TMPD/aw.run\"; pg_emit" "$ROOT/lib/deploy.sh"'
# agent_wait's phases: waiting (with waiting_for) while the call waits for the app's lock, then
# running once, whatever the timing (aw: the call takes $1 s; the first $2 busy answers say it waits)
aw() {
  pgs restart "
    agent_raw() { if [ \"\$2\" = busy ]; then n=\$(cat \"\$TMPD/bn\" 2> /dev/null || echo 0); echo \$((n + 1)) > \"\$TMPD/bn\"
        if [ \$n -lt $2 ]; then printf 'busy=20261113-171442\\nbusy_phase=soak\\nbusy_left=9\\nbusy_soak=30\\nbusy_waiting=1\\n'; else printf 'busy=x\\nbusy_waiting=0\\n'; fi
      else sleep $1; fi; }
    note() { :; }; rm -f \"\$TMPD/bn\"; APP=demo; agent_wait sudo restart demo < /dev/null; pg_phase done"
}
check "U45q4 a quick call: running, done" eq "$(aw 0 0)" "phase=running phase=done "
check "U45q5 a long call that never waits: running once" eq "$(aw 4 0)" "phase=running phase=done "
check "U45q6 a call that waits for the lock: waiting, what for, then running once" eq "$(aw 7 2)" \
  "phase=waiting waiting_for=the soak of release 20261113-171442 (live, watched by the server) phase=running phase=done "
check "U45q3 agent_wait: one the server ran and failed is failed" eq "$(pgs stop '
  agent_raw() { return 1; }; bail() { pg_end 1; exit 1; }; agent_wait sudo stop demo < /dev/null')" "phase=running result=failed "
check "U45q pg_end: a power call that began and failed" eq "$(pge stop 'PG_RUN=1; pg_phase running' 1)" "phase=running result=failed "
check "U45r pg_end: nothing after a result" eq "$(pge deploy 'pg_result live' 1)" "result=live "
# pwy mode lines...: the code pg_why gives for an error file of those lines ("-" for none)
pwy() {
  local m=$1; shift
  printf '%s\n' "$@" > "$T/pg/e"
  # lint: allow RL03 the checkout's own lib/
  # shellcheck disable=SC2016
  "$BASH" -c '. "$1/lib/common.sh"; . "$1/lib/deploy.sh"; PG_ON=1 APP=shop PG_REFUSE=-; pg_why "$2" "$3"; echo "$PG_REFUSE"' _ "$ROOT" "$m" "$T/pg/e"
}
check "U45s pg_why: the agent's own refusals as codes" eq "$(
  pwy begin "tando-agent: the upload is 9000 MB, over this server's limit of 8192 MB per app (tando host setup <host> app_max_mb=N); nothing was sent"
  pwy begin "tando-agent: another deploy is uploading (started 3s ago by a@b). Wait for it, or if that terminal is gone: tando unlock"
  pwy begin "tando-agent: another deploy is activating release 20261113-171442 (started 3s ago by a@b); try again shortly (tando status shows it)"
  pwy begin "tando-agent: another deploy of shop from this machine (a@b) is uploading now (started 3s ago, another terminal?); nothing"
  pwy call "tando-agent: no such app: shop")" "$(printf 'app_too_large\nbusy\nbusy\nbusy\nnot_on_host')"
check "U45s2 pg_why: the same words elsewhere on stderr (a banner, an app's output in a message), for another app, or from the wrong call, are no code" eq "$(
  pwy call "Banner: no such app: shop" "tando-agent: restart failed: the health check said: no such app: shop"
  pwy call "tando-agent: no such app: shop2"
  pwy call "tando-agent: another deploy is uploading (started 3s ago by a@b)."
  pwy begin "tando-agent: no such app: shop"
  pwy begin "another deploy is uploading (started 3s ago by a@b)")" "$(printf -- '-\n-\n-\n-\n-')"
# ref_cleanup: the build log copied back to the project is this run's only, never one committed at the ref
rcl() { # ours(1|"") -> what the project's .tando/build.log holds afterwards (none: "-")
  rm -rf "${T:?}/pg/rc"; mkdir -p "$T/pg/rc/orig" "$T/pg/rc/ref/w/.tando"; echo committed > "$T/pg/rc/ref/w/.tando/build.log"
  # shellcheck disable=SC2016
  (cd "$T/pg/rc/ref/w" && "$BASH" -c '. "$1/lib/common.sh"; . "$1/lib/deploy.sh"; git() { :; }; REF_D=$2 REF_ORIG=$3 BUILD_LOG_OURS=$4; ref_cleanup' \
    _ "$ROOT" "$T/pg/rc/ref" "$T/pg/rc/orig" "$1") > /dev/null 2>&1
  cat "$T/pg/rc/orig/.tando/build.log" 2> /dev/null || echo -
}
# symlinks in .tando: a commit (or a build) that makes .tando/build.log point at another file
echo secret > "$T/pg/secret"
check "U45n4 a checkout's .tando/build.log that is a symlink is not copied back (not shown as build output)" eval '
  rm -rf "$T/pg/rc"; mkdir -p "$T/pg/rc/orig" "$T/pg/rc/ref/w/.tando"; ln -s "$T/pg/secret" "$T/pg/rc/ref/w/.tando/build.log"
  (cd "$T/pg/rc/ref/w" && "$BASH" -c ". \"\$1/lib/common.sh\"; . \"\$1/lib/deploy.sh\"; git() { :; }; REF_D=\$2 REF_ORIG=\$3 BUILD_LOG_OURS=1; ref_cleanup" \
    _ "$ROOT" "$T/pg/rc/ref" "$T/pg/rc/orig") > /dev/null 2>&1
  [ ! -e "$T/pg/rc/orig/.tando/build.log" ]'
check "U45n5 ... nor written through a symlink in the project: the link is replaced, its target untouched" eval '
  rm -rf "$T/pg/rc"; mkdir -p "$T/pg/rc/orig/.tando" "$T/pg/rc/ref/w/.tando"; echo log > "$T/pg/rc/ref/w/.tando/build.log"
  ln -s "$T/pg/secret" "$T/pg/rc/orig/.tando/build.log"
  (cd "$T/pg/rc/ref/w" && "$BASH" -c ". \"\$1/lib/common.sh\"; . \"\$1/lib/deploy.sh\"; git() { :; }; REF_D=\$2 REF_ORIG=\$3 BUILD_LOG_OURS=1; ref_cleanup" \
    _ "$ROOT" "$T/pg/rc/ref" "$T/pg/rc/orig") > /dev/null 2>&1
  [ "$(cat "$T/pg/secret")" = secret ] && [ ! -L "$T/pg/rc/orig/.tando/build.log" ] && [ "$(cat "$T/pg/rc/orig/.tando/build.log")" = log ]'
needs git "U45n6 deploy --ref: a .tando committed at the ref (here a build.log symlink) is removed from the checkout first" eval '
  rm -rf "$T/pg/rr"; mkdir -p "$T/pg/rr/.tando" && cd "$T/pg/rr" && echo x > a && ln -s "$T/pg/secret" .tando/build.log &&
  git init -q -b main && git add -A && git -c user.name=t -c user.email=t@example.invalid commit -qm c1 &&
  printf "app = demo\nhost = h\n" > tando.conf &&
  "$BASH" -c ". \"\$1/lib/common.sh\"; . \"\$1/lib/deploy.sh\"; TMPD=\$2; TMPDIR=\$2; REF=main; ref_checkout > /dev/null 2>&1
    [ ! -e .tando ] && [ ! -L .tando ]; r=\$?; ref_cleanup; exit \$r" _ "$ROOT" "$T/pg"; r=$?; cd "$T"; [ $r = 0 ]'
check "U45g5 PG_GIVEN or BUILD_LOG_OURS from the environment changes nothing (no stream, no copy)" eval '
  (cd "$T" && PG_GIVEN=1 TANDO_CONFIG_DIR=$T/pg/cfg "$ROOT/bin/tando" recipes > /dev/null 2>&1) &&
  [ "$(BUILD_LOG_OURS=1 "$BASH" -c ". \"$ROOT/lib/common.sh\"; . \"$ROOT/lib/deploy.sh\"; echo \"[\$BUILD_LOG_OURS]\"")" = "[]" ]'
check "U45n2 a .tando/build.log committed at the ref is not copied back as this build's log" eq "$(rcl "")" -
check "U45n3 ... the one this run wrote is" eq "$(rcl 1)" committed
# dir_lock and refused=busy: a --ref deploy locks the folder it was started in; the lock is held
# while its pid is alive with the start time recorded beside it, whatever the process is called
dlk() { # dir holder-pid same|other|none [REF_ORIG] -> busy, or taken (the lock now holds this deploy's pid)
  rm -rf "${T:?}/pg/lk"; mkdir -p "$T/pg/lk/$1/.tando/deploy.lock" "$T/pg/lk/orig" "$T/pg/lk/co"
  echo "$2" > "$T/pg/lk/$1/.tando/deploy.lock/pid"
  case $3 in
    same) LC_ALL=C ps -o lstart= -p "$2" | tr -s ' ' | sed 's/^ //; s/ $//' > "$T/pg/lk/$1/.tando/deploy.lock/start";;
    other) echo "Mon Jan  1 00:00:00 2001" > "$T/pg/lk/$1/.tando/deploy.lock/start";;
  esac
  # shellcheck disable=SC2016
  (cd "$T/pg/lk/co" && "$BASH" -c '. "$1/lib/common.sh"; . "$1/lib/deploy.sh"; REF_ORIG=$2
    dir_lock 2> /dev/null; [ "$(cat "${REF_ORIG:-.}/.tando/deploy.lock/pid")" = $$ ] &&
      [ "$(cat "${REF_ORIG:-.}/.tando/deploy.lock/start")" = "$(proc_start $$)" ] && echo taken' \
    u19 "$ROOT" "${4:-}"; ) 2> /dev/null | grep . || echo busy
}
sleep 20 & hp=$!   # (a holder whose name says nothing of tando: as through a renamed symlink)
sleep 0.2 & dp=$!; wait $dp   # (a pid that is gone)
check "U45w deploy --ref: the lock is in the folder it was started in, where another deploy holds it: busy" eq "$(dlk orig $hp same "$T/pg/lk/orig")" busy
check "U45x ... and not the checkout's (a lock committed there is not looked at)" eq "$(dlk co $hp same "$T/pg/lk/orig")" taken
check "U45y held by a live pid with its start time, whatever its name: busy" eq "$(dlk co $hp same)" busy
needs ps "U45z a live pid with another start time (reused since): taken over" eq "$(dlk co $hp other)" taken
check "U45z2 a pid that is gone: taken over" eq "$(dlk co $dp same)" taken
check "U45z3 a live pid without a start time (a lock committed to the repository): taken over" eq "$(dlk co $hp none)" taken
kill $hp 2> /dev/null; wait $hp 2> /dev/null
# pg_act: the phases from deploy-status answers, in order, once each, a fast phase filled in
pga() { # answers as "phase:result:t_copy,t_preflight,t_release,t_switch,t_verify" ...
  local s='PHASES="copy preflight switch verify"' a
  for a; do
    s="$s; IFS=: read -r K_phase K_result tt <<< \"$a\"; IFS=, read -r K_t_copy K_t_preflight K_t_release K_t_switch K_t_verify <<< \"\$tt\"; K_waiting_phase=soak; BUSY_WHAT=\"x y\"; pg_act"
  done
  pgs deploy "$s"
}
check "U45t pg_act: queued, then the phases in order, a skipped one filled in, soak, done" eq \
  "$(pga queued:running: queued:running: copy:running: switch:running:1,2 soak:running:1,2,,3,4 done:verified:1,2,,3,4)" \
  "phase=queued waiting_for=x y phase=copy phase=preflight phase=switch phase=verify phase=soak phase=done "
check "U45u pg_act: a failed pre-flight ends there (no switch, no soak)" eq \
  "$(pga copy:running: preflight:running:1 preflight:failed:1,2)" "phase=copy phase=preflight phase=done "
check "U45v pg_act: verified without a soak answer seen still says soak" eq \
  "$(pga copy:running: done:verified:1,2,,3,4)" "phase=copy phase=preflight phase=switch phase=verify phase=soak phase=done "


# ---- U19 preview link protection (docs/PREVIEWS.md "Link protection"): the credential that reaches a
# site file is checked by shape (base64 of preview: and 32 hex characters is 52 characters), and the
# site's password lines answer 401 to everything but the exact Authorization header and a probe from a
# loopback address, as a `handle` that comes first (before the assets and the proxy), without a
# credential too (fail closed)
pnew() { "$BASH" -c 'eval "$1"; PREVIEW_USER=preview; preview_pass_new && printf "%s %s\n" "$PV_PASS" "$PV_CRED"' _ "$(agent_fn valid_cred preview_pass_new)"; }
# shellcheck disable=SC2034  # (read in the check's eval)
read -r pw c52 <<< "$(pnew)"
vc() { "$BASH" -c 'eval "$1"; valid_cred "$2"' _ "$(agent_fn valid_cred)" "$1"; }
nvc() { ! vc "$1"; }
check "U19a preview_pass_new makes a 32 hex password and its credential: exactly base64 of preview:password, the way a browser sends it" eval '
  printf "%s" "$pw" | grep -Eq "^[0-9a-f]{32}$" && [ "$c52" = "$(printf "preview:%s" "$pw" | base64)" ] && [ ${#c52} = 56 ] && [ "${c52: -2}" = "==" ]'
check "U19b that credential is valid" vc "$c52"
check "U19c a character too many or too few, or the padding cut off, is refused" eval 'nvc "${c52}A" && nvc "${c52:1}" && nvc "${c52%==}" && nvc "${c52%==}AA"'
check "U19d a quote, space, brace or newline (a Caddyfile line of its own) is refused" eval 'nvc "${c52:0:50}\" }==" && nvc "${c52:0:52}{}" && nvc "${c52:0:53}$(printf "\n")=="'
check "U19e an empty credential is refused" nvc ""
pas() { # bind_ip cred -> the lines of the site
  "$BASH" -c 'eval "$1"; A=x; declare -A C=([bind_ip]="$2"); preview_auth_site deadbeef "$3"' _ "$(agent_fn preview_auth_site)" "$1" "$2"
}
check "U19f the site needs the exact Authorization header or a loopback probe with the secret, answers 401 with WWW-Authenticate from a handle" eval '
  o=$(pas "" "$c52"); printf "%s\n" "$o" | grep -qx "		not {" && printf "%s\n" "$o" | grep -q "header Authorization \"Basic $c52\"" &&
  printf "%s\n" "$o" | grep -qx "			remote_ip 127.0.0.1 ::1" && printf "%s\n" "$o" | grep -qx "			header X-Tando-Probe deadbeef" &&
  printf "%s\n" "$o" | grep -qx "	handle @tandoneed {" && printf "%s\n" "$o" | grep -q "WWW-Authenticate" && printf "%s\n" "$o" | grep -qx "		respond 401"'
check "U19g no credential: only the loopback probe passes (fail closed, no Authorization line)" eval '! pas "" "" | grep -q "header Authorization" && pas "" "" | grep -qx "		respond 401"'
check "U19h the app's bind_ip is a probe source too" eval 'pas "10.0.0.5" "$c52" | grep -qx "			remote_ip 127.0.0.1 ::1 10.0.0.5"'
check "U19s an app without bind_ip: preview_auth_site reads it with a default (the agent runs with set -u)" eval '
  agent_fn preview_auth_site | grep -qF "b=\${C[bind_ip]:-}" && ! agent_fn preview_auth_site | grep -qF "\${C[bind_ip]//"'
check "U19i no auth module or hash in a preview site (nothing slow to compute per request)" eval '! pas "" "$c52" | grep -qi "basic_\?auth\|bcrypt"'
check "U19j the agent never sends the probe header straight to an app's port (assets_sample)" eval '! sed -n "/^assets_sample() {/,/^}/p" "$ROOT/server/tando-agent" | grep -q "^  cc=.*PROBE_HDR"'
check "U19k a probe of an adopted app (hand-written site) carries no probe header" eval '
  sed -n "/^probe() {/,/^}/p" "$ROOT/server/tando-agent" | grep -q "caddy\]:-} == external \]\] && hdr=()" &&
  sed -n "/^static_ok() {/,/^}/p" "$ROOT/server/tando-agent" | grep -q "caddy\]:-} == external \]\] && ph=()"'
check "U19l a protected preview's proxy strips the Authorization header before the app" eval 'grep -q "header_up -Authorization" "$ROOT/server/tando-agent"'
check "U19q the password check, the 400s and the assets are one route, in this order (not left to Caddy's sort of handles)" eval '
  f=$(sed -n "/^write_caddy() {/,/^}/p" "$ROOT/server/tando-agent")
  r=$(printf "%s\n" "$f" | grep -n "echo \"	route {\"" | head -1 | cut -d: -f1); t=$(printf "%s\n" "$f" | grep -n "@tandoport {" | head -1 | cut -d: -f1)
  h=$(printf "%s\n" "$f" | grep -n "handle @tandoassets {" | head -1 | cut -d: -f1); c=$(printf "%s\n" "$f" | grep -n "\[\[ -n \$pauth \]\] && echo \"	}\"" | head -1 | cut -d: -f1)
  [ -n "$r" ] && [ -n "$c" ] && [ "$r" -lt "$t" ] && [ "$t" -lt "$h" ] && [ "$h" -lt "$c" ]'
check "U19r a failed write of a site that put no credential leaves the credential, a stale .old is never put back" eval '
  d=$(mktemp -d "$T/pv.XXXX"); printf "cred=keep\n" > "$d/preview-auth"; printf "cred=stale\n" > "$d/preview-auth.old"
  "$BASH" -c '"'"'eval "$1"; D=$2; pv_cred_back'"'"' _ "$(agent_fn pv_cred_back)" "$d" 2> /dev/null; grep -qx "cred=keep" "$d/preview-auth"'
check "U19m preview_of and preview_expires are accepted by configure only when it creates the preview" eval '
  sed -n "/^cmd_configure() {/,/^  done <<< /p" "$ROOT/server/tando-agent" | grep "preview_of)\|preview_expires)" | grep -c CONF_CREATE_ONLY | grep -qx 2'
# the client's parser: preview_auth is on or off
pa() { printf 'preview_auth = %s\n' "$1" > "$T/pa.conf"; "$BASH" -c '. "$1/lib/ui.sh"; . "$1/lib/common.sh"; conf_load "$2" && echo "$C_preview_auth"' _ "$ROOT" "$T/pa.conf" 2>&1; }
check "U19n preview_auth = off is read" eq "$(pa off)" off
check "U19o preview_auth = on is read" eq "$(pa on)" on
check "U19p preview_auth = maybe is refused" eval 'pa maybe | grep -q "preview_auth is on or off"'

# ---- B1 prov_detect: tando's own .tando/ (made without its .gitignore by target_guard, dir_lock,
# a failed build, --ref's cache) is not an uncommitted file
pd() { # -> PROV_N of a committed tree holding a bare .tando/
  rm -rf "${T:?}/pd"; mkdir -p "$T/pd/.tando"
  (cd "$T/pd" && export GIT_CONFIG_GLOBAL=/dev/null GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.invalid GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.invalid &&
    git init -q -b main . && echo a > a.txt && git add -A && git commit -q -m m && echo t > .tando/target && [ -z "${1:-}" ] || echo x > "$1" &&
    "$BASH" -c ". \"$ROOT/lib/ui.sh\"; . \"$ROOT/lib/common.sh\"; . \"$ROOT/lib/deploy.sh\"; prov_detect; echo \$PROV_N")
}
needs git "U40a a bare .tando/ in a committed tree is not dirty" eq "$(pd)" 0
needs git "U40b a real untracked file still counts beside it" eq "$(pd new.txt)" 1

# ---- B2 a migration done by a deploy that then failed (its release dropped, state kept) still
# makes a rollback warn: the client's check of the agent's "migx" row (the row itself: srv/status
# TestMigxRows, test/e2e-data.sh M10b)
rs() { # rows... -> the client's schema warning for `rollback` (current = the first rel row)
  printf "%b" "$1" > "$T/fx"
  # shellcheck disable=SC2016
  "$BASH" -c 'eval "$1"; APP=a TMPD=$2 YES=1; note() { echo "$*"; }; agent_raw() { cat "$TMPD/fx"; }
    rollback_schema_check' _ "$(sed -n '/^rollback_schema_check() {/,/^}/p' "$ROOT/bin/tando")" "$T" 2>&1
}
# shellcheck disable=SC2034  # (read in the check's eval)
rel='rel\tc\tverified\t1\t1\nrel\tb\tverified\t0\t0\nrel\ta\tverified\t0\t0\n'
check "U41b the client warns for a dropped migrating release and names its backup" eval '[[ $(rs "${rel}migx\td\tbk-d\tc\n") == *"Release d (a deploy that failed"*"tando backup restore bk-d -a a"* ]]'
warns() { [[ $(rs "$1") == *"is newer than the code"* ]]; }
check "U41c a dropped release made on the target itself (after = b, target b) warns; made on an older one (after = a) does not" eval 'warns "${rel}migx\td\tbk-d\tb\n" && ! warns "${rel}migx\td\tbk-d\ta\n"'
check "U41d without a migx row there is no warning; a mig row of the current release is one" eval '! warns "$rel" && warns "${rel}mig\tc\tyes\tbk-c\n"'
# after a rollback: C, A (current), Z; X ran on A and was dropped, its after is A (migbase), not the newer C
# shellcheck disable=SC2034  # (read in the check's eval)
relc='rel\tC\tverified\t0\t0\nrel\tA\tverified\t1\t1\nrel\tZ\tverified\t0\t0\n'
check "U41f a failed deploy made on the current release after a rollback (after = A, listed above it: C) warns for a rollback to Z" \
  eval 'warns "${relc}migx\tX\tbk-x\tA\n" && ! warns "$relc"'
check "U41e the warning says a dropped release is no longer listed" eval '[[ $(rs "${rel}migx\td\tbk-d\tc\n") == *"a deploy that failed, so it is no longer listed"* && $(rs "${rel}mig\tc\tyes\tbk-c\n") != *"no longer listed"* ]]'

# ---- B4 the pre-deploy backup failure offers --force / release_backup = off only with a release command (prerel is 0 or 1: test its value, not its emptiness)
check "U42 run-activation's backup failure hint is conditional on prerel being 1" eval '
  ! grep -q "prerel:+ (tando up --force" "$ROOT/server/tando-agent" && grep -q "((prerel)) && echo \" (tando up --force goes on" "$ROOT/server/tando-agent"'

# ---- B6 the symlink checks compare with the resolved release directory (a symlinked /opt/tando/apps)
# shellcheck disable=SC2034  # (read in the check's eval)
b6pat='== "$(readlink -f "$rel")/'
check "U43 assets_link and the writable check compare with the resolved release directory (2 places)" eval '[ "$(grep -cF -e "$b6pat" "$ROOT/server/tando-agent")" = 2 ]'

# ---- UCI1 a deploy key's shared ssh connection (lib/cmd-ci.sh): its control socket is named after
# the key and the host keys, so a later job with another key (same runner, same HOME, within
# ControlPersist) never rides an earlier job's authenticated master. ci_key_ui: a stub.
cip() { # key-file known-hosts -> the ControlPath ci_key_resolve chose
  # shellcheck disable=SC2016
  TMPD=$T/cip TANDO_CONFIG_DIR=$T/cipcfg TANDO_DEPLOY_KEY=$1 TANDO_KNOWN_HOSTS=$2 TANDO_HOST=ci.example.com TANDO_APP=alpha \
    "$BASH" -c '. "$1/lib/ui.sh"; . "$1/lib/common.sh"; . "$1/lib/cmd-ci.sh"; ci_key_ui() { :; }; APP=""
      mkdir -p "$TMPD"; ci_key_resolve; for o in "${SSHO[@]}"; do case $o in ControlPath=*) echo "${o#ControlPath=}";; esac; done' _ "$ROOT"
}
k1=$T/cip-key1 k2=$T/cip-key2   # (key files: TANDO_DEPLOY_KEY may name one; their text is all that counts here)
printf 'one\n' > "$k1"; printf 'two\n' > "$k2"
hk1="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOne" hk2="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITwo"
c11=$(cip "$k1" "$hk1") c21=$(cip "$k2" "$hk1") c12=$(cip "$k1" "$hk2")
check "UCI1a the socket of a deploy key ends in -k<16 hex of the key and host keys>" eval 'case $c11 in */%C-k[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]) true;; *) false;; esac'
check "UCI1b the same key and host keys: the same socket (one job keeps its connection)" eq "$(cip "$k1" "$hk1")" "$c11"
check "UCI1c another key: another socket" test -n "$c21" -a "$c21" != "$c11"
check "UCI1d other host keys: another socket" test -n "$c12" -a "$c12" != "$c11"
# shellcheck disable=SC2016
check "UCI1e socket paths are measured in bytes (a home with é in it)" eq "$(LC_ALL=en_US.UTF-8 "$BASH" -c '. "$1/lib/ui.sh"; . "$1/lib/common.sh"; byte_len "/hé/x"' _ "$ROOT")" 6
d=$(cat "$T/cipcfg/ctl-dir" 2> /dev/null) && [ -n "$d" ] && rm -rf "$d"   # (ctl_dir's private socket directory)

# ---- UCI2 deploy_notice (tando-agent): the alert names branch@commit; a deploy key's provenance
# says "reported by ci-<key>", a SHA-256 commit counts, and "." in a branch is "_" (no chat app
# makes a link of a bare domain in a branch a CI client chose)
echo notify_deploys=on > "$T/alerts.conf"
dn() { # git_ value -> the notice text (S: one key, so an indexed array does in bash 3.2)
  # shellcheck disable=SC2016
  "$BASH" -c 'S[git_r1]=$1; HIST_TOTAL=12; watch_notice() { echo "$3"; }
    eval "$(cat)"; deploy_notice r1 deploy ok' _ "$1" <<< "$(agent_fn deploy_notice | sed "s#/opt/tando/alerts.conf#$T/alerts.conf#")"
}
s40=$(printf 'ab%.0s' $(seq 20)) s64=$(printf 'cd%.0s' $(seq 32))
check "UCI2a an admin's deploy: branch@commit" eq "$(dn "$s40:0:main")" "release r1 live (main@abababa, 12s)"
check "UCI2b a deploy key's: reported by the key" eq "$(dn "$s40:0:pr-7:ci-0123456789ab")" "release r1 live (pr-7@abababa reported by ci-0123456789ab, 12s)"
check "UCI2c a SHA-256 commit" eq "$(dn "$s64:0:main")" "release r1 live (main@cdcdcdc, 12s)"
check "UCI2d a branch with dots: no bare domain" eq "$(dn "$s40:0:reset-at-evil.example/now")" "release r1 live (reset-at-evil_example/now@abababa, 12s)"
check "UCI2e anything else after the branch: no branch at all" eq "$(dn "$s40:0:main:x")" "release r1 live (12s)"

# ---- U44 an app's env: the names of the shell, the loader and systemd's stop values are refused
# (env set, import, staged: env_edit), the names an app's runtime reads are not;
# host setup lists them from an env file written before (names only). Every root command of an
# app's units goes through tando-hook (write_unit, sync_jobs, the shell's unit)
nr() { "$BASH" -c 'eval "$1"; shift; for k; do env_name_refused "$k" && echo "$k"; done' _ "$(agent_fn env_name_refused)" "$@" | tr '\n' ' '; }
check "U44a refused: BASH_ENV BASH_FUNC_x SHELLOPTS BASHOPTS PS4 IFS GLOBIGNORE SERVICE_RESULT EXIT_CODE EXIT_STATUS" \
  eq "$(nr BASH_ENV BASH_FUNC_x SHELLOPTS BASHOPTS PS4 IFS GLOBIGNORE SERVICE_RESULT EXIT_CODE EXIT_STATUS)" \
  "BASH_ENV BASH_FUNC_x SHELLOPTS BASHOPTS PS4 IFS GLOBIGNORE SERVICE_RESULT EXIT_CODE EXIT_STATUS "
check "U44b an app's own: LD_PRELOAD LD_LIBRARY_PATH GCONV_PATH ENV NODE_OPTIONS PYTHONPATH PERL5LIB PATH MALLOC_ARENA_MAX BASH GOMAXPROCS" \
  eq "$(nr LD_PRELOAD LD_LIBRARY_PATH GCONV_PATH LOCPATH ENV NODE_OPTIONS PYTHONPATH PERL5LIB PATH MALLOC_ARENA_MAX LDAP_URL BASH GOMAXPROCS DATABASE_URL)" ""
printf '%s\n' 'A="1"' 'BASH_ENV="/x/y"' 'export LD_PRELOAD=/x.so' 'LDAP="z"' '# IFS=x' 'export SHELLOPTS=xtrace' 'PS4="secret-value"' > "$T/u44.env"
check "U44c an env file from before: its refused names, never a value" \
  eq "$("$BASH" -c 'eval "$1"; env_refused_names "$2"' _ "$(agent_fn env_name_refused env_refused_names)" "$T/u44.env")" "BASH_ENV SHELLOPTS PS4"
check "U44d env_edit refuses them before it changes anything" \
  eval 'agent_fn env_edit | grep -q "env_name_refused \"\$k\" && die"'
# U44h-l a line of env set's stdin that is not KEY=value is often a value pasted on its own (or a
# line of a key file): the refusal never echoes it; a name-shaped key with a stray - is named.
# env import (the client) does the same with a line of the file that has no "=".
ee() { # op input -> what env_edit dies with
  printf '%s\n' "$2" | "$BASH" -c 'eval "$1"; die() { echo "$*"; exit 1; }; protected_key() { return 1; }
    env_name_refused() { return 1; }; no_ctrl() { return 0; }; env_edit "$2"' _ "$(agent_fn env_key_shown env_edit)" "$1"
}
check "U44h env set: a value on its own is not shown" eq "$(ee set 'hunter2-s3cret')" "line 1 on stdin is not KEY=value (not shown)"
check "U44i env set: a URL with a password and a = in it is not shown" \
  eval '[ "$(ee set "postgres://u:pw-secret@db.example.com/x?sslmode=require")" = "line 1 on stdin is not KEY=value (not shown)" ]'
check "U44j env set: a hex secret with a = after it is not shown" eq "$(ee set '9f8e7d6c5b4a=')" "line 1 on stdin is not KEY=value (not shown)"
check "U44k env set: a name with a - is named; env unset: a value is not shown" eval '
  [ "$(ee set "MY-KEY=1")" = "bad key: MY-KEY (line 1: a letter or _, then letters, digits or _)" ] &&
  [ "$(ee unset "pw secret!")" = "a line on stdin is not a key (not shown)" ] && [ "$(ee unset "MY-KEY")" = "bad key: MY-KEY" ]'
printf '%s\n' 'A=1' '-----BEGIN KEY-----' 'c2VjcmV0LWtleS1saW5l' > "$T/u44l.env"
# shellcheck disable=SC2016 # (the client's function, run on its own)
ei() { "$BASH" -c 'eval "$1"; die() { echo "$*"; exit 1; }; trim() { echo "$1"; }; env_import "$2"' _ \
  "$(sed -n '/^env_import() {/,/^}/p' "$ROOT/bin/tando")" "$1" | tail -1; }
check "U44l env import: a line without = is refused by its number, its text not shown" \
  eq "$(ei "$T/u44l.env")" "$T/u44l.env, line 2: not KEY=VALUE (not shown; a multi-line value cannot be imported)"
# every "+" or "!" (root, the unit's env kept) in a unit line tando writes is followed by $HOOK (or %s
# with "$HOOK" on that line, never "$AGENT"), in every file that writes units; tando-watch's own unit
# (no app env) is the one exception. A line whose arguments go on the next line fails: fail closed.
priv_lines() {
  local f fs=""
  for f in "$ROOT"/server/*; do [ -f "$f" ] && fs="$fs $f"; done   # (server/legacy is not installed)
  # shellcheck disable=SC2046,SC2086 # (paths of this tree, no spaces)
  grep -nE 'Exec[A-Za-z]+=[-@:|+!]*[+!]' $fs \
    $(find "$ROOT/srv" -name '*.go' ! -name '*_test.go' ! -path '*/tools/*') 2> /dev/null | sed "s#^$ROOT/##"
}
priv_bad() { # < lines from priv_lines
  grep -v '^srv/watch/verbs_install.go:[0-9]*:ExecStartPre=+/bin/mkdir -p -m 0700 /run/tando-watch$' |
    while IFS= read -r l; do
      t=${l#*:*:}
      case $t in *'"$AGENT"'*) echo "$l"; continue;; esac
      # each privileged Exec in the line: $HOOK, or %s with "$HOOK" among the arguments
      echo "$t" | grep -oE 'Exec[A-Za-z]+=[-@:|+!]*[+!][^ ]*' | while IFS= read -r e; do
        case $e in
          *'=+$HOOK'|*'=-+$HOOK'|*'+$HOOK') ;;
          *'+%s'|*'!%s') case $t in *'"$HOOK"'*) ;; *) echo "$l";; esac;;
          *) echo "$l";;
        esac
      done
    done
}
check "U44e every root command of an app's units starts tando-hook (+ and !, every file that writes units)" \
  eval '[ -z "$(priv_lines | priv_bad)" ] && [ "$(priv_lines | grep -c HOOK)" -ge 7 ]'
# (the check itself: it finds a bare "!" and a "+" without the hook)
# shellcheck disable=SC2016 # (unit lines as the agent's source has them)
printf '%s\n' 'server/x:1:x="ExecStartPre=!$AGENT foo"' 'server/x:2:printf "ExecStopPost=+/bin/rm -f %s" "$f"' \
  'server/x:3:printf "ExecCondition=+%s x\n" "$AGENT"' 'server/x:4:printf "ExecCondition=!!%s x\n" "$HOOK"' \
  'server/x:5:printf "ExecStartPre=+%s x \\"' 'server/x:6:echo "ExecStartPre=+$HOOK fw-ctr $A"' > "$T/u44f"
check "U44f the check finds a bare !, a + without the hook, \$AGENT, arguments on the next line" \
  eq "$(priv_bad < "$T/u44f" | cut -d: -f2 | tr '\n' ' ')" "1 2 3 5 "
# root_lines_old (doctor, host setup): units with an app's env whose root command is not tando-hook
mkdir -p "$T/etc/systemd/system"
printf '%s\n' 'EnvironmentFile=/x/env' 'ExecCondition=+/opt/tando/bin/tando-hook wake-admit a1' 'ExecStopPost=-+/opt/tando/bin/tando-hook idle-stopped a1' > "$T/etc/systemd/system/tando-a1.service"
printf '%s\n' 'EnvironmentFile=/x/env' 'ExecStartPost=+/bin/touch /run/tando-wake/a2.up' > "$T/etc/systemd/system/tando-a2.service"
printf '%s\n' 'EnvironmentFile=/x/env' 'ExecStartPre=!/opt/tando/bin/tando-agent job-begin a3 j' > "$T/etc/systemd/system/tando-a3_job-j.service"
printf '%s\n' 'ExecStartPre=+/bin/mkdir -p /run/tando-watch' > "$T/etc/systemd/system/tando-watch.service"
check "U44g root_lines_old names the units of apps with a root command that is not tando-hook (+ and !)" \
  eq "$("$BASH" -c 'eval "$1"; HOOK=/opt/tando/bin/tando-hook; grepq() { grep "$@" > /dev/null; }; root_lines_old' _ "$(agent_fn root_lines_old | sed "s#/etc/#$T/etc/#g")" | tr '\n' ' ')" "tando-a2.service tando-a3_job-j.service "


# ---- U47 preflight_static: an app.conf without a health key is checked at / (index.html), not
# stopped by set -u ("unbound variable")
# (C is an associative array: bash 4 or later, so a SKIP under macOS's bash 3.2)
mkdir -p "$T/ps/rel"; : > "$T/ps/rel/index.html"
if [ "${BASH_VERSINFO[0]}" -ge 4 ]; then
  # shellcheck disable=SC2016 # (the agent's function with stubs, in its own shell)
  # lint: allow RL01 run by bash 4 or later only (the branch above)
  u47=$("$BASH" -c 'set -u; declare -A C=([start]=x); eval "$1"; has_unit() { return 1; }; fail() { echo "fail: $*"; exit 1; }
      rel=$2; preflight_static && echo ok' _ "$(agent_fn preflight_static)" "$T/ps/rel" 2>&1)
  check "U47 preflight_static with no health key: / is the release's index.html, under set -u" eq "$u47" ok
else echo "SKIP core-unit: U47 preflight_static with no health key (needs bash 4 or later)"; fi

# ---- U48 ssh_explain: only ssh's own timeouts are "cannot reach"; an agent's reason with "timed
# out" in it (the server answered) is left to be printed as it is
se() { # stderr text -> the explanation, or "none"
  printf '%s\n' "$1" > "$T/se.err"
  # shellcheck disable=SC2016 # (the client's function with stubs, in its own shell)
  "$BASH" -c 'eval "$1"; strip() { cat; }; host_get() { return 1; }; explain() { echo "$1"; }; HOST=h1 TARGET=u@h1.example.com CFG=/x
    ssh_explain "$2" || echo none' _ "$(sed -n '/^ssh_explain() {/,/^}/p' "$ROOT/lib/common.sh")" "$T/se.err"
}
check "U48a ssh's connect and banner timeouts: cannot reach" eval '
  [ "$(se "ssh: connect to host h1.example.com port 22: Operation timed out")" = "cannot reach h1 (h1.example.com, port 22): no answer within 5 s" ] &&
  [ "$(se "Connection timed out during banner exchange")" = "cannot reach h1 (h1.example.com, port 22): no answer within 5 s" ]'
check "U48b a server-side \"timed out\" in the agent's reason is not cannot reach" \
  eq "$(se "tando-agent: another deploy holds the lock: timed out after 30s")" none

# ---- U49 backup drill: the free space it checks is where it unpacks (the app's shared/, which
# may be a file system of its own), never $R/apps
check "U49 cmd_backup_drill checks free space in \$D/shared, where it unpacks, and not in \$R/apps" eval '
  b=$(agent_fn cmd_backup_drill); [ "$(printf "%s\n" "$b" | grep -c "drill_free \"\$D/shared\"")" = 2 ] &&
  printf "%s\n" "$b" | grep -qF "tmp=\$D/shared/.drill-" && ! printf "%s\n" "$b" | grep -qF "\$R/apps"'

# ---- U50 every app unit gets HOST=127.0.0.1 beside PORT (start commands listen on $HOST:$PORT),
# and tando init's Python and Astro start commands use it
check "U50a props puts HOST=127.0.0.1 in the units' env beside PORT" eval 'agent_fn props | grep -qF "envs=\"PORT=\$p HOST=127.0.0.1 "'
# shellcheck disable=SC2016 # ($HOST as lib/build.sh writes it)
check "U50b init: Django, FastAPI, Flask listen on \$HOST; no start command names 127.0.0.1" eval '
  [ "$(grep -cF -e "gunicorn -b \\\$HOST:" -e "--host \\\$HOST " "$ROOT/lib/build.sh")" = 3 ] && ! grep -q "start=\"[^\"]*127[.]0[.]0[.]1" "$ROOT/lib/build.sh"'

# ---- U51 retire_ctl (host setup): control plane mode of tando 0.3.0 is turned off: its sshd
# drop-in (sshd -t must pass without it, else it is put back and setup stops), sudo rule, CA and
# the login of tando-ctl (locked); its data stays. Only what 0.3.0 wrote: other contents are left.
# (sshd, systemctl, getent, usermod, pkill: stubs; $T/rc/calls: what ran)
rc_tree() { # [other]: 0.3.0's files, or files with other contents
  rm -rf "${T:?}/rc"; mkdir -p "$T/rc/r/ctl/store" "$T/rc/ssh/sshd_config.d" "$T/rc/sudo"; : > "$T/rc/ssh/sshd_config"
  if [ "${1:-}" = other ]; then
    echo "AuthorizedPrincipalsCommand /opt/other/bin/gate ctl-principals %s %i" > "$T/rc/ssh/sshd_config.d/50-tando-ctl.conf"
    echo "tando-ctl ALL=(root) NOPASSWD: /opt/other/bin/gate ctl-root" > "$T/rc/sudo/tando-ctl"
    echo "TrustedUserCAKeys $T/rc/r/ctl/ca.pub" > "$T/rc/ssh/sshd_config.d/60-other.conf"
  else
    echo "AuthorizedPrincipalsCommand $T/rc/r/bin/tando-gate ctl-principals %s %i" > "$T/rc/ssh/sshd_config.d/50-tando-ctl.conf"
    echo "tando-ctl ALL=(root) NOPASSWD: $T/rc/r/bin/tando-gate ctl-root" > "$T/rc/sudo/tando-ctl"
  fi
  echo "ssh-ed25519 AAAA" > "$T/rc/r/ctl/ca.pub"
}
rcr() { # sshd-t-rc shell-of-tando-ctl fn -> output of fn, then the stubs' calls
  # shellcheck disable=SC2016 # (the agent's functions with stubs, in their own shell)
  "$BASH" -c 'eval "$1"; T=$2 SRC=$3 SH=$4 R=$2/rc/r RET_SSHD=$2/rc/ssh RET_SUDOERS=$2/rc/sudo RET_CTL_KEEP="$2/rc/r/ctl"
    grepq() { grep "$@" > /dev/null; }; die() { echo "die: $*"; exit 1; }
    sshd() { echo "sshd $*" >> "$T/rc/calls"; return "$SRC"; }; systemctl() { echo "systemctl $*" >> "$T/rc/calls"; }
    getent() { [ -n "$SH" ] && echo "tando-ctl:x:990:990::/nonexistent:$SH"; }
    usermod() { echo "usermod $*" >> "$T/rc/calls"; }; pkill() { echo "pkill $*" >> "$T/rc/calls"; }
    rm -f "$T/rc/calls"; '"$3"'; cat "$T/rc/calls" 2> /dev/null' _ "$(agent_fn retired_ctl_left retired_kept retire_ctl)" "$T" "$1" "$2"
}
rc_tree
check "U51a 0.3.0's leftovers are listed (doctor)" eq "$(rcr 0 "$T/rc/r/bin/tando-gate" retired_ctl_left | tr '\n' '|')" \
  "sshd drop-in $T/rc/ssh/sshd_config.d/50-tando-ctl.conf|sudo rule $T/rc/sudo/tando-ctl|CA $T/rc/r/ctl/ca.pub|login of the user tando-ctl|"
check "U51b turned off: drop-in, sudo rule, CA and the login go, sshd checked and reloaded, the data stays" eval '
  o=$(rcr 0 "$T/rc/r/bin/tando-gate" "retire_ctl; echo \"\$RET_CTL\"")
  [ "$(printf "%s\n" "$o" | head -1)" = "control plane mode (removed in 0.4.0) is now off: sshd drop-in, sudo rule, CA, tando-ctl locked; its data is kept in $T/rc/r/ctl" ] &&
  printf "%s\n" "$o" | grep -qx "sshd -t" && printf "%s\n" "$o" | grep -qx "systemctl reload ssh" &&
  printf "%s\n" "$o" | grep -qx "usermod -L -e 1 -s /usr/sbin/nologin tando-ctl" &&
  [ ! -e "$T/rc/ssh/sshd_config.d/50-tando-ctl.conf" ] && [ ! -e "$T/rc/sudo/tando-ctl" ] && [ ! -e "$T/rc/r/ctl/ca.pub" ] && [ -d "$T/rc/r/ctl/store" ]'
check "U51c ... after which nothing is left to list or do" eval '
  [ -z "$(rcr 0 "" retired_ctl_left)" ] && [ -z "$(rcr 0 "" "retire_ctl; echo \"\$RET_CTL\"" | tr -d "\n")" ]'
rc_tree
check "U51d sshd -t fails without the drop-in: it is put back, setup stops, nothing else changed" eval '
  o=$(rcr 1 "$T/rc/r/bin/tando-gate" retire_ctl)
  printf "%s\n" "$o" | grep -q "^die: control plane mode (removed in 0.4.0) could not be turned off: sshd -t fails" &&
  [ -f "$T/rc/ssh/sshd_config.d/50-tando-ctl.conf" ] && [ -f "$T/rc/sudo/tando-ctl" ] && [ -f "$T/rc/r/ctl/ca.pub" ] && ! printf "%s\n" "$o" | grep -q usermod'
rc_tree other
check "U51e files another program wrote, a CA another sshd file names, a tando-ctl with another shell: left as they are" eval '
  o=$(rcr 0 /opt/other/bin/gate "retire_ctl; echo \"ret=\$RET_CTL\"")
  [ "$o" = "ret=" ] && [ -f "$T/rc/ssh/sshd_config.d/50-tando-ctl.conf" ] && [ -f "$T/rc/sudo/tando-ctl" ] && [ -f "$T/rc/r/ctl/ca.pub" ] &&
  [ -z "$(rcr 0 /opt/other/bin/gate retired_ctl_left)" ]'
check "U51f host setup retires it in the system step; doctor reports leftovers" eval '
  agent_fn cmd_setup | grep -qF "retire_ctl; [[ -z \$RET_CTL ]] || got+=" && agent_fn cmd_doctor | grep -qF "[[ \$EUID == 0 ]] && retired_doctor"'

# ---- U53 hold suspend (an abuse takedown that froze evidence) was removed in 0.4.0: hold takes
# pause only; an app 0.3.0 suspended stays so until release; destroy still removes its evidence
check "U53a hold refuses suspend, and nothing freezes evidence any more" eval '
  [ "$(agent_fn cmd_hold | grep -cF "[[ \$why == pause ]] || die \"hold: pause (suspend was removed in tando 0.4.0)\"")" = 1 ] &&
  [ -z "$(agent_fn hold_evidence)" ] && ! agent_fn cmd_hold | grep -q "evidence"'
check "U53b a suspend held by 0.3.0: its page stays, a pause does not soften it, destroy removes its evidence" eval '
  agent_fn hold_page | grep -qF "is suspended" && agent_fn cmd_hold | grep -qF "[[ \${S[hold]} == suspend && \$why == pause ]] && die" &&
  agent_fn destroy_finish | grep -qF "rm -rf \"/var/lib/tando/ctl/evidence/\$A\""'

# ---- U52 data nodes (removed in 0.4.0): a data node, or a server whose databases are on one, is
# refused by host setup unless data_node=off; that turns it off and keeps the data; configure never
# makes a new, empty database in place of one on a data node. (H is an associative array: bash 4
# or later, so SKIPs under macOS's bash 3.2)
check "U52a host setup checks before anything changes (after the settings are read), configure refuses an app's database on a data node" eval '
  agent_fn cmd_setup | grep -B2 -A2 "retire_data_check \"\$dnoff\"" | grep -q "command -v apt-get" &&
  agent_fn cmd_configure | grep -qF "[[ \${C[database]:-} == postgres && -n \${H[db_host]:-} ]] && die \"\$(retired_db_host_msg)\""'
if [ "${BASH_VERSINFO[0]}" -ge 4 ]; then
  rd() { # host.conf-lines fn -> output
    # shellcheck disable=SC2016 # (the agent's functions with stubs, in their own shell)
    "$BASH" -c 'eval "$1"; T=$2 R=$2/rd RET_UNITS=$2/rd/units RET_DATA_KEEP="$2/rd/data $2/rd/db-ca.pem"; declare -A H=()
      eval "$(grep -E "^RET_HBA_(BEGIN|END)=" "$4")"
      while IFS="=" read -r k v; do [ -n "$k" ] && H[$k]=$v; done <<< "$3"
      grepq() { grep "$@" > /dev/null; }; die() { echo "die: $*"; exit 1; }; save() { echo "saved: $(for k in "${!H[@]}"; do echo "$k=${H[$k]}"; done | sort | tr "\n" " ")"; }
      pgsql() { case "$*" in *hba_file*) echo "$T/rd/pg_hba.conf";; *) echo "pgsql $*" >> "$T/rd/calls";; esac; }
      systemctl() { echo "systemctl $*" >> "$T/rd/calls"; }; chown() { :; }; chmod() { :; }
      '"$2"'' _ "$(agent_fn retired_db_host_msg retire_data_check retired_kept retire_data)" "$T" "$1" "$ROOT/server/tando-agent"
  }
  rm -rf "${T:?}/rd"; mkdir -p "$T/rd/units" "$T/rd/data"
  printf '%s\n' "local all postgres peer" "# >>> tando data node (written by tando: edits inside this block do not last)" \
    "hostssl tando_shop tando_shop 192.0.2.5/32 scram-sha-256" "# <<< tando data node" "host all all 127.0.0.1/32 scram-sha-256" > "$T/rd/pg_hba.conf"
  : > "$T/rd/units/tando-data-renew.timer"
  check "U52b a data node: refused without data_node=off, and the message says how" eval '
    rd "$(printf "role=data\npostgres=yes")" "retire_data_check 0" | grep -q "^die: this server is a data node.*tando host setup <host> data_node=off"'
  check "U52c an app node linked to one: refused, naming 0.3.0 and data_node=off" eval '
    rd "$(printf "db_host=data1\ndb_addr=192.0.2.10")" "retire_data_check 0" | grep -q "^die: this server.s databases are on the data node data1.*stay on tando 0.3.0.*data_node=off"'
  check "U52d a server without either: nothing to refuse" eq "$(rd "postgres=yes" "retire_data_check 0; echo ok")" ok
  check "U52e data_node=off on a data node: its keys, pg_hba block and renewal timer go; restart allowed; the data stays" eval '
    o=$(rd "$(printf "role=data\npostgres=yes\ndata_addrs=10.0.0.5\ndata_tls=provided\ndata_pool_max=20")" "retire_data; echo \"\$RET_DATA\"; echo restart=\$PG_RESTART_OK")
    printf "%s\n" "$o" | grep -qx "saved: postgres=yes " &&
    printf "%s\n" "$o" | grep -qx "data node off (PostgreSQL and pgbouncer back on loopback, its firewall rules and pg_hba lines gone); kept: $T/rd/data" &&
    printf "%s\n" "$o" | grep -qx "restart=1" && [ "$(cat "$T/rd/pg_hba.conf" | tr "\n" "|")" = "local all postgres peer|host all all 127.0.0.1/32 scram-sha-256|" ] &&
    grep -qx "systemctl disable -q --now tando-data-renew.timer" "$T/rd/calls" && grep -q "pg_reload_conf" "$T/rd/calls" && [ ! -e "$T/rd/units/tando-data-renew.timer" ]'
  check "U52f data_node=off on an app node: the link goes from host.conf, the pinned CA stays" eval '
    : > "$T/rd/db-ca.pem"; o=$(rd "$(printf "db_host=data1\ndb_addr=192.0.2.10\ndb_node=app1\npostgres=yes")" "retire_data; echo \"\$RET_DATA\"")
    printf "%s\n" "$o" | grep -qx "saved: postgres=yes " && printf "%s\n" "$o" | grep -q "^the link to the data node data1 removed .*; kept: $T/rd/data $T/rd/db-ca.pem$"'
else echo "SKIP core-unit: U52b-U52f retire_data (needs bash 4 or later)"; fi

# ---- U46 root_reserve (host setup): on ext4 the root file system's reserved blocks are raised to
# 2% when fewer (some cloud images reserve none), never lowered; any other file system is left
# alone. (df, tune2fs and the block-device test: stubs; $T/rr.calls: tune2fs's calls)
rr() { # fstype reserved-blocks -> ROOT_RES, then the tune2fs -m calls
  # shellcheck disable=SC2016 # (the agent's function with stubs, in its own shell)
  "$BASH" -c 'eval "$1"; T=$2 F=$3 RB=$4
    df() { printf "Filesystem Type Mounted on\n/dev/vda1 %s /\n" "$F"; }
    is_blk() { [ "$1" = /dev/vda1 ]; }
    tune2fs() { if [ "$1" = -l ]; then printf "Block count:              10000000\nReserved block count:     %s\n" "$RB"; else echo "tune2fs $*" >> "$T/rr.calls"; fi; }
    rm -f "$T/rr.calls"; root_reserve /; echo "$ROOT_RES"; cat "$T/rr.calls" 2> /dev/null' _ "$(agent_fn root_reserve)
ROOT_RES_PCT=2" "$T" "$1" "$2"
}
check "U46a ext4 with no reserve: raised to 2% with tune2fs -m 2, and said so" \
  eq "$(rr ext4 0)" "$(printf 'root reserve raised to 2%% on /dev/vda1 (it was 0.0%%)\ntune2fs -m 2 /dev/vda1')"
check "U46b ext4 with 1%: raised; with exactly 2% or the usual 5%: kept, never lowered" \
  eval '[ "$(rr ext4 100000 | tail -1)" = "tune2fs -m 2 /dev/vda1" ] && [ "$(rr ext4 200000)" = "root reserve 2.0% on /dev/vda1" ] && [ "$(rr ext4 500000)" = "root reserve 5.0% on /dev/vda1" ]'
check "U46c not ext4 (xfs, the test container's overlay): nothing changed, said so" \
  eval '[ "$(rr xfs 0)" = "root reserve: xfs file system, left as it is" ] && [ "$(rr overlay 0)" = "root reserve: overlay file system, left as it is" ]'
check "U46d host setup runs it on / and prints it in the apps step (CORE_DETAIL)" \
  eval 'agent_fn core_protect | grep -qF "root_reserve /" && agent_fn core_protect | grep -qF "CORE_DETAIL+=\"; \$ROOT_RES\""'

# ---- U54 host setup: every setting the server takes, the client passes on (it refused
# pg_overcommit=, studio_mem_high= and skew_window_max= as "bad setting" before the server saw
# them). The keys are read from the agent's cmd_setup; each needs a valid sample here, so a new
# server setting the client does not know fails this check. (host_use and host_check: stubs)
hs() { # settings... -> "ok", or the client's refusal
  # shellcheck disable=SC2016 # (the client's function with stubs, in its own shell)
  "$BASH" -c 'eval "$1"; shift
    host_use() { :; }; usage_err() { echo "refused: $1"; exit 2; }; host_check() { echo ok; return 1; }   # (its second call prints)
    cmd_host setup h "$@"' _ "$(fn_in "$ROOT/bin/tando" cmd_host)" "$@" 2>&1
}
hs_sample() { # key -> a valid setting of it (as the client is given it)
  case $1 in
    app_max_mb) echo app_max_mb=2048;; apps_domain) echo apps_domain=example.com;; awake_max) echo awake_max=auto;;
    backup_drill) echo backup_drill=off;; backup_interval) echo backup_interval=6h;; backup_jobs) echo backup_jobs=2;;
    backup_window) echo backup_window=01:00-05:00;; ci_max_file_mb|ci_max_files|ci_max_mb) echo "$1=10";;
    conn_limit|conn_out|conn_rate|conn_rate_out|dns_rate) echo "$1=100";; data_node) echo data_node=off;;
    domain_tls) echo domain_tls=internal;; idle_awake) echo idle_awake=50;; job_slots) echo job_slots=4;;
    mem_overcommit) echo mem_overcommit=1.5;; node) echo node=24;; origin) echo origin=cloudflare;;
    origin_cert) echo origin_cert=/etc/ssl/c.pem;; origin_key) echo origin_key=/etc/ssl/k.pem;; origin_lock) echo origin_lock=on;;
    pg_max_connections) echo pg_max_connections=200;; pg_overcommit) echo pg_overcommit=on;;
    pg_restart) echo --pg-restart;; pg_stat_statements) echo --pg-stat-statements;;
    podman|postgres|python) echo "$1=yes";; port_max|preflight_max) echo "$1=4999";; port_min|preflight_min) echo "$1=4100";;
    postgres_version) echo postgres_version=17;; public_port) echo public_port=8443;; rate_limit) echo rate_limit=auto;;
    skew_window_max) echo skew_window_max=30d;; stream_close_delay) echo stream_close_delay=5m;;
    studio_mem_high) echo studio_mem_high=512M;; swap) echo swap=no;; tls) echo tls=auto;; ufw) echo ufw=no;;
    uid_max|uid_min) echo "$1=20000";; unit_drop) echo unit_drop=PrivateTmp;; wake_rate) echo wake_rate=30;;
    *) echo "none:$1";;
  esac
}
hs_keys=$(sed -n '/^cmd_setup() {/,/^  done$/p' "$ROOT/server/tando-agent" |
  grep -oE '^      [a-z][a-z_.]*(=[^|)]*)?(\|[a-z][a-z_.]*(=[^|)]*)?)*\)' | tr -d ' )' | tr '|' '\n' | sed 's/=.*//' | sort -u)
hs_bad=""
for k in $hs_keys; do
  s=$(hs_sample "$k")
  case $s in none:*) hs_bad="$hs_bad $k (no sample in U54)";; *) [ "$(hs "$s")" = ok ] || hs_bad="$hs_bad $s";; esac
done
check "U54a the agent's host setup keys were found (the extraction still reads cmd_setup)" eval '[ "$(echo $hs_keys | wc -w)" -ge 40 ]'
check "U54b every setting the server takes passes the client:${hs_bad:- all}" eq "$hs_bad" ""
check "U54c the ones the server reads by prefix: logs, profiles, care" eq \
  "$(hs journal_max=500M log_max=50M access_keep=14 request_log_max=100M profile.small=memory=256M care=off)" ok
check "U54d a setting nobody takes is still refused before the server is asked" eq "$(hs colour=blue)" "refused: bad setting: colour=blue"

# ---- U55 adopt forget: tando lets go of an adopted app without starting anything. Refused while
# a unit of it runs or is enabled (tando's or the hand-written one) or its user has processes;
# otherwise tando's units, slice and the app's directory go, the data, the env file and the
# hand-written unit file stay, and nothing is started. (systemctl, pgrep and the agent's side
# effects: stubs; $T/sc lists the systemctl calls. Namerefs: bash 4.3 or later)
if [ "${BASH_VERSINFO[0]}" -ge 5 ] || { [ "${BASH_VERSINFO[0]}" = 4 ] && [ "${BASH_VERSINFO[1]}" -ge 3 ]; }; then
  af() { # active-units enabled-units procs [plan]: adopt-forget of shop; its output and rc
    rm -rf "${T:?}/af"; mkdir -p "$T/af/apps/shop/releases/r1" "$T/af/adopt/shop" "$T/af/etc/systemd/system" "$T/af/data" "$T/af/opt"
    printf 'adopted_from=shop\nuser=shopuser\ndata_dir=%s\nport=3100\n' "$T/af/data" > "$T/af/apps/shop/app.conf"
    echo phase=idle > "$T/af/apps/shop/state"
    printf 'f.unit=shop\nf.link=%s\nf.link_target=%s\n' "$T/af/opt/current" "$T/af/opt/rel-hand" > "$T/af/adopt/shop/record"
    for u in tando-shop.service tando-shop_worker-bot.service shop.service; do echo x > "$T/af/etc/systemd/system/$u"; done
    echo db > "$T/af/data/db.json"; echo K=v > "$T/af/data/env"; ln -s "$T/af/apps/shop/releases/r1" "$T/af/opt/current"; : > "$T/sc"
    # shellcheck disable=SC2016 # (the helper's functions with stubs, in their own shell)
    R=$T/af ACT="$1" ENA="$2" PROCS="$3" SC="$T/sc" "$BASH" -c 'eval "$1"; shift
      declare -A C S F J0; AD=$R/adopt LOGS=/nonexistent
      need_root() { :; }; audit() { echo "audit $*" >> "$SC"; }; lock() { :; }; fw_sync() { :; }; units_unload() { :; }
      app_slice() { echo "tando-$A.slice"; }
      app_units() { echo "tando-${A}_worker-bot.service"; }
      systemctl() { echo "$*" >> "$SC"
        case $1 in
          is-active) [[ " $ACT " == *" $2 "* ]] && echo active || echo inactive;;
          is-enabled) [[ " $ENA " == *" $2 "* ]] && echo enabled || echo disabled;;
        esac; return 0; }
      pgrep() { [[ -n $PROCS ]] && echo 4242; [[ -n $PROCS ]]; }
      cmd_adopt_forget shop "$@"; echo "rc=$?"' _ \
      "$({ fn_in "$ROOT/server/tando-agent" die valid_app load app_vars; fn_in "$ROOT/server/tando-adopt" rec_load forget_blockers cmd_adopt_forget; } |
        sed "s#/etc/#$T/af/etc/#g; s#/var/lib/tando/#$T/af/var/#g")" ${4:+"$4"} 2>&1
  }
  o=$(af "" "" "")
  check "U55a quiet: forgotten; tando's units and the app's directory go" eval '
    [[ $o == *forgotten=shop* && $o == *rc=0* && ! -e $T/af/apps/shop && ! -e $T/af/etc/systemd/system/tando-shop.service &&
       ! -e $T/af/etc/systemd/system/tando-shop_worker-bot.service ]]'
  check "U55b kept: the data and env file, the hand-written unit file, the user; the link back at its recorded target" eval '
    [[ -f $T/af/data/db.json && -f $T/af/data/env && -f $T/af/etc/systemd/system/shop.service && $o == *kept_user=shopuser* &&
       $(readlink "$T/af/opt/current") == "$T/af/opt/rel-hand" && -f $(ls "$T"/af/adopt/shop/record.forgotten-* | head -1) ]]'
  check "U55c nothing started or enabled; the run is audited" eval '! grep -qE "^(start|restart|enable|reload-or-restart) " "$T/sc" && grep -qx "audit adopt-forget shop" "$T/sc"'
  o=$(af "tando-shop_worker-bot.service" "" "")
  check "U55d a worker running: refused, nothing removed" eval '[[ $o == *"not quiet"* && $o == *"worker-bot.service is active"* && -d $T/af/apps/shop && -f $T/af/etc/systemd/system/tando-shop.service ]]'
  o=$(af "" "shop.service" "")
  check "U55e the hand-written unit enabled (it would start at boot): refused" eval '[[ $o == *"shop.service is enabled"* && -d $T/af/apps/shop && -f $T/af/adopt/shop/record ]]'
  o=$(af "" "" 1)
  check "U55f a process of its user: refused" eval '[[ $o == *"processes of shopuser"* && -d $T/af/apps/shop ]]'
  o=$(af "tando-shop.service" "" "" plan)
  check "U55g plan: the blockers and what would go; nothing changed, not audited" eval '
    [[ $o == *"blocker=tando-shop.service is active"* && $o == *unit=tando-shop.service* && $o == *keep_data=* && -d $T/af/apps/shop ]] &&
    ! grep -q "^audit" "$T/sc"'
else echo "SKIP core-unit: U55 adopt forget (needs bash 4.3 or later)"; fi
check "U55h the agent hands adopt-forget to the adopt helper, and it keeps running when the ssh session drops" eval '
  grep -q "^  adopt-scan|.*|adopt-forget)$" "$ROOT/server/tando-agent" && grep -q "^  configure|rollback|.*|adopt-forget[|)]" "$ROOT/server/tando-agent"'

# ---- U56 the stage drops what the build no longer has, excluded paths too: rsync --delete leaves
# an excluded path alone, so a data directory or a .env an earlier build staged went up with every
# deploy. A --keep path (filled by a later sync) stays as it is.
rm -rf "${T:?}/sd"; mkdir -p "$T/sd/src/app/sub" "$T/sd/src/data" "$T/sd/dst/data" "$T/sd/dst/old" "$T/sd/dst/public" "$T/sd/dst/app/.git" \
  "$T/sd/dst/app/sub/node_modules/fsevents" "$T/sd/dst/.tando"
echo 1 > "$T/sd/src/app/f"; echo live > "$T/sd/src/data/db.json"; echo x > "$T/sd/dst/data/db.json"; echo e > "$T/sd/dst/.env.local"
echo p > "$T/sd/dst/public/logo.png"; echo e > "$T/sd/dst/public/.env.x"; echo s > "$T/sd/dst/.tando/x"
"$BASH" -c '. "$1/lib/common.sh"; . "$1/lib/build.sh"; sync_dir "$2/src" "$2/dst" --exclude=.git "--exclude=.env*" --exclude=/data \
  --exclude=node_modules/fsevents --exclude=/.tando --keep=/public' _ "$ROOT" "$T/sd" > /dev/null 2>&1
needs rsync "U56a sync_dir: a stale excluded data directory, .env, .git, fsevents and .tando go; an old folder goes; the staged files are there" eval '
  [ ! -e "$T/sd/dst/data" ] && [ ! -e "$T/sd/dst/old" ] && [ ! -e "$T/sd/dst/.env.local" ] && [ ! -e "$T/sd/dst/app/.git" ] &&
  [ ! -e "$T/sd/dst/app/sub/node_modules/fsevents" ] && [ ! -e "$T/sd/dst/.tando" ] && [ -f "$T/sd/dst/app/f" ]'
needs rsync "U56b sync_dir: a --keep path stays as it was, excluded names inside it too (its own sync cleans it)" eval '
  [ -f "$T/sd/dst/public/logo.png" ] && [ -f "$T/sd/dst/public/.env.x" ]'
check "U56c Next keeps .next/static and public for their own syncs; a workspace member its node_modules" eval '
  grep -qF -- "--keep=/.next/static --keep=/public --exclude=/.next/cache" "$ROOT/lib/build.sh" &&
  grep -qF -- "--exclude=/tando.conf --keep=/node_modules" "$ROOT/lib/build.sh"'

# ---- U57 pre-flight sharp check: a sharp that does not load refuses a Next.js release, except when
# the build sets images.unoptimized (in .next/required-server-files.json): Next never loads it.
# (node, the sandboxed run and curl: stubs; the copy "does not load")
if [ "${BASH_VERSINFO[0]}" -ge 4 ]; then
  ni() { # unoptimized(true|false) -> next_images's result and its reason
    rm -rf "${T:?}/ni"; mkdir -p "$T/ni/.next" "$T/ni/node_modules/sharp" "$T/ni/node_modules/next"
    echo '{}' > "$T/ni/node_modules/sharp/package.json"
    printf '{"version":1,"config":{"images":{"loader":"default","unoptimized":%s}}}' "$1" > "$T/ni/.next/required-server-files.json"
    # shellcheck disable=SC2016 # (the agent's function with stubs, in its own shell)
    "$BASH" -c 'eval "$1"; declare -A C=()
      node() { :; }; mono() { MONO=1; }; health_path() { echo /; }; curl() { :; }
      as_app_unit() { printf "bad\t%s/node_modules/sharp\tnext\tCould not load the sharp module using the linux-x64 runtime\n" "$4"; }
      if next_images 4100 "$2"; then echo "rc=0"; else echo "rc=1 $PROBE_WHY"; fi' _ "$(fn_in "$ROOT/server/tando-agent" next_images grepq)" "$T/ni" 2>&1
  }
  o=$(ni false)
  check "U57a a sharp that does not load: the release is refused" eval '[[ $o == "rc=1 the image optimiser cannot start: sharp does not load"* ]]'
  o=$(ni true)
  check "U57b images.unoptimized: the sharp check is skipped" eq "$o" rc=0
else echo "SKIP core-unit: U57 next_images (needs bash 4 or later)"; fi

# ---- U58 host setup postgres=yes on a fresh server: pg_protect writes its drop-in without the
# shell's "No such file or directory" for the one that is not there yet (2> /dev/null came after
# the input redirection); and the lint rule that finds that order (RL17)
rm -rf "${T:?}/pgp"; mkdir -p "$T/pgp"
# shellcheck disable=SC2016,SC2034 # (the agent's functions with stubs, in their own shell; pgp_err: read by U58a's eval)
pgp_err=$("$BASH" -c 'eval "$1"; PG_DROPIN=$2/d/tando.conf; systemctl() { :; }; pg_protect && cat "$PG_DROPIN" > /dev/null' _ \
  "$(fn_in "$ROOT/server/tando-agent" write_if_changed pg_protect)" "$T/pgp" 2>&1 > /dev/null)
check "U58a pg_protect on a server without its drop-in: written, nothing on stderr" eval '[ -z "$pgp_err" ] && [ -f "$T/pgp/d/tando.conf" ]'
printf '%s\n' '#!/bin/bash' 'set -u' 'v=$(cat < "$1" 2> /dev/null)' 'w=$(cat 2> /dev/null < "$1")' 'x=$(cat < /dev/null 2> /dev/null)' > "$T/pgp/rl17.sh"
check "U58b lint RL17: the input file before 2> /dev/null is found, the right order and /dev/null are not" eq \
  "$(cd "$T/pgp" && perl "$ROOT/test/lint.pl" rules rl17.sh | awk -F'\t' '$5 == "RL17" { print $2 }' | tr '\n' ' ')" "3 "

# ---- U59 Caddy's hold retries only a connection that could not be made: a GET the app already
# got (one that crashes it) is never sent again to the restarted process
# shellcheck disable=SC2016 # (the agent's function, in its own shell)
cpy() { "$BASH" -c 'eval "$1"; shift; caddy_proxy "$@"' _ "$(fn_in "$ROOT/server/tando-agent" caddy_proxy)" "$@" 2> /dev/null; }
check "U59a held: lb_try_duration, and lb_retry_match with no method" eval \
  "cpy '' 127.0.0.1:4101 15 30 | grep -qx '		lb_try_duration 15s' &&
   cpy '' 127.0.0.1:4101 15 30 | tr '\n' '|' | grep -qF '		lb_retry_match {|			method NONE|		}|'"
check "U59b not held (the cold proxy): no retry block" eval "! cpy @tandocold 127.0.0.1:4101 '' 30 | grep -q lb_retry"

# ---- U60 doctor: a session_preload_libraries (or local_) naming a library that is not installed
# (a package upgraded or removed) makes every new connection to that database fail: one fail row
# each, with the statement that removes it; quoted lists and $libdir are read as PostgreSQL does
if [ "${BASH_VERSINFO[0]}" -ge 4 ]; then
  rm -rf "${T:?}/ppl"; mkdir -p "$T/ppl/lib"; : > "$T/ppl/lib/vector.so"; : > "$T/ppl/lib/auto_explain.so"
  ppl() { # rows (\n and \037 as printf) -> the doctor's rows
    # shellcheck disable=SC2016 # (the agent's function with stubs, in its own shell)
    printf "$1" | "$BASH" -c 'eval "$1"; row() { echo "$2|$3|$4"; }; pg_preload_rows "$2"' _ "$(fn_in "$ROOT/server/tando-agent" pg_preload_rows)" "$T/ppl/lib"
  }
  check "U60a installed ones: one ok row" eq "$(ppl 'shop\037\037session_preload_libraries="vector", $libdir/auto_explain\n')" \
    "ok|postgresql libraries|2 preloaded per session, all installed"
  check "U60b a missing one on a database: fail, named, with ALTER DATABASE ... RESET" eval '
    ppl "shop\037\037session_preload_libraries=\"postgis-3\", vector\n" | grep -qx "fail|postgresql libraries|database shop: session_preload_libraries names postgis-3, which is not installed (not in $T/ppl/lib): .*ALTER DATABASE shop RESET session_preload_libraries"'
  check "U60c a role in a database, and the server itself: their own statements" eval '
    o=$(ppl "shop\037app\037local_preload_libraries=gone\n\037\037session_preload_libraries=gone2\n")
    [[ $o == *"database shop, role app: local_preload_libraries names gone,"*"ALTER ROLE app IN DATABASE shop RESET local_preload_libraries"* &&
       $o == *"the server: session_preload_libraries names gone2,"*"ALTER SYSTEM RESET session_preload_libraries"* && $o != *"|ok|"* ]]'
  check "U60d none set: no row" eq "$(ppl '')" ""
else echo "SKIP core-unit: U60 pg_preload_rows (needs bash 4 or later)"; fi

# ---- U61 resources: the live release's limits without a new release. Checked (keys, values, the
# worker, admission) before anything is written; written to app.conf and the live release's record;
# the app restarts; one that does not answer gets the old limits back
if [ "${BASH_VERSINFO[0]}" -ge 5 ] || { [ "${BASH_VERSINFO[0]}" = 4 ] && [ "${BASH_VERSINFO[1]}" -ge 3 ]; }; then
rs_reset() {
  rm -rf "${T:?}/rs"; mkdir -p "$T/rs/apps/shop/start" "$T/rs/apps/other"
  printf 'recipe=node\nport=4100\nmemory=256M\nworker.bot=node bot.js\nworker.bot.memory=128M\n' > "$T/rs/apps/shop/app.conf"
  printf 'current=20260101-000000\n' > "$T/rs/apps/shop/state"
  printf 'recipe=node\nmemory=512M\n' > "$T/rs/apps/other/app.conf"
  : > "$T/rs/log"
}
# rs [VIA=0|1] [OC=overcommit] args...: cmd_resources shop args, with systemd and Caddy stubbed
# shellcheck disable=SC2016
rs() {
  R=$T/rs VIA=${VIA:-0} OC=${OC:-} "$BASH" -c 'eval "$1"; shift
    declare -A S=() C=() H=(); if [[ -n $OC ]]; then echo "mem_overcommit=$OC" > "$R/host.conf"; else rm -f "$R/host.conf"; fi
    fp() { :; }; meta_grp() { return 1; }; meta_mode() { :; }; need_root() { :; }; recover() { :; }; lock() { :; }; held_refuse() { :; }; st() { echo "st $*" >> "$R/log"; }
    app() { A=$1 D=$R/apps/$1; load "$D/app.conf" C; load "$D/state" S; }
    profile_apply() { :; }; app_unit() { echo "tando-$A.service"; }
    mem_cap() { echo "${C[memory]:-256M}"; }
    worker_names() { local k; for k in "${!C[@]}"; do [[ $k == worker.* && $k != worker.*.* ]] && echo "${k#worker.}"; done; }
    start_snap() { conf_text C > "$D/start/$1"; }
    conf_put() { save "$D/app.conf" C || return 1; echo "conf_put memory=${C[memory]:-}" >> "$R/log"; }
    restart_app() { echo "restart memory=${C[memory]:-}" >> "$R/log"; }
    workers_follow() { echo "workers $*" >> "$R/log"; }
    via_caddy() { return "$VIA"; }
    cmd_resources shop "$@"; echo "rc=$?"' _ \
    "$(fn_in "$ROOT/server/tando-agent" die valid_app load save size_mb conf_key conf_text conf_copy mem_caps_mb mem_admit res_text res_show cmd_resources; awk '/^CONF_KEYS_A=\(/,/\)$/' "$ROOT/server/tando-agent"; grep -E "^(RES_KEYS_RE|RES_USAGE|MEM_OVERCOMMIT|IDLE_MB|CONF_KEYS)=" "$ROOT/server/tando-agent")" "$@" 2>&1
}
rs_reset; o=$(rs)
check "U61a no key: the limits are shown, nothing restarts" eval '[[ $o == *memory=256M* && $o == *worker.bot.memory=128M* && $o == *caps_mb=* && $o == *rc=0* && ! -s $T/rs/log ]]'
o=$(rs foo=1)
check "U61b an unknown key is refused" eval '[[ $o == *"unknown resource: foo"* && $o != *rc=0* ]]'
o=$(rs memory=lots)
check "U61c a bad size is refused" eval '[[ $o == *"bad memory: lots"* && $o != *rc=0* ]]'
o=$(rs worker.mail.memory=64M)
check "U61d a worker the app does not have is refused" eval '[[ $o == *"has no worker mail"* && $o != *rc=0* ]]'
o=$(rs memory=256M)
check "U61e the same values: changed=0, nothing written or restarted" eval '[[ $o == *changed=0* && $o == *rc=0* && ! -s $T/rs/log ]]'
o=$(OC=0.01 rs memory=1G)
check "U61f admission: a cap that grows over the limit is refused, app.conf untouched" eval '
  [[ $o == *"memory caps of all apps would be"* && $o != *rc=0* && ! -s $T/rs/log ]] && grep -qx memory=256M "$T/rs/apps/shop/app.conf"'
o=$(OC=0.01 rs memory=128M)
check "U61g a cap that shrinks always passes admission" eval '[[ $o == *changed=1* && $o == *rc=0* ]]'
rs_reset; o=$(rs memory=192M worker.bot.memory=96M tasks=64)
check "U61h changed: app.conf and the live release record take them; app and workers restart; the next deploy is a new release" eval '
  [[ $o == *changed=1* && $o == *restarted=1* && $o == *healthy=1* && $o == *rc=0* ]] &&
  grep -qx memory=192M "$T/rs/apps/shop/app.conf" && grep -qx worker.bot.memory=96M "$T/rs/apps/shop/app.conf" &&
  grep -qx tasks=64 "$T/rs/apps/shop/app.conf" && grep -qx port=4100 "$T/rs/apps/shop/app.conf" &&
  grep -qx memory=192M "$T/rs/apps/shop/start/20260101-000000" &&
  grep -qx "restart memory=192M" "$T/rs/log" && grep -qx "workers all" "$T/rs/log" &&
  grep -qx "st inc_applied " "$T/rs/log"'
o=$(rs memory=default)
check "U61i default drops the key" eval '[[ $o == *changed=1* && $o == *rc=0* ]] && ! grep -q "^memory=" "$T/rs/apps/shop/app.conf"'
rs_reset; o=$(VIA=1 rs memory=64M)
check "U61j no answer through Caddy: the old limits back, restarted with them, the command fails" eval '
  [[ $o == *"does not answer"* && $o == *"old limits are back"* && $o != *rc=0* ]] &&
  grep -qx memory=256M "$T/rs/apps/shop/app.conf" && grep -qx memory=256M "$T/rs/apps/shop/start/20260101-000000" &&
  [[ $(grep -c "^restart " "$T/rs/log") == 2 && $(grep -c "^workers all" "$T/rs/log") == 2 ]]'
rs_reset; printf 'stopped=1\n' >> "$T/rs/apps/shop/state"; o=$(rs memory=128M)
check "U61k a stopped app: written, not started" eval '[[ $o == *changed=1* && $o == *restarted=0* && $o == *rc=0* ]] && ! grep -q "^restart " "$T/rs/log"'
else echo "SKIP core-unit: U61 resources (needs bash 4.3 or later)"; fi
check "U61l audited, and run to its end when the ssh session drops" eval '
  grep -q "^  resources) audit \"\$verb\" \"\${1:-}\";;" "$ROOT/server/tando-agent" &&
  grep -q "|adopt-forget|resources)$" "$ROOT/server/tando-agent"'



# ---- U62 the help overview names only subcommands that exist (it listed host link, removed with
# data nodes in 0.4.0): every "cmd a|b|c" and "cmd [a|b]" of it is in that command's subs
ov_bad=""
for g in $(sed -n '/^@@ overview/,/^@@ [a-z]/p' "$ROOT/lib/help.txt" | grep -oE '[a-z]+ \[?[a-z]+(\|[a-z]+)+' | tr ' ' ':'); do
  c=${g%%:*} subs=" $(grep -A3 "^@@ $c\$" "$ROOT/lib/help.txt" | sed -n 's/^subs: //p' | sed 's/=[^ ]*//g') "
  for sc in $(printf '%s' "${g#*:}" | tr -d '[' | tr '|' ' '); do
    case $subs in *" $sc "*) ;; *) ov_bad="$ov_bad $c $sc;";; esac
  done
done
check "U62a the overview's subcommands all exist:${ov_bad:- yes}" eq "$ov_bad" ""

# ---- U63 lint: a file over LINT_SC_FULL_MAX runs alone, after the batches, without shellcheck's
# data flow analysis (with it shellcheck was OOM-killed on the agent on a 4 GB machine); a run that
# is killed (137) fails the lint, naming the file, instead of reading as a clean file.
# (shellcheck: a stub that logs its arguments; one file is "killed")
if perl -MDigest::SHA -e 1 2> /dev/null; then
rm -rf "${T:?}/lt"; mkdir -p "$T/lt"
printf '%s\n' '#!/bin/bash' 'case " $* " in *" --version "*) echo "version: 0.11.0"; exit 0;; esac' \
  'echo "$*" >> "$LOG"' 'case " $* " in *" $KILL "*) exit 137;; esac' > "$T/lt/sc"; chmod +x "$T/lt/sc"
printf '#!/bin/bash\nset -u\necho hi\n' > "$T/lt/small.sh"
{ printf '#!/bin/bash\nset -u\n'; i=0; while [ $i -lt 40 ]; do echo "echo line $i"; i=$((i + 1)); done; } > "$T/lt/big.sh"
lt() { SHELLCHECK=$T/lt/sc LOG=$T/lt/log KILL=$1 LINT_SC_FULL_MAX=200 "$ROOT/test/lint.sh" --no-cache "$T/lt/small.sh" "$T/lt/big.sh" 2>&1; echo "rc=$?"; }
: > "$T/lt/log"; o=$(lt none)
check "U63a the big file alone with --extended-analysis=false, the small one in full" eval '
  [[ $o == *rc=0* ]] && grep -qx -- "-f gcc -- $T/lt/small.sh" "$T/lt/log" && grep -qx -- "-f gcc --extended-analysis=false -- $T/lt/big.sh" "$T/lt/log"'
o=$(lt "$T/lt/big.sh")
check "U63b a shellcheck killed for memory fails the lint and names the file" eval '[[ $o == *"shellcheck exited 137 on $T/lt/big.sh (killed: out of memory?"* && $o == *rc=2* ]]'
else echo "SKIP core-unit: U63 lint big files (no perl Digest::SHA, which test/lint.sh needs)"; fi

echo "core-unit: $n checks, $nf failed"
[ "$nf" = 0 ]
