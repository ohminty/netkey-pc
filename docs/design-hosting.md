# Design: hosting a party from Windows

Status: phase 1 (private parties) implemented in service/internal/host, tunnel, gateway and sw; revised after review (see "Review" at the end).

## Goal

Let someone with only NetKey for Windows **start a LAN party**: they send an invite code (or list the party
publicly), friends join with NetKey for Windows **or a NetKey box**, and everyone plays with DOSBox, DOSBox-X, VMs
and 86Box. No Raspberry Pi is needed anywhere, so a group of DOSBox friends can use NetKey on its own.

The party works like one hosted by a box, so **existing boxes join a PC-hosted party unchanged**. That also brings
real retro PCs in: a friend with a NetKey box plugs their 486 into it and joins the PC's party.

### Non-goals (for now)

| Not in this design | Why |
|---|---|
| Real retro PCs plugged into the host PC | Needs bridging a physical NIC on Windows (Npcap, fragile). Later, maybe. A box member covers it today |
| Internet sharing to the party | NAT on a Windows PC for strangers' VMs is risk without much use. A public listing's `share` setting is refused |
| File sharing (Network Neighborhood `\\NETKEY`) | Box only. Party PCs and VMs can still share with each other |
| Direct parties (no hub, open UDP port) | Hub only, like every public party on the box: no port forwarding, no IP shown |
| Modem dial-in | Box only |
| Planned events (`/v1/listing … start`) | Phase 2. "Start a public party now" is in phase 1 |

## How a box hosts today (what members expect)

From `netkey/party.py` and `netkey/lan.py` (the `via: hub` path). A PC host must behave the same on the wire:

- **Hub:** `POST /v1/party {host_pub, name, relay, max, public?}` → `{party, code, relay, max, listing?}`. Join
  requests arrive as `join_request` events (`pub`, `name`, `box`, `pre_approved`). The host answers with
  `/v1/party/approve {box, member_id}` → `{relay_port, relay_host, relay}`, or `/v1/party/reject {box}`. Also
  `kick`, `regenerate`, `close`, the `left` and `relay_moved` events, and for public parties
  `/v1/listing/<id>/settings` and chat moderation (`/v1/chat/delete`, `/v1/chat/mute`).
- **Tunnel:** WireGuard, host `172.30.98.1`, member *n* at `172.30.98.(10+n)`, n = 1…15. One peer per member with
  `AllowedIPs = member/32` and `Endpoint =` the member's relay port pair, keepalive 15, MTU 1380.
- **Layer 2:** VXLAN UDP 4789, VNI 1000+n, between host and member IPs. The host is the centre of a star: frames
  between two members go through it.
- **Control:** JSON lines on `172.30.98.1:7999`. Members send `hello` every 5 s (`proto 1`, `pub`, `rtt`, `name`)
  and `leave`. Answers: `ok` with the party view (`name`, `share_internet`, `share_files`, `members`), `kicked`,
  `closed`, `unknown`.
- **Guards** (nftables on the box's bridge, per member port): at most 8 MACs per member (30 min timeout), no DHCP
  server replies, no frames claiming the gateway's IP, broadcasts/multicasts ≤ 300/s, IPv6 dropped, TCP MSS clamped
  to 1290.
- **Party LAN:** `10.99.0.0/24`, the box is `.1`, DHCP hands out `.100`–`.250` with a 10-minute lease and broadcast
  replies (old DOS and Win9x clients miss unicast offers).
- **Kick:** the member's VXLAN port goes at once; its key stays 20 s so its next hello hears "kicked"; then the key is
  revoked. **Close:** hellos answer "closed" for 20 s, then everything is removed.
- **Persistence:** the host state (keys, members, pending, revoked) is saved, so a restart resumes the party.

The hub doesn't check what kind of client creates a party: a PC can host with **no hub changes** (see Hub).

## Design

### Overview

Everything lives inside netkeyd. The party network is the service's own switch; the PC's Windows networking is not
on it (see Isolation).

```
 member (PC or box) ─WG via relay─┐
 member ─WG via relay─────────────┤ host tunnel (wireguard-go + netstack, 172.30.98.1)
                                  │   ├─ UDP 4789: VXLAN → one switch port per member "m1".."m15" (guarded)
                                  │   └─ TCP 7999: control server
                                  │
                       switch ────┼── m1 … m15
                                  ├── gw   party gateway 10.99.0.1: ARP, ping, DHCP
                                  ├── tap  NetKey Adapter (the host's VMware, VirtualBox, DOSBox-X)
                                  ├── ipx  DOSBox IPX server (127.0.0.1:213)
                                  ├── 86box Local Switch
                                  └── test the test PC
```

Being a member and being a host exclude each other (the hub also refuses: a member can't create a party).

### Host tunnel

A second mode of `internal/tunnel`: one wireguard-go device with the gVisor netstack at `172.30.98.1/24`, peers
added and removed live through `IpcSet` (no restart when someone joins). No listen port is configured: every peer
has a relay endpoint, so the PC only sends outbound UDP, the same as a member. No inbound firewall rule, no Windows
Firewall prompt.

- **VXLAN:** one UDP socket on the netstack at `:4789`. A datagram is accepted only if its source IP is an active
  member's tunnel IP and its VNI is 1000+that member's ID; it goes into that member's switch port. WireGuard's
  cryptokey routing already guarantees that a packet from `172.30.98.13` came from member 3's key.
- **Sending:** VXLAN to the member's IP. Frames up to 1514 bytes are fragmented by the netstack before encryption,
  so WireGuard packets stay ≤ 1440 bytes. This is how members already send to boxes; both directions were tested with
  full-size frames.
- **Control:** a TCP listener on the netstack at `172.30.98.1:7999`, the same JSON-line protocol. Requests from a
  tunnel IP that isn't a current member (or a member in its kick grace) get `unknown`.

### Party gateway (`gw`)

A virtual station on the switch with its own MAC (`02:4E:4B:00:00:01`) and IP `10.99.0.1`, written in Go (like the
test PC, inverted). It answers:

- **ARP** for `10.99.0.1`, and **ping** (rate limited, 5/s), so "ping 10.99.0.1" works as a first test.
- **DHCP** (RFC 2131 subset): DISCOVER/OFFER, REQUEST/ACK, NAK for wrong addresses, RELEASE, DECLINE, INFORM. Pool
  `.100`–`.250`, 10-minute leases, replies broadcast (also when the client doesn't set the broadcast flag, like
  dnsmasq's `--dhcp-broadcast`). Stable addresses: a MAC gets its last address back. Before offering a new address
  the gateway sends an ARP probe and skips the address if anyone answers (a static PC or a lease from before a
  restart). Leases are saved with the party state.
- **Options:** subnet mask, lease time, server ID, broadcast address. **No router and no DNS** (Review 1).

The gateway never forwards anything: it is a station, not a router.

### Guarding member ports

A wrapper around each member's port applies the box's rules to frames *from* that member, before `switch.Input`:

1. Drop IPv6 (the box does too; DOS and Win9x don't use it, and it keeps the party's surface small).
2. Source MAC: at most 8 per member, forgotten after 30 minutes of silence. A frame from a new MAC over the limit is
   dropped. The gateway's MAC is never accepted from a member.
3. A source MAC already active on another port (a local port or another member) is **dropped, not moved**, and both
   sides are told (Review 2). Moves are allowed after 5 minutes of silence on the old port (someone moved a VM).
4. Drop DHCP server replies (UDP 67 → 68), and ARP or IP claiming `10.99.0.1`.
5. Broadcast and multicast frames ≤ 300/s per member (token bucket, burst 300).
6. Clamp the MSS of TCP SYNs crossing a member port to 1290, like the box, so TCP between party PCs never needs
   path-MTU discovery.

Frames from member to member are allowed: it's a LAN party.

### Host lifecycle

The state lives in `C:\ProgramData\NetKey\host.json` (SYSTEM and Administrators only, like the identity), written
atomically on every change: `hub_party`, `code`, `name`, host private key, members `{id: pub, name, box,
relay_port, relay_host, joined, kicked_at}`, `pending`, `revoked` (last 50), `hub_seq`, public listing fields, DHCP
leases.

- **Create:** pick the relay (`lan.hub_relay` equivalent: the best measured relay, like members), new host key,
  `POST /v1/party`. Skip old hub events first (`SkipEvents`, as in the member fix), so an old `join_request` from a
  previous party isn't replayed.
- **Join requests** (`join_request` events for this party only): ignore bad keys, revoked keys and existing members;
  at most 8 pending; auto-approve if the host turned it on, if the public listing's `auto` is on, or for
  `pre_approved` RSVPs.
- **Approve:** lowest free member ID (1…max−1), `/v1/party/approve`, add the WireGuard peer, the member port and the
  control entry.
- **Reject:** `/v1/party/reject`, add the key to revoked.
- **Kick:** remove the member's switch port at once, keep the peer 20 s so its hello hears `kicked`, then remove the
  peer and revoke the key; `/v1/party/kick` (informational, the host already enforces it).
- **Leave:** `op: leave` on the control port, or the hub's `left` event: remove the peer and port.
- **relay_moved:** update that peer's endpoint (`SetEndpoint`).
- **Online:** a member is online if its WireGuard handshake is < 180 s old; the app shows its hello RTT.
- **Close:** hellos answer `closed` for 20 s, `/v1/party/close`, then teardown and `host.json` removed.
- **Restart** (service, PC reboot, upgrade): load `host.json`, rebuild peers, ports and leases, and only then open
  the control port (Review 8); members reconnect by themselves since their keys didn't change. Hub events from the downtime are processed from `hub_seq`.

### Staying awake

While hosting, the service holds a `PowerRequestSystemRequired` power request, so idle sleep doesn't end the party.
It can't stop a closed laptop lid, the Start menu's Sleep, or Windows Update restarts, and Modern Standby laptops may
not honour it when the screen turns off (to be checked on real hardware). The app says so when you start hosting
("Keep this PC on while you host"), and after a sleep or restart the party resumes on its own.

### Public parties

`POST /v1/party` with `public: {title, description, games, lang, max, auto}`. The hub already requires a nickname and
no ban. The host app gets the listing's auto-approve and chat switches (`/v1/listing/<id>/settings`) and chat
moderation (delete a message, mute someone). `share` (internet sharing) is never sent, and the app has no such switch.
Because everyone in a public party is a stranger, the app shows once: "Players in this party can reach your VMs on the
NetKey Adapter. Don't share folders from them."

### Service API (named pipe)

New ops: `host_create {name, public?}`, `host_close`, `host_approve {pub}`, `host_reject {pub}`,
`host_kick {id}`, `host_regenerate`, `host_settings {auto?, chat?}`, `chat_delete`, `chat_mute`. `status` gets
`host: {party, code, words, name, relay, max, members: [{id, name, online, rtt, since, macs, warning}], pending:
[{pub, name, since}], public, listing, auto, leases}`.

`join` and `join_listing` are refused while hosting, and `host_create` while a member.

### App

- **Party page, nothing running:** two equal choices: **Join a party** (the invite code, as now) and
  **Host a party** (party name, Private or Public, Start). The hero illustration and "How it works" stay.
- **Hosting:** the invite code with Copy and the key words to read aloud ("Your friends see these words too"),
  **Join requests** with Approve and Deny, **Players** (name, online, ping, Remove), **Your emulators** (as now),
  auto-approve switch, New code, **Close party**. The chat card as now, with delete/mute on messages for the host.
- **Status line:** "Hosting · 3 players · 1 waiting", the tray tooltip too. A join request shows a notification
  from the tray when the window is closed.
- **Emulators page:** unchanged. The same settings work when hosting.

### Isolation

The PC itself is not on the party:

- The party exists only inside netkeyd: the tunnel, the switch and the gateway. Windows has no interface or route in
  `10.99.0.0/24` or `172.30.98.0/24`.
- The NetKey Adapter keeps all Windows protocols turned off (checked at every service start), so the VMs bridged to
  it are on the party and Windows isn't.
- The netstack listens only on `:4789` and `:7999`, and only accepts them from member tunnel IPs.
- Nothing is routed or NATed: the gateway is a station that answers ARP, ping and DHCP, and has no route anywhere.
  The home network and the internet are not reachable from the party.
- The DOSBox IPX server and the Local Switch stay loopback-only.

What members *can* reach: the host's emulators and VMs, like PCs on the same LAN. That's the point, and the public
party warning covers it.

### Hub

No change is needed. Two small optional ones:

- Remember the client kind from register (`kind: pc`) and show **"Emulators"** on PC-hosted listings in the
  directory, so people with real retro PCs know what to expect.
- Refuse `share: true` in listing settings from a PC host (the app never sends it; this is defence in depth).

### Limits

- 15 members (16 boxes per party with the host), like the box.
- Every frame between members crosses the host twice (in from one relay, out to another), like the box. DOS and 90s
  games use a few to a few hundred kbit/s per player, so a home upload is plenty; big file copies between VMs are
  what would fill it.

## Code layout

```
service/internal/host/      the host state machine (like member/): hub calls and events, approve/kick, host.json
service/internal/tunnel/    + host mode: multi-peer device, VXLAN demux by source IP, control listener
service/internal/gateway/   the party gateway station: ARP, ping, DHCP with ARP probe and saved leases
service/internal/sw/        + guard.go: the member port wrapper (MAC limit, DHCP/gateway spoofing, rate, MSS, IPv6)
service/internal/daemon/    host ops, status, the power request
app/                        host views on the Party page, join request notifications
```

## Tests

- **host:** a fake TLS hub (like `rejoin_test.go`): create → `join_request` → approve → peer and port exist; reject
  and revoked keys; kick grace (`kicked` for 20 s, then `unknown`); close; restart from `host.json` with no
  `unknown` answer to a current member at any point; old events skipped on create; `relay_moved`.
- **tunnel:** a host and two members in one process, endpoints pointed at each other on 127.0.0.1 instead of a relay:
  full-size frames member → host → member, control hello/leave, VNI and source checks.
- **gateway:** DORA with and without the broadcast flag; renew; same MAC same address; NAK; pool exhaustion; ARP probe
  skips a taken address; leases survive a restart.
- **guard:** MAC limit and expiry; duplicate MAC dropped and reported; DHCP replies and gateway claims dropped;
  broadcast rate; MSS clamp; IPv6 dropped.
- **Live:** the PC hosts; netkey3 (a box) joins with the Win95 PC; DOSBox IPX on the PC and on a second PC;
  the XP VM on the NetKey Adapter; Doom over IPX between all three; kick, close, and a host service restart mid-game.

## Phases

1. **Private parties:** everything above except public listings.
2. **Public parties:** directory listing, chat moderation, planned events (`start`).
3. **Maybe:** bridging a physical network port for real retro PCs without a box.

## Review

What the review of draft 1 changed:

1. **No router and no DNS in the DHCP offers.** Draft 1 copied the box: router and DNS = `10.99.0.1`. On a PC host
   that breaks the most common VM setup: a VMware VM with its own NAT adapter for the internet *and* the NetKey
   adapter gets two default gateways, and Windows may send its internet traffic to the party gateway, which routes
   nowhere. Without internet sharing a router option has no use. DOS games, Win9x NetBIOS and mTCP work without one
   (the box needs them only because it can share the internet).
2. **Duplicate MACs are refused and reported, not moved.** Every DOSBox-X has the same default MAC. NetKey for
   Windows gives each install its own `macaddr`, but people who keep an older config or skip that line still have the
   default, so two such members are likely. Draft 1 let the switch move the MAC to the newest port: both lose traffic,
   silently. Now the first port keeps it, and the hello reply carries a `warning` for the
   member ("another player uses the same network address; change macaddr in dosbox-x.conf"). Boxes ignore the
   unknown field; NetKey for Windows shows it, and the host sees it on the player's row.
3. **Saved leases and an ARP probe.** Draft 1's in-memory DHCP would, after a restart, hand out addresses still in
   use by PCs that keep their lease for up to 10 minutes. Leases are now saved with the party, and a new address is
   probed first.
4. **Skip old hub events on create.** The same replay bug as the member's "Connecting" fix: a host that closed a
   party and starts another would see the old party's events. Events are filtered by `hub_party`, and old ones are
   skipped before `POST /v1/party`.
5. **No listen port.** Draft 1 had the host listen on a UDP port like a direct box party. With relays only there's
   nothing to listen on, so the PC needs no firewall rule and gets no Windows Firewall prompt.
6. **Staying awake is a best effort.** Draft 1 promised the party survives because the PC stays awake. A power
   request can't stop lid-close sleep or Update restarts, and Modern Standby may ignore it. So the party is built to
   resume after sleep, and the app is honest about it.
7. **The public party warning.** A public host's VMs are reachable by strangers. Draft 1 didn't say so; now the app
   says it once, and internet sharing is refused in the app and (optionally) at the hub.

8. **Never answer `unknown` for a passing reason.** A box member that gets `unknown` to its hello leaves the party
   for good (`lan.py` `member_tick`), so a host that answers it during a restart or a half-finished approval would
   throw players out. The control listener starts only after `host.json` is loaded and every peer is back; an
   approved member is saved before its peer is added; and during the kick grace a kicked member gets `kicked`,
   never `unknown`. While the host is down, members just see "Cannot reach the host" and wait, which is harmless.

Kept as designed: hub-only parties; no hub changes needed; the box's guard rules and limits; the star topology; boxes
join unchanged; members and hosting exclude each other.
