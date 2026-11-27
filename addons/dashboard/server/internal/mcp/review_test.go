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
