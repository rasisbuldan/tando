package offsite

import "testing"

// dr-env leaves out only systemd's stop values (tando-agent env_name_refused refuses them too)
func TestStopValue(t *testing.T) {
	for _, k := range []string{"SERVICE_RESULT", "EXIT_CODE", "EXIT_STATUS"} {
		if !stopValue(k) {
			t.Errorf("%s: kept", k)
		}
	}
	for _, k := range []string{"LD_PRELOAD", "LD_LIBRARY_PATH", "BASH_ENV", "ENV", "NODE_OPTIONS", "PATH", "EXIT", "SERVICE"} {
		if stopValue(k) {
			t.Errorf("%s: left out", k)
		}
	}
}
