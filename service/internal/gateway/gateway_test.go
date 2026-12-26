package gateway

import (
	"context"
	"encoding/binary"
	"net/netip"
	"runtime"
	"sync"
	"testing"
	"time"

	"netkey.no/pc/internal/probe"
	"netkey.no/pc/internal/sw"
)

func TestTestPCGetsAnAddressAndPingsTheGateway(t *testing.T) {
	s := sw.New()
	g := New(nil)
	g.ProbeWait = 20 * time.Millisecond
	g.Out = func(f []byte) { s.Input(g, f) }
	s.Add(g)
	p := probe.New()
	p.Out = func(f []byte) { s.Input(p, f) }
	s.Add(p)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r, err := p.Run(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !inPool(r.Address) || r.Gateway.IsValid() && !r.Gateway.IsUnspecified() || r.DHCPServer != IP {
		t.Fatalf("address %v router %v server %v: want a pool address, no router, server 10.99.0.1", r.Address,
			r.Gateway, r.DHCPServer)
	}
	if r.PingSmall == 0 || r.PingFull == 0 {
		t.Fatalf("pings %v %v", r.PingSmall, r.PingFull)
	}
}

// client sends raw DHCP messages and collects the gateway's replies.
type client struct {
	mu  sync.Mutex
	got [][]byte
	g   *Gateway
	mac [6]byte
}

func (c *client) Name() string { return "client" }
func (c *client) Send(f []byte) error {
	c.mu.Lock()
	c.got = append(c.got, append([]byte(nil), f...))
	c.mu.Unlock()
	return nil
}

func (c *client) msg(typ byte, xid uint32, req, ciaddr netip.Addr) {
	b := make([]byte, 240)
	b[0], b[1], b[2] = 1, 1, 6
	binary.BigEndian.PutUint32(b[4:], xid)
	if ciaddr.IsValid() {
		a := ciaddr.As4()
		copy(b[12:16], a[:])
	}
	copy(b[28:34], c.mac[:])
	binary.BigEndian.PutUint32(b[236:], 0x63825363)
	b = append(b, 53, 1, typ)
	if req.IsValid() {
		a := req.As4()
		b = append(b, 50, 4, a[0], a[1], a[2], a[3])
	}
	b = append(b, 255)
	src := netip.IPv4Unspecified()
	if ciaddr.IsValid() {
		src = ciaddr
	}
	c.g.Send(eth([6]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, c.mac, 0x0800,
		ipv4(src, netip.AddrFrom4([4]byte{255, 255, 255, 255}), 17, udp(68, 67, b))))
}

// reply waits for a DHCP reply of type typ for xid and returns its yiaddr.
func (c *client) reply(t *testing.T, xid uint32, typ byte) netip.Addr {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		for i, f := range c.got {
			if len(f) < 14+20+8+240 || binary.BigEndian.Uint16(f[12:]) != 0x0800 || f[14+9] != 17 {
				continue
			}
			d := f[14+20+8:]
			if binary.BigEndian.Uint32(d[4:]) != xid {
				continue
			}
			for j := 240; j+2 < len(d); j += 2 + int(d[j+1]) {
				if d[j] == 53 && d[j+2] == typ {
					c.got = append(c.got[:i], c.got[i+1:]...)
					c.mu.Unlock()
					return netip.AddrFrom4([4]byte(d[16:20]))
				}
				if d[j] == 255 {
					break
				}
			}
		}
		c.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no DHCP reply type %d for %x", typ, xid)
	return netip.Addr{}
}

func newClient(g *Gateway, last byte) *client {
	return &client{g: g, mac: [6]byte{0x00, 0xa0, 0x24, 0, 0, last}}
}

func getLease(t *testing.T, c *client, xid uint32) netip.Addr {
	c.msg(discover, xid, netip.Addr{}, netip.Addr{})
	ip := c.reply(t, xid, offer)
	c.msg(request, xid, ip, netip.Addr{})
	if got := c.reply(t, xid, ack); got != ip {
		t.Fatalf("ack %v for offer %v", got, ip)
	}
	return ip
}

func setup() (*Gateway, *[]byte) {
	g := New(nil)
	g.ProbeWait = 10 * time.Millisecond
	return g, nil
}

func TestSameMACSameAddressAndLeasesSurviveARestart(t *testing.T) {
	g, _ := setup()
	a, b := newClient(g, 1), newClient(g, 2)
	g.Out = func(f []byte) { a.Send(f); b.Send(f) }
	ipA := getLease(t, a, 1)
	ipB := getLease(t, b, 2)
	if ipA == ipB || !inPool(ipA) || !inPool(ipB) {
		t.Fatalf("%v %v", ipA, ipB)
	}
	a.msg(release, 3, netip.Addr{}, ipA)
	time.Sleep(20 * time.Millisecond)
	if again := getLease(t, a, 4); again != ipA {
		t.Fatalf("a got %v after a release, want its old %v", again, ipA)
	}
	g2 := New(g.Leases()) // a restart
	g2.ProbeWait = 10 * time.Millisecond
	c := newClient(g2, 3)
	g2.Out = func(f []byte) { c.Send(f) }
	if ipC := getLease(t, c, 5); ipC == ipA || ipC == ipB {
		t.Fatalf("after a restart a new PC got %v, which is still leased", ipC)
	}
	// asking for another PC's address: NAK
	c.msg(request, 6, ipA, netip.Addr{})
	c.reply(t, 6, nak)
}

func TestARPProbeSkipsAnAddressInUse(t *testing.T) {
	g, _ := setup()
	g.ProbeWait = 100 * time.Millisecond
	static := [6]byte{0x00, 0xa0, 0x24, 9, 9, 9}
	first := poolIP(poolFirst)
	c := newClient(g, 1)
	g.Out = func(f []byte) {
		c.Send(f)
		// a PC with a fixed address answers the probe for the first pool address
		if binary.BigEndian.Uint16(f[12:]) == 0x0806 && binary.BigEndian.Uint16(f[20:]) == 1 &&
			netip.AddrFrom4([4]byte(f[38:42])) == first {
			go g.Send(eth(MAC, static, 0x0806, arpPacket(2, static, first, MAC, IP)))
		}
	}
	if ip := getLease(t, c, 1); ip == first {
		t.Fatalf("offered %v although a PC answered for it", ip)
	}
}

func TestPoolExhaustion(t *testing.T) {
	g, _ := setup()
	g.ProbeWait = 0
	sink := newClient(g, 0)
	g.Out = func(f []byte) { sink.Send(f) }
	for i := poolFirst; i <= poolLast; i++ {
		g.leases[[6]byte{2, 0, 0, 0, 1, byte(i)}] = &lease{poolIP(i), time.Now().Add(time.Hour)}
	}
	c := newClient(g, 1)
	g.Out = func(f []byte) { c.Send(f) }
	c.msg(discover, 1, netip.Addr{}, netip.Addr{})
	time.Sleep(50 * time.Millisecond)
	c.mu.Lock()
	n := len(c.got)
	c.mu.Unlock()
	if n != 0 {
		t.Fatal("offered an address from a full pool")
	}
	// one lease ran out: it's reused
	g.mu.Lock()
	g.leases[[6]byte{2, 0, 0, 0, 1, byte(poolFirst)}].exp = time.Now().Add(-time.Minute)
	g.mu.Unlock()
	if ip := getLease(t, c, 2); ip != poolIP(poolFirst) {
		t.Fatalf("got %v", ip)
	}
}

// Address tracking and offers in progress stay within their limits.
func TestTrackingLimits(t *testing.T) {
	g, _ := setup()
	g.Out = func([]byte) {}
	mac := [6]byte{2, 1, 1, 1, 1, 1}
	for i := 0; i < 100000; i++ {
		ip := netip.AddrFrom4([4]byte{10, byte(i >> 16), byte(i >> 8), byte(i)})
		if i%2 == 0 {
			ip = netip.AddrFrom4([4]byte{10, 99, 0, byte(i)})
		}
		g.Send(eth(MAC, mac, 0x0806, arpPacket(2, mac, ip, MAC, IP)))
		g.dhcp(dhcpPacket(decline, uint32(i), mac, ip))
	}
	pool := poolLast - poolFirst + 1
	if len(g.seen) > pool || len(g.declined) > pool {
		t.Fatalf("%d seen, %d declined; the pool has %d", len(g.seen), len(g.declined), pool)
	}

	g, _ = setup()
	g.Out = func([]byte) {}
	g.ProbeWait = 300 * time.Millisecond
	before := runtime.NumGoroutine()
	for i := 0; i < 5000; i++ {
		g.dhcp(dhcpPacket(discover, uint32(i), [6]byte{2, 2, 0, 0, byte(i >> 8), byte(i)}, netip.Addr{}))
	}
	if n := runtime.NumGoroutine() - before; n > maxOffers {
		t.Fatalf("%d offers at once, want at most %d", n, maxOffers)
	}
	timeout := time.After(10 * time.Second)
	for i := 0; i < maxOffers; i++ { // taking every slot means that every offer is done
		select {
		case g.offers <- struct{}{}:
		case <-timeout:
			t.Fatal("offer slots were not given back")
		}
	}
	for i := 0; i < maxOffers; i++ {
		<-g.offers
	}
	// afterwards a normal PC gets its address
	g.ProbeWait = 10 * time.Millisecond
	c := newClient(g, 9)
	g.Out = func(f []byte) { c.Send(f) }
	getLease(t, c, 77)
}

func dhcpPacket(typ byte, xid uint32, mac [6]byte, req netip.Addr) []byte {
	d := make([]byte, 240)
	d[0], d[1], d[2] = 1, 1, 6
	binary.BigEndian.PutUint32(d[4:], xid)
	copy(d[28:], mac[:])
	binary.BigEndian.PutUint32(d[236:], 0x63825363)
	d = append(d, 53, 1, typ)
	if req.IsValid() {
		a := req.As4()
		d = append(d, 50, 4, a[0], a[1], a[2], a[3])
	}
	return append(d, 255)
}
