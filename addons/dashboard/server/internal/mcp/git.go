package mcp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// Local git, for change_plan only (spec 5.5): a closed list of read-only invocations in the folder
// mcp.conf names, never a shell, with GIT_CONFIG_NOSYSTEM=1, GIT_TERMINAL_PROMPT=0, no pager, and
// fsmonitor and hooks switched off for the call (a repository's own config cannot make git run a
// program here).

// Git: runs git in a folder (tests: a fake)
type Git interface {
	Run(ctx context.Context, dir string, args ...string) ([]byte, error)
}

// ExecGit: the git program found at start (a PATH change mid-session does not swap it)
type ExecGit struct {
	Path    string
	Environ func() []string
}

var (
	reGitRev = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}(\^\{commit\})?$`)
	reSha    = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// allowGit: the invocations of 5.5, with their arguments checked
func allowGit(a []string) bool {
	rev := func(s string) bool {
		return reGitRev.MatchString(s) && !strings.HasPrefix(s, "-") && !strings.Contains(s, "..") && !strings.Contains(s, "@{")
	}
	sha := func(s string) bool { return reSha.MatchString(s) }
	switch {
	case len(a) == 5 && a[0] == "rev-parse" && a[1] == "--verify" && a[2] == "--quiet" && a[3] == "--end-of-options":
		return rev(strings.TrimSuffix(a[4], "^{commit}")) && strings.HasSuffix(a[4], "^{commit}")
	case len(a) == 4 && a[0] == "merge-base" && a[1] == "--is-ancestor":
		return sha(a[2]) && (sha(a[3]) || strings.HasPrefix(a[3], "refs/heads/") && validBranch(a[3][len("refs/heads/"):]))
	case len(a) == 3 && a[0] == "cat-file" && a[1] == "-e":
		return sha(strings.TrimSuffix(a[2], "^{commit}")) && strings.HasSuffix(a[2], "^{commit}")
	case len(a) == 3 && a[0] == "rev-list" && a[1] == "--count":
		l, r, ok := strings.Cut(a[2], "..")
		return ok && sha(l) && sha(r)
	case len(a) == 5 && a[0] == "for-each-ref" && a[1] == "--format=%(refname:short)" && a[2] == "--contains" && a[4] == "refs/heads":
		return sha(a[3])
	case len(a) == 2 && a[0] == "show":
		s, p, ok := strings.Cut(a[1], ":")
		return ok && sha(s) && p == "./tando.conf"
	case len(a) == 2 && a[0] == "status" && a[1] == "--porcelain":
		return true
	case len(a) == 4 && a[0] == "log" && a[1] == "-1" && a[2] == "--format=%s%n%aI":
		return sha(a[3])
	}
	return false
}

// ErrGitShape: an invocation outside the list
var ErrGitShape = errors.New("refused by tando-mcp's git shapes")

func (g *ExecGit) Run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	if !allowGit(args) {
		return nil, ErrGitShape
	}
	full := append([]string{"--no-pager", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "core.untrackedCache=false"}, args...)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, g.Path, full...)
	cmd.Dir = dir
	env := os.Environ()
	if g.Environ != nil {
		env = g.Environ()
	}
	cmd.Env = append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat", "PAGER=cat",
		"GIT_OPTIONAL_LOCKS=0", "PWD="+dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	var out bytes.Buffer
	lw := &limited{w: &out, n: 8 << 20}
	cmd.Stdout = lw
	err := cmd.Run()
	if err == nil && lw.over {
		err = ErrGitTooLarge // (never a part of it: the plan fails closed, review B3)
	}
	return out.Bytes(), err
}

// ErrGitTooLarge: git printed more than the plan reads
var ErrGitTooLarge = errors.New("git printed more than 8 MB")

type limited struct {
	w    *bytes.Buffer
	n    int
	over bool
}

func (l *limited) Write(p []byte) (int, error) {
	if l.w.Len()+len(p) > l.n {
		l.over = true
	}
	if room := l.n - l.w.Len(); room > 0 {
		if len(p) > room {
			l.w.Write(p[:room])
		} else {
			l.w.Write(p)
		}
	}
	return len(p), nil
}

// confLines: tando.conf read as the CLI's conf_load reads it (review B3): every line, of any
// length, to the last one even without a newline; a line that is empty or starts with # in
// column 0 is skipped; any other line must have a =, the key and the value trimmed of
// whitespace ([:space:]); the last value wins. A line without =, a NUL byte, or a key the CLI
// does not know: the error (the CLI dies on those; the plan fails closed).
func confLines(b []byte) (map[string]string, error) {
	if bytes.IndexByte(b, 0) >= 0 {
		return nil, errors.New("a NUL byte")
	}
	m := map[string]string{}
	text := string(b)
	text = strings.TrimSuffix(text, "\n")
	for n, line := range strings.Split(text, "\n") {
		if line == "" || line[0] == '#' {
			continue
		}
		i := strings.IndexByte(line, '=')
		if i < 0 {
			return nil, fmt.Errorf("line %d: no =", n+1)
		}
		k := strings.TrimFunc(line[:i], isConfSpace)
		v := strings.TrimFunc(line[i+1:], isConfSpace)
		if !knownKey(k) {
			return nil, fmt.Errorf("line %d: a key the CLI does not know", n+1)
		}
		m[k] = v
	}
	return m, nil
}

// isConfSpace: bash's [:space:] in the C locale
func isConfSpace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\v' || r == '\f' || r == '\r'
}

// the tando.conf keys tando knows (lib/help-conf.txt), and the prefixed ones
var confKeys = func() map[string]bool {
	m := map[string]bool{}
	for _, k := range strings.Fields(`access_log app assets backup bind_ip body_max build build_files build_memory
		cold_timeout compress container_port cpu data database db_direct db_idle_tx_timeout db_pool db_statement_timeout
		db_temp_limit disk dockerfile domain egress_ip health health_expect health_fails health_recover health_timeout hold
		host idle_stop image io job_missed job_spread job_timeout log_keep log_max log_rate mail_out max_conns
		max_requests memory node node_lite out path preview_env preview_release preview_skip preview_ttl priority profile
		recipe release release_backup release_shell release_timeout request_log_max require_clean response_timeout
		skew_window soak spa start start_shell stop_timeout tasks tmp_size writable www`) {
		m[k] = true
	}
	return m
}()

var reConfPrefixed = regexp.MustCompile(`^(job\.[a-z][a-z0-9-]{0,31}(\.(timeout|spread|missed))?|worker\.[a-z][a-z0-9-]{0,20}(\.(memory|stop_timeout))?)$`)

func knownKey(k string) bool { return confKeys[k] || reConfPrefixed.MatchString(k) }

// buildKeys: a change in one of them is build_changed
var buildKeys = map[string]bool{"build": true, "out": true, "recipe": true, "release": true, "build_files": true}
