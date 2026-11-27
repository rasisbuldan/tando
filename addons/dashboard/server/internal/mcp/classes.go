package mcp

import (
	"regexp"
	"strings"
	"time"

	"tando-dash/internal/tcli"
)

// The three string classes of the MCP spec (5.1, D13). Every string a result carries has one of
// these Go types; a plain `string` in an output type fails TestStringClasses.
//
//  1. Const: built only from our constants and class-2 values (summary, hints, next, message).
//  2. A value checked against a closed grammar before it is emitted: the types below. A value that
//     fails its grammar is dropped and counted (dropped_fields).
//  3. Untrusted: anything else (log text, samples, branch names, details...), only under a key
//     that begins "untrusted_"; it is sanitised, masked and cut before it leaves (see finish).

// Const: class 1
type Const string

// Untrusted: class 3
type Untrusted string

// class 2
type (
	Host     string // tando's host name rule
	App      string // tando's app name rule
	Release  string // a release id
	Stamp    string // ISO 8601 UTC, whole seconds
	Hex      string // lowercase hex of a fixed length (a commit: 40, an error group: 8)
	Enum     string // one value of a closed list (state, state_reason, kind, result, level...)
	Name     string // tando's job, worker, check and notifier names
	Link     string // an http(s) URL whose host passes the domain rule
	ConfVal  string // a value taken from mcp.conf (paths, branch, names in valid[] and candidates[])
	Version  string // X.Y.Z with an optional +build
	Zone     string // a time zone name (Etc/UTC)
	Cursor   string // our own paging token (base64url)
	OpID     string // an operation id (hex)
	Finger   string // an error fingerprint: 8 hex, h:<hex>, d:<release>, a:<app>:<check>
	ExtName  string // a PostgreSQL extension name
	BackupID string // a backup id
	Src      string // a log line's source: app, journald, systemd, act, venv, pre, job:<name>, worker:<name>
)

// Drops counts what failed its grammar (dropped_fields) during one call
type Drops struct{ N int }

func (d *Drops) drop() {
	if d != nil {
		d.N++
	}
}

var (
	reRelease  = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}(-[0-9]{1,2})?$`)
	reName     = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,31}$`) // 32 at most (review S11)
	reDomain   = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(:[0-9]{1,5})?$`)
	reVersion  = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,6}(\+[0-9A-Za-z.-]{1,40})?$`)
	reZone     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]{0,31}(/[A-Za-z0-9_+-]{1,31}){0,2}$`)
	reBackupID = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}(-[a-z0-9-]{1,40})?$`)
	reExt      = regexp.MustCompile(`^[a-z0-9_-]{1,63}$`)
	reHexAny   = regexp.MustCompile(`^[0-9a-f]+$`)
	reCursor   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,512}$`)
	reFingerH  = regexp.MustCompile(`^h:[0-9a-f]{12}$`)
	reFinger8  = regexp.MustCompile(`^[0-9a-f]{8}$`)
)

func mkHost(s string, d *Drops) Host {
	if s == "" {
		return ""
	}
	if !tcli.ValidHost(s) {
		d.drop()
		return ""
	}
	return Host(s)
}

func mkApp(s string, d *Drops) App {
	if s == "" {
		return ""
	}
	if !tcli.ValidApp(s) {
		d.drop()
		return ""
	}
	return App(s)
}

func mkRelease(s string, d *Drops) Release {
	if s == "" || s == "-" {
		return ""
	}
	if !reRelease.MatchString(s) {
		d.drop()
		return ""
	}
	return Release(s)
}

// mkStamp: an epoch (seconds) as ISO 8601 UTC; 0 or negative: none
func mkStamp(epoch int64) Stamp {
	if epoch <= 0 {
		return ""
	}
	return Stamp(time.Unix(epoch, 0).UTC().Format("2006-01-02T15:04:05Z"))
}

func mkHex(s string, n int, d *Drops) Hex {
	if s == "" {
		return ""
	}
	if len(s) != n || !reHexAny.MatchString(s) {
		d.drop()
		return ""
	}
	return Hex(s)
}

func mkEnum(s string, d *Drops, allowed ...string) Enum {
	if s == "" {
		return ""
	}
	for _, a := range allowed {
		if s == a {
			return Enum(s)
		}
	}
	d.drop()
	return ""
}

func mkName(s string, d *Drops) Name {
	if s == "" {
		return ""
	}
	if !reName.MatchString(s) {
		d.drop()
		return ""
	}
	return Name(s)
}

// mkLink: http(s)://<domain rule>[:port]/<path of safe characters>
func mkLink(s string, d *Drops) Link {
	if s == "" {
		return ""
	}
	rest, ok := strings.CutPrefix(s, "https://")
	if !ok {
		rest, ok = strings.CutPrefix(s, "http://")
	}
	if !ok || len(s) > 300 {
		d.drop()
		return ""
	}
	host, path, _ := strings.Cut(rest, "/")
	if !reDomain.MatchString(host) {
		d.drop()
		return ""
	}
	for _, c := range path {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-._~/", c)) {
			d.drop()
			return ""
		}
	}
	return Link(s)
}

func mkVersion(s string, d *Drops) Version {
	if s == "" {
		return ""
	}
	if !reVersion.MatchString(s) {
		d.drop()
		return ""
	}
	return Version(s)
}

func mkZone(s string, d *Drops) Zone {
	if s == "" {
		return ""
	}
	if !reZone.MatchString(s) {
		d.drop()
		return ""
	}
	return Zone(s)
}

func mkBackupID(s string, d *Drops) BackupID {
	if s == "" {
		return ""
	}
	if !reBackupID.MatchString(s) {
		d.drop()
		return ""
	}
	return BackupID(s)
}

func mkExt(s string, d *Drops) ExtName {
	if !reExt.MatchString(s) {
		d.drop()
		return ""
	}
	return ExtName(s)
}

var reSrc = regexp.MustCompile(`^(app|journald|systemd|act|venv|pre|release|(job|worker):[a-z][a-z0-9-]{0,31})$`)

func mkSrc(s string, d *Drops) Src {
	if !reSrc.MatchString(s) {
		d.drop()
		return ""
	}
	return Src(s)
}

// validFinger: the four fingerprint forms of errors_list (5.2)
func validFinger(s string) bool {
	switch {
	case reFinger8.MatchString(s), reFingerH.MatchString(s):
		return true
	case strings.HasPrefix(s, "d:"):
		return reRelease.MatchString(s[2:])
	case strings.HasPrefix(s, "a:"):
		a, c, ok := strings.Cut(s[2:], ":")
		return ok && tcli.ValidApp(a) && reName.MatchString(c)
	}
	return false
}

// the closed lists
var (
	enumState       = []string{"running", "static", "down", "stopped", "failed", "deploying", "not_deployed", "activating", "deactivating", "reloading", "starting", "unknown"}
	enumStateReason = []string{"running", "static", "deploying", "stopped", "down", "failed", "not_deployed", "activating", "deactivating", "reloading", "starting", "unknown"}
	enumResult      = []string{"verified", "ok", "superseded", "failed", "rolledback", "bad", "unknown", "running", "deploying", "pending"}
	enumKind        = []string{"deploy", "rollback", "preview", "restore", "adopt"}
	enumAlertState  = []string{"firing", "pending", "ok", "resolved", "silenced"}
	enumAlertEvent  = []string{"fire", "resolve", "silence", "unsilence", "test", "pending", "repeat", "notify"}
	enumCheckState  = []string{"ok", "warn", "fail", "skip", "info"}
	enumJobState    = []string{"on", "paused", "off", "running"}
	enumJobResult   = []string{"success", "failed", "running", "timeout", "killed", "skipped"}
	enumLevel       = []string{"emerg", "alert", "crit", "err", "warning", "notice", "info", "debug"}
	enumBackupKind  = []string{"daily", "weekly", "monthly", "manual", "pre-release", "pre-restore", "pre-destroy", "hourly"}
	enumWhere       = []string{"local", "both", "offsite", "local+pending", "local+uploading", "local+failed"}
	enumDrill       = []string{"ok", "failed", "passed", "warn"}
	enumErrKind     = []string{"node", "python", "go", "line", "java", "ruby", "php", "rust"}
	enumGroupState  = []string{"new", "ongoing", "quiet"}
	enumErrorsKind  = []string{"alert", "exception", "http_5xx", "deploy_failed"}
	enumMigrated    = []string{"yes", "no"}
)

// stateWord: the CLI's state ("not deployed" with a space) as an enum value
func stateWord(s string, d *Drops) Enum {
	return mkEnum(strings.ReplaceAll(s, " ", "_"), d, enumState...)
}
