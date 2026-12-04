package main

import (
	"testing"

	"tando/srv/gate"
)

// The entry points of 0.3.0's control plane mode (its login, its root mode through sudo, the
// principals command sshd asked) are refused as any other unknown call: no shell, exit 1.
func TestRetiredEntryPoints(t *testing.T) {
	for _, args := range [][]string{
		{"ctl-root"},
		{"ctl-principals", "SHA256:x", "1"},
		{"-c", "/opt/tando/bin/tando-gate ctl write"}, // lint: allow RL16 sshd's forced-command argv, refused
		{"-c", "/opt/tando/bin/tando-gate ctl read"},  // lint: allow RL16 the same
	} {
		if code := run(args, gate.Caller{UID: 1000, EUID: 1000}, nil); code != 1 {
			t.Errorf("%q: exit %d, want 1", args, code)
		}
	}
}
