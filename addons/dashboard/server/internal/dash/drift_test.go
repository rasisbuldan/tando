package dash

import "testing"

// unknownCmd: a CLI "unknown command" tells the side that is behind to update (review G3): an
// older dashboard must not say "update tando" when tando is the newer one
func TestUnknownCmdNamesTheOlderSide(t *testing.T) {
	defer func(d string) { DashVersion = d; lastCLI.Store("") }(DashVersion)
	for _, c := range []struct{ dash, cli, code string }{
		{"0.2.2", "0.2.3", "update_dashboard"},
		{"0.2.2+abc1234", "0.2.2+def5678", "update_dashboard"},
		{"0.2.3", "0.2.2", "update_tando"},
		{"0.2.2", "0.2.2", "update_tando"},
		{"dev", "0.2.3", "update_tando"},
		{"0.2.2", "", "update_tando"},
	} {
		DashVersion = c.dash
		lastCLI.Store(c.cli)
		if e := unknownCmd("unknown command: x"); e.Code != c.code || e.Status != 503 {
			t.Errorf("dash %s, cli %s: %s (%s), want %s", c.dash, c.cli, e.Code, e.Msg, c.code)
		}
	}
}
