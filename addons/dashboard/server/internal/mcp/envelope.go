package mcp

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
)

// Envelope: every tool's result (spec 5.1); keys that would be null are omitted
type Envelope struct {
	OK         bool     `json:"ok"`
	Host       Host     `json:"host,omitempty"`
	App        App      `json:"app,omitempty"`
	Preview    bool     `json:"preview,omitempty"`
	AsOf       Stamp    `json:"as_of"`
	Summary    Const    `json:"summary"`
	Data       any      `json:"data,omitempty"`
	Error      *ErrBody `json:"error,omitempty"`
	Truncated  bool     `json:"truncated"`
	NextCursor Cursor   `json:"next_cursor,omitempty"`
	Hints      []Const  `json:"hints"`
	Untrusted  bool     `json:"untrusted"`
	Source     Const    `json:"source,omitempty"`
	Skew       *Skew    `json:"skew,omitempty"`
	Dropped    int      `json:"dropped_fields,omitempty"`
	Masked     int      `json:"masked,omitempty"`
}

// Skew: the server's agent and this client differ
type Skew struct {
	ServerVersion Version `json:"server_version,omitempty"`
	ClientVersion Version `json:"client_version,omitempty"`
	ClockSkewS    int64   `json:"clock_skew_s"`
}

// ErrBody: error {code, message, retryable, next, untrusted_detail?} plus the code's own fields
type ErrBody struct {
	Code            Enum      `json:"code"`
	Message         Const     `json:"message"`
	Retryable       bool      `json:"retryable"`
	Next            Const     `json:"next"`
	UntrustedDetail Untrusted `json:"untrusted_detail,omitempty"`
	Valid           []ConfVal `json:"valid,omitempty"`
	Candidates      []ConfVal `json:"candidates,omitempty"`
	Reason          Enum      `json:"reason,omitempty"`
	RetryAfterS     int       `json:"retry_after_s,omitempty"`
	DataSince       Stamp     `json:"data_since,omitempty"`
	Extension       ExtName   `json:"extension,omitempty"`
	LiftsAt         Stamp     `json:"lifts_at,omitempty"`
}

// the error codes (5.1)
const (
	ecNotConfigured   = "not_configured"
	ecNotEnabled      = "not_enabled"
	ecUnknownHost     = "unknown_host"
	ecUnknownApp      = "unknown_app"
	ecAmbiguous       = "ambiguous_target"
	ecInvalidArg      = "invalid_arg"
	ecNotFound        = "not_found"
	ecUnreachable     = "host_unreachable"
	ecVersionSkew     = "version_skew"
	ecBusy            = "busy"
	ecRateLimited     = "rate_limited"
	ecBeyondRetention = "window_beyond_retention"
	ecTimeoutPartial  = "timeout_partial"
	ecNoRequestsLog   = "no_requests_log"
	ecNoDatabase      = "no_database"
	ecOperationLost   = "operation_lost"
	ecInternal        = "internal"
)

var errorCodes = []string{ecNotConfigured, ecNotEnabled, ecUnknownHost, ecUnknownApp, ecAmbiguous, ecInvalidArg,
	ecNotFound, ecUnreachable, ecVersionSkew, ecBusy, ecRateLimited, "locked", "confirm_required", "confirm_invalid",
	"approval_timeout", ecBeyondRetention, ecTimeoutPartial, "deploy_folder", "not_on_host", "build_files_missing",
	"nothing_to_roll_back", ecNoRequestsLog, ecNoDatabase, "read_only", "scope", "statement_timeout", "syntax",
	"extension_not_allowed", "host_not_hardened", "sql", ecOperationLost, "too_late_to_cancel", ecInternal}

func newErr(code string, msg, next Const, retry bool) *ErrBody {
	return &ErrBody{Code: Enum(code), Message: msg, Next: next, Retryable: retry}
}

// trimmer: data whose list can lose items to fit the byte budget (the oldest or last first)
type trimmer interface {
	trim() bool     // drop one item; false when nothing is left to drop
	cutNote() Const // "12 of 50 lines shown"
}

// cursorer: data whose next_cursor follows what is shown (recomputed after a trim)
type cursorer interface {
	cursor() Cursor
}

// ---- finishing a result: class-3 strings, then the budget ----------------------------------------

// defaultCut: the longest a class-3 string may be unless its field says (tag cut:"N")
const defaultCut = 2000

// cleanUntrusted: every Untrusted string in v (a pointer) is sanitised, masked and cut; returns
// whether any is non-empty and how many masks were made
func cleanUntrusted(v reflect.Value, rd *Redactor, maxCut int, done map[string]bool) (any bool, masked int) {
	var walk func(v reflect.Value, cutAt int)
	walk = func(v reflect.Value, cutAt int) {
		switch v.Kind() {
		case reflect.Pointer, reflect.Interface:
			if v.IsNil() {
				return
			}
			if e := v.Elem(); e.Kind() == reflect.Float64 || e.Kind() == reflect.Float32 {
				if f := e.Float(); (math.IsInf(f, 0) || math.IsNaN(f)) && v.CanSet() {
					v.Set(reflect.Zero(v.Type())) // a number that is not finite is left out (review S8)
				}
				return
			}
			walk(v.Elem(), cutAt)
		case reflect.Float64, reflect.Float32:
			if f := v.Float(); (math.IsInf(f, 0) || math.IsNaN(f)) && v.CanSet() {
				v.SetFloat(0)
			}
		case reflect.Struct:
			t := v.Type()
			for i := 0; i < v.NumField(); i++ {
				if !t.Field(i).IsExported() {
					continue
				}
				c := cutAt
				if s := t.Field(i).Tag.Get("cut"); s != "" {
					c = atoiDef(s, cutAt)
				}
				walk(v.Field(i), c)
			}
		case reflect.Slice, reflect.Array:
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i), cutAt)
			}
		case reflect.Map:
			for _, k := range v.MapKeys() {
				e := v.MapIndex(k)
				if e.Kind() == reflect.Pointer {
					walk(e, cutAt)
				}
			}
		case reflect.String:
			if v.Type() != reflect.TypeOf(Untrusted("")) || v.Len() == 0 {
				return
			}
			s, n := v.String(), 0
			if !done[s] { // (a log line was masked with its neighbours already: only cut)
				s, n = rd.clean(s)
			}
			s, _ = cut(s, cutAt)
			masked += n
			any = true
			if v.CanSet() {
				v.SetString(s)
			}
		}
	}
	walk(v, maxCut)
	return
}

func atoiDef(s string, d int) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return d
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// fit: the envelope serialised within budget bytes: the data's trimmer drops items until it fits;
// then the data goes. Overflow is never an error: truncated is set and summary says what was cut.
func fit(env *Envelope, budget int) []byte {
	b, err := json.Marshal(env)
	if err != nil { // never an empty answer that says it is fine (review S8)
		env.OK, env.Data, env.NextCursor, env.Truncated = false, nil, "", false
		env.Error = newErr(ecInternal, "the result could not be encoded", "a person runs `tando mcp audit -n 5`", false)
		env.Summary = env.Error.Message
		b, _ = json.Marshal(env)
	}
	if len(b) <= budget {
		return b
	}
	tr, ok := env.Data.(trimmer)
	base := env.Summary
	per := 0 // bytes one item takes, measured on the way (once the summary's note is there)
	prev := env.Summary
	for ok && len(b) > budget {
		steps := 1
		if per > 0 {
			steps = (len(b)-budget)/(2*per) + 1 // half the estimate: never far past the budget

		}
		dropped := 0
		for dropped < steps && tr.trim() {
			dropped++
		}
		if dropped == 0 {
			break
		}
		env.Truncated = true
		env.Summary = withCut(base, tr.cutNote())
		nb, _ := json.Marshal(env)
		if d := ((len(b) - len(prev)) - (len(nb) - len(env.Summary))) / dropped; d > 0 {
			per = d // (the summary's own change left out)
		}
		prev = env.Summary
		b = nb
	}
	if cu, ok := env.Data.(cursorer); ok && env.Truncated {
		env.NextCursor = cu.cursor()
		b, _ = json.Marshal(env)
	}
	if len(b) > budget {
		env.Data = nil
		env.Truncated = true
		env.NextCursor = ""
		env.Summary = withCut(base, "the data was over max_bytes and was left out; ask for less (n, fields, max_bytes)")
		b, _ = json.Marshal(env)
	}
	return b
}

func withCut(summary, note Const) Const {
	s := strings.TrimSuffix(string(summary), ".")
	return Const(s + " (cut to fit max_bytes: " + string(note) + ").")
}
