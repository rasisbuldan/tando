package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"tando-dash/internal/tcli"
)

// Tool: one tool of the server. Names, titles and descriptions are compile-time constants.
type Tool struct {
	Name      string
	Title     string
	Desc      string
	Grant     string // the grant that enables it (status, logs, db, deploy, rollback, power)
	AppArg    bool   // it takes app (and preview)
	AllHosts  bool   // host may be left out with several hosts in scope (fleet_status)
	NeedHost  bool   // host must be given (writes: D4)
	NoPreview bool   // previews have none of it (database tools)
	Args      any    // the zero value of its arguments struct (embeds baseArgs, maybe appArgs)
	Data      any    // the zero value of its data type (outputSchema)
	Budget    int    // default bytes
	ReadOnly  bool
	Destruct  bool
	Idem      bool
	Run       func(c *Call) *Out
}

func (t *Tool) describe() map[string]any {
	ann := map[string]any{"title": t.Title, "openWorldHint": false}
	if t.ReadOnly {
		ann["readOnlyHint"] = true
	} else {
		ann["readOnlyHint"] = false
		ann["destructiveHint"] = t.Destruct
		ann["idempotentHint"] = t.Idem
	}
	return map[string]any{
		"name":         t.Name,
		"title":        t.Title,
		"description":  t.Desc,
		"inputSchema":  inputSchema(t.Args),
		"outputSchema": outputSchema(t.Data),
		"annotations":  ann,
	}
}

func (b baseArgs) base() baseArgs { return b }
func (a appArgs) appA() appArgs   { return a }

func baseOf(args any) baseArgs {
	if b, ok := args.(interface{ base() baseArgs }); ok {
		return b.base()
	}
	return baseArgs{}
}

func appOf(args any) *appArgs {
	if a, ok := args.(interface{ appA() appArgs }); ok {
		x := a.appA()
		return &x
	}
	return nil
}

// ---- running the CLI ----------------------------------------------------------------------------

// timeouts (spec section 3)
const (
	tRead   = 15 * time.Second
	tLong   = 60 * time.Second // doctor and log reads
	backoff = 5 * time.Second
)

// cli: run argv (a shape of the table) for this call's host; the JSON on stdout, or the error
func (c *Call) cli(argv []string, timeout time.Duration) ([]byte, *ErrBody) {
	s := c.s
	host := c.host
	if host != "" {
		s.mu.Lock()
		d := s.down[host]
		s.mu.Unlock()
		if now := s.o.Now(); now.Before(d.until) {
			e := newErr(ecUnreachable, Const("the server "+host+" did not answer a moment ago; tando-mcp waits before it tries again"),
				Const("try again later, or call doctor"), true)
			e.RetryAfterS = int(d.until.Sub(now).Seconds()) + 1
			return nil, e
		}
	}
	res, err := c.runChild(argv, timeout)
	return c.mapErr(argv, timeout, res, err)
}

func (c *Call) runChild(argv []string, timeout time.Duration) (tcli.Result, error) {
	c.addSource(argv)
	ctx, cancel := context.WithTimeout(c.ctx, timeout)
	defer cancel()
	return c.s.run.Run(ctx, tcli.Req{Argv: argv, Host: c.host, Dir: "/"}) // (spec 3: children run in /)
}

// mapErr: a child's end as its stdout, or the error code of 5.1
func (c *Call) mapErr(argv []string, timeout time.Duration, res tcli.Result, err error) ([]byte, *ErrBody) {
	s, host := c.s, c.host
	if err == nil {
		if host != "" {
			s.mu.Lock()
			delete(s.down, host)
			s.mu.Unlock()
		}
		return res.Stdout, nil
	}
	s.audit.Write(Rec{Event: "child", Tool: c.tool.Name, Host: host, App: c.app, Argv: shapeOf(argv),
		Code: errCodeOf(err), Stderr: res.Stderr})
	var ce *tcli.CLIError
	switch {
	case errors.Is(err, tcli.ErrBusy):
		e := newErr(ecBusy, "tando-mcp runs as many tando commands as it may at once", "call again in a few seconds", true)
		e.RetryAfterS = 3
		return nil, e
	case errors.Is(err, context.Canceled):
		return nil, newErr(ecInternal, "the call was cancelled", "", true)
	case errors.As(err, &ce) && ce.Code == "timeout":
		e := newErr(ecUnreachable, Const(fmt.Sprintf("tando did not answer within %d s", int(timeout.Seconds()))),
			"call doctor for this host; try again later", true)
		return nil, e
	case errors.As(err, &ce) && ce.Code == "cli":
		line := tcli.FirstLine(res.Stderr)
		switch {
		case strings.Contains(res.Stderr, "cannot reach "), strings.Contains(res.Stderr, "ssh: "),
			strings.Contains(res.Stderr, "Connection refused"), strings.Contains(res.Stderr, "Permission denied (publickey"):
			s.backoff(host)
			e := newErr(ecUnreachable, Const("the server "+host+" could not be reached over ssh"), "call doctor for this host", true)
			e.UntrustedDetail = Untrusted(line)
			return nil, e
		case strings.Contains(line, "no app \""), strings.Contains(line, "no such app"):
			e := newErr(ecUnknownApp, Const("the server "+host+" has no app of that name"), "call fleet_status to see its apps", false)
			e.UntrustedDetail = Untrusted(line)
			return nil, e
		case strings.Contains(line, "no such release"):
			e := newErr(ecNotFound, "the server has no release of that id", "call deployments for the release ids", false)
			return nil, e
		}
		e := newErr(ecInternal, "the tando CLI refused or failed (its line is in untrusted_detail)",
			"a person runs `tando mcp audit -n 5`", false)
		e.UntrustedDetail = Untrusted(line)
		return nil, e
	case errors.Is(err, ErrShape):
		return nil, newErr(ecInternal, "tando-mcp built a command outside its shape table (a bug)", "a person runs `tando mcp audit -n 5`", false)
	}
	return nil, newErr(ecInternal, "the tando CLI could not be run", "a person runs `tando mcp audit -n 5`", false)
}

// cliPartial: cli, and on a timeout also what the child printed before it was ended (partial)
func (c *Call) cliPartial(argv []string, timeout time.Duration) ([]byte, *ErrBody, bool) {
	res, err := c.runChild(argv, timeout)
	var ce *tcli.CLIError
	if err != nil && errors.As(err, &ce) && ce.Code == "timeout" && c.ctx.Err() == nil {
		c.s.audit.Write(Rec{Event: "child", Tool: c.tool.Name, Host: c.host, App: c.app, Argv: shapeOf(argv), Code: "timeout", Stderr: res.Stderr})
		return res.Stdout, newErr(ecTimeoutPartial, "the read did not finish in time", "narrow since or until", false), true
	}
	b, e := c.mapErr(argv, timeout, res, err)
	return b, e, false
}

func errCodeOf(err error) string {
	var ce *tcli.CLIError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return "error"
}

// shapeOf: argv for the audit log, with --grep's text left out
func shapeOf(argv []string) string {
	out := make([]string, len(argv))
	copy(out, argv)
	for i := range out {
		if out[i] == "--grep" && i+1 < len(out) {
			out[i+1] = "<text>"
		}
	}
	return strings.Join(out, " ")
}

// addSource: "tando <verb>" (constants: the verb of a shape)
func (c *Call) addSource(argv []string) {
	v := "tando " + argv[0]
	if len(argv) > 1 {
		switch argv[1] {
		case "ls", "summary", "errors", "studio":
			v += " " + argv[1]
		}
	}
	for _, x := range c.source {
		if x == v {
			return
		}
	}
	c.source = append(c.source, v)
}

func (s *Server) backoff(host string) {
	if host == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.down[host]
	if d.wait == 0 {
		d.wait = backoff
	} else if d.wait < time.Minute {
		d.wait *= 2
	}
	d.until = s.o.Now().Add(d.wait)
	s.down[host] = d
}

// ---- the CLI's version (D21, section 8) ----------------------------------------------------

// baseVer: the version without its +build (packaging); a pre-release (-rc.1) is kept: 0.3.0-rc.1
// is not 0.3.0 (review N8)
func baseVer(v string) string {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	v, _, _ = strings.Cut(v, "+")
	return v
}

// versionCheck: nil when the CLI is of this version; re-checked when the CLI changes (its file,
// VERSION, lib/). Only an answer is remembered: a probe that failed (busy, slow) is tried again
// on the next call (review S5), one at a time.
func (s *Server) versionCheck(ctx context.Context) *ErrBody {
	st := s.o.Stamp()
	s.mu.Lock()
	vs := s.ver
	s.mu.Unlock()
	if !vs.checked || vs.stamp != st {
		s.verMu.Lock()
		s.mu.Lock()
		vs = s.ver
		s.mu.Unlock()
		if !vs.checked || vs.stamp != st {
			cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			res, _ := s.run.Run(cctx, tcli.Req{Argv: []string{"--version"}, Dir: "/"})
			cancel()
			out := tcli.FirstLine(string(res.Stdout))
			v := ""
			if f := strings.Fields(out); len(f) >= 2 && f[0] == "tando" {
				v = f[1]
			}
			if v == "" {
				s.verMu.Unlock()
				return newErr(ecVersionSkew, "the tando CLI could not be run just now to read its version",
					"try again; if it stays, a person checks `tando --version` and runs `tando addon install mcp`", true)
			}
			vs = verState{stamp: st, cli: v, checked: true}
			s.mu.Lock()
			s.ver = vs
			s.mu.Unlock()
		}
		s.verMu.Unlock()
	}
	if baseVer(vs.cli) != baseVer(s.o.Version) || baseVer(s.o.Version) == "" {
		cv := string(mkVersion(baseVer(vs.cli), nil))
		mv := string(mkVersion(baseVer(s.o.Version), nil))
		if mv == "" {
			mv = "a development build"
		}
		return newErr(ecVersionSkew, Const("the tando CLI is "+orUnknown(cv)+" and tando-mcp is "+mv+": they must be the same version"),
			"a person runs `tando addon install mcp`", false)
	}
	return nil
}

// cliStamp: what identifies the CLI on disk: bin/tando (through its links), VERSION (what
// `tando --version` prints) and the newest file of lib/ (an upgrade in place changes those, not
// bin/tando; review S6)
func cliStamp(tando string) string {
	real, err := filepath.EvalSymlinks(tando)
	if err != nil {
		return ""
	}
	home := filepath.Dir(filepath.Dir(real))
	st := tcli.FileStamp(real) + "|" + tcli.FileStamp(filepath.Join(home, "VERSION"))
	var newest int64
	if es, err := os.ReadDir(filepath.Join(home, "lib")); err == nil {
		for _, e := range es {
			if fi, err := e.Info(); err == nil && fi.ModTime().UnixNano() > newest {
				newest = fi.ModTime().UnixNano()
			}
		}
	}
	return st + "|" + strconv.FormatInt(newest, 10)
}

func orUnknown(s string) string {
	if s == "" {
		return "of an unknown version"
	}
	return s
}

// ---- previews (5.1 Addressing) -------------------------------------------------------------

// previewName: lib/cmd-preview.sh preview_name: <parent>-<slug>, 24 characters at most; a branch
// that changed in the slug (or is too long) gets a 4-hex POSIX cksum of the real name
func previewName(parent, raw string) (string, bool) {
	b := []byte(strings.ToLower(asciiLower(raw)))
	var s []byte
	for _, c := range b {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			s = append(s, c)
		} else if len(s) == 0 || s[len(s)-1] != '-' {
			s = append(s, '-')
		}
	}
	str := strings.Trim(string(s), "-")
	lossy := str != raw
	if str == "" {
		str, lossy = "branch", true
	}
	avail := 24 - len(parent) - 1
	if avail < 6 {
		return "", false
	}
	if len(str) > avail {
		lossy = true
	}
	if lossy {
		h := fmt.Sprintf("%04x", cksum([]byte(raw))%65536)
		keep := avail - 5
		if len(str) > keep {
			str = str[:keep]
		}
		str = strings.TrimSuffix(str, "-")
		if str == "" {
			str = "b"
		}
		str += "-" + h
	}
	return parent + "-" + str, true
}

// asciiLower: tr 'A-Z' 'a-z' under LC_ALL=C (bytes; nothing else changes)
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

// cksum: POSIX cksum's CRC (polynomial 0x04C11DB7, MSB first, the length appended, inverted)
func cksum(b []byte) uint32 {
	var crc uint32
	step := func(c byte) {
		crc ^= uint32(c) << 24
		for i := 0; i < 8; i++ {
			if crc&0x80000000 != 0 {
				crc = crc<<1 ^ 0x04c11db7
			} else {
				crc <<= 1
			}
		}
	}
	for _, c := range b {
		step(c)
	}
	for n := len(b); n > 0; n >>= 8 {
		step(byte(n))
	}
	return ^crc
}

var reBranchArg = regexp.MustCompile(`^[A-Za-z0-9._/+@#=:,-]{1,200}$`)

// resolvePreview: preview: "<branch>" -> the preview app of c.app, checked in `preview ls`
func (c *Call) resolvePreview(branch string) *ErrBody {
	if !reBranchArg.MatchString(branch) || branch[0] == '-' {
		return newErr(ecInvalidArg, "preview is a branch name (letters, digits and . _ / + @ # = : , -; no leading -)", "call again with the branch of a preview", false)
	}
	name, ok := previewName(c.app, branch)
	if !ok {
		return newErr(ecNotFound, "this app's name is too long for previews", "", false)
	}
	b, e := c.cli([]string{"preview", "ls", "-a", c.app, "--json", "-H", c.host}, tRead)
	if e != nil {
		return e
	}
	j, err := parseJ(b)
	if err != nil {
		return newErr(ecInternal, "tando preview ls did not print JSON", "a person runs `tando mcp audit -n 5`", false)
	}
	for _, p := range j.Get("previews").Arr() {
		if p.Get("name").Str() == name {
			c.parent, c.app, c.preview = c.app, name, true
			return nil
		}
	}
	return newErr(ecNotFound, Const("the app has no preview of that branch"), "call previews for the app's previews", false)
}

// ---- rate limits (7.7) ---------------------------------------------------------------------------

type limiter struct {
	mu   sync.Mutex
	now  func() time.Time
	hits map[string][]time.Time
	logB []struct {
		t time.Time
		n int
	}
}

func newLimiter(now func() time.Time) *limiter {
	return &limiter{now: now, hits: map[string][]time.Time{}}
}

// take: one more of key within per; false (and when it lifts) when max are in the window already
func (l *limiter) take(key string, max int, per time.Duration) (bool, time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	h := l.hits[key]
	k := 0
	for _, t := range h {
		if now.Sub(t) < per {
			h[k] = t
			k++
		}
	}
	h = h[:k]
	if len(h) >= max {
		l.hits[key] = h
		return false, h[0].Add(per)
	}
	l.hits[key] = append(h, now)
	return true, time.Time{}
}

// peek: whether take would succeed now (nothing is counted)
func (l *limiter) peek(key string, max int, per time.Duration) (bool, time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	n := 0
	var oldest time.Time
	for _, t := range l.hits[key] {
		if now.Sub(t) < per {
			n++
			if oldest.IsZero() || t.Before(oldest) {
				oldest = t
			}
		}
	}
	if n >= max {
		return false, oldest.Add(per)
	}
	return true, time.Time{}
}

// logRoom: bytes of log text that may still be returned this minute
func (l *limiter) logRoom(maxKB int) (int, time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	used := 0
	k := 0
	for _, x := range l.logB {
		if now.Sub(x.t) < time.Minute {
			l.logB[k] = x
			k++
			used += x.n
		}
	}
	l.logB = l.logB[:k]
	lift := time.Time{}
	if k > 0 {
		lift = l.logB[0].t.Add(time.Minute)
	}
	return maxKB<<10 - used, lift
}

func (l *limiter) logUsed(n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.logB = append(l.logB, struct {
		t time.Time
		n int
	}{l.now(), n})
}
