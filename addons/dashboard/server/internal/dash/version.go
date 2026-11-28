package dash

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// MinTando: the oldest tando CLI tando-dash works with. The real gate is the `snapshot`
// command (probed with `tando help snapshot`); bump this to the release that ships it.
const MinTando = "0.2.2"

// DashVersion: this tando-dash's version (main sets it from its -X main.version)
var DashVersion = "dev"

// lastCLI: the version of the tando CLI that the last good Guard check found
var lastCLI atomic.Value

// unknownCmd: a CLI "unknown command" as an API error. The side that is behind is told to update:
// the CLI when it is the older one, the dashboard when the CLI is newer (a dropped or renamed
// verb), and a rebuild when both are the same X.Y.Z from different commits.
func unknownCmd(msg string) *apiError {
	cli, _ := lastCLI.Load().(string)
	if _, ok := parseVer(DashVersion); ok && cli != "" && cli != DashVersion {
		switch {
		case older(DashVersion, cli):
			return &apiError{Status: 503, Code: "update_dashboard", Msg: "update the dashboard: it is " + DashVersion +
				", tando is " + cli + " (tando addon install dashboard): " + msg}
		case !older(cli, DashVersion):
			return &apiError{Status: 503, Code: "update_dashboard", Msg: "the dashboard (" + DashVersion + ") and tando (" + cli +
				") are different builds: run ./install.sh in the tando checkout: " + msg}
		}
	}
	return &apiError{Status: 503, Code: "update_tando", Msg: "update tando: " + msg}
}

// Guard: refuses the tando CLI when it is older than Min or has no `snapshot` (review S6), and
// checks again when the file changes on disk (an upgrade underneath tando-dash).
type Guard struct {
	Min   string
	Run   func(ctx context.Context, argv []string) (Result, error)
	Stamp func() string // what identifies the CLI on disk now (size, mtime, inode)

	mu      sync.Mutex
	checked bool
	stamp   string
	err     error
	version string
}

// Check: nil when the CLI is fine; cheap (one stat) while the CLI does not change
func (g *Guard) Check(ctx context.Context) error {
	st := g.Stamp()
	g.mu.Lock()
	if g.checked && st == g.stamp {
		err := g.err
		g.mu.Unlock()
		return err
	}
	g.mu.Unlock()
	v, err := g.probe(ctx)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrBusy) {
		return err
	}
	g.mu.Lock()
	g.checked, g.stamp, g.err, g.version = true, st, err, v
	g.mu.Unlock()
	if err == nil {
		lastCLI.Store(v)
	}
	return err
}

// Version: what the last check found
func (g *Guard) Version() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.version
}

// versionProbe: how long `tando --version` gets. The CLI prints its own version first and then,
// with one server registered (or a tando.conf here), asks that server over ssh; the first line is
// all the guard needs, so a slow or dead server must not fail the start-up.
var versionProbe = 8 * time.Second

func (g *Guard) probe(ctx context.Context) (string, error) {
	vctx, cancel := context.WithTimeout(ctx, versionProbe)
	res, err := g.Run(vctx, []string{"--version"})
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if !strings.HasPrefix(strings.TrimSpace(string(res.Stdout)), "tando ") {
			return "", fmt.Errorf("update tando: `tando --version` failed (%v)", err)
		}
		// (its first line came: the ssh after it was the part that did not finish)
	}
	v := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(firstLine(string(res.Stdout))), "tando "))
	if f := strings.Fields(v); len(f) > 0 {
		v = f[0]
	}
	if _, ok := parseVer(v); !ok {
		return "", fmt.Errorf("update tando: cannot read the version of this tando (%q); tando-dash needs %s or later", firstLine(string(res.Stdout)), g.Min)
	}
	if older(v, g.Min) {
		return v, fmt.Errorf("update tando: this tando is %s, tando-dash needs %s or later (tando update)", v, g.Min)
	}
	if _, err := g.Run(ctx, []string{"help", "snapshot"}); err != nil {
		if ctx.Err() != nil {
			return v, ctx.Err()
		}
		return v, fmt.Errorf("update tando: tando %s has no `snapshot` command, which tando-dash reads everything with (tando update)", v)
	}
	return v, nil
}

func parseVer(s string) ([3]int, bool) {
	var out [3]int
	s, _, _ = strings.Cut(s, "+") // 0.2.2+abc1234-dirty: a git build; the version is X.Y.Z
	s, _, _ = strings.Cut(s, "-")
	p := strings.Split(s, ".")
	if len(p) != 3 {
		return out, false
	}
	for i, x := range p {
		n, err := strconv.Atoi(x)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// OlderVersion: a and b are both X.Y.Z (a +<sha> ignored) and a is the older
func OlderVersion(a, b string) bool {
	_, okA := parseVer(a)
	_, okB := parseVer(b)
	return okA && okB && older(a, b)
}

func older(a, b string) bool {
	x, _ := parseVer(a)
	y, _ := parseVer(b)
	for i := 0; i < 3; i++ {
		if x[i] != y[i] {
			return x[i] < y[i]
		}
	}
	return false
}

// FileStamp: size, mtime and inode of path ("" when it is gone)
func FileStamp(path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	ino := uint64(0)
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		ino = uint64(st.Ino)
	}
	return fmt.Sprintf("%d-%d-%d", fi.Size(), fi.ModTime().UnixNano(), ino)
}

// FindTando: the tando CLI to run, like the menu bar finds it: --tando, TANDO_DASH_TANDO, the
// menu bar's setting (menubar.conf tando=), PATH, then the usual install places
func FindTando(flag, cfgDir string) string {
	for _, p := range []string{flag, os.Getenv("TANDO_DASH_TANDO"), menubarTando(cfgDir)} {
		if p != "" {
			return p
		}
	}
	if p, err := exec.LookPath("tando"); err == nil {
		if a, err := filepath.Abs(p); err == nil {
			return a
		}
	}
	home, _ := os.UserHomeDir()
	for _, p := range []string{filepath.Join(home, ".local/bin/tando"), "/usr/local/bin/tando", "/opt/homebrew/bin/tando"} {
		if fi, err := os.Stat(p); err == nil && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

func menubarTando(cfgDir string) string {
	f, err := os.Open(filepath.Join(cfgDir, "menubar.conf"))
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "tando="); ok && filepath.IsAbs(v) {
			return v
		}
	}
	return ""
}
