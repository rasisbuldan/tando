package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestConfParse(t *testing.T) {
	good := `# a comment
host.web-1 = status
host.web-2 = status
app.web-1/shop = logs, db, deploy, rollback, power
app.web-1/shop.confirm = client
app.web-1/shop.folder = /src/shop
app.web-1/shop.branch = main
app.web-1/shop.confirm_with = web-1/api
app.web-1/shop.db_deny = public.sessions, public.api_keys
app.web-1/shop.db_extensions = pg_partman
app.web-1/blog = logs
limit.writes_per_hour = 10
limit.db_per_minute = 10
limit.log_kb_per_minute = 512
redact.extra = (?i)x-internal-[a-z]+: \S+
`
	c, err := ParseConf([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Problems) != 0 || !c.Hosts["web-1"] || len(c.Apps) != 2 || c.Apps["web-1/shop"].Branch != "main" {
		t.Fatalf("%+v", c)
	}
	refused := map[string]string{
		"wildcard host":     "host.* = status\n",
		"wildcard app":      "host.web-1 = status\napp.web-1/* = logs\n",
		"unknown key":       "host.web-1 = status\nhosts.web-1 = status\n",
		"unknown app key":   "host.web-1 = status\napp.web-1/shop = logs\napp.web-1/shop.colour = red\n",
		"unknown grant":     "host.web-1 = status\napp.web-1/shop = everything\n",
		"host takes status": "host.web-1 = logs\n",
		"bad confirm":       "host.web-1 = status\napp.web-1/shop = deploy\napp.web-1/shop.confirm = yes\n",
		"relative folder":   "host.web-1 = status\napp.web-1/shop = deploy\napp.web-1/shop.folder = src/shop\n",
		"bad branch":        "host.web-1 = status\napp.web-1/shop = deploy\napp.web-1/shop.branch = -x\n",
		"branch with @{":    "host.web-1 = status\napp.web-1/shop = deploy\napp.web-1/shop.branch = main@{1}\n",
		"writes over 20":    "limit.writes_per_hour = 21\n",
		"no equals":         "host.web-1 status\n",
		"twice":             "host.web-1 = status\nhost.web-1 = status\n",
		"bad regex":         "redact.extra = (unclosed\n",
		"bad name":          "host.web-1 = status\napp.web-1/Shop = logs\n",
		"settings only":     "host.web-1 = status\napp.web-1/shop.confirm = client\n",
		"bad deny":          "host.web-1 = status\napp.web-1/shop = db\napp.web-1/shop.db_deny = sessions\n",
		"bad confirm_with":  "host.web-1 = status\napp.web-1/shop = deploy\napp.web-1/shop.confirm_with = api\n",
	}
	for name, text := range refused {
		if _, err := ParseConf([]byte(text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// incomplete grants: kept, inactive, with the line to add
	inc := []struct{ text, grant, want string }{
		{"host.web-1 = status\napp.web-1/shop = deploy\n", gDeploy, "app.web-1/shop.confirm = approve"},
		{"host.web-1 = status\napp.web-1/shop = deploy\napp.web-1/shop.confirm = client\n", gDeploy, "app.web-1/shop.folder"},
		{"host.web-1 = status\napp.web-1/shop = deploy\napp.web-1/shop.confirm = client\napp.web-1/shop.folder = /s\n", gDeploy, "app.web-1/shop.branch"},
		{"host.web-1 = status\napp.web-1/shop = rollback\n", gRollback, "app.web-1/shop.confirm"},
		{"app.web-1/shop = logs\n", gLogs, "host.web-1 = status"},
		{"host.web-1 = status\n", gLogs, "app.web-1/shop = logs"},
	}
	for _, x := range inc {
		c, err := ParseConf([]byte(x.text))
		if err != nil {
			t.Fatalf("%q: %v", x.text, err)
		}
		ok, line := c.Granted(Narrow{}, "web-1", "shop", x.grant)
		if ok || !strings.HasPrefix(line, x.want) {
			t.Errorf("%q: %v %q", x.text, ok, line)
		}
	}
	c, _ = ParseConf([]byte("host.web-1 = status\napp.web-1/shop = rollback\napp.web-1/shop.confirm = approve\n"))
	if ok, _ := c.Granted(Narrow{}, "web-1", "shop", gRollback); !ok {
		t.Fatal("a complete rollback grant is active")
	}
}

func TestConfFileChecks(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "mcp.conf")
	if _, _, err := LoadConf(p); err != ErrNoConf {
		t.Fatalf("no file: %v", err)
	}
	_ = os.WriteFile(p, []byte(confOne), 0o644)
	if _, _, err := LoadConf(p); err == nil || !strings.Contains(err.Error(), "group or others") {
		t.Fatalf("0644: %v", err)
	}
	_ = os.Chmod(p, 0o600)
	if _, _, err := LoadConf(p); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(dir, "real.conf")
	_ = os.Rename(p, real)
	_ = os.Symlink(real, p)
	if _, _, err := LoadConf(p); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink: %v", err)
	}
	// a FIFO (or another non-file) is refused without hanging the read
	_ = os.Remove(p)
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, _, err := LoadConf(p); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "regular") {
			t.Fatalf("fifo: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a FIFO hung LoadConf")
	}
	// over 256 KB
	_ = os.Remove(p)
	_ = os.WriteFile(p, []byte(strings.Repeat("# x\n", 70000)), 0o600)
	if _, _, err := LoadConf(p); err == nil || !strings.Contains(err.Error(), "256 KB") {
		t.Fatalf("big: %v", err)
	}
}

// re-read whenever the file changes; the digest of each new grant set goes to the audit log
func TestConfReread(t *testing.T) {
	e := newEnv(t, confOne)
	if env, _, _ := e.call("alerts", map[string]any{}); errCode(env) != "" {
		t.Fatalf("one host, no host given: %v", env)
	}
	time.Sleep(10 * time.Millisecond)
	p := filepath.Join(e.dir, "mcp.conf")
	if err := os.WriteFile(p, []byte(confOne+"host.web-2 = status\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env, _, _ := e.call("alerts", map[string]any{})
	if errCode(env) != ecAmbiguous {
		t.Fatalf("two hosts after the change, no host given: %v", env)
	}
	if b, _ := os.ReadFile(filepath.Join(e.dir, "mcp-audit.log")); strings.Count(string(b), `"event":"grants"`) < 2 {
		t.Fatalf("grant digests not logged: %s", b)
	}
	// a file made group-readable is refused on the next call
	_ = os.Chmod(p, 0o640)
	env, _, _ = e.call("alerts", map[string]any{"host": "web-1"})
	if errCode(env) != ecNotConfigured {
		t.Fatalf("0640: %v", env)
	}
}

// flags only narrow: --hosts and --apps can take away, never add; --read-only removes writes
func TestNarrow(t *testing.T) {
	c, _ := ParseConf([]byte("host.web-1 = status\nhost.web-2 = status\napp.web-1/shop = logs\napp.web-2/api = logs\n"))
	nw, _ := ParseNarrow("web-1,web-3", "", false)
	if got := c.ScopeHosts(nw); len(got) != 1 || got[0] != "web-1" {
		t.Fatalf("--hosts: %v (web-3 is not in mcp.conf: never added)", got)
	}
	nw, _ = ParseNarrow("", "web-1/shop,web-2/blog", false)
	if ok, _ := c.Granted(nw, "web-2", "blog", gLogs); ok {
		t.Fatal("--apps added a grant")
	}
	if ok, _ := c.Granted(nw, "web-2", "api", gLogs); ok {
		t.Fatal("--apps did not narrow")
	}
	if ok, _ := c.Granted(nw, "web-1", "shop", gLogs); !ok {
		t.Fatal("--apps took away a named app")
	}
	if _, err := ParseNarrow("bad name", "", false); err == nil {
		t.Fatal("--hosts accepted a bad name")
	}
	c2, _ := ParseConf([]byte("host.web-1 = status\napp.web-1/shop = rollback\napp.web-1/shop.confirm = approve\n"))
	if ok, _ := c2.Granted(Narrow{ReadOnly: true}, "web-1", "shop", gRollback); ok {
		t.Fatal("--read-only kept a write")
	}
}

// tools/list per grant set: only what an active grant enables; without mcp.conf the R0 tools
func TestToolsListPerGrant(t *testing.T) {
	r0 := []string{"alerts", "app_status", "backups", "db_info", "deployments", "doctor", "env_names", "fleet_status",
		"health", "jobs", "metrics", "operation_status", "previews"}
	var r1 []string
	for _, tl := range allTools() {
		if tl.Grant == gLogs {
			r1 = append(r1, tl.Name)
		}
	}
	for _, c := range []struct {
		conf string
		want []string
	}{
		{"", r0},
		{"host.web-1 = status\n", r0},
		{confOne, append(append([]string{}, r0...), r1...)},
		{"app.web-1/shop = logs\n", nil}, // an app grant without its host's status: nothing
	} {
		e := newEnv(t, c.conf)
		got := toolNames(e.s.listTools())
		want := append([]string{}, c.want...)
		sortStrings(want)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%q: %v, want %v", c.conf, got, want)
		}
	}
	// no mcp.conf: listed, and each answers not_configured
	e := newEnv(t, "")
	env, _, isErr := e.call("fleet_status", map[string]any{})
	if !isErr || errCode(env) != ecNotConfigured {
		t.Fatalf("%v", env)
	}
	// a tool that is not listed still answers when called (a retry after tando mcp grant works)
	e = newEnv(t, "host.web-1 = status\napp.web-1/shop = logs\n")
	nw, _ := ParseNarrow("", "web-1/api", false)
	e.s.o.Narrow = nw
	env, _, _ = e.call("app_status", map[string]any{"app": "shop"})
	if errCode(env) != ecUnknownApp {
		t.Fatalf("--apps narrows: %v", env)
	}
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// addressing: unknown_host with valid[], ambiguous_target with candidates[], a bad name
func TestAddressing(t *testing.T) {
	e := newEnv(t, "host.web-1 = status\nhost.web-2 = status\napp.web-1/shop = logs\napp.web-2/shop = logs\n")
	env, _, _ := e.call("app_status", map[string]any{"app": "shop"})
	if errCode(env) != ecAmbiguous {
		t.Fatalf("%v", env)
	}
	cands := env["error"].(map[string]any)["candidates"].([]any)
	if len(cands) != 2 || cands[0] != "web-1/shop" || cands[1] != "web-2/shop" {
		t.Fatalf("candidates %v", cands)
	}
	env, _, _ = e.call("app_status", map[string]any{"app": "shop", "host": "web-9"})
	if errCode(env) != ecUnknownHost || len(env["error"].(map[string]any)["valid"].([]any)) != 2 {
		t.Fatalf("%v", env)
	}
	env, _, _ = e.call("app_status", map[string]any{"app": "Shop!", "host": "web-1"})
	if errCode(env) != ecInvalidArg {
		t.Fatalf("%v", env)
	}
	env, _, _ = e.call("app_status", map[string]any{"app": "shop", "host": "web-1", "colour": 1})
	if errCode(env) != ecInvalidArg {
		t.Fatalf("an unknown argument: %v", env)
	}
	// host grants only: the hosts whose last fleet_status listed the app
	e = newEnv(t, "host.web-1 = status\nhost.web-2 = status\n")
	e.f.errs["snapshot --json -H web-2"] = "tando: cannot reach web-2"
	e.call("fleet_status", map[string]any{})
	env, _, _ = e.call("app_status", map[string]any{"app": "docs"})
	cands = env["error"].(map[string]any)["candidates"].([]any)
	if len(cands) != 1 || cands[0] != "web-1/docs" {
		t.Fatalf("candidates %v", cands)
	}
}

func TestVersionSkew(t *testing.T) {
	e := newEnv(t, confOne)
	e.f.ver = "tando 0.2.1\n"
	for _, tool := range allTools() {
		env, _, isErr := e.call(tool.Name, map[string]any{"app": "shop", "operation_id": "00"})
		if !isErr || errCode(env) != ecVersionSkew {
			t.Errorf("%s: %v", tool.Name, env)
		}
	}
	if len(e.s.listTools()) == 0 {
		t.Fatal("tools/list is empty on skew: it must still list them")
	}
	// the CLI's file changes: checked again
	stamp := "2"
	e.s.o.Stamp = func() string { return stamp }
	e.f.ver = "tando 0.2.2\n"
	if env, _, _ := e.call("alerts", map[string]any{}); errCode(env) != "" {
		t.Fatalf("after the upgrade: %v", env)
	}
}

func TestChildEnvScrubbed(t *testing.T) {
	parent := []string{"PATH=/bin", "HOME=/h", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.fsmonitor",
		"TANDO_ORIGIN=x", "DEPLOY_KEY=k", "BASH_ENV=/tmp/x", "ENV=/tmp/y", "TANDO_CONFIG_DIR=/c", "LC_ALL=C",
		"SSH_AUTH_SOCK=/s", "TANDO_FROM=dashboard", "LD_PRELOAD=/x.so", "DYLD_INSERT_LIBRARIES=/y"}
	got := strings.Join(ChildEnv(parent, "TANDO_COLOR=never"), " ")
	for _, bad := range []string{"GIT_", "TANDO_ORIGIN", "DEPLOY_KEY", "BASH_ENV", "ENV=/tmp/y", "TANDO_FROM", "LD_PRELOAD", "DYLD_"} {
		if strings.Contains(got, bad) {
			t.Errorf("%s reached the child: %s", bad, got)
		}
	}
	for _, ok := range []string{"PATH=/bin", "HOME=/h", "TANDO_CONFIG_DIR=/c", "LC_ALL=C", "SSH_AUTH_SOCK=/s", "TANDO_COLOR=never"} {
		if !strings.Contains(got, ok) {
			t.Errorf("%s missing: %s", ok, got)
		}
	}
	// and for real: the runner tando-mcp builds, a stub CLI that prints its environment
	dir := t.TempDir()
	stub := filepath.Join(dir, "tando")
	_ = os.WriteFile(stub, []byte("#!/bin/sh\nenv\n"), 0o755)
	for _, kv := range []string{"GIT_CONFIG_COUNT=1", "TANDO_ORIGIN=evil", "DEPLOY_KEY=k", "BASH_ENV=/tmp/x"} {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	s := New(Options{Version: "0.2.2", Tando: stub, PolicyDir: dir})
	res, err := s.run.Run(context.Background(), tcliReq([]string{"--version"}))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"GIT_CONFIG_COUNT", "TANDO_ORIGIN", "DEPLOY_KEY", "BASH_ENV"} {
		if strings.Contains(string(res.Stdout), bad+"=") {
			t.Errorf("%s reached the child", bad)
		}
	}
}
