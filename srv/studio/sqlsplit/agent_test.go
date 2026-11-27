package sqlsplit

import "testing"

// Agent mode's text half: every way of writing a refused call is refused, and the dashboard's
// studio (ReadOnly, Scope) still allows what it allowed.
func TestAgentRefusals(t *testing.T) {
	refused := []string{
		// waits and advisory locks: case, quoting, schema-qualified, comments, wrappers, CTEs
		"SELECT pg_sleep(1)",
		"select PG_SLEEP(1)",
		`SELECT "pg_sleep"(1)`,
		"SELECT public.pg_sleep(1)",
		"SELECT x . /* c */ pg_sleep_for('1 s')",
		"SELECT pg_sleep_until(now() + interval '1 s')",
		"SELECT * FROM pg_advisory_lock(42)",
		"SELECT pg_try_advisory_lock(42)",
		"SELECT pg_advisory_xact_lock_shared(1, 2)",
		"WITH a AS (SELECT pg_advisory_lock(1)) SELECT * FROM a",
		"WITH RECURSIVE r(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM r, LATERAL pg_sleep(0.1) WHERE n < 9) SELECT * FROM r",
		"SELECT (SELECT pg_sleep(1))",
		"SELECT coalesce(NULL, pg_sleep(1)::text)",
		"VALUES (pg_sleep(1))",
		"EXPLAIN ANALYZE SELECT pg_sleep(1)",
		// pg_catalog and system aliases (Scope, kept)
		"SELECT pg_catalog.pg_sleep(1)",
		`SELECT "pg_catalog"."pg_sleep"(1)`,
		"SELECT * FROM PG_CATALOG.pg_extension",
		"SELECT 1 OPERATOR(pg_catalog.+) 1",
		"SELECT * FROM information_schema.tables",
		// U& identifiers can spell any name
		`SELECT U&"pg\005fsleep"(1)`,
		// SQL as text, large objects, files
		"SELECT query_to_xml('select * from sessions', true, true, '')",
		"SELECT ts_stat('select to_tsvector(token) from sessions')",
		"SELECT lo_export(1234, '/tmp/x')",
		"SELECT lo_import('/etc/passwd')",
		"SELECT lo_get(1234)",
		"SELECT loread(lo_open(1234, 262144), 100)",
		"SELECT pg_read_file('/etc/passwd')",
		"SELECT set_config('statement_timeout', '0', true)",
		"SELECT 'sessions'::regclass",
	}
	for _, q := range refused {
		name, _, _ := AgentScope(q)
		if AgentReadOnly(q) && name == "" {
			t.Errorf("agent mode allows %q", q)
		}
	}
	notQueries := []string{"COPY sessions TO STDOUT", "COPY (SELECT 1) TO PROGRAM 'id'", "SET statement_timeout = 0",
		"RESET ALL", "SHOW work_mem", "DO $$ BEGIN PERFORM pg_sleep(1); END $$", "CALL p()", "LOCK TABLE items",
		"DECLARE c CURSOR FOR SELECT 1", "PREPARE p AS SELECT 1", "EXECUTE p", "NOTIFY x", "LISTEN x",
		"BEGIN", "COMMIT", "CREATE TEMP TABLE t (a int)", "DELETE FROM items"}
	for _, q := range notQueries {
		if AgentReadOnly(q) {
			t.Errorf("agent mode takes %q as a query", q)
		}
	}
	fine := []string{
		"SELECT count(*) FROM orders WHERE status = 'failed' AND created > now() - interval '1 day'",
		"SELECT 'pg_sleep(10)' AS text_only, sleep_minutes FROM jobs",
		"WITH t AS (SELECT id FROM items) SELECT * FROM t",
		"TABLE items",
		"VALUES (1), (2)",
		"EXPLAIN SELECT * FROM items",
		"SELECT gen_random_uuid(), similarity('a', 'b')",
		"SELECT advisory, sleep FROM settings_of_app",
	}
	for _, q := range fine {
		if name, why, _ := AgentScope(q); !AgentReadOnly(q) || name != "" {
			t.Errorf("agent mode refuses %q (%s %s)", q, name, why)
		}
	}
	// the dashboard's studio is unchanged: sleeps and advisory locks are everyday tools there
	for _, q := range []string{"SELECT pg_sleep(1)", "SELECT pg_advisory_lock(1)", "SHOW work_mem", "SET statement_timeout = 0"} {
		if name, _, _ := Scope(q); !ReadOnly(q) || name != "" {
			t.Errorf("the dashboard's studio now refuses %q", q)
		}
	}
}
