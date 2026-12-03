package mcp

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"tando-dash/internal/tcli"
)

var update = flag.Bool("update", false, "rewrite testdata/golden")

const fixDir = "../../../../../test/fixtures/json"

var testNow = time.Unix(1795493100, 0)

func fixture(t testing.TB, name string) []byte {
	t.Helper()
	p := filepath.Join(fixDir, name)
	if _, err := os.Stat(p); err != nil {
		p = filepath.Join("testdata", name)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fakeCLI: answers argv (joined by spaces) from a table; every argv is checked against the
// shape table first, as the real runner does
type fakeCLI struct {
	mu    sync.Mutex
	t     testing.TB
	out   map[string][]byte
	errs  map[string]string // argv -> stderr of a failing run
	calls []string
	argvs [][]string
	ver   string
	dyn   func(argv []string) ([]byte, bool) // answers before the table
}

func newFake(t testing.TB) *fakeCLI {
	f := &fakeCLI{t: t, out: map[string][]byte{}, errs: map[string]string{}, ver: "tando 0.2.2+abc1234\n"}
	f.std()
	return f
}

func (f *fakeCLI) std() {
	fx := func(n string) []byte { return fixture(f.t, n) }
	f.out["snapshot --json -H web-1"] = fx("snapshot.sample.json")
	f.out["snapshot --json -H web-1 --app shop"] = fx("snapshot-app.sample.json")
	f.out["snapshot --json -H web-1 --app shop --range 24h"] = fx("snapshot-app.sample.json")
	f.out["snapshot --json -H web-1 --range 24h"] = fx("snapshot-host.sample.json")
	f.out["releases shop --json -H web-1"] = fx("releases.sample.json")
	f.out["alerts --json -H web-1"] = fx("alerts.sample.json")
	f.out["health shop --json -H web-1"] = fx("health.sample.json")
	f.out["doctor web-1 --json"] = fx("doctor.sample.json")
	f.out["env ls shop --names --json -H web-1"] = fx("env-ls.sample.json")
	f.out["jobs ls shop --json -H web-1"] = fx("jobs.sample.json")
	f.out["backup ls shop --json -H web-1"] = fx("backup-ls.sample.json")
	f.out["preview ls -a shop --json -H web-1"] = fx("preview-ls.json")
}

func (f *fakeCLI) Run(ctx context.Context, r tcli.Req) (tcli.Result, error) {
	if err := AllowArgv(r.Argv); err != nil {
		f.t.Errorf("argv outside the shape table: %q: %v", r.Argv, err)
		return tcli.Result{}, err
	}
	k := strings.Join(r.Argv, " ")
	f.mu.Lock()
	f.calls = append(f.calls, k)
	f.argvs = append(f.argvs, append([]string(nil), r.Argv...))
	out, ok := f.out[k]
	e, bad := f.errs[k]
	ver := f.ver
	f.mu.Unlock()
	if f.dyn != nil {
		if b, ok := f.dyn(r.Argv); ok {
			return tcli.Result{Stdout: b}, nil
		}
	}
	if k == "--version" {
		return tcli.Result{Stdout: []byte(ver)}, nil
	}
	if bad {
		return tcli.Result{Stderr: e, Exit: 1}, &tcli.CLIError{Code: "cli", Exit: 1, Msg: e}
	}
	if !ok {
		return tcli.Result{Stderr: "tando: no fixture for " + k, Exit: 1}, &tcli.CLIError{Code: "cli", Exit: 1, Msg: "no fixture"}
	}
	return tcli.Result{Stdout: out}, nil
}

const confOne = "host.web-1 = status\napp.web-1/shop = logs\n"

// env: a server with mcp.conf conf (0600) in a temp policy dir
type tenv struct {
	t   testing.TB
	s   *Server
	f   *fakeCLI
	dir string
}

func newEnv(t testing.TB, conf string) *tenv {
	t.Helper()
	dir := t.TempDir()
	if conf != "" {
		if err := os.WriteFile(filepath.Join(dir, "mcp.conf"), []byte(conf), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f := newFake(t)
	stamp := "1"
	s := New(Options{Version: "0.2.2", Tando: "/fake/tando", Runner: f, PolicyDir: dir,
		Now: func() time.Time { return testNow }, Stamp: func() string { return stamp }})
	return &tenv{t: t, s: s, f: f, dir: dir}
}

// call: the tool's result: its envelope (decoded), the raw structuredContent, isError
func (e *tenv) call(tool string, args any) (map[string]any, []byte, bool) {
	e.t.Helper()
	a, _ := json.Marshal(args)
	p, _ := json.Marshal(map[string]any{"name": tool, "arguments": json.RawMessage(a)})
	res, rerr := e.s.callTool(context.Background(), p)
	if rerr != nil {
		e.t.Fatalf("%s: rpc error %v", tool, rerr.Message)
	}
	m := res.(map[string]any)
	raw := []byte(m["structuredContent"].(json.RawMessage))
	text := m["content"].([]map[string]any)[0]["text"].(string)
	if text != string(raw) {
		e.t.Fatalf("%s: the text block is not the structuredContent", tool)
	}
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		e.t.Fatalf("%s: %v", tool, err)
	}
	return env, raw, m["isError"].(bool)
}

func errCode(env map[string]any) string {
	if e, ok := env["error"].(map[string]any); ok {
		return fmt.Sprint(e["code"])
	}
	return ""
}

// ---- a small JSON Schema validator (the subset schemaOf writes) --------------------------------

func validate(s map[string]any, v any, path string) []string {
	var errs []string
	typ := s["type"]
	ok := func(t string) bool {
		switch t {
		case "object":
			_, b := v.(map[string]any)
			return b
		case "array":
			_, b := v.([]any)
			return b
		case "string":
			_, b := v.(string)
			return b
		case "boolean":
			_, b := v.(bool)
			return b
		case "number":
			_, b := v.(float64)
			return b
		case "integer":
			f, b := v.(float64)
			return b && f == float64(int64(f))
		case "null":
			return v == nil
		}
		return false
	}
	switch t := typ.(type) {
	case string:
		if !ok(t) {
			return []string{path + ": not " + t}
		}
	case []any:
		any := false
		for _, x := range t {
			any = any || ok(x.(string))
		}
		if !any {
			return []string{path + ": wrong type"}
		}
	}
	if m, isObj := v.(map[string]any); isObj {
		props, _ := s["properties"].(map[string]any)
		if req, ok := s["required"].([]any); ok {
			for _, r := range req {
				if _, has := m[r.(string)]; !has {
					errs = append(errs, path+": missing "+r.(string))
				}
			}
		}
		for k, x := range m {
			if ps, ok := props[k].(map[string]any); ok {
				errs = append(errs, validate(ps, x, path+"."+k)...)
			} else if ap, ok := s["additionalProperties"].(map[string]any); ok {
				errs = append(errs, validate(ap, x, path+"."+k)...)
			} else if s["additionalProperties"] == false {
				errs = append(errs, path+": unexpected "+k)
			}
		}
	}
	if a, isArr := v.([]any); isArr {
		if it, ok := s["items"].(map[string]any); ok {
			for i, x := range a {
				errs = append(errs, validate(it, x, fmt.Sprintf("%s[%d]", path, i))...)
			}
		}
	}
	return errs
}

// schemaJSON: a schema through JSON (as a client sees it)
func schemaJSON(s schema) map[string]any {
	b, _ := json.Marshal(s)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

func toolNames(l []map[string]any) []string {
	var out []string
	for _, t := range l {
		out = append(out, t["name"].(string))
	}
	sort.Strings(out)
	return out
}

var _ = reflect.TypeOf

func tcliReq(a []string) tcli.Req { return tcli.Req{Argv: a} }

type regexpT = regexp.Regexp

func regexpMust(s string) *regexp.Regexp { return regexp.MustCompile(s) }
