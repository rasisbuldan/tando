package offsite

import "testing"

// the same names as tando-agent's env_name_refused (test/core-unit.sh U44a lists them)
func TestEnvNameRefused(t *testing.T) {
	for _, k := range []string{"BASH_ENV", "BASH_FUNC_x", "SHELLOPTS", "BASHOPTS", "PS4", "IFS", "GLOBIGNORE",
		"LD_PRELOAD", "LD_LIBRARY_PATH", "LD_AUDIT", "GCONV_PATH", "LOCPATH", "SERVICE_RESULT", "EXIT_CODE", "EXIT_STATUS"} {
		if !envNameRefused(k) {
			t.Errorf("%s: not refused", k)
		}
	}
	for _, k := range []string{"ENV", "NODE_OPTIONS", "PYTHONPATH", "PERL5LIB", "PATH", "MALLOC_ARENA_MAX", "LDAP_URL", "BASH", "GOMAXPROCS"} {
		if envNameRefused(k) {
			t.Errorf("%s: refused", k)
		}
	}
}
