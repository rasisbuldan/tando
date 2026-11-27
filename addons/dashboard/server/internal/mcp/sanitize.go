package mcp

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Sanitising (spec 7.5) and redaction (7.4) of class-3 strings. Order, for every tool: sanitise,
// mask, fold duplicates, then cut. Masks run on the full string as read; a cut never leaves part
// of a masked span.

// sanitize strips ANSI sequences (ESC and the 8-bit CSI, 0x9b, also as a lone byte), C0 and C1
// controls except newline and tab, DEL, bidi overrides and isolates, zero-width characters; invalid
// UTF-8 becomes U+FFFD.
func sanitize(s string) string {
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

func dropRune(r rune) bool {
	switch {
	case r < 0x20:
		return r != '\n' && r != '\t'
	case r == 0x7f, r >= 0x80 && r <= 0x9f:
		return true
	case r == 0x200b, r == 0x200c, r == 0x200d, r == 0x200e, r == 0x200f, r == 0x2060, r == 0xfeff, r == 0x061c:
		return true
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
		return true
	}
	return false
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
	rePEM = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]{1,40}-----[\s\S]*?(-----END [A-Z0-9 ]{1,40}-----|$)`)
	// the base rules, in this order
	maskRules = []maskRule{
		{"userinfo", regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]{0,31}://([^/\s:@"'<>]{1,256}:[^/\s@"'<>]{1,256})@`), 1},
		{"jwt", regexp.MustCompile(`eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}`), 0},
		{"auth", regexp.MustCompile(`(?i)\b(?:proxy-)?authorization["']?\s*[:=]\s*["']?([^\r\n"']+)`), 1},
		{"cookie", regexp.MustCompile(`(?i)\b(?:set-)?cookie["']?\s*[:=]\s*["']?([^\r\n"']+)`), 1},
		{"secret", regexp.MustCompile(`(?i)"[^"\n]{0,64}(?:key|secret|token|passw(?:or)?d|pwd)[^"\n]{0,64}"\s*:\s*"((?:[^"\\\n]|\\.)+)"`), 1},
		{"secret", regexp.MustCompile(`(?i)\b[A-Za-z0-9_.-]{0,64}(?:key|secret|token|passw(?:or)?d|pwd)[A-Za-z0-9_.-]{0,64}\s*[=:]\s*("[^"\n]+"|'[^'\n]+'|[^\s,;&"'\[][^\s,;&"']*)`), 1},
	}
)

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
