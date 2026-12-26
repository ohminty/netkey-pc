# NetKey for Windows

**Play old LAN games over the internet, from your emulators.** Doom, Duke Nukem 3D, Warcraft II, Command & Conquer,
Quake, Age of Empires: run them in DOSBox, VMware, VirtualBox or 86Box on your Windows PC, and play friends in other
homes as if you were all at one LAN party. **Host a party or join one. No port forwarding, no DOS drivers, encrypted.**

![NetKey for Windows: join a party with an invite code, or host your own](docs/screenshot-start.png)

## What it does

In the 90s, multiplayer meant a **LAN**: a few PCs in one room on network cables. Games found each other on that cable
with protocols like **IPX** (Doom, Warcraft II, Duke Nukem 3D and most DOS games) or **NetBEUI** (Windows file
sharing). The internet doesn't carry those, and it doesn't let games "shout" to find each other. So in an emulator
today the multiplayer menu works, but it only ever finds PCs in your own home.

**NetKey builds that LAN across the internet.** One person **hosts** a party and sends an **invite code**. Friends paste
the code into NetKey and **ask to join**, and the host lets them in. From then on, everyone's emulators and virtual
machines are on one network, like PCs plugged into the same switch. The games find each other by themselves.

```
   Your PC (host)                              A friend's PC                  Another friend
  ┌──────────────────────────┐                ┌───────────────────────┐      ┌───────────────────────┐
  │ DOSBox, VMware, 86Box    │                │ DOSBox, VMware…       │      │ NetKey box (a Pi)     │
  │            │             │   encrypted    │          │            │      │   + real retro PCs    │
  │   NetKey for Windows ────┼────── relay ───┼── NetKey for Windows  │      │          │            │
  │   (the party's network)  │────── relay ───┼───────────────────────┼──────┼──────────┘            │
  └──────────────────────────┘                └───────────────────────┘      └───────────────────────┘
```

Nobody opens ports on their router: every connection goes out through a NetKey relay. That works behind any home
router, including mobile internet and CGNAT.

## Windows or Pi?

NetKey comes in two forms. They speak the same protocol, so **both can be in the same party**, whoever hosts it.

|  | **NetKey for Windows** (this app) | **NetKey for Pi** ([netkey.no](https://netkey.no)) |
|---|---|---|
| What it is | An app for your Windows 10/11 PC | A Raspberry Pi you plug your retro PCs into |
| Host a party | ✅ | ✅ |
| Join a party | ✅ | ✅ |
| Emulators and VMs on the party (DOSBox, VMware, VirtualBox, 86Box) | ✅ on this PC | — |
| DOSBox IPX with nothing to install | ✅ | — |
| Real retro PCs on a network cable | Through a friend's Pi in the party | ✅ |
| Party chat, with mute | ✅ | ✅ |
| Public party list | Join (hosting public parties: coming) | Join and host, plus planned events |
| Files in Network Neighborhood (`\\NETKEY`) | — | ✅ |
| Internet for the party's PCs | — | ✅ (optional) |
| Dial-up modem emulation | — | ✅ |
| Runs | While your PC is on | Around the clock |
| Price | Free | Free (you need a Raspberry Pi) |

**In short:** emulators and VMs on a PC → NetKey for Windows. Real retro hardware, or a party that's always there →
NetKey for Pi.

## Quick start

### 1. Install

Download `NetKey-<version>-setup.exe` from [Releases](../../releases) and run it. Windows may say "Windows protected
your PC", because the installer isn't code-signed yet (NetKey is free and non-profit): click **More info → Run
anyway**. The installer adds the **NetKey Adapter**, a virtual network card for your emulators, and the NetKey service.

### 2. Set up your emulator once

Open NetKey, go to **Emulators**, and follow the steps for yours (also [below](#set-up-your-emulator-once)). For DOS
games, DOSBox's own IPX support is the easiest: one line in its config.

### 3a. Join a party

Paste the invite code from your host on the **Party** page and click **Join party**, or pick a public party under
**Find a party**. NetKey shows a **key check** (three short words). The host sees the same words next to your name; if
they ask, read them out. As soon as the host lets you in, your emulators are on the party.

### 3b. Or host one

1. On the **Party** page, under **Or host your own party**, type a name and click **Start party**.
2. **Copy** the invite code and send it to your friends (chat, e-mail, Discord…).
3. When someone asks to join, NetKey shows them under **Asking to join**, with their key check. Click **Let in**.
   (Or turn on **Let everyone with the code in without asking**.)
4. Your PC is now the party's network: it hands out addresses to everyone's emulators and VMs, yours included.

Keep the PC on while you host. NetKey keeps Windows from going to sleep on its own, but closing a laptop's lid,
choosing Sleep, or a Windows Update restart pauses the party; it picks up again by itself when the PC is back.
While your PC is away, nobody new can ask to join. If it stays away for a day (three days while guests are still in a
private party), the hub closes the party and NetKey tells you when the PC is back; start a new one for a new invite
code. A party nobody has joined for a week is closed too.
**Close party** ends it for everyone.

### 4. Play

Start your game in the emulator and pick the network or IPX game in its multiplayer menu. The other players are there.

NetKey keeps running in the notification area when you close the window, so your party stays connected.

**Updates:** NetKey checks for a new version a few times a day and tells you on the Party page (and in **Settings →
Updates**). Click **Download**, then run the new installer yourself: NetKey never installs anything on its own.

![In a party: who's playing, whether your emulators are sending traffic, and the party chat](docs/screenshot-party.png)

## Set up your emulator once

| Your game runs on | Use | Extra install needed |
|---|---|---|
| **DOS** (Doom, Duke Nukem 3D, Warcraft II, C&C, Descent…) | DOSBox, [DOSBox-X](https://dosbox-x.com) or [DOSBox Staging](https://www.dosbox-staging.org) | nothing |
| **Windows 95, 98 or XP** (Age of Empires, StarCraft, Diablo, Red Alert 2…) | VMware Workstation or VirtualBox, with Windows inside | nothing |
| **A whole retro PC** (any of the above) | [86Box](https://86box.net) | nothing |

### DOSBox: IPX games, the easy way

Most DOS network games use **IPX**. Every DOSBox (DOSBox, DOSBox-X and DOSBox Staging) can carry IPX to NetKey by
itself: nothing to install, no drivers in DOS, and **no ports to open on anyone's router**.

![The Emulators page walks you through it, with settings to copy](docs/screenshot-dosbox.png)

**1. Turn on IPX.** Open your DOSBox config file (`dosbox-x.conf`, `dosbox.conf` or `dosbox-staging.conf`; in
DOSBox-X the Start menu has "View or edit dosbox-x.conf"), find the `[ipx]` section and change `false` to `true`:

```ini
[ipx]
ipx = true
```

Then start DOSBox again: it reads the config when it starts. Until then, `IPXNET` is an "unknown command".

**2. Connect DOSBox to NetKey.** Type this in DOSBox (NetKey runs on the same PC):

```
IPXNET CONNECT 127.0.0.1
```

DOSBox answers that it's connected, and NetKey's Party page shows "1 DOSBox connected". Tip: put that line in the
`[autoexec]` section of the config, so DOSBox connects by itself every time.

**3. Play.** Start your game and choose an IPX network game:

- **Doom / Doom II:** `IPXSETUP -nodes 2` (the number of players).
- **Duke Nukem 3D:** run `SETUP`, choose *Network game*, then start a game from `SETUP`.
- **Warcraft II:** *Multi Player Game → IPX Network*.
- **Command & Conquer:** *Multiplayer Game → Network*.

Use `IPXNET CONNECT`, not `IPXNET STARTSERVER`: NetKey is the server. Two DOSBox windows on the same PC can also play
each other this way, which is a handy test.

#### Why this is easier than the usual way

DOSBox has always been able to play IPX over the internet: one player runs `IPXNET STARTSERVER`, or everyone connects
to a public IPX server. NetKey runs that server on your own PC and carries the IPX through the party instead:

|  | The usual way | With NetKey |
|---|---|---|
| Router settings | The host forwards UDP port 213, or everyone uses a server on the internet | **None.** Works behind any home router, even mobile and CGNAT connections |
| Who can join | Anyone who knows the address | **Only players the host lets in**, with an invite code and a key check |
| Encryption | None: IPX travels in the open | **Encrypted** end to end (WireGuard) |
| Who you can play with | Other DOSBox players | DOSBox players **and real retro PCs, VMs and 86Box** in the same party |
| IPX frame types | Not an issue (DOSBox only) | NetKey answers every machine in its own frame type: nothing to set |
| Extras | | Party chat, public party list, a connection test, Network Neighborhood for the VMs |

### DOSBox-X with a full network card (advanced)

Only needed for DOS programs that use NetBEUI or TCP/IP instead of IPX. DOSBox-X's emulated NE2000 card connects to
the NetKey Adapter through Npcap:

1. Install [Npcap](https://npcap.com) with **"Install Npcap in WinPcap API-compatible Mode"** ticked.
2. In NetKey, open **Emulators → DOSBox-X: full network card** and copy the settings into `dosbox-x.conf`. They give
   DOSBox-X its own network address (every DOSBox-X has the same one by default, and two in a party can't see each
   other):

   ```ini
   [ne2000]
   ne2000=true
   nicbase=300
   nicirq=10
   macaddr=AC:DE:48:xx:xx:xx
   backend=pcap

   [ethernet, pcap]
   realnic=NetKey
   ```

3. In DOS, load the drivers your program needs: for IPX, Novell's `LSL`, `NE2000` and `IPXODI` with a `NET.CFG`
   (`FRAME Ethernet_802.2`; see the
   [DOSBox-X networking guide](https://dosbox-x.com/wiki/Guide%3ASetting-up-networking-in-DOSBox%E2%80%90X)); for
   TCP/IP tools like mTCP, DOSBox-X's built-in packet driver (`NE2000 0x60 10 0x300`).

### Windows games in VMware or VirtualBox

- **VMware Workstation:** *Edit → Virtual Network Editor → Change Settings → Add Network* (for example VMnet2), set it
  to **Bridged** to **NetKey Adapter**. Then in your virtual machine's settings set the network adapter to
  *Custom: VMnet2*.
- **VirtualBox:** *Settings → Network → Attached to: Bridged Adapter → NetKey Adapter*.

The virtual machine gets its address from the party, like a PC plugged into the host's switch. Inside Windows, add the
**IPX/SPX protocol** to the network card if your game uses IPX (most 90s games do), with frame type
**Ethernet 802.2**. For Network Neighborhood, add **Client for Microsoft Networks** as well.

### 86Box

In 86Box, open *Settings → Network*, set the mode to **Local Switch**, and paste the **shared secret** from NetKey's
Emulators page. Nothing else to install.

## Is my PC on the party?

No, only your emulators and virtual machines are. Windows itself has its networking turned off on the NetKey Adapter,
so other players can't see your PC, your files or your printers. That's the same when you host: the party's network
lives inside the NetKey service, and nothing on it is routed to your home network or the internet.

What other players *can* reach is your emulators and VMs, just like PCs on a real LAN. Don't share folders you care
about from a VM you take to a party.

## Questions

- **Is it free?** Yes, NetKey is free and non-profit.
- **Do I need a Raspberry Pi?** No. You can host and join from Windows. A Pi ([NetKey for Pi](https://netkey.no))
  is for real retro PCs, and for parties that stay up around the clock.
- **My friend can't see my game.** Check that NetKey's Party page shows your DOSBox as connected, and use **Run test**
  to check the connection. Real retro PCs and virtual machines in the party should use the IPX frame type
  `Ethernet_802.2`; DOSBox players don't need to set anything.
- **A player shows a warning about a network address.** Two machines in the party use the same MAC address (usually
  two DOSBox-X with the default one). The second one is kept off the party until it gets its own: change `macaddr` in
  its `dosbox-x.conf`, or the VM's MAC address.
- **How many players?** Up to 16 machines' worth of NetKey (the host and 15 others); each can bring several emulators
  or VMs.
- **Does hosting use a lot of internet?** No. Everything between players passes through the host, but 90s games send
  a few kilobits to a few hundred kilobits per second per player.

## How it works (technical)

- **Hub and relays.** NetKey clients register with the hub (`relay.netkey.no`) with a secret they generate once; the
  hub derives a permanent ID from it. The hub creates parties, passes join requests and approvals, and gives every
  host–member pair a UDP port pair on a relay. Both ends only send outbound UDP to their port, so no client needs an
  open port. The hub's TLS certificate is pinned. Every packet between members goes through the host, so the hub
  gives each pair the relay with the lowest host + member round trip (every client measures all relays every
  10 minutes); pick a host in the middle of the players.
- **Tunnel.** WireGuard ([wireguard-go](https://git.zx2c4.com/wireguard-go) with the gVisor network stack, in
  process: no WireGuard driver), host `172.30.98.1`, member *n* at `172.30.98.(10+n)`, MTU 1380, keepalive 15 s.
  The invite code carries a fingerprint of the host's key, so a member refuses a different host key from the hub.
- **Layer 2.** Ethernet frames go over VXLAN (VNI 1000+*n*) inside the tunnel. The host is the centre of a star:
  frames between two members pass through it. Full 1514-byte frames are IP-fragmented inside the tunnel, so no
  WireGuard packet on the internet is fragmented.
- **The switch.** The service has a small learning switch. Its ports are the party (or, when hosting, one port per
  member), the **NetKey Adapter** (TAP-Windows6, with every Windows protocol unbound), the **DOSBox IPX server**
  (DOSBox's UDP tunnel on `127.0.0.1:213`, translated to and from real IPX frames in 802.2, Ethernet II, raw 802.3
  and SNAP), the **86Box Local Switch** (UDP multicast on loopback) and the connection test PC.
- **Hosting.** The host adds a **party gateway**: a virtual station at `10.99.0.1` that answers ARP and ping and runs
  DHCP for `10.99.0.0/24` (pool .100–.250, 10-minute leases, broadcast replies for old DOS and Win9x clients,
  ARP probe before a new address, leases saved across restarts). It sends **no router and no DNS** and forwards
  nothing. Member ports are guarded like a NetKey box's bridge: at most 8 MACs per member, no DHCP server replies, no
  claiming the gateway, at most 300 broadcasts per second, no IPv6, TCP MSS clamped to 1290, and a MAC that another
  port already uses is refused and reported. Removing a player cuts their port at once; their key goes 20 s later,
  after their app has heard why.
- **Compatible with NetKey boxes.** Hosting and joining follow the box's protocol (`netkey/party.py` and
  `netkey/lan.py` in the NetKey repository), so boxes join a PC's party and PCs join a box's party, unchanged.

Design notes: [hosting](docs/design-hosting.md), [DOSBox IPX](docs/design-dosbox-ipx.md).

## For developers

```
service/     netkeyd, the Windows service (Go)
  internal/hub       hub client (pinned TLS, events, relays)
  internal/member    joining a party
  internal/host      hosting a party: join requests, approvals, players, host.json
  internal/tunnel    WireGuard + VXLAN, member and host ends, the control port
  internal/sw        the switch, and the guards on member ports
  internal/gateway   the party gateway when hosting (ARP, ping, DHCP)
  internal/ipx       DOSBox IPX server
  internal/lswitch   86Box Local Switch
  internal/tap       the NetKey Adapter (TAP-Windows6)
  internal/probe     the connection test PC
  internal/daemon    the service: settings, identity, the named pipe the app talks to
app/         the app (C#, WinUI 3, Windows App SDK): talks to the service over \\.\pipe\netkey
installer/   Inno Setup script, wizard artwork and third-party notices
docs/        screenshots and design notes
```

The service does the work and keeps a party running when the window is closed; the app is only the window and the
notification-area icon.

### Building the installer (on Windows)

You need Go 1.26 or later, the .NET 10 SDK and Inno Setup 6:

```
winget install GoLang.Go Microsoft.DotNet.SDK.10 JRSoftware.InnoSetup
```

Then, from this folder:

```
powershell -ExecutionPolicy Bypass -File build-windows.ps1
```

It downloads TAP-Windows6 9.27.0 from OpenVPN's GitHub release (checked against a fixed SHA-256), builds the service
and the app, and writes `stage\out\NetKey-<version>-setup.exe`, plus the TAP-Windows6 source archive to attach to
each release.

### Tests

```
cd service
go test ./...
```

The tests run on macOS and Linux too (without the adapter and the Windows service). `internal/host` has an end-to-end
test: a host and a member against a fake hub and relay, where the member's test PC gets its address from the host's
DHCP across the tunnel.

## License

Apache License 2.0, see [LICENSE](LICENSE) and [NOTICE](NOTICE). The name "NetKey" and the logo are not covered by the
license. Bundled third-party software and its licenses are listed in
[installer/THIRD-PARTY.txt](installer/THIRD-PARTY.txt).
