package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"tando-dash/internal/tcli"
)

// The person's side of the policy (spec section 4): `tando mcp check`, `init`, `grant`, `audit`.
// They run at a terminal; nothing an MCP client can call reaches them.

// DBSentence: printed by check for each app with the db grant
const DBSentence = "The db grant means: every row of that database can reach the model provider and anything else the client can reach. Redaction does not change that."

// Admin: what the subcommands need
type Admin struct {
	PolicyDir string
	CfgDir    string // TANDO_CONFIG_DIR (the hosts)
	Run       tcli.Runner
	Out       io.Writer
	In        io.Reader // the terminal (grant)
	Now       func() time.Time
	Tando     string // the CLI (the studio forward of grant db and check)
}

// dbPolicy: GET /api/policy of the app's studio in agent mode (the extensions and whether agents
// may use them, whether the host is hardened, db_deny as expanded now); "" with the reason
// when it cannot be read
func (a *Admin) dbPolicy(h, app string, ac *AppConf) (J, string) {
	if a.Tando == "" {
		return J{}, "no tando CLI"
	}
	s := New(Options{Version: "admin", Tando: a.Tando, Runner: a.Run, PolicyDir: a.PolicyDir})
	defer s.closeForwards()
	if ac == nil {
		ac = &AppConf{Host: h, App: app}
	}
	c := &Call{ctx: context.Background(), s: s, tool: s.byName["db_schema"], host: h, app: app, rd: &Redactor{},
		conf: &Conf{Hosts: map[string]bool{h: true}, Apps: map[string]*AppConf{appKey(h, app): ac}, DBMinute: 10}}
	j, e := c.studio("GET", "/api/policy", nil)
	if e != nil {
		return J{}, string(e.Message)
	}
	return j, ""
}

// printPolicy: the extensions (allowed or not), hardened, db_deny as expanded
func (a *Admin) printPolicy(j J, indent string) {
	var ok, no []string
	for _, x := range j.Get("extensions").Arr() {
		n := sanitizeLine(x.Get("name").Str(), 64)
		if x.Get("allowed").Bool() {
			ok = append(ok, n)
		} else {
			no = append(no, n)
		}
	}
	fmt.Fprintf(a.Out, "%sextensions agents may use: %s\n", indent, orNone(ok))
	if len(no) > 0 {
		fmt.Fprintf(a.Out, "%sextensions that switch the database tools off: %s (check who installed them and what they can do; app.<host>/<app>.db_extensions = <name> allows one)\n", indent, strings.Join(no, ", "))
	}
	if !j.Get("hardened").Bool() {
		fmt.Fprintf(a.Out, "%sthe host is not hardened for agent queries: tando host setup <host> (or pg_overcommit=on)\n", indent)
	}
	var deny []string
	for _, d := range j.Get("deny").Arr() {
		deny = append(deny, sanitizeLine(d.Get("schema").Str()+"."+d.Get("name").Str()+" ("+d.Get("kind").Str()+")", 140))
	}
	if len(deny) > 0 {
		fmt.Fprintf(a.Out, "%sdb_deny as expanded now: %s\n", indent, strings.Join(deny, ", "))
	}
}

func orNone(l []string) string {
	if len(l) == 0 {
		return "none"
	}
	return strings.Join(l, ", ")
}

func (a *Admin) confPath() string { return filepath.Join(a.PolicyDir, "mcp.conf") }

// Check: exit status 1 when the file is refused or a grant is inactive
func (a *Admin) Check() int {
	p := a.confPath()
	c, _, err := LoadConf(p)
	if err != nil {
		fmt.Fprintln(a.Out, "tando mcp check: "+err.Error())
		if errors.Is(err, ErrNoConf) {
			fmt.Fprintln(a.Out, "  write one: tando mcp init")
		}
		return 1
	}
	fmt.Fprintf(a.Out, "%s: ok (grant digest %s)\n", tilde(p), c.Digest)
	if since := a.lastChange(c.Digest); since != "" {
		fmt.Fprintln(a.Out, "grants changed since "+since)
	}
	for _, h := range sortedKeys(c.Hosts) {
		fmt.Fprintf(a.Out, "  host %-20s status\n", h)
	}
	rc := 0
	for _, k := range sortedKeys(c.Apps) {
		ac := c.Apps[k]
		var on, off []string
		for _, g := range sortedKeys(ac.Grants) {
			if why := ac.Inactive(g, c.Hosts[ac.Host]); why != "" {
				off = append(off, g+" (needs: "+why+")")
				rc = 1
			} else {
				on = append(on, g)
			}
		}
		fmt.Fprintf(a.Out, "  app  %-20s %s", k, strings.Join(on, ", "))
		if ac.Confirm != "" {
			fmt.Fprintf(a.Out, "  confirm=%s", ac.Confirm)
		}
		fmt.Fprintln(a.Out)
		if len(ac.ConfirmWith) > 0 { // (review N9: one way only)
			fmt.Fprintf(a.Out, "       confirm_with: a write of %s after one of %s needs no approve for the second app; not the other way round (that needs the line on those apps)\n",
				k, strings.Join(ac.ConfirmWith, ", "))
		}
		for _, x := range off {
			fmt.Fprintln(a.Out, "       inactive: "+x)
		}
		if ac.Grants[gDB] {
			fmt.Fprintln(a.Out, "       "+k+": "+DBSentence)
			if len(ac.DBDeny) > 0 {
				fmt.Fprintln(a.Out, "       db_deny: "+strings.Join(ac.DBDeny, ", "))
			}
			if a.Tando != "" {
				fmt.Fprintln(a.Out, "       (reading the studio's policy opens an agent session: it counts against the studio's limit for "+k+")")
				if j, why := a.dbPolicy(ac.Host, ac.App, ac); why == "" {
					a.printPolicy(j, "       ")
				} else {
					fmt.Fprintln(a.Out, "       (the studio's policy could not be read now: "+why+")")
				}
			}
		}
	}
	fmt.Fprintf(a.Out, "limits: %d writes an hour per app, %d queries a minute, %d KB of log text a minute\n", c.WritesHour, c.DBMinute, c.LogKBMinute)
	return rc
}

// lastChange: the time of the newest audit record of another grant digest (the previous set)
func (a *Admin) lastChange(cur string) string {
	b, err := os.ReadFile(filepath.Join(a.PolicyDir, "mcp-audit.log"))
	if err != nil {
		return ""
	}
	last, prevSeen := "", false
	for _, l := range strings.Split(string(b), "\n") {
		var r Rec
		if json.Unmarshal([]byte(l), &r) != nil || r.Digest == "" || (r.Event != "start" && r.Event != "grants") {
			continue
		}
		if r.Digest != cur {
			prevSeen = true
			last = ""
		} else if prevSeen && last == "" {
			last = r.T
		}
	}
	return last
}

// hosts: the registered hosts (TANDO_CONFIG_DIR/hosts/<name>)
func (a *Admin) hosts() []string {
	es, _ := os.ReadDir(filepath.Join(a.CfgDir, "hosts"))
	var out []string
	for _, e := range es {
		if e.Type().IsRegular() && tcli.ValidHost(e.Name()) {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// Init: mcp.conf with every registered host (status) and its apps (logs); never db or a write
func (a *Admin) Init(force bool) int {
	p := a.confPath()
	if _, err := os.Lstat(p); err == nil && !force {
		fmt.Fprintln(a.Out, "tando mcp init: "+tilde(p)+" exists; tando mcp grant changes it (or --force writes it again)")
		return 1
	}
	hosts := a.hosts()
	var b strings.Builder
	b.WriteString("# tando mcp: what an AI agent may read and do (tando mcp check; docs: tando help mcp)\n")
	b.WriteString("# written by tando mcp init: every server with status, every app with logs; db and writes\n")
	b.WriteString("# are added by a person: tando mcp grant <host>/<app> db|deploy|rollback|power\n")
	n := 0
	for _, h := range hosts {
		fmt.Fprintf(&b, "\nhost.%s = status\n", h)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		res, err := a.Run.Run(ctx, tcli.Req{Argv: []string{"snapshot", "--json", "-H", h}, Host: h, Dir: "/"})
		cancel()
		if err != nil {
			fmt.Fprintf(a.Out, "%s: not reachable now; its apps are not listed (tando mcp grant %s/<app> logs later)\n", h, h)
			continue
		}
		lines, _ := parseLines(res.Stdout)
		if len(lines) == 0 || !lines[0].Get("reachable").Bool() {
			fmt.Fprintf(a.Out, "%s: not reachable now; its apps are not listed\n", h)
			continue
		}
		for _, ap := range lines[0].Get("apps").Arr() {
			if name := ap.Get("app").Str(); tcli.ValidApp(name) {
				fmt.Fprintf(&b, "app.%s/%s = logs\n", h, name)
				n++
			}
		}
	}
	if _, err := ParseConf([]byte(b.String())); err != nil {
		fmt.Fprintln(a.Out, "tando mcp init: "+err.Error())
		return 1
	}
	if err := writeConf(p, b.String()); err != nil {
		fmt.Fprintln(a.Out, "tando mcp init: "+err.Error())
		return 1
	}
	fmt.Fprintf(a.Out, "wrote %s: %d servers with status, %d apps with logs\n", tilde(p), len(hosts), n)
	fmt.Fprintln(a.Out, `client configuration: {"command": "tando", "args": ["mcp"]}`)
	return 0
}

func writeConf(p, text string) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	if fi, err := os.Lstat(p); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return errors.New(tilde(p) + " is a symlink: refused")
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".mcp.conf.*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(text); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

// setLines: the file's text with each key set (its line replaced in place, or appended); a key
// or value with a control character in it is never written (save refuses the result)
func setLines(text string, kv [][2]string) string {
	for _, x := range kv {
		if hasCtl(x[0]) || hasCtl(x[1]) {
			return text + "\n\x00 refused: a control character\n"
		}
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if text == "" {
		lines = nil
	}
	for _, x := range kv {
		done := false
		for i, l := range lines {
			k, _, ok := strings.Cut(l, "=")
			if ok && strings.TrimSpace(k) == x[0] && !strings.HasPrefix(strings.TrimSpace(l), "#") {
				lines[i] = x[0] + " = " + x[1]
				done = true
				break
			}
		}
		if !done {
			lines = append(lines, x[0]+" = "+x[1])
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// Grant: `tando mcp grant <host>/<app> <grant>[,<grant>...]` or `<host> status`, at a terminal
func (a *Admin) Grant(target, grants string) int {
	p := a.confPath()
	old := ""
	if _, err := os.Lstat(p); err == nil {
		c, _, err := LoadConf(p)
		if err != nil {
			fmt.Fprintln(a.Out, "tando mcp grant: "+err.Error())
			return 1
		}
		_ = c
		b, _ := os.ReadFile(p)
		old = string(b)
	}
	in := bufio.NewReader(a.In)
	ask := func(q, def string) string {
		if def != "" {
			fmt.Fprintf(a.Out, "%s [%s]: ", q, def)
		} else {
			fmt.Fprintf(a.Out, "%s: ", q)
		}
		l, _ := in.ReadString('\n')
		l = strings.TrimSpace(l)
		if l == "" {
			return def
		}
		return l
	}
	gs := list(grants)
	h, app, isApp := strings.Cut(target, "/")
	if !isApp {
		if !tcli.ValidHost(h) || len(gs) != 1 || gs[0] != gStatus {
			fmt.Fprintln(a.Out, "usage: tando mcp grant <host> status | <host>/<app> logs,db,deploy,rollback,power")
			return 2
		}
		return a.save(p, setLines(old, [][2]string{{"host." + h, gStatus}}))
	}
	if !tcli.ValidHost(h) || !tcli.ValidApp(app) || len(gs) == 0 {
		fmt.Fprintln(a.Out, "usage: tando mcp grant <host> status | <host>/<app> logs,db,deploy,rollback,power")
		return 2
	}
	cur, _ := ParseConf([]byte(old))
	key := "app." + h + "/" + app
	have := map[string]bool{}
	if cur != nil && cur.Apps[appKey(h, app)] != nil {
		for g := range cur.Apps[appKey(h, app)].Grants {
			have[g] = true
		}
	}
	kv := [][2]string{}
	if cur == nil || !cur.Hosts[h] {
		kv = append(kv, [2]string{"host." + h, gStatus})
	}
	write := false
	for _, g := range gs {
		if !appGrants[g] {
			fmt.Fprintf(a.Out, "tando mcp grant: unknown grant %q (logs, db, deploy, rollback, power)\n", g)
			return 2
		}
		have[g] = true
		write = write || isWrite(g)
	}
	if contains(gs, gDB) {
		fmt.Fprintln(a.Out, DBSentence)
		var cur *AppConf
		if cc, _ := ParseConf([]byte(old)); cc != nil {
			cur = cc.Apps[appKey(h, app)]
		}
		if j, why := a.dbPolicy(h, app, cur); why == "" {
			a.printPolicy(j, "  ")
		} else {
			fmt.Fprintln(a.Out, "  (the database's extensions could not be read now: "+why+")")
		}
		if ask("type the app's name ("+app+") to grant db", "") != app {
			fmt.Fprintln(a.Out, "not granted")
			return 1
		}
	}
	if write {
		fmt.Fprintln(a.Out, "confirm = client: routine writes (a deploy of your branch descended from the live commit, a rollback to the last good release, restart, start) run after the client's own prompt; everything else waits for `tando mcp approve`.")
		fmt.Fprintln(a.Out, "confirm = approve: every write waits for `tando mcp approve` in a terminal.")
		mode := ask("confirm mode (client or approve)", "approve")
		if mode != "client" && mode != "approve" {
			fmt.Fprintln(a.Out, "not granted: the mode is client or approve")
			return 1
		}
		kv = append(kv, [2]string{key + ".confirm", mode})
	}
	if contains(gs, gDeploy) {
		// the server's records are only shown, never taken by pressing enter (review S9: the
		// origin record is written by whoever deployed last, T3)
		folder, branch := a.proposeOrigin(h, app)
		if folder != "" {
			fmt.Fprintf(a.Out, "the server's record says it was last deployed from %s (type it if that is right)\n", strconv.Quote(folder))
		}
		f := ask("the project folder deploys run in (absolute)", "")
		if !filepath.IsAbs(f) || filepath.Clean(f) != f || hasCtl(f) {
			fmt.Fprintln(a.Out, "not granted: the folder is an absolute path")
			return 1
		}
		if branch != "" {
			fmt.Fprintf(a.Out, "the live release was built from the branch %s (type it if that is right)\n", strconv.Quote(branch))
		}
		br := ask("the branch whose commits are routine deploys", "")
		if !validBranch(br) {
			fmt.Fprintln(a.Out, "not granted: not a branch name")
			return 1
		}
		kv = append(kv, [2]string{key + ".folder", f}, [2]string{key + ".branch", br})
	}
	order := []string{gLogs, gDB, gDeploy, gRollback, gPower}
	var all []string
	for _, g := range order {
		if have[g] {
			all = append(all, g)
		}
	}
	kv = append(kv, [2]string{key, strings.Join(all, ", ")})
	return a.save(p, setLines(old, kv))
}

func (a *Admin) save(p, text string) int {
	c, err := ParseConf([]byte(text))
	if err != nil {
		fmt.Fprintln(a.Out, "tando mcp grant: the result would be refused: "+err.Error())
		return 1
	}
	if err := writeConf(p, text); err != nil {
		fmt.Fprintln(a.Out, "tando mcp grant: "+err.Error())
		return 1
	}
	fmt.Fprintf(a.Out, "%s updated (grant digest %s); a client sees new tools at its next start\n", tilde(p), c.Digest)
	return 0
}

// proposeOrigin: the server's recorded origin folder and the live release's branch (proposals only)
func (a *Admin) proposeOrigin(h, app string) (string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := a.Run.Run(ctx, tcli.Req{Argv: []string{"snapshot", "--json", "-H", h, "--app", app}, Host: h, Dir: "/"})
	if err != nil {
		return "", ""
	}
	ls, _ := parseLines(res.Stdout)
	if len(ls) == 0 {
		return "", ""
	}
	j := ls[0].Get("app")
	folder := ""
	if o := sanitizeLine(j.Get("origin").Str(), 300); strings.Contains(o, ":/") {
		folder = o[strings.Index(o, ":/")+1:]
	}
	branch := ""
	for _, r := range j.Get("releases").Arr() {
		if r.Get("current").Bool() && validBranch(r.Get("branch").Str()) {
			branch = r.Get("branch").Str()
		}
	}
	return folder, branch
}

// AuditTail: `tando mcp audit [-n N]`
func (a *Admin) AuditTail(n int) int {
	au := &Audit{Path: filepath.Join(a.PolicyDir, "mcp-audit.log")}
	ls, err := au.Tail(n)
	if err != nil {
		fmt.Fprintln(a.Out, "no audit log yet ("+tilde(au.Path)+")")
		return 0
	}
	for _, l := range ls {
		var r Rec
		if json.Unmarshal([]byte(l), &r) != nil {
			continue
		}
		where := r.Host
		if r.App != "" {
			where += "/" + r.App
		}
		parts := []string{r.T, r.Event}
		for _, x := range []string{r.Tool, where, r.Code, r.Digest, r.Argv} {
			if x != "" {
				parts = append(parts, sanitize(x))
			}
		}
		if r.Bytes > 0 {
			parts = append(parts, fmt.Sprintf("%d bytes", r.Bytes))
		}
		if r.Masked > 0 {
			parts = append(parts, fmt.Sprintf("%d masked", r.Masked))
		}
		if r.Note != "" {
			parts = append(parts, sanitize(r.Note))
		}
		fmt.Fprintln(a.Out, strings.Join(parts, "  "))
		if r.Stderr != "" {
			for _, s := range strings.Split(sanitize(r.Stderr), "\n") {
				fmt.Fprintln(a.Out, "    | "+s)
			}
		}
	}
	return 0
}

func tilde(p string) string {
	if h, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, h+"/") {
		return "~" + p[len(h):]
	}
	return p
}
