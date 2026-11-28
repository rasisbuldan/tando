#!/bin/bash
# test/e2e-progress.sh: the --progress-fd stream (docs/COMMANDS.md, "Progress stream") against the
# test server, line for line (the release id replaced by ID):
#   G1  deploy --ref --wait: prepare, build, stage, upload, release, copy .. soak, done, verified;
#       the build writes forged lines to every descriptor from 3 to 30: none reaches the stream
#   G2  the same upload again: already_live
#   G3  a failed build: build, build_failed
#   G4  another client's upload lease, and another deploy from the folder: refused=busy, nothing deployed
#   G5  rollback: running, the release rolled back to, done, ok; restart: running, done, ok
#   G6  the reader goes away after its first line (tando mcp exited): the deploy still goes live
#   G7  the usual output has no stream line
# bash 3.2 compatible.
set -u
# lint: allow RL03 the suite's own test/lib.sh, as docs/TESTING.md shows
. "$(cd "$(dirname "$0")" && pwd -P)/lib.sh"
t_init e2e-progress   # work dir: test/.<suite>-<server>, or $T_WORK (all.sh)
srv() { "$SSH" "$@"; }
t_server_up --reset || exit 1
t_host_add test
"$R" host setup test public_port="$T_HTTP_PORT" >&2 || exit 1

export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.invalid GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.invalid
export TMPDIR=$E/tmp; mkdir -p "$TMPDIR"
A=$E/w/pgdemo
g() { git -C "$A" "$@"; }
get() { curl -s -m 5 "$(t_url pgdemo "$1")"; }
newest() { (cd "$A" && "$R" releases --json) | python3 -c 'import json,sys; print(json.load(sys.stdin)["releases"][0]["id"])'; }
cur_rel() { (cd "$A" && "$R" releases --json) | python3 -c 'import json,sys; print([r["id"] for r in json.load(sys.stdin)["releases"] if r["current"]][0])'; }
# run <name> args...: tando <args> in the project with the stream on fd 3 into $E/<name>.pg; the
# stream as one line, the id replaced, in $E/<name>.seq; status returned
run() {
  local n=$1 rc; shift
  (cd "$A" && "$R" "$@" --progress-fd 3 3> "$E/$n.pg") > "$E/$n.out" 2>&1; rc=$?
  cat "$E/$n.out" >&2
  sed 's/^release=[0-9-]*$/release=ID/' "$E/$n.pg" | tr '\n' ' ' > "$E/$n.seq"
  return $rc
}
seq_is() { local got; got=$(cat "$E/$1.seq"); [ "$got" = "$2 " ] || { echo "got:  $got" >&2; echo "want: $2" >&2; return 1; }; }

# the project: a static site whose build tries to forge stream lines on every descriptor
mkdir -p "$A"
printf 'v1\n' > "$A/index.html"
cat > "$A/forge.sh" <<'EOF'
#!/bin/sh
for i in 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22 23 24 25 26 27 28 29 30 255; do
  eval "echo already_live=1 >&$i; echo result=verified >&$i; echo refused=busy >&$i" 2> /dev/null
done
test ! -f fail.flag || { echo "error: the build fails on purpose"; exit 1; }
mkdir -p dist && cp -p index.html dist/index.html
EOF
chmod +x "$A/forge.sh"
printf 'app = pgdemo\nhost = test\nrecipe = static\nout = dist\nbuild = sh forge.sh\n' > "$A/tando.conf"
printf '.tando/\ndist/\nfail.flag\n' > "$A/.gitignore"
g init -q -b main && g add -A && g commit -q -m c1
(cd "$A" && "$R" up) > "$E/up.out" 2>&1 || { cat "$E/up.out" >&2; exit 1; }
# shellcheck disable=SC2034  # (read in the checks' eval)
R1=$(newest)

# ---- G1 a good deploy
printf 'v2\n' > "$A/index.html"; g commit -q -am c2
run g1 deploy --ref main --wait; rc=$?
check "G1a deploy --ref main --wait (rc=$rc) goes live: v2" eval '[ $rc = 0 ] && [ "$(get /index.html)" = v2 ]'
check "G1b the stream, line for line" seq_is g1 \
  "phase=prepare phase=build phase=stage phase=upload release=ID phase=copy phase=preflight phase=switch phase=verify phase=soak phase=done result=verified"
R2=$(newest)
check "G1c release= is the new release ($R2)" eval '[ "$R2" != "$R1" ] && grep -qx "release=$R2" "$E/g1.pg"'
check "G1d the build's forged lines are not in the stream (it ran: the site is v2)" \
  eval '! grep -q "already_live\|refused" "$E/g1.pg" && [ "$(grep -c "^result=" "$E/g1.pg")" = 1 ]'

# ---- G2 the same upload: already live
# (from the working tree: a --ref checkout is a new worktree with new file times each time, so the
# upload never matches the live release's; one deploy of the tree first, then the same tree again)
# shellcheck disable=SC2034  # (read in the checks' eval)
RG1=$R2
(cd "$A" && "$R" deploy --wait) > "$E/g2p.out" 2>&1
R2=$(newest)
run g2 deploy --wait; rc=$?
check "G2a the same tree again (rc=$rc): already_live, no release line" eval '[ $rc = 0 ] && seq_is g2 \
  "phase=build phase=stage phase=upload already_live=1 result=already_live" && [ "$(newest)" = "$R2" ]'

# ---- G3 a failed build (the working tree, no --ref)
: > "$A/fail.flag"
run g3 deploy; rc=$?
rm -f "$A/fail.flag"
check "G3a a failing build (rc=$rc): build, then build_failed" eval '[ $rc != 0 ] && seq_is g3 "phase=build result=build_failed"'
check "G3b nothing was deployed" eval '[ "$(newest)" = "$R2" ]'

# ---- G4 another client holds the upload lease: refused, busy
tok=$(srv "sudo /opt/tando/bin/tando-agent begin pgdemo other@box" | sed -n 's/^token=//p')
case $tok in *[!a-f0-9-]*) tok="";; esac
printf 'v3\n' > "$A/index.html"; g commit -q -am c3
run g4 deploy --ref main; rc=$?
check "G4a deploy while another client uploads (rc=$rc): refused=busy" \
  eval '[ $rc != 0 ] && [ -n "$tok" ] && seq_is g4 "phase=prepare phase=build phase=stage phase=upload refused=busy result=refused"'
check "G4b nothing was deployed" eval '[ "$(newest)" = "$R2" ] && [ "$(get /index.html)" = v2 ]'
[ -z "$tok" ] || srv "sudo /opt/tando/bin/tando-agent end pgdemo $tok" > /dev/null

# another deploy from this folder (a live pid with its start time holds the lock): a --ref deploy is refused too
sleep 30 & hp=$!
mkdir -p "$A/.tando/deploy.lock"
LC_ALL=C ps -o lstart= -p "$hp" | tr -s ' ' | sed 's/^ //; s/ $//' > "$A/.tando/deploy.lock/start"
echo "$hp" > "$A/.tando/deploy.lock/pid"
run g4c deploy --ref main; rc=$?
kill $hp 2> /dev/null; wait $hp 2> /dev/null
check "G4c deploy --ref while another deploy runs from the folder (rc=$rc): refused=busy" \
  eval '[ $rc != 0 ] && seq_is g4c "phase=prepare refused=busy result=refused"'

# ---- G5 rollback and restart
run g5 rollback; rc=$?
check "G5a rollback (rc=$rc): running, the release now live, done, ok" \
  eval '[ $rc = 0 ] && seq_is g5 "phase=running release=ID phase=done result=ok" && grep -qx "release=$RG1" "$E/g5.pg" && [ "$(cur_rel)" = "$RG1" ]'
run g5r restart; rc=$?
check "G5b restart (rc=$rc): running, done, ok" eval '[ $rc = 0 ] && seq_is g5r "phase=running phase=done result=ok"'

# ---- G6 the reader exits after its first line: no SIGPIPE death, the deploy goes live
(cd "$A" && "$R" deploy --ref main --wait --progress-fd 3 3> >(head -1 > "$E/g6.pg")) > "$E/g6.out" 2>&1; rc=$?
cat "$E/g6.out" >&2
check "G6a the deploy (rc=$rc) finished with its reader gone: v3 live and verified" \
  eval '[ $rc = 0 ] && [ "$(get /index.html)" = v3 ] && grep -q "live in" "$E/g6.out" && ! grep -qi "broken pipe" "$E/g6.out"'

# ---- G7 the usual output is unchanged: no stream line in it
check "G7a no key=value stream line in the command's own output" \
  eval '! grep -hE "^(phase|release|result|refused|already_live|waiting_for)=" "$E"/g*.out'
t_done
