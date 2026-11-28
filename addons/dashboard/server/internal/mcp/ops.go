package mcp

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Operations (spec section 6): a write runs as its own child, in its own process group, with its
// output in cache/mcp-ops/<id>.log and descriptor 3 as the progress stream (N6). The commit call
// answers at once; operation_status follows it.

const (
	approvalWait = 10 * time.Minute
	writeMax     = 2 * time.Hour
	termGrace    = 15 * time.Second
)

// the progress stream's grammar (N6, docs/COMMANDS.md "Progress stream")
var (
	deployPhases = []string{"prepare", "build", "stage", "waiting", "upload", "queued", "copy", "preflight", "release", "switch", "verify", "soak", "done"}
	powerPhases  = []string{"running", "waiting", "done"}
	refusals     = []string{"busy", "not_on_host", "app_too_large", "not_started"}
	deployRes    = []string{"verified", "superseded", "live", "already_live", "failed", "rolledback", "bad", "unknown", "build_failed", "not_started", "refused"}
	powerRes     = []string{"ok", "unhealthy", "failed", "not_started", "refused"}
	cancellable  = map[string]bool{"awaiting_approval": true, "prepare": true, "build": true, "stage": true, "waiting": true, "upload": true}
)

// stream: what the progress lines said (each checked; a line that fails is dropped)
type stream struct {
	phase       string
	release     string
	waitingFor  string
	alreadyLive bool
	refused     string
	result      string
	dropped     int
}

func indexOf(l []string, x string) int {
	for i, y := range l {
		if y == x {
			return i
		}
	}
	return -1
}

func isPrintable(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// apply: one line of the stream; false when it was dropped
func (st *stream) apply(line, action string) bool {
	if len(line) > 512 || !isPrintable(line) {
		st.dropped++
		return false
	}
	k, v, ok := strings.Cut(line, "=")
	if !ok {
		st.dropped++
		return false
	}
	phases, results := powerPhases, powerRes
	if action == "deploy" {
		phases, results = deployPhases, deployRes
	}
	switch k {
	case "phase":
		if !contains(phases, v) || st.phase != "" && indexOf(phases, v) <= indexOf(phases, st.phase) {
			st.dropped++ // (an unknown phase, or one that would go back: review S2)
			return false
		}
		st.phase = v
	case "release":
		if !reRelease.MatchString(v) {
			st.dropped++
			return false
		}
		st.release = v
	case "waiting_for":
		if v == "" || len(v) > 400 {
			st.dropped++
			return false
		}
		st.waitingFor = v
	case "already_live":
		if v != "1" {
			st.dropped++
			return false
		}
		st.alreadyLive = true
	case "refused":
		if !contains(refusals, v) {
			st.dropped++
			return false
		}
		st.refused = v
	case "result":
		if !contains(results, v) || st.result != "" {
			st.dropped++
			return false
		}
		st.result = v
	default:
		return true // a key added later: ignored
	}
	return true
}

type op struct {
	mu        sync.Mutex
	id        string
	action    string
	host, app string
	plan      *planData
	argv      []string
	dir       string
	logPath   string
	started   time.Time
	phase     string
	phaseAt   time.Time
	st        stream
	pgid      int
	done      bool
	exit      int
	result    string
	resultMsg string
	next      string
	detail    string
	liveRel   string
	err       *ErrBody
	leaseLeft bool
	cancelled bool
	approve   chan string // the approving peer, once
	stop      chan struct{}
	changed   chan struct{}
	polled    string // the phase at the caller's last poll
	histTop   int64  // the newest history row before the child started
	killed    bool
	approved  bool      // a person approved it (the cancel window closes only when its child runs)
	cancelReq bool      // cancelled after approval, before its child started
	timedOut  bool      // nobody approved it in time
	stopO     sync.Once // o.stop is closed once
	ev        *evidence // what the server said when it ended
}

func (o *op) setPhase(p string, now time.Time) {
	if o.phase != p {
		o.phase, o.phaseAt = p, now
		close(o.changed)
		o.changed = make(chan struct{})
	}
}

type opsTable struct {
	mu  sync.Mutex
	ops map[string]*op
}

func newOpID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

var reOpID = regexp.MustCompile(`^[0-9a-f]{16}$`)

func (s *Server) opsDir() string { return filepath.Join(s.o.PolicyDir, "cache", "mcp-ops") }

// holder: an operation of this app that still holds it (before live)
func (s *Server) holder(host, app string) *op {
	s.opt.mu.Lock()
	defer s.opt.mu.Unlock()
	return s.holderLocked(host, app)
}

func (s *Server) holderLocked(host, app string) *op {
	for _, o := range s.opt.ops {
		o.mu.Lock()
		// held until its child ended (review S2: the stream's phase=soak is advisory and could
		// be forged by a build script)
		held := o.host == host && o.app == app && !o.done
		o.mu.Unlock()
		if held {
			return o
		}
	}
	return nil
}

// ---- the write tools ------------------------------------------------------------------------

type writeArgs struct {
	baseArgs
	App          string `json:"app" desc:"the app's name"`
	ConfirmToken string `json:"confirm_token" maxLength:"64" desc:"change_plan's confirm_token"`
}

type deployArgs struct {
	writeArgs
	Commit string `json:"commit" maxLength:"40" desc:"the plan's full commit"`
}

type rollbackArgs struct {
	writeArgs
	Release string `json:"release" maxLength:"20" desc:"the plan's target release"`
}

type powerArgs struct {
	writeArgs
	Action string `json:"action" enum:"restart|stop|start"`
}

type startedData struct {
	OperationID OpID  `json:"operation_id"`
	Phase       Enum  `json:"phase"`
	PollAfterS  int   `json:"poll_after_s"`
	Next        Const `json:"next"`
}

func runDeployTool(c *Call) *Out {
	a := c.argsV.(*deployArgs)
	return c.commit("deploy", a.writeArgs, func(p *planData) bool { return string(p.To.Commit) == a.Commit })
}

func runRollbackTool(c *Call) *Out {
	a := c.argsV.(*rollbackArgs)
	return c.commit("rollback", a.writeArgs, func(p *planData) bool { return string(p.To.Release) == a.Release })
}

func runPowerTool(c *Call) *Out {
	a := c.argsV.(*powerArgs)
	if a.Action != "restart" && a.Action != "stop" && a.Action != "start" {
		return fail(newErr(ecInvalidArg, "action is restart, stop or start", "call change_plan with the action", false))
	}
	return c.commit(a.Action, a.writeArgs, func(p *planData) bool { return true })
}

// commit: the token, the arguments against the plan, the limits; then the operation
func (c *Call) commit(action string, a writeArgs, same func(*planData) bool) *Out {
	s := c.s
	if _, e := c.writeGrant(action); e != nil {
		return fail(e)
	}
	if len(a.ConfirmToken) != 64 || !reHexAny.MatchString(a.ConfirmToken) {
		return fail(newErr("confirm_required", "a write needs the confirm_token of a plan", "call change_plan first", false))
	}
	p, why := s.tok.redeem(c.host, c.app, a.ConfirmToken, s.o.Now())
	if p == nil {
		return fail(confirmInvalid(why))
	}
	if string(p.Action) != action || string(p.Host) != c.host || string(p.App) != c.app || !same(p) {
		return fail(confirmInvalid("args_differ"))
	}
	// the app is taken now, before the slow reads: the busy check and the registration are one
	// step (review S6)
	o := &op{id: newOpID(), action: action, host: c.host, app: c.app, plan: p, started: s.o.Now(),
		approve: make(chan string, 1), stop: make(chan struct{}), changed: make(chan struct{}), histTop: p.histTop}
	s.opt.mu.Lock()
	if s.holderLocked(c.host, c.app) != nil {
		s.opt.mu.Unlock()
		e := newErr(ecBusy, "another operation of this app is running and has not gone live yet", "poll operation_status of it, then plan again", true)
		e.RetryAfterS = 15
		return fail(e)
	}
	if s.opt.ops == nil {
		s.opt.ops = map[string]*op{}
	}
	s.opt.ops[o.id] = o
	s.opt.mu.Unlock()
	drop := func() {
		s.opt.mu.Lock()
		delete(s.opt.ops, o.id)
		s.opt.mu.Unlock()
	}
	defer func() { // a panic from here on does not leave the app held (re-review R4)
		if v := recover(); v != nil {
			if o.started2() {
				s.finishOp(o, "", newErr(ecInternal, "tando-mcp failed while it started the write", "a person runs `tando mcp audit -n 5`", false))
			} else {
				drop()
				s.unreserve(c.host, c.app)
			}
			panic(v)
		}
	}()
	if e := c.writeLimits(action); e != nil {
		drop()
		return fail(e)
	}
	// what depends on this process's state and the unlock marker is decided again now, not only
	// when the plan was read (review B1): a client-mode write escalates to approve when it would
	// be the first after an unlock or the first of a further app now
	ac := c.conf.Apps[appKey(c.host, c.app)]
	// mcp.conf as it is now (review N1): another folder or branch voids the plan; a confirm line
	// tightened to approve applies to it
	if ac == nil || action == "deploy" && (ac.Folder != string(p.Folder) || ac.Branch != string(p.Branch)) {
		drop()
		return fail(confirmInvalid("state_changed"))
	}
	if ac.Confirm != p.confMode && ac.Confirm == "approve" {
		p.Confirm = "approve"
	}
	if s.unlockedSince(c.host, c.app, c.histNow) && !contains(enumStrings(p.Escalations), escAfterUnlock) {
		p.Escalations = append(p.Escalations, escAfterUnlock)
		p.Confirm = "approve"
	}
	reserved := false
	if p.Confirm == "client" {
		if s.reserveWrite(c.host, c.app, ac) {
			reserved = true
		} else {
			p.Escalations = append(p.Escalations, escCrossApp)
			p.Confirm = "approve"
		}
	}
	unreserve := func() {
		if reserved {
			s.unreserve(c.host, c.app)
		}
	}
	o.argv = writeArgv(p)
	o.dir = "/"
	if action == "deploy" {
		o.dir = string(p.Folder)
	}
	if err := AllowArgv(o.argv); err != nil {
		unreserve()
		drop()
		return fail(newErr(ecInternal, "tando-mcp built a write outside its shape table (a bug)", "a person runs `tando mcp audit -n 5`", false))
	}
	if action == "restart" || action == "stop" || action == "start" {
		s.limits.take("power:"+c.host+"/"+c.app, 4, time.Hour)
	}
	if err := os.MkdirAll(s.opsDir(), 0o700); err == nil {
		o.logPath = filepath.Join(s.opsDir(), o.id+".log")
		_ = os.WriteFile(o.logPath, []byte(fmt.Sprintf("# tando-mcp operation %s %s %s/%s %d\n", o.id, action, c.host, c.app, o.started.Unix())), 0o600)
	}
	s.audit.Write(Rec{Event: "write", Tool: c.tool.Name, Host: c.host, App: c.app, Code: string(p.Confirm),
		Note: "operation " + o.id + " target " + string(p.To.Commit) + string(p.To.Release) + " escalations " + strings.Join(enumStrings(p.Escalations), ",")})
	d := &startedData{OperationID: OpID(o.id), PollAfterS: 5}
	if p.Confirm == "approve" {
		o.mu.Lock()
		o.setPhase("awaiting_approval", s.o.Now())
		o.mu.Unlock()
		go s.awaitApproval(o)
		d.Phase = "awaiting_approval"
		d.Next = "ask the person to run `tando mcp approve` in a terminal, then poll operation_status"
		return &Out{Data: d, Summary: Const("The " + action + " of " + c.app + " on " + c.host + " waits for a person to approve it (tando mcp approve)."),
			Hints: []Const{Const(`operation_status {"operation_id": "` + o.id + `"}`)}}
	}
	if e := s.precheck(o); e != nil {
		unreserve()
		s.finishOp(o, "", e)
		return fail(e)
	}
	s.startOp(o)
	if !o.started2() {
		unreserve()
	}
	o.mu.Lock()
	d.Phase = Enum(o.phase)
	o.mu.Unlock()
	d.Next = "poll operation_status (it long-polls up to wait_s)"
	return &Out{Data: d, Summary: Const("The " + action + " of " + c.app + " on " + c.host + " started (operation " + o.id + ")."),
		Hints: []Const{Const(`operation_status {"operation_id": "` + o.id + `"}`)}}
}

// writeArgv: the shape of the write (5.5)
func writeArgv(p *planData) []string {
	h, a := string(p.Host), string(p.App)
	switch p.Action {
	case "deploy":
		return []string{"deploy", "-a", a, "-H", h, "--wait", "--ref", string(p.To.Commit), "--progress-fd", "3"}
	case "rollback":
		argv := []string{"rollback", a, string(p.To.Release), "-H", h, "--progress-fd", "3"}
		if p.yes {
			argv = append(argv, "--yes")
		}
		return argv
	}
	return []string{string(p.Action), a, "-H", h, "--progress-fd", "3"}
}

// writeLimits (7.7): the lock and the writes an hour from the server's history; app_power 4 an
// hour in this process
func (c *Call) writeLimits(action string) *ErrBody {
	snap, e := c.snapshot(c.host, c.app, "")
	if e != nil {
		return e
	}
	c.histNow = 0
	for _, h := range snap.Get("app").Get("history").Arr() {
		if at := h.Get("at").I64(); at > c.histNow {
			c.histNow = at
		}
	}
	if e := c.serverSkew(snap); e != nil {
		return e
	}
	hist := snap.Get("app").Get("history").Arr()
	now := c.s.o.Now().Unix()
	if lockedBy(hist, c.s.unlockMarker(c.host, c.app)) {
		return newErr("locked", Const("the last two deploys of "+c.app+" failed after their release command or were rolled back: writes are locked"),
			Const("a person looks at the app, then runs `tando mcp unlock "+c.host+"/"+c.app+"`"), false)
	}
	n := 0
	var oldest int64
	for _, h := range hist {
		k := h.Get("kind").Str()
		at := h.Get("at").I64()
		if (k == "deploy" || k == "rollback") && now-at < 3600 {
			n++
			if oldest == 0 || at < oldest {
				oldest = at
			}
		}
	}
	if (action == "deploy" || action == "rollback") && n >= c.conf.WritesHour {
		e := newErr(ecRateLimited, Const(fmt.Sprintf("%d deploys and rollbacks of this app in the last hour: the limit (limit.writes_per_hour)", n)), "wait until lifts_at", true)
		e.LiftsAt = mkStamp(oldest + 3600)
		return e
	}
	if action == "restart" || action == "stop" || action == "start" {
		if ok, lift := c.s.limits.peek("power:"+c.host+"/"+c.app, 4, time.Hour); !ok {
			e := newErr(ecRateLimited, "4 restarts, stops and starts of this app an hour: the limit", "wait until lifts_at", true)
			e.LiftsAt = mkStamp(lift.Unix() + 1)
			return e
		}
	}
	return nil
}

// lockedBy: the two newest deploy rows rolled back, or failed with release_s set, and no unlock
// marker newer than both
func lockedBy(hist []J, marker int64) bool {
	var bad []int64
	for _, h := range hist {
		if h.Get("kind").Str() != "deploy" {
			continue
		}
		r := h.Get("result").Str()
		failedRelease := r == "failed" && !h.Get("release_s").IsNull() && h.Has("release_s")
		if r == "rolledback" || failedRelease {
			bad = append(bad, h.Get("at").I64())
		} else {
			return len(bad) >= 2 && marker <= minI(bad)
		}
		if len(bad) == 2 {
			return marker <= minI(bad)
		}
	}
	return false
}

func minI(a []int64) int64 {
	m := a[0]
	for _, x := range a {
		if x < m {
			m = x
		}
	}
	return m
}

// serverSkew: W1 needs the server's TANDO_FROM=mcp (phase 2): a server of another version than
// this client answers version_skew (a pre-N5 agent would log the write with the plain address)
func (c *Call) serverSkew(snap J) *ErrBody {
	sv, cv := baseVer(snap.Get("server_version").Str()), baseVer(snap.Get("client_version").Str())
	if sv == "" || cv == "" || sv != cv { // a missing version refuses too (review S5)
		return newErr(ecVersionSkew, Const("the server's tando is "+orUnknown(string(mkVersion(sv, nil)))+" and this client "+orUnknown(string(mkVersion(cv, nil)))+": writes need the same version"),
			Const("a person runs `tando host setup "+c.host+"`"), false)
	}
	return nil
}

// precheck: after approval and before execve, the app's current release is the plan's and the
// commit still exists in the folder (6.2)
func (s *Server) precheck(o *op) *ErrBody {
	c := s.opCall(o)
	snap, e := c.snapshot(o.host, o.app, "")
	if e != nil {
		return e
	}
	cur := ""
	for _, r := range snap.Get("app").Get("releases").Arr() {
		if r.Get("current").Bool() {
			cur = r.Get("id").Str()
		}
	}
	if cur == "" {
		if row, ok := appRow(snap, o.app); ok {
			cur = row.Get("release").Str()
		}
	}
	if cur != o.plan.liveRel {
		return confirmInvalid("state_changed")
	}
	// the cut-off of this operation's history rows: what the server shows just before execve
	// (review B4), not when the plan was read
	o.histTop = 0
	for _, h := range snap.Get("app").Get("history").Arr() {
		if at := h.Get("at").I64(); at > o.histTop {
			o.histTop = at
		}
	}
	if o.action == "deploy" {
		if _, err := c.git("cat-file", "-e", string(o.plan.To.Commit)+"^{commit}"); err != nil {
			return confirmInvalid("state_changed")
		}
	}
	return nil
}

// opCall: a Call of the server's own (for the reads an operation makes)
func (s *Server) opCall(o *op) *Call {
	conf, _ := s.policy.Get()
	c := &Call{ctx: context.Background(), s: s, tool: s.byName["operation_status"], conf: conf, host: o.host, app: o.app, rd: &Redactor{}}
	if conf == nil {
		c.conf = &Conf{Apps: map[string]*AppConf{}, Hosts: map[string]bool{}}
	}
	return c
}

func (s *Server) awaitApproval(o *op) {
	t := time.NewTimer(approvalWait)
	defer t.Stop()
	select {
	case peer := <-o.approve:
		o.mu.Lock()
		o.approved = true
		o.mu.Unlock()
		s.audit.Write(Rec{Event: "approved", Host: o.host, App: o.app, Note: "operation " + o.id + " by " + peer})
		if e := s.precheck(o); e != nil {
			s.finishOp(o, "", e)
			return
		}
		s.startOp(o)
	case <-o.stop:
		s.finishOp(o, "cancelled", nil)
	case <-t.C:
		o.mu.Lock()
		o.timedOut = true
		o.mu.Unlock()
		s.finishOp(o, "", newErr("approval_timeout", "nobody approved it within 10 minutes", "plan again and ask the person to run `tando mcp approve`", false))
	}
}

// startOp: the child, in its own process group, its output to the operation's log, fd 3 the stream
func (s *Server) startOp(o *op) {
	o.mu.Lock()
	stop := o.cancelReq
	o.mu.Unlock()
	if stop {
		s.finishOp(o, "cancelled", nil)
		return
	}
	// fd 3 is one end of a socket pair, not a pipe: a pipe could be opened again by another
	// process of this user through /proc/<pid>/fd (N6 review)
	// both ends close-on-exec from the start (created under ForkLock, as os/exec's own pipes are),
	// so no other child started meanwhile inherits them (review S7); ExtraFiles gives the write
	// end to this child alone, as its fd 3
	syscall.ForkLock.RLock()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fds[0])
		syscall.CloseOnExec(fds[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		s.finishOp(o, "", newErr(ecInternal, "no socket pair for the progress stream", "", false))
		return
	}
	pr, pw := os.NewFile(uintptr(fds[0]), "progress-r"), os.NewFile(uintptr(fds[1]), "progress-w")
	logf, err := os.OpenFile(o.logPath, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		pr.Close()
		pw.Close()
		s.finishOp(o, "", newErr(ecInternal, "cannot write the operation's log", "", false))
		return
	}
	cmd := exec.Command(s.o.Tando, o.argv...)
	cmd.Dir = o.dir
	env := ChildEnv(os.Environ(), "TANDO_COLOR=never", "TANDO_FROM=mcp", "PWD="+o.dir)
	if o.action == "deploy" {
		env = append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
	}
	cmd.Env = env
	cmd.ExtraFiles = []*os.File{pw} // fd 3
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	first := "prepare"
	if o.action != "deploy" {
		first = "running"
	}
	if err := cmd.Start(); err != nil {
		pr.Close()
		pw.Close()
		logf.Close()
		s.finishOp(o, "", newErr(ecInternal, "the tando CLI could not be started", "a person runs `tando mcp audit -n 5`", false))
		return
	}
	pw.Close()
	// written only now that its child runs (review B2): a write refused, denied, cancelled or timed
	// out before it started does not count for the cross-app rule
	s.markWritten(o.host, o.app)
	o.mu.Lock()
	o.pgid = cmd.Process.Pid
	if o.cancelReq { // a cancel that came while it started (re-review R1)
		defer s.terminate(o, o.pgid)
	}
	o.setPhase(first, s.o.Now())
	o.mu.Unlock()
	lines := make(chan string, 64)
	readerDone := make(chan struct{})
	go func() { // the stream; it is ended when the child exits, never by EOF alone
		defer close(lines)
		br := bufio.NewReaderSize(pr, 4096)
		for {
			l, err := br.ReadString('\n')
			if len(l) > 0 && strings.HasSuffix(l, "\n") {
				select {
				case lines <- strings.TrimSuffix(l, "\n"):
				case <-readerDone: // (nobody reads any more: a stray writer cannot keep this goroutine, review N8)
					return
				}
			} else if err == bufio.ErrBufferFull {
				for err == bufio.ErrBufferFull { // an over-long line is dropped whole
					_, err = br.ReadString('\n')
				}
				select {
				case lines <- string(make([]byte, 600)):
				case <-readerDone:
					return
				}
			}
			if err != nil && err != bufio.ErrBufferFull {
				return
			}
		}
	}()
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	go func() {
		deadline := time.NewTimer(writeMax)
		defer deadline.Stop()
		var werr error
		running := true
		for running {
			select {
			case l, ok := <-lines:
				if !ok {
					lines = nil
					continue
				}
				s.onLine(o, l)
			case werr = <-exited:
				running = false
			case <-deadline.C:
				s.terminate(o, o.pgid) // (TERM, then KILL: review N4)
			}
		}
		// the child ended: what is in the pipe is read; a stray process holding the descriptor
		// does not keep the reader (it is closed after a moment)
		grace := time.After(time.Second)
	drain:
		for lines != nil {
			select {
			case l, ok := <-lines:
				if !ok {
					break drain
				}
				s.onLine(o, l)
			case <-grace:
				pr.Close()
				break drain
			}
		}
		pr.Close()
		close(readerDone)
		logf.Close()
		code := 0
		if ee, ok := werr.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if werr != nil {
			code = -1
		}
		o.mu.Lock()
		o.exit = code
		o.mu.Unlock()
		s.finishOp(o, "", nil)
	}()
}

func (s *Server) onLine(o *op, l string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.st.apply(l, o.action) {
		return
	}
	if strings.HasPrefix(l, "phase=") {
		o.setPhase(o.st.phase, s.o.Now())
	}
}

// finishOp: the operation's result. The progress stream is advisory (a build script of the same
// user can forge it): every outcome comes from the server (its history and the app's state),
// cross-checked against the release id; the stream only names the phase it stopped in.
func (s *Server) finishOp(o *op, forced string, e *ErrBody) {
	o.mu.Lock()
	if o.done {
		o.mu.Unlock()
		return
	}
	st, exit := o.st, o.exit
	o.mu.Unlock()
	ev := &evidence{}
	if e == nil && forced == "" {
		c := s.opCall(o)
		if snap, err := c.snapshot(o.host, o.app, ""); err == nil {
			ev.read = true
			ev.live = currentRelease(snap, o.app)
			if row, ok := appRow(snap, o.app); ok {
				ev.state = row.Get("state_reason").Str()
			}
			want := "deploy"
			if o.action == "rollback" {
				want = "rollback"
			}
			// this operation's row only (review B4): newer than the child's start, of the
			// release the CLI named, and for a deploy that release's commit is the plan's
			commits := map[string]string{}
			for _, r := range snap.Get("app").Get("releases").Arr() {
				commits[r.Get("id").Str()] = r.Get("commit").Str()
			}
			wantRel := st.release
			if o.action == "rollback" {
				wantRel = string(o.plan.To.Release)
			}
			for _, h := range snap.Get("app").Get("history").Arr() {
				rel := h.Get("release").Str()
				if h.Get("at").I64() <= o.histTop || h.Get("kind").Str() != want || wantRel == "" || rel != wantRel {
					continue
				}
				if o.action == "deploy" {
					cm := h.Get("commit").Str()
					if cm == "" {
						cm = commits[rel]
					}
					if cm != string(o.plan.To.Commit) {
						ev.foreign = true // a row of that release, but not of this commit
						continue
					}
				}
				x := h
				ev.row = &x
				break
			}
			for _, h := range snap.Get("app").Get("history").Arr() {
				if h.Get("at").I64() > o.histTop && h.Get("kind").Str() == want && ev.row == nil {
					ev.other = true // another deploy reached the server meanwhile
				}
			}
		}
	}
	res, msg, next, detail := "", "", "", ""
	switch {
	case e != nil:
		res = string(e.Code)
	case forced == "cancelled":
		res, msg = "cancelled", "nothing was deployed: the operation was cancelled before it started"
	default:
		res, msg, next, detail = s.judge(o, st, exit, ev)
	}
	o.mu.Lock()
	o.ev = ev
	if forced == "cancelled" {
		o.cancelled = true // (it never started)
	}
	o.liveRel = ev.live
	o.done, o.result, o.resultMsg, o.next, o.detail, o.err = true, res, msg, next, detail, e
	o.setPhase("done", s.o.Now())
	o.mu.Unlock()
	s.audit.Write(Rec{Event: "result", Host: o.host, App: o.app, Code: res, Note: "operation " + o.id})
}

// evidence: what the server says after the child ended
type evidence struct {
	foreign bool   // a row of the named release whose commit is not the plan's
	other   bool   // another operation's row is newer than this child's start
	read    bool   // the snapshot answered
	row     *J     // the new history row (deploy or rollback) of this operation
	live    string // the release live now
	state   string // the app's state_reason now
}

func currentRelease(snap J, app string) string {
	for _, r := range snap.Get("app").Get("releases").Arr() {
		if r.Get("current").Bool() {
			return r.Get("id").Str()
		}
	}
	if row, ok := appRow(snap, app); ok {
		return row.Get("release").Str()
	}
	return ""
}

// judge: the result table of 6.4, from the server's evidence only; the stream's last phase only
// says where a run that changed nothing stopped
func (s *Server) judge(o *op, st stream, exit int, ev *evidence) (res, msg, next, detail string) {
	tail := func(n int) string { return lastLines(o.logPath, n) }
	if !ev.read {
		return "unknown", "the server could not be read after the operation", "call app_status", tail(10)
	}
	unchanged := ev.row == nil && ev.live == o.plan.liveRel && !ev.foreign
	switch o.action {
	case "restart", "start":
		if exit != 0 { // the CLI refused or failed: what it did is not ok, whatever the state (review S4)
			if unchanged {
				return "not_started", "the CLI did not do it (exit status " + strconv.Itoa(exit) + ")", "call app_status", tail(10)
			}
			return "failed", "the CLI failed (exit status " + strconv.Itoa(exit) + ")", "call app_status and logs_fetch", tail(10)
		}
		if ev.state == "running" || ev.state == "static" {
			return "ok", "the app runs", "", ""
		}
		return "failed", "the app does not run now (" + orDash(string(mkEnum(ev.state, nil, enumStateReason...))) + ")", "call app_status and logs_fetch", tail(10)
	case "stop":
		if exit != 0 {
			return "failed", "the CLI failed (exit status " + strconv.Itoa(exit) + ")", "call app_status", tail(10)
		}
		if ev.state == "stopped" {
			return "ok", "the app is stopped", "", ""
		}
		return "failed", "the app is not stopped (" + orDash(string(mkEnum(ev.state, nil, enumStateReason...))) + ")", "call app_status", tail(10)
	case "rollback":
		if ev.row != nil {
			r := ev.row.Get("result").Str()
			if (r == "verified" || r == "ok") && ev.live == string(o.plan.To.Release) {
				return "verified", "release " + string(o.plan.To.Release) + " is live again and passed its check", "", ""
			}
			return "failed", "the rollback did not verify (" + string(histResult(r, nil)) + ")", "call app_status", ev.row.Get("note").Str()
		}
		if unchanged {
			return "not_started", "nothing was changed on the server", "call doctor", tail(10)
		}
		return "unknown", "the live release changed, but no rollback row says how", "call deployments", tail(10)
	}
	// deploy
	if ev.row == nil {
		if !unchanged {
			return "unknown", "the live release changed, but no deploy row of it is there yet", "call deployments", tail(10)
		}
		// nothing reached the server: the CLI's exit status and the stream's last phase only say
		// where it stopped (a forged line can only mislabel a run that changed nothing)
		switch {
		case st.release != "":
			return "unknown", "the CLI said it uploaded a release, but the server has no row of it", "call deployments and app_status", tail(10)
		case ev.other: // a row of the app since the child started that is not this one's: not "nothing reached the server" (re-review R3)
			return "unknown", "the server shows a deploy since this one started that is not provably this one", "call deployments and app_status", tail(10)
		case exit == 0 && (st.alreadyLive || o.plan.From.Commit == o.plan.To.Commit):
			return "already_live", "nothing changed, nothing was restarted: what this commit builds is live already", "", ""
		case exit == 0:
			return "unknown", "the CLI ended well but the server shows nothing new", "call deployments and app_status", tail(10)
		case st.refused != "" && st.refused != "not_started":
			return "refused", "the server refused it (" + st.refused + ")", "call app_status", tail(10)
		case st.refused == "" && (st.phase == "prepare" || st.phase == "build" || st.phase == ""):
			bl := buildLog(o.dir, 40)
			if st.phase != "build" || bl == "" {
				bl = tail(40)
			}
			return "build_failed", "the build (or the checkout before it) failed; nothing reached the server", "fix the build (its lines are in untrusted_detail), commit, plan again", bl
		}
		return "not_started", "nothing was changed on the server", "call doctor", tail(10)
	}
	rel := ev.row.Get("release").Str()
	if st.release != "" && rel != st.release {
		detail = "the progress stream named another release than the server's row"
	}
	switch r := ev.row.Get("result").Str(); {
	case r == "verified" || r == "ok":
		return "verified", "release " + rel + " is live and passed its soak", "", detail
	case r == "superseded":
		return "superseded", "release " + rel + " is live, not verified: a newer deploy replaced its soak", "", detail
	case r == "failed" && (!ev.row.Has("switch_s") || ev.row.Get("switch_s").IsNull()):
		nx := `logs_fetch {"host": "` + o.host + `", "app": "` + o.app + `", "deploy": "` + string(mkRelease(rel, nil)) + `"}`
		if ev.row.Get("release_s").IsNull() {
			return "preflight_failed", "the new release failed its check; the running app was not touched", nx, ev.row.Get("note").Str()
		}
		return "release_failed", "the release command failed and may have run in part; the running app was not switched", nx, ev.row.Get("note").Str()
	case r == "rolledback":
		return "rolledback", "release " + rel + " went live, failed, and the server returned to " + ev.live + ", which is serving now",
			"diagnose it (logs_fetch, errors_list); do not deploy again", tail(20)
	}
	return "unknown", "the outcome is not known", "call app_status", ev.row.Get("note").Str()
}

// buildLog: the last n lines of the folder's .tando/build.log, never through a link: .tando must
// be a directory and build.log a regular file (opened with O_NOFOLLOW, checked with fstat), else
// nothing (review S8: a commit could track it as a link to a credentials file)
func buildLog(dir string, n int) string {
	d := filepath.Join(dir, ".tando")
	if fi, err := os.Lstat(d); err != nil || !fi.IsDir() {
		return ""
	}
	f, err := os.OpenFile(filepath.Join(d, "build.log"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	return tailOf(f, n)
}

// lastLines: the file's last n lines (the operation's log, the build log)
func lastLines(path string, n int) string {
	if path == "" {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	return tailOf(f, n)
}

func tailOf(f *os.File, n int) string {
	if fi, err := f.Stat(); err == nil && fi.Size() > 256<<10 {
		_, _ = f.Seek(-256<<10, io.SeekEnd)
	}
	b, _ := io.ReadAll(io.LimitReader(f, 256<<10))
	ls := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	var keep []string
	for _, l := range ls {
		if !strings.HasPrefix(l, "# tando-mcp operation ") {
			keep = append(keep, l)
		}
	}
	if len(keep) > n {
		keep = keep[len(keep)-n:]
	}
	return strings.Join(keep, "\n")
}

// ---- operation_status and operation_cancel -----------------------------------------------------

type opStatusData struct {
	OperationID         OpID      `json:"operation_id"`
	Action              Enum      `json:"action,omitempty"`
	Host                Host      `json:"host,omitempty"`
	App                 App       `json:"app,omitempty"`
	Phase               Enum      `json:"phase"`
	PhaseElapsedS       int64     `json:"phase_elapsed_s"`
	UntrustedWaitingFor Untrusted `json:"untrusted_waiting_for,omitempty" cut:"400"`
	Live                bool      `json:"live"`
	Result              Enum      `json:"result,omitempty"`
	Release             Release   `json:"release,omitempty"`
	LiveRelease         Release   `json:"live_release,omitempty"`
	Link                Link      `json:"link,omitempty"`
	UntrustedLogTail    Untrusted `json:"untrusted_log_tail,omitempty" cut:"6000"`
	UntrustedDetail     Untrusted `json:"untrusted_detail,omitempty" cut:"6000"`
	LeaseLeft           bool      `json:"lease_left,omitempty"`
	Cancelled           bool      `json:"cancelled,omitempty"`
	Next                Const     `json:"next"`
}

func (s *Server) findOp(id string) *op {
	s.opt.mu.Lock()
	defer s.opt.mu.Unlock()
	return s.opt.ops[id]
}

func runOpStatus(c *Call) *Out {
	a := c.argsV.(*opStatusArgs)
	wait, tl := 25, 20
	if a.WaitS != nil {
		wait = *a.WaitS
	}
	if a.TailLines != nil {
		tl = *a.TailLines
	}
	if wait < 0 || wait > 50 || tl < 0 || tl > 40 {
		return fail(newErr(ecInvalidArg, "wait_s is 0 to 50, tail_lines 0 to 40", "call again with values in range", false))
	}
	if !reOpID.MatchString(a.OperationID) {
		return fail(newErr(ecInvalidArg, "operation_id is 16 hex characters", "use the operation_id a write answered", false))
	}
	o := c.s.findOp(a.OperationID)
	if o == nil {
		return fail(c.s.lostOp(c, a.OperationID))
	}
	c.host, c.app = o.host, o.app
	o.mu.Lock()
	ch, ph := o.changed, o.phase
	o.mu.Unlock()
	if ph == o.polledPhase() && !o.isDone() && wait > 0 {
		t := time.NewTimer(time.Duration(wait) * time.Second)
		select {
		case <-ch:
		case <-t.C:
		case <-c.ctx.Done():
		}
		t.Stop()
	}
	return &Out{Data: c.s.opStatus(o, tl), Summary: Const(opSummary(o))}
}

// started2: its child was started
func (o *op) started2() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.pgid > 0
}

func (o *op) isDone() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.done
}

func (o *op) polledPhase() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.polled
}

func (s *Server) opStatus(o *op, tailLines int) *opStatusData {
	o.mu.Lock()
	defer o.mu.Unlock()
	dr := &Drops{}
	d := &opStatusData{OperationID: OpID(o.id), Action: Enum(o.action), Host: Host(o.host), App: App(o.app),
		Phase: Enum(o.phase), PhaseElapsedS: int64(s.o.Now().Sub(o.phaseAt).Seconds()), Release: mkRelease(o.st.release, dr),
		LiveRelease: mkRelease(o.liveRel, dr), LeaseLeft: o.leaseLeft, Cancelled: o.cancelled}
	if o.plan != nil {
		d.Link = o.plan.Link
	}
	if o.phase == "waiting" || o.phase == "queued" {
		d.UntrustedWaitingFor = Untrusted(o.st.waitingFor)
	}
	// live: only what the server confirmed (the stream's phase=soak is advisory)
	d.Live = o.done && (o.result == "verified" || o.result == "superseded" || o.result == "already_live")
	changed := o.polled != o.phase
	o.polled = o.phase
	if o.done {
		d.Result = mkEnum(o.result, dr, append(append([]string{"cancelled", "preflight_failed", "release_failed"}, deployRes...), append(powerRes, errorCodes...)...)...)
		d.UntrustedDetail = Untrusted(o.detail)
		d.Next = Const(o.next)
		if o.err != nil {
			d.Next = o.err.Next
		}
		if d.Next == "" {
			d.Next = "report the result"
		}
	} else {
		switch o.phase {
		case "awaiting_approval":
			d.Next = "ask the person to run `tando mcp approve` in a terminal, then poll"
		case "soak":
			d.Next = "the CLI reports the soak; poll until the result confirms it (live is set from the server)"
		default:
			d.Next = "poll operation_status again"
		}
	}
	if (changed || o.done) && tailLines > 0 {
		d.UntrustedLogTail = Untrusted(lastLines(o.logPath, tailLines))
	}
	return d
}

func opSummary(o *op) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.done {
		if o.err != nil {
			return "The " + o.action + " of " + o.app + " on " + o.host + " ended: " + string(o.err.Message) + "."
		}
		return "The " + o.action + " of " + o.app + " on " + o.host + " ended: " + o.result + "; " + o.resultMsg + "."
	}
	return "The " + o.action + " of " + o.app + " on " + o.host + " is in phase " + o.phase + "."
}

// lostOp: an id this process did not start: what its log's first line and the server's history say
func (s *Server) lostOp(c *Call, id string) *ErrBody {
	b, err := os.ReadFile(filepath.Join(s.opsDir(), id+".log"))
	if err != nil {
		return newErr(ecNotFound, "no operation of that id is known here", "call deployments for what reached the server", false)
	}
	first, _, _ := strings.Cut(string(b), "\n")
	f := strings.Fields(first)
	if len(f) != 7 || f[0] != "#" || f[3] != id {
		return newErr(ecNotFound, "no operation of that id is known here", "", false)
	}
	host, app, _ := strings.Cut(f[5], "/")
	at, _ := strconv.ParseInt(f[6], 10, 64)
	msg := "this operation was started by an earlier tando-mcp; no release was created; if a deploy says busy, a person runs `tando unlock " + app + " -H " + host + "`"
	if validHostApp(host, app) {
		if ok, _ := c.conf.Granted(c.s.o.Narrow, host, app, gStatus); !ok || !c.conf.AppOK(c.s.o.Narrow, host, app) {
			return newErr(ecNotFound, "no operation of that id is known here", "", false) // (review N5)
		}
		c.host, c.app = host, app
		if snap, e := c.snapshot(host, app, ""); e == nil {
			for _, h := range snap.Get("app").Get("history").Arr() {
				if h.Get("at").I64() >= at {
					rel := mkRelease(h.Get("release").Str(), &c.drops)
					res := histResult(h.Get("result").Str(), &c.drops)
					msg = "this operation was started by an earlier tando-mcp: release " + string(rel) + " " + string(res) + " at " + string(mkStamp(h.Get("at").I64()))
					break
				}
			}
		}
	}
	return newErr(ecOperationLost, Const(msg), "call deployments", false)
}

type opCancelArgs struct {
	baseArgs
	OperationID string `json:"operation_id" maxLength:"64"`
}

func runOpCancel(c *Call) *Out {
	a := c.argsV.(*opCancelArgs)
	if !reOpID.MatchString(a.OperationID) {
		return fail(newErr(ecInvalidArg, "operation_id is 16 hex characters", "use the operation_id a write answered", false))
	}
	o := c.s.findOp(a.OperationID)
	if o == nil {
		return fail(c.s.lostOp(c, a.OperationID))
	}
	c.host, c.app = o.host, o.app
	o.mu.Lock()
	ph, done, pg, approved := o.phase, o.done, o.pgid, o.approved
	if !done && pg == 0 {
		o.cancelReq = true // its child not started yet: it will not start (review S3, re-review R1)
	}
	o.mu.Unlock()
	if done {
		return &Out{Data: c.s.opStatus(o, 0), Summary: Const(opSummary(o))}
	}
	switch {
	case ph == "awaiting_approval" && !approved:
		o.stopOnce()
	case pg == 0:
		// approved and about to start: cancelReq stops it
	case c.s.begunOnServer(o):
		e := newErr("too_late_to_cancel", "the server shows the activation began", "let it finish; then rollback if needed", false)
		return fail(e)
	default:
		c.s.terminate(o, pg)
	}
	t := time.NewTimer(termGrace + 10*time.Second)
	defer t.Stop()
	for !o.isDone() {
		o.mu.Lock()
		ch := o.changed
		o.mu.Unlock()
		select {
		case <-ch:
		case <-t.C:
			return fail(newErr(ecInternal, "the operation did not end after SIGKILL", "a person runs `tando mcp audit -n 5`", false))
		}
	}
	o.mu.Lock()
	// what the server says, not the stream (review S3): nothing new there, the same live release
	if o.cancelled || o.ev != nil && o.ev.read && o.ev.row == nil && !o.ev.other && !o.ev.foreign && (o.plan == nil || o.ev.live == o.plan.liveRel) {
		o.cancelled = true
	}
	if o.killed { // it needed SIGKILL: an upload lease may be left
		o.leaseLeft = true
		o.next = "a person runs `tando unlock " + o.app + " -H " + o.host + "`"
	}
	o.mu.Unlock()
	d := c.s.opStatus(o, 10)
	sum := "Cancelled: nothing was deployed."
	if !d.Cancelled {
		sum = opSummary(o)
	}
	return &Out{Data: d, Summary: Const(sum)}
}

// begunOnServer: the server shows this operation's activation, or any change since the child
// started (a row, another live release, the app deploying): from then on it is too late to cancel
// (review S2: decided from the server, never from the stream's phases)
func (s *Server) begunOnServer(o *op) bool {
	c := s.opCall(o)
	snap, e := c.snapshot(o.host, o.app, "")
	if e != nil {
		return true // (unknown: do not claim it can be stopped cleanly)
	}
	if o.plan != nil && currentRelease(snap, o.app) != o.plan.liveRel {
		return true
	}
	if row, ok := appRow(snap, o.app); ok {
		switch row.Get("state_reason").Str() {
		case "deploying", "activating":
			return true
		}
	}
	for _, h := range snap.Get("app").Get("history").Arr() {
		if h.Get("at").I64() > o.histTop {
			return true
		}
	}
	return false
}

func (o *op) stopOnce() {
	o.stopO.Do(func() { close(o.stop) })
}

// terminate: SIGTERM to the group, SIGKILL after 15 s
func (s *Server) terminate(o *op, pg int) {
	if pg <= 1 {
		return
	}
	_ = syscall.Kill(-pg, syscall.SIGTERM)
	go func() {
		// until the group is seen empty (ESRCH): then nothing more is sent, so a group id reused
		// meanwhile is never signalled (re-review R2); after the grace, SIGKILL to the group
		end := time.Now().Add(termGrace)
		for time.Now().Before(end) {
			if err := syscall.Kill(-pg, 0); err == syscall.ESRCH {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		if err := syscall.Kill(-pg, syscall.SIGKILL); err == nil && !o.isDone() {
			o.mu.Lock()
			o.killed = true
			o.mu.Unlock()
		}
	}()
}

// shutdownOps: stdin ended: children in a cancellable phase are ended as by cancel; later phases
// finish on the server (D12)
func (s *Server) shutdownOps() {
	s.opt.mu.Lock()
	var all []*op
	for _, o := range s.opt.ops {
		all = append(all, o)
	}
	s.opt.mu.Unlock()
	var wg sync.WaitGroup
	for _, o := range all {
		o.mu.Lock()
		done, pg := o.done, o.pgid
		if pg == 0 {
			o.cancelReq = true
		}
		o.mu.Unlock()
		if done {
			continue
		}
		if pg == 0 {
			o.stopOnce()
			continue
		}
		if s.begunOnServer(o) { // later phases finish on the server (D12)
			continue
		}
		s.terminate(o, pg)
		wg.Add(1)
		go func(o *op) {
			defer wg.Done()
			end := time.Now().Add(termGrace + 5*time.Second)
			for !o.isDone() && time.Now().Before(end) {
				time.Sleep(100 * time.Millisecond)
			}
		}(o)
	}
	wg.Wait()
}

func validHostApp(h, a string) bool { return mkHost(h, nil) != "" && mkApp(a, nil) != "" }
