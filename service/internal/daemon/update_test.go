package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"netkey.no/pc/internal/hub"
)

func TestVersionOrder(t *testing.T) {
	for _, c := range []struct {
		a, b  string
		newer bool
	}{
		{"0.2.0", "0.1.0", true}, {"0.1.10", "0.1.9", true}, {"v1.0.0", "0.9.9", true},
		{"0.2.0", "0.2.0-rc.1", true}, {"0.2.0-rc.2", "0.2.0-rc.1", true}, {"0.2.0-rc.1", "0.1.0", true},
		{"0.1.0", "0.1.0", false}, {"0.1.0", "0.2.0", false}, {"soon", "0.1.0", false}, {"0.1", "0.0.1", false},
	} {
		if got := newerVersion(c.a, c.b); got != c.newer {
			t.Errorf("newer(%s, %s) = %v", c.a, c.b, got)
		}
	}
}

func TestCheckUpdateAgainstTheHub(t *testing.T) {
	var answer map[string]any
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/register":
			json.NewEncoder(w).Encode(map[string]any{"box": "nk-test", "token": "t"})
		case "/v1/release":
			if r.URL.Query().Get("track") != "pc" || r.URL.Query().Get("v") != Version {
				t.Errorf("query %s", r.URL.RawQuery)
			}
			json.NewEncoder(w).Encode(answer)
		}
	}))
	defer srv.Close()
	sum := sha256.Sum256(srv.Certificate().Raw)
	h, err := hub.New(srv.URL, hex.EncodeToString(sum[:]), "PC", "", filepath.Join(t.TempDir(), "hub.json"))
	if err != nil {
		t.Fatal(err)
	}
	d := &Daemon{hub: h, logf: t.Logf}

	answer = map[string]any{"latest": "0.10.13", "url": "https://github.com/ohminty/netkey/releases/tag/v0.10.13"} // an old hub: the Pi's
	if u := d.checkUpdate(context.Background()); u.Available || u.Error == "" {
		t.Fatalf("an answer without track=pc must be ignored: %+v", u)
	}
	answer = map[string]any{"latest": "9.0.0", "track": "pc", "url": "https://evil.example/setup.exe", "notes": "new\x00stuff"}
	u := d.checkUpdate(context.Background())
	if !u.Available || u.Latest != "9.0.0" || u.URL != releasesURL || u.Notes != "newstuff" {
		t.Fatalf("%+v", u)
	}
	answer = map[string]any{"latest": Version, "track": "pc", "url": releasesURL + "/tag/v" + Version}
	if u := d.checkUpdate(context.Background()); u.Available || u.URL != releasesURL+"/tag/v"+Version {
		t.Fatalf("%+v", u)
	}
}
