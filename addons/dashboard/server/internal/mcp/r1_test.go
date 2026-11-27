package mcp

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// the R1 fixtures: the CLI's JSON as the spec's shapes give it (N3: errors with sample; N4:
// requests errors), until feat/mcp-cli's fixtures land in test/fixtures/json
func r1Env(t *testing.T) *tenv {
	e := newEnv(t, confOne)
	f := e.f
	f.out["logs shop -H web-1 --json -n 150"] = fixture(t, "logs.jsonl")
	f.out["logs shop -H web-1 --json -n 5000 --grep TypeError"] = grepFixture(t, "TypeError")
	f.out["logs shop -H web-1 --json -n 5000 --grep hunter2"] = grepFixture(t, "hunter2")
	f.out["requests summary shop --json -H web-1 --since 15m"] = fixture(t, "requests.sample.json")
	f.out["requests summary shop --json -H web-1 --since 24h"] = fixture(t, "requests.sample.json")
	f.out["requests summary shop --json -H web-1 --since 1h"] = fixture(t, "requests.sample.json")
	f.out["errors shop --json -H web-1 --since 1h -n 200"] = fixture(t, "errors-sample.json")
	f.out["requests errors shop --json -H web-1 --since 1h -n 30"] = fixture(t, "requests-errors.json")
	f.out["errors shop --json -H web-1 --since 24h -n 200"] = fixture(t, "errors-sample.json")
	f.out["errors shop --json -H web-1 --since 7d -n 200"] = fixture(t, "errors-sample.json")
	return e
}

// grepFixture: the lines of logs.jsonl whose message contains s (what the server's --grep does)
func grepFixture(t *testing.T, s string) []byte {
	var out []string
	for _, l := range strings.Split(string(fixture(t, "logs.jsonl")), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(l), &m) == nil && strings.Contains(fmt.Sprint(m["msg"]), s) {
			out = append(out, l)
		}
	}
	return []byte(strings.Join(out, "\n") + "\n")
}

var r1Cases = []struct {
	name, tool string
	args       map[string]any
}{
	{"logs_fetch", "logs_fetch", map[string]any{"app": "shop"}},
	{"logs_search", "logs_search", map[string]any{"app": "shop", "query": "TypeError"}},
	{"logs_search_masked", "logs_search", map[string]any{"app": "shop", "query": "hunter2"}},
	{"requests", "requests", map[string]any{"app": "shop"}},
	{"requests_errors", "requests_errors", map[string]any{"app": "shop"}},
	{"errors_list", "errors_list", map[string]any{"app": "shop"}},
	{"error_get_exception", "error_get", map[string]any{"app": "shop", "fingerprint": "0a1b2c3d"}},
	{"error_get_http", "error_get", map[string]any{"app": "shop", "fingerprint": string(pathFinger("GET /api/items/:n"))}},
	{"error_get_deploy", "error_get", map[string]any{"app": "shop", "fingerprint": "d:20261115-101010"}},
	{"error_get_alert", "error_get", map[string]any{"app": "api", "fingerprint": "a:api:down"}},
}

func TestR1Goldens(t *testing.T) {
	for _, tc := range r1Cases {
		t.Run(tc.name, func(t *testing.T) {
			e := r1Env(t)
			if tc.name == "error_get_alert" {
				_ = writeConf(e.dir+"/mcp.conf", confOne+"app.web-1/api = logs\n")
				e.f.out["snapshot --json -H web-1 --app api"] = e.f.out["snapshot --json -H web-1 --app shop"]
				e.f.out["health api --json -H web-1"] = e.f.out["health shop --json -H web-1"]
			}
			env, raw, _ := e.call(tc.tool, tc.args)
			tool := e.s.byName[tc.tool]
			if errs := validate(schemaJSON(outputSchema(tool.Data)), env, "$"); len(errs) > 0 {
				t.Fatalf("outputSchema: %v\n%s", errs, raw)
			}
			if len(raw) > tool.Budget {
				t.Errorf("%d bytes over the budget %d", len(raw), tool.Budget)
			}
			golden(t, tc.name, raw)
		})
	}
}

func lines(env map[string]any) []map[string]any {
	var out []map[string]any
	d, _ := env["data"].(map[string]any)
	ls, _ := d["lines"].([]any)
	for _, l := range ls {
		out = append(out, l.(map[string]any))
	}
	return out
}

// 7.4: sanitise, mask (across the lines of one source: a PEM block), fold, then cut
func TestLogPipeline(t *testing.T) {
	e := r1Env(t)
	env, raw, _ := e.call("logs_fetch", map[string]any{"app": "shop"})
	s := string(raw)
	for _, secret := range []string{"hunter2", "MIIEowIBAAKCAQEA", "b3BlbnNzaC1rZXk", "\\u001b", "‮", "token=abc", "token=def"} {
		if strings.Contains(s, secret) {
			t.Errorf("%q reached the result", secret)
		}
	}
	ls := lines(env)
	var texts []string
	for _, l := range ls {
		texts = append(texts, fmt.Sprint(l["untrusted_text"]))
	}
	all := strings.Join(texts, "|")
	// the key block: its BEGIN line, the key line and the END line are masked; a line of another
	// source in the middle (the job) is not; the line after END is plain again
	if !strings.Contains(all, "[masked:pem]|nightly started|[masked:pem]|after the key") {
		t.Errorf("PEM block across lines: %s", all)
	}
	// mask before fold: token=abc and token=def are both [masked:secret] and fold into one
	var folded map[string]any
	for _, l := range ls {
		if strings.HasPrefix(fmt.Sprint(l["untrusted_text"]), "token=[masked:secret]") {
			folded = l
		}
	}
	if folded == nil || folded["repeats"] != float64(2) {
		t.Errorf("masked lines that became equal are folded: %v", folded)
	}
	// the three TypeError lines are one with repeats 3
	n := 0
	for _, l := range ls {
		if l["untrusted_text"] == "TypeError: x is null" {
			n++
			if l["repeats"] != float64(3) {
				t.Errorf("repeats %v", l["repeats"])
			}
		}
	}
	if n != 1 || env["masked"].(float64) < 5 || env["dropped_fields"].(float64) < 1 {
		t.Fatalf("folded %d, masked %v, dropped %v", n, env["masked"], env["dropped_fields"])
	}
	// a 100-line cap on an unterminated block
	var raws []rawLine
	raws = append(raws, rawLine{src: "app", text: "-----BEGIN PRIVATE KEY-----"})
	for i := 0; i < 150; i++ {
		raws = append(raws, rawLine{src: "app", text: "AAAA" + strconv.Itoa(i)})
	}
	maskLines(raws, &Redactor{})
	if raws[100].text != "[masked:pem]" || raws[101].text != "AAAA100" {
		t.Fatalf("the cap: %q %q", raws[100].text, raws[101].text)
	}
	// a secret that crosses line_chars is masked whole; the cut never splits a mask
	var long []rawLine
	long = append(long, rawLine{us: 1e15, src: "app", level: "info", text: strings.Repeat("x", 30) + " password=" + strings.Repeat("S", 80) + " tail"})
	maskLines(long, &Redactor{})
	got := fold(long, 45, nil)[0].UntrustedText
	if strings.Contains(string(got), "SSS") || (strings.Contains(string(got), "[mask") && !strings.Contains(string(got), "[masked:secret]")) {
		t.Fatalf("cut: %q", got)
	}
}

// logs_search: a line whose only match is inside a masked secret is neither shown nor counted
func TestSearchMasked(t *testing.T) {
	e := r1Env(t)
	env, raw, _ := e.call("logs_search", map[string]any{"app": "shop", "query": "hunter2"})
	d := env["data"].(map[string]any)
	if d["matched"] != float64(0) || d["matched_masked"] != true || len(lines(env)) != 0 || strings.Contains(string(raw), "hunter2\"") && strings.Contains(string(raw), "postgres://shop:hunter2") {
		t.Fatalf("%s", raw)
	}
	env, _, _ = e.call("logs_search", map[string]any{"app": "shop", "query": "TypeError"})
	d = env["data"].(map[string]any)
	if d["matched"] != float64(3) || d["matched_masked"] != false || len(lines(env)) != 1 {
		t.Fatalf("%v", d)
	}
	// 20 searches a minute per app
	for i := 0; i < 18; i++ {
		e.call("logs_search", map[string]any{"app": "shop", "query": "TypeError"})
	}
	env, _, _ = e.call("logs_search", map[string]any{"app": "shop", "query": "TypeError"})
	if errCode(env) != ecRateLimited || env["error"].(map[string]any)["lifts_at"] == nil {
		t.Fatalf("the 21st search: %v", env)
	}
	for _, q := range []string{"", "-f", "a\nb", strings.Repeat("x", 257)} {
		e2 := r1Env(t)
		if env, _, _ := e2.call("logs_search", map[string]any{"app": "shop", "query": q}); errCode(env) != ecInvalidArg {
			t.Errorf("query %q: %v", q, env)
		}
	}
}

// the log cursor (5.2): 2,000 lines in one second come back once each, in order; a walk ends
// cleanly (truncated, no cursor, a hint) past 5,000
func TestCursorWalk(t *testing.T) {
	for _, total := range []int{2000, 7000} {
		e := newEnv(t, confOne)
		var all []string
		sec := int64(1795490000)
		for i := 0; i < total; i++ {
			us := sec*1e6 + int64(i)*100 // all in one second (2,000) or a few (7,000)
			all = append(all, fmt.Sprintf(`{"usec":%d,"src":"app","level":"info","msg":"line %05d"}`, us, i))
		}
		reUntil := regexp.MustCompile(`--until @([0-9]+)`)
		e.f.dyn = func(argv []string) ([]byte, bool) {
			if argv[0] != "logs" {
				return nil, false
			}
			k := strings.Join(argv, " ")
			n, _ := strconv.Atoi(argv[6])
			lim := int64(1 << 62)
			if m := reUntil.FindStringSubmatch(k); m != nil {
				u, _ := strconv.ParseInt(m[1], 10, 64)
				lim = u * 1e6 // journalctl --until: entries up to that time
			}
			var sel []string
			for _, l := range all {
				var j struct{ Usec int64 }
				_ = json.Unmarshal([]byte(l), &j)
				if j.Usec <= lim {
					sel = append(sel, l)
				}
			}
			if len(sel) > n {
				sel = sel[len(sel)-n:]
			}
			return []byte(strings.Join(sel, "\n") + "\n"), true
		}
		seen := map[string]int{}
		cur := ""
		pages, ended := 0, false
		start := time.Now()
		for pages < 200 {
			args := map[string]any{"app": "shop", "n": 500, "max_bytes": 32768}
			if cur != "" {
				args["cursor"] = cur
			}
			env, raw, isErr := e.call("logs_fetch", args)
			if isErr {
				t.Fatalf("page %d: %s", pages, raw)
			}
			pages++
			for _, l := range lines(env) {
				seen[fmt.Sprint(l["untrusted_text"])]++
			}
			c, _ := env["next_cursor"].(string)
			if c == "" {
				ended = env["truncated"] == true || len(seen) == total
				if total > 5000 && !(env["truncated"] == true && strings.Contains(fmt.Sprint(env["hints"]), "narrow")) {
					t.Fatalf("past 5,000 the walk must end with truncated and a hint: %s", raw[:300])
				}
				break
			}
			cur = c
		}
		for k, n := range seen {
			if n != 1 {
				t.Fatalf("%s shown %d times", k, n)
			}
		}
		if total == 2000 && len(seen) != 2000 {
			t.Fatalf("%d of 2000 lines came back in %d pages", len(seen), pages)
		}
		if total == 7000 && (len(seen) < 4000 || len(seen) > 5000) {
			t.Fatalf("7000: %d lines before the end", len(seen))
		}
		if !ended {
			t.Fatalf("the walk did not end (%d pages)", pages)
		}
		if time.Since(start) > 20*time.Second {
			t.Fatalf("slow: %v", time.Since(start))
		}
		// a cursor with other filters is invalid_arg
		if cur != "" {
			env, _, _ := e.call("logs_fetch", map[string]any{"app": "shop", "level": "err", "cursor": cur})
			if errCode(env) != ecInvalidArg {
				t.Fatalf("a cursor with another filter: %v", env)
			}
		}
	}
}

func TestLogRate(t *testing.T) {
	e := r1Env(t)
	_ = writeConf(e.dir+"/mcp.conf", confOne+"limit.log_kb_per_minute = 16\n")
	n := 0
	for i := 0; i < 40; i++ {
		env, _, _ := e.call("logs_fetch", map[string]any{"app": "shop"})
		if errCode(env) == ecRateLimited {
			break
		}
		n++
	}
	if n == 0 || n == 40 {
		t.Fatalf("the log text limit: %d calls before rate_limited", n)
	}
}

func TestErrorsList(t *testing.T) {
	e := r1Env(t)
	env, raw, _ := e.call("errors_list", map[string]any{"app": "shop"})
	d := env["data"].(map[string]any)
	c := d["counts"].(map[string]any)
	if c["exception"] != float64(2) || c["http_5xx"] != float64(1) || d["window"] != "24h" {
		t.Fatalf("%s", raw)
	}
	kinds := map[string]bool{}
	for _, it := range d["items"].([]any) {
		m := it.(map[string]any)
		kinds[m["kind"].(string)] = true
		fp := m["fingerprint"].(string)
		if !validFinger(fp) {
			t.Errorf("fingerprint %q", fp)
		}
		g, _, isErr := e.call("error_get", map[string]any{"app": "shop", "fingerprint": fp})
		if isErr {
			t.Errorf("error_get %s: %v", fp, g["error"])
		}
	}
	if !kinds["exception"] || !kinds["http_5xx"] {
		t.Fatalf("kinds %v", kinds)
	}
	env, _, _ = e.call("errors_list", map[string]any{"app": "shop", "kinds": []string{"http_5xx"}, "since": "1h"})
	if d := env["data"].(map[string]any); d["window"] != "1h" && errCode(env) == "" {
		t.Fatalf("window for 1h: %v", d)
	}
	g, raw, _ := e.call("error_get", map[string]any{"app": "shop", "fingerprint": "0a1b2c3d"})
	if strings.Contains(string(raw), "hunter2") || len(g["data"].(map[string]any)["untrusted_sample"].([]any)) != 4 {
		t.Fatalf("sample: %s", raw)
	}
	for _, bad := range []string{"zz", "h:xyz", "d:2026", "a:Shop:x", "0a1b2c3"} {
		if env, _, _ := e.call("error_get", map[string]any{"app": "shop", "fingerprint": bad}); errCode(env) != ecInvalidArg {
			t.Errorf("%s: %v", bad, env)
		}
	}
	if env, _, _ := e.call("error_get", map[string]any{"app": "shop", "fingerprint": "ffffffff"}); errCode(env) != ecNotFound {
		t.Errorf("unknown: %v", env)
	}
}
