# protoM client: design system

Version 2.1. Applies to the desktop client (`cmd/protom-gui` + `internal/gui`, Go Gio, Linux amd64 and Windows amd64) and the Android client (`android/`, Kotlin Jetpack Compose). Exact numeric tokens for both palettes live in [design-tokens.json](design-tokens.json); Go palettes live in `internal/gui/theme/palette.go` + `tokens.go` and Compose palettes live in `android/app/src/main/java/dev/protom/client/ui/Theme.kt`. Client architecture and usage live in [clients.md](clients.md) ([Russian](clients.ru.md)).

## 0. Visual direction & dual-theme system

protoM ships two warm, tactile sRGB palettes sharing identical geometry, navigation, typography, gestures, and control layout across Linux, Windows, and Android:

1. **Dark — Obsidian, bone, cream (`dark`, default):** a deep obsidian frame (`#0A0A0A`), crisp bone typography (`#F2F0EB`), warm cream primary controls (`#F1EBDD → #EAE3D2` with `#0A0A0A` ink), warm copper (`#E89B72`) transmit telemetry, and `#4D3D2D` / `#30271F` topographic contours.
2. **Light — «Лён» / Linen (`light`):** a warm unbleached-linen background (`#F8F5ED`), ivory cards (`#FFFCF6`) and input wells (`#FFFEFA`), deep espresso ink (`#28231D`), rich dark-umber primary action buttons (`#493B30 → #392F26` top-to-bottom with `#FFFBF2` ink), deep teal RX (`#15645C`) and terracotta TX (`#9D4422`) telemetry over `#CFC6B6` dashed gridlines, and `#CBB796` / `#E0D3BF` topographic contours.
3. **Shoroh mascot (pale ghost in a rust-orange scarf):** **Shoroh** is a pale ghost with a signature rust-orange scarf (`#B94C19` in both themes). Shoroh is never inverted or recolored in Light mode; instead, a crisp 1px warm `#856B52` outer alpha-silhouette contour frames every one of Shoroh's 30 poses against light surfaces while preserving interior pixels and scarf bit-for-bit.

Core visual rules:
- **Tactile bevels and 1dp hairlines.** Depth comes from surface steps, `1dp` borders, and subtle vertical control gradients. No drop shadows, no backdrop blur, no glassmorphism, and no `999dp` pill capsule buttons.
- **Live zero-loss theme switching (`T01`–`T04`).** Switched in `Settings -> General -> Appearance -> Theme` on Desktop and `More -> Settings -> Appearance -> Theme` on Android (`Dark` / `Light`, RU `Тёмная` / `Светлая`) via the compact two-segment sliding control (`<= 200 ms`, instant under reduced motion, accessible via mouse, keyboard, and TalkBack, with **no** extra theme button in the header). Fresh installs, legacy `settings.json` files without `"theme"`, and unrecognized values default to `"dark"`. Theme preference is local to the app (never embedded in `protom://` links, network profile exports, or wire frames, and never written to disk in `--memory-only` mode). Switching applies immediately across all surfaces (including Windows DWM `DWMWA_USE_IMMERSIVE_DARK_MODE` / caption / border and Android `enableEdgeToEdge` system bars) **without** restarting the app, recreating `ProtomVpnService`, reconnecting the tunnel, or losing session ID, counters, active screen, scroll offset, dock split layout, unsaved route drafts, input text, caret, or focus. On persistence failure, the UI shows an explicit error and reverts the selector to the last persisted value. On cold start, the saved palette is applied **before the first frame** (zero dark flash in Light mode).
- **Accessible precision (`T03`).** Readable text maintains **≥ 4.5:1** WCAG 2.1 contrast against every surface it sits on; interactive field borders (`strong` `#827969` in Light), active control edges (`edge` `#716650`), keyboard focus rings (`#EAE3D2` Dark / `#80512F` Light), error borders, and Shoroh's `#856B52` Light outline maintain **≥ 3.0:1** contrast. Log levels (`INFO`, `DEBUG`, `WARN`, `ERROR`) and chart series (`↓ RX`, `↑ TX`) always pair color with explicit text labels and symbols.

## 1. Color palettes (sRGB)

Every token is defined for both `dark` and `light` in [design-tokens.json](design-tokens.json) and verified by automated WCAG contrast tests (`TestWCAGContrastRatiosDarkAndLight` in `internal/gui/theme/tokens_test.go` and `AuditFixesAndLightThemeTest.kt`).

### 1.1 Surfaces & control gradients

| Role | Dark (`Obsidian`) | Light (`Лён`) | Use |
| --- | --- | --- | --- |
| `bg` | `#0A0A0A` | `#F8F5ED` | Frameless window background, top drag strip, sidebar, and screen canvas |
| `deep` | `#060606` | `#FFFEFA` | Text fields, multiline editors, and segmented/mode track wells |
| `panel` | `#111111` | `#FFFCF6` | Workspace panels, cards, tables, dropdown popovers, banners, and toasts |
| `raised` | `#161616` | `#EEE9DE` | Second surface layer and disabled button fill |
| `hover` | `#1C1C1C` | `#F1EBDD` | Row and interactive surface hover state |
| `selected` | `#232323` | `#E9DECA` | Selected table/list row |
| `btnPrimaryTop → Bottom` | `#F1EBDD → #EAE3D2` | `#493B30 → #392F26` | Primary action button vertical gradient (hover `#F7F3EA` / `#594739`, press `#DDD3BE` / `#2C241E`, edge `#C2B89F` / `#30271E`) |
| `btnSecondaryTop → Bottom` | `#222222 → #151515` | `#FFFEFB → #F4EFE5` | Secondary action buttons and `32×32dp` tool buttons |
| `activeTop → Bottom` | `#30302F → #212120` | `#F1E8D8 → #E8DDC9` | Active sidebar navigation row and sliding mode/theme segment indicator |

### 1.2 Hairlines & borders (1dp)

| Role | Dark (`Obsidian`) | Light (`Лён`) | Use |
| --- | --- | --- | --- |
| `hair` | `#1F1F1F` | `#E9E3D7` | Subtle section dividers, table row separators, and sidebar rule |
| `line` | `#2A2A2A` | `#DED7C8` | Panel and card `1dp` container borders |
| `strong` | `#3A3A3A` | `#827969` | Interactive field, dropdown, secondary/tool button, and mode track borders (`≥ 3:1` in Light) |
| `edge` | `#4A4A4A` | `#716650` | Active sliding segment border and control hover border (`≥ 3:1` in Light) |
| `grid` | `#3A3A3A` | `#CFC6B6` | Dashed (`2dp` / `5dp`) horizontal chart gridlines |

### 1.3 Text, focus, telemetry, log levels & mascot

| Role | Dark (`Obsidian`) | Light (`Лён`) | Use |
| --- | --- | --- | --- |
| `text` | `#F2F0EB` | `#28231D` | Primary readable titles, profile names, live counters, and table values (`≥ 14:1` on `bg`) |
| `muted` | `#A8A49C` | `#625B51` | Subtitles, table headers, supporting copy, and unit suffixes (`≥ 4.5:1`) |
| `axis` | `#99958E` | `#686155` | Chart axes, timestamps, and tertiary metadata (`≥ 4.5:1`) |
| `disabled` | `#77736C` | `#82796C` | Disabled control labels and unprobed status rings |
| `inkOnAccent` | `#0A0A0A` | `#FFFBF2` | Text and icons on primary action buttons and checked controls (`≥ 12:1`) |
| `focus` / `selection` | `#EAE3D2` / `#3D3830` | `#80512F` / `#EBD3B3` | `2dp` keyboard focus ring (`≥ 3:1`) and editor text selection fill (`≥ 4.5:1` with `text`) |
| `rx` / `tx` | `#EAE3D2` / `#E89B72` | `#15645C` / `#9D4422` | Receive (`↓`) and Transmit (`↑`) chart curves (`1.65dp`) and legend markers (`≥ 4.5:1`) |
| `info` / `debug` | `#8BD69A` / `#C6AFE8` | `#28623E` / `#684B97` | `INFO` and `DEBUG` log badges (`≥ 4.5:1`, always paired with word label) |
| `warn` / `error` | `#F2CE68` / `#FF8278` | `#885400` / `#AA332D` | `WARN` (warnings, shadowed-rule badges) and `ERROR` (errors, invalid field borders) (`≥ 4.5:1`) |
| `scarf` / `spriteOutline` | `#B94C19` / transparent | `#B94C19` / `#856B52` | Shoroh's rust-orange scarf and Light-mode `1px` warm outer silhouette contour (`≥ 3:1`) |
| `contour` / `contourDeep` | `#4D3D2D` / `#30271F` | `#CBB796` / `#E0D3BF` | Warm `0.85dp` topographic contour ridges behind Shoroh |

## 2. Typography & numeric formatting

- **Bundled families (`SIL OFL 1.1`):** **Inter** (`400`, `500`, `600`) for UI text (`internal/gui/fonts/`, `res/font/inter_*.ttf`) and **JetBrains Mono** (`400`, `500`) for live data, addresses, logs, and axes (`res/font/jetbrains_mono_*.ttf`).
- **Desktop & Android scales (`size / lineHeight` in `sp`):**
  - Wordmark / Page Title: Desktop `30/36` & `32/40`; Android `26/32` (Inter SemiBold 600).
  - Active Profile Hero: Desktop `44/52`; Android `30/36` (Inter SemiBold 600).
  - Panel / Section Header: Desktop `18/24`; Android `17/24` (Inter SemiBold 600).
  - Stat Value: `20/26` tabular (Inter SemiBold 600).
  - Primary & Secondary Buttons: `15/20` (Inter SemiBold 600).
  - Form Fields & Tables: `15/20` fields, `14/20` tables; Android `14–16/20–24` (Inter Regular 400; Mono for links/CIDRs).
  - Logs, Captions & Axes: `14/20` (`13/18` Android) Mono logs, `12/18` captions, `11/16` Mono axes.
- **Tabular numbers:** Every live counter, rate, port, latency, count, and axis uses JetBrains Mono or `tnum` tabular numerals (never rolling digit animations). Bytes/rates use SI `1000` steps (`B`, `KB`, `MB`, `GB`, `TB`, 1 decimal at `≥ 1 KB`); latency uses integer `ms` `< 1000`, `1.24 s` `≥ 1000`, `timeout`, or `—` when unknown; unknown connection outbound renders `—`.

## 3. Grid, geometry, iconography, and Shoroh choreography (`F06`)

- **4dp spacing & corner radii:** spacing scale `2, 4, 8, 12, 16, 20, 24, 32, 40, 48, 64` dp (`24dp` desktop page margin, `20dp` panel inset, `12dp` cell gap, `16dp` Android padding). Radii: cards `16dp`; buttons, nav rows, and mode track `14dp`; inputs and switches `12dp`; `32×32dp` tool buttons and active segment indicator `10dp`. Android touch targets are at least `48×48dp`.
- **42 custom `24×24` vector icons:** `1.75dp` rounded strokes (`3.4dp` dots for `grip` and `more`) in `internal/gui/icons` and `res/drawable/ic_pm_*.xml`, plus dual-theme Desktop topography (`icons.DrawTopographyForPalette`). Android ships only the vector icons and has no topography background drawables.
- **Shoroh free-roaming workspace overlay (`F06`):**
  - Rendered on a dedicated non-blocking overlay layer above the inner workspace on Desktop (`internal/gui/mascot`, `internal/gui/bridge.go`); Android does not ship a mascot. Never trapped inside the header box when roaming or dragged.
  - **All 30 poses mapped to 5 reachable choreography families:**
    1. *Behind-panel entry, perch & return:* `hide → peek → emerge → rise → idle`
    2. *Waiting, gaze & nearby pointer:* `blink`, `look`, `up`, `down`, `lean`, `squint`
    3. *Connect, load, success & failure:* `connect → dash → rush → brake → proud`; failure `alert → offline`
    4. *Drag/drop & autonomous excursion:* `drag → drop`, `float → dive → spin` (leaving header, perching on panel borders, peeking from behind panels, and returning home when `Fly beyond header` is enabled)
    5. *Repeated click/tap, rest & wake:* `annoyed`, `relax → yawn → wrap → rest → sleep → wake`
  - **Safe-area clamping & exact silhouette hit-testing:** Coordinates clamp strictly inside the visible workspace safe area and nudge clear of protected interactive avoid-zones (focused fields, primary buttons). Pointer events hit-test Shoroh's tight non-transparent pixel silhouette (`HitTestPx`), so transparent space never intercepts clicks. Supports mouse drag / long-press drag, `Esc` cancel, and `Reset position` (`Вернуть на место`).
  - **Zero background CPU/GPU drain:** Continuous frame invalidation stops completely (`animating = false`) when Shoroh is disabled, when OS or app `Reduced motion` is active (snapping states immediately), when the window/app is minimized or backgrounded, under OS battery saver, or once settled in `sleep` / `offline`.

## 4. Platform screens & editors (`F01`–`F05`)

- **Desktop frameless chrome & responsive tiers:** `app.Decorated(false)` (`1440×900` default, `400×600` min), `38dp` drag strip + `3 × 46×38dp` window buttons (suppressed automatically under WM SSD/fullscreen), Windows DWM theme sync, `240dp` / `72dp` / `< 960dp` drawer sidebar, and responsive `1440×900` (4-panel dock), `1024×720` (compact rail + auto-tabbed dock), and `440×680` (drawer + wrapping unified pill tabs/tools + vertical scroll) layouts. Grouped monitoring panels share one inline pill switcher/drag grip in the header; no duplicate title or separate underline tab strip; an in-flow update banner stays above (never over) the charts.
- **Lossless Profile & Routes editors (`F02`):** Editing any subset of fields in Profiles or Routes updates only explicitly changed fields under optimistic revision checks (`ExpectedRevision` / `ErrProfileConflict`), preserving `active = 0` (`All` / `Все`), `block_quic = false`, `disable_udp = true`, `idle_reap_sec`, `idle_junk_sec`, full `rotation`, `socks5`/`http` & encrypted `socks5_auth`, `failover`, multi-set `rule_set_ids` order, disabled/strict/commented rules, `ServerID` across server renames, `app_split`, and `subscription_id`. Deleting the last rule is persisted cleanly, and `Cancel` makes zero changes.
- **Scrollable 100+ Rule Editor & Rule Sets (`F03`):** Virtualized scrollable rule list (`widget.List` / `LazyColumn`) with stable row IDs handling `100+` rules even at `440×680`, pointer drag-to-reorder with auto-scroll + `Esc` cancel, accessible Move Up / Move Down buttons, searchable Match Type (`exact`, `suffix`, `keyword`, `IP/CIDR`, `rule set`) and Target (`proxy`, searchable servers, `direct`, `block`) dropdowns, `#1..#N` priority badges, unreachable/shadowed-rule warnings (`Shadowed by #1`), editable final `Remaining` catch-all row, and dry-run **Route check** evaluating the **unsaved** draft order with explicit reason. **Rule Sets** explicitly labels built-in `Bypass Iran` coverage (domain suffixes only, disabled by default, zero bundled GeoIP CIDRs), supports custom multiline sets, native OS file import, line-by-line validation & deduplication, affected-profiles warnings, and manual strict-HTTPS remote updates with diff preview, `2 MiB` size cap, and last-known-good fallback on failure.
- **Per-flow UDP attribution (`F04`) & unified TUN domain routing (`F01`):** Domain rules (exact, suffix, keyword) and strict server pins (`twitch.tv → Amsterdam`, `google.com → Helsinki`) execute natively in TUN and Android VPN via `core.Router` + port-53 DNS answer cache + TLS ClientHello SNI & HTTP `Host` sniffing, failing closed on pinned-server outage (`ErrPinnedServerUnavailable` even when `failover = true`) or conflicting shared-IP strict pins without guessing domains. Connections render `—` until a UDP flow's server is confirmed on send, with zero cross-flow attribution bleed.
- **Per-app split tunneling (`F05`):** Full `VpnService.Builder` `Exclude` / `Only selected` package filtering with real OS icons, uninstalled-package visibility, and search on Android; transparent `platform.PerAppSplitSupport()` reporting on Linux (`cgroup v2` `sock_addr`/`sockops` eBPF requirement) and Windows (signed kernel WFP ALE callout driver requirement) with working domain/CIDR and Local Proxy alternatives.

## 5. Security UX rules (non-negotiable)

1. **Zero secrets in UI, logs, clipboard exports, or errors** (`protom://` links, PSKs, dialect secrets, `socks5_auth` passwords, and subscription tokens/userinfo/queries are scrubbed everywhere).
2. **Transient Import buffer & clipboard hygiene** (multiline Import buffer wiped on submit/clear/cancel/leave; OS clipboard cleared after paste-import).
3. **Strict URL masking** (`scheme://host/••••••` for subscriptions and remote RuleSets containing credentials/tokens).
4. **Native OS file pickers only** (`OpenProfileFileDialog` on Linux/Windows, SAF `OpenDocument` on Android, bounded read caps, zero raw path fields).
5. **Explicit consents** for non-loopback proxy listeners and volatile `--memory-only` operation (which never writes profiles or theme settings to disk).
