package sw

import (
	"encoding/binary"
	"net/netip"
	"testing"
	"time"
)

var gwIP = netip.MustParseAddr("10.99.0.1")
var gwMAC = [6]byte{0x02, 0x4e, 0x4b, 0, 0, 1}

func macFrame(dst, src [6]byte, typ uint16, payload []byte) []byte {
	f := make([]byte, 14, 60)
	copy(f[0:6], dst[:])
	copy(f[6:12], src[:])
	binary.BigEndian.PutUint16(f[12:], typ)
	f = append(f, payload...)
	for len(f) < 60 {
		f = append(f, 0)
	}
	return f
}

func ipPacket(src netip.Addr, proto byte, payload []byte) []byte {
	h := make([]byte, 20)
	h[0] = 0x45
	binary.BigEndian.PutUint16(h[2:], uint16(20+len(payload)))
	h[9] = proto
	s := src.As4()
	copy(h[12:16], s[:])
	copy(h[16:20], []byte{255, 255, 255, 255})
	return append(h, payload...)
}

var bc = [6]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}

func hostSwitch() (*Switch, *fakePort, *fakePort, *Guard) {
	s := New()
	local, member := &fakePort{name: "tap"}, &fakePort{name: "m1"}
	s.Add(local)
	g := NewGuard(gwIP, gwMAC)
	s.AddGuarded(member, g)
	return s, local, member, g
}

func TestGuardDropsSpoofingAndDHCPServersAndIPv6(t *testing.T) {
	s, local, member, g := hostSwitch()
	pc := [6]byte{0x00, 0xa0, 0x24, 1, 2, 3}
	arp := make([]byte, 28)
	copy(arp[14:18], []byte{10, 99, 0, 1}) // "I am 10.99.0.1"
	udp := []byte{0, 67, 0, 68, 0, 8, 0, 0}
	for name, f := range map[string][]byte{
		"gateway MAC":       macFrame(bc, gwMAC, 0x0800, ipPacket(netip.MustParseAddr("10.99.0.50"), 17, nil)),
		"ARP for gateway":   macFrame(bc, pc, 0x0806, arp),
		"IP from gateway":   macFrame(bc, pc, 0x0800, ipPacket(gwIP, 1, nil)),
		"DHCP server reply": macFrame(bc, pc, 0x0800, ipPacket(netip.MustParseAddr("10.99.0.50"), 17, udp)),
		"IPv6":              macFrame(bc, pc, 0x86dd, make([]byte, 40)),
	} {
		s.Input(member, f)
		if len(local.got) != 0 {
			t.Fatalf("%s got through", name)
		}
	}
	s.Input(member, macFrame(bc, pc, 0x0800, ipPacket(netip.MustParseAddr("10.99.0.50"), 17, []byte{0, 68, 0, 67, 0, 8, 0, 0})))
	if len(local.got) != 1 || g.Dropped != 5 {
		t.Fatalf("a DHCP request must pass: got %d, dropped %d", len(local.got), g.Dropped)
	}
}

func TestGuardMACLimitAndBroadcastRate(t *testing.T) {
	s, local, member, g := hostSwitch()
	now := time.Now()
	s.now = func() time.Time { return now }
	for i := 0; i < 10; i++ {
		s.Input(member, macFrame(bc, [6]byte{0x00, 0xa0, 0x24, 0, 0, byte(i)}, 0x0800, ipPacket(netip.MustParseAddr("10.99.0.9"), 1, nil)))
	}
	if len(local.got) != 8 {
		t.Fatalf("%d MACs got through, want 8", len(local.got))
	}
	now = now.Add(31 * time.Minute) // silent MACs are forgotten
	s.Input(member, macFrame(bc, [6]byte{0x00, 0xa0, 0x24, 0, 0, 99}, 0x0800, ipPacket(netip.MustParseAddr("10.99.0.9"), 1, nil)))
	if len(local.got) != 9 {
		t.Fatal("a new MAC after the others went silent must pass")
	}
	local.got = nil
	for i := 0; i < 1000; i++ {
		s.Input(member, macFrame(bc, [6]byte{0x00, 0xa0, 0x24, 0, 0, 99}, 0x0800, ipPacket(netip.MustParseAddr("10.99.0.9"), 1, nil)))
	}
	if n := len(local.got); n < 290 || n > 310 {
		t.Fatalf("%d broadcasts in one instant, want the burst of 300", n)
	}
	_ = g
}

func TestDuplicateMACIsRefusedAndReported(t *testing.T) {
	s, local, member, _ := hostSwitch()
	var conflict string
	s.OnConflict = func(mac [6]byte, owner, from string) { conflict = owner + "<-" + from }
	vm := [6]byte{0xac, 0xde, 0x48, 0x88, 0x99, 0xaa} // DOSBox-X's default, on the host's adapter
	s.Input(local, macFrame(bc, vm, 0x0800, ipPacket(netip.MustParseAddr("10.99.0.100"), 1, nil)))
	member.got = nil
	s.Input(member, macFrame(bc, vm, 0x0800, ipPacket(netip.MustParseAddr("10.99.0.101"), 1, nil)))
	if len(local.got) != 0 || conflict != "tap<-m1" {
		t.Fatalf("the member's copy of the MAC got through (%d) or wasn't reported (%q)", len(local.got), conflict)
	}
	// unicast to that MAC still goes to its owner
	s.Input(member, macFrame(vm, [6]byte{0x00, 0xa0, 0x24, 7, 7, 7}, 0x0800, ipPacket(netip.MustParseAddr("10.99.0.102"), 1, nil)))
	if len(local.got) != 1 {
		t.Fatal("unicast to the owner")
	}
}

func TestClampMSS(t *testing.T) {
	tcp := make([]byte, 24)
	tcp[12] = 6 << 4 // 24-byte header
	tcp[13] = 0x02   // SYN
	tcp[20], tcp[21] = 2, 4
	binary.BigEndian.PutUint16(tcp[22:], 1460)
	pkt := ipPacket(netip.MustParseAddr("10.99.0.100"), 6, tcp)
	// a correct TCP checksum before, so the incremental update can be checked
	sum := func(p []byte) uint16 {
		ip := p
		t := ip[20:]
		var s uint32
		pseudo := append(append(append([]byte{}, ip[12:20]...), 0, 6), byte(len(t)>>8), byte(len(t)))
		for _, b := range [][]byte{pseudo, t} {
			for i := 0; i+1 < len(b); i += 2 {
				s += uint32(binary.BigEndian.Uint16(b[i:]))
			}
		}
		for s>>16 != 0 {
			s = s&0xffff + s>>16
		}
		return ^uint16(s)
	}
	binary.BigEndian.PutUint16(pkt[20+16:], sum(pkt))
	f := macFrame(bc, [6]byte{0x00, 0xa0, 0x24, 1, 1, 1}, 0x0800, pkt)
	clampMSS(f, 1290)
	if got := binary.BigEndian.Uint16(f[14+20+22:]); got != 1290 {
		t.Fatalf("MSS %d", got)
	}
	if sum(f[14:14+len(pkt)]) != 0 {
		t.Fatal("bad TCP checksum after clamping")
	}
}
