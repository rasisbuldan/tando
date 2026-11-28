package sqlsplit

import (
	"strings"
	"testing"
	"unicode/utf8"
)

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

// Review S2, B1 (defence in depth), NIT 2 and 4: EXPLAIN only of a query, no INTO, no SETTINGS;
// value amplifiers and big literal series; server facts; names cut at 63 bytes.
func TestAgentReview(t *testing.T) {
	refused := []string{
		"EXPLAIN ANALYZE CREATE TABLE t2 AS SELECT * FROM items",
		"EXPLAIN (ANALYZE) INSERT INTO items VALUES (99, 'x')",
		"EXPLAIN DELETE FROM items",
		"EXPLAIN (SETTINGS) SELECT 1",
		"EXPLAIN (ANALYZE, SETTINGS true) SELECT 1",
		"SELECT * INTO t3 FROM items",
		`SELECT * "INTO" t3 FROM items`,
		"SELECT repeat('x', 1000000000) a, repeat('x', 1000000000) b",
		`SELECT "repeat" ('x', 10)`,
		"SELECT lpad('', 1000000000, 'x')",
		"SELECT rpad('', 1000000000)",
		"SELECT array_to_string(array_fill('x'::text, ARRAY[1000000000]), '')",
		"SELECT length(string_agg(md5(i::text), '')) FROM generate_series(1, 30000000) i",
		"SELECT * FROM generate_series(1, 3e7::int)",
		"SELECT * FROM generate_series('1'::bigint, '30000000000'::bigint)",
		"SELECT * FROM pg_catalog.generate_series(-5000000, 0)",
		"SELECT * FROM generate_series(1, 2000000, 1)",
		"SELECT version()",
		"SELECT inet_server_addr(), inet_server_port()",
		"SELECT uuid_generate_v1()",
	}
	for _, q := range refused {
		name, _, _ := AgentScope(q)
		if AgentReadOnly(q) && name == "" {
			t.Errorf("agent mode allows %q", q)
		}
	}
	fine := []string{
		"EXPLAIN SELECT * FROM items",
		"EXPLAIN (ANALYZE, BUFFERS) WITH x AS (SELECT 1) SELECT * FROM x",
		"SELECT version, applied_at FROM schema_migrations ORDER BY version DESC",
		"SELECT * FROM generate_series(1, 1000)",
		"SELECT * FROM generate_series(1, 2000000, 2)",
		"SELECT * FROM generate_series('2026-01-01'::date, '2026-12-31'::date, '1 day')",
		"SELECT * FROM generate_series(1, (SELECT max(id) FROM items))",
		"SELECT 'repeat(1)' AS s",
	}
	for _, q := range fine {
		if name, why, _ := AgentScope(q); !AgentReadOnly(q) || name != "" {
			t.Errorf("agent mode refuses %q (%s %s)", q, name, why)
		}
	}
	long := strings.Repeat("v", 63)
	var got []string
	NameAt("SELECT * FROM "+long+"zzz, é"+strings.Repeat("é", 40), func(w string, _ int) bool { got = append(got, w); return true })
	if len(got) != 4 || got[2] != long || len(got[3]) > 63 || !utf8.ValidString(got[3]) {
		t.Errorf("63-byte names: %q", got)
	}
}

// Re-review RB1: padding and growth in one C loop (no look at a cancel) are refused; ordinary uses pass
func TestAgentGrowth(t *testing.T) {
	refused := []string{
		"SELECT format('%1000000000s', 'x')",
		"SELECT format('%-2000s|', 'x')",
		"SELECT format('%1$*2$s', 'x', 1000000000)",
		"SELECT format('%*s', 1000000000, 'x')",
		"SELECT format(f, 'x') FROM t",
		"SELECT format('%1000000000s'::text, 'x'::text)", // (as a plan prints it)
		"SELECT replace(s, 'x', md5('a')) FROM t",
		"SELECT replace(s, 'x', 'abcdefgh') FROM t",
		"SELECT regexp_replace(s, '.', 'abc', 'g') FROM t",
		"SELECT regexp_replace(s, '(.)', '\\1\\1\\1\\1', 'g') FROM t",
		"SELECT to_char(1, p) FROM t",
		"SELECT to_char(1, '" + strings.Repeat("9", 201) + "')",
	}
	for _, q := range refused {
		if name, _, _ := AgentScope(q); name == "" {
			t.Errorf("allowed %q", q)
		}
	}
	fine := []string{
		"SELECT format('%s has %s rows', name, n) FROM t",
		"SELECT format('%-10s|%5s', a, b) FROM t",
		"SELECT format('100%%') ",
		"SELECT replace(email, '@example.com', '') FROM users",
		"SELECT replace(s, 'a', 'bc') FROM t",
		"SELECT replace(s, 'colour', 'color') FROM t",
		"SELECT regexp_replace(s, '\\s+', ' ', 'g') FROM t",
		"SELECT to_char(created, 'YYYY-MM-DD HH24:MI') FROM t",
		"SELECT to_char(n, 'FM999,999.00'::text) FROM t",
	}
	for _, q := range fine {
		if name, why, _ := AgentScope(q); name != "" {
			t.Errorf("refused %q: %s", q, why)
		}
	}
}

// Re-review 2 NITs: an E'...' format is not a plain literal; char(n) and bit(n) over 10,000 pad
func TestAgentEscapesAndPadding(t *testing.T) {
	for _, q := range []string{
		`SELECT 1 LIMIT length(format(E'\x251000000000s', 'x'))`,
		`SELECT format(E'%s', 'x')`,
		"SELECT 'x'::char(10485760)",
		"SELECT CAST('x' AS character(20000))",
		"SELECT 'x'::bpchar(99999)",
		"SELECT B'1'::bit(10485760)",
	} {
		if name, _, _ := AgentScope(q); name == "" {
			t.Errorf("allowed %q", q)
		}
	}
	for _, q := range []string{"SELECT 'x'::char(10)", "SELECT code::character(3) FROM t", "SELECT 'x'::varchar(10485760)",
		"SELECT char_length(name) FROM t", "SELECT format('%s', 'x')"} {
		if name, why, _ := AgentScope(q); name != "" {
			t.Errorf("refused %q: %s", q, why)
		}
	}
}
