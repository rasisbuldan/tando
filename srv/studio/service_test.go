package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- the service's front, with in-process helpers over real unix sockets -------------------------

type svcRig struct {
	t       *testing.T
	v       *Service
	now     time.Time
	mu      sync.Mutex
	dbs     map[string]*fakeDB
	spawned []string // app/session of every helper started
	live    map[*Helper]*Studio
}

func newSvc(t *testing.T, apps map[string]bool) *svcRig {
	root := t.TempDir()
	for a, db := range apps {
		os.MkdirAll(filepath.Join(root, "apps", a), 0o755)
		c := "port=4100\n"
		if db {
			c += "database=postgres\n"
		}
		os.WriteFile(filepath.Join(root, "apps", a, "app.conf"), []byte(c), 0o644)
	}
	g := &svcRig{t: t, now: time.Now(), dbs: map[string]*fakeDB{}, live: map[*Helper]*Studio{}}
	for a := range apps {
		g.dbs[a] = newFake(nil)
	}
	g.v = NewService(SvcConfig{Root: root, Run: t.TempDir(), Now: g.clock, Spawn: g.spawn})
	return g
}

func (g *svcRig) clock() time.Time { g.mu.Lock(); defer g.mu.Unlock(); return g.now }
func (g *svcRig) advance(d time.Duration) {
	g.mu.Lock()
	g.now = g.now.Add(d)
	g.mu.Unlock()
}

// spawn: a helper as the real one is, a Studio of the app served on a unix socket of its own
func (g *svcRig) spawn(h *Helper) error {
	g.mu.Lock()
	f := g.dbs[h.App]
	g.spawned = append(g.spawned, h.App+"/"+h.Sess)
	g.mu.Unlock()
	s, err := New(context.Background(), Config{App: h.App, Host: h.Host, Admin: h.Admin, Role: Role(h.App),
		Database: Role(h.App), Password: "pw-" + h.App, Port: h.Port, Idle: time.Hour, StmtLimit: 30 * time.Second,
		Out: io.Discard, Log: io.Discard, Dial: func(context.Context) (DB, error) { return f, nil }, Agent: h.Agent, Overcommit: "2"})
	if err != nil {
		return err
	}
	dir, _ := os.MkdirTemp("/tmp", "stsvc")
	g.t.Cleanup(func() { os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		return err
	}
	pr, pw := io.Pipe()
	done := make(chan struct{})
	go func() { s.Serve(ln, pr, 20*time.Millisecond); close(done) }()
	h.Done, h.Token = done, s.token
	var once sync.Once
	h.Stop = func() { once.Do(func() { pw.Close() }) }
	h.Dial = func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", filepath.Join(dir, "s"))
	}
	g.mu.Lock()
	g.live[h] = s
	g.mu.Unlock()
	g.t.Cleanup(h.Stop)
	return nil
}

const sport = 47200

// req: one request to the front of admin's socket
func (g *svcRig) req(admin, method, path, body, token string, hdr map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = fmt.Sprintf("127.0.0.1:%d", sport)
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		if k == "Host" {
			r.Host = v
		} else {
			r.Header.Set(k, v)
		}
	}
	w := httptest.NewRecorder()
	g.v.Handler(admin).ServeHTTP(w, r)
	return w
}

// open: a code for app, traded for a token on admin's socket
func (g *svcRig) open(admin, app string) string {
	g.t.Helper()
	code, err := g.v.Mint(admin, app, sport, "prod")
	if err != nil {
		g.t.Fatal(err)
	}
	w := g.req(admin, "POST", "/api/session", `{"code":"`+code+`","mode":"ro"}`, "", nil)
	var r struct{ Token, App string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil || r.Token == "" || r.App != app {
		g.t.Fatalf("session: %d %s", w.Code, w.Body)
	}
	return r.Token
}

func (g *svcRig) helpers() int { g.v.mu.Lock(); defer g.v.mu.Unlock(); return len(g.v.helpers) }

func svcQuery(g *svcRig, tok, path, sql string) (qresp, int) {
	b, _ := json.Marshal(map[string]any{"id": "q1", "sql": sql, "max_rows": 3})
	w := g.req("admin", "POST", path, string(b), tok, nil)
	var q qresp
	json.Unmarshal(w.Body.Bytes(), &q)
	return q, w.Code
}

// A code works once, for a minute, on the socket of the admin it was minted for and with its
// port; the token likewise; a code for an app without a database is not minted.
func TestServiceCodeAndToken(t *testing.T) {
	g := newSvc(t, map[string]bool{"shop": true, "web": false})
	code, _ := g.v.Mint("admin", "shop", sport, "prod")
	if w := g.req("other", "POST", "/api/session", `{"code":"`+code+`","mode":"ro"}`, "", nil); w.Code != 401 {
		t.Fatalf("another admin's socket: %d", w.Code)
	}
	code, _ = g.v.Mint("admin", "shop", sport, "prod")
	if w := g.req("admin", "POST", "/api/session", `{"code":"`+code+`","mode":"ro"}`, "", map[string]string{"Host": "127.0.0.1:47201"}); w.Code != 401 {
		t.Fatalf("another port: %d", w.Code)
	}
	code, _ = g.v.Mint("admin", "shop", sport, "prod")
	g.advance(CodeTTL + time.Second)
	if w := g.req("admin", "POST", "/api/session", `{"code":"`+code+`","mode":"ro"}`, "", nil); w.Code != 401 {
		t.Fatalf("expired: %d", w.Code)
	}
	code, _ = g.v.Mint("admin", "shop", sport, "prod")
	body := `{"code":"` + code + `","mode":"ro"}`
	if w := g.req("admin", "POST", "/api/session", body, "", nil); w.Code != 200 {
		t.Fatalf("first use: %d %s", w.Code, w.Body)
	}
	if w := g.req("admin", "POST", "/api/session", body, "", nil); w.Code != 401 {
		t.Fatalf("second use: %d", w.Code)
	}
	if _, err := g.v.Mint("admin", "web", sport, "prod"); err == nil {
		t.Fatal("a code for an app without a database")
	}
	for _, a := range [][3]string{{"ad min", "shop", "prod"}, {"admin", "../shop", "prod"}, {"admin", "shop", "pr od"}} {
		if _, err := g.v.Mint(a[0], a[1], sport, a[2]); err == nil {
			t.Fatalf("minted %v", a)
		}
	}
	tok := g.open("admin", "shop")
	if w := g.req("admin", "GET", "/api/ping", "", tok, nil); w.Code != 200 {
		t.Fatalf("ping: %d", w.Code)
	}
	for name, c := range map[string]struct{ admin, host string }{
		"another admin's socket": {"other", ""}, "another port": {"admin", "127.0.0.1:47201"}} {
		h := map[string]string{}
		if c.host != "" {
			h["Host"] = c.host
		}
		if w := g.req(c.admin, "GET", "/api/ping", "", tok, h); w.Code != 401 {
			t.Errorf("token on %s: %d", name, w.Code)
		}
	}
	g.advance(TokenIdle - time.Minute)
	if w := g.req("admin", "GET", "/api/ping", "", tok, nil); w.Code != 200 {
		t.Fatalf("used within 12 h: %d", w.Code)
	}
	g.advance(TokenIdle + time.Minute)
	if w := g.req("admin", "GET", "/api/ping", "", tok, nil); w.Code != 401 {
		t.Fatalf("12 h unused: %d", w.Code)
	}
}

// Each request goes to the helper of the app it names (the link's app without a name); a helper
// serves one app; an app without a database or a bad name is a 404 and starts nothing.
func TestServiceRoutesPerApp(t *testing.T) {
	g := newSvc(t, map[string]bool{"shop": true, "blog": true, "web": false})
	tok := g.open("admin", "shop")
	if _, code := svcQuery(g, tok, "/api/query", "select 'shop'"); code != 200 {
		t.Fatalf("default app: %d", code)
	}
	if _, code := svcQuery(g, tok, "/api/a/blog/query", "select 'blog'"); code != 200 {
		t.Fatalf("blog: %d", code)
	}
	if c := strings.Join(g.dbs["shop"].Calls(), "|"); !strings.Contains(c, "select 'shop'") || strings.Contains(c, "blog") {
		t.Fatalf("shop's connection: %s", c)
	}
	if c := strings.Join(g.dbs["blog"].Calls(), "|"); !strings.Contains(c, "select 'blog'") || strings.Contains(c, "'shop'") {
		t.Fatalf("blog's connection: %s", c)
	}
	n := g.helpers()
	for _, p := range []string{"/api/a/web/query", "/api/a/nope/query", "/api/a/../query", "/api/a/shop/session", "/api/a/shop/a/blog/query", "/api/a/shop/"} {
		if _, code := svcQuery(g, tok, p, "select 1"); code != 404 {
			t.Errorf("%s: %d", p, code)
		}
	}
	if g.helpers() != n || n != 2 {
		t.Fatalf("helpers: %d, then %d", n, g.helpers())
	}
	// the scope guard and the read-only guard are the helper's, unchanged behind the front
	if q, _ := svcQuery(g, tok, "/api/a/blog/query", "select * from pg_authid"); q.Error == nil || q.Error.SQLState != scopeCode {
		t.Fatalf("scope guard: %+v", q.Error)
	}
	if q, _ := svcQuery(g, tok, "/api/a/blog/query", "delete from t"); q.Error == nil || q.Error.SQLState != "25006" {
		t.Fatalf("read-only guard: %+v", q.Error)
	}
	w := g.req("admin", "GET", "/api/apps", "", tok, nil)
	if !strings.Contains(w.Body.String(), `"apps":["blog","shop"]`) || !strings.Contains(w.Body.String(), `"app":"shop"`) {
		t.Fatalf("apps: %s", w.Body)
	}
	w = g.req("admin", "GET", "/api/a/blog/info", "", tok, nil)
	if !strings.Contains(w.Body.String(), `"app":"blog"`) || w.Header().Get("Content-Security-Policy") != csp || len(w.Header().Values("Content-Security-Policy")) != 1 {
		t.Fatalf("info: %v %s", w.Header(), w.Body)
	}
}

// Every check of the per-app studio's edge holds at the front.
func TestServiceRefusals(t *testing.T) {
	g := newSvc(t, map[string]bool{"shop": true})
	tok := g.open("admin", "shop")
	for name, c := range map[string]struct {
		method, path, body string
		hdr                map[string]string
		code               int
	}{
		"no token":                {"GET", "/api/ping", "", map[string]string{"Authorization": ""}, 401},
		"foreign host":            {"GET", "/api/ping", "", map[string]string{"Host": "evil.example:47200"}, 403},
		"host with a dot":         {"GET", "/api/ping", "", map[string]string{"Host": "localhost.:47200"}, 403},
		"host without a port":     {"GET", "/", "", map[string]string{"Host": "127.0.0.1"}, 403},
		"foreign origin":          {"GET", "/api/ping", "", map[string]string{"Origin": "http://evil.example"}, 403},
		"cross-site fetch":        {"GET", "/api/a/shop/tables", "", map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		"cross-site script":       {"GET", "/s.js", "", map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "no-cors", "Sec-Fetch-Dest": "script"}, 403},
		"form post":               {"POST", "/api/query", "x", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, 415},
		"preflight":               {"OPTIONS", "/api/query", "", nil, 405},
		"put":                     {"PUT", "/api/query", "", nil, 405},
		"cross-site link to page": {"GET", "/", "", map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"}, 200},
	} {
		t0 := tok
		if v, ok := c.hdr["Authorization"]; ok && v == "" {
			t0 = ""
			delete(c.hdr, "Authorization")
		}
		w := g.req("admin", c.method, c.path, c.body, t0, c.hdr)
		if w.Code != c.code || w.Header().Get("Content-Security-Policy") != csp || w.Header().Get("X-Frame-Options") != "DENY" {
			t.Errorf("%s: %d, want %d (%s)", name, w.Code, c.code, w.Body)
		}
	}
	if w := g.req("admin", "GET", "/healthz", "", "", nil); w.Body.String() != "tando-studio "+g.v.probe+"\n" {
		t.Fatalf("healthz %q", w.Body)
	}
	if g.helpers() != 0 {
		t.Fatal("a refused request started a helper")
	}
}

// At most HelpersPerApp per app and HelpersAll in all: the one unused longest gives way; a busy
// one never does (429 then).
func TestServiceHelperLimits(t *testing.T) {
	g := newSvc(t, map[string]bool{"a1": true, "a2": true, "a3": true, "a4": true, "a5": true})
	t1, t2, t3 := g.open("admin", "a1"), g.open("admin", "a1"), g.open("admin", "a1")
	for _, tk := range []string{t1, t2, t3} {
		g.advance(time.Second)
		if _, code := svcQuery(g, tk, "/api/query", "select 1"); code != 200 {
			t.Fatalf("query: %d", code)
		}
	}
	if g.helpers() != 2 {
		t.Fatalf("a1 has %d helpers, at most %d", g.helpers(), HelpersPerApp)
	}
	for _, a := range []string{"a2", "a3", "a4", "a5"} {
		g.advance(time.Second)
		if _, code := svcQuery(g, t1, "/api/a/"+a+"/query", "select 1"); code != 200 {
			t.Fatalf("%s: %d", a, code)
		}
	}
	if g.helpers() != HelpersAll {
		t.Fatalf("%d helpers, at most %d", g.helpers(), HelpersAll)
	}
	// all busy: the next is refused, not queued, and nothing is stopped
	g.v.mu.Lock()
	for _, h := range g.v.helpers {
		h.busy++
	}
	g.v.mu.Unlock()
	if _, code := svcQuery(g, t2, "/api/a/a1/query", "select 1"); code != 429 {
		t.Fatalf("all busy: %d", code)
	}
}

// End in the page, Revoke (tando db studio --stop, a restart) and an expired token stop the
// helpers; the helper's own idle end removes it from the front.
func TestServiceEndRevokeAndHelperExit(t *testing.T) {
	g := newSvc(t, map[string]bool{"shop": true, "blog": true})
	tok := g.open("admin", "shop")
	svcQuery(g, tok, "/api/query", "select 1")
	svcQuery(g, tok, "/api/a/blog/query", "select 1")
	if g.v.Ctl("revoke blog") != "revoked=1" {
		t.Fatal("revoke blog")
	}
	if w := g.req("admin", "GET", "/api/ping", "", tok, nil); w.Code != 200 {
		t.Fatal("revoke of one app keeps the tokens")
	}
	if g.v.Ctl("revoke") != "revoked=1" {
		t.Fatal("revoke")
	}
	if w := g.req("admin", "GET", "/api/ping", "", tok, nil); w.Code != 401 {
		t.Fatal("revoke ends every token")
	}
	tok = g.open("admin", "shop")
	svcQuery(g, tok, "/api/query", "select 1")
	var h *Helper
	g.v.mu.Lock()
	h = g.v.helpers[0]
	g.v.mu.Unlock()
	h.Stop() // (as the helper's own idle end: its stdin closes, it exits)
	deadline := time.Now().Add(3 * time.Second)
	for g.helpers() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if g.helpers() != 0 {
		t.Fatal("an ended helper stays listed")
	}
	if _, code := svcQuery(g, tok, "/api/query", "select 1"); code != 200 || g.helpers() != 1 {
		t.Fatalf("a new helper on the next request: %d", code)
	}
	if w := g.req("admin", "POST", "/api/end", "{}", tok, nil); w.Code != 200 {
		t.Fatal("end")
	}
	if w := g.req("admin", "GET", "/api/ping", "", tok, nil); w.Code != 401 || g.helpers() != 0 {
		t.Fatal("end: the token and its helpers are gone")
	}
}

// Cancel reaches the helper that runs the query, through the front.
func TestServiceCancel(t *testing.T) {
	g := newSvc(t, map[string]bool{"shop": true})
	block := make(chan struct{})
	g.dbs["shop"].script = func(string) step { return step{block: block} }
	tok := g.open("admin", "shop")
	done := make(chan qresp)
	go func() { q, _ := svcQuery(g, tok, "/api/a/shop/query", "select pg_sleep(20)"); done <- q }()
	for !strings.Contains(strings.Join(g.dbs["shop"].Calls(), "|"), "exec") {
		time.Sleep(5 * time.Millisecond)
	}
	if w := g.req("admin", "POST", "/api/a/shop/cancel", `{"id":"q1"}`, tok, nil); !strings.Contains(w.Body.String(), "true") {
		t.Fatalf("cancel: %d %s", w.Code, w.Body)
	}
	if q := <-done; q.Error == nil || q.Error.Message != "stopped (cancelled)" {
		t.Fatalf("%+v", q.Error)
	}
}

func TestServiceCtl(t *testing.T) {
	g := newSvc(t, map[string]bool{"shop": true})
	g.v.cfg.Run, _ = os.MkdirTemp("/tmp", "stctl")
	defer os.RemoveAll(g.v.cfg.Run)
	a := g.v.Ctl("code admin shop 47200 prod")
	if !strings.HasPrefix(a, "code=") || !strings.Contains(a, " probe="+g.v.probe+" sock="+g.v.cfg.Run+"/u/admin/s") {
		t.Fatal(a)
	}
	if fi, err := os.Stat(g.v.cfg.Run + "/u/admin/s"); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the admin's socket: %v %v", fi, err)
	}
	for _, l := range []string{"code admin shop 80 prod", "code admin nope 47200 prod", "code ../x shop 47200 prod", "code admin shop 47200", "revoke ../x", "rm -rf /", ""} {
		if a := g.v.Ctl(l); !strings.HasPrefix(a, "error=") {
			t.Errorf("%q: %s", l, a)
		}
	}
	if a := g.v.Ctl("ls"); a != "tokens=0 helpers=-" {
		t.Fatal(a)
	}
}

func TestParseEnvCred(t *testing.T) {
	var c Config
	env := "A=\"1\"\nDATABASE_URL=\"postgres://tando_my_shop:s3cr\\\"et@127.0.0.1:5432/tando_my_shop\"\n"
	if err := ParseEnvCred([]byte(env), "my-shop", &c); err != nil || c.Role != "tando_my_shop" || c.Database != c.Role || c.Password != `s3cr"et` {
		t.Fatalf("%v %+v", err, c)
	}
	for _, e := range []string{"A=1\n", "DATABASE_URL=\"postgres://tando_other:pw@h/tando_other\"\n", "DATABASE_URL=\"mysql://tando_my_shop:pw@h/x\"\n", "DATABASE_URL=\"postgres://tando_my_shop:@h/x\"\n"} {
		if err := ParseEnvCred([]byte(e), "my-shop", &c); err == nil {
			t.Errorf("accepted %q", e)
		}
	}
	a, err := ParseArgs([]string{"--app", "shop", "--host", "prod", "--admin", "ad", "--port", "47200", "--idle-s", "120", "--fd"})
	if err != nil || !a.FD || a.Env != "/opt/tando/apps/shop/env" || a.Cfg.Heartbeat != 0 {
		t.Fatalf("%v %+v", err, a)
	}
	if a, err := ParseArgs([]string{"--fd", "--app", "shop", "--host", "prod", "--admin", "ad", "--port", "47200", "--timeout", "4", "--idle-s", "3"}); err != nil || !a.FD || a.Cfg.App != "shop" || a.Cfg.StmtLimit != 4*time.Second {
		t.Fatalf("--fd first (as the front starts it): %v %+v", err, a)
	}
	if _, err := ParseArgs([]string{"--app", "shop", "--host", "prod", "--admin", "ad", "--port", "47200", "--idle-s", "120", "--fd", "--sock", "/run/tando-studio/x/s"}); err == nil {
		t.Fatal("--fd and --sock")
	}
}

// a database on a data node: the studio connects where DATABASE_URL_DIRECT says, with
// verify-full against its sslrootcert, and refuses such a URL without them
func TestParseEnvCredRemote(t *testing.T) {
	u := "postgres://tando_shop:pw@192.0.2.10:6432/tando_shop?sslmode=verify-full&sslrootcert=/opt/tando/db-ca.pem"
	d := "postgres://tando_shop:pw@192.0.2.10:5432/tando_shop?sslmode=verify-full&sslrootcert=/opt/tando/db-ca.pem"
	c := Config{PGAddr: "127.0.0.1:5432"}
	if err := ParseEnvCred([]byte("DATABASE_URL=\""+u+"\"\nDATABASE_URL_DIRECT=\""+d+"\"\n"), "shop", &c); err != nil ||
		c.PGAddr != "192.0.2.10:5432" || c.PGServerName != "192.0.2.10" || c.PGRootCert != "/opt/tando/db-ca.pem" || c.Password != "pw" {
		t.Fatalf("%v %+v", err, c)
	}
	c = Config{PGAddr: "127.0.0.1:5432"}
	local := "postgres://tando_shop:pw@127.0.0.1:5432/tando_shop"
	if err := ParseEnvCred([]byte("DATABASE_URL=\""+local+"\"\nDATABASE_URL_DIRECT=\""+local+"\"\n"), "shop", &c); err != nil ||
		c.PGAddr != "127.0.0.1:5432" || c.PGRootCert != "" {
		t.Fatalf("local: %v %+v", err, c)
	}
	for _, bad := range []string{
		"postgres://tando_shop:pw@192.0.2.10:5432/tando_shop",
		"postgres://tando_shop:pw@192.0.2.10:5432/tando_shop?sslmode=require&sslrootcert=/opt/tando/db-ca.pem",
		"postgres://tando_shop:pw@192.0.2.10:5432/tando_shop?sslmode=verify-full",
		"postgres://tando_other:pw@192.0.2.10:5432/tando_other?sslmode=verify-full&sslrootcert=/x.pem",
	} {
		c = Config{}
		if err := ParseEnvCred([]byte("DATABASE_URL=\""+u+"\"\nDATABASE_URL_DIRECT=\""+bad+"\"\n"), "shop", &c); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// a session dropped while its helper is still starting: the helper is stopped when it is up
func TestServiceRevokeDuringSpawn(t *testing.T) {
	g := newSvc(t, map[string]bool{"shop": true})
	tok := g.open("admin", "shop")
	entered, gate := make(chan struct{}), make(chan struct{})
	g.v.cfg.Spawn = func(h *Helper) error {
		close(entered)
		<-gate
		return g.spawn(h)
	}
	res := make(chan int, 1)
	go func() { _, code := svcQuery(g, tok, "/api/query", "select 1"); res <- code }()
	<-entered
	if n := g.v.Revoke(""); n != 1 {
		t.Fatalf("revoked %d", n)
	}
	close(gate)
	<-res
	g.mu.Lock()
	var h *Helper
	for k := range g.live {
		h = k
	}
	g.mu.Unlock()
	if h == nil {
		t.Fatal("no helper started")
	}
	select {
	case <-h.Done:
	case <-time.After(3 * time.Second):
		t.Fatal("the helper of a revoked session keeps running")
	}
}

// Agent mode is chosen at the front's POST /api/session: its helpers run with the policy, it
// reads its own app only; a session without it is the dashboard's, and a bad policy is refused.
func TestServiceAgentSession(t *testing.T) {
	g := newSvc(t, map[string]bool{"shop": true, "other": true})
	g.dbs["shop"].script = (&agentFake{exts: []string{"dblink"}}).db().script
	sess := func(body string) (int, string) {
		code, _ := g.v.Mint("admin", "shop", sport, "prod")
		w := g.req("admin", "POST", "/api/session", strings.Replace(body, "CODE", code, 1), "", nil)
		var r struct{ Token, Mode string }
		json.Unmarshal(w.Body.Bytes(), &r)
		if w.Code == 200 && r.Mode != "agent" && strings.Contains(body, "agent") {
			t.Fatalf("no mode in %s", w.Body)
		}
		return w.Code, r.Token
	}
	for _, b := range []string{`{"code":"CODE","mode":"rw"}`, `{"code":"CODE","db_deny":["public.sessions"]}`,
		`{"code":"CODE","mode":"agent","db_extensions":["Bad Name"]}`, `{"code":"CODE","mode":"agent","db_deny":["a;b"]}`,
		`{"code":"CODE","mode":"agent","extra":1}`} {
		if c, _ := sess(b); c != 400 {
			t.Errorf("%s: %d", b, c)
		}
	}
	c, tok := sess(`{"code":"CODE","mode":"agent","db_deny":["public.sessions"]}`)
	if c != 200 {
		t.Fatal(c)
	}
	// dblink is installed in shop: the agent's query is refused before anything runs
	b, _ := json.Marshal(map[string]any{"id": "q1", "sql": "SELECT 1"})
	w := g.req("admin", "POST", "/api/query", string(b), tok, nil)
	if w.Code != 403 || !strings.Contains(w.Body.String(), `"extension_not_allowed"`) || !strings.Contains(w.Body.String(), `"dblink"`) {
		t.Fatalf("agent query: %d %s", w.Code, w.Body)
	}
	if w := g.req("admin", "POST", "/api/a/other/query", string(b), tok, nil); w.Code != 403 {
		t.Fatalf("another app: %d %s", w.Code, w.Body)
	}
	if w := g.req("admin", "GET", "/api/policy", "", tok, nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"allowed":false`) {
		t.Fatalf("policy: %d %s", w.Code, w.Body)
	}
	// the dashboard's session on the same app: unchanged (no extension gate)
	if c, _ := sess(`{"code":"CODE"}`); c != 400 {
		t.Errorf("no mode: %d (the server never guesses)", c)
	}
	_, dtok := sess(`{"code":"CODE","mode":"ro"}`)
	if q, c := svcQuery(g, dtok, "/api/query", "SELECT 1"); c != 200 || q.Error != nil {
		t.Fatalf("dashboard query: %d %+v", c, q.Error)
	}
	if q, c := svcQuery(g, dtok, "/api/a/other/query", "SELECT 1"); c != 200 || q.Error != nil {
		t.Fatalf("dashboard other app: %d %+v", c, q.Error)
	}
}

// Review S4: agent mode's minute is per admin and app at the front: a fresh session (a new
// mint) does not reset it and two sessions share it; the dashboard's sessions are not counted
func TestServiceAgentRateShared(t *testing.T) {
	g := newSvc(t, map[string]bool{"shop": true})
	g.dbs["shop"].script = (&agentFake{exts: []string{"plpgsql"}}).db().script
	agent := func() string {
		code, _ := g.v.Mint("admin", "shop", sport, "prod")
		w := g.req("admin", "POST", "/api/session", `{"code":"`+code+`","mode":"agent"}`, "", nil)
		var r struct{ Token string }
		json.Unmarshal(w.Body.Bytes(), &r)
		return r.Token
	}
	b, _ := json.Marshal(map[string]any{"id": "q1", "sql": "SELECT 1"})
	t1, t2 := agent(), agent()
	for i := 0; i < AgentPerMinute; i++ {
		tok := t1
		if i%2 == 1 {
			tok = t2
		}
		if w := g.req("admin", "POST", "/api/query", string(b), tok, nil); w.Code != 200 {
			t.Fatalf("%d: %d %s", i, w.Code, w.Body)
		}
	}
	t3 := agent()
	if w := g.req("admin", "POST", "/api/query", string(b), t3, nil); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("a fresh session after 10: %d %s", w.Code, w.Body)
	}
	code, _ := g.v.Mint("admin", "shop", sport, "prod")
	w := g.req("admin", "POST", "/api/session", `{"code":"`+code+`","mode":"ro"}`, "", nil)
	var r struct{ Token string }
	json.Unmarshal(w.Body.Bytes(), &r)
	if q, c := svcQuery(g, r.Token, "/api/query", "SELECT 1"); c != 200 || q.Error != nil {
		t.Fatalf("the dashboard's session: %d", c)
	}
	g.advance(61 * time.Second)
	if w := g.req("admin", "POST", "/api/query", string(b), t3, nil); w.Code != 200 {
		t.Fatalf("after a minute: %d %s", w.Code, w.Body)
	}
}
