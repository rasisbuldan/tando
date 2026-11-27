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
//     tables. Not covered (documented): the app's own non-SQL functions that read a denied
//     table, and tables copied from one. It narrows what a well-meaning agent reads; it is not
//     a boundary.
//  3. in the plan: Foreign Scan, LockRows and ModifyTable nodes, and the names of
//     sqlsplit.AgentName (pg_sleep*, pg_advisory*, SQL-text functions) in every expression;
//     in the text: the same names, and only SELECT / WITH / VALUES / TABLE / EXPLAIN.
//
// Tighter caps: one statement of at most 16 KB, 50 rows by default and 200 at most, 16,000
// bytes a cell (4,000 characters), 1 MB a response, 20 notices, 10 queries a minute, no table
// browsing (/api/rows), one app per session. Fails closed: whatever cannot be checked is refused.

import (
	"bufio"
	"errors"
	"net/http"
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
	AgentMaxNames    = 64    // entries in db_extensions and in db_deny
	AgentMaxDenied   = 10000 // relations db_deny may expand to (more: refused)
)

// AllowedExtensions: extensions without a function that reaches the network or the file system
// or runs SQL given as text (SPEC 7.3). Anything else needs the operator's db_extensions.
var AllowedExtensions = []string{"plpgsql", "pgcrypto", "uuid-ossp", "citext", "pg_trgm", "btree_gin",
	"btree_gist", "unaccent", "hstore", "ltree", "vector", "pg_stat_statements"}

// Policy: an agent session's settings, from the operator's mcp.conf (db_extensions, db_deny)
type Policy struct {
	Extensions []string // added to AllowedExtensions
	Deny       []string // schema.name, or a bare name (any schema)
}

var (
	extRe  = regexp.MustCompile(`^[a-z0-9_-]{1,63}$`)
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

const (
	extSQL = `SELECT extname::text FROM pg_catalog.pg_extension ORDER BY 1`
	// denySQL: the db_deny entries ($1 schema.name, $2 bare names; lowercased, as the match is)
	// with their partitions and inheritance children and the views and materialised views on
	// any of them, recursively (UNION: each relation once, so it ends)
	denySQL = `WITH RECURSIVE d(oid) AS (
  SELECT c.oid FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  WHERE lower(n.nspname) || '.' || lower(c.relname) = ANY ($1::text[]) OR lower(c.relname) = ANY ($2::text[])
UNION
  SELECT k.oid FROM d CROSS JOIN LATERAL (
    SELECT i.inhrelid AS oid FROM pg_catalog.pg_inherits i WHERE i.inhparent = d.oid
    UNION ALL
    SELECT r.ev_class FROM pg_catalog.pg_depend dp JOIN pg_catalog.pg_rewrite r ON r.oid = dp.objid
    WHERE dp.classid = 'pg_catalog.pg_rewrite'::pg_catalog.regclass
      AND dp.refclassid = 'pg_catalog.pg_class'::pg_catalog.regclass
      AND dp.refobjid = d.oid AND r.ev_class <> d.oid) k
)
SELECT n.nspname::text, c.relname::text, c.relkind::text
FROM d JOIN pg_catalog.pg_class c ON c.oid = d.oid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
ORDER BY 1, 2 LIMIT 10001`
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

// pgArray: a text[] literal of names that denyRe or extRe allowed (no quote, comma or brace)
func pgArray(l []string) string {
	return "{" + strings.Join(l, ",") + "}"
}

// agentPrelude: the extension gate and db_deny, before anything of the request runs. A
// refusal or an error refuses the request (the caller rolls the transaction back).
func (x *txn) agentPrelude() error {
	_, bad, err := x.extensions()
	if err != nil {
		return &agentRefusal{code: "extension_not_allowed", msg: "the studio could not read this database's extensions, so an agent's query is not run (" + cut(err.Error(), 200) + ")"}
	}
	if bad != "" {
		return &agentRefusal{code: "extension_not_allowed", ext: bad, msg: "the database has the extension " + bad +
			", which agents may not use while it is installed: a person checks who installed it and what it can do, then adds it to db_extensions in mcp.conf"}
	}
	ds, err := x.expandDeny()
	if err != nil {
		return &agentRefusal{code: "scope", msg: "the studio could not expand db_deny, so an agent's query is not run (" + cut(err.Error(), 200) + ")"}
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

// rules: the plan walker's rules for this transaction
func (x *txn) rules() *planRules {
	if x.s.cfg.Agent == nil {
		return &planRules{}
	}
	return &planRules{agent: true, deny: x.deny}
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
	err := s.roOpt(r.Context(), "", s.browseLimit(), false, func(x *txn) error {
		var err error
		if all, _, err = x.extensions(); err != nil {
			return err
		}
		ds, err = x.expandDeny()
		return err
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
	j.aend().k("deny").arr()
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
