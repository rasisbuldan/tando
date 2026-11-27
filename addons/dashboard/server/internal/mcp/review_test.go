package mcp

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// Tests from the security review of phases 0 and 1 (review-mcp-p01.md): each finding's exploit
// input, which must fail now.

func logJSON(us int64, msg string) string {
	b, _ := json.Marshal(map[string]any{"usec": us, "src": "app", "level": "info", "msg": msg})
	return string(b)
}

// pemLines: a 22-line RSA key
func pemLines() []string {
	ls := []string{"-----BEGIN RSA PRIVATE KEY-----"}
	for i := 0; i < 20; i++ {
		ls = append(ls, fmt.Sprintf("MIIEpAIBAAKCAQEA%048dZZ", i))
	}
	return append(ls, "-----END RSA PRIVATE KEY-----")
}

// logServer: a fake `tando logs` over these lines: -n, --until @S, --grep (fixed)
func logServer(all []string) func([]string) ([]byte, bool) {
	return func(argv []string) ([]byte, bool) {
		if argv[0] != "logs" {
			return nil, false
		}
		n, until, grep := 50, int64(1<<62), ""
		for i, a := range argv {
			switch a {
			case "-n":
				fmt.Sscan(argv[i+1], &n)
			case "--grep":
				grep = argv[i+1]
			case "--until":
				fmt.Sscan(strings.TrimPrefix(argv[i+1], "@"), &until)
				until *= 1e6
			}
		}
		var sel []string
		for _, l := range all {
			var j struct {
				Usec int64
				Msg  string
			}
			_ = json.Unmarshal([]byte(l), &j)
			if j.Usec <= until && (grep == "" || strings.Contains(j.Msg, grep)) {
				sel = append(sel, l)
			}
		}
		if len(sel) > n {
			sel = sel[len(sel)-n:]
		}
		return []byte(strings.Join(sel, "\n") + "\n"), true
	}
}

func noKeyBody(t *testing.T, what string, raw []byte) {
	t.Helper()
	if strings.Contains(string(raw), "MIIEpAIBAAKCAQEA") || strings.Contains(string(raw), "0000ZZ") {
		t.Fatalf("%s: key text reached the result: %.600s", what, raw)
	}
}

// B1: a PEM block whose BEGIN is outside the window is masked all the same
func TestReviewB1PEMWindow(t *testing.T) {
	e := newEnv(t, confOne)
	var all []string
	sec := int64(1795490000)
	for i := 0; i < 30; i++ {
		all = append(all, logJSON((sec+int64(i))*1e6, fmt.Sprintf("request %d ok", i)))
	}
	for i, l := range pemLines() {
		all = append(all, logJSON((sec+100+int64(i))*1e6, l))
	}
	all = append(all, logJSON((sec+200)*1e6, "after the key"))
	e.f.dyn = logServer(all)
	// n smaller than the block
	for _, n := range []int{3, 5, 12, 22} {
		_, raw, _ := e.call("logs_fetch", map[string]any{"app": "shop", "n": n})
		noKeyBody(t, fmt.Sprintf("logs_fetch n=%d", n), raw)
	}
	// a search on the body's text, fixed and regex
	_, raw, _ := e.call("logs_search", map[string]any{"app": "shop", "query": "MIIEpAIBAAKCAQEA"})
	noKeyBody(t, "logs_search body", raw)
	_, raw, _ = e.call("logs_search", map[string]any{"app": "shop", "query": "^[A-Za-z0-9+/]{40,}$", "regex": true})
	noKeyBody(t, "logs_search regex", raw)
	// a page boundary inside the block: every page, walked with next_cursor
	cur := ""
	for page := 0; page < 20; page++ {
		args := map[string]any{"app": "shop", "n": 4}
		if cur != "" {
			args["cursor"] = cur
		}
		env, raw, _ := e.call("logs_fetch", args)
		noKeyBody(t, fmt.Sprintf("page %d", page), raw)
		c, _ := env["next_cursor"].(string)
		if c == "" {
			break
		}
		cur = c
	}
	// a sample that starts mid-block (error_get)
	var raws []rawLine
	for _, l := range pemLines()[8:] {
		raws = append(raws, rawLine{src: "app", text: l})
	}
	maskLines(raws, &Redactor{})
	for _, l := range raws {
		if strings.Contains(l.text, "MIIE") || strings.Contains(l.text, "ZZ") {
			t.Fatalf("a sample from the middle of a block: %q", l.text)
		}
	}
	// a hex digest is not a key body
	if keyBody("1234567890abcdef1234567890abcdef12345678") || !keyBody("MIIEpAIBAAKCAQEA000000000000000000000000000000ZZ") {
		t.Fatal("keyBody")
	}
}

// S1: a masked match leaves no trace: the same answer as no match at all, whatever the pattern
// (no flag, no count, no matched_more, no cursor); regex searches have their own lower limit
func TestReviewS1Oracle(t *testing.T) {
	e := newEnv(t, confOne)
	line := logJSON(1795490000*1e6, "login password=hunter2 ok")
	var lines []string
	for i := 0; i < 60; i++ {
		lines = append(lines, logJSON(int64(1795490000+i)*1e6, "login password=hunter2 ok"))
	}
	_ = line
	e.f.dyn = func(argv []string) ([]byte, bool) {
		if argv[0] != "logs" {
			return nil, false
		}
		q := ""
		for i, a := range argv {
			if a == "--grep" {
				q = argv[i+1]
			}
		}
		if regexpMust(q).MatchString("login password=hunter2 ok") {
			return []byte(strings.Join(lines, "\n") + "\n"), true
		}
		return []byte(""), true
	}
	var answers []string
	for _, q := range []string{"password=[a-m]", "password=[n-z]", "password=h[t-z]", "password=zz"} {
		env, raw, _ := e.call("logs_search", map[string]any{"app": "shop", "query": q, "regex": true, "n": 5})
		if errCode(env) != "" {
			t.Fatalf("%s: %s", q, raw)
		}
		delete(env, "as_of")
		b, _ := json.Marshal(env)
		answers = append(answers, strings.ReplaceAll(string(b), q, "Q"))
	}
	for i := 1; i < len(answers); i++ {
		if answers[i] != answers[0] {
			t.Fatalf("a masked match and no match differ:\n%s\n%s", answers[0], answers[i])
		}
	}
	// the 6th regex search in a minute is refused; fixed-text searches have their own 20
	if env, _, _ := e.call("logs_search", map[string]any{"app": "shop", "query": "x+", "regex": true}); errCode(env) != "" {
		t.Fatalf("the 5th: %v", env)
	}
	if env, _, _ := e.call("logs_search", map[string]any{"app": "shop", "query": "x+", "regex": true}); errCode(env) != ecRateLimited {
		t.Fatalf("the 6th regex search: %v", env)
	}
	if env, _, _ := e.call("logs_search", map[string]any{"app": "shop", "query": "login"}); errCode(env) != "" {
		t.Fatalf("a fixed search after them: %v", env)
	}
}
