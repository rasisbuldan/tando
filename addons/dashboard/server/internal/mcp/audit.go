package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The local audit log (spec 7.6): ~/.config/tando/mcp-audit.log, 0600, append, one JSON object per
// line, rotated at 10 MB (3 kept). It holds the grant-set digest at every start and change, and
// per call: time, client name (self-reported), tool, host, app, argument digest, result code,
// bytes returned, masks, and the raw stderr of a failed child (it never reaches the model).

const (
	auditMax  = 10 << 20
	auditKeep = 3
)

// Audit: the log file
type Audit struct {
	Path string
	Now  func() time.Time
	mu   sync.Mutex
}

// Rec: one line
type Rec struct {
	T       string `json:"t"`
	Event   string `json:"event"` // start, grants, call, child
	Pid     int    `json:"pid,omitempty"`
	Version string `json:"version,omitempty"`
	Digest  string `json:"digest,omitempty"`
	Client  string `json:"client,omitempty"`
	Tool    string `json:"tool,omitempty"`
	Host    string `json:"host,omitempty"`
	App     string `json:"app,omitempty"`
	ArgsSHA string `json:"args_sha,omitempty"`
	Code    string `json:"code,omitempty"`
	Bytes   int    `json:"bytes,omitempty"`
	Masked  int    `json:"masked,omitempty"`
	Ms      int64  `json:"ms,omitempty"`
	Argv    string `json:"argv,omitempty"`
	Stderr  string `json:"stderr,omitempty"`
	Note    string `json:"note,omitempty"`
	SQL     string `json:"sql,omitempty"` // db_query's statement (7.6)
}

// Write: append r (errors are reported on stderr, never to the client)
func (a *Audit) Write(r Rec) {
	if a == nil || a.Path == "" {
		return
	}
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	r.T = now().UTC().Format(time.RFC3339)
	if len(r.SQL) > 16<<10 {
		r.SQL = r.SQL[:16<<10]
	}
	if len(r.Stderr) > 4096 {
		r.Stderr = r.Stderr[:4096]
	}
	b, _ := json.Marshal(r)
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(a.Path), 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "tando-mcp: audit log: "+err.Error())
		return
	}
	if fi, err := os.Stat(a.Path); err == nil && fi.Size()+int64(len(b)) > auditMax {
		for i := auditKeep - 1; i >= 1; i-- {
			_ = os.Rename(fmt.Sprintf("%s.%d", a.Path, i), fmt.Sprintf("%s.%d", a.Path, i+1))
		}
		_ = os.Rename(a.Path, a.Path+".1")
	}
	f, err := os.OpenFile(a.Path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tando-mcp: audit log: "+err.Error())
		return
	}
	_ = f.Chmod(0o600)
	_, _ = f.Write(append(b, '\n'))
	_ = f.Close()
}

// argsDigest: a short digest of the call's arguments (the arguments themselves are not logged)
func argsDigest(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:6])
}

// Tail: the last n lines of the log (tando mcp audit)
func (a *Audit) Tail(n int) ([]string, error) {
	b, err := os.ReadFile(a.Path)
	if err != nil {
		return nil, err
	}
	ls := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(ls) > n {
		ls = ls[len(ls)-n:]
	}
	return ls, nil
}
