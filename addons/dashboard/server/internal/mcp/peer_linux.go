package mcp

import (
	"net"
	"os"
	"strconv"
	"syscall"
)

// peerOf: the approving process (SO_PEERCRED) and its program, for the audit log
func peerOf(c *net.UnixConn) string {
	raw, err := c.SyscallConn()
	if err != nil {
		return "unknown"
	}
	var cred *syscall.Ucred
	_ = raw.Control(func(fd uintptr) {
		cred, _ = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if cred == nil {
		return "unknown"
	}
	exe, _ := os.Readlink("/proc/" + strconv.Itoa(int(cred.Pid)) + "/exe")
	return "pid " + strconv.Itoa(int(cred.Pid)) + " uid " + strconv.Itoa(int(cred.Uid)) + " " + sanitizeLine(exe, 200)
}

func umask(m int) int { return syscall.Umask(m) }
