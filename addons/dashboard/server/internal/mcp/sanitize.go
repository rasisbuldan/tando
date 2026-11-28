package mcp

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Sanitising (spec 7.5) and redaction (7.4) of class-3 strings. Order, for every tool: sanitise,
// mask, fold duplicates, then cut. Masks run on the full string as read; a cut never leaves part
// of a masked span.

// sanitize strips ANSI sequences (ESC and the 8-bit CSI, 0x9b, also as a lone byte), C0 and C1
// controls except newline and tab, DEL, bidi overrides and isolates, zero-width characters; invalid
// UTF-8 becomes U+FFFD.
func sanitize(s string) string {
	return neutral(strip(s))
}

// neutral: a literal "[masked:" in the input becomes "[masked\u2236" (a ratio sign): only the
// masks this code makes have the real prefix, so text written by an app cannot switch the masking
// of the rest of its line off (review S3)
func neutral(s string) string {
	if !strings.Contains(s, maskPrefix) {
		return s
	}
	return strings.ReplaceAll(s, maskPrefix, "[masked\u2236")
}

func strip(s string) string {
	clean := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 && c != '\n' && c != '\t' || c >= 0x7f {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		if c == 0x1b || c == 0x9b { // ESC, or a raw 8-bit CSI byte (N14)
			i = skipEscape(s, i)
			continue
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && n <= 1 {
			b.WriteRune(utf8.RuneError)
			i++
			continue
		}
		if r == 0x9b { // the CSI as a C1 character: its parameters go with it
			i = skipCSIParams(s, i+n)
			continue
		}
		if dropRune(r) {
			i += n
			continue
		}
		b.WriteString(s[i : i+n])
		i += n
	}
	return b.String()
}

// dropRune: controls, and every invisible format character (review S4): all of Unicode's Cf
// (bidi controls and isolates, zero-width characters including ZWJ, soft hyphen, invisible
// operators, the TAG block U+E0000-E007F, U+180E...), the line and paragraph separators
// U+2028/U+2029, variation selectors, the combining grapheme joiner and the blank fillers that
// render as nothing. Strict: an emoji sequence loses its joiner, text loses nothing it shows.
func dropRune(r rune) bool {
	switch {
	case r < 0x20:
		return r != '\n' && r != '\t'
	case r == 0x7f, r >= 0x80 && r <= 0x9f:
		return true
	case r == 0x2028, r == 0x2029, r == 0x034f, r == 0x115f, r == 0x1160, r == 0x3164, r == 0xffa0, r == 0x2800:
		return true
	case r >= 0xfe00 && r <= 0xfe0f, r >= 0xe0100 && r <= 0xe01ef:
		return true
	case r >= 0xfff9 && r <= 0xfffb: // interlinear annotation
		return true
	}
	return unicode.Is(unicode.Cf, r)
}

// skipEscape: past an escape sequence starting at s[i] (ESC or a raw 0x9b)
func skipEscape(s string, i int) int {
	if s[i] == 0x9b {
		return skipCSIParams(s, i+1)
	}
	i++ // ESC
	if i >= len(s) {
		return i
	}
	switch s[i] {
	case '[':
		return skipCSIParams(s, i+1)
	case ']', 'P', '_', '^', 'X': // OSC, DCS, APC, PM, SOS: to BEL or ST, at most 4 KB
		for j := i + 1; j < len(s) && j < i+4096; j++ {
			if s[j] == 0x07 {
				return j + 1
			}
			if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
				return j + 2
			}
		}
		return len(s)
	}
	for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f { // intermediates (ESC ( B: a charset)
		i++
	}
	if i < len(s) && s[i] >= 0x30 && s[i] < 0x7f {
		return i + 1 // the final character
	}
	return i
}

// skipCSIParams: parameter and intermediate bytes, then one final byte (0x40-0x7e)
func skipCSIParams(s string, i int) int {
	for i < len(s) && s[i] >= 0x20 && s[i] <= 0x3f {
		i++
	}
	for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
		i++
	}
	if i < len(s) && s[i] >= 0x40 && s[i] <= 0x7e {
		i++
	}
	return i
}

// ---- redaction ---------------------------------------------------------------------------------

const maskPrefix = "[masked:"

func maskTok(kind string) string { return maskPrefix + kind + "]" }

type maskRule struct {
	kind string
	re   *regexp.Regexp
	// group: the submatch that is masked (0: the whole match)
	group int
}

var (
	rePEM    = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]{1,40}-----[\s\S]*?(-----END [A-Z0-9 ]{1,40}-----|$)`)
	reScheme = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]{0,31}://`)
	// the base rules, in this order (after PEM blocks and URL credentials)
	maskRules = []maskRule{
		// a Go DSN: user:pass@tcp(host:port)/db
		{"userinfo", regexp.MustCompile(`([A-Za-z0-9_.-]{1,64}:[^\s@/]{1,256})@(?:tcp|unix|udp)\(`), 1},
		{"jwt", regexp.MustCompile(`eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}`), 0},
		{"auth", regexp.MustCompile(`(?i)\b(?:proxy-)?authorization\\?["']?\s*[:=]\s*\\?["']?([^\r\n"'\\]+)`), 1},
		{"auth", regexp.MustCompile(`(?i)\bbearer\s+([A-Za-z0-9._~+/=-]{8,})`), 1},
		{"cookie", regexp.MustCompile(`(?i)\b(?:set-)?cookie\\?["']?\s*[:=]\s*\\?["']?([^\r\n"'\\]+)`), 1},
		{"aws", regexp.MustCompile(`\b(AKIA[0-9A-Z]{16})\b`), 1},
		// password hashes and token prefixes, by their shape wherever they stand (a cell, a
		// composite row, an array: review P4-S4)
		{"hash", regexp.MustCompile(`\$2[abxy]?\$[0-9]{2}\$[./A-Za-z0-9]{53}`), 0},
		{"hash", regexp.MustCompile(`\$argon2(?:id|i|d)\$(?:v=[0-9]+\$)?[a-z]=[0-9]+(?:,[a-z]=[0-9]+)*\$[A-Za-z0-9+/=]+(?:\$[A-Za-z0-9+/=]+)?`), 0},
		{"hash", regexp.MustCompile(`\b(?:pbkdf2_sha\d+|scrypt)\$[^\s,)"'}]+`), 0},
		{"hash", regexp.MustCompile(`\$(?:5|6)\$[./A-Za-z0-9]{1,16}\$[./A-Za-z0-9]{43,86}`), 0},
		{"token", regexp.MustCompile(`\b(?:sk|pk|rk)_(?:live|test)_[A-Za-z0-9]{8,}`), 0},
		{"token", regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`), 0},
		{"token", regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}`), 0},
		{"token", regexp.MustCompile(`\bxox[abpsr]-[A-Za-z0-9-]{10,}`), 0},
		{"token", regexp.MustCompile(`\bsk-(?:ant-|proj-)?[A-Za-z0-9_-]{20,}`), 0},
		// a command line flag: --password x, -token=x
		{"secret", regexp.MustCompile(`(?i)(?:^|\s)--?(?:password|passwd|pass|token|secret|api[-_]?key)(?:=|\s+)([^\s"']+)`), 1},
		// key = value, key: value, "key": "value", 'key': 'value', "key"=>"value", {\"key\":\"value\"},
		// numbers too
		{"secret", regexp.MustCompile(`(?i)\\?["']?[A-Za-z0-9_.-]{0,64}(?:key|secret|token|passw(?:or)?d|pwd)[A-Za-z0-9_.-]{0,64}\\?["']?\s*(?:=>|[=:])\s*(\\?"(?:[^"\\\n]|\\[^"])*\\?"|'[^'\n]*'|[^\s,;&"'\[\]{}()]+)`), 1},
	}
)

// maskUserinfo: scheme://user:pass@host with the user possibly empty (redis://:pass@) and the
// password running to the LAST @ before the host (URL parsers split there): p@ss, pa/ss, it's
func maskUserinfo(s string, n int) (string, int) {
	idx := reScheme.FindAllStringIndex(s, -1)
	if idx == nil {
		return s, n
	}
	var b strings.Builder
	last := 0
	for _, m := range idx {
		st := m[1]
		if st < last {
			continue
		}
		end := st
		for end < len(s) && !strings.ContainsRune(" \t\r\n\"<>", rune(s[end])) {
			end++
		}
		seg := s[st:end]
		at := strings.LastIndexByte(seg, '@')
		if at <= 0 {
			continue
		}
		ui := seg[:at]
		colon := strings.IndexByte(ui, ':')
		if colon < 0 || strings.ContainsRune(ui[:colon], '/') || strings.HasPrefix(ui, maskPrefix) {
			continue
		}
		b.WriteString(s[last:st])
		b.WriteString(maskTok("userinfo"))
		last = st + at
		n++
	}
	b.WriteString(s[last:])
	return b.String(), n
}

// Redactor: the base rules plus redact.extra of mcp.conf
type Redactor struct {
	extra *regexp.Regexp
}

// Mask: s with every secret shape replaced by [masked:<kind>]; n: how many
func (rd *Redactor) Mask(s string) (string, int) {
	n := 0
	if strings.Contains(s, "-----BEGIN ") {
		s = rePEM.ReplaceAllStringFunc(s, func(string) string { n++; return maskTok("pem") })
	}
	s, n = maskUserinfo(s, n)
	for _, r := range maskRules {
		s, n = applyRule(s, r, n)
	}
	if rd != nil && rd.extra != nil {
		s, n = applyRule(s, maskRule{"extra", rd.extra, 0}, n)
	}
	return s, n
}

func applyRule(s string, r maskRule, n int) (string, int) {
	idx := r.re.FindAllStringSubmatchIndex(s, -1)
	if len(idx) == 0 {
		return s, n
	}
	var b strings.Builder
	last := 0
	for _, m := range idx {
		a, e := m[2*r.group], m[2*r.group+1]
		if a < 0 || a < last {
			continue
		}
		if strings.HasPrefix(s[a:e], maskPrefix) || insideMask(s, a) {
			continue
		}
		b.WriteString(s[last:a])
		b.WriteString(maskTok(r.kind))
		last = e
		n++
	}
	b.WriteString(s[last:])
	return b.String(), n
}

// insideMask: position i is inside a [masked:...] token already
func insideMask(s string, i int) bool {
	j := strings.LastIndex(s[:i], maskPrefix)
	if j < 0 {
		return false
	}
	return !strings.Contains(s[j:i], "]")
}

// cut: s at most max runes; a cut never leaves part of a [masked:...] token. ok: it was cut.
func cut(s string, max int) (string, bool) {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s, false
	}
	i, k := 0, 0
	for i < len(s) && k < max {
		_, n := utf8.DecodeRuneInString(s[i:])
		i += n
		k++
	}
	// a token that starts before the cut and ends after it goes whole
	for j := 0; ; {
		a := strings.Index(s[j:], maskPrefix)
		if a < 0 || j+a >= i {
			break
		}
		a += j
		e := strings.IndexByte(s[a:], ']')
		if e < 0 || a+e+1 > i {
			i = a
			break
		}
		j = a + e + 1
	}
	return s[:i] + "\u2026", true
}

// clean: sanitise then mask (the first two steps for one class-3 string)
func (rd *Redactor) clean(s string) (string, int) {
	return rd.Mask(sanitize(s))
}
