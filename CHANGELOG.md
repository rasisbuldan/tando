# Changelog

All notable changes to tando. The version is in `VERSION`; releases are tagged `v<version>` and
built by `scripts/release.sh` (see docs/RELEASING.md). Format: one section per release, newest
first, grouped by area.

## Unreleased

### Added

- `tando resources [memory=<size>] [worker.<name>.memory=<size>] [tasks=<n>] [cpu=<n%|cores>]`:
  shows the live release's limits, or changes them without a new release (for a release whose
  code is not at hand). Checked like a deploy's settings (the app's profile, memory admission, no
  `--force`); the app and its workers restart, and one that does not answer through Caddy gets
  its old limits back. A stopped app stays stopped. Audited; never with a deploy key. The next
  deploy takes `tando.conf`'s values again (a new release even of unchanged code).
- `tando doctor` fails a `session_preload_libraries` or `local_preload_libraries` (the server's,
  or set on a database or role) that names a library PostgreSQL no longer has: every new
  connection it applies to fails. The row names the setting and the statement that removes it.
- `tando adopt forget <app>`: lets go of an adopted app that another app replaced, without
  starting anything (undo starts the hand-written unit again; destroy refuses an adopted app).
  Refused, changing nothing, while any unit of the app (tando's or the hand-written one) runs or is
  enabled, or a process of its user runs. tando's units, slice and the app's directory go; the
  user, data directory, env file, the hand-written unit file (disabled), the Caddyfile and the
  backups stay. Audited. docs/MIGRATION.md "Forget".

### Fixed

- `tando host setup` passes `pg_overcommit=`, `studio_mem_high=` and `skew_window_max=` to the
  server; the client refused them as "bad setting". A check reads every setting the server takes
  and fails when the client would refuse one.
- The stage (`.tando/stage`) drops excluded paths an earlier build staged: a `.env` or a data
  directory staged before `data =` was set went up with every deploy (rsync's `--delete` leaves an
  excluded path alone). Paths another sync fills (Next's `.next/static` and `public`, a workspace
  member's `node_modules`) are kept.
- The Next.js pre-flight skips the sharp check when the build sets `images.unoptimized` (read
  from `.next/required-server-files.json`): Next never loads sharp then, so a copy built for
  another platform no longer refuses the release.
- `tando host setup postgres=yes` on a fresh server no longer prints
  "postgresql@.service.d/tando.conf: No such file or directory": the file was read before its
  error went to /dev/null. The same order is fixed wherever a missing file could print (the lock
  holder, VERSION files, pgbouncer's drop-in, /proc reads), and the lint finds it (RL17).
- Caddy no longer replays a request the app already got into the restarted app: the hold while an
  app restarts (`lb_try_duration`) now retries only a connection that could not be made
  (`lb_retry_match` with no method). A GET that crashed the app (an OOM at its memory cap) was
  sent to each restarted process until systemd's start limit failed the unit. Written with the
  app's site (its next deploy, or `tando host setup`).
- After 0.4.0's removals: `tando help` no longer lists `host link`, docs/COMMANDS.md no longer
  names `role=data` for `pg_overcommit=on`. A check fails when the help overview names a
  subcommand that does not exist.

### Tests

- Lint: a shell file over `LINT_SC_FULL_MAX` bytes (the agent) runs alone, after the batches,
  without shellcheck's data flow analysis; with it shellcheck needed more than 4 GB for the agent
  and was killed on a 4 GB machine. A shellcheck run killed for memory now fails the lint, naming
  the file, instead of passing it as clean.

## 0.4.0 - 2026-12-05

Control plane mode and data nodes are removed; 0.3.0 stays available. Read "Removed" before you
upgrade a server that used either (docs/release-notes/0.4.0.md).

### Security

- `tando env set` no longer echoes a stdin line that is not `KEY=value` (usually a value pasted on
  its own) in its error: the line number and "(not shown)" instead; a key is named only when it
  looks like a name. `env unset` and `env import` likewise.

### Removed

- Control plane mode: `srv/ctl`, tando-gate's `ctl` login, `ctl-root`, `ctl-principals` and `ctl-*`
  admin verbs, the agent's `artifact-put`, host setup's `ctl_ca=`, `ctl_krl=`, `ctl_krl_force=` and
  `ctl_artifact_max_mb=` (refused with a message), the drain check, and the per-minute usage ledger
  (`srv/internal/usage`, `srv/metrics/ledger.go`). `hold` and `release` stay agent verbs; `hold`
  takes `pause` only: `suspend` (a takedown that froze the app's logs as evidence) is gone. An app
  held with suspend stays so until `release`; its evidence stays in `/var/lib/tando/ctl/evidence`.
  docs/CONTROL-PLANE.md and the `e2e-ctl*` suites go.
- Data nodes: host setup's `role=data` and `data_*` settings (refused), `tando host link`, the
  agent's `data-*`, `db-link` and `db-remote-set` verbs, the remote database paths of configure,
  backups, restore, the drill, `tando db` and destroy, the studio's TLS connection to another server
  (it now refuses a `DATABASE_URL_DIRECT` that names one), tandod's watch of a data node.
  docs/DATA-NODE.md and `e2e-datanode` go.

### On upgrade

- `tando host setup` turns off control plane mode left by 0.3.0: the sshd drop-in (`sshd -t` must
  pass without it), the sudo rule, the CA, and the `tando-ctl` login (locked). Only what 0.3.0
  wrote is removed. `/opt/tando/ctl`, `/var/lib/tando/ctl` and `/var/lib/tando/usage` stay.
- A data node, or a server with its databases on one, is refused by host setup until
  `data_node=off`, which turns it off and keeps the data; configure never makes a new, empty
  database in place of one on a data node. `tando doctor` reports what either left.

### Fixed

- Host setup raises the root file system's reserved blocks to 2% on ext4 when there are fewer.
- Every app unit gets `HOST=127.0.0.1` beside `PORT`; `tando init`'s Django, Flask, FastAPI and
  Astro SSR start commands listen on `$HOST`; the examples read it.
- A static release with no `health` key is checked at `/` (it stopped with "unbound variable").
- The restore drill checks free space where it unpacks (`shared/`), not in `/opt/tando/apps`.
- `ssh_explain` classifies only ssh's own connect and banner timeouts as "cannot reach"; an
  agent's reason with "timed out" in it is printed as it is.

## 0.3.0 - 2026-12-03

Highlights: a server holds 100 apps and more; a dashboard add-on (web app, installed on the
laptop); an MCP add-on for AI agents (`tando mcp`); signed releases; an always-on database
studio; cloud-style monitoring of the server, the apps and their databases; scale to zero; faster
deploys. Several defaults change: read "On upgrade" first.

### Security

- Root hooks of app units no longer inherit the app's env: the fix is live only after `tando host setup <host>` rewrites the units, and `tando doctor` shows any unit still carrying an old root hook ("root hooks" fails). Host setup warns about env names that are now refused (bash's and systemd's stop values, names only); `tando env unset` them, and don't run host setup from an older client afterwards.
- CI deploys record their commit as reported by the deploy key (`by ci-<key id>`, `reported_by` in JSON); `tando deploy --force` with a deploy key is refused (a workflow pinned to an older tando that passes `--force` now fails at activate; remove the flag); CI ssh connections are per key and closed when the job exits.

### Control plane and origin follow-ups

- `ctl_krl=<file>` with fewer entries than the current list (an empty file too) is refused unless
  `ctl_krl_force=yes`; `ctl_krl=none` empties the list by name (`empty` still works when no file has
  that name). `ctl-check` also asks sshd about the node's own addresses and refuses a `SetEnv` or
  `AcceptEnv` of `SSH_USER_AUTH`. The request store's cap check is O(1) (a count file).
- `tando doctor` shows the origin lock's certificate warning and repeated refresh failures together.

### Where the code came from

- Every release records the git commit (full sha), the branch and the number of uncommitted files
  when the project is in a git repository. `tando releases`, `history` and `status` show the short sha
  and a `dirty` marker; `--json` (and `snapshot`) has `commit`, `branch` and `dirty_files`. Stored in
  the app's `state` (`git_<id>`) and as the 14th field of `history.tsv`; `tando-status` (Go) and the
  agent's shell fallback print the same rows (a 6th field on `rel` rows, a 14th on release-command-less
  `hist` rows with a "-" in the 13th).
- `tando deploy` from a tree with uncommitted files prints one warning with the count and suggests
  `--ref`; `require_clean = true` or `--clean` refuses it. Ignored files do not count.
- `tando deploy --ref <branch|tag|sha>` builds a clean temporary checkout of that commit with its own
  `tando.conf` (an untracked one is copied, and it says so), instead of the working tree. New
  `build_files` lists gitignored local files (`.env.production.local`) copied into the checkout for the
  build; never implicit, never printed. The checkout is removed after a deploy, a failure or a signal.
- `tando --version` and the server's `VERSION` read `0.2.2+<sha>` (`-dirty`) for a git checkout that is
  not exactly its release tag; release archives are unchanged. Versions are compared on `X.Y.Z`.

### Migration safety

- Database migrations (docs/COMMANDS.md "Migrations"): for an app with `database = postgres|sqlite`
  and a `release` command, the backup taken before the command is labelled `pre-release <release id>`
  (the newest 3 kept; `release_backup = off` takes none; a failed backup refuses the deploy,
  `tando up --force` goes on). tando fingerprints the schema before and after the command and records
  `migrated` yes/no/unknown with the release (`tando releases`, `tando history`, `--json`). `tando
  rollback` to a release older than one that migrated warns that the schema is newer than the code,
  names the backup that matches and prints `tando backup restore <id> -a <app>` (`--yes` goes on;
  nothing is restored by itself). `backup ls --json` rows gain `label`.

### New

- Skew protection with a time window (docs/CONFIG.md `skew_window`, docs/ARCHITECTURE.md "Skew
  protection"): after a switch (a deploy, a rollback, a revert), the fingerprinted files of the
  release that stopped serving (Next.js `/_next/static/...`, Vite `/assets/index-<hash>.js`, what
  `assets =` names) stay reachable while the release is kept, as before, and now also for
  `skew_window` (default `24h`, at most `90d`, `off`) after the release was pruned (the hard links
  in the shared directory hold them), for at most the 20 newest pruned releases. A burst of deploys
  no longer takes a page's files away minutes after it loaded. The live release's files always
  win; an older release only answers paths the live one does not have. The window ends at the
  next deploy or within 15 minutes (`tando--assetsweep.timer`, installed by `tando host setup`).
  `off` keeps the behaviour from before; the server caps it (`host setup skew_window_max=`, default
  `7d`). A failed deploy gets no window; the shared files count in `app_max_mb` and the `disk`
  alert; only the live release's URL prefixes are served from them (an older release never answers
  for a prefix the live one dropped); `tando assets purge <release>` drops one release's copies now.
  `tando releases` (and `--json`, `pruned_assets`) lists the pruned releases still holding shared
  files and when their window ends; a deploy over `app_max_mb` says how much of it they are, and
  `skew_window = off` in that deploy frees them before its size check.
  New suite `test/e2e-skew.sh`.
- Guardrails for shared servers (docs/COMMANDS.md "Profiles and guardrails"): limit profiles
  (`host setup profile.<name>=...`, `profile = <name>`) with mandatory CPU, task and job limits,
  worker counts and job frequency; `mail_out = off`; a per-app outbound connection rate
  (`conn_rate_out=`); per-app network byte counters, written by tando-metrics; `egress_ip` and
  `bind_ip` per app; the awake governor for idle apps (`awake_max=`, `wake_rate=`); the
  `cpu_sustained` alert; container apps' packets are now matched by their slice (they bypassed
  every per-user network rule).
- Data nodes (docs/DATA-NODE.md): `tando host setup <h> role=data` runs PostgreSQL and pgbouncer
  for other servers' apps, on the node's addresses with TLS (a CA made on the node, or your own
  certificates with `data_cert=`, `data_key=`, `data_ca=`), sized from its RAM. `tando host link
  <app-node> <data-node>` lets the app node in (firewall on 5432/6432, a `hostssl` pg_hba line per
  project from its own node only) and pins the data node's CA on the app node. An app with
  `database = postgres` on a linked app node gets its role and database (and its per-role limits)
  on the data node, provisioned by the client: the app node never holds the data node's
  superuser, only the app's own password, and both URLs use `sslmode=verify-full`. Backups
  (`pg_dump` with the app's role), restore, the restore drill (into `tdrill_<app>` on the data
  node), the studio (TLS in its PostgreSQL client), `tando db` and destroy (drops the project on
  the data node) work against it; tandod watches PostgreSQL on the data node and not on the app
  node. Servers without a link change nothing. The operator's tando acts only on its own link
  record (an app node reporting another link is refused), limits come from tando.conf within the
  data node's bounds (`data_pool_max`, `data_temp_max`, `data_timeout_max`,
  `data_conn_per_node`), the certificate renews itself (`tando-data-renew.timer`).
- Control plane mode (docs/CONTROL-PLANE.md), off unless turned on: `tando host setup <host>
  ctl_ca=<ca.pub>` lets a program drive the server over ssh as the user `tando-ctl`, with OpenSSH
  user certificates of that CA only (validity, source address and the revocation list
  `ctl_krl=<file>` checked by sshd; no static key). The principal decides: `tando-ctl-read`,
  `tando-ctl-write`, or `tando-app-<app>` for one app. One JSON request on stdin, one JSON response
  on stdout, versioned (`"v": 1`). Read verbs: `inventory` (capacity, admission headroom, every
  app's caps, measured use, state and awake seconds), `app.status`, `app.releases`, `app.history`,
  `alerts`, `usage`. Mutating verbs, the laptop's own agent paths: `app.restart`, `stop`, `start`,
  `rollback`, `env.set`, `env.unset`, `destroy`; each carries a `request_id`: a retry gets the
  first response (waiting for it while it runs), nothing runs twice, one app's requests run in
  order. Metering: a per-minute ledger of each app's allocated memory and awake seconds (measured
  memory and CPU beside them, informational), read with a cursor, kept 14 days, across restarts.
  Root mode checks sshd's own record of the login (`ExposeAuthInfo`): one certificate of the
  node's CA with the mode's principal, or nothing; `tando doctor` and every host setup check that
  sshd still admits `tando-ctl` by certificate only. Request ids, quotas and eviction are per
  principal. The laptop CLI is unchanged.
- Control plane: deploys from an artifact, app specs, export/import, drain
  (docs/CONTROL-PLANE.md). `app.deploy` fetches a `.tar.gz` or `.tar.zst` (a manifest with the
  code's `tando.conf` keys, and `release/`) over https only, with the address checked after DNS
  (no loopback, private, link-local or metadata address unless `/opt/tando/ctl/fetch-allow` lists
  it), exactly the declared size, the sha256 checked on the descriptor that is unpacked, a safe
  unpack (no absolute paths, `..`, links out, hard links or devices; entry and byte limits), then
  the laptop deploy's own activation (new agent verb `artifact-put`); nothing is built on the
  node. `apply` takes the app spec with a `generation` (older ones refused; the failed step named;
  env steps forward-only, the deploy undoes itself); `app.import` makes an app from it;
  `app.export` returns the app's definition (env values only to the write principal, never stored
  on the node); `node.drain` takes no new app (the laptop's first deploy is refused too) and can
  stop the apps in order. Fixed: control plane verbs ran tando-agent without `/usr/local/bin` on
  PATH (a Node installed there was not found). Tests: `test/e2e-ctl-deploy.sh`. Hardened after review: the
  allowlist is the write principal's (`fetch-allow-apps` for apps' principals), errors to app
  principals carry no status, length, digest or host, `ctl_artifact_max_mb=` (default 512) with a
  free-space reserve, configure's check before the fetch, link chains refused, the spec removed with
  the app, presigned URL queries only in the write principal's export, and previews held with their
  app.
- Control plane: `app.hold` (`reason` pause or suspend, optional `message`) and `app.release`
  take an app off line and back (docs/CONTROL-PLANE.md, "Hold"). Held, it is stopped and disabled
  (web unit, workers, wake socket, job timers; the daily backup skips it, its data stays), Caddy
  answers 503 "<app> is paused" or "is suspended", and deploy, start, restart, rollback, restore
  and job runs are refused ("held (<reason>): release it first"), across a reboot too. An app's
  principal may pause its app and release a pause; only `tando-ctl-write` suspends or lifts a
  suspend. A suspend first freezes evidence on the node (the app's journal, request logs, current
  release and its file sums, with SHA256SUMS) until the app is destroyed. `app.status` and
  `inventory` show `hold` and `hold_since`.
- New: `node_lite = true` in tando.conf (node and next recipes, opt-in, never written by
  `tando init`): V8's `--lite-mode`: a few MB less warm (25.1 to 23.1 MB PSS measured on a
  hello-world Express app; the audit's 24 to 13 MB RSS was not reproduced), slower under load (docs/COMMANDS.md, "node_lite").
- New: `recipe = workerd`, opt-in, for apps written for the Workers API (a `fetch` handler).
  One workerd process per app under the app's unit and limits, a pinned workerd installed by
  `tando up` (checksum-verified), env variables as bindings. `tando init` suggests it for a
  `wrangler.toml` project. No Node APIs beyond nodejs_compat, no file system (docs/COMMANDS.md,
  "Workers apps").
- bench: `bench/fleet.sh` (100-app fleet and reboot test on a real server), `bench/rebuild-drill.sh` (rebuild and offsite restore drill) and `bench/container-egress.sh` (container apps bypass the per-uid network rules: measured, fix proposed); docs/THREAT-MODEL.md.
- Preview apps: `tando preview up [--branch B] [--ttl 7d]` deploys this project as
  `<app>-<branch>` (24 characters at most; a checksum keeps two branches apart) on its own link:
  the parent's settings, no database, jobs or backups, no release command (unless
  `preview_release = on`), only the env names the parent lists in `preview_env` (never its
  database URLs; minus `preview_skip`), `idle_stop` 6h, removed by the server after `preview_ttl`
  (default 7d). `preview ls` and `preview rm` list and remove them; destroying an app destroys its
  previews. A CI deploy key of the app may make, deploy to and remove previews of its own app only
  (new gate verbs and two more exact sudo commands; run `tando host setup` once), and
  `tando ci setup --previews` makes a key that may do only that, never deploy the app: the key for
  pull requests, so the production key stays limited to `main`. A GitHub Actions example is in
  docs/CI.md. Design: docs/PREVIEWS.md.
- Restore drill: `tando backup drill [app]` restores the newest backup into a throwaway database
  (`tdrill_<app>`, as the app's own role, no PUBLIC access) and directory on the server, checks
  file and table counts and `pg_restore`'s exit, reports and removes the copy (the live data is
  never touched; it checks both disks first, by the archive's real size). The server does it monthly after the backup
  queue (`backup_drill = monthly|off` in `tando host setup`); `backup ls` shows the last result,
  `doctor` warns and an alert fires when a drill fails.
- Dashboard on macOS: its own app, `~/Applications/tando Dashboard.app` (built by `tando menubar
  install`): Dock icon, Cmd+Tab, Spotlight, standard menus (copy and paste work), a thin WKWebView on
  the system WebKit. The menu bar's Open dashboard and `tando dashboard` open it. The dashboard's
  left sidebar is now Overview / Deploys / Alerts, then Server, Apps (all servers, one list) and
  Database (opens the studio directly); it and the page no longer scroll or bounce: only the main pane does.
- Isolation: limits on what apps share (docs/COMMANDS.md, "Limits and load").
  - Kernel tables: one app's user holds at most `conn_out` (2048) connections at once, sends at
    most `dns_rate` (200) DNS packets a second, and holds at most 20 x `db_pool` (100)
    connections to pgbouncer and PostgreSQL (`tando host setup <host> conn_out=N dns_rate=N`).
  - Disk: an app's `/tmp` and `/var/tmp` are a tmpfs of `tmp_size` (64M) in its memory, no longer
    a directory on the root disk. `disk = 2G` in tando.conf sets its own disk share; the new
    alert `disk_warn` (low) fires at 80% of it. On ext2/3/4 the reserved blocks go to group
    `tando-core` (PostgreSQL, Caddy) too.
  - Memory and CPU: Caddy, sshd, tandod, PostgreSQL and pgbouncer get `MemoryLow`; an app's
    journald runs in its slice (a log flood counts against the app); `priority` sets the CPU
    weight (high 200, low 50); `io = 50` caps an app's disk bandwidth in MB/s.
- Caddy per app, so a slow or flooding app ties up only itself (docs/COMMANDS.md, "Limits and
  load"); applied at the app's next deploy or `tando host setup`:
  - `response_timeout = 60` (seconds, or `off`): an answer whose headers do not come in time is a
    504 "<app> took too long to answer". Websockets and event streams are not cut by it.
  - `body_max = 100MB` (or `off`): a larger request body is a 413, also on Caddy 2.6 (which
    reported it as a 502).
  - A connection to the app that does not open in 3 s counts as a restart (held, tried again).
  - `cold_timeout = 30` (seconds) for an app with `idle_stop`: a visitor waits at most that long
    for the app to start, then gets a 503 "waking up" page with `Retry-After: 5`; the app goes
    on starting. Caddy keeps a connection to an idle app's proxy 30 s (was: none), so the
    idle_stop timer starts up to 30 s after the last request.
  - Caddy 2.7 and later: a reload (a new app, another app's site change) no longer ends every
    websocket and event stream at once: they end 5 minutes later (`stream_close_delay`; `tando host setup <host> stream_close_delay=30m` to change it). Caddy
    2.6 (Ubuntu's package) has no such setting: there a reload still ends them.
- Deploys: a deploy no longer waits out the soak of the release before it (back-to-back deploys
  took the rest of that soak, up to 30 s, on top of their own time). It supersedes it: the soak
  ends at once, that release stays live until the new one switches and is recorded as
  `superseded` (in `tando releases` and `tando history`): live, not verified. A new release that
  fails after its switch goes back to the last verified release, never to a superseded one.
- Faster health checks: the pre-flight and the check through Caddy poll every 0.1 s for their
  first two seconds (they waited up to 0.5 s between polls), asking systemd for the unit's state
  in one call every fourth poll. State writes during a deploy fork less (the metadata group is
  looked up once per process, a temp file is made with its group and mode in one step).
- Scale: a server holds 100 apps and more (tuned for 4 vCPU / 8 GB). Upgrade with
  `tando host setup <host>`; apps keep their ports, users and settings. docs/ARCHITECTURE.md,
  "Many apps on one server".
  - Restarts of different apps no longer wait for each other (the hold window's lock is shared).
  - A job's start and end read only its app's journal, not every app's.
  - Host setup reloads systemd and Caddy once for all apps, and only when something changed (it
    took minutes with 100 apps).
  - Memory: a deploy that raises an app's memory caps over RAM x 1.5 (`mem_overcommit=`, 0 turns
    it off) is refused unless `--force`. New `priority = high|low` in tando.conf.
  - Creating an app no longer reloads systemd (it did three times; with 150 apps that was 1 s of
    PID 1 each, 4.5-8 s with 200), and apps created at once no longer fail in groupadd.
  - Jobs: at most `job_slots` runs at once on the server (default the number of CPUs, at least 2).
  - Logs: `log_budget=` (default 20% of the disk) is split across the apps' default log caps;
    `tando doctor` compares the caps with it.
- `idle_stop = 6h` in tando.conf (scale to zero; `on` = 6h): the app's web process stops after that
  long without a request and its next request starts it (workers and jobs run on); systemd socket
  activation and systemd-socket-proxyd behind Caddy, so the first request waits about 0.1-0.3 s
  for a small app. `tando ls` says `idle`; the monitor and the per-minute recovery do not wake it.
  Not for static sites or containers (docs/COMMANDS.md, "Scale to zero"). While idle its log
  namespace's journald stops too (about 1.1 MB; not while a worker or job of the app runs), and
  admission counts an idle_stop app at 2 MB plus `idle_awake` (20) % of its memory, not its cap.
  Fixed: an idle_stop app woken more than five times in a minute was refused its next start
  (systemd's start limit counted every wake), its wake socket then failed and visitors got 502
  and the down page; a clean idle stop now resets the counter (its proxy and journald sync units
  have no start limit of their own any more). The neighbours suite's N5-C/N6-C were this.
- PostgreSQL for 100 apps: `tando host setup` sizes it from the server's RAM (max_connections 100
  and shared_buffers 15% on 8 GB, instead of 20 and 32 MB) and runs one pgbouncer for all apps
  (127.0.0.1:6432, transaction pooling, `db_pool` server connections per app, default 5). New
  `DATABASE_URL_DIRECT` (always PostgreSQL itself) is the release command's `DATABASE_URL`. A deploy
  is refused when the apps' `db_pool` together would pass max_connections. `tando db` shows how the
  app connects (docs/COMMANDS.md, "Database connections and pgbouncer").
- `tando host setup <host> --pg-stat-statements` turns on PostgreSQL's `pg_stat_statements` (asks
  first: PostgreSQL restarts once). Then the top 10 normalized statements of each app's database
  are in `tando snapshot`, latest only (`<app>.dbtop`, 0600).
- Database studio: one always-on service per server instead of a program per ssh session
  (docs/STUDIO.md). `tando host setup` installs `tando-studio.service` (a front as root with
  CAP_SETUID/CAP_SETGID only, unix sockets only, MemoryMax 128M; idle it holds no database
  connection) and removes what the per-session studios left. Each app is served by its own helper
  process as the app's user with the app's role, started on the first request and ended after 2
  minutes unused; the guarantees are the same code as before (read-only, scope guard, limits).
  `tando db studio [app]` mints a one-time link and forwards a port; Ctrl-C ends the forward, not
  the studio. The page has a switcher for the server's apps with a database, and the link can name
  the app (`#c=<code>&app=<app>`). `--stop` ends every session of the server (a restart). A new
  client against an older server uses the old per-session studio; an older client against a new
  server is told to update.
- `tando db studio --json`: one JSON line `{url, port, sid}` instead of the box and the browser;
  the session ends when stdin closes. A line `mint <app>` on stdin answers with one more JSON line
  (a fresh code on the same port). For programs such as the dashboard.
- Monitoring, cloud-style: each minute's sample also writes `host.x` (CPU user/system/iowait/steal,
  memory available and cached, swap used and in/out, PSI cpu/memory/io, IOPS, throughput, latency
  and busy share of the disk holding /var/lib/tando, network bytes/errors/drops of the default
  route, TCP established and retransmits, OOM kills, inodes, uptime) and `tandod.x` (tandod's CPU,
  memory, faults, refaults, programs started, readers' requests); an app's line gains its slice's
  CPU throttling, OOM kills, tasks and task limit, memory pressure. The host's CPU (% of all
  cores) and the disk used/total of the file system holding /var/lib/tando are new columns at the
  end of `host.tsv` (older lines read as gaps); each app's disk (its directory, data and journal
  namespace, walked in-process at most every 15 minutes within a 500 ms budget per minute) goes
  into `<app>.disk`. `tando-metrics read host.x` and `read tandod.x` return them.
  `tando snapshot --json --range R` returns `host_metrics` (load, cpu, memory, disk, `extended`,
  `monitoring`: one array per series); an app's series gains `disk_bytes`, `throttled_pct`,
  `oom_kills`, `tasks`, `tasks_max`, `memory_pressure_pct`. New alert `monitor_cost`: silent for
  the first 7 days of data, then over 2x the monitoring's normal CPU a minute (minutes without
  readers), never above 1% of a core. Steal and swap-in are shown only; the existing inode, memory
  pressure, swap, OOM and connection alerts are unchanged.
- Monitoring, databases (apps with `database = postgres`), in the one `psql` a minute tando-watch
  already ran (no new connection): sessions by state against `max_connections`, commits and
  rollbacks, rows, cache hit, deadlocks, temporary files, conflicts, the oldest transaction and
  longest idle-in-transaction, `age(datfrozenxid)`, the size every 5 minutes (was 10), and the
  server's checkpoints and WAL bytes (PostgreSQL 16 and older, 17 and newer). One line a minute in
  `/var/lib/tando/metrics/<app>.db`; `tando-metrics read-db`; `tando snapshot --json --app A` gains
  `database.series`, `database.latest` and `database.top_queries`. New alerts: `db_deadlock` (a new
  deadlock), `db_wrap` (50% of the transaction IDs towards wraparound) and `db_wrap_warn` (low,
  25%). The new statements run before the connections statement with a 500 ms statement timeout, so
  they cannot make "PostgreSQL does not answer" fire; the `psql` call may now take 10 s (was 8 s).
- Live views every 5 s. tandod keeps a second loop beside the minute's checks (srv/live): every 5 s
  each app's memory, CPU, tasks and unit state and the host's load, memory, CPU and disk, from the
  cgroup v2 files, /proc and the bus connection it already has; no program started, no file
  written, an hour kept in memory (16 bytes per app per point: 2.3 MiB for 200 apps), the alert
  rules untouched (still per minute). `tando status --follow` and `tando ls --follow` show it over
  one ssh session that stays open (`tando-agent status-follow`); an older server, or one without
  tandod or cgroup v2, is polled every 5 s instead. docs/MONITORING.md, "Live views".
- `tando snapshot --json [-H host | --all] [--app A --range 1h|24h|7d]`: everything a dashboard
  shows of a server in one ssh exec per host: apps with `state_reason`, the `system` object (load
  1/5/15, memory, disk, cpus, uptime), the server's clock and skew, versions, alerts; with `--app`
  its releases, history with the deployer, metrics over the range (every bucket present, null where
  no sample, restarts as per-bucket deltas) and health. Servers in parallel, each with a timeout;
  one that did not answer is `reachable: false`. `--follow` sends a line every 5 s over one ssh
  session.
- `--json` for `doctor`, `jobs`, `requests` (with a series per bucket: requests and 5xx) and
  `backup ls`; `series` per hour in `errors --json` and `health --json`; `history` (the last 8
  events) in `alerts --json`; `state_reason` and `system` in `ls` and `status --json`; `address`
  and `user` (the server as registered, also for one that did not answer) in `ls`, `ls --all`,
  `status`, `alerts` and `snapshot`. test/json-contract.sh checks every `--json` against a schema
  in test/fixtures/json.
- The agent verb `env-names` (key names only, not audited as a reveal, refused to a deploy key);
  `tando env ls --names`, and `env ls --json`, use it, so no value leaves the server.
- `tando host rename <old> <new>` renames a server on this laptop (the hosts file, the app cache,
  the last-used server, `tando go`'s answers, `host =` in the current project's tando.conf),
  refused while a deploy or another change runs on it. The old name stays an alias, so a tando.conf
  or script that still says it works with a note; `tando host rename --drop-alias <old>` removes
  it. Nothing on the server stores the laptop's name for it.
- The audit line's `from` says `dashboard` for changes made from the tando dashboard
  (`TANDO_FROM=dashboard`); `tando releases` sends the app's last deploy origin as an `origin` row
  and `tando snapshot --app` has `app.origin`. A deploy key's `releases` never carries that row
  (the gate keeps the release rows only; tested).
- `tando menubar` (macOS): "Open dashboard" (⌘D) opens the dashboard add-on in a window of its own
  (WKWebView, one window, size remembered, ⌘R reloads, ⌘W closes), starting `tando-dash` if none
  runs; "Install dashboard…" shows the command when the add-on is missing. The window only shows
  `127.0.0.1:<port>`; other links open in the default browser. The menu bar reads `tando-dash`'s
  `ls-all.json` when it is fresher than its interval, instead of running `tando ls --all --json`.
  "Open status in Terminal" uses the live view, `tando status --follow`.
- Origin mode, for a server behind a CDN or edge proxy: `tando host setup <host> origin=cloudflare`
  (or `origin=custom:<ranges>`). Caddy (2.7+; refused with a message on older) trusts the client
  address the edge forwards only from the edge's ranges, so the app's `X-Real-IP` and the request
  log show the visitor, not the edge; the per-client firewall limits exempt the edge; an optional
  `origin_lock=on` answers ports 80/443 only to the edge (ssh is never touched); the Cloudflare
  ranges are refreshed daily with the last good list kept and an alert after three failures;
  `origin_cert=`/`origin_key=` serve an origin certificate from files. Off unless set. Docs:
  docs/COMMANDS.md "Behind an edge: origin mode". Suite `e2e-origin`.

### New: the MCP add-on for AI agents (not in the main archive)

- `tando mcp`: an MCP server on stdio (`tando-mcp`, the add-on: `tando addon install mcp`; an MCP
  client starts it as `{"command": "tando", "args": ["mcp"]}`). Its tools read the fleet through
  this CLI's `--json` verbs from a fixed list of argument shapes: fleet and app status, health,
  deployments, alerts, doctor, jobs, backups, metrics, previews, env names (never values), logs
  (fetch and search), requests and their errors, error groups, database info, schema and read-only
  queries (studio agent mode), and the writes deploy, rollback and app power, each behind a change
  plan.
- What an agent may do is `~/.config/tando/mcp.conf` (never `TANDO_CONFIG_DIR`; refused when it is
  a symlink, not yours or readable by others): `tando mcp init` writes servers with `status` and apps
  with `logs`, never `db` or a write; `tando mcp grant` (at a terminal only) adds `db`, `deploy`,
  `rollback` and `power` per app with a confirm mode; `tando mcp check` prints the policy as it
  counts and what is inactive; `--hosts`, `--apps` and `--read-only` only narrow it.
- Writes wait for `tando mcp approve` at a terminal (with `confirm = approve`, or in `client` mode
  whenever a write is not routine); after two failed deploys an app's writes are locked until
  `tando mcp unlock`. Every call is in `~/.config/tando/mcp-audit.log` (`tando mcp audit`), and the
  server's audit records them as `TANDO_FROM=mcp`. Secrets in logs and errors are masked; text
  written by apps and their users comes under `untrusted_` keys. Against a client that also has a
  shell this is not a security boundary: such an agent can run `tando` itself.
- For it: `tando deploy|rollback|restart|stop|start --progress-fd N`, a machine-readable progress
  stream; `tando errors --json` with a sample per group and `tando requests errors --json`; the
  database studio's agent mode (the app's own scopes only, bounded queries).
- `tando addon install|uninstall mcp` installs `tando-mcp-<v>-<platform>.tar.gz` like the
  dashboard (signature, or `--sha256` for a local build), into `~/.local/lib/tando-mcp/<v>/` with
  `~/.local/bin/tando-mcp`; uninstall leaves `mcp.conf` and `mcp-audit.log`.
  `scripts/release-dashboard.sh --addon mcp` builds it. Suite `e2e-mcp`.

### New: signed releases, notifications, safety

- Releases are signed (SSH signatures, namespace `tando-release`; docs/RELEASING.md "Signing"):
  `install.sh` checks `<archive>.sig` against the keys it carries and stops with `SIGNATURE CHECK
  FAILED` on a mismatch; a download without a signature needs `--sha256 HEX` (0.2.2 and older);
  an archive whose VERSION is not the one asked for, or an older version than the one installed
  (without `--allow-downgrade`), is refused. `tando addon install` checks the add-ons the same way,
  with `lib/release-keys`. From a checkout, install.sh runs `npm ci` for the dashboard only with
  `--build-dashboard` or a yes at its question.
- Deploy notifications, opt-in: `tando alerts set notify_deploys=on` (or `<app>.notify_deploys=on`)
  sends each deploy and manual rollback through the alert notifiers. `tando env diff [.env |
  --with other-app]` compares variable names, never values.
- Preview links are protected by basic auth by default (`tando preview password`; `preview_auth =
  off` in the parent's tando.conf turns it off); `tando ci github --previews` writes a
  pull-request preview workflow.
- `tando host setup` and `tando go` close with up to two safety hints; `tando doctor` warns when the
  offsite key can delete or overwrite the backups; `backup_interval` (5m to 23h) adds interval
  backups next to the nightly queue (docs/BACKUP.md).

### New: the dashboard add-on (not in the main archive)

- `tando addon install dashboard | uninstall dashboard | status` and `tando dashboard`. The add-on
  is installed from its own release asset (`tando-dash-<v>-<os>-<arch>.tar.gz`, universal on macOS),
  checked against its SHA-256 (refused on a mismatch or without a checksum), into
  `~/.local/lib/tando-dash/<v>/` with `~/.local/bin/tando-dash`; macOS quarantine is removed only
  from the verified files. Uninstall removes the binary, its links, `dash.lock` and the cache files.
  `scripts/release-dashboard.sh` builds the web app and `tando-dash` (darwin universal with lipo,
  linux amd64 and arm64; static, `-trimpath`, stripped) into reproducible archives with `.sha256`
  (`--check` builds twice and compares the bytes); the main archive has nothing of `addons/`.
- The web app (`addons/dashboard/web`: React, Vite, Tailwind, Recharts in a lazy chunk): sidebar,
  Overview, Deploys and Alerts pages, and an app page with Overview, Logs, Traffic, Jobs, Env,
  What changed and Deploys tabs. Bundle budgets and design rules are checked by
  `test/dashboard-test.sh`.
- Live: while a page is visible it refreshes every 5 s from one `tando snapshot --json --follow`
  per server; the follow ends 30 s after the page is hidden.
- Writes: Deploy (from the folder tando recorded as the app's last deploy origin; off with the
  reason when tando has no record of it or another machine deployed last), Roll back (to the
  target, or per release), Restart, Stop/Start and Set variable (Env tab; the value in a password
  field, sent once in the request body and on stdin, never stored or logged). A confirmation names
  the action, app and server and shows the command; one Idempotency-Key per action (a retry reuses
  it, a double click sends once); one write per app at a time ("busy: ..." in the CLI's words);
  progress streams as Server-Sent Events from the write's output (Last-Event-ID resume), the
  outcome is read back from the server, and the panel reattaches after a reload or a tando-dash
  restart.
- The database studio opens directly: a click on "Database" in the sidebar, "Open database" or the
  Server page's "Database studio" opens the studio in a new tab with no dialog; tando-dash keeps one
  lazy ssh forward per server (closed after 30 min without a click) and mints a fresh one-time link
  for each click.
- The Server page is a cloud-VM monitoring tab: sections CPU, Memory, Disk, Network, Pressure and
  Monitoring cost (20 charts: stacked CPU, swap, IOPS, throughput, latency, TCP, pressure,
  tandod's own cost, ...) that fold and draw when scrolled to, over 1h/24h/7d. The app Overview
  shows throttled %, OOM kills, tasks against the limit, memory pressure and a Disk chart; apps with
  a database get a Database tab (connections, transactions, rows, cache hit, deadlocks, temp files,
  long transactions, size and growth, top queries).

### On upgrade: changed defaults and behaviour

Run `tando host setup <host>` on each server after updating tando; it applies the items below.
Steps and checks: docs/release-notes/0.3.0.md.

- A pruned release's fingerprinted files now stay in `/opt/tando/apps/<app>/assets/` for
  `skew_window` (24 hours by default) before they go: a little more disk for an app that deploys
  often (at most 20 pruned releases; `skew_window = off` as before). `tando host setup` installs
  `tando--assetsweep.timer` (every 15 minutes). The shared directory `/opt/tando/apps/<app>/assets/`
  becomes `root:caddy 750` at the app's next deploy.
- An app's `/tmp` and `/var/tmp` are a 64 MB tmpfs in its memory (was: a private directory on
  the disk), from its next deploy or host setup. An app that writes large temporary files (uploads
  to the system temp directory) sets `tmp_size = 512M`, or `memory =` higher with it. New caps per
  app's user: 2048 connections at once (`conn_out`), 200 DNS packets a second (`dns_rate`), 20 x
  `db_pool` connections to the database; `tando doctor` ("app limits") counts what they refused.
- PostgreSQL moves to pgbouncer on the app's next deploy. An app's `DATABASE_URL` then points at
  pgbouncer (transaction pooling); `LISTEN`/`NOTIFY`, session advisory locks, session `SET` and
  prepared statements on old drivers do not survive that: set `db_direct = true` for such an app
  (it keeps PostgreSQL itself). Setup says how many apps are still direct. Apps are not touched
  until they deploy; a rollback keeps the current URL.
- PostgreSQL's memory settings (sized from RAM) wait on a server whose apps already have databases
  for `tando host setup <host> --pg-restart` (asked first; a restart drops every app's connections
  for seconds); setup and `tando doctor` say so. A server with no app database yet restarts by
  itself.
- Ports: the app range is 4100-4999 (was 4100-4199: app 101 was refused), set with `port_min=` and
  `port_max=`; a new app's pre-flight port comes from its own range, 14100-14999 (`preflight_min=`,
  `preflight_max=`), kept as `preflight_port`. A server still on the old default range is widened by
  host setup. The loopback rules that keep apps off each other's ports cover both ranges and pgbouncer's
  port (6432); a service of yours on one of these ports needs another.
- Users: new app users get ids from 30000-39999 (`uid_min=`, `uid_max=`), not 200-999, which ran out
  after about 250 apps made over a server's life. Existing apps keep theirs.
- Logs: the default journal cap of an app is min(256M, 5% of the disk, its share of `log_budget`)
  instead of min(2G, 5%). On a disk of 40 GB or more an app without `log_max` could keep 2 GB of
  journal, and every scan of it mapped those files. The next `tando host setup` or deploy trims
  such a journal to the new cap (oldest first); an explicit `log_max` is kept. Host setup and
  deploys now also trim a journal that is over its cap while its config is unchanged.
- tandod's `MemoryMax` is 160M instead of 64M. At 64M its cgroup evicted the page cache of the
  journals and programs it reads every minute and read them again (on a real server: about 300 MB
  a minute of re-reads); its own memory stays under 20 MB. `tando host setup` rewrites the unit of
  an existing server and restarts tandod.
- Backups: one queue for the whole server (`tando-backups.timer`, 01:00-05:00 server time, one
  backup at a time; `backup_window=`, `backup_jobs=`) instead of a timer per app at midnight. A
  backup not started before the window's end is reported and waits for the next night; widen
  the window or raise `backup_jobs` (1 to 4) for a server with many apps.
- Jobs: the default start spread is a sixth of the period at most 10 minutes (hourly: 10 minutes),
  at a fixed offset per timer, instead of 15 s. `job_spread` still sets it, 0 starts jobs on the
  second.
- Database studio: `tando host setup` installs `tando-studio.service` (see New). An older tando on
  the laptop is told to update before it can open the studio.
- Caddy limits per app (see New): an answer whose headers take over 60 s is now a 504 and a request
  body over 100MB a 413, on each app's next deploy or `tando host setup`. Set `response_timeout = off`
  (or more seconds) for an app with long polls or slow reports, `body_max` for large uploads.
- `tando ls` (and `ls --all`, per server) above 50 apps shows a summary: the count per state and
  only the apps that are down or have an alert firing; `--all-rows` lists every app; `--json` is
  unchanged.

### Faster

- `tando ls` rows are built in one awk pass instead of several forks per app: 100 apps rendered in
  0.9 s before, 0.1 s now (200: 1.8 s, 0.17 s).
- A deploy follows its activation with one `deploy-status` call per phase (the server answers when
  the phase changes: `deploy-status <app> <id> wait=<phase>`) instead of a poll every 0.5 s. The
  client sees "live" when it happens and makes fewer ssh calls: 17 to 11 for a 5 s activation, 29
  to 12 for `deploy --wait` with a 10 s soak (about 70 to 13 with the default 30 s). An older
  server is polled as before. `tando restart`, `start`, `stop`, `rollback` and `env set` return
  when the server answers instead of at the next quarter-second tick (0.1-0.25 s each).
- Monitoring: how an app last ended (`last: exit status 3`) is read from the system journal only
  when the app restarted or its state changed, never for a stopped or static app. A stopped or
  failed app used to start a `journalctl` over the whole system journal every minute.
- Monitoring: tandod spends about half the CPU it did (153 to 80 ms a minute on a 25-app test
  server with log traffic). The log scan's error counts, the metrics' previous counters and the
  request log position are no longer flushed to disk every minute (a new error group still is). A
  hung app's direct liveness probes run at once (the run waits 20 s at most, not 20 s per app), and
  up to 64 health probes run in parallel. `tando-status cost` on the server breaks tandod's CPU
  down by section; `TANDOD_PROFILE=<file>` in its environment writes a CPU profile
  (docs/MONITORING.md, "Where tandod's CPU goes").

### Fixed

- The awake governor: `awake_max=auto` is now the larger of the caps figure and what free memory
  (MemAvailable beyond a reserve) holds at the idle apps' caps. On a small server whose always-on
  caps fill RAM x `mem_overcommit` it was 1, and every idle app but the first answered 503 although
  most of the memory was free. A refused wake clears its unit's start-limit count at once, does not
  count against `wake_rate`, and app-down and recover leave such an app idle, never down. An
  explicit `awake_max=N` is unchanged. The agent's shebang is its first line again (a stray line
  above it made the agent run under `/bin/sh`).
- Fixed: `tando history` for all apps (no `-a`) answered "invalid app name": a lone number is the
  count, in the agent, tando-status and the shell fallback (old clients work too). The dashboard's
  Deploys page works again.
- Parallel `tando up` of new apps on one server. Two of them could pick the same user or
  group id (the second failed with "groupadd ... failed"); ids are now picked under one lock. A
  new app's configure no longer holds the staged-env lock to its end (with many apps others
  waited over 60 s and failed "another env change of an app not created yet takes over 60 s").
  An agent call that failed with no message now says so, and the deploy box is closed (a failure
  in configure ended the deploy with no last line). The upload and agent calls try again for
  about 10 s when sshd turns a session away (MaxSessions on a shared connection).
- An app whose first deploy failed is no longer left with an enabled unit that fails at
  every boot: the unit is enabled once a release is verified (recover disables one left by an
  older tando).
- Static sites take no port and no pre-flight port (Caddy serves their files); one that becomes
  a process (another recipe) gets them at that deploy. Existing static sites keep theirs.
- A crash loop that systemd gave up on and tando's recovery started again was lost: the
  start began systemd's restart count again, so neither the alert nor the restarts metric saw it.
  The count is kept in the app's state (`restarts_lost`) until its next restart or deploy.
- A new app could get another app's pre-flight port (its port + 100) as its own port once the port
  range was widened past 100 ports: that app's every deploy and env change then failed with
  "pre-flight port in use", and the loopback rules let its user reach the new app. A new app's port
  and its pre-flight port are now no other app's port or pre-flight port, whether that app runs or
  not (also `tando adopt`'s pre-flight port).
- Two deploys started at once from one project directory whose deploy lock was left by a killed
  deploy could both take it over and build into the same `.tando/stage`; now one does and the other
  says another deploy is running.
- A laptop that slept (or a CI runner that stalled) through a deploy's activation woke up to "the
  activation has not finished" and exit status 1, though the release had gone live: the client now
  asks for the result before it gives up at its deadline.
- `tando jobs run`: a run by hand reports its own result. A timer start that came as it ended (and
  was correctly skipped as not due) could be shown as "failed (exec-condition)" for a run that
  succeeded.
- `tando alerts --json` and `tando requests --json` stopped with "unknown argument" (the flag
  reached the subcommand).

## 0.2.2 - 2026-11-21

- `tando menubar`: a server the laptop cannot reach counts as a problem from the second check in a
  row, like an app's link (one slow or dropped ssh answer turned the badge red in a real use); the
  menu shows the error from the first.
- Docs: docs/MONITORING.md, "Recipe: alerts on your phone and on your laptop": ntfy on the phone
  (exact commands), the same topic on the laptop (browser or `ntfy subscribe` with a macOS
  notification), a polling loop with `tando ls --all --check`, and `tando menubar install`.
- Added: `tando alerts --json`: every firing or pending alert (with `silenced`) and every
  notifier (last delivery, failures in a row, queued, error), with `reachable` and `checked_at`.
- Changed: `tando host status --watch N` repaints at most once a minute (each refresh runs a full
  collection on the server: sshd -T, systemctl, journalctl). Docs: the `logs` header comment says
  times are GMT (as they are parsed); docs/STATUS.md S-R2 (logs follow reconnects) is fixed;
  docs/TOP.md says tandod runs the metrics sample.
- Changed: `tando ls --all` is a one-screen morning check: one box for every server, first what
  needs attention (a server not answering, an app down, an alert firing, host care to do, clock
  or version skew) with the command to look closer, then every app of every server with those
  on top. It was one full `tando ls` box per server. `--json` is unchanged (one object per
  server), plus `reachable` and `checked_at`.
- Changed: the client's shared ssh connection stays open 10 minutes after the last command
  (`ControlPersist=600`, was 60 s), so a `tando ls` a few minutes after the last one does not pay
  a new ssh handshake (test server: 0.37 s cold, 0.25 s after 75 s idle with the change; more on
  a real VPS). As before, a server whose host key changed is noticed on the next new connection.
- Added: `tando ls --check` and `tando status --check`: exit status 2 when an app is down or an
  alert fires (with `--all`, also when a server does not answer), 0 when nothing needs attention;
  for scripts and the menu bar app, which reads `tando ls --all --json --check`.
- Added: a clock and version skew line in `tando ls` and `tando status`: when the server's clock
  is more than 30 s off the laptop's (every "3m ago" is off by as much), or its tando differs
  from the client's. `status` has a new `server` row (the server's clock and VERSION), printed
  the same by the shell agent and tando-status. `ls --json` and `status --json` now carry
  `reachable`, `checked_at`, `server_version`, `client_version`, `clock_skew_s` and `alerts`
  (every firing or pending alert); an unreachable host in `ls --all --json` has
  `"reachable":false`.
- Changed: CPU in `tando ls` and `tando status` is the last minute's, with and without `--watch`
  (`CPU 1M`; status: `12%  last minute`); it was the average since the app started, or under
  `--watch` a delta timed by the laptop's whole seconds, so a pegged app could read 0%. It comes
  from tando-metrics' last sample: the app row of `status` has a 26th field (per mille of one
  core, `-` without a sample in the last 3 minutes), printed the same by the shell agent and
  tando-status. `--json`'s `cpu_percent` is that number (null without a sample).
- Changed: labels say what they measure. `tando health`'s p95 column is `PROBE P95` (tando-watch's
  probe, 24 h; the footer points to `tando requests` for real traffic), `tando health <app>` shows
  `probe 24h`, and `tando requests`' latency row ends with `real requests, <window>`. The backup
  line of `tando status` uses the backup alert's `backup_hours` (50 h unless set; it was a fixed
  2 days) and turns red past it, as the alert fires; tando-watch's `brief <app>` adds a
  `backupcfg` row for it.
- Fixed: one memory definition everywhere. The per-minute history (`tando status`'s 16-minute
  trend, `tando top`'s graph) counted anon memory only, while the live numbers and the `memory`
  alert count anon + shmem: a shmem-heavy app read lower in the graph, with a step where live
  and history met. tando-metrics now samples anon + shmem too; status labels it
  (`in use, not cache`).
- Added: firing alerts per app. `tando ls` gets an ALERT column (only while something fires) with
  the checks firing for each app; `tando top` shows them in red after the app's state and counts
  them in the host strip (it showed none). `ls --json` and `status --json` have `alerts_firing`
  and `firing` per app.
- Fixed: `--watch` (ls, status, alerts, host status) no longer repaints old numbers as if they
  were new. The footer says how old the data is (`updated 2s ago`); a refresh that fails, or gets
  no answer within 15 s (it is cut there: a hung ssh used to freeze the screen), shows a red
  `not answering: <why>` line and `STALE: data 40s old, reconnecting` until the server answers.
- New: `tando menubar install` (macOS): a menu bar icon for every registered server, built from
  source with `swiftc` (Command Line Tools only), signed ad hoc, started at login by a LaunchAgent.
  Every minute it runs `tando ls --all --json` and requests each running app's link from the
  laptop: a red count of the problems (a server it cannot reach, an app down or failed, a link
  failing two checks in a row, a firing alert), dimmed when nothing could be checked, a
  notification once per new problem and once when it clears. The menu lists each server's apps
  with their links, the firing alerts, Refresh now and `tando status` in Terminal. It works only
  while the laptop is on and online: it adds to `tando alerts heartbeat`, it does not replace it.
  `uninstall`, `status`, `install --dry-run`; docs/COMMANDS.md, "menubar".
- `tando ls --json` (and `ls --all --json`) has the server's alerts (`alerts`: app, check, state,
  since, detail), as `status --json` has for one app.

- New: one package of a monorepo deploys from its own directory (`cd apps/api && tando up`) with
  no extra settings, for pnpm and npm workspaces. tando up installs the workspace at its root on a
  fresh clone, builds in the package, and ships the package with every package it uses at run time
  (`workspace:*` packages and their dependencies) as real files, read from the workspace's
  node_modules (no `pnpm deploy`, no network); the root's lockfile verifies swapped platform
  packages. `tando init` says it: "workspace: package apps/api of ../..". Yarn and Bun workspaces
  and a Next.js package are still refused, with what to do (docs/RECIPES.md, "One package of a
  monorepo"). A Next.js package used to get a tando.conf from init and be refused only at
  deploy; init refuses it now.
- Faster on a slow disk: the copy of a deploy no longer reads the live release. Each release now
  has a manifest (`sums/<id>` beside the releases, root's: per file its sha256, size and identity),
  written last in its import. The next import hashes only the files the upload changed, and links
  a file to the live release when the manifest says the bytes are the same and the live file is
  still the recorded inode, unchanged, root's with mode 640 or 750; the rest is copied, with no
  `rsync -c` over both trees. A live release without a valid manifest (an older agent's, a damaged
  one) is compared byte for byte as before. On the slow-disk bench (10 MB/s, page cache dropped
  before each deploy, a 61 MB / 1,847-file app) a warm deploy's copy took 1.0 and 0.9 s against
  6.1 and 6.3 s, and the deploy read 69-73 MB from disk against 129 MB (the rest is the upload's
  own `rsync -c`); the first warm deploy after the cold one still took 7.4 s against 7.3 s
  (bench/RESULTS.md, "Slow disk: the manifest").
- Faster on a slow disk: the copy of a deploy no longer runs `chown -R` and `chmod -R` over the
  whole new release. It sets owner and mode only on the files that are not root's with the app's
  group and mode 640 or 750 already, so a file the release shares with the live one (most files
  of a warm deploy) is not written again, and the live release's files keep their change time.
  Same result as before (a check compares the two on every kind of file). Measured on a disk
  throttled to 10 MB/s with another app writing: bench/RESULTS.md, "Slow disk".
- Added: HTTP compression. Every site now has Caddy's `encode zstd gzip` (stock Caddy 2.6.2): text
  answers of 512 bytes or more go out zstd or gzip compressed with `Vary: Accept-Encoding`; an
  answer the app compressed itself is not compressed again, and event streams and websockets pass
  unbuffered (first event of a test stream after 2 ms of 1.2 s). `compress = off` in tando.conf
  turns it off. For the fingerprinted files (`assets`), text types of 1 KB or more that shrink also
  get a `<file>.gz` (`gzip -9`) made once when the release is linked, listed with the release's
  files (pruning removes them) and sent as they are by the assets `file_server` (`precompressed
  gzip`): the earlier measurement was 1.8-3.4 ms CPU a request for a 200 KB script on the fly
  against about 0.27 ms precompressed. Deploy cost, measured: 7 text files / 585 KB of a Next.js
  build take 25 ms of `gzip -9` and add 180 KB (31%) to the shared assets directory; files that
  were linked before are not compressed again. The bench Next.js app itself was not built here.
  Tests: CG0 and CZ in e2e.sh, N13 in e2e-next.sh. Not done: `.zst` copies (a visitor that
  accepts both gets the .gz).

## 0.2.1 - 2026-11-21

- Fixed: the 0.2.0 release archive lacked `lib/native.js`, so every Node.js or Next.js deploy from
  an installed 0.2.0 stopped at stage ("could not read the staged node_modules"). The archive now
  packs `lib/*.js`, and install-test checks every file the code names under `$TANDO_HOME` (it
  checked only the first path component). A checkout was not affected.
- Fixed: the upgrade from 0.1.1 left each replaced job unit of the old name in `systemctl --failed`
  ("not-found failed") when its last run had failed, until the server rebooted. Seen on a real
  server during the 0.2.0 game day; the replaced units' failed state is now cleared (e2e-upgrade U3a2).

## 0.2.0 - 2026-11-21

- Fixed: with `spa = true`, an older release's fingerprinted file (and a missing one) was
  answered with index.html (200, text/html): the single-page fallback is a rewrite, which Caddy
  runs before the shared assets handle. The fallback now leaves the assets prefixes alone: an
  older release's file is that file, a missing one is a 404; deep links still get index.html.
- Fixed: a job removed from tando.conf (by a deploy or a rollback) while a run of it went on had
  its unit file deleted under it: systemd ended the run after 90 s, its history line was never
  written and the unit stayed listed as `not-found failed`. Its timer now stops at once; the run
  finishes within its own timeout (safer for a job that writes data), then its job-end hook
  removes the unit (and a later deploy removes one it did not get to).
- Fixed: a job that ran longer than its interval ran again as soon as it ended (systemd made up
  the time that passed during the run). The job's start condition (`job-due`) now skips a time
  that passed while its last run went on; a run by hand always starts. Needs systemd 250 or later
  (`systemd-analyze calendar --base-time`); with an older one jobs behave as before.
- Fixed: `tando jobs` showed `● ok` and a LAST time while the first run of a job was still going
  on; it now says never and running until a run has ended.
- Fixed: `tando jobs` showed a next run in another year without its year (`02-29 23:59` for
  2028); every older or later time of `tando` in another year now has its year. The jobs header
  says GMT, the word the times use, instead of UTC.
- Fixed: a job name of more than 21 characters was refused with only `bad job: job.<name>`;
  `tando` now says the rule (lower case letters, digits and dashes, starting with a letter, at
  most 21 characters) at the line of tando.conf, and docs/CONFIG.md says it.
- Fixed: `tando backup restore` of an app stopped with `tando stop` started it (its unit, its
  workers, the state no longer stopped), and so did the recovery of such a restore when it was cut
  off. A restore now leaves a stopped app stopped: the data restored, the unit inactive and
  disabled, Caddy's stopped page; the client says so (`tando start` starts it). e2e-data D9g-D9i.
- Fixed: a rollback of a stopped app whose health check failed ended with the app running on its
  old release. A rollback of a stopped app now does what a deploy to it does: a target that passes
  its check goes live and runs; one that fails leaves the app as it was, stopped (docs/COMMANDS.md,
  rollback). e2e 14b, 14c.
- Fixed: a backup cut off (a kill, a reboot) left its temporary directory
  (`/var/backups/tando/<app>/.<id>-<kind>.tmp`) for good; only those of safety and final backups
  were removed. The next backup of the app and the server's recovery now remove every one whose
  backup is no longer being written (all backups are taken under the app's lock), and `tando doctor`
  names one it finds. `tando backup now` runs to its end when its ssh session drops (Ctrl-C), like
  the other verbs that change an app. e2e-data D9j-D9m.
- Fixed: app names of 25 or 26 characters were accepted but the server could not create them
  (`groupadd: 'tando-m-<name>' is not a valid group name`: group names stop at 32 characters),
  which left a half-made app that `tando ls` showed as "not deployed". The limit is now 24, in the
  client and the agent, with the limit in the message; `tando init` cuts a directory name to 24.
  The other names derived from an app name (the user `tando-<app>`, the deploy user and group
  `tando-d-<app>` / `tando-m-<app>` at exactly 32, units, slice, database role) fit with 24.
- Fixed: `tando env set|unset|import --note` against a server from before notes (0.1.1) dropped
  the note silently and exited 0. It now refuses before changing anything ("the server's tando is
  older than this client: run tando host setup <host>"); without `--note` nothing changed.
- Fixed: `tando logs` with a deploy key printed `tando: logs: ` and nothing else; it now says
  "not allowed with a deploy key: logs". `tando health` ("unexpected characters in the request")
  and `tando doctor` ("bad request") said the same for a key: the gate now names the refused
  command for a request of an admin program that is malformed for a key, like for any other.
- Fixed: `tando init` in a package of a pnpm (or npm/yarn) workspace said "no lockfile: npm", and
  `tando up` stopped at stage on "dangling symlink: node_modules/express". Both now stop at once
  and say that deploying one package of a workspace is not supported yet, and to make a
  standalone copy (`pnpm deploy --filter <package> <dir>`) and deploy that. The message for a
  workspace root no longer reads as if it worked.

- Fixed: an ended `tando db studio` session could stay listed by `systemctl list-units --all` as
  `loaded inactive dead` (about 1 run in 3 of the studio suite), with nothing holding it: systemd
  had not unloaded it and a stop did not help. A destroy left the app's slice listed the same way
  (rarely). The agent now waits up to 3 s for an ended studio unit, or a destroyed app's slice,
  to be unloaded, and runs a `systemctl daemon-reload` (whose garbage collection pass unloads it)
  when it is still there.
- Fixed: a rollback, revert or recovery to a release whose settings record (`start/<id>`) is older
  than a setting dropped that setting from the app (a record written before `assets`,
  `job_spread`, `job_missed` or `worker.*` existed: the app lost it, as if the release had it
  unset). Each record now lists the settings the agent knew when it wrote it (`keys=`); one rule
  (`rec_put`) puts a release's settings back: a setting the record knows but lacks was unset, one
  it does not know keeps the app's current value. A 0.1.1 record (start and health only) already
  kept everything else, domains and the database role's limits included; e2e-upgrade now checks
  that on a rollback to a 0.1.1 release (U4j2-U4j5), and its 0.1.1 deploys of the matrix's app add
  their domain (U5c expected one the old client never added). Fault matrix cell `o`: a rollback to
  a release whose record predates `assets`; invariant 2 checks app.conf's `assets=`.
- Fixed: a deploy through a deploy key (CI) was refused with "the server's tando is older than this
  client": the deploy gate answered `info` without the protocol number. It prints it now, from the
  same constant as tando-agent and tando-status (srv/internal/buildinfo.Proto).
- Less disk: a new release hard-links every file whose bytes are the same as in the live release
  (`rsync -c --link-dest`) instead of copying the whole upload. A linked file stays root's and
  read-only to the app (only files that already have the release's owner and mode 640/750 are
  shared, so the release's chown and chmod change nothing on them); files in `writable`,
  `public_dirs` and assets directories are always the release's own copy, the upload's own hard
  links are still refused, and nothing is ever linked to `incoming/`. Next.js bench app, 2 GB / 1
  CPU test server, 3 interleaved rounds of 5 deploys each: `releases/` 183 MB to 42 MB (with
  `incoming/` 220 MB to 79 MB; df delta the same), copy phase median 0.20 s to 0.25 s (0.1 s
  resolution), warm deploy to live 7.6 s to 7.8 s median (inside the noise). `du` counts a
  shared file once, so the `app_max_mb` check now sees the real bytes.
- Faster: three measured speedups, each against the previous tree on the same test server (Next.js
  bench app, interleaved runs, 5 each; stage 10 each). The stage step runs one `node lib/native.js`
  process instead of four or five (plan, fix and the guard's excused list in one walk of the staged
  tree; a tree that needs swaps or fixes still takes the separate steps, so decisions and messages
  are the same): 0.95 s to 0.75 s median. The pre-flight polls the app's health at 0.05, 0.1,
  0.2 s, then every 0.5 s (same timeout, same messages): 0.7 s to 0.6 s median. The 30 s soak asks
  systemd once per second for the restart count and the state together (`systemctl show -p NRestarts
  -p ActiveState`) instead of two or three calls: server CPU in system.slice over a soak 600 ms to
  485 ms (whole container 994 ms to 742 ms); the poll stays at 1 s.
- Tests: the fault matrix proves a deploy queued behind another one (a deploy key's, which has no
  configure step) ends right when the one ahead fails before its switch, is rolled back, or is
  killed and recovered: it goes live with its own settings, and history has both lines in order
  (`test/e2e-matrix.sh --queue`; one of these cells runs in the quick tier).
- Faster: every tando command starts about 0.3 s sooner (0.36 s to 0.06 s for `tando help`;
  `tando ls` and `tando status` from about 0.55 s to about 0.25 s): the help index no longer
  starts two processes per line of the help text.
- Fixed: `tando backup restore` and `tando destroy` cut off by a kill or a reboot left the app half
  done. A restore cut after it stopped the app left it down (nothing started it again), a cut
  between the data directory's two renames left the app without its data directory, and one in
  the middle of the database left no trace of it. A destroy cut after its units were removed left
  the Caddy site, the user, the database, the slice or the firewall rules until someone ran
  destroy again. Both are recorded operations now (`phase restore`, `phase destroy`): recovery
  finishes a destroy, and ends a restore with the app running its release; a database cut off
  half restored is reported by `tando doctor` with the backup to restore again and the safety backup.
- Changed: `tando status <app>` shows a restore that was cut off while it replaced the database
  (a `restore` line: the backup to restore again with its command, `tando backup restore <id>`,
  and a `safety` line with the safety backup), and `tando ls` marks the app the same way it marks a worker that does
  not run. Both come from the agent and from srv/status (`restorecut` row).
- Fixed: a destroy cut off after it renamed the app's directory to `.gone-*` left that directory
  until the next boot; tando-watch now runs recover-all within the minute when one exists (and its
  destroy is no longer running).
- Tests: the fault matrix has `destroy-purge` (data kind, weekly cells: killed at the database
  drop and at the user removal, and a restart at the drop); invariant 14 also needs the database,
  the role and the app's backups gone after `--purge`, and fails when psql cannot say.
- Tests: the fault matrix has the operations `restore` and `destroy` (invariant 13: a restore's
  data is the backup's or the old, else recorded and reported; 14: nothing of a destroyed app is
  left), with cells in the quick set.

- Fixed: a deploy that did not go live (refused in the pre-flight, cut off, rolled back) still
  added the new domains of its tando.conf to the live app and set its database limits
  (`db_statement_timeout`, `db_idle_tx_timeout`, `db_temp_limit`) on the live app's role. Both now
  take effect when the release goes live (the limits just before its release command, if it has
  one), and go back with it. A new domain is checked at configure and again at the switch, so a
  failed deploy keeps no claim on it; its certificate is asked for once it goes live.
- Tests: the fault matrix's versions alternate a domain and a database role limit too; invariant 2
  names a domain or a role limit that does not match the serving release.
- Added: a version handshake between the client and the server. The agent's `info` says which
  protocol it speaks (`proto=2`; 0.1.1 printed none). A deploy from this client to a server still
  on 0.1.1 stops before it changes anything: "the server's tando is older than this client: run
  tando host setup <host>". A newer server gets one line and the deploy carries on.
- Fixed: `tando doctor` warned "unit not running" for an app stopped with `tando stop`.
- Tests: `test/e2e-upgrade.sh`, the upgrade from 0.1.1 to this tree on a server with live apps
  (`host setup` keeps every app serving and running; then every command on the apps 0.1.1
  deployed; a 0.1.1 deploy cut off across the upgrade is recovered by the new agent).
- Added: `tando init` (and so a bare `tando up`) knows common frameworks and says what it found
  and why, in one line: `detected: Vite + Vue (vite in package.json, vue-router, package-lock.json),
  build: npm run build, start: none (Caddy serves the files), output: dist, SPA`. Before, every app
  with a package.json became a Node app started with `node server.js`, which was wrong for Vite,
  Astro, Nuxt, SvelteKit and NestJS. Now: Express, Fastify, Koa, Hono (start script, main or entry
  file), NestJS (`node dist/main`), Nuxt (`.output`), SvelteKit with adapter-node (`node build`),
  Astro static (`dist`) and SSR (`@astrojs/node`), React Router / Remix (`npm start`), Vite with
  Vue, React or Svelte (a static site from `dist` or the config's `outDir`), Django, FastAPI and
  Flask. A monorepo root is refused with its packages and where to run `tando init`. The table:
  docs/RECIPES.md.
- Added: `spa = true` for a static single-page app: a path that is not a file gets `index.html`, so
  deep links of a client-side router (`/about/team`) work. `tando init` sets it for a Vite app with
  a router dependency (vue-router, react-router, ...).
- Added: Yarn 2+ installs with `yarn install --immutable`; pnpm and Yarn 2+ fall back to corepack
  when the command is not installed; Yarn Plug'n'Play is refused with the line to add
  (`nodeLinker: node-modules`); `.node-version` is read like `.nvmrc`.
- Changed: Next.js without `output: "standalone"` is refused before the dependencies are
  installed, and the message says why (measured on a small app: 56 MB and 1,900 files in the
  release, against 360 MB and 9,000 files for `next start` with all of node_modules).

- Fixed: adding `database = postgres` to an app already deployed without one failed the deploy
  ("the pre-deploy backup failed ... pg_dump: connection refused") since settings are applied at the
  switch: the backup dumped the new database as the app's user, whose loopback rule (made from the
  live app.conf) still refused port 5432. The pre-deploy backup now keeps what the live release has
  (no database yet: nothing to dump), and the per-app loopback rules let the app's user reach
  PostgreSQL as soon as a deploy's staged settings ask for it, so the new release's pre-flight
  already has a working `DATABASE_URL`.
- Fixed: a deploy whose server side was killed (or whose server restarted) after it took the
  upload lease and before the release got its id left the lease behind: the next deploy waited
  30 s for it or needed `tando unlock`. The client now gives the lease back when begin or activate
  fails, and recovery (tando-watch's minute, the boot, a queued deploy) clears a lease with no
  release id whose holder is gone: one taken before the server restarted, or whose activate no
  longer runs. A lease an upload is still writing into is never cleared.
- Added: fingerprinted assets of the last releases stay reachable. After a deploy, a browser still
  holding a page of the old release (or a CDN, or a slow client mid-load) asked for the old
  release's hashed files (`/_next/static/<build>/...`, `/assets/index-<hash>.js`) and got a 404,
  which broke the page until reload (measured before: HTTP 404 on a Next.js app and on a static
  site). Now every release's fingerprinted files are hard-linked into `/opt/tando/apps/<app>/assets/`
  (laid out like their URLs, no second copy on disk), Caddy answers a request for such a URL from
  there first with `Cache-Control: public, max-age=31536000, immutable` and hands a miss to the app
  (or the static `file_server`). What counts: the Next recipe's `.next/static`, the new key
  `assets = <dir>[, <url prefix>]` (any recipe but a container, whose files are inside the image),
  and for a static site the first of `assets`, `_astro`, `static`, `_next/static` whose files all
  have a hash in their names (`index-DiwrgTda.js`, `main.3f2a1c0b.js`); `assets = off` turns it off.
  Nothing else gets a header: HTML and every path that is not under such a prefix stay exactly as
  the app sends them, and an app that sends its own `Cache-Control` for its fingerprinted files (seen
  in the pre-flight on one of them) keeps it. The files are linked before the switch and removed
  by `prune` only when no kept release lists them (a per-release list in `assetlog/`), so they go
  with the releases tando already keeps; a rollback links its own again; a kill during the link
  leaves files nobody lists (the next prune takes them), never a release without its files.
  Cost: the link took 0.05 s for 12 files, 0.1 s for 300, 0.2 to 0.6 s for 1500 on the test server;
  disk is nothing (hard links); the deploy's copy, pre-flight and switch phases did not get longer
  (switch 0.4 to 0.5 s against 0.6 to 2 s before, on a busy machine). Served by Caddy instead of
  the app's Node process, a 229 KB script on one CPU: 5275 requests/s at 0.15 ms of Caddy CPU
  each, against 685 requests/s with 0.56 ms of the app's CPU and 0.53 ms of Caddy's (identity), or
  125 requests/s with 6.5 ms of the app's CPU when the client takes gzip and Next compresses it.
  Containers: not supported in v1 (`assets` is refused).
- Added: scheduled jobs mature. (1) `job.<name>` takes cron as well as systemd: `*/15 * * * *`,
  `0 9 * * mon-fri`, `@daily` (lists, ranges, steps, month and weekday names), translated on your
  machine to the exact OnCalendar text or refused with what to write instead (both day of month and
  weekday, `5/15`, wrap-around ranges, `@reboot`, `?` `L` `W` `#`); every schedule is checked before
  a deploy (`up`, `--dry-run`, `configure check`). `tando jobs` shows what you wrote, the next three
  run times by the server's clock and the server's time zone, how each job's last run ended (`ok`,
  `exit 3`, `timed out`, `killed (memory)`) and how long it took. (2) `job_spread` (default 15 s,
  `RandomizedDelaySec=`: 20 apps' hourly jobs no longer start in the same second) and `job_missed =
  run|skip` (default run: a run missed while the server was off is made up once, as before; skip
  drops it), each also per job (`job.<name>.spread`, `.missed`); a job still running at its next
  time is not started twice (now tested and documented). (3) `tando jobs log <name> [-n N]` shows the
  output of the last runs from the journal by cursor; the last 50 runs of each job (time, result,
  duration, never output) are kept on the server (`jobhist/`) for when the journal has rotated.
  (5) `tando jobs pause <name>` and `resume`: the timer is off until resumed, across deploys,
  rollbacks and reboots. Not done: retries of a failed run. The job units gain two root hooks
  (`ExecStartPre`/`ExecStopPost`, `job-begin`/`job-end`) that write the history; a hook that fails
  never changes the job's result.
- Fixed: a command that failed on the server with "Connection refused" in its own message (a
  `pg_dump` with PostgreSQL stopped, say) was reported as "cannot reach <host>: connection
  refused", as if ssh had failed. Only ssh's own "connect to host ... Connection refused" says
  that now.
- Fixed: tando-watch's minute now recovers a rollback that died after it wrote its progress file
  and before its first state write: the progress said "running" for ever and the rollback had no
  history line until the next command that changes the app.
- Added: workers. `worker.<name> = <command>` in tando.conf runs a long-lived process beside the web
  one (a queue consumer, a websocket server, a scheduler): its own unit
  `tando-<app>_worker-<name>.service`, as the app's user, with the app's sandbox, env and release,
  no port. `worker.<name>.memory` (default: `memory`, counted in the app's slice and the doctor's
  memory caps) and `worker.<name>.stop_timeout` (seconds after SIGTERM, default 30). Workers belong
  to the release: at a deploy they change once the new web process passed its check (the old ones
  stop and finish, then the new ones start; never both), the soak watches them, and a worker that
  does not stay up rolls the deploy back with the old workers running again; rollback, stop, start,
  restart, env set, backup restore, destroy and a reboot include them, and recovery after a kill at
  any point brings back exactly the serving release's. A worker that exits is restarted with a
  backoff, never stops the web process, and one that keeps exiting shows in `tando status` and
  `tando ls` and fires the `worker.<name>` alert (`worker=off`). `tando logs --worker NAME`.
  Refused for static sites and (for now) containers; at most 20, names like jobs', not a job's
  name. No `count` yet. An app without workers deploys as before (one glob per recover).
- Tests: `test/e2e-workers.sh` (new suite); the fault matrix has a kind `worker` (invariant 11:
  the workers that run are the serving release's; two cells in `e2e-matrix-quick`).

- Changed: `tando db studio` reads only the app's own tables. The sidebar no longer has "system
  schemas"; the table list, structure and rows never show or serve pg_catalog,
  information_schema or pg_toast (a request for one of their tables is a 404). In the SQL
  editor a statement that reaches a system table or view (`pg_roles`, `pg_stat_activity`,
  `information_schema.tables`, ...) by any route (quoted, in a CTE or subquery, through a view of
  the app's, after `SET search_path`, inside `EXPLAIN`), a catalog-reading function (`pg_*`,
  `current_setting`, `has_table_privilege`, `obj_description`, `txid_*`, `lo_*`, ...), a
  `regclass` cast or `SHOW ALL` is refused before it runs, with a message that names it. It is
  checked by name in the statement's text and by the server's own plan of the statement
  (`EXPLAIN (VERBOSE, FORMAT JSON)` in the same read-only transaction, about 0.3 ms per
  statement); no new dependency. Limits: a function the app defined that reads a catalog inside
  is not seen; an app column or table named `pg_...` is refused too (docs/COMMANDS.md).

- Added: `tando env log` (an env changelog). Every `env set`, `env unset` and `env import` (and the
  `DATABASE_URL` tando writes for `database = postgres`) adds one entry on the server: when, who
  (the audit log's identity), the verb, an optional `--note "text"` (one line, 200 characters) and
  three lists of key NAMES: added, changed, removed. Never a value, a length or a hash; a change
  that alters nothing writes nothing; a change the app's health check put back is not logged. The
  log is `env.log` in the app's directory (root 600, written whole and renamed like the env file,
  the newest 200 kept, removed with the app). `tando env log` prints `[time] [note] >` per entry,
  newest first (at a terminal you pick one and its page opens; piped it only prints), `env log 3`
  opens entry 3, `--json` gives names only. Read with the admin's login like `env ls`; a CI deploy
  key is refused (the gate lets a key run only deploy verbs, so the new verb needed no change).
- Fixed: a deploy's tando.conf settings changed the live app before its release existed:
  `configure` wrote the new memory, path, limits, hold and the like into the unit file and Caddy's
  site at once, and a deploy refused in pre-flight (or cut off, or whose upload failed) left them
  there, under the old release. They now wait on the server (`/opt/tando/apps/<app>/confs/<id>`,
  the id printed by configure and handed to `activate` by the client) and are applied at the
  switch; a deploy that does not go live leaves app.conf, the unit file, the site and the job units
  exactly as they were. Every setting now belongs to its release (`start/<id>` holds all of them,
  not only start and health): a rollback, and the automatic one after a failed check, bring back
  the older release's memory, path, limits and jobs with its code. Domains in tando.conf and the
  database's role settings still apply at configure.
- Fixed: two clients deploying the same app with different tando.conf files: the second one's
  configure, landing while the first was uploading, gave the first one's activation its start
  command and health check (pre-flight then failed, or the wrong settings went live). Each
  activation now runs with the settings its own configure staged, against what the one before it
  left. An activation without a settings id (an older client, a deploy key) takes the last
  configure's, as before.
- Fixed: job units that could not be written (a full disk) were reported as done: the unit files
  could be installed cut short, and a deploy's end was recorded with half its jobs old. Each file
  must be complete before it is installed; a failure leaves the operation's end unfinished, and
  recovery (tando-watch's minute, the next command) writes the jobs again.
- Fixed: tando-watch and `tando status` tested an app's lock by taking it exclusively for an
  instant: two probes at once saw each other as "busy" (a recovery skipped for a minute, a deploy
  told it waits when nothing held the app). They (and the agent's `busy` check) now try a shared
  lock: probes never see each other; a command's own try in that instant only waits for it to drop.
- Fixed: after the clock was set back, pre-deploy (and other) backups were pruned by name: backups
  named from the future kept their place and each new one was deleted at the next backup. Backups
  now carry their order (`seq` in meta) and are pruned by it.
- Fixed: a deploy queued behind another operation for the server's hour gave up as "interrupted
  before it started (activate was cut off, or its server restarted...)"; it now says it waited an
  hour for what, and that nothing was changed. The client waits as long as the server reports the
  release queued (its deadline counts from the end of the queue), instead of giving up after
  about 17 minutes while the release could still go live later.
- Tests: the fault matrix's versions alternate their memory, max_conns and a job's schedule too
  (the checker compares the unit file, the site and the job timer with the serving release); a
  `race` action (a second client's configure at the point); new cells g-j in `--cells`.

- Fixed: between an app's site being set up and its first release going live (a first `tando up`
  still running, or one that failed and left nothing live), a request to its address waited 15 s
  and got an empty 502 (and scanners that find a new certificate in the public logs filled the
  error rate). It now gets an instant 503 "<app> is being deployed" page with `Retry-After: 10`.
  Caddy checks for the app's `current` link on each request, so the page goes away by itself when
  the release switches in, adds no Caddy reload and no time to a deploy, and never shows for an
  app that has a release (a later failed deploy still serves the old one).
- Security (from an outside review): `domain =` in tando.conf gets the checks of `tando domain add`
  on the server (not under the server's `apps_domain`, not another app's domain or its www twin),
  and the client takes lowercase host names only (`tando.conf:N: not a domain name: ...`) before
  anything is looked up or sent.
- Security: with `tls=internal` and `domain_tls=auto` (or the other way round) an app's own domains
  no longer get Caddy's local CA with its link: the site is a snippet imported by two site blocks,
  each with its own TLS.
- Security: pg_dump and pg_restore (backups, restores) run in a scope of the app's slice: the app's
  memory limits, 512 MB at most, and oom_score_adj 500 like the app's units, instead of unbounded
  beside the ssh session (about 8 ms more per dump or restore). The SQLite snapshot names its files
  relative to the data directory instead of quoting the path into a sqlite3 command.
- Security: apps cannot reach the cloud metadata address (169.254.169.254, fd00:ec2::254; refused
  per app uid in table `inet tando`). An app that needs the instance's credentials cannot get them
  this way any more.
- Security: metrics samples are root's (/var/lib/tando/metrics 700, files 600; the directory is
  closed again on the next sample): an app could read every other app's memory, CPU and restarts.
  `tando top` reads them through sudo.
- Security: offsite with `encrypt=off`: a backup whose manifest is missing from the bucket is
  refused on fetch (the manifest's SHA-256 is the only check a plaintext object has).

- Added: `tando db studio [app]`: a small web page in your browser for the app's PostgreSQL
  database: the tables (rows, sort, structure, a value in a side panel) and a SQL editor
  (Cmd/Ctrl+Enter, cancel, a result tab per statement, the error's position, CSV, an encrypted
  history in the browser), light and dark. Read-only: each run is one read-only transaction whose
  snapshot is taken before your statements and which is always rolled back; statements that are
  not queries are refused before they run. Writes stay in `tando db psql`. One studio shows one
  app's database; without an app (and outside a project) it lists the apps that have one and asks.
  The server listens on no network port: the page goes through the command's own ssh connection
  to a unix socket; the database password never leaves the server; the link works once. It ends
  with Ctrl-C, Stop, 30 minutes unused or 45 s without the laptop, and leaves nothing running.
  The studio's database process is held small (2 MB per sort or hash, one process, no JIT) and at
  the lowest CPU priority, waits at most 2 s for a lock, stops a statement at 30 s (10 s when
  browsing), and does not connect when the app has fewer than 2 of its connections free. At most
  2 per server; CI deploy keys cannot open one. A new server program, `tando-studio` (srv/studio,
  about 7 MB per CPU type), installed by `tando host setup`; `tando doctor` checks it and lists
  open sessions (docs/COMMANDS.md "tando db studio", docs/ARCHITECTURE.md).
- Changed: every app's database is closed to PUBLIC (CONNECT, TEMPORARY) at each deploy and
  `tando host setup`, not only when it is created: a database left open by an older setup or by
  hand is closed again.
- Changed: `tando open` uses the shared `open_url`.
- Studio, found by opening it in a browser: table browsing headed every wide column "left",
  type text (now the table's own names and types); a link to the page followed from another
  site (a web terminal, a chat page) was refused with a line of JSON (a plain top-level link to
  the page is now served; every data request stays same-origin only); the SQL editor opts out
  of writing-assistant browser extensions.
- Tests: `test/e2e-studio.sh` (docs/TESTING.md), Go unit, fuzz and live tests of srv/studio,
  `bench/run-studio.sh`.
- `tando jobs run` always shows the job's output: a job that ended within milliseconds could be
  stored by the journal without its run id and came back empty; a run by hand is also no longer
  refused after the job failed several times in a row.
- New: docs/CONFIG.md lists every `tando.conf` key (type, default, unit, meaning, example), and
  `tando help conf` prints a compact version. `tando init`'s file, docs/COMMANDS.md and README.md
  point at them (the README section they named no longer existed). test/ui-test.sh reads the keys
  from the client's parser and the server's `configure` and fails when the doc, the help or either
  program disagree. The developer notes that opened docs/COMMANDS.md moved to docs/DEV-NOTES.md.
- Changed: `tando doctor` shows the programs that differ from the client's (after a client upgrade)
  as one row, "N of M programs differ from the client's X: tando host setup <host>", instead of up
  to nine; `tando doctor --verbose` lists each.
- Fixed: a name under a two-level public suffix (`example.co.uk`, `example.com.au`, `example.co.id`)
  was taken for a sub-domain and got no `www` redirect. Client and server share a list of the common
  suffixes (not the full Public Suffix List); `tando domain add` says which www mode it chose and why;
  `--www` overrides it.
- Changed: `tando up` on a new app says when no notifier is set, with the command to add one;
  `tando status` shows the lines of the last 24 hours first and the journal's size after them (a new
  app's pre-allocated journal read as "8 MB of logs").

- Fixed: deploys, rollbacks, env changes, stop and start end right after a crash, a failed command
  or a restart at any point (found by the fault matrix below; docs/TESTING.md, "Fault matrix"):
  a crash between the switch of `current` and the state write no longer brings the previous
  release back later (or puts a refused one live); a new release that cannot be started after the
  switch (a container that does not come up, a site Caddy refuses) is rolled back instead of being
  left live as "failed"; a rollback, and every recovery, puts back the start command and health
  path of the release that serves (a rollback across a changed `health =` no longer fails, and
  `tando.conf` changes of a deploy that never got activated no longer reach the live app); a
  recovery never starts an app that was stopped, and a deploy to a stopped app that does not go
  live leaves it stopped; a release reserved by an activation that never ran is given up (no more
  "queued" for ever, not offered for a rollback); a result is never left "running" and history
  has its line exactly once; `tando env set`, `stop`, `start` and `restart` cut off half-way are
  finished by recovery (a new env is checked and reverted if it breaks the app); a dropped ssh
  session no longer stops `backup restore`, `destroy`, `env set` or a rollback half-way; an
  activation and each long step in it (image pull or load, venv build, database dump, copy) have
  an upper bound, and so has the recovery after it; a down app that runs again after a reboot gets
  its link back; unit and Caddy site files are never installed empty or cut short by a full disk;
  an internal arithmetic error no longer ends a verb with success; a backup just taken is never
  pruned for its name after the clock was set back.
- Tests: `test/e2e-matrix.sh`, the fault matrix: a test-only fault hook in the agent (inert
  without root's test markers) puts one kill, failure or reboot at every point an operation passes
  (deploy, rollback, stop, start, restart, env set, recovery itself), and one checker asserts ten
  invariants after recovery. `e2e-matrix-quick` in the full tier, `e2e-matrix-n1` to `n4` (all of
  it, every app kind) nightly.
- Fixed: requests could get 502 at once while an app restarted, despite the request hold, after a
  Caddy reload had failed: Caddy keeps the servers it had started of a configuration it could not
  load, serving it without the hold, until it restarts (seen as A7e and A9e failing in
  test/e2e-adopt.sh). tando now refuses a Caddyfile that listens on a port another program holds
  before reloading (site changes and `tando adopt site`), restarts Caddy after a failed reload when
  the previous file loads, and `tando doctor` reports a failed reload since Caddy started
  (`caddy reload`) with the fix. A reload also ends the requests Caddy holds: tando's site changes
  now wait while an app restarts until it listens again. docs/COMMANDS.md says exactly what the
  hold covers.
- Tests: the stand-in app of `test/e2e-adopt.sh` keeps connections alive again; the suite adds a
  kept-alive client, POSTs during a rollback (held, stored once), a reload during a restart, and
  the failed-reload cases.
- Added: native modules that are not per-platform npm packages now run on the server without a
  container build (the measured container build is about 3 times slower under emulation; this takes
  about half the time of it). After the platform-package swap tando: accepts and trims packages that
  carry several platforms' binaries inside them (`prebuilds/`: better-sqlite3 13, bcrypt 6, argon2,
  bufferutil, utf-8-validate; the guard no longer refuses them as it did); restores such a package
  from your `node_modules` when Next's standalone output pruned the server's binary; downloads the
  server's binary for packages that fetch it at install with `prebuild-install` or `node-pre-gyp`
  (sqlite3, canvas, bcrypt 5), from the https host the package's own package.json declares, no
  redirects, a validated archive, never running the package's scripts (output: `not verified by
  the lockfile`; the glibc the binary needs is read, and checked against the server's once
  `tando-agent info` reports it); and stops before upload, naming the module, for packages that
  only compile on Linux (node-pty), with `tando ci github` as the way out. `@parcel/watcher`'s
  `-glibc` packages are swapped; `@tailwindcss/oxide` gets its Linux binary when only its
  WebAssembly fallback was installed. The deploy box and `--dry-run` list what was done per module;
  a Prisma note is printed when Prisma is in the release. docs/CROSS-ARCH.md has the coverage table,
  the trust statement and the timings.
- Security: a project `.npmrc` (it can carry a registry token) is never copied into a release for
  any recipe, and the guard refuses a release that has one.
- Fixed: platform-specific npm packages nested at any depth (Next's own sharp under
  `node_modules/next/node_modules`, when the project asks for another sharp version) are swapped for
  the server's platform in their own `node_modules`; before, only `node_modules/<pkg>` and
  `node_modules/@scope/<pkg>` were, and the guard then refused the deploy. Each swapped package is
  one line in the deploy box. More families by the same rule (`os`/`cpu` in package.json): the
  Next compiler, esbuild, Rollup, Lightning CSS, a Linux laptop of another CPU (docs/CROSS-ARCH.md).
- Security: the version of a swapped package must be exact (no range, tag, URL, git or file spec)
  and its name valid before `npm pack` runs (with `--ignore-scripts` and `--`). The fetched tarball
  is checked against the sha512 in package-lock.json/npm-shrinkwrap.json (nested paths too),
  yarn.lock (v1) or pnpm-lock.yaml; a mismatch stops the deploy. Without a lockfile tando can read
  the box says `not verified` and why. `.tando/cache` keeps each tarball with its sha512 and fetches
  again when the file changed.
- Fixed: the Next.js pre-flight loads sharp as Next resolves it (from Next's own directory, as the
  app's user in its sandbox), and every other copy in the release; the error names the copy that
  failed. Before, it tried the first top-level copy only: a broken nested copy passed when the image
  cache was warm, and a top-level copy that Next traced without its code (a devDependency of
  another version) failed a good release.
- Changed: when the guard refuses native code for another platform it lists every file, why tando
  could not swap it, and what to do (nested copies, `images: { unoptimized: true }`, Prisma
  `binaryTargets`, `tando ci github`); new docs/CROSS-ARCH.md.
- Added: `tando deploy --dry-run` builds and stages, swaps, and prints the file count, the size,
  the largest directories and what was swapped and verified; it uploads nothing, takes no lease,
  installs nothing and creates no app (it reads the server's platform and whether the app exists).
- Changed: `tando deploy` in a fresh clone (dependencies in package.json, no node_modules) stops
  before anything else with the lockfile's install command (`run npm ci first`, pnpm, yarn, bun);
  `tando up` and the pre-push hook's temporary checkout still install them.
- Changed: `tando init --yes` prints the lines it added to next.config. Outside a terminal (CI, a
  log) each deploy step prints a line when it starts. The stage line shows the release's size;
  over 50 MB the deploy names the three largest directories.
- Tests: fixture trees for the swap and the guard in `test/native-test.sh` (run by ui-test);
  e2e-next deploys a project with Next's sharp nested (dry run, deploy, broken nested copy);
  e2e and e2e-cli cover the dry run, the start lines, the size line and the fresh-clone stop.
- Security: a deploy no longer finds "another upload" by command line. The agent looked for any
  process whose command line had `apps/<app>/incoming` in it (`pgrep -f`) and, taking over a
  stale upload, killed every such process as root (`pkill -KILL -f`): any app could block every
  deploy of another app by putting that text in its own command line, and the admin's shell or
  editor with it was killed. An upload's receiver is now the rsync process whose executable is
  rsync, whose user owns the app's `incoming/` and whose working directory is it (read from
  `/proc`), or the deploy key's confined unit as before. No change for clients.
- Security: job units are named `tando-<app>_job-<name>` (was `tando-<app>-job-<name>`). With the
  old names, a deploy or `host setup` of app `foo` deleted the job timers of app `foo-job`, and
  app `x-job-y`'s own service had the name of job `y` of app `x`. `tando host setup` (and the next
  deploy) renames each app's units, recognising its own by the runner line in the unit file, and
  keeps each timer's last run. Destroy, adopt, `tando jobs`, `jobs run`, `tando logs` and the job
  alert use the new names; job output from before the rename stays in the journal under the old
  unit name.
- Added: `job_timeout = <seconds>` (default 3600) and `job.<name>.timeout`: a job that runs longer
  is stopped by systemd and reported as timed out (`tando jobs`, `tando jobs run`, the `job.<name>`
  alert). Before, a hung job ran for ever and was never alerted. Existing jobs get the one hour
  default with the next `host setup` or deploy: a job that needs longer needs `job_timeout`.
  `tando jobs` shows the last run whether its timer or `tando jobs run` started it (it showed the
  timer's only, so a run by hand stayed "never").
- Security: names that are another app's or tando's own are refused for a new app: `d-<x>` and
  `m-<x>` (app x's deploy user and settings group), `<x>-backup` (app x's backup unit), `rx-<x>`,
  `adopt-<x>`, `unadopt-<x>`, and `watch`, `host`, `metrics`, `offsite`, `recover`, `firewall`,
  `down` (tando's units). Apps that exist keep working; the agent kills or adds to the settings
  group only a deploy user `tando-d-<app>` that tando-gate made (not app `d-<app>`'s user), and
  keeps an app's settings root's when `tando-m-<app>` is app `m-<app>`'s user group. Destroying a
  container app no longer removes another app's `run/<app>-<port>.env` files (`foo` took `foo-2`'s).
  The upload receivers' old fixed unit name `tando-rx-<app>.service` is app `rx-<app>`'s service:
  while such an app exists neither the agent nor tando-gate counts it as an upload or stops it.

- Changed: `tando adopt apply` refuses to start when the hand-written Caddy site does not hold
  requests while the app restarts (no `lb_try_duration`), and `tando adopt plan` says what that
  costs and which command adds it. On the first real server 36 requests got 502 because the hold
  could only be added after adoption. `--accept-502` adopts without it.
- Added: `tando adopt site <unit> --apply` works before adoption and adds the hold only (the
  request log comes after adoption); the copy of the Caddyfile is then kept in
  `/opt/tando/adopt/<unit>/`. Several `reverse_proxy` lines to the port that each have the hold
  count as held.
- Tests: `test/e2e-adopt.sh` adopts a synthetic hand-deployed app on a test server under a request
  loop: plan, the refusal, the hold before adoption, apply, deploy, rollback, the request log,
  undo, and the same adoption without the hold as a control.
- Added: limits on each app's PostgreSQL role, so one app cannot take the shared database from the
  others: `db_statement_timeout` (30s), `db_idle_tx_timeout` (5m), `db_temp_limit` (1G) in
  tando.conf, `off` for none. Set by the next deploy and by `tando host setup`. A statement over
  30 s is now cancelled: a long migration sets `SET statement_timeout = 0` for itself
  (docs/COMMANDS.md, "Database limits"). Backups, restores and `tando db psql` are not cut.
- Added: `tando db` shows the database's size, connections and limits.
- Changed: the PostgreSQL major version is recorded (`postgres_version` in host.conf) and kept; a
  newer one installed beside it is not picked up, `tando doctor` reports it, and
  `host setup postgres_version=N` moves the record after a manual upgrade (runbook in
  docs/COMMANDS.md, not rehearsed). `host setup postgres=yes` restarts PostgreSQL only when its
  settings changed.
- Added: tando's own drop-in keeps the PostgreSQL postmaster out of the OOM killer's reach
  (-900, as the Ubuntu packages already set); `tando doctor` reads the live values.

- Added: alerts for scheduled jobs. A job that fails (exit status, signal, its timeout, the memory
  limit) fires `job.<name>` for its app, one message per failed run, resolved by its next success
  (`tando jobs run <name>` counts); a job removed from tando.conf takes its alert with it.
  `job=off` turns it off.
- Added: alerts for PostgreSQL, on hosts where an app has `database = postgres`: `db_conns` when
  an app's role holds 80% of its connection limit for 5 minutes (`db_conn_pct`, `db_conn_for`; the
  limit is read from the server), host `postgres` when the server does not answer or its slots
  are 80% taken. The database's size counts as the app's disk use (`disk`, `app_max_mb`) and is
  shown with the connections by `tando status <app>` and `tando health <app>`.
- Added: `tando alerts backup-ping [off]`: a URL that is requested once after the daily backups,
  only when every app's backup worked (and, with offsite copies on, reached the bucket). An outside
  service notices the day it is missing. `tando alerts` shows the last request or why none is sent.
- Changed: `tando doctor` warns (no failure) while a server with apps has no outside heartbeat,
  with the command to set one. docs/MONITORING.md has a section "From outside".
- Added: `tando backup offsite test` and `set` report whether the bucket's key can replace or
  delete an object it wrote (`overwrite`, `delete` rows; `status` shows the last result).
- Changed: a key that may not delete, or a bucket with a lock, no longer fails `backup offsite
  set` and `test`: it is the safer setup. tando then prunes nothing in the bucket and says so
  (`sync`, `status`, `doctor`); docs/BACKUP.md, "Backups the server cannot erase", has the setup
  with a lifecycle rule for R2 and S3 (from the providers' documentation, not verified on a real
  bucket).
- Added: a release command. `release = <command>` in tando.conf runs on the server once per deploy
  (database migrations), in the new release, as the app's user with its environment and sandbox,
  after pre-flight and the pre-deploy backup, before the switch. A failure or a timeout
  (`release_timeout`, 300 s) fails the deploy with nothing switched; the message names the
  pre-deploy backup. Its own phase in the deploy box and in `tando history` (`RELCMD`); its output
  in `tando logs --deploy <id>`. tando never restores the database, and `tando rollback` does not
  undo a migration (docs/COMMANDS.md, "The release command"). Not for static sites and containers.
- Tests: tiers (`test/all.sh --tier check|quick|full|nightly|weekly`), `test/check.sh`, suite selection
  by changed files (`test/suites.map`), fault scenarios in shards; the full tier takes about 16 minutes
  on the reference laptop (was about 2 hours). AGENTS.md says what to run when.
- `host setup`: apt is tried three times and waits for the package lock.
- CI on GitHub: two jobs per push; the long tiers run by hand only.

## 0.1.1 - 2026-11-19

Found by adopting a live app on a real server (docs/MIGRATION.md, "On the real server").

- Added: `tando adopt site <app> [--apply]` shows what a hand-written Caddy site lacks (holding
  requests while the app restarts, the request log) and adds it: copy, validate, reload, check.
- Added: the pre-flight of a Next.js release loads `sharp` and requests the pages' optimised
  images. A `sharp` binary for the wrong platform fails the deploy before the switch; the image
  cache starts warm.
- Added: `tando health <app> --forget N` drops a false alarm from the uptime record.
- Changed: `tando backup ls` lists the adopt backup. A failed build prints whole lines and keeps
  its output in `.tando/build.log`.
- Fixed: a release refused before the switch also left its health path and expected answer in
  the app's settings.

- Fixed: a release refused at pre-flight left its `start` command in the app's settings, so the
  live release used it at its next restart. Each release now keeps its own start command.
- Fixed: for an adopted app the monitor probed `<app>.<apps_domain>` instead of the app's own
  site and reported it unhealthy. Health, certificate and after-reboot checks use the real site.
- Fixed: `adopt plan` reported no backup when the owner's backup script runs from a systemd
  timer rather than cron.
- Added: the request log directory is prepared for adopted apps, so `tando requests` works once
  the log block is pasted into the hand-written site.

## 0.1.0 - 2026-11-18

First public release.

- The project was renamed to tando. It is licensed under the PolyForm Noncommercial License 1.0.0; commercial use needs approval (COMMERCIAL.md).

Summary of this round (16-17 Nov 2026). The server programs under `/opt/tando/bin` were rewritten
from bash to Go (`tando-metrics`, `tando-logs`, `tando-watch`, `tando-gate`, `tando-status`, and the
new monitoring daemon `tandod`), with the same verbs, output and files; two features were added,
offsite backup and host care; the alerts cover both. Details by area below. Performance figures are
from a 1-CPU arm64 test container and, since 17 Nov, from the real x86-64 server (bench/RESULTS.md).
- A deploy refused for lack of disk space or inodes gives its upload lease back at once (the next
  deploy was refused for up to 5 seconds).

### Monitoring (alerts for the new features)
- Offsite: a per-app check `offsite` (srv/watch) reads `/var/lib/tando/offsite/state/<app>` and
  fires when a backup made on the server has not reached the bucket after `alert_hours` (6 h), or
  when the bucket credentials stop working; it resolves when no backup waits that long and the credentials
  work. It is judged only for apps with offsite copies on.
- Host care: the host checks `updates`, `reboot`, `exposed`, `ssh`, `units`, `readonly`, `ioerr`,
  `clock`, `eol` and `boot` are judged hourly by `tando-host` and read by tando-watch from its
  summary file (stale after 3 hours). `exposed`, `readonly` and `ioerr` are high severity, `ssh` low.
  Thresholds and on/off through `tando alerts set`; see docs/MONITORING.md and docs/HOSTCARE.md.
- Server programs: no shell anywhere in `srv/` (enforced by `srv/tools/srvlint`, see "Server" below),
  and a cut-off `tando host setup` repairs itself (see "Server" below).

### Offsite backups
- `tando backup offsite set` copies every backup (daily, manual, pre-deploy, safety, final) to
  Cloudflare R2 or any S3-compatible store right after it is made, in a unit of its own (a deploy
  never waits for an upload); `tando-offsite.timer` retries failed uploads every 30 minutes and
  applies the offsite retention (by default the local one; `keep_*` to keep more; only this server's
  objects; the newest always). New Go program `tando-offsite` (srv/offsite: the S3 API with SigV4 by
  hand, standard library only), installed by `tando host setup`.
- Encrypted on the server by default (AES-256-GCM streaming, a recovery key shown once;
  `key --show|--saved|--import|--rotate`); `tando doctor` warns until the key is confirmed saved.
- `tando backup ls` shows where each backup is (local, offsite, both) and lists offsite-only ones;
  `tando restore <id>` (new, = `backup restore`) and `backup pull` fetch from offsite when needed.
- Disaster recovery: `tando backup offsite hosts` and `tando restore --from-host <host id> --all`
  recreate a lost server's apps (settings, env, domains, data, database) on a new one
  (runbook in docs/BACKUP.md). Releases are not backed up: deploy again with `tando up`.
- Monitoring: an offsite state file per app for the `backup` alert, doctor rows (offsite, queue,
  timer, recovery key), an offsite line in `tando status <app>`.
- Tests: srv/offsite unit tests against an in-process S3 that checks every signature (AWS's SigV4
  vectors, multipart, retries, faults, resume, 1.5 GB streams in bounded memory, fuzzed parsers and
  decryption), `test/e2e-offsite.sh`, `test/offsite-r2-check.sh` for a real bucket.

### Server
- Host care (docs/HOSTCARE.md): `tando host status` shows the server itself (OS and its end of
  support, pending and security updates, unattended-upgrades, a needed reboot and the kernel,
  ports open to the world cross-checked with ufw, sshd's effective settings, failed services,
  read-only file systems, disk I/O errors, disks and /boot, the clock, backups) with a to-do list
  of exact fixes; `tando host care on --updates` lets Ubuntu's unattended-upgrades install
  security updates (security origins only, no service restarts), `--reboot` reboots in a
  maintenance window under fixed safety rules (never during a deploy, backups first, a notice
  before, every app verified after, never beside sites tando does not manage unless allowed);
  `tando host update` and `tando host reboot` do the same by hand. New program `tando-host`
  (srv/hostcare) with an hourly timer and a summary file for the alerts (`updates`, `reboot`,
  `exposed`, `ssh`, `units`, `readonly`, `ioerr`, `clock`, `eol`, `boot`; settings through
  `tando alerts set`); `tando ls` and `tando host ls` show the server's to-do count, `tando doctor`
  one row. `tando host setup` turns security updates on where it installed Caddy (`care=off`).
- Logs: the per-minute scan counts each request once after a crash or an index rebuild (its
  position is the log file and a byte offset; where it cannot tell it learns, never a burst);
  `tando errors` no longer takes new errors from the monitor; the journal cursor is sealed and kept
  with the group counts, a refused cursor is reported instead of stopping detection; a first scan
  reports 0 error events; request log file names are checked and their number bounded (log-doctor
  warns); gzip'd rolls are matched by size, reads are bounded per tick; `app-remove` removes the
  scan state; known error groups are not pushed out by a spray of new ones (docs/LOGGING.md).
- Internal: `srv/` architecture cleanup, no change in behaviour (srv/README.md: package map, output rule).
- Tests: the no-shell rule of `srv/` is enforced on the syntax trees (`srv/tools/srvlint`, run by
  `test/go.sh`: aliased imports, raw syscalls, folded literals, a closed and reviewed list of
  programs, the layering), `run.Exec` starts only an allowlist of programs (not only "not a shell"),
  and `test/go.sh` runs `go test -race`; `du` gets `--` before its directories.
- Server programs run in `/` with a scrubbed environment, `systemd-run`, `sudo` and `nice` only
  with the options and unit properties in a fixed list (no `Exec*`), `python3` for the tool
  versions in isolated mode (`-I`: a `venv.py` in the caller's directory is not imported), and
  srvlint lists every program's arguments (`srv/tools/srvlint/args.txt`) and fails on an unvalidated one.
- Fix: `tando host setup` switched its programs into `/opt/tando/bin` one rename at a time, so a
  failure or kill between renames left a mixed set (a new `tando-agent` beside an old
  `tando-status`). Now every file is verified and staged first, a journal and a hard link to each
  replaced file are written, then the renames follow; a failed rename is undone at once, and a
  switch cut off by a kill or a lost connection is finished or undone by the next `tando host
  setup` (or any on-demand install). The client says the install may be cut off and how to repair
  it; `tando doctor` shows a `fail` row "install" while a switch is pending.
- A cut-off install now repairs itself: `tando-install-recover` (a helper; the same code the install
  script runs) finishes or undoes it at boot (`tando-recover.service`) and before any mutating
  `tando-agent` verb (a read-only verb only warns); the check is one bash file test. After a full
  install the agent also records `/opt/tando/bin/.versions`, and hands `status` and the other read
  verbs to `tando-status` only while neither it nor `tando-status` is newer than that file, so a
  new agent no longer execs an old `tando-status` that lacks a verb.
- New: `tandod`, a small monitoring daemon (`srv/daemon`, about 10 MB of memory). Each minute it
  runs the metrics sample, the alert checks and the scan of the apps' logs in one process,
  instead of a timer starting `tando-metrics`, `tando-agent recover-all` (a bash program, every
  minute) and `tando-watch` (which started `tando-logs`, `systemctl` and `nft`): it keeps a
  connection to systemd's private bus and a cache of the files it reads, runs recover-all only
  when an activation died or an app is down, and lists the firewall rules only after the ruleset
  changed. Alert semantics are unchanged (one sample a minute; the same state files, written the
  same crash-safe way). `tando-watch.timer` stays the switch and becomes the fallback: it starts
  `tando-watch-fallback.service`, skipped while tandod runs. The read verbs of `tando-watch` ask
  tandod over a root-only socket first. `tando host setup` installs and starts it; `tando doctor`
  shows it. Email notifications are handed to sendmail in a unit of its own (sendmail could not
  write its spool from the sandbox of the checks). A run of the checks that panics, fails 3 times
  or kills the process twice in a row makes tandod hand the checks to the timer (it removes
  `/run/tandod/active`, the fallback's condition), raise the new host alert `monitor` (also for a
  tandod that keeps restarting) and warn in `tando doctor`; retries back off from 1 h to 24 h.
  "N in a row" counts minutes, not runs (two runs in a minute no longer fire early). A lock of
  the checks held for good is reported straight to the notifiers and by doctor. Host setup
  restarts tandod only when its binary or unit changed, and checks it runs the new binary. Fixed on the way: two runs of one process in the same
  second could overwrite each other's queued message; a lone C1 byte (8-bit CSI) or invalid UTF-8
  in an app's text reached notifications (Telegram rejects them); a static app made every run ask
  the journal how its (non-existent) process ended.
- The agent's read-only, frequently called verbs (`status`, `deploy-status`, `releases`,
  `history`, `busy`, `info`) are answered by a new Go program, `tando-status` (`srv/status`),
  which `host setup` installs and doctor checks (row `status`). `tando-agent` keeps the verbs: it
  checks their arguments and the privilege rule in its first lines and execs tando-status; where
  the binary is missing its shell versions answer as before. The output is the shell's, byte for
  byte (test/e2e-status.sh compares the two on one server: 121 checks). No process is started per
  app, cgroup and /proc files are read directly, df is statfs, a certificate's expiry is read
  without openssl and date, `info` keeps the python3/node/caddy versions until the program
  changes, and systemd is asked over its private socket: the loaded units' properties in one
  pipelined write, a stopped app's MemoryMax from its unit file (asking systemd about a unit it
  has not loaded makes it parse and collect that unit each time). Measured on a 1 CPU / 2 GB
  arm64 test server (CPU of the process tree, medians; test/load/status-bench.sh and
  status-scale.sh): `status` with 100 apps 364 -> 16 ms (wall 426 -> 22 ms; systemd's own share
  60 -> 5.5 ms), with 20 apps 95 -> 9 ms, with 3 apps 30 -> 7 ms (what is left is mostly the other
  programs status includes: tando-logs log-stats and tando-watch brief); `history` of every app
  280 -> 2 ms at 100 apps; `info` 34 -> 2-3 ms; `releases`, `busy`, `deploy-status` 11-19 -> 2 ms
  (the cost of starting bash and a Go program). tando-status's peak RSS is 6.5 MB (11 MB for
  `status` of 100 apps). As root, `status` is answered by tandod when it runs: tando-status asks
  its socket first (100 ms to connect; anything but an `ok` answer and it collects itself), and
  the daemon runs the same code with the rows of tando-logs, tando-watch and tando-metrics
  in-process, collected when asked (a stop, a start or a deploy shows in the very next `tando ls`).
  Everything included (the processes, systemd and tandod's share), `status` at 3 apps costs
  2.2 ms of CPU against the shell's 35 ms, `status <app>` 2.2 ms against 38, at 20 apps 3.0 ms
  against 113, at 100 apps 5.7 ms against 418. `tando doctor` compares the installed tandod too (row `daemon`); the sums of
  tando-status and tandod are sent as named arguments, which an older agent ignores. Fixed on the way: `status` dropped the row of an app whose
  app.conf has no port (or that the caller may not read) with `C[port]: unbound variable`;
  `releases`, `busy` and `deploy-status` without an app said `$1: unbound variable` (now
  `invalid app name`); a certificate file that does not parse showed today's midnight as its
  expiry (now `-`); a `deploy-status` activation file without `result` aborted the verb; a symlink
  in Caddy's certificate store (the caddy user's) was followed by root.
- `tando-metrics` is now a Go program (`srv/`, standard library only), the first of the server
  programs to move from bash; its verbs, output, files (`/var/lib/tando/metrics`, 644) and the
  files the shell version wrote are unchanged. New verb `tando-metrics version`. The shell
  original is kept in `server/legacy/` (not shipped). Fixed on the way: when `systemctl` failed,
  a sample wrote a line for the first app only and forgot every file's line count (the next
  sample started the files over); `read` with a zero-padded number (`010`) read it as octal.
- `tando-logs` (journal namespaces, `tando logs`, the request log, `watch-scan` and `errors`,
  log stats, the audit trail) is now a Go program (`srv/logs`); its verbs, stdin spec, rows,
  `key=value` lines, exit codes, messages, the journald and Caddy config it writes and its files
  (`logs.conf`, the stats and request-log caches, `/var/lib/tando/logscan`: cursors, request
  positions, `groups.tsv`, samples, `audit.log` and its rotation) are unchanged; error group ids
  are the same, so groups on a server keep their ids and counts. New verb `tando-logs version`.
  Caddy's JSON lines and journalctl's are parsed with `encoding/json/jsontext` instead of awk:
  `req-summary` and `req-errors` cost about a third of the CPU (600,000 lines: 2.2 s -> 0.7 s and
  0.9 s -> 0.26 s), the error scan's parser a fifth. `--regex` is RE2 (POSIX ERE plus `\d`, `\w`;
  linear time) and `-i` matches case-insensitively. Fixed on the way: the address column of
  `tando requests tail` and `errors` was empty on Caddy 2.6 (`remote_ip` is the first key of
  Caddy's request object and was never found); every text `tando logs` left a temp file in `/tmp`
  and printed `of: unbound variable`; `-n 00` printed the whole journal; a message over 4096 bytes
  showed as `ul`; a job name in app.conf was word-split into unit names; a fragment of a request
  line (the 8 MB scan cap starting inside a line) counted as a request; an audit result such as
  `1;x` was written as `fail(1;x)`, a note could be cut inside a UTF-8 character, and an audit
  write waiting for the lock during a rotation appended to the rotated file; an invalid hand-set
  `journal_max` reached journald's config. The shell original is kept in
  `server/legacy/tando-logs` (not shipped).
- Requests: tando-logs keeps an index of the request log beside it
  (`/var/lib/tando/logscan/<app>/reqindex/`, root only: a 32-byte record per line and the path
  keys, one segment per log file, deleted with it), brought up to date every minute by `watch-scan`
  and by the new verb `tando-logs req-roll [app]`. `tando requests` (the summary of any window),
  `requests errors` and `requests tail` read it instead of the whole log and print the same bytes
  as a full scan: on 600,000 lines, 2.2 s -> 0.04 s, 0.84 s -> 0.025 s and 0.07 s -> 0.005 s of CPU
  against the shell version, memory under 12 MB. Lines are parsed by a scanner written for
  Caddy's layout (2.4 million lines a second, no allocation per line). `watch-scan` no longer
  starts journalctl for an app whose journal did not change (5 ms an idle app), takes its request
  numbers from the index (all of a rolled file, no 8 MB cap: `bytes skipped` is now always 0), and
  builds the index from the existing log the first time it runs after an upgrade (about 0.3 s per
  600,000 lines, once).
- tandod's log scan: an app with nothing new in its journal or request log costs three stat calls
  (100 idle apps: about 0.25 ms a tick), an app that never logged a line no longer runs
  `journalctl --since=-24h` every minute, and a busy app's tick no longer reloads its path
  dictionary or replaces files by rename (20 apps at 240 requests a minute: about 2.5 ms a tick
  besides journalctl). What the daemon keeps between ticks is bounded: a client requesting unique
  URLs no longer grows it (2 million of them over 5 apps: peak RSS 14 MB, was 45 MB); the path
  dictionary of a segment is capped at 1 MB (was 4 MB). Files in the request log's directory are
  opened without following links or blocking, so a FIFO put there cannot hang a tick.
- `tando-watch` (the alert checks and notifiers) is now a Go program (`srv/watch`); its verbs,
  rows, exit codes, messages, notification bodies, settings and files (state, history,
  incidents, silences, notifiers, queued messages under `/var/lib/tando/watch`, the units) are
  unchanged, and a host upgraded by `tando host setup` keeps all of them. New verb `tando-watch
  version`. Health probes, certificate checks, notifier deliveries and the heartbeat use Go's
  HTTP client with curl's limits instead of curl (no curl process; secrets stay inside the
  process), and the host disk check reads statfs instead of running df. A run killed at any
  point no longer repeats or loses a notification (`/var/lib/tando/watch/commit`; the shell sent
  a run's messages again when killed between queueing and saving its state, and lost an inbox
  rollback notice when killed after reading it). Two runs no longer deliver the same queue at
  once. Fixed on the way: `hog.disk=off` was refused ("disk is a host check") although `disk` is
  also an app check; `silence <app> 08` failed as octal; an app whose directories were all
  missing had `du` measure `/` for up to 50 s; a queued line with an empty detail (a resolve
  owed after a silence) showed its timestamp as the detail; the volatile disk counters of a
  removed app stayed in `/run/tando-watch/vstate`. The shell original is kept in
  `server/legacy/`. `tando alerts` compares the server's tando-watch with either CPU's binary.
- `tando-gate` (CI deploy keys) is now a Go program (`srv/gate`); verbs, the request grammar,
  messages, exit codes, files, modes, the sshd drop-in and the sudo rule are unchanged, so servers
  with keys keep working after `tando host setup`. New verb `tando-gate version`; the shell
  original is in `server/legacy/`. The request is parsed into a typed one by a fixed grammar
  before anything runs; the gate keeps 4 variables of its environment and clears the rest, sets
  umask and working directory, and as root refuses to start with a Go runtime variable set; root
  reads the upload only through directory descriptors (no link followed, no file opened). Fixed
  or hardened on the way: an upload faster than the watchdog's first check (a second) passed
  the app's byte and file limits (now checked from 250 ms and once more when the receiver ends);
  the watchdog stops an upload whose tree it cannot walk (the shell's `find` errors were ignored); authorized_keys gets only well-formed key lines from the key list;
  rx mode checks the rsync options again; a short rsync option ending in a bare `e` is refused;
  the deploy user is looked up in /etc/passwd only (not other NSS sources) and key mode checks the
  real uid too; the sudo rule's candidate file is created afresh (a symlink there was followed);
  an append to cron.deny/at.deny/retired-uids ends an unterminated last line first; the read-only
  verbs' lines are cleaned of control characters once more. An upload right after the previous one (back to
  back, or right after `end`) could fail with "Unit tando-rx-<app>.service was already loaded"
  on a busy host: systemd had not yet collected the ended receiver, and it collects only when it
  is otherwise idle (the shell version had the same race). Each receiver now has a unit of its own,
  `tando-rx-<app>@<nonce>`; one receiver per app is kept by the lease lock, and the gate and
  tando-agent find and stop them by pattern (with `list-units`, which loads no unit). The
  deploy user's own walks of its upload (rx mode) no longer stop at a directory the upload left at
  mode 000: it is made u+rwx first, so links and setuid bits under it are still dealt with.
  When systemd was slow to start the receiver's unit (more than 5 s), the gate gave the lease lock
  back before the unit existed: an `end` or an activation then found nothing to stop, and the
  receiver of the ended upload started afterwards (shown on a test server; with stock clients the
  connection was closed by then). Now the lock is kept until the unit runs, `end`/`activate` close
  the upload under the lock first, and the receiver refuses to start unless its ticket is current. A session opened before the update
  (its login process is the old bash script) is refused by root mode once: deploy again.
- `tando host setup` installs a Go program as the static binary for the server's CPU (x86_64 or
  aarch64), checked by running `<binary> version` (scripts still by `bash -n`), and no longer
  sends a server program whose SHA-256 matches the installed one. `tando doctor` accepts either
  CPU's checksum for a Go program.

### Build and release
- `scripts/build-server.sh` builds the Go programs for linux/amd64 and linux/arm64, statically and
  reproducibly, into `dist/server/`; host setup and `install.sh` run it from a checkout when Go is
  installed. Release archives carry the binaries as `server/linux-<cpu>/<name>` (2.3 MB each;
  the archive is about 2.3 MB instead of 0.3 MB), and making a release needs Go.
- Tests: `test/go.sh` (gofmt, go vet, go test, no-shell lint, layering, both CPUs) runs in
  `test/all.sh`; lint rules RL15/RL16 (no `os/exec` outside `srv/internal/run`, no shell).

## 0.1.0 - not released yet

First tagged release; the date is set when the tag is made. Tested on arm64 Ubuntu 26.04
test containers and, on 14 Nov 2026, on one real x86-64 Ubuntu 26.04 server; see docs/STATUS.md for
what is verified and what is still open.

### Deploy
- `init` detects the recipe (next, node, python, container, static), start command and health
  path, and writes `tando.conf`; `recipes` lists what each recipe needs.
- `up` creates the app (only after a successful build) and deploys; `deploy` builds on the laptop,
  rsyncs changed files, and the server copies them into a root-owned release.
- Activation on the server, detached from ssh: pre-flight on port+100, atomic switch, verify through
  Caddy, 30 s soak (`soak =`), automatic rollback; recovery at boot, from every mutating verb and
  from the activation unit's `ExecStopPost`; client deadline while polling.
- `rollback [id]`, `releases`, `history` with phase times; release order by deploy sequence,
  5 verified releases kept, failed releases deleted at once; per-app disk cap (`app_max_mb`).
- Upload lease with stale-lease takeover and `unlock`; a deploy from another directory or to
  another target asks first (`--force`, `--yes`).
- Next.js: standalone output (`init` offers to set it), static and public copied, darwin native
  packages swapped for the server's architecture.
- `--json` on `ls`, `status`, `releases`, `history`; `--wait` / `TANDO_WAIT=1` for CI.
- A failed deploy explains itself: missing env var, missing local file or missing Python package,
  with the command to fix it; a rollback during the soak records its reason (`why <id>: ...` in
  `history`) and raises an alert. `init` picks a real health route instead of `/` when it can.
- Static sites get clean URLs and a custom `404.html`; Python uploads get gunicorn or uvicorn
  added to `requirements.txt` when the start command needs it.
- A command that has to wait for another deploy says what it is waiting for.

### Run and configure
- `start`, `stop` (503 page), `restart`, with Caddy holding requests during a restart
  (15 s, or `health_timeout` when longer).
- `env set/unset/ls/import`, values on stdin, stored root:app 640.
- `env set` before the first `up` is kept on the server and applied when the app is created;
  `env ls` masks values unless `--show`.
- `ssh <app>` opens a shell (or runs one command) inside the app's sandbox as the app's user;
  `jobs run <name>` runs a scheduled job now.
- Scheduled jobs (`job.<name> = <schedule> | <command>`, `jobs`); `data =` directory,
  `writable =`, `memory =`, `node =`; `MALLOC_ARENA_MAX=2` for Node apps.
- `database = postgres` (one role per app, `db psql`, `db url --show`) or `sqlite`.
- `backup now/ls/restore/pull`, daily and pre-deploy backups, final backup on `destroy`.
- Runtimes installed when the first app needs one: Node (checksummed, per major), Python venv
  built on the server, Podman (container recipe, root Podman), PostgreSQL.

### Servers and domains
- `host add/ls/setup/rm`: setup installs the agent and helpers, rsync, curl, nftables, Caddy
  (the distribution's package) and units; it is idempotent. It moves Caddy's admin API to a unix
  socket without a restart (the new config is handed to the old admin address; a restart
  is the fallback), and adds a `Restart=on-failure` drop-in for Caddy.
- Links `<app>.<ip-with-dashes>.sslip.io` (public IPv4) or `<app>.<apps_domain>`.
- `domain add/rm/ls`: DNS check from the laptop with the records to create, `--wait`, `--www`,
  validated Caddy config with rollback, waits for the certificate.
- `doctor` checks the server end to end, including a server that is not set up yet; `version`.
- `destroy` (`--purge`) removes every trace of the app and retires its uid.
- Unknown host names get a plain 404 over HTTP instead of another app's page (only when the stock
  `:80` block is still in the Caddyfile).
- Package installs on the server run with `NEEDRESTART_SUSPEND=1`, so Ubuntu's needrestart does
  not restart services tando does not manage.

### Security
- Per-app user and sandbox for the app, its pre-flight, jobs, venv build and backups (ProtectSystem
  strict, private /tmp, /dev, IPC, 16 MB private /dev/shm, socket-bind limits); health counts only
  when the listener is in the app's own unit.
- nftables per-uid loopback rules (`inet tando`); journal namespaces closed per app; a secret probe
  header keeps tando's probes out of request logs; requests with a port in Host get 400.
- Server output is checked before any arithmetic on the laptop (numbers with leading zeros or
  more than 18 digits show as `-`); control characters and bidi controls (U+200E/F, U+202A-E,
  U+2066-9, U+061C) are stripped, so a log line cannot reorder what the terminal shows.
- `backup pull` creates its file mode 600 (it holds a database dump); `install.sh` refuses a plain
  `http://` `--from` unless `--insecure`, and redirects stay on https.
- A refused CI deploy key says so (revoked, or for another app or server) and names
  `tando ci setup`, instead of advising to edit authorized_keys.
- CI deploy keys (`ci setup/ls/revoke/rotate/github/hook`) through `tando-gate`: one app only,
  confined rsync receiver, upload limits, revocation that evicts sessions.
- Third review (the architecture notes): the loopback rules also refuse adopted apps' ports and drop app
  replies to outside connections; adopt runs fw_sync; tando-watch puts flushed rules back (alert
  `firewall`). The probe secret never reaches an app; X-Real-IP is the peer's; Host in other
  letters gets 400 on Caddy 2.6; half-closed requests show as `aborted` in `tando requests`.
- **Changed:** an app's HOME is `/opt/tando/apps/<app>/home`, read-only (it was shared/): write
  data under `$TANDO_DATA_DIR`; caches go to `shared/.cache`. User npm/git/pip config is not read.
- App units get ProtectProc, ProcSubset and the kernel-facing systemd protections with a syscall
  filter (exposure 7.7 → 3.3); `tando ssh -- cmd` no longer shows the command in any argv.
- Lock files root 0600 with timeouts (an app could hold `.ports.lock` and freeze `tando up`).
- Disk: an app over `app_max_mb` alerts (`disk`) and is stopped when the disk is 95% full; an
  unreadable file in the data no longer fails the pre-deploy backup (a warning in its meta).
- Caddy header/idle timeouts on a server tando set up; doctor shows the lines elsewhere.
- Destroyed apps' gids are retired; alert state is root-only.

### Observe
- `ls` (`--all`, `--watch`), `status` (`--watch`), `top` full-screen dashboard (`--read-only`).
- `logs` from a journald namespace per app, with filters, `--release`, `--deploy`, `pull`;
  `requests` summary, tail and errors from Caddy's log; `audit` of every mutating verb.
- `alerts`: per-minute checks (down, health, memory, OOM, restarts, TLS, disk...), notifiers
  (webhook, Slack, Telegram, ntfy, email), silences, heartbeat; per-minute metrics for graphs.
- Time columns are headed `TIME (GMT)` and show the UTC time (`11-14 17:01`, with seconds in
  `audit` and `requests`) in `history`, `status`, `backup ls`, `alerts`, `audit`, `requests` and the
  `top` history view, the same clock as release ids; they were a relative age or the laptop's local
  time under `WHEN`; the requests tables' answer time is now `LATENCY`. `--json` is unchanged.
- `status` shows the app's limits in one row (cpu cap, tasks, connections, the in-flight count over
  which Caddy answers 503 busy); `--json` adds `cpu_limit, tasks_max, max_conns, max_requests`.
- Every other absolute time is GMT too: `logs` lines and `--since`/`--until` dates (a first line
  `# times in GMT (UTC)` on a terminal; `--json` times carry `+00:00`), `requests tail -f`, the
  `requests` "log starts" note, `ci ls` (`CREATED (GMT)`, `LAST DEPLOY (GMT)`).
- Log retention and size: `log_keep` (`Nh`/`Nd`, default 30d) and `log_max` (default min(2G, 5% of
  the disk); circular: the oldest entries go when it is full) per app or as host defaults; journal
  files close after a quarter of `log_keep` so retention trims. A change restarts only the app's
  journald (the app and its output stream stay) and vacuums at once. `status` shows `logs 6.4 MB of
  2.0 GB, keeps 30 d`; doctor compares the caps with the free space.
- Request log: sized by `request_log_max` (default min(log_max/4, 256M)), kept for `log_keep`,
  rolled files gzip'd (about 20x); `requests` reads the rolled and gzip'd files; a changed rotation
  applies at the next Caddy reload (no restart). Before: 4 MiB x 4, seconds of history under load.
- `logs` notes the lines journald dropped in the window shown (rate limit `log_rate`); tando-watch
  raises a low-severity `logs` alert.
- `errors [app]`: the app's error lines and stack traces (Node, Python, Go) grouped by type and
  first app frame, with counts, first/last seen (GMT), the release they appeared in and a sample;
  `--since`, `--json`. Read incrementally once a minute; no agent in the app.
- `health [app]`: uptime over 24 h and 7 d, incidents (start, duration, cause), probe latency, the
  last lines before the last crash; `--json`.
- Alerts: `http` (5xx share of real requests, top failing paths), `slow` (p95), `errors` (spike),
  `logs` (low), and one "NEW ERROR ... after release <id> ... tando rollback" notice per new error
  type after a deploy; health failures say unhealthy / slow / saturated / down; tando.conf
  `health_expect`, `health_fails`, `health_recover`; crash alerts name the exit status or signal and
  an OOM kill; log lines are never sent unless `include_log_lines=on`. `alerts` without a notifier
  shows one copy-paste line per kind (ntfy first); `alerts test` shows the message and each
  receiver's HTTP answer; `doctor` reports a failing notifier; the first `up` of an app says alerts
  watch it.

### Migration and onboarding
- `adopt plan/apply/undo/status`: take over a hand-deployed Next.js systemd app in place, with
  backup and verified undo (docs/MIGRATION.md; rehearsed on a replica only).
- Plugins: `go` (setup wizard), `next`, `link`, `open`, `ssh`, `cheat`; plugin loading from
  `lib/cmd-<name>.sh`.
- Help and argument checking driven by `lib/help.txt`; exit codes 0/1/2. The app name can be
  given as a plain word (`tando logs shop`); a mistyped command, flag or app name gets a
  suggestion.
- `tando help <command> <subcommand>` (`tando help alerts notifier`) shows the command's help.
- `host setup` installs its helpers in one call under a host-wide lock (`/opt/tando/.install.lock`):
  each file goes to a unique temporary name, is checked against the size and SHA-256 computed on
  the laptop and with `bash -n`, then moved into place; two setups at once queue instead of failing
  ("mv: cannot stat ...new") or mixing versions. A long step detail is wrapped under the step.
- Wording: `doctor` "1 warning", `env ls` "(1 character)", an empty history in `status` says
  "no deploy has finished yet", a rollback's reason reads "rolled back to it from <id>"; with
  `TANDO_ASCII=1` no "·" is left (help, footers, setup). ssh's "ControlSocket ... already exists"
  notice is no longer shown.
- `host setup` shows the running step at once with a ticking time (a PostgreSQL install takes a
  minute or more), on a terminal.
- Many commands at once to one server: a session sshd turns away (MaxSessions 10 per shared
  connection, MaxStartups) is retried up to 3 times with a short random pause (nothing ran on the
  server), then explained as "too many tando commands at once". A `$TMPDIR` with a space no longer
  breaks rsync's ssh wrapper (the work directory goes to /tmp instead).

### Tooling and docs
- `install.sh`/`uninstall.sh` (manifest, checksum check), `scripts/release.sh` (reproducible
  archive, SHA-256), bash and zsh completions (`completions/gen.sh`), Makefile.
- Tests: `test/all.sh` (parallel slots, `--repeat`), e2e suites (core, bootstrap, cli, data, next,
  recipes, ci, logs, alerts, top, adopt, sec2, faults, ease), `ui-test`, `install-test`,
  `trial` (regressions found on the real server), `portability` (macOS bash 3.2, Debian, BusyBox
  clients), `lint.sh` with a baseline and tando's own rules (RL01-RL14);
  GitHub Actions workflow (never run on GitHub).
- Examples: hello, next, python, container, site, notes, logflood. Benchmarks in `bench/`.
- Docs: README, docs/ (STATUS, COMMANDS, CI, LOGGING, MONITORING, MIGRATION,
  TOP, TESTING, RELEASING, EASE) and the review reports.

### Reliability (idempotency, concurrency, faults)
- Re-runs change nothing: a deploy of an unchanged tree with unchanged settings onto its live,
  verified release says "already live" and restarts nothing (no new release); `env set` of values
  the app already has does not restart it; app.conf, state and unit/job files are rewritten only
  when they differ; host setup twice touches no file and reloads nothing.
- Jobs take effect with a verified release and go back with it: each release keeps the jobs it was
  deployed with (`/opt/tando/apps/<app>/jobs/<id>`); a failed release never changes the schedule.
- `env set`/`unset` on a running app first starts it with the new values on the pre-flight port:
  values it does not start with are refused before anything restarts (no outage); one that fails
  only after the restart is undone (previous env put back, restarted); exit 1 says which. Next
  apps get a 5 s stop timeout (its server keeps keep-alive connections on SIGTERM).
- Upload lease: never taken over while an rsync (or a deploy key's receiver) still writes into
  `incoming/` — two terminals of one user could put a mix of two uploads live; activate refuses
  while another upload writes. A receiver left by a dropped connection (nothing written for 30 s)
  is ended before its lease is taken over.
- Lost updates fixed: verbs re-read app.conf and state once they hold the app's lock (two
  `domain add` at once, a domain add during a deploy's configure); domain ownership under a
  host-wide lock; one host setup or runtime install at a time; firewall rules written under a
  host-wide lock to a temp file of their own, checked by nft, and a failed load is an error;
  `env set` of apps not created yet under a lock; no shared fixed-name temp files.
- `activate` no longer waits for another activation's soak; a queued deploy (also with a CI key)
  says what it waits for. The client says "waiting for ..." only when its call really waits for
  another one, naming it (it used to report its own restart as "another operation").
- Interrupted operations finish when run again: a first `up` cut off after the app's user was
  made, a `destroy` cut off before the end, an app directory without app.conf (destroy removes it).
- Faults: probe timeouts and the soak use the monotonic clock (a wall clock set back no longer
  stretches them); a lease or state field damaged or "from the future" no longer blocks deploys;
  health checks do not fail a good release when /tmp is full; state, env and the firewall file are
  flushed to disk before they replace the old one; old alert notices are not sent when alerts are
  set up later.
- PostgreSQL: apps without `database = postgres` cannot connect to 5432; authentication_timeout
  5 s; each app's role holds at most 10 connections (one app cannot take every slot).
- Under load: tando-watch restarts an app whose unit runs but that failed `liveness` (3) health
  checks in a row (at most 3 times an hour, then it only alerts; `liveness = 0` turns it off);
  node/next apps get `NODE_OPTIONS=--max-old-space-size` at 70% of `memory` (unless set), so V8
  exits instead of thrashing at the cgroup cap; Caddy opens at most 256 connections to an app
  (`max_conns` in app.conf) and queues the rest.
- Limits and load (docs/COMMANDS.md): `max_requests` (off by default) sheds requests over the
  limit with a 503 "busy" page (Retry-After) after the hold (`hold =`, default 15 s); per-client connection limits on 80/443
  (`conn_limit`, `conn_rate`, `rate_limit` in host setup; on by default only where tando owns
  Caddy); every unit of an app in its own slice with `cpu =`, `tasks =` and 3x `memory` for all its
  units together; apps get OOMScoreAdjust 500 and all of them half the CPU weight of Caddy and
  sshd; `stop_timeout` (10 s, was 20); examples close keep-alive connections on SIGTERM; one
  change of Caddy's sites at a time host-wide.
- Disk: a failed copy says why (cp's error, free MB and inodes; "no free inodes"); activate checks
  free inodes as well as bytes; doctor warns at 90% of the inodes; an upload over `app_max_mb` is
  refused before it is sent, and one refused later is cleared from incoming/. 200 jobs are
  enabled in one systemctl call. Two deploys from one checkout: the second says so (lock in .tando).
- A command that waited for an app's lock while the app was destroyed stops cleanly (no half app
  directory recreated); `up` of a name whose earlier app left a directory without app.conf starts
  clean.
- Smaller: a second `up` of an app being created says so; a command that waited for an app that
  was destroyed meanwhile says that instead of "(disk full?)"; write errors name the real cause;
  `backup ls` skips a backup pruned while it lists.
- Tests: test/faults n1-n7 (in e2e-faults), e2e-data D16, e2e 16e.
- Found on the real server (15 Nov): `tando ci setup` works under sudo-rs (it rejects
  `!requiretty`; the rule is written without it there); `tando alerts history` printed "no alerts
  yet" for every server (it read a root-only file without sudo; e2e-alerts 4e); every activation
  creates `shared/data` (`$TANDO_DATA_DIR` was set but the directory existed only with `data =`);
  `tando errors` sees an exception name after a logger's prefix (`12:00:01 [api] TypeError: x`).

- Release check (16 Nov): `install.sh`, `uninstall.sh` and three server programs had lost their
  executable bit (`./install.sh` failed with "permission denied"); `install.sh --from` takes a
  relative path. install-test I3r, I3x.

### Known issues
- An app's shell and jobs can reach loopback ports of services tando does not manage, and can
  list world-readable directories of other software on the server (the architecture notes).
- Unknown host names under HTTPS fail the TLS handshake instead of getting a 404.
- No real disk quota per app (`app_max_mb` caps uploads and releases; the disk guard stops an app
  at `disk_stop_pct`); no requests-per-second limit per app (Caddy has none without a plugin).
- A reload of Caddy closes the idle keep-alive connections of every site it serves.
- On the real server: the container recipe (the image must be built for the server's
  architecture), `adopt apply` and a reboot were not exercised; the default link depends on
  sslip.io.
