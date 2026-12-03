package mcp

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// a fake studio front (agent mode) and a stub `tando db studio --json` that prints its link and
// mints further codes on `mint <app>`

type fakeStudio struct {
	mu         sync.Mutex
	sessions   []map[string]any
	tokens     map[string]bool
	reply      func(path string, body map[string]any) (int, string, map[string]string) // status, JSON, headers
	paths      []string
	sessionApp string // (a studio that answers another app)
}

func (f *fakeStudio) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(b, &body)
	f.mu.Lock()
	f.paths = append(f.paths, r.URL.Path)
	if r.URL.Path == "/api/session" {
		f.sessions = append(f.sessions, body)
		tok := fmt.Sprintf("tok%d", len(f.sessions))
		f.tokens[tok] = true
		app := "shop" // the code names its app, as the studio binds them (code-<app>-<n>)
		if c, _ := body["code"].(string); strings.HasPrefix(c, "code-") {
			app = strings.Split(c, "-")[1]
		}
		if f.sessionApp != "" {
			app = f.sessionApp
		}
		f.mu.Unlock()
		fmt.Fprintf(w, `{"token":%q,"app":%q,"mode":"agent"}`, tok, app)
		return
	}
	ok := f.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	f.mu.Unlock()
	if !ok {
		w.WriteHeader(401)
		fmt.Fprint(w, `{"error":{"code":"auth","message":"ended"}}`)
		return
	}
	st, js, hdr := f.reply(r.URL.Path+"?"+r.URL.RawQuery, body)
	for k, v := range hdr {
		w.Header().Set(k, v)
	}
	w.WriteHeader(st)
	fmt.Fprint(w, js)
}

func newDBEnv(t *testing.T, conf string) (*tenv, *fakeStudio) {
	e := newEnv(t, conf)
	fs := &fakeStudio{tokens: map[string]bool{}, reply: func(string, map[string]any) (int, string, map[string]string) {
		return 200, `{"results":[]}`, nil
	}}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: fs}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	port := ln.Addr().(*net.TCPAddr).Port
	stub := filepath.Join(t.TempDir(), "tando")
	script := fmt.Sprintf("#!/bin/sh\necho \"$*\" >> %s.argv\nn=1\nsleep ${STUB_FIRST:-0}\necho \"{\\\"url\\\":\\\"http://127.0.0.1:%d/#c=code-$3-00001&app=$3\\\"}\"\n"+
		"while read -r verb app; do n=$((n+1)); [ -f %s.cross ] && echo \"{\\\"url\\\":\\\"http://127.0.0.1:%d/#c=code-shop-x000$n&app=shop\\\"}\"; "+
		"echo \"{\\\"url\\\":\\\"http://127.0.0.1:%d/#c=code-$app-0000$n&app=$app\\\"}\"; done\n", stub, port, stub, port, port)
	if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e.s.o.Tando = stub
	t.Cleanup(e.s.closeForwards)
	return e, fs
}

const dbConf = "host.web-1 = status\napp.web-1/shop = logs, db\napp.web-1/shop.db_deny = public.sessions\napp.web-1/shop.db_extensions = pg_partman\n"

func TestDBQuery(t *testing.T) {
	e, fs := newDBEnv(t, dbConf)
	fs.reply = func(path string, body map[string]any) (int, string, map[string]string) {
		return 200, `{"id":"q","results":[{"stmt":0,"columns":[{"name":"id","oid":23,"type":"int4"},{"name":"api_token","oid":25},` +
			`{"name":"note","oid":25}],"rows":[["1","abc123","postgres://u:hunter2@db/x"],["2",null,"` + strings.Repeat("x", 500) + `"]],` +
			`"command":"SELECT 2","truncated":false}],"notices":[{"severity":"NOTICE","message":"hi"}],"types":{"25":"text"},"ms":12,"tx":"read_only"}`, nil
	}
	env, raw, isErr := e.call("db_query", map[string]any{"app": "shop", "sql": "SELECT id, api_token, note FROM orders", "cell_chars": 50})
	if isErr {
		t.Fatalf("%s", raw)
	}
	s := string(raw)
	for _, bad := range []string{"abc123", "hunter2", strings.Repeat("x", 60)} {
		if strings.Contains(s, bad) {
			t.Errorf("%q in the result", bad)
		}
	}
	d := env["data"].(map[string]any)
	if d["row_count"] != float64(2) || env["untrusted"] != true || !strings.Contains(s, "[masked:column]") ||
		d["untrusted_columns"].([]any)[1].(map[string]any)["type"] != "text" {
		t.Fatalf("%s", raw)
	}
	tool := e.s.byName["db_query"]
	if errs := validate(schemaJSON(outputSchema(tool.Data)), env, "$"); len(errs) > 0 {
		t.Fatal(errs)
	}
	// the session: mode agent, the app's db_extensions and db_deny
	sess := fs.sessions[0]
	if sess["mode"] != "agent" || fmt.Sprint(sess["db_deny"]) != "[public.sessions]" || fmt.Sprint(sess["db_extensions"]) != "[pg_partman]" || sess["code"] != "code-shop-00001" {
		t.Fatalf("session: %v", sess)
	}
	// the SQL is in the audit log, never in argv
	if b, _ := os.ReadFile(filepath.Join(e.dir, "mcp-audit.log")); !strings.Contains(string(b), "FROM orders") {
		t.Fatal("no SQL in the audit log")
	}
	if b, _ := os.ReadFile(e.s.o.Tando + ".argv"); strings.Contains(string(b), "SELECT") || !strings.Contains(string(b), "db studio shop -H web-1 --json") {
		t.Fatalf("argv: %s", b)
	}
}

func TestDBErrors(t *testing.T) {
	cases := []struct {
		status int
		body   string
		hdr    map[string]string
		code   string
	}{
		{403, `{"error":{"code":"host_not_hardened","message":"neither"}}`, nil, "host_not_hardened"},
		{403, `{"error":{"code":"extension_not_allowed","message":"has dblink","extension":"dblink"}}`, nil, "extension_not_allowed"},
		{403, `{"error":{"code":"scope","message":"another app"}}`, nil, "scope"},
		{409, `{"error":{"code":"busy","message":"still running"}}`, nil, ecBusy},
		{429, `{"error":{"code":"rate_limited","message":"10 a minute"}}`, map[string]string{"Retry-After": "17"}, ecRateLimited},
		{200, `{"results":[],"error":{"stmt":0,"sqlstate":"25006","message":"read-only","code":"read_only"}}`, nil, "read_only"},
		{200, `{"results":[],"error":{"stmt":0,"sqlstate":"57014","message":"canceling","code":"statement_timeout"}}`, nil, "statement_timeout"},
		{200, `{"results":[],"error":{"stmt":0,"sqlstate":"42601","message":"syntax error at or near \"SELEC\"","position":1,"code":"syntax"}}`, nil, "syntax"},
		{200, `{"results":[],"error":{"stmt":0,"sqlstate":"53200","message":"out of memory","code":"sql"}}`, nil, "sql"},
		{404, `{"error":{"code":"no_app","message":"no app shop with a database"}}`, nil, ecNoDatabase},
	}
	for _, tc := range cases {
		e, fs := newDBEnv(t, dbConf)
		fs.reply = func(string, map[string]any) (int, string, map[string]string) { return tc.status, tc.body, tc.hdr }
		env, raw, isErr := e.call("db_query", map[string]any{"app": "shop", "sql": "SELECT 1"})
		if !isErr || errCode(env) != tc.code {
			t.Errorf("%s: %s", tc.code, raw)
			continue
		}
		er := env["error"].(map[string]any)
		switch tc.code {
		case "extension_not_allowed":
			if er["extension"] != "dblink" || !strings.Contains(fmt.Sprint(er["next"]), "db_extensions") {
				t.Errorf("%v", er)
			}
		case ecRateLimited:
			if er["retry_after_s"] != float64(17) {
				t.Errorf("%v", er)
			}
		case "syntax":
			if !strings.Contains(fmt.Sprint(er["untrusted_detail"]), "at character 1") {
				t.Errorf("%v", er)
			}
		case "host_not_hardened":
			if !strings.Contains(fmt.Sprint(er["next"]), "tando host setup web-1") {
				t.Errorf("%v", er)
			}
		}
	}
}

// a session that ended is opened again, once; the MCP's own limit; previews have no database;
// tools/list shows the db tools with the db grant only
func TestDBSessionAndLimits(t *testing.T) {
	e, fs := newDBEnv(t, dbConf)
	e.call("db_query", map[string]any{"app": "shop", "sql": "SELECT 1"})
	fs.mu.Lock()
	fs.tokens = map[string]bool{} // the studio restarted: every token is gone
	fs.mu.Unlock()
	env, raw, _ := e.call("db_query", map[string]any{"app": "shop", "sql": "SELECT 1"})
	if errCode(env) != "" || len(fs.sessions) != 2 || fs.sessions[1]["code"] != "code-shop-00002" {
		t.Fatalf("a new session after the old one ended: %s (%d sessions)", raw, len(fs.sessions))
	}
	for i := 0; i < 8; i++ {
		e.call("db_schema", map[string]any{"app": "shop"})
	}
	if env, _, _ := e.call("db_query", map[string]any{"app": "shop", "sql": "SELECT 1"}); errCode(env) != ecRateLimited {
		t.Fatalf("the 11th database request in a minute: %v", env)
	}
	if env, _, _ := e.call("db_query", map[string]any{"app": "shop", "sql": "SELECT 1", "preview": "x"}); errCode(env) != ecNoDatabase {
		t.Fatalf("a preview: %v", env)
	}
	for _, sql := range []string{"", strings.Repeat("x", 16<<10+1)} {
		if env, _, _ := e.call("db_query", map[string]any{"app": "shop", "sql": sql}); errCode(env) != ecInvalidArg {
			t.Fatalf("sql %d bytes: %v", len(sql), env)
		}
	}
	if got := toolNames(newEnv(t, confOne).s.listTools()); contains(got, "db_query") {
		t.Fatal("db_query without the db grant")
	}
	if got := toolNames(e.s.listTools()); !contains(got, "db_query") || !contains(got, "db_schema") {
		t.Fatal("db tools with the db grant")
	}
}

func TestDBSchema(t *testing.T) {
	e, fs := newDBEnv(t, dbConf)
	fs.reply = func(path string, _ map[string]any) (int, string, map[string]string) {
		if strings.HasPrefix(path, "/api/tables") {
			return 200, `{"more":false,"tables":[{"schema":"public","name":"orders","kind":"table","est":1200,"bytes":81920},{"schema":"public","name":"items_v","kind":"view","est":0,"bytes":0}]}`, nil
		}
		return 200, `{"schema":"public","name":"orders","columns":[{"name":"id","type":"bigint","nullable":false,"default":"nextval('orders_id_seq')"},{"name":"note","type":"text","nullable":true}],"indexes":[{"name":"orders_pkey","def":"CREATE UNIQUE INDEX orders_pkey ON public.orders USING btree (id)","primary":true}]}`, nil
	}
	env, raw, _ := e.call("db_schema", map[string]any{"app": "shop"})
	if len(env["data"].(map[string]any)["untrusted_tables"].([]any)) != 2 {
		t.Fatalf("%s", raw)
	}
	env, raw, _ = e.call("db_schema", map[string]any{"app": "shop", "table": "public.orders"})
	d := env["data"].(map[string]any)
	if len(d["untrusted_columns"].([]any)) != 2 || len(d["untrusted_indexes"].([]any)) != 1 {
		t.Fatalf("%s", raw)
	}
	if !contains(fs.paths, "/api/table") {
		t.Fatalf("%v", fs.paths)
	}
	tool := e.s.byName["db_schema"]
	if errs := validate(schemaJSON(outputSchema(tool.Data)), env, "$"); len(errs) > 0 {
		t.Fatal(errs)
	}
}

// grant db and check print the studio's policy: the extensions, hardened, db_deny as expanded
func TestDBPolicyAdmin(t *testing.T) {
	e, fs := newDBEnv(t, dbConf)
	fs.reply = func(path string, _ map[string]any) (int, string, map[string]string) {
		return 200, `{"extensions":[{"name":"plpgsql","allowed":true},{"name":"dblink","allowed":false}],"hardened":false,` +
			`"deny":[{"schema":"public","name":"sessions","kind":"table"},{"schema":"public","name":"sessions_2026","kind":"partition"}]}`, nil
	}
	var out strings.Builder
	adm := &Admin{PolicyDir: e.dir, Run: e.f, Out: &out, Tando: e.s.o.Tando}
	adm.Check()
	s := out.String()
	for _, want := range []string{"extensions agents may use: plpgsql", "dblink", "not hardened", "public.sessions_2026 (partition)"} {
		if !strings.Contains(s, want) {
			t.Fatalf("check lacks %q:\n%s", want, s)
		}
	}
	if fs.sessions[0]["mode"] != "agent" || !contains(fs.paths, "/api/policy") {
		t.Fatalf("%v %v", fs.sessions, fs.paths)
	}
}

// review P4-S0: a session is the app's it is used for: concurrent first calls of two apps, a link
// minted for another app, a studio answering another app
func TestP4S0AppBound(t *testing.T) {
	conf := dbConf + "app.web-1/blog = logs, db\napp.web-1/blog.db_deny = public.secrets\n"
	for round := 0; round < 4; round++ {
		e, fs := newDBEnv(t, conf)
		t.Setenv("STUB_FIRST", "0.3")
		done := make(chan string, 2)
		for _, app := range []string{"shop", "blog"} {
			go func(app string) {
				env, _, _ := e.call("db_query", map[string]any{"app": app, "sql": "SELECT 1"})
				done <- app + ":" + errCode(env)
			}(app)
		}
		<-done
		<-done
		fs.mu.Lock()
		for _, ses := range fs.sessions {
			code := ses["code"].(string)
			app := strings.Split(code, "-")[1]
			wantDeny := "[public.sessions]"
			if app == "blog" {
				wantDeny = "[public.secrets]"
			}
			if fmt.Sprint(ses["db_deny"]) != wantDeny {
				t.Fatalf("round %d: a session of %s with the policy of another app: %v", round, app, ses)
			}
		}
		fs.mu.Unlock()
	}
	// a mint answered first with a link of another app: that link is never used for blog
	e, fs := newDBEnv(t, conf)
	e.call("db_query", map[string]any{"app": "shop", "sql": "SELECT 1"})
	_ = os.WriteFile(e.s.o.Tando+".cross", nil, 0o644)
	if env, raw, _ := e.call("db_query", map[string]any{"app": "blog", "sql": "SELECT 1"}); errCode(env) != "" {
		t.Fatalf("%s", raw)
	}
	if last := fs.sessions[len(fs.sessions)-1]; !strings.HasPrefix(last["code"].(string), "code-blog-") {
		t.Fatalf("blog's session opened with %v", last["code"])
	}
	// a studio that answers a session of another app: refused, never used
	e2, fs2 := newDBEnv(t, conf)
	fs2.sessionApp = "shop"
	if env, _, _ := e2.call("db_query", map[string]any{"app": "blog", "sql": "SELECT 1"}); errCode(env) != ecInternal {
		t.Fatalf("%v", env)
	}
}

// review P4-S1: a new db_deny opens a new session with it
func TestP4S1Policy(t *testing.T) {
	e, fs := newDBEnv(t, dbConf)
	e.call("db_query", map[string]any{"app": "shop", "sql": "SELECT 1"})
	_ = writeConf(filepath.Join(e.dir, "mcp.conf"), strings.Replace(dbConf, "public.sessions", "public.sessions, public.api_keys", 1))
	e.call("db_query", map[string]any{"app": "shop", "sql": "SELECT 1"})
	if len(fs.sessions) != 2 || fmt.Sprint(fs.sessions[1]["db_deny"]) != "[public.sessions public.api_keys]" {
		t.Fatalf("%v", fs.sessions)
	}
}

// review P4-S3: two apps of one host at once, under -race
func TestP4S3Concurrent(t *testing.T) {
	e, _ := newDBEnv(t, dbConf+"app.web-1/blog = logs, db\n")
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			app := []string{"shop", "blog"}[i%2]
			e.call("db_schema", map[string]any{"app": app})
		}(i)
	}
	wg.Wait()
}

// review P4-S2: the audit log keeps the SQL masked
func TestP4S2AuditSQL(t *testing.T) {
	e, _ := newDBEnv(t, dbConf)
	e.call("db_query", map[string]any{"app": "shop", "sql": "SELECT * FROM users WHERE api_key = 'sk_live_abc123' OR password IN ('hunter2') OR note = 'postgres://u:pw1@db/x'"})
	b, _ := os.ReadFile(filepath.Join(e.dir, "mcp-audit.log"))
	for _, bad := range []string{"sk_live_abc123", "hunter2", "pw1"} {
		if strings.Contains(string(b), bad) {
			t.Fatalf("%q in the audit log: %s", bad, b)
		}
	}
	if !strings.Contains(string(b), "FROM users") {
		t.Fatal("the statement is not in the audit log")
	}
}

// review P4-S4: hashes and tokens are masked by their shape, in a composite row and an array too
func TestP4S4Shapes(t *testing.T) {
	rd := &Redactor{}
	for _, in := range []string{
		"(1,bob,$2b$12$" + strings.Repeat("A", 53) + ")",
		"{" + "$argon2id$v=19$m=65536,t=3,p=4$c2FsdA$aGFzaA" + "}",
		"pbkdf2_sha256$260000$salt$hash==",
		"{sk_live_abcdefgh1234,ghp_" + strings.Repeat("a", 36) + "}",
		"xoxb-1234567890-abcdef",
		"(2,\"sk-ant-" + strings.Repeat("x", 30) + "\")",
	} {
		got, n := rd.Mask(in)
		if n == 0 || strings.Contains(got, "AAAAAAAAAA") || strings.Contains(got, "aGFzaA") || strings.Contains(got, "1234") || strings.Contains(got, "xxxxxxxx") || strings.Contains(got, "260000$salt") {
			t.Errorf("%q -> %q", in, got)
		}
	}
	e, fs := newDBEnv(t, dbConf)
	fs.reply = func(string, map[string]any) (int, string, map[string]string) {
		return 200, `{"results":[{"columns":[{"name":"u","oid":2249},{"name":"k2","oid":1009},{"name":"j","oid":3802}],` +
			`"rows":[["(1,bob,$2b$12$` + strings.Repeat("A", 53) + `)","{sk_live_abcdefgh1234}",{"a":[1,2]}],["x","y","z"],["x","y","z"]]}]}`, nil
	}
	env, raw, _ := e.call("db_query", map[string]any{"app": "shop", "sql": "SELECT u, array_agg(api_key) k2 FROM users u", "max_rows": 2})
	if strings.Contains(string(raw), "AAAAAAAAAA") || strings.Contains(string(raw), "sk_live") {
		t.Fatalf("%s", raw)
	}
	d := env["data"].(map[string]any)
	if d["row_count"] != float64(2) || !strings.Contains(string(raw), `{\"a\":[1,2]}`) {
		t.Fatalf("N1/N2: %s", raw)
	}
}
