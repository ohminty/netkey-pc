package tunnel

import (
	"bufio"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
)

// Host is the host end of a party, like a host box (netkey/lan.py host_reconcile, via == "hub"): one WireGuard
// device at 172.30.98.1 with one peer per member (AllowedIPs its tunnel address, Endpoint its relay port pair), VXLAN
// on port 4789 with VNI 1000+id, and the JSON control port 7999. No listen port: every peer is reached through a
// relay, so the PC only sends outbound UDP.
type Host struct {
	dev  *device.Device
	tnet *netstack.Net
	vx   *gonet.UDPConn
	logf func(string, ...any)

	mu     sync.Mutex
	ln     net.Listener
	closed bool
	// OnFrame gets frames from member id. WireGuard's cryptokey routing makes the source address trustworthy: a
	// packet from 172.30.98.13 was sent with member 3's key.
	OnFrame func(id int, frame []byte)
}

// StartHost brings up the host's WireGuard device (no peers yet) and its VXLAN socket.
func StartHost(priv string, logf func(string, ...any)) (*Host, error) {
	tdev, tnet, err := netstack.CreateNetTUN([]netip.Addr{HostIP}, nil, MTU)
	if err != nil {
		return nil, err
	}
	lg := &device.Logger{Verbosef: device.DiscardLogf, Errorf: func(f string, a ...any) { logf("wireguard: "+f, a...) }}
	dev := device.NewDevice(tdev, conn.NewDefaultBind(), lg)
	privHex, err := hexKey(priv)
	if err != nil {
		dev.Close()
		return nil, err
	}
	if err := dev.IpcSet("private_key=" + privHex + "\n"); err != nil {
		dev.Close()
		return nil, err
	}
	if err := dev.Up(); err != nil {
		dev.Close()
		return nil, err
	}
	vx, err := tnet.ListenUDPAddrPort(netip.AddrPortFrom(HostIP, VXPort))
	if err != nil {
		dev.Close()
		return nil, err
	}
	h := &Host{dev: dev, tnet: tnet, vx: vx, logf: logf}
	go h.recv()
	return h, nil
}

// MemberID is the member whose tunnel address ip is (0 if none).
func MemberID(ip netip.Addr) int {
	if !ip.Is4() {
		return 0
	}
	a := ip.As4()
	if a[0] != 172 || a[1] != 30 || a[2] != 98 || a[3] < 11 || a[3] > 25 {
		return 0
	}
	return int(a[3]) - 10
}

// SetPeer adds member id with its key and relay endpoint, or updates them.
func (h *Host) SetPeer(id int, pub, endpoint string) error {
	if id < 1 || id > 15 {
		return errors.New("bad member id")
	}
	ph, err := hexKey(pub)
	if err != nil {
		return err
	}
	conf := "public_key=" + ph + "\n"
	if endpoint != "" { // empty only in tests: the member's first handshake sets it
		if _, err := netip.ParseAddrPort(endpoint); err != nil {
			return fmt.Errorf("bad endpoint %q", endpoint)
		}
		conf += "endpoint=" + endpoint + "\n"
	}
	return h.dev.IpcSet(conf + fmt.Sprintf("replace_allowed_ips=true\nallowed_ip=%s/32\npersistent_keepalive_interval=%d\n",
		MemberIP(id), Keepalive))
}

// RemovePeer drops a member's key.
func (h *Host) RemovePeer(pub string) error {
	ph, err := hexKey(pub)
	if err != nil {
		return err
	}
	return h.dev.IpcSet("public_key=" + ph + "\nremove=true\n")
}

// Handshakes returns the last handshake per peer (base64 public key); peers without one are left out.
func (h *Host) Handshakes() map[string]time.Time {
	out := map[string]time.Time{}
	s, err := h.dev.IpcGet()
	if err != nil {
		return out
	}
	var pub string
	var sec int64
	flush := func() {
		if pub != "" && sec > 0 {
			out[pub] = time.Unix(sec, 0)
		}
		sec = 0
	}
	for _, line := range splitLines(s) {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch k {
		case "public_key":
			flush()
			pub = ""
			if raw, err := hex.DecodeString(v); err == nil && len(raw) == 32 {
				pub = base64.StdEncoding.EncodeToString(raw)
			}
		case "last_handshake_time_sec":
			fmt.Sscan(v, &sec)
		}
	}
	flush()
	return out
}

// Send puts one Ethernet frame on member id's VXLAN port.
func (h *Host) Send(id int, frame []byte) error {
	if len(frame) < 14 || len(frame) > 1518 {
		return errors.New("bad frame size")
	}
	hd := vxHeader(uint32(VNIBase + id))
	pkt := make([]byte, 0, 8+len(frame))
	pkt = append(pkt, hd[:]...)
	pkt = append(pkt, frame...)
	_, err := h.vx.WriteTo(pkt, &net.UDPAddr{IP: MemberIP(id).AsSlice(), Port: VXPort})
	return err
}

func (h *Host) recv() {
	buf := make([]byte, 9000)
	for {
		n, addr, err := h.vx.ReadFrom(buf)
		if err != nil {
			h.mu.Lock()
			closed := h.closed
			h.mu.Unlock()
			if !closed {
				h.logf("host tunnel: VXLAN receive stopped: %v", err)
			}
			return
		}
		ua, ok := addr.(*net.UDPAddr)
		if !ok || n < 8+14 || buf[0]&0x08 == 0 {
			continue
		}
		ip, _ := netip.AddrFromSlice(ua.IP)
		id := MemberID(ip.Unmap())
		if id == 0 || binary.BigEndian.Uint32(buf[4:])>>8 != uint32(VNIBase+id) {
			continue
		}
		if f := h.OnFrame; f != nil {
			frame := make([]byte, n-8)
			copy(frame, buf[8:n])
			f(id, frame)
		}
	}
}

// Serve opens the control port. Call it once the members are back (after a restart): a box member that gets
// "unknown" to its hello leaves the party for good.
func (h *Host) Serve(handler func(id int, msg map[string]any) map[string]any) error {
	ln, err := h.tnet.ListenTCPAddrPort(netip.AddrPortFrom(HostIP, CtrlPort))
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.ln = ln
	h.mu.Unlock()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go h.serveConn(c, handler)
		}
	}()
	return nil
}

func (h *Host) serveConn(c net.Conn, handler func(int, map[string]any) map[string]any) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	id := 0
	if ta, ok := c.RemoteAddr().(*net.TCPAddr); ok {
		ip, _ := netip.AddrFromSlice(ta.IP)
		id = MemberID(ip.Unmap())
	}
	line, err := bufio.NewReaderSize(c, 8192).ReadSlice('\n')
	var reply map[string]any
	var msg map[string]any
	switch {
	case id == 0:
		reply = map[string]any{"status": "unknown"}
	case err != nil || json.Unmarshal(line, &msg) != nil || msg == nil:
		reply = map[string]any{"status": "error", "error": "bad request"}
	default:
		reply = handler(id, msg)
	}
	b, _ := json.Marshal(reply)
	_, _ = c.Write(append(b, '\n'))
}

// Close tears the host tunnel down.
func (h *Host) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	ln := h.ln
	h.mu.Unlock()
	if ln != nil {
		ln.Close()
	}
	h.vx.Close()
	h.dev.Close()
}
