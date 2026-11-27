# The database studio as one service per server (design)

`tando db studio` used to start one program per ssh session (a transient unit as the app's
user, at most 2 per server). From this version it is one always-on service per server,
`tando-studio.service`, that serves every app with a database. This page says who it runs as,
what it may reach and what it costs when nobody uses it. The guarantees of the review
(docs/ARCHITECTURE.md "db studio": read-only, scope guard, limits, the page's checks) are
unchanged: the code that enforces them is the same and runs in the same place.

## Two processes: a front as root, a helper per app as the app's user

- **The front** (`tando-studio service`, the unit's main process, uid 0). It listens on unix
  sockets only, holds the codes and the bearer tokens, checks Host, Origin, Sec-Fetch-Site and
  the token of every request, and forwards each API request to the helper of the app it names.
  It never connects to PostgreSQL, never reads an env file and holds no password. Its only
  privileges are CAP_SETUID and CAP_SETGID (the unit's bounding set: no CAP_DAC_OVERRIDE, no
  CAP_SYS_ADMIN, no CAP_NET_*), used for one thing: starting a helper as an app's user.
- **A helper** (`tando-studio serve --fd`, one per browser session and app, started on the first
  request for that app). It is today's per-session studio, unchanged in what it enforces: it runs
  as the app's user (`user=` of app.conf, else tando-<app>) with that user's primary group and no
  supplementary groups, reads the app's DATABASE_URL from the app's env file itself (root:<app
  group> 0640: the app's user may read it, the front does not need to), connects to
  127.0.0.1:5432 as the app's role (the loopback firewall lets only an app's uid reach 5432), and
  answers on a listening socket the front made and passed to it (fd 3) in a directory only root
  can enter. It exits after 120 s without a request and closes its database connection after 60 s.

Why this and not a `tando_studio` PostgreSQL role with per-database read-only grants: that role
would read every app's database from one process (the per-app separation would rest on the
front alone), its grants would need upkeep on every migration (new schemas, new tables of other
owners), and its connections would need a pg_hba and firewall change. Why not a dedicated
unprivileged user for the front: starting a process as another user needs CAP_SETUID anyway.

So a bug in the code that reads hostile database content (pgwire, the result writer) gives what
it gave before: one app's user with its own role. The new part is the front, which parses only
HTTP from the admin's tunnel, as root without file or system capabilities. A compromised front
could start a helper as any app's user, which the admin who reaches it (a sudoer) can do anyway.

## Who reaches it

- `/run/tando-studio/ctl` (root 0600, in a root 0711 directory): the root agent mints codes
  there (`tando-agent db-studio-code`, admin logins only; a CI deploy key is refused by the gate,
  its sudo rule and the agent).
- `/run/tando-studio/u/<login>/s`: one socket per admin login, created on that admin's first
  code and chowned to that login (0600). The admin's `ssh -L` reaches their own socket only.
  A token works only on the socket of the admin it was minted for.
- Codes: 256 bits, single use, 60 s, bound to the admin, the app the link opens on and the
  laptop port (the Host check). Tokens: 256 bits, bound to the admin and the port, expire after
  12 h without a request; restarting the service (`tando db studio --stop`, host setup) revokes
  every token.
- One token reads any app with a database (the page's switcher): the admin is root on the server
  and could open any app already. Each request names its app (`/api/a/<app>/...`; without it, the
  app of the link); a helper serves one app only.

## Limits and idle cost

- Helpers: at most 2 per app and 4 in all; a new one past the limit replaces the one unused the
  longest, or is refused (503) when all are busy.
- Idle: no helper, no database connection, the front alone (a Go program waiting on its sockets,
  about 6-10 MB RSS). The unit: MemoryMax=128M for all of it, CPUWeight=20, Nice=10, idle I/O
  class, TasksMax=64. Each helper keeps GOMEMLIMIT=24MiB and the result caps of srv/studio.
- The database backend of a helper is still moved to a CPUWeight=1 scope: the helper names its
  pid, the front drops a request file in `/run/tando-studio/lower/`, and a path unit runs
  `tando-agent db-studio-lower` (root, outside the sandbox), which checks the pid exactly as
  before (child of the postmaster, the app's role and database, the studio's application_name)
  before it moves it.

## Agent mode (tando mcp)

The front's `POST /api/session` needs a mode: `{"code": ..., "mode": "ro"}` (the page) or
`{"code": ..., "mode": "agent", "db_extensions": [...], "db_deny": [...]}` (the MCP's `db_query`
and `db_schema`, values from `mcp.conf`); without one it is a 400, never the dashboard's mode by
default. An agent session's helpers run with `--mode agent`; the dashboard's never do. On top of
everything above, in the same read-only transaction and before anything else of the request:

- one query must not be able to get the database's backend OOM-killed, which makes PostgreSQL
  end every app's connections (it has no per-backend memory cap). Either of two, else
  `host_not_hardened` naming both:
  - **MemoryHigh on the session's own backend** (the default, nothing to set): the root agent
    puts an agent session's database process in its scope with `MemoryHigh` (host setup
    `studio_mem_high=`, default 256M; 64M to 64G). Above it the kernel reclaims and throttles
    that process instead of killing it, and the 10 s clock cancels the statement. It touches
    nothing else on the host. Trade-offs: a throttled backend inside a C loop that does not check
    for a cancel (one huge value being built) stays throttled until it finishes, holding its
    memory and one connection; the studio closes its connection after 5 s more. It needs the
    kernel's cgroup memory controller, and it can only be put on a backend of this server:
    **a data node's database process cannot get it**.
  - **Strict overcommit** where the database is (`tando host setup <host> pg_overcommit=on`,
    opt-in): the allocation fails in that backend with "out of memory". Host-wide: a process
    that reserves far more memory than it uses (Node, Go, the JVM) or the fork of a large one
    can fail with "cannot allocate memory" too, so it is not a default. **The only way for a
    data node**. Each server with PostgreSQL records its mode in PostgreSQL's configuration
    (`tando.memory_strict`, on when mode 2 and the commit limit is no more than RAM + swap,
    written at every host setup), and the studio reads it from the database on every request.
- every installed extension must be on a compiled allow-list (no network, file or dynamic-SQL
  function; not pgcrypto, whose `crypt` with a huge cost runs past the clock) or in
  `db_extensions`, else `extension_not_allowed` names it (an unreadable `pg_extension` refuses);
- `db_deny` is expanded on every request to partitions, inheritance children and the views and
  materialised views built on them; a plan or statement naming one is refused (`scope`);
- a call of any function the app defined (outside the system schemas, unless a superuser owns it
  as an extension's member; any language) is refused: what runs inside it cannot be checked. A
  column of the same name is fine. While the app defines an operator, a cast or a domain check
  that runs one of its functions (no name shows in a statement), every agent query is refused;
- a plan with Foreign Scan, Custom Scan, LockRows or ModifyTable, and `pg_sleep*`,
  `pg_advisory*`, `repeat`, `lpad`, `rpad`, `array_fill`, `generate_series` with literal bounds
  over 1,000,000 rows, `version()` and the server's address are refused; an EXPLAIN only of a
  query, without SETTINGS; no `INTO`.

The guard queries are schema-qualified and run with `search_path` pinned to `pg_catalog`; every
session pins `standard_conforming_strings = on`. Caps: one statement of 16 KB, 50 rows by default
and 200 at most, 4,000-character cells, a 10 s clock and a 1 s lock wait, 10 queries and 30 schema
requests a minute per admin and app (at the front, across sessions; each admin has their own), no table browsing, its own
app only. `GET /api/policy` lists the extensions (allowed or not), whether the host is hardened,
and the expanded `db_deny`.

Not covered: memory built by aggregation (`string_agg` over a large series: strict overcommit is the
control); tables copied from a denied one; a denied table's column names (a cast to its row
type, an error's hint); a partition attached between the expansion and the statement, or one
pruned in the check's plan but not in the run's when the key depends on `statement_timestamp()`;
expressions a plan does not print (a LIMIT's count) are seen by the text check only. `db_deny`
narrows what a well-meaning agent reads; it is not a boundary. srv/studio/agent.go.

## Compatibility

- An old client calling the old `db-studio` verb: "update tando on this computer".
- A new client and an old agent (no `service=1` from `db-studio-ls`): the old per-session flow.
- Host setup writes and starts the unit, and stops and removes what the per-session studios
  left (their units, credentials and directories).
