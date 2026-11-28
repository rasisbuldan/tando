package main

import (
	"os"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

func TestHookArgv(t *testing.T) {
	good := [][]string{
		{"wake-admit", "shop"}, {"fw-ctr", "shop"}, {"idle-stopped", "a1"},
		{"job-due", "shop", "nightly-report"},
	}
	for _, a := range good {
		got, err := hookArgv(a)
		if err != nil {
			t.Fatalf("%v: %v", a, err)
		}
		if want := append([]string{agent}, a...); !reflect.DeepEqual(got, want) {
			t.Fatalf("%v: got %v", a, got)
		}
	}
	bad := [][]string{
		nil, {"wake-admit"}, {"configure", "shop"}, {"env-set", "shop"}, {"wake-admit", "shop", "x"},
		{"job-due", "shop"}, {"wake-admit", "Shop"}, {"wake-admit", "../x"}, {"wake-admit", "-x"},
		{"job-due", "shop", "--x"}, {"job-due", "shop", "a b"}, {"job-due", "shop", "a/b"},
		{"wake-mark", "shop", "on"}, {"shell-done", "shop", "0123456789abcdef0123456789abcdef"},
		{"wake-admit", "a234567890123456789012345"}, {"job-due", "shop", "a" + strings.Repeat("b", 64)},
	}
	for _, a := range bad {
		if _, err := hookArgv(a); err == nil {
			t.Fatalf("%v: accepted", a)
		}
	}
}

func TestFileHook(t *testing.T) {
	tok := "0123456789abcdef0123456789abcdef"
	for _, c := range []struct {
		args []string
		path string
		make bool
	}{
		{[]string{"wake-mark", "shop", "on"}, "/run/tando-wake/shop.up", true},
		{[]string{"wake-mark", "shop", "off"}, "/run/tando-wake/shop.up", false},
		{[]string{"shell-done", "shop", tok}, "/run/tando/shell/shop." + tok, false},
	} {
		p, mk, ok, err := fileHook(c.args)
		if !ok || err != nil || p != c.path || mk != c.make {
			t.Fatalf("%v: %q %v %v %v", c.args, p, mk, ok, err)
		}
	}
	for _, a := range [][]string{
		{"wake-mark", "shop"}, {"wake-mark", "shop", "up"}, {"wake-mark", "../x", "on"}, {"wake-mark", "shop", "on", "x"},
		{"shell-done", "shop", "../../etc/x"}, {"shell-done", "shop", tok[:31]}, {"shell-done", "a/b", tok},
	} {
		if _, _, ok, err := fileHook(a); !ok || err == nil {
			t.Fatalf("%v: accepted", a)
		}
	}
	if _, _, ok, _ := fileHook([]string{"wake-admit", "shop"}); ok {
		t.Fatal("wake-admit is tando-agent's")
	}
	d := t.TempDir()
	f := d + "/x.up"
	if err := doFile(f, true); err != nil {
		t.Fatal(err)
	}
	if err := doFile(f, true); err != nil { // there already: its time renewed
		t.Fatal(err)
	}
	if err := doFile(f, false); err != nil {
		t.Fatal(err)
	}
	if err := doFile(f, false); err != nil { // gone already: fine
		t.Fatal(err)
	}
	if err := os.Symlink(d+"/target", d+"/l.up"); err != nil {
		t.Fatal(err)
	}
	if err := doFile(d+"/l.up", true); err == nil {
		t.Fatal("made through a link")
	}
	if err := syscall.Mkfifo(d+"/p.up", 0o600); err != nil {
		t.Fatal(err)
	}
	if err := doFile(d+"/p.up", true); err == nil {
		t.Fatal("a FIFO taken for the mark")
	}
}

func TestHookEnv(t *testing.T) {
	in := []string{
		"BASH_ENV=/srv/x", "ENV=/srv/x", "LD_PRELOAD=/srv/x.so", "LD_LIBRARY_PATH=/srv", "PATH=/srv/bin",
		"SHELLOPTS=xtrace", "PS4=$(x)", "BASH_FUNC_f%%=() { x; }", "IFS=x", "HOME=/srv", "GCONV_PATH=/srv",
		"SERVICE_RESULT=exit-code", "EXIT_CODE=exited", "EXIT_STATUS=3", "INVOCATION_ID=abc", "TANDO_AUDIT_WHO=x",
		"SERVICE_RESULT2=x", "EXIT_STATUS=$(x)",
	}
	want := []string{basePath, "LC_ALL=C", "SERVICE_RESULT=exit-code", "EXIT_CODE=exited", "EXIT_STATUS=3"}
	if got := hookEnv("job-end", in); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
	// (systemd gives the stop values to stop commands only: elsewhere they are the app's)
	for _, v := range []string{"wake-admit", "job-due", "job-begin", "fw-ctr"} {
		if got := hookEnv(v, in); !reflect.DeepEqual(got, want[:2]) {
			t.Fatalf("%s: got %q", v, got)
		}
	}
}
