# Releasing and installing tando

## Versions

- `VERSION` holds the client version, `X.Y.Z`. The server agent ships inside the client (it is
  installed by `tando host setup`), so one version covers both.
- Bump Z for fixes, Y for new commands or agent verbs, X for a change to the agent protocol that an
  older client cannot read (the protocol only appends fields, so this should be rare).
- Every user-visible change gets a line under "Unreleased" in `CHANGELOG.md`.

## Making a release

```
test/all.sh && test/portability.sh             # the full tier and portability green, on a Mac
$EDITOR VERSION CHANGELOG.md                   # 0.2.3; move "Unreleased" under "## 0.2.3 - <date>"
completions/gen.sh                             # if commands changed (lint warns RL12 otherwise)
export TANDO_SIGN_KEY=~/.ssh/tando-release     # the release key (see "Signing"); never in the repo
scripts/release.sh                             # dist/tando-0.2.3.tar.gz, .sha256, .sig, SHA256SUMS(.sig)
scripts/release-dashboard.sh                   # dist/tando-dash-0.2.3-<platform>.tar.gz, .sha256, .sig
scripts/release-dashboard.sh --addon mcp       # dist/tando-mcp-0.2.3-<platform>.tar.gz, .sha256, .sig
scripts/release.sh --check                     # optional: builds twice (Go from an empty cache), compares bytes
v=0.2.3 files="dist/tando-$v.tar.gz dist/tando-$v.tar.gz.sig dist/tando-$v.tar.gz.sha256 dist/SHA256SUMS dist/SHA256SUMS.sig"
for p in darwin-universal linux-amd64 linux-arm64; do
  for a in tando-dash tando-mcp; do
    files="$files dist/$a-$v-$p.tar.gz dist/$a-$v-$p.tar.gz.sig dist/$a-$v-$p.tar.gz.sha256"
  done
done
ls $files > /dev/null &&                       # every file there, each .sig too, or stop here
git tag -a v$v -m "tando $v" && git push origin v$v &&
gh release create v$v $files install.sh --notes-file <(sed -n "/^## $v/,/^## /p" CHANGELOG.md | sed '$d')
```

The files are named one by one, each archive with its `.sig`: a missing signature stops the
upload before the tag. Both add-ons (the dashboard, `tando-dash`, and the MCP server, `tando-mcp`)
are release assets of the same version: `tando addon install dashboard|mcp` downloads them from it.

`scripts/release.sh` and `scripts/release-dashboard.sh` stop at once without `TANDO_SIGN_KEY`
(`--unsigned` builds an unsigned one, for tests and packages: never publish it). Each signature is
checked against `lib/release-keys` right after it is made: a key that is not listed there fails the
release, since every user would refuse it.

The archive holds `tando-<v>/` with `bin/tando`, `lib/*.sh`, `server/*` (the shell programs),
`server/linux-amd64/<name>` and `server/linux-arm64/<name>` (the Go server programs, see
srv/README.md), `templates/*`, `completions/*`, `install.sh`, `uninstall.sh`, `VERSION`,
`README.md`, `CHANGELOG.md` (and `LICENSE` when there is one). No tests, examples, benchmarks,
Go source or `server/legacy/`. Making a release needs Go (`srv/go.mod`): `scripts/release.sh`
runs `scripts/build-server.sh` first.

**Go binaries**: `CGO_ENABLED=0`, `-trimpath`, `-buildvcs=false`, `-ldflags "-s -w -buildid= -X
.../buildinfo.Version=<VERSION>"`, `GOAMD64=v1`, `GOARM64=v8.0`, `GOTOOLCHAIN=local`, no
dependencies: the same source and Go version give the same bytes on any machine (verified on
macOS: a second build with an empty Go cache and another output directory). A different Go
version gives different bytes, so build releases with the Go that `srv/go.mod` names. Sizes at
0.1.1: the archive is 33 MB, nearly all of it the eight Go programs for two CPU types.

**Reproducible**: same input files, same bytes. The tar is written by perl's Archive::Tar from a
sorted list; every entry gets mtime `SOURCE_DATE_EPOCH` (default: the last commit's time, 0 when
there is none), uid/gid 0, empty owner names, mode 0755 for executables and 0644 otherwise; gzip
has no name and time 0. Verified: two builds on macOS give identical bytes. Not verified: that
macOS and Linux produce the same bytes (both use zlib through IO::Compress::Gzip, so they should;
a different zlib could change the compressed stream). The build needs a full perl (Archive::Tar,
IO::Compress::Gzip): macOS and GitHub runners have it, Debian `perl-base` alone does not.

## Signing

Release archives (`tando-<v>.tar.gz`, `SHA256SUMS`, each `tando-dash-<v>-<platform>.tar.gz`) are
signed with an SSH key: `ssh-keygen -Y sign` makes `<file>.sig` (SSHSIG, namespace
`tando-release`), and `ssh-keygen -Y verify` checks it. That is OpenSSH (8.1 or newer), which tando
needs anyway: macOS and every supported Linux have it, so nothing extra is installed. minisign and
cosign would be one more program to fetch, before the one being installed, and trusted the same way.

The public key is in two places that must agree (test/install-test.sh I6d checks it):
- `install.sh` (`RELEASE_KEYS`): the one-line install (`curl ... | bash`) has nothing else to trust;
- `lib/release-keys`: shipped in the client, read by `tando addon install dashboard`.

`tando host setup` installs the server programs from the installed client tree, which was checked
when it was installed; it downloads nothing.

**Making the key (once).** On the machine that makes releases, ideally with a passphrase:

```
ssh-keygen -t ed25519 -C tando-release -f ~/.ssh/tando-release
printf 'tando-release namespaces="tando-release" %s\n' "$(cut -d' ' -f1,2 ~/.ssh/tando-release.pub)"
```

Put the printed line in `lib/release-keys` and between the quotes of `RELEASE_KEYS=` in
`install.sh`, commit, and keep the private key off the repository (a password manager, or a
hardware key: `TANDO_SIGN_KEY` may name the `.pub` file of a key held by ssh-agent). The first
release made after that is the first signed one; older ones install only with `--sha256 HEX`.

**Rotating it.** An SSH signature carries no date, and `ssh-keygen -Y verify` checks a key's
`valid-before` against *today*: until that day the old key verifies anything it signs, old or new;
from that day on it verifies nothing, its old releases included. So `valid-before` means only "stop
trusting this key on this date". To rotate:

1. Make the new key as above and add its line next to the old one (both are trusted for now).
2. Re-sign every release that should stay installable with the new key, and upload the new `.sig`
   files over the old ones (`ssh-keygen -Y sign -f <new key> -n tando-release <archive>`; the
   archives do not change).
3. Remove the old line (or give it a `valid-before` a few days off, for clients still in flight),
   and release. From then on only the new key verifies.

```
tando-release namespaces="tando-release",valid-before="20271231" ssh-ed25519 AAAA...old
tando-release namespaces="tando-release" ssh-ed25519 AAAA...new
```

**When a key leaks**, delete its line at once (no grace date: the holder of the key can sign new
archives that verify until it is gone), re-sign the releases to keep with the new key, and release.
Installed clients keep the keys they shipped with: `tando addon install` checks with the installed
`lib/release-keys`, so tell users to update the client first (the one line fetches the new keys).

**Where the trust starts.** The one line runs install.sh, keys included, from `main`: whoever can push
to `main` can change both. The cautious can pin a tag instead,
`curl -fsSL https://raw.githubusercontent.com/rasisbuldan/tando/v0.2.3/install.sh | bash`.

**Checking by hand.** Any archive, or `SHA256SUMS` (then check the archives against it with
`shasum -a 256 -c SHA256SUMS`):

```
grep '^tando-release ' lib/release-keys > keys
ssh-keygen -Y verify -f keys -I tando-release -n tando-release -s SHA256SUMS.sig < SHA256SUMS
```

## Installing

```
curl -fsSL https://raw.githubusercontent.com/rasisbuldan/tando/main/install.sh | bash   # the latest release
curl -fsSL .../install.sh | TANDO_VERSION=0.2.3 bash -s -- --prefix DIR                 # pinned, elsewhere
./install.sh                                   # from a checkout or an unpacked release, into ~/.local
./install.sh --system                          # /usr/local, sudo when needed
./install.sh --from ~/Downloads/tando-0.2.3.tar.gz
./install.sh --version 0.2.3                   # from the GitHub release
./uninstall.sh [--prefix DIR | --system] [--purge]
```

- Which tree: `--from` or a version (`--version`, `TANDO_VERSION`) is a release archive. Without
  them, the tree install.sh sits in (a checkout, an unpacked release); when it sits in none (it came
  on stdin), the latest release, found through the redirect of `github.com/<repo>/releases/latest`.
- From a checkout, install.sh builds the Go server programs first when Go is there (else it needs
  `dist/server/` from an earlier `scripts/build-server.sh`) and copies them to `server/linux-<cpu>/`.
- Result: `PREFIX/lib/tando/` (the tree, plus `.manifest`), `PREFIX/bin/tando` (a relative symlink
  into it; `bin/tando` resolves symlinks to find its libraries), completions in
  `PREFIX/share/bash-completion/completions/tando` and `PREFIX/share/zsh/site-functions/_tando`.
- An update copies the new tree next to the old one and switches with one `mv`; a failed install
  leaves the old one in place.
- `--from` takes a path, `file://` or `https://` (redirects stay on https). Plain `http://` is refused;
  `--insecure` allows it, and should come with `--sha256 HEX` from a trusted place.
- **A download must be signed.** install.sh fetches `<archive>.sig` and checks it with the keys it
  carries; a mismatch, or a signature by any other key, stops it with `SIGNATURE CHECK FAILED` and
  nothing installed. A download without a `.sig` is refused unless `--sha256 HEX` is given (that is
  how 0.2.2 and older, which are unsigned, still install): a checksum from the same page as the
  archive proves nothing the attacker could not change too. The archive's VERSION must be the
  version asked for, or the one in a downloaded `tando-X.Y.Z.tar.gz`'s name, so an older signed
  archive renamed is refused. An older X.Y.Z than the one installed is refused too (an old signed
  release served as the latest); `--allow-downgrade` installs it.
- A local archive (`--from PATH`) is checked against `<archive>.sig` next to it; without one it needs
  `--sha256 HEX` (your own `scripts/release.sh` build: the hex in its `.sha256`). A `.sha256` file
  next to an archive is never read: whoever swapped the archive could swap it too.
- **The dashboard add-on.** When `~/.local/lib/tando-dash` is installed and its binary does not say
  this exact version (`tando-dash 0.2.3`, or `0.2.3+<sha>` from a checkout), install.sh replaces it:
  from a checkout it builds it (`scripts/release-dashboard.sh --version`, Go and npm), but only with
  `--build-dashboard` or a yes at its question on the terminal, since `npm ci` downloads packages
  and runs their install scripts; otherwise it says so and leaves it. From a release it runs
  `tando addon install dashboard` (a signed download).
  Either stops a running tando-dash; a newer tando-dash also replaces an older running one itself.
  Only for the install the dashboard uses (`~/.local`, the `tando` on PATH, or menubar.conf's);
  `TANDO_INSTALL_DASH=0` skips it, `=1` forces it.
- Archives with absolute paths or `..` are refused; the archive must hold one directory.
- Requirements: `/bin/bash` (3.2 or newer; NixOS and similar without `/bin/bash` are not supported),
  ssh, rsync; curl for downloads; ssh-keygen for the signature; shasum, sha256sum or openssl for a
  checksum.
- Tested here: install from the checkout, from a path, `file://` and `http://` with `--insecure` (a
  local server standing in for GitHub) on macOS; plain `http://` without it is refused; from a path
  and the checkout on Linux (Ubuntu image); a tampered archive and a 404 are refused; uninstall
  removes exactly what the manifest lists (test/install-test.sh). The one line as `bash < install.sh`
  against a `file://` release tree signed with a throwaway key: the real 0.2.2 release upgraded to
  this tree, a changed archive, a missing `.sig` and another key's signature refused
  (test/e2e-signed.sh). Not tested: the real GitHub URL with a signed release (none exists yet),
  `--system` with sudo.

`TANDO_REPO` (default `rasisbuldan/tando`) installs from a fork; `TANDO_RELEASE_URL` replaces
`https://github.com/<repo>/releases/download` (tests), and `TANDO_RELEASE_KEYS=<file>` the keys.
