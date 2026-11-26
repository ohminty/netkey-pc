package sw

import (
	"encoding/binary"
	"net/netip"
	"time"
)

// Guard holds the rules for a member's port when this PC hosts, the box's netkey_guard table (netkey/party.py
// guard_ruleset) applied in the switch: a member may not pose as the gateway, run a DHCP server, flood the party
// with broadcasts, use more than a few MACs, or take a MAC another station is using.
type Guard struct {
	MACLimit   int           // MACs per member (the box: lan.party_mac_limit = 8)
	MACTimeout time.Duration // a member's MAC is forgotten after this much silence (30 min)
	PPS        float64       // broadcast and multicast frames per second, also the burst (300)
	GatewayIP  netip.Addr    // nobody on a member port may claim it
	GatewayMAC [6]byte

	macs   map[[6]byte]time.Time
	tokens float64
	tokAt  time.Time
	// Dropped counts frames the guard refused.
	Dropped uint64
}

// NewGuard returns the box's default rules.
func NewGuard(gwIP netip.Addr, gwMAC [6]byte) *Guard {
	return &Guard{MACLimit: 8, MACTimeout: 30 * time.Minute, PPS: 300, GatewayIP: gwIP, GatewayMAC: gwMAC,
		macs: map[[6]byte]time.Time{}}
}

// MACs is how many MACs the member uses now.
func (g *Guard) MACs(now time.Time) int {
	n := 0
	for _, t := range g.macs {
		if now.Sub(t) < g.MACTimeout {
			n++
		}
	}
	return n
}

// allow checks one frame from the member (the switch's lock is held).
func (g *Guard) allow(f []byte, now time.Time) bool {
	src := [6]byte(f[6:12])
	if src[0]&1 != 0 || src == g.GatewayMAC || src == ([6]byte{}) {
		return false
	}
	switch binary.BigEndian.Uint16(f[12:14]) {
	case 0x86dd: // IPv6: DOS and Win9x don't use it, and the box drops it too
		return false
	case 0x0806:
		if len(f) >= 42 && netip.AddrFrom4([4]byte(f[28:32])) == g.GatewayIP {
			return false
		}
	case 0x0800:
		ip := f[14:]
		if len(ip) < 20 {
			return false
		}
		if netip.AddrFrom4([4]byte(ip[12:16])) == g.GatewayIP {
			return false
		}
		ihl := int(ip[0]&0x0f) * 4
		if ip[9] == 17 && len(ip) >= ihl+4 && binary.BigEndian.Uint16(ip[6:])&0x1fff == 0 &&
			binary.BigEndian.Uint16(ip[ihl:]) == 67 && binary.BigEndian.Uint16(ip[ihl+2:]) == 68 {
			return false // a DHCP server reply: only the gateway hands out addresses
		}
	}
	if f[0]&1 != 0 {
		g.tokens = min(g.PPS, g.tokens+now.Sub(g.tokAt).Seconds()*g.PPS)
		g.tokAt = now
		if g.tokens < 1 {
			return false
		}
		g.tokens--
	}
	if _, known := g.macs[src]; !known || now.Sub(g.macs[src]) >= g.MACTimeout {
		for m, t := range g.macs {
			if now.Sub(t) >= g.MACTimeout {
				delete(g.macs, m)
			}
		}
		if len(g.macs) >= g.MACLimit {
			return false
		}
	}
	g.macs[src] = now
	return true
}

// clampMSS lowers the MSS option of a TCP SYN in an untagged IPv4 frame to mss, in place (netkey/party.py
// TUNNEL_TCP_MSS: TCP across the party never needs path-MTU discovery).
func clampMSS(f []byte, mss uint16) {
	if len(f) < 14+20+20 || binary.BigEndian.Uint16(f[12:14]) != 0x0800 {
		return
	}
	ip := f[14:]
	ihl := int(ip[0]&0x0f) * 4
	if ip[0]>>4 != 4 || ip[9] != 6 || binary.BigEndian.Uint16(ip[6:])&0x1fff != 0 || len(ip) < ihl+20 {
		return
	}
	tcp := ip[ihl:]
	off := int(tcp[12]>>4) * 4
	if tcp[13]&0x02 == 0 || off < 20 || len(tcp) < off {
		return
	}
	for i := 20; i < off; {
		switch tcp[i] {
		case 0:
			return
		case 1:
			i++
			continue
		}
		if i+1 >= off || tcp[i+1] < 2 || i+int(tcp[i+1]) > off {
			return
		}
		if tcp[i] == 2 && tcp[i+1] == 4 {
			old := binary.BigEndian.Uint16(tcp[i+2:])
			if old > mss {
				binary.BigEndian.PutUint16(tcp[i+2:], mss)
				// RFC 1624: HC' = ~(~HC + ~m + m')
				sum := uint32(^binary.BigEndian.Uint16(tcp[16:])) + uint32(^old) + uint32(mss)
				for sum>>16 != 0 {
					sum = sum&0xffff + sum>>16
				}
				binary.BigEndian.PutUint16(tcp[16:], ^uint16(sum))
			}
			return
		}
		i += int(tcp[i+1])
	}
}
