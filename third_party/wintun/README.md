# Wintun

The virtual-NIC (TUN) feature on Windows requires **`wintun.dll`** at runtime,
next to `SockNet.exe`. It is not committed to this repo (binary, and covered by
`.gitignore`).

The DLL is **architecture-specific and must match the exe**: an amd64 build needs
`bin/amd64/wintun.dll`, an arm64 build needs `bin/arm64/wintun.dll`. Mixing them
fails at adapter creation. Release zips ship the matching DLL for their arch.

Download the official, signed release from <https://www.wintun.net/> and copy the
DLL for your target here (and next to the built exe):

```powershell
# after `wails build` (amd64)
Copy-Item third_party\wintun\wintun.dll build\bin\

# arm64 build: take bin\arm64\wintun.dll from the same wintun zip instead
```

- Version verified with SockNet: **wintun 0.14.1** (zip SHA256
  `07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51`).
- License: Wintun is distributed by WireGuard LLC under a permissive,
  redistributable license — see wintun.net.

TUN mode also requires running SockNet **as Administrator**.
