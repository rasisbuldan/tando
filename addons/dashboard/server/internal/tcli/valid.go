package tcli

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// tando's name and value rules, as the CLI applies them (moved from internal/dash/allow.go)

var appRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,23}$`)

// ValidApp: tando's rule: a-z first, then a-z 0-9 -, 2 to 24 characters
func ValidApp(s string) bool { return appRe.MatchString(s) }

// ValidHost: tando's rule (letters, digits, . _ -) plus: 1-64 characters, no leading '-' or
// '.', no "..": a name is also a file name under ~/.config/tando/hosts and an argv token.
func ValidHost(s string) bool {
	if s == "" || len(s) > 64 || s[0] == '-' || s[0] == '.' || strings.Contains(s, "..") {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// ValidRange: the metric windows snapshot knows
func ValidRange(s string) bool { return s == "1h" || s == "24h" || s == "7d" }

var (
	sinceRe   = regexp.MustCompile(`^([0-9]{1,7}[smhdw]|@[0-9]{1,11}|now|[0-9]{4}-[0-9]{2}-[0-9]{2}([ T][0-9]{2}:[0-9]{2}(:[0-9]{2})?)?|[0-9]{2}:[0-9]{2}(:[0-9]{2})?)$`)
	workerRe  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	releaseRe = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}(-[0-9]{1,2})?$`)
	envKeyRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	levels    = map[string]bool{"emerg": true, "alert": true, "crit": true, "fatal": true, "err": true, "error": true,
		"warning": true, "warn": true, "notice": true, "info": true, "debug": true}
)

// MaxLogLines: the most lines a tail asks for (-n)
const MaxLogLines = 5000

// ValidSince: the --since forms of tando logs (lib/cmd-logx.sh lx_time)
func ValidSince(s string) bool { return sinceRe.MatchString(s) }

// ValidLevel: the --level names tando logs knows
func ValidLevel(s string) bool { return levels[s] }

// ValidWorker: tando's worker names (--worker)
func ValidWorker(s string) bool { return workerRe.MatchString(s) }

// ValidRelease: a release id (lib/common.sh valid_id)
func ValidRelease(s string) bool { return releaseRe.MatchString(s) }

// ValidEnvKey: a key of env set (bin/tando: a letter or _, then letters, digits, _)
func ValidEnvKey(s string) bool { return envKeyRe.MatchString(s) }

// ValidGrep: the CLI's own rule (1-256 characters, no control characters, valid UTF-8), and no
// leading '-': tando's flag parser reads every token, so "--grep -f" would turn into a follow.
func ValidGrep(s string) bool {
	if s == "" || len(s) > 1024 || !utf8.ValidString(s) || utf8.RuneCountInString(s) > 256 || s[0] == '-' {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0 {
			return false
		}
	}
	return true
}

// ValidCount: -n of a tail
func ValidCount(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n >= 1 && n <= MaxLogLines && strconv.Itoa(n) == s
}
