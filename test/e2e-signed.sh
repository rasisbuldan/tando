#!/bin/bash
# test/e2e-signed.sh: the signed upgrade path, from the real 0.2.2 release to this tree.
#   S1  the 0.2.2 release archive (built from the tag v0.2.2 by its own scripts/release.sh),
#       installed by its own install.sh; that client sets up the host (postgres) and deploys a node
#       app twice, a static site twice and an app with a database
#   S2  this tree's release (VERSION bumped one patch, signed with a throwaway key made here):
#       the one-line installer (`bash < install.sh`, as curl | bash runs it) refuses a changed
#       archive, one without a signature, and one signed by another key; the 0.2.2 client is untouched
#   S3  the one-line installer upgrades the client in place: signature ok, the new version
#   S4  host setup with it: every app serves throughout (no request fails), the agent's version
#       changes from 0.2.2 to the new one, doctor
#   S5  the new client on the apps: deploy, rollback to a 0.2.2 release (node and static), releases
# Usage: test/e2e-signed.sh   (server: TANDO_TEST_NAME, TANDO_TEST_SSH_PORT, TANDO_TEST_HTTP_PORT)
# Needs Go (both releases are built here, about 3 minutes with a warm cache) and ssh-keygen.
# bash 3.2 compatible.
set -u
. "$(cd "$(dirname "$0")" && pwd -P)/lib.sh"
t_init e2e-signed
srv() { "$SSH" "$@" < /dev/null; }
FROM=${TANDO_UPGRADE_FROM:-v0.2.2}
OV=${FROM#v}
# shellcheck disable=SC2034  # (AP: read in the eval of S5c)
HP=$T_HTTP_PORT AP=/opt/tando/apps
command -v go > /dev/null 2>&1 || { skip "S0 Go is needed to build the releases"; t_done; }
# nothing here may touch the dashboard add-on or settings of the machine it runs on (the Go
# build cache stays the user's: a cold one would add minutes)
GOCACHE=$(go env GOCACHE) GOMODCACHE=$(go env GOMODCACHE)
export GOCACHE GOMODCACHE HOME=$E/home TANDO_INSTALL_DASH=0
mkdir -p "$HOME"

# ---- the two releases ----------------------------------------------------------------------------
# 0.2.2: git archive of the tag, built by its own release script (SOURCE_DATE_EPOCH: the tag's time)
mkdir -p "$E/old-src" "$E/old-dist"
git -C "$ROOT" archive "$FROM" | tar -x -C "$E/old-src" || { echo "FAIL S0 cannot extract $FROM"; exit 1; }
(cd "$E/old-src" && SOURCE_DATE_EPOCH=$(git -C "$ROOT" log -1 --format=%ct "$FROM") scripts/release.sh --out "$E/old-dist") > "$E/old-rel.out" 2>&1 &
oldpid=$!
# this tree, one patch newer, signed with a key made now
NV=$(awk -F. '{ printf "%d.%d.%d", $1, $2, $3 + 1 }' "$ROOT/VERSION")
ssh-keygen -q -t ed25519 -N '' -C test -f "$E/key" < /dev/null
printf 'tando-release namespaces="tando-release" %s\n' "$(cut -d' ' -f1,2 "$E/key.pub")" > "$E/keys"
rsync -a --exclude .git --exclude '/test/.*' --exclude /dist --exclude node_modules --exclude /addons "$ROOT/" "$E/new-src/"
echo "$NV" > "$E/new-src/VERSION"
REL=$E/rel/v$NV
(cd "$E/new-src" && TANDO_SIGN_KEY=$E/key TANDO_RELEASE_KEYS=$E/keys scripts/release.sh --out "$REL") > "$E/new-rel.out" 2>&1; rc=$?
cat "$E/new-rel.out" >&2
wait "$oldpid"; orc=$?; cat "$E/old-rel.out" >&2
check "S0 both releases build: $OV (rc=$orc) and $NV signed (rc=$rc)" \
  eval '[ $orc = 0 ] && [ $rc = 0 ] && [ -s "$E/old-dist/tando-$OV.tar.gz" ] && [ -s "$REL/tando-$NV.tar.gz.sig" ] && [ -s "$REL/SHA256SUMS.sig" ]'
[ -s "$E/old-dist/tando-$OV.tar.gz" ] && [ -s "$REL/tando-$NV.tar.gz.sig" ] || t_done

# ---- S1. 0.2.2 installed, sets up the host, deploys --------------------------------------------
P=$E/p
"$E/old-src/install.sh" --prefix "$P" --from "$E/old-dist/tando-$OV.tar.gz" --no-completions > "$E/old-inst.out" 2>&1; rc=$?
cat "$E/old-inst.out" >&2
R=$P/bin/tando   # the installed client: 0.2.2 now, the new one after S3 (t_host_add runs it)
ver() { "$R" version 2> /dev/null | head -1; }
check "S1a the $OV release installs with its own install.sh (rc=$rc): $(ver)" t_eq "$(ver)" "tando $OV"
t_server_up --reset || exit 1
t_host_add test
W=$E/w; mkdir -p "$W"
app() {
  local a=$1 v=$2 l; shift 2
  mkdir -p "$W/$a"; cp "$ROOT/examples/hello/server.js" "$W/$a/"; echo "$v" > "$W/$a/VERSION"
  { printf 'app = %s\nrecipe = node\nstart = node server.js\nhealth = /health\nmemory = 128M\nhealth_timeout = 15\n' "$a"
    for l in "$@"; do printf '%s\n' "$l"; done; } > "$W/$a/tando.conf"
}
site() { mkdir -p "$W/ssite/public"; echo "site v$1" > "$W/ssite/public/index.html"
  printf 'app = ssite\nrecipe = static\nout = public\nmemory = 64M\n' > "$W/ssite/tando.conf"; }
# run <app> <out> <args...>: the installed client in the app's work dir; rc in RC
run() { local a=$1 o=$2; shift 2; (cd "$W/$a" && "$R" "$@" < /dev/null > "$E/$o" 2>&1); RC=$?; cat "$E/$o" >&2; }
served() { curl -s -m 10 "$(t_url "$1")" | head -c 120 | tr -d '\r\n'; }
agentver() { srv "cat /opt/tando/VERSION" | head -1; }

"$R" host setup test public_port="$HP" postgres=yes domain_tls=off > "$E/setup-old.out" 2>&1; rc=$?; cat "$E/setup-old.out" >&2
check "S1b $OV host setup with postgres (rc=$rc), agent $(agentver)" eval '[ $rc = 0 ] && [ "$(agentver)" = "$OV" ]'
app sa 1; run sa sa1.out up; r1=$RC
app sa 2; run sa sa2.out up
check "S1c $OV deploys the node app twice (rc=$r1/$RC), v2 serves" t_eq "$(served sa)" "hello v2 greeting="
site 1; run ssite s1.out up; r1=$RC
site 2; run ssite s2.out up
check "S1d $OV deploys the static site twice (rc=$r1/$RC)" t_eq "$(served ssite)" "site v2"
app sdb 1 'database = postgres'; run sdb sdb1.out up
check "S1e $OV deploys an app with a database (rc=$RC)" t_eq "$(served sdb)" "hello v1 greeting="

# ---- S2. the one-line installer refuses what the release key did not sign ------------------------
# oneline <out> <base> [args...]: install.sh on stdin, as `curl -fsSL .../install.sh | bash` runs it
oneline() {
  local o=$1 b=$2; shift 2
  TANDO_VERSION=$NV TANDO_RELEASE_URL=file://$b TANDO_RELEASE_KEYS=${KEYS:-$E/keys} \
    /bin/bash -s -- --prefix "$P" --no-completions "$@" < "$E/new-src/install.sh" > "$E/$o" 2>&1
  RC=$?; cat "$E/$o" >&2
}
# shellcheck disable=SC2034  # (read in the eval of S2d)
sum0=$(cd "$P/lib/tando" && find . -type f | LC_ALL=C sort | xargs cat | cksum)
mkdir -p "$E/bad/v$NV"; cp "$REL"/* "$E/bad/v$NV/"
printf 'X' | dd of="$E/bad/v$NV/tando-$NV.tar.gz" bs=1 seek=100000 conv=notrunc 2> /dev/null
oneline bad.out "$E/bad"
check "S2a a changed archive is refused: SIGNATURE CHECK FAILED, nothing installed (rc=$RC)" \
  eval '[ $RC != 0 ] && grep -q "SIGNATURE CHECK FAILED" "$E/bad.out" && grep -q "Nothing was installed" "$E/bad.out"'
mkdir -p "$E/nosig/v$NV"; cp "$REL/tando-$NV.tar.gz" "$REL/tando-$NV.tar.gz.sha256" "$E/nosig/v$NV/"
oneline nosig.out "$E/nosig"
check "S2b an archive without a signature is refused, its .sha256 is not enough (rc=$RC)" \
  eval '[ $RC != 0 ] && grep -q "has no signature" "$E/nosig.out"'
ssh-keygen -q -t ed25519 -N '' -C other -f "$E/key2" < /dev/null
printf 'tando-release namespaces="tando-release" %s\n' "$(cut -d' ' -f1,2 "$E/key2.pub")" > "$E/keys2"
KEYS=$E/keys2 oneline other.out "$REL/.."
check "S2c an archive signed by a key that is not the release key is refused (rc=$RC)" \
  eval '[ $RC != 0 ] && grep -q "SIGNATURE CHECK FAILED" "$E/other.out"'
check "S2d after the refusals the $OV client is untouched: $(ver)" \
  eval '[ "$(ver)" = "tando $OV" ] && [ "$(cd "$P/lib/tando" && find . -type f | LC_ALL=C sort | xargs cat | cksum)" = "$sum0" ]'

# ---- S3. the one-line installer upgrades the client -----------------------------------------------
oneline up.out "$E/rel"
check "S3 the one-line installer upgrades the client in place, signature checked (rc=$RC): $(ver)" \
  eval '[ $RC = 0 ] && grep -q "signature ok" "$E/up.out" && [ "$(ver)" = "tando $NV" ]'

# ---- S4. host setup with the new client: apps keep serving, the agent changes --------------------
for a in sa ssite sdb; do t_loop_start "$a" "$(t_url "$a")" 0.2; done
"$R" host setup test public_port="$HP" > "$E/setup-new.out" 2>&1; rc=$?; cat "$E/setup-new.out" >&2
bad=""
for a in sa ssite sdb; do
  t_loop_stop "$a"; [ "$T_LOOP_BAD" = 0 ] && [ "$T_LOOP_N" -gt 5 ] || bad="$bad $a:$T_LOOP_BAD/$T_LOOP_N"
done
check "S4a host setup with $NV over $OV (rc=$rc): the agent is now $(agentver)" eval '[ $rc = 0 ] && [ "$(agentver)" = "$NV" ]'
check "S4b no request failed during the setup:${bad:- none}" test -z "$bad"
check "S4c every app serves what it served before" eval \
  '[ "$(served sa)" = "hello v2 greeting=" ] && [ "$(served ssite)" = "site v2" ] && [ "$(served sdb)" = "hello v1 greeting=" ]'
"$R" doctor > "$E/doctor.out" 2>&1; rc=$?; cat "$E/doctor.out" >&2
check "S4d tando doctor after the upgrade: nothing failed (rc=$rc)" eval '[ $rc = 0 ] && grep -q "0 failed" "$E/doctor.out"'

# ---- S5. the new client on the apps ----------------------------------------------------------------
app sa 3; run sa sa3.out deploy
check "S5a deploy of the node app with $NV (rc=$RC)" t_eq "$(served sa)" "hello v3 greeting="
run sa sa-rb.out rollback
check "S5b rollback to v2, deployed by $OV (rc=$RC)" t_eq "$(served sa)" "hello v2 greeting="
run sa sa-rel.out releases
check "S5c releases lists the three releases, two of them $OV's (rc=$RC)" \
  eval '[ $RC = 0 ] && [ "$(srv "sudo ls $AP/sa/releases" | wc -l | tr -d " ")" -ge 3 ]'
site 3; run ssite s3.out deploy
check "S5d deploy of the static site (rc=$RC)" t_eq "$(served ssite)" "site v3"
run ssite s-rb.out rollback
check "S5e rollback of the static site to $OV's release (rc=$RC)" t_eq "$(served ssite)" "site v2"
app sdb 2 'database = postgres'; run sdb sdb2.out deploy
check "S5f deploy of the database app (rc=$RC)" t_eq "$(served sdb)" "hello v2 greeting="

t_done
