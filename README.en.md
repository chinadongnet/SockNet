English | [中文](README.md)

# SockNet

[![CI](https://github.com/chinadongnet/SockNet/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/chinadongnet/SockNet/actions/workflows/ci.yml?query=branch%3Amain)
[![Release](https://img.shields.io/github/v/release/chinadongnet/SockNet?sort=semver)](https://github.com/chinadongnet/SockNet/releases/latest)

A GUI **multi-line network protocol converter**. Each *line* = one upstream
(SSH tunnel / SOCKS5 / direct / group / chain) + its own local proxy port
(**HTTP and SOCKS5 share the same port**, auto-detected from the first byte) + an
optional, dedicated **virtual NIC** (global proxy). Start everything at once or
toggle lines individually; once a line is up it shows its **public exit IP** and
can be **speed-tested**.

> Go networking core + Wails v2 (Svelte + TypeScript) desktop frontend.
> Windows-first, cross-platform architecture.

---

## Features

- **Multiple lines in parallel** — configure several upstreams, each mapped to a
  different local proxy port. Ports and virtual-NIC names/addresses are validated
  for uniqueness on save.
- **Three upstream kinds**:
  - **SSH tunnel** — give a server IP, account, and a **password or private key
    (certificate)**; SockNet dials targets through the SSH connection (like
    `ssh -D`), so the server needs no SOCKS5 daemon. Optional `SHA256` host-key
    verification. Private key accepts PEM content or a file path, with an
    optional passphrase.
  - **SOCKS5** — connect to an existing SOCKS5 proxy, optional user/pass
    (RFC 1929).
  - **Direct** — no remote server at all: publish **this machine's own network
    egress** as a proxy. Combined with the egress-NIC setting below, a multi-homed
    host can run one direct line per NIC and expose several proxies that each
    leave over a different physical link. A direct line cannot enable the virtual
    NIC (the default route would loop its own outbound traffic back into the
    adapter; validation rejects it).
- **Line groups (acceleration / resilience)** — aggregate several configured
  lines into one virtual line with three strategies: **failover** (priority
  order with automatic switchover and cooldown), **race** (dial members
  concurrently per connection, fastest wins), and **round-robin** (load
  balancing). A group has its own proxy port / virtual NIC like any line.
- **Proxy chain (multi-hop)** — **cascade** several configured lines into one
  virtual line: traffic exits through **hop 1 → hop 2 → …**, landing at the last
  hop (e.g. `direct-NIC A → SSH jump host → SOCKS5 exit`). Order is the jump
  order and can be reordered; each hop reuses the referenced line's server and
  credentials. It works by carrying each hop's handshake over the previous hop's
  transport, transparent to the proxy layer. A chain is a **series** link: if any
  hop is down the whole chain is unusable (the opposite of a group's tolerant,
  parallel behaviour). A chain has an **egress-NIC** option applied to
  its **first hop** (the only hop dialed from the local machine), so a multi-homed
  host can choose which NIC the whole chain leaves from; empty keeps the first
  hop line's own setting. A **direct line may only be the first hop**; chains and
  groups may nest each other (reference cycles are detected on save). Each hop can be **speed-tested** (the **cumulative** speed
  up to that hop, over the real path through the earlier hops — compare adjacent
  hops to see which one is slow) and the whole chain can be **speed-tested end to
  end** and show its exit IP — neither requires the line to be running. These are
  independent probes that do not pass through the running local port, so they do
  not appear in the logs.
  **UDP does not traverse a chain** (in global mode only DNS passes, over
  DNS-over-TCP; other UDP falls back to TCP).
- **Auth accounts (reusable credentials)** — manage reusable login credentials
  (username + password / certificate) under "设置 · 认证账户" (Settings ·
  Accounts), with an optional **default account**. Pick one from a dropdown when
  configuring a line, so the same SSH key/password is set once and shared across
  many lines — edit it in one place, all lines follow. A key-only account can
  omit the username so each line supplies its own login name.
- **Local proxy: HTTP and SOCKS5 on one port** — the first byte of each
  connection selects the protocol: `0x05` goes to the SOCKS5 server (RFC 1928
  CONNECT), anything else to the HTTP proxy (HTTPS **CONNECT** tunneling + plain
  **HTTP** forwarding). No extra port to configure; both protocols share the same
  local authentication and byte accounting.
- **Upstream egress NIC** (`upstream.localIP`) — on a multi-homed host, pin which
  local interface is used to reach the upstream (both TCP dials and SOCKS5 UDP
  ASSOCIATE bind to it). Default is automatic, per the system routing table.
- **Configurable listen address** — each line binds to local-only, LAN
  (`0.0.0.0`), or a specific interface IP; the UI prompts you to enable local
  auth when you expose it to the LAN.
- **Virtual NIC / global mode (Windows)** — create a TUN adapter (Wintun + a
  gVisor userspace netstack) and route the machine's traffic through the
  upstream, so you don't configure a proxy per app. Each line gets its **own**
  netstack and dialer, so multiple NICs can point at different upstreams
  simultaneously. Route takeover can be automatic or manual.
- **Public exit IP display + speed test** (download Mbps / latency), per line.
- **Dashboard** — config overview, per-line network status and exit IP, plus the
  **copyable local proxy addresses** (copy button, or select + Ctrl+C). Also:
  - **Local NIC list** — every adapter on this machine with its IPv4/IPv6
    addresses (CIDR form); click an address to copy. Down and loopback adapters
    are listed too, flagged as such.
  - **Speed-test all** — tests every running line in turn (sequentially, so the
    lines don't compete for the same uplink), reporting download Mbps and
    latency; single lines can be tested individually.
  - **Copy all proxies** — optionally substitute a local NIC's IP for the host
    (default keeps each line's own listen address) and pick HTTP / SOCKS5 /
    both. Lines that don't listen on `0.0.0.0` are flagged, since the
    substituted address won't be reachable from other machines.
- **Statistics** — live aggregates over running lines: total-traffic KPIs,
  per-line traffic share, upstream-type distribution, and a per-line breakdown.
- **Detail statistics (opt-in, off by default)** — records one row per
  connection: time, line, protocol, client, target host/port/IP, URL, bytes
  up/down, duration and errors. A **summary view** accumulates per-destination
  (host:port) connection counts and traffic for the life of the process —
  independent of the detail ring's eviction, with a configurable cap on
  distinct destinations — sortable by connection count, bytes up/down, total
  traffic or time. Everything lives in memory only (details in a 1000-entry
  ring, oldest evicted), is never written to disk, and is discarded on exit.
  It is sensitive browsing metadata — see [Security notes](#security-notes).
- Live state / traffic / connection count / uptime / logs.
- **Config export / import** — export all lines to a JSON backup in one click, or
  import from a file (imported lines load into the editor for review/completion
  before you save). Each line has an optional **note** for OS, installed
  services, alternate IPs, etc. Disabled lines save as **drafts** (no credentials
  required yet), so you can keep a server address book and fill it in over time.
- **Portable config** — `config.json` lives next to the exe and travels with it.
- **Version badge + update check** — the title bar shows the running version; at
  startup (optional) SockNet asks the GitHub Releases API for the newest version
  and, if there is one, highlights it in the title bar with a one-click link to
  the download page. Settings → "关于与更新" also checks on demand and shows the
  release notes.
- **System tray (Windows)** — closing the window minimizes to the notification
  area and proxies keep running in the background. The tray menu mirrors each
  line's live state (running/stopped + listen address, refreshed ~1/s); click a
  line to start/stop it, plus Start All / Stop All / Show Window / Quit. A
  single click on the icon restores the main window.

## UI

Master–detail layout: a compact line list on the left (status at a glance), the
selected line's config and live status on the right, and the log as a
collapsible drawer. Common fields are shown directly; the rest live under an
"Advanced" toggle.

## Architecture

The core engine is pure Go with no UI dependency and is independently testable.
Only `main.go` and `internal/app` are Wails-aware.

```
internal/
  core/            Contracts: Dialer / Upstream / PacketDialer / Connector / Events / State
    mixed/         One-port protocol split: sniff first byte, 0x05 → SOCKS5, else HTTP
    httpproxy/     Local HTTP proxy (CONNECT tunnel + forward + auth)
    socksproxy/    Local SOCKS5 server (RFC 1928 CONNECT + RFC 1929 auth)
    upstream/      SSH / SOCKS5 / Direct / Group (failover·race·round-robin) / Chain (multi-hop) upstreams
    stats/         Atomic counters + active-connection registry (graceful stop)
    flowlog/       Detail statistics: bounded per-connection ring (opt-in, memory only)
    tunstack/      Virtual NIC: Wintun device + gVisor netstack + route config (Windows)
  engine/          Single-line lifecycle (Engine) + multi-line management (Supervisor)
  config/          Config schema / validation / portable persistence / credential sealing
  secrets/         OS credential vault (Windows Credential Manager, advapi32 Cred*)
  logging/         Bounded ring buffer + per-line prefixing
  version/         Build version (overridable via -ldflags) + semver comparison
  update/          GitHub Releases check (read-only: never downloads or installs)
app/               Wails binding layer + event adapter (the only Wails dependency)
frontend/          Svelte + TypeScript UI
cmd/mocksocks5/    Test-only local SOCKS5 server
```

**Outbound.** The key abstraction `core.Upstream` is just a named,
health-checkable `Dialer`; all outbound dials from the HTTP proxy, the SOCKS5
server and the virtual NIC go through it, so all five upstream kinds (SSH /
SOCKS5 / direct / group / chain) share a single path with global mode. The SSH
tunnel dials via a `direct-tcpip` channel, fully transparent to the proxy layer;
session-based upstreams implement `Connector` so authentication is validated at
start. A group itself implements `Upstream`, so callers cannot tell a group from
a single line. A **chain** does the same by injecting the previous hop as the
next hop's underlying dialer (SOCKS5's forward dialer / SSH's TCP transport):
the cascade is wired at construction, so at runtime it just delegates to the last
hop with no extra overhead.

**Inbound.** A line binds exactly one port and wraps it in `mixed.Listener`,
which sniffs each connection's first byte and splits: `0x05` (the SOCKS5 version
byte, never the first byte of an HTTP method) goes to `socksproxy`, everything
else surfaces through `Accept` to `http.Server`. One port therefore serves both
protocols, sharing the same local auth, byte accounting and graceful shutdown.

## Build & run

Prerequisites: **Go 1.25+**, **Node 20+**, the [Wails CLI](https://wails.io/),
and the WebView2 runtime (bundled with Windows 11).

```powershell
go install github.com/wailsapp/wails/v2/cmd/wails@v2.13.0

wails dev            # hot-reload development
wails build          # produces build/bin/SockNet.exe (host architecture)
go test ./...        # core engine tests (no external dependencies)

wails build -platform windows/amd64   # x64
wails build -platform windows/arm64   # ARM64 (e.g. Snapdragon X / SQ devices)
```

> Releases ship both **windows-amd64** and **windows-arm64** packages. The
> `wintun.dll` required for the virtual NIC **must match the exe's
> architecture** (release zips bundle the right one) — see
> [third_party/wintun](third_party/wintun/README.md).

> Pinned deps: `tun2socks/v2 v2.6.0` + a compatible gVisor, built with Go 1.25.
> Set `GOTOOLCHAIN=local` to avoid an automatic toolchain download.

## Usage

1. Open `SockNet.exe` → "+ Add line" on the left.
2. Pick the upstream type (SSH / SOCKS5 / group / chain / direct) and fill in the
   server address; for SSH set the account plus a password or "Certificate
   (private key)". Click "Test upstream" to verify. **Chain** needs no server:
   pick already-configured lines as ordered hops (hop 1 → hop 2 → …), reorder
   them, and speed-test each hop on its own. **Direct** needs no server: it
   publishes the local machine's own network egress (optionally pinned to one
   NIC) as a proxy — multi-homed hosts can create one direct line per NIC to
   expose several proxies at once.
3. Set the local proxy port (default 18080; auto-incremented per line). The
   virtual NIC is off by default — enable it only for global mode.
4. Click the line's "Start" or "Start all" at the top, then point your
   browser/app's proxy at `http://127.0.0.1:<port>` (HTTP) or
   `socks5://127.0.0.1:<port>` (SOCKS5 — same port, protocol auto-detected).
5. Once connected, view the **public exit IP** and run a **speed test**.

### Virtual NIC / global mode (Windows)

**Requirements (both needed):**
1. Run `SockNet.exe` **as Administrator** (to create the adapter and change
   routes).
2. Put **`wintun.dll`** next to the exe, **matching the exe's architecture**
   (amd64 exe needs the amd64 DLL, arm64 needs arm64; release zips bundle the
   right one) — see
   [`third_party/wintun/README.md`](third_party/wintun/README.md).

- **Automatic route takeover** (default): assigns the adapter IP/DNS, adds a
  bypass route excluding the upstream server (to avoid a loop), and points the
  default route at the NIC via `0.0.0.0/1` + `128.0.0.0/1`; restored on stop.
- **Manual mode**: only creates the adapter and netstack, runs **no netsh /
  PowerShell / route**, and shows the commands for you to run under "Route
  steps".
- **All TCP** is proxied. **UDP**: SOCKS5 upstreams relay all UDP via **UDP
  ASSOCIATE** (QUIC/HTTP3, games, etc.); the SSH protocol has no UDP
  forwarding, so only DNS passes (as DNS-over-TCP) and other UDP falls back to
  TCP. **DNS** always resolves through the upstream (UDP relay or
  DNS-over-TCP).

## Configuration file

`config.json` lives **next to the exe** (portable). The root is
`{ version, instances[], logLevel, credentials[], defaultCredentialId,
encryptCredentials, detailStats }`, where each instance holds
`note / upstream / listen / tun`. **It may contain SSH private keys/passwords;
it is excluded by `.gitignore` — never commit or share it.**

Common fields:

| Field | Meaning |
|---|---|
| `upstream.type` | `ssh` / `socks5` / `direct` / `group` / `chain` |
| `upstream.localIP` | Local NIC address to bind when reaching the upstream; empty = automatic |
| `upstream.memberIds` + `strategy` | Group members and strategy (`failover` / `race` / `roundrobin`) |
| `upstream.memberIds` (`type=chain`) | The chain's **ordered** hop lines (array order = jump order); `strategy` unused |
| `upstream.localIP` (`type=chain`) | Chain egress NIC: applied to the first hop's local bind; empty = keep the first hop's own setting |
| `upstream.credentialId` | References an account in `credentials[]` |
| `listen.host` | `127.0.0.1` (local only) / `0.0.0.0` (LAN) / a specific interface IP |
| `listen.auth` | Local proxy auth; `null` = off. Shared by HTTP and SOCKS5 |
| `detailStats` | Detail-statistics switch, default `false` (root-level, global) |
| `detailSummaryMax` | Cap on distinct destinations (host:port) the summary accumulates; `0`/absent = 10000, ceiling 500000 (root-level) |
| `disableUpdateCheck` | Skip the startup GitHub release check, default `false` (root-level) |

**Export / import**: the "导出" (Export) button in the top bar writes the current
config to a JSON file (with plaintext credentials — a full backup, keep it
safe); "导入" (Import) reads a JSON file into the editor for review before you
save. See [`examples/config.example.json`](examples/config.example.json) for the
format — all five upstream kinds (SSH / SOCKS5 / direct / line-group / chain), a
LAN-bound listener with local auth, and a referenced auth account. A unit test
keeps that file in sync with the current schema.

## Test script

[`scripts/test-proxies.ps1`](scripts/test-proxies.ps1) reads the `config.json`
sitting beside it and tests each local HTTP proxy for exit IP and latency.
**Copy it next to the exe** (alongside `config.json`) before running:

```powershell
Copy-Item scripts\test-proxies.ps1 build\bin\

cd build\bin
.\test-proxies.ps1          # exit IP + latency
.\test-proxies.ps1 -Speed   # also measure download Mbps
.\test-proxies.ps1 -Timeout 30
```

It uses the `curl.exe` bundled with Windows. The script walks **every** line in
the config (including disabled ones), so lines that aren't running will report
"失败" (failed) — that is expected.

## Security notes

- By default, config (including passwords/keys) is stored as plain JSON next to
  the exe, as with clash/v2ray-style tools; keep it safe and out of version
  control (ignored by default).
- **Encrypted credential storage** (sidebar toggle): passwords / private keys /
  passphrases move into the **Windows Credential Manager** (DPAPI-encrypted per
  user), leaving only `@wincred` placeholders in `config.json`; large keys are
  chunked automatically. Note the config is no longer fully portable while
  enabled (credentials stay with the Windows user).
- The local proxy binds to `127.0.0.1` by default; each line's "listen address"
  setting can switch it to LAN (`0.0.0.0`) or a specific interface IP — enable
  local proxy auth when exposing it.
- **Detail statistics are off by default.** Enabling them records the hostnames
  and URLs you visit — sensitive browsing metadata. Details stay in a 1000-entry
  in-memory ring; the summary additionally accumulates per-destination
  (host:port) counts and traffic — no URLs or client addresses — capped at
  10000 distinct destinations by default (ceiling 500000, far below 500 MB).
  Nothing is written to disk, everything is discarded on exit, and both can be
  cleared from the Stats page at any time.
- Note the **log pane is independent of that switch**: while proxying, target
  hosts are always written to the in-memory log ring (1000 entries) for
  diagnostics. A URL's **path and query** are logged only when detail statistics
  is on. Neither is persisted to disk; the log pane's "clear" now purges the
  backend ring as well as the view.
- SSH host keys are not verified by default (a warning is logged); provide a
  `SHA256:` fingerprint to prevent MITM.
- **Update check** — one anonymous HTTPS GET at startup to GitHub's public
  Releases API ([GitHub REST API ·
  Releases](https://docs.github.com/rest/releases/releases#get-the-latest-release)):

  ```
  GET https://api.github.com/repos/chinadongnet/SockNet/releases/latest
  Accept: application/vnd.github+json
  User-Agent: SockNet/<version>
  ```

  It reads only `tag_name`, `html_url`, `body` (release notes, truncated to 4000
  chars) and `published_at`, then compares the tag with this build's version.
  **Nothing about your configuration, lines, or usage is uploaded**, and no token
  is sent (anonymous requests are rate-limited by GitHub to 60/hour per source
  IP; this app makes at most one per launch). GitHub sees only what any HTTP
  request reveals: source IP and the User-Agent above. The check is read-only and
  **never downloads or installs anything** — upgrading means following the link
  and doing it yourself. The request does not go through SockNet's own proxy
  lines — it uses Go's default transport, so it honours `HTTP_PROXY` /
  `HTTPS_PROXY` and is otherwise a direct connection. Turn it off in Settings → "关于与更新" (config field
  `disableUpdateCheck`); the manual check stays available either way. The
  endpoint is defined in [`internal/update/update.go`](internal/update/update.go).

## Roadmap

- [x] SSH / SOCKS5 → local HTTP proxy (CONNECT + forward + auth)
- [x] SSH password / private-key (certificate) auth, host-key verification
- [x] Multiple lines: a dedicated HTTP proxy port per line
- [x] Virtual NIC / global mode (Windows, TCP + DNS); per-line NIC
- [x] Per-line public exit IP + speed test
- [x] Multi-line fallback / racing / load balancing (line groups)
- [x] Full UDP support in global mode (SOCKS5 upstreams, UDP ASSOCIATE)
- [x] Encrypted credential storage (Windows Credential Manager, optional)
- [x] Local SOCKS5 proxy on the same port (CONNECT, shares HTTP's port/auth)
- [x] Upstream egress NIC selection (multi-homed hosts pick the outbound interface)
- [x] Direct lines: publish the local network (per NIC) as HTTP/SOCKS5 proxies
- [x] Native Windows ARM64 release package
- [x] Detail statistics: per-connection target / URL / byte log (opt-in, off by default)
- [x] Proxy chain: cascade lines into multi-hop jumps (per-hop + whole-chain speed test; chains/groups nest)

## Changelog

See [CHANGELOG.md](CHANGELOG.md); downloadable builds are on the
[Releases](https://github.com/chinadongnet/SockNet/releases) page.

## License

[MIT](LICENSE)
