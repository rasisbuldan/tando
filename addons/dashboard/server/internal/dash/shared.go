package dash

import (
	"context"

	"tando-dash/internal/tcli"
)

// shared.go: what moved to internal/tcli (shared with tando-mcp), under the names the dashboard
// has always used. The move is mechanical: behaviour, messages and limits are unchanged.

type (
	Req        = tcli.Req
	Result     = tcli.Result
	Runner     = tcli.Runner
	FuncRunner = tcli.FuncRunner
	CLIError   = tcli.CLIError
	Limiter    = tcli.Limiter
	Streamer   = tcli.Streamer
)

var (
	ErrBusy   = tcli.ErrBusy
	ErrNoSlot = tcli.ErrNoSlot

	NewLimiter = tcli.NewLimiter
	FindTando  = tcli.FindTando
	FileStamp  = tcli.FileStamp

	ValidApp     = tcli.ValidApp
	ValidHost    = tcli.ValidHost
	ValidRange   = tcli.ValidRange
	ValidSince   = tcli.ValidSince
	ValidLevel   = tcli.ValidLevel
	ValidWorker  = tcli.ValidWorker
	ValidRelease = tcli.ValidRelease
	ValidEnvKey  = tcli.ValidEnvKey
	ValidGrep    = tcli.ValidGrep
	ValidCount   = tcli.ValidCount
)

const (
	MaxLine     = tcli.MaxLine
	MaxLogLines = tcli.MaxLogLines
	stderrKeep  = tcli.StderrKeep
)

func firstLine(s string) string         { return tcli.FirstLine(s) }
func firstLines(s string, n int) string { return tcli.FirstLines(s, n) }

// ExecRunner: the shared runner with the dashboard's allowlist (allow.go) and this process's
// environment
type ExecRunner struct {
	Path   func() string
	Env    []string // added to the environment
	MaxOut int      // stdout bytes kept; more kills the child
	Lim    *Limiter
}

func (x *ExecRunner) shared() *tcli.ExecRunner {
	return &tcli.ExecRunner{Path: x.Path, Env: x.Env, MaxOut: x.MaxOut, Lim: x.Lim,
		Allow: func(argv []string) error { _, err := Allowed(argv); return err }}
}

func (x *ExecRunner) Run(ctx context.Context, r Req) (Result, error) { return x.shared().Run(ctx, r) }

func (x *ExecRunner) Stream(ctx context.Context, r Req, line func([]byte)) (Result, error) {
	return x.shared().Stream(ctx, r, line)
}
