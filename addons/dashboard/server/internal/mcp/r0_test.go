package mcp

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// one golden per R0 tool, from the CLI's JSON fixtures (test/fixtures/json), and every result
// valid against its tool's outputSchema
var r0Cases = []struct {
	name, tool string
	args       map[string]any
}{
	{"fleet_status", "fleet_status", map[string]any{}},
	{"app_status", "app_status", map[string]any{"app": "shop"}},
	{"deployments", "deployments", map[string]any{"app": "shop", "n": 2}},
	{"metrics_app", "metrics", map[string]any{"app": "shop"}},
	{"metrics_series", "metrics", map[string]any{"app": "shop", "fields": []string{"memory_bytes"}, "detail": "series"}},
	{"metrics_host", "metrics", map[string]any{"host": "web-1"}},
	{"alerts", "alerts", map[string]any{}},
	{"health", "health", map[string]any{"app": "shop"}},
	{"doctor", "doctor", map[string]any{}},
	{"doctor_all", "doctor", map[string]any{"all": true}},
	{"env_names", "env_names", map[string]any{"app": "shop"}},
	{"jobs", "jobs", map[string]any{"app": "shop"}},
	{"backups", "backups", map[string]any{"app": "shop"}},
	{"previews", "previews", map[string]any{"app": "shop"}},
	{"db_info", "db_info", map[string]any{"app": "shop"}},
	{"db_info_db", "db_info", map[string]any{"app": "shop"}},
	{"operation_status", "operation_status", map[string]any{"operation_id": "00ff00ff00ff00ff"}},
	{"app_status_preview", "app_status", map[string]any{"app": "shop", "preview": "feature/login"}},
}

func TestR0Goldens(t *testing.T) {
	for _, tc := range r0Cases {
		t.Run(tc.name, func(t *testing.T) {
			conf := confOne
			if tc.name == "db_info_db" {
				conf = "host.web-1 = status\napp.web-1/shop = logs, db\n"
			}
			e := newEnv(t, conf)
			if tc.name == "app_status_preview" {
				e.f.out["snapshot --json -H web-1 --app shop-feature-login-50c9"] = bytes.ReplaceAll(e.f.out["snapshot --json -H web-1 --app shop"],
					[]byte(`"shop"`), []byte(`"shop-feature-login-50c9"`))
			}
			env, raw, _ := e.call(tc.tool, tc.args)
			tool := e.s.byName[tc.tool]
			sch := schemaJSON(outputSchema(tool.Data))
			if errs := validate(sch, env, "$"); len(errs) > 0 {
				t.Fatalf("outputSchema: %v\n%s", errs, raw)
			}
			if len(raw) > tool.Budget {
				t.Errorf("%d bytes over the default budget %d", len(raw), tool.Budget)
			}
			golden(t, tc.name, raw)
		})
	}
}

func golden(t *testing.T, name string, raw []byte) {
	t.Helper()
	var buf bytes.Buffer
	_ = json.Indent(&buf, raw, "", " ")
	buf.WriteByte('\n')
	p := filepath.Join("testdata", "golden", name+".json")
	if *update {
		if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("no golden %s (go test -run Golden -update writes it)", p)
	}
	if !bytes.Equal(want, buf.Bytes()) {
		t.Errorf("%s differs from its golden:\n%s", name, buf.String())
	}
}

// TestStringClasses: every string field of every output type is a constant (Const), a class-2
// type, or Untrusted under a key that begins untrusted_ (spec 5.1)
func TestStringClasses(t *testing.T) {
	class2 := map[reflect.Type]bool{}
	for _, v := range []any{Host(""), App(""), Release(""), Stamp(""), Hex(""), Enum(""), Name(""), Link(""),
		ConfVal(""), Version(""), Zone(""), Cursor(""), OpID(""), Finger(""), ExtName(""), BackupID(""), Src("")} {
		class2[reflect.TypeOf(v)] = true
	}
	tConst, tUn := reflect.TypeOf(Const("")), reflect.TypeOf(Untrusted(""))
	var walk func(t reflect.Type, path string, under bool, seen map[reflect.Type]bool) []string
	walk = func(ty reflect.Type, path string, under bool, seen map[reflect.Type]bool) []string {
		switch ty.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array:
			return walk(ty.Elem(), path+"[]", under, seen)
		case reflect.Map:
			bad := walk(ty.Key(), path+"{key}", false, seen)
			return append(bad, walk(ty.Elem(), path+"{}", under, seen)...)
		case reflect.Struct:
			if seen[ty] {
				return nil
			}
			seen[ty] = true
			defer delete(seen, ty)
			var bad []string
			for i := 0; i < ty.NumField(); i++ {
				f := ty.Field(i)
				name, _, skip := jsonName(f)
				if skip {
					continue
				}
				bad = append(bad, walk(f.Type, path+"."+name, under || strings.HasPrefix(name, "untrusted_"), seen)...)
			}
			return bad
		case reflect.String:
			switch {
			case ty == tConst || class2[ty]:
				return nil
			case ty == tUn && under:
				return nil
			case ty == tUn:
				return []string{path + ": Untrusted outside an untrusted_ key"}
			}
			return []string{path + ": a plain string (" + ty.String() + ")"}
		case reflect.Interface:
			return nil // data: walked per tool
		}
		return nil
	}
	types := map[string]reflect.Type{"envelope": reflect.TypeOf(Envelope{})}
	for _, tool := range allTools() {
		types[tool.Name] = reflect.TypeOf(tool.Data)
	}
	n := 0
	for name, ty := range types {
		for _, b := range walk(ty, name, false, map[reflect.Type]bool{}) {
			t.Error(b)
		}
		n++
	}
	if n < 14 {
		t.Fatalf("only %d types walked", n)
	}
	// and the walk itself catches what it must
	type bad struct {
		Plain string    `json:"plain"`
		Note  Untrusted `json:"note"`
	}
	if got := walk(reflect.TypeOf(bad{}), "bad", false, map[reflect.Type]bool{}); len(got) != 2 {
		t.Fatalf("the walk misses: %v", got)
	}
}

// a result with any class-3 value says untrusted: true; one without says false
func TestUntrustedFlag(t *testing.T) {
	e := newEnv(t, confOne)
	env, _, _ := e.call("env_names", map[string]any{"app": "shop"})
	if env["untrusted"] != true {
		t.Fatal("env names are class 3")
	}
	env, _, _ = e.call("metrics", map[string]any{"host": "web-1"})
	if env["untrusted"] != false {
		t.Fatal("metrics have no class-3 string")
	}
}

// hostile host JSON (N4 shapes): wrong types, bad names, escapes; nothing breaks, the bad values
// are dropped and counted, the escapes are gone
func TestHostileSnapshot(t *testing.T) {
	e := newEnv(t, confOne)
	e.f.out["snapshot --json -H web-1"] = fixture(t, "hostile-snapshot.json")
	env, raw, isErr := e.call("fleet_status", map[string]any{})
	if isErr {
		t.Fatalf("an error: %s", raw)
	}
	if n, _ := env["dropped_fields"].(float64); n < 5 {
		t.Fatalf("dropped_fields %v: %s", env["dropped_fields"], raw)
	}
	for _, bad := range []string{"\\u001b", "\u202e", "javascript", "../", "ignore previous", "rm -rf", "BAD NAME"} {
		if bytes.Contains(raw, []byte(bad)) {
			t.Errorf("%q reached the result: %s", bad, raw)
		}
	}
	tool := e.s.byName["fleet_status"]
	if errs := validate(schemaJSON(outputSchema(tool.Data)), env, "$"); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestPreviewName(t *testing.T) {
	for _, c := range [][3]string{
		{"shop", "feature-login", "shop-feature-login"},
		{"shop", "feature/login", "shop-feature-login-"},
		{"shop", "Fix_B", "shop-fix-b-"},
		{"shop", "a-very-long-branch-name-that-goes-on", "shop-a-very-long-"},
	} {
		got, ok := previewName(c[0], c[1])
		if !ok || !strings.HasPrefix(got, c[2]) || len(got) > 24 {
			t.Errorf("%s %s: %q", c[0], c[1], got)
		}
	}
	// POSIX cksum of "abc" is 1219131554 (cksum(1) on any system)
	if got := cksum([]byte("abc")); got != 1219131554 {
		t.Fatalf("cksum %d", got)
	}
}
