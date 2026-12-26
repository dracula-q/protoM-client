# Third-Party Licenses

protoM clients incorporate the following open-source libraries and fonts:

| Dependency | Version / Pin | License | Purpose |
| --- | --- | --- | --- |
| `filippo.io/edwards25519` | `v1.2.0` | BSD-3-Clause | Curve25519 / Ed25519 primitives |
| `gitlab.com/yawning/edwards25519-extra` | `v0.0.0-20231005122941-2149dcafc266` | BSD-3-Clause | Elligator2 point encoding |
| `golang.org/x/crypto` | `v0.61.0` | BSD-3-Clause | XChaCha20-Poly1305, HKDF, BLAKE2s, scrypt |
| `golang.org/x/net` | `v0.65.0` | BSD-3-Clause | UTS #46 IDN/Punycode domain normalization (`.рф` → `xn--p1ai`) |
| `golang.org/x/sys` | `v0.51.0` | BSD-3-Clause | Linux/Windows/Android OS syscalls (WinINet, DPAPI, Named Pipe, SO_PEERCRED, TUNSETIFF, Netlink SOCK_DIAG) |
| `github.com/godbus/dbus/v5` | `v5.2.2` | BSD-2-Clause | Linux XDG Desktop Portal file picker, KDE proxy D-Bus, and status notifier tray |
| `gvisor.dev/gvisor` (`pkg/tcpip`) | `v0.0.0-20261216230131-f4e48682750a` (`@go`) | Apache-2.0 | Userspace TCP/IP netstack for TUN on Linux, Windows, and Android |
| `gioui.org` | `v0.10.3` | MIT / Unlicense | Native GPU-accelerated Desktop GUI for Linux and Windows |
| `golang.org/x/mobile` | `v0.0.0-20261210021432-8278c22f72ca` | BSD-3-Clause | `gomobile` / `gobind` AAR bindings for Android |
| `github.com/google/btree` | `v1.1.2` | Apache-2.0 | Transitive dependency of gVisor netstack |
| `golang.org/x/time` | `v0.15.0` | BSD-3-Clause | Transitive dependency of gVisor netstack |
| `Inter` font (`Regular`, `Medium`, `SemiBold`) | `v4.1` | SIL OFL 1.1 | Unified sans-serif UI typography (Desktop & Android) |
| `JetBrains Mono` font (`Regular`, `Medium`) | `v2.304` | SIL OFL 1.1 | Tabular monospace telemetry & diagnostic typography |
| AndroidX / Jetpack Compose BOM | `2024.12.01` | Apache-2.0 | Android Kotlin UI framework and lifecycle components |
| `kotlinx.coroutines` / `kotlinx.serialization` | `1.9.0` / `1.7.3` | Apache-2.0 | Android structured concurrency and JSON parsing |

## Optional Runtime Driver (Windows TUN)

Windows TUN mode uses the official **Wintun** driver (`wintun.dll`, GPL-2.0, WireGuard LLC, https://www.wintun.net/).
`wintun.dll` is **not** bundled inside this repository; place the official `amd64/wintun.dll` in a trusted directory (such as the application directory or `System32`) and pass its absolute path via `-wintun-dll` if stored elsewhere.
