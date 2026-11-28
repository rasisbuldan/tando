#!/bin/bash
# test/addon-test.sh: `tando addon` (lib/cmd-addon.sh), `tando dashboard` (lib/cmd-dashboard.sh) and
# scripts/release-dashboard.sh. No server, no network, nothing outside the work directory: HOME is
# a temp directory, the archive is built here (--skip-web: the placeholder page is embedded) and
# installed with --from.
#
#   a0 the add-on archive builds for this platform, with its .sha256     a1 same bytes twice (--check)
#   i1 install: <v>/tando-dash, the current link, ~/.local/bin link      i2 the installed binary runs --version
#   i3 status: installed, same version, not running                      i4 `tando dashboard` runs it
#   q1 the quarantine attribute is removed from the verified files only  (a stub xattr logs its calls)
#   r1 checksum mismatch refused, nothing installed, nothing de-quarantined
#   r2 no checksum refused; --sha256 accepts; a wrong --sha256 refused   r3 unsafe paths refused
#   r4 --version that the archive does not hold refused                  r5 a foreign ~/.local/bin/tando-dash is left alone
#   d1 file:// URL download with its .sig (a throwaway release key)     d2 a URL without a .sig is refused
#   d3 a changed signed archive is refused (SIGNATURE CHECK FAILED)      d4 a URL without .sig installs with --sha256
#   d5 a key that is not a release key is refused
#   c1 a checkout's own build (X.Y.Z+<sha>) installs from a path; status names the other commit; a version mismatch
#      in the binary (not the VERSION file) shows in status
#   g0 install.sh (checkout) leaves a stale add-on without --build-dashboard; g1 with it, one built for this tando;
#      g2 not again; g3 not for another prefix
#   s1 install stops a running tando-dash (the next start is the new one) u1 uninstall stops a running tando-dash and leaves nothing
#   m0-m4 the MCP add-on: its archive, install, `tando mcp`, status, uninstall (keeps mcp.conf)
# One PASS/FAIL/SKIP line per check. Needs Go and perl (SKIP without Go).
set -u
. "$(cd "$(dirname "$0")" && pwd -P)/lib.sh"
t_init addon-test
if ! command -v go > /dev/null 2>&1; then skip "a0 Go is not installed: the add-on archive cannot be built"; t_done; fi
V=$(tr -d ' \n' < "$ROOT/addons/dashboard/VERSION")
case $(uname -s) in
  Darwin) PLAT=darwin-universal;;
  *) case $(uname -m) in aarch64|arm64) PLAT=linux-arm64;; *) PLAT=linux-amd64;; esac;;
esac
ASSET=tando-dash-$V-$PLAT.tar.gz
export GOTOOLCHAIN=local TANDO_NO_BROWSER=1
H=$E/home STUB=$E/stub A=$E/dist
mkdir -p "$H" "$STUB" "$A"
export HOME=$H

# ---- the archive -------------------------------------------------------------------------------
# a release must be signed: without TANDO_SIGN_KEY and --unsigned it stops before building (review S6)
env -u TANDO_SIGN_KEY "$ROOT/scripts/release-dashboard.sh" --skip-web --only "$PLAT" --out "$E/nokey" > "$E/nokey.out" 2>&1; rc=$?
check "a0u release-dashboard.sh without TANDO_SIGN_KEY or --unsigned fails and builds nothing (rc=$rc)" \
  eval '[ $rc != 0 ] && grep -q "must be signed" "$E/nokey.out" && [ ! -e "$E/nokey" ]'
env -u TANDO_SIGN_KEY "$ROOT/scripts/release.sh" --out "$E/nokey2" > "$E/nokey2.out" 2>&1; rc=$?
check "a0v release.sh likewise (rc=$rc)" eval '[ $rc != 0 ] && grep -q "must be signed" "$E/nokey2.out" && [ ! -e "$E/nokey2" ]'
"$ROOT/scripts/release-dashboard.sh" --unsigned --skip-web --only "$PLAT" --out "$A" > "$E/rel.out" 2>&1; rc=$?
[ "$rc" = 0 ] || cat "$E/rel.out" >&2
check "a0 release-dashboard.sh builds $ASSET and its .sha256 (rc=$rc, $(wc -c < "$A/$ASSET" 2> /dev/null | tr -d ' ') bytes)" \
  eval 'test "$rc" = 0 && test -s "$A/$ASSET" && test -s "$A/$ASSET.sha256" && grep -q "$ASSET\$" "$A/$ASSET.sha256"'
[ -s "$A/$ASSET" ] || t_done
SUM=$(cut -d' ' -f1 < "$A/$ASSET.sha256")   # an unsigned local archive installs only with its --sha256
tar -tzf "$A/$ASSET" > "$E/list" 2>&1
check "a0b the archive holds one directory with tando-dash, VERSION (sorted, nothing else of the repo)" \
  eval 'grep -qx "tando-dash-$V-$PLAT/tando-dash" "$E/list" && grep -qx "tando-dash-$V-$PLAT/VERSION" "$E/list" && ! grep -q "addons\|\\.go" "$E/list"'
tar -tvzf "$A/$ASSET" 2> /dev/null | awk '{print $1, $3, $4}' > "$E/modes"
check "a0c fixed modes and owners: tando-dash 0755, VERSION 0644, uid/gid 0" \
  eval 'grep -q "^-rwxr-xr-x 0 0\$" "$E/modes" && grep -q "^-rw-r--r-- 0 0\$" "$E/modes"'
# reproducible: two builds, the second from an empty Go cache, same bytes (one platform: the linux build is the quick one)
RP=linux-arm64; [ "$PLAT" = linux-arm64 ] && RP=linux-amd64
if "$ROOT/scripts/release-dashboard.sh" --skip-web --check --only "$RP" > "$E/repro.out" 2>&1; then
  pass "a1 two builds of tando-dash-$V-$RP.tar.gz are the same bytes ($(sed -n 's/.*reproducible: \([0-9a-f]\{12\}\).*/\1/p' "$E/repro.out")...)"
else fail "a1 two builds differ"; cat "$E/repro.out" >&2; fi

# ---- install -----------------------------------------------------------------------------------
cat > "$STUB/xattr" << EOF2
#!/bin/bash
echo "\$*" >> "$E/xattr.log"
exit 0
EOF2
chmod +x "$STUB/xattr"
export PATH=$STUB:$PATH
: > "$E/xattr.log"
r() { "$R" "$@"; }
r addon status > "$E/st0" 2>&1
check "i0 status before: not installed, the command to install it" eval 'grep -q "not installed (tando addon install dashboard)" "$E/st0" && grep -q "running *no" "$E/st0"'
r addon install dashboard --from "$A/$ASSET" --sha256 "$SUM" > "$E/i1.out" 2>&1; rc=$?
LIB=$H/.local/lib/tando-dash
check "i1 install --from the archive (rc=$rc): $V/tando-dash, the current link, ~/.local/bin/tando-dash" \
  eval 'test "$rc" = 0 && test -x "$LIB/$V/tando-dash" && test "$(readlink "$LIB/current")" = "$V" && test -L "$H/.local/bin/tando-dash" && grep -q "checksum ok" "$E/i1.out"'
[ "$rc" = 0 ] || cat "$E/i1.out" >&2
out=$("$H/.local/bin/tando-dash" --version 2>&1)
check "i2 the installed tando-dash runs: '$out'" t_eq "$out" "tando-dash $V"
r addon status > "$E/st1" 2>&1
check "i3 status: installed version, same as the client, not running" \
  eval 'grep -q "dashboard *$V" "$E/st1" && grep -q "same version" "$E/st1" && grep -q "running *no" "$E/st1"'
out=$(r dashboard --version 2>&1)
check "i4 'tando dashboard' runs tando-dash ('$out')" t_eq "$out" "tando-dash $V"
if [ "$(uname -s)" = Darwin ]; then
  # shellcheck disable=SC2034  # bad: read by the eval below
  bad=$(grep -v "^-d com.apple.quarantine $LIB/$V/" "$E/xattr.log")
  check "q1 the quarantine attribute is removed from the files of the verified archive and from nothing else ($(wc -l < "$E/xattr.log" | tr -d ' ') calls)" \
    eval 'test -s "$E/xattr.log" && test -z "$bad" && grep -q "^-d com.apple.quarantine $LIB/$V/tando-dash\$" "$E/xattr.log"'
else skip "q1 quarantine: macOS only"; fi
r addon install dashboard --from "$A/$ASSET" --sha256 "$SUM" > "$E/i1b.out" 2>&1
check "i5 installing again is fine and leaves one version directory" \
  eval 'test "$(ls "$LIB" | grep -vc current)" = 1 && test -x "$LIB/$V/tando-dash"'
r addon install > "$E/n1.out" 2>&1; rc=$?
r addon install nope > "$E/n2.out" 2>&1; rc2=$?
check "i6 'addon install' without a name, or with an unknown one, says what exists (rc=$rc,$rc2)" \
  eval 'test $rc != 0 && test $rc2 != 0 && grep -q "which add-on" "$E/n1.out" && grep -q "there are: dashboard, mcp" "$E/n2.out"'

# ---- refusals: each in a fresh HOME so "nothing installed" is a fact ---------------------------
fresh() { rm -rf "${E:?}/h2"; mkdir -p "$E/h2"; HOME=$E/h2; export HOME; : > "$E/xattr.log"; }
untouched() { [ ! -e "$E/h2/.local" ] && [ ! -s "$E/xattr.log" ]; }
fresh
cp "$A/$ASSET" "$E/bad.tar.gz"; cp "$A/$ASSET.sha256" "$E/bad.tar.gz.sha256"; printf 'x' >> "$E/bad.tar.gz"
r addon install dashboard --from "$E/bad.tar.gz" --sha256 "$SUM" > "$E/r1.out" 2>&1; rc=$?
check "r1 a changed archive (checksum mismatch) is refused: nothing installed, nothing de-quarantined (rc=$rc)" \
  eval 'test $rc != 0 && grep -q "checksum mismatch" "$E/r1.out" && untouched'
cp "$A/$ASSET" "$E/nosum.tar.gz"
r addon install dashboard --from "$E/nosum.tar.gz" > "$E/r2.out" 2>&1; rc=$?
check "r2 no signature and no --sha256 is refused, nothing installed (rc=$rc)" \
  eval 'test $rc != 0 && grep -q "no signature" "$E/r2.out" && untouched'
# a .sha256 beside an archive proves nothing: whoever changed the archive changed it too (review B2)
cp "$E/bad.tar.gz" "$E/swap.tar.gz"; ad_sum() { shasum -a 256 "$1" | cut -d' ' -f1; }
printf '%s  swap.tar.gz\n' "$(ad_sum "$E/swap.tar.gz")" > "$E/swap.tar.gz.sha256"
r addon install dashboard --from "$E/swap.tar.gz" > "$E/r2e.out" 2>&1; rc=$?
check "r2e a local archive with a matching .sha256 beside it but no .sig and no --sha256 is refused (rc=$rc)" \
  eval 'test $rc != 0 && grep -q "no signature" "$E/r2e.out" && untouched'
sum=$(cut -d' ' -f1 < "$A/$ASSET.sha256")
r addon install dashboard --from "$E/nosum.tar.gz" --sha256 0000000000000000000000000000000000000000000000000000000000000000 > "$E/r2b.out" 2>&1; rc=$?
check "r2b a wrong --sha256 is refused (rc=$rc)" eval 'test $rc != 0 && grep -q "checksum mismatch" "$E/r2b.out" && untouched'
r addon install dashboard --from "$A/$ASSET" --sha256 0000000000000000000000000000000000000000000000000000000000000000 > "$E/r2c.out" 2>&1; rc=$?
check "r2c --sha256 wins over the .sha256 next to the archive (rc=$rc)" eval 'test $rc != 0 && grep -q "checksum mismatch" "$E/r2c.out" && untouched'
r addon install dashboard --from "$E/nosum.tar.gz" --sha256 "$sum" > "$E/r2d.out" 2>&1; rc=$?
check "r2d the right --sha256 installs an archive without a .sha256 file (rc=$rc)" eval 'test $rc = 0 && test -x "$E/h2/.local/lib/tando-dash/$V/tando-dash"'
fresh
# an archive whose checksum is right but whose names escape: refused before unpacking
python3 -I - "$E/evil.tar.gz" << 'PY'
import sys, tarfile, io
t = tarfile.open(sys.argv[1], "w:gz")
d = b"x"
i = tarfile.TarInfo("../evil"); i.size = len(d); t.addfile(i, io.BytesIO(d))
t.close()
PY
r addon install dashboard --from "$E/evil.tar.gz" --sha256 "$(shasum -a 256 "$E/evil.tar.gz" | cut -d' ' -f1)" > "$E/r3.out" 2>&1; rc=$?
check "r3 a verified archive with a path outside its directory is refused (rc=$rc)" eval 'test $rc != 0 && grep -q "unsafe paths" "$E/r3.out" && untouched && test ! -e "$E/evil"'
r addon install dashboard --from "$A/$ASSET" --sha256 "$SUM" --version 9.9.9 > "$E/r4.out" 2>&1; rc=$?
check "r4 --version that the archive does not hold is refused (rc=$rc)" eval 'test $rc != 0 && grep -q "not 9.9.9" "$E/r4.out" && untouched'
mkdir -p "$E/h2/.local/bin"; echo mine > "$E/h2/.local/bin/tando-dash"
r addon install dashboard --from "$A/$ASSET" --sha256 "$SUM" > "$E/r5.out" 2>&1; rc=$?
check "r5 a tando-dash of its own in ~/.local/bin is not overwritten (rc=$rc)" \
  eval 'test $rc != 0 && test "$(cat "$E/h2/.local/bin/tando-dash")" = mine && test ! -e "$E/h2/.local/lib/tando-dash/$V"'
# downloads: trusted by a signature made with a release key (a throwaway one here)
fresh
ssh-keygen -q -t ed25519 -N '' -C test -f "$E/key" < /dev/null
printf 'tando-release namespaces="tando-release" %s\n' "$(cut -d' ' -f1,2 "$E/key.pub")" > "$E/keys"
mkdir -p "$E/rel"; cp "$A/$ASSET" "$E/rel/"
ssh-keygen -Y sign -f "$E/key" -n tando-release "$E/rel/$ASSET" 2> /dev/null
TANDO_RELEASE_KEYS=$E/keys r addon install dashboard --from "file://$E/rel/$ASSET" > "$E/d1.out" 2>&1; rc=$?
check "d1 --from file:// downloads the archive and its .sig, signature checked (rc=$rc)" \
  eval 'test $rc = 0 && grep -q "signature ok" "$E/d1.out" && test -x "$E/h2/.local/lib/tando-dash/$V/tando-dash"'
fresh
rm -f "$E/gone.tar.gz"; cp "$A/$ASSET" "$E/gone.tar.gz"
TANDO_RELEASE_KEYS=$E/keys r addon install dashboard --from "file://$E/gone.tar.gz" > "$E/d2.out" 2>&1; rc=$?
check "d2 a URL without a .sig next to it is refused, even with a .sha256 there (rc=$rc)" \
  eval 'test $rc != 0 && grep -q "has no signature" "$E/d2.out" && untouched'
mkdir -p "$E/bad"; cp "$E/rel/$ASSET" "$E/rel/$ASSET.sig" "$E/bad/"; printf 'x' >> "$E/bad/$ASSET"
TANDO_RELEASE_KEYS=$E/keys r addon install dashboard --from "file://$E/bad/$ASSET" > "$E/d3.out" 2>&1; rc=$?
check "d3 a changed signed archive is refused: SIGNATURE CHECK FAILED, nothing installed (rc=$rc)" \
  eval 'test $rc != 0 && grep -q "SIGNATURE CHECK FAILED" "$E/d3.out" && untouched'
ssh-keygen -q -t ed25519 -N '' -C other -f "$E/key2" < /dev/null
printf 'tando-release namespaces="tando-release" %s\n' "$(cut -d' ' -f1,2 "$E/key2.pub")" > "$E/keys2"
TANDO_RELEASE_KEYS=$E/keys2 r addon install dashboard --from "file://$E/rel/$ASSET" > "$E/d5.out" 2>&1; rc=$?
check "d5 a signature by a key that is not a release key is refused (rc=$rc)" \
  eval 'test $rc != 0 && grep -q "SIGNATURE CHECK FAILED" "$E/d5.out" && untouched'
TANDO_RELEASE_KEYS=$E/keys r addon install dashboard --from "file://$E/gone.tar.gz" --sha256 "$sum" > "$E/d4.out" 2>&1; rc=$?
check "d4 an unsigned URL installs with the --sha256 given (rc=$rc)" eval 'test $rc = 0 && grep -q "checksum ok" "$E/d4.out"'

# no downgrade by surprise from a URL (re-review R5): the installed binary says 9.9.9
fresh
r addon install dashboard --from "$A/$ASSET" --sha256 "$SUM" > "$E/dg0.out" 2>&1
printf '#!/bin/sh\necho tando-dash 9.9.9\n' > "$E/h2/.local/lib/tando-dash/current/tando-dash"
TANDO_RELEASE_KEYS=$E/keys r addon install dashboard --from "file://$E/rel/$ASSET" > "$E/dg1.out" 2>&1; rc=$?
TANDO_RELEASE_KEYS=$E/keys r addon install dashboard --from "file://$E/rel/$ASSET" --allow-downgrade > "$E/dg2.out" 2>&1; rc2=$?
check "d6 an older add-on from a URL is refused over 9.9.9 (rc=$rc); --allow-downgrade installs it (rc=$rc2)" \
  eval '[ $rc != 0 ] && grep -q "refusing to replace the dashboard 9.9.9 with the older $V" "$E/dg1.out" && [ $rc2 = 0 ] &&
        [ "$("$E/h2/.local/bin/tando-dash" --version)" = "tando-dash $V" ]'

# a checkout's own build (install.sh makes one when the add-on is stale): X.Y.Z+<sha>, from a path
fresh
"$ROOT/scripts/release-dashboard.sh" --unsigned --skip-web --only "$PLAT" --version "$V+abc1234" --out "$E/co" > "$E/co.out" 2>&1
r addon install dashboard --from "$E/co/tando-dash-$V+abc1234-$PLAT.tar.gz" --sha256 "$(cut -d' ' -f1 < "$E/co/tando-dash-$V+abc1234-$PLAT.tar.gz.sha256")" > "$E/c1.out" 2>&1; rc=$?
r addon status > "$E/c1s.out" 2>&1
check "c1 a checkout's build $V+abc1234 installs from a path; status shows the binary's version and the other commit (rc=$rc)" \
  eval 'test $rc = 0 && test "$("$E/h2/.local/bin/tando-dash" --version)" = "tando-dash $V+abc1234" &&
        grep -q "dashboard *$V+abc1234" "$E/c1s.out" && grep -q "another commit" "$E/c1s.out"'
TANDO_RELEASE_KEYS=$E/keys r addon install dashboard --from "file://$E/co/tando-dash-$V+abc1234-$PLAT.tar.gz" --sha256 \
  "$(cut -d' ' -f1 < "$E/co/tando-dash-$V+abc1234-$PLAT.tar.gz.sha256")" > "$E/c1d.out" 2>&1; rc=$?
check "c1b a download whose VERSION is not plain X.Y.Z is refused (rc=$rc)" eval 'test $rc != 0 && grep -q "not X.Y.Z" "$E/c1d.out"'
printf '#!/bin/sh\necho tando-dash 0.0.1\n' > "$E/h2/.local/lib/tando-dash/current/tando-dash"
r addon status > "$E/c2s.out" 2>&1
check "c2 status reads the binary's version, not the VERSION file: 0.0.1 differs" \
  eval 'grep -q "dashboard *0.0.1" "$E/c2s.out" && grep -q "versions differ" "$E/c2s.out"'

# ---- install.sh replaces a stale add-on (review G3), from a checkout only when asked (S7) ------
# A stub npm that logs its calls: the web app's build is release-dashboard.sh's business (the
# placeholder page is embedded); what counts is that install.sh builds tando-dash for this exact
# tando, and runs npm only with --build-dashboard. The prefix is ~/.local, the one the dashboard uses.
rm -rf "${E:?}/h3"; mkdir -p "$E/h3" "$E/stubnpm"; HOME=$E/h3; export HOME
printf '#!/bin/sh\necho "$*" >> "%s/npm.log"\nexit 0\n' "$E" > "$E/stubnpm/npm"; chmod +x "$E/stubnpm/npm"; : > "$E/npm.log"
r addon install dashboard --from "$A/$ASSET" --sha256 "$SUM" > "$E/g0.out" 2>&1
PATH=$E/stubnpm:$PATH /bin/bash "$ROOT/install.sh" --prefix "$E/h3/.local" --no-completions > "$E/g0b.out" 2>&1; rc=$?
check "g0 without --build-dashboard (and no terminal) the stale add-on is left, npm not run, the flag named (rc=$rc)" \
  eval '[ $rc = 0 ] && grep -q -- "--build-dashboard rebuilds it" "$E/g0b.out" && [ ! -s "$E/npm.log" ] &&
        [ "$("$E/h3/.local/bin/tando-dash" --version)" = "tando-dash $V" ]'
PATH=$E/stubnpm:$PATH /bin/bash "$ROOT/install.sh" --prefix "$E/h3/.local" --no-completions --build-dashboard > "$E/g1.out" 2>&1; rc=$?
cat "$E/g1.out" >&2
cv=$("$E/h3/.local/bin/tando" version 2> /dev/null | head -1); cv=${cv#tando }
dv=$("$E/h3/.local/bin/tando-dash" --version 2> /dev/null)
check "g1 --build-dashboard replaces the stale add-on ($V) with one built for this tando: '$dv', saying npm runs (rc=$rc)" \
  eval '[ $rc = 0 ] && [ -n "$cv" ] && [ "$dv" = "tando-dash $cv" ] && grep -q "replacing it" "$E/g1.out" &&
        grep -q "building the dashboard add-on: npm ci" "$E/g1.out" && grep -q "^ci" "$E/npm.log"'
PATH=$E/stubnpm:$PATH /bin/bash "$ROOT/install.sh" --prefix "$E/h3/.local" --no-completions --build-dashboard > "$E/g2.out" 2>&1; rc=$?
check "g2 installing the same tree again leaves the add-on alone (rc=$rc)" eval '[ $rc = 0 ] && ! grep -q "replacing it" "$E/g2.out"'
/bin/bash "$ROOT/install.sh" --prefix "$E/pi2" --no-completions > "$E/g3.out" 2>&1
check "g3 an install into a prefix the dashboard does not use leaves the add-on alone" \
  eval '! grep -q "dashboard add-on" "$E/g3.out" && [ "$("$E/h3/.local/bin/tando-dash" --version)" = "$dv" ]'

# ad_isdash reads ps however it pads its columns (macOS: leading blanks), and a zombie is not running
# (re-review R4): a stub ps prints what it is told
mkdir -p "$E/stubps"
printf '#!/bin/sh\nprintf "%%s\\n" "$PSLINE"\n' > "$E/stubps/ps"; chmod +x "$E/stubps/ps"
isd() { PSLINE=$1 PATH=$E/stubps:$PATH /bin/bash -c '. "$1/lib/cmd-addon.sh"; ad_isdash 4242' _ "$ROOT" && echo y || echo n; }
got="$(isd '   Ss   /Users/x/.local/lib/tando-dash/0.2.3/tando-dash') $(isd 'S tando-dash') $(isd '   Z    /x/tando-dash') $(isd 'Z+ tando-dash') $(isd '   Ss   /x/tando-dashboard') $(isd '  S  /x/My Apps/tando-dash')"
check "s0 ad_isdash: padded and plain ps lines, zombies and other names ($got)" t_eq "$got" "y y n n n y"

# ---- install and uninstall stop a running tando-dash; uninstall leaves nothing --------------------

# ---- the MCP add-on: the same archive rules, its own program and directories -------------------
HOME=$H; export HOME
MASSET=tando-mcp-$V-$PLAT.tar.gz
"$ROOT/scripts/release-dashboard.sh" --unsigned --addon mcp --only "$PLAT" --out "$A" > "$E/mrel.out" 2>&1; rc=$?
[ "$rc" = 0 ] || cat "$E/mrel.out" >&2
tar -tzf "$A/$MASSET" > "$E/mlist" 2>&1
check "m0 release-dashboard.sh --addon mcp builds $MASSET with tando-mcp and VERSION (rc=$rc)" \
  eval 'test "$rc" = 0 && grep -qx "tando-mcp-$V-$PLAT/tando-mcp" "$E/mlist" && grep -qx "tando-mcp-$V-$PLAT/VERSION" "$E/mlist"'
r addon install mcp --from "$A/$MASSET" --sha256 "$(cut -d' ' -f1 < "$A/$MASSET.sha256")" > "$E/m1.out" 2>&1; rc=$?   # (unsigned: with its --sha256)
[ "$rc" = 0 ] || cat "$E/m1.out" >&2
check "m1 install mcp: ~/.local/lib/tando-mcp/$V/tando-mcp and ~/.local/bin/tando-mcp; the dashboard is untouched (rc=$rc)" \
  eval 'test "$rc" = 0 && test -x "$H/.local/lib/tando-mcp/$V/tando-mcp" && test -L "$H/.local/bin/tando-mcp" && test -x "$LIB/$V/tando-dash" && grep -q "tando mcp init" "$E/m1.out"'
out=$(r mcp --version 2>&1)
check "m2 'tando mcp' runs tando-mcp ('$out')" t_eq "$out" "tando-mcp $V"
r addon status > "$E/mst" 2>&1
check "m3 status lists both add-ons" eval 'grep -q "mcp *$V" "$E/mst" && grep -q "dashboard *$V" "$E/mst"'
mkdir -p "$H/.config/tando"; echo "host.web-1 = status" > "$H/.config/tando/mcp.conf"
r addon uninstall mcp > "$E/m4.out" 2>&1; rc=$?
check "m4 uninstall mcp removes its program and link, keeps mcp.conf and the dashboard (rc=$rc)" \
  eval 'test "$rc" = 0 && test ! -e "$H/.local/lib/tando-mcp" && test ! -L "$H/.local/bin/tando-mcp" && test -s "$H/.config/tando/mcp.conf" && test -x "$LIB/$V/tando-dash"'
rm -f "${H:?}/.config/tando/mcp.conf"
# the MCP add-on takes the dashboard's download rules exactly: a signature on every download (a
# .sha256 beside it is not trusted), a changed archive refused, no downgrade by surprise
mnone() { test ! -e "$E/h2/.local/lib/tando-mcp" && test ! -e "$E/h2/.local/bin/tando-mcp"; }
mkdir -p "$E/mrel"; cp "$A/$MASSET" "$E/mrel/"; ssh-keygen -Y sign -f "$E/key" -n tando-release "$E/mrel/$MASSET" 2> /dev/null
fresh
TANDO_RELEASE_KEYS=$E/keys r addon install mcp --from "file://$E/mrel/$MASSET" > "$E/m5.out" 2>&1; rc=$?
check "m5 a signed mcp archive from a URL installs, signature checked (rc=$rc)" \
  eval 'test $rc = 0 && grep -q "signature ok" "$E/m5.out" && test -x "$E/h2/.local/lib/tando-mcp/$V/tando-mcp"'
fresh
mkdir -p "$E/mns"; cp "$A/$MASSET" "$A/$MASSET.sha256" "$E/mns/"
TANDO_RELEASE_KEYS=$E/keys r addon install mcp --from "file://$E/mns/$MASSET" > "$E/m6.out" 2>&1; rc=$?
check "m6 an unsigned mcp archive from a URL is refused, even with its .sha256 beside it (rc=$rc)" \
  eval 'test $rc != 0 && grep -q "has no signature" "$E/m6.out" && mnone'
mkdir -p "$E/mbad"; cp "$E/mrel/$MASSET" "$E/mrel/$MASSET.sig" "$E/mbad/"; printf 'x' >> "$E/mbad/$MASSET"
TANDO_RELEASE_KEYS=$E/keys r addon install mcp --from "file://$E/mbad/$MASSET" > "$E/m7.out" 2>&1; rc=$?
check "m7 a changed signed mcp archive is refused: SIGNATURE CHECK FAILED, nothing installed (rc=$rc)" \
  eval 'test $rc != 0 && grep -q "SIGNATURE CHECK FAILED" "$E/m7.out" && mnone'
fresh
TANDO_RELEASE_KEYS=$E/keys r addon install mcp --from "file://$E/mrel/$MASSET" > /dev/null 2>&1
printf '#!/bin/sh\necho tando-mcp 9.9.9\n' > "$E/h2/.local/lib/tando-mcp/current/tando-mcp"
TANDO_RELEASE_KEYS=$E/keys r addon install mcp --from "file://$E/mrel/$MASSET" > "$E/m8.out" 2>&1; rc=$?
check "m8 an older mcp add-on from a URL is refused over 9.9.9 (rc=$rc)" eval 'test $rc != 0 && grep -q "refusing to replace" "$E/m8.out"'
HOME=$H; export HOME

# ---- uninstall: stops a running tando-dash, leaves nothing ------------------------------------
HOME=$H; export HOME
mkdir -p "$TANDO_CONFIG_DIR/hosts" "$TANDO_CONFIG_DIR/cache"
echo keep > "$TANDO_CONFIG_DIR/cache/apps.vps"
r dashboard --no-open > "$E/dash0.out" 2>&1 &
dpid=$!
t_until 20 test -s "$TANDO_CONFIG_DIR/dash.lock"
lp=$(sed -n 's/.*"pid":\([0-9][0-9]*\).*/\1/p' "$TANDO_CONFIG_DIR/dash.lock" | head -1)
# (tando dashboard execs tando-dash: this shell is its parent and reaps it only at the wait below,
# so once stopped it is a zombie that kill -0 still finds; the stop must see its lock free, review S4)
t0=$SECONDS
r addon install dashboard --from "$A/$ASSET" --sha256 "$SUM" > "$E/s1.out" 2>&1; rc=$?
# shellcheck disable=SC2034  # (read in the eval below)
took=$((SECONDS - t0))
wait "$dpid" 2> /dev/null
check "s1 install stops the running tando-dash (pid $lp) in ${took}s, not waiting out its zombie: the next start is the new program (rc=$rc)" \
  eval 'test $rc = 0 && test -n "$lp" && ! kill -0 "$lp" 2> /dev/null && grep -q "stopped tando-dash" "$E/s1.out" && [ "$took" -lt 8 ]'
: > "$TANDO_CONFIG_DIR/dash.lock"
r dashboard --no-open > "$E/dash.out" 2>&1 &
dpid=$!
t_until 20 test -s "$TANDO_CONFIG_DIR/dash.lock"
echo '{"hosts":[]}' > "$TANDO_CONFIG_DIR/cache/ls-all.json"
r addon status > "$E/st2" 2>&1
check "u0 status while it runs: running yes with its pid and port" eval 'grep -Eq "running *yes \(pid [0-9]+, http://127.0.0.1:[0-9]+/\)" "$E/st2"'
lp=$(sed -n 's/.*"pid":\([0-9][0-9]*\).*/\1/p' "$TANDO_CONFIG_DIR/dash.lock" | head -1)
r addon uninstall dashboard > "$E/u1.out" 2>&1; rc=$?
wait "$dpid" 2> /dev/null
left=$(find "$H/.local" \( -type f -o -type l \) 2> /dev/null)
check "u1 uninstall stops the running tando-dash (pid $lp) and removes the binary, links, lock and cache (rc=$rc${left:+; left: $left})" \
  eval 'test $rc = 0 && test -n "$lp" && ! kill -0 "$lp" 2> /dev/null && test -z "$left" &&
        test ! -s "$TANDO_CONFIG_DIR/dash.lock" && test ! -e "$TANDO_CONFIG_DIR/cache/ls-all.json" && test ! -e "$TANDO_CONFIG_DIR/cache/dash-port"'
check "u2 uninstall leaves the user's other files (cache/apps.vps, hosts/)" eval 'test "$(cat "$TANDO_CONFIG_DIR/cache/apps.vps")" = keep && test -d "$TANDO_CONFIG_DIR/hosts"'
r addon uninstall dashboard > "$E/u3.out" 2>&1; rc=$?
check "u3 uninstall again says it is not installed (rc=$rc)" eval 'test $rc = 0 && grep -q "not installed" "$E/u3.out"'
# (not installed means not on the PATH either: a tando-dash of the machine this runs on, found by
# `command -v`, would be started and serve for ever. And a hang here must fail, not wait)
npath=; oldifs=$IFS; IFS=:
for d in $PATH; do [ -x "$d/tando-dash" ] || npath=${npath:+$npath:}$d; done
IFS=$oldifs
out=$(PATH=$npath perl -e 'alarm 30; exec @ARGV' "$R" dashboard 2>&1)
check "u4 'tando dashboard' without the add-on says how to install it" eval 'printf "%s" "$out" | grep -q "tando addon install dashboard"'
t_done
