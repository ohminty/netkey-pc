package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"netkey.no/pc/internal/hub"
	"netkey.no/pc/internal/sw"
)

// stateHub answers /v1/state with whatever the test sets, records the order of calls, and can be down.
type stateHub struct {
	mu    sync.Mutex
	state map[string]any
	down  bool
	calls []string
}

func (f *stateHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("wait") == "25" {
		time.Sleep(100 * time.Millisecond) // a short long-poll
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	name := strings.TrimPrefix(r.URL.Path, "/v1/")
	if r.URL.Path == "/v1/events" {
		name += "?wait=" + r.URL.Query().Get("wait")
	}
	f.calls = append(f.calls, name)
	if f.down && r.URL.Path != "/v1/register" {
		w.WriteHeader(502)
		json.NewEncoder(w).Encode(map[string]any{"error": "bad gateway"})
		return
	}
	var out any = map[string]any{"ok": true}
	switch r.URL.Path {
	case "/v1/register":
		out = map[string]any{"box": "nk-pc", "token": "t"}
	case "/v1/events":
		out = map[string]any{"events": []any{}, "last": 0}
	case "/v1/state":
		out = f.state
	case "/v1/party/approve", "/v1/party/regenerate":
		w.WriteHeader(404)
		out = map[string]any{"error": "this box hosts no party"}
	}
	json.NewEncoder(w).Encode(out)
}

func (f *stateHub) set(st map[string]any, down bool) {
	f.mu.Lock()
	f.state, f.down = st, down
	f.mu.Unlock()
}

func (f *stateHub) count(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == name {
			n++
		}
	}
	return n
}

func (f *stateHub) order() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func stateHost(t *testing.T, st map[string]any) (*Host, *stateHub, context.CancelFunc) {
	f := &stateHub{state: st}
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(srv.Certificate().Raw)
	dir := t.TempDir()
	h, err := hub.New(srv.URL, hex.EncodeToString(sum[:]), "PC", "", filepath.Join(dir, "hub.json"))
	if err != nil {
		t.Fatal(err)
	}
	x := New(h, sw.New(), filepath.Join(dir, "host.json"), t.Logf)
	x.st = State{HubParty: "p1", Code: "KEY-X", Name: "PC", Created: fnow(time.Now().Add(-time.Hour))}
	x.fix()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go x.events(ctx)
	return x, f, cancel
}

func (x *Host) party() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.st.HubParty
}

func (x *Host) lastNote() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	if len(x.notes) == 0 {
		return ""
	}
	return x.notes[len(x.notes)-1]
}

// The hub closed the party while this PC was away (its host away too long, a ban, a reset hub): it ends here too.
func TestHostEndsAPartyTheHubNoLongerHas(t *testing.T) {
	for _, st := range []map[string]any{{"role": "none"}, {"role": "host", "party": "p2"}, {"role": "member", "party": "p1"}} {
		x, f, _ := stateHost(t, st)
		waitFor(t, "the party to end", 5*time.Second, func() bool { return x.party() == "" })
		if n := x.lastNote(); !strings.Contains(n, "closed this party while this PC was away") {
			t.Fatalf("%v: note %q", st, n)
		}
		if o := f.order(); len(o) < 3 || o[1] != "events?wait=0" || o[2] != "state" {
			t.Fatalf("waiting events must come before the state: %v", o)
		}
	}
}

// A party the hub still has stays; a 404 on the party's own requests, and every outage, make it ask again.
func TestHostKeepsItsPartyAndAsksAgainAfter404AndOutages(t *testing.T) {
	x, f, _ := stateHost(t, map[string]any{"role": "host", "party": "p1"})
	waitFor(t, "the first check", 5*time.Second, func() bool { return f.count("state") == 1 })
	if _, err := x.Regenerate(context.Background()); err == nil || !hub.NotFound(err) {
		t.Fatalf("regenerate: %v", err)
	}
	f.set(map[string]any{"role": "host", "party": "p1"}, false)
	// the loop is in a long-poll that returns at once here; the 404 makes the next round a check
	waitFor(t, "a check after the 404", 5*time.Second, func() bool { return f.count("state") >= 2 })
	f.set(map[string]any{"role": "host", "party": "p1"}, true) // the hub is unreachable for a while
	waitFor(t, "a failed call", 5*time.Second, func() bool { return x.Status().HubError != "" })
	n := f.count("state")
	f.set(map[string]any{"role": "host", "party": "p1"}, false)
	waitFor(t, "a check after the outage", 10*time.Second, func() bool { return f.count("state") > n })
	if x.party() != "p1" {
		t.Fatal("the party must stay")
	}
	// an answer without a role we know changes nothing
	f.set(map[string]any{"ok": true}, true)
	f.set(map[string]any{"ok": true}, false)
	time.Sleep(300 * time.Millisecond)
	x.checkState("p1", time.Now(), hub.BoxState{})
	if x.party() != "p1" {
		t.Fatal("an unclear answer ended the party")
	}
}

func TestHostStateAnswersThatMustNotEndTheParty(t *testing.T) {
	x, _, cancel := stateHost(t, map[string]any{"role": "host", "party": "p1"})
	cancel()
	x.mu.Lock()
	created := tof(x.st.Created)
	x.mu.Unlock()
	x.checkState("p1", created.Add(-time.Second), hub.BoxState{Role: "none"}) // asked before this party began
	x.checkState("p0", time.Now(), hub.BoxState{Role: "none"})                // about another party
	if x.party() != "p1" {
		t.Fatal("ended by a stale answer")
	}
	x.mu.Lock()
	x.st.ClosingAt = fnow(time.Now())
	x.mu.Unlock()
	x.checkState("p1", time.Now(), hub.BoxState{Role: "none"}) // closing anyway
	if x.party() != "p1" {
		t.Fatal("a closing party must close on its own")
	}
}
