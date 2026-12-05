# shellcheck shell=bash
# help: addon install dashboard|mcp [--version V] [--from PATH|URL] [--sha256 HEX] [--allow-downgrade] | uninstall dashboard|mcp | status   the add-ons (tando-dash, tando-mcp)
#
# lib/cmd-addon.sh: `tando addon`. Installs the dashboard add-on, which ships as its own release
# asset (tando-dash-<v>-<darwin-universal|linux-amd64|linux-arm64>.tar.gz of the same GitHub
# release as the client; scripts/release-dashboard.sh builds it). A download is checked against its
# signature (<asset>.sig, ssh-keygen -Y verify with lib/release-keys), or the --sha256 you give for
# an unsigned one, a local archive too (a .sha256 next to it is not read). Only then is it unpacked,
# installed as ~/.local/lib/tando-dash/<v>/ with a
# `current` link, and linked as ~/.local/bin/tando-dash. `tando dashboard` (lib/cmd-dashboard.sh)
# runs it. The MCP add-on (tando-mcp, `tando mcp`) ships the same way: tando-mcp-<v>-<platform>.tar.gz
# (scripts/release-dashboard.sh --addon mcp), into ~/.local/lib/tando-mcp/<v>/ and
# ~/.local/bin/tando-mcp. bash 3.2.

AD_REPO=${TANDO_REPO:-rasisbuldan/tando}
AD_LIB=$HOME/.local/lib/tando-dash
AD_BIN=$HOME/.local/bin/tando-dash
AD_PROG=tando-dash

# ad_select name: the add-on's program, install directory and link
ad_select() {
  case $1 in
    mcp) AD_PROG=tando-mcp;;
    *) AD_PROG=tando-dash;;
  esac
  AD_LIB=$HOME/.local/lib/$AD_PROG AD_BIN=$HOME/.local/bin/$AD_PROG
}

cmd_addon() {
  local sub=${1:-status} name="" ver="" from="" sum="" insecure=0 down=0
  [ $# -gt 0 ] && shift
  while [ $# -gt 0 ]; do
    case $1 in
      --version) [ $# -ge 2 ] || die "addon: --version needs a value"; ver=$2; shift;;
      --from) [ $# -ge 2 ] || die "addon: --from needs a path or URL"; from=$2; shift;;
      --sha256) [ $# -ge 2 ] || die "addon: --sha256 needs a checksum"; sum=$2; shift;;
      --insecure) insecure=1;;
      --allow-downgrade) down=1;;
      -*) die "addon: unknown argument: $1 (tando help addon)";;
      *) [ -z "$name" ] || die "addon: one add-on at a time"; name=$1;;
    esac
    shift
  done
  case $sub in
    install|uninstall|status) ;;
    *) die "addon: unknown subcommand: $sub (tando addon install dashboard|mcp | uninstall dashboard|mcp | status)";;
  esac
  [ -z "$name" ] || [ "$name" = dashboard ] || [ "$name" = mcp ] || die "addon: no add-on called $name (there are: dashboard, mcp)"
  [ "$sub" = status ] || [ -n "$name" ] || die "addon: $sub which add-on? (tando addon $sub dashboard, or mcp)"
  ad_select "$name"
  case $sub in
    install) ad_install "$ver" "$from" "$sum" "$insecure" "$down";;
    uninstall) ad_uninstall;;
    status) ad_status;;
  esac
}

ad_client() { tr -d ' \n' 2> /dev/null < "$TANDO_HOME/VERSION" || echo unknown; }
# the client's whole version, with a checkout's +<sha>[-dirty] (what tando --version prints)
ad_client_build() { printf '%s%s\n' "$(ad_client)" "$(client_build)"; }
ad_installed() { [ -f "$AD_LIB/current/VERSION" ] && tr -d ' \n' < "$AD_LIB/current/VERSION"; }
# what the installed binary says it is (its VERSION file can be right while the binary is not)
ad_binver() { "$AD_LIB/current/$AD_PROG" --version 2> /dev/null | sed -n "1s/^$AD_PROG //p"; }
ad_tilde() { local t='~'; printf '%s\n' "${1/#$HOME/$t}"; }

ad_platform() {
  case $(uname -s) in
    Darwin) echo darwin-universal;;
    Linux) case $(uname -m) in
             x86_64|amd64) echo linux-amd64;;
             aarch64|arm64) echo linux-arm64;;
             *) die "addon: no dashboard build for $(uname -m)";;
           esac;;
    *) die "addon: no dashboard build for $(uname -s)";;
  esac
}

ad_sha256() {
  if command -v shasum > /dev/null 2>&1; then shasum -a 256 "$1"
  elif command -v sha256sum > /dev/null 2>&1; then sha256sum "$1"
  elif command -v openssl > /dev/null 2>&1; then openssl dgst -sha256 -r "$1"
  else die "addon: no shasum, sha256sum or openssl to verify the download"
  fi | cut -d' ' -f1
}

# the dash.lock fields (JSON on one line): pid, port
ad_lock_get() { sed -n "s/.*\"$1\":\([0-9][0-9]*\).*/\1/p" "$CFG/dash.lock" 2> /dev/null | head -1; }
# ad_isdash <pid>: a live (not zombie) process whose program is tando-dash (the name, not a path's substring)
ad_isdash() {
  local l st c
  l=$(ps -p "$1" -o stat=,comm= 2> /dev/null) || return 1
  l=${l#"${l%%[! ]*}"}   # (macOS pads the columns: "   Ss   /path/to/tando-dash")
  st=${l%% *}; c=${l#"$st"}; c=${c#"${c%%[! ]*}"}
  case $st in Z*) return 1;; esac
  [ "${c##*/}" = tando-dash ]
}
# the pid of a running tando-dash (the lock names a live process that is a tando-dash), else nothing
ad_running_pid() {
  local p
  p=$(ad_lock_get pid)
  [ -n "$p" ] && kill -0 "$p" 2> /dev/null && ad_isdash "$p" || return 1
  printf '%s\n' "$p"
}
# ad_lock_free: nobody holds dash.lock (perl's flock; without perl: the lock's pid is no tando-dash)
ad_lock_free() {
  [ -f "$CFG/dash.lock" ] || return 0
  if command -v perl > /dev/null 2>&1; then
    perl -MFcntl=:flock -e 'open(my $f, "<", $ARGV[0]) or exit 0; exit(flock($f, LOCK_EX | LOCK_NB) ? 0 : 1)' "$CFG/dash.lock"
  else ! ad_isdash "$1"; fi
}

# ad_older A B: both X.Y.Z (a +<sha> ignored) and A is older than B
ad_older() {
  case ${1%%+*}/${2%%+*} in *[!0-9./]*|*..*|/*|*/) return 1;; esac
  printf '%s %s\n' "${1%%+*}" "${2%%+*}" | awk '{ split($1, a, "."); split($2, b, ".")
    for (i = 1; i <= 3; i++) if (a[i] + 0 != b[i] + 0) exit !(a[i] + 0 < b[i] + 0); exit 1 }'
}

# ad_verify <file> <sig>: signed by a tando release key (lib/release-keys; TANDO_RELEASE_KEYS
# replaces it), else stop
ad_verify() {
  local keys=${TANDO_RELEASE_KEYS:-$TANDO_HOME/lib/release-keys} out
  [ -z "${TANDO_RELEASE_KEYS:-}" ] || echo "addon: warning: checking with the keys in TANDO_RELEASE_KEYS=$TANDO_RELEASE_KEYS, not the release keys" >&2
  grep -q '^tando-release ' "$keys" 2> /dev/null ||
    die "addon: this tree has no release key yet ($(ad_tilde "$keys")), so the signature cannot be checked (nothing was installed): build the add-on from a checkout (./install.sh there), or wait for a signed release"
  command -v ssh-keygen > /dev/null 2>&1 || die "addon: ssh-keygen (OpenSSH 8.1 or newer) is needed to check the signature"
  out=$(ssh-keygen -Y verify -f "$keys" -I tando-release -n tando-release -s "$2" < "$1" 2>&1) ||
    die "addon: SIGNATURE CHECK FAILED: the archive is not what the tando release key signed ($(printf '%s' "$out" | head -1)); nothing was installed"
  echo "signature ok"
}

# ad_stop: stop a running tando-dash (the lock's pid, when it is one); the next start is the new one.
# Gone = its lock is free (a zombie that kill -0 still finds holds no lock); SIGKILL only to a pid
# that is still that tando-dash.
ad_stop() {
  local p i
  p=$(ad_running_pid) || return 0
  kill "$p" 2> /dev/null
  i=0; while ! ad_lock_free "$p" && [ $i -lt 100 ]; do sleep 0.1; i=$((i + 1)); done
  if ! ad_lock_free "$p" && ad_isdash "$p"; then
    kill -9 "$p" 2> /dev/null
    i=0; while ! ad_lock_free "$p" && [ $i -lt 20 ]; do sleep 0.1; i=$((i + 1)); done
  fi
  echo "stopped tando-dash (pid $p)"
}

ad_install() {
  local ver=$1 from=$2 sum=$3 insecure=$4 down=${5:-0} plat client asset tmp got d v f proto="=https,file" pinned=0 signed=0 isfile=0 b
  client=$(ad_client)
  plat=$(ad_platform)
  case $ver in v*) ver=${ver#v};; esac
  case $ver in *[!0-9.]*) die "addon: bad version: $ver";; esac
  [ -n "$ver" ] && pinned=1
  [ -n "$ver" ] || ver=$client
  asset=$AD_PROG-$ver-$plat.tar.gz
  tmp=$(mktemp -d "${TMPDIR:-/tmp}/tando-addon.XXXXXX") || die "addon: mktemp failed"
  # shellcheck disable=SC2064
  trap "rm -rf '$tmp'" EXIT
  if [ -z "$from" ]; then
    pinned=1
    case $AD_REPO in OWNER/*) die "addon: set TANDO_REPO=<owner>/<repo>";; esac
    from=https://github.com/$AD_REPO/releases/download/v$ver/$asset
  fi
  case $from in
    http://*) [ "$insecure" = 1 ] || die "addon: refusing plain http: $from (use https://, a file path, or --insecure with --sha256 HEX)"
              proto="=https,file,http";;
  esac
  case $from in /*|file://*|http://*|https://*) ;; *) [ ! -f "$from" ] || from=$PWD/$from;; esac
  case $from in
    /*) cp "$from" "$tmp/a.tgz" 2> /dev/null || die "addon: cannot read $from"
        isfile=1
        # its .sig, else the --sha256 given: a .sha256 beside it proves nothing (it changes with it)
        if [ -f "$from.sig" ]; then cp "$from.sig" "$tmp/a.sig" && signed=1
        elif [ -z "$sum" ]; then
          die "addon: $(basename "$from") has no signature next to it (nothing was installed); for your own build pass --sha256 HEX (its .sha256 holds it)"
        fi;;
    file://*|http://*|https://*)
      command -v curl > /dev/null 2>&1 || die "addon: curl is needed to download $from"
      note "downloading $from"
      curl -fsSL --proto "$proto" --proto-redir "$proto" -o "$tmp/a.tgz" "$from" || die "addon: download failed: $from (is there a release v$ver with $asset?)"
      # a download is trusted by its signature; a checksum from the same place proves nothing more
      # (<url>.sig goes before any ?query: tando-X.tar.gz.sig?q, not tando-X.tar.gz?q.sig)
      if curl -fsSL --proto "$proto" --proto-redir "$proto" -o "$tmp/a.sig" "${from%%\?*}.sig${from#"${from%%\?*}"}" 2> /dev/null; then signed=1
      elif [ -z "$sum" ]; then
        die "addon: $asset has no signature ($from.sig not found; nothing was installed). Releases are signed from 0.2.3 on; for an older one pass --sha256 HEX from a place you trust"
      fi;;
    *) die "addon: --from takes a path, a file:// or an https:// URL";;
  esac
  [ "$signed" = 1 ] && ad_verify "$tmp/a.tgz" "$tmp/a.sig"
  if [ -n "$sum" ]; then
    case $sum in *[!0-9a-fA-F]*) die "addon: bad checksum: $sum";; esac
    got=$(ad_sha256 "$tmp/a.tgz")
    [ "$got" = "$(printf '%s' "$sum" | tr 'A-F' 'a-f')" ] || die "addon: checksum mismatch: expected $sum, got $got (nothing was installed)"
  elif [ "$signed" = 0 ]; then
    die "addon: no signature and no checksum for $from: pass --sha256 HEX (nothing was installed)"
  fi
  # only now is anything looked at: safe names, plain files, one directory
  tar -tzf "$tmp/a.tgz" > "$tmp/list" 2> /dev/null || die "addon: not a tar.gz archive"
  if grep -qE '^/|(^|/)\.\.(/|$)' "$tmp/list"; then die "addon: archive has unsafe paths (nothing was installed)"; fi
  tar -tvzf "$tmp/a.tgz" 2> /dev/null | grepq '^[lh]' && die "addon: archive has links (nothing was installed)"
  mkdir "$tmp/x" && tar -xzf "$tmp/a.tgz" -C "$tmp/x" || die "addon: cannot unpack the archive"
  [ "$(find "$tmp/x" -mindepth 1 -maxdepth 1 | wc -l | tr -d ' ')" = 1 ] || die "addon: archive must hold one directory"
  d=$(find "$tmp/x" -mindepth 1 -maxdepth 1 -type d | head -1)
  [ -n "$d" ] && [ -f "$d/$AD_PROG" ] && [ -f "$d/VERSION" ] || die "addon: archive has no $AD_PROG and VERSION"
  v=$(tr -d ' \n' < "$d/VERSION")
  # X.Y.Z; a local archive may be a checkout's own build, X.Y.Z+<sha>[-dirty] (install.sh makes one)
  case $v in
    *+*) b=${v#*+}
         [ "$isfile" = 1 ] || v=""
         case ${v%%+*} in [0-9]*.[0-9]*.[0-9]*) case ${v%%+*} in *[!0-9.]*) v="";; esac;; *) v="";; esac
         case ${b%-dirty} in ""|*[!0-9a-f]*) v="";; esac;;
    [0-9]*.[0-9]*.[0-9]*) case $v in *[!0-9.]*) v="";; esac;;
    *) v="";;
  esac
  [ -n "$v" ] || die "addon: the archive's VERSION is not X.Y.Z"
  [ "$pinned" = 0 ] || [ "$v" = "$ver" ] || die "addon: the archive holds version $v, not $ver (nothing was installed)"
  # no downgrade by surprise: an older X.Y.Z than the installed binary only when a version was named
  # (--version, or this client's own) or --allow-downgrade
  f=$(ad_binver)
  if [ "$pinned" = 0 ] && [ "$down" = 0 ] && ad_older "$v" "$f"; then
    die "addon: refusing to replace the $([ "$AD_PROG" = tando-mcp ] && echo "mcp add-on" || echo dashboard) $f with the older $v (nothing was installed); --allow-downgrade does it"
  fi
  chmod 755 "$d/$AD_PROG"
  "$d/$AD_PROG" --version > "$tmp/ver" 2>&1 || die "addon: the downloaded $AD_PROG does not run on this machine ($(head -1 "$tmp/ver")); nothing was installed"
  grep -q "$AD_PROG $v\$" "$tmp/ver" || die "addon: $AD_PROG says '$(head -1 "$tmp/ver")', the archive says $v (nothing was installed)"
  # install: <v>/ then the links
  mkdir -p "$AD_LIB" "$(dirname "$AD_BIN")" || die "addon: cannot create $AD_LIB"
  if [ -e "$AD_BIN" ] || [ -L "$AD_BIN" ]; then
    case $(readlink "$AD_BIN" 2> /dev/null) in
      *lib/$AD_PROG/*) ;;
      *) die "addon: $(ad_tilde "$AD_BIN") exists and is not the add-on's link: remove it first (nothing was changed)";;
    esac
  fi
  rm -rf "${AD_LIB:?}/.new" "${AD_LIB:?}/$v"
  mv "$d" "$AD_LIB/.new" && mv "$AD_LIB/.new" "$AD_LIB/$v" || die "addon: cannot put $AD_LIB/$v in place"
  # the quarantine attribute comes off the files that were just verified, nothing else
  if [ "$(uname -s)" = Darwin ] && command -v xattr > /dev/null 2>&1; then
    for f in "$AD_LIB/$v"/*; do [ -f "$f" ] && xattr -d com.apple.quarantine "$f" > /dev/null 2>&1; done
  fi
  ln -sfn "$v" "$AD_LIB/current" && ln -sfn "../lib/$AD_PROG/current/$AD_PROG" "$AD_BIN" || die "addon: cannot make the links"
  for f in "$AD_LIB"/*; do
    case ${f##*/} in current|"$v") ;; *) [ -d "$f" ] && rm -rf "${f:?}";; esac
  done
  local what=dashboard; [ "$AD_PROG" = tando-mcp ] && what=mcp
  echo "$what $v installed: $(ad_tilde "$AD_BIN") -> $(ad_tilde "$AD_LIB")/$v ($([ "$signed" = 1 ] && echo signature || echo checksum) ok)"
  [ "${v%%+*}" = "$client" ] || echo "note: the client is $client and $AD_PROG is $v: use matching versions (tando addon install $what)"
  if [ "$what" = mcp ]; then
    echo "Next: tando mcp init (what an agent may read), then give your MCP client {\"command\": \"tando\", \"args\": [\"mcp\"]}"
    return 0
  fi
  # a running tando-dash is the old program (old API, old page): stop it, the next start is this one
  ad_stop
  case ":$PATH:" in *":$(dirname "$AD_BIN"):"*) ;; *) echo "add $(ad_tilde "$(dirname "$AD_BIN")") to PATH to run tando-dash by name; \`tando dashboard\` works without it";; esac
  echo "Open it: tando dashboard   (or the menu bar's Open dashboard)"
}

ad_uninstall() {
  local did="" f
  if [ "$AD_PROG" = tando-mcp ]; then
    if [ -L "$AD_BIN" ]; then
      case $(readlink "$AD_BIN") in *lib/tando-mcp/*) rm -f "$AD_BIN"; echo "removed $(ad_tilde "$AD_BIN")"; did=1;; esac
    fi
    [ -d "$AD_LIB" ] && { rm -rf "${AD_LIB:?}"; echo "removed $(ad_tilde "$AD_LIB")"; did=1; }
    rmdir "$(dirname "$AD_LIB")" 2> /dev/null
    [ -z "$did" ] && echo "the mcp add-on is not installed" || echo "the mcp add-on is removed (mcp.conf and mcp-audit.log stay: they are yours)"
    return 0
  fi
  ad_stop
  if [ -L "$AD_BIN" ]; then
    case $(readlink "$AD_BIN") in *lib/tando-dash/*) rm -f "$AD_BIN"; echo "removed $(ad_tilde "$AD_BIN")"; did=1;; esac
  fi
  [ -d "$AD_LIB" ] && { rm -rf "${AD_LIB:?}"; echo "removed $(ad_tilde "$AD_LIB")"; did=1; }
  rmdir "$(dirname "$AD_LIB")" 2> /dev/null   # ~/.local/lib stays when anything else is in it
  for f in "$CFG/dash.lock" "$CFG/cache/ls-all.json" "$CFG/cache/dash-sessions.json" "$CFG/cache/dash-idem.json" \
           "$CFG/cache/dash-port" "$CFG/cache/dash-ops"; do
    [ -e "$f" ] && { rm -rf "${f:?}"; did=1; }
  done
  [ -z "$did" ] && echo "the dashboard is not installed" || echo "the dashboard add-on is removed (its lock, sessions and cache too)"
  return 0
}

ad_status() {
  local inst client p port bv
  ad_select dashboard
  inst=$(ad_installed); client=$(ad_client_build)
  ui_box_open "tando addon"
  if [ -n "$inst" ]; then
    # the binary's own --version: the VERSION file beside it can be right while the binary is not
    bv=$(ad_binver)
    ui_kv dashboard "${bv:-unreadable} ($(ad_tilde "$AD_LIB")/current)"
    # X.Y.Z decides; a dashboard built from a checkout (+<sha>) must also be this commit's
    if [ -z "$bv" ] || [ "${bv%%+*}" != "${client%%+*}" ]; then
      ui_kv client "$client: versions differ, run tando addon install dashboard"
    elif [ "$bv" != "$client" ] && [ "$bv" != "${bv%%+*}" ]; then
      ui_kv client "$client: dashboard from another commit, run ./install.sh"
    else ui_kv client "$client (same version)"; fi
  else
    ui_kv dashboard "not installed (tando addon install dashboard)"
    ui_kv client "$client"
  fi
  ad_select mcp
  inst=$(ad_installed)
  if [ -n "$inst" ]; then ui_kv mcp "$inst ($(ad_tilde "$AD_LIB")/current)"
  else ui_kv mcp "not installed (tando addon install mcp)"; fi
  ad_select dashboard
  if p=$(ad_running_pid); then
    port=$(ad_lock_get port)
    ui_kv running "yes (pid $p, http://127.0.0.1:$port/)"
  else ui_kv running no; fi
  ui_box_close
}
