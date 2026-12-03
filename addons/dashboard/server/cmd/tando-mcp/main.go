// tando-mcp: the MCP server of tando (add-on: tando addon install mcp). An MCP client runs it as
// `tando mcp` ({"command": "tando", "args": ["mcp"]}); stdio JSON-RPC, tools only, every tool a
// tando CLI command from a fixed argv shape table, under the grants of ~/.config/tando/mcp.conf.
//
//	tando-mcp [--tando PATH] [--hosts a,b] [--apps host/app,...] [--read-only]   serve on stdio
//	tando-mcp check | init [--force] | grant <host>[/<app>] <grant>[,...] | audit [-n N]
//	tando-mcp approve | unlock <host>/<app>        (at a terminal)
package main

import (
	"flag"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"

	"tando-dash/internal/mcp"
	"tando-dash/internal/tcli"
)

var version = "dev" // -ldflags "-X main.version=..." (the tando client's version)

// testHome: "yes" only in a test build (-ldflags "-X main.testHome=yes"); see run
var testHome string

func main() { os.Exit(run()) }

func run() int {
	fs := flag.NewFlagSet("tando-mcp", flag.ContinueOnError)
	tandoFlag := fs.String("tando", "", "the tando CLI to run (default: as the menu bar finds it)")
	hosts := fs.String("hosts", "", "only these servers (they only narrow mcp.conf)")
	apps := fs.String("apps", "", "only these host/app pairs")
	ro := fs.Bool("read-only", false, "no write tool")
	showVer := fs.Bool("version", false, "print the version")
	force := fs.Bool("force", false, "init: write mcp.conf again")
	n := fs.Int("n", 20, "audit: lines")
	// flags, then the subcommand, then its own flags (tando mcp passes --tando first)
	if err := fs.Parse(os.Args[1:]); err != nil {
		return 2
	}
	sub := ""
	if fs.NArg() > 0 {
		sub = fs.Arg(0)
		if err := fs.Parse(fs.Args()[1:]); err != nil {
			return 2
		}
	}
	if *showVer {
		fmt.Println("tando-mcp " + version)
		return 0
	}
	// the user's own home directory (the password database), not $HOME: a client's config sets
	// the environment, and must not select another mcp.conf (review N2)
	home := ""
	u, err := user.Current()
	if err == nil {
		home = u.HomeDir
	}
	// a test build only (test/e2e-mcp.sh links testHome=yes): $HOME, so a suite never writes the
	// policy, audit log or approval sockets of the person who runs it. Release builds never set it.
	if testHome == "yes" && os.Getenv("HOME") != "" {
		home = os.Getenv("HOME")
	}
	if home == "" {
		fmt.Fprintln(os.Stderr, "tando-mcp: no home directory")
		return 1
	}
	// the policy is always under the user's default config directory; TANDO_CONFIG_DIR selects
	// hosts and keys only (spec section 4)
	policy := filepath.Join(home, ".config", "tando")
	cfg := os.Getenv("TANDO_CONFIG_DIR")
	if cfg == "" {
		cfg = policy
	}
	tando := tcli.FindTando(*tandoFlag, cfg)
	if tando != "" {
		if a, err := filepath.Abs(tando); err == nil {
			tando = a
		}
	}
	runner := &tcli.ExecRunner{Path: func() string { return tando }, MaxOut: 16 << 20,
		Lim: tcli.NewLimiter(12, 3, 48), Allow: mcp.AllowArgv,
		Environ: func() []string { return mcp.ChildEnv(os.Environ(), "TANDO_COLOR=never") }}
	adm := &mcp.Admin{PolicyDir: policy, CfgDir: cfg, Run: runner, Out: os.Stdout, In: os.Stdin, Tando: tando}
	switch sub {
	case "":
	case "check":
		return adm.Check()
	case "init":
		return adm.Init(*force)
	case "audit":
		if *n < 1 || *n > 10000 {
			fmt.Fprintln(os.Stderr, "tando-mcp audit: -n is 1 to 10000")
			return 2
		}
		return adm.AuditTail(*n)
	case "approve", "unlock":
		tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
		if err != nil {
			fmt.Fprintln(os.Stderr, "tando mcp "+sub+": needs a terminal (a person approves, not a program)")
			return 1
		}
		defer tty.Close()
		adm.In, adm.Out = tty, tty
		if sub == "approve" {
			if fs.NArg() != 0 {
				fmt.Fprintln(os.Stderr, "usage: tando mcp approve")
				return 2
			}
			return adm.Approve()
		}
		if fs.NArg() != 1 {
			fmt.Fprintln(os.Stderr, "usage: tando mcp unlock <host>/<app>")
			return 2
		}
		return adm.Unlock(fs.Arg(0))
	case "grant":
		rest := fs.Args()
		if len(rest) != 2 {
			fmt.Fprintln(os.Stderr, "usage: tando mcp grant <host> status | <host>/<app> <grant>[,<grant>...]")
			return 2
		}
		tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
		if err != nil {
			fmt.Fprintln(os.Stderr, "tando mcp grant: needs a terminal (a person grants, not a program)")
			return 1
		}
		defer tty.Close()
		adm.In, adm.Out = tty, tty
		return adm.Grant(rest[0], rest[1])
	default:
		fmt.Fprintln(os.Stderr, "tando-mcp: unknown subcommand "+strconv.Quote(sub)+" (check, init, grant, audit, approve, unlock; none: serve)")
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "tando-mcp: unexpected argument "+fs.Arg(0))
		return 2
	}
	nw, err := mcp.ParseNarrow(*hosts, *apps, *ro)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tando-mcp: "+err.Error())
		return 2
	}
	if tando == "" {
		fmt.Fprintln(os.Stderr, "tando-mcp: tando not found (every call answers version_skew)")
	}
	s := mcp.New(mcp.Options{Version: version, Tando: tando, Runner: runner, PolicyDir: policy, Narrow: nw,
		In: os.Stdin, Out: os.Stdout, Log: os.Stderr})
	if err := s.Serve(); err != nil {
		fmt.Fprintln(os.Stderr, "tando-mcp: "+err.Error())
		return 1
	}
	return 0
}
