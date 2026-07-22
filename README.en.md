English | [中文](README.md)

# SockNet

[![CI](https://github.com/chinadongnet/SockNet/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/chinadongnet/SockNet/actions/workflows/ci.yml?query=branch%3Amain)
[![Release](https://img.shields.io/github/v/release/chinadongnet/SockNet?sort=semver)](https://github.com/chinadongnet/SockNet/releases/latest)

A GUI **multi-line network protocol converter**. Each *line* = one upstream
(SSH tunnel / SOCKS5) + its own local **HTTP proxy** port + an optional,
dedicated **virtual NIC** (global proxy). Start everything at once or toggle
lines individually; once a line is up it shows its **public exit IP** and can be
**speed-tested**.

> Go networking core + Wails v2 (Svelte + TypeScript) desktop frontend.
> Windows-first, cross-platform architecture.

---

## Features

- **Multiple lines in parallel** — configure several SSH / SOCKS5 upstreams,
  each mapped to a different local HTTP proxy port. Ports and virtual-NIC
  names/addresses are validated for uniqueness on save.
- **Two upstream kinds**:
  - **SSH tunnel** — give a server IP, account, and a **password or private key
    (certificate)**; SockNet dials targets through the SSH connection (like
    `ssh -D`), so the server needs no SOCKS5 daemon. Optional `SHA256` host-key
    verification. Private key accepts PEM content or a file path, with an
    optional passphrase.
  - **SOCKS5** — connect to an existing SOCKS5 proxy, optional user/pass
    (RFC 1929).
- **Line groups (acceleration / resilience)** — aggregate several configured
  lines into one virtual line with three strategies: **failover** (priority
  order with automatic switchover and cooldown), **race** (dial members
  concurrently per connection, fastest wins), and **round-robin** (load
  balancing). A group has its own proxy port / virtual NIC like any line.
- **Auth accounts (reusable credentials)** — manage reusable login credentials
  (username + password / certificate) under "设置 · 认证账户" (Settings ·
  Accounts), with an optional **default account**. Pick one from a dropdown when
  configuring a line, so the same SSH key/password is set once and shared across
  many lines — edit it in one place, all lines follow. A key-only account can
  omit the username so each line supplies its own login name.
- **Local HTTP proxy** — HTTPS **CONNECT** tunneling + plain **HTTP**
  forwarding; optional local proxy authentication.
- **Virtual NIC / global mode (Windows)** — create a TUN adapter (Wintun + a
  gVisor userspace netstack) and route the machine's traffic through the
  upstream, so you don't configure a proxy per app. Each line gets its **own**
  netstack and dialer, so multiple NICs can point at different upstreams
  simultaneously. Route takeover can be automatic or manual.
- **Public exit IP display + speed test** (download Mbps / latency), per line.
- **Dashboard** — config overview, per-line network status and exit IP, plus the
  **copyable local proxy addresses** (copy button, or select + Ctrl+C).
- **Statistics** — live aggregates over running lines: total-traffic KPIs,
  per-line traffic share, upstream-type distribution, and a per-line breakdown.
- Live state / traffic / connection count / uptime / logs.
- **Config export / import** — export all lines to a JSON backup in one click, or
  import from a file (imported lines load into the editor for review/completion
  before you save). Each line has an optional **note** for OS, installed
  services, alternate IPs, etc. Disabled lines save as **drafts** (no credentials
  required yet), so you can keep a server address book and fill it in over time.
- **Portable config** — `config.json` lives next to the exe and travels with it.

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
    httpproxy/     Local HTTP proxy (CONNECT tunnel + forward + auth)
    upstream/      SSH / SOCKS5 / Direct / Group (failover·race·round-robin) upstreams
    stats/         Atomic counters + active-connection registry (graceful stop)
    tunstack/      Virtual NIC: Wintun device + gVisor netstack + route config (Windows)
  engine/          Single-line lifecycle (Engine) + multi-line management (Supervisor)
  config/          Config schema / validation / portable persistence / credential sealing
  secrets/         OS credential vault (Windows Credential Manager, advapi32 Cred*)
  logging/         Bounded ring buffer + per-line prefixing
app/               Wails binding layer + event adapter (the only Wails dependency)
frontend/          Svelte + TypeScript UI
cmd/mocksocks5/    Test-only local SOCKS5 server
```

The key abstraction `core.Upstream` is just a named, health-checkable `Dialer`;
all outbound dials from the HTTP proxy and the virtual NIC go through it, so SSH
and SOCKS5 upstreams share a single path. The SSH tunnel dials via a
`direct-tcpip` channel, fully transparent to the proxy layer; session-based
upstreams implement `Connector` so authentication is validated at start.

## Build & run

Prerequisites: **Go 1.25+**, **Node 20+**, the [Wails CLI](https://wails.io/),
and the WebView2 runtime (bundled with Windows 11).

```powershell
go install github.com/wailsapp/wails/v2/cmd/wails@v2.6.0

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
2. Pick the upstream type (SSH / SOCKS5 / group / direct) and fill in the server
   address; for SSH set the account plus a password or "Certificate (private
   key)". Click "Test upstream" to verify. **Direct** needs no server: it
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
2. Put **`wintun.dll`** (amd64) next to the exe — see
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

`config.json` lives **next to the exe** (portable). Its shape is
`{ version, instances[], logLevel, encryptCredentials }`, where each instance
holds `note / upstream / listen / tun`. **It may contain SSH private
keys/passwords; it is excluded by `.gitignore` — never commit or share it.**

The root also holds `credentials` (the auth-account library) and
`defaultCredentialId`; a line's `upstream.credentialId` references one account.

**Export / import**: the "导出" (Export) button in the top bar writes the current
config to a JSON file (with plaintext credentials — a full backup, keep it
safe); "导入" (Import) reads a JSON file into the editor for review before you
save. See [`examples/config.example.json`](examples/config.example.json) for the
format (SSH / SOCKS5 / line-group plus a referenced auth account).

## Test script

`test-proxies.ps1` (placed next to the exe) reads `config.json` and tests each
local HTTP proxy for exit IP and latency:

```powershell
.\test-proxies.ps1          # exit IP + latency
.\test-proxies.ps1 -Speed   # also measure download Mbps
```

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
  and URLs you visit — sensitive browsing metadata. Records stay in memory only
  (1000-entry ring), are never written to disk, are discarded on exit, and can be
  cleared from the Stats page at any time.
- Note the **log pane is independent of that switch**: while proxying, target
  hosts are always written to the in-memory log ring (1000 entries) for
  diagnostics. A URL's **path and query** are logged only when detail statistics
  is on. Neither is persisted to disk; the log pane's "clear" now purges the
  backend ring as well as the view.
- SSH host keys are not verified by default (a warning is logged); provide a
  `SHA256:` fingerprint to prevent MITM.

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

## Changelog

See [CHANGELOG.md](CHANGELOG.md); downloadable builds are on the
[Releases](https://github.com/chinadongnet/SockNet/releases) page.

## License

[MIT](LICENSE)
