package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tando-dash/internal/dash"
)

// TestTakeOver: a running tando-dash of another version is replaced by a newly started one (an
// upgrade must not leave the old program serving); one of the same version is reused.
func TestTakeOver(t *testing.T) {
	if testing.Short() {
		t.Skip("builds tando-dash twice")
	}
	dir := t.TempDir()
	build := func(v string) string {
		out := filepath.Join(dir, v, "tando-dash") // (the name takeOver checks)
		b, err := exec.Command("go", "build", "-ldflags", "-X main.version="+v, "-o", out, ".").CombinedOutput()
		if err != nil {
			t.Fatalf("go build: %v\n%s", err, b)
		}
		return out
	}
	oldBin, newBin := build("0.2.2"), build("0.2.3")
	fake := filepath.Join(dir, "tando")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\n[ \"$1\" = --version ] && echo 'tando 0.2.3'\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "cfg")
	env := append(os.Environ(), "TANDO_CONFIG_DIR="+cfg, "HOME="+dir) // never the real ~/.config/tando
	start := func(bin string) *exec.Cmd {
		c := exec.Command(bin, "--no-open", "--tando", fake)
		c.Env = env
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		return c
	}
	lock := func() dash.LockInfo {
		var li dash.LockInfo
		b, _ := os.ReadFile(filepath.Join(cfg, "dash.lock"))
		_ = json.Unmarshal(b, &li)
		return li
	}
	until := func(what string, cond func() bool) {
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if cond() {
				return
			}
		}
		t.Fatalf("timed out waiting for %s (lock %+v)", what, lock())
	}

	a := start(oldBin)
	defer func() { _ = a.Process.Kill() }()
	until("the old one to hold the lock", func() bool { li := lock(); return li.Pid == a.Process.Pid && li.Port > 0 })
	if v := lock().Version; v != "0.2.2" {
		t.Fatalf("dash.lock version %q, want 0.2.2", v)
	}
	// A is not reaped until B has taken over: once it exits it is a zombie, which kill(pid, 0)
	// still finds; the take-over must see it gone by its lock (review S4)
	b := start(newBin)
	defer func() { _ = b.Process.Kill(); _, _ = b.Process.Wait() }()
	t0 := time.Now()
	until("the new one to hold the lock", func() bool { li := lock(); return li.Pid == b.Process.Pid && li.Version == "0.2.3" })
	if d := time.Since(t0); d > 10*time.Second {
		t.Fatalf("the take-over took %s: it waited for the zombie", d)
	}
	aDone := make(chan error, 1)
	go func() { aDone <- a.Wait() }()
	select {
	case <-aDone:
	case <-time.After(20 * time.Second):
		t.Fatal("the old tando-dash was not stopped by the new version")
	}

	// the same version: reuses the running one (asks it for a link) and exits
	c := exec.Command(newBin, "--no-open", "--tando", fake)
	c.Env = env
	out, err := c.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "runs already") {
		t.Fatalf("same version did not reuse the running one: %v\n%s", err, out)
	}
	if lock().Pid != b.Process.Pid {
		t.Fatal("the same version replaced the running one")
	}

	// an older one started while the newer runs: reuses it, never kills it (review S3)
	c = exec.Command(oldBin, "--no-open", "--tando", fake)
	c.Env = env
	out, err = c.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "runs already") {
		t.Fatalf("the older version did not reuse the newer one: %v\n%s", err, out)
	}
	if li := lock(); li.Pid != b.Process.Pid || li.Version != "0.2.3" {
		t.Fatalf("the older version replaced the newer one: %+v", li)
	}
}
