# Wintun

The virtual-NIC (TUN) feature on Windows requires **`wintun.dll`** (amd64) at
runtime, next to `SockNet.exe`. It is not committed to this repo (binary, and
covered by `.gitignore`).

Download the official, signed release from <https://www.wintun.net/> and copy
`bin/amd64/wintun.dll` here (and next to the built exe):

```powershell
# after `wails build`
Copy-Item third_party\wintun\wintun.dll build\bin\
```

- Version verified with SockNet: **wintun 0.14.1** (zip SHA256
  `07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51`).
- License: Wintun is distributed by WireGuard LLC under a permissive,
  redistributable license — see wintun.net.

TUN mode also requires running SockNet **as Administrator**.
