#!/bin/bash
# Guardrails for a shared server (docs/COMMANDS.md "Profiles and guardrails"): limit profiles
# (ceilings, mandatory CPU/task/job limits, no workers), outbound mail closed per app, the outbound
# connection rate, per-uid byte counters and their metrics columns, egress_ip (SNAT) and bind_ip
# (the site on one address), the awake governor (awake_max fixed and auto, wake_rate, refusals
# never down) against a crawler that walks the idle apps, and a container app's packets matched
# by its slice (they leave as root).
#
#   test/e2e-guardrails.sh [--reset]     --reset: recreate the server first (only one this suite owns)
#
# Server: TANDO_TEST_NAME / TANDO_TEST_SSH_PORT / TANDO_TEST_HTTP_PORT. About 6 minutes (the
# container part builds examples/container with docker or podman on this machine and installs
# Podman on the server; without either it SKIPs). Output: PASS/FAIL/SKIP lines (docs/TESTING.md).
# shellcheck disable=SC2034  # these variables are read inside the eval'd check strings
set -u
# lint: allow RL03 the suite's own test/lib.sh, as docs/TESTING.md shows
. "$(cd "$(dirname "$0")" && pwd -P)/lib.sh"
t_init guardrails
W=$E/w
AG=/opt/tando/bin/tando-agent

if [ "${1:-}" = --reset ]; then t_server_up --reset || exit 1; else t_server_up || exit 1; fi
t_host_add test
srv() { "$SSH" "$@" 2> /dev/null; }
P='memory=128M,cpu=20%,tasks=200,workers=0,job_timeout=60,job_every=10m,mail_out=off'
"$R" host setup test public_port="$T_HTTP_PORT" "profile.small=$P" conn_rate_out=5 awake_max=2 wake_rate=4 > "$E/setup.out" 2>&1; rc=$?
cat "$E/setup.out" >&2
check "G0 host setup takes a profile, conn_rate_out, awake_max and wake_rate" eval '[ $rc = 0 ] && srv "grep -qx \"profile.small=$P\" /opt/tando/host.conf"'
check "G0b a bad profile is refused, naming the key" eval '! "$R" host setup test "profile.x=memory=1G,disk=2G" > "$E/bad.out" 2>&1 && grep -q "unknown key disk" "$E/bad.out"'

mk() { # app tando.conf-lines...: a copy of examples/hello
  local a=$1; shift
  rm -rf "${W:?}/$a"; mkdir -p "$W"; cp -R "$ROOT/examples/hello" "$W/$a"
  printf 'app = %s\n' "$a" >> "$W/$a/tando.conf"
  for l; do printf '%s\n' "$l" >> "$W/$a/tando.conf"; done
}
up() { (cd "$W/$1" && "$R" up --yes > "$E/up-$1.log" 2>&1); }
code() { curl -s -o /dev/null -w '%{http_code}' --max-time 40 "$(t_url "$1")"; }

# ---- profiles --------------------------------------------------------------------------------
mk gp 'profile = small' 'memory = 256M'
up gp; rc=$?
check "G1 over the profile's memory: refused, saying which limit" eval '[ $rc != 0 ] && grep -q "memory = 256M is over 128M" "$E/up-gp.log"'
mk gp 'profile = small' 'memory = 128M' 'worker.q = node server.js'
up gp; rc=$?
check "G2 a worker where the profile allows none: refused" eval '[ $rc != 0 ] && grep -q "1 workers, the profile allows 0" "$E/up-gp.log"'
mk gp 'profile = small' 'memory = 128M' 'job.often = */1 * * * * | true'
up gp; rc=$?
check "G3 a job more often than job_every: refused" eval '[ $rc != 0 ] && grep -q "often runs every 60s, more often than every 600s" "$E/up-gp.log"'
mk gp 'profile = small' 'memory = 128M' 'job.nightly = 0 3 * * * | true'
up gp; rc=$?
check "G4 within the profile it deploys and answers" eval '[ $rc = 0 ] && [ "$(code gp)" = 200 ]'
sl=$(srv 'systemctl cat tando-gp.slice')
check "G5 the slice (web, workers, jobs) gets the profile's CPU and task limits" eval 'echo "$sl" | grep -qx "CPUQuota=20%" && echo "$sl" | grep -qx "TasksMax=200"'
check "G6 the job's timeout is the profile's ceiling" eval 'srv "systemctl cat tando-gp_job-nightly.service" | grep -qx "TimeoutStartSec=60"'
check "G7 the app's row (inventory) names its profile" eval 'srv "sudo $AG status gp" | grep "^app" | awk -F"\t" "{ print \$NF }" | grep -qx small'
mk gp 'profile = small' 'memory = 128M' 'cpu = 50%'
up gp; rc=$?
check "G8 a cpu over the profile's is refused" eval '[ $rc != 0 ] && grep -q "cpu = 50% is over 20%" "$E/up-gp.log"'
# the admin's settings stay unless cleared: a tando.conf without the profile keeps it
mk gp 'memory = 128M' 'job.nightly = 0 3 * * * | true'
up gp; rc=$?
check "G8b a deploy whose tando.conf has no profile keeps the app's profile" eval '[ $rc = 0 ] && srv "sudo grep -qx profile=small /opt/tando/apps/gp/app.conf"'

# ---- outbound: mail, connection rate, bytes ---------------------------------------------------
mk gq
up gq; rc=$?
check "G9 an app without a profile deploys" eval '[ $rc = 0 ] && [ "$(code gq)" = 200 ]'
# tando resources: the live release's limits without a new release (docs/COMMANDS.md "resources")
mmax() { srv "systemctl show -P MemoryMax tando-$1.service"; }
cur() { srv "sudo sed -n s/^current=//p /opt/tando/apps/$1/state"; }
c0=$(cur gq)
"$R" resources -a gq -H test > "$E/res0.out" 2>&1; rc=$?
cat "$E/res0.out" >&2
check "G9r1 resources shows the limits (tando.conf's memory = 128M)" eval '[ $rc = 0 ] && grep -q "memory  *128M" "$E/res0.out"'
"$R" resources memory=96M tasks=300 -a gq -H test > "$E/res1.out" 2>&1; rc=$?
check "G9r2 resources memory=96M tasks=300: the unit and the slice take them, same release, it answers" eval '
  [ $rc = 0 ] && [ "$(mmax gq)" = 100663296 ] && srv "systemctl cat tando-gq.slice" | grep -qx "TasksMax=300" &&
  [ "$(cur gq)" = "$c0" ] && [ "$(code gq)" = 200 ] && grep -q "memory = 96M" "$E/res1.out"'
check "G9r3 the live release's record has them (a restart or a rollback to it keeps them)" eval '
  srv "sudo grep -qx memory=96M /opt/tando/apps/gq/start/$c0" && srv "sudo grep -qx memory=96M /opt/tando/apps/gq/app.conf"'
"$R" restart -a gq -H test > /dev/null 2>&1
check "G9r4 a restart keeps them" eval '[ "$(mmax gq)" = 100663296 ] && [ "$(code gq)" = 200 ]'
# (an app that does not answer with its new limits: the health check after the restart made to fail)
srv 'sudo install -d -m 700 /run/tando-test; sudo touch /etc/tando-test-server; printf "point=res.check\naction=fail\nverb=resources\napp=gq\n" | sudo tee /run/tando-test/fault > /dev/null'
"$R" resources memory=64M -a gq -H test > "$E/res2.out" 2>&1; rc=$?
cat "$E/res2.out" >&2
check "G9r5 an app that does not answer with the new limits: the command fails, the old ones back, it answers" eval '
  [ $rc != 0 ] && grep -q "old limits are back" "$E/res2.out" && [ "$(mmax gq)" = 100663296 ] && [ "$(code gq)" = 200 ]'
"$R" resources memory=256M -a gp -H test > "$E/res3.out" 2>&1; rc=$?
check "G9r6 over the app's profile: refused before anything changes" eval '[ $rc != 0 ] && grep -q "is over 128M" "$E/res3.out" && [ "$(mmax gp)" = 134217728 ]'
check "G9r7 audited" srv 'sudo grep -q "resources.*gq" /var/log/tando/audit.log'
up gq; rc=$?
check "G9r8 the next deploy takes tando.conf's values again" eval '[ $rc = 0 ] && [ "$(mmax gq)" = 134217728 ]'
cnt() { srv "sudo nft list counter inet tando $1" | sed -n 's/.*packets \([0-9]*\).*/\1/p'; }
as() { # app command: run a bash command as the app's user
  srv "sudo setpriv --reuid=tando-$1 --regid=tando-$1 --clear-groups timeout 4 bash -c '$2'"
}
m0=$(cnt app_mail)
t0=$SECONDS; as gp 'exec 3<>/dev/tcp/192.0.2.1/587'; rmail=$?; dt=$((SECONDS - t0))
m1=$(cnt app_mail)
check "G10 mail_out off (from the profile): a connection to port 587 is refused at once ($m0 -> $m1, ${dt}s)" eval '[ $rmail != 0 ] && [ "$m1" -gt "$m0" ] && [ $dt -lt 3 ]'
check "G11 the mail rule covers 25, 465, 587, 2525 in the inet table (IPv4 and IPv6)" eval 'srv "sudo nft list chain inet tando output" | grep -q "meta skuid $(srv "id -u tando-gp") tcp dport { 25, 465, 587, 2525 }"'
as gq 'exec 3<>/dev/tcp/192.0.2.1/587' > /dev/null 2>&1
check "G12 another app without mail_out off is not blocked by it" eval '[ "$(cnt app_mail)" = "$m1" ]'
r0=$(cnt app_rate)
as gq 'for i in $(seq 40); do (exec 3<>/dev/tcp/192.0.2.1/80) 2> /dev/null & done; wait' > /dev/null 2>&1
r1=$(cnt app_rate)
check "G13 over conn_rate_out new connections a second are refused ($r0 -> $r1)" eval '[ "$r1" -gt "$r0" ]'
gw=$(srv "ip route | awk '/^default/ { print \$3; exit }'")
uq=$(srv "id -u tando-gq")
as gq "exec 3<>/dev/tcp/$gw/1" > /dev/null 2>&1
bytes() { srv "sudo nft list counter inet tando $1" | sed -n 's/.*bytes \([0-9]*\).*/\1/p'; }
check "G14 the app's uid's bytes out and back are counted (out_$uq $(bytes "out_$uq"), in_$uq $(bytes "in_$uq"))" \
  eval '[ "$(bytes "out_$uq")" -gt 0 ] && [ "$(bytes "in_$uq")" -gt 0 ]'
srv 'sudo /opt/tando/bin/tando-metrics sample' > /dev/null; sleep 1
as gq "exec 3<>/dev/tcp/$gw/1" > /dev/null 2>&1
srv 'sudo /opt/tando/bin/tando-metrics sample' > /dev/null
line=$(srv 'sudo tail -1 /var/lib/tando/metrics/gq.tsv')
check "G15 tando-metrics writes the bytes as columns 11 and 12 ($line)" eval 'echo "$line" | awk -F"\t" "NF == 12 && \$11 ~ /^[0-9]+\$/ && \$11 > 0 { ok = 1 } END { exit !ok }"'

# ---- the app's own addresses ----------------------------------------------------------------
dev=$(srv "ip route | awk '/^default/ { print \$5; exit }'")
main=$(srv "ip route get 192.0.2.1 | sed -n 's/.* src \([^ ]*\).*/\1/p'")
extra=${main%.*}.250
srv "sudo ip addr add $extra/32 dev $dev" > /dev/null
mk ge "egress_ip = 198.51.100.7"
up ge; rc=$?
check "G16 egress_ip that is not the server's: refused, listing its addresses" eval '[ $rc != 0 ] && grep -q "is not an address of this server" "$E/up-ge.log"'
mk ge "egress_ip = $main"
up ge; rc=$?
check "G16b egress_ip on the server's main address (every other app's) is refused" eval '[ $rc != 0 ] && grep -q "main address" "$E/up-ge.log"'
mk ge "egress_ip = $extra"
up ge; rc=$?
ue=$(srv "id -u tando-ge")
check "G17 egress_ip: the app's uid's outbound connections are SNATed to it" eval '[ $rc = 0 ] && srv "sudo nft list chain inet tando egress" | grep -q "meta skuid $ue meta nfproto ipv4 counter packets [0-9]* bytes [0-9]* snat ip to $extra"'
as ge "exec 3<>/dev/tcp/$gw/1" > /dev/null 2>&1
check "G18 and the rule matched its connection" eval 'srv "sudo nft list chain inet tando egress" | grep "skuid $ue" | grep -Eq "packets [1-9]"'
mk gf "egress_ip = $extra"
up gf; rc=$?
check "G18b another app cannot take the same egress_ip" eval '[ $rc != 0 ] && grep -q "egress address of another app (ge)" "$E/up-gf.log"'
x0=$(cnt app_egress)
as gq "curl -s -m 3 --interface $extra http://$gw:1/" > /dev/null 2>&1
check "G18c another app's packets from ge's egress address are dropped ($x0 -> $(cnt app_egress))" eval '[ "$(cnt app_egress)" -gt "$x0" ]'
mk gb "bind_ip = $main"
up gb; rc=$?
check "G19 bind_ip on the server's main address (every other site's) is refused" eval '[ $rc != 0 ] && grep -q "main address" "$E/up-gb.log"'
mk gb "bind_ip = $extra"
up gb; rc=$?
inside() { srv "curl -s --max-time 5 -H 'Host: $1.localhost' http://$2/"; }
check "G20 bind_ip: the site answers on that address" eval '[ $rc = 0 ] && inside gb "$extra" | grep -q hello'
check "G21 and not on the others" eval '! inside gb 127.0.0.1 | grep -q hello'
check "G22 the other sites still answer on the server's addresses" eval '[ "$(code gq)" = 200 ] && inside gq 127.0.0.1 | grep -q hello'

# ---- the awake governor: a crawler that walks the idle apps ----------------------------------
for a in gi1 gi2 gi3; do mk "$a" 'idle_stop = 10m'; up "$a" || fail "G23 deploy $a"; done
stopped() { [ "$(srv "systemctl show -P ActiveState tando-$1.service")" = inactive ]; }
for a in gi1 gi2 gi3; do srv "sudo systemctl stop tando-${a}_wake.service tando-$a.service" > /dev/null; done
t_until 20 eval 'stopped gi1 && stopped gi2 && stopped gi3' > /dev/null
srv 'sudo rm -f /run/tando-wake/*.wakes /run/tando-wake/*.cool /run/tando-wake/.full' > /dev/null
crawl=""; for a in gi1 gi2 gi3; do crawl="$crawl$a=$(code "$a") "; done
check "G23 a crawler over 3 idle apps with awake_max=2: two wake, the third gets 503 ($crawl)" \
  eval '[ "$crawl" = "gi1=200 gi2=200 gi3=503 " ]'
check "G24 the 503 says try again later (Retry-After)" eval 'curl -s -D - -o /dev/null --max-time 10 "$(t_url gi3)" | grep -qi "^Retry-After: 60"'
check "G25 the third was not started" stopped gi3
# a burst: three cold requests at once to an idle app, awake_max=2 with two already awake
# (gi1, gi2: not quiet yet): none of them may start, before it would use memory
srv 'sudo /opt/tando/bin/tando-agent wake-check' > /dev/null
for a in gi1 gi2; do [ "$(code "$a")" = 200 ] || true; done
srv 'sudo rm -f /run/tando-wake/.full' > /dev/null
rm -f "$E"/burst.*
for i in 1 2 3; do (code gi3 > "$E/burst.$i" &); done
burst_done() { [ "$(cat "$E"/burst.* 2> /dev/null | wc -c)" -ge 9 ]; }
t_until 40 burst_done > /dev/null
burst=$(for f in "$E"/burst.*; do printf '%s ' "$(cat "$f")"; done)
# (the first gets an error page: its connection was already queued; the rest 503 at once)
check "G25b a cold burst over awake_max starts nothing: refused before the app runs ($burst)" eval 'stopped gi3 && ! echo "$burst" | grep -q 200'
check "G25c and the refused app is not marked down (its unit is not failed)" eval '[ "$(srv "systemctl show -P ActiveState tando-gi3.service")" != failed ] && ! srv "sudo grep -qx down=1 /opt/tando/apps/gi3/state"'
# a minute later the first two have no open connection: the next wake stops the one woken first
srv 'sudo /opt/tando/bin/tando-agent wake-check' > /dev/null
t_until 200 eval '[ "$(code gi3)" = 200 ]' > /dev/null; r=$?
check "G26 once an awake app is quiet (no connection, awake over 60 s) a new wake takes its place" eval '[ $r = 0 ] && t_until 20 stopped gi1'
# wake_rate=4: the fifth wake of one app within a minute is refused for a minute
srv 'sudo rm -f /run/tando-wake/*.wakes' > /dev/null
rates=""; for i in 1 2 3 4 5; do
  srv "sudo systemctl stop tando-gi2_wake.service tando-gi2.service" > /dev/null; t_until 15 stopped gi2 > /dev/null
  rates="$rates$(code gi2) "
done
check "G27 an app woken more than wake_rate times a minute answers 503 while cooling ($rates)" eval 'case "$rates" in *503*) true;; *) false;; esac'
# every idle app asleep, the governor's markers gone
sleep_all() {
  for a in gi1 gi2 gi3; do srv "sudo systemctl stop tando-${a}_wake.service tando-$a.service" > /dev/null; done
  t_until 20 eval 'stopped gi1 && stopped gi2 && stopped gi3' > /dev/null
  srv 'sudo rm -f /run/tando-wake/*.wakes /run/tando-wake/*.cool /run/tando-wake/*.refused /run/tando-wake/.full' > /dev/null
}
# awake_max=auto on a host whose always-on caps fill RAM x mem_overcommit (here a tiny
# mem_overcommit): the caps leave one slot, but the memory is free, so the idle apps all wake
"$R" host setup test awake_max=auto mem_overcommit=0.01 wake_rate=30 > "$E/setup-auto.out" 2>&1; rc=$?
sleep_all
crawl=""; for a in gi1 gi2 gi3; do crawl="$crawl$a=$(code "$a") "; done
check "G34 awake_max=auto, caps for 1 but memory free: every idle app wakes ($crawl)" eval '[ $rc = 0 ] && [ "$crawl" = "gi1=200 gi2=200 gi3=200 " ]'
# an explicit awake_max=1 is honoured exactly: gi1 wakes (and, just woken, may not be stopped for
# another), gi2's wake is refused before it starts
"$R" host setup test awake_max=1 mem_overcommit=1.5 > "$E/setup-one.out" 2>&1; rc=$?
sleep_all
c1=$(code gi1); c2=$(code gi2)
check "G35 awake_max=1: one idle app wakes, the next is refused before it starts ($c1 $c2)" eval '[ $rc = 0 ] && [ "$c1" = 200 ] && [ "$c2" != 200 ] && stopped gi2'
check "G36 its next requests get 503 with Retry-After at once" eval 'curl -s -D - -o /dev/null --max-time 10 "$(t_url gi2)" | tr -d "\r" | grep -q "^Retry-After: 60" && [ "$(code gi2)" = 503 ]'
# refused wakes in quick succession (what the wake socket does for requests that race .full):
# each is a skipped start of the unit; past its start limit (5 in 60 s) the unit failed, and
# tando-down@ marked the app down
srv 'for i in 1 2 3 4 5 6 7; do sudo systemctl start tando-gi2.service; done' > /dev/null
sleep 3   # (a wait: tando-down@ and the 2 s reset would act within it)
res=$(srv 'systemctl show -P ActiveState,Result tando-gi2.service | tr "\n" " "')
check "G37 refused wakes never fail the unit nor mark the app down: it is idle ($res)" eval '
  case "$res" in failed*) false;; *) true;; esac &&
  ! srv "sudo grep -qx down=1 /opt/tando/apps/gi2/state" &&
  [ "$(srv "sudo $AG status gi2" | awk -F"\t" "\$1 == \"app\" { print \$3 }")" = idle ]'
# once the awake app stops, the slot is free: .full goes and the next request wakes the refused app
srv "sudo systemctl stop tando-gi1_wake.service tando-gi1.service" > /dev/null; t_until 20 stopped gi1 > /dev/null
t_until 40 eval '[ "$(code gi2)" = 200 ]' > /dev/null; r=$?
check "G38 a slot freed: the refused app wakes on its next request" eval '[ $r = 0 ]'

# ---- container apps: matched by their slice ---------------------------------------------------
if command -v docker > /dev/null 2>&1 || command -v podman > /dev/null 2>&1; then
  "$R" host setup test public_port="$T_HTTP_PORT" podman=yes > "$E/setup-podman.out" 2>&1 || skip "G28 podman could not be installed (network?)"
  # (a name with a dash: its slice is tando-g\x2dc.slice)
  rm -rf "${W:?}/g-c"; cp -R "$ROOT/examples/container" "$W/g-c"
  sed -i.bak 's/^app = .*/app = g-c/' "$W/g-c/tando.conf"; rm -f "$W/g-c/tando.conf.bak"
  printf 'mail_out = off\n' >> "$W/g-c/tando.conf"
  up g-c; rc=$?
  port=$(srv "sudo sed -n 's/^port=//p' /opt/tando/apps/g-c/app.conf")
  check "G28 a container app's slice has its rules (chain containers)" eval '[ $rc = 0 ] && srv "sudo nft list chain inet tando containers" | grep -F -e "tando-g\\x2dc.slice" -e "tando-g-c.slice" | grep -q "tcp dport { 25, 465, 587, 2525 }"'
  check "G28b its units (app, pre-flight, env check) load the rules before they start, and fail without them" eval 'srv "systemctl cat tando-g-c.service" | grep -q "^ExecStartPre=+/opt/tando/bin/tando-hook fw-ctr g-c\$"'
  m0=$(cnt app_mail)
  srv "sudo podman exec tando-g-c-$port sh -c 'nc -w 4 192.0.2.1 25 < /dev/null'" > /dev/null
  m1=$(cnt app_mail)
  check "G29 a connection from inside the container is refused by the app's mail rule ($m0 -> $m1)" eval '[ "$m1" -gt "$m0" ]'
  x0=$(cnt app_meta)
  t0=$SECONDS; srv "sudo podman exec tando-g-c-$port sh -c 'nc -w 5 169.254.169.254 80 < /dev/null'" > /dev/null; dt=$((SECONDS - t0))
  check "G30 the metadata address is refused from inside the container ($x0 -> $(cnt app_meta), ${dt}s)" eval '[ "$(cnt app_meta)" -gt "$x0" ] && [ $dt -lt 5 ]'
  srv "sudo systemctl restart tando-g-c.service" > /dev/null
  m0=$(cnt app_mail)
  t_until 30 eval 'srv "sudo podman exec tando-g-c-$port true"' > /dev/null
  srv "sudo podman exec tando-g-c-$port sh -c 'nc -w 4 192.0.2.1 25 < /dev/null'" > /dev/null
  check "G31 after a restart of the app (a new slice id) its rules still match" eval '[ "$(cnt app_mail)" -gt "$m0" ]'
  # nftables restarted (everything flushed): tando-firewall loads the container chain again
  srv "sudo systemctl restart nftables.service" > /dev/null 2>&1 || srv "sudo systemctl restart tando-firewall.service" > /dev/null
  t_until 20 eval 'srv "sudo nft list chain inet tando containers" | grep -qF -e "tando-g\\x2dc.slice" -e "tando-g-c.slice"' > /dev/null; r=$?
  check "G32 after nftables is restarted the running container's rules are back" eval '[ $r = 0 ]'
  # a reload of nftables runs its config, which flushes everything: tando's rules come back with it
  srv "sudo systemctl reload nftables.service" > /dev/null 2>&1; rr=$?
  t_until 20 eval 'srv "sudo nft list chain inet tando containers" | grep -qF -e "tando-g\\x2dc.slice" -e "tando-g-c.slice" && srv "sudo nft list chain inet tando output" | grep -q "skuid"' > /dev/null; r=$?
  check "G32b after nftables is reloaded every tando rule is back (reload rc $rr)" eval '[ $r = 0 ]'
  # fail closed: with the rules not loadable (nft gone for a moment) the container does not start
  srv "sudo mv /usr/sbin/nft /usr/sbin/nft.off; sudo systemctl restart tando-g-c.service" > /dev/null 2>&1; r=$?
  st=$(srv "systemctl show -P ActiveState tando-g-c.service")
  srv "sudo mv /usr/sbin/nft.off /usr/sbin/nft; sudo systemctl reset-failed tando-g-c.service; sudo systemctl start tando-g-c.service" > /dev/null 2>&1
  check "G33 without its rules a container app does not start (fail closed: $st)" eval '[ "$st" != active ]'
else
  skip "G28 container apps: no docker or podman here to build examples/container"
fi

for a in gp gq ge gf gb gi1 gi2 gi3 g-c; do "$R" destroy -a "$a" -H test --purge --yes > /dev/null 2>&1; done
srv "sudo ip addr del $extra/32 dev $dev" > /dev/null
t_done
