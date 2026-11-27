package mcp

import (
	"net"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// peerOf: the approving process (LOCAL_PEERPID) and its program, for the audit log
func peerOf(c *net.UnixConn) string {
	raw, err := c.SyscallConn()
	if err != nil {
		return "unknown"
	}
	pid := 0
	_ = raw.Control(func(fd uintptr) {
		// SOL_LOCAL = 0, LOCAL_PEERPID = 2
		pid, _ = syscall.GetsockoptInt(int(fd), 0, 2)
	})
	if pid <= 0 {
		return "unknown"
	}
	out, _ := exec.Command("/bin/ps", "-p", strconv.Itoa(pid), "-o", "comm=").Output()
	return "pid " + strconv.Itoa(pid) + " " + sanitizeLine(strings.TrimSpace(string(out)), 200)
}

func umask(m int) int { return syscall.Umask(m) }
