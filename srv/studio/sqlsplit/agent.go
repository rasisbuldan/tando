package sqlsplit

import "strings"

// Agent mode (srv/studio agent.go; the MCP's db_query and db_schema): the lexical half of its
// extra refusals, on top of ReadOnly and Scope. The plan half (srv/studio scope.go) runs the
// same name check on every expression the server's plan prints, so a name hidden from this scan
// (a view's, an inlined SQL function's) is still seen there.

// agentFirst: what may start a statement in agent mode. No SET, RESET or SHOW: they have no
// plan, and the agent's one statement gains nothing from them.
var agentFirst = map[string]bool{"select": true, "with": true, "values": true, "table": true, "explain": true}

// AgentReadOnly: ReadOnly, and a statement that starts as a query or an EXPLAIN.
func AgentReadOnly(stmt string) bool {
	w := Words(stmt, 1)
	return len(w) == 1 && agentFirst[w[0]] && ReadOnly(stmt)
}

// AgentName says why agent mode refuses a name (lowercased, unquoted) that the dashboard's
// studio allows, or "": a wait (pg_sleep*), an advisory lock (an injected loop could hold the
// app's own lock), and the functions that run SQL given as text or change the session, which
// ReadOnly refuses as written and the plan half refuses as the plan prints them.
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

// AgentScope: Scope, then the first name AgentName refuses (as Scope: the name as written, why,
// its byte offset in stmt).
func AgentScope(stmt string) (name, why string, at int) {
	if name, why, at = Scope(stmt); name != "" {
		return name, why, at
	}
	idents(stmt, func(w string, i int) bool {
		if why = AgentName(w); why != "" {
			name, at = w, i
			return false
		}
		return true
	})
	return name, why, at
}

// NameAt calls fn with each identifier of stmt outside quotes and comments and its byte offset,
// lowercased (a quoted one as written, lowercased too: the deny check over-refuses on case).
func NameAt(stmt string, fn func(word string, at int) bool) {
	idents(stmt, func(w string, i int) bool { return fn(strings.ToLower(w), i) })
}
