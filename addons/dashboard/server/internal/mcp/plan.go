package mcp

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// change_plan and its tokens (spec 6.1, 7.2)

const tokenTTL = 300 * time.Second

type planArgs struct {
	baseArgs
	App     string `json:"app" desc:"the app's name"`
	Action  string `json:"action" enum:"deploy|rollback|restart|stop|start"`
	Ref     string `json:"ref,omitempty" maxLength:"200" desc:"deploy: a commit, branch or tag of the configured folder (default HEAD)"`
	Release string `json:"release,omitempty" maxLength:"20" desc:"rollback: the release to go back to (default the previous verified one)"`
}

type relCommit struct {
	Release Release `json:"release,omitempty"`
	Commit  Hex     `json:"commit,omitempty"`
}

type planTo struct {
	Release          Release   `json:"release,omitempty"`
	Commit           Hex       `json:"commit,omitempty"`
	UntrustedBranch  Untrusted `json:"untrusted_branch,omitempty" cut:"200"`
	UntrustedSubject Untrusted `json:"untrusted_subject,omitempty" cut:"200"`
}

type buildFile struct {
	UntrustedName Untrusted `json:"untrusted_name" cut:"200"`
	Present       bool      `json:"present"`
}

// planData: the plan of 6.1
type planData struct {
	Action              Enum        `json:"action"`
	Host                Host        `json:"host"`
	App                 App         `json:"app"`
	Link                Link        `json:"link,omitempty"`
	From                relCommit   `json:"from"`
	To                  planTo      `json:"to"`
	Folder              ConfVal     `json:"folder,omitempty"`
	UncommittedFiles    *int        `json:"uncommitted_files,omitempty"`
	SettingsChanged     []Name      `json:"settings_changed,omitempty"`
	BuildChanged        *bool       `json:"build_changed,omitempty"`
	BuildFiles          []buildFile `json:"build_files,omitempty"`
	Branch              ConfVal     `json:"branch,omitempty"`
	CommitsAhead        *int        `json:"commits_ahead,omitempty"`
	UntrustedLastOrigin Untrusted   `json:"untrusted_last_origin,omitempty" cut:"300"`
	SchemaWarning       *schemaWarn `json:"schema_warning,omitempty"`
	PreReleaseBackup    BackupID    `json:"pre_release_backup,omitempty"`
	Escalations         []Enum      `json:"escalations"`
	Confirm             Enum        `json:"confirm"`
	ConfirmToken        Hex         `json:"confirm_token"`
	ExpiresInS          int         `json:"expires_in_s"`
	CommitCall          Const       `json:"commit_call"`

	// what the approval prompt shows besides (never sent to the model again)
	authorDate string
	branches   []string
	routine    bool
	yes        bool // rollback: --yes (an approved schema warning)
	liveRel    string
	histTop    int64  // the newest history row when it was planned
	confMode   string // mcp.conf's confirm line when it was planned
}

type schemaWarn struct {
	Migrated Release  `json:"migrated"` // the release whose release command changed the schema
	Backup   BackupID `json:"backup,omitempty"`
}

// escalations (6.1, 7.2)
const (
	escNotOnBranch    = "not_on_deploy_branch"
	escNotDescendant  = "not_descendant_of_live"
	escLiveUnknown    = "live_commit_unknown"
	escBuildChanged   = "build_changed"
	escConfUntracked  = "conf_untracked"
	escOriginDiffers  = "origin_differs"
	escRollbackTarget = "rollback_target"
	escSchemaWarning  = "schema_warning"
	escStop           = "stop"
	escAfterUnlock    = "after_unlock"
	escCrossApp       = "cross_app"
)

// ---- tokens -------------------------------------------------------------------------------------

type token struct {
	tok    string
	digest string
	exp    time.Time
	used   bool
	plan   *planData
}

type tokens struct {
	mu   sync.Mutex
	live map[string]*token // host/app -> the one live token
}

func newToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// planDigest: what a token is bound to
func planDigest(p *planData) string {
	es := make([]string, len(p.Escalations))
	for i, e := range p.Escalations {
		es[i] = string(e)
	}
	sort.Strings(es)
	h := sha256.Sum256([]byte(strings.Join([]string{string(p.Action), string(p.Host), string(p.App),
		string(p.To.Commit), string(p.To.Release), string(p.From.Release), strings.Join(es, ",")}, "\x00")))
	return hex.EncodeToString(h[:])
}

// issue: a new token for the plan; the app's old one is void
func (t *tokens) issue(p *planData, now time.Time) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.live == nil {
		t.live = map[string]*token{}
	}
	tk := &token{tok: newToken(), digest: planDigest(p), exp: now.Add(tokenTTL), plan: p}
	t.live[string(p.Host)+"/"+string(p.App)] = tk
	return tk.tok
}

// redeem: the plan of a live, unused token of host/app, used up now; else the reason
func (t *tokens) redeem(host, app, tok string, now time.Time) (*planData, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tk := t.live[host+"/"+app]
	if tk == nil || subtle.ConstantTimeCompare([]byte(tk.tok), []byte(tok)) != 1 {
		return nil, "used" // (voided by a newer plan, used, or never issued: plan again)
	}
	if tk.used {
		return nil, "used"
	}
	if now.After(tk.exp) {
		delete(t.live, host+"/"+app)
		return nil, "expired"
	}
	tk.used = true
	return tk.plan, ""
}

// ---- change_plan --------------------------------------------------------------------------------

func confirmInvalid(reason string) *ErrBody {
	e := newErr("confirm_invalid", Const("the confirm_token does not hold ("+reason+")"), "call change_plan again and use its new token", false)
	e.Reason = Enum(reason)
	return e
}

var reRefArg = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)

func validRef(r string) bool {
	return reRefArg.MatchString(r) && r[0] != '-' && !strings.Contains(r, "..") && !strings.Contains(r, "@{")
}

func (c *Call) writeGrant(action string) (string, *ErrBody) {
	g := map[string]string{"deploy": gDeploy, "rollback": gRollback, "restart": gPower, "stop": gPower, "start": gPower}[action]
	if g == "" {
		return "", newErr(ecInvalidArg, "action is deploy, rollback, restart, stop or start", "call again with an action of the list", false)
	}
	if ok, line := c.conf.Granted(c.s.o.Narrow, c.host, c.app, g); !ok {
		return g, newErr(ecNotEnabled, Const("this write is not enabled: mcp.conf needs the line `"+line+"`"),
			"a person adds the line (tando mcp grant); then plan again", false)
	}
	return g, nil
}

func runChangePlan(c *Call) *Out {
	a := c.argsV.(*planArgs)
	if _, e := c.writeGrant(a.Action); e != nil {
		return fail(e)
	}
	p, e := c.makePlan(a.Action, a.Ref, a.Release)
	if e != nil {
		return fail(e)
	}
	ac := c.conf.Apps[appKey(c.host, c.app)]
	c.s.decideConfirm(p, ac, c.conf)
	p.confMode = ac.Confirm
	p.ConfirmToken = Hex(c.s.tok.issue(p, c.s.o.Now()))
	p.ExpiresInS = int(tokenTTL.Seconds())
	p.CommitCall = commitCall(p)
	sum := planSummary(p)
	hints := []Const{p.CommitCall}
	return &Out{Data: p, Summary: Const(sum), Hints: hints}
}

func commitCall(p *planData) Const {
	base := `"host": "` + string(p.Host) + `", "app": "` + string(p.App) + `", "confirm_token": "` + string(p.ConfirmToken) + `"`
	switch p.Action {
	case "deploy":
		return Const(`deploy {` + base + `, "commit": "` + string(p.To.Commit) + `"}`)
	case "rollback":
		return Const(`rollback {` + base + `, "release": "` + string(p.To.Release) + `"}`)
	}
	return Const(`app_power {` + base + `, "action": "` + string(p.Action) + `"}`)
}

func planSummary(p *planData) string {
	var s string
	switch p.Action {
	case "deploy":
		s = fmt.Sprintf("Deploy %s of %s to %s", short(string(p.To.Commit)), p.App, p.Host)
		if p.UncommittedFiles != nil && *p.UncommittedFiles > 0 {
			s = fmt.Sprintf("%d uncommitted files are NOT part of this deploy. ", *p.UncommittedFiles) + s
		}
		if p.From.Commit != "" && p.From.Commit == p.To.Commit {
			s += ": this commit is already live"
		}
		if contains(enumStrings(p.Escalations), escOriginDiffers) {
			s += "; last deployed from elsewhere"
		}
	case "rollback":
		s = fmt.Sprintf("Roll %s on %s back from %s to %s", p.App, p.Host, orDash(string(p.From.Release)), p.To.Release)
		if p.SchemaWarning != nil {
			s += "; the database schema is newer than that release's code (" + string(p.SchemaWarning.Migrated) + " migrated it)"
		}
	default:
		s = fmt.Sprintf("%s %s on %s", strings.ToUpper(string(p.Action[:1]))+string(p.Action[1:]), p.App, p.Host)
	}
	if p.Confirm == "approve" {
		s += "; it waits for a person to run `tando mcp approve`"
		if len(p.Escalations) > 0 {
			s += " (" + strings.Join(enumStrings(p.Escalations), ", ") + ")"
		}
	} else {
		s += "; routine: the client's own prompt confirms it"
	}
	return s + "."
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func enumStrings(e []Enum) []string {
	out := make([]string, len(e))
	for i, x := range e {
		out[i] = string(x)
	}
	return out
}

// makePlan: the plan of an action, read now (also re-read for the approval prompt)
func (c *Call) makePlan(action, ref, rel string) (*planData, *ErrBody) {
	dr := &c.drops
	snap, e := c.snapshot(c.host, c.app, "")
	if e != nil {
		return nil, e
	}
	row, ok := appRow(snap, c.app)
	if !ok {
		e := newErr("not_on_host", Const(c.app+" is not on "+c.host), "a person runs `tando up` in the app's folder", false)
		return nil, e
	}
	ja := snap.Get("app")
	p := &planData{Action: Enum(action), Host: Host(c.host), App: App(c.app), Link: mkLink(row.Get("link").Str(), dr), Escalations: []Enum{}}
	var live, lastGood string
	for _, r := range ja.Get("releases").Arr() {
		if r.Get("current").Bool() {
			live = r.Get("id").Str()
			p.From = relCommit{Release: mkRelease(live, dr), Commit: mkHex(r.Get("commit").Str(), 40, dr)}
		}
		if r.Get("last_good").Bool() {
			lastGood = r.Get("id").Str()
		}
	}
	if live == "" {
		p.From.Release = mkRelease(row.Get("release").Str(), dr)
		live = string(p.From.Release)
	}
	p.liveRel = live
	for _, h := range ja.Get("history").Arr() {
		if at := h.Get("at").I64(); at > p.histTop {
			p.histTop = at
		}
	}
	ac := c.conf.Apps[appKey(c.host, c.app)]
	switch action {
	case "deploy":
		if ref == "" {
			ref = "HEAD"
		}
		if !validRef(ref) {
			return nil, newErr(ecInvalidArg, "ref is 1 to 200 characters of A-Z a-z 0-9 . _ / -, no leading -, no .., no @{", "call again with a commit, branch or tag", false)
		}
		if e := c.planDeploy(p, ac, ref, ja); e != nil {
			return nil, e
		}
	case "rollback":
		if e := c.planRollback(p, rel, live, lastGood); e != nil {
			return nil, e
		}
	case "stop":
		p.Escalations = append(p.Escalations, escStop)
	}
	return p, nil
}

func (c *Call) git(args ...string) ([]byte, error) {
	ac := c.conf.Apps[appKey(c.host, c.app)]
	return c.s.git.Run(c.ctx, ac.Folder, args...)
}

func deployFolder(msg string) *ErrBody {
	return newErr("deploy_folder", Const(msg), "a person checks the folder line of mcp.conf (tando mcp grant)", false)
}

func (c *Call) planDeploy(p *planData, ac *AppConf, ref string, ja J) *ErrBody {
	dr := &c.drops
	p.Folder, p.Branch = ConfVal(ac.Folder), ConfVal(ac.Branch)
	if fi, err := os.Stat(ac.Folder); err != nil || !fi.IsDir() {
		return deployFolder("the configured folder is missing")
	}
	out, err := c.git("rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	sha := strings.TrimSpace(string(out))
	if err != nil || !reSha.MatchString(sha) {
		if _, err2 := c.git("status", "--porcelain"); err2 != nil {
			return deployFolder("the configured folder is not a git work tree")
		}
		return newErr(ecInvalidArg, "ref does not name a commit in the configured folder", "call again with a commit, branch or tag of that folder", false)
	}
	p.To.Commit = Hex(sha)
	// the deploy's own settings: tando.conf at the commit (the working copy only when untracked)
	conf, err := c.git("show", sha+":./tando.conf")
	untracked := false
	if err != nil {
		b, rerr := os.ReadFile(filepath.Join(ac.Folder, "tando.conf"))
		if rerr != nil {
			return deployFolder("the folder has no tando.conf at that commit nor in its working copy")
		}
		conf, untracked = b, true
		p.Escalations = append(p.Escalations, escConfUntracked)
	}
	kv, perr := confLines(conf)
	if perr != nil {
		return deployFolder("the folder's tando.conf at that commit is not one the CLI reads (" + confWhy(perr) + ")")
	}
	if kv["app"] != c.app || (kv["host"] != "" && kv["host"] != c.host) {
		return deployFolder("the folder's tando.conf at that commit names another app or host")
	}
	// build_files must be in the working tree (the CLI copies them into its clean checkout)
	missing := []Untrusted{}
	for _, f := range list(kv["build_files"]) {
		bf := buildFile{UntrustedName: Untrusted(f)}
		clean := filepath.Clean(f)
		if !filepath.IsAbs(clean) && !strings.HasPrefix(clean, "..") {
			if _, err := os.Stat(filepath.Join(ac.Folder, clean)); err == nil {
				bf.Present = true
			}
		}
		if !bf.Present {
			missing = append(missing, Untrusted(f))
		}
		p.BuildFiles = append(p.BuildFiles, bf)
	}
	if len(missing) > 0 {
		e := newErr("build_files_missing", "build files named in tando.conf are missing in the folder", "a person restores them, then plan again", false)
		e.UntrustedDetail = Untrusted(strings.Join(enumU(missing), ", "))
		return e
	}
	// what changes against the live release's commit
	live := string(p.From.Commit)
	if live == "" {
		p.Escalations = append(p.Escalations, escLiveUnknown)
	} else if _, err := c.git("cat-file", "-e", live+"^{commit}"); err != nil {
		p.Escalations = append(p.Escalations, escLiveUnknown)
		live = ""
	}
	if live != "" && !untracked {
		old, err := c.git("show", live+":./tando.conf")
		okv, perr := confLines(old)
		if err != nil || perr != nil {
			// the live commit's settings cannot be read: what changes is unknown, so it is not
			// routine (review S1)
			bc := true
			p.BuildChanged = &bc
			p.Escalations = append(p.Escalations, escBuildChanged)
		} else {
			changed := map[string]bool{}
			for k := range kv {
				if knownKey(k) && kv[k] != okv[k] {
					changed[k] = true
				}
			}
			for k := range okv {
				if knownKey(k) && kv[k] != okv[k] {
					changed[k] = true
				}
			}
			p.SettingsChanged = []Name{}
			bc := false
			for _, k := range sortedKeys(changed) {
				p.SettingsChanged = append(p.SettingsChanged, Name(k))
				bc = bc || buildKeys[k]
			}
			p.BuildChanged = &bc
			if bc {
				p.Escalations = append(p.Escalations, escBuildChanged)
			}
		}
	}
	if live != "" {
		if _, err := c.git("merge-base", "--is-ancestor", live, sha); err != nil {
			p.Escalations = append(p.Escalations, escNotDescendant)
		} else if out, err := c.git("rev-list", "--count", live+".."+sha); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(out))); err == nil {
				p.CommitsAhead = &n
			}
		}
	}
	if _, err := c.git("merge-base", "--is-ancestor", sha, "refs/heads/"+ac.Branch); err != nil {
		p.Escalations = append(p.Escalations, escNotOnBranch)
	}
	if out, err := c.git("for-each-ref", "--format=%(refname:short)", "--contains", sha, "refs/heads"); err == nil {
		for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if l != "" && len(p.branches) < 20 {
				p.branches = append(p.branches, l)
			}
		}
	}
	if out, err := c.git("status", "--porcelain"); err == nil {
		n := 0
		for _, l := range strings.Split(string(out), "\n") {
			if strings.TrimSpace(l) != "" {
				n++
			}
		}
		p.UncommittedFiles = &n
	}
	if out, err := c.git("log", "-1", "--format=%s%n%aI", sha); err == nil {
		subj, date, _ := strings.Cut(string(out), "\n")
		p.To.UntrustedSubject = Untrusted(subj)
		p.authorDate = strings.TrimSpace(date)
	}
	// the origin record is compared, never followed
	origin := ja.Get("origin").Str()
	if origin != clientName()+":"+ac.Folder {
		p.Escalations = append(p.Escalations, escOriginDiffers)
		p.UntrustedLastOrigin = Untrusted(origin)
	}
	for _, r := range ja.Get("releases").Arr() {
		if r.Get("current").Bool() {
			p.To.UntrustedBranch = "" // (the live release's branch is shown in deployments; never used)
		}
	}
	_ = dr
	return nil
}

// confWhy: a parse error as constants (a line number)
func confWhy(err error) string {
	m := regexp.MustCompile(`^(line [0-9]{1,7}: [a-z =]{1,40}|a NUL byte)`).FindString(err.Error())
	if m == "" {
		return "unreadable"
	}
	return m
}

func enumU(u []Untrusted) []string {
	out := make([]string, len(u))
	for i, x := range u {
		out[i] = string(x)
	}
	return out
}

// clientName: lib/deploy.sh client_name: <user>@<short hostname>, [A-Za-z0-9_.@-], 64 at most
func clientName() string {
	u := os.Getenv("USER")
	if cu, err := user.Current(); err == nil {
		u = cu.Username
	}
	h, _ := os.Hostname()
	h, _, _ = strings.Cut(h, ".")
	s := u + "@" + h
	var b strings.Builder
	for _, r := range s {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("_.@-", r) {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

func (c *Call) planRollback(p *planData, rel, live, lastGood string) *ErrBody {
	dr := &c.drops
	if rel != "" && !reRelease.MatchString(rel) {
		return newErr(ecInvalidArg, "release is a release id (YYYYMMDD-HHMMSS)", "call deployments for the release ids", false)
	}
	j, e := c.appJSON([]string{"releases", c.app, "--json", "-H", c.host}, "releases")
	if e != nil {
		return e
	}
	rs := j.Get("releases").Arr() // newest first
	cur := -1
	for i, r := range rs {
		if r.Get("current").Bool() {
			cur = i
		}
	}
	t := -1
	for i := cur + 1; cur >= 0 && i < len(rs) && t < 0; i++ {
		if rel == "" && rs[i].Get("status").Str() == "verified" || rel != "" && rs[i].Get("id").Str() == rel {
			t = i
		}
	}
	if t < 0 {
		if rel != "" {
			return newErr(ecNotFound, "no older release of that id", "call deployments for the release ids", false)
		}
		return newErr("nothing_to_roll_back", "there is no earlier verified release", "", false)
	}
	target := rs[t].Get("id").Str()
	p.To = planTo{Release: mkRelease(target, dr), Commit: mkHex(rs[t].Get("commit").Str(), 40, dr),
		UntrustedBranch: Untrusted(rs[t].Get("branch").Str())}
	// the schema warning: a release from the live one down to the target migrated
	for i := cur; i < t; i++ {
		if rs[i].Get("migrated").Str() == "yes" {
			p.SchemaWarning = &schemaWarn{Migrated: mkRelease(rs[i].Get("id").Str(), dr), Backup: mkBackupID(rs[i].Get("pre_release_backup").Str(), dr)}
			p.PreReleaseBackup = p.SchemaWarning.Backup
		}
	}
	prevVerified := ""
	for i := cur + 1; cur >= 0 && i < len(rs); i++ {
		if rs[i].Get("status").Str() == "verified" {
			prevVerified = rs[i].Get("id").Str()
			break
		}
	}
	if target != lastGood && target != prevVerified {
		p.Escalations = append(p.Escalations, escRollbackTarget)
	}
	if p.SchemaWarning != nil {
		p.Escalations = append(p.Escalations, escSchemaWarning)
		p.yes = true
	}
	return nil
}

// decideConfirm (7.2): approve, or client for the routine cases only; the cross-app rule and the
// first write after an unlock escalate
func (s *Server) decideConfirm(p *planData, ac *AppConf, conf *Conf) {
	host, app := string(p.Host), string(p.App)
	if s.unlockedSince(host, app, p.histTop) {
		p.Escalations = append(p.Escalations, escAfterUnlock)
	}
	if ac.Confirm == "client" && s.crossApp(host, app, ac) {
		p.Escalations = append(p.Escalations, escCrossApp)
	}
	routine := len(p.Escalations) == 0
	if ac.Confirm != "client" {
		routine = false
	}
	p.routine = routine
	if routine {
		p.Confirm = "client"
	} else {
		p.Confirm = "approve"
	}
}

// crossApp: in client mode the first write of the process is routine; the first write to each
// further app escalates once, unless confirm_with pairs it with an app already written. Writes
// reserved at commit (about to start) count as written (review B1).
func (s *Server) crossApp(host, app string, ac *AppConf) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.crossAppLocked(host, app, ac)
}

func (s *Server) crossAppLocked(host, app string, ac *AppConf) bool {
	k := host + "/" + app
	if len(s.written) == 0 || s.written[k] > 0 {
		return false
	}
	for _, w := range ac.ConfirmWith {
		if s.written[w] > 0 {
			return false
		}
	}
	return true
}

// reserveWrite: at commit, atomically: false when the cross-app rule asks for approval now;
// else the app counts as written from here (pending until its child starts)
func (s *Server) reserveWrite(host, app string, ac *AppConf) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.crossAppLocked(host, app, ac) {
		return false
	}
	if s.written == nil {
		s.written = map[string]int{}
	}
	if s.written[host+"/"+app] == 0 {
		s.written[host+"/"+app] = 1
	}
	return true
}

// unreserve: a reserved write that did not start does not count (review B2)
func (s *Server) unreserve(host, app string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.written[host+"/"+app] == 1 {
		delete(s.written, host+"/"+app)
	}
}

func (s *Server) markWritten(host, app string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.written == nil {
		s.written = map[string]int{}
	}
	s.written[host+"/"+app] = 2
}
