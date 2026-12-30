# protoM Clients Guide (Linux, Windows, Android)

Complete feature reference, architecture overview, setup instructions, and CLI/GUI documentation for protoM clients across **Linux amd64**, **Windows amd64**, and **Android arm64-v8a**.

- Protocol & cryptography: [protocol.md](https://github.com/dracula-q/protoM/blob/master/docs/protocol.md)
- Server, relay, Admin API & metrics: [README.en.md](https://github.com/dracula-q/protoM/blob/master/README.en.md)
- Visual design system & tokens (Dark Obsidian & Light "Лён"): [design-system.md](design-system.md) · [design-tokens.json](design-tokens.json)
- Architectural comparison with Throne: [throne-comparison.md](throne-comparison.md)
- Redesign & audit-fixes acceptance report: [redesign-acceptance-report.md](redesign-acceptance-report.md)
- Mascot skeletal rig & atlas pipeline: [mascot-rig.md](mascot-rig.md)
- Android VPN without local SOCKS5/HTTP: [android-network.ru.md](android-network.ru.md) (RU)
- Icons, Linux/Noctalia installation and Windows resources: [icons.ru.md](icons.ru.md) (RU)
- Automated releases, signing and secrets: [releases.ru.md](releases.ru.md) (RU)
- Полная инструкция на русском: [clients.ru.md](clients.ru.md)

---

## 1. Programs Overview

| Program | Platforms | Purpose |
| --- | --- | --- |
| **`protom-gui`** | Linux, Windows | Native frameless desktop GUI (Gio) supporting **Dark (`Obsidian`)** and **Light (`Лён`)** themes: single-window responsive layout (`440×680`–`1920×1080`), 4-panel dockable monitoring workspace (Charts `1m`/`5m`/`15m` RX/TX & streams, Statistics, live Connections with process attribution, Logs), shared Server Library & lossless Connection Profiles with decoupled routing layers, non-blocking async multiline Import editor + native OS file pickers (including Save-As diagnostic export via XDG Portal / Win32 `GetSaveFileNameW`), scrollable 100+ rule Routing Editor with searchable Throne/GeoSite/GeoIP catalog & separated `Proxy Antizapret` / `Proxy Refilter` / `Proxy China Blocked` presets, Desktop Per-App Split Tunneling (`Apps`), URL subscriptions, Kill Switch, articulated 2D skeletal Mascot (47-bone rig, Verlet scarf physics, continuous window-wide gaze, 2-bone panel-edge IK), system tray, verified auto-updates, and EN/RU localization. |
| **`protom-desktop`** | Linux, Windows | Pure-Go (`CGO_ENABLED=0`) CLI/daemon managing encrypted profiles/servers, subscriptions, settings (including `--theme dark\|light` and `--mirror direct\|jsdelivr_fastly\|jsdelivr_cf`), updates, local IPC session control, unified TUN domain & per-app routing, and the minimal privileged **TUN helper** (`protom-desktop helper`). |
| **`protom-client`** | Linux, Windows, Android CLI | Minimal static CLI proxy (`SOCKS5`/`HTTP`) reading plain `client.json` for servers, routers, Termux, and headless scripts. |
| **Android App** | Android 8.0+ (API 26+) | Native Kotlin + Jetpack Compose + `gomobile` (`VpnService`) client with **Dark** & **Light (`Лён`)** themes, three bottom tabs on phones (**Overview**, **Routing rules**, **More**) and a tablet navigation rail (up to 200% font scale, IME/cutout safe); **More** is a compact list leading to Profiles, Servers, Subscriptions, Diagnostics and Settings. Shared Server Library & lossless Profiles (profile list with a single transition to routing, no duplicate editor), async multiline Import + SAF file picker + `CreateDocument` diagnostic export, 100+ personal Rules, combined **Domains & sets** tab with per-profile ready-set checkboxes, quick templates/layers, download mirror and per-set data updates, per-app split tunneling with real OS icons, configurable tunnel MTU (576–65535, default 1500), staged diagnostics journal with cancel and offline pre-VPN runs, reorderable/fullscreen Traffic/Connections/Logs tabs, Quick Settings Tile, boot/Always-on VPN, Kill Switch, subscriptions, and EN/RU localization. |
| **`protom-server`** / **`protom-relay`** | Linux (`amd64`, `arm64`) | Exit server (with Admin HTTP API, `/sub/{token}` provider, and Prometheus `/metrics`) and blind entry relay (with `/metrics`). |

---

## 2. Architecture & Session Modes

- [`core/`](../core/): Session lifecycle engine (`idle -> starting -> running -> stopping -> idle`), unified routing normalizer (`NormalizeRoutingConfig` combining profile `RoutingConfig`, legacy `balance.pin`, `SplitTunnel`, and `OutboundPolicy`), high-scale microsecond `core.Router` (`O(labels)` exact/suffix hash-map lookup supporting single-label TLDs & UTS #46 IDN Punycode `.ru`/`.рф` via `golang.org/x/net/idna`, `O(log N)` merged-interval IPv4/IPv6 CIDR binary search, Desktop executable basename/path `Apps` matching, and configurable `DefaultAction` `proxy`/`direct`/`block`), dry-run `EvaluateRoute`, `ProcessResolver` wiring into `socks5`/`httpproxy`/`tunnel`, per-flow `AttributedDatagrams` UDP attribution (zero cross-flow server bleed; `—` while unknown), live connection tracker (`Connections()`), `900`-sample 1 Hz metrics ring (`1m`/`5m`/`15m`), Kill Switch lifecycle, sleep/wake & network-change DNS cache reset (`OnNetworkOrPowerChange`), `Probe`, and cancellable `Diagnose`.
- [`internal/profiles/`](../internal/profiles/) & [`internal/profiles/routingcompile/`](../internal/profiles/routingcompile/): Single canonical routing compiler (`routingcompile.BuildCoreRoutingConfig` shared across Desktop GUI runtime, Route Check, `protom-desktop` CLI, and Android `mobile/` — providing consistent rule evaluation for equivalent inputs; Route Check simulates supplied inputs and cannot observe actual traffic or its OS app ownership), decoupled **Shared Server Library** (`ServerEntry` with live `ServerID` → name resolution across renames) and **Connection Profiles** (`ProfileSpec` / `ProfilePatch` with `ExpectedRevision` / `ErrProfileConflict` and lossless updates), synchronized RuleSet status (`RuleSetAttachmentStatus`: `active` | `attached_disabled` | `not_attached`, `AttachRuleSetToProfile`, `SetRuleSetEnabled`), 7 built-in `RuleSet` templates (`Bypass LAN / Private`, `Bypass Russia`, `Proxy AntiZapret / Re:filter`, `Proxy Russia Blocked`, `Bypass Iran`, `Bypass China`, `Block Ads` with honest offline starter vs. downloaded GeoSite/GeoIP `CoverageSummary`) + 6 one-click `RoutingPreset` profiles (`ApplyRoutingPreset`), multi-URL remote HTTPS RuleSet preview/update (`16 MiB` per file / `500,000` entries, `.txt`/`.lst`, sing-box `.json`, and clean-room pure-Go binary `.srs` v1..v4 decoding, `RewriteRuleSetMirrorURL`, and atomic last-known-good fallback), and whole-vault `XChaCha20-Poly1305` encryption.
- [`internal/settings/`](../internal/settings/), [`internal/subscriptions/`](../internal/subscriptions/), [`internal/updater/`](../internal/updater/), [`internal/logbuf/`](../internal/logbuf/): Persisted client settings (`Theme` `"dark"`/`"light"` defaulting to `"dark"`, `RuleSetMirror` `"direct"`/`"jsdelivr_fastly"`/`"jsdelivr_cf"` defaulting to `"direct"`, binary split/tab `DockLayout`, `WindowSize`, compact sidebar state, `ShorohSettings`), hardened URL subscriptions with sync diffs, `SHA256SUMS`-verified updater, and redacted `INFO`/`DEBUG`/`WARN`/`ERROR` log ring + diagnostic bundle export.
- [`internal/platform/`](../internal/platform/): Native OS file pickers (`OpenProfileFileDialog`: Linux XDG Desktop Portal + `zenity`/`kdialog`; Windows `GetOpenFileNameW`; `2 MiB` cap), Desktop Per-App Split Tunneling (`ResolveSocketProcess` & `ListInstalledDesktopApps`: Linux kernel Netlink `SOCK_DIAG` with `/proc/net` fallback + cached `/proc/<pid>/fd` & `/proc/<pid>/exe` + `.desktop` discovery; Windows `CGO_ENABLED=0` `iphlpapi.dll` `GetExtendedTcpTable`/`GetExtendedUdpTable` + `QueryFullProcessImageNameW` + Toolhelp32 running/installed app discovery; `PerAppSplitSupport()` reporting `Supported: true` with honest same-user scope notes), GNOME/KDE/WinINet system proxy journaling, authenticated IPC (`SCM_RIGHTS` on Linux; SDDL Named Pipe on Windows), 3-tier Linux DNS cascade, IPv4+IPv6 TUN routing, OS Kill Switch, autostart, sleep/wake monitor, and zero-CGO tray.
- [`internal/tunnel/`](../internal/tunnel/): Userspace TCP/IP stack (`gvisor.dev/gvisor/pkg/tcpip`) with unified pre-flight policy check (`ValidateTunnelPolicyWithOptions`), port-53 UDP+TCP DNS hijack & TTL-aware domain-IP cache, **TLS ClientHello SNI and HTTP `Host` sniffing** before outbound selection (preserving exact vs suffix domains, original wire destination IPs, zero duplicate first-byte sends, and fail-closed `conflict:shared_ip_pin` blocking when an opaque non-SNI flow targets a shared IP with conflicting strict pins), per-flow UDP attribution (`DialUDPBalanced`), QUIC filter (`UDP/443`), and strict `IPv6Block` zero-leak policy.

### Desktop Connection Modes
1. **`local`**: Local `SOCKS5` and `HTTP/HTTPS` proxy on `127.0.0.1` without OS network changes or elevation.
2. **`system-proxy`**: Applies and journal-restores OS proxy settings (GNOME `gsettings` + KDE `kioslaverc` on Linux; WinINet on Windows).
3. **`tun`**: Full-system userspace TCP/IP tunnel (gVisor) supporting domain routing rules and strict per-server domain pins (`twitch.tv -> Amsterdam`, `google.com -> Helsinki`), IPv4 + IPv6 leak protection, 3-tier Linux DNS cascade, port-53 DNS cache + TLS SNI / HTTP `Host` sniffing, and dynamic bypass refresh on network changes.

### How client routing affects WARP

The client profile selects a protoM server or bypasses the tunnel. Only the selected server evaluates its own [egress rules](https://github.com/dracula-q/protoM/blob/master/README.en.md#warp-by-default-with-direct-exceptions). A site pinned to a second VPS uses that VPS's rules. Client `direct` bypasses protoM. Server `DIRECT` keeps the tunnel to the VPS and connects to the site from the VPS's IP.

In TUN mode the built-in DNS interceptor normally forwards to `1.1.1.1:53`. An updated server can send standard proxied DNS queries over TCP via SOCKS5 without a client update. To test TUN, use a fresh connection without an explicit proxy and compare with a separate local `socks5h://` test.

Actual DNS scheme: inside TUN (including Android VPN) the virtual DNS is `198.18.0.2`; UDP and TCP port 53 are intercepted and ordinary queries go through the protoM tunnel to the fixed upstream `1.1.1.1:53` (a SOCKS5-capable server may relay DNS over TCP). Static direct IP/CIDR rules can bypass DNS for a specific resolver, but excluded **domains** do not bypass DNS: their queries still go through the tunnel, while the connection to the resolved IP goes direct. There is no user DNS/DoH/DoT setting; DoH/DoT are not intercepted as DNS, and TUN blocks IPv6 (AAAA responses are cached, IPv6 connections are not opened). The client → protoM server hop is encrypted by the protocol; the server → `1.1.1.1:53` hop is plain DNS. Android details are in [android-network.ru.md](android-network.ru.md#фактическая-схема-dns).

---

## 3. Privileged TUN Helper (`protom-desktop helper`)

Run the minimal privileged helper instead of running `protom-gui` as `root` / Administrator.

On Linux the GUI and `protom-desktop start tun` ask for administrator authorization **once** to install a protected helper. Later TUN launches reuse that helper and do not ask again unless the helper binary changed, the protected files were replaced or became writable, the recorded user no longer matches, or the helper privileges were lost. If the client binary changed, the next TUN start after the active session and Kill Switch have stopped asks once to refresh the protected helper and then starts the updated helper. An unchanged client does not ask again. A denied or cancelled Polkit prompt is not treated as success, even if the previous helper is still running. If systemd units are present but the socket does not answer, the client asks once to re-enable or reinstall the helper. The installer copies the already authorized running executable and does not reopen a user-writable path after authorization. When `protom-gui` and `protom-desktop` are installed in the same directory, both use the `protom-desktop` helper binary so switching between GUI and CLI does not ask again. Local, system-proxy, Windows, and Android modes are unchanged. The GUI itself is never given setuid bits or file capabilities.

What the one-time authorization installs:

- root-owned helper binary `/usr/lib/protom/protom-tun-helper` (`0755`, not group/world writable)
- trust record `/usr/lib/protom/trust.<uid>` with the helper SHA-256 and allowed user ID; no passwords are stored
- on systemd: units `protom-tun-helper@.socket` and `protom-tun-helper@.service`, plus socket `/run/protom/helper-<uid>.sock` (`0600`, owned by that user). systemd starts the protected helper on demand, including after the idle helper exits
- without systemd: the same protected helper is started and kept for the current boot; after reboot, starting the already installed helper may need one authorization. After a later authorized refresh, the idle helper is stopped before the protected binary is replaced and the updated helper is started
- `/run/protom` stays a root-owned `0755` directory shared by every local user; each `/run/protom/helper-<uid>.sock` remains `0600` and owned by that UID. The directory is not handed to the first user who installs the helper

```bash
# First TUN use can install automatically after the Polkit prompt.
protom-desktop helper status
protom-desktop helper install
# Revoke this user's helper authorization. Refuses while a TUN session is active.
protom-desktop helper uninstall

# Manual helper, including hosts without Polkit:
sudo protom-desktop helper --allow-uid "$(id -u)"
```

`helper uninstall` stops this user's socket/service, removes `trust.<uid>`, and deletes the shared helper binary and units only when no other user still has a trust record. Cancelling the Polkit prompt leaves the previous state unchanged.

- Stores no profiles, keys, `protom://` links, or traffic payloads; accepts only `tun.up`, `tun.down`, `tun.status`, `tun.update_bypass`, and `tun.kill_switch` over authenticated local IPC (`0600` Unix socket + `SO_PEERCRED` on Linux; SDDL Named Pipe on Windows).
- Passes the TUN fd + kernel lease fd (`SCM_RIGHTS`) on Linux, or serves a dedicated Named Pipe data channel on Windows; tears down TUN, routes, and DNS immediately on client EOF/`SIGKILL`.
- After install, the unprivileged GUI talks only to the helper socket. It does not execute the protected helper and does not receive extra privileges.

---

## 4. UI Workspace, Themes & Core Features

### Dual Themes (`Dark` & Light `«Лён»`) and Single-Window Workspace
- **Instant zero-loss theme switching**: Select `Dark` or `Light` (`Тёмная` / `Светлая`) in `Settings -> General -> Appearance -> Theme` on Desktop or `More -> Settings -> Appearance -> Theme` on Android. The saved palette applies before the first frame (no dark flash in Light mode) and switches live during active VPN sessions without reconnecting or losing session ID, counters, scroll position, dock layout, or unsaved drafts. In `--memory-only` mode, theme changes stay strictly in RAM.
- **Desktop (`protom-gui`)**: Frameless window (`1440×900` default, `38dp` drag strip + `3 × 46×38dp` window buttons with Wayland/X11 SSD guard and dynamic Windows DWM dark/light sync) and left sidebar (`240dp` full, `72dp` compact, drawer below `960dp`, responsive controls and tabs down to `440×680`).
- **4-Panel Overview Workspace**: Persisted binary split/tab dock (`Charts`, `Statistics`, `Connections`, `Logs`) with `≥ 8dp` draggable splitters, drag-and-drop side/tab docking, `...` menu actions, and non-destructive narrow auto-tabbing. Grouped panels (including Charts / Logs) share one unified inline pill tab switcher in the header (same style as Statistics / Connections, single drag grip, no duplicate title or separate underline strip); on narrow panes panel tools wrap below while tabs stay accessible. Connections show `—` until a UDP flow's exit server is confirmed, preventing cross-flow server bleed.
- **Android**: strictly three bottom tabs on phones — **Overview**, **Routing rules**, **More** (on tablets a `NavigationRail` with dual-pane layouts on `≥ 600dp` / `≥ 840dp`), with dynamic `enableEdgeToEdge` system bar styling. **More** is a compact list of Profiles, Servers, Subscriptions, Diagnostics and Settings; system Back returns from nested screens to the More list and from Routing rules to Overview. Frequent actions, status and errors stay visible; secondary settings and technical details open on demand. The Overview profile picker is a compact popup centered on the name/chevron trigger (or the safe window center for centered menus), stays inside system insets, scrolls long lists, and toggles on repeated taps. Open/close, settings disclosure, chevrons and switches use short motion that follows the system animator scale and does not delay the action.

### Routing & Profiles (Desktop and Android)

- **One three-tab structure**: **Personal rules**, **Domains & sets**, **Apps** — matching on Desktop and Android. The **Domains & sets** tab combines domains/CIDR, the profile selector, ready-set checkboxes, quick templates/layers, the download mirror and the set editor. On Desktop the catalog refreshes via **Refresh** with a separate context caption; on Android the non-functional country/catalog updater block is omitted, while searchable catalog entries, quick templates/layers, sources and per-set updates remain.
- **No duplicated editor in Profiles**: ready-set checkboxes live only in **Domains & sets** (they account for `RuleSetLinks`, legacy `RuleSetIDs` and enabled `RoutingLayers`, keep per-link Action/ServerName and never touch other profiles). Profiles keep a routing summary and one **Open rules** transition to the selected profile; there is no second routing editor or duplicate checkbox in Profiles. On Android the profile list mirrors Desktop: tapping opens the editor, Back returns to the list, selection and drafts survive, and unsaved changes are marked **Unsaved**.
- **Clear traffic flow**: personal rules, ready sets and apps are distinct; matches and all other traffic have explicit actions. With one server the meaningless server picker is hidden while existing pins are preserved; with several servers a concrete server can be chosen. Conflicts are shown before saving, shared sets warn about affected profiles, and editor details open on demand.
- **Android Save / Saved**: after a successful write, persistent editors (personal rules, domains/CIDR, apps, an existing profile, MTU) keep an inactive **Saved** / **Сохранено** button until the next edit. A click, a rejected write, or a late reply after newer edits does not show success. If the user edits again before that write finishes, including back to the previous saved value, the latest draft stays until the write settles. A failed MTU write keeps the typed value so the button returns to **Save**. Create forms, import, and closing rename/rule-set editors keep their own actions. Dropdown menus use the same language as the screen.

### Lossless Profiles, Throne-Style Presets, 100+ Rule Editor, GeoIP/GeoSite Rule Sets & Per-App Split
- **Lossless Profile & Route persistence (`F02`)**: Partial edits update only modified fields under optimistic revision concurrency checks (`ErrProfileConflict`), preserving `active=0` (`All`), `DefaultRouteAction`, `block_quic`, `disable_udp`, `idle_reap_sec`, `idle_junk_sec`, `rotation`, proxy listeners/encrypted `socks5_auth`, `failover`, multi-set `rule_set_ids` order, disabled/strict/commented rules, `AppSplit`, and `ServerID` across server renames. Desktop upgrades from `v1.0.5` to the current `v1.0.8` layout preserve top-level settings, mascot/workspace/dock layout and active tabs (including `compact_active_panel`, defaulting to Charts), chart preferences, profiles/layers/rules, RuleSet metadata (`GloballyDisabled`, `LocalEdited`, source metadata) across ordinary saves, restarts, installer/reinstall/uninstall and the stock updater; mixed legacy `RuleSetIDs`/`RuleSetLinks` migration keeps existing link order/metadata, never enables disabled/globally-disabled sets, and never resurrects deleted RuleSets. Without a resolvable user config directory persistent mode fails explicitly asking for `-state-dir` instead of silently using an ephemeral temp directory (`--memory-only` keeps its volatile fallback).
- **Throne-Style 1-Click Presets, Domain Zones & Scrollable 100+ Rule Editor (`F03`)**:
  - **Ready-set templates**: Built-in ready sets are attached to the selected profile with simple checkboxes in **Domains & sets** (Desktop and Android); sets apply to matching destinations without replacing personal rules. The default destination for unmatched in-scope traffic is a VPN server.
  - **Quick Domain-Zone Chips & IDN Punycode**: One-tap `.ru`, `.рф`, `.ir`, `.cn`, `.by`, `.kz` chips plus Throne/Clash shorthand (`domain:`, `full:`, `suffix:`, `keyword:`, `ip:`, `cidr:`, `+.`, `*.`) with automatic UTS #46 Punycode normalization (`.рф` → `xn--p1ai`).
  - **Other traffic**: Inside the VPN app scope, unmatched traffic uses the profile’s VPN selection. A multi-server profile can instead pin a server; a single-server profile needs no selector. `Direct` and `Block` are explicit rule actions, not catch-all choices. Legacy `Direct` and `Block` profile defaults migrate to VPN. **Route Check** previews the supplied inputs; it does not measure a live connection.
- **Synchronized Reusable & Multi-URL Remote Rule Sets (`F03`)**:
  - **3-State Synchronized Status**: Clearly distinguishes `Active` (attached to active profile and enabled), `Attached (off)` (in profile `RuleSetIDs` but `Enabled == false` — never routes traffic), and `Not attached`; attaching and enabling use the single set checkbox in **Domains & sets** (no duplicate buttons or second editor in Profiles), and disabled/legacy links are preserved.
  - **Built-in Catalog, Mirrors & `.txt`/`.lst`/`.json`/`.srs` Decoding**: Includes `Bypass LAN / Private` (enabled) plus default-disabled `Bypass Russia`, `Proxy AntiZapret / Re:filter`, `Proxy Russia Blocked (RunetFreedom)`, `Bypass Iran`, `Bypass China`, and `Block Ads`. Each regional set clearly labels its offline starter domain suffixes (`0` bundled GeoIP CIDRs) and supports 1-click multi-URL HTTPS updates via **`GitHub`**, **`jsDelivr Fastly`**, or **`jsDelivr CF`** mirrors (decoding plain-text/Re:filter lists, MetaCubeX sing-box JSON, and binary `.srs` v1..v4 up to `16 MiB`/file & `500,000` entries with diff preview and atomic last-known-good fallback).

### When & How Routing Databases (`Bypass Russia`, `Bypass China`, `Bypass Iran`, `AntiZapret`) Update

- **Update policy**: Built-in and custom Rule Sets update **manually on explicit user action**. Catalog templates and set data update separately:
  - **Desktop**: catalog — `Routes -> Domains & sets -> Refresh` (caption “Ready-rules catalog”); set data — `Routes -> Domains & sets -> set -> Edit -> Refresh data` -> diff preview `+added / -removed` -> `Apply update` -> `Save`. Ready-set checkboxes for the selected profile live on the same **Domains & sets** tab.
  - **Android**: set data — `Routing rules -> Domains & sets -> select profile -> Update` on the set card or in the editor. Quick templates/layers, searchable catalog entries and the download mirror live in the same tab; there is no separate country/catalog updater. For a custom HTTPS set: expand the card -> **Edit** -> **Check HTTPS** -> **Apply update** or **Save**.
  - Unlike server URL subscriptions, protoM does **not** run silent background timer fetches to GitHub/CDNs so routing rules never mutate unexpectedly without user review.
- **Offline out-of-the-box vs. full database**: Each regional set ships with offline starter domain zones and major domestic services (`.ru`/`.рф`/`.su` for Russia; `.ir` for Iran; `.cn` for China) and `0` bundled GeoIP CIDRs. Clicking **Refresh data** (Android: **Update**) fetches and persists the full GeoSite + GeoIP / Re:filter / RunetFreedom databases locally; multi-part sets such as Bypass Russia update all parts atomically, binary `.srs` domain-set matcher versions `0`/`1` are accepted (other versions rejected), and network/validation/size-limit errors keep the last known-good data and show a safe error. Android shows a localized message when a set (for example the very large Proxy Antizapret) exceeds the built-in safe limits.
- **Android app and destination filters are independent.** Android first decides which apps enter the VPN interface; excluded apps are not visible in Connections. Within that interface, personal rules and enabled rule sets take precedence. With destination mode off, unmatched traffic uses the profile exit. “Listed destinations direct” sends list matches direct and everything else via the profile exit. “Only listed destinations through VPN” reverses that: an empty list routes unmatched traffic direct, while matches use the selected VPN exit. For example, add a service domain (and any needed subdomains or networks) to VPN-only destinations to reach only that service through the VPN. The app filter is unchanged.
- **Safe automatic apply on Android**: Saving routing, rule-set, split-tunnel domain/CIDR or profile changes applies them to an active RUNNING VPN session automatically using the live router reload when possible, or a single guarded in-place TUN rebuild for app-filter, MTU or connection-field changes. Automatic apply never starts a stopped/revoked session, never bypasses an engaged Kill Switch, ignores inactive profiles/drafts, preserves a manual stop, and queues the latest edit if another save arrives during a restart. If it cannot be applied safely, the change stays saved and marked as pending apply until the user reconnects.
- **Upstream refresh cadence & mirrors**: Upstream repositories (`MetaCubeX/meta-rules-dat`, `1andrevich/Re-filter-lists`, `runetfreedom/russia-v2ray-rules-dat`) rebuild daily via upstream CI. When GitHub is throttled or blocked, switch the mirror selector to **`jsDelivr Fastly`** or **`jsDelivr CF`** (automatically rewriting `raw.githubusercontent.com` URLs to `fastly.jsdelivr.net` / `testingcf.jsdelivr.net`).

| Built-in Rule Set / Preset | Action on match | Upstream Sources on "Refresh data" |
| --- | --- | --- |
| **`Bypass LAN / Private`** | `Direct` | Built-in RFC 1918 / RFC 6598 / IPv6 ULA ranges + `.local`/`.lan` (offline, no fetch needed) |
| **`Bypass Russia (GeoSite + GeoIP RU)`** | `Direct` | 4-dependency Throne profile (`geoip-ru`/`geosite-category-ru` MetaCubeX, `geosite-ru` hiddify-geo, `geosite-ru-available-only-inside` RunetFreedom) |
| **`Proxy Antizapret`** | `Proxy` | `savely-krasovsky/antizapret-sing-box` (`antizapret.srs`) |
| **`Proxy Refilter (Re:filter)`** | `Proxy` | `1andrevich/Re-filter-lists` (`ruleset-domain-refilter_domains.srs` + `ruleset-ip-refilter_ipsum.srs`) |
| **`Proxy Russia Blocked (RunetFreedom)`** | `Proxy` | `runetfreedom/russia-v2ray-rules-dat` (`geosite-ru-blocked.srs` + `geoip-ru-blocked.srs`) |
| **`Bypass Iran (GeoSite + GeoIP IR)`** | `Direct` | Throne Iran profile (`geoip-ir`/`geosite-ir` Chocolate4U, `geosite-category-ir` Chocolate4U/MetaCubeX) |
| **`Bypass China (GeoSite + GeoIP CN)`** | `Direct` | Throne China profile (`geoip-cn`, `geosite-cn`) |
| **`Proxy China Blocked`** | `Proxy` | Throne China blocked profile (`geosite-geolocation-!cn`) |
| **`Block Ads (Category Ads)`** | `Block` | `MetaCubeX/meta-rules-dat` (`sing/geo/geosite/category-ads-all.srs`) |
- **Per-app split tunneling (`F05`)**:
  - **Android (`Routing rules -> Apps`)**: Full `VpnService.Builder` `Exclude` / `Only selected` filtering with real OS icons, uninstalled-package visibility/cleanup, package & label search, and coexistence with domain/CIDR outbound rules. Android selects packages when creating the VPN. Excluded apps do not appear in the client’s connections. The OS filter does not identify the originating package of each captured connection: choosing a different server per app is not supported on Android.
  - **Desktop (`Routes -> Apps` on Linux & Windows)**: Live process-based split tunneling (`Disabled` / `Exclude from VPN` / `Only via VPN`) across `Local`, `System Proxy`, and `TUN` modes, backed by kernel Netlink `SOCK_DIAG` + cached `/proc` + `.desktop` catalog on Linux and `CGO_ENABLED=0` `iphlpapi.dll` `GetExtendedTcpTable`/`GetExtendedUdpTable` + `QueryFullProcessImageNameW` + Toolhelp32 discovery on Windows, with search, running badges, manual process/path chips (`firefox`, `chrome.exe`), lossless `ProfileMeta.AppSplit` persistence, and an honest scope banner noting same-user process attribution for unprivileged runs and system-daemon/DNS caveats.

### Subscriptions, Kill Switch, Articulated 2D Desktop Mascot, Native Save-As Export, Tray & Updates
- **URL Subscriptions**: Strict `scheme://host/••••••` URL masking, scheduled refresh, and `+added / ~updated / -removed` sync diffs preserving user profile settings and rules.
- **Native Diagnostic Save-As Export**: Exporting a diagnostic report opens a native Save-As dialog (Linux XDG Desktop Portal `SaveFile` with Wayland/Niri/X11 fallback, Windows Unicode `GetSaveFileNameW` with overwrite prompt, Android `ActivityResultContracts.CreateDocument` via `ContentResolver`), suggesting `protom-diag-YYYYMMDD-HHMMSS.json`, writing atomically with `0600` perms and no temporary copy in `stateDir/exports`, while keeping `Copy`/`Share` separate and never logging file paths or private URIs.
- **Kill Switch**: `ip` + `nft` `inet protom_killswitch` on Linux; IPv4/IPv6 blackhole routes on Windows; blocking TUN + Always-on VPN shortcut on Android.
- **Android tunnel MTU**: `More -> Settings -> Network -> Tunnel MTU`, default `1500`, valid range `576–65535` bytes. The value is validated in the UI, Go settings store and platform layer, persisted with rollback on save failure, and applied to both `VpnService.Builder.setMtu()` and the gVisor stack. When a RUNNING session without an active Kill Switch is active, the saved MTU is applied automatically via a guarded in-place TUN rebuild (manual stop wins; stopped sessions use it on the next connection). The TUN read buffer is `max(MTU + 256, 65536)` (up to `65791` bytes at the maximum), and out-of-range `575`/`65536` are rejected with fd cleanup.
- **Desktop tunnel MTU (Linux & Windows)**: `Settings -> Network & protection -> TUN MTU`, default `1400` (preserving the desktop's historical effective TUN MTU and legacy settings that only serialized the shared `mtu: 1500` default), valid range `576–65535` bytes, explicitly configurable (including `1500`). The value is stored in the desktop-specific `desktop_tun_mtu` field (leaving Android's shared default unchanged), validated and saved with rollback/toast in EN/RU, used by GUI TUN hooks and `protom-desktop start` (or `--tun-mtu`), and passed through the privileged Linux helper and Windows `netsh` setup. It applies on the next TUN connection without interrupting an active session or other modes; the UI states this explicitly.
- **Desktop and Android diagnostics**: Desktop shows a detailed stage journal with status, duration, actual results and failure/cancel outcome, redacts secrets before export and never logs them; Android separates status from **Cancel**, shows 10 stages, an accumulating stage list, safe results and sanitized errors. Diagnostics before VPN connect run without an established interface and do not call `VpnService.protect()`, which may reject sockets; with an active VPN or Kill Switch blocking interface protection is mandatory and a rejected `protect` fails the operation with no fallback to an unprotected socket. Missing service, cold start, state changes and cancellation are handled safely; the log filter label is the full **Warnings**.
- **Articulated 2D Desktop Mascot (`A1`–`A6`)**: Hooded traveler character with luminous amber-gold eyes and dual swallowtail scarf ribbons rendered from a single padded RGBA atlas (`atlas.png` + `rig.json`; Desktop v2 — 50 parts / 47 bones; see [mascot-rig.md](mascot-rig.md)) via Gio (Linux/Windows), with a warm `#856B52` outline in Light «Лён» mode. Driven by a display-rate monotonic clock with 1/120s Verlet cloth physics, continuous window-wide eye/head/torso gaze tracking and smooth blinking, 2-bone analytical IK for panel-edge perch/hang, server-select glowing globe with orbiting rings, hood-drag pendulum physics with `Esc`/cancel restore, right-click/`Return to spot`, exact alpha-silhouette click passthrough, lossless migration from legacy `shoroh` settings, and zero frame loop when disabled, reduced-motion, minimized, or backgrounded. Android does not include a mascot or its settings.
- **System Tray, Autostart, Sleep Recovery & Verified Auto-Updates**: Zero-CGO tray, `-minimized` launch, XDG / Registry / `BootReceiver` autostart, sleep/wake recovery, and `SHA256SUMS`-verified updates.

---

## 5. Installation and Desktop Reference

### Installing release builds

Releases are published to the private `dracula-q/protoM-client` repository by `.github/workflows/release.yml` (see [releases.ru.md](releases.ru.md)); an account with read access is required. Without a tag, `gh release download` selects the latest published release:

```bash
gh auth login --hostname github.com --web
gh release download --repo dracula-q/protoM-client --pattern 'protom-desktop-linux-amd64.tar.gz'
```

- **Linux amd64:** unpack `protom-desktop-linux-amd64.tar.gz` and run `./protom-desktop-linux-amd64/install.sh` (no root). The archive contains `protom-gui`, `protom-desktop`, `install.sh`, `share/applications/dev.protom.client.desktop` and `share/icons/hicolor/scalable/apps/dev.protom.client.svg`. The installer atomically copies them into `${XDG_BIN_HOME:-$HOME/.local/bin}` and `${XDG_DATA_HOME:-$HOME/.local/share}` and writes the absolute `protom-gui` path into `.desktop`; the launcher and `dev.protom.client` SVG icon appear in Noctalia and other XDG launchers without relying on PATH. Remove with `install.sh --uninstall`; profiles, settings and data are preserved. The GUI needs system EGL/GLES/Vulkan and X11/Wayland libraries; see [icons.ru.md](icons.ru.md) (RU).
- **Windows amd64:** download the standalone `protom-gui.exe` (ready GUI in one file, no mandatory sidecars) or the full `protom-desktop-win-amd64.zip` bundle (`protom-gui.exe`, `protom-desktop.exe`, example config, icon, license and Wintun notes). For TUN, place the official `amd64/wintun.dll` next to the executable or pass its path via `-wintun-dll`; local and system proxy modes work without Wintun or administrator rights. Both support auto-update.
- **Android arm64-v8a:** install the signed `protom-android-arm64-release.apk` (Android 8.0 / API 26+). `protom-android-arm64-debug.apk` and unsigned APKs are development artifacts; `protom-android-arm64.aar` is the Go bridge library for embedding.
- **CLI:** `protom-client-linux-amd64.tar.gz`, `protom-client-linux-arm64.tar.gz`, `protom-client-win-amd64.zip`, `protom-client-win-arm64.zip`, `protom-client-android-arm64.zip` (Termux).
- **Checksums:** `SHA256SUMS` covers every release file; verify with `sha256sum -c SHA256SUMS`.

### Desktop CLI Reference (`protom-desktop`)

Never pass raw `protom://` links or keys as CLI arguments (rejected with exit code `2`). Import via `--file` or `stdin`:

```bash
# 1. Validate a profile in memory (no ports opened, no OS changes)
protom-desktop validate --file configs/client.example.json

# 2. Import from stdin or file into encrypted OS storage
cat my-profile.json | protom-desktop import --name "Home"

# 3. Manage stored profiles
protom-desktop profiles list
protom-desktop profiles show --id <ID>
protom-desktop profiles delete --id <ID>

# 4. Run in foreground (modes: local | system-proxy | tun)
protom-desktop start --profile <ID> --mode tun --kill-switch
protom-desktop start --profile <ID> --mode local --split-mode exclude --split-domain "local.lan" --split-cidr "10.0.0.0/8"

# Single-process volatile start from file or stdin (zero disk writes)
protom-desktop start --memory-only --file configs/client.example.json --mode local
cat my-profile.json | protom-desktop start --memory-only --file - --mode local

# 5. Manage subscriptions, settings (including theme), and verified updates
protom-desktop sub add --url https://example.com/sub/<TOKEN> --name "Main" --auto-update --interval 12
protom-desktop sub list
protom-desktop sub update
protom-desktop sub remove --id <SUB_ID> --delete-profiles

protom-desktop settings show
protom-desktop settings set --theme light --mirror jsdelivr_fastly --language en --autostart=true --auto-connect=true --minimize-to-tray=true --kill-switch=true --split-mode exclude --split-domain "local.lan"

protom-desktop update check
protom-desktop update apply

# 6. Control running session or surviving Kill Switch via local IPC
protom-desktop status
protom-desktop stop
protom-desktop helper status
protom-desktop helper install
protom-desktop helper uninstall
protom-desktop kill-switch status
protom-desktop kill-switch disengage

# 7. Probe latency or run explicit on-demand full diagnostics
protom-desktop probe --profile <ID>
protom-desktop diagnose --profile <ID>
```

## 6. Desktop GUI (`protom-gui`)

```bash
# Linux amd64 (Wayland/X11 + OpenGL ES/EGL or Vulkan)
./protom-gui
./protom-gui -minimized
./protom-gui -memory-only

# Windows amd64 (Win32 + Direct3D11, no console window)
.\protom-gui.exe
```

Optional flags: `-state-dir`, `-memory-only`, `-minimized`, `-wintun-dll`, `-tun-name`, `-tun-cidr`, `-tun-dns`, `-ipv6`, `-version`.

## 7. Building All Artifacts

Run the following commands at the repository root with Go 1.27.4 or newer (see [`go.mod`](../go.mod)). The Android tool versions are listed in [`scripts/versions.env`](../scripts/versions.env).

```bash
# Desktop & Android client bundles into a dedicated output directory
OUT=$(mktemp -d)
bash scripts/build-clients.sh "$OUT"

# Standalone CLI archives
bash scripts/build-cli.sh

# Same CLI archives with an optional version tag and output directory
bash scripts/build.sh [version] [output-dir]
```

For Android, install JDK 21, Android SDK 35, NDK `27.2.12479018`, and `gomobile`. A fresh clone does not contain `android/app/libs/protom.aar`: `build-clients.sh` first builds this library from `./mobile`, then runs the Gradle unit tests, lint, and APK assembly. The script can skip Android (`SKIP`) even when the desktop builds succeed.

The protocol SDK version is pinned in `go.mod` and `go.sum` (without `replace`) and fetched by Go at the release tag during builds; at runtime the client connects to a server over the network. For local work, use a Go workspace mapping the SDK to a local checkout (see [README.en.md](../README.en.md#develop-both-repositories-locally)) or a local file proxy built from the exact SDK tree via `GOPROXY="file:///path/to/sdkproxy,$(go env GOPROXY)"`. The checksums in `go.sum` remain verified without disabling `GOSUMDB`. If the local proxy serves an SDK version not available from the public Go proxy, set `GONOSUMDB=github.com/dracula-q/protoM`: the temporary module created inside `gomobile bind` has no `go.sum` and otherwise queries the public checksum database; all other modules keep normal verification.

### Local checks

```bash
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...

# Android JVM tests after android/app/libs/protom.aar has been built
cd android && ./gradlew :app:testDebugUnitTest
```

Instrumented Compose tests pin English or Russian instead of the device locale, scroll a lazy list before choosing an off-screen row, and force the requested viewport when a layout breakpoint is wider than the phone window. Android 17 instrumented runs use Espresso 3.7.0 and the matching AndroidX Test artifacts.

After a successful Android build, verify the signature and optionally install the debug APK on a connected device:

```bash
apksigner verify --verbose "$OUT/protom-android-arm64-debug.apk"
adb install -r "$OUT/protom-android-arm64-debug.apk"
```

### Updates, signing and releases

- **Update checks**: the GUI, CLI (`protom-desktop update check`) and Android app query published GitHub Releases of `dracula-q/protoM-client` (`https://api.github.com/repos/dracula-q/protoM-client/releases/latest`) without a token; the public endpoint serves `v1.0.8` with `protom-desktop-linux-amd64.tar.gz`, `protom-desktop-win-amd64.zip` and `SHA256SUMS`, all selected by the existing updater (including the `gui` asset-kind compatibility path). No token is embedded in the app. Users may configure their own `update_repo` or `update_endpoint` in settings; saved values are preserved. Manual downloads use `gh release download --repo dracula-q/protoM-client` under the user's account.
- **Non-modal update notice (GUI and Android)**: when `auto_update_check` is enabled, a version is not marked skipped and a background check finds an installable update, a compact curtain slides down/fades in at the top of the window on startup for about 8 seconds and hides itself smoothly. It does not capture keyboard focus, has no scrim, and only the card itself handles pointer/touch input, so work continues underneath; closing it manually is optional. One version is shown at most once per app session; timers are cancelled when the notice is skipped, auto-checks are disabled, the version changes or a download starts. The notice respects RU/EN, dark/light themes, display/font scale, compact windows and reduced motion (instant show/hide). It is not consumed while the window is zero-sized or minimized. Offline, cache, checksum and no-update results never render error text, URLs or tokens in the notice. The Install button is the only trigger: it calls the existing download/verification flow (`SHA256SUMS` + trusted HTTPS/loopback URL policy) on click. On Desktop it applies the verified binary and offers Restart only on click; an active VPN session is not stopped unexpectedly. On Android it runs the existing download and opens the system package installer, including the "install unknown apps" permission handoff on return. Nothing installs silently. Manual checks and `protom-desktop update check`/`apply` remain available and ignore `auto_update_check`/skip; the CLI does not render the curtain.
- **Persistent Desktop update indicator and schedule**: on Desktop, after the ~8s transient notice disappears (or on launch with a cached release), the main Overview screen keeps an in-flow, non-overlapping RU/EN banner “Update available · vX” / “Доступно обновление · vX” with an explicit “Update to vX” / “Обновить до vX” action that opens Settings → Updates (manual Install/Restart or release notes). Dismissing the transient notice hides it for the current session only; skipping the version persists and suppresses it; disabling `auto_update_check` suppresses requests and the banner while manual check in Settings stays usable. Background detection runs at startup even when persisted `last_update_check` is younger than 6h (so a restart with an empty in-memory cache still discovers updates), then repeats on the 6h interval; concurrent manual/background checks are coalesced, a successful manual check during the startup delay suppresses the duplicate initial request, and the UI always shows the newest available release across manual and background results (an older manual result never masks a newer background discovery). Settings changes wake the loop without duplicate goroutines or UI blocking. Tests cover loopback/mock no-update, offline, 404, repeat, install, checksum errors, animation, auto-hide, banner display/pointer action and schedule/restart behavior.
- **Releases and signing**: a push to `main` runs `.github/workflows/release.yml`. For workflow runs 1–15 the tag is `v1.0.<run>`; from run 16 it is `v1.1.<run-16>` (run 16: `v1.1.0`). Android `versionName` is the tag without `v`; `versionCode` remains `run+1`. The `build` job produces CLI archives, desktop archives, standalone `protom-gui.exe`, `protom-android-arm64.aar` and an unsigned release APK; the `publish` job signs the APK (`zipalign` + `apksigner`, PKCS12, alias `protom`) with `ANDROID_KEYSTORE_BASE64`/`ANDROID_KEYSTORE_PASSWORD` secrets, writes a unified `SHA256SUMS`, verifies remote assets and `main` freshness, then publishes the draft as latest. Android builds do not depend on a mascot and verify that APKs contain no `assets/mascot/`. See [releases.ru.md](releases.ru.md) (RU).
