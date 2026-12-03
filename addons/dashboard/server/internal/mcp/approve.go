package mcp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The human gate (7.2): `tando mcp approve` talks to every running tando-mcp over its unix socket
// (~/.config/tando/run/mcp-<pid>.sock, the directory 0700, the socket 0600), lists the operations
// that wait, prints the plan as it is now, and approves one when the person types the app's name
// at the terminal. The peer's pid and program go to the audit log. `tando mcp unlock` writes the
// marker (mcp-unlock) that lifts a lock. Any process of this user can speak the socket: a gate
// against a model without a shell, not against one with (section 1).

func (s *Server) runDir() string { return filepath.Join(s.o.PolicyDir, "run") }

type sockReq struct {
	Op  string `json:"op"` // list | approve | deny
	ID  string `json:"id,omitempty"`
	App string `json:"app,omitempty"` // approve: the name the person typed
}

// pendingView: what the approval prompt prints (values re-read when it asks)
type pendingView struct {
	ID          string   `json:"id"`
	Action      string   `json:"action"`
	Host        string   `json:"host"`
	App         string   `json:"app"`
	Folder      string   `json:"folder,omitempty"`
	Branch      string   `json:"branch,omitempty"`
	From        string   `json:"from,omitempty"`
	To          string   `json:"to,omitempty"`
	Commit      string   `json:"commit,omitempty"`
	Ahead       *int     `json:"commits_ahead,omitempty"`
	AuthorDate  string   `json:"author_date,omitempty"`
	Escalations []string `json:"escalations"`
	Warnings    []string `json:"warnings,omitempty"`
	Subject     string   `json:"subject,omitempty"`  // written by the commit's author
	Branches    []string `json:"branches,omitempty"` // local branches containing it, the same
	Changed     bool     `json:"changed,omitempty"`  // the plan read now differs from the one approved
	Waiting     int64    `json:"waiting_s"`
}

type sockResp struct {
	Pending []pendingView `json:"pending,omitempty"`
	OK      bool          `json:"ok,omitempty"`
	Error   string        `json:"error,omitempty"`
}

// listenApproval: the socket of this process (removed when it ends)
func (s *Server) listenApproval() (func(), error) {
	dir := s.runDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	_ = os.Chmod(dir, 0o700)
	p := filepath.Join(dir, "mcp-"+strconv.Itoa(os.Getpid())+".sock")
	_ = os.Remove(p)
	old := umask(0o177)
	ln, err := net.Listen("unix", p)
	umask(old)
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(p, 0o600)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serveApproval(conn.(*net.UnixConn))
		}
	}()
	return func() { ln.Close(); _ = os.Remove(p) }, nil
}

func (s *Server) serveApproval(conn *net.UnixConn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Minute))
	peer := peerOf(conn)
	br := bufio.NewReaderSize(io.LimitReader(conn, 64<<10), 4096)
	enc := json.NewEncoder(conn)
	for {
		l, err := br.ReadBytes('\n')
		if err != nil {
			return
		}
		var q sockReq
		if json.Unmarshal(l, &q) != nil {
			_ = enc.Encode(sockResp{Error: "bad request"})
			return
		}
		switch q.Op {
		case "list":
			_ = enc.Encode(sockResp{Pending: s.pendingViews()})
		case "approve", "deny":
			_ = enc.Encode(s.decide(q, peer))
		default:
			_ = enc.Encode(sockResp{Error: "unknown op"})
		}
	}
}

func (s *Server) pendingViews() []pendingView {
	s.opt.mu.Lock()
	var ops []*op
	for _, o := range s.opt.ops {
		ops = append(ops, o)
	}
	s.opt.mu.Unlock()
	sort.Slice(ops, func(a, b int) bool { return ops[a].started.Before(ops[b].started) })
	out := []pendingView{}
	for _, o := range ops {
		o.mu.Lock()
		wait := !o.done && o.phase == "awaiting_approval"
		o.mu.Unlock()
		if !wait {
			continue
		}
		out = append(out, s.viewOf(o))
	}
	return out
}

// viewOf: what runs (the operation's own plan), with every difference from the plan read again
// now flagged (review N2): the folder, the live release, the commit, new escalations
func (s *Server) viewOf(o *op) pendingView {
	p := o.plan
	v := viewFrom(o, p)
	c := s.opCall(o)
	np, e := c.makePlan(o.action, string(p.To.Commit), string(p.To.Release))
	if e != nil {
		v.Warnings = append(v.Warnings, "the plan could not be read again now; the values are from when it was made")
		return v
	}
	if ac := c.conf.Apps[appKey(o.host, o.app)]; ac != nil {
		s.decideConfirm(np, ac, c.conf)
		if o.action == "deploy" && ac.Folder != string(p.Folder) {
			v.Changed = true
			v.Warnings = append(v.Warnings, "mcp.conf names another folder now; this runs in "+string(p.Folder))
		}
	}
	if np.liveRel != p.liveRel {
		v.Changed = true
		v.Warnings = append(v.Warnings, "the live release is "+np.liveRel+" now, not "+p.liveRel+" (it will be refused)")
	}
	if np.To.Commit != p.To.Commit {
		v.Changed = true
	}
	for _, x := range np.Escalations {
		if !contains(enumStrings(p.Escalations), string(x)) {
			v.Changed = true
			v.Warnings = append(v.Warnings, "new now: "+string(x))
		}
	}
	return v
}

func viewFrom(o *op, p *planData) pendingView {
	v := pendingView{ID: o.id, Action: o.action, Host: o.host, App: o.app, Folder: string(p.Folder), Branch: string(p.Branch),
		From: string(p.From.Release), To: string(p.To.Release), Commit: string(p.To.Commit), Ahead: p.CommitsAhead,
		AuthorDate: sanitizeLine(p.authorDate, 40), Escalations: enumStrings(p.Escalations),
		Subject: sanitizeLine(string(p.To.UntrustedSubject), 200), Waiting: int64(time.Since(o.started).Seconds())}
	if p.UncommittedFiles != nil && *p.UncommittedFiles > 0 {
		v.Warnings = append(v.Warnings, fmt.Sprintf("%d uncommitted files are NOT part of this deploy", *p.UncommittedFiles))
	}
	if p.SchemaWarning != nil {
		w := "the database schema is newer than " + string(p.To.Release) + "'s code (" + string(p.SchemaWarning.Migrated) + " migrated it); nothing is restored by itself"
		if p.SchemaWarning.Backup != "" {
			w += "; backup " + string(p.SchemaWarning.Backup) + " holds the data as " + string(p.To.Release) + " knew it"
		}
		v.Warnings = append(v.Warnings, w)
		v.Warnings = append(v.Warnings, "approving passes --yes to the rollback")
	}
	if p.BuildChanged != nil && *p.BuildChanged {
		v.Warnings = append(v.Warnings, "build settings change: the build runs the commit's whole tree")
	}
	if len(p.SettingsChanged) > 0 {
		v.Warnings = append(v.Warnings, "settings that change: "+strings.Join(nameStrings(p.SettingsChanged), ", "))
	}
	for _, bf := range p.BuildFiles {
		v.Warnings = append(v.Warnings, "build file (from the working tree): "+sanitizeLine(string(bf.UntrustedName), 100))
	}
	if contains(v.Escalations, escConfUntracked) {
		v.Warnings = append(v.Warnings, "tando.conf is untracked: the working copy's is used, which no commit covers")
	}
	if contains(v.Escalations, escNotOnBranch) {
		for _, b := range p.branches {
			v.Branches = append(v.Branches, sanitizeLine(b, 100))
		}
	}
	return v
}

func nameStrings(n []Name) []string {
	out := make([]string, len(n))
	for i, x := range n {
		out[i] = string(x)
	}
	return out
}

// sanitizeLine: one line, no control or format characters, cut
func sanitizeLine(s string, n int) string {
	s = strings.ReplaceAll(sanitize(s), "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	c, _ := cut(s, n)
	return c
}

func (s *Server) decide(q sockReq, peer string) sockResp {
	o := s.findOp(q.ID)
	if o == nil {
		return sockResp{Error: "no such operation"}
	}
	o.mu.Lock()
	wait := !o.done && !o.timedOut && !o.approved && o.phase == "awaiting_approval"
	o.mu.Unlock()
	if !wait {
		return sockResp{Error: "it does not wait for approval (approved, ended or timed out)"}
	}
	if q.Op == "deny" {
		s.audit.Write(Rec{Event: "denied", Host: o.host, App: o.app, Note: "operation " + o.id + " by " + peer})
		o.stopOnce()
		return sockResp{OK: true}
	}
	if q.App != o.app {
		return sockResp{Error: "the name typed is not the app's"}
	}
	select {
	case o.approve <- peer:
		return sockResp{OK: true}
	default:
		return sockResp{Error: "approved already"}
	}
}

// ---- unlock markers ---------------------------------------------------------------------------

func (s *Server) unlockPath() string { return filepath.Join(s.o.PolicyDir, "mcp-unlock") }

// unlockMarker: the newest unlock of host/app (epoch seconds; 0: none)
func (s *Server) unlockMarker(host, app string) int64 {
	return readUnlock(s.unlockPath(), host+"/"+app)
}

func readUnlock(path, key string) int64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || fi.Mode().Perm()&0o077 != 0 {
		return 0 // (a marker others could write relaxes nothing)
	}
	var best int64
	sc := bufio.NewScanner(io.LimitReader(f, 1<<20))
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), " ")
		if !ok || k != key {
			continue
		}
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > best {
			best = n
		}
	}
	return best
}

// unlockedSince: an unlock newer than the app's newest history row: the next write escalates
func (s *Server) unlockedSince(host, app string, histTop int64) bool {
	m := s.unlockMarker(host, app)
	return m > 0 && m > histTop
}

// ---- the person's side: tando mcp approve, tando mcp unlock -------------------------------------

// Approve: lists what waits in every tando-mcp of this user, asks which, prints it, and approves
// when the app's name is typed
func (a *Admin) Approve() int {
	socks, _ := filepath.Glob(filepath.Join(a.PolicyDir, "run", "mcp-*.sock"))
	in := bufio.NewReader(a.In)
	type item struct {
		sock string
		v    pendingView
	}
	var items []item
	for _, sp := range socks {
		r, err := sockCall(sp, sockReq{Op: "list"})
		if err != nil {
			continue
		}
		for _, v := range r.Pending {
			items = append(items, item{sp, v})
		}
	}
	if len(items) == 0 {
		fmt.Fprintln(a.Out, "nothing waits for approval")
		return 0
	}
	for i, it := range items {
		fmt.Fprintf(a.Out, "%d) %s %s on %s (waiting %d s)\n", i+1, it.v.Action, it.v.App, it.v.Host, it.v.Waiting)
	}
	pick := 1
	if len(items) > 1 {
		fmt.Fprint(a.Out, "which one (number, or enter to stop): ")
		l, _ := in.ReadString('\n')
		n, err := strconv.Atoi(strings.TrimSpace(l))
		if err != nil || n < 1 || n > len(items) {
			fmt.Fprintln(a.Out, "nothing approved")
			return 1
		}
		pick = n
	}
	it := items[pick-1]
	// the plan read again now
	r, err := sockCall(it.sock, sockReq{Op: "list"})
	if err == nil {
		for _, v := range r.Pending {
			if v.ID == it.v.ID {
				it.v = v
			}
		}
	}
	v := it.v
	fmt.Fprintln(a.Out)
	fmt.Fprintf(a.Out, "  %s %s on %s\n", v.Action, v.App, v.Host)
	if v.Folder != "" {
		fmt.Fprintf(a.Out, "  folder      %s\n  branch      %s (configured)\n", v.Folder, v.Branch)
	}
	if v.From != "" {
		fmt.Fprintf(a.Out, "  from        %s\n", v.From)
	}
	if v.Commit != "" {
		fmt.Fprintf(a.Out, "  to          commit %s\n", v.Commit)
	} else if v.To != "" {
		fmt.Fprintf(a.Out, "  to          release %s\n", v.To)
	}
	if v.Ahead != nil {
		fmt.Fprintf(a.Out, "  commits     %d after the live one\n", *v.Ahead)
	}
	if v.AuthorDate != "" {
		fmt.Fprintf(a.Out, "  authored    %s\n", v.AuthorDate)
	}
	if len(v.Escalations) > 0 {
		fmt.Fprintf(a.Out, "  why asked   %s\n", strings.Join(v.Escalations, ", "))
	}
	for _, w := range v.Warnings {
		fmt.Fprintf(a.Out, "  WARNING     %s\n", w)
	}
	if v.Changed {
		fmt.Fprintln(a.Out, "  WARNING     the plan differs now from when the agent made it")
	}
	if v.Subject != "" {
		fmt.Fprintln(a.Out, "  subject (written by the commit's author):")
		fmt.Fprintf(a.Out, "    %s\n", v.Subject)
	}
	if len(v.Branches) > 0 {
		fmt.Fprintln(a.Out, "  local branches with it (names written by whoever made them):")
		for _, b := range v.Branches {
			fmt.Fprintf(a.Out, "    %s\n", b)
		}
	}
	fmt.Fprintf(a.Out, "\ntype the app's name (%s) to approve, anything else to deny: ", v.App)
	l, _ := in.ReadString('\n')
	typed := strings.TrimSpace(l)
	op := "approve"
	if typed != v.App {
		op = "deny"
	}
	res, err := sockCall(it.sock, sockReq{Op: op, ID: v.ID, App: typed})
	if err != nil || !res.OK {
		msg := "the server did not answer"
		if err == nil {
			msg = res.Error
		}
		fmt.Fprintln(a.Out, "not done: "+msg)
		return 1
	}
	if op == "deny" {
		fmt.Fprintln(a.Out, "denied")
		return 1
	}
	fmt.Fprintln(a.Out, "approved; the agent's next poll shows it running")
	return 0
}

func sockCall(path string, q sockReq) (*sockResp, error) {
	conn, err := net.DialTimeout("unix", path, 2*time.Second)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	b, _ := json.Marshal(q)
	if _, err := conn.Write(append(b, '\n')); err != nil {
		return nil, err
	}
	var r sockResp
	if err := json.NewDecoder(io.LimitReader(conn, 4<<20)).Decode(&r); err != nil {
		return nil, err
	}
	return &r, nil
}

// Unlock: `tando mcp unlock <host>/<app>`: the marker that lifts the lock (7.7)
func (a *Admin) Unlock(target string) int {
	h, ap, ok := strings.Cut(target, "/")
	if !ok || mkHost(h, nil) == "" || mkApp(ap, nil) == "" {
		fmt.Fprintln(a.Out, "usage: tando mcp unlock <host>/<app>")
		return 2
	}
	p := filepath.Join(a.PolicyDir, "mcp-unlock")
	if err := os.MkdirAll(a.PolicyDir, 0o700); err != nil {
		fmt.Fprintln(a.Out, "tando mcp unlock: "+err.Error())
		return 1
	}
	if fi, err := os.Lstat(p); err == nil && (fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular()) {
		fmt.Fprintln(a.Out, "tando mcp unlock: "+p+" is not a regular file: refused")
		return 1
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		fmt.Fprintln(a.Out, "tando mcp unlock: "+err.Error())
		return 1
	}
	defer f.Close()
	_ = f.Chmod(0o600)
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	if _, err := fmt.Fprintf(f, "%s/%s %d\n", h, ap, now().Unix()); err != nil {
		fmt.Fprintln(a.Out, "tando mcp unlock: "+err.Error())
		return 1
	}
	fmt.Fprintf(a.Out, "%s/%s unlocked: the next write of it waits for tando mcp approve\n", h, ap)
	return 0
}

var errNoTTY = errors.New("needs a terminal")
