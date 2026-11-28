package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The database tools (spec 5.3, phase 4) over the server's always-on studio in agent mode (N8):
// one `tando db studio <app> -H <host> --json` child per host (a forward to the studio over ssh;
// `mint <app>` on its stdin for further apps), then POST /api/session with mode "agent" and the
// app's db_extensions and db_deny from mcp.conf, then the studio's API on 127.0.0.1 with the
// session's token. SQL travels in the HTTP body, never in argv. The forward closes 5 minutes
// after its last request, and when tando-mcp ends.

const (
	studioIdleMCP  = 5 * time.Minute
	studioReady    = 45 * time.Second
	studioReqLimit = 40 * time.Second
	maxSQL         = 16 << 10
)

var reStudioURL = regexp.MustCompile(`^http://127\.0\.0\.1:([0-9]{1,5})/#c=([A-Za-z0-9_-]{8,128})(&app=[a-z0-9-]{2,24})?$`)

type studioLineMsg struct {
	port int
	code string
	app  string // the app the code was minted for (the link's &app=)
	err  string
}

// forward: one host's studio child
type forward struct {
	mu     sync.Mutex // one mint at a time, from the child's first line on (review P4-S0)
	host   string
	stdin  *os.File
	lines  chan studioLineMsg
	done   chan struct{}
	pgid   int
	tokens map[string]string // app and its policy's digest -> session token (fw.mu)

	tmu   sync.Mutex // port and timer (review P4-S3)
	port  int
	timer *time.Timer
}

func (f *forward) getPort() int {
	f.tmu.Lock()
	defer f.tmu.Unlock()
	return f.port
}

func (f *forward) ended() bool {
	select {
	case <-f.done:
		return true
	default:
		return false
	}
}

type forwards struct {
	mu     sync.Mutex
	byHost map[string]*forward
	q      map[string]*sync.Mutex // host/app -> one query at a time
}

func (s *Server) appLock(host, app string) *sync.Mutex {
	s.fw.mu.Lock()
	defer s.fw.mu.Unlock()
	if s.fw.q == nil {
		s.fw.q = map[string]*sync.Mutex{}
	}
	k := host + "/" + app
	if s.fw.q[k] == nil {
		s.fw.q[k] = &sync.Mutex{}
	}
	return s.fw.q[k]
}

// studioHTTP: the client of the forward: 127.0.0.1 only, never a proxy
var studioHTTP = &http.Client{Timeout: studioReqLimit, Transport: &http.Transport{Proxy: nil,
	DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext, MaxIdleConnsPerHost: 2},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// startForward: the child for host, its first line (a link with a code for app)
func (s *Server) startForward(host, app string) (*forward, *ErrBody) {
	argv := []string{"db", "studio", app, "-H", host, "--json"}
	if err := AllowArgv(argv); err != nil {
		return nil, newErr(ecInternal, "tando-mcp built a command outside its shape table (a bug)", "", false)
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, newErr(ecInternal, "no pipe for the studio", "", false)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, newErr(ecInternal, "no pipe for the studio", "", false)
	}
	cmd := exec.Command(s.o.Tando, argv...)
	cmd.Dir = "/"
	cmd.Env = ChildEnv(os.Environ(), "TANDO_COLOR=never", "TANDO_NO_BROWSER=1")
	cmd.Stdin, cmd.Stdout = inR, outW
	cmd.Stderr = io.Discard
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return nil, newErr(ecInternal, "the tando CLI could not be started for the studio", "", false)
	}
	inR.Close()
	outW.Close()
	f := &forward{host: host, stdin: inW, lines: make(chan studioLineMsg, 8), done: make(chan struct{}),
		pgid: cmd.Process.Pid, tokens: map[string]string{}}
	go func() {
		defer outR.Close()
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 4096), 64<<10)
		for sc.Scan() {
			var m struct {
				URL   string `json:"url"`
				Error string `json:"error"`
			}
			if json.Unmarshal(sc.Bytes(), &m) != nil {
				continue
			}
			l := studioLineMsg{}
			if mm := reStudioURL.FindStringSubmatch(m.URL); mm != nil {
				l.port, _ = strconv.Atoi(mm[1])
				l.code = mm[2]
				l.app = strings.TrimPrefix(mm[3], "&app=")
			} else if m.Error != "" {
				l.err = sanitizeLine(m.Error, 300)
			} else {
				continue
			}
			select {
			case f.lines <- l:
			default:
			}
		}
	}()
	go func() {
		_ = cmd.Wait()
		_ = syscall.Kill(-f.pgid, syscall.SIGKILL)
		inW.Close()
		s.fw.mu.Lock()
		if s.fw.byHost[host] == f {
			delete(s.fw.byHost, host)
		}
		s.fw.mu.Unlock()
		close(f.done)
	}()
	return f, nil
}

// studioCode: a one-time code of the studio for app (the child's first line, or a mint). The
// caller that starts the child holds f.mu before the forward is published, so no other call can
// read its first line; every line is checked against the app it was asked for (review P4-S0); a
// wait that ends (the call's own context, 45 s) fails this call only, never the shared forward
// (P4-S5).
func (s *Server) studioCode(ctx context.Context, host, app string) (*forward, string, *ErrBody) {
	for try := 0; try < 2; try++ {
		s.fw.mu.Lock()
		if s.fw.byHost == nil {
			s.fw.byHost = map[string]*forward{}
		}
		f := s.fw.byHost[host]
		first := false
		if f == nil || f.ended() {
			var e *ErrBody
			if f, e = s.startForward(host, app); e != nil {
				s.fw.mu.Unlock()
				return nil, "", e
			}
			f.mu.Lock() // (before it is published: its first line is this call's)
			s.fw.byHost[host] = f
			first = true
		}
		s.fw.mu.Unlock()
		if !first {
			f.mu.Lock()
			for len(f.lines) > 0 { // (a late line of an earlier ask)
				<-f.lines
			}
			if _, err := f.stdin.WriteString("mint " + app + "\n"); err != nil {
				f.mu.Unlock()
				continue
			}
		}
		code, e, retry := s.waitCode(ctx, f, host, app, first)
		f.mu.Unlock()
		if retry {
			continue
		}
		return f, code, e
	}
	return nil, "", newErr(ecUnreachable, Const("the studio forward to "+host+" ended"), "try again", true)
}

// waitCode: the next line for app (f.mu held); a line minted for another app is dropped
func (s *Server) waitCode(ctx context.Context, f *forward, host, app string, first bool) (string, *ErrBody, bool) {
	t := time.NewTimer(studioReady)
	defer t.Stop()
	for {
		select {
		case l := <-f.lines:
			if l.err != "" {
				e := newErr(ecInternal, "tando db studio refused (its line is in untrusted_detail)", "call db_info; a person runs `tando db studio` to see why", false)
				if strings.Contains(l.err, "no database") {
					e = newErr(ecNoDatabase, Const(app+" on "+host+" has no database"), "", false)
				}
				e.UntrustedDetail = Untrusted(l.err)
				return "", e, false
			}
			if l.app != app {
				continue // a code of another app is never used for this one
			}
			f.tmu.Lock()
			f.port = l.port
			f.tmu.Unlock()
			s.armForward(f)
			return l.code, nil, false
		case <-f.done:
			if first {
				return "", newErr(ecUnreachable, Const("the studio forward to "+host+" ended before it answered"), "call doctor for this host", true), false
			}
			return "", nil, true
		case <-ctx.Done():
			return "", newErr(ecInternal, "the call was cancelled", "", true), false
		case <-t.C:
			return "", newErr(ecUnreachable, "the studio did not answer within 45 s", "try again; call doctor for this host", true), false
		}
	}
}

func (s *Server) armForward(f *forward) {
	f.tmu.Lock()
	defer f.tmu.Unlock()
	if f.timer != nil {
		f.timer.Stop()
	}
	pg := f.pgid
	f.timer = time.AfterFunc(studioIdleMCP, func() { _ = syscall.Kill(-pg, syscall.SIGTERM) })
}

// closeForwards: when tando-mcp ends
func (s *Server) closeForwards() {
	s.fw.mu.Lock()
	defer s.fw.mu.Unlock()
	for _, f := range s.fw.byHost {
		_ = syscall.Kill(-f.pgid, syscall.SIGTERM)
	}
}

// studio: one request to the app's agent-mode session (a new session when there is none, or when
// the studio says it ended); the JSON answer, or the error code of 5.3
func (c *Call) studio(method, path string, body any) (J, *ErrBody) {
	s := c.s
	ac := c.conf.Apps[appKey(c.host, c.app)]
	ext, deny := []string{}, []string{}
	if ac != nil {
		if ac.DBExt != nil {
			ext = ac.DBExt
		}
		if ac.DBDeny != nil {
			deny = ac.DBDeny
		}
	}
	// a session is the app's with this policy: another db_deny or db_extensions opens a new one
	// (review P4-S1)
	key := c.app + "|" + digestOf(append(append([]string{"ext"}, ext...), append([]string{"deny"}, deny...)...)...)
	for try := 0; try < 2; try++ {
		s.fw.mu.Lock()
		f := s.fw.byHost[c.host]
		tok := ""
		if f != nil && !f.ended() {
			tok = f.tokens[key]
		}
		s.fw.mu.Unlock()
		if tok == "" {
			var code string
			var e *ErrBody
			if f, code, e = s.studioCode(c.ctx, c.host, c.app); e != nil {
				return J{}, e
			}
			sess := map[string]any{"code": code, "mode": "agent", "db_extensions": ext, "db_deny": deny}
			st, j, err := studioDo(c.ctx, f.getPort(), "POST", "/api/session", "", sess)
			if err != nil {
				return J{}, newErr(ecUnreachable, "the studio did not answer", "try again; call doctor for this host", true)
			}
			if st == 400 && strings.Contains(j.Get("error").Get("message").Str(), "agent mode") {
				return J{}, newErr(ecVersionSkew, Const("the studio on "+c.host+" has no agent mode"), Const("a person runs `tando host setup "+c.host+"`"), false)
			}
			tok = j.Get("token").Str()
			if st != 200 || tok == "" {
				return J{}, c.studioErr(st, j)
			}
			if j.Get("app").Str() != c.app || j.Get("mode").Str() != "agent" { // (review P4-S0)
				return J{}, newErr(ecInternal, "the studio opened a session of another app or mode: refused", "try again; a person runs `tando mcp audit -n 5`", false)
			}
			s.fw.mu.Lock()
			f.tokens[key] = tok
			s.fw.mu.Unlock()
		}
		if f.ended() { // (the token goes with its forward, never to whatever holds the port next)
			continue
		}
		st, j, err := studioDo(c.ctx, f.getPort(), method, path, tok, body)
		if err != nil {
			return J{}, newErr(ecUnreachable, "the studio did not answer", "try again; call doctor for this host", true)
		}
		s.armForward(f)
		if st == 401 { // the session ended (idle, a restart): a new one, once
			s.fw.mu.Lock()
			delete(f.tokens, key)
			s.fw.mu.Unlock()
			continue
		}
		if st != 200 {
			return J{}, c.studioErr(st, j)
		}
		return j, nil
	}
	return J{}, newErr(ecUnreachable, "the studio session could not be opened", "try again", true)
}

func studioDo(ctx context.Context, port int, method, path, tok string, body any) (int, J, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, studioReqLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://127.0.0.1:"+strconv.Itoa(port)+path, rd)
	if err != nil {
		return 0, J{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := studioHTTP.Do(req)
	if err != nil {
		return 0, J{}, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp.StatusCode, J{}, err
	}
	j, _ := parseJ(b)
	if ra := resp.Header.Get("Retry-After"); ra != "" {
		if m, ok := j.v.(map[string]any); ok {
			m["retry_after"] = json.Number(ra)
		}
	}
	return resp.StatusCode, j, nil
}

// studioErr: the studio's refusals as the tool errors of 5.3
func (c *Call) studioErr(status int, j J) *ErrBody {
	je := j.Get("error")
	code, msg := je.Get("code").Str(), je.Get("message").Str()
	var e *ErrBody
	switch code {
	case "read_only":
		e = newErr("read_only", "writes are refused: describe the change for a person", "", false)
	case "scope":
		e = newErr("scope", "the statement reads outside what agents may read (another app's or a system table, a denied table, a function of the app)", "rewrite it over the app's own tables (db_schema lists them)", false)
	case "extension_not_allowed":
		e = newErr("extension_not_allowed", "the database has an extension agents may not use", Const("a person checks who installed it and what it can do, then adds app."+c.host+"/"+c.app+".db_extensions = <name>"), false)
		e.Extension = mkExt(je.Get("extension").Str(), &c.drops)
	case "host_not_hardened":
		e = newErr("host_not_hardened", Const("one query could get PostgreSQL's processes killed on "+c.host+": the studio refuses agents until the host is hardened"),
			Const("a person runs `tando host setup "+c.host+"` (or pg_overcommit=on; for a data node: on the data node)"), false)
	case "busy":
		e = newErr(ecBusy, "an earlier query of this app still runs in PostgreSQL", "wait, then try again", true)
		e.RetryAfterS = 15
	case "rate_limited":
		e = newErr(ecRateLimited, "the studio's limit of agent queries a minute for this app is reached", "wait until lifts_at", true)
		if ra, ok := j.Get("retry_after").Int(); ok && ra > 0 && ra < 3600 {
			e.RetryAfterS = int(ra)
			e.LiftsAt = mkStamp(c.s.o.Now().Unix() + ra)
		}
	case "no_app":
		e = newErr(ecNoDatabase, Const(c.app+" on "+c.host+" has no database"), "", false)
	case "auth":
		e = newErr(ecUnreachable, "the studio session ended", "try again", true)
	default:
		e = newErr(ecInternal, Const(fmt.Sprintf("the studio answered HTTP %d", status)), "a person runs `tando mcp audit -n 5`", false)
	}
	if code != "extension_not_allowed" && code != "busy" && code != "rate_limited" {
		e.UntrustedDetail = Untrusted(msg)
	}
	return e
}

// ---- db_schema, db_query ------------------------------------------------------------------------

type dbSchemaArgs struct {
	baseArgs
	appArgs
	Table string `json:"table,omitempty" maxLength:"130" desc:"schema.table, or a table of the search path: its columns and indexes"`
}

type dbTable struct {
	Schema       Untrusted `json:"schema"`
	Name         Untrusted `json:"name"`
	Kind         Untrusted `json:"kind,omitempty"`
	RowsEstimate *float64  `json:"rows_estimate,omitempty"`
	Bytes        *float64  `json:"bytes,omitempty"`
}

type dbColumn struct {
	Name     Untrusted `json:"name"`
	Type     Untrusted `json:"type,omitempty"`
	Nullable bool      `json:"nullable"`
	Default  Untrusted `json:"default,omitempty" cut:"200"`
}

type dbIndex struct {
	Name Untrusted `json:"name"`
	Def  Untrusted `json:"def,omitempty" cut:"400"`
}

type dbSchemaData struct {
	UntrustedTables  []dbTable  `json:"untrusted_tables,omitempty"`
	UntrustedColumns []dbColumn `json:"untrusted_columns,omitempty"`
	UntrustedIndexes []dbIndex  `json:"untrusted_indexes,omitempty"`
}

func (d *dbSchemaData) trim() bool {
	switch {
	case len(d.UntrustedTables) > 0:
		d.UntrustedTables = d.UntrustedTables[:len(d.UntrustedTables)-1]
	case len(d.UntrustedIndexes) > 0:
		d.UntrustedIndexes = d.UntrustedIndexes[:len(d.UntrustedIndexes)-1]
	case len(d.UntrustedColumns) > 0:
		d.UntrustedColumns = d.UntrustedColumns[:len(d.UntrustedColumns)-1]
	default:
		return false
	}
	return true
}
func (d *dbSchemaData) cutNote() Const { return "fewer tables, columns or indexes shown" }

func (c *Call) dbGate() *ErrBody {
	if ok, lift := c.s.limits.take("db:"+c.host+"/"+c.app, c.conf.DBMinute, time.Minute); !ok {
		e := newErr(ecRateLimited, Const(fmt.Sprintf("%d database requests a minute of this app: the limit (limit.db_per_minute)", c.conf.DBMinute)), "wait until lifts_at", true)
		e.LiftsAt = mkStamp(lift.Unix() + 1)
		return e
	}
	return nil
}

func runDBSchema(c *Call) *Out {
	a := c.argsV.(*dbSchemaArgs)
	if e := c.dbGate(); e != nil {
		return fail(e)
	}
	mu := c.s.appLock(c.host, c.app)
	mu.Lock()
	defer mu.Unlock()
	d := &dbSchemaData{}
	if a.Table == "" {
		j, e := c.studio("GET", "/api/tables", nil)
		if e != nil {
			return fail(e)
		}
		d.UntrustedTables = []dbTable{}
		for _, t := range j.Get("tables").Arr() {
			d.UntrustedTables = append(d.UntrustedTables, dbTable{Schema: Untrusted(t.Get("schema").Str()), Name: Untrusted(t.Get("name").Str()),
				Kind: Untrusted(t.Get("kind").Str()), RowsEstimate: t.Get("est").NumP(), Bytes: t.Get("bytes").NumP()})
		}
		return &Out{Data: d, Summary: Const(fmt.Sprintf("%d tables and views of %s's database on %s.", len(d.UntrustedTables), c.app, c.host)),
			Hints: []Const{Const(`db_schema {"host": "` + c.host + `", "app": "` + c.app + `", "table": <schema.name>}`)}}
	}
	schema, name, ok := strings.Cut(a.Table, ".")
	if !ok {
		schema, name = "", a.Table
	}
	if len(a.Table) > 130 || hasCtl(a.Table) || name == "" {
		return fail(newErr(ecInvalidArg, "table is schema.name or name", "call db_schema without table for the names", false))
	}
	q := url.Values{"schema": {schema}, "name": {name}}
	j, e := c.studio("GET", "/api/table?"+q.Encode(), nil)
	if e != nil {
		return fail(e)
	}
	d.UntrustedColumns, d.UntrustedIndexes = []dbColumn{}, []dbIndex{}
	for _, col := range j.Get("columns").Arr() {
		d.UntrustedColumns = append(d.UntrustedColumns, dbColumn{Name: Untrusted(col.Get("name").Str()), Type: Untrusted(col.Get("type").Str()),
			Nullable: col.Get("nullable").Bool(), Default: Untrusted(col.Get("default").Str())})
	}
	for _, ix := range j.Get("indexes").Arr() {
		d.UntrustedIndexes = append(d.UntrustedIndexes, dbIndex{Name: Untrusted(ix.Get("name").Str()), Def: Untrusted(ix.Get("def").Str())})
	}
	return &Out{Data: d, Summary: Const(fmt.Sprintf("A table of %s's database on %s: %d columns, %d indexes.", c.app, c.host, len(d.UntrustedColumns), len(d.UntrustedIndexes)))}
}

type dbQueryArgs struct {
	baseArgs
	appArgs
	SQL       string `json:"sql" maxLength:"16384" desc:"one read-only statement"`
	MaxRows   int    `json:"max_rows,omitempty" min:"1" max:"200" default:"50"`
	CellChars int    `json:"cell_chars,omitempty" min:"10" max:"4000" default:"200"`
}

type dbCol struct {
	Name Untrusted `json:"name"`
	Type Untrusted `json:"type,omitempty"`
}

type dbQueryData struct {
	UntrustedColumns []dbCol        `json:"untrusted_columns"`
	UntrustedRows    [][]*Untrusted `json:"untrusted_rows"`
	RowCount         int            `json:"row_count"`
	ElapsedMs        *float64       `json:"elapsed_ms,omitempty"`
	UntrustedNotices []Untrusted    `json:"untrusted_notices,omitempty" cut:"300"`
	more             bool
}

func (d *dbQueryData) trim() bool {
	if n := len(d.UntrustedRows); n > 0 {
		d.UntrustedRows = d.UntrustedRows[:n-1]
		return true
	}
	return false
}
func (d *dbQueryData) cutNote() Const {
	return Const(fmt.Sprintf("%d of %d rows shown; ask for fewer columns or rows", len(d.UntrustedRows), d.RowCount))
}

// a cell is masked whole when its column's name, as PostgreSQL returns it, says what it holds
var reKeyColumn = regexp.MustCompile(`(?i)(key|secret|token|passw(or)?d|pwd|salt|otp|credential)`)

func runDBQuery(c *Call) *Out {
	a := c.argsV.(*dbQueryArgs)
	rows, cells := a.MaxRows, a.CellChars
	if rows == 0 {
		rows = 50
	}
	if cells == 0 {
		cells = 200
	}
	switch {
	case strings.TrimSpace(a.SQL) == "":
		return fail(newErr(ecInvalidArg, "sql is one statement", "call again with a statement", false))
	case len(a.SQL) > maxSQL:
		return fail(newErr(ecInvalidArg, "sql is 16 KB at most", "shorten the statement", false))
	case rows < 1 || rows > 200:
		return fail(newErr(ecInvalidArg, "max_rows is 1 to 200", "use LIMIT and OFFSET to page", false))
	case cells < 10 || cells > 4000:
		return fail(newErr(ecInvalidArg, "cell_chars is 10 to 4000", "call again with cell_chars in range", false))
	}
	if e := c.dbGate(); e != nil {
		return fail(e)
	}
	mu := c.s.appLock(c.host, c.app)
	mu.Lock()
	defer mu.Unlock()
	c.s.audit.Write(Rec{Event: "sql", Tool: c.tool.Name, Host: c.host, App: c.app, SQL: maskSQL(c.rd, a.SQL)})
	j, e := c.studio("POST", "/api/query", map[string]any{"id": "mcp" + newOpID()[:8], "sql": a.SQL, "max_rows": rows})
	if e != nil {
		return fail(e)
	}
	if je := j.Get("error"); !je.IsNull() {
		return fail(c.sqlErr(je))
	}
	d := &dbQueryData{UntrustedColumns: []dbCol{}, UntrustedRows: [][]*Untrusted{}, ElapsedMs: j.Get("ms").NumP()}
	types := j.Get("types")
	res := j.Get("results").Arr()
	if len(res) == 0 {
		return &Out{Data: d, Summary: "The statement returned no result."}
	}
	r := res[0]
	var keyed []bool
	for _, col := range r.Get("columns").Arr() {
		t := col.Get("type").Str()
		if t == "" {
			if oid, ok := col.Get("oid").Int(); ok {
				t = types.Get(strconv.FormatInt(oid, 10)).Str()
			}
		}
		name := col.Get("name").Str()
		d.UntrustedColumns = append(d.UntrustedColumns, dbCol{Name: Untrusted(name), Type: Untrusted(t)})
		keyed = append(keyed, reKeyColumn.MatchString(name))
	}
	for _, row := range r.Get("rows").Arr() {
		if len(d.UntrustedRows) >= rows { // (the studio's answer is not trusted to keep max_rows: review N1)
			d.more = true
			break
		}
		var out []*Untrusted
		for i, cell := range row.Arr() {
			if cell.IsNull() {
				out = append(out, nil)
				continue
			}
			v := cell.Str()
			if v == "" {
				if n, ok := cell.Num(); ok {
					v = strconv.FormatFloat(n, 'f', -1, 64)
				} else if b, ok := cell.v.(bool); ok {
					v = strconv.FormatBool(b)
				} else if cell.v != nil { // an object or an array: its JSON text (review N2)
					bb, _ := json.Marshal(cell.v)
					v = string(bb)
				}
			}
			var s string
			if i < len(keyed) && keyed[i] && v != "" {
				s = maskTok("column") // masked whole: its column's name says what it holds
				c.masked++
			} else {
				var n int
				s, n = c.rd.clean(v) // sanitise, mask, then cut
				c.masked += n
				s, _ = cut(s, cells)
			}
			c.markDone(s)
			u := Untrusted(s)
			out = append(out, &u)
		}
		d.UntrustedRows = append(d.UntrustedRows, out)
	}
	d.RowCount = len(d.UntrustedRows)
	if r.Get("truncated").Bool() {
		d.more = true
	}
	for _, n := range j.Get("notices").Arr() {
		d.UntrustedNotices = append(d.UntrustedNotices, Untrusted(n.Get("severity").Str()+": "+n.Get("message").Str()))
	}
	sum := fmt.Sprintf("%d rows from %s's database on %s", d.RowCount, c.app, c.host)
	if d.more {
		sum += " (more there: page with LIMIT and OFFSET)"
	}
	return &Out{Data: d, Summary: Const(sum + ".")}
}

// reSQLSecret: a quoted literal compared with a key-like column: api_key = 'sk_...', password IN ('x')
var reSQLSecret = regexp.MustCompile(`(?i)(key|secret|token|passw(?:or)?d|pwd|salt|otp|credential)\w*\s*(?:=|<>|!=|like|ilike|in\s*\()\s*('(?:[^']|'')*')`)

// maskSQL: the statement as the audit log keeps it: masked as log text is, and a literal compared
// with a key-like column masked whole (review P4-S2)
func maskSQL(rd *Redactor, sql string) string {
	s, _ := rd.Mask(sanitize(sql))
	idx := reSQLSecret.FindAllStringSubmatchIndex(s, -1)
	for i := len(idx) - 1; i >= 0; i-- {
		a, b := idx[i][4], idx[i][5]
		if a >= 0 && !strings.HasPrefix(s[a:b], "'"+maskPrefix) {
			s = s[:a] + "'" + maskTok("secret") + "'" + s[b:]
		}
	}
	return s
}

// sqlErr: the statement's error of the studio's answer
func (c *Call) sqlErr(je J) *ErrBody {
	msg := je.Get("message").Str()
	if p, ok := je.Get("position").Int(); ok && p > 0 {
		msg += fmt.Sprintf(" (at character %d)", p)
	}
	if h := je.Get("hint").Str(); h != "" {
		msg += "; hint: " + h
	}
	var e *ErrBody
	switch je.Get("code").Str() {
	case "read_only":
		e = newErr("read_only", "writes are refused: describe the change for a person", "", false)
	case "scope":
		e = newErr("scope", "the statement reads outside what agents may read (another app's or a system table, a denied table, a function of the app)", "rewrite it over the app's own tables (db_schema lists them)", false)
	case "statement_timeout":
		e = newErr("statement_timeout", "the statement ran out of time (10 s)", "add WHERE or LIMIT", false)
	case "syntax":
		e = newErr("syntax", "PostgreSQL refused the statement (its message is in untrusted_detail)", "fix the statement", false)
	case "cancelled":
		e = newErr(ecInternal, "the statement was cancelled", "try again", true)
	default: // sql: any other error of PostgreSQL
		e = newErr("sql", "PostgreSQL could not run the statement (its message is in untrusted_detail)", "read the message; fix or simplify the statement", false)
	}
	e.UntrustedDetail = Untrusted(msg)
	return e
}
