package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"netkey.no/pc/internal/hub"
	"netkey.no/pc/internal/member"
	"netkey.no/pc/internal/probe"
	"netkey.no/pc/internal/sw"
)

// relay forwards UDP between a host-side and a member-side socket, like a hub relay's port pair.
type relay struct {
	a, b       *net.UDPConn
	mu         sync.Mutex
	aSrc, bSrc *net.UDPAddr
}

func newRelay(t *testing.T) *relay {
	r := &relay{}
	for _, c := range []**net.UDPConn{&r.a, &r.b} {
		l, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		*c = l
		t.Cleanup(func() { l.Close() })
	}
	go r.pump(r.a, &r.aSrc, r.b, &r.bSrc)
	go r.pump(r.b, &r.bSrc, r.a, &r.aSrc)
	return r
}

func (r *relay) pump(in *net.UDPConn, inSrc **net.UDPAddr, out *net.UDPConn, outSrc **net.UDPAddr) {
	buf := make([]byte, 2048)
	for {
		n, src, err := in.ReadFromUDP(buf)
		if err != nil {
			return
		}
		r.mu.Lock()
		*inSrc = src
		dst := *outSrc
		r.mu.Unlock()
		if dst != nil {
			out.WriteToUDP(buf[:n], dst)
		}
	}
}

func port(c *net.UDPConn) int { return c.LocalAddr().(*net.UDPAddr).Port }

// fakeHub is just enough of the hub for one host and one member.
type fakeHub struct {
	t      *testing.T
	mu     sync.Mutex
	seq    int64
	events map[string][]map[string]any // by box
	boxes  int
	party  map[string]any
	relays map[string]*relay // by member box
	joins  map[string]map[string]any
}

func (f *fakeHub) event(box string, e map[string]any) {
	f.seq++
	e["seq"] = f.seq
	f.events[box] = append(f.events[box], e)
}

func (f *fakeHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	box := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	out := map[string]any{"ok": true}
	switch r.URL.Path {
	case "/v1/register":
		f.boxes++
		b := fmt.Sprintf("box%d", f.boxes)
		out = map[string]any{"box": b, "token": b}
	case "/v1/events":
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		evs := []map[string]any{}
		for _, e := range f.events[box] {
			if e["seq"].(int64) > after {
				evs = append(evs, e)
			}
		}
		out = map[string]any{"events": evs, "last": after}
	case "/v1/party":
		fp, _ := hub.KeyFingerprint(body["host_pub"].(string), 24)
		f.party = map[string]any{"host": box, "pub": body["host_pub"], "name": body["name"]}
		out = map[string]any{"party": "p1", "code": "KEY-0011ABCD" + fp, "relay": "test", "max": 16}
	case "/v1/join":
		f.joins[box] = body
		f.event(f.party["host"].(string), map[string]any{"type": "join_request", "party": "p1", "box": box,
			"name": body["name"], "pub": body["pub"]})
		out = map[string]any{"party": "p1", "party_name": f.party["name"], "host_pub": f.party["pub"], "status": "pending"}
	case "/v1/party/approve":
		mb := body["box"].(string)
		rl := newRelay(f.t)
		f.relays[mb] = rl
		f.event(mb, map[string]any{"type": "approved", "party": "p1", "member_id": body["member_id"],
			"relay_port": port(rl.b), "relay_host": "127.0.0.1", "relay": "test", "host_pub": f.party["pub"],
			"party_name": f.party["name"]})
		out = map[string]any{"relay_port": port(rl.a), "relay_host": "127.0.0.1", "relay": "test"}
	case "/v1/party/kick":
		f.event(body["box"].(string), map[string]any{"type": "kicked", "party": "p1"})
	case "/v1/leave", "/v1/party/close", "/v1/party/reject":
	}
	json.NewEncoder(w).Encode(out)
}

func client(t *testing.T, srv *httptest.Server, dir, name string) *hub.Client {
	sum := sha256.Sum256(srv.Certificate().Raw)
	h, err := hub.New(srv.URL, hex.EncodeToString(sum[:]), name, "", filepath.Join(dir, name+"-hub.json"))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func waitFor(t *testing.T, what string, d time.Duration, ok func() bool) {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// A PC hosts, another PC joins through the hub and a relay: the member's test PC gets an address from the host's
// gateway and pings it with full-size frames. Then the host restarts, and finally removes the member.
func TestHostAndMemberEndToEnd(t *testing.T) {
	fh := &fakeHub{t: t, events: map[string][]map[string]any{}, relays: map[string]*relay{},
		joins: map[string]map[string]any{}}
	srv := httptest.NewTLSServer(fh)
	defer srv.Close()
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	hostSw := sw.New()
	hostPath := filepath.Join(dir, "host.json")
	hostHub := client(t, srv, dir, "host")
	x := New(hostHub, hostSw, hostPath, t.Logf)
	if _, err := x.Create(ctx, "Friday Doom"); err != nil {
		t.Fatal(err)
	}
	hctx, hcancel := context.WithCancel(ctx)
	go x.Run(hctx)

	memSw := sw.New()
	m := member.New(client(t, srv, dir, "member"), memSw, filepath.Join(dir, "party.json"), t.Logf)
	go m.Run(ctx)
	if _, err := m.Join(ctx, x.Status().Code, "Bob"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the join request", 10*time.Second, func() bool { return len(x.Status().Pending) == 1 })
	p := x.Status().Pending[0]
	if p.Name != "Bob" || p.Words == "" {
		t.Fatalf("pending %+v", p)
	}
	if _, err := x.Approve(ctx, p.Pub); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the member online", 15*time.Second, func() bool {
		s := m.Status()
		return s.Online && s.View != nil
	})
	if ms := m.Status().View["members"].([]any); len(ms) != 1 {
		t.Fatalf("members in the view: %v", ms)
	}

	runProbe := func() probe.Result {
		pr := probe.New()
		pr.Out = func(f []byte) { memSw.Input(pr, f) }
		memSw.Add(pr)
		defer memSw.Remove(pr)
		pctx, pcancel := context.WithTimeout(ctx, 30*time.Second)
		defer pcancel()
		r, err := pr.Run(pctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := runProbe()
	if r.DHCPServer.String() != "10.99.0.1" || r.PingSmall == 0 || r.PingFull == 0 {
		t.Fatalf("test PC across the party: %+v", r)
	}
	waitFor(t, "the host to see the member online", 10*time.Second, func() bool {
		s := x.Status()
		return len(s.Members) == 1 && s.Members[0].Online && s.Members[0].MACs >= 1
	})

	// the host's service restarts: the member keeps its place
	hcancel()
	time.Sleep(200 * time.Millisecond)
	x = New(hostHub, hostSw, hostPath, t.Logf)
	go x.Run(ctx)
	waitFor(t, "the host back", 10*time.Second, func() bool { return x.Status().Error == "" && len(x.Status().Members) == 1 })
	if r := runProbe(); r.PingFull == 0 {
		t.Fatal("no full-size ping after the host restarted")
	}
	if m.Status().State.Status != "approved" {
		t.Fatalf("the member left during the host's restart: %+v", m.Status().Notes)
	}

	if _, err := x.Kick(ctx, x.Status().Members[0].ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the member removed", 15*time.Second, func() bool { return m.Status().State.Status == "" })
	waitFor(t, "the key revoked", 25*time.Second, func() bool {
		x.mu.Lock()
		defer x.mu.Unlock()
		return len(x.st.Members) == 0 && len(x.st.Revoked) == 1
	})
	if _, err := x.Close(ctx); err != nil {
		t.Fatal(err)
	}
	cancel()
	time.Sleep(500 * time.Millisecond) // the last saves, before the temporary folder goes
}
