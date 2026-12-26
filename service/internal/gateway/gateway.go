// Package gateway is the party's gateway station when this PC hosts: a virtual machine on the switch at 10.99.0.1
// (like a host box's br-retro address) that answers ARP and ping and hands out addresses by DHCP. It is a station,
// not a router: it forwards nothing, and its DHCP offers carry no router and no DNS server, so a VM with a second
// adapter for the internet keeps using that one (docs/design-hosting.md, Review 1).
//
// DHCP follows the box's dnsmasq setup (netkey/lan.py dnsmasq_cmd): pool .100-.250, 10-minute leases, replies always
// broadcast (old DOS and Win9x clients miss unicast offers), a MAC gets its last address back. Before offering an
// address nobody holds, the gateway asks for it by ARP and skips it if anyone answers.
package gateway

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"sort"
	"sync"
	"time"
)

var (
	IP        = netip.MustParseAddr("10.99.0.1")
	Broadcast = netip.MustParseAddr("10.99.0.255")
	MAC       = [6]byte{0x02, 0x4e, 0x4b, 0x00, 0x00, 0x01}
	poolFirst = 100
	poolLast  = 250
)

const (
	LeaseTime = 10 * time.Minute
	offerHold = 30 * time.Second // an offered address is kept for the client this long
	takenFor  = 10 * time.Minute // a declined address, or one seen in use by another MAC
	maxOffers = 64               // DHCP offers being worked out at once (each waits for an ARP probe)
)

// Lease is a saved DHCP lease (kept with the party, so a restart doesn't hand out addresses still in use).
type Lease struct {
	MAC     string `json:"mac"`
	IP      string `json:"ip"`
	Expires int64  `json:"expires"`
}

type lease struct {
	ip  netip.Addr
	exp time.Time
}

type seen struct {
	mac [6]byte
	at  time.Time
}

// Gateway is the station; plug it into the switch and set Out.
type Gateway struct {
	Out       func(frame []byte) // to the switch
	OnChange  func()             // leases changed (save them)
	ProbeWait time.Duration      // how long to wait for an answer to the ARP probe

	mu       sync.Mutex
	leases   map[[6]byte]*lease
	declined map[netip.Addr]time.Time
	seen     map[netip.Addr]seen
	offers   chan struct{} // one slot per offer in progress
	tokens   float64
	tokAt    time.Time
	now      func() time.Time
}

// New returns a gateway with saved leases.
func New(saved []Lease) *Gateway {
	g := &Gateway{leases: map[[6]byte]*lease{}, declined: map[netip.Addr]time.Time{}, seen: map[netip.Addr]seen{},
		offers: make(chan struct{}, maxOffers), now: time.Now, ProbeWait: 500 * time.Millisecond}
	for _, l := range saved {
		var m [6]byte
		ip, err := netip.ParseAddr(l.IP)
		if _, e := fmt.Sscanf(l.MAC, "%02x:%02x:%02x:%02x:%02x:%02x", &m[0], &m[1], &m[2], &m[3], &m[4], &m[5]); e != nil ||
			err != nil || !inPool(ip) {
			continue
		}
		g.leases[m] = &lease{ip, time.Unix(l.Expires, 0)}
	}
	return g
}

func (g *Gateway) Name() string { return "gateway" }

// Leases returns the leases for saving.
func (g *Gateway) Leases() []Lease {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := []Lease{}
	for m, l := range g.leases {
		out = append(out, Lease{MAC: macStr(m), IP: l.ip.String(), Expires: l.exp.Unix()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].IP < out[j].IP })
	return out
}

// Active returns the current leases: address → MAC.
func (g *Gateway) Active() map[string]string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := map[string]string{}
	now := g.now()
	for m, l := range g.leases {
		if l.exp.After(now) {
			out[l.ip.String()] = macStr(m)
		}
	}
	return out
}

func macStr(m [6]byte) string {
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", m[0], m[1], m[2], m[3], m[4], m[5])
}

func inPool(ip netip.Addr) bool {
	if !ip.Is4() {
		return false
	}
	a := ip.As4()
	return a[0] == 10 && a[1] == 99 && a[2] == 0 && int(a[3]) >= poolFirst && int(a[3]) <= poolLast
}

func poolIP(i int) netip.Addr { return netip.AddrFrom4([4]byte{10, 99, 0, byte(i)}) }

// Send takes a frame from the switch (broadcasts and frames for the gateway's MAC).
func (g *Gateway) Send(f []byte) error {
	if len(f) < 14 {
		return nil
	}
	dst := [6]byte(f[0:6])
	if dst != MAC && dst[0]&1 == 0 {
		return nil
	}
	src := [6]byte(f[6:12])
	switch binary.BigEndian.Uint16(f[12:14]) {
	case 0x0806:
		g.arp(f, src)
	case 0x0800:
		g.ipv4(f, src, dst)
	}
	return nil
}

// note remembers who uses a pool address; only those matter for DHCP.
func (g *Gateway) note(ip netip.Addr, mac [6]byte) {
	if inPool(ip) {
		g.seen[ip] = seen{mac, g.now()}
	}
}

func (g *Gateway) arp(f []byte, src [6]byte) {
	if len(f) < 42 {
		return
	}
	a := f[14:]
	if binary.BigEndian.Uint16(a[0:]) != 1 || binary.BigEndian.Uint16(a[2:]) != 0x0800 || a[4] != 6 || a[5] != 4 {
		return
	}
	op := binary.BigEndian.Uint16(a[6:])
	sha := [6]byte(a[8:14])
	spa := netip.AddrFrom4([4]byte(a[14:18]))
	tpa := netip.AddrFrom4([4]byte(a[24:28]))
	g.mu.Lock()
	g.note(spa, sha)
	g.mu.Unlock()
	if op == 1 && tpa == IP {
		g.out(eth(sha, MAC, 0x0806, arpPacket(2, MAC, IP, sha, spa)))
	}
}

func arpPacket(op uint16, sha [6]byte, spa netip.Addr, tha [6]byte, tpa netip.Addr) []byte {
	a := make([]byte, 28)
	binary.BigEndian.PutUint16(a[0:], 1)
	binary.BigEndian.PutUint16(a[2:], 0x0800)
	a[4], a[5] = 6, 4
	binary.BigEndian.PutUint16(a[6:], op)
	copy(a[8:14], sha[:])
	s, t := spa.As4(), tpa.As4()
	copy(a[14:18], s[:])
	copy(a[18:24], tha[:])
	copy(a[24:28], t[:])
	return a
}

func (g *Gateway) out(f []byte) {
	if g.Out != nil {
		g.Out(f)
	}
}

func (g *Gateway) ipv4(f []byte, src, dst [6]byte) {
	ip := f[14:]
	if len(ip) < 20 || ip[0]>>4 != 4 {
		return
	}
	ihl := int(ip[0]&0x0f) * 4
	total := int(binary.BigEndian.Uint16(ip[2:]))
	if ihl < 20 || total < ihl || total > len(ip) {
		return
	}
	ip = ip[:total]
	if binary.BigEndian.Uint16(ip[6:])&0x3fff != 0 { // fragments: nothing here needs them
		return
	}
	sip, dip := netip.AddrFrom4([4]byte(ip[12:16])), netip.AddrFrom4([4]byte(ip[16:20]))
	g.mu.Lock()
	g.note(sip, src)
	g.mu.Unlock()
	switch ip[9] {
	case 1:
		if dip == IP && dst == MAC {
			g.ping(ip[ihl:], sip, src)
		}
	case 17:
		u := ip[ihl:]
		if len(u) >= 8 && binary.BigEndian.Uint16(u[2:]) == 67 && binary.BigEndian.Uint16(u[0:]) == 68 {
			g.dhcp(u[8:])
		}
	}
}

func (g *Gateway) ping(icmp []byte, sip netip.Addr, smac [6]byte) {
	if len(icmp) < 8 || icmp[0] != 8 || csum(icmp) != 0 {
		return
	}
	g.mu.Lock()
	now := g.now()
	g.tokens = min(5, g.tokens+now.Sub(g.tokAt).Seconds()*5)
	g.tokAt = now
	ok := g.tokens >= 1
	if ok {
		g.tokens--
	}
	g.mu.Unlock()
	if !ok {
		return
	}
	r := append([]byte(nil), icmp...)
	r[0] = 0
	r[2], r[3] = 0, 0
	binary.BigEndian.PutUint16(r[2:], csum(r))
	g.out(eth(smac, MAC, 0x0800, ipv4(IP, sip, 1, r)))
}

// DHCP message types
const (
	discover = 1
	offer    = 2
	request  = 3
	decline  = 4
	ack      = 5
	nak      = 6
	release  = 7
	inform   = 8
)

type dhcpMsg struct {
	typ      byte
	xid      uint32
	flags    uint16
	ciaddr   netip.Addr
	giaddr   [4]byte
	chaddr   [16]byte
	mac      [6]byte
	reqIP    netip.Addr
	serverID netip.Addr
}

func parseDHCP(d []byte) (dhcpMsg, bool) {
	var m dhcpMsg
	if len(d) < 240 || d[0] != 1 || d[1] != 1 || d[2] != 6 || binary.BigEndian.Uint32(d[236:]) != 0x63825363 {
		return m, false
	}
	m.xid = binary.BigEndian.Uint32(d[4:])
	m.flags = binary.BigEndian.Uint16(d[10:])
	m.ciaddr = netip.AddrFrom4([4]byte(d[12:16]))
	m.giaddr = [4]byte(d[24:28])
	m.chaddr = [16]byte(d[28:44])
	m.mac = [6]byte(d[28:34])
	opts := d[240:]
	for i := 0; i < len(opts); {
		code := opts[i]
		if code == 255 {
			break
		}
		if code == 0 {
			i++
			continue
		}
		if i+1 >= len(opts) || i+2+int(opts[i+1]) > len(opts) {
			break
		}
		v := opts[i+2 : i+2+int(opts[i+1])]
		switch {
		case code == 53 && len(v) == 1:
			m.typ = v[0]
		case code == 50 && len(v) == 4:
			m.reqIP = netip.AddrFrom4([4]byte(v))
		case code == 54 && len(v) == 4:
			m.serverID = netip.AddrFrom4([4]byte(v))
		}
		i += 2 + len(v)
	}
	return m, m.typ != 0
}

func (g *Gateway) dhcp(d []byte) {
	m, ok := parseDHCP(d)
	if !ok || m.mac[0]&1 != 0 {
		return
	}
	switch m.typ {
	case discover:
		select {
		case g.offers <- struct{}{}:
			go func() {
				defer func() { <-g.offers }()
				g.offer(m)
			}()
		default: // busy: the PC asks again in a few seconds
		}
	case request:
		g.request(m)
	case release:
		g.mu.Lock()
		if l := g.leases[m.mac]; l != nil && l.ip == m.ciaddr {
			l.exp = g.now() // kept, so this MAC gets the same address next time
		}
		g.mu.Unlock()
		g.changed()
	case decline:
		g.mu.Lock()
		if inPool(m.reqIP) {
			g.declined[m.reqIP] = g.now()
		}
		delete(g.leases, m.mac)
		g.mu.Unlock()
		g.changed()
	case inform:
		g.reply(m, ack, netip.IPv4Unspecified(), false)
	}
}

func (g *Gateway) changed() {
	if g.OnChange != nil {
		g.OnChange()
	}
}

// takenLocked: ip is held by someone other than mac (a lease, a decline, or seen in use).
func (g *Gateway) takenLocked(ip netip.Addr, mac [6]byte) bool {
	now := g.now()
	for m, l := range g.leases {
		if m != mac && l.ip == ip && l.exp.After(now) {
			return true
		}
	}
	if t, ok := g.declined[ip]; ok && now.Sub(t) < takenFor {
		return true
	}
	if s, ok := g.seen[ip]; ok && s.mac != mac && now.Sub(s.at) < takenFor {
		return true
	}
	return false
}

// chooseLocked picks an address for mac (and whether it needs an ARP probe first).
func (g *Gateway) chooseLocked(mac [6]byte, requested netip.Addr) (netip.Addr, bool) {
	now := g.now()
	if l := g.leases[mac]; l != nil && !g.takenLocked(l.ip, mac) {
		return l.ip, !l.exp.After(now)
	}
	if inPool(requested) && !g.takenLocked(requested, mac) && !g.leasedToOtherLocked(requested, mac) {
		return requested, true
	}
	used := map[netip.Addr]bool{}
	for _, l := range g.leases {
		used[l.ip] = true
	}
	for i := poolFirst; i <= poolLast; i++ {
		if ip := poolIP(i); !used[ip] && !g.takenLocked(ip, mac) {
			return ip, true
		}
	}
	// the pool is full of remembered leases: reuse the one that ran out longest ago
	var best [6]byte
	var bestL *lease
	for m, l := range g.leases {
		if m != mac && !l.exp.After(now) && !g.takenLocked(l.ip, mac) && (bestL == nil || l.exp.Before(bestL.exp)) {
			best, bestL = m, l
		}
	}
	if bestL == nil {
		return netip.Addr{}, false
	}
	delete(g.leases, best)
	return bestL.ip, true
}

func (g *Gateway) leasedToOtherLocked(ip netip.Addr, mac [6]byte) bool {
	for m, l := range g.leases {
		if m != mac && l.ip == ip {
			return true
		}
	}
	return false
}

func (g *Gateway) offer(m dhcpMsg) {
	for try := 0; try < 3; try++ {
		g.mu.Lock()
		ip, probe := g.chooseLocked(m.mac, m.reqIP)
		g.mu.Unlock()
		if !ip.IsValid() {
			return // the pool is full
		}
		if probe {
			asked := g.now()
			g.out(eth([6]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, MAC, 0x0806,
				arpPacket(1, MAC, IP, [6]byte{}, ip)))
			time.Sleep(g.ProbeWait)
			g.mu.Lock()
			s, ok := g.seen[ip]
			inUse := ok && s.mac != m.mac && !s.at.Before(asked)
			if inUse {
				g.declined[ip] = g.now()
			}
			g.mu.Unlock()
			if inUse {
				continue
			}
		}
		g.mu.Lock()
		l := g.leases[m.mac]
		if l == nil || l.ip != ip {
			l = &lease{ip: ip}
			g.leases[m.mac] = l
		}
		if hold := g.now().Add(offerHold); l.exp.Before(hold) {
			l.exp = hold
		}
		g.mu.Unlock()
		g.reply(m, offer, ip, true)
		return
	}
}

func (g *Gateway) request(m dhcpMsg) {
	if m.serverID.IsValid() && m.serverID != IP {
		return // the client chose another server's offer
	}
	ip := m.reqIP
	if !ip.IsValid() {
		ip = m.ciaddr // renewing or rebinding
	}
	g.mu.Lock()
	if !inPool(ip) || g.takenLocked(ip, m.mac) || g.leasedToOtherLocked(ip, m.mac) {
		g.mu.Unlock()
		g.reply(m, nak, netip.IPv4Unspecified(), false)
		return
	}
	g.leases[m.mac] = &lease{ip: ip, exp: g.now().Add(LeaseTime)}
	g.mu.Unlock()
	g.reply(m, ack, ip, true)
	g.changed()
}

func (g *Gateway) reply(m dhcpMsg, typ byte, yiaddr netip.Addr, withLease bool) {
	b := make([]byte, 240, 300)
	b[0], b[1], b[2] = 2, 1, 6
	binary.BigEndian.PutUint32(b[4:], m.xid)
	binary.BigEndian.PutUint16(b[10:], m.flags)
	if typ != nak {
		c := m.ciaddr.As4()
		copy(b[12:16], c[:])
	}
	y := yiaddr.As4()
	copy(b[16:20], y[:])
	copy(b[24:28], m.giaddr[:])
	copy(b[28:44], m.chaddr[:])
	binary.BigEndian.PutUint32(b[236:], 0x63825363)
	sid := IP.As4()
	b = append(b, 53, 1, typ, 54, 4, sid[0], sid[1], sid[2], sid[3])
	if typ != nak {
		bc := Broadcast.As4()
		b = append(b, 1, 4, 255, 255, 255, 0, 28, 4, bc[0], bc[1], bc[2], bc[3])
		if withLease {
			lt := uint32(LeaseTime / time.Second)
			b = append(b, 51, 4, 0, 0, 0, 0, 58, 4, 0, 0, 0, 0, 59, 4, 0, 0, 0, 0)
			n := len(b)
			binary.BigEndian.PutUint32(b[n-16:], lt)
			binary.BigEndian.PutUint32(b[n-10:], lt/2)
			binary.BigEndian.PutUint32(b[n-4:], lt*7/8)
		}
	}
	b = append(b, 255)
	for len(b) < 300 { // the BOOTP minimum; some old clients drop shorter replies
		b = append(b, 0)
	}
	bcast := [6]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	g.out(eth(bcast, MAC, 0x0800, ipv4(IP, netip.AddrFrom4([4]byte{255, 255, 255, 255}), 17, udp(67, 68, b))))
}

func eth(dst, src [6]byte, typ uint16, payload []byte) []byte {
	f := make([]byte, 14, 14+len(payload))
	copy(f[0:6], dst[:])
	copy(f[6:12], src[:])
	binary.BigEndian.PutUint16(f[12:], typ)
	f = append(f, payload...)
	for len(f) < 60 {
		f = append(f, 0)
	}
	return f
}

func csum(b []byte) uint16 {
	var s uint32
	for i := 0; i+1 < len(b); i += 2 {
		s += uint32(binary.BigEndian.Uint16(b[i:]))
	}
	if len(b)%2 == 1 {
		s += uint32(b[len(b)-1]) << 8
	}
	for s>>16 != 0 {
		s = s&0xffff + s>>16
	}
	return ^uint16(s)
}

func ipv4(src, dst netip.Addr, proto byte, payload []byte) []byte {
	h := make([]byte, 20, 20+len(payload))
	h[0] = 0x45
	binary.BigEndian.PutUint16(h[2:], uint16(20+len(payload)))
	h[8] = 64
	h[9] = proto
	s, d := src.As4(), dst.As4()
	copy(h[12:16], s[:])
	copy(h[16:20], d[:])
	binary.BigEndian.PutUint16(h[10:], csum(h))
	return append(h, payload...)
}

func udp(sport, dport uint16, payload []byte) []byte {
	u := make([]byte, 8, 8+len(payload))
	binary.BigEndian.PutUint16(u[0:], sport)
	binary.BigEndian.PutUint16(u[2:], dport)
	binary.BigEndian.PutUint16(u[4:], uint16(8+len(payload)))
	return append(u, payload...) // checksum 0: allowed for UDP over IPv4
}
