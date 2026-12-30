package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

// A PC the hub has forgotten registers again within the same call, and asks at most twice.
func TestForgottenPCRegistersAgain(t *testing.T) {
	valid, registered, asked, body := "", 0, 0, ""
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/register" {
			registered++
			token := fmt.Sprintf("t%d", registered)
			if valid != "never" {
				valid = token
			}
			fmt.Fprintf(w, `{"box":"b","token":%q}`, token)
			return
		}
		asked++
		if r.Header.Get("Authorization") != "Bearer "+valid {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"error":"unknown box; register again"}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer srv.Close()
	fp := sha256.Sum256(srv.Certificate().Raw)
	c, err := New(srv.URL, hex.EncodeToString(fp[:]), "pc", "", filepath.Join(t.TempDir(), "hub.json"))
	if err != nil {
		t.Fatal(err)
	}
	post := func() error {
		return c.Call(context.Background(), "POST", "/v1/x", map[string]int{"n": 1}, nil)
	}
	if err := post(); err != nil {
		t.Fatal(err)
	}
	valid, body = "gone", ""
	if err := post(); err != nil {
		t.Fatalf("after the hub forgot the PC: %v", err)
	}
	if registered != 2 || body != `{"n":1}` {
		t.Fatalf("registered %d times, body %q", registered, body)
	}
	valid, asked = "never", 0
	if err := post(); err == nil || asked != 2 {
		t.Fatalf("a hub that keeps refusing: err %v after %d requests", err, asked)
	}
}
