// tando-hook: the root commands of an app's units start here. Installed as
// /opt/tando/bin/tando-hook (root, 755) by `tando host setup`; tando-agent writes it into the units
// it makes (write_unit, sync_jobs, the shell's transient unit) after systemd's "+" prefix.
//
//	tando-hook <verb> <app> [<word>]   tando-agent <verb> <app> [<word>], for the verbs of hookArity
//	tando-hook wake-mark <app> on|off  an idle app's mark for Caddy (/run/tando-wake/<app>.up), made here
//	tando-hook shell-done <app> <tok>  tando ssh's stored command removed (/run/tando/shell/<app>.<tok>)
//	tando-hook version                 the tando version it was built from
//
// A "+" command runs as root but with the unit's environment, and an app's unit has the app's env
// file in it (EnvironmentFile=): what the app may set must never steer a root process. This
// program is static (CGO_ENABLED=0: no dynamic loader runs in it, so loader variables do nothing),
// reads nothing of its environment but the few values systemd itself gives a stop command, and
// replaces itself with tando-agent under a fixed environment, in /; the two file hooks it does
// itself (no second program on an idle app's wake path, as /bin/touch was). The Go runtime's own
// variables (GODEBUG, GOGC, GOMAXPROCS, GOMEMLIMIT, GOTRACEBACK) are read before main and may come
// from the app's env: they tune this process's scheduler, collector and crash output, none of
// which runs code, and none of them reaches tando-agent.
package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"tando/srv/internal/buildinfo"
)

// agent is the program every hook becomes (its path is fixed: never looked up in a PATH)
const agent = "/opt/tando/bin/tando-agent"

// basePath is the PATH tando-agent gets: systemd's default for a unit, without the unit's own
const basePath = "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// hookArity: the verbs a unit may name, and how many words follow the app's name
var hookArity = map[string]int{
	"fw-ctr":       0, // ExecStartPre of a container's unit: its network rules
	"wake-admit":   0, // ExecCondition of an idle app: the awake governor
	"idle-stopped": 0, // ExecStopPost of an idle app
	"job-due":      1, // ExecCondition of a job: its name
	"job-begin":    1, // ExecStartPre of a job
	"job-end":      1, // ExecStopPost of a job
}

// the files of the two hooks done here (tando-agent: WAKE_DIR, wake_mark; SHELL_Q)
const (
	wakeDir  = "/run/tando-wake/"
	shellDir = "/run/tando/shell/"
)

// passed: the variables systemd sets for a stop command (SERVICE_RESULT, EXIT_CODE, EXIT_STATUS:
// job-end and idle-stopped read them), each only when its value has this form. tando-agent refuses
// these names in an app's env, so they are systemd's.
var passed = map[string]*regexp.Regexp{
	"SERVICE_RESULT": regexp.MustCompile(`^[a-z-]{1,32}$`),
	"EXIT_CODE":      regexp.MustCompile(`^[a-z]{1,16}$`),
	"EXIT_STATUS":    regexp.MustCompile(`^[A-Za-z0-9_-]{1,16}$`),
}

var (
	appRe   = regexp.MustCompile(`^[a-z][a-z0-9-]{1,23}$`)    // tando-agent's valid_app
	wordRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`) // a job's name
	tokenRe = regexp.MustCompile(`^[0-9a-f]{32}$`)            // a stored command's token (cmd_shell)
)

// fileHook: the file and what to do with it (create or remove) of wake-mark and shell-done; ok is
// false for any other verb, err set when the arguments are wrong
func fileHook(args []string) (path string, create, ok bool, err error) {
	if len(args) == 0 || (args[0] != "wake-mark" && args[0] != "shell-done") {
		return "", false, false, nil
	}
	if len(args) != 3 || !appRe.MatchString(args[1]) {
		return "", false, true, errUsage
	}
	if args[0] == "shell-done" {
		if !tokenRe.MatchString(args[2]) {
			return "", false, true, errors.New("bad command token")
		}
		return shellDir + args[1] + "." + args[2], false, true, nil
	}
	switch args[2] {
	case "on":
		return wakeDir + args[1] + ".up", true, true, nil
	case "off":
		return wakeDir + args[1] + ".up", false, true, nil
	}
	return "", false, true, errors.New("wake-mark: on or off")
}

// doFile makes path (empty, 644, never through a link; its time now when it is there) or removes it
func doFile(path string, create bool) error {
	if !create {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	// (O_NONBLOCK: a FIFO there never holds the open; the time is set on the open file, not the path)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil {
		return err
	} else if !st.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	tv := syscall.NsecToTimeval(time.Now().UnixNano())
	if err := syscall.Futimes(int(f.Fd()), []syscall.Timeval{tv, tv}); err != nil {
		return err
	}
	return f.Close()
}

var errUsage = errors.New("usage: tando-hook <verb> <app> [<word>] | version")

// hookArgv: tando-agent's argv for the hook's arguments, or an error
func hookArgv(args []string) ([]string, error) {
	if len(args) < 2 {
		return nil, errUsage
	}
	n, ok := hookArity[args[0]]
	if !ok {
		return nil, fmt.Errorf("unknown verb %q", args[0])
	}
	if len(args) != 2+n {
		return nil, fmt.Errorf("%s takes the app and %d more word(s)", args[0], n)
	}
	if !appRe.MatchString(args[1]) {
		return nil, errors.New("bad app name")
	}
	for _, w := range args[2:] {
		if !wordRe.MatchString(w) {
			return nil, errors.New("bad argument")
		}
	}
	return append([]string{agent}, args...), nil
}

// stopVerbs: the verbs that run as a stop command, the only ones systemd gives the stop values to
// (in any other command such a value can only come from the app's env)
var stopVerbs = map[string]bool{"job-end": true, "idle-stopped": true}

// hookEnv: tando-agent's whole environment: basePath, LC_ALL=C (not the unit's LANG or TZ: the hooks
// read neither) and, for a stop verb, the passed values of environ
func hookEnv(verb string, environ []string) []string {
	e := []string{basePath, "LC_ALL=C"}
	if !stopVerbs[verb] {
		return e
	}
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if re := passed[k]; ok && re != nil && re.MatchString(v) {
			e = append(e, kv)
		}
	}
	return e
}

func main() {
	debug.SetTraceback("single") // (whatever GOTRACEBACK the app's env says)
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "version" {
		fmt.Println(buildinfo.Version)
		return
	}
	if path, create, ok, err := fileHook(args); ok {
		if err == nil {
			err = doFile(path, create)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "tando-hook: %s\n", err)
			os.Exit(1)
		}
		return
	}
	argv, err := hookArgv(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tando-hook: %s\n", err)
		os.Exit(2)
	}
	env := hookEnv(args[0], os.Environ())
	if err := os.Chdir("/"); err != nil { // (a unit's working directory is the app's release)
		fmt.Fprintf(os.Stderr, "tando-hook: %s\n", err)
		os.Exit(2)
	}
	// lint: allow RL15 becomes tando-agent, no child in between (tools/srvlint execReplacers)
	err = syscall.Exec(agent, argv, env)
	fmt.Fprintf(os.Stderr, "tando-hook: could not start %s: %s\n", agent, err)
	os.Exit(2)
}
