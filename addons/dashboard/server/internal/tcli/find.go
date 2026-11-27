package tcli

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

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
