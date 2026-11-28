package sqlsplit

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// Agent mode (srv/studio agent.go; the MCP's db_query and db_schema): the lexical half of its
// extra refusals, on top of ReadOnly and Scope. The plan half (srv/studio scope.go) runs the
// same name check on every expression the server's plan prints, so a name hidden from this scan
// (a view's, an inlined SQL function's) is still seen there.

// agentQuery: what may start a statement in agent mode, and what an agent's EXPLAIN may explain.
// No SET, RESET or SHOW: they have no plan, and the agent's one statement gains nothing from them.
var agentQuery = map[string]bool{"select": true, "with": true, "values": true, "table": true}

// AgentReadOnly: ReadOnly, and a statement that is a query (SELECT, WITH, VALUES, TABLE) or an
// EXPLAIN of one, without SETTINGS (it prints the server's non-default settings), and without an
// INTO anywhere (SELECT ... INTO makes a table; no query of an agent's needs the word).
func AgentReadOnly(stmt string) bool {
	if !ReadOnly(stmt) {
		return false
	}
	w := Words(stmt, 1)
	if len(w) != 1 {
		return false
	}
	if w[0] == "explain" {
		inner, off := ExplainTarget(stmt)
		if inner == "" {
			return false
		}
		opts := false
		idents(stmt[:off], func(o string, _ int) bool { opts = strings.EqualFold(o, "settings"); return !opts })
		if opts {
			return false
		}
		if w = Words(inner, 1); len(w) != 1 {
			return false
		}
	}
	if !agentQuery[w[0]] {
		return false
	}
	into := false
	idents(stmt, func(o string, _ int) bool { into = strings.EqualFold(o, "into"); return !into })
	return !into
}

// agentRefused: functions agent mode refuses when called (a column of the same name is fine:
// schema_migrations.version), besides AgentName
var agentRefused = map[string]string{
	// one call builds a value of any size before any cap of the studio's sees it (the host's
	// strict overcommit is the control; this is defence in depth)
	"repeat":     "a function that can build a huge value (refused for agents)",
	"lpad":       "a function that can build a huge value (refused for agents)",
	"rpad":       "a function that can build a huge value (refused for agents)",
	"array_fill": "a function that can build a huge value (refused for agents)",
	// what the server is and where: not the app's data
	"version": "the server's version (refused for agents)", "inet_server_addr": "the server's address (refused for agents)",
	"inet_server_port": "the server's address (refused for agents)", "uuid_generate_v1": "a UUID holding the server's MAC address (refused for agents)",
	"uuid_generate_v1mc": "a UUID of the server's clock (refused for agents)",
}

// AgentName says why agent mode refuses a name (lowercased, unquoted) that the dashboard's
// studio allows, or "": a wait (pg_sleep*), an advisory lock (an injected loop could hold the
// app's own lock), the functions that run SQL given as text or change the session (which
// ReadOnly refuses as written and the plan half refuses as the plan prints them).
func AgentName(w string) string {
	w = strings.ToLower(w)
	switch {
	case strings.HasPrefix(w, "pg_sleep"):
		return "a function that waits (refused for agents)"
	case strings.HasPrefix(w, "pg_advisory"), strings.HasPrefix(w, "pg_try_advisory"):
		return "an advisory lock function (refused for agents)"
	case refusedCalls[w]:
		return "a function that runs SQL given as text or changes the session"
	case w == `u&"`:
		return "a U& identifier (its escapes could spell any name)"
	}
	return ""
}

// AgentCall: why agent mode refuses a call of the function w (AgentName or agentRefused), or ""
func AgentCall(w string) string {
	if why := AgentName(w); why != "" {
		return why
	}
	return agentRefused[strings.ToLower(w)]
}

// isCall: the identifier at i is followed by '(' (a quoted one too)
func isCall(s string, i int) bool {
	j := i
	if s[j] == '"' {
		j = skipQuote(s, j+1, '"', false)
	} else {
		_, j = word(s, j)
	}
	j = skipSpace(s, j)
	return j < len(s) && s[j] == '('
}

// SeriesCap: the most rows a generate_series with literal bounds may make in agent mode
const SeriesCap = 1000000

// AgentScope: Scope, then the first name AgentName refuses, then a generate_series whose
// literal bounds make more than SeriesCap rows (as Scope: the name as written, why, its byte
// offset in stmt). A bound that is not a literal is not judged here: the plan prints a folded
// constant, which this same check reads there; a column's value is left to the clock.
func AgentScope(stmt string) (name, why string, at int) {
	if name, why, at = Scope(stmt); name != "" {
		return name, why, at
	}
	idents(stmt, func(w string, i int) bool {
		if why = AgentName(w); why != "" {
			name, at = w, i
			return false
		}
		if why = agentRefused[strings.ToLower(w)]; why != "" && isCall(stmt, i) {
			name, at = w, i
			return false
		}
		why = ""
		if g := grows[strings.ToLower(w)]; g != nil && isCall(stmt, i) {
			if why = g(callArgs(stmt, strings.IndexByte(stmt[i:], '(')+i)); why != "" {
				name, at = w, i
				return false
			}
		}
		if padTypes[strings.ToLower(w)] && isCall(stmt, i) && padTooBig(stmt, i) {
			name, at, why = w, i, "a char(n) or bit(n) type of more than 10,000 (a cast pads every value to it; refused for agents)"
			return false
		}
		if strings.EqualFold(w, "generate_series") && seriesTooBig(stmt, i) {
			name, at, why = w, i, "a series of more than 1,000,000 rows (refused for agents)"
			return false
		}
		return true
	})
	return name, why, at
}

// seriesTooBig: the call to generate_series at i has numeric literal arguments that make more
// than SeriesCap rows, or a literal bound beyond it (whatever the other bound is)
func seriesTooBig(s string, i int) bool {
	if !isCall(s, i) {
		return false
	}
	args := callArgs(s, strings.IndexByte(s[i:], '(')+i)
	if len(args) < 2 {
		return false
	}
	start, ok1 := literalNum(args[0])
	stop, ok2 := literalNum(args[1])
	step, ok3 := 1.0, true
	if len(args) > 2 {
		step, ok3 = literalNum(args[2])
	}
	if ok1 && ok2 && ok3 && step != 0 {
		return (stop-start)/step > SeriesCap
	}
	return ok1 && (start > SeriesCap || start < -SeriesCap) || ok2 && (stop > SeriesCap || stop < -SeriesCap)
}

// grows: functions whose one C loop can build a value far larger than their input, with no look
// at a cancel (re-review RB1: under MemoryHigh such a loop is throttled for as long as it runs).
// Each says why its arguments are refused, or "". A text the check cannot read (not a literal)
// is refused: it could say anything.
var grows = map[string]func(args []string) string{
	// format('%1000000000s', x), format('%*s', n, x): a width or precision over 1,000, or from
	// an argument
	"format": func(a []string) string {
		if len(a) == 0 {
			return ""
		}
		f, ok := literalStr(a[0])
		if !ok {
			return "a format() whose format is not a literal (refused for agents)"
		}
		if formatWide(f) {
			return "a format() width over 1,000 or from an argument (refused for agents)"
		}
		return ""
	},
	// replace(s, from, to): no longer than from (or 2 characters)
	"replace": func(a []string) string {
		if len(a) != 3 {
			return ""
		}
		to, ok := literalStr(a[2])
		from, okf := literalStr(a[1])
		if !ok || utf8.RuneCountInString(to) > 2 && (!okf || utf8.RuneCountInString(to) > utf8.RuneCountInString(from)) {
			return "a replace() that can grow its text (refused for agents: the replacement must be a literal no longer than what it replaces)"
		}
		return ""
	},
	// regexp_replace(s, pattern, to [, ...]): to at most 2 characters
	"regexp_replace": func(a []string) string {
		if len(a) < 3 {
			return ""
		}
		if to, ok := literalStr(a[2]); !ok || utf8.RuneCountInString(to) > 2 {
			return "a regexp_replace() that can grow its text (refused for agents: the replacement must be a literal of at most 2 characters)"
		}
		return ""
	},
	// to_char(x, pattern): a literal pattern of at most 200 characters
	"to_char": func(a []string) string {
		if len(a) != 2 {
			return ""
		}
		if p, ok := literalStr(a[1]); !ok || utf8.RuneCountInString(p) > 200 {
			return "a to_char() pattern that is long or not a literal (refused for agents)"
		}
		return ""
	},
}

// formatWide: a format() string with a width or precision over 1,000, or taken from an argument (*)
func formatWide(f string) bool {
	for i := 0; i < len(f); i++ {
		if f[i] != '%' {
			continue
		}
		j := i + 1
		if j < len(f) && f[j] == '%' {
			i = j
			continue
		}
		// [argpos$] [flags] [width] : width is digits or * [argpos$]
		k := j
		for k < len(f) && f[k] >= '0' && f[k] <= '9' {
			k++
		}
		if k < len(f) && f[k] == '$' {
			j = k + 1
		}
		for j < len(f) && f[j] == '-' {
			j++
		}
		if j < len(f) && f[j] == '*' {
			return true
		}
		n := 0
		for j < len(f) && f[j] >= '0' && f[j] <= '9' {
			if n = n*10 + int(f[j]-'0'); n > 1000 {
				return true
			}
			j++
		}
		i = j - 1
	}
	return false
}

// literalStr: an argument that is a plain string literal, as written or as a plan prints it
// ('x', 'x'::text, (('x'))::text); its value. An E'...' string is not one (re-review 2: E'\x25'
// spells a % this check would not see; the plan prints constants plainly, with
// standard_conforming_strings on, but not a LIMIT's count).
func literalStr(a string) (string, bool) {
	a = strings.TrimSpace(a)
	for {
		if k := strings.LastIndex(a, "::"); k > 0 && !strings.Contains(a[k:], "'") {
			a = strings.TrimSpace(a[:k])
			continue
		}
		if len(a) >= 2 && a[0] == '(' && a[len(a)-1] == ')' {
			a = strings.TrimSpace(a[1 : len(a)-1])
			continue
		}
		break
	}
	if len(a) < 2 || a[0] != '\'' || skipQuote(a, 1, '\'', false) != len(a) {
		return "", false
	}
	return strings.ReplaceAll(a[1:len(a)-1], "''", "'"), true
}

// padTypes: types whose typmod pads a value to its length ('x'::char(10485760) is 10 MB, folded
// by the planner during the check's own EXPLAIN); varchar(n) only cuts
var padTypes = map[string]bool{"char": true, "character": true, "bpchar": true, "nchar": true, "bit": true}

// padTooBig: the type at i has a length over 10,000, or one that is not a number
func padTooBig(s string, i int) bool {
	a := callArgs(s, strings.IndexByte(s[i:], '(')+i)
	if len(a) != 1 {
		return len(a) > 1
	}
	n, ok := literalNum(a[0])
	return !ok || n > 10000
}

// callArgs: the top-level arguments of the call whose '(' is at i (quotes and nested
// parentheses kept whole)
func callArgs(s string, i int) []string {
	var out []string
	depth, from := 0, i+1
	for j := i; j < len(s); {
		switch c := s[j]; {
		case c == '\'':
			j = skipQuote(s, j+1, '\'', false)
			continue
		case c == '"':
			j = skipQuote(s, j+1, '"', false)
			continue
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth == 0 {
				return append(out, s[from:j])
			}
		case c == ',' && depth == 1:
			out = append(out, s[from:j])
			from = j + 1
		}
		j++
	}
	return out
}

// literalNum: an argument that is a number, as written or as a plan prints a constant
// ('30000000'::bigint, (1e9)::integer, -5)
func literalNum(a string) (float64, bool) {
	a = strings.TrimSpace(a)
	if k := strings.Index(a, "::"); k >= 0 {
		a = strings.TrimSpace(a[:k])
	}
	for len(a) >= 2 && (a[0] == '(' && a[len(a)-1] == ')' || a[0] == '\'' && a[len(a)-1] == '\'') {
		a = strings.TrimSpace(a[1 : len(a)-1])
	}
	f, err := strconv.ParseFloat(strings.ReplaceAll(a, "_", ""), 64)
	return f, err == nil
}

// NameAt calls fn with each identifier of stmt outside quotes and comments and its byte offset,
// lowercased (a quoted one as written, lowercased too: the deny check over-refuses on case) and
// cut to 63 bytes as PostgreSQL cuts it (NAMEDATALEN), on a character boundary.
func NameAt(stmt string, fn func(word string, at int) bool) {
	idents(stmt, func(w string, i int) bool { return fn(Ident63(strings.ToLower(w)), i) })
}

// CallAt calls fn with each identifier of stmt that is called (followed by '('), lowercased and
// cut to 63 bytes as NameAt, and its byte offset, until fn returns false.
func CallAt(stmt string, fn func(word string, at int) bool) {
	idents(stmt, func(w string, i int) bool {
		if !isCall(stmt, i) {
			return true
		}
		return fn(Ident63(strings.ToLower(w)), i)
	})
}

// Ident63: a name as PostgreSQL keeps it, at most 63 bytes, cut on a character boundary
func Ident63(w string) string {
	if len(w) <= 63 {
		return w
	}
	n := 63
	for n > 0 && !utf8.RuneStart(w[n]) {
		n--
	}
	return w[:n]
}
