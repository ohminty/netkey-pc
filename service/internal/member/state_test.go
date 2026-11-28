package member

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

// stateHub answers /v1/state as the test says, with optional waiting events.
type stateHub struct {
	mu     sync.Mutex
	state  map[string]any
	events []map[string]any
	calls  []string
}

func (f *stateHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	wait := r.URL.Query().Get("wait")
	if wait == "25" {
		time.Sleep(100 * time.Millisecond)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	name := strings.TrimPrefix(r.URL.Path, "/v1/")
	if name == "events" {
		name += "?wait=" + wait
	}
	f.calls = append(f.calls, name)
	var out any = map[string]any{}
	switch r.URL.Path {
	case "/v1/register":
		out = map[string]any{"box": "nk-pc", "token": "t"}
	case "/v1/events":
		out = map[string]any{"events": f.events, "last": 0}
		f.events = nil
	case "/v1/state":
		out = f.state
	}
	json.NewEncoder(w).Encode(out)
}

func stateMember(t *testing.T, st State, hubState map[string]any, events ...map[string]any) (*Member, *stateHub) {
	f := &stateHub{state: hubState, events: events}
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(srv.Certificate().Raw)
	dir := t.TempDir()
	h, err := hub.New(srv.URL, hex.EncodeToString(sum[:]), "PC", "", filepath.Join(dir, "hub.json"))
	if err != nil {
		t.Fatal(err)
	}
	m := New(h, sw.New(), filepath.Join(dir, "party.json"), t.Logf)
	m.st = st
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go m.events(ctx)
	return m, f
}

func (m *Member) snapshot() (State, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := ""
	if len(m.notes) > 0 {
		n = m.notes[len(m.notes)-1]
	}
	return m.st, n
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestMemberLeavesAPartyTheHubNoLongerHas(t *testing.T) {
	for _, c := range []struct {
		status, note string
	}{{"approved", "party ended while this PC was away"}, {"joining", "join request ran out"}} {
		m, f := stateMember(t, State{Status: c.status, HubParty: "p1", PartyName: "Host"}, map[string]any{"role": "none"})
		waitUntil(t, "leaving", func() bool { st, _ := m.snapshot(); return st.Status == "" })
		if _, n := m.snapshot(); !strings.Contains(n, c.note) {
			t.Fatalf("%s: note %q", c.status, n)
		}
		f.mu.Lock()
		calls := append([]string(nil), f.calls...)
		f.mu.Unlock()
		if len(calls) < 3 || calls[1] != "events?wait=0" || calls[2] != "state" {
			t.Fatalf("waiting events must come before the state: %v", calls)
		}
	}
}

// A waiting "rejected" says why; the state check after it then has nothing left to do.
func TestMemberWaitingEventsKeepTheirReason(t *testing.T) {
	m, _ := stateMember(t, State{Status: "joining", HubParty: "p1"}, map[string]any{"role": "none"},
		map[string]any{"seq": 3, "type": "rejected", "party": "p1", "reason": "the party is full"})
	waitUntil(t, "leaving", func() bool { st, _ := m.snapshot(); return st.Status == "" })
	if _, n := m.snapshot(); n != "Join refused: the party is full" {
		t.Fatalf("note %q", n)
	}
}

func TestMemberKeepsAPartyTheHubStillHas(t *testing.T) {
	m, f := stateMember(t, State{Status: "approved", HubParty: "p1"}, map[string]any{"role": "member", "party": "p1"})
	waitUntil(t, "the check", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) >= 4 })
	if st, _ := m.snapshot(); st.Status != "approved" {
		t.Fatal("the membership must stay")
	}
	// answers that must not end it: unclear, older than the join, about another party
	m.mu.Lock()
	m.st.Since = float64(time.Now().UnixMilli()) / 1000
	m.mu.Unlock()
	m.checkState("p1", time.Now(), hub.BoxState{})
	m.checkState("p1", time.Now().Add(-time.Minute), hub.BoxState{Role: "none"})
	m.checkState("p0", time.Now(), hub.BoxState{Role: "none"})
	if st, _ := m.snapshot(); st.Status != "approved" {
		t.Fatal("ended by a stale or unclear answer")
	}
	m.checkState("p1", time.Now().Add(time.Second), hub.BoxState{Role: "member", Party: "p2"})
	if st, _ := m.snapshot(); st.Status != "" {
		t.Fatal("a membership of another party means this one is gone")
	}
}
