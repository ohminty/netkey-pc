package tunnel

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"
)

func freeUDPPort(t *testing.T) int {
	l, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.LocalAddr().(*net.UDPAddr).Port
}

type hostFrame struct {
	id int
	f  []byte
}

// A host and two members in one process; the members reach the host directly on 127.0.0.1 instead of a relay.
func TestHostCarriesFramesBetweenMembersAndAnswersHellos(t *testing.T) {
	hostPriv, hostPub, _ := GenKey()
	h, err := StartHost(hostPriv, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	port := freeUDPPort(t)
	if err := h.dev.IpcSet(fmt.Sprintf("listen_port=%d\n", port)); err != nil {
		t.Fatal(err)
	}
	got := make(chan hostFrame, 16)
	h.OnFrame = func(id int, f []byte) { got <- hostFrame{id, f} }
	if err := h.Serve(func(id int, msg map[string]any) map[string]any {
		return map[string]any{"status": "ok", "you": id, "op": msg["op"]}
	}); err != nil {
		t.Fatal(err)
	}
	ep := fmt.Sprintf("127.0.0.1:%d", port)
	members := map[int]*Tunnel{}
	for _, id := range []int{1, 2} {
		priv, pub, _ := GenKey()
		if err := h.SetPeer(id, pub, ""); err != nil {
			t.Fatal(err)
		}
		tn, err := Start(id, priv, hostPub, ep, t.Logf)
		if err != nil {
			t.Fatal(err)
		}
		defer tn.Close()
		members[id] = tn
	}
	for id, tn := range members {
		reply, _, err := tn.Request(context.Background(), map[string]any{"op": "hello"})
		if err != nil || reply["status"] != "ok" || reply["you"] != float64(id) {
			t.Fatalf("member %d hello: %v %v", id, reply, err)
		}
	}
	at2 := make(chan []byte, 4)
	members[2].OnFrame = func(f []byte) { at2 <- f }
	for _, size := range []int{60, 1514} {
		f := make([]byte, size)
		f[size-1] = 0x5a
		if err := members[1].Send(f); err != nil {
			t.Fatal(err)
		}
		select {
		case hf := <-got:
			if hf.id != 1 || len(hf.f) != size || hf.f[size-1] != 0x5a {
				t.Fatalf("host got %d bytes from %d", len(hf.f), hf.id)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%d bytes from member 1 never arrived", size)
		}
		if err := h.Send(2, f); err != nil {
			t.Fatal(err)
		}
		select {
		case m := <-at2:
			if len(m) != size {
				t.Fatalf("member 2 got %d bytes", len(m))
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%d bytes to member 2 never arrived", size)
		}
	}
	if len(h.Handshakes()) != 2 {
		t.Fatalf("handshakes %v", h.Handshakes())
	}
	if MemberID(MemberIP(15)) != 15 || MemberID(HostIP) != 0 {
		t.Fatal("MemberID")
	}
}
