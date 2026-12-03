package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// requests, requests_errors, errors_list and error_get

type requestsArgs struct {
	baseArgs
	appArgs
	Window string `json:"window,omitempty" enum:"15m|1h|24h" default:"15m"`
}

type pathStat struct {
	UntrustedPath Untrusted `json:"untrusted_path" cut:"200"`
	Count         *float64  `json:"count,omitempty"`
	MeanMs        *float64  `json:"mean_ms,omitempty"`
	Count5xx      *float64  `json:"count_5xx,omitempty"`
}

type requestsData struct {
	Window   Enum       `json:"window"`
	Total    int64      `json:"total"`
	PerMin   *float64   `json:"per_min,omitempty"`
	Share4xx *float64   `json:"share_4xx,omitempty"`
	Share5xx *float64   `json:"share_5xx,omitempty"`
	P50Ms    *float64   `json:"p50_ms,omitempty"`
	P95Ms    *float64   `json:"p95_ms,omitempty"`
	P99Ms    *float64   `json:"p99_ms,omitempty"`
	Top5xx   []pathStat `json:"top_5xx"`
	Slowest  []pathStat `json:"slowest"`
}

func (d *requestsData) trim() bool {
	if n := len(d.Slowest); n > 0 {
		d.Slowest = d.Slowest[:n-1]
		return true
	}
	if n := len(d.Top5xx); n > 0 {
		d.Top5xx = d.Top5xx[:n-1]
		return true
	}
	return false
}
func (d *requestsData) cutNote() Const { return "fewer paths shown" }

// summaryJSON: `requests summary` over a window (15m, 1h, 24h)
func (c *Call) summaryJSON(w string) (J, *ErrBody) {
	j, e := c.appJSON([]string{"requests", "summary", c.app, "--json", "-H", c.host, "--since", w}, "requests summary")
	if e != nil {
		return j, e
	}
	if f, ok := j.Get("files").Num(); ok && f == 0 {
		return j, newErr(ecNoRequestsLog, Const(c.app+" on "+c.host+" has no request log yet (no domain, or nothing was requested)"), "", false)
	}
	return j, nil
}

func share(a, t float64) *float64 {
	if t <= 0 {
		return nil
	}
	return ptr(math.Round(a/t*10000) / 10000)
}

func num(j J, k string) float64 {
	v, _ := j.Get(k).Num()
	return v
}

func runRequests(c *Call) *Out {
	a := c.argsV.(*requestsArgs)
	w := a.Window
	if w == "" {
		w = "15m"
	}
	if w != "15m" && w != "1h" && w != "24h" {
		return fail(newErr(ecInvalidArg, "window is 15m, 1h or 24h", "call again with a window of the list", false))
	}
	j, e := c.summaryJSON(w)
	if e != nil {
		return fail(e)
	}
	tot, ws := num(j, "total"), num(j, "window_s")
	sc := j.Get("status_classes")
	c4, c5 := num(sc, "4xx"), num(sc, "5xx")
	d := &requestsData{Window: Enum(w), Total: int64(tot), Share4xx: share(c4, tot), Share5xx: share(c5, tot),
		P50Ms: j.Get("p50_ms").NumP(), P95Ms: j.Get("p95_ms").NumP(), P99Ms: j.Get("p99_ms").NumP(), Top5xx: []pathStat{}, Slowest: []pathStat{}}
	if ws > 0 {
		d.PerMin = ptr(math.Round(tot*60/ws*10) / 10)
	}
	paths := j.Get("paths").Arr()
	ps := func(p J) pathStat {
		return pathStat{UntrustedPath: Untrusted(p.Get("path").Str()), Count: p.Get("count").NumP(), MeanMs: p.Get("mean_ms").NumP(),
			Count5xx: p.Get("count_5xx").NumP()}
	}
	byE := append([]J(nil), paths...)
	sort.SliceStable(byE, func(x, y int) bool { return num(byE[x], "count_5xx") > num(byE[y], "count_5xx") })
	for _, p := range byE {
		if len(d.Top5xx) < 5 && num(p, "count_5xx") > 0 {
			d.Top5xx = append(d.Top5xx, ps(p))
		}
	}
	byM := append([]J(nil), paths...)
	sort.SliceStable(byM, func(x, y int) bool { return num(byM[x], "mean_ms") > num(byM[y], "mean_ms") })
	for _, p := range byM {
		if len(d.Slowest) < 5 {
			d.Slowest = append(d.Slowest, ps(p))
		}
	}
	sum := fmt.Sprintf("%d requests to %s on %s in the last %s", d.Total, c.app, c.host, w)
	if d.Share5xx != nil {
		sum += fmt.Sprintf(", %.2f%% of them 5xx", *d.Share5xx*100)
	}
	hints := []Const{}
	if c5 > 0 {
		hints = append(hints, Const(`requests_errors {"host": "`+c.host+`", "app": "`+c.app+`", "since": "`+w+`"}`))
	}
	return &Out{Data: d, Summary: Const(sum + "."), Hints: hints}
}

// ---- requests_errors (N4) ----------------------------------------------------------------------

type reqErrorsArgs struct {
	baseArgs
	appArgs
	Since      string `json:"since,omitempty" maxLength:"8" default:"1h" desc:"N m, h or d: 1m to 7d"`
	Include4xx bool   `json:"include_4xx,omitempty"`
	N          int    `json:"n,omitempty" min:"1" max:"200" default:"30"`
}

type reqError struct {
	Time          Stamp     `json:"time"`
	Status        int64     `json:"status"`
	UntrustedPath Untrusted `json:"untrusted_path" cut:"300"`
	Ms            *float64  `json:"ms,omitempty"`
}

type reqErrorsData struct {
	Items []reqError `json:"items"`
}

func (d *reqErrorsData) trim() bool {
	if n := len(d.Items); n > 0 {
		d.Items = d.Items[:n-1] // the oldest (newest first)
		return true
	}
	return false
}
func (d *reqErrorsData) cutNote() Const {
	return Const(fmt.Sprintf("the newest %d shown", len(d.Items)))
}

func runRequestsErrors(c *Call) *Out {
	a := c.argsV.(*reqErrorsArgs)
	since, n := a.Since, a.N
	if since == "" {
		since = "1h"
	}
	if n == 0 {
		n = 30
	}
	if !shapeValue(kErrSince, since) {
		return fail(newErr(ecInvalidArg, "since is N m, h or d, from 1m to 7d", "call again with since like 1h", false))
	}
	if n < 1 || n > 200 {
		return fail(newErr(ecInvalidArg, "n is 1 to 200", "call again with n in range", false))
	}
	argv := []string{"requests", "errors", c.app, "--json", "-H", c.host, "--since", since, "-n", strconv.Itoa(n)}
	if a.Include4xx {
		argv = append(argv, "--4xx")
	}
	j, e := c.appJSON(argv, "requests errors")
	if e != nil {
		return fail(e)
	}
	d := &reqErrorsData{Items: []reqError{}}
	rows := j.Get("errors").Arr()
	sort.SliceStable(rows, func(x, y int) bool { return num(rows[x], "t") > num(rows[y], "t") })
	for _, r := range rows {
		st, ok := r.Get("status").Int()
		if !ok || st < 100 || st > 599 {
			c.drops.drop()
			continue
		}
		path := strings.TrimSpace(r.Get("method").Str() + " " + r.Get("path").Str())
		d.Items = append(d.Items, reqError{Time: mkStamp(r.Get("t").I64()), Status: st, UntrustedPath: Untrusted(path), Ms: r.Get("ms").NumP()})
		if len(d.Items) >= n {
			break
		}
	}
	what := "5xx"
	if a.Include4xx {
		what = "4xx and 5xx"
	}
	return &Out{Data: d, Summary: Const(fmt.Sprintf("%d %s answers of %s on %s in the last %s, newest first.", len(d.Items), what, c.app, c.host, since))}
}

// ---- errors_list and error_get (5.2 "What errors means") ----------------------------------------

type errorsListArgs struct {
	baseArgs
	appArgs
	Since string   `json:"since,omitempty" maxLength:"8" default:"24h" desc:"N m, h or d: 1m to 7d"`
	Kinds []string `json:"kinds,omitempty" max:"4" enum:"alert|exception|http_5xx|deploy_failed"`
	N     int      `json:"n,omitempty" min:"1" max:"100" default:"30"`
}

type errItem struct {
	Kind        Enum   `json:"kind"`
	Fingerprint Finger `json:"fingerprint"`
	// exception
	UntrustedTitle   Untrusted `json:"untrusted_title,omitempty" cut:"300"`
	Count            *float64  `json:"count,omitempty"`
	FirstSeen        Stamp     `json:"first_seen,omitempty"`
	LastSeen         Stamp     `json:"last_seen,omitempty"`
	ReleaseFirstSeen Release   `json:"release_first_seen,omitempty"`
	State            Enum      `json:"state,omitempty"` // exception: new|ongoing|quiet; alert: firing|pending
	// http_5xx
	UntrustedPath Untrusted `json:"untrusted_path,omitempty" cut:"200"`
	Count5xx      *float64  `json:"count_5xx,omitempty"`
	Share         *float64  `json:"share,omitempty"`
	Window        Enum      `json:"window,omitempty"`
	Last5xxBucket Stamp     `json:"last_5xx_bucket,omitempty"`
	// deploy_failed
	Release       Release   `json:"release,omitempty"`
	Result        Enum      `json:"result,omitempty"`
	At            Stamp     `json:"at,omitempty"`
	UntrustedNote Untrusted `json:"untrusted_note,omitempty" cut:"300"`
	// alert
	Check           Name      `json:"check,omitempty"`
	Since           Stamp     `json:"since,omitempty"`
	UntrustedDetail Untrusted `json:"untrusted_detail,omitempty" cut:"300"`

	order int
	last  int64
}

type errCounts struct {
	Alert        int `json:"alert"`
	Exception    int `json:"exception"`
	HTTP5xx      int `json:"http_5xx"`
	DeployFailed int `json:"deploy_failed"`
}

type errorsListData struct {
	Window Enum      `json:"window"`
	Counts errCounts `json:"counts"`
	Items  []errItem `json:"items"`
}

func (d *errorsListData) trim() bool {
	if n := len(d.Items); n > 0 {
		d.Items = d.Items[:n-1]
		return true
	}
	return false
}
func (d *errorsListData) cutNote() Const { return Const(fmt.Sprintf("%d items shown", len(d.Items))) }

func errSeconds(s string) int {
	n, _ := strconv.Atoi(s[:len(s)-1])
	return map[byte]int{'m': 60, 'h': 3600, 'd': 86400}[s[len(s)-1]] * n
}

// reqWindow: the smallest of 15m, 1h, 24h covering since
func reqWindow(since string) string {
	switch s := errSeconds(since); {
	case s <= 900:
		return "15m"
	case s <= 3600:
		return "1h"
	}
	return "24h"
}

func pathFinger(p string) Finger {
	h := sha256.Sum256([]byte(p))
	return Finger("h:" + hex.EncodeToString(h[:6]))
}

func (c *Call) exceptionItem(g J, liveAt int64) errItem {
	dr := &c.drops
	first, last := g.Get("first_seen").I64(), g.Get("last_seen").I64()
	st := Enum("ongoing")
	switch {
	case liveAt > 0 && first > liveAt:
		st = "new"
	case last > 0 && c.s.o.Now().Unix()-last > 3600:
		st = "quiet"
	}
	title := g.Get("title").Str()
	if title == "" {
		title = g.Get("label").Str()
	}
	return errItem{Kind: "exception", Fingerprint: Finger(mkHex(g.Get("id").Str(), 8, dr)), UntrustedTitle: Untrusted(title),
		Count: g.Get("count").NumP(), FirstSeen: mkStamp(first), LastSeen: mkStamp(last),
		ReleaseFirstSeen: mkRelease(g.Get("release").Str(), dr), State: st, last: last}
}

// last5xx: the newest bucket of the window with a 5xx (its start)
func last5xx(req J) int64 {
	var t int64
	for _, p := range req.Get("series").Arr() {
		if num(p, "c5xx") > 0 {
			t = p.Get("t").I64()
		}
	}
	return t
}

func (c *Call) pathItem(p J, window string, lastB int64) errItem {
	cnt, e5 := num(p, "count"), num(p, "count_5xx")
	path := p.Get("path").Str()
	return errItem{Kind: "http_5xx", Fingerprint: pathFinger(path), UntrustedPath: Untrusted(path), Count: ptr(cnt),
		Count5xx: ptr(e5), Share: share(e5, cnt), Window: Enum(window), Last5xxBucket: mkStamp(lastB), last: lastB}
}

func (c *Call) deployItem(h J) errItem {
	dr := &c.drops
	rel := mkRelease(h.Get("release").Str(), dr)
	return errItem{Kind: "deploy_failed", Fingerprint: Finger("d:" + string(rel)), Release: rel,
		Result: histResult(h.Get("result").Str(), dr), At: mkStamp(h.Get("at").I64()), UntrustedNote: Untrusted(h.Get("note").Str()),
		last: h.Get("at").I64()}
}

func (c *Call) alertItem(al J) errItem {
	dr := &c.drops
	chk := mkName(al.Get("check").Str(), dr)
	return errItem{Kind: "alert", Fingerprint: Finger("a:" + c.app + ":" + string(chk)), Check: chk,
		State: mkEnum(al.Get("state").Str(), dr, enumAlertState...), Since: mkStamp(al.Get("since").I64()),
		UntrustedDetail: Untrusted(al.Get("detail").Str()), last: al.Get("since").I64()}
}

func goodResult(r string) bool { return r == "verified" || r == "ok" || r == "superseded" }

func liveAtOf(s J, app string) int64 {
	if row, ok := appRow(s, app); ok {
		return row.Get("deployed_at").I64()
	}
	return 0
}

func runErrorsList(c *Call) *Out {
	a := c.argsV.(*errorsListArgs)
	since, n := a.Since, a.N
	if since == "" {
		since = "24h"
	}
	if n == 0 {
		n = 30
	}
	if !shapeValue(kErrSince, since) {
		return fail(newErr(ecInvalidArg, "since is N m, h or d, from 1m to 7d", "call again with since like 24h", false))
	}
	if n < 1 || n > 100 {
		return fail(newErr(ecInvalidArg, "n is 1 to 100", "call again with n in range", false))
	}
	kinds := map[string]bool{}
	for _, k := range a.Kinds {
		if mkEnum(k, nil, enumErrorsKind...) == "" {
			return fail(newErr(ecInvalidArg, "kinds are alert, exception, http_5xx, deploy_failed", "call again with kinds of the list", false))
		}
		kinds[k] = true
	}
	want := func(k string) bool { return len(kinds) == 0 || kinds[k] }
	window := reqWindow(since)
	// three child calls: errors, requests summary, snapshot --app
	snap, e := c.snapshot(c.host, c.app, "")
	if e != nil {
		return fail(e)
	}
	if _, ok := appRow(snap, c.app); !ok {
		return fail(noApp(c.host))
	}
	d := &errorsListData{Window: Enum(window), Items: []errItem{}}
	var all []errItem
	if want("alert") {
		for _, al := range snap.Get("alerts").Arr() {
			if al.Get("app").Str() != c.app {
				continue
			}
			it := c.alertItem(al)
			if it.Check == "" {
				continue
			}
			it.order = 1
			if it.State == "firing" {
				it.order = 0
			}
			all = append(all, it)
			d.Counts.Alert++
		}
	}
	if want("exception") {
		ej, e := c.appJSON([]string{"errors", c.app, "--json", "-H", c.host, "--since", since, "-n", "200"}, "errors")
		if e != nil {
			return fail(e)
		}
		live := liveAtOf(snap, c.app)
		for _, g := range ej.Get("errors").Arr() {
			it := c.exceptionItem(g, live)
			if it.Fingerprint == "" {
				continue
			}
			it.order = 3
			if it.State == "new" {
				it.order = 2
			}
			all = append(all, it)
			d.Counts.Exception++
		}
	}
	noReq := false
	if want("http_5xx") {
		rj, e := c.summaryJSON(window)
		switch {
		case e != nil && e.Code == ecNoRequestsLog:
			noReq = true
		case e != nil:
			return fail(e)
		default:
			lb := last5xx(rj)
			for _, p := range rj.Get("paths").Arr() {
				if num(p, "count_5xx") <= 0 {
					continue
				}
				it := c.pathItem(p, window, lb)
				it.order = 3
				all = append(all, it)
				d.Counts.HTTP5xx++
			}
		}
	}
	if want("deploy_failed") {
		cutoff := c.s.o.Now().Unix() - int64(errSeconds(since))
		for _, h := range snap.Get("app").Get("history").Arr() {
			if goodResult(h.Get("result").Str()) || h.Get("at").I64() < cutoff {
				continue
			}
			it := c.deployItem(h)
			if it.Release == "" {
				continue
			}
			it.order = 3
			all = append(all, it)
			d.Counts.DeployFailed++
		}
	}
	sort.SliceStable(all, func(x, y int) bool {
		if all[x].order != all[y].order {
			return all[x].order < all[y].order
		}
		return all[x].last > all[y].last
	})
	if len(all) > n {
		all = all[:n]
	}
	d.Items = all
	sum := fmt.Sprintf("%s on %s since %s: %d alerts, %d exception groups, %d paths with 5xx, %d failed deploys", c.app, c.host, since,
		d.Counts.Alert, d.Counts.Exception, d.Counts.HTTP5xx, d.Counts.DeployFailed)
	if errSeconds(since) > 86400 && want("http_5xx") {
		sum += " (http_5xx covers the last 24 h only)"
	}
	if noReq {
		sum += " (no request log: no http_5xx)"
	}
	hints := []Const{}
	if len(d.Items) > 0 {
		hints = append(hints, Const(`error_get {"host": "`+c.host+`", "app": "`+c.app+`", "fingerprint": <an item's fingerprint>}`))
	}
	return &Out{Data: d, Summary: Const(sum + "."), Hints: hints, Skew: c.skewOf(snap)}
}

type errorGetArgs struct {
	baseArgs
	appArgs
	Fingerprint string `json:"fingerprint" maxLength:"80" desc:"an item's fingerprint from errors_list"`
}

type latency struct {
	Count    *float64 `json:"count,omitempty"`
	MeanMs   *float64 `json:"mean_ms,omitempty"`
	MaxMs    *float64 `json:"max_ms,omitempty"`
	Count5xx *float64 `json:"count_5xx,omitempty"`
}

type histRow struct {
	Release       Release   `json:"release,omitempty"`
	Kind          Enum      `json:"kind,omitempty"`
	Result        Enum      `json:"result,omitempty"`
	At            Stamp     `json:"at,omitempty"`
	TotalS        *float64  `json:"total_s,omitempty"`
	BuildS        *float64  `json:"build_s,omitempty"`
	PreflightS    *float64  `json:"preflight_s,omitempty"`
	ReleaseS      *float64  `json:"release_s,omitempty"`
	SwitchS       *float64  `json:"switch_s,omitempty"`
	VerifyS       *float64  `json:"verify_s,omitempty"`
	Commit        Hex       `json:"commit,omitempty"`
	UntrustedNote Untrusted `json:"untrusted_note,omitempty" cut:"300"`
}

type errorGetData struct {
	Item            errItem     `json:"item"`
	PerHour         []perHour   `json:"per_hour,omitempty"`
	UntrustedSample []Untrusted `json:"untrusted_sample,omitempty" cut:"300"`
	Latency         *latency    `json:"latency,omitempty"`
	History         *histRow    `json:"history,omitempty"`
	Incident        *incident   `json:"incident,omitempty"`
}

func (d *errorGetData) trim() bool {
	if n := len(d.UntrustedSample); n > 0 {
		d.UntrustedSample = d.UntrustedSample[:n-1]
		return true
	}
	if n := len(d.PerHour); n > 0 {
		d.PerHour = d.PerHour[1:]
		return true
	}
	return false
}
func (d *errorGetData) cutNote() Const {
	return Const(fmt.Sprintf("%d sample lines shown", len(d.UntrustedSample)))
}

func runErrorGet(c *Call) *Out {
	a := c.argsV.(*errorGetArgs)
	fp := a.Fingerprint
	if !validFinger(fp) {
		return fail(newErr(ecInvalidArg, "fingerprint is one of errors_list's: 8 hex, h:<12 hex>, d:<release>, a:<app>:<check>",
			"call errors_list for the fingerprints", false))
	}
	notFound := fail(newErr(ecNotFound, "no item of that fingerprint now (it may have aged out of its window)", "call errors_list again", false))
	dr := &c.drops
	hostApp := `"host": "` + c.host + `", "app": "` + c.app + `"`
	switch {
	case reFinger8.MatchString(fp):
		j, e := c.appJSON([]string{"errors", c.app, "--json", "-H", c.host, "--since", "7d", "-n", "200"}, "errors")
		if e != nil {
			return fail(e)
		}
		var live int64
		if s, e := c.snapshot(c.host, c.app, ""); e == nil {
			live = liveAtOf(s, c.app)
		}
		for _, g := range j.Get("errors").Arr() {
			if g.Get("id").Str() != fp {
				continue
			}
			d := &errorGetData{Item: c.exceptionItem(g, live), PerHour: []perHour{}, UntrustedSample: []Untrusted{}}
			for _, p := range g.Get("series").Arr() {
				if n, ok := p.Get("count").Int(); ok && n > 0 {
					d.PerHour = append(d.PerHour, perHour{Hour: mkStamp(p.Get("t").I64()), Count: int(n)})
				}
			}
			// the sample: masked across its lines (a PEM block in a trace), then cut (finish)
			var raw []rawLine
			for _, s := range g.Get("sample").Arr() {
				raw = append(raw, rawLine{src: "app", text: s.Str()})
				if len(raw) >= 30 {
					break
				}
			}
			c.masked += maskLines(raw, c.rd)
			for _, l := range raw {
				d.UntrustedSample = append(d.UntrustedSample, Untrusted(l.text))
				c.markDone(l.text)
			}
			return &Out{Data: d, Summary: Const(fmt.Sprintf("exception group %s of %s on %s, %d sample lines.", fp, c.app, c.host, len(d.UntrustedSample))),
				Hints: []Const{Const(`logs_search {` + hostApp + `, "query": <a word of the title>}`)}}
		}
		return notFound
	case strings.HasPrefix(fp, "h:"):
		j, e := c.summaryJSON("24h")
		if e != nil {
			return fail(e)
		}
		lb := last5xx(j)
		for _, p := range j.Get("paths").Arr() {
			if pathFinger(p.Get("path").Str()) != Finger(fp) {
				continue
			}
			d := &errorGetData{Item: c.pathItem(p, "24h", lb), Latency: &latency{Count: p.Get("count").NumP(), MeanMs: p.Get("mean_ms").NumP(),
				MaxMs: p.Get("max_ms").NumP(), Count5xx: p.Get("count_5xx").NumP()}}
			hints := []Const{Const(`requests_errors {` + hostApp + `, "since": "24h"}`)}
			if lb > 0 {
				hints = append(hints, Const(fmt.Sprintf(`logs_fetch {%s, "since": "@%d", "until": "@%d"}`, hostApp, lb-60, lb+120)))
			}
			return &Out{Data: d, Summary: Const("a path of " + c.app + " on " + c.host + " that answered 5xx in the last 24 h."), Hints: hints}
		}
		return notFound
	case strings.HasPrefix(fp, "d:"):
		s, e := c.snapshot(c.host, c.app, "")
		if e != nil {
			return fail(e)
		}
		for _, h := range s.Get("app").Get("history").Arr() {
			if h.Get("release").Str() != fp[2:] || goodResult(h.Get("result").Str()) {
				continue
			}
			d := &errorGetData{Item: c.deployItem(h), History: &histRow{Release: mkRelease(h.Get("release").Str(), dr),
				Kind: mkEnum(h.Get("kind").Str(), dr, enumKind...), Result: histResult(h.Get("result").Str(), dr),
				At: mkStamp(h.Get("at").I64()), TotalS: round1(h.Get("total_s").NumP()), BuildS: round1(h.Get("build_s").NumP()),
				PreflightS: round1(h.Get("preflight_s").NumP()), ReleaseS: round1(h.Get("release_s").NumP()),
				SwitchS: round1(h.Get("switch_s").NumP()), VerifyS: round1(h.Get("verify_s").NumP()),
				Commit: mkHex(h.Get("commit").Str(), 40, dr), UntrustedNote: Untrusted(h.Get("note").Str())}}
			return &Out{Data: d, Summary: Const("deploy " + fp[2:] + " of " + c.app + " on " + c.host + " did not verify."),
				Hints: []Const{Const(`logs_fetch {` + hostApp + `, "deploy": "` + fp[2:] + `"}`)}}
		}
		return notFound
	default: // a:<app>:<check>
		ap, chk, _ := strings.Cut(fp[2:], ":")
		if ap != c.app {
			return fail(newErr(ecInvalidArg, "the fingerprint names another app", "call error_get with that app", false))
		}
		s, e := c.snapshot(c.host, c.app, "")
		if e != nil {
			return fail(e)
		}
		var it *errItem
		for _, al := range s.Get("alerts").Arr() {
			if al.Get("app").Str() == ap && al.Get("check").Str() == chk {
				x := c.alertItem(al)
				it = &x
			}
		}
		if it == nil {
			return notFound
		}
		d := &errorGetData{Item: *it}
		if hj, e := c.appJSON([]string{"health", c.app, "--json", "-H", c.host}, "health"); e == nil {
			for _, in := range hj.Get("incidents").Arr() {
				if in.Get("app").Str() == ap && in.Get("check").Str() == chk {
					d.Incident = &incident{From: mkStamp(in.Get("start").I64()), To: mkStamp(in.Get("end").I64()),
						Check: mkName(chk, dr), UntrustedDetail: Untrusted(in.Get("cause").Str())}
					break
				}
			}
		}
		return &Out{Data: d, Summary: Const("alert " + chk + " of " + c.app + " on " + c.host + " is " + orDash(string(it.State)) + "."),
			Hints: []Const{Const(`logs_fetch {` + hostApp + `, "level": "err"}`)}}
	}
}
