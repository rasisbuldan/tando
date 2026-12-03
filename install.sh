#!/bin/bash
# install.sh: install the tando client as a self-contained tree with a `tando` command on PATH.
#
#   curl -fsSL https://raw.githubusercontent.com/rasisbuldan/tando/main/install.sh | bash
#                                        the latest GitHub release, signature checked, into ~/.local
#                                        (pass options after `bash -s --`; TANDO_VERSION=0.2.3 pins one)
#   ./install.sh                         from this checkout (or an unpacked release) into ~/.local
#   ./install.sh --prefix DIR            into DIR (DIR/bin/tando, DIR/lib/tando/...)
#   ./install.sh --system                into /usr/local, using sudo when it is not writable
#   ./install.sh --from FILE|URL         from a release archive (.tar.gz): a path, file://, https://
#   ./install.sh --version 0.2.3         from the GitHub release v0.2.3 of $TANDO_REPO
#   ./install.sh --latest                from the newest GitHub release (what `curl | bash` does)
#   --sha256 HEX                         expected checksum of the archive. An archive must carry a
#                                        signature (<archive>.sig, made with the release key below);
#                                        one without (0.2.2 and older, your own build) installs only
#                                        with --sha256 HEX taken from a place you trust; a .sha256
#                                        next to the archive is not read
#   --insecure                           allow a plain http:// --from (refused otherwise)
#   --allow-downgrade                    install an older X.Y.Z over a newer one (refused otherwise)
#   --build-dashboard                    from a checkout: rebuild a stale dashboard add-on (Go, and npm ci
#                                        in addons/dashboard/web, which downloads packages and runs
#                                        their install scripts); asked first when not given
#   --no-completions                     skip the bash and zsh completion files
#
# Needs only what tando needs: /bin/bash (3.2 or newer), ssh, rsync, and curl for downloads;
# ssh-keygen (OpenSSH 8.1 or newer) checks the signature.
# Layout: PREFIX/lib/tando/ holds bin/, lib/, server/ (with the Go programs in server/linux-<cpu>/),
# templates/, completions/, macos/ (the menu bar app's source: tando menubar install), VERSION, .manifest;
# PREFIX/bin/tando is a symlink to it; completions go to PREFIX/share/bash-completion/completions/tando
# and PREFIX/share/zsh/site-functions/_tando. An update replaces the tree in one rename, and
# replaces the dashboard add-on (~/.local/lib/tando-dash) when it is installed and differs.
# uninstall.sh removes exactly what .manifest lists. Settings in ~/.config/tando are never touched.
set -u
# Everything is in main(), and main and its call are in one { } group that the last line closes:
# piped into bash (curl ... | bash), a script cut off anywhere before that last } is a parse error
# that runs nothing, instead of running its first half (which could move the old install aside and
# stop), or running main without its arguments. The programs it starts get /dev/null as stdin, so
# none of them can read the rest of the script from the pipe.
{
main() {
exec < /dev/null
REPO=${TANDO_REPO:-rasisbuldan/tando}
# where release assets are: <base>/v<version>/tando-<version>.tar.gz (tests point it at a file:// tree)
BASE=${TANDO_RELEASE_URL:-https://github.com/$REPO/releases/download}
# The release signing keys, in ssh-keygen's allowed_signers format (principal tando-release,
# namespace tando-release). The same lines are in lib/release-keys, which `tando addon install`
# reads; test/install-test.sh checks that the two agree. docs/RELEASING.md says how to make the key
# and how to rotate it (an old key stays listed, with valid-before, until its releases are gone).
# TANDO_RELEASE_KEYS=<file> replaces them (tests, forks).
RELEASE_KEYS='
tando-release namespaces="tando-release" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIH39rb6/lHj8MbUe0o0FEHiecURYKQOvQmbkec8UEqOP
'
prefix=$HOME/.local system=0 from="" version=${TANDO_VERSION:-} latest=0 sum="" comps=1 SUDO="" insecure=0 proto="=https,file" downgrade=0 builddash=0
self=${BASH_SOURCE[0]:-}   # empty when the script comes on stdin (curl ... | bash)

die() { echo "install: $*" >&2; exit 1; }
say() { echo "install: $*"; }
while [ $# -gt 0 ]; do
  case $1 in
    --prefix) prefix=${2:-}; shift;;
    --system) system=1; prefix=/usr/local;;
    --from) from=${2:-}; shift;;
    --version) version=${2:-}; shift;;
    --latest) latest=1;;
    --sha256) sum=${2:-}; shift;;
    --no-completions) comps=0;;
    --insecure) insecure=1;;
    --allow-downgrade) downgrade=1;;
    --build-dashboard) builddash=1;;
    -h|--help) [ -f "$self" ] && sed -n '2,/^set -u/p' "$self" | sed '$d; s/^# \{0,1\}//'
               [ -f "$self" ] || echo "see https://github.com/$REPO/blob/main/install.sh"; exit 0;;
    *) die "unknown argument: $1 (see --help)";;
  esac
  shift
done
case $prefix in /*) ;; "") die "--prefix needs a directory";; *) prefix=$PWD/$prefix;; esac
case $prefix in *[[:space:]]*) die "prefix paths with spaces are not supported: $prefix";; esac
prefix=${prefix%/}

# ---- requirements ------------------------------------------------------------------------------

[ -x /bin/bash ] || die "/bin/bash is missing: tando scripts start with #!/bin/bash"
for t in ssh rsync; do
  command -v $t > /dev/null 2>&1 || echo "install: warning: $t not found (tando needs it to talk to servers)" >&2
done

sha256() {
  if command -v shasum > /dev/null 2>&1; then shasum -a 256 "$1"
  elif command -v sha256sum > /dev/null 2>&1; then sha256sum "$1"
  elif command -v openssl > /dev/null 2>&1; then openssl dgst -sha256 -r "$1"
  else die "no shasum, sha256sum or openssl to verify the download"
  fi | cut -d' ' -f1
}

tmp=$(mktemp -d "${TMPDIR:-/tmp}/tando-install.XXXXXX") || die "mktemp failed"
trap 'rm -rf "$tmp"' EXIT

# ver_older A B: both X.Y.Z (a +<sha> ignored), and A is older than B
ver_older() {
  case ${1%%+*}/${2%%+*} in *[!0-9./]*|*..*|/*|*/) return 1;; esac
  printf '%s %s\n' "${1%%+*}" "${2%%+*}" | awk '{ split($1, a, "."); split($2, b, ".")
    for (i = 1; i <= 3; i++) if (a[i] + 0 != b[i] + 0) exit !(a[i] + 0 < b[i] + 0); exit 1 }'
}

# verify <file> <sig> <name>: the signature is good and made by a release key, else stop. SSHSIG
# (ssh-keygen -Y): no tool beyond OpenSSH, which tando needs anyway.
verify() {
  if [ -n "${TANDO_RELEASE_KEYS:-}" ]; then
    cp "$TANDO_RELEASE_KEYS" "$tmp/keys" 2> /dev/null || die "cannot read TANDO_RELEASE_KEYS=$TANDO_RELEASE_KEYS"
    echo "install: warning: checking with the keys in TANDO_RELEASE_KEYS=$TANDO_RELEASE_KEYS, not the release keys" >&2
  else printf '%s\n' "$RELEASE_KEYS" > "$tmp/keys"; fi
  grep -q '^tando-release ' "$tmp/keys" ||
    die "this tree has no release key yet, so $3 cannot be checked. Nothing was installed.
  Install from a checkout (git clone https://github.com/$REPO && cd tando && ./install.sh),
  or wait for a signed release."
  command -v ssh-keygen > /dev/null 2>&1 || die "ssh-keygen (OpenSSH) is needed to check the signature of $3"
  if ssh-keygen -Y verify -f "$tmp/keys" -I tando-release -n tando-release -s "$2" < "$1" > "$tmp/verify" 2>&1; then
    say "signature ok: $(sed -n 's/.* with \(.*\)/\1/p' "$tmp/verify" | head -1)"
    return 0
  fi
  grep -qi 'unknown option\|illegal option\|usage:' "$tmp/verify" &&
    die "this ssh-keygen cannot check signatures (OpenSSH 8.1 or newer has -Y verify); nothing was installed"
  die "SIGNATURE CHECK FAILED for $3: it is not what the tando release key signed
  ($(head -1 "$tmp/verify")). Nothing was installed. Do not use this file; download it again
  from https://github.com/$REPO/releases or report it."
}

# ---- source tree -------------------------------------------------------------------------------

# no --from, no version: this script's own tree when it sits in one (a checkout, an unpacked
# release), else the latest release (curl ... | bash)
# one source: --from with a version (or TANDO_VERSION exported somewhere) or --latest is ambiguous
if [ -n "$from" ] && { [ -n "$version" ] || [ "$latest" = 1 ]; }; then
  die "--from and a version (--version, TANDO_VERSION or --latest) name two archives: give one"
fi
if [ -z "$from" ] && [ -z "$version" ]; then
  if [ "$latest" = 0 ] && [ -n "$self" ] && [ -f "$self" ]; then
    d=$(cd "$(dirname "$self")" && pwd -P)
    [ -f "$d/bin/tando" ] && [ -f "$d/lib/common.sh" ] || latest=1
  else latest=1; fi
fi
if [ "$latest" = 1 ] && [ -z "$version" ]; then
  [ -z "${TANDO_RELEASE_URL:-}" ] || die "TANDO_RELEASE_URL is set: name the version (TANDO_VERSION=X.Y.Z or --version)"
  command -v curl > /dev/null 2>&1 || die "curl is needed to download tando"
  # GitHub answers /releases/latest with a redirect to /releases/tag/v<version>
  u=$(curl -fsSIL --proto =https --proto-redir =https -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest") ||
    die "cannot reach https://github.com/$REPO/releases/latest"
  version=${u##*/tag/}
  [ "$version" != "$u" ] || die "no release found at https://github.com/$REPO/releases (got $u)"
fi
if [ -n "$version" ]; then
  case $version in v*) version=${version#v};; esac
  case $version in *[!0-9.]*|"") die "bad version: $version";; esac
  from=$BASE/v$version/tando-$version.tar.gz
fi

if [ -n "$from" ]; then
  command -v curl > /dev/null 2>&1 || case $from in /*) ;; *) die "curl is needed to download $from";; esac
  case $from in
    http://*)
      [ "$insecure" = 1 ] || die "refusing plain http: $from (the archive and its .sha256 could both be
  swapped on the way). Use https://, a file path, or --insecure with --sha256 HEX from a trusted place"
      proto="=https,file,http";;
  esac
  # a relative path (dist/tando-0.2.2.tar.gz) is a path too
  case $from in /*|file://*|http://*|https://*) ;; *) [ ! -f "$from" ] || from=$PWD/$from;; esac
  name=${from##*/}
  signed=0
  case $from in
    /*) cp "$from" "$tmp/a.tgz" || die "cannot read $from"
        # a local archive: its signature when it has one next to it, else the --sha256 given. A
        # .sha256 beside it is never enough: whoever changed the archive could change that too.
        if [ -f "$from.sig" ]; then cp "$from.sig" "$tmp/a.sig" && signed=1
        elif [ -z "$sum" ]; then
          die "$name has no signature ($name.sig is not next to it), so it cannot be checked. Nothing was installed.
  For your own build, pass its checksum: --sha256 \$(cut -d' ' -f1 < $from.sha256)"
        fi;;
    file://*|http://*|https://*)
      say "downloading $from"
      curl -fsSL --proto "$proto" --proto-redir "$proto" -o "$tmp/a.tgz" "$from" || die "download failed: $from"
      # a download is trusted by its signature; a checksum from the same place proves nothing more
      # (<url>.sig goes before any ?query: tando-X.tar.gz.sig?q, not tando-X.tar.gz?q.sig)
      if curl -fsSL --proto "$proto" --proto-redir "$proto" -o "$tmp/a.sig" "${from%%\?*}.sig${from#"${from%%\?*}"}" 2> /dev/null; then signed=1
      elif [ -z "$sum" ]; then
        die "$name has no signature ($from.sig not found), so it cannot be checked. Nothing was installed.
  Releases are signed from 0.2.3 on; for an older one pass --sha256 HEX from a place you trust."
      else say "warning: $name is not signed; trusting the --sha256 you gave"; fi;;
    *) die "--from takes a path, a file:// or an https:// URL";;
  esac
  [ "$signed" = 1 ] && verify "$tmp/a.tgz" "$tmp/a.sig" "$name"
  if [ -n "$sum" ]; then
    case $sum in *[!0-9a-fA-F]*) die "bad checksum: $sum";; esac
    got=$(sha256 "$tmp/a.tgz")
    [ "$got" = "$(printf '%s' "$sum" | tr 'A-F' 'a-f')" ] || die "checksum mismatch: expected $sum, got $got"
    say "checksum ok ($got)"
  elif [ "$signed" = 0 ]; then
    die "no signature and no checksum for $from (pass --sha256 HEX)"
  fi
  # refuse absolute names and ".." before unpacking
  tar -tzf "$tmp/a.tgz" > "$tmp/list" || die "not a tar.gz archive"
  if grep -qE '^/|(^|/)\.\.(/|$)' "$tmp/list"; then die "archive has unsafe paths"; fi
  # and no symbolic or hard links: a link named bin/tando would be followed by the chmod below,
  # as root with --system (the release archive has none)
  tar -tvzf "$tmp/a.tgz" > "$tmp/vlist" 2> /dev/null || die "not a tar.gz archive"
  if grep -q '^[lh]' "$tmp/vlist"; then die "archive has links; nothing was installed"; fi
  mkdir "$tmp/x" || die "mktemp dir vanished"
  tar -xzf "$tmp/a.tgz" -C "$tmp/x" || die "cannot unpack the archive"
  src=$(find "$tmp/x" -mindepth 1 -maxdepth 1 -type d | head -1)
  [ "$(find "$tmp/x" -mindepth 1 -maxdepth 1 | wc -l | tr -d ' ')" = 1 ] || die "archive must hold one directory"
else
  src=$(cd "$(dirname "$self")" && pwd -P)
fi
[ -f "$src/bin/tando" ] && [ -f "$src/lib/common.sh" ] && [ -d "$src/server" ] ||
  die "$src does not look like tando (bin/tando, lib/common.sh, server/)"
ver=$(tr -d ' \n' < "$src/VERSION" 2> /dev/null)
[ -n "$ver" ] || ver=unknown
# the signature covers the bytes, not the file name: an older signed archive renamed is refused,
# whether the version was asked for or is only in the name tando-X.Y.Z.tar.gz (a path or a URL)
[ -z "$version" ] || [ "$ver" = "$version" ] || die "the archive holds tando $ver, not $version; nothing was installed"
# (a path or a URL, without any ?query)
n=${from%%\?*}; n=${n##*/}
case $n in
  tando-[0-9]*.tar.gz) n=${n#tando-}; n=${n%.tar.gz}
    [ "$n" = "$ver" ] || die "tando-$n.tar.gz holds tando $ver, not $n; nothing was installed";;
esac
# an archive's VERSION is X.Y.Z (a release always is): anything else could not be compared below
if [ -n "$from" ]; then
  case $ver in [0-9]*.[0-9]*.[0-9]*) case $ver in *[!0-9.]*|*.*.*.*) ver="";; esac;; *) ver="";; esac
  [ -n "$ver" ] || die "the archive's VERSION is not X.Y.Z; nothing was installed"
fi
# no downgrade by surprise (an older signed release served as the latest one, say)
cur=$(tr -d ' \n' < "$prefix/lib/tando/VERSION" 2> /dev/null)
if [ "$downgrade" = 0 ] && ver_older "$ver" "$cur"; then
  die "refusing to replace tando $cur with the older $ver (nothing was installed); --allow-downgrade does it"
fi

# ---- install -----------------------------------------------------------------------------------

mkdir -p "$prefix" 2> /dev/null
if [ ! -w "$prefix" ] || { [ -d "$prefix/lib" ] && [ ! -w "$prefix/lib" ]; }; then
  [ "$system" = 1 ] || die "$prefix is not writable (use --system for /usr/local with sudo, or --prefix)"
  SUDO="sudo"
  say "using sudo for $prefix"
fi
run() { $SUDO "$@"; }

dest=$prefix/lib/tando
run mkdir -p "$prefix/lib" "$prefix/bin" || die "cannot create $prefix/lib and $prefix/bin"
new=$(run mktemp -d "$prefix/lib/.tando-new.XXXXXX") || die "cannot write to $prefix/lib"
for d in bin lib server templates completions macos; do   # what tando reads from $TANDO_HOME
  [ -d "$src/$d" ] && { run cp -R "$src/$d" "$new/" || die "copy failed"; }
done
for f in VERSION README.md CHANGELOG.md LICENSE install.sh uninstall.sh; do
  [ -f "$src/$f" ] && { run cp "$src/$f" "$new/" || die "copy failed"; }
done
# BUILD: "+<short sha>[-dirty]" when this is a git checkout that is not exactly its release tag
# (tando --version and the server's VERSION show 0.2.2+abc1234; versions are compared without it).
# A release archive has no .git: no BUILD file, the version is plain.
rm -f "$new/BUILD"
# (only for a tree on disk: git is never run inside an unpacked archive, whose .git could be anything)
if [ -z "$from" ] && [ -e "$src/.git" ] && command -v git > /dev/null 2>&1 && bsha=$(git -C "$src" rev-parse --short=7 HEAD 2> /dev/null) && [ -n "$bsha" ]; then
  bd=""; [ -z "$(git -C "$src" status --porcelain --untracked-files=no 2> /dev/null)" ] || bd=-dirty
  if git -C "$src" describe --exact-match --tags --match "v$ver" HEAD > /dev/null 2>&1 && [ -z "$bd" ]; then :
  else printf '+%s%s\n' "$bsha" "$bd" | run tee "$new/BUILD" > /dev/null || die "copy failed"; fi
fi
# the Go server programs: a release has them in server/linux-<cpu>/ (copied above); a checkout
# builds them into dist/server/linux-<cpu>/ (scripts/build-server.sh, which needs Go) and keeps
# the shell programs they replaced in server/legacy/, which are not installed
if [ -f "$src/srv/go.mod" ]; then
  run rm -rf "${new:?}/server/legacy"
  if command -v go > /dev/null 2>&1; then
    "$src/scripts/build-server.sh" -q || die "could not build the server programs (scripts/build-server.sh)"
  fi
  for c in amd64 arm64; do
    run mkdir -p "$new/server/linux-$c" || die "copy failed"
    for d in "$src"/srv/cmd/*/; do
      n=${d%/}; n=${n##*/}
      [ -f "$src/dist/server/linux-$c/$n" ] ||
        die "missing dist/server/linux-$c/$n: build it with scripts/build-server.sh (needs Go)"
      run cp "$src/dist/server/linux-$c/$n" "$new/server/linux-$c/" || die "copy failed"
    done
  done
fi
run chmod -R u+rwX,go+rX,go-w "$new"
run chmod 755 "$new/bin/tando"
# the manifest lists every path outside the tree that uninstall.sh may remove
{
  echo "# tando $ver installed $(date -u +%Y-%m-%dT%H:%M:%SZ) from ${from:-$src}"
  echo "$prefix/bin/tando"
  if [ "$comps" = 1 ]; then
    [ -f "$src/completions/tando.bash" ] && echo "$prefix/share/bash-completion/completions/tando"
    [ -f "$src/completions/_tando" ] && echo "$prefix/share/zsh/site-functions/_tando"
  fi
} > "$tmp/manifest"
run cp "$tmp/manifest" "$new/.manifest"

# swap the trees: one rename makes the new version live; the old one is removed afterwards
old=""
if [ -e "$dest" ]; then
  old=$prefix/lib/.tando-old.$(date +%s)
  run mv "$dest" "$old" || die "cannot move the old install aside"
fi
run mv "$new" "$dest" || { [ -n "$old" ] && run mv "$old" "$dest"; die "cannot put the new install in place"; }
[ -n "$old" ] && run rm -rf "${old:?}"

run ln -sfn ../lib/tando/bin/tando "$prefix/bin/tando" || die "cannot link $prefix/bin/tando"
if [ "$comps" = 1 ]; then
  if [ -f "$dest/completions/tando.bash" ]; then
    run mkdir -p "$prefix/share/bash-completion/completions" &&
      run cp "$dest/completions/tando.bash" "$prefix/share/bash-completion/completions/tando"
  fi
  if [ -f "$dest/completions/_tando" ]; then
    run mkdir -p "$prefix/share/zsh/site-functions" &&
      run cp "$dest/completions/_tando" "$prefix/share/zsh/site-functions/_tando"
  fi
fi

"$prefix/bin/tando" help > /dev/null 2>&1 || die "installed, but $prefix/bin/tando help fails"
say "tando $ver installed: $prefix/bin/tando -> $dest"

# ---- the dashboard add-on ----------------------------------------------------------------------
# tando-dash (~/.local/lib/tando-dash, `tando addon install dashboard`) is built for one tando: an
# older one left beside a new CLI refuses it or reads it wrong. When the add-on is installed and
# its binary is not this exact build, replace it: from a checkout, build it here (Go and npm, as
# scripts/release-dashboard.sh does; only with --build-dashboard or a yes on the terminal); from a
# release, download that release's add-on (signed).
# `tando addon install` stops a running tando-dash, so the next start is the new one. Only for an
# install the dashboard uses (~/.local, or what PATH or menubar.conf names), or TANDO_INSTALL_DASH=1;
# TANDO_INSTALL_DASH=0 skips it.
dash_refresh() {
  local lib=$HOME/.local/lib/tando-dash have want plat mb="" f=""
  [ -x "$lib/current/tando-dash" ] || return 0
  case ${TANDO_INSTALL_DASH:-} in
    0) return 0;;
    1) ;;
    *) [ -f "$HOME/.config/tando/menubar.conf" ] && mb=$(sed -n 's/^tando=//p' "$HOME/.config/tando/menubar.conf" | head -1)
       [ "$prefix" = "$HOME/.local" ] || [ "$mb" = "$prefix/bin/tando" ] ||
         [ "$(command -v tando 2> /dev/null)" = "$prefix/bin/tando" ] || return 0;;
  esac
  want=$ver$(cat "$dest/BUILD" 2> /dev/null | head -1)
  have=$("$lib/current/tando-dash" --version 2> /dev/null | head -1)
  [ "$have" = "tando-dash $want" ] && return 0
  say "the dashboard add-on is ${have:-unreadable}, this tando is $want: replacing it"
  if [ -f "$src/addons/dashboard/server/go.mod" ]; then
    case $(uname -s)/$(uname -m) in
      Darwin/*) plat=darwin-universal;; Linux/x86_64|Linux/amd64) plat=linux-amd64;; Linux/aarch64|Linux/arm64) plat=linux-arm64;;
      *) say "warning: no dashboard build for $(uname -sm)"; return 0;;
    esac
    # npm ci downloads packages and runs their install scripts: never without a yes
    if [ "$builddash" = 0 ] && [ "${TANDO_INSTALL_DASH:-}" != 1 ]; then
      if [ -t 1 ] && { : < /dev/tty; } 2> /dev/null; then
        printf 'install: rebuild it now? That runs npm ci in addons/dashboard/web (downloads packages, runs their install scripts) and go build [y/N] ' > /dev/tty
        read -r f < /dev/tty || f=""
        case $f in y|Y|yes) ;; *) say "the dashboard add-on was left as it is: ./install.sh --build-dashboard rebuilds it"; return 0;; esac
      else
        say "the dashboard add-on was left as it is: ./install.sh --build-dashboard rebuilds it (Go; npm ci in addons/dashboard/web)"
        return 0
      fi
    fi
    if ! command -v go > /dev/null 2>&1 || ! command -v npm > /dev/null 2>&1; then
      say "warning: the dashboard add-on is out of date and building it needs Go and npm: install them and
  run ./install.sh again, or remove it (tando addon uninstall dashboard)"
      return 0
    fi
    say "building the dashboard add-on: npm ci and npm run build in addons/dashboard/web, then go build"
    "$src/scripts/release-dashboard.sh" --unsigned --only "$plat" --version "$want" --out "$tmp/dash" > "$tmp/dash.out" 2>&1 &&
      f=$tmp/dash/tando-dash-$want-$plat.tar.gz && [ -f "$f" ] ||
      { sed 's/^/  /' "$tmp/dash.out" | tail -5 >&2; say "warning: could not build the dashboard add-on (scripts/release-dashboard.sh)"; return 0; }
    set -- --from "$f" --sha256 "$(cut -d' ' -f1 < "$f.sha256")"   # (built here, just now)
  else set -- --version "$ver"; fi
  "$prefix/bin/tando" addon install dashboard "$@" > "$tmp/dash.out" 2>&1; f=$?
  sed 's/^/  /' "$tmp/dash.out"
  [ "$f" = 0 ] || say "warning: the dashboard add-on was not replaced: run tando addon install dashboard"
}
dash_refresh
case ":$PATH:" in
  *":$prefix/bin:"*) ;;
  *) say "add $prefix/bin to PATH, e.g.  echo 'export PATH=\"$prefix/bin:\$PATH\"' >> ~/.zshrc";;
esac
if [ "$comps" = 1 ] && [ -f "$dest/completions/_tando" ]; then
  say "zsh completion: add  fpath=($prefix/share/zsh/site-functions \$fpath)  before compinit"
fi
}
main "$@"
}
