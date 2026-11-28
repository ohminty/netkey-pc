package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync"
	"testing"
)

// The PC's name goes with every authenticated call (X-NetKey-Name, %-escaped), so a rename reaches the hub; the
// register call carries it in its body as before and sends no header.
func TestNameGoesWithEveryCall(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path+" "+r.Header.Get("X-NetKey-Name"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/register" {
			_, _ = w.Write([]byte(`{"box":"nk-test","token":"t"}`))
			return
		}
		_, _ = w.Write([]byte(`{"role":"none"}`))
	}))
	defer srv.Close()
	sum := sha256.Sum256(srv.Certificate().Raw)
	c, err := New(srv.URL, hex.EncodeToString(sum[:]), "My PC", "", filepath.Join(t.TempDir(), "hub.json"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var out map[string]any
	if err := c.Call(ctx, "GET", "/v1/state", nil, &out); err != nil {
		t.Fatal(err)
	}
	c.SetName("Ølstue 2")
	if err := c.Call(ctx, "GET", "/v1/state", nil, &out); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup // renames while calls run (go test -race)
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); c.SetName("Other") }()
		go func() { defer wg.Done(); var o map[string]any; _ = c.Call(ctx, "GET", "/v1/state", nil, &o) }()
	}
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if seen[0] != "/v1/register " {
		t.Fatalf("register sent a name header: %q", seen[0])
	}
	if seen[1] != "/v1/state My%20PC" {
		t.Fatalf("first call: %q", seen[1])
	}
	want := "/v1/state " + url.PathEscape("Ølstue 2")
	if seen[2] != want {
		t.Fatalf("after rename: %q, want %q", seen[2], want)
	}
	if n, _ := url.PathUnescape(seen[2][len("/v1/state "):]); n != "Ølstue 2" {
		t.Fatalf("does not decode back: %q", n)
	}
}
