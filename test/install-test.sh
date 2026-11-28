#!/bin/bash
# test/install-test.sh: install tando from this checkout and from a release archive into throwaway
# prefixes, then prove the installed tree is complete: every path bin/ and lib/ read under
# $TANDO_HOME exists there, every command's --help works from the installed launcher (plus
# `ci github --help`), and uninstall removes it. No server, no network. One PASS/FAIL line each.
# Usage: test/install-test.sh
set -u
. "$(cd "$(dirname "$0")" && pwd -P)/lib.sh"
t_init install
cd "$ROOT" || exit 1

# commands: help.txt sections (not "overview") and plugins without a section
cmds() {
  sed -n 's/^@@ \([a-z-]*\)$/\1/p' lib/help.txt | grep -v '^overview$'
  for f in lib/cmd-*.sh; do
    n=${f##*/cmd-}; n=${n%.sh}
    [ "$n" = logx ] && continue
    grep -q "^@@ $n\$" lib/help.txt || echo "$n"
  done
}

# help_bad <prefix> <tag>: the commands whose `--help` fails (rc != 0 or no output) from this
# install, space-separated in command order. Each runs in its own process, INSTALL_JOBS (8) at a
# time; every result goes to its own file, so the answer does not depend on who finished first.
help_bad() {
  local P=$1 d=$E/help.$2 c i=0 n=${INSTALL_JOBS:-8} bad="" f pids="" p live
  rm -rf "${d:?}"; mkdir -p "$d"
  for c in $(cmds); do
    while :; do   # count only our own jobs (the release build runs in the background too)
      live=0; for p in $pids; do kill -0 "$p" 2> /dev/null && live=$((live + 1)); done
      [ "$live" -lt "$n" ] && break; sleep 0.05
    done
    (
      out=$(cd "$E" && TANDO_CONFIG_DIR=$E/cfg "$P/bin/tando" "$c" --help 2>&1)
      [ $? = 0 ] && [ -n "$out" ] || echo "$c" > "$d/$(printf %04d "$i")"
    ) &
    pids="$pids $!"; i=$((i + 1))
  done
  for p in $pids; do wait "$p"; done
  for f in "$d"/*; do [ -f "$f" ] && bad="$bad $(cat "$f")"; done
  printf '%s' "$bad"
}

# check_tree <prefix> <label>: the installed tree and its commands
check_tree() {
  local P=$1 L=$2 home=$1/lib/tando missing="" p c bad="" out
  # every $TANDO_HOME/<path> the code reads (first path component) must have been installed;
  # srv/, dist/ and scripts/ are read only in a checkout (where srv/go.mod exists: lib/common.sh)
  for p in $(grep -rhoE 'TANDO_HOME/[A-Za-z_.-]+' bin lib | sed 's|TANDO_HOME/||' | sort -u); do
    case $p in srv|dist|scripts) [ ! -e "$home/srv" ] && continue;; esac
    [ "$p" = BUILD ] && continue   # (+<sha> of a git checkout: install.sh writes it only for one)
    [ -e "$home/$p" ] || missing="$missing $p"
  done
  check "$L.1 every \$TANDO_HOME path the code uses is installed${missing:+ (missing:$missing)}" test -z "$missing"
  # and every whole file path the code names there (the first component alone let a missing
  # lib/native.js through: tando 0.2.0's archive lacked it and every Node.js deploy failed at stage)
  missing=""
  for p in $(grep -rhoE 'TANDO_HOME/[A-Za-z0-9_./-]+' bin lib | sed 's|TANDO_HOME/||' | sort -u); do
    case $p in srv/*|dist/*|scripts/*|*/) continue;; esac
    [ -f "$ROOT/$p" ] || continue   # (a prefix such as lib/cmd- or server/linux- is not a file)
    [ -e "$home/$p" ] || missing="$missing $p"
  done
  check "$L.1b every file the code names under \$TANDO_HOME is installed${missing:+ (missing:$missing)}" test -z "$missing"
  for p in templates/github-deploy.yml templates/pre-push lib/help.txt lib/help-conf.txt VERSION; do
    [ -e "$ROOT/$p" ] && { [ -e "$home/$p" ] || missing="$missing $p"; }
  done
  check "$L.2 templates, help.txt and VERSION installed${missing:+ (missing:$missing)}" test -z "$missing"
  # the Go server programs, one static binary per CPU, and not the shell programs they replaced
  missing=""
  for p in $(cd "$ROOT/srv/cmd" && ls); do
    for c in amd64:x86-64 arm64:aarch64; do
      file "$home/server/linux-${c%%:*}/$p" 2> /dev/null | grep -q "ELF 64-bit.*${c#*:}.*statically" &&
        [ -x "$home/server/linux-${c%%:*}/$p" ] || missing="$missing server/linux-${c%%:*}/$p"
    done
    [ -e "$home/server/$p" ] && missing="$missing (and the old server/$p)"
  done
  [ -e "$home/server/legacy" ] && missing="$missing (and server/legacy)"
  check "$L.6 the Go server programs for amd64 and arm64${missing:+ (missing:$missing)}" test -z "$missing"
  bad=$(help_bad "$P" "$L")
  check "$L.3 '<command> --help' works for every command from the install${bad:+ (failed:$bad)}" test -z "$bad"
  out=$(cd "$E" && TANDO_CONFIG_DIR=$E/cfg "$P/bin/tando" ci github --help 2>&1)
  check "$L.4 'ci github --help' from the install" test $? = 0 -a -n "$out"
  # the menu bar app builds from the installed tree alone (its Swift source must ship)
  if [ "$(uname)" = Darwin ] && command -v swiftc > /dev/null 2>&1; then
    out=$(cd "$E" && HOME=$E/home-$L TANDO_CONFIG_DIR=$E/cfg "$P/bin/tando" menubar build --out "$E/mb-$L" 2>&1)
    check "$L.7 'menubar build' compiles the app from the install" \
      eval 'test -x "$E/mb-$L/tando.app/Contents/MacOS/tando-menubar" || { printf "%s\n" "$out" | tail -5 >&2; false; }'
  else skip "$L.7 'menubar build' needs macOS and swiftc"; fi
  out=$(cd "$E" && TANDO_CONFIG_DIR=$E/cfg "$P/bin/tando" version 2>&1)
  check "$L.5 'version' reports $(cat VERSION) from the install ($out)" \
    eval 'printf "%s" "$out" | grep -qF "$(cat VERSION)"'
}

# the install script travels inside single quotes (lib/common.sh): no single quote may be in it,
# and it must parse; its recovery part is the file shipped as tando-install-recover
TANDO_HOME=$ROOT bash -c '. "$1/lib/common.sh"; install_helpers_script' _ "$ROOT" > "$E/ihs.sh" 2> /dev/null
check "I0 the server-side install script has no single quote and parses (bash -n)" \
  eval '! grep -q "'"'"'" "$E/ihs.sh" && bash -n "$E/ihs.sh" && grep -q "^recover()" "$E/ihs.sh"'
check "I0 tando-install-recover is executable and parses" eval '[ -x server/tando-install-recover ] && bash -n server/tando-install-recover'

# the release archive (about 30 s, reads only the checkout) is built while the first install and its
# checks run; I2 waits for it
rm -rf "${E:?}/dist"
/bin/bash scripts/release.sh --unsigned --out "$E/dist" > "$E/rel.out" 2>&1 &
relpid=$!

P1=$E/p-checkout
/bin/bash install.sh --prefix "$P1" > "$E/i1.out" 2>&1
check "I1 install from the checkout (rc=$?)" test -x "$P1/bin/tando"
check_tree "$P1" I1

# the launcher finds its tree through the symlinks packages make (packaging/): Homebrew (bin/tando
# -> ../Cellar/tando/V/bin/tando -> ../libexec/bin/tando, both relative), Debian (/usr/bin/tando ->
# ../lib/tando/bin/tando), npm (bin/tando -> ../lib/node_modules/tando-cli/bin/tando), and an
# absolute link; run from / so nothing is found by accident in the current directory
v=$(cat VERSION) bad=""
mkdir -p "$E/hb/Cellar/tando/$v/bin" "$E/hb/bin" "$E/deb/usr/bin" "$E/deb/usr/lib" "$E/npm/bin" \
  "$E/npm/lib/node_modules" "$E/abs"
cp -R "$P1/lib/tando" "$E/hb/Cellar/tando/$v/libexec"
ln -s ../libexec/bin/tando "$E/hb/Cellar/tando/$v/bin/tando"
ln -s "../Cellar/tando/$v/bin/tando" "$E/hb/bin/tando"
cp -R "$P1/lib/tando" "$E/deb/usr/lib/tando"
ln -s ../lib/tando/bin/tando "$E/deb/usr/bin/tando"
cp -R "$P1/lib/tando" "$E/npm/lib/node_modules/tando-cli"
ln -s ../lib/node_modules/tando-cli/bin/tando "$E/npm/bin/tando"
ln -s "$E/deb/usr/lib/tando/bin/tando" "$E/abs/tando"
for l in hb/bin/tando deb/usr/bin/tando npm/bin/tando abs/tando; do
  out=$(cd / && TANDO_CONFIG_DIR=$E/cfg "$E/$l" version 2>&1 | head -1)
  case $out in "tando $v"|"tando $v+"*) ;; *) bad="$bad $l";; esac   # (a checkout's version has +<sha>)
  out=$(cd / && TANDO_CONFIG_DIR=$E/cfg "$E/$l" host --help 2>&1)
  [ -n "$out" ] || bad="$bad $l(help)"
done
check "I5 the launcher works through Homebrew, Debian, npm and absolute symlinks${bad:+ (failed:$bad)}" test -z "$bad"

wait "$relpid"
v=$(cat VERSION)
check "I2 release archive builds" test -s "$E/dist/tando-$v.tar.gz"
P2=$E/p-archive
RSUM=$(cut -d' ' -f1 < "$E/dist/tando-$v.tar.gz.sha256")   # (unsigned: installs only with --sha256)
/bin/bash install.sh --prefix "$P2" --from "$E/dist/tando-$v.tar.gz" --sha256 "$RSUM" > "$E/i2.out" 2>&1
check "I2 install from the release archive, checksum verified" grep -q 'checksum ok' "$E/i2.out"
/bin/bash install.sh --prefix "$E/p-nosig" --from "$E/dist/tando-$v.tar.gz" > "$E/i2n.out" 2>&1; rc=$?
check "I2n an unsigned archive with its .sha256 beside it but no --sha256 is refused (rc=$rc)" \
  eval '[ $rc != 0 ] && grep -q "has no signature" "$E/i2n.out" && [ ! -e "$E/p-nosig" ]'
check_tree "$P2" I2

# curl | bash: a script cut off mid-download runs nothing (install.sh is one function, called on its
# last line): the installed tree stays as it was, nothing is left beside it. The whole script piped
# the same way does install (so the probe can see a change).
treesum() { (cd "$1" && find . | LC_ALL=C sort; find . -type f | LC_ALL=C sort | xargs cat) 2> /dev/null | cksum; }
# shellcheck disable=SC2034  # (read in the evals below)
t0=$(treesum "$P1/lib") isz=$(wc -c < install.sh | tr -d ' ') bad=""
# (the last two: cut right after the call's "main " and right before the closing } of the group)
mcut=$(( $(grep -b '^main "\$@"$' install.sh | cut -d: -f1) + 5 ))
for n in 600 $((isz / 3)) $((isz / 2)) $((isz * 9 / 10)) $((isz - 4)) "$mcut" $((isz - 2)); do
  head -c "$n" install.sh | /bin/bash -s -- --prefix "$P1" --from "$E/dist/tando-$v.tar.gz" \
    --sha256 "$(cut -d' ' -f1 < "$E/dist/tando-$v.tar.gz.sha256")" > "$E/trunc.$n.out" 2>&1
  [ "$(treesum "$P1/lib")" = "$t0" ] || bad="$bad $n"
done
check "I7 install.sh cut off at 7 places and piped into bash changes nothing${bad:+ (changed at bytes:$bad)}" test -z "$bad"
/bin/bash -s -- --prefix "$E/p-pipe" --from "$E/dist/tando-$v.tar.gz" --sha256 "$(cut -d' ' -f1 < "$E/dist/tando-$v.tar.gz.sha256")" \
  < install.sh > "$E/pipe.out" 2>&1; rc=$?
check "I7b the whole install.sh piped into bash installs (rc=$rc)" eval '[ $rc = 0 ] && [ -x "$E/p-pipe/bin/tando" ]'

# no downgrade by surprise, and a downloaded tando-X.Y.Z.tar.gz must hold X.Y.Z (review S1)
echo 99.0.0 > "$P1/lib/tando/VERSION"
/bin/bash install.sh --prefix "$P1" --from "$E/dist/tando-$v.tar.gz" --sha256 "$RSUM" > "$E/down.out" 2>&1; rc=$?
check "I8 installing $v over 99.0.0 is refused, the install stays (rc=$rc)" \
  eval '[ $rc != 0 ] && grep -q "refusing to replace tando 99.0.0 with the older" "$E/down.out" && [ "$(cat "$P1/lib/tando/VERSION")" = 99.0.0 ]'
/bin/bash install.sh --prefix "$P1" --from "$E/dist/tando-$v.tar.gz" --sha256 "$RSUM" --allow-downgrade > "$E/down2.out" 2>&1; rc=$?
check "I8b --allow-downgrade installs it (rc=$rc)" eval '[ $rc = 0 ] && [ "$(cat "$P1/lib/tando/VERSION")" = "$v" ]'
mkdir -p "$E/ren"; cp "$E/dist/tando-$v.tar.gz" "$E/ren/tando-9.9.9.tar.gz"
/bin/bash install.sh --prefix "$E/p-ren" --from "file://$E/ren/tando-9.9.9.tar.gz" --sha256 "$RSUM" > "$E/ren.out" 2>&1; rc=$?
check "I8c a downloaded tando-9.9.9.tar.gz that holds $v is refused (rc=$rc)" \
  eval '[ $rc != 0 ] && grep -q "holds tando $v, not 9.9.9" "$E/ren.out" && [ ! -e "$E/p-ren/lib/tando" ]'
/bin/bash install.sh --prefix "$E/p-ren" --from "$E/ren/tando-9.9.9.tar.gz" --sha256 "$RSUM" > "$E/ren2.out" 2>&1; rc=$?
/bin/bash install.sh --prefix "$E/p-ren" --from "file://$E/ren/tando-9.9.9.tar.gz?x=1" --sha256 "$RSUM" > "$E/ren3.out" 2>&1; rc3=$?
check "I8e the same as a local path (rc=$rc), and as a URL with a ?query (rc=$rc3)" \
  eval '[ $rc != 0 ] && [ $rc3 != 0 ] && grep -q "holds tando $v, not 9.9.9" "$E/ren2.out" && grep -q "holds tando $v, not 9.9.9" "$E/ren3.out" &&
        [ ! -e "$E/p-ren/lib/tando" ]'

# an archive with a link in it is refused before anything is unpacked (review S2)
mkdir -p "$E/lnk/tando-$v"; (cd "$E/lnk" && tar -xzf "$E/dist/tando-$v.tar.gz" && rm "tando-$v/bin/tando" &&
  ln -s /etc/passwd "tando-$v/bin/tando" && tar -czf "$E/lnk.tar.gz" "tando-$v")
/bin/bash install.sh --prefix "$E/p-lnk" --from "$E/lnk.tar.gz" --sha256 "$(shasum -a 256 "$E/lnk.tar.gz" | cut -d' ' -f1)" > "$E/lnk.out" 2>&1; rc=$?
check "I9 an archive holding a symlink (bin/tando -> /etc/passwd) is refused, nothing installed (rc=$rc)" \
  eval '[ $rc != 0 ] && grep -q "archive has links" "$E/lnk.out" && [ ! -e "$E/p-lnk/lib/tando" ]'

# --from with a version is ambiguous: refused, not settled by whichever wins (review N3)
TANDO_VERSION=9.9.9 /bin/bash install.sh --prefix "$E/p-amb" --from "$E/dist/tando-$v.tar.gz" --sha256 "$RSUM" > "$E/amb.out" 2>&1; rc=$?
check "I10 --from with TANDO_VERSION set is refused (rc=$rc)" eval '[ $rc != 0 ] && grep -q "name two archives" "$E/amb.out" && [ ! -e "$E/p-amb" ]'

# an archive whose VERSION is not X.Y.Z is refused: it could not be checked for a downgrade (R2)
rm -rf "${E:?}/badv"; mkdir -p "$E/badv"; (cd "$E/badv" && tar -xzf "$E/dist/tando-$v.tar.gz" && echo unknown > "tando-$v/VERSION" &&
  tar -czf "$E/badv.tar.gz" "tando-$v")
/bin/bash install.sh --prefix "$E/p-badv" --from "$E/badv.tar.gz" --sha256 "$(shasum -a 256 "$E/badv.tar.gz" | cut -d' ' -f1)" > "$E/badv.out" 2>&1; rc=$?
check "I8d an archive whose VERSION is not X.Y.Z is refused (rc=$rc)" \
  eval '[ $rc != 0 ] && grep -q "VERSION is not X.Y.Z" "$E/badv.out" && [ ! -e "$E/p-badv/lib/tando" ]'

# signatures (a throwaway key stands in for the release key): a signed archive installs, a changed
# one is refused before anything is unpacked; install.sh carries the keys of lib/release-keys
ssh-keygen -q -t ed25519 -N '' -C test -f "$E/key" < /dev/null
printf 'tando-release namespaces="tando-release" %s\n' "$(cut -d' ' -f1,2 "$E/key.pub")" > "$E/keys"
mkdir -p "$E/sig" "$E/sigbad"; cp "$E/dist/tando-$v.tar.gz" "$E/sig/"
ssh-keygen -Y sign -f "$E/key" -n tando-release "$E/sig/tando-$v.tar.gz" 2> /dev/null
cp "$E/sig/tando-$v.tar.gz" "$E/sig/tando-$v.tar.gz.sig" "$E/sigbad/"; printf 'x' >> "$E/sigbad/tando-$v.tar.gz"
TANDO_RELEASE_KEYS=$E/keys /bin/bash install.sh --prefix "$E/p-sig" --from "$E/sig/tando-$v.tar.gz" > "$E/isig.out" 2>&1; rc=$?
check "I6 a signed archive installs, its signature checked, the key override said (rc=$rc)" \
  eval '[ $rc = 0 ] && grep -q "signature ok" "$E/isig.out" && grep -q "warning: checking with the keys in TANDO_RELEASE_KEYS" "$E/isig.out" && [ -x "$E/p-sig/bin/tando" ]'
TANDO_RELEASE_KEYS=$E/keys /bin/bash install.sh --prefix "$E/p-sigbad" --from "$E/sigbad/tando-$v.tar.gz" > "$E/isigbad.out" 2>&1; rc=$?
check "I6b a changed signed archive is refused, nothing installed (rc=$rc)" \
  eval '[ $rc != 0 ] && grep -q "SIGNATURE CHECK FAILED" "$E/isigbad.out" && [ ! -e "$E/p-sigbad" ]'
/bin/bash install.sh --prefix "$E/p-nokey" --from "$E/sig/tando-$v.tar.gz" > "$E/inokey.out" 2>&1; rc=$?
nk=$(grep -c '^tando-release ' lib/release-keys)
check "I6c with the keys install.sh carries ($nk): the test key's signature is not accepted (rc=$rc)" \
  eval '[ $rc != 0 ] && grep -q "no release key yet\|SIGNATURE CHECK FAILED" "$E/inokey.out" && ! grep -q -- "--sha256" "$E/inokey.out"'
# shellcheck disable=SC2034  # (ik, lk: read in the eval of I6d)
ik=$(sed -n "/^RELEASE_KEYS='/,/^'/p" install.sh | grep '^tando-release ' | LC_ALL=C sort)
# shellcheck disable=SC2034
lk=$(grep '^tando-release ' lib/release-keys | LC_ALL=C sort)
check "I6d install.sh's RELEASE_KEYS and lib/release-keys list the same keys ($nk)" eval '[ "$ik" = "$lk" ]'
# a release carries a key (review S5): at the tag v$v, or with TANDO_RELEASE=1, none is a failure;
# before the owner makes the first one (docs/RELEASING.md) a development tree has none
if [ "${TANDO_RELEASE:-0}" = 1 ] || git describe --exact-match --tags --match "v$v" HEAD > /dev/null 2>&1; then
  check "I6e a release tree carries at least one release key ($nk)" eval '[ "$nk" -gt 0 ]'
elif [ "$nk" = 0 ]; then
  pass "I6e no release key yet: a development tree (at a release tag, or with TANDO_RELEASE=1, this fails)"
else pass "I6e $nk release key(s)"; fi
(cd "$E" && "$ROOT/install.sh" --prefix "$E/p-rel" --from "dist/tando-$v.tar.gz" --sha256 "$RSUM" > "$E/irel.out" 2>&1); rc=$?
check "I3r install.sh runs by itself (executable) and takes a relative --from path (rc=$rc)" \
  eval '[ $rc = 0 ] && [ "$("$E/p-rel/bin/tando" version 2> /dev/null | head -1)" = "tando $v" ]'
nox=$(for f in install.sh uninstall.sh bin/tando server/tando-*; do [ -x "$ROOT/$f" ] || printf '%s ' "$f"; done)
check "I3x every program is executable in the tree (not: ${nox:-none})" test -z "$nox"
out=$(/bin/bash install.sh --prefix "$E/p-http" --from "http://127.0.0.1:9/tando-$v.tar.gz" 2>&1); rc=$?
check "I4 a plain http:// --from is refused before anything is fetched (rc=$rc)" \
  eval 'test $rc != 0 && printf "%s" "$out" | grep -q "refusing plain http" && [ ! -e "$E/p-http" ]'
/bin/bash uninstall.sh --prefix "$P2" > "$E/u2.out" 2>&1
check "I3 uninstall removes the tree and the launcher" \
  eval '[ ! -e "$P2/lib/tando" ] && [ ! -e "$P2/bin/tando" ] && [ ! -L "$P2/bin/tando" ]'

# I3m: uninstall also removes the menu bar agent, both apps and tando-dash (a throwaway HOME;
# launchctl is not called), and leaves an app of the same name that is not tando's
Hu=$E/h-un; Pu=$E/p-un; rm -rf "${Hu:?}" "${Pu:?}"; mkdir -p "$Hu"
"$ROOT/install.sh" --prefix "$Pu" > "$E/iun.out" 2>&1
mkdir -p "$Hu/Library/LaunchAgents" "$Hu/Applications/tando.app/Contents" "$Hu/Applications/tando Dashboard.app/Contents" \
  "$Hu/.local/lib/tando-dash/1.0.0" "$Hu/.local/bin" "$Hu/Applications/Other.app"
echo x > "$Hu/Library/LaunchAgents/local.tando.menubar.plist"
echo '<string>local.tando.menubar</string>' > "$Hu/Applications/tando.app/Contents/Info.plist"
echo '<string>local.tando.dashboard</string>' > "$Hu/Applications/tando Dashboard.app/Contents/Info.plist"
echo 1.0.0 > "$Hu/.local/lib/tando-dash/1.0.0/VERSION"; ln -s 1.0.0 "$Hu/.local/lib/tando-dash/current"
ln -s "$Hu/.local/lib/tando-dash/current/tando-dash" "$Hu/.local/bin/tando-dash"
HOME=$Hu TANDO_CONFIG_DIR=$Hu/cfg TANDO_MENUBAR_NO_LAUNCHCTL=1 /bin/bash "$ROOT/uninstall.sh" --prefix "$Pu" > "$E/u3.out" 2>&1; rc=$?
left=""
for f in "$Hu/.local/lib/tando-dash" "$Hu/.local/bin/tando-dash" "$Pu/lib/tando"; do
  { [ -e "$f" ] || [ -L "$f" ]; } && left="$left $f"
done
if [ "$(uname)" = Darwin ]; then for f in "$Hu/Library/LaunchAgents/local.tando.menubar.plist" "$Hu/Applications/tando.app" "$Hu/Applications/tando Dashboard.app"; do { [ -e "$f" ] && left="$left $f"; }; done; fi
check "I3m uninstall removes the LaunchAgent, both apps and tando-dash (rc=$rc${left:+; left:$left})" eval '[ $rc = 0 ] && [ -z "$left" ]'
check "I3n it leaves an app that is not tando's" test -d "$Hu/Applications/Other.app"

t_done
