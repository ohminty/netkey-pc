// Package host runs a party hosted by this PC. It follows the host side of netkey/lan.py (via == "hub"), so NetKey
// boxes and other PCs join it unchanged: the hub sends join requests, the host approves them and gets a relay port
// pair per member, and the members say hello on the control port. See docs/design-hosting.md.
//
// The party network is the service's switch: one guarded port per member, the party gateway (DHCP), and the PC's own
// emulator ports. Windows itself is not on it.
package host

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"netkey.no/pc/internal/gateway"
	"netkey.no/pc/internal/hub"
	"netkey.no/pc/internal/member"
	"netkey.no/pc/internal/sw"
	"netkey.no/pc/internal/tunnel"
)

const (
	MaxBoxes   = 16               // per party, host included (netkey/config.py lan.party_max)
	maxPending = 8                // netkey/party.py MAX_PENDING
	kickGrace  = 20 * time.Second // a kicked member's key stays this long so its next hello hears "kicked"
	onlineFor  = 180 * time.Second
	mss        = 1290 // netkey/party.py TUNNEL_TCP_MSS
	warnFor    = 10 * time.Minute
)

// Member is an approved member.
type Member struct {
	Pub       string  `json:"pub"`
	Name      string  `json:"name"`
	Box       string  `json:"box"`
	RelayPort int     `json:"relay_port"`
	RelayHost string  `json:"relay_host"`
	RelayName string  `json:"relay_name"`
	Joined    float64 `json:"joined"`
	KickedAt  float64 `json:"kicked_at,omitempty"`
}

// Pending is a join request waiting for the host.
type Pending struct {
	Name  string  `json:"name"`
	Box   string  `json:"box"`
	Since float64 `json:"since"`
}

// State is what survives a restart (host.json). HubParty is "" when this PC hosts nothing; HubSeq carries over.
type State struct {
	HubParty  string              `json:"hub_party"`
	Code      string              `json:"code"`
	Name      string              `json:"name"`
	Priv      string              `json:"priv"`
	Pub       string              `json:"pub"`
	Max       int                 `json:"max"`
	RelayName string              `json:"relay_name"`
	Members   map[string]*Member  `json:"members"`
	Pending   map[string]*Pending `json:"pending"` // by public key
	Revoked   []string            `json:"revoked"`
	HubSeq    int64               `json:"hub_seq"`
	Auto      bool                `json:"auto"`
	ClosingAt float64             `json:"closing_at,omitempty"`
	Created   float64             `json:"created"`
	Leases    []gateway.Lease     `json:"leases"`
}

type memberRT struct {
	rtt     float64
	hello   time.Time
	warning string
	warnAt  time.Time
}

// Host runs the hosted party (if any).
type Host struct {
	hub  *hub.Client
	sw   *sw.Switch
	path string
	logf func(string, ...any)

	mu        sync.Mutex
	st        State
	tun       *tunnel.Host
	gw        *gateway.Gateway
	ports     map[int]*memberPort
	rt        map[int]*memberRT
	approving map[int]bool
	unpeer    map[string]time.Time // keys to remove from WireGuard a moment after the member left
	leasesNew bool
	tunErr    string
	recheck   bool // the hub said 404: ask it whether the party still exists
	hubOnline bool
	hubErr    string
	resolved  string
	notes     []string
	now       func() time.Time
}

// New loads the saved state.
func New(h *hub.Client, s *sw.Switch, statePath string, logf func(string, ...any)) *Host {
	x := &Host{hub: h, sw: s, path: statePath, logf: logf, ports: map[int]*memberPort{}, rt: map[int]*memberRT{},
		approving: map[int]bool{}, unpeer: map[string]time.Time{}, now: time.Now}
	if b, err := os.ReadFile(statePath); err == nil {
		_ = json.Unmarshal(b, &x.st)
	}
	x.fix()
	return x
}

func (x *Host) fix() {
	if x.st.Members == nil {
		x.st.Members = map[string]*Member{}
	}
	if x.st.Pending == nil {
		x.st.Pending = map[string]*Pending{}
	}
	if x.st.Max < 2 || x.st.Max > MaxBoxes {
		x.st.Max = MaxBoxes
	}
}

func (x *Host) save() {
	if x.gw != nil {
		x.st.Leases = x.gw.Leases()
	}
	b, _ := json.MarshalIndent(x.st, "", "  ")
	tmp := x.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, x.path)
	}
}

func (x *Host) note(format string, a ...any) {
	s := fmt.Sprintf(format, a...)
	x.logf("host: %s", s)
	x.notes = append(x.notes, s)
	if len(x.notes) > 20 {
		x.notes = x.notes[len(x.notes)-20:]
	}
}

func fnow(t time.Time) float64 { return float64(t.UnixMilli()) / 1000 }
func tof(f float64) time.Time  { return time.UnixMilli(int64(f * 1000)) }

// Active reports whether this PC hosts a party (also while it closes).
func (x *Host) Active() bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.st.HubParty != ""
}

// Room is the party's chat room ("" when hosting nothing).
func (x *Host) Room() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.st.HubParty == "" {
		return ""
	}
	return "p:" + x.st.HubParty
}

func validKey(pub string) bool {
	raw, err := base64.StdEncoding.DecodeString(pub)
	return err == nil && len(raw) == 32
}

// Create starts a party through the hub.
func (x *Host) Create(ctx context.Context, name string) (string, error) {
	name = member.CleanName(name)
	if name == "" {
		return "", errors.New("give the party a name")
	}
	x.mu.Lock()
	busy, after := x.st.HubParty != "", x.st.HubSeq
	x.mu.Unlock()
	if busy {
		return "", errors.New("this PC already hosts a party")
	}
	// the hub keeps old events: a join_request from an earlier party must not turn up in this one
	seq, err := x.hub.SkipEvents(ctx, after)
	if err != nil {
		return "", err
	}
	priv, pub, err := tunnel.GenKey()
	if err != nil {
		return "", err
	}
	var r struct {
		Party string `json:"party"`
		Code  string `json:"code"`
		Relay string `json:"relay"`
		Max   int    `json:"max"`
	}
	if err := x.hub.Call(ctx, "POST", "/v1/party", map[string]any{"host_pub": pub, "name": name, "max": MaxBoxes},
		&r); err != nil {
		return "", err
	}
	if r.Party == "" || !hub.IsCode(r.Code) {
		return "", errors.New("bad answer from the hub")
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.st = State{HubParty: r.Party, Code: r.Code, Name: name, Priv: priv, Pub: pub, Max: r.Max,
		RelayName: cleanRelay(r.Relay), HubSeq: seq, Created: fnow(x.now())}
	x.fix()
	x.notes = nil
	x.rt = map[int]*memberRT{}
	x.hubOnline, x.hubErr = true, "" // the hub just answered
	x.save()
	x.note("Party %s started; share the invite code %s", name, r.Code)
	return "Your party is open. Send your friends the invite code.", nil
}

// Run keeps the party going until ctx ends.
func (x *Host) Run(ctx context.Context) {
	go x.events(ctx)
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		x.step()
		select {
		case <-ctx.Done():
			x.mu.Lock()
			if x.gw != nil {
				x.save() // the leases
			}
			x.teardownLocked()
			x.mu.Unlock()
			return
		case <-t.C:
		}
	}
}

func (x *Host) step() {
	x.mu.Lock()
	defer x.mu.Unlock()
	now := x.now()
	if x.st.HubParty == "" {
		x.teardownLocked()
		return
	}
	if x.st.ClosingAt > 0 && now.Sub(tof(x.st.ClosingAt)) > kickGrace {
		x.teardownLocked()
		x.st = State{HubSeq: x.st.HubSeq}
		x.fix()
		x.save()
		x.note("Party closed")
		return
	}
	if x.tun == nil {
		if err := x.startLocked(); err != nil {
			if x.tunErr != err.Error() {
				x.logf("host: cannot start the party network: %v", err)
			}
			x.tunErr = err.Error()
			x.teardownLocked()
			return
		}
		x.tunErr = ""
	}
	changed := false
	for id, m := range x.st.Members {
		if m.KickedAt > 0 && now.Sub(tof(m.KickedAt)) > kickGrace {
			_ = x.tun.RemovePeer(m.Pub)
			delete(x.st.Members, id)
			x.st.Revoked = append(x.st.Revoked, m.Pub)
			if len(x.st.Revoked) > 50 {
				x.st.Revoked = x.st.Revoked[len(x.st.Revoked)-50:]
			}
			changed = true
		}
	}
	for pub, at := range x.unpeer {
		if now.Sub(at) > 2*time.Second {
			_ = x.tun.RemovePeer(pub)
			delete(x.unpeer, pub)
		}
	}
	if changed || x.leasesNew {
		x.leasesNew = false
		x.save()
	}
}

// startLocked brings up the tunnel, the gateway and every member's peer and port, and only then the control port.
func (x *Host) startLocked() error {
	tun, err := tunnel.StartHost(x.st.Priv, x.logf)
	if err != nil {
		return err
	}
	x.tun = tun
	tun.OnFrame = x.fromMember
	x.gw = gateway.New(x.st.Leases)
	gw := x.gw
	gw.Out = func(f []byte) { x.sw.Input(gw, f) }
	gw.OnChange = func() {
		x.mu.Lock()
		x.leasesNew = true
		x.mu.Unlock()
	}
	x.sw.Add(gw)
	x.sw.ClampMSS = mss
	for sid, m := range x.st.Members {
		id, _ := strconv.Atoi(sid)
		if err := x.addMemberLocked(id, m); err != nil {
			return err
		}
	}
	if err := tun.Serve(x.control); err != nil {
		return err
	}
	x.logf("host: party network up (%d members)", len(x.st.Members))
	return nil
}

func (x *Host) teardownLocked() {
	for id := range x.ports {
		x.removePortLocked(id)
	}
	if x.tun != nil {
		x.tun.Close()
		x.tun = nil
	}
	if x.gw != nil {
		x.sw.Remove(x.gw)
		x.gw = nil
		x.sw.ClampMSS = 0
	}
	x.unpeer = map[string]time.Time{}
}

func (x *Host) endpoint(m *Member) (string, error) {
	host := m.RelayHost
	if host == "" { // the hub's own relay
		if x.resolved == "" {
			ips, err := net.DefaultResolver.LookupIP(context.Background(), "ip4", x.hub.Host())
			if err != nil || len(ips) == 0 {
				return "", fmt.Errorf("cannot resolve the hub %s", x.hub.Host())
			}
			x.resolved = ips[0].String()
		}
		host = x.resolved
	}
	return net.JoinHostPort(host, strconv.Itoa(m.RelayPort)), nil
}

// addMemberLocked gives a member its WireGuard peer and, unless it was kicked, its switch port.
func (x *Host) addMemberLocked(id int, m *Member) error {
	ep, err := x.endpoint(m)
	if err != nil {
		return err
	}
	if err := x.tun.SetPeer(id, m.Pub, ep); err != nil {
		return err
	}
	if m.KickedAt == 0 && x.ports[id] == nil {
		p := &memberPort{x: x, id: id}
		x.ports[id] = p
		x.sw.AddGuarded(p, sw.NewGuard(gateway.IP, gateway.MAC))
	}
	return nil
}

func (x *Host) removePortLocked(id int) {
	if p := x.ports[id]; p != nil {
		x.sw.Remove(p)
		delete(x.ports, id)
	}
}

func (x *Host) fromMember(id int, f []byte) {
	x.mu.Lock()
	p := x.ports[id]
	x.mu.Unlock()
	if p != nil {
		x.sw.Input(p, f)
	}
}

// control answers a member's request on 172.30.98.1:7999 (netkey/lan.py handle_control).
func (x *Host) control(id int, msg map[string]any) map[string]any {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.st.HubParty == "" {
		return map[string]any{"status": "closed"}
	}
	if p, _ := msg["proto"].(float64); p != tunnel.PartyProto {
		return map[string]any{"status": "rejected", "reason": "different NetKey version; update both"}
	}
	m := x.st.Members[strconv.Itoa(id)]
	if pub, _ := msg["pub"].(string); m == nil || m.Pub != pub {
		return map[string]any{"status": "unknown"}
	}
	if m.KickedAt > 0 {
		return map[string]any{"status": "kicked"}
	}
	if x.st.ClosingAt > 0 {
		return map[string]any{"status": "closed"}
	}
	switch msg["op"] {
	case "leave":
		x.dropMemberLocked(id, m)
		x.save()
		x.note("%s left the party", m.Name)
		return map[string]any{"status": "left"}
	case "hello":
		if n, _ := msg["name"].(string); member.CleanName(n) != "" && member.CleanName(n) != m.Name {
			m.Name = member.CleanName(n)
			x.save()
		}
		r := x.rt[id]
		if r == nil {
			r = &memberRT{}
			x.rt[id] = r
		}
		if rtt, ok := msg["rtt"].(float64); ok && rtt >= 0 && rtt < 60000 {
			r.rtt = rtt
		}
		r.hello = x.now()
		out := map[string]any{"status": "ok", "party": x.viewLocked()}
		if r.warning != "" && x.now().Sub(r.warnAt) < warnFor {
			out["warning"] = r.warning
		}
		return out
	}
	return map[string]any{"status": "error", "error": "unknown op"}
}

// dropMemberLocked removes a member that left; its key goes a moment later, after the reply got through.
func (x *Host) dropMemberLocked(id int, m *Member) {
	x.removePortLocked(id)
	delete(x.st.Members, strconv.Itoa(id))
	delete(x.rt, id)
	x.unpeer[m.Pub] = x.now()
}

func (x *Host) viewLocked() map[string]any {
	ms := []map[string]any{}
	for _, id := range x.idsLocked() {
		if m := x.st.Members[strconv.Itoa(id)]; m.KickedAt == 0 {
			ms = append(ms, map[string]any{"id": id, "name": m.Name})
		}
	}
	return map[string]any{"name": x.st.Name, "share_internet": false, "share_files": false, "members": ms}
}

func (x *Host) idsLocked() []int {
	ids := []int{}
	for sid := range x.st.Members {
		id, _ := strconv.Atoi(sid)
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

func (x *Host) events(ctx context.Context) {
	backoff := 2 * time.Second
	check := true // ask the hub whether the party still exists: when this starts and after every outage
	pause := func(d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	for ctx.Err() == nil {
		x.mu.Lock()
		after, party := x.st.HubSeq, x.st.HubParty
		if x.recheck {
			check, x.recheck = true, false
		}
		x.mu.Unlock()
		if party == "" {
			if !pause(time.Second) {
				return
			}
			continue
		}
		var evs []hub.Event
		var err error
		if check {
			// the waiting events first (they say why: rejected, kicked, closed), then the hub's state
			if evs, err = x.hub.EventsNow(ctx, after); err == nil {
				for _, e := range evs {
					x.handle(ctx, e)
				}
				at := x.now()
				var s hub.BoxState
				if s, err = x.hub.State(ctx); err == nil {
					check, backoff = false, 2*time.Second
					x.checkState(party, at, s)
					continue
				}
			}
		} else {
			evs, err = x.hub.Events(ctx, after)
		}
		x.mu.Lock()
		if err != nil {
			x.hubOnline, x.hubErr = false, err.Error()
			x.mu.Unlock()
			check = true
			if !pause(backoff) {
				return
			}
			backoff = min(backoff*2, time.Minute)
			continue
		}
		x.hubOnline, x.hubErr, backoff = true, "", 2*time.Second
		x.mu.Unlock()
		for _, e := range evs {
			x.handle(ctx, e)
		}
	}
}

// checkState ends the party when the hub no longer has it (asked at `at`, while hosting `party`).
func (x *Host) checkState(party string, at time.Time, s hub.BoxState) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.hubOnline, x.hubErr = true, ""
	if !hub.KnownRole(s.Role) || x.st.HubParty != party || x.st.ClosingAt > 0 || tof(x.st.Created).After(at) {
		return // another party by now, closing anyway, or begun after the hub was asked
	}
	if s.Role == "host" && s.Party == party {
		return
	}
	x.logf("host: the hub has no party %s for this PC (it says %q)", party, s.Role)
	x.teardownLocked()
	x.st = State{HubSeq: x.st.HubSeq}
	x.fix()
	x.save()
	x.note("The hub closed this party while this PC was away. Start a new party to get a new invite code.")
}

// call is hub.Call for the party's own requests: a 404 (the hub has no such party) makes the event loop check.
func (x *Host) call(ctx context.Context, method, path string, body, out any) error {
	err := x.hub.Call(ctx, method, path, body, out)
	if hub.NotFound(err) {
		x.mu.Lock()
		x.recheck = true
		x.mu.Unlock()
	}
	return err
}

func (x *Host) handle(ctx context.Context, e hub.Event) {
	x.mu.Lock()
	if e.Seq > x.st.HubSeq {
		x.st.HubSeq = e.Seq
	}
	if x.st.HubParty == "" || e.Party != x.st.HubParty {
		x.save()
		x.mu.Unlock()
		return // an old event for a previous party
	}
	auto := false
	switch e.Type {
	case "join_request":
		pub, name, box := e.Pub, member.CleanName(e.Name), e.Box
		if !validKey(pub) || len(box) > 32 || x.st.ClosingAt > 0 {
			break
		}
		if x.revokedLocked(pub) || x.memberByPubLocked(pub) != "" {
			break
		}
		if x.st.Pending[pub] == nil && len(x.st.Pending) >= maxPending {
			break
		}
		if name == "" {
			name = "Player"
		}
		x.st.Pending[pub] = &Pending{Name: name, Box: box, Since: fnow(x.now())}
		x.note("%s asks to join", name)
		auto = x.st.Auto || e.PreApproved
	case "left":
		for sid, m := range x.st.Members {
			if m.Box != "" && m.Box == e.Box {
				id, _ := strconv.Atoi(sid)
				x.dropMemberLocked(id, m)
				x.note("%s left the party", m.Name)
			}
		}
		for pub, p := range x.st.Pending {
			if p.Box == e.Box {
				delete(x.st.Pending, pub)
			}
		}
	case "relay_moved":
		if e.RelayPort < 1 || e.RelayPort > 65535 || (e.RelayHost != "" && net.ParseIP(e.RelayHost).To4() == nil) {
			break
		}
		for sid, m := range x.st.Members {
			if m.Box != "" && m.Box == e.Box {
				m.RelayPort, m.RelayHost, m.RelayName = e.RelayPort, e.RelayHost, cleanRelay(e.Relay)
				id, _ := strconv.Atoi(sid)
				if x.tun != nil {
					if err := x.addMemberLocked(id, m); err != nil {
						x.logf("host: moving %s to the new relay: %v", m.Name, err)
					}
				}
				x.st.RelayName = m.RelayName
			}
		}
	}
	x.save()
	pub := e.Pub
	x.mu.Unlock()
	if auto {
		if _, err := x.Approve(ctx, pub); err != nil {
			x.mu.Lock()
			x.note("Could not let a player in: %v", err)
			x.mu.Unlock()
		}
	}
}

func (x *Host) revokedLocked(pub string) bool {
	for _, r := range x.st.Revoked {
		if r == pub {
			return true
		}
	}
	return false
}

func (x *Host) memberByPubLocked(pub string) string {
	for sid, m := range x.st.Members {
		if m.Pub == pub {
			return sid
		}
	}
	return ""
}

// Approve lets a pending player in.
func (x *Host) Approve(ctx context.Context, pub string) (string, error) {
	x.mu.Lock()
	p := x.st.Pending[pub]
	if p == nil {
		x.mu.Unlock()
		return "", errors.New("no such join request (it may have been withdrawn)")
	}
	id := 0
	for i := 1; i < x.st.Max; i++ {
		if x.st.Members[strconv.Itoa(i)] == nil && !x.approving[i] {
			id = i
			break
		}
	}
	if id == 0 {
		x.mu.Unlock()
		return "", errors.New("the party is full")
	}
	x.approving[id] = true
	x.mu.Unlock()
	var r struct {
		RelayPort int    `json:"relay_port"`
		RelayHost string `json:"relay_host"`
		Relay     string `json:"relay"`
	}
	err := x.call(ctx, "POST", "/v1/party/approve", map[string]any{"box": p.Box, "member_id": id}, &r)
	x.mu.Lock()
	defer x.mu.Unlock()
	delete(x.approving, id)
	if err != nil {
		return "", err
	}
	if r.RelayPort < 1 || r.RelayPort > 65535 || (r.RelayHost != "" && net.ParseIP(r.RelayHost).To4() == nil) {
		return "", errors.New("bad approval answer from the hub")
	}
	m := &Member{Pub: pub, Name: p.Name, Box: p.Box, RelayPort: r.RelayPort, RelayHost: r.RelayHost,
		RelayName: cleanRelay(r.Relay), Joined: fnow(x.now())}
	x.st.Members[strconv.Itoa(id)] = m
	delete(x.st.Pending, pub)
	x.save() // before the peer exists: its first hello must find it (Review 8)
	if x.tun != nil {
		if err := x.addMemberLocked(id, m); err != nil {
			x.logf("host: adding %s: %v", m.Name, err)
		}
	}
	x.note("%s joined as player %d", m.Name, id)
	return m.Name + " joined the party", nil
}

// Reject turns a join request down.
func (x *Host) Reject(ctx context.Context, pub string) (string, error) {
	x.mu.Lock()
	p := x.st.Pending[pub]
	if p == nil {
		x.mu.Unlock()
		return "", errors.New("no such join request")
	}
	delete(x.st.Pending, pub)
	x.st.Revoked = append(x.st.Revoked, pub)
	x.save()
	x.mu.Unlock()
	if err := x.call(ctx, "POST", "/v1/party/reject", map[string]any{"box": p.Box}, nil); err != nil {
		x.logf("host: hub reject: %v", err)
	}
	return "Turned down " + p.Name, nil
}

// Kick removes a member: its port goes now, its key after the grace (so it hears why).
func (x *Host) Kick(ctx context.Context, id int) (string, error) {
	x.mu.Lock()
	m := x.st.Members[strconv.Itoa(id)]
	if m == nil || m.KickedAt > 0 {
		x.mu.Unlock()
		return "", errors.New("no such player")
	}
	m.KickedAt = fnow(x.now())
	x.removePortLocked(id)
	delete(x.rt, id)
	x.save()
	x.note("Removed %s", m.Name)
	box, name := m.Box, m.Name
	x.mu.Unlock()
	if box != "" {
		if err := x.call(ctx, "POST", "/v1/party/kick", map[string]any{"box": box}, nil); err != nil {
			x.logf("host: hub kick: %v", err) // the host already enforces it; this only informs the hub
		}
	}
	return "Removed " + name, nil
}

// Regenerate replaces the invite code (the old one stops working; members stay).
func (x *Host) Regenerate(ctx context.Context) (string, error) {
	if !x.Active() {
		return "", errors.New("not hosting a party")
	}
	var r struct {
		Code string `json:"code"`
	}
	if err := x.call(ctx, "POST", "/v1/party/regenerate", map[string]any{}, &r); err != nil {
		return "", err
	}
	if !hub.IsCode(r.Code) {
		return "", errors.New("bad answer from the hub")
	}
	x.mu.Lock()
	x.st.Code = r.Code
	x.save()
	x.mu.Unlock()
	return "New invite code made; the old one no longer works", nil
}

// SetAuto turns letting everyone with the code in without asking on or off.
func (x *Host) SetAuto(on bool) {
	x.mu.Lock()
	x.st.Auto = on
	x.save()
	x.mu.Unlock()
}

// Close ends the party: members hear "closed" for a few seconds, then everything goes.
func (x *Host) Close(ctx context.Context) (string, error) {
	x.mu.Lock()
	if x.st.HubParty == "" {
		x.mu.Unlock()
		return "", errors.New("not hosting a party")
	}
	if x.st.ClosingAt == 0 {
		x.st.ClosingAt = fnow(x.now())
	}
	x.st.Pending = map[string]*Pending{}
	x.save()
	x.mu.Unlock()
	if err := x.hub.Call(ctx, "POST", "/v1/party/close", map[string]any{}, nil); err != nil {
		x.logf("host: hub close: %v", err)
	}
	return "Closing the party; the players are told within a few seconds", nil
}

// Conflict records a duplicate MAC from a member's port (the switch dropped its frames).
func (x *Host) Conflict(mac [6]byte, owner, from string) {
	if !strings.HasPrefix(from, "m") {
		return
	}
	id, err := strconv.Atoi(from[1:])
	if err != nil {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	r := x.rt[id]
	if r == nil {
		r = &memberRT{}
		x.rt[id] = r
	}
	r.warning = fmt.Sprintf("Another machine in the party already uses the network address "+
		"%02X:%02X:%02X:%02X:%02X:%02X, so this one can't be on the party. Give it its own MAC address "+
		"(macaddr in dosbox-x.conf, or the VM's network settings).", mac[0], mac[1], mac[2], mac[3], mac[4], mac[5])
	r.warnAt = x.now()
}

// MemberStatus is one player for the app.
type MemberStatus struct {
	ID      int     `json:"id"`
	Name    string  `json:"name"`
	Online  bool    `json:"online"`
	RTTms   float64 `json:"rtt_ms"`
	Since   float64 `json:"since"`
	MACs    int     `json:"macs"`
	Relay   string  `json:"relay"`
	Warning string  `json:"warning"`
	Words   string  `json:"key_check"`
}

// PendingStatus is one join request for the app.
type PendingStatus struct {
	Pub   string  `json:"pub"`
	Name  string  `json:"name"`
	Since float64 `json:"since"`
	Words string  `json:"key_check"` // the joiner sees the same words
}

// Status is a snapshot for the app.
type Status struct {
	Active    bool            `json:"active"`
	Closing   bool            `json:"closing"`
	Name      string          `json:"name"`
	Code      string          `json:"code"`
	Relay     string          `json:"relay"`
	Max       int             `json:"max"`
	Auto      bool            `json:"auto"`
	Members   []MemberStatus  `json:"members"`
	Pending   []PendingStatus `json:"pending"`
	Leases    int             `json:"leases"`
	Error     string          `json:"error"`
	HubOnline bool            `json:"hub_online"`
	HubError  string          `json:"hub_error"`
	Created   float64         `json:"created"`
	Notes     []string        `json:"notes"`
}

// Status returns a snapshot.
func (x *Host) Status() Status {
	x.mu.Lock()
	defer x.mu.Unlock()
	s := Status{Active: x.st.HubParty != "", Closing: x.st.ClosingAt > 0, Name: x.st.Name, Code: x.st.Code,
		Relay: x.st.RelayName, Max: x.st.Max, Auto: x.st.Auto, Members: []MemberStatus{}, Pending: []PendingStatus{},
		Error: x.tunErr, HubOnline: x.hubOnline, HubError: x.hubErr, Created: x.st.Created,
		Notes: append([]string(nil), x.notes...)}
	if !s.Active {
		return s
	}
	var hs map[string]time.Time
	if x.tun != nil {
		hs = x.tun.Handshakes()
	}
	if x.gw != nil {
		s.Leases = len(x.gw.Active())
	}
	now := x.now()
	for _, id := range x.idsLocked() {
		m := x.st.Members[strconv.Itoa(id)]
		if m.KickedAt > 0 {
			continue
		}
		ms := MemberStatus{ID: id, Name: m.Name, Since: m.Joined, Relay: m.RelayName, Words: hub.VerifyWords(m.Pub)}
		if t, ok := hs[m.Pub]; ok && now.Sub(t) < onlineFor {
			ms.Online = true
		}
		if r := x.rt[id]; r != nil {
			ms.RTTms = r.rtt
			if r.warning != "" && now.Sub(r.warnAt) < warnFor {
				ms.Warning = r.warning
			}
		}
		if p := x.ports[id]; p != nil {
			ms.MACs, _ = x.sw.GuardInfo(p)
		}
		s.Members = append(s.Members, ms)
	}
	for pub, p := range x.st.Pending {
		s.Pending = append(s.Pending, PendingStatus{Pub: pub, Name: p.Name, Since: p.Since, Words: hub.VerifyWords(pub)})
	}
	sort.Slice(s.Pending, func(i, j int) bool { return s.Pending[i].Since < s.Pending[j].Since })
	return s
}

func cleanRelay(s string) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len() < 32 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-._", r)) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// memberPort is a member's side of the switch.
type memberPort struct {
	x  *Host
	id int
}

func (p *memberPort) Name() string { return "m" + strconv.Itoa(p.id) }
func (p *memberPort) Send(f []byte) error {
	p.x.mu.Lock()
	t := p.x.tun
	p.x.mu.Unlock()
	if t == nil {
		return nil
	}
	return t.Send(p.id, f)
}
