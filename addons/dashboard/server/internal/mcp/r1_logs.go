package mcp

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"tando-dash/internal/tcli"
)

// logs_fetch and logs_search. Per line, in this order (7.4): sanitise, mask (also across the
// consecutive lines of one source: a PEM block), fold duplicates, then cut.

type logArgsCommon struct {
	N         int    `json:"n,omitempty" min:"1" max:"500" default:"50" desc:"newest lines to show"`
	Since     string `json:"since,omitempty" maxLength:"40" desc:"15m, 2h, 7d, 2026-11-13, 2026-11-13 14:30 (UTC), @epoch"`
	Until     string `json:"until,omitempty" maxLength:"40" desc:"the same forms"`
	Level     string `json:"level,omitempty" enum:"err|warning|notice|info|debug" desc:"this level and worse"`
	Worker    string `json:"worker,omitempty" maxLength:"32" desc:"only that worker's output"`
	Release   string `json:"release,omitempty" maxLength:"20" desc:"a release id: the lines from when it was live"`
	Deploy    string `json:"deploy,omitempty" maxLength:"20" desc:"a release id: that deploy's activation and pre-flight output"`
	LineChars int    `json:"line_chars,omitempty" min:"40" max:"2000" default:"300" desc:"lines are cut there"`
	Cursor    string `json:"cursor,omitempty" maxLength:"512" desc:"next_cursor of the previous page (older lines)"`
}

type logsArgs struct {
	baseArgs
	appArgs
	logArgsCommon
}

type searchArgs struct {
	baseArgs
	appArgs
	logArgsCommon
	Query      string `json:"query" maxLength:"1024" desc:"1 to 256 characters, no control characters, no leading -"`
	Regex      bool   `json:"regex,omitempty" desc:"query is an extended regular expression"`
	IgnoreCase bool   `json:"ignore_case,omitempty"`
}

type logLine struct {
	Time          Stamp     `json:"time"`
	Src           Src       `json:"src,omitempty"`
	Level         Enum      `json:"level,omitempty"`
	UntrustedText Untrusted `json:"untrusted_text"`
	Repeats       int       `json:"repeats,omitempty"`
	secs          []int64   // the seconds of the raw lines it stands for (the cursor)
	raw           string    // the masked text before the cut (folding compares it)
	rsrc, rlevel  string
}

type logsData struct {
	Lines []logLine `json:"lines"`
	Shown int       `json:"shown"`
	page  *logPage
}

func (d *logsData) trim() bool {
	if len(d.Lines) == 0 {
		return false
	}
	d.Lines = d.Lines[1:] // the oldest first
	d.Shown = len(d.Lines)
	return true
}

func (d *logsData) cutNote() Const {
	return Const(fmt.Sprintf("the newest %d lines shown; older ones: next_cursor", len(d.Lines)))
}

func (d *logsData) cursor() Cursor { return d.page.next(d.Lines) }

// logPage: what the cursor of a page needs (5.2 "Log cursors"). A cursor holds S, the second of
// the oldest raw line shown, and k, the raw lines already shown whose time is in S (counted
// before folding), bound to a digest of the filters.
type logPage struct {
	digest string
	prevS  int64 // the cursor this page came from (0: the first page)
	prevK  int
	n      int
	ended  bool // fewer lines came back than were asked for: nothing older
}

func (p *logPage) sk(lines []logLine) (int64, int) {
	s := int64(math.MaxInt64)
	for _, l := range lines {
		for _, x := range l.secs {
			if x < s {
				s = x
			}
		}
	}
	k := 0
	for _, l := range lines {
		for _, x := range l.secs {
			if x == s {
				k++
			}
		}
	}
	if s == p.prevS {
		k += p.prevK
	}
	return s, k
}

// next: the cursor of the page after lines; "" at the end, and past 5,000 lines
func (p *logPage) next(lines []logLine) Cursor {
	if p == nil || p.ended || len(lines) == 0 {
		return ""
	}
	s, k := p.sk(lines)
	if k+p.n > tcli.MaxLogLines {
		return ""
	}
	return makeCursor("l", p.digest, strconv.FormatInt(s, 10)+":"+strconv.Itoa(k))
}

// pastEnd: there would be more, but k + n is over 5,000
func (p *logPage) pastEnd(lines []logLine) bool {
	if p == nil || p.ended || len(lines) == 0 {
		return false
	}
	_, k := p.sk(lines)
	return k+p.n > tcli.MaxLogLines
}

type rawLine struct {
	us    int64
	src   string
	level string
	text  string
	raw   string // the sanitised text before masking (logs_search matches it)
	whole bool   // masked whole as part of a PEM block
}

// readLogLines: the CLI's JSON lines (oldest first); a line that is not JSON is dropped and counted
func readLogLines(b []byte, d *Drops) []rawLine {
	js, bad := parseLines(b)
	for i := 0; i < bad; i++ {
		d.drop()
	}
	out := make([]rawLine, 0, len(js))
	for _, j := range js {
		us, ok := j.Get("usec").Int()
		if !ok || us <= 0 {
			d.drop()
			continue
		}
		out = append(out, rawLine{us: us, src: j.Get("src").Str(), level: j.Get("level").Str(), text: j.Get("msg").Str()})
	}
	return out
}

var (
	rePEMBegin = regexp.MustCompile(`-----BEGIN ([A-Z0-9 ]{1,40})-----`)
	rePEMEnd   = regexp.MustCompile(`-----END ([A-Z0-9 ]{1,40})-----`)
)

// maskLines: sanitise, then mask, the lines of a window (oldest first). A PEM block is masked
// whole whatever part of it the window holds (B1 of the review):
//   - forward: a BEGIN line masks the following lines of its source to the matching END (or 100);
//   - backward: an END line with no open block masks the lines of its source above it, back to a
//     BEGIN, an already masked line, 100 lines or the start of the window;
//   - a backstop: a line that is nothing but base64 (40 or more characters, upper and lower case
//     letters) is a key's body wherever it stands (a search for its text, a sample, a page);
//
// then each line gets the single-line masks. Returns the masks made.
func maskLines(ls []rawLine, rd *Redactor) int {
	n := 0
	pem := make([]bool, len(ls)) // masked whole as part of a block
	for i := range ls {
		ls[i].text = sanitize(ls[i].text)
		ls[i].raw = ls[i].text
	}
	open := map[string]int{} // source -> lines left of an open block
	label := map[string]string{}
	for i := range ls {
		l := &ls[i]
		if left := open[l.src]; left > 0 {
			end := rePEMEnd.FindStringSubmatchIndex(l.text)
			if end != nil && l.text[end[2]:end[3]] == label[l.src] {
				l.text = maskTok("pem") + l.text[end[1]:]
				delete(open, l.src)
			} else {
				l.text = maskTok("pem")
				if left == 1 {
					delete(open, l.src)
				} else {
					open[l.src] = left - 1
				}
			}
			pem[i] = true
			n++
			continue
		}
		if m := rePEMBegin.FindStringSubmatchIndex(l.text); m != nil && !rePEMEnd.MatchString(l.text[m[1]:]) {
			label[l.src] = l.text[m[2]:m[3]]
			open[l.src] = 100
			l.text = l.text[:m[0]] + maskTok("pem")
			pem[i] = true
			n++
			continue
		}
		if m := rePEMEnd.FindStringIndex(l.text); m != nil && !rePEMBegin.MatchString(l.text[:m[0]]) {
			// an END whose BEGIN is older than the window: back up over its body
			for j, k := i-1, 0; j >= 0 && k < 100; j-- {
				if ls[j].src != l.src {
					continue
				}
				if pem[j] || rePEMBegin.MatchString(ls[j].text) {
					if !pem[j] {
						ls[j].text, pem[j] = maskTok("pem"), true
						n++
					}
					break
				}
				ls[j].text, pem[j] = maskTok("pem"), true
				n++
				k++
			}
			l.text = l.text[:m[0]] + maskTok("pem") + l.text[m[1]:]
			pem[i] = true
			n++
			continue
		}
	}
	for i := range ls {
		if !pem[i] && keyBody(ls[i].text) {
			ls[i].text, pem[i] = maskTok("pem"), true
			n++
		}
		ls[i].whole = pem[i]
		if !pem[i] { // a key's body inside a line (a prefix before it: "key| MIIE...", review R2)
			ls[i].text = reB64.ReplaceAllStringFunc(ls[i].text, func(t string) string {
				if !mixedCase(t) {
					return t
				}
				n++
				return maskTok("pem")
			})
		}
		var k int
		ls[i].text, k = rd.Mask(ls[i].text)
		n += k
	}
	return n
}

// reB64: a run of base64 long enough to be a key's line (40 or more); mixedCase tells it from a
// hex digest or a word
var reB64 = regexp.MustCompile(`[A-Za-z0-9+/]{40,}={0,2}`)

func mixedCase(t string) bool {
	up, low := false, false
	for i := 0; i < len(t); i++ {
		up = up || t[i] >= 'A' && t[i] <= 'Z'
		low = low || t[i] >= 'a' && t[i] <= 'z'
	}
	return up && low
}

// maskedSpans: the spans of raw a mask covers, each rule on the raw text (a superset of what
// Mask replaces in turn): logs_search decides a match only outside them (review R1)
func (rd *Redactor) maskedSpans(l rawLine) [][2]int {
	if l.whole {
		return [][2]int{{0, len(l.raw)}}
	}
	s := l.raw
	var sp [][2]int
	add := func(idx [][]int, g int) {
		for _, m := range idx {
			if m[2*g] >= 0 {
				sp = append(sp, [2]int{m[2*g], m[2*g+1]})
			}
		}
	}
	add(rePEM.FindAllStringIndex(s, -1), 0)
	for _, m := range reB64.FindAllStringIndex(s, -1) {
		if mixedCase(s[m[0]:m[1]]) {
			sp = append(sp, [2]int{m[0], m[1]})
		}
	}
	for _, r := range maskRules {
		add(r.re.FindAllStringSubmatchIndex(s, -1), r.group)
	}
	if rd != nil && rd.extra != nil {
		add(rd.extra.FindAllStringIndex(s, -1), 0)
	}
	for _, m := range reScheme.FindAllStringIndex(s, -1) { // userinfo, as maskUserinfo finds it
		end := m[1]
		for end < len(s) && !strings.ContainsRune(" \t\r\n\"<>", rune(s[end])) {
			end++
		}
		if at := strings.LastIndexByte(s[m[1]:end], '@'); at > 0 {
			sp = append(sp, [2]int{m[1], m[1] + at})
		}
	}
	return sp
}

func overlaps(a, b int, sp [][2]int) bool {
	for _, x := range sp {
		if a < x[1] && x[0] < b || a == b && a >= x[0] && a < x[1] {
			return true
		}
	}
	return false
}

// countMasks: the masks in the lines shown (a line folded with repeats counts once)
func countMasks(ls []logLine) int {
	n := 0
	for _, l := range ls {
		n += strings.Count(string(l.UntrustedText), maskPrefix)
	}
	return n
}

// keyBody: the line is nothing but base64, 40 characters or more, with upper and lower case
// letters (a key's body line; a hex digest has no upper case)
func keyBody(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) < 40 {
		return false
	}
	up, low := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z':
			up = true
		case c >= 'a' && c <= 'z':
			low = true
		case c >= '0' && c <= '9', c == '+', c == '/':
		case c == '=' && i >= len(s)-2:
		default:
			return false
		}
	}
	return up && low
}

// fold: consecutive duplicates (same source, level and text) into one line with repeats; then
// each line is cut to lineChars
func fold(ls []rawLine, lineChars int, d *Drops) []logLine {
	out := []logLine{}
	for _, l := range ls {
		sec := l.us / 1e6
		if n := len(out); n > 0 {
			p := &out[n-1]
			if p.raw == l.text && p.rsrc == l.src && p.rlevel == l.level {
				if p.Repeats == 0 {
					p.Repeats = 1
				}
				p.Repeats++
				p.secs = append(p.secs, sec)
				continue
			}
		}
		out = append(out, logLine{Time: mkStampUs(l.us), Src: mkSrc(l.src, d), Level: mkEnum(l.level, d, enumLevel...),
			UntrustedText: Untrusted(l.text), secs: []int64{sec}, raw: l.text, rsrc: l.src, rlevel: l.level})
	}
	for i := range out {
		s, _ := cut(out[i].raw, lineChars)
		out[i].UntrustedText = Untrusted(s)
	}
	return out
}

// mkStampUs: microseconds as ISO 8601 UTC with milliseconds
func mkStampUs(us int64) Stamp {
	if us <= 0 {
		return ""
	}
	return Stamp(time.UnixMicro(us).UTC().Format("2006-01-02T15:04:05.000Z"))
}

// logQuery: the checked filters as argv, and their digest (a cursor is bound to it)
type logQuery struct {
	argv   []string // after -n N
	digest string
	n      int
	chars  int
	cursS  int64
	cursK  int
}

var reLogTimeArg = regexp.MustCompile(`^([0-9]{1,7}[smhdw]|@[0-9]{1,11}|now|[0-9]{4}-[0-9]{2}-[0-9]{2}([ T][0-9]{2}:[0-9]{2}(:[0-9]{2})?)?)$`)

func (c *Call) logQuery(a *logArgsCommon, extra ...string) (*logQuery, *ErrBody) {
	q := &logQuery{n: a.N, chars: a.LineChars}
	if q.n == 0 {
		q.n = 50
	}
	if q.chars == 0 {
		q.chars = 300
	}
	bad := func(m Const) (*logQuery, *ErrBody) {
		return nil, newErr(ecInvalidArg, m, "call again with the arguments of inputSchema", false)
	}
	switch {
	case q.n < 1 || q.n > 500:
		return bad("n is 1 to 500")
	case q.chars < 40 || q.chars > 2000:
		return bad("line_chars is 40 to 2000")
	case a.Since != "" && !reLogTimeArg.MatchString(a.Since):
		return bad("since is 15m, 2h, 7d, 2026-11-13, 2026-11-13 14:30 or @epoch")
	case a.Until != "" && !reLogTimeArg.MatchString(a.Until):
		return bad("until is 15m, 2h, 7d, 2026-11-13, 2026-11-13 14:30 or @epoch")
	case a.Level != "" && mkEnum(a.Level, nil, "err", "warning", "notice", "info", "debug") == "":
		return bad("level is err, warning, notice, info or debug")
	case a.Worker != "" && !tcli.ValidWorker(a.Worker):
		return bad("worker is a worker's name")
	case a.Release != "" && !tcli.ValidRelease(a.Release), a.Deploy != "" && !tcli.ValidRelease(a.Deploy):
		return bad("release and deploy are release ids (YYYYMMDD-HHMMSS)")
	case a.Release != "" && a.Deploy != "":
		return bad("release and deploy cannot be combined")
	case a.Worker != "" && a.Deploy != "":
		return bad("worker and deploy cannot be combined")
	}
	for _, x := range [][2]string{{"--since", a.Since}, {"--level", a.Level}, {"--worker", a.Worker}, {"--release", a.Release}, {"--deploy", a.Deploy}} {
		if x[1] != "" {
			q.argv = append(q.argv, x[0], x[1])
		}
	}
	q.argv = append(q.argv, extra...)
	q.digest = digestOf(append([]string{c.host, c.app, a.Until}, q.argv...)...)
	until := a.Until
	if a.Cursor != "" {
		v, ok := readCursor(a.Cursor, "l", q.digest)
		s, k, ok2 := strings.Cut(v, ":")
		S, e1 := strconv.ParseInt(s, 10, 64)
		K, e2 := strconv.Atoi(k)
		if !ok || !ok2 || e1 != nil || e2 != nil || S <= 0 || S > 99999999999 || K < 0 || K > tcli.MaxLogLines {
			return bad("cursor is not a next_cursor of this tool with these filters")
		}
		q.cursS, q.cursK = S, K
		until = "@" + strconv.FormatInt(S+1, 10)
	}
	if until != "" {
		q.argv = append(q.argv, "--until", until)
	}
	return q, nil
}

// logRate: 512 KB of log text returned a minute (7.7), checked before each log read
func (c *Call) logRate() *ErrBody {
	room, lift := c.s.limits.logRoom(c.conf.LogKBMinute)
	if room > 0 {
		return nil
	}
	e := newErr(ecRateLimited, Const(fmt.Sprintf("tando-mcp returned %d KB of log text in the last minute, its limit", c.conf.LogKBMinute)),
		"wait until lifts_at, or narrow with since, until or query", true)
	e.LiftsAt = mkStamp(lift.Unix() + 1)
	e.RetryAfterS = int(lift.Sub(c.s.o.Now()).Seconds()) + 1
	return e
}

// readLogs: `tando logs ... -n want` with the query; the page of a cursor: drop what is stamped S+1
// or later, then the newest k. partial: the read timed out (what came is returned)
func (c *Call) readLogs(q *logQuery, want int) ([]rawLine, *ErrBody, bool) {
	if want > tcli.MaxLogLines {
		want = tcli.MaxLogLines
	}
	argv := append([]string{"logs", c.app, "-H", c.host, "--json", "-n", strconv.Itoa(want)}, q.argv...)
	b, e, partial := c.cliPartial(argv, tLong)
	if e != nil && !partial {
		return nil, e, false
	}
	ls := readLogLines(b, &c.drops)
	if q.cursS > 0 {
		k := len(ls)
		for k > 0 && ls[k-1].us/1e6 > q.cursS {
			k--
		}
		ls = ls[:k]
		if q.cursK >= len(ls) {
			ls = nil
		} else {
			ls = ls[:len(ls)-q.cursK]
		}
	}
	return ls, e, partial
}

func runLogsFetch(c *Call) *Out {
	a := c.argsV.(*logsArgs)
	q, e := c.logQuery(&a.logArgsCommon)
	if e != nil {
		return fail(e)
	}
	if e := c.logRate(); e != nil {
		return fail(e)
	}
	// 100 older lines of context: a PEM block that begins before the window is masked too
	ls, e, partial := c.readLogs(q, q.n+q.cursK+pemContext)
	if e != nil && !partial {
		return fail(e)
	}
	got := len(ls)
	maskLines(ls, c.rd) // (masks are counted on what is shown)
	if len(ls) > q.n {
		ls = ls[len(ls)-q.n:]
	}
	d := &logsData{Lines: fold(ls, q.chars, &c.drops)}
	c.masked += countMasks(d.Lines)
	for _, l := range d.Lines {
		c.markDone(string(l.UntrustedText))
	}
	d.Shown = len(d.Lines)
	d.page = &logPage{digest: q.digest, prevS: q.cursS, prevK: q.cursK, n: q.n, ended: got <= q.n}
	what := fmt.Sprintf("%d log lines of %s on %s", len(ls), c.app, c.host)
	if len(d.Lines) < len(ls) {
		what += fmt.Sprintf(" (%d after folding duplicates)", len(d.Lines))
	}
	if q.cursS > 0 {
		what += ", older than the previous page"
	}
	if partial {
		return fail(newErr(ecTimeoutPartial, Const("the log read did not finish in time ("+what+" had come)"),
			"narrow since or until; this call is not retryable as is", false))
	}
	out := &Out{Data: d, Next: d.cursor()}
	switch {
	case d.page.pastEnd(d.Lines):
		out.Truncated = true
		out.Hints = []Const{"paging ends here (5,000 lines): narrow with since, until or logs_search"}
		what += "; paging ends here (5,000 lines), narrow with since, until or a query"
	case out.Next != "":
		out.Hints = []Const{`logs_fetch with the same filters and {"cursor": <next_cursor>} for older lines`}
	}
	if len(ls) == 0 {
		what = "no log lines of " + c.app + " on " + c.host + " match"
	}
	out.Summary = Const(what + ".")
	return out
}

// ---- logs_search -------------------------------------------------------------------------------

type perHour struct {
	Hour  Stamp `json:"hour"`
	Count int   `json:"count"`
}

type searchData struct {
	Matched     int       `json:"matched"`
	MatchedMore bool      `json:"matched_more"`
	Shown       int       `json:"shown"`
	FirstAt     Stamp     `json:"first_at,omitempty"`
	LastAt      Stamp     `json:"last_at,omitempty"`
	PerHour     []perHour `json:"per_hour"`
	Lines       []logLine `json:"lines"`
	page        *logPage
}

func (d *searchData) trim() bool {
	if len(d.Lines) > 0 {
		d.Lines = d.Lines[1:]
		d.Shown = len(d.Lines)
		return true
	}
	if len(d.PerHour) > 0 {
		d.PerHour = d.PerHour[1:]
		return true
	}
	return false
}

func (d *searchData) cutNote() Const {
	return Const(fmt.Sprintf("the newest %d matching lines shown", len(d.Lines)))
}

func (d *searchData) cursor() Cursor { return d.page.next(d.Lines) }

const searchMax = 5000

// pemContext: the older lines logs_fetch reads beyond n, to see a block's BEGIN (spec 7.4: 100)
const pemContext = 100

func runLogsSearch(c *Call) *Out {
	a := c.argsV.(*searchArgs)
	if !tcli.ValidGrep(a.Query) {
		return fail(newErr(ecInvalidArg, "query is 1 to 256 characters, no control characters, no leading -", "call again with another query", false))
	}
	var re *regexp.Regexp
	if a.Regex {
		src := a.Query
		if a.IgnoreCase {
			src = "(?i)" + src
		}
		var err error
		if re, err = regexp.Compile(src); err != nil {
			return fail(newErr(ecInvalidArg, "query is not a regular expression (extended syntax)", "call again with another query, or regex false", false))
		}
	}
	extra := []string{"--grep", a.Query}
	if a.Regex {
		extra = append(extra, "--regex")
	}
	if a.IgnoreCase {
		extra = append(extra, "-i")
	}
	q, e := c.logQuery(&a.logArgsCommon, extra...)
	if e != nil {
		return fail(e)
	}
	// 20 searches a minute per app; regular expressions 5 of them (review S1: a pattern is the
	// cheap way to probe a masked value character by character)
	limit, key := 20, "search:"+c.host+"/"+c.app
	if a.Regex {
		limit, key = 5, "search-re:"+c.host+"/"+c.app
	}
	if ok, lift := c.s.limits.take(key, limit, time.Minute); !ok {
		e := newErr(ecRateLimited, Const(fmt.Sprintf("%d searches a minute of this app (regex: 5): the limit is reached", 20)), "wait until lifts_at", true)
		e.LiftsAt = mkStamp(lift.Unix() + 1)
		e.RetryAfterS = int(lift.Sub(c.s.o.Now()).Seconds()) + 1
		return fail(e)
	}
	if e := c.logRate(); e != nil {
		return fail(e)
	}
	ls, e, partial := c.readLogs(q, searchMax+q.cursK)
	if e != nil && !partial {
		return fail(e)
	}
	maskLines(ls, c.rd) // (masks are counted on what is shown)
	// the match is decided here, on the line's raw text, and a match that overlaps what a mask
	// covers does not count: masked content can never decide whether a line matches (review S1,
	// R1: not even through an alternation that matches the mask's own text). A line without a
	// match outside the masks is dropped without a trace: no flag, no count, and matched_more and
	// the cursor are computed from what is kept.
	if re == nil {
		q := regexp.QuoteMeta(a.Query)
		if a.IgnoreCase {
			q = "(?i)" + q
		}
		re = regexp.MustCompile(q)
	}
	kept := ls[:0]
	for _, l := range ls {
		sp := c.rd.maskedSpans(l)
		ok := false
		for _, m := range re.FindAllStringIndex(l.raw, -1) {
			if !overlaps(m[0], m[1], sp) {
				ok = true
				break
			}
		}
		if ok {
			kept = append(kept, l)
		}
	}
	ls = kept
	d := &searchData{Matched: len(ls), MatchedMore: len(ls) >= searchMax, PerHour: []perHour{}}
	hours := map[int64]int{}
	for _, l := range ls {
		hours[l.us/1e6/3600*3600]++
	}
	for _, h := range sortedInt64(hours) {
		d.PerHour = append(d.PerHour, perHour{Hour: mkStamp(h), Count: hours[h]})
	}
	if len(ls) > 0 {
		d.FirstAt, d.LastAt = mkStamp(ls[0].us/1e6), mkStamp(ls[len(ls)-1].us/1e6)
	}
	show := ls
	if len(show) > q.n {
		show = show[len(show)-q.n:]
	}
	d.Lines = fold(show, q.chars, &c.drops)
	c.masked += countMasks(d.Lines)
	for _, l := range d.Lines {
		c.markDone(string(l.UntrustedText))
	}
	d.Shown = len(d.Lines)
	d.page = &logPage{digest: q.digest, prevS: q.cursS, prevK: q.cursK, n: q.n, ended: len(ls) <= q.n}
	sum := fmt.Sprintf("%d lines of %s on %s match", d.Matched, c.app, c.host)
	if d.MatchedMore {
		sum = fmt.Sprintf("%d or more lines of %s on %s match (counted to %d)", searchMax, c.app, c.host, searchMax)
	}
	if partial {
		return fail(newErr(ecTimeoutPartial, Const("the search did not finish in time ("+sum+" so far)"), "narrow since or until; this call is not retryable as is", false))
	}
	out := &Out{Data: d, Next: d.cursor(), Summary: Const(sum + ".")}
	if out.Next != "" {
		out.Hints = []Const{`logs_search with the same query and filters and {"cursor": <next_cursor>} for older matches`}
	}
	return out
}

func sortedInt64(m map[int64]int) []int64 {
	out := make([]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(a, b int) bool { return out[a] < out[b] })
	return out
}
