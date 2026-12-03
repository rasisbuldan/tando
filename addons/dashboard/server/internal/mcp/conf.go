package mcp

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"tando-dash/internal/tcli"
)

// mcp.conf (spec section 4): the policy. Always under the user's default config directory
// (~/.config/tando), never TANDO_CONFIG_DIR, which selects hosts and keys only. Refused when it is
// a symlink, not owned by the user, or group- or world-accessible. Nothing else grants anything.

// grant words
const (
	gStatus   = "status"
	gLogs     = "logs"
	gDB       = "db"
	gDeploy   = "deploy"
	gRollback = "rollback"
	gPower    = "power"
)

var appGrants = map[string]bool{gLogs: true, gDB: true, gDeploy: true, gRollback: true, gPower: true}

func isWrite(g string) bool { return g == gDeploy || g == gRollback || g == gPower }

// AppConf: one app's lines
type AppConf struct {
	Host, App   string
	Grants      map[string]bool // as written
	Confirm     string          // client | approve | ""
	Folder      string
	Branch      string
	ConfirmWith []string // host/app
	DBDeny      []string
	DBExt       []string
	Line        int // the grant line (for messages)
}

// Inactive: why a grant written in the file does not count ("" : it does), as the line to add
func (a *AppConf) Inactive(g string, hostStatus bool) string {
	key := "app." + a.Host + "/" + a.App
	if !a.Grants[g] {
		return key + " = " + g
	}
	if !hostStatus {
		return "host." + a.Host + " = status"
	}
	if isWrite(g) {
		if a.Confirm == "" {
			return key + ".confirm = approve"
		}
		if g == gDeploy && a.Folder == "" {
			return key + ".folder = /absolute/path/of/the/project"
		}
		if g == gDeploy && a.Branch == "" {
			return key + ".branch = main"
		}
	}
	return ""
}

// Conf: the parsed file
type Conf struct {
	Hosts       map[string]bool // host -> status granted
	Apps        map[string]*AppConf
	WritesHour  int
	DBMinute    int
	LogKBMinute int
	RedactExtra string
	Digest      string // of the grant set (audit)
	Problems    []string
}

// defaults of the limit lines
const (
	defWritesHour  = 10
	defDBMinute    = 10
	defLogKBMinute = 512
)

func appKey(h, a string) string { return h + "/" + a }

var (
	reBranch   = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)
	reDenyItem = regexp.MustCompile(`^[a-z_][a-z0-9_$]{0,62}\.[a-z_][a-z0-9_$]{0,62}$`)
	reKey      = regexp.MustCompile(`^(host)\.([^ =]+)$|^(app)\.([^/ =]+)/([^ .=]+)(\.([a-z_]+))?$|^(limit|redact)\.([a-z_]+)$`)
)

// ParseConf: the file's text. err: the file is refused as a whole (syntax, unknown key, a
// wildcard, a bad name or value); a grant that is only incomplete is kept and reported by
// Inactive and Problems.
func ParseConf(b []byte) (*Conf, error) {
	c := &Conf{Hosts: map[string]bool{}, Apps: map[string]*AppConf{},
		WritesHour: defWritesHour, DBMinute: defDBMinute, LogKBMinute: defLogKBMinute}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 64<<10)
	n := 0
	seen := map[string]int{}
	app := func(h, a string, line int) (*AppConf, error) {
		if !tcli.ValidHost(h) || !tcli.ValidApp(a) {
			return nil, fmt.Errorf("line %d: %s/%s is not a host/app name (no wildcards)", line, h, a)
		}
		k := appKey(h, a)
		if c.Apps[k] == nil {
			c.Apps[k] = &AppConf{Host: h, App: a, Grants: map[string]bool{}}
		}
		return c.Apps[k], nil
	}
	for sc.Scan() {
		n++
		raw := sc.Text()
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if hasCtl(strings.TrimRight(raw, "\r")) { // (a CR at a line's end is a Windows editor's)
			return nil, fmt.Errorf("line %d: a control character", n)
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("line %d: not key = value", n)
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if strings.ContainsAny(k+v, "*?") && !strings.HasPrefix(k, "redact.") {
			return nil, fmt.Errorf("line %d: no wildcards: name each host and host/app", n)
		}
		if p, dup := seen[k]; dup {
			return nil, fmt.Errorf("line %d: %s is set again (first on line %d)", n, k, p)
		}
		seen[k] = n
		m := reKey.FindStringSubmatch(k)
		if m == nil {
			return nil, fmt.Errorf("line %d: unknown key %q", n, k)
		}
		switch {
		case m[1] == "host":
			h := m[2]
			if !tcli.ValidHost(h) {
				return nil, fmt.Errorf("line %d: %q is not a host name", n, h)
			}
			for _, g := range list(v) {
				if g != gStatus {
					return nil, fmt.Errorf("line %d: a host takes the grant status only (got %q)", n, g)
				}
				c.Hosts[h] = true
			}
		case m[3] == "app" && m[7] == "":
			a, err := app(m[4], m[5], n)
			if err != nil {
				return nil, err
			}
			a.Line = n
			for _, g := range list(v) {
				if !appGrants[g] {
					return nil, fmt.Errorf("line %d: unknown grant %q (logs, db, deploy, rollback, power)", n, g)
				}
				a.Grants[g] = true
			}
		case m[3] == "app":
			a, err := app(m[4], m[5], n)
			if err != nil {
				return nil, err
			}
			switch m[7] {
			case "confirm":
				if v != "client" && v != "approve" {
					return nil, fmt.Errorf("line %d: confirm is client or approve", n)
				}
				a.Confirm = v
			case "folder":
				if !filepath.IsAbs(v) || filepath.Clean(v) != v || strings.ContainsAny(v, "\x00\n") {
					return nil, fmt.Errorf("line %d: folder is an absolute, clean path", n)
				}
				a.Folder = v
			case "branch":
				if !validBranch(v) {
					return nil, fmt.Errorf("line %d: branch is a local branch name, like main", n)
				}
				a.Branch = v
			case "confirm_with":
				for _, x := range list(v) {
					h, ap, ok := strings.Cut(x, "/")
					if !ok || !tcli.ValidHost(h) || !tcli.ValidApp(ap) {
						return nil, fmt.Errorf("line %d: confirm_with takes host/app names", n)
					}
					a.ConfirmWith = append(a.ConfirmWith, x)
				}
			case "db_deny":
				for _, x := range list(v) {
					if !reDenyItem.MatchString(x) {
						return nil, fmt.Errorf("line %d: db_deny takes schema.table names", n)
					}
					a.DBDeny = append(a.DBDeny, x)
				}
			case "db_extensions":
				for _, x := range list(v) {
					if !reExt.MatchString(x) {
						return nil, fmt.Errorf("line %d: db_extensions takes extension names", n)
					}
					a.DBExt = append(a.DBExt, x)
				}
			default:
				return nil, fmt.Errorf("line %d: unknown key %q", n, k)
			}
		case m[8] == "limit":
			x, err := strconv.Atoi(v)
			if err != nil {
				return nil, fmt.Errorf("line %d: %s is a number", n, k)
			}
			switch m[9] {
			case "writes_per_hour":
				if x < 1 || x > 20 {
					return nil, fmt.Errorf("line %d: writes_per_hour is 1 to 20", n)
				}
				c.WritesHour = x
			case "db_per_minute":
				if x < 1 || x > 60 {
					return nil, fmt.Errorf("line %d: db_per_minute is 1 to 60", n)
				}
				c.DBMinute = x
			case "log_kb_per_minute":
				if x < 16 || x > 8192 {
					return nil, fmt.Errorf("line %d: log_kb_per_minute is 16 to 8192", n)
				}
				c.LogKBMinute = x
			default:
				return nil, fmt.Errorf("line %d: unknown key %q", n, k)
			}
		case m[8] == "redact" && m[9] == "extra":
			if _, err := regexp.Compile(v); err != nil || v == "" || len(v) > 1024 {
				return nil, fmt.Errorf("line %d: redact.extra is not a regular expression (RE2)", n)
			}
			c.RedactExtra = v
		default:
			return nil, fmt.Errorf("line %d: unknown key %q", n, k)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("line %d: %v", n+1, err)
	}
	for _, k := range sortedKeys(c.Apps) {
		a := c.Apps[k]
		if len(a.Grants) == 0 {
			return nil, fmt.Errorf("app.%s: settings without a grant line (app.%s = logs ...)", k, k)
		}
		for _, g := range sortedKeys(a.Grants) {
			if why := a.Inactive(g, c.Hosts[a.Host]); why != "" {
				c.Problems = append(c.Problems, fmt.Sprintf("app.%s = %s is not active: add the line %s", k, g, why))
			}
		}
	}
	c.Digest = c.digest()
	return c, nil
}

// hasCtl: a C0 control (tab included) or DEL
func hasCtl(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func validBranch(v string) bool {
	return reBranch.MatchString(v) && v[0] != '-' && !strings.Contains(v, "..") && !strings.Contains(v, "@{") &&
		!strings.HasSuffix(v, ".lock") && !strings.HasSuffix(v, "/") && !strings.HasPrefix(v, "/")
}

func list(v string) []string {
	var out []string
	for _, x := range strings.Split(v, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	k := make([]string, 0, len(m))
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

// digest: of the grant set as it counts (sorted, normalised): what changed is visible in the audit
func (c *Conf) digest() string {
	var b strings.Builder
	for _, h := range sortedKeys(c.Hosts) {
		fmt.Fprintf(&b, "host.%s=status\n", h)
	}
	for _, k := range sortedKeys(c.Apps) {
		a := c.Apps[k]
		fmt.Fprintf(&b, "app.%s=%s;confirm=%s;folder=%s;branch=%s;with=%s;deny=%s;ext=%s\n", k,
			strings.Join(sortedKeys(a.Grants), ","), a.Confirm, a.Folder, a.Branch,
			strings.Join(a.ConfirmWith, ","), strings.Join(a.DBDeny, ","), strings.Join(a.DBExt, ","))
	}
	fmt.Fprintf(&b, "limit=%d,%d,%d;redact=%s\n", c.WritesHour, c.DBMinute, c.LogKBMinute, c.RedactExtra)
	h := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(h[:8])
}

// ---- the file on disk ------------------------------------------------------------------------

// ErrNoConf: there is no mcp.conf (not_configured)
var ErrNoConf = errors.New("no mcp.conf: a person runs tando mcp init")

// checkFile: the refusals of section 4, from Lstat (what a message can name: missing, a symlink)
func checkFile(path string) (os.FileInfo, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoConf
	}
	if err != nil {
		return nil, fmt.Errorf("mcp.conf: %v", err)
	}
	return fi, checkInfo(fi, path)
}

// checkInfo: a regular file of this user that nobody else may access, not a symlink
func checkInfo(fi os.FileInfo, path string) error {
	if fi.Mode()&os.ModeSymlink != 0 {
		return errors.New("mcp.conf is refused: it is a symlink")
	}
	if !fi.Mode().IsRegular() {
		return errors.New("mcp.conf is refused: not a regular file")
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return errors.New("mcp.conf is refused: it is not owned by this user")
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("mcp.conf is refused: group or others may access it (chmod 600 %s)", path)
	}
	return nil
}

func fileStamp(fi os.FileInfo) string {
	ino := uint64(0)
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		ino = uint64(st.Ino)
	}
	return fmt.Sprintf("%d-%d-%d", ino, fi.Size(), fi.ModTime().UnixNano())
}

// LoadConf: read and check the file once. The checks hold for what is read: it is opened with
// O_NOFOLLOW (a symlink swapped in after the Lstat fails the open) and O_NONBLOCK (a FIFO does
// not hang it), and the open file itself is checked with fstat before a byte is read.
func LoadConf(path string) (*Conf, string, error) {
	if _, err := checkFile(path); err != nil {
		return nil, "", err
	}
	// its directory: this user's, and nobody else may write it (review N1: a rename in)
	if fi, err := os.Stat(filepath.Dir(path)); err == nil {
		st, ok := fi.Sys().(*syscall.Stat_t)
		if ok && int(st.Uid) != os.Getuid() || fi.Mode().Perm()&0o022 != 0 {
			return nil, "", errors.New("mcp.conf is refused: its directory may be changed by others (chmod go-w)")
		}
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", ErrNoConf
	}
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, "", errors.New("mcp.conf is refused: it is a symlink")
		}
		return nil, "", fmt.Errorf("mcp.conf: %v", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, "", fmt.Errorf("mcp.conf: %v", err)
	}
	if err := checkInfo(fi, path); err != nil {
		return nil, "", err
	}
	b, err := io.ReadAll(io.LimitReader(f, 256<<10+1))
	if err != nil {
		return nil, "", fmt.Errorf("mcp.conf: %v", err)
	}
	if len(b) > 256<<10 {
		return nil, "", errors.New("mcp.conf is refused: over 256 KB")
	}
	c, err := ParseConf(b)
	if err != nil {
		return nil, "", fmt.Errorf("mcp.conf is refused: %v", err)
	}
	return c, fileStamp(fi), nil
}

// Policy: mcp.conf as it is now, re-read (with the same checks) whenever its inode, size or
// modification time changed. OnChange gets each new grant digest (the audit log).
type Policy struct {
	Path     string
	OnChange func(digest string, err error)

	mu    sync.Mutex
	stamp string
	conf  *Conf
	err   error
	ready bool
}

// Get: the current policy, or why there is none (ErrNoConf, a refusal)
func (p *Policy) Get() (*Conf, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := ""
	if fi, err := os.Lstat(p.Path); err == nil {
		st = fileStamp(fi) + fi.Mode().String()
		if s, ok := fi.Sys().(*syscall.Stat_t); ok {
			st += strconv.Itoa(int(s.Uid))
		}
	}
	if p.ready && st == p.stamp {
		return p.conf, p.err
	}
	c, _, err := LoadConf(p.Path)
	old := ""
	if p.conf != nil {
		old = p.conf.Digest
	}
	p.stamp, p.conf, p.err, p.ready = st, c, err, true
	if p.OnChange != nil {
		d := ""
		if c != nil {
			d = c.Digest
		}
		if d != old || err != nil {
			p.OnChange(d, err)
		}
	}
	return c, err
}

// ---- scope -------------------------------------------------------------------------------------

// Narrow: the flags of `tando mcp` (they only narrow)
type Narrow struct {
	Hosts    map[string]bool // nil: no narrowing
	Apps     map[string]bool // host/app; nil: no narrowing
	ReadOnly bool
}

// ParseNarrow: --hosts a,b --apps h/a,... (names checked)
func ParseNarrow(hosts, apps string, ro bool) (Narrow, error) {
	n := Narrow{ReadOnly: ro}
	if hosts != "" {
		n.Hosts = map[string]bool{}
		for _, h := range list(hosts) {
			if !tcli.ValidHost(h) {
				return n, fmt.Errorf("--hosts: %q is not a host name", h)
			}
			n.Hosts[h] = true
		}
	}
	if apps != "" {
		n.Apps = map[string]bool{}
		for _, x := range list(apps) {
			h, a, ok := strings.Cut(x, "/")
			if !ok || !tcli.ValidHost(h) || !tcli.ValidApp(a) {
				return n, fmt.Errorf("--apps: %q is not host/app", x)
			}
			n.Apps[x] = true
		}
	}
	return n, nil
}

// HostOK: host has status in the file and passes --hosts
// (with --apps: only the hosts of the apps it names, review S7)
func (c *Conf) HostOK(nw Narrow, h string) bool {
	if c == nil || !c.Hosts[h] || nw.Hosts != nil && !nw.Hosts[h] {
		return false
	}
	if nw.Apps != nil {
		for k := range nw.Apps {
			if strings.HasPrefix(k, h+"/") {
				return true
			}
		}
		return false
	}
	return true
}

// AppOK: the app may be addressed at all (its host is in scope, and --apps names it when given)
func (c *Conf) AppOK(nw Narrow, h, a string) bool {
	return c.HostOK(nw, h) && (nw.Apps == nil || nw.Apps[appKey(h, a)])
}

// Granted: grant g of host/app is active, inside the narrowing; else the line that is missing
func (c *Conf) Granted(nw Narrow, h, a, g string) (bool, string) {
	if g == gStatus {
		if !c.HostOK(nw, h) {
			return false, "host." + h + " = status"
		}
		return true, ""
	}
	if !c.AppOK(nw, h, a) {
		return false, "host." + h + " = status"
	}
	if g == "write" { // any write grant
		why := ""
		for _, w := range []string{gDeploy, gRollback, gPower} {
			ok, line := c.Granted(nw, h, a, w)
			if ok {
				return true, ""
			}
			if ac := c.Apps[appKey(h, a)]; why == "" && ac != nil && ac.Grants[w] {
				why = line // (the grant is written: what it lacks)
			}
		}
		if why == "" {
			why = "app." + h + "/" + a + " = deploy (or rollback, power) with its confirm line"
		}
		return false, why
	}
	if nw.ReadOnly && isWrite(g) {
		return false, "(tando mcp runs with --read-only)"
	}
	ac := c.Apps[appKey(h, a)]
	if ac == nil {
		return false, "app." + h + "/" + a + " = " + g
	}
	if why := ac.Inactive(g, c.Hosts[h]); why != "" {
		return false, why
	}
	return true, ""
}

// ScopeHosts: the hosts in scope, sorted
func (c *Conf) ScopeHosts(nw Narrow) []string {
	var out []string
	if c == nil {
		return nil
	}
	for _, h := range sortedKeys(c.Hosts) {
		if c.HostOK(nw, h) {
			out = append(out, h)
		}
	}
	return out
}

// AnyGrant: some app of the scope has grant g active (tools/list)
func (c *Conf) AnyGrant(nw Narrow, g string) bool {
	if c == nil {
		return false
	}
	if g == gStatus {
		return len(c.ScopeHosts(nw)) > 0
	}
	for _, a := range c.Apps {
		if ok, _ := c.Granted(nw, a.Host, a.App, g); ok {
			return true
		}
	}
	return false
}
