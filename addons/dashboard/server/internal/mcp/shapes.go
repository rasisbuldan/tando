package mcp

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"tando-dash/internal/tcli"
)

// The argv shape table of tando-mcp (spec 5.5, D16): the only argv it ever gives the tando CLI.
// It is its own: an MCP shape never widens the dashboard's allowlist. A shape is a fixed verb, an
// exact list of positionals and a closed set of flags; any other token is refused before execve.
// --yes, --force, --purge, --show, --all and KEY=VALUE are in no shape of this table.
//
// The writes (phase 3) always carry --progress-fd 3 (N6); --yes only on a rollback whose schema
// warning a person approved; deploy only a full commit (--ref <40 hex>), never --force.

type vkind int

const (
	kFlag     vkind = iota // a boolean flag
	kHost                  // tando's host rule
	kApp                   // tando's app rule
	kRange                 // 1h | 24h | 7d
	kWindow                // 15m | 1h | 24h (requests summary)
	kLines                 // -n of logs: 1 to 5000
	kTime                  // --since/--until of logs: the CLI's grammar
	kLevel                 // --level
	kWorker                // --worker
	kRelease               // a release id
	kGrep                  // --grep: 1-256 characters, no control characters, no leading '-'
	kErrSince              // errors --since: 1m to 7d as N[mhd]
	kN200                  // -n of errors / requests errors: 1 to 200
	kSha                   // --ref of a deploy: a full commit (40 lowercase hex)
	kFD3                   // --progress-fd: 3
)

type frule struct {
	kind     vkind
	required bool
}

type mshape struct {
	name  string
	verb  []string
	pos   []vkind
	flags map[string]frule
	needs map[string]string // flag -> a flag it needs
	xor   [][2]string       // flags that cannot come together
}

var mshapes = []mshape{
	{name: "version", verb: []string{"--version"}},
	{name: "snapshot", verb: []string{"snapshot"}, flags: map[string]frule{
		"--json": {kFlag, true}, "-H": {kHost, true}, "--app": {kApp, false}, "--range": {kRange, false}}},
	{name: "releases", verb: []string{"releases"}, pos: []vkind{kApp},
		flags: map[string]frule{"--json": {kFlag, true}, "-H": {kHost, true}}},
	{name: "alerts", verb: []string{"alerts"}, flags: map[string]frule{"--json": {kFlag, true}, "-H": {kHost, true}}},
	{name: "health", verb: []string{"health"}, pos: []vkind{kApp},
		flags: map[string]frule{"--json": {kFlag, true}, "-H": {kHost, true}}},
	{name: "doctor", verb: []string{"doctor"}, pos: []vkind{kHost}, flags: map[string]frule{"--json": {kFlag, true}}},
	{name: "env-names", verb: []string{"env", "ls"}, pos: []vkind{kApp},
		flags: map[string]frule{"--names": {kFlag, true}, "--json": {kFlag, true}, "-H": {kHost, true}}},
	{name: "jobs", verb: []string{"jobs", "ls"}, pos: []vkind{kApp},
		flags: map[string]frule{"--json": {kFlag, true}, "-H": {kHost, true}}},
	{name: "backups", verb: []string{"backup", "ls"}, pos: []vkind{kApp},
		flags: map[string]frule{"--json": {kFlag, true}, "-H": {kHost, true}}},
	{name: "previews", verb: []string{"preview", "ls"},
		flags: map[string]frule{"-a": {kApp, true}, "--json": {kFlag, true}, "-H": {kHost, true}}},
	{name: "logs", verb: []string{"logs"}, pos: []vkind{kApp},
		flags: map[string]frule{"-H": {kHost, true}, "--json": {kFlag, true}, "-n": {kLines, true},
			"--since": {kTime, false}, "--until": {kTime, false}, "--level": {kLevel, false},
			"--worker": {kWorker, false}, "--release": {kRelease, false}, "--deploy": {kRelease, false},
			"--grep": {kGrep, false}, "--regex": {kFlag, false}, "-i": {kFlag, false}},
		needs: map[string]string{"--regex": "--grep", "-i": "--grep"},
		xor:   [][2]string{{"--release", "--deploy"}, {"--worker", "--deploy"}}},
	{name: "errors", verb: []string{"errors"}, pos: []vkind{kApp},
		flags: map[string]frule{"--json": {kFlag, true}, "-H": {kHost, true}, "--since": {kErrSince, false}, "-n": {kN200, false}}},
	{name: "requests-summary", verb: []string{"requests", "summary"}, pos: []vkind{kApp},
		flags: map[string]frule{"--json": {kFlag, true}, "-H": {kHost, true}, "--since": {kWindow, true}}},
	{name: "requests-errors", verb: []string{"requests", "errors"}, pos: []vkind{kApp},
		flags: map[string]frule{"--json": {kFlag, true}, "-H": {kHost, true}, "--since": {kErrSince, true},
			"--4xx": {kFlag, false}, "-n": {kN200, false}}},
	{name: "studio", verb: []string{"db", "studio"}, pos: []vkind{kApp},
		flags: map[string]frule{"-H": {kHost, true}, "--json": {kFlag, true}}},
	// writes
	{name: "deploy", verb: []string{"deploy"}, flags: map[string]frule{"-a": {kApp, true}, "-H": {kHost, true},
		"--wait": {kFlag, true}, "--ref": {kSha, true}, "--progress-fd": {kFD3, true}}},
	{name: "rollback", verb: []string{"rollback"}, pos: []vkind{kApp, kRelease},
		flags: map[string]frule{"-H": {kHost, true}, "--progress-fd": {kFD3, true}, "--yes": {kFlag, false}}},
	{name: "restart", verb: []string{"restart"}, pos: []vkind{kApp}, flags: map[string]frule{"-H": {kHost, true}, "--progress-fd": {kFD3, true}}},
	{name: "stop", verb: []string{"stop"}, pos: []vkind{kApp}, flags: map[string]frule{"-H": {kHost, true}, "--progress-fd": {kFD3, true}}},
	{name: "start", verb: []string{"start"}, pos: []vkind{kApp}, flags: map[string]frule{"-H": {kHost, true}, "--progress-fd": {kFD3, true}}},
}

// ErrShape: an argv that matches no shape of the table
var ErrShape = errors.New("refused by tando-mcp's argv shapes")

var (
	reErrSince = regexp.MustCompile(`^[1-9][0-9]{0,4}[mhd]$`)
	reLogTime  = regexp.MustCompile(`^([0-9]{1,7}[smhdw]|@[0-9]{1,11}|now|[0-9]{4}-[0-9]{2}-[0-9]{2}([ T][0-9]{2}:[0-9]{2}(:[0-9]{2})?)?)$`)
)

func shapeValue(k vkind, v string) bool {
	switch k {
	case kHost:
		return tcli.ValidHost(v)
	case kApp:
		return tcli.ValidApp(v)
	case kRange:
		return v == "1h" || v == "24h" || v == "7d"
	case kWindow:
		return v == "15m" || v == "1h" || v == "24h"
	case kLines:
		return tcli.ValidCount(v)
	case kTime:
		return reLogTime.MatchString(v)
	case kLevel:
		return tcli.ValidLevel(v)
	case kWorker:
		return tcli.ValidWorker(v)
	case kRelease:
		return tcli.ValidRelease(v)
	case kGrep:
		return tcli.ValidGrep(v)
	case kErrSince:
		if !reErrSince.MatchString(v) {
			return false
		}
		n, _ := strconv.Atoi(v[:len(v)-1])
		s := map[byte]int{'m': 60, 'h': 3600, 'd': 86400}[v[len(v)-1]] * n
		return s >= 60 && s <= 604800
	case kSha:
		return len(v) == 40 && reHexAny.MatchString(v)
	case kFD3:
		return v == "3"
	case kN200:
		n, err := strconv.Atoi(v)
		return err == nil && n >= 1 && n <= 200 && strconv.Itoa(n) == v
	}
	return false
}

// AllowArgv: nil when argv matches a shape of the table (the runner's Allow)
func AllowArgv(argv []string) error {
	why := fmt.Errorf("%w: no such command", ErrShape)
	for i := range mshapes {
		sh := &mshapes[i]
		if len(argv) < len(sh.verb) || !eqs(argv[:len(sh.verb)], sh.verb) {
			continue
		}
		if err := sh.match(argv[len(sh.verb):]); err != nil {
			why = err
			continue
		}
		return nil
	}
	return why
}

func (sh *mshape) match(rest []string) error {
	seen := map[string]bool{}
	npos := 0
	for i := 0; i < len(rest); i++ {
		t := rest[i]
		if strings.HasPrefix(t, "-") {
			r, ok := sh.flags[t]
			if !ok {
				return fmt.Errorf("%w: %s takes no %q", ErrShape, strings.Join(sh.verb, " "), t)
			}
			if seen[t] {
				return fmt.Errorf("%w: %s given twice", ErrShape, t)
			}
			seen[t] = true
			if r.kind != kFlag {
				if i+1 >= len(rest) || !shapeValue(r.kind, rest[i+1]) {
					return fmt.Errorf("%w: bad value for %s", ErrShape, t)
				}
				i++
			}
			continue
		}
		if npos >= len(sh.pos) || !shapeValue(sh.pos[npos], t) {
			return fmt.Errorf("%w: unexpected argument", ErrShape)
		}
		npos++
	}
	if npos != len(sh.pos) {
		return fmt.Errorf("%w: %d arguments, want %d", ErrShape, npos, len(sh.pos))
	}
	for f, r := range sh.flags {
		if r.required && !seen[f] {
			return fmt.Errorf("%w: %s is required", ErrShape, f)
		}
	}
	for f, need := range sh.needs {
		if seen[f] && !seen[need] {
			return fmt.Errorf("%w: %s needs %s", ErrShape, f, need)
		}
	}
	for _, x := range sh.xor {
		if seen[x[0]] && seen[x[1]] {
			return fmt.Errorf("%w: %s and %s cannot be combined", ErrShape, x[0], x[1])
		}
	}
	return nil
}

func eqs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ---- the constructed environment of every child (spec section 3, "Children") ------------------

// envKeep: what passes from tando-mcp's own environment; every other variable (other TANDO_*,
// GIT_*, BASH_ENV, ENV, DEPLOY_KEY, ...) is dropped: a client's config can set GIT_CONFIG_COUNT to
// make git run a program
func envKeep(k string) bool {
	switch k {
	case "PATH", "HOME", "USER", "LOGNAME", "TMPDIR", "LANG", "SSH_AUTH_SOCK", "TANDO_CONFIG_DIR":
		return true
	}
	return strings.HasPrefix(k, "LC_")
}

// ChildEnv: the kept part of parent plus set (KEY=VALUE, set last wins)
func ChildEnv(parent []string, set ...string) []string {
	out := make([]string, 0, 16)
	for _, kv := range parent {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !envKeep(k) {
			continue
		}
		if k == "PATH" { // only absolute entries: a relative one (., bin, node_modules/.bin) is the directory a client started in (review S10)
			var keep []string
			for _, d := range strings.Split(v, ":") {
				if strings.HasPrefix(d, "/") {
					keep = append(keep, d)
				}
			}
			kv = "PATH=" + strings.Join(keep, ":")
		}
		out = append(out, kv)
	}
	return append(out, set...)
}
