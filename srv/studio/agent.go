package studio

// Agent mode: the studio as the MCP's db_query and db_schema use it (tando mcp, SPEC 7.3). It is
// chosen per session at the front's POST /api/session ({"mode":"agent", "db_extensions": [...],
// "db_deny": [...]}), and the helper of such a session runs with --mode agent (args.go): the
// dashboard's sessions and helpers are not touched by anything here.
//
// On top of the studio's read-only transaction, statement clock, prefix allow-list and scope
// guard, an agent request gets, in the same transaction and before anything of its own runs:
//
//  1. the extension gate: SELECT extname FROM pg_catalog.pg_extension; any extension outside
//     the compiled allow-list (AllowedExtensions: none has a network, file or dynamic-SQL
//     function) and the session's db_extensions refuses the request (extension_not_allowed,
//     naming it). An unreadable list refuses it too. It runs before the EXPLAIN of the scope
//     guard, so nothing of an extension (a function the planner folds) is reached first.
//  2. db_deny: each entry is expanded in the catalog to its partitions and inheritance children
//     (pg_inherits) and to the views and materialised views built on any of them (pg_depend on
//     their rewrite rules), recursively, on every request (a partition made mid-session is
//     covered). A plan that names any of these relations is refused; a statement that names a
//     denied view (or a view on one) is refused by name, as a view's plan names only its base
//     tables. Not covered (documented): tables copied from a denied one, a denied relation's
//     column names (a cast to its row type, an error's hint). It narrows what a well-meaning
//     agent reads; it is not a boundary.
//  3. the app's own functions (any language; appFunctions): a call of one is refused, in the
//     text and the plan, as what runs inside it is seen by neither.
//  4. in the plan: Foreign Scan, Custom Scan, LockRows and ModifyTable nodes, and the names of
//     sqlsplit.AgentName / AgentCall (pg_sleep*, pg_advisory*, SQL-text functions, value
//     amplifiers) in every expression; in the text: the same names, and only a SELECT / WITH /
//     VALUES / TABLE or an EXPLAIN of one, no INTO. While the app defines an operator, a cast or a
//     domain check that runs one of its functions (codeSQL), every agent query is refused. Not
//     covered: a value built by aggregation (string_agg over a large series) or a series whose
//     bound is not a literal (a cross join of two, a subquery's): the 10 s clock and the memory
//     gate are the control (re-review RN7).
//
// Tighter caps: one statement of at most 16 KB, 50 rows by default and 200 at most, 16,000
// bytes a cell (4,000 characters), 1 MB a response, 20 notices, 10 queries a minute, no table
// browsing (/api/rows), one app per session. Fails closed: whatever cannot be checked is refused.

import (
	"bufio"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"tando/srv/studio/sqlsplit"
)

// Agent mode's caps
const (
	AgentDefaultRows = 50
	AgentMaxRows     = 200
	AgentCellBytes   = 16000 // 4,000 characters of 4 bytes
	AgentRespBytes   = 1 << 20
	AgentMaxSQL      = 16 << 10
	AgentNotices     = 20
	AgentPerMinute   = 10
	AgentLimit       = 10 * time.Second // the statement clock (the dashboard's: 30 s)
	AgentMaxNames    = 64               // entries in db_extensions and in db_deny
	AgentMaxDenied   = 10000            // relations db_deny may expand to (more: refused)
)

// AllowedExtensions: extensions without a function that reaches the network or the file system
// or runs SQL given as text (SPEC 7.3). Anything else needs the operator's db_extensions.
//
// Not pgcrypto (review S8): crypt() with gen_salt('bf', 31) is 2^31 rounds in C, past the
// clock; an operator who wants it adds it to db_extensions.
var AllowedExtensions = []string{"plpgsql", "uuid-ossp", "citext", "pg_trgm", "btree_gin",
	"btree_gist", "unaccent", "hstore", "ltree", "vector", "pg_stat_statements"}

// Policy: an agent session's settings, from the operator's mcp.conf (db_extensions, db_deny)
type Policy struct {
	Extensions []string // added to AllowedExtensions
	Deny       []string // schema.name, or a bare name (any schema)
}

var (
	extRe  = regexp.MustCompile(`^[a-z0-9_][a-z0-9_-]{0,62}$`)
	denyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]{0,62}(\.[A-Za-z_][A-Za-z0-9_$]{0,62})?$`)
)

// Check: every name in its grammar, at most AgentMaxNames of each
func (p *Policy) Check() error {
	if len(p.Extensions) > AgentMaxNames || len(p.Deny) > AgentMaxNames {
		return errors.New("more than 64 names in db_extensions or db_deny")
	}
	for _, e := range p.Extensions {
		if !extRe.MatchString(e) {
			return errors.New("bad extension name in db_extensions")
		}
	}
	for _, d := range p.Deny {
		if !denyRe.MatchString(d) {
			return errors.New("bad table name in db_deny (schema.table)")
		}
	}
	return nil
}

// SplitList: a flag's comma list ("" or "-": none)
func SplitList(v string) []string {
	if v == "" || v == "-" {
		return nil
	}
	return strings.Split(v, ",")
}

// JoinList: the flag form of a list
func JoinList(l []string) string {
	if len(l) == 0 {
		return "-"
	}
	return strings.Join(l, ",")
}

// agentRefusal: a request refused by agent mode before its statement (403, with its code)
type agentRefusal struct {
	code, ext, msg string
}

func (e *agentRefusal) Error() string { return e.msg }

// appFuncs: the condition on pg_proc p (and its pg_namespace n) for a function of the app's own:
// outside the system schemas, and not an extension's member owned by a superuser (an allowed
// extension's functions are a superuser's, even when the app's role created the extension; re-
// review RN3: one the app made a member with ALTER EXTENSION ... ADD FUNCTION, or detached from
// its extension, is the app's)
const appFuncs = `n.nspname::pg_catalog.text OPERATOR(pg_catalog.<>) 'pg_catalog' AND n.nspname::pg_catalog.text OPERATOR(pg_catalog.<>) 'information_schema'
  AND NOT (EXISTS (SELECT 1 FROM pg_catalog.pg_depend d WHERE d.classid OPERATOR(pg_catalog.=) 'pg_catalog.pg_proc'::pg_catalog.regclass
      AND d.objid OPERATOR(pg_catalog.=) p.oid AND d.deptype OPERATOR(pg_catalog.=) 'e'::pg_catalog.char)
    AND EXISTS (SELECT 1 FROM pg_catalog.pg_roles r WHERE r.oid OPERATOR(pg_catalog.=) p.proowner AND r.rolsuper))`

const (
	// The guard queries name every function, operator and type with its schema (and run with
	// search_path pinned to pg_catalog, pinSQL): an app's public.lower(name) or a type called text
	// must not change what they find (the CVE-2018-1058 pattern), nor run app code inside them.
	pinSQL   = `SELECT pg_catalog.current_setting('search_path'), pg_catalog.set_config('search_path', 'pg_catalog, pg_temp', true)`
	unpinSQL = `SELECT pg_catalog.set_config('search_path', $1, true)`
	extSQL   = `SELECT e.extname::pg_catalog.text FROM pg_catalog.pg_extension e ORDER BY 1`
	// denySQL: the db_deny entries ($1 schema.name, $2 bare names; lowercased, as the match is)
	// with their partitions and inheritance children and the views and materialised views on
	// any of them, recursively (UNION: each relation once, so it ends)
	denySQL = `WITH RECURSIVE d(oid) AS (
  SELECT c.oid FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid OPERATOR(pg_catalog.=) c.relnamespace
  WHERE pg_catalog.textcat(pg_catalog.textcat(pg_catalog.lower(n.nspname::pg_catalog.text), '.'), pg_catalog.lower(c.relname::pg_catalog.text))
      OPERATOR(pg_catalog.=) ANY ($1::pg_catalog.text[])
    OR pg_catalog.lower(c.relname::pg_catalog.text) OPERATOR(pg_catalog.=) ANY ($2::pg_catalog.text[])
UNION
  SELECT k.oid FROM d CROSS JOIN LATERAL (
    SELECT i.inhrelid AS oid FROM pg_catalog.pg_inherits i WHERE i.inhparent OPERATOR(pg_catalog.=) d.oid
    UNION ALL
    SELECT r.ev_class FROM pg_catalog.pg_depend dp JOIN pg_catalog.pg_rewrite r ON r.oid OPERATOR(pg_catalog.=) dp.objid
    WHERE dp.classid OPERATOR(pg_catalog.=) 'pg_catalog.pg_rewrite'::pg_catalog.regclass
      AND dp.refclassid OPERATOR(pg_catalog.=) 'pg_catalog.pg_class'::pg_catalog.regclass
      AND dp.refobjid OPERATOR(pg_catalog.=) d.oid AND r.ev_class OPERATOR(pg_catalog.<>) d.oid) k
)
SELECT n.nspname::pg_catalog.text, c.relname::pg_catalog.text, c.relkind::pg_catalog.text
FROM d JOIN pg_catalog.pg_class c ON c.oid OPERATOR(pg_catalog.=) d.oid
  JOIN pg_catalog.pg_namespace n ON n.oid OPERATOR(pg_catalog.=) c.relnamespace
ORDER BY 1, 2 LIMIT 10001`
	// funcSQL: the app's own functions, procedures and aggregates (appFuncs), by lowercased name
	funcSQL = `SELECT DISTINCT pg_catalog.lower(p.proname::pg_catalog.text) FROM pg_catalog.pg_proc p
  JOIN pg_catalog.pg_namespace n ON n.oid OPERATOR(pg_catalog.=) p.pronamespace
WHERE ` + appFuncs + `
ORDER BY 1 LIMIT 20001`
	// codeSQL: the first operator, cast or domain check of the app's that runs one of its own
	// functions without that function's name in a statement (re-review RS4): SELECT 1 ### 2, a
	// cast WITH FUNCTION, a domain whose CHECK calls one
	codeSQL = `WITH f AS (SELECT p.oid FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid OPERATOR(pg_catalog.=) p.pronamespace
  WHERE ` + appFuncs + `),
fa AS (SELECT pg_catalog.array_agg(f.oid) AS a FROM f)
SELECT x.k, x.nm FROM fa, LATERAL (
  SELECT 'operator'::pg_catalog.text AS k, o.oprname::pg_catalog.text AS nm FROM pg_catalog.pg_operator o
  WHERE o.oprcode::pg_catalog.oid OPERATOR(pg_catalog.=) ANY (fa.a) OR o.oprrest::pg_catalog.oid OPERATOR(pg_catalog.=) ANY (fa.a)
    OR o.oprjoin::pg_catalog.oid OPERATOR(pg_catalog.=) ANY (fa.a)
  UNION ALL
  SELECT 'cast'::pg_catalog.text, pg_catalog.textcat(pg_catalog.textcat(pg_catalog.format_type(c.castsource, NULL), ' to '), pg_catalog.format_type(c.casttarget, NULL))
  FROM pg_catalog.pg_cast c WHERE c.castfunc OPERATOR(pg_catalog.=) ANY (fa.a)
  UNION ALL
  SELECT 'domain'::pg_catalog.text, t.typname::pg_catalog.text FROM pg_catalog.pg_constraint con
    JOIN pg_catalog.pg_type t ON t.oid OPERATOR(pg_catalog.=) con.contypid
    JOIN pg_catalog.pg_depend d ON d.objid OPERATOR(pg_catalog.=) con.oid
  WHERE d.classid OPERATOR(pg_catalog.=) 'pg_catalog.pg_constraint'::pg_catalog.regclass
    AND d.refclassid OPERATOR(pg_catalog.=) 'pg_catalog.pg_proc'::pg_catalog.regclass AND d.refobjid OPERATOR(pg_catalog.=) ANY (fa.a)
) x LIMIT 1`
)

// extState: the database's extensions, and the first one agent mode does not allow ("" none)
func (x *txn) extensions() (all []string, bad string, err error) {
	rows, err := x.query(1, extSQL)
	if err != nil {
		return nil, "", err
	}
	ok := map[string]bool{}
	for _, e := range AllowedExtensions {
		ok[e] = true
	}
	for _, e := range x.s.cfg.Agent.Extensions {
		ok[e] = true
	}
	for _, r := range rows {
		e := str(r[0])
		if r[0] == nil || !extRe.MatchString(e) {
			return nil, "", errors.New("an extension with a name outside [a-z0-9_-]")
		}
		all = append(all, e)
		if !ok[e] && bad == "" {
			bad = e
		}
	}
	return all, bad, nil
}

// denied: one relation of the expanded db_deny
type denied struct{ schema, name, kind string }

// expandDeny: the db_deny entries as the catalog has them now (agent.go header, 2)
func (x *txn) expandDeny() ([]denied, error) {
	var qual, bare []string
	for _, d := range x.s.cfg.Agent.Deny {
		if strings.Contains(d, ".") {
			qual = append(qual, strings.ToLower(d))
		} else {
			bare = append(bare, strings.ToLower(d))
		}
	}
	if len(qual)+len(bare) == 0 {
		return nil, nil
	}
	rows, err := x.query(3, denySQL, pgArray(qual), pgArray(bare))
	if err != nil {
		return nil, err
	}
	if len(rows) > AgentMaxDenied {
		return nil, errors.New("db_deny expands to more than 10,000 relations")
	}
	out := make([]denied, 0, len(rows))
	for _, r := range rows {
		if r[0] == nil || r[1] == nil {
			return nil, errors.New("unexpected catalog answer")
		}
		out = append(out, denied{str(r[0]), str(r[1]), str(r[2])})
	}
	return out, nil
}

// pgArray: a text[] literal of names that denyRe allowed (no quote, backslash, comma or brace),
// each element quoted (a bare null would be SQL NULL)
func pgArray(l []string) string {
	q := make([]string, len(l))
	for i, e := range l {
		q[i] = `"` + e + `"`
	}
	return "{" + strings.Join(q, ",") + "}"
}

// pinned runs fn with search_path pinned to pg_catalog, then puts the session's back (the
// guard queries are qualified too: this is the second layer)
func (x *txn) pinned(fn func() error) error {
	rows, err := x.query(2, pinSQL)
	if err != nil {
		return err
	}
	if len(rows) != 1 || rows[0][0] == nil {
		return errors.New("unexpected catalog answer")
	}
	ferr := fn()
	if _, err := x.query(1, unpinSQL, str(rows[0][0])); err != nil && ferr == nil {
		ferr = err
	}
	return ferr
}

// memSQL: the database server's own record of its memory mode (tando-agent pg_memory_fact:
// tando.memory_strict in its configuration file, on when vm.overcommit_memory = 2 and the commit
// limit is no more than RAM + swap); whether any role's or database's setting names a tando.
// parameter in any case (ALTER ROLE ... SET "TANDO".memory_strict = on would fake it: refused
// then; re-review RS2-2: GUC names are case-insensitive); and where pg_settings shows the
// parameter, its source, which must be the configuration file. (Both: a placeholder parameter
// may be missing from pg_settings, and a role's setting is in pg_db_role_setting either way.)
const memSQL = `SELECT pg_catalog.current_setting('tando.memory_strict', true),
  (SELECT pg_catalog.count(*) FROM pg_catalog.pg_db_role_setting d, pg_catalog.unnest(d.setconfig) c
   WHERE pg_catalog.lower(c) OPERATOR(pg_catalog.~~) 'tando.%')::pg_catalog.text,
  (SELECT s.source::pg_catalog.text FROM pg_catalog.pg_settings s
   WHERE pg_catalog.lower(s.name::pg_catalog.text) OPERATOR(pg_catalog.=) 'tando.memory_strict')`

// hardened: one agent query cannot get the database's backend OOM-killed (review B1). PostgreSQL
// has no cap on a backend's memory; with the kernel's defaults one query can grow a backend until
// the OOM killer kills it, and the postmaster then ends every connection of every app. Either of
// two makes it safe:
//
//   - strict overcommit where the database is (host setup pg_overcommit=on, opt-in, host-wide):
//     the allocation fails in that backend. Read from the database server itself, on every
//     request (re-review RS2: a data node's mode is not a snapshot taken at link time; the ratio
//     is checked there too): memSQL. The only way for a data node.
//   - this session's own backend in the root agent's scope with MemoryHigh and no swap
//     (MemorySwapMax=0; studio_lower in tando-agent, for the front's <app>.<pid>.m): above it the
//     kernel throttles the backend and the 10 s clock cancels the statement. Checked on the scope
//     itself: its memory.high is a number, memory.swap.max is 0 and its cgroup.procs holds the
//     backend (the root agent makes it a moment after the connection: waited for, MemWait). A
//     local database only.
//
// Neither: host_not_hardened, naming both. (Config.Overcommit "2": the test servers, which are
// containers whose kernel is not theirs to set.)
func (x *txn) hardened() error {
	s := x.s
	if s.cfg.Overcommit == "2" {
		return nil
	}
	remote := s.cfg.PGRootCert != ""
	rows, err := x.query(3, memSQL)
	if err == nil && len(rows) == 1 && strings.EqualFold(str(rows[0][0]), "on") && str(rows[0][1]) == "0" &&
		(rows[0][2] == nil || str(rows[0][2]) == "configuration file") {
		return nil
	}
	if remote {
		return &agentRefusal{code: "host_not_hardened", msg: "the data node does not run with strict memory overcommit (one query could get PostgreSQL's processes killed there): a person runs tando host setup <data node> pg_overcommit=on (a data node's database process cannot get this server's per-process memory cap)"}
	}
	if s.memHigh(x.db.PID()) {
		return nil
	}
	return &agentRefusal{code: "host_not_hardened", msg: "one query could get PostgreSQL's processes killed on this server: neither strict memory overcommit (tando host setup <host> pg_overcommit=on, host-wide) nor the studio's per-process memory cap (MemoryHigh and no swap on the studio's database process: tando host setup <host>, a kernel with the cgroup memory controller) is in place"}
}

// memHigh: the backend pid is in the root agent's scope for this app's studio with a MemoryHigh
// (studio_lower), waiting up to MemWait for the scope to appear
func (s *Studio) memHigh(pid uint32) bool {
	root := s.cgroupRoot()
	wait := s.cfg.MemWait
	if wait == 0 {
		wait = 3 * time.Second
	}
	dir := filepath.Join(root, "tando-"+s.cfg.App+"-studiodb-"+strconv.FormatUint(uint64(pid), 10)+".scope")
	for end := time.Now().Add(wait); ; {
		hb, err1 := os.ReadFile(filepath.Join(dir, "memory.high"))
		pb, err2 := os.ReadFile(filepath.Join(dir, "cgroup.procs"))
		if err1 == nil && err2 == nil {
			n, err := strconv.ParseUint(strings.TrimSpace(string(hb)), 10, 64)
			in := false
			for _, l := range strings.Fields(string(pb)) {
				in = in || l == strconv.FormatUint(uint64(pid), 10)
			}
			// and no swap (re-review RS1: MemorySwapMax=0; without the file, swap is not
			// accounted per cgroup and nothing stops it: not hardened)
			sb, err3 := os.ReadFile(filepath.Join(dir, "memory.swap.max"))
			return err == nil && n > 0 && n <= 64<<30 && in && err3 == nil && strings.TrimSpace(string(sb)) == "0"
		}
		if time.Now().After(end) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// cgroupRoot: where the root agent's scopes are
func (s *Studio) cgroupRoot() string {
	if s.cfg.CgroupRoot != "" {
		return s.cfg.CgroupRoot
	}
	return "/sys/fs/cgroup"
}

// otherAgentBackends: the processes still in this app's other agent scopes (the root agent's
// tando-<app>-studiodb-<pid>.scope with a numeric memory.high), not the one of pid mine
func (s *Studio) otherAgentBackends(mine uint32) []string {
	pre := "tando-" + s.cfg.App + "-studiodb-"
	ds, _ := filepath.Glob(filepath.Join(s.cgroupRoot(), pre+"*.scope"))
	own := pre + strconv.FormatUint(uint64(mine), 10) + ".scope"
	var out []string
	for _, d := range ds {
		// this app's scopes only: the rest is a pid (re-review 2: app foo's glob also matches
		// app foo-studiodb-x's tando-foo-studiodb-x-studiodb-<pid>.scope)
		rest := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(d), pre), ".scope")
		if _, err := strconv.ParseUint(rest, 10, 32); err != nil || filepath.Base(d) == own {
			continue
		}
		hb, err := os.ReadFile(filepath.Join(d, "memory.high"))
		if err != nil {
			continue
		}
		if _, err := strconv.ParseUint(strings.TrimSpace(string(hb)), 10, 64); err != nil {
			continue // (a dashboard backend's scope: no memory.high)
		}
		pb, _ := os.ReadFile(filepath.Join(d, "cgroup.procs"))
		for _, p := range strings.Fields(string(pb)) {
			if _, err := strconv.ParseUint(p, 10, 32); err == nil {
				out = append(out, p)
			}
		}
	}
	return out
}

const termSQL = `SELECT pg_catalog.pg_terminate_backend($1::pg_catalog.int4)::pg_catalog.text`

// oneBackend: one live agent backend per app (review RB1). A query stuck in a loop that never
// looks at a cancel (throttled above MemoryHigh) outlives the studio's connection, which the
// studio then closes and dials again: each stuck backend would hold its memory and a connection
// slot, ten a minute. So while another agent backend of the app is alive, it is asked to end
// (pg_terminate_backend, as the same role: an idle or interruptible one goes at once), and if it
// is still there after AgentBusyWait the request is refused (busy): a stuck backend costs the
// agent, not the app.
func (x *txn) oneBackend() error {
	if strings.Contains(x.s.cfg.App, "-studiodb-") {
		return &agentRefusal{code: "scope", msg: "an app whose name holds -studiodb- cannot use the studio's agent mode (its database processes' scopes would be read as another app's): rename the app"}
	}
	others := x.s.otherAgentBackends(x.db.PID())
	if len(others) == 0 {
		return nil
	}
	for _, p := range others {
		// (best effort: a process gone already, or another role's, errors; the savepoint keeps
		// that error from aborting the request's transaction)
		if err := x.db.Simple("SAVEPOINT tando_term"); err != nil {
			x.broken = true
			return err
		}
		if _, err := x.query(1, termSQL, p); err != nil && !x.broken {
			if err := x.db.Simple("ROLLBACK TO SAVEPOINT tando_term"); err != nil {
				x.broken = true
				return err
			}
		}
		if x.broken {
			return errors.New("the studio's connection broke")
		}
	}
	for end := time.Now().Add(x.s.busyWait()); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if len(x.s.otherAgentBackends(x.db.PID())) == 0 {
			return nil
		}
	}
	return &agentRefusal{code: "busy", msg: "an earlier agent query of this app is still running in PostgreSQL and does not stop (it is throttled at its memory cap); agents' queries wait until it ends"}
}

func (s *Studio) busyWait() time.Duration {
	if s.cfg.BusyWait > 0 {
		return s.cfg.BusyWait
	}
	return 2 * time.Second
}

// agentPrelude: the memory gate, one backend per app, the extension gate and db_deny, before
// anything of the request runs. A refusal or an error refuses the request (the caller rolls the
// transaction back).
func (x *txn) agentPrelude() error {
	var bad string
	var ds []denied
	var derr, gate error
	err := x.pinned(func() error {
		if gate = x.hardened(); gate != nil {
			return nil
		}
		if gate = x.oneBackend(); gate != nil {
			return nil
		}
		var err error
		if _, bad, err = x.extensions(); err != nil || bad != "" {
			return err
		}
		ds, derr = x.expandDeny()
		if derr == nil {
			derr = x.appFunctions()
		}
		return nil
	})
	if gate != nil {
		return gate
	}
	if err != nil {
		return &agentRefusal{code: "extension_not_allowed", msg: "the studio could not read this database's extensions, so an agent's query is not run (" + cut(err.Error(), 200) + ")"}
	}
	if bad != "" {
		return &agentRefusal{code: "extension_not_allowed", ext: bad, msg: "the database has the extension " + bad +
			", which agents may not use while it is installed: a person checks who installed it and what it can do, then adds it to db_extensions in mcp.conf"}
	}
	var ar *agentRefusal
	if errors.As(derr, &ar) {
		return derr
	}
	if derr != nil {
		return &agentRefusal{code: "scope", msg: "the studio could not read db_deny or the app's functions, so an agent's query is not run (" + cut(derr.Error(), 200) + ")"}
	}
	x.deny = map[string]bool{}
	x.denyViews = map[string]string{}
	for _, d := range ds {
		q := d.schema + "." + d.name
		x.deny[q] = true
		if d.kind == "v" {
			x.denyViews[strings.ToLower(d.name)] = q
		}
	}
	return nil
}

// appFunctions: the app's own functions into x.funcs (review S3). Agent mode refuses a call of
// any of them, in the text and in the plan: what a function does inside (a plpgsql body, an SQL
// function the planner does not inline: VOLATILE set-returning, SECURITY DEFINER, with SET, ...)
// is invisible to both halves. A function the planner inlines would show its body in the plan,
// but the text check cannot tell which: all are refused.
func (x *txn) appFunctions() error {
	code, err := x.query(2, codeSQL)
	if err != nil {
		return err
	}
	if len(code) > 0 { // (fail closed: their functions run where no name shows)
		return &agentRefusal{code: "scope", msg: "the app defines a " + str(code[0][0]) + " (" + cut(str(code[0][1]), 80) +
			") that runs one of its own functions where no function's name shows: agents' queries are refused while it exists"}
	}
	rows, err := x.query(1, funcSQL)
	if err != nil {
		return err
	}
	if len(rows) > 20000 {
		return errors.New("the app has more than 20,000 functions")
	}
	x.funcs = make(map[string]bool, len(rows))
	for _, r := range rows {
		if r[0] == nil {
			return errors.New("unexpected catalog answer")
		}
		x.funcs[sqlsplit.Ident63(str(r[0]))] = true
	}
	return nil
}

// appFunc: the first call of one of the app's functions in stmt (name followed by '(') and its
// byte offset; "" when none. A column of the same name is fine (re-review RN5). Attribute
// notation (t.f, which calls f(t)) is seen in the plan, which prints it as the call f(t.*).
func appFunc(funcs map[string]bool, stmt string) (string, int) {
	if len(funcs) == 0 {
		return "", 0
	}
	name, at := "", 0
	sqlsplit.CallAt(stmt, func(w string, i int) bool {
		if funcs[w] {
			name, at = w, i
			return false
		}
		return true
	})
	return name, at
}

const funcWhy = "a function of the app's own (what it runs inside cannot be checked; refused for agents)"

// rules: the plan walker's rules for this transaction
func (x *txn) rules() *planRules {
	if x.s.cfg.Agent == nil {
		return &planRules{}
	}
	return &planRules{agent: true, deny: x.deny, funcs: x.funcs}
}

// deniedView: the first denied view (or view on a denied relation) stmt names, and its byte
// offset; "" when none. By name, case-folded, any schema: it over-refuses, never under.
func (x *txn) deniedView(stmt string) (string, int) {
	if len(x.denyViews) == 0 {
		return "", 0
	}
	name, at := "", 0
	sqlsplit.NameAt(stmt, func(w string, i int) bool {
		if q, ok := x.denyViews[w]; ok {
			name, at = q, i
			return false
		}
		return true
	})
	return name, at
}

const denyWhy = "a table the operator denied to agents (db_deny in mcp.conf)"

// agentCode: the code of a statement's error in agent mode (the MCP's db_query codes)
func agentCode(sqlstate string, timed bool) string {
	switch {
	case sqlstate == "25006":
		return "read_only"
	case sqlstate == scopeCode:
		return "scope"
	case sqlstate == "57014" && timed:
		return "statement_timeout"
	case sqlstate == "57014":
		return "cancelled"
	case strings.HasPrefix(sqlstate, "42"), strings.HasPrefix(sqlstate, "22"):
		return "syntax"
	}
	return "sql"
}

// rate: agent mode's queries a minute (a sliding window)
type rate struct {
	mu   sync.Mutex
	when []time.Time
}

// take: true when one more query fits in the minute; else the seconds until one does
func (r *rate) take(now time.Time, per int) (bool, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	keep := r.when[:0]
	for _, t := range r.when {
		if now.Sub(t) < time.Minute {
			keep = append(keep, t)
		}
	}
	r.when = keep
	if len(r.when) >= per {
		return false, int(time.Minute-now.Sub(r.when[0]))/int(time.Second) + 1
	}
	r.when = append(r.when, now)
	return true, 0
}

// agentErr: a refusal as an API error, with the extension it names
func agentErr(w http.ResponseWriter, status int, code, msg, ext string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	bw := bufio.NewWriter(w)
	j := &jw{w: bw}
	j.obj().k("error").obj().k("code").s(code).k("message").s(msg)
	if ext != "" {
		j.k("extension").s(ext)
	}
	j.end().end()
	bw.WriteByte('\n')
	bw.Flush()
}

// policy: GET /api/policy (agent mode): the database's extensions, each with whether agents may
// use it, and db_deny as expanded now. It reports and refuses nothing (tando mcp check and
// grant db show it to a person).
func (s *Studio) policy(w http.ResponseWriter, r *http.Request) {
	var all []string
	var ds []denied
	hard := false
	err := s.roOpt(r.Context(), "", s.browseLimit(), false, func(x *txn) error {
		return x.pinned(func() error {
			hard = x.hardened() == nil
			var err error
			if all, _, err = x.extensions(); err != nil {
				return err
			}
			ds, err = x.expandDeny()
			return err
		})
	})
	if err != nil {
		s.sqlFail(w, err)
		return
	}
	ok := map[string]bool{}
	for _, e := range AllowedExtensions {
		ok[e] = true
	}
	for _, e := range s.cfg.Agent.Extensions {
		ok[e] = true
	}
	sort.Strings(all)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	bw := bufio.NewWriter(w)
	j := &jw{w: bw}
	j.obj().k("extensions").arr()
	for _, e := range all {
		j.obj().k("name").s(e).k("allowed").bool(ok[e]).end()
	}
	j.aend().k("hardened").bool(hard).k("deny").arr()
	for _, d := range ds {
		j.obj().k("schema").s(d.schema).k("name").s(d.name).k("kind").s(d.kind).end()
	}
	j.aend().end()
	bw.WriteByte('\n')
	bw.Flush()
}

// retryAfter: the header and the field of a 429
func retryAfter(w http.ResponseWriter, s int) {
	w.Header().Set("Retry-After", strconv.Itoa(s))
}
