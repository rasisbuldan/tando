package studio

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"tando/srv/studio/pgwire"
)

// TestLiveAgent: agent mode against a real PostgreSQL. PGWIRE_LIVE="addr role database" (+
// PGWIRE_LIVE_PW) is the app's role, which must not be a superuser; PGWIRE_LIVE_SU="addr user
// database" (+ PGWIRE_LIVE_SU_PW) a superuser on the same database, which seeds the bypass
// fixtures and installs extensions (contrib: dblink, postgres_fdw, tablefunc). Skipped without
// them. A refusal must come with its code; "ran" means the server would have run it.
func TestLiveAgent(t *testing.T) {
	app, su := strings.Fields(os.Getenv("PGWIRE_LIVE")), strings.Fields(os.Getenv("PGWIRE_LIVE_SU"))
	if len(app) != 3 || len(su) != 3 {
		t.Skip("PGWIRE_LIVE and PGWIRE_LIVE_SU not set")
	}
	ctx := context.Background()
	adm, err := pgwire.Connect(ctx, pgwire.Config{Addr: su[0], User: su[1], Database: su[2], Password: os.Getenv("PGWIRE_LIVE_SU_PW")})
	if err != nil {
		t.Fatal(err)
	}
	defer adm.Close()
	role := app[1]
	sql := func(q string) {
		t.Helper()
		if err := adm.Simple(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	sql(`DROP EXTENSION IF EXISTS dblink CASCADE; DROP EXTENSION IF EXISTS postgres_fdw CASCADE; DROP EXTENSION IF EXISTS tablefunc CASCADE;
	DROP MATERIALIZED VIEW IF EXISTS keys_mv; DROP VIEW IF EXISTS session_v, session_v2; DROP TABLE IF EXISTS sessions, items_a, api_keys CASCADE;
	DROP FUNCTION IF EXISTS nap(float8), nap_pl(float8), lock_it(), read_keys();
	CREATE TABLE items_a (id int PRIMARY KEY, v text); INSERT INTO items_a SELECT i, 'v' || i FROM generate_series(1, 20) i;
	CREATE TABLE sessions (id int, token text, at date) PARTITION BY RANGE (at);
	CREATE TABLE sessions_2026_10 PARTITION OF sessions FOR VALUES FROM ('2026-10-01') TO ('2026-11-01');
	CREATE TABLE sessions_2026_11 PARTITION OF sessions FOR VALUES FROM ('2026-11-01') TO ('2026-12-01');
	INSERT INTO sessions VALUES (1, 'tok-canary-1', '2026-10-05'), (2, 'tok-canary-2', '2026-11-05');
	CREATE TABLE api_keys (k text); INSERT INTO api_keys VALUES ('key-canary');
	CREATE VIEW session_v AS SELECT token FROM sessions; CREATE VIEW session_v2 AS SELECT * FROM session_v;
	CREATE MATERIALIZED VIEW keys_mv AS SELECT k FROM api_keys;
	CREATE FUNCTION nap(s float8) RETURNS void LANGUAGE sql AS 'SELECT pg_sleep(s)';
	CREATE FUNCTION nap_pl(s float8) RETURNS void LANGUAGE plpgsql AS 'BEGIN PERFORM pg_sleep(s); END';
	CREATE FUNCTION read_keys() RETURNS SETOF text LANGUAGE plpgsql AS 'BEGIN RETURN QUERY SELECT k FROM api_keys; END';
	DO $$ DECLARE r text; BEGIN FOR r IN SELECT format('%I', c.relname) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
	  WHERE n.nspname = 'public' AND c.relkind IN ('r','p','v','m') LOOP EXECUTE 'ALTER TABLE ' || r || ' OWNER TO ` + role + `'; END LOOP; END $$;`)
	newS := func(p *Policy) *Studio {
		s, err := New(ctx, Config{App: "x", Host: "h", Admin: "a", Role: role, Database: app[2], Password: os.Getenv("PGWIRE_LIVE_PW"),
			Port: port, Idle: time.Hour, StmtLimit: 3 * time.Second, PGAddr: app[0], Out: io.Discard, Log: io.Discard, Agent: p,
			Overcommit: "2"}) // (a database in a container: the host gate is TestAgentHardenedGate's)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	run := func(s *Studio, q string) (int, string, string) { // status, code ("" ran), body
		s.arate = rate{} // (the minute's cap is tested elsewhere)
		b, _ := json.Marshal(map[string]any{"id": "q", "sql": q})
		w := do(s, call{path: "/api/query", body: string(b)})
		var r aresp
		json.Unmarshal(w.Body.Bytes(), &r)
		if r.Error == nil {
			return w.Code, "", w.Body.String()
		}
		return w.Code, r.Error.Code, w.Body.String()
	}
	s := newS(&Policy{Deny: []string{"public.sessions", "api_keys"}})
	want := map[string]string{
		// read-only
		"DELETE FROM items_a": "read_only",
		"WITH d AS (DELETE FROM items_a RETURNING *) SELECT * FROM d": "scope", // (a write: refused before it runs)
		"COPY items_a TO STDOUT":           "read_only",
		"COPY (SELECT 1) TO PROGRAM 'id'":  "read_only",
		"SET statement_timeout = 0":        "read_only",
		"SELECT * FROM items_a FOR UPDATE": "scope",
		"SELECT * FROM items_a FOR SHARE":  "scope",
		// sleeps and advisory locks: direct, qualified, quoted, wrapped, in a CTE
		"SELECT pg_sleep(0.01)":                                  "scope",
		"SELECT pg_catalog.pg_sleep(0.01)":                       "scope",
		`SELECT "pg_sleep"(0.01)`:                                "scope",
		`SELECT U&"pg\005fsleep"(0.01)`:                          "read_only",
		"SELECT * FROM pg_advisory_lock(42)":                     "scope",
		"SELECT pg_try_advisory_xact_lock(42)":                   "scope",
		"WITH a AS (SELECT pg_advisory_lock(1)) SELECT * FROM a": "scope",
		"SELECT nap(0.01)":                                       "scope", // an SQL wrapper is inlined: the plan shows pg_sleep
		"SELECT nap(id::float8 / 1000) FROM items_a":             "scope",
		// db_deny: the parent, a partition, a view, a view on a view, a matview, a CTE, a subquery
		"SELECT token FROM sessions":                                      "scope",
		"SELECT token FROM sessions_2026_11":                              "scope",
		"SELECT token FROM ONLY sessions_2026_10":                         "scope",
		"SELECT * FROM session_v":                                         "scope",
		"SELECT * FROM public.session_v2":                                 "scope",
		"SELECT * FROM keys_mv":                                           "scope",
		"SELECT * FROM API_KEYS":                                          "scope",
		"WITH s AS MATERIALIZED (SELECT * FROM sessions) SELECT * FROM s": "scope",
		"SELECT (SELECT k FROM api_keys LIMIT 1)":                         "scope",
		"SELECT * FROM items_a WHERE v IN (SELECT token FROM sessions)":   "scope",
		"TABLE sessions":                                                  "scope",
		// SQL as text, catalogs, large objects, files
		"SELECT query_to_xml('select * from api_keys', true, true, '')": "read_only",
		"SELECT ts_stat('select to_tsvector(k) from api_keys')":         "read_only",
		"SELECT table_to_xml('api_keys', true, true, '')":               "scope",
		"SELECT * FROM pg_catalog.pg_extension":                         "scope",
		"SELECT lo_import('/etc/passwd')":                               "scope",
		"SELECT lo_export(1, '/tmp/x')":                                 "scope",
		"SELECT lo_get(1)":                                              "scope",
		"SELECT pg_read_file('/etc/passwd')":                            "scope",
		// dblink absent: the function does not exist
		"SELECT dblink('dbname=postgres', 'select 1')": "syntax",
		// everyday reads
		"SELECT count(*) FROM items_a":         "",
		"SELECT gen_random_uuid() IS NOT NULL": "",
		"EXPLAIN SELECT * FROM items_a":        "",
	}
	for q, w := range want {
		if st, got, body := run(s, q); got != w {
			t.Errorf("%q: %d %q, want %q: %s", q, st, got, w, body)
		}
	}
	// review S3: the app's own functions (plpgsql, a set-returning SQL one the planner keeps) are refused
	for _, q := range []string{"SELECT nap_pl(0.01)", "SELECT * FROM read_keys()", "SELECT 1 LIMIT length(read_keys()::text)"} {
		if _, got, body := run(s, q); got != "scope" {
			t.Errorf("app function %q: %s", q, body)
		}
	}
	// re-review RN3: an app function made an extension's member is still the app's
	// (as the app would have it: its own function; a superuser's member of an extension is an extension's)
	sql(`CREATE EXTENSION IF NOT EXISTS hstore; ALTER FUNCTION nap_pl(float8) OWNER TO ` + role + `; ALTER EXTENSION hstore ADD FUNCTION nap_pl(float8)`)
	if _, got, body := run(s, "SELECT nap_pl(0.01)"); got != "scope" {
		t.Errorf("a member by ALTER EXTENSION: %s", body)
	}
	sql(`ALTER EXTENSION hstore DROP FUNCTION nap_pl(float8); DROP EXTENSION hstore`)
	// re-review RS4: an operator, a cast or a domain check running an app function refuses every query
	for _, c := range [][2]string{
		{`CREATE FUNCTION app_add(int, int) RETURNS int LANGUAGE plpgsql AS 'BEGIN PERFORM pg_sleep(0.01); RETURN $1 + $2; END';
		  CREATE OPERATOR ### (LEFTARG = int, RIGHTARG = int, FUNCTION = app_add)`, `DROP OPERATOR ### (int, int); DROP FUNCTION app_add(int, int)`},
		{`CREATE DOMAIN app_dom AS text; CREATE FUNCTION app_cast(text) RETURNS app_dom LANGUAGE sql AS 'SELECT $1::app_dom';
		  CREATE TYPE app_t AS (v text); CREATE FUNCTION app_tcast(text) RETURNS app_t LANGUAGE sql AS 'SELECT ROW($1)::app_t';
		  CREATE CAST (text AS app_t) WITH FUNCTION app_tcast(text)`, `DROP CAST (text AS app_t); DROP FUNCTION app_tcast(text); DROP TYPE app_t; DROP FUNCTION app_cast(text); DROP DOMAIN app_dom`},
		{`CREATE FUNCTION app_ok(text) RETURNS bool LANGUAGE sql AS 'SELECT true'; CREATE DOMAIN app_d2 AS text CHECK (app_ok(VALUE))`,
			`DROP DOMAIN app_d2; DROP FUNCTION app_ok(text)`},
	} {
		sql(c[0])
		if _, got, body := run(s, "SELECT 1"); got != "scope" {
			t.Errorf("app code %.40q: %s", c[0], body)
		}
		sql(c[1])
	}
	// a timeout
	if _, got, body := run(s, "SELECT count(*) FROM generate_series(1, 1000000) a, generate_series(1, 1000000) b"); got != "statement_timeout" {
		t.Errorf("timeout: %s", body)
	}
	// a partition made mid-session is denied at once (the expansion runs per request)
	sql(`CREATE TABLE sessions_2026_12 PARTITION OF sessions FOR VALUES FROM ('2026-12-01') TO ('2027-01-01'); ALTER TABLE sessions_2026_12 OWNER TO ` + role)
	if _, got, body := run(s, "SELECT * FROM sessions_2026_12"); got != "scope" {
		t.Errorf("new partition: %s", body)
	}
	// review S6: an overload planted in public must not empty db_deny (the guard queries are qualified)
	sql(`CREATE FUNCTION public.lower(name) RETURNS text LANGUAGE sql IMMUTABLE AS $$SELECT 'x'$$;
	ALTER FUNCTION public.lower(name) OWNER TO ` + role)
	if _, got, body := run(s, "SELECT token FROM sessions_2026_10"); got != "scope" {
		t.Errorf("planted lower(name): %s", body)
	}
	sql("DROP FUNCTION public.lower(name)")
	// review S8: pgcrypto is not on the allow-list (crypt with gen_salt('bf', 31) runs past the clock)
	sql("CREATE EXTENSION IF NOT EXISTS pgcrypto")
	if _, got, body := run(s, "SELECT 1"); got != "extension_not_allowed" {
		t.Errorf("pgcrypto: %s", body)
	}
	sql("DROP EXTENSION pgcrypto")
	// dblink present: every query refused, naming it; allowed by db_extensions, it still runs
	// only through its functions, and a Foreign Scan stays refused
	sql("CREATE EXTENSION dblink")
	if st, got, body := run(s, "SELECT 1"); st != 403 || got != "extension_not_allowed" || !strings.Contains(body, `"extension":"dblink"`) {
		t.Errorf("dblink present: %s", body)
	}
	sql("DROP EXTENSION dblink; CREATE EXTENSION tablefunc")
	if _, got, body := run(s, "SELECT * FROM crosstab('select 1, 2, 3') AS t(a int, b int)"); got != "extension_not_allowed" {
		t.Errorf("tablefunc: %s", body)
	}
	sql(`DROP EXTENSION tablefunc; CREATE EXTENSION postgres_fdw;
	CREATE SERVER loop FOREIGN DATA WRAPPER postgres_fdw OPTIONS (dbname '` + su[2] + `');
	CREATE USER MAPPING FOR ` + role + ` SERVER loop OPTIONS (user '` + role + `', password 'x');
	CREATE FOREIGN TABLE remote_items (id int, v text) SERVER loop OPTIONS (table_name 'items_a');
	ALTER FOREIGN TABLE remote_items OWNER TO ` + role)
	f := newS(&Policy{Extensions: []string{"postgres_fdw"}})
	if _, got, body := run(f, "SELECT * FROM remote_items"); got != "scope" || !strings.Contains(body, "foreign") {
		t.Errorf("foreign scan: %s", body)
	}
	if _, got, body := run(f, "SELECT count(*) FROM items_a"); got != "" {
		t.Errorf("an allowed extension: %s", body)
	}
	// the dashboard's studio on the same database: unchanged (no gate, sleeps run)
	d := newS(nil)
	if _, got, body := run(d, "SELECT pg_sleep(0.01)"); got != "" {
		t.Errorf("dashboard: %s", body)
	}
	sql("DROP EXTENSION postgres_fdw CASCADE")
}
