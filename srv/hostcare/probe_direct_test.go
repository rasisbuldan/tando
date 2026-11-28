package hostcare

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A probe of an adopted app's own address (check_url) never carries the secret probe header: its
// hand-written site does not strip it before the app. A probe through Caddy carries it.
func TestHTTPProberDirectSendsNoSecret(t *testing.T) {
	got := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got[r.URL.Path] = r.Header.Get("X-Tando-Probe")
	}))
	defer srv.Close()
	hdr := filepath.Join(t.TempDir(), "probe.header")
	os.WriteFile(hdr, []byte("X-Tando-Probe: 0123abcd\n"), 0o600)
	p := httpProber{header: hdr}
	p.Probe(context.Background(), srv.URL+"/caddy", time.Second, false)
	p.Probe(context.Background(), srv.URL+"/direct", time.Second, true)
	if got["/caddy"] != "0123abcd" || got["/direct"] != "" {
		t.Errorf("probe header: through Caddy %q, direct %q", got["/caddy"], got["/direct"])
	}
}
