package dash

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MinTando: the oldest tando CLI tando-dash works with. The real gate is the `snapshot`
// command (probed with `tando help snapshot`); bump this to the release that ships it.
const MinTando = "0.2.2"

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
